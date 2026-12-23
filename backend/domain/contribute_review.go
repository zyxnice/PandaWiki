package domain

import (
	"errors"
	"time"

	"github.com/chaitin/panda-wiki/consts"
)

// Contributions: a reader submits a new document or a change of a
// published one (table contributes), a member with document management
// approves or refuses it. An approval only writes a draft; nothing goes
// online without the usual release. What the review needs besides the
// contribution is in contribute_reviews, one row per contribution written
// with it. A contribution without that row (written by another program)
// counts as written against an unknown version.

// Limits of contributions. Bodies and titles have the limits of the
// documents written through MCP.
const (
	// ContributeMaxPendingPerDoc: changes of one document a submitter may
	// have waiting for review
	ContributeMaxPendingPerDoc = 3
	// ContributeMaxPendingNew: new documents a submitter may have waiting
	// for review in one knowledge base
	ContributeMaxPendingNew = 10
	// ContributeMaxPendingPerSubmitter: everything a submitter may have
	// waiting for review in one knowledge base
	ContributeMaxPendingPerSubmitter = 20
	// ContributeMaxPendingPerKB: everything waiting for review in one
	// knowledge base, so that many addresses cannot fill the database
	ContributeMaxPendingPerKB = 1000
	// ContributeMaxReasonChars: longest description of a contribution and
	// longest reason of a refusal
	ContributeMaxReasonChars = 500
)

var (
	// ErrContributeNotFound: no such contribution in the knowledge base
	ErrContributeNotFound = errors.New("contribution not found")
	// ErrContributeHandled: the contribution is no longer pending (somebody
	// else approved or refused it first)
	ErrContributeHandled = errors.New("contribution already handled")
	// ErrContributeTooManyPending: the submitter reached one of the
	// ContributeMaxPending... limits
	ErrContributeTooManyPending = errors.New("too many pending contributions")
	// ErrContributeKBFull: ContributeMaxPendingPerKB reached
	ErrContributeKBFull = errors.New("too many pending contributions in the knowledge base")
	// ErrContributeNodeNotFound: the document to change does not exist, is
	// not published or must not be known to the submitter
	ErrContributeNodeNotFound = errors.New("document of the contribution not found")
	// ErrContributeBaseInvalid: base_release_id is not a published version
	// of the document
	ErrContributeBaseInvalid = errors.New("invalid base release")
	// ErrContributeParentInvalid: the target folder of a new document is
	// not a published folder the submitter can see. Hidden folders,
	// folders of other knowledge bases and ids that do not exist all get
	// this same error, so it tells nothing about them.
	ErrContributeParentInvalid = errors.New("invalid target folder")
	// ErrContributeNodeDeleted: the document was deleted after the change
	// was submitted; the change can only be refused
	ErrContributeNodeDeleted = errors.New("document of the contribution was deleted")
	// ErrContributeOverwrite: the draft is not the published body the change
	// was written against (changed since, or there was an unpublished draft
	// already); approving it needs an explicit overwrite
	ErrContributeOverwrite = errors.New("draft differs from the version the contribution was written against")
)

// ContributeReview is the review side of a contribution (table
// contribute_reviews).
type ContributeReview struct {
	ContributeID string `gorm:"primaryKey"`
	KBID         string
	// Submitter: "auth:<auths.id>" or the address key (ratelimit.ClientKey)
	// of a visitor without identity; only used to count pending ones
	Submitter string
	// NodeID: the document to change, "" for a new document
	NodeID string
	// PendingSlot: 1..n while pending, nil once handled. Unique per
	// submitter and document: caps the pending ones.
	PendingSlot *int
	// ParentID: the folder chosen for a new document, "" for the top level
	ParentID string
	// BaseReleaseID, BaseVersion: the published version (node_releases.id)
	// the change was written against and its NodeDraftVersion; "" for a new
	// document
	BaseReleaseID string
	BaseVersion   string
	// AuditReason: why it was refused ("" when none was given)
	AuditReason string
	CreatedAt   time.Time
}

func (ContributeReview) TableName() string { return "contribute_reviews" }

// ContributeFilter selects contributions of a knowledge base.
type ContributeFilter struct {
	KBID string
	// Status: "" = all
	Status consts.ContributeStatus
	// NodeName, AuthName: part of the title (of the contribution or of the
	// document) / of the submitter's name; "" = all
	NodeName string
	AuthName string
	Offset   int
	Limit    int
}

// ContributeRow is a contribution with what the console shows next to it.
type ContributeRow struct {
	ID          string
	Type        consts.ContributeType
	Status      consts.ContributeStatus
	Name        string
	NodeID      string
	Emoji       string
	ContentType string
	Reason      string
	// AuthID: identity of the submitter, nil without one
	AuthID *int64
	// AuthName: its current name; AuthFound: it still exists
	AuthName  string
	AuthFound bool
	// NodeName, NodeFound: the document as it is now
	NodeName  string
	NodeFound bool
	// AuditAccount: who handled it ("" when pending or the account is gone)
	AuditAccount string
	AuditTime    *time.Time
	CreatedAt    time.Time
	// from contribute_reviews, "" without that row
	ParentID      string
	BaseReleaseID string
	BaseVersion   string
	AuditReason   string
}

// ContributeDetailRow is a contribution with its body.
type ContributeDetailRow struct {
	ContributeRow
	Content string
}

// ContributeEditApproval writes a pending change into the document's draft.
type ContributeEditApproval struct {
	KBID         string
	ContributeID string
	// UserID: who approves
	UserID string
	// NodeID, Content, ContentType, Name, BaseVersion: of the contribution
	// (they never change once submitted)
	NodeID      string
	Name        string
	Content     string
	ContentType string
	BaseVersion string
	// DraftVersion: the draft the reviewer was shown; the approval is
	// refused with a NodeDraftConflictError when the draft is another one
	DraftVersion string
	// Overwrite: the reviewer saw that the document changed after the
	// submission and replaces it anyway
	Overwrite bool
}

// ContributeOutdated reports whether body (content type contentType), the
// document as it is now, is no longer the one version base was computed
// from. name is the title base was computed with: a change never replaces
// the title, so a renamed document does not count as changed. An unknown
// base ("") always counts as changed.
func ContributeOutdated(base, name, body, contentType string) bool {
	return NodeDraftVersion(name, body, contentType) != base
}
