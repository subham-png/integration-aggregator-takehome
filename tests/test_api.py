import asyncio
import logging

import httpx
import pytest

from tests.conftest import ACCESS_TOKEN, CLIENT_SECRET, FakeOpenBao


async def connect(client: httpx.AsyncClient, provider: str, user: str) -> httpx.Response:
    started = await client.post(f"/providers/{provider}/users/{user}/connect")
    state = started.json()["state"]
    return await client.get("/callback", params={"code": "good-code", "state": state})


async def poll(client: httpx.AsyncClient, location: str) -> dict:
    for _ in range(200):
        body = (await client.get(location)).json()
        if body["status"] != "pending":
            return body
        await asyncio.sleep(0.01)
    raise AssertionError("request never finished")


async def test_full_flow(client, openbao: FakeOpenBao, github):
    registered = await client.post("/providers", json=github)
    assert registered.status_code == 201
    assert openbao.servers["github"]["client_secret"] == CLIENT_SECRET

    started = await client.post("/providers/github/users/alice/connect")
    assert started.status_code == 200
    assert started.json()["state"] in started.json()["auth_url"]

    connected = await connect(client, "github", "alice")
    assert connected.json() == {"status": "connected", "provider": "github", "user": "alice"}
    assert openbao.creds["github_alice"]["redirect_url"] == "http://localhost:8080/callback"

    accepted = await client.get("/github/alice")
    assert accepted.status_code == 202
    assert ACCESS_TOKEN not in accepted.text
    assert accepted.headers["Location"] == f"/requests/{accepted.json()['request_id']}"

    result = await poll(client, accepted.headers["Location"])
    assert result["status"] == "done"
    assert result["token"]["access_token"] == ACCESS_TOKEN


async def test_registering_again_replaces_and_returns_200(client, openbao, github):
    await client.post("/providers", json=github)
    again = await client.post("/providers", json={**github, "client_secret": "rotated"})
    assert again.status_code == 200
    assert openbao.servers["github"]["client_secret"] == "rotated"


@pytest.mark.parametrize(
    "change",
    [
        {"name": "under_score"},
        {"name": "requests", "type": "github"},
        {"name": "unknown-type"},
        {"name": "my-idp", "type": "oidc"},  # no issuer_url
        {"issuer_url": "https://idp.test"},  # not allowed for github
        {"client_id": ""},
        {"unexpected": "field"},
    ],
)
async def test_invalid_registration_is_rejected_without_echoing_the_secret(client, github, change):
    response = await client.post("/providers", json={**github, **change})
    assert response.status_code == 422
    assert CLIENT_SECRET not in response.text


async def test_google_asks_for_offline_access(client, openbao, github):
    await client.post("/providers", json={**github, "name": "google"})
    assert openbao.servers["google"]["auth_url_params"]["access_type"] == "offline"


async def test_unregistered_provider_is_404(client):
    assert (await client.post("/providers/github/users/alice/connect")).status_code == 404
    assert (await client.get("/github/alice")).status_code == 404


async def test_state_cannot_be_replayed(client, github):
    await client.post("/providers", json=github)
    state = (await client.post("/providers/github/users/alice/connect")).json()["state"]
    params = {"code": "good-code", "state": state}
    assert (await client.get("/callback", params=params)).status_code == 200
    assert (await client.get("/callback", params=params)).status_code == 400


@pytest.mark.parametrize("params", [{"error": "access_denied"}, {"code": "bad-code"}, {}])
async def test_failed_consent_stores_nothing_and_burns_the_state(client, openbao, github, params):
    await client.post("/providers", json=github)
    state = (await client.post("/providers/github/users/alice/connect")).json()["state"]
    assert (await client.get("/callback", params={**params, "state": state})).status_code == 400
    retry = await client.get("/callback", params={"code": "good-code", "state": state})
    assert retry.status_code == 400
    assert openbao.creds == {}


async def test_user_without_a_connection_gets_a_failed_request(client, github):
    await client.post("/providers", json=github)
    accepted = await client.get("/github/nobody")
    assert accepted.status_code == 202
    result = await poll(client, accepted.headers["Location"])
    assert result["status"] == "failed"
    assert "no token stored" in result["error"]


async def test_unknown_request_is_404(client):
    assert (await client.get("/requests/nope")).status_code == 404


async def test_secrets_never_reach_the_logs(client, openbao, github, caplog):
    caplog.set_level(logging.DEBUG)
    await client.post("/providers", json=github)
    state = (await client.post("/providers/github/users/alice/connect")).json()["state"]
    await client.get("/callback", params={"code": "good-code", "state": state})
    openbao.fail_next = [400]  # the fake puts the client secret in this error body
    accepted = await client.get("/github/alice")
    await poll(client, accepted.headers["Location"])
    accepted = await client.get("/github/alice")
    await poll(client, accepted.headers["Location"])

    # The test client is httpx too and logs its own URLs; only our loggers matter here.
    ours = "\n".join(r.getMessage() for r in caplog.records if r.name.startswith("aggregator"))
    assert "/requests/{request_id}" in ours
    for secret in (CLIENT_SECRET, ACCESS_TOKEN, state, "good-code", accepted.json()["request_id"]):
        assert secret not in ours


async def test_responses_are_not_cacheable(client):
    assert (await client.get("/healthz")).headers["Cache-Control"] == "no-store"
