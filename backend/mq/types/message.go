package types

// Message represents a generic message that can be from either Kafka or NATS
type Message interface {
	GetData() []byte
	GetTopic() string
}

// Redelivery is implemented by messages that know how often they were
// delivered (NATS JetStream). Attempt starts at 1; MaxAttempts is 0 when
// the broker does not give up.
type Redelivery interface {
	Attempt() int
	MaxAttempts() int
}
