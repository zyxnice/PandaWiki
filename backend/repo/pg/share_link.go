package pg

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/store/pg"
)

// ShareLinkRepo stores external share links, the switch of each knowledge
// base, the visits and what was done to the links (share_links,
// share_link_settings, share_link_visits, share_link_audits). Nothing is
// cached.
type ShareLinkRepo struct {
	db     *pg.DB
	logger *log.Logger
}

func NewShareLinkRepo(db *pg.DB, logger *log.Logger) *ShareLinkRepo {
	return &ShareLinkRepo{db: db, logger: logger.WithModule("repo.pg.share_link")}
}

// ShareLinkAuthRow is a link with what deciding on a request needs, read in
// one query.
type ShareLinkAuthRow struct {
	domain.ShareLink
	// Enabled: the switch of the knowledge base
	Enabled bool
	// Access: front-end settings of the knowledge base; nil once it was
	// deleted
	Access *domain.AccessSettings
}

// GetAuthRow returns the link whose token hash is tokenHash, nil when there
// is none.
func (r *ShareLinkRepo) GetAuthRow(ctx context.Context, tokenHash string) (*ShareLinkAuthRow, error) {
	return r.authRow(ctx, "l.token_hash = ?", tokenHash)
}

// GetAuthRowByID is GetAuthRow by the link id (session cookies).
func (r *ShareLinkRepo) GetAuthRowByID(ctx context.Context, id string) (*ShareLinkAuthRow, error) {
	return r.authRow(ctx, "l.id = ?", id)
}

func (r *ShareLinkRepo) authRow(ctx context.Context, where string, arg any) (*ShareLinkAuthRow, error) {
	var rows []struct {
		domain.ShareLink
		Enabled   *bool                  `gorm:"column:enabled"`
		FoundKBID *string                `gorm:"column:found_kb_id"`
		Access    *domain.AccessSettings `gorm:"column:access_settings"`
	}
	err := pg.HideParams(r.db.WithContext(ctx)).Table("share_links AS l").
		Select("l.*, s.enabled, kb.id AS found_kb_id, kb.access_settings").
		Joins("LEFT JOIN knowledge_bases kb ON kb.id = l.kb_id").
		Joins("LEFT JOIN share_link_settings s ON s.kb_id = l.kb_id").
		Where(where, arg).
		Limit(1).Find(&rows).Error // not Scan, see HideParams
	if err != nil {
		return nil, fmt.Errorf("get share link: %w", err)
	}
	if len(rows) == 0 {
		return nil, nil
	}
	row := rows[0]
	out := &ShareLinkAuthRow{ShareLink: row.ShareLink, Enabled: row.Enabled != nil && *row.Enabled}
	if row.FoundKBID != nil {
		out.Access = row.Access
		if out.Access == nil {
			out.Access = &domain.AccessSettings{}
		}
	}
	return out, nil
}

// Enabled reports whether kbID allows share links (no row = no).
func (r *ShareLinkRepo) Enabled(ctx context.Context, kbID string) (bool, error) {
	var on []bool
	if err := r.db.WithContext(ctx).Model(&domain.ShareLinkSetting{}).Where("kb_id = ?", kbID).Limit(1).
		Pluck("enabled", &on).Error; err != nil {
		return false, fmt.Errorf("get share link setting: %w", err)
	}
	return len(on) > 0 && on[0], nil
}

// SetEnabled switches kbID on or off; gorm.ErrRecordNotFound when there is no
// such knowledge base.
func (r *ShareLinkRepo) SetEnabled(ctx context.Context, kbID string, enabled bool, by string, now time.Time) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// a deletion at the same time must not leave a setting behind
		if err := lockNodeTreeTx(tx, kbID); err != nil {
			return err
		}
		return tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "kb_id"}},
			DoUpdates: clause.AssignmentColumns([]string{"enabled", "updated_by", "updated_at"}),
		}).Create(&domain.ShareLinkSetting{KBID: kbID, Enabled: enabled, UpdatedBy: by, UpdatedAt: now}).Error
	})
}

// Create inserts l and what records its creation, unless its knowledge base
// has limit links already (domain.ErrShareLinkLimit). The knowledge base is
// locked while counting, so concurrent creations cannot exceed the limit,
// and a deletion of the knowledge base removes what was created before it.
func (r *ShareLinkRepo) Create(ctx context.Context, l *domain.ShareLink, audit *domain.ShareLinkAudit, limit int) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockNodeTreeTx(tx, l.KBID); err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return domain.ErrShareLinkKBNotFound
			}
			return fmt.Errorf("lock knowledge base: %w", err)
		}
		var n int64
		if err := tx.Model(&domain.ShareLink{}).Where("kb_id = ?", l.KBID).Count(&n).Error; err != nil {
			return fmt.Errorf("count share links: %w", err)
		}
		if n >= int64(limit) {
			return domain.ErrShareLinkLimit
		}
		if err := pg.HideParams(tx).Create(l).Error; err != nil {
			return fmt.Errorf("create share link: %w", err)
		}
		return tx.Create(audit).Error
	})
}

// Get returns link id of kbID, nil when there is none.
func (r *ShareLinkRepo) Get(ctx context.Context, kbID, id string) (*domain.ShareLink, error) {
	var links []*domain.ShareLink
	if err := r.db.WithContext(ctx).Where("kb_id = ? AND id = ?", kbID, id).Limit(1).Find(&links).Error; err != nil {
		return nil, fmt.Errorf("get share link: %w", err)
	}
	if len(links) == 0 {
		return nil, nil
	}
	return links[0], nil
}

// List returns every link of kbID ("" = of every knowledge base), newest
// first.
func (r *ShareLinkRepo) List(ctx context.Context, kbID string) ([]*domain.ShareLink, error) {
	links := []*domain.ShareLink{}
	q := r.db.WithContext(ctx).Model(&domain.ShareLink{})
	if kbID != "" {
		q = q.Where("kb_id = ?", kbID)
	}
	if err := q.Order("created_at DESC").Order("id").Find(&links).Error; err != nil {
		return nil, fmt.Errorf("list share links: %w", err)
	}
	return links, nil
}

// Update applies updates to link id of kbID and records audit, in one
// transaction. Only when the link is still as it was read (session version
// and updated_at): false (nothing written) when it changed meanwhile or the
// link is gone.
func (r *ShareLinkRepo) Update(ctx context.Context, kbID, id string, version int64, updatedAt time.Time, updates map[string]any, audit *domain.ShareLinkAudit) (bool, error) {
	done := false
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		res := pg.HideParams(tx).Model(&domain.ShareLink{}).
			Where("kb_id = ? AND id = ? AND session_version = ? AND updated_at = ?", kbID, id, version, updatedAt).Updates(updates)
		if res.Error != nil {
			return fmt.Errorf("update share link: %w", res.Error)
		}
		if res.RowsAffected == 0 {
			return nil
		}
		done = true
		return tx.Create(audit).Error
	})
	return done, err
}

// Disable disables link id of kbID and records audit, in one transaction:
// whatever was saved on it meanwhile (a new expiry), only not when it is
// disabled already. Its sessions end with the session version, so a change
// read before cannot be saved after it (Update checks the version). false
// when it was disabled already or is gone.
func (r *ShareLinkRepo) Disable(ctx context.Context, kbID, id, by string, now time.Time, audit *domain.ShareLinkAudit) (bool, error) {
	done := false
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		res := tx.Model(&domain.ShareLink{}).Where("kb_id = ? AND id = ? AND disabled_at IS NULL", kbID, id).
			Updates(map[string]any{"session_version": gorm.Expr("session_version + 1"), "disabled_at": now, "disabled_by": by, "updated_by": by, "updated_at": now})
		if res.Error != nil {
			return fmt.Errorf("disable share link: %w", res.Error)
		}
		if res.RowsAffected == 0 {
			return nil
		}
		done = true
		return tx.Create(audit).Error
	})
	return done, err
}

// Delete removes link id of kbID and records audit; false when it was gone.
// Its visits go with it.
func (r *ShareLinkRepo) Delete(ctx context.Context, kbID, id string, audit *domain.ShareLinkAudit) (bool, error) {
	done := false
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		res := tx.Where("kb_id = ? AND id = ?", kbID, id).Delete(&domain.ShareLink{})
		if res.Error != nil {
			return fmt.Errorf("delete share link: %w", res.Error)
		}
		if res.RowsAffected == 0 {
			return nil
		}
		done = true
		if err := tx.Where("link_id = ?", id).Delete(&domain.ShareLinkVisit{}).Error; err != nil {
			return fmt.Errorf("delete share link visits: %w", err)
		}
		return tx.Create(audit).Error
	})
	return done, err
}

// ShareLinkCounts is what a batch of visits adds to a link.
type ShareLinkCounts struct {
	Views     int64
	Failures  int64
	LastVisit time.Time
}

// RecordVisits inserts visits and adds counts to the links, in one
// transaction. The visits of links deleted meanwhile (with their knowledge
// base or on their own) are dropped, addresses included: the links still
// there are locked first, so a deletion either went before (they are not
// found) or waits and then deletes the visits written here as well.
func (r *ShareLinkRepo) RecordVisits(ctx context.Context, visits []*domain.ShareLinkVisit, counts map[string]ShareLinkCounts) error {
	ids := make([]string, 0, len(counts))
	for id := range counts {
		ids = append(ids, id)
	}
	sort.Strings(ids) // one order of locks for every writer
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var alive []string
		if err := tx.Model(&domain.ShareLink{}).Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id IN ?", ids).Order("id").Pluck("id", &alive).Error; err != nil {
			return fmt.Errorf("lock share links: %w", err)
		}
		there := make(map[string]bool, len(alive))
		for _, id := range alive {
			there[id] = true
		}
		kept := make([]*domain.ShareLinkVisit, 0, len(visits))
		for _, v := range visits {
			if there[v.LinkID] {
				kept = append(kept, v)
			}
		}
		if len(kept) > 0 {
			if err := tx.CreateInBatches(kept, 200).Error; err != nil {
				return fmt.Errorf("insert share link visits: %w", err)
			}
		}
		for _, id := range alive {
			c := counts[id]
			updates := map[string]any{
				"visit_count":       gorm.Expr("visit_count + ?", c.Views),
				"password_failures": gorm.Expr("password_failures + ?", c.Failures),
			}
			if c.Views > 0 {
				// MySQL's GREATEST is NULL when one of them is
				updates["last_visited_at"] = gorm.Expr("GREATEST(COALESCE(last_visited_at, ?), ?)", c.LastVisit, c.LastVisit)
			}
			if err := tx.Model(&domain.ShareLink{}).Where("id = ?", id).UpdateColumns(updates).Error; err != nil {
				return fmt.Errorf("count share link visits: %w", err)
			}
		}
		return nil
	})
}

// ListVisits returns one page of the visits of link id of kbID, newest
// first, and how many there are.
func (r *ShareLinkRepo) ListVisits(ctx context.Context, kbID, id string, p domain.Pager) ([]*domain.ShareLinkVisit, int64, error) {
	visits := []*domain.ShareLinkVisit{}
	q := r.db.WithContext(ctx).Model(&domain.ShareLinkVisit{}).Where("link_id = ? AND kb_id = ?", id, kbID).Session(&gorm.Session{})
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, fmt.Errorf("count share link visits: %w", err)
	}
	if err := q.Order("created_at DESC").Order("id DESC").Offset(p.Offset()).Limit(p.Limit()).Find(&visits).Error; err != nil {
		return nil, 0, fmt.Errorf("list share link visits: %w", err)
	}
	return visits, total, nil
}

// DeleteVisitsBefore deletes up to batch visits made before before, the
// oldest first, and returns how many it deleted.
func (r *ShareLinkRepo) DeleteVisitsBefore(ctx context.Context, before time.Time, batch int) (int64, error) {
	var ids []int64
	if err := r.db.WithContext(ctx).Model(&domain.ShareLinkVisit{}).Where("created_at < ?", before).
		Order("created_at").Limit(batch).Pluck("id", &ids).Error; err != nil {
		return 0, fmt.Errorf("find old share link visits: %w", err)
	}
	if len(ids) == 0 {
		return 0, nil
	}
	res := r.db.WithContext(ctx).Where("id IN ?", ids).Delete(&domain.ShareLinkVisit{})
	if res.Error != nil {
		return 0, fmt.Errorf("delete old share link visits: %w", res.Error)
	}
	return res.RowsAffected, nil
}

// ListAudits returns one page of what was done to the links of kbID (of
// link linkID only, unless ""), newest first, and how many there are.
func (r *ShareLinkRepo) ListAudits(ctx context.Context, kbID, linkID string, p domain.Pager) ([]*domain.ShareLinkAudit, int64, error) {
	audits := []*domain.ShareLinkAudit{}
	q := r.db.WithContext(ctx).Model(&domain.ShareLinkAudit{}).Where("kb_id = ?", kbID)
	if linkID != "" {
		q = q.Where("link_id = ?", linkID)
	}
	q = q.Session(&gorm.Session{})
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, fmt.Errorf("count share link audits: %w", err)
	}
	if err := q.Order("created_at DESC").Order("id").Offset(p.Offset()).Limit(p.Limit()).Find(&audits).Error; err != nil {
		return nil, 0, fmt.Errorf("list share link audits: %w", err)
	}
	return audits, total, nil
}

// ShareTreeNode is a node of the latest release of a knowledge base as share
// links need it: its parent and name in the release, the live parent, order
// and permissions. Nodes deleted since are not in it.
type ShareTreeNode struct {
	ID       string
	ParentID string
	// LiveParentID: the parent as it is now ("" at the top), which differs
	// from ParentID when the node was moved since the release
	LiveParentID string
	// VersionID: the node_releases id of the version in the release (""
	// for the folders of GetLiveNodes)
	VersionID   string
	Name        string
	Type        domain.NodeType
	Emoji       string
	NavID       string
	Position    float64
	Permissions domain.NodePermissions
}

// GetShareTree returns the id of the latest release of kbID ("" when nothing
// was published) and its nodes.
func (r *ShareLinkRepo) GetShareTree(ctx context.Context, kbID string) (string, []*ShareTreeNode, error) {
	var releases []domain.KBRelease
	if err := r.db.WithContext(ctx).Model(&domain.KBRelease{}).Where("kb_id = ?", kbID).
		Order("created_at DESC").Limit(1).Find(&releases).Error; err != nil {
		return "", nil, fmt.Errorf("get latest release: %w", err)
	}
	if len(releases) == 0 {
		return "", nil, nil
	}
	nodes := []*ShareTreeNode{}
	if err := r.db.WithContext(ctx).
		Model(&domain.KBReleaseNodeRelease{}).
		Joins("JOIN node_releases ON node_releases.id = kb_release_node_releases.node_release_id").
		Joins("JOIN nodes ON nodes.id = kb_release_node_releases.node_id AND nodes.kb_id = kb_release_node_releases.kb_id").
		Where("kb_release_node_releases.kb_id = ?", kbID).
		Where("kb_release_node_releases.release_id = ?", releases[0].ID).
		Select("node_releases.node_id AS id, node_releases.parent_id, node_releases.name, node_releases.type, " +
			r.db.JSONText("node_releases.meta", "emoji") + " AS emoji, kb_release_node_releases.nav_id, kb_release_node_releases.node_release_id AS version_id, nodes.parent_id AS live_parent_id, nodes.position, nodes.permissions").
		Find(&nodes).Error; err != nil {
		return "", nil, fmt.Errorf("get released tree: %w", err)
	}
	return releases[0].ID, nodes, nil
}

// GetLiveNodes returns the nodes ids of kbID as they are now (id, parent,
// type and permissions only; ParentID and LiveParentID both the parent now):
// the folders above a released node, in the release or now, that are not in
// the release. Missing ids are left out.
func (r *ShareLinkRepo) GetLiveNodes(ctx context.Context, kbID string, ids []string) ([]*ShareTreeNode, error) {
	nodes := []*ShareTreeNode{}
	if len(ids) == 0 {
		return nodes, nil
	}
	if err := r.db.WithContext(ctx).Model(&domain.Node{}).Where("kb_id = ? AND id IN ?", kbID, ids).
		Select("id, parent_id, parent_id AS live_parent_id, type, permissions").Find(&nodes).Error; err != nil {
		return nil, fmt.Errorf("get live nodes: %w", err)
	}
	return nodes, nil
}

// GetFirstReleases returns, for the versions of nodes (VersionID, of
// GetShareTree) of kbID, the release that first had each (the one it was
// published in), by version id. Versions in no release are left out.
// Releases and their versions are never changed afterwards, so the answer
// for a version never changes.
func (r *ShareLinkRepo) GetFirstReleases(ctx context.Context, kbID string, nodes []*ShareTreeNode) (map[string]string, error) {
	first := map[string]string{}
	if len(nodes) == 0 {
		return first, nil
	}
	nodeIDs, versionIDs := make([]string, len(nodes)), make([]string, len(nodes))
	for i, n := range nodes {
		nodeIDs[i], versionIDs[i] = n.ID, n.VersionID
	}
	var rows []struct {
		VersionID string
		ReleaseID string
	}
	if err := r.db.WithContext(ctx).Model(&domain.KBReleaseNodeRelease{}).
		Joins("JOIN kb_releases ON kb_releases.id = kb_release_node_releases.release_id").
		// node_id has an index, node_release_id alone not
		Where("kb_release_node_releases.node_id IN ? AND kb_release_node_releases.kb_id = ? AND kb_release_node_releases.node_release_id IN ?", nodeIDs, kbID, versionIDs).
		Order("kb_releases.created_at, kb_releases.id").
		Select("kb_release_node_releases.node_release_id AS version_id, kb_release_node_releases.release_id").
		Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("get first releases: %w", err)
	}
	for _, row := range rows {
		if _, ok := first[row.VersionID]; !ok {
			first[row.VersionID] = row.ReleaseID
		}
	}
	return first, nil
}

// ReleaseParent is the parent of a node in a release ("" at the top), as it
// was published.
type ReleaseParent struct {
	ReleaseID string
	NodeID    string
	ParentID  string
}

// GetReleaseParents returns the parents of nodeIDs in the releases
// releaseIDs of kbID, those of the nodes each release has (every pair of
// them: callers pick the pairs they asked about).
func (r *ShareLinkRepo) GetReleaseParents(ctx context.Context, kbID string, releaseIDs, nodeIDs []string) ([]ReleaseParent, error) {
	rows := []ReleaseParent{}
	if len(releaseIDs) == 0 || len(nodeIDs) == 0 {
		return rows, nil
	}
	if err := r.db.WithContext(ctx).Model(&domain.KBReleaseNodeRelease{}).
		Joins("JOIN node_releases ON node_releases.id = kb_release_node_releases.node_release_id").
		Where("kb_release_node_releases.kb_id = ? AND kb_release_node_releases.release_id IN ? AND kb_release_node_releases.node_id IN ?", kbID, releaseIDs, nodeIDs).
		Select("kb_release_node_releases.release_id, kb_release_node_releases.node_id, node_releases.parent_id").
		Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("get release parents: %w", err)
	}
	return rows, nil
}

// deleteShareLinksTx removes everything about the share links of kbID (the
// knowledge base is being deleted).
func deleteShareLinksTx(tx *gorm.DB, kbID string) error {
	// the links first: RecordVisits locks them, so visits it writes
	// meanwhile are deleted below, or it finds no link and writes none
	for _, m := range []any{&domain.ShareLink{}, &domain.ShareLinkVisit{}, &domain.ShareLinkSetting{}, &domain.ShareLinkAudit{}} {
		if err := tx.Where("kb_id = ?", kbID).Delete(m).Error; err != nil {
			return fmt.Errorf("delete share links of kb: %w", err)
		}
	}
	return nil
}

// CreateAudit records something done outside the transaction of a link
// (the switch of a knowledge base).
func (r *ShareLinkRepo) CreateAudit(ctx context.Context, a *domain.ShareLinkAudit) error {
	return r.db.WithContext(ctx).Create(a).Error
}
