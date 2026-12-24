// Package tokenrequest fetches tokens in the background: a bounded in-memory queue drained
// by worker goroutines.
//
// Every accepted request is fulfilled exactly once. It is sent on a channel once, one worker
// receives it, and the worker always records a final status.
package tokenrequest

import (
	"context"
	"crypto/rand"
	"errors"
	"sync"
	"time"

	"github.com/subham-png/integration-aggregator-takehome/internal/openbao"
)

type Status string

const (
	Pending Status = "pending"
	Done    Status = "done"
	Failed  Status = "failed"
)

// Result is the state of a request. Token is set when Done and Err when Failed.
type Result struct {
	Status Status
	Token  openbao.Token
	Err    error
}

// ErrQueueFull means the backlog is at its limit. The caller should retry later.
var ErrQueueFull = errors.New("too many pending requests")

// How long to wait before each retry when OpenBao is unavailable.
var retryDelays = []time.Duration{200 * time.Millisecond, time.Second}

// FetchFunc gets the current token for a provider and user.
type FetchFunc func(ctx context.Context, provider, user string) (openbao.Token, error)

type job struct {
	id, provider, user string
}

type Queue struct {
	fetch     FetchFunc
	resultTTL time.Duration
	jobs      chan job

	mu      sync.Mutex
	results map[string]Result
}

func NewQueue(fetch FetchFunc, size int, resultTTL time.Duration) *Queue {
	return &Queue{
		fetch:     fetch,
		resultTTL: resultTTL,
		jobs:      make(chan job, size),
		results:   make(map[string]Result),
	}
}

// Run processes requests with the given number of workers until ctx is canceled.
func (q *Queue) Run(ctx context.Context, workers int) {
	var group sync.WaitGroup
	for range workers {
		group.Go(func() {
			for {
				select {
				case <-ctx.Done():
					return
				case j := <-q.jobs:
					q.fulfill(ctx, j)
				}
			}
		})
	}
	group.Wait()
}

// Submit queues a request and returns its ID without waiting for it.
func (q *Queue) Submit(provider, user string) (string, error) {
	// The ID is all it takes to collect the token, so it must be unguessable.
	j := job{id: rand.Text(), provider: provider, user: user}

	// Holding the lock across both steps means no worker can finish the request before it
	// is recorded as pending. The send never blocks.
	q.mu.Lock()
	defer q.mu.Unlock()
	select {
	case q.jobs <- j:
		q.results[j.id] = Result{Status: Pending}
		return j.id, nil
	default:
		return "", ErrQueueFull
	}
}

// Get reports false if the ID is unknown or its result has expired.
func (q *Queue) Get(id string) (Result, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	result, ok := q.results[id]
	return result, ok
}

func (q *Queue) fulfill(ctx context.Context, j job) {
	result := Result{Status: Done}
	result.Token, result.Err = q.fetchWithRetry(ctx, j)
	if result.Err != nil {
		result.Status = Failed
	}
	q.mu.Lock()
	q.results[j.id] = result
	q.mu.Unlock()

	// Forget finished requests, so tokens do not pile up in memory.
	time.AfterFunc(q.resultTTL, func() {
		q.mu.Lock()
		defer q.mu.Unlock()
		delete(q.results, j.id)
	})
}

func (q *Queue) fetchWithRetry(ctx context.Context, j job) (openbao.Token, error) {
	token, err := q.fetch(ctx, j.provider, j.user)
	for _, delay := range retryDelays {
		if !errors.Is(err, openbao.ErrUnavailable) {
			break
		}
		select {
		case <-ctx.Done():
			return token, err
		case <-time.After(delay):
		}
		token, err = q.fetch(ctx, j.provider, j.user)
	}
	return token, err
}
