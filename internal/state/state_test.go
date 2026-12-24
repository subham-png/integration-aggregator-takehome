package state

import (
	"testing"
	"testing/synctest"
	"time"
)

func TestStateIsSingleUse(t *testing.T) {
	store := NewStore(time.Minute)
	want := Connection{Provider: "github", User: "alice"}
	value := store.Create(want)
	if got, ok := store.Consume(value); !ok || got != want {
		t.Fatalf("Consume() = %v, %v", got, ok)
	}
	if _, ok := store.Consume(value); ok {
		t.Error("the same state was accepted twice")
	}
}

func TestStateExpires(t *testing.T) {
	// Inside the bubble, time is fake and Sleep returns at once.
	synctest.Test(t, func(t *testing.T) {
		store := NewStore(time.Minute)
		value := store.Create(Connection{Provider: "github", User: "alice"})
		time.Sleep(time.Minute)
		synctest.Wait()
		if len(store.pending) != 0 {
			t.Error("an abandoned state was kept")
		}
		if _, ok := store.Consume(value); ok {
			t.Error("an expired state was accepted")
		}
	})
}
