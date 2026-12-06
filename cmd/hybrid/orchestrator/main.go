package main

import (
	"context"
	"log"
	"time"

	"tcc-prototipos/internal/coordinator"
	"tcc-prototipos/internal/entry"
	"tcc-prototipos/internal/messaging"
	"tcc-prototipos/internal/model"
	"tcc-prototipos/internal/util"
)

func main() {
	bus, err := messaging.ConnectFromEnv("tcc.hybrid")
	if err != nil {
		log.Fatalf("connect to RabbitMQ: %v", err)
	}
	prefetch := util.EnvInt("PREFETCH", 128)
	concurrency := util.EnvInt("CONSUMER_CONCURRENCY", 64)

	// Central control ends after the fraud command. Fraud publishes a result
	// event and authorization reacts to it without another orchestrator command.
	flow := coordinator.New(bus, map[string]string{
		model.EventPaymentRequested:    model.CommandValidationRequested,
		model.EventValidationCompleted: model.CommandFraudRequested,
	}, []string{model.EventValidationFailed})
	if err := bus.Consume(
		context.Background(),
		"hybrid.orchestrator",
		[]string{
			model.EventPaymentRequested,
			model.EventValidationCompleted,
			model.EventValidationFailed,
		},
		prefetch,
		concurrency,
		flow.Handle,
	); err != nil {
		log.Fatalf("start hybrid orchestrator consumer: %v", err)
	}

	entry.Run(entry.Config{
		ServiceName:    util.Env("SERVICE_NAME", "hy-orchestrator"),
		Architecture:   "hybrid",
		Addr:           util.Env("HTTP_ADDR", ":8080"),
		StoreTTL:       time.Duration(util.EnvInt("STORE_TTL_MINUTES", 15)) * time.Minute,
		Bus:            bus,
		StartEvent:     model.EventPaymentRequested,
		ResultQueue:    "hybrid.results",
		ResultBindings: []string{model.EventPaymentCompleted, model.EventPaymentFailed},
		Prefetch:       prefetch,
		Concurrency:    concurrency,
	})
}
