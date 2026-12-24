"""Application factory: wires the pieces together and owns their lifetime."""

import logging
import time
from collections.abc import AsyncIterator, Awaitable, Callable
from contextlib import asynccontextmanager

import httpx
from fastapi import FastAPI, Request, Response
from fastapi.exceptions import RequestValidationError
from fastapi.responses import JSONResponse

from .api import Services, router
from .config import Settings
from .openbao import CredentialNotFound, OpenBaoClient, OpenBaoError, OpenBaoRejected
from .providers import ProviderRegistry
from .states import StateStore
from .token_requests import TokenRequestQueue

log = logging.getLogger("aggregator.access")


def create_app(
    settings: Settings | None = None, transport: httpx.AsyncBaseTransport | None = None
) -> FastAPI:
    settings = settings or Settings.from_env()
    configure_logging()

    @asynccontextmanager
    async def lifespan(app: FastAPI) -> AsyncIterator[None]:
        openbao = OpenBaoClient(settings, transport)
        token_requests = TokenRequestQueue(
            fetch=openbao.read_token,
            worker_count=settings.worker_count,
            queue_size=settings.queue_size,
            result_ttl_seconds=settings.result_ttl_seconds,
        )
        app.state.services = Services(
            redirect_url=settings.redirect_url,
            openbao=openbao,
            providers=ProviderRegistry(),
            states=StateStore(settings.state_ttl_seconds),
            token_requests=token_requests,
        )
        token_requests.start()
        yield
        await token_requests.stop()
        await openbao.close()

    # Interactive docs are off: /docs and /redoc would also shadow provider names.
    app = FastAPI(title="Integration Aggregator", lifespan=lifespan, docs_url=None, redoc_url=None)
    app.middleware("http")(log_and_forbid_caching)
    app.add_exception_handler(RequestValidationError, handle_validation_error)
    app.add_exception_handler(OpenBaoError, handle_openbao_error)
    app.include_router(router)
    return app


def configure_logging() -> None:
    logging.basicConfig(level=logging.INFO, format="%(asctime)s %(levelname)s %(name)s %(message)s")
    logging.getLogger("httpx").setLevel(logging.WARNING)


async def log_and_forbid_caching(
    request: Request, call_next: Callable[[Request], Awaitable[Response]]
) -> Response:
    """Replaces uvicorn's access log, which would print `code` and `state` from /callback.

    Logs the route template and not the URL, because a request ID is enough to collect a token.
    """
    start = time.perf_counter()
    response = await call_next(request)
    route = getattr(request.scope.get("route"), "path", "(no route)")
    if route not in ("/healthz", "/readyz"):
        elapsed_ms = (time.perf_counter() - start) * 1000
        log.info("%s %s %d %.1fms", request.method, route, response.status_code, elapsed_ms)
    response.headers["Cache-Control"] = "no-store"
    return response


async def handle_validation_error(_: Request, error: Exception) -> JSONResponse:
    """FastAPI's default 422 echoes the rejected input, which may hold a client secret."""
    assert isinstance(error, RequestValidationError)
    problems = [{"field": item["loc"][-1], "message": item["msg"]} for item in error.errors()]
    return JSONResponse({"detail": problems}, status_code=422)


async def handle_openbao_error(_: Request, error: Exception) -> JSONResponse:
    if isinstance(error, OpenBaoRejected):
        status = 400
    elif isinstance(error, CredentialNotFound):
        status = 404
    else:
        status = 503
    return JSONResponse({"detail": str(error)}, status_code=status)
