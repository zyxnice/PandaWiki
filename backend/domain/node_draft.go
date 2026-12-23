package domain

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"time"
)

// Draft versions and draft snapshots.
//
// A draft version identifies the title, body and content type of a node's
// draft (nodes.name, nodes.content, nodes.meta.content_type). Writers send
// the version they read (base_version); the write is refused with a
// NodeDraftConflictError when the draft changed in between, so nobody
// silently overwrites somebody else's edit. Summary, emoji, position and
// the like are not part of the version: changing them never conflicts.
//
// Before a write replaces the title or body, the replaced draft is copied
// into node_draft_snapshots in the same transaction, so a broken draft can
// be restored. See NodeDraftSnapshotPolicy for when a copy is taken.

// NodeDraftVersion is the version of a draft: the first 128 bits of the
// SHA-256 of title, body and content type (each length-prefixed, so field
// boundaries cannot shift), as 32 lower-case hex characters.
func NodeDraftVersion(name, content, contentType string) string {
	h := sha256.New()
	var n [8]byte
	for _, s := range []string{name, content, contentType} {
		binary.BigEndian.PutUint64(n[:], uint64(len(s)))
		h.Write(n[:])
		h.Write([]byte(s))
	}
	return hex.EncodeToString(h.Sum(nil)[:16])
}

// NodeDraftSource is the kind of write that replaced a draft.
type NodeDraftSource string

const (
	// NodeDraftSourceAdmin: the admin console editor (PUT /api/v1/node/detail)
	NodeDraftSourceAdmin NodeDraftSource = "admin"
	// NodeDraftSourceMCP: an MCP client writing with a personal token
	NodeDraftSourceMCP NodeDraftSource = "mcp"
	// NodeDraftSourceRestore: a draft snapshot was restored
	NodeDraftSourceRestore NodeDraftSource = "restore"
	// NodeDraftSourceContribution: a reader's change was approved
	NodeDraftSourceContribution NodeDraftSource = "contribution"
)

func (s NodeDraftSource) Valid() bool {
	switch s {
	case NodeDraftSourceAdmin, NodeDraftSourceMCP, NodeDraftSourceRestore, NodeDraftSourceContribution:
		return true
	}
	return false
}

// Snapshot retention. The editor saves often, so consecutive writes of the
// same person through the same source are merged: a new copy is taken at
// most every NodeDraftSnapshotInterval. A different person, a different
// source, a forced overwrite and a restore always take one.
const (
	NodeDraftSnapshotInterval = 10 * time.Minute
	// NodeDraftSnapshotMaxPerNode: newest snapshots kept per node
	NodeDraftSnapshotMaxPerNode = 50
	// NodeDraftSnapshotMaxBytesPerNode: total body bytes kept per node. Older
	// snapshots of a very large document are dropped first; the newest one
	// is always kept.
	NodeDraftSnapshotMaxBytesPerNode = 64 << 20
	// NodeDraftSnapshotRetention: snapshots older than this are deleted by
	// the daily cleanup (consumer cron)
	NodeDraftSnapshotRetention = 30 * 24 * time.Hour
)

// NodeDraftSnapshot is a copy of a node's draft taken just before a write
// replaced it (table node_draft_snapshots).
type NodeDraftSnapshot struct {
	ID     int64  `json:"id" gorm:"primaryKey;autoIncrement"`
	KBID   string `json:"kb_id"`
	NodeID string `json:"node_id"`
	// Name, Content, ContentType: the replaced draft
	Name        string `json:"name"`
	Content     string `json:"content"`
	ContentType string `json:"content_type"`
	// ContentSize: len(Content) in bytes (kept so that retention never has to
	// read the bodies)
	ContentSize int64 `json:"content_size"`
	// Version: NodeDraftVersion of the replaced draft
	Version string `json:"version"`
	// EditorID, EditedAt: who last changed the title or body of the
	// replaced draft (NodeDraftContentEditor; "" when not known) and when it
	// was last written (nodes.updated_at at the time); EditedAt is nil when
	// unknown
	EditorID string     `json:"editor_id"`
	EditedAt *time.Time `json:"edited_at"`
	// Source, OperatorID: the write that replaced it and who made it
	Source     NodeDraftSource `json:"source"`
	OperatorID string          `json:"operator_id"`
	// CreatedAt: when the snapshot was taken (= when the draft was replaced)
	CreatedAt time.Time `json:"created_at"`
}

func (NodeDraftSnapshot) TableName() string {
	return "node_draft_snapshots"
}

// NodeDraftSnapshotListItem is a snapshot without its body.
type NodeDraftSnapshotListItem struct {
	ID              int64           `json:"id"`
	NodeID          string          `json:"node_id"`
	Name            string          `json:"name"`
	ContentType     string          `json:"content_type"`
	ContentSize     int64           `json:"content_size"` // bytes
	Version         string          `json:"version"`
	EditorID        string          `json:"editor_id"`
	EditorAccount   string          `json:"editor_account"` // "" when the account no longer exists
	EditedAt        *time.Time      `json:"edited_at"`
	Source          NodeDraftSource `json:"source"`
	OperatorID      string          `json:"operator_id"`
	OperatorAccount string          `json:"operator_account"` // "" when the account no longer exists
	CreatedAt       time.Time       `json:"created_at"`
}

// NodeDraftSnapshotDetail is a snapshot with its body.
type NodeDraftSnapshotDetail struct {
	NodeDraftSnapshotListItem
	Content string `json:"content"`
}

// NodeDraftWrite replaces the title and/or body of a node's draft with a
// version check (repo NodeRepository.UpdateNodeDraft). It is the write path
// for MCP clients: BaseVersion and Source are required.
type NodeDraftWrite struct {
	KBID   string
	NodeID string
	UserID string
	Source NodeDraftSource
	// BaseVersion: the version the writer read; the write is refused with a
	// NodeDraftConflictError when the draft has another version, unless the
	// write leaves the draft exactly as it already is
	BaseVersion string
	// Name, Content: nil keeps the current value
	Name    *string
	Content *string
}

// NodeDraftRestore copies a snapshot back into the node's draft: title, body
// and (when the snapshot has one) content type. The draft is not published,
// and position, nav, permissions, emoji and summary are not changed.
type NodeDraftRestore struct {
	KBID        string
	NodeID      string
	SnapshotID  int64
	UserID      string
	BaseVersion string // required, as in NodeDraftWrite
}

// NodeDraftReleaseRestore restores published version ReleaseID of a node
// (node_releases) into its draft, like a snapshot restore, but with the
// version's emoji and summary too (a published version has them). Position,
// nav and permissions stay; the published version itself is not changed.
type NodeDraftReleaseRestore struct {
	KBID        string
	NodeID      string
	ReleaseID   string
	UserID      string
	BaseVersion string
}

// NodeDraftWriteResult describes the draft after a successful write.
type NodeDraftWriteResult struct {
	// Version of the draft after the write
	Version string `json:"version"`
	// Changed: the title, body or content type changed
	Changed bool `json:"changed"`
	// SnapshotID: the snapshot taken of the replaced draft, 0 when none was
	// (unchanged draft, empty body, folder, or merged into a recent one)
	SnapshotID int64 `json:"snapshot_id"`
}

// ErrNodeDraftConflict is matched (errors.Is) by every
// NodeDraftConflictError.
var ErrNodeDraftConflict = errors.New("node draft was changed by someone else")

// ErrNodeDraftBaseVersionRequired: a write path that must be checked got no
// base version.
var ErrNodeDraftBaseVersionRequired = errors.New("base_version is required")

// ErrNodeDraftSnapshotNotFound: no such snapshot of this node of this
// knowledge base.
var ErrNodeDraftSnapshotNotFound = errors.New("draft snapshot not found")

// ErrNodeReleaseNotFound: no such published version of this node of this
// knowledge base.
var ErrNodeReleaseNotFound = errors.New("node release not found")

// ErrNodeDraftFolder: folders have no draft body to snapshot or restore.
var ErrNodeDraftFolder = errors.New("folders have no draft")

// NodeDraftConflict is the current state of a draft that changed since the
// writer read it.
type NodeDraftConflict struct {
	// CurrentVersion: the draft's version now
	CurrentVersion string `json:"current_version"`
	// EditorID, EditorAccount: who last changed the title or body
	// (NodeDraftContentEditor); both "" when not known, the account also
	// when it no longer exists
	EditorID      string `json:"editor_id"`
	EditorAccount string `json:"editor_account"`
	// UpdatedAt: when the node was last written (nodes.updated_at)
	UpdatedAt time.Time `json:"updated_at"`
}

type NodeDraftConflictError struct {
	Conflict NodeDraftConflict
}

func (e *NodeDraftConflictError) Error() string {
	return fmt.Sprintf("%s (current version %s)", ErrNodeDraftConflict, e.Conflict.CurrentVersion)
}

func (e *NodeDraftConflictError) Is(target error) bool { return target == ErrNodeDraftConflict }

// NodeDraftSnapshotPolicy decides whether replacing a draft takes a
// snapshot of it. last is the node's newest snapshot (nil when it has none).
//
// Every write that changes the title or body either takes a snapshot whose
// operator is the writer, or continues the writer's own edit (the newest
// snapshot was taken by the same person through the same source). So the
// newest snapshot's operator is always the last person who changed the
// draft's title or body (see NodeDraftContentEditor); nodes.editor_id is
// not used, since summary and emoji saves rewrite it.
//
// A snapshot is taken unless:
//   - the writer continues their own edit within NodeDraftSnapshotInterval
//     (forced overwrites and restores always take one), or
//   - the replaced draft already is the newest snapshot, taken by this writer
//     through this source, or
//   - there is nothing worth keeping: the node has no snapshot yet, its body
//     is empty and the write keeps the title.
func NodeDraftSnapshotPolicy(cur NodeDraftSnapshotCandidate, w NodeDraftSnapshotWriter, last *NodeDraftSnapshot, now time.Time) bool {
	same := last != nil && last.OperatorID == w.UserID && last.Source == w.Source
	if same && last.Version == cur.Version {
		// already kept, and kept by this writer
		return false
	}
	if w.Force || w.Source == NodeDraftSourceRestore {
		return true
	}
	if last == nil {
		return cur.Content != "" || cur.Name != w.Name
	}
	if !same {
		return true
	}
	return now.Sub(last.CreatedAt) >= NodeDraftSnapshotInterval
}

// NodeDraftContentEditor is the user who last changed the title or body of
// a draft: the operator of its newest snapshot (see NodeDraftSnapshotPolicy).
// Without a snapshot it is not known ("", shown without a name):
// nodes.editor_id may name someone who only changed the summary or icon.
func NodeDraftContentEditor(last *NodeDraftSnapshot) string {
	if last == nil {
		return ""
	}
	return last.OperatorID
}

// NodeDraftSnapshotCandidate is the draft about to be replaced.
type NodeDraftSnapshotCandidate struct {
	Version string
	Name    string
	Content string
}

// NodeDraftSnapshotWriter is the write replacing it.
type NodeDraftSnapshotWriter struct {
	UserID string
	Source NodeDraftSource
	// Force: the writer saw a conflict and chose to overwrite
	Force bool
	// Name: the title after the write
	Name string
}

// NodeDraftSnapshotsToPrune returns the ids to delete so that at most
// NodeDraftSnapshotMaxPerNode snapshots and NodeDraftSnapshotMaxBytesPerNode
// body bytes remain, dropping the oldest first. rows are the node's
// snapshots, newest first; the newest one is always kept.
func NodeDraftSnapshotsToPrune(rows []NodeDraftSnapshotSize) []int64 {
	var drop []int64
	var total int64
	for i, r := range rows {
		total += r.ContentSize
		if i > 0 && (i >= NodeDraftSnapshotMaxPerNode || total > NodeDraftSnapshotMaxBytesPerNode) {
			drop = append(drop, r.ID)
		}
	}
	return drop
}

// NodeDraftSnapshotSize is the id and body size of a snapshot.
type NodeDraftSnapshotSize struct {
	ID          int64
	ContentSize int64
}
