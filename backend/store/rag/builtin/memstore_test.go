package builtin

import (
	"context"
	"hash/fnv"
	"math"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"
)

// memStore is an in-memory Store for unit tests.
type memStore struct {
	mu       sync.Mutex
	datasets map[string]*DatasetRecord
	docs     map[string]*DocRecord
	chunks   map[int64]ChunkRecord
	changes  []Change
	models   map[string]ModelRecord
	nextID   int64
	nextCh   int64
	failNext error // returned by the next failN calls that check it
	failN    int
	calls    int
}

func newMemStore() *memStore {
	return &memStore{datasets: map[string]*DatasetRecord{}, docs: map[string]*DocRecord{}, chunks: map[int64]ChunkRecord{}, models: map[string]ModelRecord{}}
}

func dk(ds, id string) string { return ds + "\x00" + id }

func (m *memStore) fail() error {
	m.calls++
	if err := m.failNext; err != nil {
		m.failN--
		if m.failN <= 0 {
			m.failNext = nil
		}
		return err
	}
	return nil
}

func (m *memStore) CreateDataset(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.datasets[id]; !ok {
		m.datasets[id] = &DatasetRecord{ID: id}
	}
	return m.fail()
}

func (m *memStore) GetDataset(_ context.Context, id string) (*DatasetRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.fail(); err != nil {
		return nil, err
	}
	if d, ok := m.datasets[id]; ok {
		cp := *d
		return &cp, nil
	}
	return &DatasetRecord{ID: id}, nil
}

func (m *memStore) ListDatasetIDs(context.Context) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var ids []string
	for id := range m.datasets {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids, m.fail()
}

func (m *memStore) ClaimDatasetModel(_ context.Context, id, model string, dim int) (*DatasetRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, ok := m.datasets[id]
	if !ok {
		d = &DatasetRecord{ID: id}
		m.datasets[id] = d
	}
	if d.Model == "" {
		d.Model, d.Dim = model, dim
	}
	cp := *d
	return &cp, m.fail()
}

func (m *memStore) change(ds, doc string) {
	m.nextCh++
	m.changes = append(m.changes, Change{ID: m.nextCh, DatasetID: ds, DocID: doc, CreatedAt: time.Now()})
}

func (m *memStore) DeleteDataset(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.datasets, id)
	for k, d := range m.docs {
		if d.DatasetID == id {
			delete(m.docs, k)
		}
	}
	for k, c := range m.chunks {
		if c.DatasetID == id {
			delete(m.chunks, k)
		}
	}
	m.change(id, "")
	return m.fail()
}

func (m *memStore) SaveDocStatus(_ context.Context, doc *DocRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.fail(); err != nil {
		return err
	}
	d, ok := m.docs[dk(doc.DatasetID, doc.ID)]
	if !ok {
		d = &DocRecord{ID: doc.ID, DatasetID: doc.DatasetID}
		m.docs[dk(doc.DatasetID, doc.ID)] = d
	}
	d.UpdatedAt = time.Now()
	d.Title, d.ACL, d.Status, d.Message = doc.Title, doc.ACL, doc.Status, doc.Message
	return nil
}

func (m *memStore) PublishDoc(_ context.Context, doc *DocRecord, chunks []ChunkRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.fail(); err != nil {
		return err
	}
	d := m.docs[dk(doc.DatasetID, doc.ID)]
	if d == nil {
		return errMock
	}
	gen := d.Gen + 1
	for k, c := range m.chunks {
		if c.DocID == doc.ID && c.DatasetID == doc.DatasetID {
			delete(m.chunks, k)
		}
	}
	for i := range chunks {
		m.nextID++
		c := chunks[i]
		c.ID, c.Gen, c.DocID, c.DatasetID = m.nextID, gen, doc.ID, doc.DatasetID
		chunks[i].ID = c.ID
		m.chunks[c.ID] = c
	}
	*d = *doc
	d.Gen = gen
	d.UpdatedAt = time.Now()
	doc.Gen = gen
	m.change(doc.DatasetID, doc.ID)
	return nil
}

func (m *memStore) SetDocACL(_ context.Context, ds, id string, acl DocACL) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if d, ok := m.docs[dk(ds, id)]; ok {
		d.ACL = acl
	}
	m.change(ds, id)
	return m.fail()
}

func (m *memStore) ReplaceDocACL(_ context.Context, ds, id string, old, acl DocACL) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, ok := m.docs[dk(ds, id)]
	if !ok || !reflect.DeepEqual(nonNilACL(d.ACL), nonNilACL(old)) {
		return false, m.fail()
	}
	d.ACL = acl
	m.change(ds, id)
	return true, m.fail()
}

func nonNilACL(a DocACL) DocACL {
	return DocACL{Open: a.Open, Groups: nonNilInts(a.Groups), Tags: nonNilStrings(a.Tags)}
}

func (m *memStore) DeleteDocs(_ context.Context, ds string, ids []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, id := range ids {
		delete(m.docs, dk(ds, id))
		for k, c := range m.chunks {
			if c.DocID == id && c.DatasetID == ds {
				delete(m.chunks, k)
			}
		}
		m.change(ds, id)
	}
	return m.fail()
}

func (m *memStore) GetDocs(_ context.Context, ds string, ids []string) ([]DocRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.fail(); err != nil {
		return nil, err
	}
	var out []DocRecord
	for _, id := range ids {
		if d, ok := m.docs[dk(ds, id)]; ok {
			out = append(out, *d)
		}
	}
	return out, nil
}

func (m *memStore) LoadDocs(_ context.Context, ds, after string, limit int) ([]DocRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []DocRecord
	for _, d := range m.docs {
		if d.DatasetID == ds && d.ID > after {
			out = append(out, *d)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, m.fail()
}

func (m *memStore) LoadChunks(_ context.Context, ds string, after int64, limit int) ([]ChunkRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []ChunkRecord
	for _, c := range m.chunks {
		if c.DatasetID == ds && c.ID > after {
			c.Content = ""
			out = append(out, c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, m.fail()
}

func (m *memStore) DocChunks(_ context.Context, docs []DocRecord) ([]ChunkRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []ChunkRecord
	for _, d := range docs {
		for _, c := range m.chunks {
			if c.DocID == d.ID && c.DatasetID == d.DatasetID && c.Gen == d.Gen {
				out = append(out, c)
			}
		}
	}
	return out, m.fail()
}

func (m *memStore) ChunkTexts(_ context.Context, ds string, ids []int64) ([]ChunkRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.fail(); err != nil {
		return nil, err
	}
	var out []ChunkRecord
	for _, id := range ids {
		if c, ok := m.chunks[id]; ok && c.DatasetID == ds {
			out = append(out, c)
		}
	}
	return out, nil
}

func (m *memStore) MaxChangeID(context.Context) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.nextCh, m.fail()
}

func (m *memStore) Changes(_ context.Context, after int64, limit int) ([]Change, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Change
	for _, c := range m.changes {
		if c.ID > after {
			out = append(out, c)
		}
	}
	if len(out) > limit {
		out = out[:limit]
	}
	return out, m.fail()
}

func (m *memStore) PruneChanges(context.Context, time.Duration) error { return nil }

func (m *memStore) ChangesByIDs(_ context.Context, ids []int64) ([]Change, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Change
	for _, c := range m.changes {
		for _, id := range ids {
			if c.ID == id {
				out = append(out, c)
			}
		}
	}
	return out, m.fail()
}

func (m *memStore) ChunkCount(_ context.Context, ds string) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var n int64
	for _, d := range m.docs {
		if d.DatasetID == ds {
			n += int64(d.Chunks)
		}
	}
	return n, m.fail()
}

func (m *memStore) PurgeStaleChunks(_ context.Context, ds string, _ int64, _ int, _ time.Duration) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k, c := range m.chunks {
		if c.DatasetID != ds {
			continue
		}
		if d, ok := m.docs[dk(ds, c.DocID)]; !ok || d.Gen != c.Gen {
			delete(m.chunks, k)
		}
	}
	return 0, m.fail()
}

func (m *memStore) ListModels(context.Context) ([]ModelRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []ModelRecord
	for _, r := range m.models {
		out = append(out, r)
	}
	return out, nil
}

func (m *memStore) SaveModel(_ context.Context, r *ModelRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.models[r.ID] = *r
	return nil
}

func (m *memStore) DeleteModel(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.models, id)
	return nil
}

// hashEmbed is a deterministic stand-in for an embedding model: a signed
// bag of the text's index terms hashed into dim buckets. Texts sharing
// words get similar vectors, which is all the tests need.
func hashEmbed(text string, dim int) []float32 {
	v := make([]float32, dim)
	for _, t := range IndexTerms(text) {
		h := fnv.New64a()
		_, _ = h.Write([]byte(t))
		x := h.Sum64()
		w := float32(1)
		if len([]rune(t)) == 1 {
			w = 0.3 // single characters carry less meaning than words
		}
		if x&1 == 1 {
			w = -w
		}
		v[(x>>1)%uint64(dim)] += w
	}
	var s float64
	for _, f := range v {
		s += float64(f * f)
	}
	if s == 0 {
		v[0] = 1
	} else {
		inv := float32(1 / math.Sqrt(s))
		for i := range v {
			v[i] *= inv
		}
	}
	return v
}

type mockEmbedder struct {
	dim   int
	key   string
	mu    sync.Mutex
	calls int
	fails int // fail this many calls first
}

func (e *mockEmbedder) Key() string { return e.key }
func (e *mockEmbedder) Embed(_ context.Context, texts []string) ([][]float32, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.calls++
	if e.fails > 0 {
		e.fails--
		return nil, errMock
	}
	out := make([][]float32, len(texts))
	for i, t := range texts {
		out[i] = hashEmbed(t, e.dim)
	}
	return out, nil
}

type mockErr string

func (e mockErr) Error() string { return string(e) }

const errMock = mockErr("mock embedding service unavailable")

type mockReranker struct {
	// prefer moves documents containing this text to the top
	prefer string
	err    error
	calls  int
}

func (r *mockReranker) Rerank(_ context.Context, _ string, docs []string) ([]float64, error) {
	r.calls++
	if r.err != nil {
		return nil, r.err
	}
	out := make([]float64, len(docs))
	for i, d := range docs {
		out[i] = -float64(i)
		if r.prefer != "" && containsText(d, r.prefer) {
			out[i] = 100
		}
	}
	return out, nil
}

func containsText(s, sub string) bool { return sub != "" && strings.Contains(s, sub) }

type mockChat struct {
	answer string
	got    string
}

func (c *mockChat) Complete(_ context.Context, _, user string) (string, error) {
	c.got = user
	return c.answer, nil
}

type mockModels struct {
	emb    Embedder
	rr     Reranker
	chat   ChatModel
	embErr error
}

func (m *mockModels) Embedder(context.Context) (Embedder, error) {
	if m.embErr != nil {
		return nil, m.embErr
	}
	return m.emb, nil
}
func (m *mockModels) Reranker(context.Context) (Reranker, error) { return m.rr, nil }
func (m *mockModels) Chat(context.Context) (ChatModel, error)    { return m.chat, nil }
func (m *mockModels) Invalidate()                                {}
