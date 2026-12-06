package entry

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"tcc-prototipos/internal/messaging"
	"tcc-prototipos/internal/model"
	"tcc-prototipos/internal/txstore"
)

type fakeBus struct {
	mu        sync.Mutex
	published []model.Message
}

func (f *fakeBus) Publish(_ context.Context, _ string, message model.Message) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.published = append(f.published, message)
	return nil
}

func (f *fakeBus) Consume(
	context.Context,
	string,
	[]string,
	int,
	int,
	messaging.Handler,
) error {
	return nil
}

func (f *fakeBus) lastPublished() model.Message {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.published[len(f.published)-1]
}

func TestCommonPaymentContractRecordsAsynchronousResult(t *testing.T) {
	bus := &fakeBus{}
	app := New(Config{
		ServiceName:  "test-entry",
		Architecture: "test",
		StoreTTL:     time.Minute,
		Bus:          bus,
		StartEvent:   model.EventPaymentRequested,
	})
	server := httptest.NewServer(app.Handler())
	defer server.Close()

	response, err := http.Post(server.URL+"/payments", "application/json", bytes.NewReader([]byte(`{}`)))
	if err != nil {
		t.Fatalf("POST /payments: %v", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusAccepted {
		t.Fatalf("expected 202, got %d", response.StatusCode)
	}
	var accepted map[string]string
	_ = json.NewDecoder(response.Body).Decode(&accepted)

	published := bus.lastPublished()
	if published.Type != model.EventPaymentRequested || published.Payment.ID != accepted["id"] {
		t.Fatalf("unexpected initial message: %+v", published)
	}
	time.Sleep(5 * time.Millisecond)
	completed := published.Next(model.EventPaymentCompleted)
	if err := app.HandleResult(context.Background(), completed); err != nil {
		t.Fatalf("handle result: %v", err)
	}

	statusResponse, err := http.Get(server.URL + "/payments/" + accepted["id"])
	if err != nil {
		t.Fatalf("GET status: %v", err)
	}
	defer statusResponse.Body.Close()
	var transaction txstore.Tx
	_ = json.NewDecoder(statusResponse.Body).Decode(&transaction)
	if transaction.Status != txstore.StatusDone {
		t.Fatalf("expected DONE, got %s", transaction.Status)
	}
	if transaction.DurationMS < 5 {
		t.Fatalf("expected server duration >= 5ms, got %f", transaction.DurationMS)
	}
}
