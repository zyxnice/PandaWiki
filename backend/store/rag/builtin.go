package rag

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/JohannesKaufmann/html-to-markdown/v2/converter"
	"github.com/cloudwego/eino/schema"
	"github.com/google/uuid"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/store/pg"
	"github.com/chaitin/panda-wiki/store/rag/builtin"
	"github.com/chaitin/panda-wiki/utils"
)

// ErrPermanent marks indexing errors that retrying cannot fix (no
// embedding model, a dataset built with another model). The caller should
// mark the document failed instead of redelivering it.
var ErrPermanent = errors.New("permanent indexing error")

// SyncIndexer is implemented by providers whose UpsertRecords returns only
// after the document is indexed (or failed). They send no status events;
// the caller reports RUNNING / SUCCEEDED / FAILED itself.
type SyncIndexer interface {
	IndexesSynchronously() bool
}

// Warmer is implemented by providers that keep a search index in memory;
// the api process warms it up at start.
type Warmer interface {
	Warmup(ctx context.Context) error
}

// Maintainer is implemented by providers with background housekeeping;
// the consumer process runs it at start.
type Maintainer interface {
	Maintain(ctx context.Context) error
}

// BackgroundRunner is implemented by providers with periodic work; the api
// process runs RunSearcher (keeps its in-memory index in sync) and the
// consumer runs RunMaintainer (checks the index against the knowledge
// bases), each until ctx ends.
type BackgroundRunner interface {
	RunSearcher(ctx context.Context)
	RunMaintainer(ctx context.Context)
}

// BuiltinRAG is RAG_PROVIDER=builtin: PandaWiki's own retrieval engine,
// storing chunks and vectors in the MySQL business database.
type BuiltinRAG struct {
	engine         *builtin.Engine
	store          *builtin.MySQLStore
	reconcileEvery time.Duration
	models         builtin.Models
	logger         *log.Logger
	mdConv         *converter.Converter
}

func NewBuiltinRAG(cfg *config.Config, logger *log.Logger, db *pg.DB) (*BuiltinRAG, error) {
	if db == nil || !db.IsMySQL() {
		return nil, errors.New("RAG_PROVIDER=builtin requires DB_DRIVER=mysql")
	}
	l := logger.WithModule("store.rag.builtin")
	// the rag_* tables must match migrations 000100+ (the business schema
	// check at start-up does not cover them)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := db.VerifyMySQLRetrievalSchema(ctx); err != nil {
		return nil, fmt.Errorf("RAG_PROVIDER=builtin: %w", err)
	}
	bc := cfg.RAG.Builtin
	store := builtin.NewMySQLStore(db.DB, l.Logger)
	store.SetWriteLimit(bc.WriteRowsPerSec, bc.WriteBytesPerSec)
	models := builtin.NewStoreModels(store, l.Logger)
	engine := builtin.NewEngine(store, models, l.Logger, builtin.Config{
		SearchConcurrency: bc.SearchConcurrency,
		MaxChunks:         bc.MaxIndexChunks,
	})
	engine.SetAuthority(&releaseAuthority{db: db.DB})
	reconcile := time.Duration(bc.ReconcileIntervalMinutes) * time.Minute
	if reconcile <= 0 {
		reconcile = 30 * time.Minute
	}
	return &BuiltinRAG{
		engine:         engine,
		store:          store,
		reconcileEvery: reconcile,
		models:         models,
		logger:         l,
		mdConv:         NewHTML2MDConverter(),
	}, nil
}

func (s *BuiltinRAG) IndexesSynchronously() bool { return true }

func (s *BuiltinRAG) Warmup(ctx context.Context) error { return s.engine.Warmup(ctx) }

// Maintain is the consumer's start-up housekeeping: data of deleted
// datasets, a full reconcile, and one stale-chunk sweep.
func (s *BuiltinRAG) Maintain(ctx context.Context) error {
	if err := s.store.PurgeOrphans(ctx); err != nil {
		return err
	}
	if err := s.reconcile(ctx); err != nil {
		return err
	}
	return s.purgeStaleChunks(ctx)
}

func (s *BuiltinRAG) reconcile(ctx context.Context) error {
	st, err := s.engine.Reconcile(ctx)
	if err != nil {
		return fmt.Errorf("reconcile retrieval documents: %w", err)
	}
	s.logger.Info("reconciled retrieval documents with knowledge bases",
		log.Int("datasets", st.Datasets), log.Int("checked", st.Checked),
		log.Int("deleted", st.Deleted), log.Int("acl_fixed", st.ACLFixed))
	return nil
}

func (s *BuiltinRAG) purgeStaleChunks(ctx context.Context) error {
	start := time.Now()
	if err := s.engine.PurgeStaleChunks(ctx); err != nil {
		return err
	}
	s.logger.Info("purged stale retrieval chunks", log.String("took", time.Since(start).String()))
	return nil
}

// RunSearcher keeps the api's in-memory index in sync with writes made by
// the consumer, off the search path.
func (s *BuiltinRAG) RunSearcher(ctx context.Context) { s.engine.Start(ctx) }

// staleChunkSweepInterval: the stale-chunk sweep reads every chunk key, so
// it runs once a day (and at consumer start, in Maintain).
const staleChunkSweepInterval = 24 * time.Hour

// RunMaintainer reconciles the retrieval tables with the knowledge bases
// every reconcile interval and sweeps stale chunks daily (rate limited like
// all retrieval writes).
func (s *BuiltinRAG) RunMaintainer(ctx context.Context) {
	t := time.NewTicker(s.reconcileEvery)
	defer t.Stop()
	sweep := time.NewTicker(staleChunkSweepInterval)
	defer sweep.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := s.reconcile(ctx); err != nil && ctx.Err() == nil {
				s.logger.Warn("retrieval reconcile failed; retried next interval", log.Error(err))
			}
		case <-sweep.C:
			if err := s.purgeStaleChunks(ctx); err != nil && ctx.Err() == nil {
				s.logger.Warn("stale chunk sweep failed; retried tomorrow", log.Error(err))
			}
		}
	}
}

func (s *BuiltinRAG) CreateKnowledgeBase(ctx context.Context) (string, error) {
	return s.engine.CreateDataset(ctx)
}

func (s *BuiltinRAG) DeleteKnowledgeBase(ctx context.Context, datasetID string) error {
	return s.engine.DeleteDataset(ctx, datasetID)
}

// aclFor maps PandaWiki's answerable group ids: nil means open to everyone,
// an empty list means nobody, otherwise those groups.
func aclFor(groupIDs []int, tags []string) builtin.DocACL {
	return builtin.DocACL{Open: groupIDs == nil, Groups: groupIDs, Tags: tags}
}

// docIDFor keeps a document's existing id and otherwise uses the node
// release id, so a retried or concurrently redelivered indexing of the same
// release overwrites one document instead of leaving random-id orphans.
func docIDFor(req *UpsertRecordsRequest) string {
	if req.DocID != "" {
		return req.DocID
	}
	return req.ID
}

func (s *BuiltinRAG) UpsertRecords(ctx context.Context, req *UpsertRecordsRequest) (string, error) {
	markdown := req.Content
	if utils.IsLikelyHTML(req.Content) {
		var err error
		markdown, err = indexMarkdown(ctx, s.mdConv, req.Content)
		if err != nil {
			return "", fmt.Errorf("convert html to markdown failed: %w", err)
		}
	}
	docID, err := s.engine.IndexDocument(ctx, builtin.IndexRequest{
		DatasetID: req.DatasetID,
		DocID:     docIDFor(req),
		Title:     req.Title,
		Markdown:  markdown,
		ACL:       aclFor(req.GroupIDs, req.Tags),
	})
	if err != nil {
		if errors.Is(err, builtin.ErrNoEmbeddingModel) || errors.Is(err, builtin.ErrModelMismatch) {
			return docID, fmt.Errorf("%w: %w", ErrPermanent, err)
		}
		return docID, err
	}
	return docID, nil
}

func (s *BuiltinRAG) QueryRecords(ctx context.Context, req *QueryRecordsRequest) (string, []*domain.NodeContentChunk, error) {
	var history []builtin.Turn
	for _, msg := range req.HistoryMsgs {
		switch msg.Role {
		case schema.User, schema.Assistant:
			history = append(history, builtin.Turn{Role: string(msg.Role), Content: msg.Content})
		}
	}
	query, results, err := s.engine.Search(ctx, builtin.SearchRequest{
		DatasetID: req.DatasetID,
		Query:     req.Query,
		History:   history,
		Access:    builtin.Access{Groups: req.GroupIDs, Tags: req.Tags},
		Threshold: req.SimilarityThreshold,
		MaxPerDoc: req.MaxChunksPerDoc,

		ListableDocs: req.ListableDocs,
	})
	if err != nil {
		return "", nil, err
	}
	chunks := make([]*domain.NodeContentChunk, len(results))
	for i, r := range results {
		content := r.Content
		if r.Path != "" {
			content = r.Path + "\n\n" + r.Content
		}
		chunks[i] = &domain.NodeContentChunk{ID: strconv.FormatInt(r.ChunkID, 10), DocID: r.DocID, Seq: uint(r.Seq), Content: content}
		if req.ListableDocs != nil {
			chunks[i].Match = domain.SearchMatchRelated
			if r.Direct {
				chunks[i].Match = domain.SearchMatchDirect
			}
		}
	}
	s.logger.Debug("retrieve chunks result", log.Int("chunks count", len(chunks)), log.String("query", query))
	return query, chunks, nil
}

func (s *BuiltinRAG) DeleteRecords(ctx context.Context, datasetID string, docIDs []string) error {
	return s.engine.DeleteDocuments(ctx, datasetID, docIDs)
}

func (s *BuiltinRAG) UpdateDocumentGroupIDs(ctx context.Context, datasetID string, docID string, groupIds []int) error {
	docs, err := s.engine.GetDocuments(ctx, datasetID, []string{docID})
	if err != nil {
		return fmt.Errorf("update document group IDs failed: %w", err)
	}
	var tags []string
	if len(docs) == 1 {
		tags = docs[0].ACL.Tags
	}
	if err := s.engine.SetDocumentACL(ctx, datasetID, docID, aclFor(groupIds, tags)); err != nil {
		return fmt.Errorf("update document group IDs failed: %w", err)
	}
	return nil
}

func (s *BuiltinRAG) ListDocuments(ctx context.Context, datasetID string, documentIDs []string) ([]Document, error) {
	docs, err := s.engine.GetDocuments(ctx, datasetID, documentIDs)
	if err != nil {
		return nil, err
	}
	out := make([]Document, len(docs))
	for i, d := range docs {
		meta := DocumentMetadata{}
		if !d.ACL.Open {
			meta.GroupIDs = d.ACL.Groups
			if meta.GroupIDs == nil {
				meta.GroupIDs = []int{}
			}
		}
		out[i] = Document{
			ID:          d.ID,
			Name:        d.Title,
			DatasetID:   d.DatasetID,
			Status:      d.Status,
			ProgressMsg: d.Message,
			MetaData:    meta,
			Tags:        d.ACL.Tags,
		}
	}
	return out, nil
}

// ---- models ----

func modelRecord(id string, m *domain.Model) *builtin.ModelRecord {
	params := m.Parameters.Map()
	raw, _ := json.Marshal(params)
	return &builtin.ModelRecord{
		ID:         id,
		Type:       string(m.Type),
		Provider:   string(m.Provider),
		Model:      m.Model,
		BaseURL:    m.BaseURL,
		APIKey:     m.APIKey,
		APIHeader:  m.APIHeader,
		APIVersion: m.APIVersion,
		Parameters: string(raw),
		IsActive:   m.IsActive,
		IsDefault:  true,
	}
}

func domainModel(r builtin.ModelRecord) *domain.Model {
	return &domain.Model{
		ID:         r.ID,
		Model:      r.Model,
		Provider:   domain.ModelProvider(r.Provider),
		BaseURL:    r.BaseURL,
		APIKey:     r.APIKey,
		APIHeader:  r.APIHeader,
		APIVersion: r.APIVersion,
		Type:       domain.ModelType(r.Type),
		IsActive:   r.IsActive,
	}
}

func (s *BuiltinRAG) saveModel(ctx context.Context, rec *builtin.ModelRecord) error {
	defer s.models.Invalidate()
	return s.store.SaveModel(ctx, rec)
}

func (s *BuiltinRAG) AddModel(ctx context.Context, model *domain.Model) (string, error) {
	id := uuid.NewString()
	if err := s.saveModel(ctx, modelRecord(id, model)); err != nil {
		return "", err
	}
	return id, nil
}

func (s *BuiltinRAG) UpdateModel(ctx context.Context, model *domain.Model) error {
	if model.ID == "" {
		return errors.New("model id is required")
	}
	return s.saveModel(ctx, modelRecord(model.ID, model))
}

// UpsertModel replaces the default model of the model's type.
func (s *BuiltinRAG) UpsertModel(ctx context.Context, model *domain.Model) error {
	list, err := s.store.ListModels(ctx)
	if err != nil {
		return err
	}
	id := ""
	for _, r := range list {
		if r.Type == string(model.Type) && r.IsDefault {
			id = r.ID
			break
		}
	}
	if id == "" {
		id = uuid.NewString()
	}
	return s.saveModel(ctx, modelRecord(id, model))
}

func (s *BuiltinRAG) DeleteModel(ctx context.Context, model *domain.Model) error {
	defer s.models.Invalidate()
	return s.store.DeleteModel(ctx, model.ID)
}

func (s *BuiltinRAG) GetDefaultEmbeddingModel(ctx context.Context) (*domain.Model, error) {
	list, err := s.store.ListModels(ctx)
	if err != nil {
		return nil, err
	}
	for _, r := range list {
		if r.Type == string(domain.ModelTypeEmbedding) && r.IsDefault {
			m := domainModel(r)
			m.ID, m.APIKey = "", ""
			return m, nil
		}
	}
	return nil, nil
}

func (s *BuiltinRAG) GetModelList(ctx context.Context) ([]*domain.Model, error) {
	list, err := s.store.ListModels(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*domain.Model, len(list))
	for i, r := range list {
		out[i] = domainModel(r)
	}
	return out, nil
}

var (
	_ RAGService  = (*BuiltinRAG)(nil)
	_ SyncIndexer = (*BuiltinRAG)(nil)
	_ Warmer      = (*BuiltinRAG)(nil)
	_ Maintainer  = (*BuiltinRAG)(nil)
)
