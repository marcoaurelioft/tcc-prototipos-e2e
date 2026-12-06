package worker

import (
	"context"
	"testing"

	"tcc-prototipos/internal/model"
)

type recordingPublisher struct {
	routingKey string
	message    model.Message
	count      int
}

func (p *recordingPublisher) Publish(_ context.Context, routingKey string, message model.Message) error {
	p.routingKey = routingKey
	p.message = message
	p.count++
	return nil
}

func TestWorkerIgnoresDuplicateDelivery(t *testing.T) {
	publisher := &recordingPublisher{}
	processor := New(Config{
		ServiceName:  "validation",
		Step:         "validation",
		SuccessEvent: model.EventValidationCompleted,
	}, publisher)
	input := model.NewMessage(model.EventPaymentRequested, model.PaymentEvent{ID: "p-1", TraceID: "t-1"})

	if err := processor.Handle(context.Background(), input); err != nil {
		t.Fatalf("first delivery: %v", err)
	}
	if err := processor.Handle(context.Background(), input); err != nil {
		t.Fatalf("duplicate delivery: %v", err)
	}
	if publisher.count != 1 {
		t.Fatalf("expected one publication, got %d", publisher.count)
	}
}

func TestWorkerPublishesConfiguredBusinessEvent(t *testing.T) {
	publisher := &recordingPublisher{}
	processor := New(Config{
		ServiceName:  "validation",
		Step:         "validation",
		SuccessEvent: model.EventValidationCompleted,
		FailureEvent: model.EventPaymentFailed,
	}, publisher)
	input := model.NewMessage(model.EventPaymentRequested, model.PaymentEvent{ID: "p-1", TraceID: "t-1"})

	if err := processor.Handle(context.Background(), input); err != nil {
		t.Fatalf("process message: %v", err)
	}
	if publisher.routingKey != model.EventValidationCompleted {
		t.Fatalf("expected validation event, got %s", publisher.routingKey)
	}
	if publisher.message.Payment.Step != "validation" {
		t.Fatalf("expected validation step, got %s", publisher.message.Payment.Step)
	}
}

func TestWorkerPublishesTerminalFailureWhenConfigured(t *testing.T) {
	publisher := &recordingPublisher{}
	processor := New(Config{
		ServiceName:  "fraud",
		Step:         "fraud",
		SuccessEvent: model.EventFraudCompleted,
		FailureEvent: model.EventPaymentFailed,
		FailRate:     1,
	}, publisher)
	input := model.NewMessage(model.EventValidationCompleted, model.PaymentEvent{ID: "p-1", TraceID: "t-1"})

	if err := processor.Handle(context.Background(), input); err != nil {
		t.Fatalf("process message: %v", err)
	}
	if publisher.message.Type != model.EventPaymentFailed || publisher.message.FailedStep != "fraud" {
		t.Fatalf("unexpected failure: %+v", publisher.message)
	}
}
