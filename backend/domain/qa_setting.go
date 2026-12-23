package domain

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

// Limits of the word list of one knowledge base. The list is kept in memory
// and matched against every question and answer.
const (
	MaxBlockWords      = 1000 // words
	MaxBlockWordLength = 50   // characters of one word
)

// QASettingError refuses a question answering setting (block words,
// prompts) because of its content; Message tells the administrator what to
// change.
type QASettingError struct {
	Message string
}

func (e *QASettingError) Error() string { return e.Message }

func qaSettingErrorf(format string, args ...any) error {
	return &QASettingError{Message: fmt.Sprintf(format, args...)}
}

// BlockWordsReq reads the block words of a knowledge base.
type BlockWordsReq struct {
	KBID string `json:"kb_id" query:"kb_id" validate:"required"`
}

// BlockWordsResp is the word list as stored.
type BlockWordsResp struct {
	Words []string `json:"words"` // 敏感词，没有时为空数组
}

// SaveBlockWordsReq replaces the whole word list.
type SaveBlockWordsReq struct {
	KBID string `json:"kb_id" validate:"required"`
	// 完整的词表，必传；空数组表示清空。最多 1000 个，每个最多 50 个字
	BlockWords []string `json:"block_words" validate:"required"`
}

// NormalizeBlockWords trims the words, splits pasted lines, drops empty and
// repeated ones (the order is kept) and checks the limits. Words are
// compared exactly: upper and lower case, half and full width differ, as
// when they are matched.
func NormalizeBlockWords(in []string) ([]string, error) {
	out := make([]string, 0, min(len(in), MaxBlockWords))
	seen := make(map[string]struct{}, min(len(in), MaxBlockWords))
	for _, item := range in {
		for word := range strings.FieldsFuncSeq(item, func(r rune) bool { return r == '\n' || r == '\r' }) {
			word = strings.TrimSpace(word)
			if word == "" {
				continue
			}
			if _, ok := seen[word]; ok {
				continue
			}
			if n := utf8.RuneCountInString(word); n > MaxBlockWordLength {
				return nil, qaSettingErrorf("敏感词“%s…”有 %d 个字，每个词最多 %d 个字", string([]rune(word)[:10]), n, MaxBlockWordLength)
			}
			seen[word] = struct{}{}
			out = append(out, word)
			if len(out) > MaxBlockWords {
				return nil, qaSettingErrorf("敏感词最多 %d 个", MaxBlockWords)
			}
		}
	}
	return slices.Clip(out), nil
}
