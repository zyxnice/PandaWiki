package usecase

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
)

func drain(t *testing.T, ch <-chan domain.SSEEvent) []domain.SSEEvent {
	t.Helper()
	var events []domain.SSEEvent
	timeout := time.After(5 * time.Second)
	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				return events
			}
			events = append(events, ev)
		case <-timeout:
			t.Fatalf("stream not closed, events so far: %+v", events)
		}
	}
}

// A panic inside the chat goroutines (here: no repositories wired) does not
// take the process down: the client gets a generic error event, the stream
// is closed, and the panic is logged with its stack but not sent out.
func TestChatStreamPanicClosesWithError(t *testing.T) {
	for name, start := range map[string]func(u *ChatUsecase) (<-chan domain.SSEEvent, error){
		"chat": func(u *ChatUsecase) (<-chan domain.SSEEvent, error) {
			return u.Chat(context.Background(), &domain.ChatRequest{KBID: "kb", AppType: domain.AppTypeWeb, Message: "hi"})
		},
		"rag only": func(u *ChatUsecase) (<-chan domain.SSEEvent, error) {
			return u.ChatRagOnly(context.Background(), &domain.ChatRagOnlyRequest{KBID: "kb", AppType: domain.AppTypeWeb, Message: "hi"})
		},
	} {
		t.Run(name, func(t *testing.T) {
			var buf bytes.Buffer
			u := &ChatUsecase{logger: &log.Logger{Logger: slog.New(slog.NewTextHandler(&buf, nil))}}
			ch, err := start(u)
			if err != nil {
				t.Fatal(err)
			}
			events := drain(t, ch)
			if len(events) != 1 || events[0].Type != "error" || events[0].Content != "对话失败，请稍后再试" {
				t.Fatalf("events %+v", events)
			}
			logged := buf.String()
			if !strings.Contains(logged, "chat stream panicked") || !strings.Contains(logged, "goroutine") {
				t.Fatalf("panic not logged with a stack: %s", logged)
			}
		})
	}
}

// The error event of a panicked stream never blocks forever: it is dropped
// when the request is cancelled or after streamErrorSendTimeout.
func TestRecoverStreamDoesNotBlock(t *testing.T) {
	old := streamErrorSendTimeout
	streamErrorSendTimeout = 50 * time.Millisecond
	defer func() { streamErrorSendTimeout = old }()
	u := &ChatUsecase{logger: &log.Logger{Logger: slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))}}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	for name, ctx := range map[string]context.Context{"cancelled": cancelled, "no reader": context.Background()} {
		t.Run(name, func(t *testing.T) {
			ch := make(chan domain.SSEEvent) // nobody reads
			done := make(chan struct{})
			go func() {
				defer close(done)
				defer close(ch)
				defer u.recoverStream(ctx, ch, "test")
				panic("boom")
			}()
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Fatal("goroutine still blocked on the error event")
			}
		})
	}
}
