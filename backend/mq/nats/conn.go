package nats

import (
	"time"

	"github.com/nats-io/nats.go"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/log"
)

const reconnectWait = 2 * time.Second

// connectOptions are shared by the producer and the consumer. NATS may be
// down for longer than the client's default reconnect budget (60 tries, about
// 2 minutes), e.g. while its pod is rescheduled; the client keeps trying
// instead of closing the connection for good.
func connectOptions(cfg *config.Config, logger *log.Logger, onReconnect func()) []nats.Option {
	opts := []nats.Option{
		nats.Name("panda-wiki"),
		nats.MaxReconnects(-1),
		nats.ReconnectWait(reconnectWait),
		nats.DisconnectErrHandler(func(_ *nats.Conn, err error) {
			if err != nil {
				logger.Warn("nats disconnected", log.Error(err))
			}
		}),
		nats.ReconnectHandler(func(c *nats.Conn) {
			logger.Info("nats reconnected", log.String("server", c.ConnectedUrlRedacted()))
			if onReconnect != nil {
				onReconnect()
			}
		}),
	}
	if user := cfg.MQ.NATS.User; user != "" {
		opts = append(opts, nats.UserInfo(user, cfg.MQ.NATS.Password))
	}
	return opts
}
