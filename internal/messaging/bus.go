package messaging

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"

	"tcc-prototipos/internal/model"
)

type Handler func(context.Context, model.Message) error

type Client interface {
	Publish(context.Context, string, model.Message) error
	Consume(context.Context, string, []string, int, int, Handler) error
}

type publisherSession struct {
	channel       *amqp.Channel
	confirmations <-chan amqp.Confirmation
	returns       <-chan amqp.Return
}

type Bus struct {
	connection         *amqp.Connection
	exchange           string
	deadLetterExchange string
	publishers         chan *publisherSession
	publishTimeout     time.Duration
}

func ConnectWithRetry(
	ctx context.Context,
	url,
	exchange string,
	retryInterval time.Duration,
	publisherChannels int,
) (*Bus, error) {
	if retryInterval <= 0 {
		retryInterval = time.Second
	}
	var lastErr error
	for {
		bus, err := connect(url, exchange, publisherChannels)
		if err == nil {
			return bus, nil
		}
		lastErr = err
		log.Printf("waiting for RabbitMQ: %v", err)

		timer := time.NewTimer(retryInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, fmt.Errorf("connect to RabbitMQ: %w: %v", ctx.Err(), lastErr)
		case <-timer.C:
		}
	}
}

func connect(url, exchange string, publisherChannels int) (*Bus, error) {
	if publisherChannels <= 0 {
		publisherChannels = 1
	}
	connection, err := amqp.Dial(url)
	if err != nil {
		return nil, err
	}
	setup, err := connection.Channel()
	if err != nil {
		_ = connection.Close()
		return nil, err
	}
	if err := setup.ExchangeDeclare(exchange, "topic", true, false, false, false, nil); err != nil {
		_ = setup.Close()
		_ = connection.Close()
		return nil, err
	}
	deadLetterExchange := exchange + ".dead-letter"
	if err := setup.ExchangeDeclare(deadLetterExchange, "direct", true, false, false, false, nil); err != nil {
		_ = setup.Close()
		_ = connection.Close()
		return nil, err
	}
	_ = setup.Close()

	bus := &Bus{
		connection:         connection,
		exchange:           exchange,
		deadLetterExchange: deadLetterExchange,
		publishers:         make(chan *publisherSession, publisherChannels),
		publishTimeout:     5 * time.Second,
	}
	for index := 0; index < publisherChannels; index++ {
		session, err := bus.newPublisherSession()
		if err != nil {
			_ = bus.Close()
			return nil, err
		}
		bus.publishers <- session
	}
	return bus, nil
}

func (b *Bus) Close() error {
	if b.connection != nil {
		return b.connection.Close()
	}
	return nil
}

func (b *Bus) newPublisherSession() (*publisherSession, error) {
	channel, err := b.connection.Channel()
	if err != nil {
		return nil, err
	}
	if err := channel.Confirm(false); err != nil {
		_ = channel.Close()
		return nil, err
	}
	return &publisherSession{
		channel:       channel,
		confirmations: channel.NotifyPublish(make(chan amqp.Confirmation, 1)),
		returns:       channel.NotifyReturn(make(chan amqp.Return, 1)),
	}, nil
}

func (b *Bus) releasePublisher(session *publisherSession, healthy bool) {
	if healthy {
		b.publishers <- session
		return
	}
	_ = session.channel.Close()
	replacement, err := b.newPublisherSession()
	if err != nil {
		log.Printf("replace publisher channel: %v", err)
		return
	}
	b.publishers <- replacement
}

func (b *Bus) Publish(ctx context.Context, routingKey string, message model.Message) error {
	payload, err := json.Marshal(message)
	if err != nil {
		return fmt.Errorf("encode message: %w", err)
	}

	publishCtx, cancel := context.WithTimeout(ctx, b.publishTimeout)
	defer cancel()
	var session *publisherSession
	select {
	case session = <-b.publishers:
	case <-publishCtx.Done():
		return fmt.Errorf("acquire publisher for %s: %w", routingKey, publishCtx.Err())
	}
	healthy := false
	defer func() { b.releasePublisher(session, healthy) }()

	if err := session.channel.PublishWithContext(publishCtx, b.exchange, routingKey, true, false, amqp.Publishing{
		Headers: amqp.Table{
			"schema_version": message.SchemaVersion,
			"causation_id":   message.CausationID,
			"attempt":        message.Attempt,
		},
		ContentType:   "application/json",
		DeliveryMode:  amqp.Persistent,
		CorrelationId: message.CorrelationID,
		MessageId:     message.MessageID,
		Type:          message.Type,
		Timestamp:     message.CreatedAt,
		Body:          payload,
	}); err != nil {
		return fmt.Errorf("publish %s: %w", routingKey, err)
	}

	for {
		select {
		case returned, ok := <-session.returns:
			if !ok {
				return errors.New("publisher return channel closed")
			}
			return fmt.Errorf("unroutable message %s: %s", routingKey, returned.ReplyText)
		case confirmation, ok := <-session.confirmations:
			if !ok {
				return errors.New("publisher confirmation channel closed")
			}
			if !confirmation.Ack {
				return fmt.Errorf("broker rejected message %s", routingKey)
			}
			// RabbitMQ emits basic.return before basic.ack for an unroutable
			// mandatory publication. Check the return channel once more because
			// both notifications may already be ready.
			select {
			case returned := <-session.returns:
				return fmt.Errorf("unroutable message %s: %s", routingKey, returned.ReplyText)
			default:
				healthy = true
				return nil
			}
		case <-publishCtx.Done():
			return fmt.Errorf("confirm message %s: %w", routingKey, publishCtx.Err())
		}
	}
}

func (b *Bus) Consume(
	ctx context.Context,
	queue string,
	bindings []string,
	prefetch,
	concurrency int,
	handler Handler,
) error {
	if queue == "" || len(bindings) == 0 || handler == nil {
		return errors.New("queue, bindings and handler are required")
	}
	if concurrency <= 0 {
		concurrency = 1
	}
	if prefetch <= 0 {
		prefetch = concurrency * 2
	}

	channel, err := b.connection.Channel()
	if err != nil {
		return err
	}
	deadQueue := queue + ".dead"
	if _, err := channel.QueueDeclare(deadQueue, true, false, false, false, nil); err != nil {
		_ = channel.Close()
		return err
	}
	if err := channel.QueueBind(deadQueue, deadQueue, b.deadLetterExchange, false, nil); err != nil {
		_ = channel.Close()
		return err
	}
	queueArguments := amqp.Table{
		"x-dead-letter-exchange":    b.deadLetterExchange,
		"x-dead-letter-routing-key": deadQueue,
	}
	if _, err := channel.QueueDeclare(queue, true, false, false, false, queueArguments); err != nil {
		_ = channel.Close()
		return err
	}
	for _, binding := range bindings {
		if err := channel.QueueBind(queue, binding, b.exchange, false, nil); err != nil {
			_ = channel.Close()
			return err
		}
	}
	if err := channel.Qos(prefetch, 0, false); err != nil {
		_ = channel.Close()
		return err
	}
	deliveries, err := channel.Consume(queue, "", false, false, false, false, nil)
	if err != nil {
		_ = channel.Close()
		return err
	}

	for worker := 0; worker < concurrency; worker++ {
		go func() {
			for {
				select {
				case <-ctx.Done():
					return
				case delivery, ok := <-deliveries:
					if !ok {
						return
					}
					var message model.Message
					if err := json.Unmarshal(delivery.Body, &message); err != nil {
						log.Printf("discarding invalid message from %s: %v", queue, err)
						_ = delivery.Nack(false, false)
						continue
					}
					message.Attempt = 1
					if delivery.Redelivered {
						message.Attempt = 2
					}
					if err := handler(ctx, message); err != nil {
						log.Printf("message handler failed on %s: %v", queue, err)
						// One uniform technical retry. A second failure is dead-lettered
						// so a poison message cannot spin indefinitely.
						requeue := !delivery.Redelivered
						if nackErr := delivery.Nack(false, requeue); nackErr != nil {
							log.Printf("nack failed on %s: %v", queue, nackErr)
						}
						if !requeue {
							log.Printf("message %s dead-lettered from %s", message.MessageID, queue)
						}
						continue
					}
					if err := delivery.Ack(false); err != nil {
						log.Printf("ack failed on %s: %v", queue, err)
					}
				}
			}
		}()
	}
	return nil
}
