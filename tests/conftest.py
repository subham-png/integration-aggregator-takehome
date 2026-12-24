import json
from collections.abc import AsyncIterator
from pathlib import Path
from typing import Any

import httpx
import pytest

from aggregator.config import Settings
from aggregator.main import create_app

CLIENT_SECRET = "very-secret-client-secret"
ACCESS_TOKEN = "very-secret-access-token"


class FakeOpenBao:
    """In-memory stand-in for OpenBao with the oauthapp plugin mounted at oauth2/."""

    def __init__(self) -> None:
        self.valid_token = "bao-token-1"
        self.logins = 0
        self.servers: dict[str, dict[str, Any]] = {}
        self.creds: dict[str, dict[str, Any]] = {}
        self.calls: list[str] = []
        self.fail_next: list[int] = []  # statuses to return before behaving normally

    def restart(self) -> None:
        self.valid_token = f"bao-token-{self.logins + 1}"

    def handle(self, request: httpx.Request) -> httpx.Response:
        path = request.url.path.removeprefix("/v1/")
        body = json.loads(request.content) if request.content else {}
        if path == "sys/health":
            return httpx.Response(200)
        if path == "auth/kubernetes/login":
            self.logins += 1
            return httpx.Response(200, json={"auth": {"client_token": self.valid_token}})
        if request.headers["X-Vault-Token"] != self.valid_token:
            return httpx.Response(403, json={"errors": ["permission denied"]})
        self.calls.append(f"{request.method} {path}")
        if self.fail_next:
            return httpx.Response(self.fail_next.pop(0), json={"errors": [CLIENT_SECRET]})
        return self._oauthapp(request.method, path.removeprefix("oauth2/"), body)

    def _oauthapp(self, method: str, path: str, body: dict[str, Any]) -> httpx.Response:
        kind, _, name = path.partition("/")
        if kind == "servers":
            self.servers[name] = body
            return httpx.Response(204)
        if kind == "auth-code-url":
            url = httpx.URL("https://provider.test/authorize", params={"state": body["state"]})
            return httpx.Response(200, json={"data": {"url": str(url)}})
        if method == "PUT":
            if body["code"] == "bad-code":
                return httpx.Response(400, json={"errors": ["exchange failed: bad-code"]})
            self.creds[name] = body
            return httpx.Response(204)
        if name not in self.creds:
            return httpx.Response(404, json={"errors": []})
        return httpx.Response(200, json={"data": {"access_token": ACCESS_TOKEN, "type": "Bearer"}})


@pytest.fixture
def openbao() -> FakeOpenBao:
    return FakeOpenBao()


@pytest.fixture
def settings(tmp_path: Path) -> Settings:
    jwt = tmp_path / "token"
    jwt.write_text("service-account-jwt")
    return Settings(bao_jwt_path=str(jwt), worker_count=2, queue_size=5)


@pytest.fixture
async def client(openbao: FakeOpenBao, settings: Settings) -> AsyncIterator[httpx.AsyncClient]:
    app = create_app(settings, httpx.MockTransport(openbao.handle))
    async with (
        app.router.lifespan_context(app),
        httpx.AsyncClient(transport=httpx.ASGITransport(app), base_url="http://test") as client,
    ):
        yield client


@pytest.fixture
def github() -> dict[str, str]:
    return {"name": "github", "client_id": "id", "client_secret": CLIENT_SECRET}
