package usecase

import (
	"context"
	"strings"
	"testing"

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
		want   string // "" : only the rules below (words that overlap)
	}{
		{"no words set", nil, "敏感词照常出现", "敏感词照常出现"},
		{"no word in it", []string{"敏感词", "很长很长的一个词"}, "敏感的词，不拦😀ab", "敏感的词，不拦😀ab"},
		{"words", []string{"敏感词", "Abc"}, "说敏感词和Abc、abc", "说🚫🚫🚫和🚫🚫🚫、abc"},
		{"at both ends", []string{"甲乙", "丙"}, "甲乙一二三丙", "🚫🚫一二三🚫"},
		{"only part of a word at the end", []string{"甲乙丙"}, "一甲乙丙甲乙", "一🚫🚫🚫甲乙"},
		{"half and full width", []string{"ＡＢ"}, "ABＡＢAB", "AB🚫🚫AB"},
		{"one inside another", []string{"甲乙", "甲乙丙丁"}, "一甲乙丙丁二甲乙", ""},
		{"overlapping", []string{"甲乙丙", "丙丁", "乙"}, "甲乙丙丁一丙丁", ""},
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
				if tc.want != "" && got != tc.want {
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
