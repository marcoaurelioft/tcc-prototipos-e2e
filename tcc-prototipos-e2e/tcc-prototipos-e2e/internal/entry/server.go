package entry

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"time"

	"tcc-prototipos/internal/httpx"
	"tcc-prototipos/internal/logx"
	"tcc-prototipos/internal/messaging"
	"tcc-prototipos/internal/model"
	"tcc-prototipos/internal/obs"
	"tcc-prototipos/internal/txstore"
	"tcc-prototipos/internal/util"
)

type Config struct {
	ServiceName    string
	Architecture   string
	Addr           string
	StoreTTL       time.Duration
	Bus            messaging.Client
	StartEvent     string
	ResultQueue    string
	ResultBindings []string
	Prefetch       int
	Concurrency    int
}

type App struct {
	config  Config
	store   *txstore.Store
	metrics *obs.Metrics
}

func Run(config Config) {
	app := New(config)
	bindings := config.ResultBindings
	if len(bindings) == 0 {
		bindings = []string{model.EventPaymentCompleted, model.EventPaymentFailed}
	}
	if err := config.Bus.Consume(
		context.Background(),
		config.ResultQueue,
		bindings,
		config.Prefetch,
		config.Concurrency,
		app.HandleResult,
	); err != nil {
		log.Fatalf("start result consumer: %v", err)
	}
	httpx.Serve(config.Addr, app.Handler())
	select {}
}

func New(config Config) *App {
	if config.StartEvent == "" {
		config.StartEvent = model.EventPaymentRequested
	}
	return &App{
		config:  config,
		store:   txstore.NewWithTTL(config.StoreTTL),
		metrics: obs.New(config.ServiceName),
	}
}

func NewHandler(config Config) http.Handler {
	return New(config).Handler()
}

func (a *App) Handler() http.Handler {
	mux := http.NewServeMux()
	httpx.AddHealth(mux)
	mux.Handle("/metrics", a.metrics.Handler())
	mux.Handle("/status", a.store.StatusHandler())
	mux.Handle("/payments/", a.store.StatusHandler())
	mux.HandleFunc("/payments", a.startPayment)
	mux.HandleFunc("/pay", a.startPayment)
	return mux
}

func (a *App) startPayment(w http.ResponseWriter, r *http.Request) {
	const route = "/payments"
	started := time.Now()
	a.metrics.IncInFlight(route)
	defer func() {
		a.metrics.DecInFlight(route)
		a.metrics.ObserveLatency(route, time.Since(started))
	}()

	if r.Method != http.MethodPost {
		a.metrics.IncReq(route, "405")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if a.config.Bus == nil {
		a.metrics.IncReq(route, "503")
		http.Error(w, "message bus not configured", http.StatusServiceUnavailable)
		return
	}

	transactionID := util.RandID(10)
	traceID := util.RandID(12)
	tx := a.store.Create(transactionID, a.config.Architecture, traceID, started)
	tx, _ = a.store.MarkRunning(transactionID)
	payment := model.PaymentEvent{
		ID:           transactionID,
		Architecture: a.config.Architecture,
		Status:       string(txstore.StatusRunning),
		StartedAt:    tx.StartedAt,
		TraceID:      traceID,
		Step:         "entry",
	}
	message := model.NewMessage(a.config.StartEvent, payment)
	if err := a.config.Bus.Publish(r.Context(), message.Type, message); err != nil {
		tx, _ = a.store.Fail(transactionID, "entry", err.Error())
		a.metrics.IncReq(route, "503")
		a.metrics.IncTransaction("FAILED")
		a.metrics.ObserveTransaction(time.Duration(tx.DurationMS * float64(time.Millisecond)))
		logx.Event("transaction_publish_failed", transactionLogFields(payment, tx))
		http.Error(w, "message broker unavailable", http.StatusServiceUnavailable)
		return
	}

	a.metrics.IncReq(route, "202")
	logx.Event("transaction_started", transactionLogFields(payment, tx))
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"id":           transactionID,
		"architecture": a.config.Architecture,
		"status":       string(txstore.StatusRunning),
	})
}

func (a *App) HandleResult(_ context.Context, message model.Message) error {
	var (
		tx      txstore.Tx
		changed bool
	)
	switch message.Type {
	case model.EventPaymentCompleted:
		tx, changed = a.store.Complete(message.Payment.ID)
	case model.EventPaymentFailed:
		failedStep := message.FailedStep
		if failedStep == "" {
			failedStep = message.Payment.Step
		}
		tx, changed = a.store.Fail(message.Payment.ID, failedStep, message.Error)
	default:
		return fmt.Errorf("unsupported result event %q", message.Type)
	}
	if !changed {
		return nil
	}

	a.metrics.IncTransaction(string(tx.Status))
	a.metrics.ObserveTransaction(time.Duration(tx.DurationMS * float64(time.Millisecond)))
	eventName := "transaction_completed"
	if tx.Status == txstore.StatusFailed {
		eventName = "transaction_failed"
	}
	logx.Event(eventName, transactionLogFields(message.Payment, tx))
	return nil
}

func transactionLogFields(event model.PaymentEvent, tx txstore.Tx) map[string]any {
	fields := map[string]any{
		"service":        event.Architecture + "-entry",
		"architecture":   event.Architecture,
		"transaction_id": event.ID,
		"trace_id":       event.TraceID,
		"status":         tx.Status,
	}
	if tx.DurationMS > 0 {
		fields["duration_ms"] = tx.DurationMS
	}
	if tx.FailedStep != "" {
		fields["failed_step"] = tx.FailedStep
	}
	if tx.Error != "" {
		fields["error"] = tx.Error
	}
	return fields
}
