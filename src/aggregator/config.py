"""Runtime configuration, read once from environment variables set by the Helm chart."""

import os
from dataclasses import dataclass


@dataclass(frozen=True)
class Settings:
    # Browser-facing base URL. The provider redirects to {public_url}/callback.
    public_url: str = "http://localhost:8080"

    bao_addr: str = "http://openbao.openbao.svc.cluster.local:8200"
    bao_mount: str = "oauth2"
    bao_role: str = "integration-aggregator"
    bao_jwt_path: str = "/var/run/secrets/openbao/token"
    # Longer than the plugin's own 30s provider timeout, so the plugin gives up first.
    bao_timeout_seconds: float = 35.0

    state_ttl_seconds: float = 600.0
    worker_count: int = 8
    queue_size: int = 1000
    result_ttl_seconds: float = 60.0

    @property
    def redirect_url(self) -> str:
        return f"{self.public_url.rstrip('/')}/callback"

    @classmethod
    def from_env(cls) -> "Settings":
        env = os.environ
        return cls(
            public_url=env.get("PUBLIC_URL", cls.public_url),
            bao_addr=env.get("BAO_ADDR", cls.bao_addr),
            bao_mount=env.get("BAO_MOUNT", cls.bao_mount),
            bao_role=env.get("BAO_ROLE", cls.bao_role),
            bao_jwt_path=env.get("BAO_JWT_PATH", cls.bao_jwt_path),
            bao_timeout_seconds=float(env.get("BAO_TIMEOUT_SECONDS", cls.bao_timeout_seconds)),
            state_ttl_seconds=float(env.get("STATE_TTL_SECONDS", cls.state_ttl_seconds)),
            worker_count=int(env.get("WORKER_COUNT", cls.worker_count)),
            queue_size=int(env.get("QUEUE_SIZE", cls.queue_size)),
            result_ttl_seconds=float(env.get("RESULT_TTL_SECONDS", cls.result_ttl_seconds)),
        )
