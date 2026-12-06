package txstore

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"
)

type Status string

const (
	StatusPending Status = "PENDING"
	StatusRunning Status = "RUNNING"
	StatusDone    Status = "DONE"
	StatusFailed  Status = "FAILED"
)

type Tx struct {
	ID           string     `json:"id"`
	Architecture string     `json:"architecture"`
	TraceID      string     `json:"trace_id"`
	Status       Status     `json:"status"`
	Error        string     `json:"error,omitempty"`
	FailedStep   string     `json:"failed_step,omitempty"`
	StartedAt    time.Time  `json:"started_at"`
	CompletedAt  *time.Time `json:"completed_at,omitempty"`
	UpdatedAt    time.Time  `json:"updated_at"`
	DurationMS   float64    `json:"duration_ms,omitempty"`
}

type Store struct {
	mu          sync.RWMutex
	txs         map[string]Tx
	ttl         time.Duration
	lastCleanup time.Time
}

func New() *Store {
	return NewWithTTL(15 * time.Minute)
}

func NewWithTTL(ttl time.Duration) *Store {
	if ttl <= 0 {
		ttl = 15 * time.Minute
	}
	return &Store{
		txs:         make(map[string]Tx),
		ttl:         ttl,
		lastCleanup: time.Now(),
	}
}

func (s *Store) Create(id, architecture, traceID string, startedAt time.Time) Tx {
	if startedAt.IsZero() {
		startedAt = time.Now()
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.cleanupLocked(startedAt)

	tx := Tx{
		ID:           id,
		Architecture: architecture,
		TraceID:      traceID,
		Status:       StatusPending,
		StartedAt:    startedAt,
		UpdatedAt:    startedAt,
	}
	s.txs[id] = tx
	return tx
}

func (s *Store) MarkRunning(id string) (Tx, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, ok := s.txs[id]
	if !ok || isTerminal(tx.Status) {
		return Tx{}, false
	}
	tx.Status = StatusRunning
	tx.UpdatedAt = time.Now()
	s.txs[id] = tx
	return tx, true
}

func (s *Store) Complete(id string) (Tx, bool) {
	return s.finish(id, StatusDone, "", "")
}

func (s *Store) Fail(id, failedStep, errMsg string) (Tx, bool) {
	return s.finish(id, StatusFailed, failedStep, errMsg)
}

func (s *Store) finish(id string, status Status, failedStep, errMsg string) (Tx, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, ok := s.txs[id]
	if !ok || isTerminal(tx.Status) {
		return Tx{}, false
	}

	now := time.Now()
	tx.Status = status
	tx.Error = errMsg
	tx.FailedStep = failedStep
	tx.CompletedAt = &now
	tx.UpdatedAt = now
	tx.DurationMS = float64(now.Sub(tx.StartedAt).Microseconds()) / 1000
	s.txs[id] = tx
	return tx, true
}

func (s *Store) Get(id string) (Tx, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	tx, ok := s.txs[id]
	return tx, ok
}

func (s *Store) Count() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.txs)
}

func (s *Store) StatusHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		id := r.URL.Query().Get("id")
		if id == "" {
			id = strings.TrimPrefix(r.URL.Path, "/payments/")
		}
		if id == "" || strings.Contains(id, "/") {
			http.Error(w, "missing or invalid id", http.StatusBadRequest)
			return
		}

		tx, ok := s.Get(id)
		if !ok {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(tx)
	}
}

func (s *Store) Handler() http.HandlerFunc {
	return s.StatusHandler()
}

func (s *Store) cleanupLocked(now time.Time) {
	if now.Sub(s.lastCleanup) < time.Minute {
		return
	}
	cutoff := now.Add(-s.ttl)
	for id, tx := range s.txs {
		if tx.UpdatedAt.Before(cutoff) {
			delete(s.txs, id)
		}
	}
	s.lastCleanup = now
}

func isTerminal(status Status) bool {
	return status == StatusDone || status == StatusFailed
}
