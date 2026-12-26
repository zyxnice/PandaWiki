//go:build integration

package share

import (
	"context"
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
// are released: saving its question, and reading the conversation to answer
// it.
type chatHolds struct {
	mu      sync.Mutex
	save    map[string]chan struct{} // asker -> released
	read    map[string]chan struct{}
	reached chan string // "<asker> save" / "<asker> read" when held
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
	h := &chatHolds{save: map[string]chan struct{}{}, read: map[string]chan struct{}{}, reached: make(chan string, 4)}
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
	return h
}

// Two questions of one conversation asked at once, the later one saved
// first: each is answered as asked, and neither is in the other's history
// (for the model or for rewriting the question).
func TestIntegrationChatQuestionsAtOnce(t *testing.T) {
	env := newAccessEnv(t)
	kb := env.k0.ID
	env.llm.answer("开场的回答")
	first := env.chat(&domain.ChatRequest{KBID: kb, AppType: domain.AppTypeWeb, Message: "开场的问题"})
	if !hasType(first, "done") {
		t.Fatalf("first question: %s", eventsJSON(first))
	}
	id, nonce := eventOf(first, "conversation_id"), eventOf(first, "nonce")
	h := env.holdChats()

	type result struct {
		events []domain.SSEEvent
		err    string
	}
	ask := func(asker, text string) <-chan result {
		out := make(chan result, 1)
		ctx := context.WithValue(env.ctx, askerKey{}, asker)
		ch, err := env.chatUC.Chat(ctx, &domain.ChatRequest{KBID: kb, AppType: domain.AppTypeWeb, Message: text, ConversationID: id, Nonce: nonce})
		if err != nil {
			out <- result{err: err.Error()}
			return out
		}
		go func() {
			var events []domain.SSEEvent
			timeout := time.After(30 * time.Second)
			for {
				select {
				case ev, ok := <-ch:
					if !ok {
						out <- result{events: events}
						return
					}
					events = append(events, ev)
				case <-timeout:
					out <- result{err: "chat stream did not end"}
					return
				}
			}
		}()
		return out
	}
	reached := func(want string) {
		t.Helper()
		select {
		case got := <-h.reached:
			if got != want {
				t.Fatalf("held %q, want %q", got, want)
			}
		case <-time.After(30 * time.Second):
			t.Fatalf("%q not reached", want)
		}
	}
	answered := func(r <-chan result, what string) {
		t.Helper()
		got := <-r
		if got.err != "" || !hasType(got.events, "done") {
			t.Fatalf("%s: %s %s", what, got.err, eventsJSON(got.events))
		}
	}
	check := func(what string, has, lacks []string) {
		t.Helper()
		for where, got := range map[string]string{"model": env.llm.last(), "retrieval": env.rag.lastAsked()} {
			for _, s := range has {
				if !strings.Contains(got, s) {
					t.Errorf("%s: the %s request lacks %q: %s", what, where, s, got)
				}
			}
			for _, s := range lacks {
				if strings.Contains(got, s) {
					t.Errorf("%s: the %s request has %q: %s", what, where, s, got)
				}
			}
		}
		if got := env.rag.lastAsked(); !strings.HasSuffix(got, "[question] "+has[len(has)-1]) {
			t.Errorf("%s: question looked up: %s", what, got)
		}
	}

	// 甲 is asked first, but its question is saved after 乙's; 乙 reads the
	// conversation after 甲's question is saved and answered
	releaseSave, releaseRead := make(chan struct{}), make(chan struct{})
	h.mu.Lock()
	h.save["甲"] = releaseSave
	h.read["乙"] = releaseRead
	h.mu.Unlock()
	jia := ask("甲", "甲的问题")
	reached("甲 save")
	yi := ask("乙", "乙的问题")
	reached("乙 read")
	env.llm.answer("甲的回答")
	close(releaseSave)
	answered(jia, "甲")
	// 乙's question was saved before, but is still being answered
	check("甲", []string{"开场的问题", "开场的回答", "甲的问题"}, []string{"乙的问题"})
	env.llm.answer("乙的回答")
	close(releaseRead)
	answered(yi, "乙")
	check("乙", []string{"开场的问题", "开场的回答", "乙的问题"}, []string{"甲的问题", "甲的回答"})

	// each answer is saved for its own question
	var msgs []domain.ConversationMessage
	env.must(env.db.Where("conversation_id = ?", id).Order("created_at").Find(&msgs).Error)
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
