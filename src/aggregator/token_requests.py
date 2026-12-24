"""Async token retrieval: a bounded in-memory queue drained by worker tasks.

Every accepted request is fulfilled exactly once. Its ID is enqueued once, `Queue.get`
hands it to a single worker, and the worker always leaves it in a final state.
"""

import asyncio
import logging
import secrets
import time
from collections import deque
from collections.abc import Awaitable, Callable
from dataclasses import dataclass
from enum import StrEnum

from .openbao import AccessToken, OpenBaoError, OpenBaoUnavailable

log = logging.getLogger(__name__)

FetchToken = Callable[[str, str], Awaitable[AccessToken]]

RETRY_DELAYS_SECONDS = (0.2, 1.0)


class Status(StrEnum):
    PENDING = "pending"
    DONE = "done"
    FAILED = "failed"


@dataclass
class TokenRequest:
    id: str
    provider: str
    user: str
    status: Status = Status.PENDING
    token: AccessToken | None = None
    error: str | None = None


class QueueFull(Exception):
    """The backlog is at its limit; the caller should retry later."""


class TokenRequestQueue:
    def __init__(
        self, fetch: FetchToken, worker_count: int, queue_size: int, result_ttl_seconds: float
    ) -> None:
        self._fetch = fetch
        self._worker_count = worker_count
        self._result_ttl = result_ttl_seconds
        self._queue: asyncio.Queue[TokenRequest] = asyncio.Queue(maxsize=queue_size)
        self._requests: dict[str, TokenRequest] = {}
        self._finished: deque[tuple[float, str]] = deque()  # (finished_at, id), oldest first
        self._tasks: list[asyncio.Task[None]] = []

    def start(self) -> None:
        self._tasks = [asyncio.create_task(self._work()) for _ in range(self._worker_count)]
        self._tasks.append(asyncio.create_task(self._expire_results()))

    async def stop(self) -> None:
        for task in self._tasks:
            task.cancel()
        await asyncio.gather(*self._tasks, return_exceptions=True)

    @property
    def is_healthy(self) -> bool:
        return bool(self._tasks) and not any(task.done() for task in self._tasks)

    def submit(self, provider: str, user: str) -> TokenRequest:
        # The ID is the only thing needed to collect the token, so it must be unguessable.
        request = TokenRequest(id=secrets.token_urlsafe(24), provider=provider, user=user)
        try:
            self._queue.put_nowait(request)
        except asyncio.QueueFull:
            raise QueueFull from None
        self._requests[request.id] = request
        return request

    def get(self, request_id: str) -> TokenRequest | None:
        return self._requests.get(request_id)

    async def _work(self) -> None:
        while True:
            request = await self._queue.get()
            await self._fulfill(request)

    async def _fulfill(self, request: TokenRequest) -> None:
        try:
            request.token = await self._fetch_with_retry(request.provider, request.user)
            request.status = Status.DONE
        except OpenBaoError as error:
            request.error = str(error)
            request.status = Status.FAILED
        except Exception as error:
            # A bug must fail this one request, not kill the worker and strand the queue.
            log.error("token request failed unexpectedly: %s", type(error).__name__)
            request.error = "internal error"
            request.status = Status.FAILED
        self._finished.append((time.monotonic(), request.id))

    async def _fetch_with_retry(self, provider: str, user: str) -> AccessToken:
        for delay in RETRY_DELAYS_SECONDS:
            try:
                return await self._fetch(provider, user)
            except OpenBaoUnavailable:
                await asyncio.sleep(delay)
        return await self._fetch(provider, user)

    async def _expire_results(self) -> None:
        """Drop finished requests after the TTL so tokens do not pile up in memory."""
        while True:
            await asyncio.sleep(min(1.0, self._result_ttl))
            cutoff = time.monotonic() - self._result_ttl
            while self._finished and self._finished[0][0] <= cutoff:
                _, request_id = self._finished.popleft()
                self._requests.pop(request_id, None)
