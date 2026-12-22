package nats

import (
	"github.com/nats-io/nats.go"

	"github.com/chaitin/panda-wiki/mq/types"
)

type Message struct {
	msg *nats.Msg
}

func (m *Message) GetData() []byte {
	return m.msg.Data
}

func (m *Message) GetTopic() string {
	return m.msg.Subject
}

func (m *Message) Attempt() int {
	md, err := m.msg.Metadata()
	if err != nil || md == nil {
		return 1
	}
	return int(md.NumDelivered)
}

func (m *Message) MaxAttempts() int {
	if p, ok := jetStreamPolicy(m.msg.Subject); ok {
		return p.maxDeliver
	}
	return 0
}

var (
	_ types.Message    = (*Message)(nil)
	_ types.Redelivery = (*Message)(nil)
)
