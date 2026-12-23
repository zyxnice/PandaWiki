package domain

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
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

// NodeDraftSource is the kind of write that wrote or replaced a draft.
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
	// NodeDraftSourceImport: the document was created with a body in the
	// admin console (imported files and pages). Only the source of a draft's
	// content, never of a write that replaces one.
	NodeDraftSourceImport NodeDraftSource = "import"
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
	// replaced draft and when (NodeDraftAuthorOf); "" / nil when not
	// recorded. In rows written by older versions EditedAt is the last write
	// of the document of any kind (nodes.updated_at at the time), which is not
	// earlier; NodeDraftStamp.Timed tells the two apart.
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
	ID            int64  `json:"id"`
	NodeID        string `json:"node_id"`
	Name          string `json:"name"`
	ContentType   string `json:"content_type"`
	ContentSize   int64  `json:"content_size"` // bytes
	Version       string `json:"version"`
	EditorID      string `json:"editor_id"`
	EditorAccount string `json:"editor_account"` // "" when the account no longer exists
	// EditedAt: when this content was saved; null when not recorded
	EditedAt *time.Time `json:"edited_at"`
	// EditedBefore: a time this content was saved at the latest, in place of
	// edited_at in records of older versions (they kept the document's last
	// write of any kind, e.g. a publish); null otherwise
	EditedBefore *time.Time `json:"edited_before" gorm:"-"`
	// ContentSource: how EditorID wrote this content; "" when not recorded
	ContentSource NodeDraftSource `json:"content_source" gorm:"-"`
	// Source, OperatorID, OperatorAccount, CreatedAt: the write that
	// replaced this content: how, by whom and when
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
	// (NodeDraftAuthorOf); both "" when not known, the account also when it
	// no longer exists
	EditorID      string `json:"editor_id"`
	EditorAccount string `json:"editor_account"`
	// UpdatedAt: when they did; when that was not recorded, when the node
	// was last written (nodes.updated_at)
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
// Once a node has a snapshot, every write that changes the title or body
// either takes a snapshot whose operator is the writer, or continues the
// writer's own edit (the newest snapshot was taken by the same person
// through the same source). So the newest snapshot's operator and source
// are always those of the last change of the draft's title or body. Who
// wrote a draft that has no snapshot yet (a new document, or one whose
// snapshots expired) is only in its NodeDraftStamp; see NodeDraftAuthorOf.
// nodes.editor_id is not used, since summary and emoji saves rewrite it.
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

// NodeDraftStamp records in nodes.meta who last wrote the title or body of
// the draft. Every write of them sets it in the same UPDATE; writes of
// other fields (summary, emoji, position) leave it alone. It only counts
// while Version is the version of the stored draft: versions of PandaWiki
// that do not know the stamp write the draft without it.
type NodeDraftStamp struct {
	// Version: NodeDraftVersion of the draft the stamp is about
	Version  string `json:"draft_version,omitempty"`
	EditorID string `json:"draft_editor_id,omitempty"`
	// Source: "" when not recorded
	Source NodeDraftSource `json:"draft_source,omitempty"`
	// EditedAt: time of the write (RFC 3339)
	EditedAt string `json:"draft_edited_at,omitempty"`
	// FirstSnapshotID, FirstSnapshotSource: the newest snapshot taken when
	// the node had none, and how its content was written. Every other
	// snapshot has that in the one before it (NodeDraftContentSource).
	FirstSnapshotID     string          `json:"draft_first_snapshot_id,omitempty"`
	FirstSnapshotSource NodeDraftSource `json:"draft_first_snapshot_source,omitempty"`
	// TimedFrom, TimedTo: ids of the oldest and the newest snapshot of the
	// last ones taken in a row with a stamp: their EditedAt is when their
	// content was saved. In the others it is only known not to be earlier.
	TimedFrom string `json:"draft_timed_from,omitempty"`
	TimedTo   string `json:"draft_timed_to,omitempty"`
	// RowTime: nodes.edit_time (RFC 3339) while the stamp is about the stored
	// draft; every write that keeps the stamp and changes that column updates
	// it, so another value there means a write without a stamp came later
	RowTime string `json:"draft_row_time,omitempty"`
}

// NewNodeDraftStamp is the stamp of a draft written by userID through source
// (without the fields about snapshots and the row).
func NewNodeDraftStamp(version, userID string, source NodeDraftSource, now time.Time) NodeDraftStamp {
	return NodeDraftStamp{Version: version, EditorID: userID, Source: source, EditedAt: now.UTC().Format(time.RFC3339Nano)}
}

// SnapshotTaken returns s, the stamp of the write that took snapshot id,
// with the range of timed snapshots: that of prev, the stamp before,
// continued when last, the snapshot before (nil: none), is its newest one.
func (s NodeDraftStamp) SnapshotTaken(id int64, prev NodeDraftStamp, last *NodeDraftSnapshot) NodeDraftStamp {
	s.TimedTo = strconv.FormatInt(id, 10)
	s.TimedFrom = s.TimedTo
	if last != nil && prev.TimedFrom != "" && prev.TimedTo == strconv.FormatInt(last.ID, 10) {
		s.TimedFrom = prev.TimedFrom
	}
	return s
}

// Timed reports whether EditedAt of the node's snapshot id is when its
// content was saved (and not just a time that is not earlier).
func (s NodeDraftStamp) Timed(id int64) bool {
	from, err1 := strconv.ParseInt(s.TimedFrom, 10, 64)
	to, err2 := strconv.ParseInt(s.TimedTo, 10, 64)
	return err1 == nil && err2 == nil && from <= id && id <= to
}

// EditedTime is EditedAt as a local time (like the ones read from the
// database), nil when not recorded.
func (s NodeDraftStamp) EditedTime() *time.Time {
	t, err := time.Parse(time.RFC3339Nano, s.EditedAt)
	if err != nil {
		return nil
	}
	t = t.Local()
	return &t
}

// NodeDraftRowTime is RowTime for an edit_time.
func NodeDraftRowTime(editTime time.Time) string { return editTime.Format(time.RFC3339Nano) }

// NodeDraftEditedAt is when the title or body of a draft was last edited:
// EditedAt of its stamp. Without a stamp, or when a version that does not
// know it wrote the draft later, there is only editTime (nodes.edit_time):
// when the document was created or, once published, last changed in any way.
// (Such a write to a document that was never published leaves edit_time, and
// so the time here, as it was.)
func NodeDraftEditedAt(stamp NodeDraftStamp, editTime time.Time) time.Time {
	t := stamp.EditedTime()
	if t == nil {
		return editTime
	}
	row, err := time.Parse(time.RFC3339Nano, stamp.RowTime)
	// the column has no time zone on PostgreSQL: the same clock reading
	const clock = "2006-01-02T15:04:05.999999"
	if err != nil || (!row.Equal(editTime) && row.Format(clock) != editTime.Format(clock)) {
		return editTime
	}
	return *t
}

// NodeDraftAuthor is who last changed the title or body of a draft, how and
// when; "" / nil for what was not recorded.
type NodeDraftAuthor struct {
	EditorID string
	Source   NodeDraftSource
	EditedAt *time.Time
}

// NodeDraftAuthorOf is the author of the draft with version version: the
// stamp when it is about that draft and agrees with the node's newest
// snapshot (last, nil when it has none), otherwise the operator of that
// snapshot (see NodeDraftSnapshotPolicy; the time is then not known). Never
// a guess: nodes.editor_id and nodes.updated_at may be of a summary, icon or
// publish.
func NodeDraftAuthorOf(stamp NodeDraftStamp, version string, last *NodeDraftSnapshot) NodeDraftAuthor {
	if stamp.EditorID != "" && stamp.Version == version &&
		(last == nil || (last.OperatorID == stamp.EditorID && last.Source == stamp.Source)) {
		return NodeDraftAuthor{EditorID: stamp.EditorID, Source: stamp.Source, EditedAt: stamp.EditedTime()}
	}
	if last != nil {
		return NodeDraftAuthor{EditorID: last.OperatorID, Source: last.Source}
	}
	return NodeDraftAuthor{}
}

// NodeDraftContentSource is how the content of snapshot s was written: the
// source of the write that took the snapshot before it (prev, nil when it
// is gone or never was), or, for the first one, what the node's stamp
// recorded. "" when not known.
func NodeDraftContentSource(s, prev *NodeDraftSnapshotListItem, stamp NodeDraftStamp) NodeDraftSource {
	if stamp.FirstSnapshotID == strconv.FormatInt(s.ID, 10) {
		return stamp.FirstSnapshotSource
	}
	if prev != nil && prev.OperatorID != "" && prev.OperatorID == s.EditorID {
		return prev.Source
	}
	return ""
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
