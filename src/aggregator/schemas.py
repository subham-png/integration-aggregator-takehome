"""Request and response bodies for the HTTP API."""

from typing import Annotated, Self

from fastapi import Path
from pydantic import BaseModel, ConfigDict, Field, SecretStr, StringConstraints, model_validator

from .providers import ProviderType
from .token_requests import Status

# No underscores: see openbao.credential_name.
PROVIDER_PATTERN = r"^[a-z0-9][a-z0-9-]{0,62}$"
USER_PATTERN = r"^[A-Za-z0-9][A-Za-z0-9._@-]{0,127}$"

ProviderName = Annotated[str, Path(pattern=PROVIDER_PATTERN)]
UserId = Annotated[str, Path(pattern=USER_PATTERN)]

# GET /{provider}/{user} shares the URL root with these routes.
RESERVED_NAMES = frozenset({"providers", "requests", "callback", "healthz", "readyz"})


class RegisterProvider(BaseModel):
    model_config = ConfigDict(extra="forbid")

    name: str = Field(pattern=PROVIDER_PATTERN)
    type: ProviderType | None = Field(default=None, description="Defaults to `name`.")
    client_id: Annotated[str, StringConstraints(min_length=1)]
    client_secret: SecretStr = Field(min_length=1)
    issuer_url: str | None = Field(default=None, pattern=r"^https?://")
    scopes: list[str] | None = None

    @model_validator(mode="after")
    def check(self) -> Self:
        if self.name in RESERVED_NAMES:
            raise ValueError("this provider name is reserved")
        if self.type is None and self.name not in ProviderType:
            raise ValueError("type is required unless name is a known provider type")
        if (self.provider_type is ProviderType.OIDC) != (self.issuer_url is not None):
            raise ValueError("issuer_url is required for type oidc and not allowed otherwise")
        return self

    @property
    def provider_type(self) -> ProviderType:
        return self.type or ProviderType(self.name)


class ProviderInfo(BaseModel):
    name: str
    type: ProviderType
    scopes: list[str]


class ConnectionStarted(BaseModel):
    auth_url: str
    state: str


class Connected(BaseModel):
    status: str = "connected"
    provider: str
    user: str


class RequestAccepted(BaseModel):
    request_id: str
    status: Status


class Token(BaseModel):
    access_token: str
    token_type: str
    expires_at: str | None


class RequestStatus(BaseModel):
    request_id: str
    status: Status
    token: Token | None = None
    error: str | None = None
