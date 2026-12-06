package coordinator

import (
	"context"
	"fmt"
	"time"

	"tcc-prototipos/internal/dedup"
	"tcc-prototipos/internal/model"
)

type Publisher interface {
	Publish(context.Context, string, model.Message) error
}

type Coordinator struct {
	publisher   Publisher
	transitions map[string]string
	failures    map[string]struct{}
	processed   *dedup.Store
}

func New(publisher Publisher, transitions map[string]string, failures []string) *Coordinator {
	failureSet := make(map[string]struct{}, len(failures))
	for _, failure := range failures {
		failureSet[failure] = struct{}{}
	}
	return &Coordinator{
		publisher:   publisher,
		transitions: transitions,
		failures:    failureSet,
		processed:   dedup.New(15 * time.Minute),
	}
}

func (c *Coordinator) Handle(ctx context.Context, message model.Message) error {
	if message.MessageID == "" || message.Payment.ID == "" {
		return fmt.Errorf("invalid coordination message")
	}
	if !c.processed.Begin(message.MessageID) {
		return nil
	}
	committed := false
	defer func() {
		if !committed {
			c.processed.Abort(message.MessageID)
		}
	}()

	var err error
	if _, failed := c.failures[message.Type]; failed {
		failed := message.Next(model.EventPaymentFailed)
		if failed.FailedStep == "" {
			failed.FailedStep = message.Payment.Step
		}
		err = c.publisher.Publish(ctx, failed.Type, failed)
	} else {
		nextType, ok := c.transitions[message.Type]
		if !ok {
			return fmt.Errorf("no transition configured for %q", message.Type)
		}
		next := message.Next(nextType)
		err = c.publisher.Publish(ctx, next.Type, next)
	}
	if err != nil {
		return err
	}
	c.processed.Commit(message.MessageID)
	committed = true
	return nil
}
