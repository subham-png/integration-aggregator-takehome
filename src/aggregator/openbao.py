"""Client for the handful of OpenBao endpoints this service is allowed to use.

Error messages here are fixed strings. OpenBao and provider response bodies are never
copied into exceptions or logs, because they can echo parts of the request.
"""

import asyncio
import logging
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any
from urllib.parse import quote

import httpx

from .config import Settings
from .providers import ProviderType

log = logging.getLogger(__name__)


class OpenBaoError(Exception):
    """Base class. `str(error)` is safe to show to API callers."""


class OpenBaoUnavailable(OpenBaoError):
    """Network failure, 5xx, or we could not authenticate. Retrying may help."""


class OpenBaoRejected(OpenBaoError):
    """OpenBao or the provider refused the request. Retrying will not help."""


class CredentialNotFound(OpenBaoError):
    """No token is stored for this provider and user."""


@dataclass(frozen=True)
class AccessToken:
    value: str = field(repr=False)
    type: str
    expires_at: str | None


def credential_name(provider: str, user: str) -> str:
    # Provider names cannot contain "_", so the first one always marks the boundary and
    # two different (provider, user) pairs can never share a credential.
    return f"{provider}_{user}"


class OpenBaoClient:
    def __init__(self, settings: Settings, transport: httpx.AsyncBaseTransport | None = None):
        self._mount = settings.bao_mount
        self._role = settings.bao_role
        self._jwt_path = Path(settings.bao_jwt_path)
        self._http = httpx.AsyncClient(
            base_url=f"{settings.bao_addr.rstrip('/')}/v1/",
            timeout=httpx.Timeout(settings.bao_timeout_seconds, connect=5.0),
            transport=transport,
        )
        self._token: str | None = None
        self._login_lock = asyncio.Lock()

    async def close(self) -> None:
        await self._http.aclose()

    async def is_ready(self) -> bool:
        try:
            response = await self._http.get("sys/health", timeout=2.0)
        except httpx.HTTPError:
            return False
        return response.status_code == 200

    async def write_server(
        self,
        name: str,
        provider_type: ProviderType,
        client_id: str,
        client_secret: str,
        auth_url_params: dict[str, str],
        issuer_url: str | None,
    ) -> None:
        body: dict[str, Any] = {
            "provider": provider_type.value,
            "client_id": client_id,
            "client_secret": client_secret,
            "auth_url_params": auth_url_params,
            "provider_options": {"issuer_url": issuer_url} if issuer_url else {},
        }
        await self._call("PUT", f"servers/{quote(name, safe='')}", body)

    async def auth_code_url(
        self, server: str, state: str, scopes: tuple[str, ...], redirect_url: str
    ) -> str:
        body = {
            "server": server,
            "state": state,
            "scopes": list(scopes),
            "redirect_url": redirect_url,
        }
        data = await self._call("PUT", "auth-code-url", body)
        return str(data["url"])

    async def exchange_code(self, server: str, user: str, code: str, redirect_url: str) -> None:
        body = {"server": server, "code": code, "redirect_url": redirect_url}
        await self._call("PUT", self._creds_path(server, user), body)

    async def read_token(self, server: str, user: str) -> AccessToken:
        """Read the current access token. The plugin refreshes it first if it is expiring."""
        data = await self._call("GET", self._creds_path(server, user))
        return AccessToken(
            value=data["access_token"],
            type=data.get("type", "Bearer"),
            expires_at=data.get("expire_time"),
        )

    @staticmethod
    def _creds_path(server: str, user: str) -> str:
        return f"creds/{quote(credential_name(server, user), safe='')}"

    async def _call(
        self, method: str, path: str, body: dict[str, Any] | None = None
    ) -> dict[str, Any]:
        used_token = self._token or await self._login(stale=None)
        response = await self._send(method, path, body, used_token)
        if response.status_code == 403:
            # Our token expired, or OpenBao restarted and forgot it. OpenBao checks the
            # token before doing any work, so repeating even a code exchange is safe.
            new_token = await self._login(stale=used_token)
            response = await self._send(method, path, body, new_token)
        return self._parse(method, path, response)

    async def _send(
        self, method: str, path: str, body: dict[str, Any] | None, token: str
    ) -> httpx.Response:
        try:
            return await self._http.request(
                method, f"{self._mount}/{path}", json=body, headers={"X-Vault-Token": token}
            )
        except httpx.HTTPError as error:
            log.warning("openbao %s failed: %s", _operation(method, path), type(error).__name__)
            raise OpenBaoUnavailable("OpenBao is unreachable") from None

    @staticmethod
    def _parse(method: str, path: str, response: httpx.Response) -> dict[str, Any]:
        status = response.status_code
        if status == 204:
            return {}
        if status == 200:
            return response.json().get("data") or {}
        log.warning("openbao %s returned %d", _operation(method, path), status)
        if status == 404 and not response.json().get("errors"):
            # A missing mount is also a 404, but it comes with an error message.
            raise CredentialNotFound("no token stored for this provider and user")
        if status == 400:
            raise OpenBaoRejected("OpenBao or the provider rejected the request")
        raise OpenBaoUnavailable("OpenBao could not complete the request")

    async def _login(self, stale: str | None) -> str:
        """Exchange our Kubernetes service account token for an OpenBao token."""
        async with self._login_lock:
            if self._token is not None and self._token != stale:
                return self._token  # another caller logged in while we waited for the lock
            try:
                # Re-read each time: the kubelet rotates this file.
                jwt = self._jwt_path.read_text().strip()
                response = await self._http.post(
                    "auth/kubernetes/login", json={"role": self._role, "jwt": jwt}
                )
                response.raise_for_status()
                self._token = str(response.json()["auth"]["client_token"])
            except (httpx.HTTPError, OSError) as error:
                log.warning("openbao login failed: %s", type(error).__name__)
                raise OpenBaoUnavailable("could not authenticate to OpenBao") from None
            log.info("logged in to openbao")
            return self._token


def _operation(method: str, path: str) -> str:
    """'PUT creds/github_alice' -> 'PUT creds': enough to debug, no user IDs in logs."""
    return f"{method} {path.split('/', 1)[0]}"
