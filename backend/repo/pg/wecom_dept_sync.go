package pg

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/lib/pq"
	"github.com/samber/lo"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/store/pg"
)

// WecomDeptSyncRepo stores the synchronization of the WeCom departments
// into the visitor user groups. It writes synced groups only (sync_id set,
// source_type wecom), never a manual one.
//
// A round writes in several short transactions. Each takes the knowledge
// base row lock first (lockNodeTreeTx) and group rows after it, in id
// order: the order of DeleteAuth, member changes and document permission
// edits, so none of them can deadlock with a round, and an identity deleted
// meanwhile is never put back into a group. Each then checks that the round
// may still write (lockSyncRunTx).
type WecomDeptSyncRepo struct {
	db     *pg.DB
	logger *log.Logger
}

func NewWecomDeptSyncRepo(db *pg.DB, logger *log.Logger) *WecomDeptSyncRepo {
	return &WecomDeptSyncRepo{db: db, logger: logger.WithModule("repo.pg.wecom_dept_sync")}
}

const (
	// identities read per page
	deptSyncIdentityPage = 1000
	// groups created or changed per statement
	deptSyncGroupChunk = 200
	// knowledge bases synchronized per round at most
	deptSyncMaxKBs = 1000
)

// whereSyncedGroup keeps the groups synced from WeCom.
func whereSyncedGroup(q *gorm.DB) *gorm.DB {
	return q.Where("source_type = ? AND sync_id <> ''", consts.SourceTypeWeCom)
}

// GetWecomDeptSync returns the row of kbID, or nil when it was never
// switched on.
func (r *WecomDeptSyncRepo) GetWecomDeptSync(ctx context.Context, kbID string) (*domain.WecomDeptSync, error) {
	return getWecomDeptSync(r.db.WithContext(ctx), kbID)
}

func getWecomDeptSync(db *gorm.DB, kbID string) (*domain.WecomDeptSync, error) {
	var rows []domain.WecomDeptSync
	if err := db.Where("kb_id = ?", kbID).Limit(1).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("get wecom dept sync: %w", err)
	}
	if len(rows) == 0 {
		return nil, nil
	}
	return &rows[0], nil
}

// ListEnabledKBs returns the existing knowledge bases with the
// synchronization on.
func (r *WecomDeptSyncRepo) ListEnabledKBs(ctx context.Context) ([]string, error) {
	var ids []string
	if err := r.db.WithContext(ctx).Model(&domain.WecomDeptSync{}).
		Joins("JOIN knowledge_bases ON knowledge_bases.id = wecom_dept_syncs.kb_id").
		Where("wecom_dept_syncs.enabled = ?", true).
		Order("wecom_dept_syncs.kb_id").
		Limit(deptSyncMaxKBs).
		Pluck("wecom_dept_syncs.kb_id", &ids).Error; err != nil {
		return nil, fmt.Errorf("list enabled wecom dept syncs: %w", err)
	}
	return ids, nil
}

// SetEnabled switches the synchronization of kbID on or off. Switching off
// ends a running round, removes the members of every synced group and marks
// the groups disabled (the document grants stay): nobody keeps access
// through a department nobody updates any more. The next round after
// switching on again restores groups and members. It returns whether the
// switch was the other way before, and the groups it disabled.
func (r *WecomDeptSyncRepo) SetEnabled(ctx context.Context, kbID string, enabled bool, by string) (changed bool, disabled []uint, err error) {
	err = r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockNodeTreeTx(tx, kbID); err != nil {
			return err
		}
		before, err := getWecomDeptSync(tx, kbID)
		if err != nil {
			return err
		}
		changed = enabled != (before != nil && before.Enabled)
		now := time.Now()
		row := domain.WecomDeptSync{KBID: kbID, Enabled: enabled, UpdatedBy: by, CreatedAt: now, UpdatedAt: now}
		update := []string{"enabled", "updated_by", "updated_at"}
		if !enabled {
			// nobody is in a synced group any more: the last round no longer
			// says anything, and the next one has nothing to compare with
			update = append(update, "run_id", "status", "reason", "pending", "last_success_at", "departments", "members", "result")
		}
		if err := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "kb_id"}}, DoUpdates: clause.AssignmentColumns(update)}).
			Create(&row).Error; err != nil {
			return err
		}
		if enabled {
			return nil
		}
		if err := tx.Model(&domain.WecomDeptGroup{}).Where("kb_id = ? AND disabled_at IS NULL", kbID).
			Order("auth_group_id").Pluck("auth_group_id", &disabled).Error; err != nil {
			return err
		}
		if err := whereSyncedGroup(tx.Model(&domain.AuthGroup{}).Where("kb_id = ?", kbID)).
			Updates(map[string]any{"auth_ids": pq.Int64Array{}, "updated_at": now}).Error; err != nil {
			return err
		}
		return tx.Model(&domain.WecomDeptGroup{}).Where("kb_id = ? AND disabled_at IS NULL", kbID).
			Update("disabled_at", now).Error
	})
	if err != nil {
		return false, nil, fmt.Errorf("switch wecom dept sync: %w", err)
	}
	return changed, disabled, nil
}

// StartRun makes runID the round that may write the groups of kbID; false
// when the synchronization is off.
func (r *WecomDeptSyncRepo) StartRun(ctx context.Context, kbID, runID, trigger string, now time.Time) (bool, error) {
	res := r.db.WithContext(ctx).Model(&domain.WecomDeptSync{}).Where("kb_id = ? AND enabled = ?", kbID, true).
		Updates(map[string]any{"run_id": runID, "status": domain.WecomDeptSyncStatusRunning, "reason": "",
			"trigger_type": trigger, "started_at": now, "finished_at": nil, "updated_at": now})
	if res.Error != nil {
		return false, fmt.Errorf("start wecom dept sync: %w", res.Error)
	}
	return res.RowsAffected > 0, nil
}

// ConfirmRun stores what an administrator confirmed (p.Confirmed), before
// round runID writes it; domain.ErrWecomDeptSyncStopped when the round may
// not write any more.
func (r *WecomDeptSyncRepo) ConfirmRun(ctx context.Context, kbID, runID string, p *domain.WecomDeptSyncPending, now time.Time) error {
	res := r.db.WithContext(ctx).Model(&domain.WecomDeptSync{}).Where("kb_id = ? AND run_id = ?", kbID, runID).
		Updates(map[string]any{"pending": p, "updated_at": now})
	if res.Error != nil {
		return fmt.Errorf("confirm wecom dept sync: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return domain.ErrWecomDeptSyncStopped
	}
	return nil
}

// WecomDeptSyncOutcome ends a round.
type WecomDeptSyncOutcome struct {
	Status string
	Reason string
	// Pending: with WecomDeptSyncStatusBlocked, what waits for confirmation
	Pending *domain.WecomDeptSyncPending
	// Departments, Members, Result: with WecomDeptSyncStatusSuccess
	Departments int
	Members     int
	Result      domain.WecomDeptSyncResult
}

// FinishRun stores the outcome of round runID; nothing when another round
// took over or the synchronization was switched off. What was confirmed
// (ConfirmRun) stays until a round is applied or held back again.
func (r *WecomDeptSyncRepo) FinishRun(ctx context.Context, kbID, runID string, o WecomDeptSyncOutcome, now time.Time) error {
	updates := map[string]any{"run_id": "", "status": o.Status, "reason": o.Reason, "pending": nil, "finished_at": now, "updated_at": now}
	if o.Pending != nil {
		updates["pending"] = o.Pending
	} else if o.Status != domain.WecomDeptSyncStatusSuccess {
		// only this round writes the row meanwhile
		s, err := r.GetWecomDeptSync(ctx, kbID)
		if err != nil {
			return err
		}
		if s != nil && s.Pending != nil && s.Pending.Confirmed != nil {
			delete(updates, "pending")
		}
	}
	if o.Status == domain.WecomDeptSyncStatusSuccess {
		updates["last_success_at"] = now
		updates["departments"] = o.Departments
		updates["members"] = o.Members
		updates["result"] = o.Result
	}
	if err := r.db.WithContext(ctx).Model(&domain.WecomDeptSync{}).Where("kb_id = ? AND run_id = ?", kbID, runID).
		Updates(updates).Error; err != nil {
		return fmt.Errorf("finish wecom dept sync: %w", err)
	}
	return nil
}

// lockSyncRunTx takes the knowledge base lock and returns
// domain.ErrWecomDeptSyncStopped unless runID may still write.
func lockSyncRunTx(tx *gorm.DB, kbID, runID string) error {
	if err := lockNodeTreeTx(tx, kbID); err != nil {
		return err
	}
	s, err := getWecomDeptSync(tx, kbID)
	if err != nil {
		return err
	}
	if s == nil || !s.Enabled || s.RunID != runID {
		return domain.ErrWecomDeptSyncStopped
	}
	return nil
}

// WecomSyncedGroup is a synced group with its department.
type WecomSyncedGroup struct {
	ID           uint
	DepartmentID int64
	// ParentID: the parent group (0: top level)
	ParentID uint
	// ParentDepartmentID: the parent WeCom gave last
	ParentDepartmentID int64
	Name               string
	Position           float64
	// AuthIDs: the direct members (auths.id)
	AuthIDs []int64
	// Disabled: the department is gone, see WecomDeptGroup.DisabledAt
	Disabled bool
	// linked: it has a wecom_dept_groups row
	linked bool
}

// ListSyncedGroups returns the synced groups of kbID by id.
func (r *WecomDeptSyncRepo) ListSyncedGroups(ctx context.Context, kbID string) ([]WecomSyncedGroup, error) {
	return listSyncedGroups(r.db.WithContext(ctx), kbID, true)
}

func listSyncedGroups(db *gorm.DB, kbID string, withMembers bool) ([]WecomSyncedGroup, error) {
	cols := []string{"id", "parent_id", "name", "position", "sync_id", "sync_parent_id"}
	if withMembers {
		cols = append(cols, "auth_ids")
	}
	var groups []domain.AuthGroup
	if err := whereSyncedGroup(db.Model(&domain.AuthGroup{}).Select(cols).Where("kb_id = ?", kbID)).
		Order("id").Find(&groups).Error; err != nil {
		return nil, fmt.Errorf("list synced groups: %w", err)
	}
	var links []domain.WecomDeptGroup
	if err := db.Where("kb_id = ?", kbID).Find(&links).Error; err != nil {
		return nil, fmt.Errorf("list department groups: %w", err)
	}
	byGroup := lo.SliceToMap(links, func(l domain.WecomDeptGroup) (uint, domain.WecomDeptGroup) { return l.AuthGroupID, l })
	out := make([]WecomSyncedGroup, 0, len(groups))
	for _, g := range groups {
		dept, err := strconv.ParseInt(g.SyncId, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("group %d: sync id %q is not a department id", g.ID, g.SyncId)
		}
		parentDept, _ := strconv.ParseInt(g.SyncParentId, 10, 64)
		link, linked := byGroup[g.ID]
		sg := WecomSyncedGroup{ID: g.ID, DepartmentID: dept, ParentDepartmentID: parentDept, Name: g.Name, Position: g.Position,
			AuthIDs: g.AuthIDs, Disabled: linked && link.DisabledAt != nil, linked: linked}
		if g.ParentID != nil {
			sg.ParentID = *g.ParentID
		}
		out = append(out, sg)
	}
	return out, nil
}

// WecomIdentity is a visitor identity of a WeCom member.
type WecomIdentity struct {
	ID uint `gorm:"column:id"`
	// UserID: the WeCom userid, lower case (auths.union_id)
	UserID string `gorm:"column:union_id"`
	Name   string `gorm:"column:name"`
}

// ListWecomIdentities returns the WeCom identities of kbID by id, read in
// pages. Only id, userid and name are read.
func (r *WecomDeptSyncRepo) ListWecomIdentities(ctx context.Context, kbID string) ([]WecomIdentity, error) {
	var out []WecomIdentity
	after := uint(0)
	for {
		var page []WecomIdentity
		if err := r.db.WithContext(ctx).Model(&domain.Auth{}).
			Select("id, union_id, "+r.db.JSONText("user_info", "username")+" AS name").
			Where("kb_id = ? AND source_type = ? AND id > ?", kbID, consts.SourceTypeWeCom, after).
			Order("id").Limit(deptSyncIdentityPage).
			Scan(&page).Error; err != nil {
			return nil, fmt.Errorf("list wecom identities: %w", err)
		}
		out = append(out, page...)
		if len(page) < deptSyncIdentityPage {
			return out, nil
		}
		after = page[len(page)-1].ID
	}
}

// WecomMember names a member of the corp.
type WecomMember struct {
	// UserID: lower case, as login stores it
	UserID string
	Name   string
}

// CreateIdentities creates the visitor identities of members (at most
// mysqlBatchSize) who have none in kbID, in one transaction. They have never
// signed in (domain.NeverLoggedIn). An identity a login created meanwhile
// is left as it is: both use the unique key of UpsertKBAuth, so the login
// later finds this row and keeps its id.
func (r *WecomDeptSyncRepo) CreateIdentities(ctx context.Context, kbID, runID string, members []WecomMember) error {
	if len(members) == 0 {
		return nil
	}
	now := time.Now()
	rows := make([]domain.Auth, 0, len(members))
	for _, m := range members {
		rows = append(rows, domain.Auth{KBID: kbID, UnionID: m.UserID, SourceType: consts.SourceTypeWeCom, LastLoginTime: domain.NeverLoggedIn,
			CreatedAt: now, UpdatedAt: now, UserInfo: domain.AuthUserInfo{Username: m.Name}})
	}
	conflict := clause.OnConflict{DoNothing: true}
	if !r.db.IsMySQL() {
		conflict.Columns = []clause.Column{{Name: "kb_id"}, {Name: "union_id"}}
		conflict.TargetWhere = clause.Where{Exprs: []clause.Expression{clause.Expr{SQL: "source_type = 'wecom'"}}}
	}
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockSyncRunTx(tx, kbID, runID); err != nil {
			return err
		}
		return tx.Clauses(conflict).CreateInBatches(&rows, mysqlBatchSize).Error
	})
	if err != nil {
		return fmt.Errorf("create wecom identities: %w", err)
	}
	return nil
}

// RenameIdentity sets the display name of a WeCom identity; the other user
// information a login stored stays.
func (r *WecomDeptSyncRepo) RenameIdentity(ctx context.Context, kbID string, id uint, name string) error {
	if err := r.db.WithContext(ctx).Exec("UPDATE auths SET user_info = "+r.db.JSONSetText(r.db.JSONOrEmpty("user_info"), "username")+
		", updated_at = ? WHERE id = ? AND kb_id = ? AND source_type = ?", name, time.Now(), id, kbID, consts.SourceTypeWeCom).Error; err != nil {
		return fmt.Errorf("rename wecom identity: %w", err)
	}
	return nil
}

// WecomDepartment is a department as its group is to look.
type WecomDepartment struct {
	ID int64
	// GroupParent: the department whose group is the parent, 0 for a
	// top-level group; it comes earlier in the list
	GroupParent int64
	// ParentID: the parent WeCom gave (stored in sync_parent_id)
	ParentID int64
	Name     string
	Position float64
}

// WecomStructureChange is what WriteStructure changed.
type WecomStructureChange struct {
	Created, Renamed, Moved, Disabled, Restored int
	// ChangedGroups: the groups moved, disabled or restored
	ChangedGroups []uint
}

// WriteStructure makes the synced groups of kbID look like departments (all
// of the directory, parents first), in one transaction: groups are found by
// department id, so a renamed or moved department keeps its group and
// grants; missing groups are created without members; the group of a
// department not in the list loses its members and is marked disabled, its
// grants stay; a department that is back gets its group back. The parents
// change together, so no reader sees a loop or a half-moved tree.
func (r *WecomDeptSyncRepo) WriteStructure(ctx context.Context, kbID, runID string, departments []WecomDepartment) (*WecomStructureChange, error) {
	var change *WecomStructureChange
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		change = &WecomStructureChange{}
		if err := lockSyncRunTx(tx, kbID, runID); err != nil {
			return err
		}
		groups, err := listSyncedGroups(tx, kbID, false)
		if err != nil {
			return err
		}
		now := time.Now()
		groupOf := make(map[int64]uint, len(departments))
		current := make(map[int64]WecomSyncedGroup, len(groups))
		for _, g := range groups {
			if _, dup := current[g.DepartmentID]; !dup {
				current[g.DepartmentID] = g
				groupOf[g.DepartmentID] = g.ID
			}
		}
		wanted := make(map[int64]bool, len(departments))
		var missing []WecomDepartment
		for _, d := range departments {
			wanted[d.ID] = true
			if _, ok := current[d.ID]; !ok {
				missing = append(missing, d)
			}
		}
		if change.Created, err = createDepartmentGroupsTx(tx, kbID, missing, groupOf, now); err != nil {
			return err
		}

		// name, parent and place of the existing groups
		var updates []domain.AuthGroup
		var restored, unlinked []int64
		for _, d := range departments {
			g, ok := current[d.ID]
			if !ok {
				continue
			}
			parent := groupOf[d.GroupParent] // 0 for a top-level group
			if g.Name != d.Name {
				change.Renamed++
			}
			if g.ParentID != parent {
				change.Moved++
			}
			switch {
			case !g.linked:
				unlinked = append(unlinked, d.ID)
			case g.Disabled:
				restored = append(restored, d.ID)
			}
			if g.ParentID != parent || g.Disabled {
				change.ChangedGroups = append(change.ChangedGroups, g.ID)
			}
			if g.Name != d.Name || g.ParentID != parent || g.Position != d.Position || g.ParentDepartmentID != d.ParentID {
				u := departmentGroup(kbID, d, parent, now)
				u.ID = g.ID
				updates = append(updates, u)
			}
		}
		for _, chunk := range lo.Chunk(updates, deptSyncGroupChunk) {
			// the rows exist (the knowledge base is locked), so this only
			// updates the listed columns, never the members
			if err := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "id"}},
				DoUpdates: clause.AssignmentColumns([]string{"name", "parent_id", "position", "sync_parent_id", "updated_at"})}).
				Create(&chunk).Error; err != nil {
				return err
			}
		}
		change.Restored = len(restored)
		for _, chunk := range lo.Chunk(restored, mysqlBatchSize) {
			if err := tx.Model(&domain.WecomDeptGroup{}).Where("kb_id = ? AND department_id IN ?", kbID, chunk).
				Update("disabled_at", nil).Error; err != nil {
				return err
			}
		}
		if err := linkDepartmentGroupsTx(tx, kbID, unlinked, groupOf, now); err != nil {
			return err
		}

		// departments that are gone
		var gone []int64
		var goneGroups []uint
		unlinked = nil
		for _, g := range groups {
			if wanted[g.DepartmentID] || g.Disabled {
				continue
			}
			gone = append(gone, g.DepartmentID)
			goneGroups = append(goneGroups, g.ID)
			if !g.linked {
				unlinked = append(unlinked, g.DepartmentID)
			}
		}
		if err := linkDepartmentGroupsTx(tx, kbID, unlinked, groupOf, now); err != nil {
			return err
		}
		change.Disabled = len(gone)
		change.ChangedGroups = append(change.ChangedGroups, goneGroups...)
		for _, chunk := range lo.Chunk(goneGroups, mysqlBatchSize) {
			if err := tx.Model(&domain.AuthGroup{}).Where("kb_id = ? AND id IN ?", kbID, chunk).
				Updates(map[string]any{"auth_ids": pq.Int64Array{}, "updated_at": now}).Error; err != nil {
				return err
			}
		}
		for _, chunk := range lo.Chunk(gone, mysqlBatchSize) {
			if err := tx.Model(&domain.WecomDeptGroup{}).Where("kb_id = ? AND department_id IN ?", kbID, chunk).
				Update("disabled_at", now).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("write department groups: %w", err)
	}
	return change, nil
}

// departmentGroup is the group of department d without members.
func departmentGroup(kbID string, d WecomDepartment, parent uint, now time.Time) domain.AuthGroup {
	return domain.AuthGroup{KbID: kbID, Name: d.Name, ParentID: groupParentPtr(parent), Position: d.Position, AuthIDs: pq.Int64Array{},
		SyncId: strconv.FormatInt(d.ID, 10), SyncParentId: strconv.FormatInt(d.ParentID, 10), SourceType: consts.SourceTypeWeCom,
		CreatedAt: now, UpdatedAt: now}
}

// createDepartmentGroupsTx creates the groups of missing (parents first)
// and adds them to groupOf, one statement per level and chunk.
func createDepartmentGroupsTx(tx *gorm.DB, kbID string, missing []WecomDepartment, groupOf map[int64]uint, now time.Time) (int, error) {
	created := 0
	for len(missing) > 0 {
		// those whose parent has a group already
		var ready, later []WecomDepartment
		for _, d := range missing {
			if _, ok := groupOf[d.GroupParent]; d.GroupParent == 0 || ok {
				ready = append(ready, d)
			} else {
				later = append(later, d)
			}
		}
		if len(ready) == 0 {
			return created, fmt.Errorf("%d departments without a parent group", len(later))
		}
		for _, chunk := range lo.Chunk(ready, deptSyncGroupChunk) {
			rows := lo.Map(chunk, func(d WecomDepartment, _ int) domain.AuthGroup {
				return departmentGroup(kbID, d, groupOf[d.GroupParent], now)
			})
			if err := tx.Create(&rows).Error; err != nil {
				return created, err
			}
			// read the ids back instead of relying on consecutive ones
			ids := lo.Map(chunk, func(d WecomDepartment, _ int) string { return strconv.FormatInt(d.ID, 10) })
			var stored []domain.AuthGroup
			if err := whereSyncedGroup(tx.Model(&domain.AuthGroup{}).Select("id", "sync_id").Where("kb_id = ? AND sync_id IN ?", kbID, ids)).
				Find(&stored).Error; err != nil {
				return created, err
			}
			for _, g := range stored {
				dept, err := strconv.ParseInt(g.SyncId, 10, 64)
				if err != nil {
					return created, err
				}
				groupOf[dept] = g.ID
			}
			if err := linkDepartmentGroupsTx(tx, kbID, lo.Map(chunk, func(d WecomDepartment, _ int) int64 { return d.ID }), groupOf, now); err != nil {
				return created, err
			}
			created += len(chunk)
		}
		missing = later
	}
	return created, nil
}

// linkDepartmentGroupsTx stores which group each department has.
func linkDepartmentGroupsTx(tx *gorm.DB, kbID string, departments []int64, groupOf map[int64]uint, now time.Time) error {
	if len(departments) == 0 {
		return nil
	}
	links := lo.Map(departments, func(id int64, _ int) domain.WecomDeptGroup {
		return domain.WecomDeptGroup{KBID: kbID, DepartmentID: id, AuthGroupID: groupOf[id], CreatedAt: now}
	})
	return tx.CreateInBatches(&links, deptSyncGroupChunk).Error
}

// WriteMembers sets the direct members of the synced groups groupIDs of
// kbID in one transaction. want returns the members (userids) of each
// department; it is called while the lock is held, so that it can take in a
// login that corrected its groups meanwhile (SetMemberDepartments). Only
// identities of kbID that exist are written. With removeOnly nobody is
// added: a round removes first, before departments move, so that nobody is
// for a moment in more than they were or will be. Groups that are disabled
// or not synced are left alone. It returns how many groups changed.
func (r *WecomDeptSyncRepo) WriteMembers(ctx context.Context, kbID, runID string, groupIDs []uint, want func() map[int64][]string, removeOnly bool) (int, error) {
	changed := 0
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		changed = 0
		if err := lockSyncRunTx(tx, kbID, runID); err != nil {
			return err
		}
		groups, err := r.lockSyncedGroupsTx(tx, kbID, groupIDs)
		if err != nil {
			return err
		}
		members := want()
		var userIDs []string
		for _, g := range groups {
			userIDs = append(userIDs, members[g.DepartmentID]...)
		}
		ids, err := r.wecomIdentityIDsTx(tx, kbID, userIDs)
		if err != nil {
			return err
		}
		next := make(map[uint][]uint, len(groups))
		for _, g := range groups {
			var set []uint
			for _, u := range members[g.DepartmentID] {
				if id, ok := ids[u]; ok {
					set = append(set, id)
				}
			}
			if removeOnly {
				set = lo.Intersect(set, toUints(g.AuthIDs))
			}
			next[g.ID] = set
		}
		changed, err = writeSyncedMembersTx(tx, kbID, groups, next)
		return err
	})
	if err != nil {
		return 0, fmt.Errorf("write department members: %w", err)
	}
	return changed, nil
}

func toUints(ids []int64) []uint {
	return lo.Map(ids, func(id int64, _ int) uint { return uint(id) })
}

// lockSyncedGroupsTx locks the synced, not disabled groups among ids, in id
// order. The caller holds the knowledge base lock.
func (r *WecomDeptSyncRepo) lockSyncedGroupsTx(tx *gorm.DB, kbID string, ids []uint) ([]WecomSyncedGroup, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	var rows []domain.AuthGroup
	if err := whereSyncedGroup(tx.Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).
		Select("id", "name", "sync_id", "auth_ids").
		Where("kb_id = ? AND id IN ?", kbID, ids)).
		Order("id").Find(&rows).Error; err != nil {
		return nil, err
	}
	var disabled []uint
	if err := tx.Model(&domain.WecomDeptGroup{}).Where("kb_id = ? AND auth_group_id IN ? AND disabled_at IS NOT NULL", kbID, ids).
		Pluck("auth_group_id", &disabled).Error; err != nil {
		return nil, err
	}
	out := make([]WecomSyncedGroup, 0, len(rows))
	for _, g := range rows {
		dept, err := strconv.ParseInt(g.SyncId, 10, 64)
		if err != nil || slices.Contains(disabled, g.ID) {
			continue
		}
		out = append(out, WecomSyncedGroup{ID: g.ID, DepartmentID: dept, Name: g.Name, AuthIDs: g.AuthIDs})
	}
	return out, nil
}

// wecomIdentityIDsTx maps the userids that have a WeCom identity in kbID to
// its id.
func (r *WecomDeptSyncRepo) wecomIdentityIDsTx(tx *gorm.DB, kbID string, userIDs []string) (map[string]uint, error) {
	// the column of the unique key (kb_id, userid) of WeCom identities
	col := "union_id"
	if r.db.IsMySQL() {
		col = "wecom_union_id"
	}
	out := make(map[string]uint, len(userIDs))
	for _, chunk := range lo.Chunk(lo.Uniq(userIDs), mysqlBatchSize) {
		var rows []WecomIdentity
		if err := tx.Model(&domain.Auth{}).Select("id, union_id").
			Where("kb_id = ? AND "+col+" IN ? AND source_type = 'wecom'", kbID, chunk).
			Scan(&rows).Error; err != nil {
			return nil, err
		}
		for _, a := range rows {
			out[a.UserID] = a.ID
		}
	}
	return out, nil
}

// writeSyncedMembersTx writes the members of the locked groups that differ
// from next, in one statement per chunk; it returns how many differed.
func writeSyncedMembersTx(tx *gorm.DB, kbID string, groups []WecomSyncedGroup, next map[uint][]uint) (int, error) {
	now := time.Now()
	var rows []domain.AuthGroup
	for _, g := range groups {
		ids := toAuthIDArray(next[g.ID])
		if len(ids) > domain.MaxAuthGroupMembers {
			return 0, domain.ErrAuthGroupTooManyMembers
		}
		current := slices.Clone(g.AuthIDs)
		slices.Sort(current)
		if slices.Equal(ids, pq.Int64Array(current)) {
			continue
		}
		rows = append(rows, domain.AuthGroup{ID: g.ID, KbID: kbID, Name: g.Name, SyncId: strconv.FormatInt(g.DepartmentID, 10),
			SourceType: consts.SourceTypeWeCom, AuthIDs: ids, CreatedAt: now, UpdatedAt: now})
	}
	for _, chunk := range lo.Chunk(rows, deptSyncGroupChunk) {
		// the rows are locked, so this only updates the members
		if err := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "id"}},
			DoUpdates: clause.AssignmentColumns([]string{"auth_ids", "updated_at"})}).
			Create(&chunk).Error; err != nil {
			return 0, err
		}
	}
	return len(rows), nil
}

// SetMemberDepartments puts identity authID of kbID, whose owner just
// signed in, into the synced groups of departments and out of every other
// synced group; nothing when the synchronization is off. Departments
// without a group yet are left to the next round. It reports whether
// something changed.
func (r *WecomDeptSyncRepo) SetMemberDepartments(ctx context.Context, kbID string, authID uint, departments []int64) (bool, error) {
	s, err := r.GetWecomDeptSync(ctx, kbID)
	if err != nil || s == nil || !s.Enabled {
		return false, err
	}
	groups, err := r.ListSyncedGroups(ctx, kbID)
	if err != nil {
		return false, err
	}
	// whether authID is to be added (true) or removed (false)
	target := func(g WecomSyncedGroup) (add, change bool) {
		in := slices.Contains(g.AuthIDs, int64(authID))
		add = !g.Disabled && slices.Contains(departments, g.DepartmentID)
		return add, in != add
	}
	var ids []uint
	for _, g := range groups {
		if _, change := target(g); change {
			ids = append(ids, g.ID)
		}
	}
	if len(ids) == 0 {
		return false, nil
	}
	changed := 0
	err = r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		changed = 0
		if err := lockNodeTreeTx(tx, kbID); err != nil {
			return err
		}
		if s, err := getWecomDeptSync(tx, kbID); err != nil || s == nil || !s.Enabled {
			return err
		}
		// deleted meanwhile: not to be put back into a group
		if err := authsInKBTx(tx, kbID, []uint{authID}); err != nil {
			return err
		}
		locked, err := r.lockSyncedGroupsTx(tx, kbID, ids)
		if err != nil {
			return err
		}
		next := make(map[uint][]uint, len(locked))
		for _, g := range locked {
			set := lo.Without(toUints(g.AuthIDs), authID)
			if add, _ := target(g); add {
				set = append(set, authID)
			}
			next[g.ID] = set
		}
		changed, err = writeSyncedMembersTx(tx, kbID, locked, next)
		return err
	})
	if errors.Is(err, domain.ErrInvalidAuthMember) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("set departments of a member: %w", err)
	}
	return changed > 0, nil
}

// CountGrantedNodes returns how many documents and folders of kbID have a
// grant to one of groupIDs.
func (r *WecomDeptSyncRepo) CountGrantedNodes(ctx context.Context, kbID string, groupIDs []uint) (int64, error) {
	if len(groupIDs) == 0 {
		return 0, nil
	}
	var n int64
	if err := r.db.WithContext(ctx).Model(&domain.NodeAuthGroup{}).Joins(nodeGroupSameKBJoin).
		Where("nodes.kb_id = ? AND node_auth_groups.auth_group_id IN ?", kbID, groupIDs).
		Distinct("node_auth_groups.node_id").Count(&n).Error; err != nil {
		return 0, fmt.Errorf("count granted nodes: %w", err)
	}
	return n, nil
}

// ListGrantedNodes returns up to limit ids of the documents and folders of
// kbID granted to one of groupIDs, in id order, after the id after.
func (r *WecomDeptSyncRepo) ListGrantedNodes(ctx context.Context, kbID string, groupIDs []uint, after string, limit int) ([]string, error) {
	var ids []string
	if len(groupIDs) == 0 {
		return ids, nil
	}
	if err := r.db.WithContext(ctx).Model(&domain.NodeAuthGroup{}).Joins(nodeGroupSameKBJoin).
		Where("nodes.kb_id = ? AND node_auth_groups.auth_group_id IN ? AND node_auth_groups.node_id > ?", kbID, groupIDs, after).
		Distinct("node_auth_groups.node_id").Order("node_auth_groups.node_id").Limit(limit).
		Pluck("node_auth_groups.node_id", &ids).Error; err != nil {
		return nil, fmt.Errorf("list granted nodes: %w", err)
	}
	return ids, nil
}

// deleteWecomDeptSyncTx removes the synchronization of a deleted knowledge
// base.
func deleteWecomDeptSyncTx(tx *gorm.DB, kbID string) error {
	if err := tx.Where("kb_id = ?", kbID).Delete(&domain.WecomDeptGroup{}).Error; err != nil {
		return err
	}
	return tx.Where("kb_id = ?", kbID).Delete(&domain.WecomDeptSync{}).Error
}

// DisabledGroupIDs returns the synced groups of kbID whose department is
// gone (domain.WecomDeptGroup.DisabledAt).
func (r *AuthRepo) DisabledGroupIDs(ctx context.Context, kbID string) (map[uint]bool, error) {
	var ids []uint
	if err := r.db.WithContext(ctx).Model(&domain.WecomDeptGroup{}).
		Where("kb_id = ? AND disabled_at IS NOT NULL", kbID).Pluck("auth_group_id", &ids).Error; err != nil {
		return nil, fmt.Errorf("list disabled groups: %w", err)
	}
	return lo.SliceToMap(ids, func(id uint) (uint, bool) { return id, true }), nil
}

// SyncedMemberIDs returns the visitor identities of kbID that are in a
// synced group; ok is false when the departments are not synchronized (off,
// or no round applied yet), so that nothing can be said about anyone.
func (r *AuthRepo) SyncedMemberIDs(ctx context.Context, kbID string) (ids map[uint]bool, ok bool, err error) {
	s, err := getWecomDeptSync(r.db.WithContext(ctx), kbID)
	if err != nil || s == nil || !s.Enabled || s.LastSuccessAt == nil {
		return nil, false, err
	}
	var groups []domain.AuthGroup
	if err := whereSyncedGroup(r.db.WithContext(ctx).Model(&domain.AuthGroup{}).Select("id", "auth_ids").Where("kb_id = ?", kbID)).
		Find(&groups).Error; err != nil {
		return nil, false, fmt.Errorf("list synced members: %w", err)
	}
	ids = map[uint]bool{}
	for _, g := range groups {
		for _, a := range g.AuthIDs {
			ids[uint(a)] = true
		}
	}
	return ids, true, nil
}
