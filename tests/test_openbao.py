import asyncio

import httpx
import pytest

from aggregator.openbao import (
    CredentialNotFound,
    OpenBaoClient,
    OpenBaoRejected,
    OpenBaoUnavailable,
    credential_name,
)
from tests.conftest import CLIENT_SECRET, FakeOpenBao


@pytest.fixture
async def bao(openbao: FakeOpenBao, settings):
    client = OpenBaoClient(settings, httpx.MockTransport(openbao.handle))
    yield client
    await client.close()


async def test_logs_in_again_when_openbao_forgets_the_token(bao, openbao):
    openbao.creds["github_alice"] = {}
    await bao.read_token("github", "alice")
    openbao.restart()
    await bao.read_token("github", "alice")
    assert openbao.logins == 2


async def test_concurrent_calls_share_one_login(bao, openbao):
    openbao.creds["github_alice"] = {}
    await asyncio.gather(*(bao.read_token("github", "alice") for _ in range(20)))
    assert openbao.logins == 1


@pytest.mark.parametrize(
    ("status", "expected"),
    [(400, OpenBaoRejected), (404, OpenBaoUnavailable), (500, OpenBaoUnavailable)],
)
async def test_error_statuses_are_mapped_without_the_response_body(bao, openbao, status, expected):
    openbao.fail_next = [status]
    with pytest.raises(expected) as caught:
        await bao.read_token("github", "alice")
    assert CLIENT_SECRET not in str(caught.value)


async def test_missing_credential(bao):
    with pytest.raises(CredentialNotFound):
        await bao.read_token("github", "nobody")


async def test_network_failure_is_unavailable(settings):
    def refuse(_: httpx.Request) -> httpx.Response:
        raise httpx.ConnectError("refused")

    client = OpenBaoClient(settings, httpx.MockTransport(refuse))
    with pytest.raises(OpenBaoUnavailable):
        await client.read_token("github", "alice")
    assert not await client.is_ready()


def test_credential_names_do_not_collide():
    assert credential_name("a", "b_c") == "a_b_c"
    # The only other split is provider "a_b", which the API rejects (test_api.py).
