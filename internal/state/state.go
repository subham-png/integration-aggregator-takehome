// Package state issues OAuth state values: random, single use and short lived.
package state

import (
	"crypto/rand"
	"sync"
	"time"
)

// Connection is what a state value stands for.
type Connection struct {
	Provider string
	User     string
}

type Store struct {
	ttl     time.Duration
	mu      sync.Mutex
	pending map[string]Connection
}

func NewStore(ttl time.Duration) *Store {
	return &Store{ttl: ttl, pending: make(map[string]Connection)}
}

func (s *Store) Create(c Connection) string {
	value := rand.Text()
	s.mu.Lock()
	s.pending[value] = c
	s.mu.Unlock()
	time.AfterFunc(s.ttl, func() { s.Consume(value) })
	return value
}

// Consume returns the connection for a state value and forgets it, so a replay finds
// nothing.
func (s *Store) Consume(value string) (Connection, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.pending[value]
	delete(s.pending, value)
	return c, ok
}
