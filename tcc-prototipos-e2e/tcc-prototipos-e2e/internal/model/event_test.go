package model

import "testing"

func TestNextPreservesCorrelationAndCreatesStableCausation(t *testing.T) {
	initial := NewMessage(EventPaymentRequested, PaymentEvent{ID: "payment-1"})
	first := initial.Next(EventValidationCompleted)
	second := initial.Next(EventValidationCompleted)

	if first.MessageID != second.MessageID {
		t.Fatalf("retry must produce stable ID: %q != %q", first.MessageID, second.MessageID)
	}
	if first.CausationID != initial.MessageID {
		t.Fatalf("expected causation %q, got %q", initial.MessageID, first.CausationID)
	}
	if first.CorrelationID != "payment-1" {
		t.Fatalf("expected payment correlation, got %q", first.CorrelationID)
	}
	if first.SchemaVersion != 1 || first.CreatedAt.IsZero() {
		t.Fatalf("missing envelope metadata: %+v", first)
	}
}
