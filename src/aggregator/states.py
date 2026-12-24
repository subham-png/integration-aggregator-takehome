"""OAuth `state` values: random, single use, short lived."""

import secrets
import time
from collections.abc import Callable
from dataclasses import dataclass


@dataclass(frozen=True)
class PendingConnection:
    provider: str
    user: str
    expires_at: float


class StateStore:
    def __init__(self, ttl_seconds: float, clock: Callable[[], float] = time.monotonic) -> None:
        self._ttl = ttl_seconds
        self._clock = clock
        self._pending: dict[str, PendingConnection] = {}

    def create(self, provider: str, user: str) -> str:
        self._drop_expired()
        state = secrets.token_urlsafe(32)
        self._pending[state] = PendingConnection(provider, user, self._clock() + self._ttl)
        return state

    def consume(self, state: str) -> PendingConnection | None:
        """Return the connection for `state` and forget it, so a replay finds nothing."""
        pending = self._pending.pop(state, None)
        if pending is None or pending.expires_at <= self._clock():
            return None
        return pending

    def _drop_expired(self) -> None:
        # The TTL is constant and dicts keep insertion order, so the oldest are first.
        now = self._clock()
        while self._pending:
            oldest = next(iter(self._pending))
            if self._pending[oldest].expires_at > now:
                return
            del self._pending[oldest]
