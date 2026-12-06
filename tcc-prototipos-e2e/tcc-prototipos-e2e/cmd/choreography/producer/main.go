package main

import (
	"log"
	"time"

	"tcc-prototipos/internal/entry"
	"tcc-prototipos/internal/messaging"
	"tcc-prototipos/internal/model"
	"tcc-prototipos/internal/util"
)

func main() {
	bus, err := messaging.ConnectFromEnv("tcc.choreography")
	if err != nil {
		log.Fatalf("connect to RabbitMQ: %v", err)
	}

	// The producer only announces the business fact that a payment was
	// requested. It does not know which service will react to it.
	entry.Run(entry.Config{
		ServiceName:    util.Env("SERVICE_NAME", "choreo-producer"),
		Architecture:   "choreography",
		Addr:           util.Env("HTTP_ADDR", ":8080"),
		StoreTTL:       time.Duration(util.EnvInt("STORE_TTL_MINUTES", 15)) * time.Minute,
		Bus:            bus,
		StartEvent:     model.EventPaymentRequested,
		ResultQueue:    "choreography.results",
		ResultBindings: []string{model.EventPaymentCompleted, model.EventPaymentFailed},
		Prefetch:       util.EnvInt("PREFETCH", 128),
		Concurrency:    util.EnvInt("CONSUMER_CONCURRENCY", 64),
	})
}
