package v1

import (
	"time"

	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
)

// Review of the contributions (new documents and changes submitted by
// readers) of one knowledge base. Of the submitter only the display name is
// returned; identities, addresses and account ids are not.

// ContributeSubmitter says who submitted a contribution.
type ContributeSubmitter string

const (
	// ContributeSubmitterAnonymous: a visitor without an enterprise login
	ContributeSubmitterAnonymous ContributeSubmitter = "anonymous"
	// ContributeSubmitterMember: a visitor with an enterprise login (auth_name)
	ContributeSubmitterMember ContributeSubmitter = "member"
	// ContributeSubmitterLeft: an identity that has been removed since
	ContributeSubmitterLeft ContributeSubmitter = "left"
)

type ContributeListReq struct {
	KbID string `query:"kb_id" json:"kb_id" validate:"required"`
	domain.Pager
	// Status: pending, approved or rejected; empty for all
	Status consts.ContributeStatus `query:"status" json:"status" validate:"omitempty,oneof=pending approved rejected"`
	// NodeName: part of the title of the contribution or of the document
	NodeName string `query:"node_name" json:"node_name" validate:"max=255"`
	// AuthName: part of the submitter's name
	AuthName string `query:"auth_name" json:"auth_name" validate:"max=255"`
}

type ContributeItem struct {
	ID     string                  `json:"id"`
	Type   consts.ContributeType   `json:"type"`   // add: new document, edit: change of a document
	Status consts.ContributeStatus `json:"status"` // pending, approved, rejected
	// ContributeName: title of the new document, or of the document when the
	// change was submitted
	ContributeName string `json:"contribute_name"`
	// NodeID: the document changed or, once a new document is approved, created
	// ("" before that)
	NodeID string `json:"node_id"`
	// NodeName: its current title, "" when NodeDeleted
	NodeName string `json:"node_name"`
	// NodeDeleted: NodeID is set but the document no longer exists
	NodeDeleted bool           `json:"node_deleted"`
	Meta        ContributeMeta `json:"meta"`
	// Reason: the submitter's description
	Reason string `json:"reason"`
	// Submitter, AuthName: AuthName is "" unless Submitter is member
	Submitter ContributeSubmitter `json:"submitter"`
	AuthName  string              `json:"auth_name"`
	// AuditAccount: account of the reviewer, "" while pending or when the
	// account no longer exists
	AuditAccount string `json:"audit_account"`
	// AuditReason: why it was rejected, "" when not given
	AuditReason string     `json:"audit_reason"`
	AuditTime   *time.Time `json:"audit_time"` // null while pending
	CreatedAt   time.Time  `json:"created_at"`
}

type ContributeMeta struct {
	Emoji       string `json:"emoji"`
	ContentType string `json:"content_type"` // html or md
}

type ContributeListResp struct {
	List  []*ContributeItem `json:"list"`
	Total int64             `json:"total"`
}

type ContributeDetailReq struct {
	KbID string `query:"kb_id" json:"kb_id" validate:"required"`
	ID   string `query:"id" json:"id" validate:"required"`
}

type ContributeDetailResp struct {
	ContributeItem
	// Content: the submitted body
	Content string `json:"content"`
	// ContentVersion: version of the submitted title, body and content type,
	// to send back with the approval
	ContentVersion string `json:"content_version"`
	// OriginalNode: the document's current draft (edit); null for a new
	// document and when the document was deleted
	OriginalNode *ContributeOriginalNode `json:"original_node"`
	// BaseContent: the published body the change was written against, null
	// when unknown
	BaseContent *string `json:"base_content"`
	// Conflict: the current draft is not the published body the change was
	// written against (changed since, or there was an unpublished draft
	// already); approving needs overwrite
	Conflict bool `json:"conflict"`
	// Parent: the folder the submitter chose for a new document; null for
	// the top level and for a change
	Parent *ContributeParent `json:"parent"`
}

type ContributeOriginalNode struct {
	ID      string         `json:"id"`
	Name    string         `json:"name"`
	Content string         `json:"content"`
	Meta    ContributeMeta `json:"meta"`
	// Version: draft version, to send as base_version with the approval
	Version string `json:"version"`
}

type ContributeParent struct {
	ID string `json:"id"`
	// Name, NavID: "" when Deleted
	Name    string `json:"name"`
	NavID   string `json:"nav_id"`
	Deleted bool   `json:"deleted"`
}

type ContributeAuditReq struct {
	KbID   string                  `json:"kb_id" validate:"required"`
	ID     string                  `json:"id" validate:"required"`
	Status consts.ContributeStatus `json:"status" validate:"required,oneof=approved rejected"`
	// AuditReason: optional reason of a rejection, at most 500 characters
	AuditReason string `json:"audit_reason" validate:"max=500"`
	// ParentID, NavID: where an approved new document goes: a folder, or the
	// top level of a nav when ParentID is empty
	ParentID string `json:"parent_id"`
	NavID    string `json:"nav_id"`
	// ContentVersion: content_version of the submission the reviewer was
	// shown (required to approve); refused when it is not the stored one
	ContentVersion string `json:"content_version"`
	// BaseVersion: original_node.version of the draft the reviewer was shown
	// (required to approve a change); refused with code 40009 when the draft
	// changed since
	BaseVersion string `json:"base_version"`
	// Overwrite: the reviewer saw the conflict and replaces the current draft
	Overwrite bool `json:"overwrite"`
}

type ContributeAuditResp struct {
	// NodeID: the document whose draft was written, "" for a rejection
	NodeID string `json:"node_id"`
}
