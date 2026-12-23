package builtin

import (
	"context"
	"errors"
	"time"
)

// Document statuses, the same strings the admin UI already knows
// (consts.NodeRagInfoStatus).
const (
	StatusPending   = "PENDING"
	StatusRunning   = "RUNNING"
	StatusFailed    = "FAILED"
	StatusSucceeded = "SUCCEEDED"
)

var ErrNotFound = errors.New("not found")

// Authority answers from the application's own records (not from the
// retrieval tables, which are a copy kept in sync by messages that can be
// lost) whether documents are still published and who may see them.
type Authority interface {
	// DocACLs returns the authoritative visibility of each document of the
	// dataset that is still published; documents missing from the map are
	// not (deleted, superseded, or never published) and must not be shown.
	DocACLs(ctx context.Context, datasetID string, docIDs []string) (map[string]DocACL, error)
	// ListableDocs returns which of the documents the document search may
	// list for a member of groups: in the knowledge base's current release,
	// and both answerable and visitable (their page can be opened).
	ListableDocs(ctx context.Context, datasetID string, docIDs []string, groups []int) (map[string]bool, error)
}

// DatasetRecord is one knowledge base's index. Model and Dim are fixed by the
// first indexed chunk; a different embedding model needs a new dataset.
type DatasetRecord struct {
	ID    string
	Model string
	Dim   int
}

// DocRecord is a document's state. Gen names the chunk generation that is
// live: new chunks are written under a new generation in small batches and
// become visible with one small UPDATE of Gen.
type DocRecord struct {
	ID        string
	DatasetID string
	Title     string
	ACL       DocACL
	Status    string
	Message   string
	Gen       int64
	Chunks    int
	UpdatedAt time.Time
}

// ChunkRecord is a stored chunk.
type ChunkRecord struct {
	ID        int64
	DatasetID string
	DocID     string
	Gen       int64
	Seq       int
	Path      string
	Content   string
	// Q / QScale is the int8 form of the unit vector the index loads, and
	// Terms the keyword filter of the text.
	Q          []int8
	QScale     float32
	Terms      []uint64
	TermCount  int
	TermFormat int
}

// Change tells other processes that a document (or, with DocID "", a whole
// dataset) changed and must be reloaded.
type Change struct {
	ID        int64
	DatasetID string
	DocID     string
	CreatedAt time.Time
}

// ModelRecord mirrors the model configuration pushed by ModelUsecase.
type ModelRecord struct {
	ID         string
	Type       string
	Provider   string
	Model      string
	BaseURL    string
	APIKey     string
	APIHeader  string
	APIVersion string
	Parameters string // JSON
	IsActive   bool
	IsDefault  bool
}

// Store is the persistence the engine needs. Every method must bound its
// own work: no statement may touch more than a small batch of rows, and
// every statement runs under a timeout.
type Store interface {
	CreateDataset(ctx context.Context, id string) error
	GetDataset(ctx context.Context, id string) (*DatasetRecord, error)
	ListDatasetIDs(ctx context.Context) ([]string, error)
	// ClaimDatasetModel sets model/dim when still unset and returns the
	// dataset as stored afterwards.
	ClaimDatasetModel(ctx context.Context, id, model string, dim int) (*DatasetRecord, error)
	DeleteDataset(ctx context.Context, id string) error

	// SaveDocStatus inserts the document or updates its status fields.
	SaveDocStatus(ctx context.Context, doc *DocRecord) error
	// PublishDoc writes chunks under a new generation, switches the
	// document to it, records a change, and removes the old generation.
	PublishDoc(ctx context.Context, doc *DocRecord, chunks []ChunkRecord) error
	SetDocACL(ctx context.Context, datasetID, docID string, acl DocACL) error
	// ReplaceDocACL sets acl only if the stored permission is still old
	// (compare-and-set) and reports whether it did.
	ReplaceDocACL(ctx context.Context, datasetID, docID string, old, acl DocACL) (bool, error)
	DeleteDocs(ctx context.Context, datasetID string, docIDs []string) error
	GetDocs(ctx context.Context, datasetID string, docIDs []string) ([]DocRecord, error)

	// LoadDocs / LoadChunks page through a dataset by id (keyset).
	LoadDocs(ctx context.Context, datasetID, afterID string, limit int) ([]DocRecord, error)
	// LoadChunks returns index data only (no text).
	LoadChunks(ctx context.Context, datasetID string, afterID int64, limit int) ([]ChunkRecord, error)
	// DocChunks returns index data of the live generation of the docs.
	DocChunks(ctx context.Context, docs []DocRecord) ([]ChunkRecord, error)
	// ChunkTexts returns the text of the dataset's chunks by id.
	ChunkTexts(ctx context.Context, datasetID string, ids []int64) ([]ChunkRecord, error)
	// ChunkCount is the number of live chunks of a dataset.
	ChunkCount(ctx context.Context, datasetID string) (int64, error)
	// PurgeStaleChunks removes, within one page of the dataset's chunks,
	// those older than minAge whose document is gone or whose generation is
	// not live; it returns the cursor for the next page (0 at the end).
	PurgeStaleChunks(ctx context.Context, datasetID string, afterID int64, limit int, minAge time.Duration) (int64, error)

	MaxChangeID(ctx context.Context) (int64, error)
	Changes(ctx context.Context, afterID int64, limit int) ([]Change, error)
	ChangesByIDs(ctx context.Context, ids []int64) ([]Change, error)
	// PruneChanges deletes change log entries older than retention.
	PruneChanges(ctx context.Context, retention time.Duration) error

	ListModels(ctx context.Context) ([]ModelRecord, error)
	SaveModel(ctx context.Context, m *ModelRecord) error
	DeleteModel(ctx context.Context, id string) error
}
