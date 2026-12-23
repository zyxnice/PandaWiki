package builtin

import (
	"context"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The document search ("仅搜索文档" on the front end) lists documents
// instead of collecting chunks for an answer: SearchRequest.DocSearch. The
// similarity a real embedding model gives unrelated text is often above any
// usable threshold, and merging the vector and the keyword list by rank
// alone can push a document down whose title is what was typed. So the
// reranked candidates are sorted once more by how much of the search text
// they contain (matchTier), and the page can tell the documents that match
// from those that are only similar (Result.Direct).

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
	// docSearchCandidates is how many documents the document search takes
	// from the index by vector, and as many by title and keywords, before
	// their permissions are read. Far more than are scored
	// (Config.VectorCandidates, KeywordCandidates), so that documents the
	// searcher cannot open do not take the place of others. Both lists
	// together are checked with one statement (authorityBatch in store/rag).
	docSearchCandidates = 250
	// maxDocQueryRunes: the words of a longer search text are ignored after
	// this many characters (the embedding model gets all of it).
	maxDocQueryRunes = 500
)

// fillerChars and fillerWords carry no meaning in a question ("请问…怎么…",
// "how to …"): they do not count for or against a match, unless the search
// text consists of nothing else.
const fillerChars = "的地得了着过吗呢吧啊呀嘛么是在有和与及或把被让给从向到就都也还再很最请问怎什哪谁何几多少如为要会能可以想我你您他她它们这那些个一下没不办样"

var fillerWords = map[string]bool{
	"a": true, "an": true, "the": true, "is": true, "are": true, "do": true, "does": true, "can": true, "i": true, "my": true,
	"to": true, "of": true, "in": true, "on": true, "for": true, "and": true, "or": true, "with": true,
	"how": true, "what": true, "when": true, "where": true, "which": true, "who": true, "why": true,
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
	terms  uint64 // bit i: docQuery.terms[i] contains it
	size   float64
	weight float64 // set by weigh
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
	bit := make(map[string]uint64, len(q.terms))
	for i, t := range q.terms {
		bit[t.text] = 1 << i
		if wide := fullWidth(t.text); wide != t.text {
			q.terms[i].wide = termHash(wide)
		}
	}

	runes := []rune(text)
	hasCJK, hasOther := false, false
	var fillers []queryUnit
	add := func(terms uint64, size float64, filler bool) {
		switch u := (queryUnit{terms: terms, size: size}); {
		case terms == 0: // beyond the 64 terms, or a single letter
		case filler:
			fillers = append(fillers, u)
		default:
			q.units = append(q.units, u)
		}
	}
	for i, end := 0, 0; i < len(runes); i = end {
		end = i + 1
		switch {
		case isCJK(runes[i]):
			hasCJK = true
			for end < len(runes) && isCJK(runes[end]) {
				end++
			}
			if end == i+1 {
				add(bit[string(runes[i])], 1, strings.ContainsRune(fillerChars, runes[i]))
				continue
			}
			for k := i; k < end; k++ {
				var m uint64
				if k > i {
					m |= bit[string(runes[k-1:k+1])]
				}
				if k+1 < end {
					m |= bit[string(runes[k:k+2])]
				}
				add(m, 1, strings.ContainsRune(fillerChars, runes[k]))
			}
		case isWordRune(runes[i]):
			hasOther = true
			for end < len(runes) && isWordRune(runes[end]) {
				end++
			}
			w := string(runes[i:end])
			add(bit[w], 2, fillerWords[w]) // counts like a Chinese word of two characters
		}
	}
	if len(q.units) == 0 {
		q.units = fillers
	}
	n := utf8.RuneCountInString(q.compact)
	q.wholeWord = !hasCJK && n <= 2
	q.acrossSpaces = n >= 4 || hasCJK && hasOther || len(text) != len(q.compact)
	return q
}

// weigh sets the weights once the terms have their idf. A character is as
// rare as the more common of its terms: the other one usually spans two
// words and is in no document at all.
func (q *docQuery) weigh() {
	q.total = 0
	for i := range q.units {
		u := &q.units[i]
		u.weight = 0
		for t := range q.terms {
			if w := q.terms[t].idf * u.size; u.terms&(1<<t) != 0 && (u.weight == 0 || w < u.weight) {
				u.weight = w
			}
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
	case q.coverage(q.titleTerms(title)) >= directCoverage:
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

// searchDocs is search for the document search: the best k documents by
// vector and the best k by title and keywords, each with its best chunk.
// The keyword list starts with the documents that (as far as titles and
// term filters tell) match directly, tier by tier.
func (x *datasetIndex) searchDocs(qv *qvec, q *docQuery, acc Access, k int) searchResult {
	x.mu.RLock()
	defer x.mu.RUnlock()
	if qv != nil && len(qv.q) != x.dim {
		qv = nil
	}
	var cosines []float32
	if qv != nil {
		cosines = make([]float32, len(x.chunks))
	}
	masks, _, res := x.scan(qv, q.terms, acc, 0, cosines)
	q.weigh()

	at := func(slot int32, score float64) hit {
		e := &x.chunks[slot]
		h := hit{id: e.id, slot: slot, doc: e.doc.id, seq: int(e.seq), score: score}
		if qv != nil {
			h.cosine = float64(cosines[slot])
		}
		return h
	}
	var vec, kw hitHeap
	for _, d := range x.docs {
		if len(d.chunks) == 0 || !d.acl.visibleTo(acc) {
			continue
		}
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
			vec.pushTop(at(near, float64(cosines[near])), k)
		}
		tier := q.titleTier(d.title)
		if tier == tierRelated && covered >= directCoverage {
			tier = tierTextWords
		}
		if tier == tierRelated && score == 0 {
			continue
		}
		if score == 0 { // the title alone
			words = near
		}
		// by tier, then by coverage (0 to 1), then by keyword score
		kw.pushTop(at(words, float64(tierRelated-tier)*1e6+covered*1e3+score/(1+score)), k)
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

// docCandidates is candidates for the document search. The permissions
// come first here, for all documents found; only the best of those the
// searcher may open are read and scored.
func (e *Engine) docCandidates(ctx context.Context, req SearchRequest, idx *datasetIndex, q *docQuery, qv *qvec) ([]*candidate, map[string]DocRecord, error) {
	res := idx.searchDocs(qv, q, req.Access, docSearchCandidates)
	if e.authority != nil {
		ids := map[string]bool{}
		for _, h := range res.vector {
			ids[h.doc] = true
		}
		for _, h := range res.keyword {
			ids[h.doc] = true
		}
		if len(ids) == 0 {
			return nil, nil, nil
		}
		listable, err := e.authority.ListableDocs(ctx, req.DatasetID, keys(ids), req.Access.Groups)
		if err != nil {
			return nil, nil, fmt.Errorf("check documents against the knowledge base: %w", err)
		}
		res.vector = hitsOf(res.vector, listable)
		res.keyword = hitsOf(res.keyword, listable)
	}
	res.vector = res.vector[:min(len(res.vector), e.cfg.VectorCandidates)]
	res.keyword = res.keyword[:min(len(res.keyword), e.cfg.KeywordCandidates)]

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
		if c.tier == tierRelated && c.coverage >= directCoverage {
			c.tier = tierTextWords
		}
	})
}

// hitsOf returns the hits of the documents in docs.
func hitsOf(hits []hit, docs map[string]bool) []hit {
	kept := hits[:0]
	for _, h := range hits {
		if docs[h.doc] {
			kept = append(kept, h)
		}
	}
	return kept
}
