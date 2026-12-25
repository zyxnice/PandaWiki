package builtin

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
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
	// SearchConcurrency bounds the searches of one process that read the
	// database at the same time; a search waits at most SearchQueueWait for
	// a slot and then fails with ErrBusy.
	SearchConcurrency int
	SearchQueueWait   time.Duration
	// MaxChunks caps the chunks all in-memory indexes hold together. A
	// dataset that does not fit is not loaded (searches on it fail with
	// ErrIndexFull) instead of the process running out of memory.
	MaxChunks int
	// ReconcileBatch documents are checked per step of Reconcile, with
	// ReconcilePause between steps.
	ReconcileBatch int
	ReconcilePause time.Duration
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
	def(&c.SearchConcurrency, 4)
	def(&c.MaxChunks, 500000)
	def(&c.ReconcileBatch, 200)
	if c.SearchQueueWait <= 0 {
		c.SearchQueueWait = 3 * time.Second
	}
	if c.ReconcilePause <= 0 {
		c.ReconcilePause = 200 * time.Millisecond
	}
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
	cfg       Config
	store     Store
	models    Models
	log       *slog.Logger
	authority Authority
	sem       chan struct{}

	mu       sync.Mutex
	indexes  map[string]*datasetIndex
	loads    map[string]*loadCall
	failedAt map[string]time.Time

	syncMu    sync.Mutex
	tracker   changeTracker
	lastPrune time.Time
	capWarned time.Time
}

var (
	// ErrBusy: too many searches at once in this process.
	ErrBusy = errors.New("检索请求过多，请稍后再试")
	// ErrIndexFull: the dataset does not fit under Config.MaxChunks.
	ErrIndexFull = errors.New("知识库分片总数超过检索索引上限（RAG_MAX_INDEX_CHUNKS），请联系管理员")
	// errDatasetReset: the dataset was deleted while it was being loaded.
	errDatasetReset = errors.New("dataset changed while loading")
)

type loadCall struct {
	done chan struct{}
	idx  *datasetIndex
	err  error
}

func NewEngine(store Store, models Models, logger *slog.Logger, cfg Config) *Engine {
	cfg = cfg.withDefaults()
	return &Engine{
		cfg:      cfg,
		store:    store,
		models:   models,
		log:      logger,
		sem:      make(chan struct{}, cfg.SearchConcurrency),
		indexes:  map[string]*datasetIndex{},
		loads:    map[string]*loadCall{},
		failedAt: map[string]time.Time{},
	}
}

// SetAuthority makes Search check every result against the application's
// own records before returning it, and enables Reconcile.
func (e *Engine) SetAuthority(a Authority) { e.authority = a }

func (e *Engine) acquire(ctx context.Context) (func(), error) {
	t := time.NewTimer(e.cfg.SearchQueueWait)
	defer t.Stop()
	select {
	case e.sem <- struct{}{}:
		return func() { <-e.sem }, nil
	case <-t.C:
		return nil, ErrBusy
	case <-ctx.Done():
		return nil, ctx.Err()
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
		if errors.Is(err, ErrConcurrentPublish) {
			// Another process indexed (or deleted) the same document first;
			// the change log brings its result here.
			e.log.Info("document indexed concurrently elsewhere, this attempt dropped", "doc_id", doc.ID)
			return doc.ID, nil
		}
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
				Q: q.q, QScale: q.scale,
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
	// ListableDocs turns the request into the document search of the front
	// end: only the documents it returns, each once, direct matches first
	// (docsearch.go). It is called once per search and returns the ids of
	// all documents the searcher may open. Nil for answers.
	ListableDocs func(ctx context.Context) (map[string]bool, error)
}

type Result struct {
	ChunkID int64
	DocID   string
	Seq     int
	Path    string
	Content string
	Cosine  float64
	Score   float64
	// Direct: the title or the text matches the search text, not only the
	// vector. Set with SearchRequest.ListableDocs only.
	Direct bool
}

type candidate struct {
	Result
	keyword  float64
	coverage float64
	vecRank  int
	kwRank   int
	fused    float64

	// with SearchRequest.ListableDocs only
	hit    hit
	match  docMatch
	terms  uint64 // the query terms in the title and the text
	counts []int  // how often they contain each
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
	var docs *docQuery
	if req.ListableDocs != nil {
		if docs = newDocQuery(query); docs == nil {
			return query, nil, nil
		}
	}
	idx, err := e.index(ctx, req.DatasetID)
	if err != nil {
		return query, nil, err
	}

	qv := e.queryVector(ctx, idx, query)
	if docs != nil {
		out, err := e.searchDocs(ctx, req, idx, query, docs, qv)
		return query, out, err
	}
	terms := queryTerms(query)

	// Only the part that scans memory and reads the database holds a slot;
	// the model calls (rewrite, embedding, rerank) do not.
	release, err := e.acquire(ctx)
	if err != nil {
		return query, nil, err
	}
	cands, docByID, err := e.candidates(ctx, req, idx, qv, terms)
	release()
	if err != nil || len(cands) == 0 {
		return query, nil, err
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

// candidates scans the index and keeps the hits the searcher may see: the
// retrieval tables must have the chunk's generation live and allow the
// searcher, and so must the authority (when set). Any failure to check
// returns nothing.
func (e *Engine) candidates(ctx context.Context, req SearchRequest, idx *datasetIndex, qv *qvec, terms []queryTerm) ([]*candidate, map[string]DocRecord, error) {
	res := idx.search(qv, terms, req.Access, e.cfg.VectorCandidates, e.cfg.KeywordCandidates)
	byID := map[int64]*candidate{}
	ids := addCandidates(byID, res.vector, res.keyword)
	if len(ids) == 0 {
		return nil, nil, nil
	}

	// Read the candidates' text and their documents' current permissions
	// from the database; the in-memory index only pre-filters.
	texts, err := e.store.ChunkTexts(ctx, req.DatasetID, ids)
	if err != nil {
		return nil, nil, fmt.Errorf("read chunks: %w", err)
	}
	cands, docByID, err := e.permitted(ctx, req, byID, texts, e.authority)
	for _, c := range cands {
		full := docByID[c.DocID].Title + "\n" + c.Path + "\n" + c.Content
		c.keyword = bm25(full, terms, res.avgLen)
		c.coverage = coverage(full, terms)
	}
	return cands, docByID, err
}

// addCandidates adds the hits that are not in byID yet and returns their
// chunk ids.
func addCandidates(byID map[int64]*candidate, lists ...[]hit) []int64 {
	var ids []int64
	for _, hits := range lists {
		for _, h := range hits {
			if byID[h.id] == nil {
				byID[h.id] = &candidate{Result: Result{ChunkID: h.id, DocID: h.doc, Seq: h.seq, Cosine: h.cosine}, hit: h}
				ids = append(ids, h.id)
			}
		}
	}
	return ids
}

// permitted reads the documents of the texts and returns the candidates
// (byID, by chunk id) the searcher may see. authority is nil for the document
// search, which looks at nothing but documents that are published for the
// searcher.
func (e *Engine) permitted(ctx context.Context, req SearchRequest, byID map[int64]*candidate, texts []ChunkRecord, authority Authority) ([]*candidate, map[string]DocRecord, error) {
	docIDs := map[string]bool{}
	for _, t := range texts {
		docIDs[t.DocID] = true
	}
	if len(docIDs) == 0 {
		return nil, nil, nil
	}
	docs, err := e.store.GetDocs(ctx, req.DatasetID, keys(docIDs))
	if err != nil {
		return nil, nil, fmt.Errorf("read document permissions: %w", err)
	}
	var auth map[string]DocACL
	if authority != nil {
		auth, err = authority.DocACLs(ctx, req.DatasetID, keys(docIDs))
		if err != nil {
			return nil, nil, fmt.Errorf("check documents against the knowledge base: %w", err)
		}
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
		if authority != nil {
			a, live := auth[t.DocID]
			// the authority knows groups only; tags were checked above
			if !live || !a.answerableBy(req.Access) {
				continue
			}
		}
		c.Path, c.Content = t.Path, t.Content
		cands = append(cands, c)
	}
	return cands, docByID, nil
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

// without is err for the log, without the texts sent to a model service: some
// repeat them in their errors.
func without(err error, texts ...string) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	for _, t := range texts {
		if t != "" {
			msg = strings.ReplaceAll(msg, t, "***")
		}
	}
	return msg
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
		e.log.Warn("rerank failed, using fused order", "error", without(err, append(texts, query)...))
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
		e.log.Warn("embedding the query failed, keyword search only", "error", without(err, query))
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
	idx.replaceDoc(doc.ID, doc.Title, doc.ACL, toIndexed(records))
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
			idx, from, err := e.load(lctx, id)
			e.mu.Lock()
			delete(e.loads, id)
			if err == nil {
				e.indexes[id] = idx
				delete(e.failedAt, id)
			} else {
				e.failedAt[id] = time.Now()
			}
			e.mu.Unlock()
			if err == nil {
				// Changes committed between the end of loading and the
				// index becoming visible to the sync loop, including late
				// commits the sync loop saw while the index was invisible.
				if _, cerr := e.catchUp(lctx, id, idx, from); cerr != nil {
					e.log.Warn("catching up a loaded index failed, it is loaded again", "dataset_id", id, "error", cerr)
					e.dropIndex(id)
				}
			}
			call.idx, call.err = idx, err
			close(call.done)
		}()
	}
	e.mu.Unlock()
	select {
	case <-call.done:
		if call.err != nil {
			if errors.Is(call.err, ErrIndexFull) {
				return nil, ErrIndexFull
			}
			return nil, fmt.Errorf("load index: %w", call.err)
		}
		return call.idx, nil
	case <-ctx.Done():
		return nil, fmt.Errorf("知识库索引正在加载，请稍后再试: %w", ctx.Err())
	}
}

// load reads a dataset into memory and replays the changes made to it while
// it was being read. It returns the change log position it replayed from;
// the caller replays from there again once the index is visible to the
// sync loop (applying a change twice is harmless).
func (e *Engine) load(ctx context.Context, id string) (*datasetIndex, int64, error) {
	start := time.Now()
	if err := e.initTracker(ctx); err != nil {
		return nil, 0, err
	}
	from, err := e.loadFrom(ctx)
	if err != nil {
		return nil, 0, err
	}
	count, err := e.store.ChunkCount(ctx, id)
	if err != nil {
		return nil, 0, err
	}
	if held := e.totalChunks(); int64(held)+count > int64(e.cfg.MaxChunks) {
		e.log.Error("retrieval index limit reached, dataset not loaded: raise RAG_MAX_INDEX_CHUNKS together with the api memory limit",
			"dataset_id", id, "dataset_chunks", count, "chunks_in_memory", held, "max_chunks", e.cfg.MaxChunks)
		return nil, 0, ErrIndexFull
	}
	ds, err := e.store.GetDataset(ctx, id)
	if err != nil {
		return nil, 0, err
	}
	idx := newDatasetIndex(ds.Model, ds.Dim)
	docs := map[string]DocRecord{}
	for after := ""; ; {
		page, err := e.store.LoadDocs(ctx, id, after, e.cfg.LoadBatch)
		if err != nil {
			return nil, 0, err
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
			return nil, 0, err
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
		idx.replaceDoc(docID, docs[docID].Title, docs[docID].ACL, chunks)
		delete(perDoc, docID)
	}
	// A document re-published while it was read has documents and chunks
	// of different generations above; replay it from the change log.
	if _, err := e.catchUp(ctx, id, idx, from); err != nil {
		return nil, 0, err
	}
	s := idx.stats()
	e.log.Info("loaded retrieval index", "dataset_id", id, "docs", s.Docs, "chunks", s.Chunks,
		"bytes", s.Bytes, "took", time.Since(start).String())
	return idx, from, nil
}

// catchUp applies to idx the changes of its dataset after the change log
// position from, and returns the position reached.
func (e *Engine) catchUp(ctx context.Context, datasetID string, idx *datasetIndex, from int64) (int64, error) {
	for {
		changes, err := e.store.Changes(ctx, from, 500)
		if err != nil {
			return from, err
		}
		set := map[string]bool{}
		for _, c := range changes {
			if c.DatasetID != datasetID {
				continue
			}
			if c.DocID == "" {
				return from, errDatasetReset
			}
			set[c.DocID] = true
		}
		if len(set) > 0 {
			if err := e.applyTo(ctx, datasetID, idx, keys(set)); err != nil {
				return from, err
			}
		}
		if len(changes) == 0 {
			return from, nil
		}
		from = changes[len(changes)-1].ID
		if len(changes) < 500 {
			return from, nil
		}
	}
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
	from := max - startWindow
	recent, err := e.store.Changes(ctx, from, 2*startWindow)
	if err != nil {
		return fmt.Errorf("read change log: %w", err)
	}
	e.tracker.reset(max)
	e.tracker.waitFor(from, recent, time.Now())
	e.lastSyncOK()
	return nil
}

// loadFrom is the change log position a dataset load replays from: the
// current MAX(id), or just below the lowest id still awaited, because
// such an id commits after MAX(id) was read (and possibly after the load
// read the rows it changed).
func (e *Engine) loadFrom(ctx context.Context) (int64, error) {
	from, err := e.store.MaxChangeID(ctx)
	if err != nil {
		return 0, fmt.Errorf("read change log: %w", err)
	}
	e.syncMu.Lock()
	low := e.tracker.lowestGap()
	e.syncMu.Unlock()
	if low > 0 && low-1 < from {
		from = low - 1
	}
	return from, nil
}

func (e *Engine) lastSyncOK() { e.tracker.lastSync = time.Now() }

// Start does the background work of a searching process until ctx is done:
// every SyncInterval it applies the other process's writes to the loaded
// indexes (searches never wait for this) and checks the memory budget.
func (e *Engine) Start(ctx context.Context) {
	t := time.NewTicker(e.cfg.SyncInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if err := e.SyncNow(ctx); err != nil {
			e.log.Warn("sync retrieval index changes failed", "error", err)
		}
		e.checkCapacity()
	}
}

// SyncNow applies the change log to the loaded indexes once.
func (e *Engine) SyncNow(ctx context.Context) error {
	e.syncMu.Lock()
	defer e.syncMu.Unlock()
	if !e.tracker.inited {
		return nil
	}
	now := time.Now()
	if now.Sub(e.tracker.lastSync) > changeRetention/2 {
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
	// ids skipped earlier because their transaction had not committed yet
	if ids := e.tracker.gapIDs(); len(ids) > 0 {
		found, err := e.store.ChangesByIDs(ctx, ids)
		if err != nil {
			return err
		}
		fresh := e.tracker.filled(found)
		if err := e.apply(ctx, fresh); err != nil {
			e.tracker.retry(fresh, now)
			return err
		}
	}
	for page := 0; page < 20; page++ {
		before := e.tracker.cursor
		changes, err := e.store.Changes(ctx, before, 500)
		if err != nil {
			return err
		}
		fresh := e.tracker.observe(changes, now)
		if err := e.apply(ctx, fresh); err != nil {
			e.tracker.retry(fresh, now)
			return err
		}
		if len(changes) < 500 || e.tracker.cursor == before {
			break
		}
	}
	e.tracker.expire(now)
	if n := e.tracker.skipped; n > 0 {
		e.tracker.skipped = 0
		e.log.Warn("change log ids never appeared and were skipped (a transaction took longer than the gap timeout, or auto_increment_increment > 1)",
			"count", n, "gap_timeout", gapTimeout.String())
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
		if err := e.applyTo(ctx, dsID, idx, keys(set)); err != nil {
			return err
		}
	}
	return nil
}

// applyTo reloads the given documents of a dataset into idx from the store.
func (e *Engine) applyTo(ctx context.Context, dsID string, idx *datasetIndex, ids []string) error {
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
			e.dropIndex(dsID) // first vectors of the dataset: reload with its dimension
			return nil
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
			if grow := len(per[d.ID]) - idx.docChunks(d.ID); grow > 0 && e.totalChunks()+grow > e.cfg.MaxChunks {
				e.log.Error("retrieval index limit reached, document not updated in memory: raise RAG_MAX_INDEX_CHUNKS together with the api memory limit",
					"dataset_id", dsID, "doc_id", d.ID, "max_chunks", e.cfg.MaxChunks)
				continue
			}
			idx.replaceDoc(d.ID, d.Title, d.ACL, per[d.ID])
		}
		for _, id := range batch {
			if !present[id] {
				idx.removeDoc(id)
			}
		}
	}
	return nil
}

func (e *Engine) totalChunks() int {
	e.mu.Lock()
	list := make([]*datasetIndex, 0, len(e.indexes))
	for _, x := range e.indexes {
		list = append(list, x)
	}
	e.mu.Unlock()
	n := 0
	for _, x := range list {
		n += x.liveChunks()
	}
	return n
}

// checkCapacity warns (at most every 10 minutes) above 70% of MaxChunks.
func (e *Engine) checkCapacity() {
	n := e.totalChunks()
	if n*10 < e.cfg.MaxChunks*7 || time.Since(e.capWarned) < 10*time.Minute {
		return
	}
	e.capWarned = time.Now()
	e.log.Warn("retrieval index is above 70% of RAG_MAX_INDEX_CHUNKS; raise it together with the api memory limit",
		"chunks_in_memory", n, "max_chunks", e.cfg.MaxChunks)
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
	if err := e.store.PruneChanges(ctx, changeRetention); err != nil {
		e.log.Warn("prune change log failed", "error", err)
	}
}

// ReconcileStats counts what Reconcile corrected.
type ReconcileStats struct {
	Datasets, Checked, Deleted, ACLFixed int
}

// reconcileGrace: documents written this recently are left alone (an
// indexing attempt may still be finishing).
const reconcileGrace = 10 * time.Minute

// Reconcile compares the retrieval tables with the authority and repairs
// what lost messages or interrupted work left behind: documents that are no
// longer published are deleted and stale permissions are corrected (chunks
// of dead generations are PurgeStaleChunks' job). It reads and writes in
// small batches with pauses in between.
func (e *Engine) Reconcile(ctx context.Context) (ReconcileStats, error) {
	var st ReconcileStats
	if e.authority == nil {
		return st, nil
	}
	ids, err := e.store.ListDatasetIDs(ctx)
	if err != nil {
		return st, err
	}
	for _, ds := range ids {
		st.Datasets++
		if err := e.reconcileDataset(ctx, ds, &st); err != nil {
			return st, fmt.Errorf("reconcile dataset %s: %w", ds, err)
		}
	}
	return st, nil
}

// reconcileDataset checks one dataset's documents against the authority.
// A dataset no knowledge base uses has no published documents, so its
// documents go too, batch by batch; the dataset row itself is left (a
// knowledge base being created or switching models may not reference its
// new dataset yet).
func (e *Engine) reconcileDataset(ctx context.Context, ds string, st *ReconcileStats) error {
	for after := ""; ; {
		page, err := e.store.LoadDocs(ctx, ds, after, e.cfg.ReconcileBatch)
		if err != nil {
			return err
		}
		if len(page) == 0 {
			break
		}
		docIDs := make([]string, len(page))
		for i, d := range page {
			docIDs[i] = d.ID
		}
		auth, err := e.authority.DocACLs(ctx, ds, docIDs)
		if err != nil {
			return err
		}
		var gone []string
		for _, d := range page {
			st.Checked++
			a, live := auth[d.ID]
			if !live {
				if time.Since(d.UpdatedAt) > reconcileGrace {
					gone = append(gone, d.ID)
				}
				continue
			}
			if !sameVisibility(d.ACL, a) {
				// Compare-and-set against what was read: a permission
				// change written meanwhile (newer than a) is kept.
				acl := DocACL{Open: a.Open, Groups: a.Groups, Tags: d.ACL.Tags}
				ok, err := e.store.ReplaceDocACL(ctx, ds, d.ID, d.ACL, acl)
				if err != nil {
					return err
				}
				if ok {
					if idx := e.loaded(ds); idx != nil {
						idx.setACL(d.ID, acl)
					}
					st.ACLFixed++
				}
			}
		}
		if len(gone) > 0 {
			e.log.Info("deleting retrieval documents that are no longer published", "dataset_id", ds, "count", len(gone))
			if err := e.DeleteDocuments(ctx, ds, gone); err != nil {
				return err
			}
			st.Deleted += len(gone)
		}
		after = page[len(page)-1].ID
		if len(page) < e.cfg.ReconcileBatch {
			break
		}
		e.reconcilePause(ctx)
	}
	return nil
}

// staleChunkAge: chunks younger than this are never purged as stale (a
// publish may still be writing its new generation).
const staleChunkAge = time.Hour

// PurgeStaleChunks removes chunks no document references any more (a
// generation replaced while its delete failed, or a document deleted while
// its chunks were being written). It walks each dataset through the covering
// index idx_rag_chunks_dataset, 1000 rows a statement, with pauses. Meant for
// rare runs (consumer start, then daily): nothing goes wrong while stale
// chunks wait, they only take space.
func (e *Engine) PurgeStaleChunks(ctx context.Context) error {
	ids, err := e.store.ListDatasetIDs(ctx)
	if err != nil {
		return err
	}
	for _, ds := range ids {
		for after := int64(0); ; {
			next, err := e.store.PurgeStaleChunks(ctx, ds, after, 1000, staleChunkAge)
			if err != nil {
				return fmt.Errorf("purge stale chunks of dataset %s: %w", ds, err)
			}
			if next == 0 {
				break
			}
			after = next
			e.reconcilePause(ctx)
		}
	}
	return nil
}

func (e *Engine) reconcilePause(ctx context.Context) {
	select {
	case <-ctx.Done():
	case <-time.After(e.cfg.ReconcilePause):
	}
}

func sameVisibility(a, b DocACL) bool {
	if a.Open != b.Open {
		return false
	}
	if a.Open {
		return true
	}
	x := append([]int(nil), a.Groups...)
	y := append([]int(nil), b.Groups...)
	sort.Ints(x)
	sort.Ints(y)
	return slices.Equal(x, y)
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
