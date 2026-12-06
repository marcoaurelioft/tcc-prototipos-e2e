package messaging

import (
	"context"
	"time"

	"tcc-prototipos/internal/util"
)

func ConnectFromEnv(defaultExchange string) (*Bus, error) {
	timeout := time.Duration(util.EnvInt("BROKER_CONNECT_TIMEOUT_MS", 30000)) * time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	bus, err := ConnectWithRetry(
		ctx,
		util.Env("BROKER_URL", "amqp://guest:guest@rabbitmq:5672/"),
		util.Env("EXCHANGE", defaultExchange),
		time.Second,
		util.EnvInt("PUBLISHER_CHANNELS", 64),
	)
	if err != nil {
		return nil, err
	}
	bus.publishTimeout = time.Duration(util.EnvInt("PUBLISH_CONFIRM_TIMEOUT_MS", 5000)) * time.Millisecond
	return bus, nil
}
