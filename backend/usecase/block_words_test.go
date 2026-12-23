package usecase

import (
	"context"
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"

	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/utils"
)

// streamAnswer sends the pieces through the answer filter and returns what
// the client gets and what is stored; both must be the same.
func streamAnswer(t *testing.T, words, pieces []string) string {
	t.Helper()
	var stored string
	ch := make(chan domain.SSEEvent, 100)
	onChunk, flush := (&ChatUsecase{}).CreateAcOnChunk(&stored, ch, utils.NewDFAInstance(words))
	for _, p := range pieces {
		if err := onChunk(context.Background(), "data", p); err != nil {
			t.Fatal(err)
		}
	}
	if flush != nil {
		flush(context.Background(), "data")
	}
	close(ch)
	var sent strings.Builder
	for ev := range ch {
		sent.WriteString(ev.Content)
	}
	if sent.String() != stored {
		t.Fatalf("sent %q, stored %q", sent.String(), stored)
	}
	return stored
}

// Whatever way the model splits its answer into chunks, no word gets
// through, only characters of a word are replaced, and an answer without
// one is sent unchanged.
func TestAnswerFilterEverySplit(t *testing.T) {
	const mask = '🚫'
	for _, tc := range []struct {
		name   string
		words  []string
		answer string
		want   string
	}{
		{"no words set", nil, "敏感词照常出现", "敏感词照常出现"},
		{"no word in it", []string{"敏感词", "很长很长的一个词"}, "敏感的词，不拦😀ab", "敏感的词，不拦😀ab"},
		{"words", []string{"敏感词", "Abc"}, "说敏感词和Abc、abc", "说🚫🚫🚫和🚫🚫🚫、abc"},
		{"at both ends", []string{"甲乙", "丙"}, "甲乙一二三丙", "🚫🚫一二三🚫"},
		{"only part of a word at the end", []string{"甲乙丙"}, "一甲乙丙甲乙", "一🚫🚫🚫甲乙"},
		{"half and full width", []string{"ＡＢ"}, "ABＡＢAB", "AB🚫🚫AB"},
		{"one inside another", []string{"甲乙", "甲乙丙丁"}, "一甲乙丙丁二甲乙", "一🚫🚫🚫🚫二🚫🚫"},
		{"the longer one only starts", []string{"甲乙", "甲乙丙丁"}, "一甲乙丙二", "一🚫🚫丙二"},
		{"one at the end of another", []string{"丙丁", "甲乙丙丁"}, "一甲乙丙丁二丙丁", "一🚫🚫🚫🚫二🚫🚫"},
		{"overlapping", []string{"甲乙丙", "丙丁", "乙"}, "甲乙丙丁一丙丁", "🚫🚫🚫🚫一🚫🚫"},
		{"a word overlapping itself", []string{"甲乙甲"}, "甲乙甲乙甲丙", "🚫🚫🚫🚫🚫丙"},
		{"answer shorter than the longest word", []string{"一二三四五六七", "甲乙"}, "丙甲乙", "丙🚫🚫"},
		{"line breaks", []string{"甲 乙"}, "甲\n甲 乙\n乙", "甲\n🚫🚫🚫\n乙"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runes := []rune(tc.answer)
			inWord := make([]bool, len(runes)) // characters that belong to a word
			for _, w := range tc.words {
				n := len([]rune(w))
				for i := 0; i+n <= len(runes); i++ {
					if string(runes[i:i+n]) == w {
						for k := i; k < i+n; k++ {
							inWord[k] = true
						}
					}
				}
			}
			// bit i set: a new chunk starts after character i
			for split := range 1 << (len(runes) - 1) {
				var pieces []string
				start := 0
				for i := range runes {
					if i == len(runes)-1 || split&(1<<i) != 0 {
						pieces = append(pieces, string(runes[start:i+1]))
						start = i + 1
					}
				}
				got := streamAnswer(t, tc.words, pieces)
				if got != tc.want {
					t.Fatalf("%q: got %q, want %q", pieces, got, tc.want)
				}
				for _, w := range tc.words {
					if strings.Contains(got, w) {
						t.Fatalf("%q: %q got through: %q", pieces, w, got)
					}
				}
				out := []rune(got)
				if len(out) != len(runes) {
					t.Fatalf("%q: %d characters became %d: %q", pieces, len(runes), len(out), got)
				}
				for i, r := range out {
					if r != runes[i] && (r != mask || !inWord[i]) {
						t.Fatalf("%q: character %d of %q changed without a word there: %q", pieces, i, tc.answer, got)
					}
				}
			}
		})
	}
}

// The messages of a conversation that are given to the model with the next
// question.
func TestWithoutBlockedQuestions(t *testing.T) {
	filter := utils.NewDFAInstance([]string{"敏感词"})
	msg := func(id string, role schema.RoleType, content, parent string) *domain.ConversationMessage {
		return &domain.ConversationMessage{ID: id, Role: role, Content: content, ParentID: parent}
	}
	for _, tc := range []struct {
		name string
		msgs []*domain.ConversationMessage
		want string
	}{
		{"question and its refusal", []*domain.ConversationMessage{
			msg("q1", schema.User, "正常", ""), msg("a1", schema.Assistant, "回答", "q1"),
			msg("q2", schema.User, "说说敏感词", ""), msg("a2", schema.Assistant, "拒答", "q2"),
			msg("q3", schema.User, "上一个问题呢", ""),
		}, "q1 a1 q3"},
		{"answers in another order than their questions", []*domain.ConversationMessage{
			msg("q1", schema.User, "说说敏感词", ""), msg("q2", schema.User, "正常", ""),
			msg("a1", schema.Assistant, "拒答", "q1"), msg("a2", schema.Assistant, "回答", "q2"),
			msg("q3", schema.User, "继续", ""),
		}, "q2 a2 q3"},
		{"answers stored without their question", []*domain.ConversationMessage{
			msg("q1", schema.User, "说说敏感词", ""), msg("a1", schema.Assistant, "回答", ""),
			msg("q2", schema.User, "正常", ""), msg("a2", schema.Assistant, "回答", ""),
		}, "q2 a2"},
		// the answers are masked, their questions were fine
		{"word in an answer only", []*domain.ConversationMessage{
			msg("a0", schema.Assistant, "敏感词", ""), msg("q1", schema.User, "正常", ""), msg("a1", schema.Assistant, "敏感词", "q1"),
		}, "a0 q1 a1"},
	} {
		ids := func(msgs []*domain.ConversationMessage) string {
			var out []string
			for _, m := range msgs {
				out = append(out, m.ID)
			}
			return strings.Join(out, " ")
		}
		if got := ids(withoutBlockedQuestions(tc.msgs, filter)); got != tc.want {
			t.Errorf("%s: %s, want %s", tc.name, got, tc.want)
		}
		if got := withoutBlockedQuestions(tc.msgs, nil); len(got) != len(tc.msgs) {
			t.Errorf("%s: no words, but only %s kept", tc.name, ids(got))
		}
	}
}
