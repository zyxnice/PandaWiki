package usecase

import (
	"slices"
	"strconv"
	"time"

	"github.com/samber/lo"

	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/pkg/wecomauth"
	"github.com/chaitin/panda-wiki/repo/pg"
)

// What a round of the department synchronization writes, worked out without
// touching the database or WeCom.

const (
	// a corp larger than this is not synchronized: everything a round reads
	// and keeps in memory stays bounded
	deptSyncMaxDepartments = 5000
	deptSyncMaxMembers     = 50000
	// auth_groups.name holds at most this many characters
	deptSyncGroupNameLen = 100
	// one transaction writes at most this many groups, and stops adding
	// groups once they have this many members together
	deptSyncTxGroups  = 50
	deptSyncTxMembers = 2000
)

// deptSyncCorp is what one round read from WeCom, the same for every
// knowledge base.
type deptSyncCorp struct {
	dir *wecomauth.Directory
	// inactive: members who are listed but left, are disabled, not
	// activated or outside the visible range, and when WeCom said so
	inactive map[string]time.Time
}

// memberCount is the number of active members.
func (c *deptSyncCorp) memberCount() int { return len(c.dir.Members) - len(c.inactive) }

// refuse returns why no knowledge base may take this directory ("" when it
// may). Administrators cannot confirm these.
func (c *deptSyncCorp) refuse() string {
	if len(c.dir.Departments) == 0 {
		return domain.WecomDeptSyncReasonNoDepartments
	}
	if len(c.dir.Departments) > deptSyncMaxDepartments || len(c.dir.Members) > deptSyncMaxMembers {
		return domain.WecomDeptSyncReasonTooLarge
	}
	if c.memberCount() <= 0 {
		return domain.WecomDeptSyncReasonNoMembers
	}
	// "成员授权模式": WeCom gives the root department for everybody
	if c.dir.AllInRoot() || lo.EveryBy(c.dir.Members, func(m *wecomauth.DirectoryMember) bool {
		return len(m.Departments) == 1 && m.Departments[0] == wecomauth.RootDepartmentID
	}) {
		return domain.WecomDeptSyncReasonAllInRoot
	}
	for _, d := range c.dir.Departments {
		if len(c.dir.DepartmentMembers(d.ID)) > domain.MaxAuthGroupMembers {
			return domain.WecomDeptSyncReasonTooManyMembers
		}
	}
	return ""
}

// departments returns the groups to have, parents first. A department whose
// parent is not visible is a top-level group, and so is one whose parent
// comes later (only possible in a loop, which must not become one of
// groups).
func (c *deptSyncCorp) departments() []pg.WecomDepartment {
	seen := make(map[int64]bool, len(c.dir.Departments))
	out := make([]pg.WecomDepartment, 0, len(c.dir.Departments))
	for i, d := range c.dir.Departments {
		name := c.dir.DepartmentName(d.ID)
		if r := []rune(name); len(r) > deptSyncGroupNameLen {
			name = string(r[:deptSyncGroupNameLen])
		}
		g := pg.WecomDepartment{ID: d.ID, ParentID: d.ParentID, Name: name, Position: float64(i+1) * 1000}
		if seen[d.ParentID] {
			g.GroupParent = d.ParentID
		}
		seen[d.ID] = true
		out = append(out, g)
	}
	return out
}

// deptSyncLogin is what WeCom said about a member who signed in.
type deptSyncLogin struct {
	departments []int64
	at          time.Time
}

// wanted returns the direct members (userids) of every department. A member
// who signed in after the directory was read is where the login found them:
// the round must not put them back.
func (c *deptSyncCorp) wanted(logins map[string]deptSyncLogin) map[int64][]string {
	out := make(map[int64][]string, len(c.dir.Departments))
	add := func(userID string, departments []int64) {
		for _, d := range departments {
			if c.dir.Department(d) != nil && !slices.Contains(out[d], userID) {
				out[d] = append(out[d], userID)
			}
		}
	}
	for _, m := range c.dir.Members {
		l, signedIn := logins[m.UserID]
		if since, inactive := c.inactive[m.UserID]; inactive && (!signedIn || !l.at.After(since)) {
			continue
		}
		if signedIn && l.at.After(c.dir.FetchedAt) {
			add(m.UserID, l.departments)
			continue
		}
		for _, d := range m.Departments { // each once
			out[d] = append(out[d], m.UserID)
		}
	}
	for userID, l := range logins {
		if l.at.After(c.dir.FetchedAt) && c.dir.Member(userID) == nil {
			add(userID, l.departments)
		}
	}
	return out
}

// deptSyncDiff compares the synced groups of a knowledge base with the
// directory.
type deptSyncDiff struct {
	// removedGroups: groups in use whose department is gone
	removedGroups []pg.WecomSyncedGroup
	// removedMembers: people in a synced group now who would be in none
	removedMembers []pg.WecomIdentity
	// joined, moved: how many people get into a synced group for the first
	// time, or into others than now
	joined, moved int
}

// deptSyncCompare works out deptSyncDiff; want is deptSyncCorp.wanted.
func deptSyncCompare(corp *deptSyncCorp, groups []pg.WecomSyncedGroup, identities []pg.WecomIdentity, want map[int64][]string) deptSyncDiff {
	byID := lo.KeyBy(identities, func(i pg.WecomIdentity) uint { return i.ID })
	key := func(id uint) string {
		if i, ok := byID[id]; ok {
			return i.UserID
		}
		return "#" + strconv.FormatUint(uint64(id), 10) // no WeCom identity
	}
	var d deptSyncDiff
	before := map[string]map[int64]bool{}
	ids := map[string]uint{}
	for _, g := range groups {
		if g.Disabled {
			continue
		}
		if corp.dir.Department(g.DepartmentID) == nil {
			d.removedGroups = append(d.removedGroups, g)
		}
		for _, a := range g.AuthIDs {
			k := key(uint(a))
			if before[k] == nil {
				before[k] = map[int64]bool{}
			}
			before[k][g.DepartmentID] = true
			ids[k] = uint(a)
		}
	}
	after := map[string]map[int64]bool{}
	for dept, users := range want {
		for _, u := range users {
			if after[u] == nil {
				after[u] = map[int64]bool{}
			}
			after[u][dept] = true
		}
	}
	for u, now := range after {
		was, ok := before[u]
		if !ok {
			d.joined++
			continue
		}
		if len(was) != len(now) || !lo.EveryBy(lo.Keys(now), func(dept int64) bool { return was[dept] }) {
			d.moved++
		}
	}
	for k := range before {
		if after[k] == nil {
			i, ok := byID[ids[k]]
			if !ok {
				i = pg.WecomIdentity{ID: ids[k], UserID: k}
			}
			d.removedMembers = append(d.removedMembers, i)
		}
	}
	slices.SortFunc(d.removedMembers, func(a, b pg.WecomIdentity) int { return int(a.ID) - int(b.ID) })
	return d
}

// token identifies what the diff removes.
func (d deptSyncDiff) token() string {
	return domain.WecomDeptSyncToken(
		lo.Map(d.removedGroups, func(g pg.WecomSyncedGroup, _ int) string { return strconv.FormatInt(g.DepartmentID, 10) }),
		lo.Map(d.removedMembers, func(i pg.WecomIdentity, _ int) string { return i.UserID }))
}

// confirmed lists what the diff removes, for the rounds after one that is
// interrupted.
func (d deptSyncDiff) confirmed() *domain.WecomDeptSyncConfirmed {
	return &domain.WecomDeptSyncConfirmed{
		Departments: lo.Map(d.removedGroups, func(g pg.WecomSyncedGroup, _ int) int64 { return g.DepartmentID }),
		Members:     lo.Map(d.removedMembers, func(i pg.WecomIdentity, _ int) string { return i.UserID }),
	}
}

// heldBack reports whether so much would disappear that an administrator
// has to confirm it; departments and members are the numbers now. After a
// confirmed round that was interrupted, what was confirmed does not count
// again: the comparison is with the corp as it was then, and only others
// who would be removed are too many.
func (d deptSyncDiff) heldBack(last *domain.WecomDeptSync, departments, members int) bool {
	lastDepartments, lastMembers := last.Departments, last.Members
	goneDepartments, goneMembers := len(d.removedGroups), len(d.removedMembers)
	if p := last.Pending; p != nil && p.Confirmed != nil {
		lastDepartments, lastMembers = p.DepartmentsAfter, p.MembersAfter
		groups, users := lo.Keyify(p.Confirmed.Departments), lo.Keyify(p.Confirmed.Members)
		goneDepartments = lo.CountBy(d.removedGroups, func(g pg.WecomSyncedGroup) bool { return !lo.HasKey(groups, g.DepartmentID) })
		goneMembers = lo.CountBy(d.removedMembers, func(i pg.WecomIdentity) bool { return !lo.HasKey(users, i.UserID) })
	}
	return deptSyncDropped(lastDepartments, departments, goneDepartments) || deptSyncDropped(lastMembers, members, goneMembers)
}

// deptSyncDropped reports whether WecomDeptSyncMaxDropPercent or more of the
// last departments or members are missing: now is that much fewer, or gone
// (those who would be removed) is that many although others came instead.
func deptSyncDropped(last, now, gone int) bool {
	missing := max(last-now, gone)
	return last > 0 && missing > 0 && missing*100 >= last*domain.WecomDeptSyncMaxDropPercent
}

// deptSyncChanged returns the groups in use with other members than wanted:
// with removeOnly those somebody has to leave, otherwise all.
func deptSyncChanged(groups []pg.WecomSyncedGroup, identities []pg.WecomIdentity, want map[int64][]string, removeOnly bool) []pg.WecomSyncedGroup {
	idOf := lo.SliceToMap(identities, func(i pg.WecomIdentity) (string, int64) { return i.UserID, int64(i.ID) })
	return lo.Filter(groups, func(g pg.WecomSyncedGroup, _ int) bool {
		if g.Disabled {
			return false
		}
		next := map[int64]bool{}
		for _, u := range want[g.DepartmentID] {
			if id, ok := idOf[u]; ok {
				next[id] = true
			}
		}
		kept := lo.CountBy(g.AuthIDs, func(id int64) bool { return next[id] })
		return kept != len(g.AuthIDs) || (!removeOnly && kept != len(next))
	})
}

// deptSyncBatches splits groups into the transactions they are written in.
func deptSyncBatches(groups []pg.WecomSyncedGroup, want map[int64][]string) [][]uint {
	var out [][]uint
	var batch []uint
	members := 0
	for _, g := range groups {
		size := max(len(g.AuthIDs), len(want[g.DepartmentID]))
		if len(batch) > 0 && (len(batch) >= deptSyncTxGroups || members+size > deptSyncTxMembers) {
			out, batch, members = append(out, batch), nil, 0
		}
		batch, members = append(batch, g.ID), members+size
	}
	if len(batch) > 0 {
		out = append(out, batch)
	}
	return out
}
