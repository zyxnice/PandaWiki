//go:build integration

package share

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime/pprof"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudwego/eino/schema"
	"gorm.io/gorm"

	"github.com/chaitin/panda-wiki/domain"
)

// askerKey marks the context of one question, so the database hooks below
// know whose statement they see.
type askerKey struct{}

// chatHolds stops the statements of one asker at given points until they
// are released: saving its question, reading the conversation to answer it,
// and right after that read.
type chatHolds struct {
	mu      sync.Mutex
	save    map[string]chan struct{} // asker -> released
	read    map[string]chan struct{}
	read2   map[string]chan struct{} // after reading
	reached chan string              // "<asker> save" / "<asker> read" / "<asker> read2" when held
}

func (h *chatHolds) wait(tx *gorm.DB, what string, holds map[string]chan struct{}) {
	asker, _ := tx.Statement.Context.Value(askerKey{}).(string)
	h.mu.Lock()
	release, ok := holds[asker]
	delete(holds, asker) // once
	h.mu.Unlock()
	if !ok {
		return
	}
	h.reached <- asker + " " + what
	<-release
}

func (env *accessEnv) holdChats() *chatHolds {
	h := &chatHolds{save: map[string]chan struct{}{}, read: map[string]chan struct{}{}, read2: map[string]chan struct{}{}, reached: make(chan string, 4)}
	env.must(env.db.Callback().Create().Before("gorm:create").Register("test:hold_question", func(tx *gorm.DB) {
		if m, ok := tx.Statement.Dest.(*domain.ConversationMessage); ok && m.Role == schema.User {
			h.wait(tx, "save", h.save)
		}
	}))
	env.must(env.db.Callback().Query().Before("gorm:query").Register("test:hold_read", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*[]*domain.ConversationMessage); ok {
			h.wait(tx, "read", h.read)
		}
	}))
	env.must(env.db.Callback().Query().After("gorm:after_query").Register("test:hold_after_read", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*[]*domain.ConversationMessage); ok {
			h.wait(tx, "read2", h.read2)
		}
	}))
	return h
}

// chatConv is a conversation of K0 that has one question answered (开场的
// 问题, 开场的回答), with chatHolds on its statements.
type chatConv struct {
	t         *testing.T
	env       *accessEnv
	h         *chatHolds
	id, nonce string
	appType   domain.AppType
}

type chatResult struct {
	events []domain.SSEEvent
	err    string
}

func (env *accessEnv) newChatConv(t *testing.T) *chatConv {
	t.Helper()
	env.llm.answer("开场的回答")
	first := env.chat(&domain.ChatRequest{KBID: env.k0.ID, AppType: domain.AppTypeWeb, Message: "开场的问题"})
	if !hasType(first, "done") {
		t.Fatalf("first question: %s", eventsJSON(first))
	}
	return &chatConv{t: t, env: env, h: env.holdChats(), id: eventOf(first, "conversation_id"), nonce: eventOf(first, "nonce"), appType: domain.AppTypeWeb}
}

// ask asks text in the conversation as asker, with the request context ctx;
// its events come on the channel when the stream ends.
func (cv *chatConv) ask(ctx context.Context, asker, text string) <-chan chatResult {
	out := make(chan chatResult, 1)
	ch, err := cv.env.chatUC.Chat(context.WithValue(ctx, askerKey{}, asker), &domain.ChatRequest{KBID: cv.env.k0.ID, AppType: cv.appType, Message: text, ConversationID: cv.id, Nonce: cv.nonce})
	if err != nil {
		out <- chatResult{err: err.Error()}
		return out
	}
	go func() {
		var events []domain.SSEEvent
		timeout := time.After(30 * time.Second)
		for {
			select {
			case ev, ok := <-ch:
				if !ok {
					out <- chatResult{events: events}
					return
				}
				events = append(events, ev)
			case <-timeout:
				out <- chatResult{err: "chat stream did not end"}
				return
			}
		}
	}()
	return out
}

func (cv *chatConv) hold(holds map[string]chan struct{}, asker string) chan struct{} {
	release := make(chan struct{})
	cv.h.mu.Lock()
	holds[asker] = release
	cv.h.mu.Unlock()
	return release
}

func (cv *chatConv) reached(want string) {
	cv.t.Helper()
	select {
	case got := <-cv.h.reached:
		if got != want {
			cv.t.Fatalf("held %q, want %q", got, want)
		}
	case <-time.After(30 * time.Second):
		cv.t.Fatalf("%q not reached", want)
	}
}

func (cv *chatConv) answered(r <-chan chatResult, what string) {
	cv.t.Helper()
	got := <-r
	if got.err != "" || !hasType(got.events, "done") {
		cv.t.Fatalf("%s: %s %s", what, got.err, eventsJSON(got.events))
	}
}

// check looks at the last question asked: the model and the retrieval
// (rewriting it) got has, the question last, and none of lacks.
func (cv *chatConv) check(what string, has, lacks []string) {
	cv.t.Helper()
	for where, got := range map[string]string{"model": cv.env.llm.last(), "retrieval": cv.env.rag.lastAsked()} {
		for _, s := range has {
			if !strings.Contains(got, s) {
				cv.t.Errorf("%s: the %s request lacks %q: %s", what, where, s, got)
			}
		}
		for _, s := range lacks {
			if strings.Contains(got, s) {
				cv.t.Errorf("%s: the %s request has %q: %s", what, where, s, got)
			}
		}
	}
	if got := cv.env.rag.lastAsked(); !strings.HasSuffix(got, "[question] "+has[len(has)-1]) {
		cv.t.Errorf("%s: question looked up: %s", what, got)
	}
}

// saved returns the messages of the conversation in the order saved.
func (cv *chatConv) saved() []domain.ConversationMessage {
	var msgs []domain.ConversationMessage
	cv.env.must(cv.env.db.Where("conversation_id = ?", cv.id).Order("created_at").Find(&msgs).Error)
	return msgs
}

// Two questions of one conversation asked at once, the later one saved
// first: each is answered as asked, and neither is in the other's history
// (for the model or for rewriting the question).
func TestIntegrationChatQuestionsAtOnce(t *testing.T) {
	env := newAccessEnv(t)
	cv := env.newChatConv(t)

	// 甲 is asked first, but its question is saved after 乙's; 乙 reads the
	// conversation after 甲's question is saved and answered
	releaseSave, releaseRead := cv.hold(cv.h.save, "甲"), cv.hold(cv.h.read, "乙")
	jia := cv.ask(env.ctx, "甲", "甲的问题")
	cv.reached("甲 save")
	yi := cv.ask(env.ctx, "乙", "乙的问题")
	cv.reached("乙 read")
	env.llm.answer("甲的回答")
	close(releaseSave)
	cv.answered(jia, "甲")
	// 乙's question was saved before, but is still being answered
	cv.check("甲", []string{"开场的问题", "开场的回答", "甲的问题"}, []string{"乙的问题"})
	env.llm.answer("乙的回答")
	close(releaseRead)
	cv.answered(yi, "乙")
	cv.check("乙", []string{"开场的问题", "开场的回答", "乙的问题"}, []string{"甲的问题", "甲的回答"})

	// each answer is saved for its own question
	msgs := cv.saved()
	content := map[string]string{}
	var order []string
	for _, m := range msgs {
		content[m.ID] = m.Content
		order = append(order, m.Content)
	}
	if got := strings.Join(order, " "); got != "开场的问题 开场的回答 乙的问题 甲的问题 甲的回答 乙的回答" {
		t.Errorf("saved in the order %s", got)
	}
	for _, m := range msgs {
		if m.Role == schema.Assistant && strings.TrimSuffix(m.Content, "的回答") != strings.TrimSuffix(content[m.ParentID], "的问题") {
			t.Errorf("answer %q saved for %q", m.Content, content[m.ParentID])
		}
	}
	if len(msgs) != 6 {
		t.Errorf("%d messages saved, want 6", len(msgs))
	}
}

// 甲 is saved before 乙 and answered (no longer being answered) before 乙
// reads the conversation, its answer saved after 乙's question: 甲 was
// still being answered when 乙 was asked, its question is not in 乙's
// history without its answer.
func TestIntegrationChatQuestionAnsweredMeanwhile(t *testing.T) {
	env := newAccessEnv(t)
	cv := env.newChatConv(t)
	releaseJia, releaseYi := cv.hold(cv.h.read, "甲"), cv.hold(cv.h.read, "乙")
	jia := cv.ask(env.ctx, "甲", "甲的问题")
	cv.reached("甲 read")
	yi := cv.ask(env.ctx, "乙", "乙的问题")
	cv.reached("乙 read")
	env.llm.answer("甲的回答")
	close(releaseJia)
	cv.answered(jia, "甲")
	cv.check("甲", []string{"开场的问题", "开场的回答", "甲的问题"}, []string{"乙的问题"})
	env.llm.answer("乙的回答")
	close(releaseYi)
	cv.answered(yi, "乙")
	cv.check("乙", []string{"开场的问题", "开场的回答", "乙的问题"}, []string{"甲的问题", "甲的回答"})
	var order []string
	for _, m := range cv.saved() {
		order = append(order, m.Content)
	}
	if got := strings.Join(order, " "); got != "开场的问题 开场的回答 甲的问题 乙的问题 甲的回答 乙的回答" {
		t.Errorf("saved in the order %s", got)
	}
}

// 甲 is saved before 乙, and answered (its answer saved, no longer being
// answered) after 乙 has read the conversation, before 乙 builds its history
// from it: 甲 was being answered when 乙 read, its question is not in 乙's
// history (it was there without its answer).
func TestIntegrationChatAnsweredAfterRead(t *testing.T) {
	env := newAccessEnv(t)
	cv := env.newChatConv(t)
	releaseJia, releaseYi := cv.hold(cv.h.read, "甲"), cv.hold(cv.h.read2, "乙")
	jia := cv.ask(env.ctx, "甲", "甲的问题")
	cv.reached("甲 read")
	yi := cv.ask(env.ctx, "乙", "乙的问题")
	cv.reached("乙 read2")
	env.llm.answer("甲的回答")
	close(releaseJia)
	cv.answered(jia, "甲")
	cv.check("甲", []string{"开场的问题", "开场的回答", "甲的问题"}, []string{"乙的问题"})
	env.llm.answer("乙的回答")
	close(releaseYi)
	cv.answered(yi, "乙")
	cv.check("乙", []string{"开场的问题", "开场的回答", "乙的问题"}, []string{"甲的问题", "甲的回答"})
}

// 甲 is saved before 乙, 乙 answered first: the next question has each
// question followed by its own answer, for the model and for rewriting it.
func TestIntegrationChatHistoryInPairs(t *testing.T) {
	env := newAccessEnv(t)
	cv := env.newChatConv(t)
	release := cv.hold(cv.h.read, "甲")
	jia := cv.ask(env.ctx, "甲", "甲的问题")
	cv.reached("甲 read")
	env.llm.answer("乙的回答")
	cv.answered(cv.ask(env.ctx, "乙", "乙的问题"), "乙")
	env.llm.answer("甲的回答")
	close(release)
	cv.answered(jia, "甲")
	var order []string
	for _, m := range cv.saved() {
		order = append(order, m.Content)
	}
	if got := strings.Join(order, " "); got != "开场的问题 开场的回答 甲的问题 乙的问题 乙的回答 甲的回答" {
		t.Fatalf("saved in the order %s", got)
	}
	env.llm.answer("丙的回答")
	cv.answered(cv.ask(env.ctx, "丙", "丙的问题"), "丙")
	cv.check("丙", []string{"开场的问题", "丙的问题"}, nil)
	pairs := "[user] 开场的问题\n[assistant] 开场的回答\n[user] 甲的问题\n[assistant] 甲的回答\n[user] 乙的问题\n[assistant] 乙的回答\n"
	if got := env.llm.last(); !strings.Contains(got, pairs+"[user] ") {
		t.Errorf("model request: %s", got)
	}
	if got := env.rag.lastAsked(); got != pairs+"[question] 丙的问题" {
		t.Errorf("retrieval request: %s", got)
	}
}

// A failed answer is saved empty: the next question has the failed one in
// its history, without an empty answer (some models refuse one).
func TestIntegrationChatAfterFailedAnswer(t *testing.T) {
	env := newAccessEnv(t)
	cv := env.newChatConv(t)
	env.llm.setRespond(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":{"message":"bad request"}}`, http.StatusBadRequest)
	})
	if got := <-cv.ask(env.ctx, "败", "年假怎么请"); got.err != "" || hasType(got.events, "done") {
		t.Fatalf("failed question: %s %s", got.err, eventsJSON(got.events))
	}
	empty := 0
	for _, m := range cv.saved() {
		if m.Role == schema.Assistant && m.Content == "" {
			empty++
		}
	}
	if empty != 1 {
		t.Fatalf("%d empty answers saved, want the failed one", empty)
	}
	env.llm.setRespond(nil)
	env.llm.answer("病假的回答")
	cv.answered(cv.ask(env.ctx, "接着", "病假呢？"), "接着")
	cv.check("接着", []string{"开场的问题", "开场的回答", "年假怎么请", "病假呢？"}, nil)
	if got := env.llm.last(); !strings.Contains(got, "[assistant] 开场的回答\n[user] 年假怎么请\n[user] ") {
		t.Errorf("model request: %s", got)
	}
	if got := env.rag.lastAsked(); !strings.HasSuffix(got, "[user] 年假怎么请\n[question] 病假呢？") {
		t.Errorf("retrieval request: %s", got)
	}
}

// Asked right after stopping the previous question, before that stream got
// to its end: the stopped question is no longer being answered, it is in
// the history.
func TestIntegrationChatRightAfterStop(t *testing.T) {
	env := newAccessEnv(t)
	cv := env.newChatConv(t)
	release := cv.hold(cv.h.read, "停")
	ctx, stop := context.WithCancel(env.ctx)
	defer stop()
	stopped := cv.ask(ctx, "停", "年假怎么请")
	cv.reached("停 read")
	stop()
	env.llm.answer("病假的回答")
	cv.answered(cv.ask(env.ctx, "接着", "病假呢？"), "接着")
	cv.check("接着", []string{"开场的问题", "开场的回答", "年假怎么请", "病假呢？"}, nil)
	close(release)
	if got := <-stopped; got.err != "" || hasType(got.events, "done") {
		t.Fatalf("stopped question: %s %s", got.err, eventsJSON(got.events))
	}
}

// A question left without an answer (the reader stopped it or left, saving
// the answer failed, the stream panicked) is no longer being answered: the
// next question has it in its history, for the model and for rewriting it.
func TestIntegrationChatAfterUnansweredQuestion(t *testing.T) {
	env := newAccessEnv(t)
	cv := env.newChatConv(t)
	env.breakAnswers()
	ask := func(ctx context.Context, asker, text string) []domain.SSEEvent {
		t.Helper()
		got := <-cv.ask(ctx, asker, text)
		if got.err != "" {
			t.Fatalf("%s: %s", asker, got.err)
		}
		return got.events
	}

	// stopped while the model answers: the request is cancelled, and the
	// answer is not saved
	started := make(chan struct{}, 1)
	env.llm.setRespond(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		b, _ := json.Marshal(map[string]any{"id": "x", "object": "chat.completion.chunk", "created": time.Now().Unix(), "model": "m",
			"choices": []map[string]any{{"index": 0, "delta": map[string]any{"role": "assistant", "content": "半句"}, "finish_reason": nil}}})
		_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
		w.(http.Flusher).Flush()
		started <- struct{}{}
		select {
		case <-r.Context().Done():
		case <-time.After(30 * time.Second):
		}
	})
	ctx, cancel := context.WithCancel(env.ctx)
	go func() {
		select {
		case <-started:
		case <-time.After(30 * time.Second):
		}
		cancel()
	}()
	if events := ask(ctx, "停", "年假怎么请"); hasType(events, "done") {
		t.Fatalf("stopped question answered: %s", eventsJSON(events))
	}
	cancel()
	env.llm.setRespond(nil)
	if events := ask(env.ctx, "坏", "事假怎么请"); hasType(events, "done") {
		t.Fatalf("answer saved although saving fails: %s", eventsJSON(events))
	}
	if events := ask(env.ctx, "崩", "婚假怎么请"); hasType(events, "done") {
		t.Fatalf("answer saved although saving panics: %s", eventsJSON(events))
	}
	answers := 0
	for _, m := range cv.saved() {
		if m.Role == schema.Assistant {
			answers++
		}
	}
	if answers != 1 {
		t.Fatalf("%d answers saved, want only the first one", answers)
	}

	env.llm.answer("病假的回答")
	if events := ask(env.ctx, "接着", "病假呢？"); !hasType(events, "done") {
		t.Fatalf("next question: %s", eventsJSON(events))
	}
	cv.check("接着", []string{"开场的问题", "开场的回答", "年假怎么请", "事假怎么请", "婚假怎么请", "病假呢？"}, nil)
}

// breakAnswers makes saving the answer of the askers 坏 and 断 fail, and of
// 崩 panic.
func (env *accessEnv) breakAnswers() {
	env.must(env.db.Callback().Create().Before("gorm:create").Register("test:break_answer", func(tx *gorm.DB) {
		m, ok := tx.Statement.Dest.(*domain.ConversationMessage)
		if !ok || m.Role != schema.Assistant {
			return
		}
		switch tx.Statement.Context.Value(askerKey{}) {
		case "坏", "断":
			_ = tx.AddError(errors.New("database is down"))
		case "崩":
			panic("boom")
		}
	}))
}

// goneWriter is a client that takes the first ok writes and is gone after.
type goneWriter struct {
	header http.Header
	ok     int
	got    bytes.Buffer
}

func (w *goneWriter) Header() http.Header { return w.header }
func (w *goneWriter) WriteHeader(int)     {}
func (w *goneWriter) Flush()              {}
func (w *goneWriter) Write(b []byte) (int, error) {
	if w.ok == 0 {
		return 0, errors.New("client gone")
	}
	w.ok--
	return w.got.Write(b)
}

// chatStreams counts the chat streams still running.
func chatStreams() int {
	var dump bytes.Buffer
	_ = pprof.Lookup("goroutine").WriteTo(&dump, 2)
	n := 0
	for _, g := range strings.Split(dump.String(), "\n\n") {
		if strings.Contains(g, "usecase.(*ChatUsecase).Chat.func") {
			n++
		}
	}
	return n
}

// The web page and the widget gone in the middle of an answer longer than
// the stream's buffer: the stream still gets to its end, and its question
// is no longer recorded as being answered (the next question has it in its
// history, as its answer could not be saved).
func TestIntegrationChatClientGone(t *testing.T) {
	env := newAccessEnv(t)
	env.breakAnswers()
	pieces := make([]string, 300)
	for i := range pieces {
		pieces[i] = "字"
	}
	for _, tc := range []struct {
		name, target, body string
		appType            domain.AppType
	}{
		{"web", "/share/v1/chat/message", fmt.Sprintf(`{"message":"断开前的问题","app_type":1,"captcha_token":%q}`, solveCaptcha(t, env.cap)), domain.AppTypeWeb},
		{"widget", "/share/v1/chat/widget", `{"message":"断开前的问题","app_type":2}`, domain.AppTypeWidget},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if n := chatStreams(); n != 0 {
				t.Fatalf("%d chat streams running before", n)
			}
			env.llm.answer(pieces...)
			req := httptest.NewRequest(http.MethodPost, tc.target, strings.NewReader(tc.body))
			req = req.WithContext(context.WithValue(req.Context(), askerKey{}, "断"))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-KB-ID", env.k0.ID)
			// conversation_id and nonce get through, then the client is gone
			w := &goneWriter{header: http.Header{}, ok: 2}
			env.e.ServeHTTP(w, req)
			var events []domain.SSEEvent
			for _, line := range strings.Split(w.got.String(), "\n") {
				var ev domain.SSEEvent
				if data, ok := strings.CutPrefix(line, "data: "); ok && json.Unmarshal([]byte(data), &ev) == nil {
					events = append(events, ev)
				}
			}
			id, nonce := eventOf(events, "conversation_id"), eventOf(events, "nonce")
			if id == "" || nonce == "" {
				t.Fatalf("client got %q", w.got.String())
			}
			for deadline := time.Now().Add(15 * time.Second); chatStreams() != 0; time.Sleep(20 * time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatal("the chat stream of the client that is gone did not end")
				}
			}
			cv := &chatConv{t: t, env: env, id: id, nonce: nonce, appType: tc.appType}
			env.llm.answer("接着的回答")
			cv.answered(cv.ask(env.ctx, "接着", "接着问"), "接着")
			cv.check("接着", []string{"断开前的问题", "接着问"}, nil)
		})
	}
}
