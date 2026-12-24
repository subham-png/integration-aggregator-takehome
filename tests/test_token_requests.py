import asyncio
from collections import Counter

import pytest

from aggregator import token_requests
from aggregator.openbao import AccessToken, OpenBaoRejected, OpenBaoUnavailable
from aggregator.token_requests import QueueFull, Status, TokenRequestQueue

TOKEN = AccessToken(value="t", type="Bearer", expires_at=None)


def make_queue(fetch, workers=4, size=1000, ttl=60.0) -> TokenRequestQueue:
    return TokenRequestQueue(fetch, workers, size, ttl)


async def wait_until_finished(queue: TokenRequestQueue, ids: list[str]) -> None:
    async with asyncio.timeout(5):
        while any(queue.get(i).status is Status.PENDING for i in ids):  # noqa: ASYNC110
            await asyncio.sleep(0.005)


@pytest.fixture(autouse=True)
def fast_retries(monkeypatch):
    monkeypatch.setattr(token_requests, "RETRY_DELAYS_SECONDS", (0.001, 0.001))


async def test_every_request_is_fulfilled_exactly_once():
    fetched = Counter()

    async def fetch(_, user):
        fetched[user] += 1
        await asyncio.sleep(0.001)
        return TOKEN

    queue = make_queue(fetch, workers=8)
    ids = [queue.submit("p", f"user-{n}").id for n in range(300)]
    queue.start()
    await wait_until_finished(queue, ids)
    await queue.stop()
    assert all(queue.get(i).status is Status.DONE for i in ids)
    assert len(fetched) == 300
    assert set(fetched.values()) == {1}


async def test_unavailable_is_retried_but_rejected_is_not():
    calls = Counter()

    async def fetch(_, user):
        calls[user] += 1
        if user == "rejected":
            raise OpenBaoRejected("no")
        if calls[user] < 3:
            raise OpenBaoUnavailable("down")
        return TOKEN

    queue = make_queue(fetch)
    queue.start()
    flaky, rejected = queue.submit("p", "flaky"), queue.submit("p", "rejected")
    await wait_until_finished(queue, [flaky.id, rejected.id])
    await queue.stop()
    assert (flaky.status, calls["flaky"]) == (Status.DONE, 3)
    assert (rejected.status, calls["rejected"]) == (Status.FAILED, 1)


async def test_an_unexpected_error_does_not_kill_the_worker():
    async def fetch(_, user):
        if user == "bug":
            raise KeyError("secret detail")
        return TOKEN

    queue = make_queue(fetch, workers=1)
    queue.start()
    broken, fine = queue.submit("p", "bug"), queue.submit("p", "ok")
    await wait_until_finished(queue, [broken.id, fine.id])
    assert queue.is_healthy
    await queue.stop()
    assert (broken.status, broken.error) == (Status.FAILED, "internal error")
    assert fine.status is Status.DONE


async def test_full_queue_refuses_instead_of_dropping():
    queue = make_queue(None, size=2)  # not started, so nothing drains it
    accepted = [queue.submit("p", "u").id for _ in range(2)]
    with pytest.raises(QueueFull):
        queue.submit("p", "u")
    assert all(queue.get(i) is not None for i in accepted)


async def test_finished_results_expire_and_pending_ones_do_not():
    release = asyncio.Event()

    async def fetch(_, user):
        if user == "slow":
            await release.wait()
        return TOKEN

    queue = make_queue(fetch, ttl=0.05)
    queue.start()
    fast, slow = queue.submit("p", "fast"), queue.submit("p", "slow")
    await asyncio.sleep(0.3)
    assert queue.get(fast.id) is None
    assert queue.get(slow.id) is slow
    release.set()
    await queue.stop()


def test_token_value_is_hidden_from_repr():
    assert "hunter2" not in repr(AccessToken(value="hunter2", type="Bearer", expires_at=None))
