package domain

import (
	"fmt"
	"slices"
	"time"

	"github.com/chaitin/panda-wiki/consts"
)

// FileAccessMode is how a knowledge base treats requests for its uploaded
// files (documents' images and attachments, /static-file/*).
type FileAccessMode string

const (
	// FileAccessOff: whoever has the link can open the file. The default,
	// and what a knowledge base without a stored setting has.
	FileAccessOff FileAccessMode = "off"
	// FileAccessObserve: still open, but requests that enforcing would
	// refuse are counted by reason.
	FileAccessObserve FileAccessMode = "observe"
	// FileAccessEnforce: only people who may open a document (or the site
	// itself) that uses the file can open the file.
	FileAccessEnforce FileAccessMode = "enforce"
)

// Valid reports whether m is one of the modes.
func (m FileAccessMode) Valid() bool {
	switch m {
	case FileAccessOff, FileAccessObserve, FileAccessEnforce:
		return true
	}
	return false
}

func (m FileAccessMode) rank() int {
	switch m {
	case FileAccessObserve:
		return 1
	case FileAccessEnforce:
		return 2
	}
	return 0
}

// Stricter returns the stricter of m and o.
func (m FileAccessMode) Stricter(o FileAccessMode) FileAccessMode {
	if o.rank() > m.rank() {
		return o
	}
	if m == "" {
		return FileAccessOff
	}
	return m
}

// FileAccessSetting is the mode a knowledge base was switched to. No row
// means FileAccessOff. The row of a knowledge base that enforces stays when
// it is deleted: its files are still in object storage, and must not open
// again for whoever has a link (FileAccessModes.Deleted). An older image,
// which knows nothing about the row, leaves it as well.
type FileAccessSetting struct {
	KBID string         `json:"kb_id" gorm:"column:kb_id;primaryKey"`
	Mode FileAccessMode `json:"mode"`
	// UpdatedBy is users.id of whoever switched it last.
	UpdatedBy string    `json:"updated_by"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (FileAccessSetting) TableName() string { return "file_access_settings" }

// FileAccessModes is what all the settings say.
type FileAccessModes struct {
	// KBs: the knowledge bases whose mode is not off.
	KBs map[string]FileAccessMode
	// Deleted: knowledge bases that were deleted while they enforced. That
	// counts for the files that belonged to them, never for files of nobody.
	Deleted map[string]bool
}

// AllOff reports whether files open for everyone who has the link.
func (m FileAccessModes) AllOff() bool { return len(m.KBs) == 0 && len(m.Deleted) == 0 }

// Of returns the mode that applies to the files of kbID.
func (m FileAccessModes) Of(kbID string) FileAccessMode {
	if m.Deleted[kbID] {
		return FileAccessEnforce
	}
	return FileAccessOff.Stricter(m.KBs[kbID])
}

// Strictest returns the strictest mode of any knowledge base there is.
func (m FileAccessModes) Strictest() FileAccessMode {
	mode := FileAccessOff
	for _, o := range m.KBs {
		mode = mode.Stricter(o)
	}
	return mode
}

// FileOwnerKind is how a file came to belong to a knowledge base.
type FileOwnerKind string

const (
	// FileOwnerUpload: uploaded in the admin console or by the importer.
	FileOwnerUpload FileOwnerKind = "upload"
	// FileOwnerVisitor: uploaded by a front-end visitor (pictures of
	// comments and questions).
	FileOwnerVisitor FileOwnerKind = "visitor"
	// FileOwnerContent: a document or site setting of the knowledge base
	// was saved with it by someone who may use it there.
	FileOwnerContent FileOwnerKind = "content"
	// FileOwnerLegacy: found by the background registration in content
	// saved before files were registered.
	FileOwnerLegacy FileOwnerKind = "legacy"
)

// FileOwner records that a file belongs to a knowledge base: its documents
// may show the file to their readers and its document managers may open it.
// A file used by several knowledge bases has one row for each.
type FileOwner struct {
	// KeyHash is FileKeyHash of the object key.
	KeyHash string `json:"key_hash" gorm:"primaryKey"`
	// KBID is "" for an upload made without a knowledge base (it then
	// belongs to its uploader only, until a document uses it).
	KBID string        `json:"kb_id" gorm:"column:kb_id;primaryKey"`
	Kind FileOwnerKind `json:"kind"`
	// Uploader is a FileUploader value, "" when unknown.
	Uploader  string    `json:"uploader"`
	CreatedAt time.Time `json:"created_at"`
}

func (FileOwner) TableName() string { return "file_owners" }

// FileOwnership is what is known about who a file belongs to.
type FileOwnership struct {
	Rows []FileOwner
	// PrefixKB is the knowledge base the file was uploaded to according to
	// its key, "" when the first segment is no existing knowledge base.
	PrefixKB string
	// Closed: the file belonged to a knowledge base that was deleted while
	// it enforced attachment access (FileAccessModes.Deleted). Its deletion
	// must not open the file for anybody.
	Closed bool
}

// KBs returns the knowledge bases the file belongs to.
func (o FileOwnership) KBs() []string {
	var out []string
	if o.PrefixKB != "" {
		out = append(out, o.PrefixKB)
	}
	for _, r := range o.Rows {
		if r.KBID != "" && !slices.Contains(out, r.KBID) {
			out = append(out, r.KBID)
		}
	}
	return out
}

// BelongsTo reports whether the file belongs to kbID.
func (o FileOwnership) BelongsTo(kbID string) bool {
	return kbID != "" && slices.Contains(o.KBs(), kbID)
}

// UploadedBy reports whether the file was uploaded by uploader.
func (o FileOwnership) UploadedBy(uploader string) bool {
	return uploader != "" && slices.ContainsFunc(o.Rows, func(r FileOwner) bool { return r.Uploader == uploader })
}

// FromVisitor reports whether the file is a visitor's upload.
func (o FileOwnership) FromVisitor() bool {
	return slices.ContainsFunc(o.Rows, func(r FileOwner) bool { return r.Kind == FileOwnerVisitor })
}

// ConsoleRights is what an admin-console account may do in some knowledge
// bases.
type ConsoleRights struct {
	// Admin: system administrator, everything everywhere.
	Admin bool
	// Perms: permission by knowledge base (members only).
	Perms map[string]consts.UserKBPermission
}

// ManagesDocs reports whether the account may manage documents of kbID.
func (r ConsoleRights) ManagesDocs(kbID string) bool {
	return r.has(kbID, consts.UserKBPermissionDocManage)
}

// ReadsData reports whether the account may read the comments and
// conversations of kbID.
func (r ConsoleRights) ReadsData(kbID string) bool {
	return r.has(kbID, consts.UserKBPermissionDataOperate)
}

func (r ConsoleRights) has(kbID string, perm consts.UserKBPermission) bool {
	p := r.Perms[kbID]
	return r.Admin || p == perm || p == consts.UserKBPermissionFullControl
}

// Uploader identities of FileOwner.Uploader.

// ConsoleUploader is the identity of admin-console account userID.
func ConsoleUploader(userID string) string {
	if userID == "" {
		return ""
	}
	return "user:" + userID
}

// VisitorUploader is the identity of enterprise-login visitor authID.
func VisitorUploader(authID uint) string {
	if authID == 0 {
		return ""
	}
	return fmt.Sprintf("auth:%d", authID)
}

// AnonymousUploader is the identity of a visitor without a personal login,
// from the random value of the upload cookie (only its hash is stored).
func AnonymousUploader(cookie string) string {
	if cookie == "" {
		return ""
	}
	return "anon:" + FileKeyHash(cookie)
}

// FileRefType is what kind of content links to a file.
type FileRefType string

const (
	// FileRefDraft: the draft of a document; RefID is nodes.id.
	FileRefDraft FileRefType = "draft"
	// FileRefRelease: a published version; RefID is node_releases.id.
	FileRefRelease FileRefType = "release"
	// FileRefSite: the settings of a site (icon, banner, footer ...); RefID
	// is apps.id.
	FileRefSite FileRefType = "site"
	// FileRefComment: a picture of a comment; RefID is comments.id.
	FileRefComment FileRefType = "comment"
)

// FileRef records that a piece of content links to a file. It lets readers
// of the content open the file only while the file belongs to the same
// knowledge base (a FileOwner row): a link typed by someone who may not use
// the file is recorded, but opens nothing.
type FileRef struct {
	KeyHash string      `json:"key_hash" gorm:"primaryKey"`
	RefType FileRefType `json:"ref_type" gorm:"primaryKey"`
	RefID   string      `json:"ref_id" gorm:"primaryKey"`
	KBID    string      `json:"kb_id" gorm:"column:kb_id"`
	// NodeID is the document of a draft, release or comment, "" for a site.
	NodeID    string    `json:"node_id"`
	CreatedAt time.Time `json:"created_at"`
}

func (FileRef) TableName() string { return "file_refs" }

// FileWriter is who saves content that may link to files.
type FileWriter struct {
	// UserID is the admin-console account.
	UserID string
	// OwnKBOnly: the caller acts with a token of one knowledge base; rights
	// the account has elsewhere do not count.
	OwnKBOnly bool
}

// FileDenyReason is why a request for a file is (or would be) refused.
// Shown to administrators as counts only, never to the visitor.
type FileDenyReason string

const (
	// FileDenyUnregistered: the file belongs to no knowledge base.
	FileDenyUnregistered FileDenyReason = "unregistered"
	// FileDenyOtherKB: the file belongs to other knowledge bases only.
	FileDenyOtherKB FileDenyReason = "other_kb"
	// FileDenyUnpublished: no document of the latest release uses it (only
	// drafts or older versions, or a visitor's own picture).
	FileDenyUnpublished FileDenyReason = "unpublished"
	// FileDenyNoPermission: used by published documents the visitor may not
	// open.
	FileDenyNoPermission FileDenyReason = "no_permission"
	// FileDenySignedOut: the knowledge base requires login and the visitor
	// is not signed in.
	FileDenySignedOut FileDenyReason = "signed_out"
	// FileDenyNoSite: asked for outside any knowledge base's site (e.g. on
	// the admin console's address) without a valid admin session.
	FileDenyNoSite FileDenyReason = "no_site"
)

// FileDenyReasons lists the reasons in the order they are shown.
var FileDenyReasons = []FileDenyReason{
	FileDenySignedOut, FileDenyNoPermission, FileDenyUnpublished, FileDenyOtherKB, FileDenyUnregistered, FileDenyNoSite,
}

// FileAccessDays is how many days of refusal counts are kept and shown.
const FileAccessDays = 7

// FileAccessReq selects the knowledge base of GET /api/v1/file/access.
type FileAccessReq struct {
	KBID string `json:"kb_id" query:"kb_id" validate:"required"`
	// Brief leaves out the numbers (FileAccessResp.Denied and Unusable),
	// for callers that only need the mode or the progress.
	Brief bool `json:"brief" query:"brief"`
}

// UpdateFileAccessReq switches the mode of a knowledge base.
type UpdateFileAccessReq struct {
	KBID string `json:"kb_id" validate:"required"`
	// off, observe or enforce. enforce is refused until the files of
	// existing content are registered (FileAccessResp.Backfill.Done).
	Mode FileAccessMode `json:"mode" validate:"required,oneof=off observe enforce"`
}

// FileAccessResp is the attachment access setting of a knowledge base.
type FileAccessResp struct {
	Mode FileAccessMode `json:"mode"`
	// Supported: files are served by this service. false when the reverse
	// proxy reads object storage directly (bundled public-read MinIO); only
	// off is possible then.
	Supported bool         `json:"supported"`
	Backfill  FileBackfill `json:"backfill"`
	// Denied counts, for the last FileAccessDays days, the requests that
	// were refused (enforce) or would have been (observe), by reason.
	Denied []FileDenyCount `json:"denied"`
	// Unusable lists documents whose draft or published version links to
	// files the knowledge base may not use (at most 20): enforcing hides
	// those files from their readers.
	Unusable []FileUnusableNode `json:"unusable"`
}

// FileBackfill is the progress of registering the files of content saved
// before registration existed (all knowledge bases together).
type FileBackfill struct {
	// Done: everything existing at the first start is registered.
	Done bool `json:"done"`
	// Phase is what is being read now, "" before the start and when done.
	Phase string `json:"phase"`
	// Scanned is how many rows have been read so far.
	Scanned int64 `json:"scanned"`
	// FinishedAt is when the first full pass ended (null while running).
	FinishedAt *time.Time `json:"finished_at"`
}

// FileDenyCount is the count of one reason; Observed and Refused are the
// requests let through (observe) and refused (enforce).
type FileDenyCount struct {
	Reason   FileDenyReason `json:"reason"`
	Observed int64          `json:"observed"`
	Refused  int64          `json:"refused"`
}

// FileUnusableNode is a document that links to files its knowledge base may
// not use.
type FileUnusableNode struct {
	NodeID string `json:"node_id"`
	Name   string `json:"name"`
	// Files is the number of such files.
	Files int64 `json:"files"`
}

// FileBackfillState is the single row (ID 1) that records how far the
// background registration of existing content has come.
type FileBackfillState struct {
	ID int `gorm:"primaryKey"`
	// Phase is the FileBackfillPhase being read, "" between passes.
	Phase string
	// CursorID is the primary key of the last row read in Phase.
	CursorID string
	Scanned  int64
	// CutoffAt is when the attachment tables were created: comments,
	// questions and snapshots from before were never registered when saved.
	CutoffAt time.Time
	// CoveredAt: content changed before this moment is registered.
	CoveredAt     *time.Time
	PassStartedAt *time.Time
	// FinishedAt is when the first full pass ended.
	FinishedAt *time.Time
	UpdatedAt  time.Time
}

func (FileBackfillState) TableName() string { return "file_backfill_states" }
