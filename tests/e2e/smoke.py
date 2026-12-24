"""End-to-end smoke test. Runs in the cluster as a Job; see scripts/smoke.sh.

Plays the operator, the calling service and the user's browser, against the deployed
service, a real OpenBao with the real plugin, and a local OIDC provider. Prints token
fingerprints, never tokens.
"""

import hashlib
import os
import time
from urllib.parse import parse_qs, urlsplit

import httpx

BASE_URL = os.environ["BASE_URL"]
OIDC_URL = os.environ["OIDC_URL"]
CLIENT_SECRET = os.environ["CLIENT_SECRET"]

api = httpx.Client(base_url=BASE_URL, timeout=30)
browser = httpx.Client(timeout=30, follow_redirects=False)


def check(what: str, passed: bool) -> None:
    print(f"{'PASS' if passed else 'FAIL'}  {what}")
    if not passed:
        raise SystemExit(1)


def fingerprint(token: str) -> str:
    return hashlib.sha256(token.encode()).hexdigest()[:12]


def register(name: str, issuer: str) -> None:
    body = {
        "name": name,
        "type": "oidc",
        "client_id": "smoke-client",
        "client_secret": CLIENT_SECRET,
        "issuer_url": f"{OIDC_URL}/{issuer}",
    }
    response = api.post("/providers", json=body)
    # 200 means an earlier run in this cluster already registered it.
    check(f"register {name}: {response.status_code}", response.status_code in (200, 201))
    check("response does not contain the client secret", CLIENT_SECRET not in response.text)


def consent(provider: str, user: str) -> dict[str, str]:
    """Start a connection and follow the browser redirect. Returns the callback's query."""
    started = api.post(f"/providers/{provider}/users/{user}/connect")
    check(f"connect {provider}/{user}: {started.status_code}", started.status_code == 200)
    auth_url, state = started.json()["auth_url"], started.json()["state"]
    check("authorization URL points at the provider", auth_url.startswith(OIDC_URL))

    redirect = browser.get(auth_url)
    check(f"provider redirects after consent: {redirect.status_code}", redirect.is_redirect)
    location = urlsplit(redirect.headers["Location"])
    query = {key: values[0] for key, values in parse_qs(location.query).items()}
    check("redirect goes to /callback with our state", location.path == "/callback")
    check("state round-trips unchanged", query["state"] == state)
    return query


def finish(query: dict[str, str]) -> httpx.Response:
    # The browser would go to localhost:8080, which is not reachable from inside this pod.
    return api.get("/callback", params=query)


def fetch(provider: str, user: str) -> dict:
    accepted = api.get(f"/{provider}/{user}")
    check(f"GET /{provider}/{user}: {accepted.status_code}", accepted.status_code == 202)
    location = accepted.headers["Location"]
    deadline = time.monotonic() + 30
    while time.monotonic() < deadline:
        result = api.get(location).json()
        if result["status"] != "pending":
            return result
        time.sleep(0.1)
    raise SystemExit("FAIL  request was never fulfilled")


def main() -> None:
    print("--- Full flow")
    register("smoke", "default")
    query = consent("smoke", "alice")
    connected = finish(query)
    check(f"callback completes the exchange: {connected.status_code}", connected.status_code == 200)
    result = fetch("smoke", "alice")
    check(f"request finished: {result['status']}", result["status"] == "done")
    token = result["token"]["access_token"]
    print(f"      token fingerprint {fingerprint(token)}")
    userinfo = browser.get(
        f"{OIDC_URL}/default/userinfo", headers={"Authorization": f"Bearer {token}"}
    )
    check(f"provider accepts the token: {userinfo.status_code}", userinfo.status_code == 200)

    print("--- Failure cases")
    check("replayed state is refused", finish(query).status_code == 400)
    check("unknown state is refused", finish({"code": "x", "state": "x"}).status_code == 400)
    bad_code = consent("smoke", "mallory") | {"code": "not-a-real-code"}
    check("invalid code is refused", finish(bad_code).status_code == 400)
    result = fetch("smoke", "mallory")
    check(f"user without a connection: {result['status']}", result["status"] == "failed")

    print("--- Refresh (20-second tokens; the plugin refreshes with under 10 seconds left)")
    register("shortlived", "shortlived")
    check("callback", finish(consent("shortlived", "alice")).status_code == 200)
    first = fetch("shortlived", "alice")["token"]
    time.sleep(13)
    second = fetch("shortlived", "alice")["token"]
    print(f"      {fingerprint(first['access_token'])} expires {first['expires_at']}")
    print(f"      {fingerprint(second['access_token'])} expires {second['expires_at']}")
    check("plugin returned a new token", first["access_token"] != second["access_token"])

    print("Smoke test passed")


if __name__ == "__main__":
    main()
