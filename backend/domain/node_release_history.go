package domain

import "time"

// Release history of a document: its published versions (node_releases),
// read by document managers in the admin console. Every publish keeps a
// full copy of the document and nothing deletes them while the document
// exists, so the history is complete; restoring a version only writes the
// draft (NodeRepository.RestoreNodeDraftFromRelease).

// NodeReleaseListLimit: the list returns at most this many newest versions.
const NodeReleaseListLimit = 200

// NodeReleaseListItem is a published version without its body.
type NodeReleaseListItem struct {
	// ID: the version (node_releases.id); pass it to the detail and restore
	ID     string `json:"id"`
	NodeID string `json:"node_id"`
	// Name, Meta: title, and emoji / summary / content type, as published
	Name string   `json:"name"`
	Meta NodeMeta `json:"meta" gorm:"type:jsonb"`
	// EditorID, EditorAccount: last editor of the draft that was published;
	// the account is "" when unknown or the account no longer exists
	EditorID      string `json:"editor_id"`
	EditorAccount string `json:"editor_account"`
	// PublisherID, PublisherAccount: who published it ("" as above)
	PublisherID      string `json:"publisher_id"`
	PublisherAccount string `json:"publisher_account"`
	// CreatorID, CreatorAccount: who created the document ("" as above)
	CreatorID      string `json:"creator_id"`
	CreatorAccount string `json:"creator_account"`
	// ReleaseID, ReleaseName, ReleaseMessage: the knowledge base release
	// that first contained this version (kb_releases id, tag, message); all
	// "" when no release recorded it
	ReleaseID      string `json:"release_id"`
	ReleaseName    string `json:"release_name"`
	ReleaseMessage string `json:"release_message"`
	// UpdatedAt: when this version was published (node_releases.updated_at,
	// which also orders the versions; it is never changed afterwards)
	UpdatedAt time.Time `json:"updated_at"`
}

// NodeReleaseDetail is a published version with its body.
type NodeReleaseDetail struct {
	NodeReleaseListItem
	Content string `json:"content"`
}
