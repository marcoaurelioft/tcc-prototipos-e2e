package worker

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"tcc-prototipos/internal/dedup"
	"tcc-prototipos/internal/httpx"
	"tcc-prototipos/internal/logx"
	"tcc-prototipos/internal/messaging"
	"tcc-prototipos/internal/model"
	"tcc-prototipos/internal/obs"
	"tcc-prototipos/internal/util"
)

type Publisher interface {
	Publish(context.Context, string, model.Message) error
}

type Config struct {
	ServiceName  string
	Step         string
	Queue        string
	Bindings     []string
	SuccessEvent string
	FailureEvent string
	SleepMS      int
	FailRate     float64
	Prefetch     int
	Concurrency  int
}

type Processor struct {
	config    Config
	publisher Publisher
	metrics   *obs.Metrics
	processed *dedup.Store
}

func RunFromEnv(defaultStep string) {
	config := Config{
		ServiceName:  util.Env("SERVICE_NAME", defaultStep),
		Step:         util.Env("STEP", defaultStep),
		Queue:        util.Env("QUEUE", defaultStep),
		Bindings:     splitBindings(util.Env("INPUT_EVENT", "")),
		SuccessEvent: util.Env("SUCCESS_EVENT", ""),
		FailureEvent: util.Env("FAILURE_EVENT", model.EventPaymentFailed),
		SleepMS:      util.EnvInt("SLEEP_MS", 20),
		FailRate:     util.EnvFloat("FAIL_RATE", 0),
		Prefetch:     util.EnvInt("PREFETCH", 128),
		Concurrency:  util.EnvInt("CONSUMER_CONCURRENCY", 64),
	}
	bus, err := messaging.ConnectFromEnv("tcc." + defaultStep)
	if err != nil {
		log.Fatalf("connect to RabbitMQ: %v", err)
	}
	processor := New(config, bus)
	if err := bus.Consume(
		context.Background(),
		config.Queue,
		config.Bindings,
		config.Prefetch,
		config.Concurrency,
		processor.Handle,
	); err != nil {
		log.Fatalf("start %s consumer: %v", config.Step, err)
	}

	mux := http.NewServeMux()
	httpx.AddHealth(mux)
	mux.Handle("/metrics", processor.metrics.Handler())
	httpx.Serve(util.Env("HTTP_ADDR", ":8080"), mux)
	select {}
}

func New(config Config, publisher Publisher) *Processor {
	return &Processor{
		config:    config,
		publisher: publisher,
		metrics:   obs.New(config.ServiceName),
		processed: dedup.New(15 * time.Minute),
	}
}

func (p *Processor) Handle(ctx context.Context, message model.Message) error {
	started := time.Now()
	const route = "message"
	p.metrics.IncInFlight(route)
	defer func() {
		p.metrics.DecInFlight(route)
		p.metrics.ObserveLatency(route, time.Since(started))
	}()

	if message.MessageID == "" || message.Payment.ID == "" || message.Payment.TraceID == "" {
		p.metrics.IncErr(route, "invalid_event")
		return fmt.Errorf("invalid payment message")
	}
	if !p.processed.Begin(message.MessageID) {
		p.metrics.IncReq(route, "DUPLICATE")
		return nil
	}
	committed := false
	defer func() {
		if !committed {
			p.processed.Abort(message.MessageID)
		}
	}()

	queueWait := time.Duration(0)
	if !message.CreatedAt.IsZero() {
		queueWait = time.Since(message.CreatedAt)
		if queueWait < 0 {
			queueWait = 0
		}
		p.metrics.ObserveQueueWait(queueWait)
	}

	util.SleepMS(p.config.SleepMS)
	message.Payment.Step = p.config.Step
	if util.ShouldFail(p.config.FailRate) {
		message.Payment.Status = strings.ToUpper(p.config.Step) + "_FAILED"
		failed := message.Next(p.config.FailureEvent)
		failed.FailedStep = p.config.Step
		failed.Error = "simulated failure"
		if err := p.publisher.Publish(ctx, failed.Type, failed); err != nil {
			p.metrics.IncErr(route, "publish_failure")
			return err
		}
		p.metrics.IncErr(route, "simulated")
		p.metrics.IncReq(route, "FAILED")
		p.processed.Commit(message.MessageID)
		committed = true
		logx.Event("step_failed", p.logFields(failed, started, queueWait))
		return nil
	}

	message.Payment.Status = strings.ToUpper(p.config.Step) + "_COMPLETED"
	completed := message.Next(p.config.SuccessEvent)
	if err := p.publisher.Publish(ctx, completed.Type, completed); err != nil {
		p.metrics.IncErr(route, "publish_success")
		return err
	}
	p.metrics.IncReq(route, "COMPLETED")
	p.processed.Commit(message.MessageID)
	committed = true
	logx.Event("step_completed", p.logFields(completed, started, queueWait))
	return nil
}

func (p *Processor) logFields(message model.Message, started time.Time, queueWait time.Duration) map[string]any {
	fields := map[string]any{
		"service":        p.config.ServiceName,
		"architecture":   message.Payment.Architecture,
		"transaction_id": message.Payment.ID,
		"trace_id":       message.Payment.TraceID,
		"step":           p.config.Step,
		"message_type":   message.Type,
		"message_id":     message.MessageID,
		"causation_id":   message.CausationID,
		"attempt":        message.Attempt,
		"queue_wait_ms":  float64(queueWait.Microseconds()) / 1000,
		"duration_ms":    float64(time.Since(started).Microseconds()) / 1000,
	}
	if message.Error != "" {
		fields["error"] = message.Error
	}
	return fields
}

func splitBindings(value string) []string {
	var bindings []string
	for _, binding := range strings.Split(value, ",") {
		if binding = strings.TrimSpace(binding); binding != "" {
			bindings = append(bindings, binding)
		}
	}
	return bindings
}
