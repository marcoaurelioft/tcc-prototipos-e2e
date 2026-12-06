package coordinator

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

func TestCoordinatorIgnoresDuplicateDelivery(t *testing.T) {
	publisher := &recordingPublisher{}
	flow := New(publisher, map[string]string{
		model.EventPaymentRequested: model.CommandValidationRequested,
	}, nil)
	input := model.NewMessage(model.EventPaymentRequested, model.PaymentEvent{ID: "p-1"})

	if err := flow.Handle(context.Background(), input); err != nil {
		t.Fatalf("first delivery: %v", err)
	}
	if err := flow.Handle(context.Background(), input); err != nil {
		t.Fatalf("duplicate delivery: %v", err)
	}
	if publisher.count != 1 {
		t.Fatalf("expected one publication, got %d", publisher.count)
	}
}

func TestCoordinatorOwnsConfiguredTransition(t *testing.T) {
	publisher := &recordingPublisher{}
	flow := New(publisher, map[string]string{
		model.EventValidationCompleted: model.CommandFraudRequested,
	}, []string{model.EventValidationFailed})

	input := model.NewMessage(model.EventValidationCompleted, model.PaymentEvent{ID: "p-1"})
	if err := flow.Handle(context.Background(), input); err != nil {
		t.Fatalf("handle transition: %v", err)
	}
	if publisher.routingKey != model.CommandFraudRequested {
		t.Fatalf("expected fraud command, got %s", publisher.routingKey)
	}
}

func TestCoordinatorConvertsStepFailureToTerminalEvent(t *testing.T) {
	publisher := &recordingPublisher{}
	flow := New(publisher, nil, []string{model.EventValidationFailed})
	input := model.NewMessage(model.EventValidationFailed, model.PaymentEvent{ID: "p-1", Step: "validation"})
	input.FailedStep = "validation"
	input.Error = "rejected"

	if err := flow.Handle(context.Background(), input); err != nil {
		t.Fatalf("handle failure: %v", err)
	}
	if publisher.message.Type != model.EventPaymentFailed || publisher.message.Error != "rejected" {
		t.Fatalf("unexpected terminal failure: %+v", publisher.message)
	}
}
