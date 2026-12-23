//go:build integration

package share

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/chaitin/panda-wiki/domain"
	pgrepo "github.com/chaitin/panda-wiki/repo/pg"
)

// The block words and the prompt of a knowledge base in a real question:
// the visitor's question goes through retrieval and a (fake) model.

func (env *accessEnv) setting(kbID, key, value string) {
	env.t.Helper()
	env.must(env.db.Where(map[string]any{"kb_id": kbID, "key": key}).Delete(&domain.Setting{}).Error)
	env.must(env.db.Create(&domain.Setting{KBID: kbID, Key: key, Value: []byte(value)}).Error)
}

func (env *accessEnv) question(kbID, text string) []domain.SSEEvent {
	env.t.Helper()
	return env.chat(&domain.ChatRequest{KBID: kbID, AppType: domain.AppTypeWeb, Message: text, RemoteIP: "203.0.113.7"})
}

func answerOf(events []domain.SSEEvent) string {
	var sb strings.Builder
	for _, ev := range events {
		if ev.Type == "data" {
			sb.WriteString(ev.Content)
		}
	}
	return sb.String()
}

func TestIntegrationChatBlockWords(t *testing.T) {
	env := newAccessEnv(t)
	kb := env.k0.ID
	t.Cleanup(func() { env.db.Where("kb_id = ?", kb).Delete(&domain.Setting{}) })
	// stored by an earlier version or another process: nothing was loaded
	// when this process started
	env.setting(kb, domain.SettingBlockWords, `{"words":["禁用词","Secret"]}`)

	// in the question: not answered, the model is not called
	calls := env.llm.count()
	events := env.question(kb, "请解释禁用词 "+uuid.NewString())
	if last := events[len(events)-1]; last.Type != "error" || !strings.Contains(last.Content, "敏感词") {
		t.Fatalf("question with a block word: %s", eventsJSON(events))
	}
	if env.llm.count() != calls {
		t.Fatal("the model was called for a blocked question")
	}

	// in the answer, split between chunks: masked in the stream and in the
	// stored answer; other text, and another case, stays
	pieces := []string{"这是禁", "用", "词，Sec", "ret 和 secret，", "禁用别的"}
	env.llm.answer(pieces...)
	const want = "这是🚫🚫🚫，🚫🚫🚫🚫🚫🚫 和 secret，禁用别的"
	events = env.question(kb, "正常的问题 "+uuid.NewString())
	if got := answerOf(events); got != want || !hasType(events, "done") {
		t.Fatalf("answer %q, want %q: %s", got, want, eventsJSON(events))
	}
	var stored domain.ConversationMessage
	env.must(env.db.Where("conversation_id = ? AND role = ?", eventOf(events, "conversation_id"), "assistant").First(&stored).Error)
	if stored.Content != want {
		t.Fatalf("stored answer %q", stored.Content)
	}

	// another knowledge base is not filtered
	if got := answerOf(env.question(env.k1.ID, "禁用词 "+uuid.NewString())); got != strings.Join(pieces, "") {
		t.Fatalf("knowledge base without words: %q", got)
	}

	// saved through the settings (this process): the next question already
	// uses the new list, and an empty one filters nothing
	env.must(env.words.SaveBlockWords(env.ctx, kb, []string{"别的"}))
	if got := answerOf(env.question(kb, "禁用词 "+uuid.NewString())); got != "这是禁用词，Secret 和 secret，禁用🚫🚫" {
		t.Fatalf("answer after saving another list: %q", got)
	}
	env.must(env.words.SaveBlockWords(env.ctx, kb, nil))
	if got := answerOf(env.question(kb, "别的 "+uuid.NewString())); got != strings.Join(pieces, "") {
		t.Fatalf("answer after clearing the list: %q", got)
	}

	// the documents and the search are not filtered
	env.setting(kb, domain.SettingBlockWords, `{"words":["title"]}`)
	found, err := env.chatUC.Search(env.ctx, &domain.ChatSearchReq{KBID: kb, Message: "title"})
	env.must(err)
	b, _ := json.Marshal(found)
	env.assertHas("search with a block word", string(b), mk(env.tag, "D0", "title"))
}

func TestIntegrationChatPrompt(t *testing.T) {
	env := newAccessEnv(t)
	kb := env.k0.ID
	t.Cleanup(func() { env.db.Where("kb_id = ?", kb).Delete(&domain.Setting{}) })
	const builtIn = "你是一个专业的AI知识库问答助手"
	if !strings.Contains(domain.SystemDefaultPrompt, builtIn) {
		t.Fatal("the default prompt no longer contains the text this test looks for")
	}
	ask := func() string {
		t.Helper()
		events := env.question(kb, "问题 "+uuid.NewString())
		if !hasType(events, "done") || answerOf(events) == "" {
			t.Fatalf("not answered: %s", eventsJSON(events))
		}
		return env.llm.last()
	}

	if got := ask(); !strings.Contains(got, builtIn) {
		t.Fatalf("no setting: prompt %q", got)
	}
	env.setting(kb, domain.SettingKeySystemPrompt, `{"content":"自定义：{{.Question}}｜{{\"{{\"}}｜{{.Documents}}"}`)
	if got := ask(); !strings.Contains(got, "自定义：") || !strings.Contains(got, "｜{{｜") || !strings.Contains(got, mk(env.tag, "D0", "content")) || strings.Contains(got, builtIn) {
		t.Fatalf("custom prompt: %q", got)
	}

	// settings that cannot be used (stored before they were checked, or
	// changed in the database): answered with the default prompt, and logged
	for name, value := range map[string]string{
		"does not parse":      `{"content":"坏的 {{ 模板"}`,
		"unknown variable":    `{"content":"坏的 {{.Name}}"}`,
		"unknown function":    `{"content":"坏的 {{foo}}"}`,
		"renders to nothing":  `{"content":"{{/* 只有注释 */}}"}`,
		"fails when rendered": `{"content":"坏的 {{index .Question 100000}}"}`,
		"wrong type":          `{"content":{"a":1}}`,
		"blank":               `{"content":"  \n "}`,
	} {
		t.Run(name, func(t *testing.T) {
			env.setting(kb, domain.SettingKeySystemPrompt, value)
			var logged bytes.Buffer
			old := env.logger.Logger
			env.logger.Logger = slog.New(slog.NewTextHandler(&logged, nil))
			env.wire()
			got := ask()
			env.logger.Logger = old
			if !strings.Contains(got, builtIn) || strings.Contains(got, "坏的") {
				t.Fatalf("prompt %q", got)
			}
			if name != "blank" && (!strings.Contains(logged.String(), "using the default prompt") || !strings.Contains(logged.String(), kb)) {
				t.Fatalf("not logged: %s", logged.String())
			}
		})
	}
	env.wire()

	// a bot's own prompt goes through the same check
	req := &domain.ChatRequest{KBID: kb, AppType: domain.AppTypeWeb, Message: "问题 " + uuid.NewString(), RemoteIP: "203.0.113.7", Prompt: "机器人 {{.Nope}}"}
	if events := env.chat(req); !hasType(events, "done") || !strings.Contains(env.llm.last(), builtIn) {
		t.Fatalf("bot prompt that does not render: %s", eventsJSON(events))
	}

	// the summary prompt is sent as it is, whatever it contains
	prompts := pgrepo.NewPromptRepo(env.db, env.logger)
	env.setting(kb, domain.SettingKeySystemPrompt, `{"summary_content":"摘要 {{ 原样"}`)
	if got, err := prompts.GetSummaryPrompt(env.ctx, kb); err != nil || got != "摘要 {{ 原样" {
		t.Fatalf("summary prompt %q, %v", got, err)
	}
}
