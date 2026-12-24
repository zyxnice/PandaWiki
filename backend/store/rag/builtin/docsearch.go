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
// they contain (docMatch), and the page can tell the documents that match
// from those that are only similar (Result.Direct).
//
// Chinese is written without spaces, and nothing here tries to find out where
// one word ends and the next begins: every guess at that is wrong for some
// search. Two characters next to each other count wherever they are next to
// each other in a document. So 发货流程 is a direct match for "退货流程" (货流 and
// 流程 are in it), but listed after a document that has 退货 as well.
//
// The search looks at nothing but the documents the searcher may open, from
// the first step on: other documents take no place in any list, and what is
// in them changes neither the order nor what counts as a direct match.

// docMatch is how much of the search text a document contains.
type docMatch struct {
	inTitle bool // the title contains the whole search text
	inText  bool // a chunk (with its title and headings) does
	direct  bool
	// How much of the search text (docQuery.share) the chunk and the title
	// contain, in percent, both added up: what is in the title counts twice.
	// text is the chunk alone.
	share, text int
}

// compare is negative when a is the better match. Documents that are only
// similar are all the same: their reranked order stays.
func (a docMatch) compare(b docMatch) int {
	yes := func(a, b bool) int {
		switch {
		case a == b:
			return 0
		case a:
			return -1
		}
		return 1
	}
	if c := yes(a.direct, b.direct); c != 0 || !a.direct {
		return c
	}
	return cmp.Or(yes(a.inTitle, b.inTitle), yes(a.inText, b.inText), cmp.Compare(b.share, a.share), cmp.Compare(b.text, a.text))
}

const (
	// More than directShare of the search text makes a direct match. Less
	// lists documents for random characters, more loses questions such as
	// "请年休假要提前几天" (3 of 7 characters are the word in the document).
	directShare = 0.4
	// wordSize: a word in Latin letters or a number counts like as many
	// Chinese characters. "jenkins" as much as "部署流程": less, and the
	// documents about 部署流程 hide the one that mentions jenkins.
	wordSize = 4
	// maxDocQueryRunes: the words of a longer search text are ignored after
	// this many characters (the embedding model gets all of it).
	maxDocQueryRunes = 500
	// usualMistakes is the share of the chunks whose filter passes a word
	// that is not in them, maxMistakes the same for all but a few in a hundred
	// words: the terms of a chunk do not set the bits of its filter evenly.
	usualMistakes = 0.012
	maxMistakes   = 0.06
	// Only the text tells whether a filter is right. So after the most
	// promising chunks the texts of moreTexts others are read, with one more
	// statement by primary key, unless none of them could get onto the list.
	// That is about all that pass a word which is in few documents of 10,000
	// chunks: 120 by mistake, or 240 for a word in Latin letters, which is
	// looked for in both widths. In a much larger knowledge base a rare word
	// may be missed in a text (not in a title) unless the vector finds it.
	moreTexts = chunkTextsBatch
	// maxPassing chunks are kept in memory to choose the others from, once
	// the first ones have told what it takes to get onto the list.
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
	size  int     // of all units
	total float64 // of their weights
}

// queryUnit is one Chinese character or one word of the search text. A
// character is found with the one before or the one after it: 年 of "请年休假"
// where 年休 is, whether or not 请年 is anywhere.
type queryUnit struct {
	terms  uint64 // bit i: docQuery.terms[i] contains it
	size   int
	weight float64 // the rarer, the more, see weigh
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
			size := wordSize
			if end == i+1 {
				size = 1
			}
			// no term: a single letter
			if w := string(runes[i:end]); bit[w] != 0 && !fillers[w] {
				q.units = append(q.units, queryUnit{terms: bit[w], size: size})
			}
		}
	}
	if len(q.units) == 0 { // fillers only: look for those
		for i := range q.terms {
			q.units = append(q.units, queryUnit{terms: 1 << i, size: 1})
		}
	}
	for _, u := range q.units {
		q.size += u.size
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
			// a character left alone between fillers: "锁" in "锁的密码"
			w := string(run[from])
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
	for k := from; k < end; k++ {
		var m uint64
		if end == from+1 {
			m = bit[string(run[k])]
		}
		if k > from {
			m |= bit[string(run[k-1:k+1])]
		}
		if k+1 < end {
			m |= bit[string(run[k:k+2])]
		}
		if m == 0 {
			break // beyond the terms
		}
		q.units = append(q.units, queryUnit{terms: m, size: 1})
	}
}

// estimate returns in how many of the n chunks the terms are, given how
// many filters pass them. A word that passes no more often than it may by
// mistake counts as very rare: then the chunks that pass it are read first,
// and docCandidates finds out how rare it really is. Taken for a common word
// it would never be looked at. Two Chinese characters are tested one by one
// as well, which leaves few mistakes.
func (q *docQuery) estimate(passes []float64, n float64) []float64 {
	atMost := maxMistakes * n
	atMost += 3 * math.Sqrt(atMost) // standard deviations
	df := slices.Clone(passes)
	for t := range df {
		switch {
		case q.terms[t].parts[0] != 0:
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

// weigh sets how rare the terms and the units are, given the number of chunks
// that contain the terms, df of n.
func (q *docQuery) weigh(df []float64, n float64) {
	for t := range q.terms {
		q.terms[t].idf = idf(n, max(df[t], 1)) // in no chunk counts like in one
	}
	q.total = 0
	for i := range q.units {
		// as rare as the more common of its terms: the other one is often
		// made of the end of one word and the beginning of the next
		w := math.Inf(1)
		for in := q.units[i].terms; in != 0; in &= in - 1 {
			w = min(w, q.terms[bits.TrailingZeros64(in)].idf)
		}
		q.units[i].weight = w * float64(q.units[i].size)
		q.total += q.units[i].weight
	}
}

// share is how much of the search text a text with the given terms contains,
// 0 to 1: by weight, and simply by the number of characters.
func (q *docQuery) share(terms uint64) (weight, size float64) {
	for i := range q.units {
		if q.units[i].terms&terms != 0 {
			weight += q.units[i].weight
			size += float64(q.units[i].size)
		}
	}
	if size == 0 {
		return 0, 0
	}
	return weight / q.total, size / float64(q.size)
}

// titleMatch is what the title of a document contains.
type titleMatch struct {
	whole bool   // the whole search text
	terms uint64 // bit i: docQuery.terms[i]
}

// matchTitle looks into a normalized title for those of the terms that a
// chunk of the document has: all that are in the title are among them.
func (q *docQuery) matchTitle(title string, terms uint64) titleMatch {
	m := titleMatch{whole: q.wholeIn(title)}
	for ; terms != 0; terms &= terms - 1 {
		if i := bits.TrailingZeros64(terms); q.terms[i].isIn(title) {
			m.terms |= 1 << i
		}
	}
	return m
}

// match returns how well a chunk with the given terms matches, except for
// docMatch.inText.
func (q *docQuery) match(title titleMatch, terms uint64) docMatch {
	text, size := q.share(terms)
	inTitle, _ := q.share(title.terms)
	return docMatch{
		direct:  title.whole || max(text, size) > directShare,
		inTitle: title.whole,
		share:   int(math.Round(100 * (text + inTitle))),
		text:    int(math.Round(100 * text)),
	}
}

// wholeIn reports whether a normalized text contains the whole search text.
func (q *docQuery) wholeIn(text string) bool {
	if q.wholeWord {
		return hasWord(text, q.text)
	}
	return strings.Contains(text, q.text) ||
		q.acrossSpaces && strings.Contains(strings.ReplaceAll(text, " ", ""), q.compact)
}

// isIn reports whether a normalized text contains the term.
func (t *queryTerm) isIn(text string) bool {
	if first, _ := utf8.DecodeRuneInString(t.text); isCJK(first) {
		return strings.Contains(text, t.text)
	}
	return hasWord(text, t.text)
}

// hasWord reports whether text has word between word boundaries.
func hasWord(text, word string) bool { return nextWord(text, word) >= 0 }

// nextWord returns the end of the first word in text that hasWord accepts,
// or -1.
func nextWord(text, word string) int {
	for from := 0; ; {
		i := strings.Index(text[from:], word)
		if i < 0 {
			return -1
		}
		start := from + i
		end := start + len(word)
		before, _ := utf8.DecodeLastRuneInString(text[:start])
		after, _ := utf8.DecodeRuneInString(text[end:])
		if !isWordRune(before) && !isWordRune(after) {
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
				n := nextWord(text[from:], t)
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
// far as titles and term filters tell: first the best chunk of every
// document, then the second best of every document and so on (the filter may
// be wrong about the best one), direct matches before all others.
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
		slot   int32
		direct bool
		rank   float64
	}
	var found []passing // chunks of a document
	for _, d := range docs {
		near := d.chunks[0] // best chunk by vector
		found = found[:0]
		title := q.matchTitle(d.title, masks[near])
		for _, slot := range d.chunks {
			if qv != nil && cosines[slot] > cosines[near] {
				near = slot
			}
			if masks[slot] == 0 {
				continue
			}
			// By share, then by share in the width typed (what is found in the
			// other width only is more often a mistake), then by keyword score.
			e := &x.chunks[slot]
			m := q.match(title, masks[slot])
			typed, _ := q.share(q.asTyped(masks[slot], &e.terms))
			s := keywordScore(masks[slot], q.terms, e.terms.terms, res.avgLen)
			found = append(found, passing{slot, m.direct, float64(m.share)*1e3 + 100*typed + s/(1+s)})
		}
		if qv != nil {
			h := at(near, float64(cosines[near]))
			h.byVector = true
			vec.pushTop(h, kVec)
		}
		slices.SortFunc(found, func(a, b passing) int {
			return cmp.Or(cmp.Compare(b.rank, a.rank), cmp.Compare(x.chunks[a.slot].seq, x.chunks[b.slot].seq))
		})
		if title.whole { // whatever is in the text
			if len(found) == 0 {
				found = append(found, passing{slot: near})
			}
			kw.pushTop(at(found[0].slot, 1e11+found[0].rank), kKw)
			continue
		}
		for i, f := range found {
			score := f.rank - float64(min(i, 500))*1e7
			if f.direct {
				score += 1e10
			}
			kw.pushTop(at(f.slot, score), kKw)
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
		if !c.match.direct && qv != nil && c.Cosine < req.Threshold {
			continue
		}
		kept = append(kept, c)
	}
	// equally good ones in the order of the index, not in whichever order the
	// database returned them
	slices.SortFunc(kept, func(a, b *candidate) int { return cmp.Compare(a.ChunkID, b.ChunkID) })
	fuse(kept, qv != nil)
	cands = e.rerank(ctx, query, kept, docByID)

	best := map[string]docMatch{} // of the chunks of a document
	var list []*candidate         // the first of every document
	for _, c := range cands {
		b, ok := best[c.DocID]
		if !ok {
			list = append(list, c)
		}
		if !ok || c.match.compare(b) < 0 {
			best[c.DocID] = c.match
		}
	}
	slices.SortStableFunc(list, func(a, b *candidate) int { return best[a.DocID].compare(best[b.DocID]) })
	out := make([]Result, 0, e.cfg.TopK)
	for _, c := range list[:min(len(list), e.cfg.TopK)] {
		r := c.Result
		r.Direct = best[c.DocID].direct
		out = append(out, r)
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
	var texts []ChunkRecord
	readTexts := func(lists ...[]hit) error {
		page, err := e.store.ChunkTexts(ctx, req.DatasetID, addCandidates(byID, lists...))
		if err != nil {
			return fmt.Errorf("read chunks: %w", err)
		}
		texts = append(texts, page...)
		for _, t := range page {
			c := byID[t.ID]
			text := c.hit.title + " " + normalizeText(t.Path+"\n"+t.Content)
			c.counts, c.terms = q.count(text)
			c.match.inText = q.wholeIn(text)
		}
		// Now it is known better how rare the words are: counted in the chunks
		// read, and about as many of the others. The estimate made before
		// counts like ten chunks read.
		df := q.estimate(res.df, res.n)
		for t, passes := range res.df {
			var passed, real float64 // chunks read whose filter passes the term, and which contain it
			for _, text := range texts {
				if c := byID[text.ID]; c.hit.terms&(1<<t) != 0 {
					passed++
					if c.terms&(1<<t) != 0 {
						real++
					}
				}
			}
			if passes > 0 {
				df[t] = real + (passes-passed)*(real+10*df[t]/passes)/(passed+10)
			}
		}
		q.weigh(df, res.n)
		for _, t := range texts {
			c := byID[t.ID]
			inText := c.match.inText
			c.match = q.match(q.matchTitle(c.hit.title, c.terms), c.terms)
			c.match.inText = inText
		}
		return nil
	}

	more := res.keyword[min(first, len(res.keyword)):]
	if err := readTexts(res.vector, res.keyword[:len(res.keyword)-len(more)]); err != nil {
		return nil, nil, err
	}
	// Going by its filter, could a chunk put its document before the last one
	// that would be listed now?
	found := map[string]docMatch{}
	for _, c := range byID {
		if m, ok := found[c.DocID]; !ok || c.match.compare(m) < 0 {
			found[c.DocID] = c.match
		}
	}
	var last docMatch
	if len(found) >= e.cfg.TopK {
		last = slices.SortedFunc(maps.Values(found), docMatch.compare)[e.cfg.TopK-1]
	}
	more = slices.DeleteFunc(more, func(h hit) bool {
		m := q.match(q.matchTitle(h.title, h.terms), h.terms)
		m.inText = m.text == 100 // it may be
		return m.compare(last) >= 0
	})
	if len(more) > 0 {
		if err := readTexts(more[:min(moreTexts, len(more))]); err != nil {
			return nil, nil, err
		}
	}

	best := map[string]*candidate{} // by document: the chunk with the most of the search text
	for _, t := range texts {
		c := byID[t.ID]
		if c.terms == 0 && !c.match.direct {
			continue // passed by mistake: none of the words is in it
		}
		c.keyword = bm25Counts(c.counts, int(c.hit.length), q.terms, res.avgLen)
		if b := best[c.DocID]; b == nil || byWords(c, b) < 0 {
			best[c.DocID] = c
		}
	}
	words := slices.SortedFunc(maps.Values(best), byWords)
	words = words[:min(first, len(words))]
	kept := slices.DeleteFunc(texts, func(t ChunkRecord) bool {
		c := byID[t.ID]
		return !c.hit.byVector && !slices.Contains(words, c)
	})
	return e.permitted(ctx, req, byID, kept, nil)
}

// byWords orders candidates by how much of the search text they contain.
func byWords(a, b *candidate) int {
	return cmp.Or(a.match.compare(b.match), cmp.Compare(b.keyword, a.keyword), cmp.Compare(a.ChunkID, b.ChunkID))
}
