package builtin

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"math"
	"math/bits"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The document search ("仅搜索文档" on the front end) lists documents
// instead of collecting chunks for an answer: SearchRequest.ListableDocs.
// The similarity a real embedding model gives unrelated text is often above
// any usable threshold, and merging the vector and the keyword list by rank
// alone can push a document down whose title is what was typed. So the
// reranked candidates are sorted once more by how much of the search text
// they contain (matchTier), and the page can tell the documents that match
// from those that are only similar (Result.Direct).
//
// The search looks at nothing but the documents the searcher may open, from
// the first step on: other documents take no place in any list, and what is
// in them changes neither the order nor what counts as a direct match.

// matchTier is how a document matches the search text; the lower the
// better. Within a tier the reranked order stays.
type matchTier int

const (
	tierTitle      matchTier = iota // the title contains the whole search text
	tierTitleWords                  // the title has enough of its words
	tierTextWords                   // a chunk (with its title and headings) does
	tierRelated                     // similar only
)

const (
	// directCoverage is the share of the search text (docQuery.coverage,
	// 0 to 1, rare words weigh more) that the title or the text of a
	// document must contain to count as a direct match. 0.5: at least half
	// of what was typed. Lower lists documents that share only an everyday
	// word with the search, higher loses questions typed as a sentence.
	directCoverage = 0.5
	// coverageError: how rare the words are is an estimate where not every
	// chunk that may have them is read. Exactly half of the search text comes
	// out a little lower then, and still counts as half.
	coverageError = 0.01
	// maxDocQueryRunes: the words of a longer search text are ignored after
	// this many characters (the embedding model gets all of it).
	maxDocQueryRunes = 500
	// usualMistakes is the share of the chunks whose filter passes a word
	// that is not in them, maxMistakes the same for all but a few in a hundred
	// words: the terms of a chunk do not set the bits of its filter evenly.
	usualMistakes = 0.012
	maxMistakes   = 0.06
	// Only the text tells whether a filter is right. So when the most
	// promising chunks turn out to be fewer than enoughDocs documents that are
	// direct matches, the texts of moreTexts others are read, with one more
	// statement by primary key. Documents that only share an everyday word
	// with the search do not count: for "jenkins 部署" the vector finds any
	// number about 部署. The others are those that may be a direct match
	// (docQuery.worthReading). That is about all that pass a word which is in
	// few documents of 10,000 chunks: 120 by mistake, or 240 for a word in
	// Latin letters, which is looked for in both widths. In a much larger
	// knowledge base a rare word may be missed in a text (not in a title)
	// unless the vector finds it.
	enoughDocs = 30
	moreTexts  = chunkTextsBatch
	// mayBeDirect is the least coverage, going by the filter, of a chunk worth
	// reading for a word the filters are often wrong about. It is less than
	// directCoverage because it is not known well how rare such a word is
	// until its chunks are read.
	mayBeDirect = 0.8 * directCoverage
	// maxPassing chunks are kept in memory to choose the others from, once
	// the first ones have told how rare each word is.
	maxPassing = 2000
)

// fillers carry no meaning in a question ("请问…怎么…", "how to …"): they do
// not count for or against a match, unless the search text consists of
// nothing else. The Chinese ones are whole words, found longest first, and
// single characters that are (nearly) never part of another word.
var fillers = wordSet(`
	请问 请教 请帮 请告诉 帮我 帮忙 告诉我 想知道 麻烦 谢谢 看一下 说一下 问一下 查一下 讲一下 介绍一下
	怎么 怎么样 怎样 如何 为什么 为何 什么 什么样 什么时候 何时 是否 能否 可否 有没有 是不是 能不能 会不会 要不要 可不可以
	哪里 哪儿 哪些 哪个 哪天 哪位 哪种 在哪 在哪里 在哪儿 有哪些 有什么 多少 多久 多长时间 有多少 几个 几天 几次 几点 几号
	我们 你们 他们 咱们 我想 我要 这个 这些 这里 这样 那个 那些 那里 那么 可以 需要
	的 了 吗 呢 吧 啊 呀 嘛 么 是 我 你 您 谁 哪 这 很 啥 咋
	a an the is are do does can i my to of in on for and or with how what when where which who why`)

// fillerExceptions are words that end or begin a filler by accident: "请问" in
// "申请问题", "可以" in "许可以外".
var fillerExceptions = wordSet(`目的 标的 的士 了解 了结 自我 申请 邀请 聘请 许可 认可 网吧 酒吧 贴吧 吧台`)

// functionChars are words of their own ("和", "在", "要") as often as part of
// another one (和解, 在职, 纪要, 请假, 会议, 地址, 个人, 办公, 功能). Whether they
// count depends on the documents, see docQuery.weigh.
const functionChars = "请问在有和与及或把被让给从向到去来就都也还又才只再最几多少如何为要会能可想他她它们那些个一下上里内中前后时没不办样地得着过" +
	"用做找看说对应该已将所其之并而但由于以等"

const maxFillerRunes = 4 // of the longest Chinese entry in fillers

func wordSet(words string) map[string]bool {
	set := map[string]bool{}
	for _, w := range strings.Fields(words) {
		set[w] = true
	}
	return set
}

// docQuery is a search text prepared for matching documents.
type docQuery struct {
	text    string // normalizeText
	compact string // text without spaces
	// wholeWord: at most two letters or digits ("AI", "v2"), which count
	// only as a word of their own, not inside another one ("email")
	wholeWord bool
	// acrossSpaces: also found where the title has a space or punctuation
	// that the search text lacks, or the other way round. Not for two or
	// three characters of one kind: "日报" is not in "工作日 报告".
	acrossSpaces bool

	terms []queryTerm
	latin uint64 // bit i: terms[i] is also looked for in full width
	units []queryUnit
	total float64 // of the units' weights
	// bit i: filters often pass terms[i] by mistake. Two Chinese characters
	// are tested one by one as well, which leaves few mistakes.
	unsure uint64

	doubts []doubt // set by weigh
	seen   *seen   // nil: no text read yet
}

// doubt is three characters that may be a word: 年休假 in "请年休假" is one where
// no document has 请年, but 货流程 in "退货流程" is only the end of 发货流程. Both
// halves of it are in some document.
type doubt struct {
	word string
	term uint64 // of its first two characters
}

// seen is what the texts read for a search tell about the doubts.
type seen struct {
	pairs map[string]bool // two characters that are a word somewhere (发货)
	none  uint64          // the terms of the doubts that are a word nowhere
}

// queryUnit is one Chinese character or one word of the search text. A
// character is found with the two-character word it is part of (findWords), so
// "年假流程" is all found in "年假申请流程" although "假流" is not.
type queryUnit struct {
	terms    uint64 // bit i: docQuery.terms[i] contains it
	pair     uint64 // the one of them made of this character and the next, or 0
	found    uint64 // the terms it is found with, set by weigh
	size     float64
	weight   float64 // set by weigh
	function bool    // one of the functionChars
	beside   []int   // then: the units of the other characters next to it
}

// normalizeText makes two spellings of the same text equal: lower case,
// full-width letters and digits as half-width ones, and one space for
// everything that is not a letter or digit. "+" and "#" stay (C++, C#).
func normalizeText(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	space := false
	for _, r := range s {
		if r >= '！' && r <= '～' { // U+FF01 to U+FF5E: full-width ASCII
			r -= '！' - '!'
		}
		if !isCJK(r) && !isWordRune(r) && r != '+' && r != '#' {
			space = b.Len() > 0
			continue
		}
		if space {
			b.WriteByte(' ')
			space = false
		}
		b.WriteRune(unicode.ToLower(r))
	}
	return b.String()
}

// fullWidth turns the letters and digits of ASCII into full-width ones.
func fullWidth(s string) string {
	return strings.Map(func(r rune) rune {
		if r > ' ' && r <= '~' {
			return r + '！' - '!'
		}
		return r
	}, s)
}

// isWordRune: part of a word in a script written with spaces.
func isWordRune(r rune) bool { return (unicode.IsLetter(r) || unicode.IsDigit(r)) && !isCJK(r) }

// newDocQuery returns nil when the text has nothing to search for
// (punctuation only).
func newDocQuery(query string) *docQuery {
	if r := []rune(query); len(r) > maxDocQueryRunes {
		query = string(r[:maxDocQueryRunes])
	}
	text := normalizeText(query)
	if strings.Trim(text, "+# ") == "" {
		return nil
	}
	q := &docQuery{text: text, compact: strings.ReplaceAll(text, " ", ""), terms: queryTerms(text)}
	bit := make(map[string]uint64, maxQueryTerms)
	for i, t := range q.terms {
		bit[t.text] = 1 << i
		if wide := fullWidth(t.text); wide != t.text {
			q.terms[i].wide = termHash(wide)
			q.latin |= 1 << i
		}
		if r := []rune(t.text); len(r) == 2 && isCJK(r[0]) {
			q.terms[i].parts = [2]uint64{termHash(string(r[0])), termHash(string(r[1]))}
		}
	}

	runes := []rune(text)
	hasCJK, hasOther := false, false
	for i, end := 0, 0; i < len(runes); i = end {
		end = i + 1
		switch {
		case isCJK(runes[i]):
			hasCJK = true
			for end < len(runes) && isCJK(runes[end]) {
				end++
			}
			q.addRun(runes[i:end], bit)
		case isWordRune(runes[i]):
			hasOther = true
			for end < len(runes) && isWordRune(runes[end]) {
				end++
			}
			// counts like a Chinese word of two characters; no term: a single letter
			if w := string(runes[i:end]); bit[w] != 0 && !fillers[w] {
				q.units = append(q.units, queryUnit{terms: bit[w], size: 2})
			}
		}
	}
	for i := range q.terms {
		if q.terms[i].parts[0] == 0 {
			q.unsure |= 1 << i
		}
	}
	if len(q.units) == 0 { // fillers only: look for those
		for i := range q.terms {
			q.units = append(q.units, queryUnit{terms: 1 << i, size: 1})
		}
	}
	n := utf8.RuneCountInString(q.compact)
	q.wholeWord = !hasCJK && n <= 2
	q.acrossSpaces = n >= 4 || hasCJK && hasOther || len(text) != len(q.compact)
	return q
}

// addRun adds the units of a run of Chinese characters: those of the parts
// between the fillers.
func (q *docQuery) addRun(run []rune, bit map[string]uint64) {
	filler := make([]bool, len(run))
	for i := 0; i < len(run); {
		n := 1
		for l := min(maxFillerRunes, len(run)-i); l > 0; l-- {
			w := string(run[i : i+l])
			if fillerExceptions[w] {
				n = l
				break
			}
			if fillers[w] {
				for k := i; k < i+l; k++ {
					filler[k] = true
				}
				n = l
				break
			}
		}
		i += n
	}
	for from, end := 0, 0; from < len(run); from = end {
		end = from + 1
		if filler[from] {
			continue
		}
		for end < len(run) && !filler[end] {
			end++
		}
		if end == from+1 && len(run) > 1 {
			// a character left alone between fillers: "锁" in "锁的密码", but
			// not "办" in "怎么办"
			w := string(run[from])
			if strings.Contains(functionChars, w) {
				continue
			}
			if bit[w] == 0 && len(q.terms) < maxQueryTerms {
				bit[w] = 1 << len(q.terms)
				q.terms = append(q.terms, queryTerm{text: w, hash: termHash(w)})
			}
		}
		q.addPart(run, from, end, bit)
	}
}

// addPart adds the units of run[from:end].
func (q *docQuery) addPart(run []rune, from, end int, bit map[string]uint64) {
	first := len(q.units)
	for k := from; k < end; k++ {
		var m uint64
		if end == from+1 {
			m = bit[string(run[k])]
		}
		if k > 0 {
			m |= bit[string(run[k-1:k+1])]
		}
		if k+1 < len(run) {
			m |= bit[string(run[k:k+2])]
		}
		if m == 0 {
			break // beyond the terms
		}
		u := queryUnit{terms: m, size: 1, function: strings.ContainsRune(functionChars, run[k])}
		if k+1 < end {
			u.pair = bit[string(run[k:k+2])]
		}
		q.units = append(q.units, u)
	}
	for i := first; i < len(q.units); i++ {
		if !q.units[i].function {
			continue
		}
		for _, b := range []int{i - 1, i + 1} {
			if b >= first && b < len(q.units) && !q.units[b].function {
				q.units[i].beside = append(q.units[i].beside, b)
			}
		}
	}
}

// estimate returns in how many of the n chunks the terms are, given how
// many filters pass them. A word that passes no more often than it may by
// mistake counts as very rare: then the chunks that pass it are read first,
// and docCandidates finds out how rare it really is. Taken for a common word
// it would never be looked at.
func (q *docQuery) estimate(passes []float64, n float64) []float64 {
	atMost := maxMistakes * n
	atMost += 3 * math.Sqrt(atMost) // standard deviations
	df := slices.Clone(passes)
	for t := range df {
		switch {
		case q.unsure&(1<<t) == 0:
		case df[t] <= atMost:
			df[t] = 0
		case q.terms[t].wide != 0:
			df[t] -= 2 * usualMistakes * n
		default:
			df[t] -= usualMistakes * n
		}
	}
	return df
}

// weighTexts is weigh once texts have been read: they tell which of the
// doubts are words.
//
// The first character of 货流程 belongs to the one before it in "发货流程", where
// 发货 is a word. It is one when nothing follows it somewhere ("尚未发货。"), or
// when what stands before it and what follows it both vary ("发货流程", "已发货物").
// Not so 理年 in "办理年休假" and "办理年假".
func (q *docQuery) weighTexts(texts []string, df []float64, n float64) {
	q.seen = nil
	q.weigh(df, n)
	if len(q.doubts) == 0 {
		return
	}
	type sides struct{ before, after map[rune]bool } // 0: punctuation, a filler or nothing
	now := &seen{pairs: map[string]bool{}}
	for _, d := range q.doubts {
		_, size := utf8.DecodeRuneInString(d.word)
		pairs := map[rune]sides{} // the pairs ending with the first character of the doubt
		for _, text := range texts {
			eachIndex(text, d.word[:size], func(i int) bool {
				r, width := utf8.DecodeLastRuneInString(text[:i])
				if !isCJK(r) {
					return true
				}
				before, _ := utf8.DecodeLastRuneInString(text[:i-width])
				if !isCJK(before) {
					before = 0
				}
				after, _ := utf8.DecodeRuneInString(text[i+size:])
				if !isCJK(after) || fillers[string(after)] {
					after = 0
				}
				p, ok := pairs[r]
				if !ok {
					p = sides{map[rune]bool{}, map[rune]bool{}}
					pairs[r] = p
				}
				p.before[before], p.after[after] = true, true
				return true
			})
		}
		for r, p := range pairs {
			// "请年假" and "申请年休假" say nothing about 请年: 请 is a word itself
			alone := strings.ContainsRune(functionChars, r) || fillers[string(r)]
			if p.after[0] || !alone && len(p.before) > 1 && len(p.after) > 1 {
				now.pairs[string(r)+d.word[:size]] = true
			}
		}
	}
	q.seen = now
	for _, d := range q.doubts {
		if !slices.ContainsFunc(texts, func(text string) bool { return now.isWord(text, d.word) }) {
			now.none |= d.term
		}
	}
	if now.none != 0 {
		q.weigh(df, n)
	}
}

// isWord reports whether the three characters of a doubt are a word somewhere
// in the text, as far as can be told without a dictionary.
func (s *seen) isWord(text, word string) bool {
	_, size := utf8.DecodeRuneInString(word)
	found := false
	eachIndex(text, word, func(i int) bool {
		before, _ := utf8.DecodeLastRuneInString(text[:i])
		found = !isCJK(before) || !s.pairs[string(before)+word[:size]]
		return !found
	})
	return found
}

// words returns the terms found in a text without those of the doubts that
// are not a word there.
func (q *docQuery) words(text string, found uint64) uint64 {
	if q.seen == nil {
		return found
	}
	for _, d := range q.doubts {
		if found&d.term != 0 && !q.seen.isWord(text, d.word) {
			found &^= d.term
		}
	}
	return found
}

// eachIndex calls f with the places of word in text, until f returns false.
func eachIndex(text, word string, f func(i int) bool) {
	for from := 0; ; {
		i := strings.Index(text[from:], word)
		if i < 0 || !f(from+i) {
			return
		}
		from += i + len(word)
	}
}

// weigh sets the weights from the number of chunks that contain the terms,
// df of n.
//
// Neither of its terms being in any document is what happens to a function
// word: "费和" and "和交" in "住宿费和交通费". Such a character does not count,
// unless the one next to it is in no document either and they may be a word
// together (请假 where no document is about it).
func (q *docQuery) weigh(df []float64, n float64) {
	for t := range q.terms {
		q.terms[t].idf = idf(n, df[t])
	}
	q.findWords(df)
	known := make([]bool, len(q.units)) // in some document
	for i := range q.units {
		u := &q.units[i]
		u.weight = 0
		for t := range q.terms {
			if u.found&(1<<t) == 0 {
				continue
			}
			known[i] = known[i] || df[t] >= 1
			// As rare as the more common of its terms: the other one usually
			// spans two words. In no chunk counts like in one.
			if w := idf(n, max(df[t], 1)) * u.size; u.weight == 0 || w < u.weight {
				u.weight = w
			}
		}
	}
	q.total = 0
	for i := range q.units {
		u := &q.units[i]
		if u.function && !known[i] && !slices.ContainsFunc(u.beside, func(b int) bool { return !known[b] }) {
			u.weight = 0
		}
		q.total += u.weight
	}
}

// findWords sets what the units are found with. The characters of "退货流程"
// are two words, 退货 and 流程: 货 is not found with "货流", which is in "发货流程"
// and says nothing about 退货. The words are the pairs of neighbours that
// are in some document, as many as fit next to each other, of those the most
// common ones. What is left between them is taken for words that are in no
// document, two characters each: 退货 where nobody wrote about it. A single
// character that remains is found with either of its terms, and so is one
// that ends the word before it, the third one of 打印机 in "打印机坏了", or
// begins the word after it, the first one of 年休假 in "请年休假", unless the
// texts read tell that it does not (weighTexts).
//
// Only the documents tell what a word is, there is no dictionary. So "复印机使用"
// is still mostly found in "打印机使用", like "新系统部署" in "系统部署".
func (q *docQuery) findWords(df []float64) {
	type split struct {
		words  int
		common float64
	}
	better := func(a, b split) bool { return a.words > b.words || a.words == b.words && a.common > b.common }
	withNext := func(i int) float64 { // chunks with unit i and the next as a word
		if q.units[i].pair == 0 {
			return 0
		}
		return df[bits.TrailingZeros64(q.units[i].pair)]
	}
	best := make([]split, len(q.units)+2) // of the units from i on
	isWord := make([]bool, len(q.units))
	for i := len(q.units) - 1; i >= 0; i-- {
		q.units[i].found = q.units[i].terms
		best[i] = best[i+1]
		n := withNext(i)
		if n < 1 {
			continue
		}
		if with := (split{best[i+2].words + 1, best[i+2].common + math.Log(n)}); !better(best[i], with) {
			best[i], isWord[i] = with, true
		}
	}
	q.doubts = q.doubts[:0]
	for i := 0; i < len(q.units); i++ {
		// neither is part of a known word, nor does i end the one before it
		unknown := q.units[i].pair != 0 && !isWord[i+1] && (i == 0 || withNext(i-1) < 1)
		if unknown && !isWord[i] && withNext(i+1) >= 1 {
			// then i+2 begins a word
			term := func(i int) string { return q.terms[bits.TrailingZeros64(q.units[i].pair)].text }
			_, size := utf8.DecodeRuneInString(term(i + 2))
			d := doubt{word: term(i+1) + term(i + 2)[size:], term: q.units[i+1].pair}
			q.doubts = append(q.doubts, d)
			unknown = q.seen != nil && d.term&q.seen.none != 0
		}
		if isWord[i] || unknown {
			q.units[i].found, q.units[i+1].found = q.units[i].pair, q.units[i].pair
			i++
		}
	}
}

// coverage is the share of the search text (by weight) that a text with
// the given terms contains.
func (q *docQuery) coverage(terms uint64) float64 {
	if q.total == 0 || terms == 0 {
		return 0
	}
	var have float64
	for i := range q.units {
		if q.units[i].found&terms != 0 {
			have += q.units[i].weight
		}
	}
	return have / q.total
}

// enough reports whether a coverage makes a direct match.
func enough(coverage float64) bool { return coverage > directCoverage-coverageError }

// worthReading reports whether a chunk whose filter passes the terms may
// turn out to be a direct match.
func (q *docQuery) worthReading(terms uint64) bool {
	c := q.coverage(terms)
	return enough(c) || c >= mayBeDirect && terms&q.unsure != 0
}

// titleTerms returns the terms found in a normalized title. A word of three
// letters or more is also found at the start of a longer one ("deploy" in
// "deployment").
func (q *docQuery) titleTerms(title string) uint64 {
	var found uint64
	for i := range q.terms {
		t := q.terms[i].text
		first, _ := utf8.DecodeRuneInString(t)
		last, _ := utf8.DecodeLastRuneInString(t)
		if isCJK(first) && strings.Contains(title, t) ||
			!isCJK(first) && hasWord(title, t, len(t) >= 3 && !unicode.IsDigit(last)) {
			found |= 1 << i
		}
	}
	return q.words(title, found)
}

// inTitle reports whether a normalized title contains the whole text.
func (q *docQuery) inTitle(title string) bool {
	if q.wholeWord {
		return hasWord(title, q.text, false)
	}
	return strings.Contains(title, q.text) ||
		q.acrossSpaces && strings.Contains(strings.ReplaceAll(title, " ", ""), q.compact)
}

// titleTier is the tier a normalized title alone puts its document in.
func (q *docQuery) titleTier(title string) matchTier {
	switch {
	case q.inTitle(title):
		return tierTitle
	case enough(q.coverage(q.titleTerms(title))):
		return tierTitleWords
	}
	return tierRelated
}

// tier is the tier of the document of a chunk whose text has been read, as
// far as this chunk tells.
func (q *docQuery) tier(c *candidate) matchTier {
	tier := q.titleTier(c.hit.title)
	if tier == tierRelated && enough(c.coverage) {
		return tierTextWords
	}
	return tier
}

// hasWord reports whether text has word between word boundaries, or (when
// prefix is set) a longer word starting with it.
func hasWord(text, word string, prefix bool) bool {
	return nextWord(text, word, prefix) >= 0
}

// nextWord returns the end of the first word in text that hasWord accepts,
// or -1.
func nextWord(text, word string, prefix bool) int {
	for from := 0; ; {
		i := strings.Index(text[from:], word)
		if i < 0 {
			return -1
		}
		start := from + i
		end := start + len(word)
		before, _ := utf8.DecodeLastRuneInString(text[:start])
		after, _ := utf8.DecodeRuneInString(text[end:])
		if !isWordRune(before) && (prefix || !isWordRune(after)) {
			return end
		}
		from = end
	}
}

// count returns how often a normalized text contains each of the terms, as
// the index counts them, and which it contains.
func (q *docQuery) count(text string) (counts []int, found uint64) {
	counts = make([]int, len(q.terms))
	for i := range q.terms {
		t := q.terms[i].text
		if first, _ := utf8.DecodeRuneInString(t); isCJK(first) {
			counts[i] = strings.Count(text, t)
		} else {
			for from := 0; ; counts[i]++ {
				n := nextWord(text[from:], t, false)
				if n < 0 {
					break
				}
				from += n
			}
		}
		if counts[i] > 0 {
			found |= 1 << i
		}
	}
	return counts, found
}

// searchDocs is search for the document search, among the documents in
// listable that acc may see. vector has the best kVec documents, each with
// its best chunk. keyword has the best kKw chunks by title and keywords, as
// far as titles and term filters tell: tier by tier, in each tier the best
// chunk of every document, then the second best of every document and so on
// (the filter may be wrong about the best one).
func (x *datasetIndex) searchDocs(qv *qvec, q *docQuery, acc Access, listable map[string]bool, kVec, kKw int) searchResult {
	x.mu.RLock()
	defer x.mu.RUnlock()
	if qv != nil && len(qv.q) != x.dim {
		qv = nil
	}
	view := docView{in: make([]bool, len(x.chunks))}
	if qv != nil {
		view.cosines = make([]float32, len(x.chunks))
	}
	docs := make([]*docEntry, 0, len(listable))
	for id, ok := range listable {
		d := x.docs[id]
		if !ok || d == nil || len(d.chunks) == 0 || !d.acl.visibleTo(acc) {
			continue
		}
		docs = append(docs, d)
		for _, slot := range d.chunks {
			view.in[slot] = true
		}
	}
	masks, _, res := x.scan(qv, q.terms, acc, 0, &view)
	cosines := view.cosines
	q.weigh(q.estimate(res.df, res.n), res.n)

	at := func(slot int32, score float64) hit {
		e := &x.chunks[slot]
		h := hit{id: e.id, slot: slot, doc: e.doc.id, seq: int(e.seq), score: score, title: e.doc.title, terms: masks[slot], length: e.terms.terms}
		if qv != nil {
			h.cosine = float64(cosines[slot])
		}
		return h
	}
	var vec, kw hitHeap
	type passing struct {
		slot           int32
		coverage, rank float64
	}
	var found []passing // chunks of a document
	for _, d := range docs {
		near := d.chunks[0] // best chunk by vector
		found = found[:0]
		for _, slot := range d.chunks {
			if qv != nil && cosines[slot] > cosines[near] {
				near = slot
			}
			if masks[slot] == 0 {
				continue
			}
			// By coverage (0 to 1), then by coverage in the width typed (what
			// is found in the other width only is more often a mistake), then
			// by keyword score.
			e := &x.chunks[slot]
			c := q.coverage(masks[slot])
			typed := c
			if in := q.asTyped(masks[slot], &e.terms); in != masks[slot] {
				typed = q.coverage(in)
			}
			s := keywordScore(masks[slot], q.terms, e.terms.terms, res.avgLen)
			found = append(found, passing{slot, c, c*1e6 + typed*1e3 + s/(1+s)})
		}
		if qv != nil {
			h := at(near, float64(cosines[near]))
			h.byVector = true
			vec.pushTop(h, kVec)
		}
		slices.SortFunc(found, func(a, b passing) int {
			return cmp.Or(cmp.Compare(b.rank, a.rank), cmp.Compare(x.chunks[a.slot].seq, x.chunks[b.slot].seq))
		})
		if tier := q.titleTier(d.title); tier != tierRelated { // whatever is in the text
			if len(found) == 0 {
				found = append(found, passing{slot: near})
			}
			kw.pushTop(at(found[0].slot, float64(tierRelated-tier)*1e10+found[0].rank), kKw)
			continue
		}
		for i, f := range found {
			tier := tierRelated
			if enough(f.coverage) {
				tier = tierTextWords
			}
			kw.pushTop(at(f.slot, float64(tierRelated-tier)*1e10-float64(min(i, 500))*1e7+f.rank), kKw)
		}
	}
	res.vector, res.keyword = vec.sorted(), kw.sorted()
	return res
}

// asTyped returns those of the terms, all passed by the filter b, that it
// passes in the width they were typed in.
func (q *docQuery) asTyped(terms uint64, b *bloom) uint64 {
	for in := terms & q.latin; in != 0; in &= in - 1 {
		if i := bits.TrailingZeros64(in); !b.has(q.terms[i].hash) {
			terms &^= 1 << i
		}
	}
	return terms
}

// searchDocs is Search for the document search: at most TopK documents the
// searcher may open, each once, direct matches first. It takes the same
// steps as Search and reads the database with no more statements.
func (e *Engine) searchDocs(ctx context.Context, req SearchRequest, idx *datasetIndex, query string, q *docQuery, qv *qvec) ([]Result, error) {
	release, err := e.acquire(ctx)
	if err != nil {
		return nil, err
	}
	cands, docByID, err := e.docCandidates(ctx, req, idx, q, qv)
	release()
	if err != nil {
		return nil, err
	}

	kept := cands[:0]
	for _, c := range cands {
		if c.tier == tierRelated && qv != nil && c.Cosine < req.Threshold {
			continue
		}
		kept = append(kept, c)
	}
	// equally good ones in the order of the index, not in whichever order the
	// database returned them
	slices.SortFunc(kept, func(a, b *candidate) int { return cmp.Compare(a.ChunkID, b.ChunkID) })
	fuse(kept, qv != nil)
	cands = e.rerank(ctx, query, kept, docByID)

	best := map[string]matchTier{}
	for _, c := range cands {
		if t, ok := best[c.DocID]; !ok || c.tier < t {
			best[c.DocID] = c.tier
		}
	}
	var out []Result
	listed := map[string]bool{}
	for tier := tierTitle; tier <= tierRelated; tier++ {
		for _, c := range cands {
			if len(out) == e.cfg.TopK {
				return out, nil
			}
			if best[c.DocID] != tier || listed[c.DocID] {
				continue
			}
			listed[c.DocID] = true
			r := c.Result
			r.Direct = tier != tierRelated
			out = append(out, r)
		}
	}
	return out, nil
}

// docCandidates is candidates for the document search. What the searcher may
// open is read first, and the index only searched for that. For each
// document it returns at most the chunk closest to the search text and the
// one that contains the most of it.
func (e *Engine) docCandidates(ctx context.Context, req SearchRequest, idx *datasetIndex, q *docQuery, qv *qvec) ([]*candidate, map[string]DocRecord, error) {
	listable, err := req.ListableDocs(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("read listable documents: %w", err)
	}
	first := e.cfg.KeywordCandidates
	res := idx.searchDocs(qv, q, req.Access, listable, e.cfg.VectorCandidates, first+maxPassing)

	byID := map[int64]*candidate{}
	texts := map[int64]ChunkRecord{}
	var read []string // the same, normalized
	readTexts := func(lists ...[]hit) error {
		page, err := e.store.ChunkTexts(ctx, req.DatasetID, addCandidates(byID, lists...))
		if err != nil {
			return fmt.Errorf("read chunks: %w", err)
		}
		for _, t := range page {
			c := byID[t.ID]
			c.text = c.hit.title + " " + normalizeText(t.Path+"\n"+t.Content)
			c.counts, c.terms = q.count(c.text)
			texts[t.ID] = t
			read = append(read, c.text)
		}
		// Now it is known better how rare the words are: counted in the chunks
		// read, and about as many of the others. The estimate made before
		// counts like ten chunks read.
		df := q.estimate(res.df, res.n)
		for t, passes := range res.df {
			var passed, real float64 // chunks read whose filter passes the term, and which contain it
			for id := range texts {
				if c := byID[id]; c.hit.terms&(1<<t) != 0 {
					passed++
					if c.terms&(1<<t) != 0 {
						real++
					}
				}
			}
			switch {
			case real == 0 && passed > 0 && q.unsure&(1<<t) == 0:
				// two Chinese characters that are no word here (findWords):
				// the filters passed them by mistake
				df[t] = 0
			case passes > 0:
				df[t] = real + (passes-passed)*(real+10*df[t]/passes)/(passed+10)
			}
		}
		q.weighTexts(read, df, res.n)
		for id := range texts {
			c := byID[id]
			c.coverage = q.coverage(q.words(c.text, c.terms))
		}
		return nil
	}

	more := res.keyword[min(first, len(res.keyword)):]
	if err := readTexts(res.vector, res.keyword[:len(res.keyword)-len(more)]); err != nil {
		return nil, nil, err
	}
	direct := map[string]bool{} // documents that are a direct match for certain
	for id := range texts {
		if c := byID[id]; q.tier(c) != tierRelated {
			direct[c.DocID] = true
		}
	}
	if len(direct) < enoughDocs {
		more = slices.DeleteFunc(more, func(h hit) bool { return !q.worthReading(h.terms) })
		if len(more) > 0 {
			if err := readTexts(more[:min(moreTexts, len(more))]); err != nil {
				return nil, nil, err
			}
		}
	}

	best := map[string]*candidate{} // by document: the chunk with the most of the search text
	for id := range texts {
		c := byID[id]
		c.tier = q.tier(c)
		if c.terms == 0 && c.tier == tierRelated {
			continue // passed by mistake: none of the words is in it
		}
		c.keyword = bm25Counts(c.counts, int(c.hit.length), q.terms, res.avgLen)
		if b := best[c.DocID]; b == nil || byWords(c, b) < 0 {
			best[c.DocID] = c
		}
	}
	words := slices.SortedFunc(maps.Values(best), byWords)
	words = words[:min(first, len(words))]
	kept := make([]ChunkRecord, 0, len(texts))
	for id, t := range texts {
		if c := byID[id]; c.hit.byVector || slices.Contains(words, c) {
			kept = append(kept, t)
		}
	}
	return e.permitted(ctx, req, byID, kept, nil)
}

// byWords orders candidates by how much of the search text they contain.
func byWords(a, b *candidate) int {
	return cmp.Or(cmp.Compare(a.tier, b.tier), cmp.Compare(b.coverage, a.coverage), cmp.Compare(b.keyword, a.keyword), cmp.Compare(a.ChunkID, b.ChunkID))
}
