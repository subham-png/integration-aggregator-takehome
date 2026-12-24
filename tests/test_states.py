from aggregator.states import StateStore


def test_state_is_single_use():
    store = StateStore(ttl_seconds=10)
    state = store.create("github", "alice")
    pending = store.consume(state)
    assert pending is not None
    assert (pending.provider, pending.user) == ("github", "alice")
    assert store.consume(state) is None


def test_state_expires_and_is_cleaned_up():
    now = 0.0
    store = StateStore(ttl_seconds=10, clock=lambda: now)
    expired = store.create("github", "alice")
    now = 10.0
    assert store.consume(expired) is None

    abandoned = store.create("github", "alice")
    now = 20.0
    store.create("github", "bob")
    assert abandoned not in store._pending
