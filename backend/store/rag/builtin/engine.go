package builtin

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

// Config tunes the engine. Zero values take the defaults.
type Config struct {
	TopK              int // chunks returned
	VectorCandidates  int
	KeywordCandidates int
	RerankCandidates  int
	// MaxChunksPerDoc caps how many chunks one document is indexed with.
	MaxChunksPerDoc int
	EmbedBatch      int
	EmbedAttempts   int
	EmbedBackoff    time.Duration
	// SyncInterval is the minimum time between two polls of the change log.
	SyncInterval time.Duration
	// LoadBatch rows are read per statement when loading an index, with
	// LoadPause between statements to spread the load on MySQL.
	LoadBatch int
	LoadPause time.Duration
	// LoadRetryAfter: after a failed load, queries fail fast for this long
	// instead of hitting the database again.
	LoadRetryAfter time.Duration
	Chunking       ChunkOptions
}

func (c Config) withDefaults() Config {
	def := func(v *int, d int) {
		if *v <= 0 {
			*v = d
		}
	}
	def(&c.TopK, 10)
	def(&c.VectorCandidates, 60)
	def(&c.KeywordCandidates, 60)
	def(&c.RerankCandidates, 30)
	def(&c.MaxChunksPerDoc, 1000)
	def(&c.EmbedBatch, 10)
	def(&c.EmbedAttempts, 3)
	def(&c.LoadBatch, 500)
	if c.EmbedBackoff <= 0 {
		c.EmbedBackoff = 2 * time.Second
	}
	if c.SyncInterval <= 0 {
		c.SyncInterval = time.Second
	}
	if c.LoadPause < 0 {
		c.LoadPause = 0
	} else if c.LoadPause == 0 {
		c.LoadPause = 10 * time.Millisecond
	}
	if c.LoadRetryAfter <= 0 {
		c.LoadRetryAfter = 10 * time.Second
	}
	if c.Chunking.Target <= 0 {
		c.Chunking = DefaultChunkOptions
	}
	return c
}

// Engine indexes and searches documents.
type Engine struct {
	cfg    Config
	store  Store
	models Models
	log    *slog.Logger

	mu       sync.Mutex
	indexes  map[string]*datasetIndex
	loads    map[string]*loadCall
	failedAt map[string]time.Time

	syncMu    sync.Mutex
	tracker   changeTracker
	lastPrune time.Time
}

type loadCall struct {
	done chan struct{}
	idx  *datasetIndex
	err  error
}

func NewEngine(store Store, models Models, logger *slog.Logger, cfg Config) *Engine {
	return &Engine{
		cfg:      cfg.withDefaults(),
		store:    store,
		models:   models,
		log:      logger,
		indexes:  map[string]*datasetIndex{},
		loads:    map[string]*loadCall{},
		failedAt: map[string]time.Time{},
	}
}

// ---- datasets ----

func (e *Engine) CreateDataset(ctx context.Context) (string, error) {
	id := uuid.NewString()
	if err := e.store.CreateDataset(ctx, id); err != nil {
		return "", err
	}
	return id, nil
}

func (e *Engine) DeleteDataset(ctx context.Context, id string) error {
	if err := e.store.DeleteDataset(ctx, id); err != nil {
		return err
	}
	e.dropIndex(id)
	return nil
}

// ---- documents ----

type IndexRequest struct {
	DatasetID string
	DocID     string // empty: a new id is generated
	Title     string
	Markdown  string
	ACL       DocACL
}

// IndexDocument chunks, embeds and stores one document, and returns its id.
// It returns only after the document is searchable or has failed; the
// document status is RUNNING meanwhile and SUCCEEDED or FAILED afterwards.
func (e *Engine) IndexDocument(ctx context.Context, req IndexRequest) (string, error) {
	doc := &DocRecord{ID: req.DocID, DatasetID: req.DatasetID, Title: req.Title, ACL: req.ACL, Status: StatusRunning}
	if doc.ID == "" {
		doc.ID = uuid.NewString()
	}
	if err := e.store.SaveDocStatus(ctx, doc); err != nil {
		return "", fmt.Errorf("save document status: %w", err)
	}
	if err := e.indexDocument(ctx, doc, req.Markdown); err != nil {
		doc.Status, doc.Message = StatusFailed, truncate(err.Error(), 500)
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if serr := e.store.SaveDocStatus(sctx, doc); serr != nil {
			e.log.Error("save failed document status", "doc_id", doc.ID, "error", serr)
		}
		return doc.ID, err
	}
	return doc.ID, nil
}

var ErrModelMismatch = errors.New("embedding model mismatch")

func (e *Engine) indexDocument(ctx context.Context, doc *DocRecord, markdown string) error {
	chunks := SplitMarkdown(markdown, e.cfg.Chunking)
	if len(chunks) > e.cfg.MaxChunksPerDoc {
		doc.Message = fmt.Sprintf("文档过长，只索引了前 %d 个分片（共 %d 个）", e.cfg.MaxChunksPerDoc, len(chunks))
		chunks = chunks[:e.cfg.MaxChunksPerDoc]
	}
	var records []ChunkRecord
	if len(chunks) > 0 {
		emb, err := e.models.Embedder(ctx)
		if err != nil {
			return err
		}
		texts := make([]string, len(chunks))
		for i, c := range chunks {
			texts[i] = EmbeddingText(doc.Title, c)
		}
		vecs, err := e.embed(ctx, emb, texts)
		if err != nil {
			return err
		}
		dim := len(vecs[0])
		ds, err := e.store.ClaimDatasetModel(ctx, doc.DatasetID, emb.Key(), dim)
		if err != nil {
			return fmt.Errorf("check dataset embedding model: %w", err)
		}
		if ds.Model != emb.Key() || ds.Dim != dim {
			return fmt.Errorf("%w: 知识库的向量是用 %s（%d 维）生成的，当前向量模型是 %s（%d 维），不能混用，请重新学习全部文档",
				ErrModelMismatch, ds.Model, ds.Dim, emb.Key(), dim)
		}
		records = make([]ChunkRecord, len(chunks))
		for i, c := range chunks {
			unit := append([]float32(nil), vecs[i]...)
			Normalize(unit)
			q := quantize(unit)
			b := newBloom(termSet(doc.Title, c.Path, c.Text))
			records[i] = ChunkRecord{
				DatasetID: doc.DatasetID, DocID: doc.ID, Seq: c.Seq, Path: c.Path, Content: c.Text,
				Embedding: vecs[i], Q: q.q, QScale: q.scale,
				Terms: b.bits, TermCount: int(b.terms), TermFormat: termFormat,
			}
		}
	}
	doc.Status = StatusSucceeded
	doc.Chunks = len(records)
	if err := e.store.PublishDoc(ctx, doc, records); err != nil {
		return fmt.Errorf("store chunks: %w", err)
	}
	e.applyLocal(doc, records)
	e.maybePrune(ctx)
	return nil
}

// termFormat versions the stored keyword filter (tokenizer + Bloom layout).
const termFormat = 1

func (e *Engine) embed(ctx context.Context, emb Embedder, texts []string) ([][]float32, error) {
	out := make([][]float32, 0, len(texts))
	dim := 0
	for start := 0; start < len(texts); start += e.cfg.EmbedBatch {
		batch := texts[start:min(start+e.cfg.EmbedBatch, len(texts))]
		var vecs [][]float32
		var err error
		for attempt := 1; attempt <= e.cfg.EmbedAttempts; attempt++ {
			vecs, err = emb.Embed(ctx, batch)
			if err == nil {
				break
			}
			if attempt == e.cfg.EmbedAttempts || ctx.Err() != nil {
				break
			}
			select {
			case <-ctx.Done():
			case <-time.After(e.cfg.EmbedBackoff * time.Duration(attempt)):
			}
		}
		if err != nil {
			return nil, fmt.Errorf("调用向量模型失败: %w", err)
		}
		if len(vecs) != len(batch) {
			return nil, fmt.Errorf("向量模型返回了 %d 个向量，期望 %d 个", len(vecs), len(batch))
		}
		for _, v := range vecs {
			if dim == 0 {
				dim = len(v)
			}
			if len(v) == 0 || len(v) != dim || len(v) > 8192 {
				return nil, fmt.Errorf("向量模型返回的维度不一致或无效: %d", len(v))
			}
			if !Normalize(append([]float32(nil), v...)) {
				return nil, errors.New("向量模型返回了零向量或非法数值")
			}
		}
		out = append(out, vecs...)
	}
	return out, nil
}

func (e *Engine) DeleteDocuments(ctx context.Context, datasetID string, docIDs []string) error {
	if len(docIDs) == 0 {
		return nil
	}
	if err := e.store.DeleteDocs(ctx, datasetID, docIDs); err != nil {
		return err
	}
	if idx := e.loaded(datasetID); idx != nil {
		for _, id := range docIDs {
			idx.removeDoc(id)
		}
	}
	return nil
}

func (e *Engine) SetDocumentACL(ctx context.Context, datasetID, docID string, acl DocACL) error {
	if err := e.store.SetDocACL(ctx, datasetID, docID, acl); err != nil {
		return err
	}
	if idx := e.loaded(datasetID); idx != nil {
		idx.setACL(docID, acl)
	}
	return nil
}

func (e *Engine) GetDocuments(ctx context.Context, datasetID string, docIDs []string) ([]DocRecord, error) {
	return e.store.GetDocs(ctx, datasetID, docIDs)
}

// ---- search ----

type Turn struct {
	Role    string // "user" or "assistant"
	Content string
}

type SearchRequest struct {
	DatasetID string
	Query     string
	History   []Turn
	Access    Access
	// Threshold drops chunks whose cosine similarity is lower, unless the
	// chunk contains (nearly) all query terms. 0 disables it.
	Threshold float64
	// MaxPerDoc limits chunks per document; 0 means no limit.
	MaxPerDoc int
}

type Result struct {
	ChunkID int64
	DocID   string
	Seq     int
	Path    string
	Content string
	Cosine  float64
	Score   float64
}

type candidate struct {
	Result
	keyword  float64
	coverage float64
	vecRank  int
	kwRank   int
	fused    float64
}

// Search returns the query actually used (rewritten when there is a
// history) and the best chunks the searcher may see.
func (e *Engine) Search(ctx context.Context, req SearchRequest) (string, []Result, error) {
	query := strings.TrimSpace(req.Query)
	if len(req.History) > 0 {
		query = e.rewrite(ctx, req.History, query)
	}
	if query == "" {
		return query, nil, nil
	}
	idx, err := e.index(ctx, req.DatasetID)
	if err != nil {
		return query, nil, err
	}

	qv := e.queryVector(ctx, idx, query)
	terms := queryTerms(query)
	res := idx.search(qv, terms, req.Access, e.cfg.VectorCandidates, e.cfg.KeywordCandidates)

	byID := map[int64]*candidate{}
	var ids []int64
	add := func(h hit) *candidate {
		c, ok := byID[h.id]
		if !ok {
			c = &candidate{Result: Result{ChunkID: h.id, DocID: h.doc, Seq: h.seq, Cosine: h.cosine}}
			byID[h.id] = c
			ids = append(ids, h.id)
		}
		return c
	}
	for _, h := range res.vector {
		add(h)
	}
	for _, h := range res.keyword {
		add(h)
	}
	if len(ids) == 0 {
		return query, nil, nil
	}

	// Read the candidates' text and their documents' current permissions
	// from the database; this is the permission check that counts.
	texts, err := e.store.ChunkTexts(ctx, ids)
	if err != nil {
		return query, nil, fmt.Errorf("read chunks: %w", err)
	}
	docIDs := map[string]bool{}
	for _, t := range texts {
		docIDs[t.DocID] = true
	}
	docs, err := e.store.GetDocs(ctx, req.DatasetID, keys(docIDs))
	if err != nil {
		return query, nil, fmt.Errorf("read document permissions: %w", err)
	}
	docByID := map[string]DocRecord{}
	for _, d := range docs {
		docByID[d.ID] = d
	}
	var cands []*candidate
	for _, t := range texts {
		c := byID[t.ID]
		d, ok := docByID[t.DocID]
		if c == nil || !ok || t.DocID != c.DocID || t.Gen != d.Gen || !d.ACL.visibleTo(req.Access) {
			continue
		}
		c.Path, c.Content = t.Path, t.Content
		full := d.Title + "\n" + t.Path + "\n" + t.Content
		c.keyword = bm25(full, terms, res.avgLen)
		c.coverage = coverage(full, terms)
		cands = append(cands, c)
	}

	if req.Threshold > 0 && qv != nil {
		kept := cands[:0]
		for _, c := range cands {
			if c.Cosine >= req.Threshold || c.coverage >= 0.8 {
				kept = append(kept, c)
			}
		}
		cands = kept
	}
	fuse(cands, qv != nil)
	cands = e.rerank(ctx, query, cands, docByID)

	var out []Result
	perDoc := map[string]int{}
	for _, c := range cands {
		if req.MaxPerDoc > 0 && perDoc[c.DocID] >= req.MaxPerDoc {
			continue
		}
		perDoc[c.DocID]++
		out = append(out, c.Result)
		if len(out) == e.cfg.TopK {
			break
		}
	}
	return query, out, nil
}

// fuse ranks candidates by reciprocal rank fusion of the vector order and
// the exact keyword order.
func fuse(cands []*candidate, haveVector bool) {
	const k = 60.0
	sort.SliceStable(cands, func(i, j int) bool { return cands[i].Cosine > cands[j].Cosine })
	for i, c := range cands {
		c.vecRank = i + 1
	}
	sort.SliceStable(cands, func(i, j int) bool { return cands[i].keyword > cands[j].keyword })
	for i, c := range cands {
		c.kwRank = i + 1
	}
	for _, c := range cands {
		c.fused = 0
		if haveVector {
			c.fused += 1 / (k + float64(c.vecRank))
		}
		if c.keyword > 0 {
			c.fused += 1 / (k + float64(c.kwRank))
		}
		c.Score = c.fused
	}
	sort.SliceStable(cands, func(i, j int) bool {
		if cands[i].fused != cands[j].fused {
			return cands[i].fused > cands[j].fused
		}
		return cands[i].ChunkID < cands[j].ChunkID
	})
}

func (e *Engine) rerank(ctx context.Context, query string, cands []*candidate, docs map[string]DocRecord) []*candidate {
	if len(cands) < 2 {
		return cands
	}
	rr, err := e.models.Reranker(ctx)
	if err != nil {
		e.log.Warn("rerank model unavailable, using fused order", "error", err)
		return cands
	}
	if rr == nil {
		return cands
	}
	n := min(len(cands), e.cfg.RerankCandidates)
	texts := make([]string, n)
	for i := range n {
		c := cands[i]
		texts[i] = strings.TrimSpace(docs[c.DocID].Title + " " + c.Path + "\n" + c.Content)
	}
	rctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	scores, err := rr.Rerank(rctx, query, texts)
	if err != nil || len(scores) != n {
		e.log.Warn("rerank failed, using fused order", "error", err)
		return cands
	}
	head := cands[:n]
	for i, c := range head {
		c.Score = scores[i]
	}
	sort.SliceStable(head, func(i, j int) bool { return head[i].Score > head[j].Score })
	return cands
}

func (e *Engine) queryVector(ctx context.Context, idx *datasetIndex, query string) *qvec {
	if idx.dim == 0 {
		return nil
	}
	emb, err := e.models.Embedder(ctx)
	if err != nil {
		e.log.Warn("no embedding model, keyword search only", "error", err)
		return nil
	}
	if emb.Key() != idx.model {
		e.log.Warn("embedding model differs from the dataset's, keyword search only until it is rebuilt",
			"dataset_model", idx.model, "current_model", emb.Key())
		return nil
	}
	qctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	vecs, err := emb.Embed(qctx, []string{query})
	if err != nil || len(vecs) != 1 {
		e.log.Warn("embedding the query failed, keyword search only", "error", err)
		return nil
	}
	v := vecs[0]
	if len(v) != idx.dim || !Normalize(v) {
		e.log.Warn("query vector has the wrong dimension, keyword search only", "dim", len(v), "dataset_dim", idx.dim)
		return nil
	}
	q := quantize(v)
	return &q
}

const rewritePrompt = `你是知识库检索的查询改写助手。根据对话历史，把用户最后的问题改写成一个独立、完整、适合在知识库中检索的问题：补全代词和省略的主语，保留专有名词、型号和数字。只输出改写后的问题，不要解释；如果问题本身已经完整，原样输出。`

func (e *Engine) rewrite(ctx context.Context, history []Turn, query string) string {
	chat, err := e.models.Chat(ctx)
	if err != nil || chat == nil {
		if err != nil {
			e.log.Warn("chat model unavailable, query not rewritten", "error", err)
		}
		return query
	}
	if len(history) > 6 {
		history = history[len(history)-6:]
	}
	var b strings.Builder
	b.WriteString("对话历史：\n")
	for _, t := range history {
		role := "用户"
		if t.Role == "assistant" {
			role = "助手"
		}
		fmt.Fprintf(&b, "%s：%s\n", role, truncate(t.Content, 500))
	}
	fmt.Fprintf(&b, "\n最后的问题：%s", query)
	rctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	out, err := chat.Complete(rctx, rewritePrompt, b.String())
	out = strings.TrimSpace(out)
	if err != nil || out == "" || len([]rune(out)) > 300 {
		if err != nil {
			e.log.Warn("query rewrite failed, using the original question", "error", err)
		}
		return query
	}
	return out
}

// ---- in-memory index lifecycle ----

func (e *Engine) loaded(id string) *datasetIndex {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.indexes[id]
}

func (e *Engine) dropIndex(id string) {
	e.mu.Lock()
	delete(e.indexes, id)
	e.mu.Unlock()
}

// applyLocal puts a document this process just published into its own
// index right away; the change log replays it idempotently.
func (e *Engine) applyLocal(doc *DocRecord, records []ChunkRecord) {
	idx := e.loaded(doc.DatasetID)
	if idx == nil {
		return
	}
	if idx.dim == 0 && len(records) > 0 {
		e.dropIndex(doc.DatasetID) // first vectors of the dataset: reload with its dimension
		return
	}
	idx.replaceDoc(doc.ID, doc.ACL, toIndexed(records))
}

func toIndexed(records []ChunkRecord) []IndexedChunk {
	out := make([]IndexedChunk, 0, len(records))
	for _, r := range records {
		out = append(out, indexedChunk(r))
	}
	return out
}

func indexedChunk(r ChunkRecord) IndexedChunk {
	return IndexedChunk{
		ID:    r.ID,
		Seq:   r.Seq,
		Vec:   qvec{q: r.Q, scale: r.QScale},
		Terms: bloom{bits: r.Terms, terms: uint16(min(r.TermCount, 65535))},
	}
}

// Warmup loads every dataset into memory, one batch at a time.
func (e *Engine) Warmup(ctx context.Context) error {
	ids, err := e.store.ListDatasetIDs(ctx)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if _, err := e.index(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

// Stats reports what the in-memory indexes hold.
func (e *Engine) Stats() (docs, chunks int, bytes int64) {
	e.mu.Lock()
	list := make([]*datasetIndex, 0, len(e.indexes))
	for _, x := range e.indexes {
		list = append(list, x)
	}
	e.mu.Unlock()
	for _, x := range list {
		s := x.stats()
		docs += s.Docs
		chunks += s.Chunks
		bytes += s.Bytes
	}
	return
}

func (e *Engine) index(ctx context.Context, id string) (*datasetIndex, error) {
	if err := e.syncChanges(ctx); err != nil {
		e.log.Warn("sync index changes failed, searching the current index", "error", err)
	}
	e.mu.Lock()
	if idx, ok := e.indexes[id]; ok {
		e.mu.Unlock()
		return idx, nil
	}
	call, ok := e.loads[id]
	if !ok {
		if at, failed := e.failedAt[id]; failed && time.Since(at) < e.cfg.LoadRetryAfter {
			e.mu.Unlock()
			return nil, errors.New("知识库索引加载失败，请稍后再试")
		}
		call = &loadCall{done: make(chan struct{})}
		e.loads[id] = call
		go func() {
			// Loading continues even if the first caller gives up, so the
			// work is not wasted; it has its own bound.
			lctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Minute)
			defer cancel()
			call.idx, call.err = e.load(lctx, id)
			e.mu.Lock()
			delete(e.loads, id)
			if call.err == nil {
				e.indexes[id] = call.idx
				delete(e.failedAt, id)
			} else {
				e.failedAt[id] = time.Now()
			}
			e.mu.Unlock()
			close(call.done)
		}()
	}
	e.mu.Unlock()
	select {
	case <-call.done:
		if call.err != nil {
			return nil, fmt.Errorf("load index: %w", call.err)
		}
		return call.idx, nil
	case <-ctx.Done():
		return nil, fmt.Errorf("知识库索引正在加载，请稍后再试: %w", ctx.Err())
	}
}

func (e *Engine) load(ctx context.Context, id string) (*datasetIndex, error) {
	start := time.Now()
	// Changes from here on are replayed onto the index after it is loaded.
	if err := e.initTracker(ctx); err != nil {
		return nil, err
	}
	ds, err := e.store.GetDataset(ctx, id)
	if err != nil {
		return nil, err
	}
	idx := newDatasetIndex(ds.Model, ds.Dim)
	docs := map[string]DocRecord{}
	for after := ""; ; {
		page, err := e.store.LoadDocs(ctx, id, after, e.cfg.LoadBatch)
		if err != nil {
			return nil, err
		}
		for _, d := range page {
			docs[d.ID] = d
		}
		if len(page) < e.cfg.LoadBatch {
			break
		}
		after = page[len(page)-1].ID
		e.pause(ctx)
	}
	perDoc := map[string][]IndexedChunk{}
	for after := int64(0); ; {
		page, err := e.store.LoadChunks(ctx, id, after, e.cfg.LoadBatch)
		if err != nil {
			return nil, err
		}
		for _, c := range page {
			if d, ok := docs[c.DocID]; ok && d.Gen == c.Gen && c.TermFormat == termFormat {
				perDoc[c.DocID] = append(perDoc[c.DocID], indexedChunk(c))
			}
		}
		if len(page) < e.cfg.LoadBatch {
			break
		}
		after = page[len(page)-1].ID
		e.pause(ctx)
	}
	for docID, chunks := range perDoc {
		idx.replaceDoc(docID, docs[docID].ACL, chunks)
		delete(perDoc, docID)
	}
	s := idx.stats()
	e.log.Info("loaded retrieval index", "dataset_id", id, "docs", s.Docs, "chunks", s.Chunks,
		"bytes", s.Bytes, "took", time.Since(start).String())
	return idx, nil
}

func (e *Engine) pause(ctx context.Context) {
	select {
	case <-ctx.Done():
	case <-time.After(e.cfg.LoadPause):
	}
}

func (e *Engine) initTracker(ctx context.Context) error {
	e.syncMu.Lock()
	defer e.syncMu.Unlock()
	if e.tracker.inited {
		return nil
	}
	max, err := e.store.MaxChangeID(ctx)
	if err != nil {
		return fmt.Errorf("read change log: %w", err)
	}
	e.tracker.reset(max)
	e.lastSyncOK()
	return nil
}

func (e *Engine) lastSyncOK() { e.tracker.lastSync = time.Now() }

// syncChanges applies other processes' writes to the loaded indexes.
func (e *Engine) syncChanges(ctx context.Context) error {
	e.syncMu.Lock()
	defer e.syncMu.Unlock()
	if !e.tracker.inited || time.Since(e.tracker.lastSync) < e.cfg.SyncInterval {
		return nil
	}
	if time.Since(e.tracker.lastSync) > changeRetention/2 {
		// The log may have been pruned past us: start over.
		e.mu.Lock()
		e.indexes = map[string]*datasetIndex{}
		e.mu.Unlock()
		max, err := e.store.MaxChangeID(ctx)
		if err != nil {
			return err
		}
		e.tracker.reset(max)
		e.lastSyncOK()
		return nil
	}
	for page := 0; page < 20; page++ {
		changes, err := e.store.Changes(ctx, e.tracker.watermark, 500)
		if err != nil {
			return err
		}
		fresh := e.tracker.observe(changes, time.Now())
		if err := e.apply(ctx, fresh); err != nil {
			e.tracker.forget(fresh) // retry these next time
			return err
		}
		if len(changes) < 500 {
			break
		}
	}
	e.lastSyncOK()
	return nil
}

func (e *Engine) apply(ctx context.Context, changes []Change) error {
	byDataset := map[string]map[string]bool{}
	for _, c := range changes {
		if e.loaded(c.DatasetID) == nil {
			continue
		}
		if c.DocID == "" {
			e.dropIndex(c.DatasetID)
			delete(byDataset, c.DatasetID)
			continue
		}
		if byDataset[c.DatasetID] == nil {
			byDataset[c.DatasetID] = map[string]bool{}
		}
		byDataset[c.DatasetID][c.DocID] = true
	}
	for dsID, set := range byDataset {
		idx := e.loaded(dsID)
		if idx == nil {
			continue
		}
		ids := keys(set)
		for start := 0; start < len(ids); start += 100 {
			batch := ids[start:min(start+100, len(ids))]
			docs, err := e.store.GetDocs(ctx, dsID, batch)
			if err != nil {
				return err
			}
			chunks, err := e.store.DocChunks(ctx, docs)
			if err != nil {
				return err
			}
			if idx.dim == 0 && len(chunks) > 0 {
				e.dropIndex(dsID)
				break
			}
			per := map[string][]IndexedChunk{}
			for _, c := range chunks {
				if c.TermFormat == termFormat {
					per[c.DocID] = append(per[c.DocID], indexedChunk(c))
				}
			}
			present := map[string]bool{}
			for _, d := range docs {
				present[d.ID] = true
				idx.replaceDoc(d.ID, d.ACL, per[d.ID])
			}
			for _, id := range batch {
				if !present[id] {
					idx.removeDoc(id)
				}
			}
		}
	}
	return nil
}

const changeRetention = 72 * time.Hour

func (e *Engine) maybePrune(ctx context.Context) {
	e.syncMu.Lock()
	due := time.Since(e.lastPrune) > 10*time.Minute
	if due {
		e.lastPrune = time.Now()
	}
	e.syncMu.Unlock()
	if !due {
		return
	}
	if err := e.store.PruneChanges(ctx, time.Now().Add(-changeRetention)); err != nil {
		e.log.Warn("prune change log failed", "error", err)
	}
}

func keys[T comparable](m map[T]bool) []T {
	out := make([]T, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
