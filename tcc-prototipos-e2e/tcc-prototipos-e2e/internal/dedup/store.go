package dedup

import (
	"sync"
	"time"
)

type state struct {
	completed bool
	updatedAt time.Time
}

// Store is a bounded in-memory inbox used to make prototype consumers
// idempotent during at-least-once delivery. It intentionally does not claim
// durability across process restarts; restart recovery is outside the
// experiment's scope.
type Store struct {
	mu          sync.Mutex
	entries     map[string]state
	ttl         time.Duration
	lastCleanup time.Time
}

func New(ttl time.Duration) *Store {
	if ttl <= 0 {
		ttl = 15 * time.Minute
	}
	now := time.Now()
	return &Store{
		entries:     make(map[string]state),
		ttl:         ttl,
		lastCleanup: now,
	}
}

// Begin reserves a message for processing. False means the same message is
// already being processed or has completed and therefore must be acknowledged
// without executing its business effect again.
func (s *Store) Begin(messageID string) bool {
	if messageID == "" {
		return false
	}
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cleanupLocked(now)
	if _, exists := s.entries[messageID]; exists {
		return false
	}
	s.entries[messageID] = state{updatedAt: now}
	return true
}

func (s *Store) Commit(messageID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if entry, exists := s.entries[messageID]; exists {
		entry.completed = true
		entry.updatedAt = time.Now()
		s.entries[messageID] = entry
	}
}

// Abort releases a failed reservation so RabbitMQ redelivery can retry it.
func (s *Store) Abort(messageID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if entry, exists := s.entries[messageID]; exists && !entry.completed {
		delete(s.entries, messageID)
	}
}

func (s *Store) cleanupLocked(now time.Time) {
	if now.Sub(s.lastCleanup) < time.Minute {
		return
	}
	cutoff := now.Add(-s.ttl)
	for id, entry := range s.entries {
		if entry.updatedAt.Before(cutoff) {
			delete(s.entries, id)
		}
	}
	s.lastCleanup = now
}
