package model

import (
	"crypto/sha256"
	"encoding/hex"
	"time"

	"tcc-prototipos/internal/util"
)

const (
	EventPaymentRequested         = "event.payment.requested"
	EventPaymentCompleted         = "event.payment.completed"
	EventPaymentFailed            = "event.payment.failed"
	CommandValidationRequested    = "command.validation.requested"
	EventValidationCompleted      = "event.validation.completed"
	EventValidationFailed         = "event.validation.failed"
	CommandFraudRequested         = "command.fraud.requested"
	EventFraudCompleted           = "event.fraud.completed"
	EventFraudFailed              = "event.fraud.failed"
	CommandAuthorizationRequested = "command.authorization.requested"
	EventAuthorizationCompleted   = "event.authorization.completed"
	EventAuthorizationFailed      = "event.authorization.failed"
)

// PaymentEvent is the common payload used by every architecture. Keeping the
// payload identical prevents serialization differences from becoming an
// uncontrolled experimental variable.
type PaymentEvent struct {
	ID           string    `json:"id"`
	Architecture string    `json:"architecture"`
	Status       string    `json:"status"`
	StartedAt    time.Time `json:"started_at"`
	TraceID      string    `json:"trace_id"`
	Step         string    `json:"step"`
}

// Message is the common AMQP envelope used by every architecture. The
// routing key and Type have the same value to keep captured experiments easy
// to inspect.
type Message struct {
	SchemaVersion int          `json:"schema_version"`
	MessageID     string       `json:"message_id"`
	CorrelationID string       `json:"correlation_id"`
	CausationID   string       `json:"causation_id,omitempty"`
	Type          string       `json:"type"`
	CreatedAt     time.Time    `json:"created_at"`
	Attempt       int          `json:"attempt"`
	Payment       PaymentEvent `json:"payment"`
	FailedStep    string       `json:"failed_step,omitempty"`
	Error         string       `json:"error,omitempty"`
}

func NewMessage(messageType string, payment PaymentEvent) Message {
	return Message{
		SchemaVersion: 1,
		MessageID:     util.RandID(12),
		CorrelationID: payment.ID,
		Type:          messageType,
		CreatedAt:     time.Now().UTC(),
		Attempt:       1,
		Payment:       payment,
	}
}

func (m Message) Next(messageType string) Message {
	previousID := m.MessageID
	m.MessageID = derivedMessageID(previousID, messageType)
	m.CausationID = previousID
	m.Type = messageType
	m.CreatedAt = time.Now().UTC()
	m.Attempt = 1
	return m
}

// derivedMessageID makes the outcome of processing a message stable. If a
// delivery is repeated after an ambiguous publish confirmation, downstream
// consumers receive the same ID and can discard the duplicate safely.
func derivedMessageID(causationID, messageType string) string {
	digest := sha256.Sum256([]byte(causationID + "\x00" + messageType))
	return hex.EncodeToString(digest[:12])
}
