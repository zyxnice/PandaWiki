package builtin

import (
	"cmp"
	"context"
	"fmt"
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
	// maxDocQueryRunes: the words of a longer search text are ignored after
	// this many characters (the embedding model gets all of it).
	maxDocQueryRunes = 500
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
	units []queryUnit
	total float64 // of the units' weights
}

// queryUnit is one Chinese character or one word of the search text. A
// character is found with any of the two-character terms it is part of, so
// "年假流程" is all found in "年假申请流程" although "假流" is not.
type queryUnit struct {
	terms    uint64 // bit i: docQuery.terms[i] contains it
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
		q.units = append(q.units, queryUnit{terms: m, size: 1, function: strings.ContainsRune(functionChars, run[k])})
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

// weigh sets the weights once the index has been scanned for the terms. A
// character is as rare as the more common of its terms: the other one
// usually spans two words and is in no document at all.
//
// Neither of its terms being in any document is what happens to a function
// word: "费和" and "和交" in "住宿费和交通费". Such a character does not count,
// unless the one next to it is in no document either and they may be a word
// together (请假 where no document is about it).
func (q *docQuery) weigh(res searchResult) {
	known := make([]bool, len(q.units)) // in some document
	for i := range q.units {
		u := &q.units[i]
		u.weight = 0
		for t := range q.terms {
			if u.terms&(1<<t) == 0 {
				continue
			}
			known[i] = known[i] || res.df[t] >= 1
			// in no chunk counts like in one
			if w := idf(res.n, max(res.df[t], 1)) * u.size; u.weight == 0 || w < u.weight {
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

// coverage is the share of the search text (by weight) that a text with
// the given terms contains.
func (q *docQuery) coverage(terms uint64) float64 {
	if q.total == 0 || terms == 0 {
		return 0
	}
	var have float64
	for i := range q.units {
		if q.units[i].terms&terms != 0 {
			have += q.units[i].weight
		}
	}
	return have / q.total
}

// enough reports whether a coverage makes a direct match (exactly half is
// often not exactly 0.5).
func enough(coverage float64) bool { return coverage > directCoverage-1e-9 }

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
	return found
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

// hasWord reports whether text has word between word boundaries, or (when
// prefix is set) a longer word starting with it.
func hasWord(text, word string, prefix bool) bool {
	for from := 0; ; {
		i := strings.Index(text[from:], word)
		if i < 0 {
			return false
		}
		start := from + i
		end := start + len(word)
		before, _ := utf8.DecodeLastRuneInString(text[:start])
		after, _ := utf8.DecodeRuneInString(text[end:])
		if !isWordRune(before) && (prefix || !isWordRune(after)) {
			return true
		}
		from = end
	}
}

// searchDocs is search for the document search: the best kVec documents by
// vector and the best kKw by title and keywords, each with its best chunk,
// among the documents in listable that acc may see. The keyword list starts
// with the documents that (as far as titles and term filters tell) match
// directly, tier by tier.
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
	q.weigh(res)

	at := func(slot int32, score float64) hit {
		e := &x.chunks[slot]
		h := hit{id: e.id, slot: slot, doc: e.doc.id, seq: int(e.seq), score: score}
		if qv != nil {
			h.cosine = float64(cosines[slot])
		}
		return h
	}
	var vec, kw hitHeap
	for _, d := range docs {
		near, words := d.chunks[0], d.chunks[0] // best chunk by vector, by keywords
		var covered, score float64
		for _, slot := range d.chunks {
			if qv != nil && cosines[slot] > cosines[near] {
				near = slot
			}
			if masks[slot] == 0 {
				continue
			}
			c := q.coverage(masks[slot])
			s := keywordScore(masks[slot], q.terms, x.chunks[slot].terms.terms, res.avgLen)
			if c > covered || c == covered && s > score {
				words, covered, score = slot, c, s
			}
		}
		if qv != nil {
			vec.pushTop(at(near, float64(cosines[near])), kVec)
		}
		tier := q.titleTier(d.title)
		if tier == tierRelated && enough(covered) {
			tier = tierTextWords
		}
		if tier == tierRelated && score == 0 {
			continue
		}
		if score == 0 { // the title alone
			words = near
		}
		// by tier, then by coverage (0 to 1), then by keyword score
		kw.pushTop(at(words, float64(tierRelated-tier)*1e6+covered*1e3+score/(1+score)), kKw)
	}
	res.vector, res.keyword = vec.sorted(), kw.sorted()
	return res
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
		if c.tier == tierRelated {
			if !c.byVector && c.coverage == 0 {
				continue // a false positive of the term filter: none of the words is in it
			}
			if qv != nil && c.Cosine < req.Threshold {
				continue
			}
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
// open is read first, and the index only searched for that.
func (e *Engine) docCandidates(ctx context.Context, req SearchRequest, idx *datasetIndex, q *docQuery, qv *qvec) ([]*candidate, map[string]DocRecord, error) {
	listable, err := req.ListableDocs(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("read listable documents: %w", err)
	}
	res := idx.searchDocs(qv, q, req.Access, listable, e.cfg.VectorCandidates, e.cfg.KeywordCandidates)
	return e.readCandidates(ctx, req, res, nil, func(c *candidate, d DocRecord) {
		title := normalizeText(d.Title)
		tf := termCounts(normalizeText(d.Title + "\n" + c.Path + "\n" + c.Content))
		found := q.titleTerms(title)
		for i := range q.terms {
			if tf[q.terms[i].text] > 0 {
				found |= 1 << i
			}
		}
		c.keyword = bm25Counts(tf, q.terms, res.avgLen)
		c.coverage = q.coverage(found)
		c.tier = q.titleTier(title)
		if c.tier == tierRelated && enough(c.coverage) {
			c.tier = tierTextWords
		}
	})
}
