package builtin

import (
	_ "embed"
	"strings"
	"sync"
	"unicode/utf8"
)

//go:embed twocharwords.txt
var twoCharWordList string

// twoCharWords has the second characters of the common Chinese words of two
// characters by the first one. It is read when the first search needs it.
var twoCharWords = sync.OnceValue(func() map[rune]string {
	words := make(map[rune]string, 5000)
	for line := range strings.Lines(twoCharWordList) {
		if first, size := utf8.DecodeRuneInString(line); isCJK(first) {
			words[first] = strings.TrimSpace(line[size:])
		}
	}
	return words
})

// isTwoCharWord reports whether two characters are a common word: 发货 and 今年
// are, 请年 and 工年 are not, they are next to each other only because one word
// ends and another begins there. The names and terms of a company are not in
// the list.
func isTwoCharWord(first, second rune) bool {
	return first > 0 && second > 0 && strings.ContainsRune(twoCharWords()[first], second)
}
