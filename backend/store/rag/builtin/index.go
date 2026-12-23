package builtin

import (
	"container/heap"
	"math"
	"runtime"
	"slices"
	"sort"
	"sync"
)

// Access is who is searching. A document is visible when it is open, or
// when it lists at least one of the searcher's groups. A document with an
// empty group list is visible to nobody. When Tags is set, the document must
// also carry one of them.
type Access struct {
	Groups []int
	Tags   []string
}

// DocACL is a document's visibility.
type DocACL struct {
	Open   bool
	Groups []int
	Tags   []string
}

func (a DocACL) visibleTo(acc Access) bool {
	if !a.Open && !intersectsInt(a.Groups, acc.Groups) {
		return false
	}
	if len(acc.Tags) > 0 && !intersectsStr(a.Tags, acc.Tags) {
		return false
	}
	return true
}

// answerableBy checks the group part of the permission only (an ACL from
// the authority carries no tags).
func (a DocACL) answerableBy(acc Access) bool {
	return a.Open || intersectsInt(a.Groups, acc.Groups)
}

func intersectsInt(a, b []int) bool {
	for _, x := range a {
		if slices.Contains(b, x) {
			return true
		}
	}
	return false
}

func intersectsStr(a, b []string) bool {
	for _, x := range a {
		if slices.Contains(b, x) {
			return true
		}
	}
	return false
}

// IndexedChunk is what the in-memory index needs from a chunk.
type IndexedChunk struct {
	ID    int64
	Seq   int
	Vec   qvec
	Terms bloom
}

type docEntry struct {
	id     string
	title  string // normalizeText, for the document search
	acl    DocACL
	chunks []int32
}

type chunkEntry struct {
	id    int64
	doc   *docEntry
	seq   int32
	vec   qvec
	terms bloom
}

// datasetIndex holds one dataset's vectors and term filters in memory.
type datasetIndex struct {
	mu     sync.RWMutex
	model  string
	dim    int
	chunks []chunkEntry // doc == nil marks a free slot
	free   []int32
	docs   map[string]*docEntry

	live     int
	sumTerms float64
	sumFP    float64
}

func newDatasetIndex(model string, dim int) *datasetIndex {
	return &datasetIndex{model: model, dim: dim, docs: map[string]*docEntry{}}
}

func (x *datasetIndex) replaceDoc(id, title string, acl DocACL, chunks []IndexedChunk) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.removeLocked(id)
	if len(chunks) == 0 {
		return
	}
	d := &docEntry{id: id, title: normalizeText(title), acl: acl, chunks: make([]int32, 0, len(chunks))}
	for _, c := range chunks {
		if len(c.Vec.q) != x.dim {
			continue // never mix dimensions; the engine rejects these earlier
		}
		e := chunkEntry{id: c.ID, doc: d, seq: int32(c.Seq), vec: c.Vec, terms: c.Terms}
		var slot int32
		if n := len(x.free); n > 0 {
			slot = x.free[n-1]
			x.free = x.free[:n-1]
			x.chunks[slot] = e
		} else {
			slot = int32(len(x.chunks))
			x.chunks = append(x.chunks, e)
		}
		d.chunks = append(d.chunks, slot)
		x.live++
		x.sumTerms += float64(c.Terms.terms)
		x.sumFP += c.Terms.falsePositiveRate()
	}
	x.docs[id] = d
}

func (x *datasetIndex) removeDoc(id string) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.removeLocked(id)
}

func (x *datasetIndex) removeLocked(id string) {
	d, ok := x.docs[id]
	if !ok {
		return
	}
	for _, slot := range d.chunks {
		e := &x.chunks[slot]
		x.live--
		x.sumTerms -= float64(e.terms.terms)
		x.sumFP -= e.terms.falsePositiveRate()
		*e = chunkEntry{}
		x.free = append(x.free, slot)
	}
	delete(x.docs, id)
}

func (x *datasetIndex) setACL(id string, acl DocACL) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if d, ok := x.docs[id]; ok {
		d.acl = acl
	}
}

type stats struct {
	Docs, Chunks int
	Bytes        int64
}

func (x *datasetIndex) stats() stats {
	x.mu.RLock()
	defer x.mu.RUnlock()
	var b int64
	for i := range x.chunks {
		e := &x.chunks[i]
		if e.doc == nil {
			continue
		}
		b += int64(len(e.vec.q)) + int64(len(e.terms.bits))*8 + 64
	}
	return stats{Docs: len(x.docs), Chunks: x.live, Bytes: b}
}

// hit is one candidate chunk.
type hit struct {
	id     int64
	slot   int32
	doc    string
	seq    int
	score  float64 // cosine, or approximate keyword score
	cosine float64

	// for the document search only
	title    string // of the document, normalized
	terms    uint64 // the query terms its filter passes (bit i: terms[i])
	length   uint16 // distinct terms in the chunk
	byVector bool
}

type searchResult struct {
	vector  []hit // by cosine, best first
	keyword []hit // by approximate keyword score, best first
	n       float64
	avgLen  float64
	// df is the estimated number of chunks with each query term; for the
	// document search the number whose filter passes it (docQuery.estimate)
	df []float64
}

// search scans every visible chunk once: it scores the vector, tests the
// query terms against the chunk's term filter, and keeps the best kVec
// vector hits and kKw keyword candidates. q must be a unit vector of the
// index dimension, or nil to skip the vector part.
func (x *datasetIndex) search(q *qvec, terms []queryTerm, acc Access, kVec, kKw int) searchResult {
	x.mu.RLock()
	defer x.mu.RUnlock()
	if q != nil && len(q.q) != x.dim {
		q = nil
	}
	masks, all, res := x.scan(q, terms, acc, kVec, nil)
	res.vector = all.sorted()

	if len(terms) > 0 {
		var kw hitHeap
		for i, m := range masks {
			if m == 0 {
				continue
			}
			e := &x.chunks[i]
			s := keywordScore(m, terms, e.terms.terms, res.avgLen)
			kw.pushTop(hit{id: e.id, slot: int32(i), doc: e.doc.id, seq: int(e.seq), score: s}, kKw)
		}
		res.keyword = kw.sorted()
		if q != nil {
			for i := range res.keyword {
				res.keyword[i].cosine = q.cosine(x.chunks[res.keyword[i].slot].vec)
			}
		}
	}
	return res
}

// keywordScore approximates BM25 from the terms a chunk's filter passes.
func keywordScore(mask uint64, terms []queryTerm, chunkTerms uint16, avgLen float64) float64 {
	var s float64
	for t := range terms {
		if mask&(1<<t) != 0 {
			s += terms[t].idf
		}
	}
	norm := 1.2 * (0.25 + 0.75*float64(chunkTerms)/math.Max(avgLen, 1))
	s *= 2.2 / (1 + norm)
	return s
}

// docView is the part of an index a document search looks at (searchDocs).
type docView struct {
	in      []bool    // by slot: a chunk of a document the searcher may find
	cosines []float32 // by slot, filled in by scan
}

// scan tests every chunk for the terms and, for answers, sets their idf. It
// returns, for the chunks acc may see, the terms found (bit i: terms[i]) by slot and the
// best kVec vector hits. The caller holds x.mu and has checked q.
//
// How rare a term is counts all chunks for answers. For the document search
// (view set) the chunks outside the view do not exist: they count for
// nothing, because its results tell how much of the search text a document
// contains, rare words weighing more, and must not tell which words are
// common in documents the searcher cannot see.
func (x *datasetIndex) scan(q *qvec, terms []queryTerm, acc Access, kVec int, view *docView) ([]uint64, hitHeap, searchResult) {
	n := len(x.chunks)
	workers := min(runtime.GOMAXPROCS(0), max(1, n/4096))
	type partial struct {
		vec hitHeap
		df  []int

		live     int // of the view, like the fields of datasetIndex
		sumTerms float64
	}
	masks := make([]uint64, n)
	parts := make([]partial, workers)
	var wg sync.WaitGroup
	per := (n + workers - 1) / workers
	for w := 0; w < workers; w++ {
		lo, hi := w*per, min((w+1)*per, n)
		wg.Add(1)
		go func(p *partial) {
			defer wg.Done()
			p.df = make([]int, len(terms))
			for i := lo; i < hi; i++ {
				e := &x.chunks[i]
				if e.doc == nil || view != nil && !view.in[i] {
					continue
				}
				if view != nil {
					p.live++
					p.sumTerms += float64(e.terms.terms)
				}
				var m uint64
				for t := range terms {
					if terms[t].in(&e.terms) {
						m |= 1 << t
						p.df[t]++
					}
				}
				if view == nil && !e.doc.acl.visibleTo(acc) {
					continue
				}
				masks[i] = m
				if q != nil {
					c := q.cosine(e.vec)
					if view != nil {
						view.cosines[i] = float32(c)
					}
					p.vec.pushTop(hit{id: e.id, slot: int32(i), doc: e.doc.id, seq: int(e.seq), score: c, cosine: c}, kVec)
				}
			}
		}(&parts[w])
	}
	wg.Wait()

	live, sumTerms := x.live, x.sumTerms
	if view != nil {
		live, sumTerms = 0, 0
		for _, p := range parts {
			live += p.live
			sumTerms += p.sumTerms
		}
	}
	res := searchResult{n: float64(live)}
	if live > 0 {
		res.avgLen = sumTerms / float64(live)
	}
	res.df = make([]float64, len(terms))
	var all hitHeap
	for _, p := range parts {
		for t, c := range p.df {
			res.df[t] += float64(c)
		}
		for _, h := range p.vec {
			all.pushTop(h, kVec)
		}
	}
	if view != nil {
		return masks, all, res
	}
	// Bloom false positives inflate the observed counts by about sumFP.
	for t := range res.df {
		res.df[t] = math.Max(res.df[t]-x.sumFP, 0.5)
		terms[t].idf = idf(res.n, res.df[t])
	}
	return masks, all, res
}

// hitHeap is a min-heap on score used to keep the top k.
type hitHeap []hit

func (h hitHeap) Len() int { return len(h) }
func (h hitHeap) Less(i, j int) bool {
	if h[i].score != h[j].score {
		return h[i].score < h[j].score
	}
	return h[i].id > h[j].id
}
func (h hitHeap) Swap(i, j int) { h[i], h[j] = h[j], h[i] }
func (h *hitHeap) Push(v any)   { *h = append(*h, v.(hit)) }
func (h *hitHeap) Pop() any {
	old := *h
	v := old[len(old)-1]
	*h = old[:len(old)-1]
	return v
}

func (h *hitHeap) pushTop(v hit, k int) {
	if k <= 0 {
		return
	}
	if len(*h) < k {
		heap.Push(h, v)
		return
	}
	if (*h)[0].score < v.score || ((*h)[0].score == v.score && (*h)[0].id > v.id) {
		(*h)[0] = v
		heap.Fix(h, 0)
	}
}

func (h hitHeap) sorted() []hit {
	out := slices.Clone([]hit(h))
	sort.Slice(out, func(i, j int) bool {
		if out[i].score != out[j].score {
			return out[i].score > out[j].score
		}
		return out[i].id < out[j].id
	})
	return out
}

// liveChunks is the number of chunks in the index.
func (x *datasetIndex) liveChunks() int {
	x.mu.RLock()
	defer x.mu.RUnlock()
	return x.live
}

// docChunks is the number of chunks a document has in the index.
func (x *datasetIndex) docChunks(id string) int {
	x.mu.RLock()
	defer x.mu.RUnlock()
	if d, ok := x.docs[id]; ok {
		return len(d.chunks)
	}
	return 0
}
