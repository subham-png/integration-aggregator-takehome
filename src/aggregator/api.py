"""HTTP routes. Each one validates, calls a collaborator, and maps errors to a status."""

from dataclasses import dataclass
from typing import Annotated

from fastapi import APIRouter, Depends, HTTPException, Request, Response

from .openbao import OpenBaoClient, OpenBaoRejected
from .providers import DEFAULTS, Provider, ProviderRegistry
from .schemas import (
    Connected,
    ConnectionStarted,
    ProviderInfo,
    ProviderName,
    RegisterProvider,
    RequestAccepted,
    RequestStatus,
    Token,
    UserId,
)
from .states import StateStore
from .token_requests import QueueFull, TokenRequestQueue

router = APIRouter()


@dataclass(frozen=True)
class Services:
    """Everything the routes need, created once at startup in main.py."""

    redirect_url: str
    openbao: OpenBaoClient
    providers: ProviderRegistry
    states: StateStore
    token_requests: TokenRequestQueue


def get_services(request: Request) -> Services:
    services: Services = request.app.state.services
    return services


ServicesDep = Annotated[Services, Depends(get_services)]


def require_provider(name: str, services: Services) -> Provider:
    provider = services.providers.get(name)
    if provider is None:
        raise HTTPException(404, "provider is not registered")
    return provider


@router.get("/healthz")
async def healthz(services: ServicesDep) -> dict[str, str]:
    """Liveness: restart us if a background worker has died."""
    if not services.token_requests.is_healthy:
        raise HTTPException(500, "worker stopped")
    return {"status": "ok"}


@router.get("/readyz")
async def readyz(services: ServicesDep) -> dict[str, str]:
    """Readiness: no route is useful without OpenBao."""
    if not await services.openbao.is_ready():
        raise HTTPException(503, "OpenBao is not ready")
    return {"status": "ready"}


@router.post("/providers", status_code=201)
async def register_provider(
    body: RegisterProvider, response: Response, services: ServicesDep
) -> ProviderInfo:
    """Register a provider, or replace it to rotate its secret (then 200, not 201)."""
    defaults = DEFAULTS[body.provider_type]
    await services.openbao.write_server(
        name=body.name,
        provider_type=body.provider_type,
        client_id=body.client_id,
        client_secret=body.client_secret.get_secret_value(),
        auth_url_params=defaults.auth_url_params,
        issuer_url=body.issuer_url,
    )
    scopes = tuple(body.scopes) if body.scopes is not None else defaults.scopes
    is_new = services.providers.add(Provider(body.name, body.provider_type, scopes))
    if not is_new:
        response.status_code = 200
    return ProviderInfo(name=body.name, type=body.provider_type, scopes=list(scopes))


@router.post("/providers/{provider}/users/{user}/connect")
async def connect(provider: ProviderName, user: UserId, services: ServicesDep) -> ConnectionStarted:
    registered = require_provider(provider, services)
    state = services.states.create(provider, user)
    auth_url = await services.openbao.auth_code_url(
        provider, state, registered.scopes, services.redirect_url
    )
    return ConnectionStarted(auth_url=auth_url, state=state)


@router.get("/callback")
async def callback(
    state: str, services: ServicesDep, code: str | None = None, error: str | None = None
) -> Connected:
    # Consume first: whatever happens next, this state can never be used again.
    pending = services.states.consume(state)
    if pending is None:
        raise HTTPException(400, "unknown, expired or already used state")
    if error is not None or code is None:
        raise HTTPException(400, "the provider did not grant access")
    try:
        await services.openbao.exchange_code(
            pending.provider, pending.user, code, services.redirect_url
        )
    except OpenBaoRejected:
        raise HTTPException(400, "the provider rejected the authorization code") from None
    return Connected(provider=pending.provider, user=pending.user)


@router.get("/requests/{request_id}", response_model_exclude_none=True)
async def get_request(request_id: str, services: ServicesDep) -> RequestStatus:
    request = services.token_requests.get(request_id)
    if request is None:
        raise HTTPException(404, "unknown or expired request")
    token = None
    if request.token is not None:
        token = Token(
            access_token=request.token.value,
            token_type=request.token.type,
            expires_at=request.token.expires_at,
        )
    return RequestStatus(
        request_id=request.id, status=request.status, token=token, error=request.error
    )


# Declared last: its pattern would otherwise swallow the fixed paths above.
@router.get("/{provider}/{user}", status_code=202)
async def request_token(
    provider: ProviderName, user: UserId, response: Response, services: ServicesDep
) -> RequestAccepted:
    require_provider(provider, services)
    try:
        request = services.token_requests.submit(provider, user)
    except QueueFull:
        raise HTTPException(503, "too many pending requests", {"Retry-After": "1"}) from None
    response.headers["Location"] = f"/requests/{request.id}"
    return RequestAccepted(request_id=request.id, status=request.status)
