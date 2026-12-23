package pg

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/samber/lo"
	"gorm.io/gorm"

	"github.com/chaitin/panda-wiki/domain"
)

// latestReleaseTx is the newest release of kbID (the live one) and its
// navs; nil and none when nothing was released yet.
func latestReleaseTx(tx *gorm.DB, kbID string) (*domain.KBRelease, []*domain.NavRelease, error) {
	var releases []*domain.KBRelease
	if err := tx.Where("kb_id = ?", kbID).
		Order("created_at DESC").
		Limit(1).
		Find(&releases).Error; err != nil {
		return nil, nil, err
	}
	if len(releases) == 0 {
		return nil, nil, nil
	}
	var navs []*domain.NavRelease
	if err := tx.Where("release_id = ?", releases[0].ID).
		Order("position ASC").
		Find(&navs).Error; err != nil {
		return nil, nil, err
	}
	return releases[0], navs, nil
}

// kbNavsTx lists the current navs of kbID.
func kbNavsTx(tx *gorm.DB, kbID string) ([]*domain.Nav, error) {
	var navs []*domain.Nav
	err := tx.Where("kb_id = ?", kbID).Order("position ASC").Find(&navs).Error
	return navs, err
}

// checkReleaseNavsTx checks the navs ticked for the next release of kbID
// (not nil) before any of nodeIDs is published: all are navs of the
// knowledge base, and none of the nodes is in a nav that would stay
// unreleased. A *domain.ReleaseNavError says what is wrong.
func checkReleaseNavsTx(tx *gorm.DB, kbID string, ticked, nodeIDs []string) error {
	navs, err := kbNavsTx(tx, kbID)
	if err != nil {
		return err
	}
	names := make(map[string]string, len(navs))
	for _, nav := range navs {
		names[nav.ID] = nav.Name
	}
	for _, id := range ticked {
		if _, ok := names[id]; !ok {
			return &domain.ReleaseNavError{Msg: "勾选的栏目不存在或不属于这个知识库，请刷新后重试"}
		}
	}
	_, prev, err := latestReleaseTx(tx, kbID)
	if err != nil {
		return err
	}
	held := lo.Keys(domain.PlanNavRelease(navs, prev, ticked).Held)
	if len(held) == 0 {
		return nil
	}
	missing := map[string]bool{}
	for _, chunk := range lo.Chunk(lo.Uniq(nodeIDs), mysqlBatchSize) {
		var navIDs []string
		if err := tx.Model(&domain.Node{}).
			Where("kb_id = ?", kbID).
			Where("id IN ?", chunk).
			Where("nav_id IN ?", held).
			Distinct().
			Pluck("nav_id", &navIDs).Error; err != nil {
			return err
		}
		for _, id := range navIDs {
			missing[id] = true
		}
	}
	if len(missing) == 0 {
		return nil
	}
	var required []string
	for _, nav := range navs {
		if missing[nav.ID] {
			required = append(required, "「"+nav.Name+"」")
		}
	}
	return &domain.ReleaseNavError{Msg: fmt.Sprintf("要发布的文档在还没有发布的栏目%s里，栏目必须一起发布，请勾选后重试", strings.Join(required, "、"))}
}

// ChangedSinceRelease tells whether release releaseID of kbID, made once more
// for the same nodeIDs and ticked navs (nil means all, as in PlanNavRelease),
// would publish something that is not on the site: a document edited or moved
// since, or a nav that is new, renamed, moved or deleted. Navs that are not
// ticked do not count.
//
// The navs are compared with those of the live release, which is also how the
// console tells the unreleased ones, and not by time: renaming a nav does not
// wait for a release, which reads the navs some time after it was given its
// created_at (PublishRelease; that may also come from another clock). What
// others have published since is on the site as well.
func (r *KnowledgeBaseRepository) ChangedSinceRelease(ctx context.Context, kbID, releaseID string, nodeIDs, ticked []string) (bool, error) {
	db := r.db.WithContext(ctx)
	for _, chunk := range lo.Chunk(lo.Uniq(nodeIDs), mysqlBatchSize) {
		var n int64
		if err := db.Model(&domain.Node{}).
			Where("kb_id = ? AND id IN ?", kbID, chunk).
			Where("status <> ?", domain.NodeStatusPublished).
			Count(&n).Error; err != nil || n > 0 {
			return n > 0, err
		}
	}
	var n int64
	if err := db.Model(&domain.KBRelease{}).Where("id = ? AND kb_id = ?", releaseID, kbID).Count(&n).Error; err != nil || n == 0 {
		return n == 0, err
	}
	_, live, err := latestReleaseTx(db, kbID)
	if err != nil {
		return false, err
	}
	if len(live) == 0 {
		// a release has no navs as long as no document was ever published
		if err := db.Model(&domain.NodeRelease{}).Where("kb_id = ?", kbID).Limit(1).Count(&n).Error; err != nil || n == 0 {
			return false, err
		}
	}
	navs, err := kbNavsTx(db, kbID)
	if err != nil {
		return false, err
	}
	onSite := lo.KeyBy(live, func(nav *domain.NavRelease) string { return nav.NavID })
	for _, nav := range navs {
		if ticked != nil && !slices.Contains(ticked, nav.ID) {
			continue
		}
		if old := onSite[nav.ID]; old == nil || old.Name != nav.Name || old.Position != nav.Position {
			return true, nil
		}
		delete(onSite, nav.ID)
	}
	// what is left was deleted, or is not ticked
	return lo.SomeBy(lo.Keys(onSite), func(id string) bool {
		return ticked == nil || slices.Contains(ticked, id)
	}), nil
}

// keepReleasedNavs puts the nodes whose nav stays out of the new release
// (plan.Held) back under the nav they have in the previous release, so that
// the site shows them where it does now; navOf (node id -> nav id) is
// changed in place. A nav deleted since then is kept in plan.Navs for them.
// It returns the nodes that are not in the previous release: they stay out
// of the new one like their nav.
func keepReleasedNavs(tx *gorm.DB, plan *domain.NavReleasePlan, navOf map[string]string, prev *domain.KBRelease, prevNavs []*domain.NavRelease) (map[string]bool, error) {
	out := map[string]bool{}
	for id, navID := range navOf {
		if plan.Held[navID] {
			out[id] = true
		}
	}
	if len(out) == 0 || prev == nil {
		return out, nil
	}
	back := map[string]bool{}
	for _, chunk := range lo.Chunk(lo.Keys(out), mysqlBatchSize) {
		var rows []domain.KBReleaseNodeRelease
		if err := tx.Model(&domain.KBReleaseNodeRelease{}).
			Select("node_id, nav_id").
			Where("release_id = ?", prev.ID).
			Where("node_id IN ?", chunk).
			Find(&rows).Error; err != nil {
			return nil, err
		}
		for _, row := range rows {
			delete(out, row.NodeID)
			navOf[row.NodeID] = row.NavID
			back[row.NavID] = true
		}
	}
	for _, nav := range plan.Navs {
		delete(back, nav.NavID)
	}
	for _, nav := range prevNavs {
		if back[nav.NavID] {
			plan.Navs = append(plan.Navs, &domain.NavRelease{NavID: nav.NavID, Name: nav.Name, Position: nav.Position})
		}
	}
	return out, nil
}
