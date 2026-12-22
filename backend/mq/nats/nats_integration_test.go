//go:build integration

package nats

// Simulates NATS on emptyDir: the server is replaced by one with an empty
// store directory (pod recreated). Needs a nats-server binary in PATH or in
// PW_IT_NATS_SERVER:
//
//	go install github.com/nats-io/nats-server/v2@v2.11.3
//	go test -tags integration ./mq/nats -run Integration -v

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/mq/types"
)

func natsServerBin(t *testing.T) string {
	if p := os.Getenv("PW_IT_NATS_SERVER"); p != "" {
		return p
	}
	p, err := exec.LookPath("nats-server")
	if err != nil {
		t.Skip("nats-server not found (set PW_IT_NATS_SERVER)")
	}
	return p
}

func freePort(t *testing.T) int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	return l.Addr().(*net.TCPAddr).Port
}

// startNATS starts a JetStream server with a fresh (empty) store directory.
func startNATS(t *testing.T, bin string, port int) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(bin, "-js", "-a", "127.0.0.1", "-p", fmt.Sprint(port), "-sd", t.TempDir())
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _, _ = cmd.Process.Wait() })
	for i := 0; i < 100; i++ {
		if c, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port)); err == nil {
			_ = c.Close()
			return cmd
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("nats-server did not start")
	return nil
}

func TestIntegrationNATSRestartOnEmptyDir(t *testing.T) {
	bin := natsServerBin(t)
	port := freePort(t)
	srv := startNATS(t, bin, port)

	old := stateCheckInterval
	stateCheckInterval = 500 * time.Millisecond
	t.Cleanup(func() { stateCheckInterval = old })

	cfg := &config.Config{}
	cfg.MQ.NATS.Server = fmt.Sprintf("nats://127.0.0.1:%d", port)
	logger := &log.Logger{Logger: slog.Default()}

	producer, err := NewMQProducer(cfg, logger)
	if err != nil {
		t.Fatal(err)
	}
	defer producer.Close()

	got := make(chan string, 16)
	handler := func(_ context.Context, msg types.Message) error {
		got <- string(msg.GetData())
		return nil
	}
	subscribe := func() *MQConsumer {
		c, err := NewMQConsumer(logger, cfg)
		if err != nil {
			t.Fatal(err)
		}
		if err := c.RegisterHandler(domain.VectorTaskTopic, handler); err != nil {
			t.Fatal(err)
		}
		return c
	}
	expect := func(want string) {
		t.Helper()
		select {
		case m := <-got:
			if m != want {
				t.Fatalf("got %q want %q", m, want)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("message %q not delivered", want)
		}
	}

	consumer := subscribe()
	ctx := context.Background()
	if err := producer.Produce(ctx, domain.VectorTaskTopic, "", []byte("before")); err != nil {
		t.Fatal(err)
	}
	expect("before")

	stopped := make(chan error, 1)
	go func() { stopped <- consumer.StartConsumerHandlers(ctx) }()

	// pod recreated: same address, empty store, no streams, no consumers
	_ = srv.Process.Kill()
	_, _ = srv.Process.Wait()
	time.Sleep(3 * reconnectWait)
	startNATS(t, bin, port)

	// the producer re-creates the streams by itself once reconnected
	deadline := time.Now().Add(15 * time.Second)
	for {
		err = producer.Produce(ctx, domain.VectorTaskTopic, "", []byte("after"))
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("publish after NATS restart: %v", err)
		}
		time.Sleep(200 * time.Millisecond)
	}

	// the consumer notices that its durable consumer is gone and stops
	select {
	case err := <-stopped:
		if !errors.Is(err, ErrNATSStateLost) {
			t.Fatalf("StartConsumerHandlers returned %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("consumer did not detect lost NATS state")
	}
	_ = consumer.Close()

	// "restarted" consumer: subscribes again and gets new messages
	consumer = subscribe()
	defer consumer.Close()
	if err := producer.Produce(ctx, domain.VectorTaskTopic, "", []byte("restarted")); err != nil {
		t.Fatal(err)
	}
	expect("restarted")
}

func TestIntegrationNATSHealthyStateIsNotLost(t *testing.T) {
	bin := natsServerBin(t)
	port := freePort(t)
	startNATS(t, bin, port)
	old := stateCheckInterval
	stateCheckInterval = 200 * time.Millisecond
	t.Cleanup(func() { stateCheckInterval = old })

	cfg := &config.Config{}
	cfg.MQ.NATS.Server = fmt.Sprintf("nats://127.0.0.1:%d", port)
	logger := &log.Logger{Logger: slog.Default()}
	producer, err := NewMQProducer(cfg, logger)
	if err != nil {
		t.Fatal(err)
	}
	defer producer.Close()
	c, err := NewMQConsumer(logger, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.RegisterHandler(domain.VectorTaskTopic, func(context.Context, types.Message) error { return nil }); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := c.StartConsumerHandlers(ctx); err != nil {
		t.Fatalf("healthy NATS reported as lost: %v", err)
	}
}
