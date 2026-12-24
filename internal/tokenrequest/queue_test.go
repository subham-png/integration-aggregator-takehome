package tokenrequest

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/subham-png/integration-aggregator-takehome/internal/openbao"
)

// calls counts fetches per user.
type calls struct {
	mu     sync.Mutex
	byUser map[string]int
}

func (c *calls) add(user string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.byUser == nil {
		c.byUser = make(map[string]int)
	}
	c.byUser[user]++
	return c.byUser[user]
}

// These tests run in synctest bubbles: time is fake, and synctest.Wait returns once every
// goroutine is blocked, so there is nothing to poll for and no real sleeping.

func TestEveryRequestIsFulfilledExactlyOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var fetched calls
		queue := NewQueue(func(_ context.Context, _, user string) (openbao.Token, error) {
			fetched.add(user)
			time.Sleep(time.Millisecond)
			return openbao.Token{AccessToken: "token-" + user}, nil
		}, 1000, time.Hour)
		go queue.Run(t.Context(), 8)

		const total = 500
		ids := make([]string, total)
		var submitters sync.WaitGroup
		for n := range total {
			submitters.Go(func() {
				id, err := queue.Submit("p", strconv.Itoa(n))
				if err != nil {
					t.Error(err)
				}
				ids[n] = id
			})
		}
		submitters.Wait()
		time.Sleep(time.Second)

		for n, id := range ids {
			user := strconv.Itoa(n)
			result, ok := queue.Get(id)
			if !ok || result.Status != Done || result.Token.AccessToken != "token-"+user {
				t.Fatalf("request %d: %v, %v", n, result.Status, ok)
			}
			if fetched.byUser[user] != 1 {
				t.Fatalf("request %d was fetched %d times", n, fetched.byUser[user])
			}
		}
	})
}

func TestRetries(t *testing.T) {
	tests := map[string]struct {
		failures  int
		err       error
		status    Status
		wantCalls int
	}{
		"recovers":        {2, openbao.ErrUnavailable, Done, 3},
		"stays down":      {99, openbao.ErrUnavailable, Failed, 3},
		"rejected":        {99, openbao.ErrRejected, Failed, 1},
		"not connected":   {99, openbao.ErrNotFound, Failed, 1},
		"works first try": {0, nil, Done, 1},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var fetched calls
				queue := NewQueue(func(_ context.Context, _, user string) (openbao.Token, error) {
					if fetched.add(user) <= test.failures {
						return openbao.Token{}, test.err
					}
					return openbao.Token{AccessToken: "t"}, nil
				}, 1, time.Hour)
				go queue.Run(t.Context(), 1)
				id, _ := queue.Submit("p", "u")
				time.Sleep(time.Minute)

				result, _ := queue.Get(id)
				if result.Status != test.status || fetched.byUser["u"] != test.wantCalls {
					t.Errorf("status %s after %d calls", result.Status, fetched.byUser["u"])
				}
				if test.status == Failed && !errors.Is(result.Err, test.err) {
					t.Errorf("err = %v, want %v", result.Err, test.err)
				}
			})
		})
	}
}

func TestFullQueueRefusesInsteadOfDropping(t *testing.T) {
	queue := NewQueue(nil, 1, time.Hour) // no workers, so nothing drains it
	accepted, err := queue.Submit("p", "u")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := queue.Submit("p", "u"); !errors.Is(err, ErrQueueFull) {
		t.Errorf("err = %v, want ErrQueueFull", err)
	}
	if result, ok := queue.Get(accepted); !ok || result.Status != Pending {
		t.Error("the accepted request was lost")
	}
}

func TestOnlyFinishedResultsExpire(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		queue := NewQueue(func(ctx context.Context, _, user string) (openbao.Token, error) {
			if user == "slow" {
				<-ctx.Done()
			}
			return openbao.Token{}, nil
		}, 2, time.Minute)
		go queue.Run(t.Context(), 2)
		fast, _ := queue.Submit("p", "fast")
		slow, _ := queue.Submit("p", "slow")

		time.Sleep(59 * time.Second)
		if _, ok := queue.Get(fast); !ok {
			t.Error("the result expired early")
		}
		time.Sleep(2 * time.Second)
		if _, ok := queue.Get(fast); ok {
			t.Error("the result was kept past its TTL")
		}
		if _, ok := queue.Get(slow); !ok {
			t.Error("a pending request was dropped")
		}
	})
}
