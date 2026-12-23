package pg

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/lib/pq"
	"github.com/samber/lo"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
)

// Writes of the user groups (auth_groups) of one knowledge base. Every
// statement is limited to the knowledge base of the request, so a group,
// member or document of another knowledge base is never read or changed.
//
// Tree changes (create, move, delete) take the knowledge base row lock
// first (lockNodeTreeTx, the same lock as document tree changes): under
// READ COMMITTED "X under Y" and "Y under X" could otherwise both pass their
// cycle check. Member changes lock the group row and rewrite auth_ids from
// the locked value, so concurrent additions are all kept. Changes that may
// add members (create, member changes) also take the knowledge base lock
// first, as DeleteAuth does: their member check then cannot pass on an
// identity whose delete is not yet committed (see DeleteAuth).

const authGroupPositionGap = 1000.0

// ListKBAuthGroups returns the groups of kbID ordered by position, then id.
func (r *AuthRepo) ListKBAuthGroups(ctx context.Context, kbID string) ([]domain.AuthGroup, error) {
	var groups []domain.AuthGroup
	if err := r.db.WithContext(ctx).Model(&domain.AuthGroup{}).
		Where("kb_id = ?", kbID).
		Order("position, id").
		Find(&groups).Error; err != nil {
		return nil, err
	}
	return groups, nil
}

// GetKBAuthGroup returns group id of kbID, or gorm.ErrRecordNotFound.
func (r *AuthRepo) GetKBAuthGroup(ctx context.Context, kbID string, id uint) (*domain.AuthGroup, error) {
	var g domain.AuthGroup
	if err := r.db.WithContext(ctx).Where("kb_id = ? AND id = ?", kbID, id).First(&g).Error; err != nil {
		return nil, err
	}
	return &g, nil
}

// GetKBAuthsByIDs returns the visitor identities among ids that belong to
// kbID, in id order.
func (r *AuthRepo) GetKBAuthsByIDs(ctx context.Context, kbID string, ids []uint) ([]domain.Auth, error) {
	out := make([]domain.Auth, 0, len(ids))
	for _, chunk := range lo.Chunk(lo.Uniq(ids), mysqlBatchSize) {
		var auths []domain.Auth
		if err := r.db.WithContext(ctx).Where("kb_id = ? AND id IN ?", kbID, chunk).Order("id").Find(&auths).Error; err != nil {
			return nil, err
		}
		out = append(out, auths...)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// GetKBBotAuthTypes returns the bot, widget and API identities of kbID
// (consts.BotSourceTypes): auths.id -> source type.
func (r *AuthRepo) GetKBBotAuthTypes(ctx context.Context, kbID string) (map[uint]consts.SourceType, error) {
	var auths []domain.Auth
	if err := r.db.WithContext(ctx).Select("id", "source_type").
		Where("kb_id = ? AND source_type IN ?", kbID, consts.BotSourceTypes).
		Find(&auths).Error; err != nil {
		return nil, err
	}
	out := make(map[uint]consts.SourceType, len(auths))
	for _, a := range auths {
		out[a.ID] = a.SourceType
	}
	return out, nil
}

// CountAuthGroupNodes returns the number of documents and folders of kbID
// with a grant to group id.
func (r *AuthRepo) CountAuthGroupNodes(ctx context.Context, kbID string, id uint) (int64, error) {
	var n int64
	err := r.db.WithContext(ctx).Model(&domain.NodeAuthGroup{}).
		Joins(nodeGroupSameKBJoin).
		Where("nodes.kb_id = ? AND node_auth_groups.auth_group_id = ?", kbID, id).
		Distinct("node_auth_groups.node_id").
		Count(&n).Error
	return n, err
}

// authsInKBTx returns domain.ErrInvalidAuthMember unless every id is a
// visitor identity of kbID.
func authsInKBTx(tx *gorm.DB, kbID string, ids []uint) error {
	want := lo.Uniq(ids)
	var n int64
	for _, chunk := range lo.Chunk(want, mysqlBatchSize) {
		var c int64
		if err := tx.Model(&domain.Auth{}).Where("kb_id = ? AND id IN ?", kbID, chunk).Count(&c).Error; err != nil {
			return err
		}
		n += c
	}
	if n != int64(len(want)) {
		return domain.ErrInvalidAuthMember
	}
	return nil
}

func toAuthIDArray(ids []uint) pq.Int64Array {
	out := make(pq.Int64Array, 0, len(ids))
	for _, id := range lo.Uniq(ids) {
		out = append(out, int64(id))
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// manualParentTx returns domain.ErrInvalidAuthGroupParent unless parentID
// is 0 or a group of kbID, and domain.ErrAuthGroupSynced when it is synced.
func manualParentTx(tx *gorm.DB, kbID string, parentID uint) error {
	if parentID == 0 {
		return nil
	}
	var p domain.AuthGroup
	if err := tx.Where("kb_id = ? AND id = ?", kbID, parentID).First(&p).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return domain.ErrInvalidAuthGroupParent
		}
		return err
	}
	if p.IsSynced() {
		return domain.ErrAuthGroupSynced
	}
	return nil
}

// whereGroupParent keeps the groups directly under parentID (0: top level).
func whereGroupParent(q *gorm.DB, parentID uint) *gorm.DB {
	if parentID == 0 {
		return q.Where("(parent_id IS NULL OR parent_id = 0)")
	}
	return q.Where("parent_id = ?", parentID)
}

func groupParentPtr(parentID uint) *uint {
	if parentID == 0 {
		return nil
	}
	return &parentID
}

// CreateAuthGroup creates a manual group of kbID under parentID (0: top
// level), last among its siblings, with the direct members authIDs.
func (r *AuthRepo) CreateAuthGroup(ctx context.Context, kbID, name string, parentID uint, authIDs []uint) (*domain.AuthGroup, error) {
	if len(lo.Uniq(authIDs)) > domain.MaxAuthGroupMembers {
		return nil, domain.ErrAuthGroupTooManyMembers
	}
	var g *domain.AuthGroup
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockNodeTreeTx(tx, kbID); err != nil {
			return err
		}
		if err := manualParentTx(tx, kbID, parentID); err != nil {
			return err
		}
		if err := authsInKBTx(tx, kbID, authIDs); err != nil {
			return err
		}
		var maxPos float64
		if err := whereGroupParent(tx.Model(&domain.AuthGroup{}).Where("kb_id = ?", kbID), parentID).
			Select("COALESCE(MAX(position), 0)").Scan(&maxPos).Error; err != nil {
			return err
		}
		now := time.Now()
		g = &domain.AuthGroup{
			KbID:      kbID,
			Name:      name,
			ParentID:  groupParentPtr(parentID),
			Position:  maxPos + authGroupPositionGap,
			AuthIDs:   toAuthIDArray(authIDs),
			CreatedAt: now,
			UpdatedAt: now,
		}
		return tx.Create(g).Error
	})
	if err != nil {
		return nil, err
	}
	return g, nil
}

// AuthGroupMemberChange is a change of the direct members of a group:
// Replace (when not nil) is the new list; otherwise Add and Remove are
// applied to the current members.
type AuthGroupMemberChange struct {
	Replace *[]uint
	Add     []uint
	Remove  []uint
}

func (c AuthGroupMemberChange) empty() bool {
	return c.Replace == nil && len(c.Add) == 0 && len(c.Remove) == 0
}

// UpdateAuthGroup renames group id of kbID (name "" keeps the name) and
// changes its members. Synced groups are refused with
// domain.ErrAuthGroupSynced. The members are rewritten from the locked row,
// so a concurrent change of other members is kept. A member change takes
// the knowledge base lock first (before the group row, the order every
// lock holder uses), so it serializes with DeleteAuth; a rename does not.
func (r *AuthRepo) UpdateAuthGroup(ctx context.Context, kbID string, id uint, name string, members AuthGroupMemberChange) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if !members.empty() {
			if err := lockNodeTreeTx(tx, kbID); err != nil {
				return err
			}
		}
		var g domain.AuthGroup
		if err := tx.Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).
			Where("kb_id = ? AND id = ?", kbID, id).First(&g).Error; err != nil {
			return err
		}
		if g.IsSynced() {
			return domain.ErrAuthGroupSynced
		}
		updates := map[string]any{"updated_at": time.Now()}
		if name != "" {
			updates["name"] = name
		}
		if !members.empty() {
			current := make([]uint, 0, len(g.AuthIDs))
			for _, a := range g.AuthIDs {
				current = append(current, uint(a))
			}
			var next []uint
			var added []uint
			if members.Replace != nil {
				next = lo.Uniq(*members.Replace)
				added = lo.Without(next, current...)
			} else {
				remove := lo.SliceToMap(members.Remove, func(id uint) (uint, struct{}) { return id, struct{}{} })
				for _, a := range current {
					if _, ok := remove[a]; !ok {
						next = append(next, a)
					}
				}
				added = lo.Without(lo.Uniq(members.Add), current...)
				next = append(next, added...)
			}
			// only the new members are checked: a member of the knowledge
			// base whose identity was deleted since can still be removed
			if err := authsInKBTx(tx, kbID, added); err != nil {
				return err
			}
			if len(lo.Uniq(next)) > domain.MaxAuthGroupMembers {
				return domain.ErrAuthGroupTooManyMembers
			}
			updates["auth_ids"] = toAuthIDArray(next)
		}
		return tx.Model(&domain.AuthGroup{}).Where("kb_id = ? AND id = ?", kbID, id).Updates(updates).Error
	})
}

// MoveAuthGroup puts manual group id of kbID under parentID (0: top level)
// between prevID and nextID (0: that end of the siblings). The parent must
// be a manual group that is not id or one of its sub-groups; prevID and
// nextID must be groups under the new parent.
func (r *AuthRepo) MoveAuthGroup(ctx context.Context, kbID string, id, parentID, prevID, nextID uint) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockNodeTreeTx(tx, kbID); err != nil {
			return err
		}
		groups := []domain.AuthGroup{}
		if err := tx.Where("kb_id = ?", kbID).Find(&groups).Error; err != nil {
			return err
		}
		byID := lo.SliceToMap(groups, func(g domain.AuthGroup) (uint, domain.AuthGroup) { return g.ID, g })
		g, ok := byID[id]
		if !ok {
			return gorm.ErrRecordNotFound
		}
		if g.IsSynced() {
			return domain.ErrAuthGroupSynced
		}
		if parentID != 0 {
			p, ok := byID[parentID]
			if !ok {
				return domain.ErrInvalidAuthGroupParent
			}
			if p.IsSynced() {
				return domain.ErrAuthGroupSynced
			}
			// the new parent must not be the group or below it: walk up
			// from the parent (seen also ends a loop in stored data)
			seen := map[uint]bool{}
			for cur := parentID; cur != 0 && !seen[cur]; {
				if cur == id {
					return domain.ErrInvalidAuthGroupParent
				}
				seen[cur] = true
				c, ok := byID[cur]
				if !ok || c.ParentID == nil {
					break
				}
				cur = *c.ParentID
			}
		}
		siblingOf := func(sid uint) (domain.AuthGroup, error) {
			s, ok := byID[sid]
			if !ok || sid == id {
				return s, domain.ErrInvalidAuthGroupSibling
			}
			sp := uint(0)
			if s.ParentID != nil {
				sp = *s.ParentID
			}
			if sp != parentID {
				return s, domain.ErrInvalidAuthGroupSibling
			}
			return s, nil
		}
		// siblings in their order, without the moved group
		var siblings []domain.AuthGroup
		for _, s := range groups {
			sp := uint(0)
			if s.ParentID != nil {
				sp = *s.ParentID
			}
			if sp == parentID && s.ID != id {
				siblings = append(siblings, s)
			}
		}
		sort.Slice(siblings, func(i, j int) bool {
			if siblings[i].Position != siblings[j].Position {
				return siblings[i].Position < siblings[j].Position
			}
			return siblings[i].ID < siblings[j].ID
		})
		// the index in siblings the group goes to
		at := len(siblings)
		switch {
		case prevID != 0:
			if _, err := siblingOf(prevID); err != nil {
				return err
			}
			at = lo.IndexOf(lo.Map(siblings, func(s domain.AuthGroup, _ int) uint { return s.ID }), prevID) + 1
		case nextID != 0:
			if _, err := siblingOf(nextID); err != nil {
				return err
			}
			at = lo.IndexOf(lo.Map(siblings, func(s domain.AuthGroup, _ int) uint { return s.ID }), nextID)
		}
		lower := 0.0
		if at > 0 {
			lower = siblings[at-1].Position
		}
		var pos float64
		if at < len(siblings) {
			upper := siblings[at].Position
			pos = lower + (upper-lower)/2
			if upper-lower < 1e-6 {
				// no room: renumber the siblings with the group in place
				ordered := append(append(append([]domain.AuthGroup{}, siblings[:at]...), g), siblings[at:]...)
				for i, s := range ordered {
					p := float64(i+1) * authGroupPositionGap
					if s.ID == id {
						pos = p
						continue
					}
					if err := tx.Model(&domain.AuthGroup{}).Where("kb_id = ? AND id = ?", kbID, s.ID).
						Update("position", p).Error; err != nil {
						return err
					}
				}
			}
		} else {
			pos = lower + authGroupPositionGap
		}
		return tx.Model(&domain.AuthGroup{}).Where("kb_id = ? AND id = ?", kbID, id).
			Updates(map[string]any{"parent_id": groupParentPtr(parentID), "position": pos, "updated_at": time.Now()}).Error
	})
}

// DeleteAuthGroup deletes group id of kbID and its document grants. It
// returns the ids of the documents and folders that had a grant. Groups
// with sub-groups are refused with domain.ErrAuthGroupHasChildren, synced
// groups with domain.ErrAuthGroupSynced.
func (r *AuthRepo) DeleteAuthGroup(ctx context.Context, kbID string, id uint) ([]string, error) {
	var nodeIDs []string
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockNodeTreeTx(tx, kbID); err != nil {
			return err
		}
		var g domain.AuthGroup
		if err := tx.Where("kb_id = ? AND id = ?", kbID, id).First(&g).Error; err != nil {
			return err
		}
		if g.IsSynced() {
			return domain.ErrAuthGroupSynced
		}
		var children int64
		if err := tx.Model(&domain.AuthGroup{}).Where("kb_id = ? AND parent_id = ?", kbID, id).Count(&children).Error; err != nil {
			return err
		}
		if children > 0 {
			return domain.ErrAuthGroupHasChildren
		}
		if err := tx.Model(&domain.NodeAuthGroup{}).
			Joins(nodeGroupSameKBJoin).
			Where("nodes.kb_id = ? AND node_auth_groups.auth_group_id = ?", kbID, id).
			Distinct("node_auth_groups.node_id").
			Pluck("node_auth_groups.node_id", &nodeIDs).Error; err != nil {
			return err
		}
		// every grant of the group goes, also rows left by deleted
		// documents: MySQL 5.7 can hand the highest id out again after a
		// restart, and a new group must not inherit old grants
		// (nodeGroupSameKBJoin only guards against other knowledge bases)
		if err := tx.Where("auth_group_id = ?", id).Delete(&domain.NodeAuthGroup{}).Error; err != nil {
			return fmt.Errorf("delete group grants: %w", err)
		}
		return tx.Where("kb_id = ? AND id = ?", kbID, id).Delete(&domain.AuthGroup{}).Error
	})
	if err != nil {
		return nil, err
	}
	return nodeIDs, nil
}
