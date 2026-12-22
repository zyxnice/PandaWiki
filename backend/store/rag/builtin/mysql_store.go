package builtin

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"gorm.io/gorm"
)

// MySQLStore keeps the engine's data in MySQL (tables from migration
// 000100). Every statement is bounded: reads page with LIMIT, writes touch
// at most a few hundred rows, and each statement has its own timeout.
type MySQLStore struct {
	db  *gorm.DB
	log *slog.Logger
	// StatementTimeout bounds each statement (default 5s).
	StatementTimeout time.Duration
	// InsertBatch rows per INSERT (default 50), DeleteBatch rows per DELETE
	// (default 200), with DeletePause between batches.
	InsertBatch int
	DeleteBatch int
	DeletePause time.Duration
}

func NewMySQLStore(db *gorm.DB, logger *slog.Logger) *MySQLStore {
	return &MySQLStore{db: db, log: logger, StatementTimeout: 5 * time.Second, InsertBatch: 50, DeleteBatch: 200, DeletePause: 20 * time.Millisecond}
}

func (s *MySQLStore) tx(ctx context.Context) (*gorm.DB, context.CancelFunc) {
	c, cancel := context.WithTimeout(ctx, s.StatementTimeout)
	return s.db.WithContext(c), cancel
}

func (s *MySQLStore) exec(ctx context.Context, q string, args ...any) (int64, error) {
	db, cancel := s.tx(ctx)
	defer cancel()
	res := db.Exec(q, args...)
	return res.RowsAffected, res.Error
}

func (s *MySQLStore) scan(ctx context.Context, dst any, q string, args ...any) error {
	db, cancel := s.tx(ctx)
	defer cancel()
	return db.Raw(q, args...).Scan(dst).Error
}

// ---- datasets ----

func (s *MySQLStore) CreateDataset(ctx context.Context, id string) error {
	_, err := s.exec(ctx, "INSERT IGNORE INTO rag_datasets (id, embed_model, embed_dim) VALUES (?, '', 0)", id)
	return err
}

type datasetRow struct {
	ID         string `gorm:"column:id"`
	EmbedModel string `gorm:"column:embed_model"`
	EmbedDim   int    `gorm:"column:embed_dim"`
}

// GetDataset returns an empty dataset for an id that has no row yet (a
// knowledge base created before switching to the built-in engine).
func (s *MySQLStore) GetDataset(ctx context.Context, id string) (*DatasetRecord, error) {
	var rows []datasetRow
	if err := s.scan(ctx, &rows, "SELECT id, COALESCE(embed_model, '') AS embed_model, embed_dim FROM rag_datasets WHERE id = ?", id); err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return &DatasetRecord{ID: id}, nil
	}
	return &DatasetRecord{ID: rows[0].ID, Model: rows[0].EmbedModel, Dim: rows[0].EmbedDim}, nil
}

func (s *MySQLStore) ListDatasetIDs(ctx context.Context) ([]string, error) {
	var ids []string
	err := s.scan(ctx, &ids, "SELECT id FROM rag_datasets ORDER BY id LIMIT 10000")
	return ids, err
}

func (s *MySQLStore) ClaimDatasetModel(ctx context.Context, id, model string, dim int) (*DatasetRecord, error) {
	if err := s.CreateDataset(ctx, id); err != nil {
		return nil, err
	}
	if _, err := s.exec(ctx, "UPDATE rag_datasets SET embed_model = ?, embed_dim = ?, updated_at = CURRENT_TIMESTAMP(6) WHERE id = ? AND (embed_model IS NULL OR embed_model = '')", model, dim, id); err != nil {
		return nil, err
	}
	return s.GetDataset(ctx, id)
}

// DeleteDataset removes the dataset row and records the change at once;
// its documents and chunks are purged afterwards in small batches.
func (s *MySQLStore) DeleteDataset(ctx context.Context, id string) error {
	db, cancel := s.tx(ctx)
	defer cancel()
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("DELETE FROM rag_datasets WHERE id = ?", id).Error; err != nil {
			return err
		}
		return tx.Exec("INSERT INTO rag_changes (dataset_id, doc_id) VALUES (?, '')", id).Error
	})
	if err != nil {
		return err
	}
	go func() {
		pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Hour)
		defer cancel()
		if err := s.purgeDataset(pctx, id); err != nil {
			s.log.Warn("purge deleted dataset failed; it is retried at the next start", "dataset_id", id, "error", err)
		}
	}()
	return nil
}

func (s *MySQLStore) purgeDataset(ctx context.Context, id string) error {
	if err := s.deleteLoop(ctx, "DELETE FROM rag_chunks WHERE dataset_id = ? LIMIT ?", id); err != nil {
		return err
	}
	return s.deleteLoop(ctx, "DELETE FROM rag_documents WHERE dataset_id = ? LIMIT ?", id)
}

// PurgeOrphans removes chunks and documents of datasets that no longer
// exist, e.g. when a purge was interrupted by a restart.
func (s *MySQLStore) PurgeOrphans(ctx context.Context) error {
	var ids []string
	if err := s.scan(ctx, &ids, `SELECT DISTINCT d.dataset_id FROM rag_documents d
		LEFT JOIN rag_datasets s ON s.id = d.dataset_id WHERE s.id IS NULL LIMIT 100`); err != nil {
		return err
	}
	for _, id := range ids {
		if err := s.purgeDataset(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

func (s *MySQLStore) deleteLoop(ctx context.Context, q string, args ...any) error {
	for {
		n, err := s.exec(ctx, q, append(args, s.DeleteBatch)...)
		if err != nil {
			return err
		}
		if n < int64(s.DeleteBatch) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(s.DeletePause):
		}
	}
}

// ---- documents ----

type docRow struct {
	ID         string    `gorm:"column:id"`
	DatasetID  string    `gorm:"column:dataset_id"`
	Title      string    `gorm:"column:title"`
	ACLOpen    bool      `gorm:"column:acl_open"`
	GroupIDs   string    `gorm:"column:group_ids"`
	Tags       string    `gorm:"column:tags"`
	Status     string    `gorm:"column:status"`
	Message    string    `gorm:"column:message"`
	Gen        int64     `gorm:"column:gen"`
	ChunkCount int       `gorm:"column:chunk_count"`
	UpdatedAt  time.Time `gorm:"column:updated_at"`
}

const docColumns = "id, dataset_id, COALESCE(title, '') AS title, acl_open, COALESCE(group_ids, '') AS group_ids, COALESCE(tags, '') AS tags, status, COALESCE(message, '') AS message, gen, chunk_count, updated_at"

func (r docRow) record() DocRecord {
	d := DocRecord{ID: r.ID, DatasetID: r.DatasetID, Title: r.Title, Status: r.Status, Message: r.Message,
		Gen: r.Gen, Chunks: r.ChunkCount, UpdatedAt: r.UpdatedAt}
	d.ACL.Open = r.ACLOpen
	if r.GroupIDs != "" {
		_ = json.Unmarshal([]byte(r.GroupIDs), &d.ACL.Groups)
	}
	if r.Tags != "" {
		_ = json.Unmarshal([]byte(r.Tags), &d.ACL.Tags)
	}
	return d
}

func aclColumns(acl DocACL) (bool, string, string) {
	groups, _ := json.Marshal(nonNilInts(acl.Groups))
	tags, _ := json.Marshal(nonNilStrings(acl.Tags))
	return acl.Open, string(groups), string(tags)
}

func nonNilInts(v []int) []int {
	if v == nil {
		return []int{}
	}
	return v
}

func nonNilStrings(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}

func (s *MySQLStore) SaveDocStatus(ctx context.Context, doc *DocRecord) error {
	open, groups, tags := aclColumns(doc.ACL)
	_, err := s.exec(ctx, `INSERT INTO rag_documents (id, dataset_id, title, acl_open, group_ids, tags, status, message)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON DUPLICATE KEY UPDATE title = VALUES(title), acl_open = VALUES(acl_open), group_ids = VALUES(group_ids),
		tags = VALUES(tags), status = VALUES(status), message = VALUES(message), updated_at = CURRENT_TIMESTAMP(6)`,
		doc.ID, doc.DatasetID, doc.Title, open, groups, tags, doc.Status, doc.Message)
	return err
}

func (s *MySQLStore) PublishDoc(ctx context.Context, doc *DocRecord, chunks []ChunkRecord) error {
	var cur []int64
	if err := s.scan(ctx, &cur, "SELECT gen FROM rag_documents WHERE id = ?", doc.ID); err != nil {
		return err
	}
	var oldGen int64
	if len(cur) > 0 {
		oldGen = cur[0]
	}
	// Leftovers of an earlier attempt that never went live.
	if err := s.deleteLoop(ctx, "DELETE FROM rag_chunks WHERE doc_id = ? AND gen <> ? LIMIT ?", doc.ID, oldGen); err != nil {
		return err
	}
	gen := time.Now().UnixNano()
	if gen <= oldGen {
		gen = oldGen + 1
	}
	for start := 0; start < len(chunks); start += s.InsertBatch {
		batch := chunks[start:min(start+s.InsertBatch, len(chunks))]
		var sb strings.Builder
		sb.WriteString("INSERT INTO rag_chunks (dataset_id, doc_id, gen, seq, path, content, embedding, embedding_q, q_scale, terms, term_count, term_format) VALUES ")
		args := make([]any, 0, len(batch)*12)
		for i, c := range batch {
			if i > 0 {
				sb.WriteString(",")
			}
			sb.WriteString("(?,?,?,?,?,?,?,?,?,?,?,?)")
			args = append(args, doc.DatasetID, doc.ID, gen, c.Seq, truncate(c.Path, 1000), c.Content,
				EncodeVector(c.Embedding), int8Bytes(c.Q), c.QScale, encodeBits(c.Terms), c.TermCount, c.TermFormat)
		}
		if _, err := s.exec(ctx, sb.String(), args...); err != nil {
			return err
		}
	}
	open, groups, tags := aclColumns(doc.ACL)
	db, cancel := s.tx(ctx)
	err := db.Transaction(func(tx *gorm.DB) error {
		res := tx.Exec(`UPDATE rag_documents SET gen = ?, status = ?, message = ?, chunk_count = ?, title = ?,
			acl_open = ?, group_ids = ?, tags = ?, updated_at = CURRENT_TIMESTAMP(6) WHERE id = ?`,
			gen, doc.Status, doc.Message, len(chunks), doc.Title, open, groups, tags, doc.ID)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return fmt.Errorf("document %s disappeared while indexing", doc.ID)
		}
		return tx.Exec("INSERT INTO rag_changes (dataset_id, doc_id) VALUES (?, ?)", doc.DatasetID, doc.ID).Error
	})
	cancel()
	if err != nil {
		return err
	}
	doc.Gen = gen
	if oldGen != 0 {
		if err := s.deleteLoop(ctx, "DELETE FROM rag_chunks WHERE doc_id = ? AND gen = ? LIMIT ?", doc.ID, oldGen); err != nil {
			// harmless: the next publish of this document removes them
			s.log.Warn("delete old chunk generation failed", "doc_id", doc.ID, "error", err)
		}
	}
	return nil
}

func (s *MySQLStore) SetDocACL(ctx context.Context, datasetID, docID string, acl DocACL) error {
	open, groups, tags := aclColumns(acl)
	db, cancel := s.tx(ctx)
	defer cancel()
	return db.Transaction(func(tx *gorm.DB) error {
		res := tx.Exec("UPDATE rag_documents SET acl_open = ?, group_ids = ?, tags = ?, updated_at = CURRENT_TIMESTAMP(6) WHERE id = ? AND dataset_id = ?",
			open, groups, tags, docID, datasetID)
		if res.Error != nil {
			return res.Error
		}
		return tx.Exec("INSERT INTO rag_changes (dataset_id, doc_id) VALUES (?, ?)", datasetID, docID).Error
	})
}

func (s *MySQLStore) DeleteDocs(ctx context.Context, datasetID string, docIDs []string) error {
	for start := 0; start < len(docIDs); start += 100 {
		batch := docIDs[start:min(start+100, len(docIDs))]
		db, cancel := s.tx(ctx)
		err := db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Exec("DELETE FROM rag_documents WHERE dataset_id = ? AND id IN ?", datasetID, batch).Error; err != nil {
				return err
			}
			var sb strings.Builder
			args := make([]any, 0, 2*len(batch))
			sb.WriteString("INSERT INTO rag_changes (dataset_id, doc_id) VALUES ")
			for i, id := range batch {
				if i > 0 {
					sb.WriteString(",")
				}
				sb.WriteString("(?,?)")
				args = append(args, datasetID, id)
			}
			return tx.Exec(sb.String(), args...).Error
		})
		cancel()
		if err != nil {
			return err
		}
		if err := s.deleteLoop(ctx, "DELETE FROM rag_chunks WHERE doc_id IN ? LIMIT ?", batch); err != nil {
			return err
		}
	}
	return nil
}

func (s *MySQLStore) GetDocs(ctx context.Context, datasetID string, docIDs []string) ([]DocRecord, error) {
	var out []DocRecord
	for start := 0; start < len(docIDs); start += 200 {
		batch := docIDs[start:min(start+200, len(docIDs))]
		var rows []docRow
		if err := s.scan(ctx, &rows, "SELECT "+docColumns+" FROM rag_documents WHERE dataset_id = ? AND id IN ?", datasetID, batch); err != nil {
			return nil, err
		}
		for _, r := range rows {
			out = append(out, r.record())
		}
	}
	return out, nil
}

func (s *MySQLStore) LoadDocs(ctx context.Context, datasetID, afterID string, limit int) ([]DocRecord, error) {
	var rows []docRow
	if err := s.scan(ctx, &rows, "SELECT "+docColumns+" FROM rag_documents WHERE dataset_id = ? AND id > ? ORDER BY id LIMIT ?", datasetID, afterID, limit); err != nil {
		return nil, err
	}
	out := make([]DocRecord, len(rows))
	for i, r := range rows {
		out[i] = r.record()
	}
	return out, nil
}

type chunkIndexRow struct {
	ID         int64   `gorm:"column:id"`
	DocID      string  `gorm:"column:doc_id"`
	Gen        int64   `gorm:"column:gen"`
	Seq        int     `gorm:"column:seq"`
	Q          []byte  `gorm:"column:embedding_q"`
	QScale     float32 `gorm:"column:q_scale"`
	Terms      []byte  `gorm:"column:terms"`
	TermCount  int     `gorm:"column:term_count"`
	TermFormat int     `gorm:"column:term_format"`
}

const chunkIndexColumns = "id, doc_id, gen, seq, embedding_q, q_scale, terms, term_count, term_format"

func (r chunkIndexRow) record(datasetID string) ChunkRecord {
	return ChunkRecord{ID: r.ID, DatasetID: datasetID, DocID: r.DocID, Gen: r.Gen, Seq: r.Seq,
		Q: bytesInt8(r.Q), QScale: r.QScale, Terms: decodeBits(r.Terms), TermCount: r.TermCount, TermFormat: r.TermFormat}
}

func (s *MySQLStore) LoadChunks(ctx context.Context, datasetID string, afterID int64, limit int) ([]ChunkRecord, error) {
	var rows []chunkIndexRow
	if err := s.scan(ctx, &rows, "SELECT "+chunkIndexColumns+" FROM rag_chunks WHERE dataset_id = ? AND id > ? ORDER BY id LIMIT ?", datasetID, afterID, limit); err != nil {
		return nil, err
	}
	out := make([]ChunkRecord, len(rows))
	for i, r := range rows {
		out[i] = r.record(datasetID)
	}
	return out, nil
}

func (s *MySQLStore) DocChunks(ctx context.Context, docs []DocRecord) ([]ChunkRecord, error) {
	var out []ChunkRecord
	for _, d := range docs {
		if d.Gen == 0 {
			continue
		}
		for after := int64(0); ; {
			var rows []chunkIndexRow
			if err := s.scan(ctx, &rows, "SELECT "+chunkIndexColumns+" FROM rag_chunks WHERE doc_id = ? AND gen = ? AND id > ? ORDER BY id LIMIT 500", d.ID, d.Gen, after); err != nil {
				return nil, err
			}
			for _, r := range rows {
				out = append(out, r.record(d.DatasetID))
			}
			if len(rows) < 500 {
				break
			}
			after = rows[len(rows)-1].ID
		}
	}
	return out, nil
}

type chunkTextRow struct {
	ID      int64  `gorm:"column:id"`
	DocID   string `gorm:"column:doc_id"`
	Gen     int64  `gorm:"column:gen"`
	Seq     int    `gorm:"column:seq"`
	Path    string `gorm:"column:path"`
	Content string `gorm:"column:content"`
}

func (s *MySQLStore) ChunkTexts(ctx context.Context, ids []int64) ([]ChunkRecord, error) {
	var out []ChunkRecord
	for start := 0; start < len(ids); start += 200 {
		batch := ids[start:min(start+200, len(ids))]
		var rows []chunkTextRow
		if err := s.scan(ctx, &rows, "SELECT id, doc_id, gen, seq, COALESCE(path, '') AS path, content FROM rag_chunks WHERE id IN ?", batch); err != nil {
			return nil, err
		}
		for _, r := range rows {
			out = append(out, ChunkRecord{ID: r.ID, DocID: r.DocID, Gen: r.Gen, Seq: r.Seq, Path: r.Path, Content: r.Content})
		}
	}
	return out, nil
}

// ---- change log ----

func (s *MySQLStore) MaxChangeID(ctx context.Context) (int64, error) {
	var v []int64
	if err := s.scan(ctx, &v, "SELECT COALESCE(MAX(id), 0) FROM rag_changes"); err != nil {
		return 0, err
	}
	if len(v) == 0 {
		return 0, nil
	}
	return v[0], nil
}

type changeRow struct {
	ID        int64     `gorm:"column:id"`
	DatasetID string    `gorm:"column:dataset_id"`
	DocID     string    `gorm:"column:doc_id"`
	CreatedAt time.Time `gorm:"column:created_at"`
}

func (s *MySQLStore) Changes(ctx context.Context, afterID int64, limit int) ([]Change, error) {
	var rows []changeRow
	if err := s.scan(ctx, &rows, "SELECT id, dataset_id, doc_id, created_at FROM rag_changes WHERE id > ? ORDER BY id LIMIT ?", afterID, limit); err != nil {
		return nil, err
	}
	out := make([]Change, len(rows))
	for i, r := range rows {
		out[i] = Change(r)
	}
	return out, nil
}

func (s *MySQLStore) PruneChanges(ctx context.Context, before time.Time) error {
	for i := 0; i < 10; i++ {
		n, err := s.exec(ctx, "DELETE FROM rag_changes WHERE created_at < ? LIMIT 1000", before.UTC())
		if err != nil || n < 1000 {
			return err
		}
	}
	return nil
}

// ---- models ----

type modelRow struct {
	ID         string `gorm:"column:id"`
	Type       string `gorm:"column:type"`
	Provider   string `gorm:"column:provider"`
	Model      string `gorm:"column:model"`
	BaseURL    string `gorm:"column:base_url"`
	APIKey     string `gorm:"column:api_key"`
	APIHeader  string `gorm:"column:api_header"`
	APIVersion string `gorm:"column:api_version"`
	Parameters string `gorm:"column:parameters"`
	IsActive   bool   `gorm:"column:is_active"`
	IsDefault  bool   `gorm:"column:is_default"`
}

func (s *MySQLStore) ListModels(ctx context.Context) ([]ModelRecord, error) {
	var rows []modelRow
	if err := s.scan(ctx, &rows, `SELECT id, type, provider, model, COALESCE(base_url, '') AS base_url, COALESCE(api_key, '') AS api_key,
		COALESCE(api_header, '') AS api_header, api_version, COALESCE(parameters, '') AS parameters, is_active, is_default
		FROM rag_models ORDER BY updated_at DESC LIMIT 100`); err != nil {
		return nil, err
	}
	out := make([]ModelRecord, len(rows))
	for i, r := range rows {
		out[i] = ModelRecord(r)
	}
	return out, nil
}

// SaveModel upserts by id; a default model replaces the previous default of
// its type.
func (s *MySQLStore) SaveModel(ctx context.Context, m *ModelRecord) error {
	if m.ID == "" {
		return errors.New("model id is required")
	}
	db, cancel := s.tx(ctx)
	defer cancel()
	return db.Transaction(func(tx *gorm.DB) error {
		if m.IsDefault {
			if err := tx.Exec("UPDATE rag_models SET is_default = 0 WHERE type = ? AND id <> ?", m.Type, m.ID).Error; err != nil {
				return err
			}
		}
		return tx.Exec(`INSERT INTO rag_models (id, type, provider, model, base_url, api_key, api_header, api_version, parameters, is_active, is_default)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON DUPLICATE KEY UPDATE type = VALUES(type), provider = VALUES(provider), model = VALUES(model), base_url = VALUES(base_url),
			api_key = VALUES(api_key), api_header = VALUES(api_header), api_version = VALUES(api_version), parameters = VALUES(parameters),
			is_active = VALUES(is_active), is_default = VALUES(is_default), updated_at = CURRENT_TIMESTAMP(6)`,
			m.ID, m.Type, m.Provider, m.Model, m.BaseURL, m.APIKey, m.APIHeader, m.APIVersion, m.Parameters, m.IsActive, m.IsDefault).Error
	})
}

func (s *MySQLStore) DeleteModel(ctx context.Context, id string) error {
	_, err := s.exec(ctx, "DELETE FROM rag_models WHERE id = ?", id)
	return err
}

// ---- encoding helpers ----

func int8Bytes(v []int8) []byte {
	b := make([]byte, len(v))
	for i, x := range v {
		b[i] = byte(x)
	}
	return b
}

func bytesInt8(b []byte) []int8 {
	v := make([]int8, len(b))
	for i, x := range b {
		v[i] = int8(x)
	}
	return v
}

func encodeBits(v []uint64) []byte {
	b := make([]byte, 8*len(v))
	for i, x := range v {
		binary.LittleEndian.PutUint64(b[8*i:], x)
	}
	return b
}

func decodeBits(b []byte) []uint64 {
	v := make([]uint64, len(b)/8)
	for i := range v {
		v[i] = binary.LittleEndian.Uint64(b[8*i:])
	}
	return v
}

var _ Store = (*MySQLStore)(nil)
