package txstore

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestTransactionLifecycleIsTerminalAndReturnsCopies(t *testing.T) {
	store := NewWithTTL(time.Minute)
	started := time.Now().Add(-100 * time.Millisecond)
	created := store.Create("tx-1", "orchestration", "trace-1", started)
	if created.Status != StatusPending {
		t.Fatalf("expected PENDING, got %s", created.Status)
	}

	if _, ok := store.MarkRunning("tx-1"); !ok {
		t.Fatal("expected transaction to move to RUNNING")
	}
	completed, ok := store.Complete("tx-1")
	if !ok {
		t.Fatal("expected transaction to complete")
	}
	if completed.Status != StatusDone || completed.DurationMS < 100 {
		t.Fatalf("unexpected completed transaction: %+v", completed)
	}
	if _, changed := store.Fail("tx-1", "fraud", "late failure"); changed {
		t.Fatal("terminal transaction must not change status")
	}

	copyOne, _ := store.Get("tx-1")
	copyOne.Error = "mutated outside store"
	copyTwo, _ := store.Get("tx-1")
	if copyTwo.Error != "" {
		t.Fatal("Get must return a value copy")
	}
}

func TestStatusHandlerSupportsPaymentPath(t *testing.T) {
	store := New()
	store.Create("tx-2", "hybrid", "trace-2", time.Now())

	request := httptest.NewRequest(http.MethodGet, "/payments/tx-2", nil)
	recorder := httptest.NewRecorder()
	store.StatusHandler().ServeHTTP(recorder, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", recorder.Code)
	}
	var transaction Tx
	if err := json.NewDecoder(recorder.Body).Decode(&transaction); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if transaction.ID != "tx-2" {
		t.Fatalf("expected tx-2, got %s", transaction.ID)
	}
}
