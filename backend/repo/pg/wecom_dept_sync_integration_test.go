//go:build integration

package pg

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/samber/lo"
	"gorm.io/gorm"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
)

type deptSyncFixture struct {
	*groupFixture
	sync  *WecomDeptSyncRepo
	wecom *WecomAuthRepo
	run   string
}

func newDeptSyncFixture(t *testing.T) *deptSyncFixture {
	g := newGroupFixture(t)
	f := &deptSyncFixture{groupFixture: g, sync: NewWecomDeptSyncRepo(g.db, g.auths.logger), wecom: NewWecomAuthRepo(g.db, g.auths.logger)}
	t.Cleanup(func() { must(t, deleteWecomDeptSyncTx(g.db.DB, g.kb)) })
	return f
}

// start switches the synchronization on and starts a round.
func (f *deptSyncFixture) start(t *testing.T) {
	t.Helper()
	_, _, err := f.sync.SetEnabled(f.ctx, f.kb, true, "u1")
	must(t, err)
	f.run = uuid.NewString()
	ok, err := f.sync.StartRun(f.ctx, f.kb, f.run, domain.WecomDeptSyncTriggerManual, time.Now())
	must(t, err)
	if !ok {
		t.Fatal("round refused")
	}
}

// grant limits documents to groups the way the permission dialog does, the
// widening confirmed.
func (f *deptSyncFixture) grant(ctx context.Context, docs []string, groups ...uint) error {
	e := NodeACLEdit{KBID: f.kb, IDs: docs, ACL: aclOf(pPartial, groups...)}
	_, err := f.repo.EditNodeACL(ctx, e)
	if widen := (*domain.NodeACLWidenError)(nil); errors.As(err, &widen) {
		e.ConfirmWiden = widen.Impact.Token
		_, err = f.repo.EditNodeACL(ctx, e)
	}
	return err
}

// dept is a department whose group sits where WeCom puts the department.
func dept(id, parent int64, name string, order int) WecomDepartment {
	return WecomDepartment{ID: id, GroupParent: parent, ParentID: parent, Name: name, Position: float64(order) * 1000}
}

func (f *deptSyncFixture) write(t *testing.T, departments ...WecomDepartment) *WecomStructureChange {
	t.Helper()
	c, err := f.sync.WriteStructure(f.ctx, f.kb, f.run, departments)
	must(t, err)
	return c
}

func (f *deptSyncFixture) identities(t *testing.T, userIDs ...string) map[string]uint {
	t.Helper()
	must(t, f.sync.CreateIdentities(f.ctx, f.kb, f.run, lo.Map(userIDs, func(u string, _ int) WecomMember { return WecomMember{UserID: u, Name: "name-" + u} })))
	list, err := f.sync.ListWecomIdentities(f.ctx, f.kb)
	must(t, err)
	return lo.SliceToMap(list, func(i WecomIdentity) (string, uint) { return i.UserID, i.ID })
}

func (f *deptSyncFixture) members(t *testing.T, want map[int64][]string, removeOnly bool) int {
	t.Helper()
	groups := f.groups(t)
	n, err := f.sync.WriteMembers(f.ctx, f.kb, f.run, lo.MapToSlice(groups, func(_ int64, g WecomSyncedGroup) uint { return g.ID }),
		func() map[int64][]string { return want }, removeOnly)
	must(t, err)
	return n
}

func (f *deptSyncFixture) groups(t *testing.T) map[int64]WecomSyncedGroup {
	t.Helper()
	list, err := f.sync.ListSyncedGroups(f.ctx, f.kb)
	must(t, err)
	return lo.SliceToMap(list, func(g WecomSyncedGroup) (int64, WecomSyncedGroup) { return g.DepartmentID, g })
}

// outline renders the synced groups: department<parent:name[members], with
// ! when disabled.
func (f *deptSyncFixture) outline(t *testing.T) string {
	t.Helper()
	groups := f.groups(t)
	byID := map[uint]int64{}
	for d, g := range groups {
		byID[g.ID] = d
	}
	names := map[int64]string{}
	list, err := f.sync.ListWecomIdentities(f.ctx, f.kb)
	must(t, err)
	for _, i := range list {
		names[int64(i.ID)] = i.UserID
	}
	keys := lo.Keys(groups)
	slices.Sort(keys)
	return strings.Join(lo.Map(keys, func(d int64, _ int) string {
		g := groups[d]
		m := lo.Map(g.AuthIDs, func(id int64, _ int) string { return names[id] })
		slices.Sort(m)
		return fmt.Sprintf("%d<%d:%s[%s]%s", d, byID[g.ParentID], g.Name, strings.Join(m, " "), lo.Ternary(g.Disabled, "!", ""))
	}), " ")
}

func (f *deptSyncFixture) wantOutline(t *testing.T, what, want string) {
	t.Helper()
	if got := f.outline(t); got != want {
		t.Errorf("%s:\n got %s\nwant %s", what, got, want)
	}
}

// The switch is off without a row, off for a round until switched on, and
// the outcome of a round is stored only by the round that may write.
func TestIntegrationWecomDeptSyncSwitch(t *testing.T) {
	f := newDeptSyncFixture(t)
	ctx, now := f.ctx, time.Now()
	s, err := f.sync.GetWecomDeptSync(ctx, f.kb)
	must(t, err)
	if s != nil {
		t.Fatalf("switched on by default: %+v", s)
	}
	if ok, err := f.sync.StartRun(ctx, f.kb, "r0", domain.WecomDeptSyncTriggerSchedule, now); err != nil || ok {
		t.Fatalf("round of a knowledge base that is off: %v %v", ok, err)
	}
	f.start(t)
	enabled, err := f.sync.ListEnabledKBs(ctx)
	must(t, err)
	if !slices.Contains(enabled, f.kb) {
		t.Fatalf("enabled: %v", enabled)
	}
	pending := &domain.WecomDeptSyncPending{Token: "t", MembersBefore: 9, RemovedMemberNames: []string{"甲", "乙"}}
	must(t, f.sync.FinishRun(ctx, f.kb, "another", WecomDeptSyncOutcome{Status: domain.WecomDeptSyncStatusSuccess, Members: 99}, now))
	must(t, f.sync.FinishRun(ctx, f.kb, f.run, WecomDeptSyncOutcome{Status: domain.WecomDeptSyncStatusBlocked, Reason: domain.WecomDeptSyncReasonDrop, Pending: pending}, now))
	s, err = f.sync.GetWecomDeptSync(ctx, f.kb)
	must(t, err)
	if s.Status != domain.WecomDeptSyncStatusBlocked || s.RunID != "" || s.LastSuccessAt != nil || s.Members != 0 || s.UpdatedBy != "u1" ||
		s.Pending == nil || fmt.Sprint(*s.Pending) != fmt.Sprint(*pending) {
		t.Fatalf("blocked round: %+v %+v", s, s.Pending)
	}
	f.start(t)
	must(t, f.sync.FinishRun(ctx, f.kb, f.run, WecomDeptSyncOutcome{Status: domain.WecomDeptSyncStatusSuccess, Departments: 3, Members: 7,
		Result: domain.WecomDeptSyncResult{GroupsCreated: 3, MembersJoined: 7}}, now))
	s, err = f.sync.GetWecomDeptSync(ctx, f.kb)
	must(t, err)
	if s.Status != domain.WecomDeptSyncStatusSuccess || s.LastSuccessAt == nil || s.FinishedAt == nil || s.Departments != 3 || s.Members != 7 ||
		s.Result != (domain.WecomDeptSyncResult{GroupsCreated: 3, MembersJoined: 7}) || s.Pending != nil {
		t.Fatalf("applied round: %+v", s)
	}
	// a failed round keeps the numbers of the last applied one
	f.start(t)
	must(t, f.sync.FinishRun(ctx, f.kb, f.run, WecomDeptSyncOutcome{Status: domain.WecomDeptSyncStatusFailed, Reason: domain.WecomDeptSyncReasonUnavailable}, now))
	s, err = f.sync.GetWecomDeptSync(ctx, f.kb)
	must(t, err)
	if s.Departments != 3 || s.Members != 7 || s.Result.GroupsCreated != 3 || s.LastSuccessAt == nil {
		t.Fatalf("failed round: %+v", s)
	}

	// what was confirmed stays through rounds that do not get to their end,
	// until one is held back again or applied; only the running round
	// stores it
	confirmed := &domain.WecomDeptSyncPending{Token: "c", MembersAfter: 5, Confirmed: &domain.WecomDeptSyncConfirmed{Departments: []int64{3}, Members: []string{"a", "b"}}}
	if err := f.sync.ConfirmRun(ctx, f.kb, "another", confirmed, now); !errors.Is(err, domain.ErrWecomDeptSyncStopped) {
		t.Fatalf("confirmed by another round: %v", err)
	}
	stored := func(what string, want *domain.WecomDeptSyncPending) {
		t.Helper()
		s, err := f.sync.GetWecomDeptSync(ctx, f.kb)
		must(t, err)
		if !reflect.DeepEqual(s.Pending, want) {
			t.Fatalf("%s: %+v, want %+v", what, s.Pending, want)
		}
	}
	f.start(t)
	must(t, f.sync.ConfirmRun(ctx, f.kb, f.run, confirmed, now))
	stored("confirmed", confirmed)
	for _, o := range []WecomDeptSyncOutcome{
		{Status: domain.WecomDeptSyncStatusFailed, Reason: domain.WecomDeptSyncReasonWriteFailed},
		{Status: domain.WecomDeptSyncStatusBlocked, Reason: domain.WecomDeptSyncReasonNoMembers},
	} {
		must(t, f.sync.FinishRun(ctx, f.kb, f.run, o, now))
		stored(o.Reason, confirmed)
		f.start(t)
	}
	must(t, f.sync.FinishRun(ctx, f.kb, f.run, WecomDeptSyncOutcome{Status: domain.WecomDeptSyncStatusBlocked, Reason: domain.WecomDeptSyncReasonDrop, Pending: pending}, now))
	stored("held back again", &domain.WecomDeptSyncPending{Token: "t", MembersBefore: 9, RemovedMemberNames: []string{"甲", "乙"}})
	f.start(t)
	must(t, f.sync.ConfirmRun(ctx, f.kb, f.run, confirmed, now))
	must(t, f.sync.FinishRun(ctx, f.kb, f.run, WecomDeptSyncOutcome{Status: domain.WecomDeptSyncStatusSuccess, Departments: 3, Members: 7}, now))
	stored("applied", nil)

	// a deleted knowledge base is not synchronized any more, and its rows go
	gone, _, authCtx := (&itEnv{t: t, db: f.db, tag: uuid.NewString()[:8], ctx: ctx}).newKB(t, deptKBRepo(t, f), NewUserRepository(f.db, f.auths.logger), "gone")
	// with the names and accounts the synchronization stored; those of other
	// knowledge bases stay
	kept := f.auth(t, f.kb, "kept")
	keptGroup, err := f.auths.CreateAuthGroup(ctx, f.kb, "手工", 0, []uint{kept})
	must(t, err)
	for i, want := range []bool{true, false} {
		if changed, _, err := f.sync.SetEnabled(ctx, gone, true, "u1"); err != nil || changed != want {
			t.Errorf("switched on, time %d: changed %v %v", i+1, changed, err)
		}
	}
	ok, err := f.sync.StartRun(ctx, gone, "run", domain.WecomDeptSyncTriggerManual, now)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	must(t, f.sync.CreateIdentities(ctx, gone, "run", []WecomMember{{UserID: "a", Name: "甲"}, {UserID: "b", Name: "乙"}}))
	_, err = f.sync.WriteStructure(ctx, gone, "run", []WecomDepartment{dept(1, 0, "总部", 1)})
	must(t, err)
	_, err = f.wecom.UpsertKBAuth(ctx, gone, "a", "192.0.2.1", domain.AuthUserInfo{Username: "甲"})
	must(t, err)
	rows := func(m any) (n int64) {
		must(t, f.db.Model(m).Where("kb_id = ?", gone).Count(&n).Error)
		return n
	}
	if a, g := rows(&domain.Auth{}), rows(&domain.AuthGroup{}); a != 2 || g != 1 {
		t.Fatalf("before the deletion: %d identities, %d groups", a, g)
	}
	must(t, deptKBRepo(t, f).DeleteKnowledgeBase(authCtx, gone))
	for _, m := range []any{&domain.WecomDeptSync{}, &domain.WecomDeptGroup{}, &domain.AuthGroup{}, &domain.Auth{}} {
		if n := rows(m); n != 0 {
			t.Errorf("%T: %d rows of a deleted knowledge base", m, n)
		}
	}
	if members(f.group(t, keptGroup.ID)) != fmt.Sprint([]uint{kept}) || f.db.Where("id = ?", kept).First(&domain.Auth{}).Error != nil {
		t.Error("groups or identities of another knowledge base are gone")
	}
	if _, _, err := f.sync.SetEnabled(ctx, gone, true, "u1"); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Errorf("switch of a deleted knowledge base: %v", err)
	}
}

func deptKBRepo(t *testing.T, f *deptSyncFixture) *KnowledgeBaseRepository {
	t.Helper()
	sock, _ := fakeCaddyAdmin(t)
	return NewKnowledgeBaseRepository(f.db, &config.Config{CaddyAPI: sock}, f.auths.logger, nil)
}

// Departments are matched by id: renaming, moving, deleting and restoring
// one keeps its group and document grants; manual groups are never touched.
func TestIntegrationWecomDeptSyncStructure(t *testing.T) {
	f := newDeptSyncFixture(t)
	hand := f.auth(t, f.kb, "hand")
	manual, err := f.auths.CreateAuthGroup(f.ctx, f.kb, "研发", 0, []uint{hand})
	must(t, err)
	// synced before this table existed: adopted, not created again
	adopted := &domain.AuthGroup{KbID: f.kb, Name: "旧名", SyncId: "3", SourceType: consts.SourceTypeWeCom}
	must(t, f.db.Create(adopted).Error)
	other := newTreeKB(t, f.db)
	foreign := &domain.AuthGroup{KbID: other, Name: "foreign", SyncId: "2", SourceType: consts.SourceTypeWeCom}
	must(t, f.db.Create(foreign).Error)
	t.Cleanup(func() { f.db.Where("kb_id = ?", other).Delete(&domain.AuthGroup{}) })

	f.start(t)
	c := f.write(t, dept(1, 0, "总部", 1), dept(2, 1, "研发", 2), dept(3, 2, "后端", 3), dept(4, 1, "市场", 4))
	f.wantOutline(t, "created", "1<0:总部[] 2<1:研发[] 3<2:后端[] 4<1:市场[]")
	if c.Created != 3 || c.Renamed != 1 || c.Moved != 1 || c.Disabled != 0 || c.Restored != 0 {
		t.Errorf("first round: %+v", c)
	}
	first := f.groups(t)
	if first[3].ID != adopted.ID {
		t.Errorf("the existing group of department 3 was not kept: %d != %d", first[3].ID, adopted.ID)
	}
	ids := f.identities(t, "a", "b")
	f.members(t, map[int64][]string{2: {"a"}, 3: {"a", "b"}}, false)

	// a document granted to the group of department 3
	doc := f.node(t, f.kb, "", domain.NodeTypeDocument)
	must(t, f.grant(f.ctx, []string{doc}, first[3].ID))
	grants := func() string {
		var out []domain.NodeAuthGroup
		must(t, f.db.Where("node_id = ?", doc).Order("perm").Find(&out).Error)
		return fmt.Sprint(lo.Map(out, func(g domain.NodeAuthGroup, _ int) string { return fmt.Sprintf("%s:%d", g.Perm, g.AuthGroupID) }))
	}
	before := grants()
	if strings.Count(before, ":") != 3 {
		t.Fatalf("grants: %s", before)
	}

	if c := f.write(t, dept(1, 0, "总部", 1), dept(2, 1, "研发", 2), dept(3, 2, "后端", 3), dept(4, 1, "市场", 4)); c.Created+c.Renamed+c.Moved+c.Disabled+c.Restored != 0 || len(c.ChangedGroups) != 0 {
		t.Errorf("nothing changed: %+v", c)
	}
	// renamed and moved to another parent, both at once and swapping levels
	c = f.write(t, dept(1, 0, "总部", 1), dept(3, 1, "服务端", 2), dept(2, 3, "研发", 3), dept(4, 1, "市场", 4))
	f.wantOutline(t, "renamed and moved", "1<0:总部[] 2<3:研发[a] 3<1:服务端[a b] 4<1:市场[]")
	if c.Renamed != 1 || c.Moved != 2 || c.Created != 0 || !slices.Equal(slices.Sorted(slices.Values(c.ChangedGroups)), slices.Sorted(slices.Values([]uint{first[2].ID, first[3].ID}))) {
		t.Errorf("rename and move: %+v", c)
	}
	// deleted: no members, disabled, the grants stay; the parent of the
	// remaining child is gone, so the child is a top-level group
	c = f.write(t, dept(1, 0, "总部", 1), WecomDepartment{ID: 2, ParentID: 3, Name: "研发", Position: 2000}, dept(4, 1, "市场", 4))
	f.wantOutline(t, "deleted", "1<0:总部[] 2<0:研发[a] 3<1:服务端[]! 4<1:市场[]")
	if c.Disabled != 1 || c.Moved != 1 {
		t.Errorf("delete: %+v", c)
	}
	if got := grants(); got != before {
		t.Errorf("grants after the department was deleted: %s, want %s", got, before)
	}
	disabled, err := f.auths.DisabledGroupIDs(f.ctx, f.kb)
	must(t, err)
	if len(disabled) != 1 || !disabled[first[3].ID] {
		t.Errorf("disabled groups: %v", disabled)
	}
	// a disabled group takes no members, and is disabled once
	if n := f.members(t, map[int64][]string{2: {"a"}, 3: {"a", "b"}}, false); n != 0 {
		t.Errorf("members written to a disabled group: %d", n)
	}
	if c := f.write(t, dept(1, 0, "总部", 1), WecomDepartment{ID: 2, ParentID: 3, Name: "研发", Position: 2000}, dept(4, 1, "市场", 4)); c.Disabled != 0 || len(c.ChangedGroups) != 0 {
		t.Errorf("still deleted: %+v", c)
	}
	// back: the same group
	c = f.write(t, dept(1, 0, "总部", 1), dept(3, 1, "服务端", 2), dept(2, 3, "研发", 3), dept(4, 1, "市场", 4))
	f.wantOutline(t, "back", "1<0:总部[] 2<3:研发[a] 3<1:服务端[] 4<1:市场[]")
	if c.Restored != 1 || c.Created != 0 || f.groups(t)[3].ID != first[3].ID || grants() != before {
		t.Errorf("restore: %+v", c)
	}

	if m := f.group(t, manual.ID); m.Name != "研发" || members(m) != fmt.Sprint([]uint{hand}) || m.ParentID != nil {
		t.Errorf("manual group changed: %+v", m)
	}
	if o := f.group(t, foreign.ID); o.Name != "foreign" || o.KbID != other {
		t.Errorf("group of another knowledge base changed: %+v", o)
	}
	if n, err := f.sync.CountGrantedNodes(f.ctx, f.kb, []uint{first[3].ID, first[2].ID}); err != nil || n != 1 {
		t.Errorf("granted nodes: %d %v", n, err)
	}
	if got, err := f.sync.ListGrantedNodes(f.ctx, f.kb, []uint{first[3].ID}, "", 10); err != nil || !slices.Equal(got, []string{doc}) {
		t.Errorf("granted nodes: %v %v", got, err)
	}
	if got, err := f.sync.ListGrantedNodes(f.ctx, f.kb, []uint{first[3].ID}, doc, 10); err != nil || len(got) != 0 {
		t.Errorf("granted nodes, next page: %v %v", got, err)
	}

	// switching off removes everybody and keeps groups and grants
	_, off, err := f.sync.SetEnabled(f.ctx, f.kb, false, "u2")
	must(t, err)
	if len(off) != 4 {
		t.Errorf("disabled by the switch: %v", off)
	}
	f.wantOutline(t, "switched off", "1<0:总部[]! 2<3:研发[]! 3<1:服务端[]! 4<1:市场[]!")
	if grants() != before || members(f.group(t, manual.ID)) != fmt.Sprint([]uint{hand}) {
		t.Error("switching off changed grants or a manual group")
	}
	f.start(t)
	f.write(t, dept(1, 0, "总部", 1), dept(3, 1, "服务端", 2), dept(2, 3, "研发", 3), dept(4, 1, "市场", 4))
	f.members(t, map[int64][]string{2: {"a"}, 3: {"b"}}, false)
	f.wantOutline(t, "switched on again", "1<0:总部[] 2<3:研发[a] 3<1:服务端[b] 4<1:市场[]")
	if f.groups(t)[3].ID != first[3].ID || ids["a"] != f.identities(t, "a")["a"] {
		t.Error("groups or identities were created again")
	}
}

// People get their identity before they ever sign in; the login finds the
// same row (unique key), and the other way round.
func TestIntegrationWecomDeptSyncIdentities(t *testing.T) {
	f := newDeptSyncFixture(t)
	f.start(t)
	early, err := f.wecom.UpsertKBAuth(f.ctx, f.kb, "early", "192.0.2.1", domain.AuthUserInfo{Username: "先登录", AvatarUrl: "x"})
	must(t, err)
	ids := f.identities(t, "early", "later")
	if ids["early"] != early.ID || len(ids) != 2 {
		t.Fatalf("identities: %v, login created %d", ids, early.ID)
	}
	var a domain.Auth
	must(t, f.db.Where("id = ?", early.ID).First(&a).Error)
	if a.UserInfo.Username != "先登录" || !a.HasLoggedIn() || a.IP != "192.0.2.1" {
		t.Errorf("the identity of a login was overwritten: %+v", a)
	}
	a = domain.Auth{}
	must(t, f.db.Where("id = ?", ids["later"]).First(&a).Error)
	if a.HasLoggedIn() || !a.LastLoginTime.Equal(domain.NeverLoggedIn) || a.IP != "" || a.UserInfo.Username != "name-later" ||
		a.UserInfo.Email != "" || a.SourceType != consts.SourceTypeWeCom {
		t.Errorf("prepared identity: %+v", a)
	}
	login, err := f.wecom.UpsertKBAuth(f.ctx, f.kb, "later", "192.0.2.2", domain.AuthUserInfo{Username: "后登录"})
	must(t, err)
	if login.ID != ids["later"] || !login.HasLoggedIn() {
		t.Errorf("login made another identity: %d, want %d (%v)", login.ID, ids["later"], login.LastLoginTime)
	}
	must(t, f.sync.RenameIdentity(f.ctx, f.kb, early.ID, "新名"))
	a = domain.Auth{}
	must(t, f.db.Where("id = ?", early.ID).First(&a).Error)
	if a.UserInfo.Username != "新名" || a.UserInfo.AvatarUrl != "x" {
		t.Errorf("rename: %+v", a.UserInfo)
	}
	// the same userid with another login source is another identity
	github := &domain.Auth{KBID: f.kb, UnionID: "gh", SourceType: consts.SourceTypeGitHub, LastLoginTime: time.Now()}
	must(t, f.db.Create(github).Error)
	if ids := f.identities(t, "gh"); ids["gh"] == 0 || ids["gh"] == github.ID {
		t.Errorf("identity of another login source used: %v", ids)
	}
}

// Members: only existing identities of the knowledge base, both directions,
// removeOnly never adds, and never a manual group.
func TestIntegrationWecomDeptSyncMembers(t *testing.T) {
	f := newDeptSyncFixture(t)
	manual, err := f.auths.CreateAuthGroup(f.ctx, f.kb, "手工", 0, nil)
	must(t, err)
	f.start(t)
	f.write(t, dept(1, 0, "总部", 1), dept(2, 1, "研发", 2), dept(3, 1, "市场", 3))
	ids := f.identities(t, "a", "b", "c")
	if n := f.members(t, map[int64][]string{2: {"a", "b", "ghost"}, 3: {"b"}}, false); n != 2 {
		t.Errorf("%d groups changed, want 2", n)
	}
	f.wantOutline(t, "joined", "1<0:总部[] 2<1:研发[a b] 3<1:市场[b]")
	if n := f.members(t, map[int64][]string{2: {"b", "a"}, 3: {"b"}}, false); n != 0 {
		t.Errorf("unchanged members written: %d", n)
	}
	f.members(t, map[int64][]string{2: {"a", "c"}, 3: {"c"}}, true)
	f.wantOutline(t, "removed only", "1<0:总部[] 2<1:研发[a] 3<1:市场[]")

	// an identity deleted meanwhile is not put back
	must(t, f.auths.DeleteAuth(f.ctx, f.kb, int64(ids["a"])))
	f.members(t, map[int64][]string{2: {"a", "c"}, 3: {"c"}}, false)
	f.wantOutline(t, "after a delete", "1<0:总部[] 2<1:研发[c] 3<1:市场[c]")

	if _, err := f.sync.WriteMembers(f.ctx, f.kb, f.run, []uint{manual.ID}, func() map[int64][]string { return map[int64][]string{0: {"c"}, 2: {"c"}} }, false); err != nil {
		t.Fatal(err)
	}
	if m := f.group(t, manual.ID); len(m.AuthIDs) != 0 {
		t.Errorf("manual group written: %v", m.AuthIDs)
	}
	synced, ok, err := f.auths.SyncedMemberIDs(f.ctx, f.kb)
	must(t, err)
	if ok || synced != nil {
		t.Errorf("synced members before a round was applied: %v", synced)
	}
	must(t, f.sync.FinishRun(f.ctx, f.kb, f.run, WecomDeptSyncOutcome{Status: domain.WecomDeptSyncStatusSuccess}, time.Now()))
	synced, ok, err = f.auths.SyncedMemberIDs(f.ctx, f.kb)
	must(t, err)
	if !ok || len(synced) != 1 || !synced[ids["c"]] {
		t.Errorf("synced members: %v %v", synced, ok)
	}
}

// A round that lost its turn (another one started, or the switch was turned
// off) writes nothing more, whatever it was about to write.
func TestIntegrationWecomDeptSyncStopped(t *testing.T) {
	for _, stop := range []string{"another round", "switched off"} {
		t.Run(stop, func(t *testing.T) {
			f := newDeptSyncFixture(t)
			f.start(t)
			f.write(t, dept(1, 0, "总部", 1), dept(2, 1, "研发", 2))
			f.identities(t, "a", "b")
			f.members(t, map[int64][]string{2: {"a"}}, false)
			lost := f.run
			if stop == "another round" {
				f.start(t)
			} else {
				_, _, err := f.sync.SetEnabled(f.ctx, f.kb, false, "u")
				must(t, err)
			}
			before := f.outline(t)
			_, err := f.sync.WriteStructure(f.ctx, f.kb, lost, []WecomDepartment{dept(1, 0, "改名", 1)})
			wantErr(t, "structure", err, domain.ErrWecomDeptSyncStopped)
			_, err = f.sync.WriteMembers(f.ctx, f.kb, lost, []uint{f.groups(t)[2].ID}, func() map[int64][]string { return map[int64][]string{2: {"b"}} }, false)
			wantErr(t, "members", err, domain.ErrWecomDeptSyncStopped)
			wantErr(t, "identities", f.sync.CreateIdentities(f.ctx, f.kb, lost, []WecomMember{{UserID: "c"}}), domain.ErrWecomDeptSyncStopped)
			f.wantOutline(t, "after the lost round", before)
			if ids, err := f.sync.ListWecomIdentities(f.ctx, f.kb); err != nil || len(ids) != 2 {
				t.Errorf("identities: %v %v", ids, err)
			}
		})
	}
}

// Signing in corrects the synced groups of that person only.
func TestIntegrationWecomDeptSyncLogin(t *testing.T) {
	f := newDeptSyncFixture(t)
	manual, err := f.auths.CreateAuthGroup(f.ctx, f.kb, "手工", 0, nil)
	must(t, err)
	f.start(t)
	f.write(t, dept(1, 0, "总部", 1), dept(2, 1, "研发", 2), dept(3, 1, "市场", 3), dept(4, 1, "旧部门", 4))
	f.write(t, dept(1, 0, "总部", 1), dept(2, 1, "研发", 2), dept(3, 1, "市场", 3))
	ids := f.identities(t, "a", "b")
	f.members(t, map[int64][]string{2: {"a", "b"}}, false)
	must(t, f.auths.UpdateAuthGroup(f.ctx, f.kb, manual.ID, "", AuthGroupMemberChange{Add: []uint{ids["a"]}}))

	changed, err := f.sync.SetMemberDepartments(f.ctx, f.kb, ids["a"], []int64{3, 4, 99})
	must(t, err)
	f.wantOutline(t, "moved to 3", "1<0:总部[] 2<1:研发[b] 3<1:市场[a] 4<1:旧部门[]!")
	if !changed {
		t.Error("change not reported")
	}
	if changed, err := f.sync.SetMemberDepartments(f.ctx, f.kb, ids["a"], []int64{3}); err != nil || changed {
		t.Errorf("same departments again: %v %v", changed, err)
	}
	if m := f.group(t, manual.ID); members(m) != fmt.Sprint([]uint{ids["a"]}) {
		t.Errorf("manual group changed: %v", m.AuthIDs)
	}
	// identity deleted meanwhile, and an identity of another knowledge base
	if changed, err := f.sync.SetMemberDepartments(f.ctx, f.kb, 1<<30, []int64{2}); err != nil || changed {
		t.Errorf("unknown identity: %v %v", changed, err)
	}
	f.wantOutline(t, "unknown identity", "1<0:总部[] 2<1:研发[b] 3<1:市场[a] 4<1:旧部门[]!")
	_, _, err = f.sync.SetEnabled(f.ctx, f.kb, false, "u")
	must(t, err)
	if changed, err := f.sync.SetMemberDepartments(f.ctx, f.kb, ids["a"], []int64{2}); err != nil || changed {
		t.Errorf("switched off: %v %v", changed, err)
	}
	f.wantOutline(t, "switched off", "1<0:总部[]! 2<1:研发[]! 3<1:市场[]! 4<1:旧部门[]!")
}

// A round, logins, identity deletes, member changes, group moves and
// document grants at the same time: no deadlock, no error, no identity left
// in a group after it was deleted.
func TestIntegrationWecomDeptSyncConcurrent(t *testing.T) {
	f := newDeptSyncFixture(t)
	f.start(t)
	trees := [][]WecomDepartment{
		{dept(1, 0, "总部", 1), dept(2, 1, "研发", 2), dept(3, 2, "后端", 3), dept(4, 1, "市场", 4)},
		{dept(1, 0, "总部", 1), dept(3, 1, "后端", 2), dept(2, 3, "研发", 3)},
	}
	f.write(t, trees[0]...)
	users := lo.Times(40, func(i int) string { return fmt.Sprintf("u%02d", i) })
	ids := f.identities(t, users...)
	groups := f.groups(t)
	groupIDs := lo.MapToSlice(groups, func(_ int64, g WecomSyncedGroup) uint { return g.ID })
	manual, err := f.auths.CreateAuthGroup(f.ctx, f.kb, "手工", 0, nil)
	must(t, err)
	manual2, err := f.auths.CreateAuthGroup(f.ctx, f.kb, "手工2", 0, nil)
	must(t, err)
	docs := lo.Times(20, func(int) string { return f.node(t, f.kb, "", domain.NodeTypeDocument) })

	ctx, cancel := context.WithTimeout(f.ctx, time.Minute)
	defer cancel()
	stop := time.Now().Add(4 * time.Second)
	var wg sync.WaitGroup
	loop := func(name string, fn func(i int) error) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			n := 0
			for i := 0; time.Now().Before(stop); i++ {
				if err := fn(i); err != nil {
					t.Errorf("%s %d: %v", name, i, err)
					return
				}
				n++
			}
			t.Logf("%s: %d times", name, n)
		}()
	}
	loop("structure", func(i int) error {
		_, err := f.sync.WriteStructure(ctx, f.kb, f.run, trees[i%2])
		return err
	})
	for w := range 2 {
		loop("members", func(i int) error {
			want := map[int64][]string{}
			for n, u := range users {
				d := int64((n+i+w)%4 + 1)
				want[d] = append(want[d], u)
			}
			_, err := f.sync.WriteMembers(ctx, f.kb, f.run, groupIDs, func() map[int64][]string { return want }, i%3 == 0)
			return err
		})
	}
	loop("login", func(i int) error {
		_, err := f.sync.SetMemberDepartments(ctx, f.kb, ids[users[i%20]], []int64{int64(i%4 + 1)})
		return err
	})
	loop("delete identity", func(i int) error {
		if i >= 20 {
			time.Sleep(50 * time.Millisecond)
			return nil
		}
		time.Sleep(100 * time.Millisecond)
		return f.auths.DeleteAuth(ctx, f.kb, int64(ids[users[20+i]]))
	})
	loop("manual members", func(i int) error {
		c := AuthGroupMemberChange{Add: []uint{ids[users[i%20]]}}
		if i%2 == 1 {
			c = AuthGroupMemberChange{Remove: []uint{ids[users[i%20]]}}
		}
		return f.auths.UpdateAuthGroup(ctx, f.kb, manual.ID, "", c)
	})
	loop("move manual", func(i int) error {
		return f.auths.MoveAuthGroup(ctx, f.kb, manual2.ID, []uint{0, manual.ID}[i%2], 0, 0)
	})
	loop("grants", func(i int) error {
		return f.grant(ctx, docs, groupIDs[i%len(groupIDs)], manual.ID)
	})
	wg.Wait()
	left, err := f.sync.ListWecomIdentities(f.ctx, f.kb)
	must(t, err)
	exists := lo.SliceToMap(left, func(i WecomIdentity) (int64, bool) { return int64(i.ID), true })
	for d, g := range f.groups(t) {
		for _, id := range g.AuthIDs {
			if !exists[id] {
				t.Errorf("department %d has the deleted identity %d", d, id)
			}
		}
	}
}
