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
//
// The session settings come from the shared connection pool (store/pg):
// strict sql_mode, max_execution_time = DB_QUERY_TIMEOUT_SECONDS for every
// SELECT and innodb_lock_wait_timeout=10. On top of that each SELECT here
// carries a MAX_EXECUTION_TIME hint equal to StatementTimeout, so the server
// stops a query at the same moment the client gives up on it.
type MySQLStore struct {
	db  *gorm.DB
	log *slog.Logger
	// StatementTimeout bounds each statement (default 5s).
	StatementTimeout time.Duration
	// InsertBatch rows per INSERT (default 50), DeleteBatch rows per DELETE
	// (default 100).
	InsertBatch int
	DeleteBatch int
	// writes is shared by every INSERT and DELETE of rows of this store.
	writes *writeLimiter
	// beforeSwitch (tests only) runs after a publish wrote its chunks and
	// before it switches the document to them.
	beforeSwitch func()
}

// Write limits per process (RAG_WRITE_ROWS_PER_SEC / RAG_WRITE_BYTES_PER_SEC).
const (
	DefaultWriteRowsPerSec  = 200
	DefaultWriteBytesPerSec = 2 << 20
	// estimated size of a deleted chunk row (int8 vector, keyword filter,
	// text) for the byte budget of deletes
	deletedChunkBytes = 3 << 10
)

func NewMySQLStore(db *gorm.DB, logger *slog.Logger) *MySQLStore {
	return &MySQLStore{db: db, log: logger, StatementTimeout: 5 * time.Second, InsertBatch: 50, DeleteBatch: 100,
		writes: newWriteLimiter(DefaultWriteRowsPerSec, DefaultWriteBytesPerSec)}
}

// SetWriteLimit sets the shared write/delete rate; zero or negative keeps
// the default for that dimension (unset configuration must not turn the
// limit off).
func (s *MySQLStore) SetWriteLimit(rowsPerSec, bytesPerSec int) {
	if rowsPerSec <= 0 {
		rowsPerSec = DefaultWriteRowsPerSec
	}
	if bytesPerSec <= 0 {
		bytesPerSec = DefaultWriteBytesPerSec
	}
	s.writes = newWriteLimiter(rowsPerSec, bytesPerSec)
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
	return db.Raw(s.hint(q), args...).Scan(dst).Error
}

// hint adds the server-side execution limit to a SELECT (MySQL >= 5.7.8).
func (s *MySQLStore) hint(q string) string {
	if !strings.HasPrefix(q, "SELECT ") {
		return q
	}
	return fmt.Sprintf("SELECT /*+ MAX_EXECUTION_TIME(%d) */ ", s.StatementTimeout.Milliseconds()) + q[len("SELECT "):]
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
	if err := s.deleteChunks(ctx, "dataset_id = ?", id); err != nil {
		return err
	}
	for {
		var ids []string
		if err := s.scan(ctx, &ids, "SELECT id FROM rag_documents WHERE dataset_id = ? ORDER BY id LIMIT ?", id, s.DeleteBatch); err != nil {
			return err
		}
		if len(ids) == 0 {
			return nil
		}
		if err := s.writes.wait(ctx, len(ids), 512*len(ids)); err != nil {
			return err
		}
		if _, err := s.exec(ctx, "DELETE FROM rag_documents WHERE dataset_id = ? AND id IN ?", id, ids); err != nil {
			return err
		}
	}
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

// deleteChunks removes the chunks matching where, a batch at a time: it
// selects primary keys, then deletes by key. A plain DELETE ... LIMIT is
// avoided because it is unsafe for statement-based binlog replication.
func (s *MySQLStore) deleteChunks(ctx context.Context, where string, args ...any) error {
	for {
		var ids []int64
		q := "SELECT id FROM rag_chunks WHERE " + where + " ORDER BY id LIMIT ?"
		if err := s.scan(ctx, &ids, q, append(args, s.DeleteBatch)...); err != nil {
			return err
		}
		if len(ids) == 0 {
			return nil
		}
		if err := s.writes.wait(ctx, len(ids), deletedChunkBytes*len(ids)); err != nil {
			return err
		}
		if _, err := s.exec(ctx, "DELETE FROM rag_chunks WHERE id IN ?", ids); err != nil {
			return err
		}
		if len(ids) < s.DeleteBatch {
			return nil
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
		if err := json.Unmarshal([]byte(r.GroupIDs), &d.ACL.Groups); err != nil {
			// fail closed: with acl_open=0 and no groups nobody sees it
			d.ACL.Groups = nil
			d.ACL.Open = false
			slog.Default().Error("rag document has unreadable group_ids, hidden from everyone",
				"dataset_id", r.DatasetID, "doc_id", r.ID, "error", err)
		}
	}
	if r.Tags != "" {
		if err := json.Unmarshal([]byte(r.Tags), &d.ACL.Tags); err != nil {
			d.ACL.Tags = []string{"\x00unreadable"} // matches no searcher's tags
			slog.Default().Error("rag document has unreadable tags", "dataset_id", r.DatasetID, "doc_id", r.ID, "error", err)
		}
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

// publishAttemptMaxAge bounds how long one publish writes chunks before
// switching generations (the vector handler times out after 30 minutes).
const publishAttemptMaxAge = time.Hour

// ErrConcurrentPublish: another publish of the same document switched
// generations first; this attempt's chunks were dropped.
var ErrConcurrentPublish = errors.New("document was deleted or re-indexed concurrently")

func (s *MySQLStore) PublishDoc(ctx context.Context, doc *DocRecord, chunks []ChunkRecord) error {
	var cur []int64
	if err := s.scan(ctx, &cur, "SELECT gen FROM rag_documents WHERE dataset_id = ? AND id = ?", doc.DatasetID, doc.ID); err != nil {
		return err
	}
	var oldGen int64
	if len(cur) > 0 {
		oldGen = cur[0]
	}
	// Leftovers of an earlier attempt that never went live. Only old ones:
	// a younger generation may belong to a publish of the same document
	// still running in another process (a redelivered message).
	if err := s.deleteChunks(ctx, "dataset_id = ? AND doc_id = ? AND gen <> ? AND created_at < CURRENT_TIMESTAMP(6) - INTERVAL ? SECOND",
		doc.DatasetID, doc.ID, oldGen, int64(publishAttemptMaxAge.Seconds())); err != nil {
		return err
	}
	gen := time.Now().UnixNano()
	if gen <= oldGen {
		gen = oldGen + 1
	}
	for start := 0; start < len(chunks); start += s.InsertBatch {
		batch := chunks[start:min(start+s.InsertBatch, len(chunks))]
		var sb strings.Builder
		sb.WriteString("INSERT INTO rag_chunks (dataset_id, doc_id, gen, seq, path, content, embedding_q, q_scale, terms, term_count, term_format) VALUES ")
		args := make([]any, 0, len(batch)*11)
		size := 0
		for i, c := range batch {
			if i > 0 {
				sb.WriteString(",")
			}
			sb.WriteString("(?,?,?,?,?,?,?,?,?,?,?)")
			path := truncate(c.Path, 1000)
			args = append(args, doc.DatasetID, doc.ID, gen, c.Seq, path, c.Content,
				int8Bytes(c.Q), c.QScale, encodeBits(c.Terms), c.TermCount, c.TermFormat)
			size += len(path) + len(c.Content) + len(c.Q) + 8*len(c.Terms) + 64
		}
		if err := s.writes.wait(ctx, len(batch), size); err != nil {
			return err
		}
		if _, err := s.exec(ctx, sb.String(), args...); err != nil {
			return err
		}
	}
	if s.beforeSwitch != nil {
		s.beforeSwitch()
	}
	open, groups, tags := aclColumns(doc.ACL)
	db, cancel := s.tx(ctx)
	err := db.Transaction(func(tx *gorm.DB) error {
		res := tx.Exec(`UPDATE rag_documents SET gen = ?, status = ?, message = ?, chunk_count = ?, title = ?,
			acl_open = ?, group_ids = ?, tags = ?, updated_at = CURRENT_TIMESTAMP(6) WHERE dataset_id = ? AND id = ? AND gen = ?`,
			gen, doc.Status, doc.Message, len(chunks), doc.Title, open, groups, tags, doc.DatasetID, doc.ID, oldGen)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			// Either the document was deleted, or another publish of it
			// switched generations since we read oldGen: that one wins
			// (compare-and-set on gen, so the live generation always has
			// all its chunks under any isolation level).
			return fmt.Errorf("%w: %s", ErrConcurrentPublish, doc.ID)
		}
		return tx.Exec("INSERT INTO rag_changes (dataset_id, doc_id) VALUES (?, ?)", doc.DatasetID, doc.ID).Error
	})
	cancel()
	if err != nil {
		if errors.Is(err, ErrConcurrentPublish) {
			if derr := s.deleteChunks(ctx, "dataset_id = ? AND doc_id = ? AND gen = ?", doc.DatasetID, doc.ID, gen); derr != nil {
				s.log.Warn("delete chunks of a lost publish failed", "doc_id", doc.ID, "error", derr)
			}
			// Our SaveDocStatus(RUNNING) may have landed after the winner
			// committed; a document with a live generation is searchable.
			if _, uerr := s.exec(ctx, "UPDATE rag_documents SET status = ?, message = '' WHERE dataset_id = ? AND id = ? AND gen <> 0",
				StatusSucceeded, doc.DatasetID, doc.ID); uerr != nil {
				s.log.Warn("restore status after a lost publish failed", "doc_id", doc.ID, "error", uerr)
			}
		}
		return err
	}
	doc.Gen = gen
	if oldGen != 0 {
		if err := s.deleteChunks(ctx, "dataset_id = ? AND doc_id = ? AND gen = ?", doc.DatasetID, doc.ID, oldGen); err != nil {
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

func (s *MySQLStore) ReplaceDocACL(ctx context.Context, datasetID, docID string, old, acl DocACL) (bool, error) {
	oldOpen, oldGroups, oldTags := aclColumns(old)
	open, groups, tags := aclColumns(acl)
	var changed bool
	db, cancel := s.tx(ctx)
	defer cancel()
	err := db.Transaction(func(tx *gorm.DB) error {
		res := tx.Exec(`UPDATE rag_documents SET acl_open = ?, group_ids = ?, tags = ?, updated_at = CURRENT_TIMESTAMP(6)
			WHERE dataset_id = ? AND id = ? AND acl_open = ? AND group_ids = ? AND tags = ?`,
			open, groups, tags, datasetID, docID, oldOpen, oldGroups, oldTags)
		if res.Error != nil {
			return res.Error
		}
		if changed = res.RowsAffected > 0; !changed {
			return nil
		}
		return tx.Exec("INSERT INTO rag_changes (dataset_id, doc_id) VALUES (?, ?)", datasetID, docID).Error
	})
	return changed && err == nil, err
}

func (s *MySQLStore) DeleteDocs(ctx context.Context, datasetID string, docIDs []string) error {
	for start := 0; start < len(docIDs); start += 100 {
		batch := docIDs[start:min(start+100, len(docIDs))]
		if err := s.writes.wait(ctx, len(batch), 512*len(batch)); err != nil {
			return err
		}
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
		if err := s.deleteChunks(ctx, "dataset_id = ? AND doc_id IN ?", datasetID, batch); err != nil {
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
			if err := s.scan(ctx, &rows, "SELECT "+chunkIndexColumns+" FROM rag_chunks WHERE dataset_id = ? AND doc_id = ? AND gen = ? AND id > ? ORDER BY id LIMIT 500", d.DatasetID, d.ID, d.Gen, after); err != nil {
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

// chunkTextsBatch rows are read per statement, by primary key.
const chunkTextsBatch = 500

// chunkTextsSQL forces the primary key. With more than eq_range_index_dive_limit
// (default 200) ids, MySQL estimates the IN ranges from index statistics instead
// of index dives, and on a dataset with few documents it may pick
// idx_rag_chunks_doc (dataset_id, doc_id, gen) and scan every chunk of the
// dataset. The ids already pin the rows, so the primary key is never worse.
const chunkTextsSQL = "SELECT id, doc_id, gen, seq, COALESCE(path, '') AS path, content FROM rag_chunks FORCE INDEX (PRIMARY) WHERE id IN ? AND dataset_id = ?"

func (s *MySQLStore) ChunkTexts(ctx context.Context, datasetID string, ids []int64) ([]ChunkRecord, error) {
	var out []ChunkRecord
	for start := 0; start < len(ids); start += chunkTextsBatch {
		batch := ids[start:min(start+chunkTextsBatch, len(ids))]
		var rows []chunkTextRow
		if err := s.scan(ctx, &rows, chunkTextsSQL, batch, datasetID); err != nil {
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

// ChangesByIDs returns the changes with these ids that exist by now (the
// tracker asks for ids it saw missing earlier).
func (s *MySQLStore) ChangesByIDs(ctx context.Context, ids []int64) ([]Change, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	var rows []changeRow
	if err := s.scan(ctx, &rows, "SELECT id, dataset_id, doc_id, created_at FROM rag_changes WHERE id IN ?", ids); err != nil {
		return nil, err
	}
	out := make([]Change, len(rows))
	for i, r := range rows {
		out[i] = Change(r)
	}
	return out, nil
}

// PruneChanges deletes change log entries older than retention. The age is
// computed by the server (created_at is set by the server too), so client
// and session time zones do not matter.
func (s *MySQLStore) PruneChanges(ctx context.Context, retention time.Duration) error {
	for i := 0; i < 10; i++ {
		var ids []int64
		if err := s.scan(ctx, &ids, "SELECT id FROM rag_changes WHERE created_at < CURRENT_TIMESTAMP(6) - INTERVAL ? SECOND ORDER BY id LIMIT 500",
			int64(retention.Seconds())); err != nil {
			return err
		}
		if len(ids) == 0 {
			return nil
		}
		if err := s.writes.wait(ctx, len(ids), 64*len(ids)); err != nil {
			return err
		}
		if _, err := s.exec(ctx, "DELETE FROM rag_changes WHERE id IN ?", ids); err != nil {
			return err
		}
	}
	return nil
}

// ChunkCount is the number of live chunks of a dataset (from the documents'
// chunk_count, without scanning rag_chunks).
func (s *MySQLStore) ChunkCount(ctx context.Context, datasetID string) (int64, error) {
	var v []int64
	if err := s.scan(ctx, &v, "SELECT COALESCE(SUM(chunk_count), 0) FROM rag_documents WHERE dataset_id = ?", datasetID); err != nil {
		return 0, err
	}
	if len(v) == 0 {
		return 0, nil
	}
	return v[0], nil
}

// PurgeStaleChunks looks at one page of the dataset's chunks (id after
// afterID) and removes chunks whose document is gone or whose generation is
// not live, if they are older than minAge (newer ones may be a publish in
// progress). It returns the last id looked at, or 0 at the end.
// staleChunksSQL pages a dataset's chunks and flags the stale ones. It
// reads rag_chunks only through idx_rag_chunks_dataset (covering: dataset_id,
// id, doc_id, gen, created_at) and rag_documents by primary key, so it never
// touches the wide chunk rows (TestIntegrationMySQLStaleChunkSweepIsCovering).
const staleChunksSQL = `SELECT c.id, ((d.id IS NULL OR d.gen <> c.gen) AND c.created_at < CURRENT_TIMESTAMP(6) - INTERVAL ? SECOND) AS stale
		FROM rag_chunks c FORCE INDEX (idx_rag_chunks_dataset)
		LEFT JOIN rag_documents d ON d.dataset_id = c.dataset_id AND d.id = c.doc_id
		WHERE c.dataset_id = ? AND c.id > ? ORDER BY c.id LIMIT ?`

func (s *MySQLStore) PurgeStaleChunks(ctx context.Context, datasetID string, afterID int64, limit int, minAge time.Duration) (int64, error) {
	type row struct {
		ID    int64 `gorm:"column:id"`
		Stale bool  `gorm:"column:stale"`
	}
	var rows []row
	if err := s.scan(ctx, &rows, staleChunksSQL, int64(minAge.Seconds()), datasetID, afterID, limit); err != nil {
		return 0, err
	}
	var stale []int64
	for _, r := range rows {
		if r.Stale {
			stale = append(stale, r.ID)
		}
	}
	for start := 0; start < len(stale); start += s.DeleteBatch {
		batch := stale[start:min(start+s.DeleteBatch, len(stale))]
		if err := s.writes.wait(ctx, len(batch), deletedChunkBytes*len(batch)); err != nil {
			return 0, err
		}
		if _, err := s.exec(ctx, "DELETE FROM rag_chunks WHERE id IN ?", batch); err != nil {
			return 0, err
		}
	}
	if len(rows) < limit {
		return 0, nil
	}
	return rows[len(rows)-1].ID, nil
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
