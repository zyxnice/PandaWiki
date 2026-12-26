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
	refusal := domain.BlockedQuestionAnswer
	for _, tc := range []struct {
		name string
		msgs []*domain.ConversationMessage
		want string
		// noWords: kept when there are no words (any more): only the
		// refused questions go, by their refusal
		noWords string
	}{
		{"question and its refusal", []*domain.ConversationMessage{
			msg("q1", schema.User, "正常", ""), msg("a1", schema.Assistant, "回答", "q1"),
			msg("q2", schema.User, "说说敏感词", ""), msg("a2", schema.Assistant, refusal, "q2"),
			msg("q3", schema.User, "上一个问题呢", ""),
		}, "q1 a1 q3", "q1 a1 q3"},
		{"answers in another order than their questions", []*domain.ConversationMessage{
			msg("q1", schema.User, "说说敏感词", ""), msg("q2", schema.User, "正常", ""),
			msg("a1", schema.Assistant, refusal, "q1"), msg("a2", schema.Assistant, "回答", "q2"),
			msg("q3", schema.User, "继续", ""),
		}, "q2 a2 q3", "q2 a2 q3"},
		// answered before the word was added
		{"answers stored without their question", []*domain.ConversationMessage{
			msg("q1", schema.User, "说说敏感词", ""), msg("a1", schema.Assistant, "回答", ""),
			msg("q2", schema.User, "正常", ""), msg("a2", schema.Assistant, "回答", ""),
		}, "q2 a2", "q1 a1 q2 a2"},
		{"refusal stored without its question", []*domain.ConversationMessage{
			msg("q1", schema.User, "说说敏感词", ""), msg("a1", schema.Assistant, refusal, ""),
			msg("q2", schema.User, "正常", ""), msg("a2", schema.Assistant, "回答", ""),
		}, "q2 a2", "q2 a2"},
		// saved at the same time, read back answer first (rows written
		// before the order was fixed)
		{"refusal before its question", []*domain.ConversationMessage{
			msg("q1", schema.User, "正常", ""), msg("a1", schema.Assistant, "回答", "q1"),
			msg("a2", schema.Assistant, refusal, "q2"), msg("q2", schema.User, "说说敏感词", ""),
			msg("q3", schema.User, "上一个问题呢", ""),
		}, "q1 a1 q3", "q1 a1 q3"},
		// refused for a word that is no longer on the list
		{"word taken off the list", []*domain.ConversationMessage{
			msg("q1", schema.User, "说说旧词", ""), msg("a1", schema.Assistant, refusal, "q1"),
			msg("q2", schema.User, "正常", ""), msg("a2", schema.Assistant, "回答", "q2"),
		}, "q2 a2", "q2 a2"},
		// the answers are masked, their questions were fine
		{"word in an answer only", []*domain.ConversationMessage{
			msg("a0", schema.Assistant, "敏感词", ""), msg("q1", schema.User, "正常", ""), msg("a1", schema.Assistant, "敏感词", "q1"),
		}, "a0 q1 a1", "a0 q1 a1"},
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
		if got := ids(withoutBlockedQuestions(tc.msgs, nil)); got != tc.noWords {
			t.Errorf("%s: no words: %s, want %s", tc.name, got, tc.noWords)
		}
	}
}

// The question answered is the one asked, wherever it is among the messages
// of its conversation; its history is what was saved before it, without the
// questions still being answered (here q9) that have no answer there.
func TestQuestionWithHistory(t *testing.T) {
	msg := func(id string, role schema.RoleType, parent string) *domain.ConversationMessage {
		return &domain.ConversationMessage{ID: id, Role: role, Content: id, ParentID: parent}
	}
	ids := func(msgs []*domain.ConversationMessage) string {
		var out []string
		for _, m := range msgs {
			out = append(out, m.ID)
		}
		return strings.Join(out, " ")
	}
	answering := func(id string) bool { return id == "q9" }
	for _, tc := range []struct {
		name     string
		msgs     []*domain.ConversationMessage
		question string
		want     string // the history; "-": the question is not there
	}{
		{"last", []*domain.ConversationMessage{
			msg("q1", schema.User, ""), msg("a1", schema.Assistant, "q1"), msg("q2", schema.User, ""),
		}, "q2", "q1 a1"},
		// asked at the same time in another tab, saved after this one
		{"another question saved later", []*domain.ConversationMessage{
			msg("q1", schema.User, ""), msg("a1", schema.Assistant, "q1"), msg("q2", schema.User, ""), msg("q9", schema.User, ""),
		}, "q2", "q1 a1"},
		{"another question answered first", []*domain.ConversationMessage{
			msg("q1", schema.User, ""), msg("q2", schema.User, ""), msg("a2", schema.Assistant, "q2"),
		}, "q1", ""},
		// saved before this one, still being answered
		{"another question without its answer yet", []*domain.ConversationMessage{
			msg("q1", schema.User, ""), msg("a1", schema.Assistant, "q1"), msg("q9", schema.User, ""), msg("q3", schema.User, ""),
		}, "q3", "q1 a1"},
		// its answer saved, not yet done
		{"another question answered before this one", []*domain.ConversationMessage{
			msg("q9", schema.User, ""), msg("a9", schema.Assistant, "q9"), msg("q3", schema.User, ""),
		}, "q3", "q9 a9"},
		// stopped, the asker left or the answer failed: the next question
		// may build on it
		{"question that was not answered", []*domain.ConversationMessage{
			msg("q1", schema.User, ""), msg("a1", schema.Assistant, "q1"), msg("q2", schema.User, ""), msg("q3", schema.User, ""),
		}, "q3", "q1 a1 q2"},
		{"answer saved after this question", []*domain.ConversationMessage{
			msg("q9", schema.User, ""), msg("q2", schema.User, ""), msg("a9", schema.Assistant, "q9"),
		}, "q2", ""},
		// answered (and no longer recorded) by the time this one was read
		{"another question answered after this one was saved", []*domain.ConversationMessage{
			msg("q1", schema.User, ""), msg("a1", schema.Assistant, "q1"), msg("q4", schema.User, ""), msg("q2", schema.User, ""), msg("a4", schema.Assistant, "q4"),
		}, "q2", "q1 a1"},
		{"older version answer saved after this question", []*domain.ConversationMessage{
			msg("q4", schema.User, ""), msg("q2", schema.User, ""), msg("a2x", schema.Assistant, ""),
		}, "q2", "q4"},
		{"answers of an older version", []*domain.ConversationMessage{
			msg("q9", schema.User, ""), msg("a1", schema.Assistant, ""), msg("q2", schema.User, ""), msg("q3", schema.User, ""),
		}, "q3", "q9 a1 q2"},
		{"not there", []*domain.ConversationMessage{msg("q1", schema.User, "")}, "q2", "-"},
		{"an answer of that id", []*domain.ConversationMessage{msg("q1", schema.User, ""), msg("a1", schema.Assistant, "q1")}, "a1", "-"},
	} {
		question, history := questionWithHistory(tc.msgs, tc.question)
		if question == nil {
			if tc.want != "-" {
				t.Errorf("%s: question not found", tc.name)
			}
			continue
		}
		if question.ID != tc.question {
			t.Errorf("%s: question %s", tc.name, question.ID)
		}
		if got := ids(withoutQuestionsBeingAnswered(history, tc.msgs, answering)); got != tc.want {
			t.Errorf("%s: history %q, want %q", tc.name, got, tc.want)
		}
		// the question is put after its history: the messages stay as read
		before := ids(tc.msgs)
		_ = append(history, msg("x", schema.User, ""))
		if ids(tc.msgs) != before {
			t.Errorf("%s: the messages changed: %s", tc.name, ids(tc.msgs))
		}
	}
}

// A question is recorded as being answered until its stream is done with
// it, also when that is a panic.
func TestAnsweringQuestions(t *testing.T) {
	var a answeringQuestions
	if a.has("q1") {
		t.Fatal("nothing recorded")
	}
	ctx := context.Background()
	done1 := a.start(ctx, "q1")
	done2 := a.start(ctx, "q2")
	if !a.has("q1") || !a.has("q2") {
		t.Fatal("not recorded")
	}
	done1()
	if a.has("q1") || !a.has("q2") {
		t.Fatal("q1 still recorded, or q2 no longer")
	}
	done2()
	func() {
		defer func() { _ = recover() }()
		defer a.start(ctx, "q3")()
		panic("boom")
	}()
	if a.has("q3") || len(a.ids) != 0 {
		t.Fatalf("left recorded: %v", a.ids)
	}
	// stopped: no longer being answered, before its stream ends
	stopped, stop := context.WithCancel(ctx)
	done4 := a.start(stopped, "q4")
	if !a.has("q4") {
		t.Fatal("q4 not recorded")
	}
	stop()
	if a.has("q4") {
		t.Fatal("q4 still being answered after its request was cancelled")
	}
	done4()
}
