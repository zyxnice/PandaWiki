package builtin

import (
	"math"
	"strings"
	"unicode"
)

// Keyword recall runs in process, not as a MySQL FULLTEXT index: an ngram
// FULLTEXT index on a shared production instance costs index maintenance
// on every write and CPU on every search there. Instead every chunk keeps a
// small Bloom filter of its terms in memory (about 10 bits per distinct
// term). A search scans the filters to find candidates, then scores the
// candidates exactly (BM25) on their text, which is fetched anyway to build
// the answer.

// Terms splits a query into search terms: Chinese (and other CJK) runs
// become overlapping bigrams, a lone character stays a unigram; runs of
// letters and digits become lower-case words. Duplicates are kept.
func Terms(text string) []string { return terms(text, false) }

// IndexTerms are the terms a chunk is indexed under: the query terms plus
// every CJK character on its own, so a one-character question ("锁") still
// finds chunks where that character only appears inside longer words.
func IndexTerms(text string) []string { return terms(text, true) }

func terms(text string, unigrams bool) []string {
	var out []string
	var cjk []rune
	var word []rune
	flushCJK := func() {
		switch len(cjk) {
		case 0:
		case 1:
			out = append(out, string(cjk))
		default:
			for i := 0; i+1 < len(cjk); i++ {
				out = append(out, string(cjk[i:i+2]))
			}
			if unigrams {
				for _, r := range cjk {
					out = append(out, string(r))
				}
			}
		}
		cjk = cjk[:0]
	}
	flushWord := func() {
		if len(word) > 0 && (len(word) > 1 || unicode.IsDigit(word[0])) {
			out = append(out, string(word))
		}
		word = word[:0]
	}
	for _, r := range text {
		switch {
		case isCJK(r):
			flushWord()
			cjk = append(cjk, r)
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			flushCJK()
			word = append(word, unicode.ToLower(r))
		default:
			flushCJK()
			flushWord()
		}
	}
	flushCJK()
	flushWord()
	return out
}

func isCJK(r rune) bool {
	return unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) ||
		unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r)
}

// termHash is 64-bit FNV-1a; the two halves drive the Bloom probes.
func termHash(t string) uint64 {
	h := uint64(14695981039346656037)
	for i := 0; i < len(t); i++ {
		h ^= uint64(t[i])
		h *= 1099511628211
	}
	return h
}

const (
	bloomBitsPerTerm = 10
	bloomProbes      = 4
)

// bloom is a per-chunk set of term hashes.
type bloom struct {
	bits  []uint64
	terms uint16 // distinct terms, saturating
}

func newBloom(hashes map[uint64]struct{}) bloom {
	n := len(hashes)
	words := (n*bloomBitsPerTerm + 63) / 64
	if words == 0 {
		words = 1
	}
	b := bloom{bits: make([]uint64, words), terms: uint16(min(n, math.MaxUint16))}
	m := uint64(words * 64)
	for h := range hashes {
		h1, h2 := h&0xffffffff, (h>>32)|1
		for i := uint64(0); i < bloomProbes; i++ {
			p := (h1 + i*h2) % m
			b.bits[p/64] |= 1 << (p % 64)
		}
	}
	return b
}

func (b *bloom) has(h uint64) bool {
	if len(b.bits) == 0 {
		return false
	}
	m := uint64(len(b.bits) * 64)
	h1, h2 := h&0xffffffff, (h>>32)|1
	for i := uint64(0); i < bloomProbes; i++ {
		p := (h1 + i*h2) % m
		if b.bits[p/64]&(1<<(p%64)) == 0 {
			return false
		}
	}
	return true
}

// falsePositiveRate is the chance that a term not in the chunk still passes.
func (b *bloom) falsePositiveRate() float64 {
	if len(b.bits) == 0 {
		return 0
	}
	m := float64(len(b.bits) * 64)
	fill := 1 - math.Exp(-bloomProbes*float64(b.terms)/m)
	return math.Pow(fill, bloomProbes)
}

func termSet(texts ...string) map[uint64]struct{} {
	set := make(map[uint64]struct{})
	for _, t := range texts {
		for _, term := range IndexTerms(t) {
			set[termHash(term)] = struct{}{}
		}
	}
	return set
}

// queryTerm is one distinct term of a query.
type queryTerm struct {
	text string
	hash uint64
	// wide: the hash of the same word in full-width letters, which count as
	// a different word in the index (document search only; 0: not looked for)
	wide uint64
	// parts: the hashes of the two characters of a Chinese term, which are in
	// every filter the term is in. A filter that passes the term but not
	// them passed it by mistake (document search only; 0: not looked at)
	parts [2]uint64
	idf   float64
}

// in reports whether a term filter passes the term.
func (t *queryTerm) in(b *bloom) bool {
	if !b.has(t.hash) && (t.wide == 0 || !b.has(t.wide)) {
		return false
	}
	return t.parts[0] == 0 || b.has(t.parts[0]) && b.has(t.parts[1])
}

// maxQueryTerms: a set of query terms is a bit mask of 64 bits.
const maxQueryTerms = 64

func queryTerms(q string) []queryTerm {
	seen := map[string]bool{}
	var out []queryTerm
	for _, t := range Terms(q) {
		if seen[t] {
			continue
		}
		seen[t] = true
		out = append(out, queryTerm{text: t, hash: termHash(t)})
		if len(out) == maxQueryTerms {
			break
		}
	}
	return out
}

func idf(n, df float64) float64 {
	if df < 0.5 {
		df = 0.5
	}
	return math.Log(1 + (n-df+0.5)/(df+0.5))
}

// bm25 scores text exactly for the query terms (k1=1.2, b=0.75).
func bm25(text string, terms []queryTerm, avgLen float64) float64 {
	tf := map[string]int{}
	for _, t := range IndexTerms(text) {
		tf[t]++
	}
	counts := make([]int, len(terms))
	for i, qt := range terms {
		counts[i] = tf[qt.text]
	}
	return bm25Counts(counts, len(tf), terms, avgLen)
}

// bm25Counts is bm25 of a text of length distinct terms that contains
// terms[i] counts[i] times.
func bm25Counts(counts []int, length int, terms []queryTerm, avgLen float64) float64 {
	// length is counted in distinct terms, like the index's term filters
	if avgLen <= 0 {
		avgLen = float64(length)
	}
	norm := 1.2 * (0.25 + 0.75*float64(length)/math.Max(avgLen, 1))
	var s float64
	for i, qt := range terms {
		f := float64(counts[i])
		if f == 0 {
			continue
		}
		s += qt.idf * f * 2.2 / (f + norm)
	}
	return s
}

// coverage is the share of the query's idf mass found in text.
func coverage(text string, terms []queryTerm) float64 {
	var have, total float64
	lower := strings.ToLower(text)
	for _, qt := range terms {
		total += qt.idf
		if strings.Contains(lower, qt.text) {
			have += qt.idf
		}
	}
	if total == 0 {
		return 0
	}
	return have / total
}
