package share

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/pkg/bot/wechat_service"
)

// answerPageWriter is an answer page that takes the first ok writes (wrote
// is closed then) and is gone after.
type answerPageWriter struct {
	header http.Header
	ok     int
	wrote  chan struct{}
}

func (w *answerPageWriter) Header() http.Header { return w.header }
func (w *answerPageWriter) WriteHeader(int)     {}
func (w *answerPageWriter) Flush()              {}
func (w *answerPageWriter) Write(b []byte) (int, error) {
	if w.ok > 0 {
		w.ok--
		if w.ok == 0 {
			close(w.wrote)
		}
		return len(b), nil
	}
	return 0, errors.New("page gone")
}

// comingAnswer is an answer of a WeChat bot that is coming: what is sent on
// pieces is appended, until end; then sent is closed.
type comingAnswer struct {
	id     string
	state  *domain.ConversationState
	pieces chan string
	sent   chan struct{}
	once   sync.Once
}

func (a *comingAnswer) end() { a.once.Do(func() { close(a.pieces) }) }

func wechatAnswer(t *testing.T, buffered string) *comingAnswer {
	t.Helper()
	a := &comingAnswer{id: uuid.NewString(), state: &domain.ConversationState{KBID: "kb", Question: "问题"}, pieces: make(chan string), sent: make(chan struct{})}
	a.state.Append(buffered)
	domain.ConversationManager.Store(a.id, a.state)
	go func() {
		defer close(a.sent)
		(&wechat_service.WechatServiceConfig{}).SendQuestionToAI(a.id, a.pieces)
	}()
	// before the server is closed (it waits for its pages): a test that
	// failed with pages waiting does not hang
	t.Cleanup(func() {
		a.end()
		<-a.sent
		domain.ConversationManager.Delete(a.id)
	})
	return a
}

// answerReadable fails unless the answer can be read right away (nothing
// holds it).
func answerReadable(t *testing.T, state *domain.ConversationState, what string) {
	t.Helper()
	read := make(chan struct{})
	go func() {
		state.Answer(0)
		close(read)
	}()
	select {
	case <-read:
	case <-time.After(5 * time.Second):
		t.Fatalf("%s: the answer is held", what)
	}
}

// The WeChat answer page gone while the answer comes, writing the question,
// the answer so far or a piece after: the page returns, nothing is held,
// and the bot appends the rest of the answer with nobody reading it.
func TestWechatAnswerPageGone(t *testing.T) {
	for writes, what := range []string{"the question", "the answer so far", "a later piece"} {
		a := wechatAnswer(t, "已有内容")
		id, state, answer, sent := a.id, a.state, a.pieces, a.sent
		w := &answerPageWriter{header: http.Header{}, ok: writes, wrote: make(chan struct{})}
		returned := make(chan error, 1)
		go func() {
			req := httptest.NewRequest(http.MethodGet, "/share/v1/app/wechat/service/answer?id="+id, nil)
			req.Header.Set("X-KB-ID", "kb")
			returned <- (&ShareWechatHandler{}).GetWechatAnswer(echo.New().NewContext(req, w))
		}()
		if writes > 0 {
			<-w.wrote
			answer <- "后来的"
		}
		select {
		case err := <-returned:
			if err == nil {
				t.Errorf("%s: the page gone, but no error", what)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: the page did not return", what)
		}
		answerReadable(t, state, what)
		for i := 0; i < 3; i++ {
			select {
			case answer <- "字":
			case <-time.After(5 * time.Second):
				t.Fatalf("%s: the bot cannot append the answer", what)
			}
		}
		a.end()
		select {
		case <-sent:
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: the bot did not finish", what)
		}
		if got, done, _ := state.Answer(0); !done || !strings.HasSuffix(got, "字字字") {
			t.Errorf("%s: answer %q, done %v", what, got, done)
		}
	}
}

// answerPages serves the answer page, counting the pages being served.
func answerPages(t *testing.T) (*httptest.Server, *atomic.Int64) {
	var pages atomic.Int64
	e := echo.New()
	e.GET("/answer", func(c echo.Context) error {
		pages.Add(1)
		defer pages.Add(-1)
		return (&ShareWechatHandler{}).GetWechatAnswer(c)
	})
	srv := httptest.NewServer(e)
	t.Cleanup(srv.Close)
	return srv, &pages
}

func pagesReturned(t *testing.T, pages *atomic.Int64, what string) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); pages.Load() != 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%s: %d pages did not return", what, pages.Load())
		}
	}
}

// The connection of the page reset while it gets a long answer so far: the
// page returns and nothing is held. (The answers end only once the server
// is closed: a complete one would be looked up in the database.)
func TestWechatAnswerPageReset(t *testing.T) {
	srv, pages := answerPages(t)
	var answers []*comingAnswer
	for _, size := range []int{1500, 3000, 6000} {
		for i := 0; i < 60; i++ {
			a := wechatAnswer(t, strings.Repeat("a", size))
			id, state := a.id, a.state
			answers = append(answers, a)
			conn, err := net.Dial("tcp", srv.Listener.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			if _, err := fmt.Fprintf(conn, "GET /answer?id=%s HTTP/1.1\r\nHost: a\r\nX-KB-ID: kb\r\n\r\n", id); err != nil {
				t.Fatal(err)
			}
			_ = conn.(*net.TCPConn).SetLinger(0)
			time.Sleep(time.Duration(i%30) * 10 * time.Microsecond)
			_ = conn.Close()
			answerReadable(t, state, fmt.Sprintf("%d bytes, reset %d", size, i))
		}
	}
	// the pages wait for more until they notice they are gone
	pagesReturned(t, pages, "reset")
	srv.Close()
	for _, a := range answers {
		a.end()
		<-a.sent
	}
}

// An answer page opened, closed and opened again (refreshed) while the
// answer comes: the page opened last gets all of it, and the one closed
// returns.
func TestWechatAnswerPageReopened(t *testing.T) {
	srv, pages := answerPages(t)
	a := wechatAnswer(t, "")
	id, answer := a.id, a.pieces
	type page struct {
		resp   *http.Response
		events chan domain.SSEEvent
	}
	open := func() page {
		req, _ := http.NewRequest(http.MethodGet, srv.URL+"/answer?id="+id, nil)
		req.Header.Set("X-KB-ID", "kb")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		p := page{resp: resp, events: make(chan domain.SSEEvent, 100)}
		go func() {
			defer close(p.events)
			sc := bufio.NewScanner(resp.Body)
			for sc.Scan() {
				var ev domain.SSEEvent
				if d, ok := strings.CutPrefix(sc.Text(), "data: "); ok && json.Unmarshal([]byte(d), &ev) == nil {
					p.events <- ev
				}
			}
		}()
		return p
	}
	// what a page has of the answer once it got want, or nothing more came
	// for a while
	answerOf := func(p page, want string) string {
		var got strings.Builder
		for {
			select {
			case ev, ok := <-p.events:
				if !ok {
					return got.String()
				}
				if ev.Type == "answer" {
					got.WriteString(ev.Content)
					if got.String() == want {
						return want
					}
				}
			case <-time.After(2 * time.Second):
				return got.String()
			}
		}
	}
	piece := func(i int) { answer <- fmt.Sprintf("P%d", i) }

	first := open()
	piece(0)
	piece(1)
	if got := answerOf(first, "P0P1"); got != "P0P1" {
		t.Fatalf("first page: %q", got)
	}
	_ = first.resp.Body.Close()
	pagesReturned(t, pages, "closed")
	piece(2) // nobody reads it
	again := open()
	var want strings.Builder
	for i := 0; i < 10; i++ {
		fmt.Fprintf(&want, "P%d", i)
	}
	for i := 3; i < 10; i++ {
		piece(i)
		time.Sleep(5 * time.Millisecond)
	}
	if got := answerOf(again, want.String()); got != want.String() {
		t.Errorf("reopened page: %q, want %q", got, want.String())
	}
	_ = again.resp.Body.Close()
	pagesReturned(t, pages, "reopened")
	a.end()
	<-a.sent
}
