"""What we know about OAuth providers: per-type defaults, and which ones are registered."""

from dataclasses import dataclass, field
from enum import StrEnum


class ProviderType(StrEnum):
    """Values are the oauthapp plugin's own provider names."""

    GITHUB = "github"
    GITLAB = "gitlab"
    GOOGLE = "google"
    OIDC = "oidc"


@dataclass(frozen=True)
class ProviderDefaults:
    scopes: tuple[str, ...]
    auth_url_params: dict[str, str] = field(default_factory=dict)


DEFAULTS: dict[ProviderType, ProviderDefaults] = {
    ProviderType.GITHUB: ProviderDefaults(scopes=("read:user",)),
    ProviderType.GITLAB: ProviderDefaults(scopes=("read_user",)),
    # Google only issues a refresh token when asked for offline access, and only repeats
    # it on later consents when prompted. Without it the plugin has nothing to refresh with.
    ProviderType.GOOGLE: ProviderDefaults(
        scopes=("openid", "email"),
        auth_url_params={"access_type": "offline", "prompt": "consent"},
    ),
    ProviderType.OIDC: ProviderDefaults(scopes=("openid",)),
}


@dataclass(frozen=True)
class Provider:
    """Non-secret provider metadata. The client secret is deliberately absent."""

    name: str
    type: ProviderType
    scopes: tuple[str, ...]


class ProviderRegistry:
    def __init__(self) -> None:
        self._providers: dict[str, Provider] = {}

    def add(self, provider: Provider) -> bool:
        """Add or replace a provider. Returns True if the name was new."""
        is_new = provider.name not in self._providers
        self._providers[provider.name] = provider
        return is_new

    def get(self, name: str) -> Provider | None:
        return self._providers.get(name)
