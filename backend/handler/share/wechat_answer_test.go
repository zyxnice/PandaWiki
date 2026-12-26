package share

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/pkg/bot/wechat_service"
)

// answerPageWriter is an answer page that takes the first ok writes and is
// gone after; it notices that only once a sender is waiting for it.
type answerPageWriter struct {
	header http.Header
	ok     int
	state  *domain.ConversationState
}

func (w *answerPageWriter) Header() http.Header { return w.header }
func (w *answerPageWriter) WriteHeader(int)     {}
func (w *answerPageWriter) Flush()              {}
func (w *answerPageWriter) Write(b []byte) (int, error) {
	if w.ok > 0 {
		w.ok--
		return len(b), nil
	}
	// the sender holds the lock while it waits for the page to take the
	// next piece
	for deadline := time.Now().Add(5 * time.Second); w.state.Mutex.TryLock() && time.Now().Before(deadline); {
		w.state.Mutex.Unlock()
		time.Sleep(time.Millisecond)
	}
	return 0, errors.New("page gone")
}

// The WeChat answer page gone while the answer comes: neither the page nor
// the bot sending the answer to it waits for the other for ever.
func TestWechatAnswerPageGone(t *testing.T) {
	id := uuid.NewString()
	state := &domain.ConversationState{KBID: "kb", Question: "问题", NotificationChan: make(chan string)}
	domain.ConversationManager.Store(id, state)
	t.Cleanup(func() { domain.ConversationManager.Delete(id) })

	answer := make(chan string)
	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		(&wechat_service.WechatServiceConfig{}).SendQuestionToAI(id, answer)
	}()
	go func() {
		defer wg.Done()
		defer close(answer)
		// the answer comes once the page is open
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
			state.Mutex.Lock()
			visited := state.IsVisited
			state.Mutex.Unlock()
			if visited {
				break
			}
		}
		for i := 0; i < 5; i++ {
			answer <- "字"
		}
	}()
	go func() {
		defer wg.Done()
		req := httptest.NewRequest(http.MethodGet, "/share/v1/app/wechat/service/answer?id="+id, nil)
		req.Header.Set("X-KB-ID", "kb")
		// the question and what is already there get through
		w := &answerPageWriter{header: http.Header{}, ok: 2, state: state}
		if err := (&ShareWechatHandler{}).GetWechatAnswer(echo.New().NewContext(req, w)); err == nil {
			t.Error("the page gone, but no error")
		}
	}()
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the answer page and its sender wait for each other")
	}
}
