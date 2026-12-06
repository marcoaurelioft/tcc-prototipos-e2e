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
	bus, err := messaging.ConnectFromEnv("tcc.orchestration")
	if err != nil {
		log.Fatalf("connect to RabbitMQ: %v", err)
	}
	prefetch := util.EnvInt("PREFETCH", 128)
	concurrency := util.EnvInt("CONSUMER_CONCURRENCY", 64)

	// The complete sequence is defined here and nowhere else. Workers only
	// execute commands and report their outcomes.
	flow := coordinator.New(bus, map[string]string{
		model.EventPaymentRequested:       model.CommandValidationRequested,
		model.EventValidationCompleted:    model.CommandFraudRequested,
		model.EventFraudCompleted:         model.CommandAuthorizationRequested,
		model.EventAuthorizationCompleted: model.EventPaymentCompleted,
	}, []string{
		model.EventValidationFailed,
		model.EventFraudFailed,
		model.EventAuthorizationFailed,
	})
	orchestratorBindings := []string{
		model.EventPaymentRequested,
		model.EventValidationCompleted,
		model.EventValidationFailed,
		model.EventFraudCompleted,
		model.EventFraudFailed,
		model.EventAuthorizationCompleted,
		model.EventAuthorizationFailed,
	}
	if err := bus.Consume(
		context.Background(),
		"orchestration.orchestrator",
		orchestratorBindings,
		prefetch,
		concurrency,
		flow.Handle,
	); err != nil {
		log.Fatalf("start orchestrator consumer: %v", err)
	}

	entry.Run(entry.Config{
		ServiceName:    util.Env("SERVICE_NAME", "orch-orchestrator"),
		Architecture:   "orchestration",
		Addr:           util.Env("HTTP_ADDR", ":8080"),
		StoreTTL:       time.Duration(util.EnvInt("STORE_TTL_MINUTES", 15)) * time.Minute,
		Bus:            bus,
		StartEvent:     model.EventPaymentRequested,
		ResultQueue:    "orchestration.results",
		ResultBindings: []string{model.EventPaymentCompleted, model.EventPaymentFailed},
		Prefetch:       prefetch,
		Concurrency:    concurrency,
	})
}
