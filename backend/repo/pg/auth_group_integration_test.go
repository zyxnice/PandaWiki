//go:build integration

package pg

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
)

type groupFixture struct {
	*treeFixture
	auths *AuthRepo
	ctx   context.Context
}

func newGroupFixture(t *testing.T) *groupFixture {
	f := newTreeFixture(t)
	e := newITEnv(t)
	g := &groupFixture{treeFixture: f, auths: NewAuthRepo(f.db, e.logger, e.cache), ctx: context.Background()}
	t.Cleanup(func() {
		var ids []uint
		f.db.Model(&domain.AuthGroup{}).Where("kb_id = ?", g.kb).Pluck("id", &ids)
		if len(ids) > 0 {
			f.db.Where("auth_group_id IN ?", ids).Delete(&domain.NodeAuthGroup{})
		}
		f.db.Where("kb_id = ?", g.kb).Delete(&domain.AuthGroup{})
		f.db.Where("kb_id = ?", g.kb).Delete(&domain.Auth{})
	})
	return g
}

func (g *groupFixture) auth(t *testing.T, kb, name string) uint {
	t.Helper()
	a := &domain.Auth{KBID: kb, UnionID: name + "-" + uuid.NewString(), SourceType: consts.SourceTypeGitHub, LastLoginTime: time.Now(),
		UserInfo: domain.AuthUserInfo{Username: name}}
	must(t, g.db.Create(a).Error)
	t.Cleanup(func() { g.db.Where("id = ?", a.ID).Delete(&domain.Auth{}) })
	return a.ID
}

func (g *groupFixture) group(t *testing.T, id uint) domain.AuthGroup {
	t.Helper()
	var out domain.AuthGroup
	must(t, g.db.Where("id = ?", id).First(&out).Error)
	return out
}

func members(gr domain.AuthGroup) string { return fmt.Sprint([]int64(gr.AuthIDs)) }

func wantErr(t *testing.T, what string, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Errorf("%s: got %v, want %v", what, err, want)
	}
}

//  1. creating, listing, renaming and member changes of user groups, each
//     limited to the knowledge base of the request (45)
//  46. a group cannot be moved under itself or one of its sub-groups
//  47. two administrators adding different members at once keep both
func TestIntegrationAuthGroupRepo(t *testing.T) {
	g := newGroupFixture(t)
	ctx := g.ctx
	other := newTreeKB(t, g.db)
	t.Cleanup(func() {
		g.db.Where("kb_id = ?", other).Delete(&domain.AuthGroup{})
	})
	a1, a2, a3 := g.auth(t, g.kb, "a1"), g.auth(t, g.kb, "a2"), g.auth(t, g.kb, "a3")
	foreign := g.auth(t, other, "foreign")

	dev, err := g.auths.CreateAuthGroup(ctx, g.kb, "研发", 0, []uint{a1, a1})
	must(t, err)
	if dev.ParentID != nil || members(g.group(t, dev.ID)) != fmt.Sprint([]int64{int64(a1)}) {
		t.Fatalf("created: %+v", g.group(t, dev.ID))
	}
	be, err := g.auths.CreateAuthGroup(ctx, g.kb, "后端", dev.ID, []uint{a2})
	must(t, err)
	mkt, err := g.auths.CreateAuthGroup(ctx, g.kb, "市场", 0, nil)
	must(t, err)
	if mkt.Position <= dev.Position {
		t.Errorf("new group not last: %v <= %v", mkt.Position, dev.Position)
	}
	otherGroup, err := g.auths.CreateAuthGroup(ctx, other, "other", 0, []uint{foreign})
	must(t, err)

	// 45: members, parents and groups of another knowledge base
	_, err = g.auths.CreateAuthGroup(ctx, g.kb, "x", 0, []uint{a1, foreign})
	wantErr(t, "foreign member", err, domain.ErrInvalidAuthMember)
	_, err = g.auths.CreateAuthGroup(ctx, g.kb, "x", otherGroup.ID, nil)
	wantErr(t, "foreign parent", err, domain.ErrInvalidAuthGroupParent)
	_, err = g.auths.GetKBAuthGroup(ctx, g.kb, otherGroup.ID)
	wantErr(t, "foreign get", err, gorm.ErrRecordNotFound)
	wantErr(t, "foreign update", g.auths.UpdateAuthGroup(ctx, g.kb, otherGroup.ID, "hijack", AuthGroupMemberChange{Add: []uint{a1}}), gorm.ErrRecordNotFound)
	wantErr(t, "foreign move", g.auths.MoveAuthGroup(ctx, g.kb, otherGroup.ID, 0, 0, 0), gorm.ErrRecordNotFound)
	wantErr(t, "move under foreign", g.auths.MoveAuthGroup(ctx, g.kb, mkt.ID, otherGroup.ID, 0, 0), domain.ErrInvalidAuthGroupParent)
	_, err = g.auths.DeleteAuthGroup(ctx, g.kb, otherGroup.ID)
	wantErr(t, "foreign delete", err, gorm.ErrRecordNotFound)
	wantErr(t, "add foreign member", g.auths.UpdateAuthGroup(ctx, g.kb, mkt.ID, "", AuthGroupMemberChange{Add: []uint{foreign}}), domain.ErrInvalidAuthMember)
	if og := g.group(t, otherGroup.ID); og.Name != "other" || members(og) != fmt.Sprint([]int64{int64(foreign)}) {
		t.Errorf("other knowledge base's group changed: %+v", og)
	}

	list, err := g.auths.ListKBAuthGroups(ctx, g.kb)
	must(t, err)
	if len(list) != 3 {
		t.Fatalf("list: %d groups", len(list))
	}
	got, err := g.auths.GetKBAuthGroup(ctx, g.kb, be.ID)
	must(t, err)
	if got.ParentID == nil || *got.ParentID != dev.ID {
		t.Errorf("be parent: %v", got.ParentID)
	}
	bot := &domain.Auth{KBID: g.kb, UnionID: "bot-" + uuid.NewString(), SourceType: consts.SourceTypeOpenAIAPI, LastLoginTime: time.Now()}
	must(t, g.db.Create(bot).Error)
	bots, err := g.auths.GetKBBotAuthTypes(ctx, g.kb)
	must(t, err)
	if len(bots) != 1 || bots[bot.ID] != consts.SourceTypeOpenAIAPI {
		t.Errorf("bot identities: %v", bots)
	}
	if bots, _ := g.auths.GetKBBotAuthTypes(ctx, other); len(bots) != 0 {
		t.Errorf("bot identities of another knowledge base: %v", bots)
	}
	auths, err := g.auths.GetKBAuthsByIDs(ctx, g.kb, []uint{a3, a1, foreign, a1})
	must(t, err)
	if len(auths) != 2 || auths[0].ID != a1 || auths[1].ID != a3 {
		t.Errorf("auths by ids: %+v", auths)
	}

	// rename, add, remove, replace
	must(t, g.auths.UpdateAuthGroup(ctx, g.kb, mkt.ID, "市场部", AuthGroupMemberChange{Add: []uint{a3, a1}}))
	must(t, g.auths.UpdateAuthGroup(ctx, g.kb, mkt.ID, "", AuthGroupMemberChange{Remove: []uint{a3, a2}}))
	if m := g.group(t, mkt.ID); m.Name != "市场部" || members(m) != fmt.Sprint([]int64{int64(a1)}) {
		t.Errorf("after add/remove: %+v", m)
	}
	must(t, g.auths.UpdateAuthGroup(ctx, g.kb, mkt.ID, "", AuthGroupMemberChange{Replace: &[]uint{a2, a3}}))
	if m := g.group(t, mkt.ID); members(m) != fmt.Sprint([]int64{int64(a2), int64(a3)}) {
		t.Errorf("after replace: %v", members(m))
	}
	// a member whose identity is gone can still be removed
	g.db.Where("id = ?", a3).Delete(&domain.Auth{})
	must(t, g.auths.UpdateAuthGroup(ctx, g.kb, mkt.ID, "", AuthGroupMemberChange{Remove: []uint{a3}}))
	if m := g.group(t, mkt.ID); members(m) != fmt.Sprint([]int64{int64(a2)}) {
		t.Errorf("remove deleted identity: %v", members(m))
	}
	// the member cap
	tooMany := make([]uint, domain.MaxAuthGroupMembers+1)
	for i := range tooMany {
		tooMany[i] = uint(i + 1)
	}
	_, err = g.auths.CreateAuthGroup(ctx, g.kb, "big", 0, tooMany)
	wantErr(t, "create over cap", err, domain.ErrAuthGroupTooManyMembers)

	// 46: no cycles
	wantErr(t, "under itself", g.auths.MoveAuthGroup(ctx, g.kb, dev.ID, dev.ID, 0, 0), domain.ErrInvalidAuthGroupParent)
	wantErr(t, "under its child", g.auths.MoveAuthGroup(ctx, g.kb, dev.ID, be.ID, 0, 0), domain.ErrInvalidAuthGroupParent)
	if d := g.group(t, dev.ID); d.ParentID != nil {
		t.Errorf("dev moved: %v", *d.ParentID)
	}
	// move with siblings: mkt under dev before be, then back to the top
	// level after dev
	wantErr(t, "sibling of another parent", g.auths.MoveAuthGroup(ctx, g.kb, mkt.ID, dev.ID, 0, mkt.ID), domain.ErrInvalidAuthGroupSibling)
	wantErr(t, "sibling elsewhere", g.auths.MoveAuthGroup(ctx, g.kb, mkt.ID, dev.ID, dev.ID, 0), domain.ErrInvalidAuthGroupSibling)
	must(t, g.auths.MoveAuthGroup(ctx, g.kb, mkt.ID, dev.ID, 0, be.ID))
	if m, b := g.group(t, mkt.ID), g.group(t, be.ID); m.ParentID == nil || *m.ParentID != dev.ID || m.Position >= b.Position {
		t.Errorf("mkt under dev before be: %+v / %+v", m, b)
	}
	must(t, g.auths.MoveAuthGroup(ctx, g.kb, mkt.ID, 0, dev.ID, 0))
	if m, d := g.group(t, mkt.ID), g.group(t, dev.ID); m.ParentID != nil || m.Position <= d.Position {
		t.Errorf("mkt back on top after dev: %+v", m)
	}
	// renumbering when there is no room left between two siblings
	must(t, g.db.Model(&domain.AuthGroup{}).Where("id IN ?", []uint{dev.ID, mkt.ID}).Update("position", 5).Error)
	must(t, g.auths.MoveAuthGroup(ctx, g.kb, be.ID, 0, dev.ID, mkt.ID))
	d, b, m := g.group(t, dev.ID), g.group(t, be.ID), g.group(t, mkt.ID)
	if !(d.Position < b.Position && b.Position < m.Position) || b.ParentID != nil {
		t.Errorf("renumbered: dev %v be %v mkt %v", d.Position, b.Position, m.Position)
	}
	must(t, g.auths.MoveAuthGroup(ctx, g.kb, be.ID, dev.ID, 0, 0))

	// synced groups are read-only and take no manual sub-groups
	synced := &domain.AuthGroup{KbID: g.kb, Name: "同步部门", SyncId: "dept-1", SourceType: consts.SourceTypeWeCom, AuthIDs: pq.Int64Array{int64(a1)}}
	must(t, g.db.Create(synced).Error)
	wantErr(t, "rename synced", g.auths.UpdateAuthGroup(ctx, g.kb, synced.ID, "x", AuthGroupMemberChange{}), domain.ErrAuthGroupSynced)
	wantErr(t, "members of synced", g.auths.UpdateAuthGroup(ctx, g.kb, synced.ID, "", AuthGroupMemberChange{Add: []uint{a2}}), domain.ErrAuthGroupSynced)
	wantErr(t, "move synced", g.auths.MoveAuthGroup(ctx, g.kb, synced.ID, dev.ID, 0, 0), domain.ErrAuthGroupSynced)
	wantErr(t, "move under synced", g.auths.MoveAuthGroup(ctx, g.kb, mkt.ID, synced.ID, 0, 0), domain.ErrAuthGroupSynced)
	_, err = g.auths.CreateAuthGroup(ctx, g.kb, "x", synced.ID, nil)
	wantErr(t, "create under synced", err, domain.ErrAuthGroupSynced)
	_, err = g.auths.DeleteAuthGroup(ctx, g.kb, synced.ID)
	wantErr(t, "delete synced", err, domain.ErrAuthGroupSynced)

	// delete: refused with sub-groups; deletes the grants and reports the
	// documents that had one
	doc := g.node(t, g.kb, "", domain.NodeTypeDocument)
	doc2 := g.node(t, g.kb, "", domain.NodeTypeDocument)
	for _, ng := range []domain.NodeAuthGroup{
		{NodeID: doc, AuthGroupID: int(be.ID), Perm: consts.NodePermNameVisible},
		{NodeID: doc, AuthGroupID: int(be.ID), Perm: consts.NodePermNameVisitable},
		{NodeID: doc2, AuthGroupID: int(be.ID), Perm: consts.NodePermNameAnswerable},
		{NodeID: "deleted-" + uuid.NewString(), AuthGroupID: int(be.ID), Perm: consts.NodePermNameAnswerable},
		{NodeID: doc, AuthGroupID: int(dev.ID), Perm: consts.NodePermNameVisible},
	} {
		must(t, g.db.Create(&ng).Error)
	}
	n, err := g.auths.CountAuthGroupNodes(ctx, g.kb, be.ID)
	must(t, err)
	if n != 2 {
		t.Errorf("count nodes of be: %d", n)
	}
	if n, _ := g.auths.CountAuthGroupNodes(ctx, other, be.ID); n != 0 {
		t.Errorf("count nodes in another knowledge base: %d", n)
	}
	_, err = g.auths.DeleteAuthGroup(ctx, g.kb, dev.ID)
	wantErr(t, "delete with children", err, domain.ErrAuthGroupHasChildren)
	nodes, err := g.auths.DeleteAuthGroup(ctx, g.kb, be.ID)
	must(t, err)
	if len(nodes) != 2 {
		t.Errorf("deleted group's documents: %v", nodes)
	}
	var left int64
	must(t, g.db.Model(&domain.NodeAuthGroup{}).Where("auth_group_id = ?", be.ID).Count(&left).Error)
	if left != 0 {
		t.Errorf("%d grants left", left)
	}
	must(t, g.db.Model(&domain.NodeAuthGroup{}).Where("auth_group_id = ?", dev.ID).Count(&left).Error)
	if left != 1 {
		t.Errorf("dev's grant deleted too: %d", left)
	}
	if _, err := g.auths.GetKBAuthGroup(ctx, g.kb, be.ID); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Errorf("be still there: %v", err)
	}
	// dev has no sub-group now
	_, err = g.auths.DeleteAuthGroup(ctx, g.kb, dev.ID)
	must(t, err)
}

// 47: concurrent member additions are all kept (each update rewrites
// auth_ids from the locked row).
func TestIntegrationAuthGroupConcurrentMembers(t *testing.T) {
	g := newGroupFixture(t)
	grp, err := g.auths.CreateAuthGroup(g.ctx, g.kb, "并发", 0, nil)
	must(t, err)
	const n = 8
	ids := make([]uint, n)
	for i := range ids {
		ids[i] = g.auth(t, g.kb, fmt.Sprint("m", i))
	}
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for _, id := range ids {
		wg.Add(1)
		go func(id uint) {
			defer wg.Done()
			errs <- g.auths.UpdateAuthGroup(g.ctx, g.kb, grp.ID, "", AuthGroupMemberChange{Add: []uint{id}})
		}(id)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		must(t, err)
	}
	if got := g.group(t, grp.ID); len(got.AuthIDs) != n {
		t.Fatalf("members after %d concurrent additions: %v", n, got.AuthIDs)
	}
}

// Deleting a visitor identity takes it out of every group of the
// knowledge base in the same transaction (an id can come back for someone
// else); the other members stay, also when they are added at the same time.
func TestIntegrationDeleteAuthLeavesGroups(t *testing.T) {
	g := newGroupFixture(t)
	a, b, c := g.auth(t, g.kb, "a"), g.auth(t, g.kb, "b"), g.auth(t, g.kb, "c")
	only := mustRet[*domain.AuthGroup](t)(g.auths.CreateAuthGroup(g.ctx, g.kb, "only-a", 0, []uint{a}))
	both := mustRet[*domain.AuthGroup](t)(g.auths.CreateAuthGroup(g.ctx, g.kb, "a-and-b", 0, []uint{b, a}))
	sub := mustRet[*domain.AuthGroup](t)(g.auths.CreateAuthGroup(g.ctx, g.kb, "sub", both.ID, []uint{a}))
	without := mustRet[*domain.AuthGroup](t)(g.auths.CreateAuthGroup(g.ctx, g.kb, "b-only", 0, []uint{b}))

	// another knowledge base's identity is not deleted through this one
	other := newTreeKB(t, g.db)
	x := g.auth(t, other, "x")
	must(t, g.auths.DeleteAuth(g.ctx, g.kb, int64(x)))
	var n int64
	must(t, g.db.Model(&domain.Auth{}).Where("id = ?", x).Count(&n).Error)
	if n != 1 {
		t.Fatal("deleted another knowledge base's identity")
	}

	var wg sync.WaitGroup
	wg.Add(2)
	var errDel, errAdd error
	go func() { defer wg.Done(); errDel = g.auths.DeleteAuth(g.ctx, g.kb, int64(a)) }()
	go func() {
		defer wg.Done()
		errAdd = g.auths.UpdateAuthGroup(g.ctx, g.kb, both.ID, "", AuthGroupMemberChange{Add: []uint{c}})
	}()
	wg.Wait()
	must(t, errDel)
	must(t, errAdd)

	members := func(id uint) []uint {
		var out []uint
		for _, m := range g.group(t, id).AuthIDs {
			out = append(out, uint(m))
		}
		slices.Sort(out)
		return out
	}
	want := map[uint][]uint{only.ID: nil, both.ID: {b, c}, sub.ID: nil, without.ID: {b}}
	for id, w := range want {
		if got := members(id); !slices.Equal(got, w) {
			t.Errorf("group %d after deleting %d: %v, want %v", id, a, got, w)
		}
	}
	must(t, g.db.Model(&domain.Auth{}).Where("id = ?", a).Count(&n).Error)
	if n != 0 {
		t.Error("identity not deleted")
	}
	// the groups no longer count it
	if gs := mustRet[[]domain.AuthGroup](t)(g.auths.GetAuthGroupByAuthId(g.ctx, a)); len(gs) != 0 {
		t.Errorf("groups of the deleted identity: %d", len(gs))
	}
}

// 46 under concurrency: "X under Y" and "Y under X" at the same time leave
// no cycle (both take the knowledge base lock).
func TestIntegrationAuthGroupConcurrentMoves(t *testing.T) {
	g := newGroupFixture(t)
	for round := 0; round < 5; round++ {
		x, err := g.auths.CreateAuthGroup(g.ctx, g.kb, "x", 0, nil)
		must(t, err)
		y, err := g.auths.CreateAuthGroup(g.ctx, g.kb, "y", 0, nil)
		must(t, err)
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); _ = g.auths.MoveAuthGroup(g.ctx, g.kb, x.ID, y.ID, 0, 0) }()
		go func() { defer wg.Done(); _ = g.auths.MoveAuthGroup(g.ctx, g.kb, y.ID, x.ID, 0, 0) }()
		wg.Wait()
		gx, gy := g.group(t, x.ID), g.group(t, y.ID)
		if gx.ParentID != nil && gy.ParentID != nil {
			t.Fatalf("round %d: cycle %d <-> %d", round, x.ID, y.ID)
		}
	}
}

// txPause holds a transaction of the repository at one statement until
// released: a gorm callback registered after kind ("create", "update",
// "delete", "query") runs in that statement's transaction and, when the context
// carries the pause and the table matches, signals reached and waits.
type txPause struct {
	table   string
	reached chan struct{}
	release chan struct{}
	once    sync.Once
}

type txPauseKey struct{}

func pauseTx(t *testing.T, db *gorm.DB, kind, table string) (*txPause, context.Context) {
	t.Helper()
	p := &txPause{table: table, reached: make(chan struct{}), release: make(chan struct{})}
	name := fmt.Sprintf("it_pause_%s_%s_%s", kind, table, uuid.NewString()[:8])
	hook := func(tx *gorm.DB) {
		q, ok := tx.Statement.Context.Value(txPauseKey{}).(*txPause)
		if !ok || q != p || tx.Statement.Table != p.table || tx.Error != nil {
			return
		}
		p.once.Do(func() {
			close(p.reached)
			<-p.release
		})
	}
	switch kind {
	case "create":
		must(t, db.Callback().Create().After("gorm:create").Register(name, hook))
		t.Cleanup(func() { _ = db.Callback().Create().Remove(name) })
	case "update":
		must(t, db.Callback().Update().After("gorm:update").Register(name, hook))
		t.Cleanup(func() { _ = db.Callback().Update().Remove(name) })
	case "delete":
		must(t, db.Callback().Delete().After("gorm:delete").Register(name, hook))
		t.Cleanup(func() { _ = db.Callback().Delete().Remove(name) })
	case "query":
		must(t, db.Callback().Query().After("gorm:query").Register(name, hook))
		t.Cleanup(func() { _ = db.Callback().Query().Remove(name) })
	default:
		t.Fatalf("pause kind %q", kind)
	}
	return p, context.WithValue(context.Background(), txPauseKey{}, p)
}

// race runs first until it is paused, then second, gives second a moment
// to finish on its own (it does unless it waits for first's locks), then
// lets first commit; it returns both errors.
func race(t *testing.T, p *txPause, first, second func() error) (errFirst, errSecond error) {
	t.Helper()
	firstDone, secondDone := make(chan struct{}), make(chan struct{})
	go func() { defer close(firstDone); errFirst = first() }()
	select {
	case <-p.reached:
	case <-firstDone:
		t.Fatalf("first transaction finished without reaching the pause: %v", errFirst)
	case <-time.After(10 * time.Second):
		t.Fatal("first transaction never reached the pause")
	}
	go func() { defer close(secondDone); errSecond = second() }()
	select {
	case <-secondDone:
	case <-time.After(time.Second):
	}
	close(p.release)
	<-firstDone
	<-secondDone
	return errFirst, errSecond
}

// Deleting a visitor identity while another administrator adds it to a
// group (or creates a group with it) leaves no deleted identity in any
// group, whichever transaction gets there first. "Delete first" pauses
// DeleteAuth once it has read the groups to clean, just before it commits.
func TestIntegrationDeleteAuthRacesMemberAdd(t *testing.T) {
	g := newGroupFixture(t)
	has := func(id, a uint) bool {
		return slices.Contains([]int64(g.group(t, id).AuthIDs), int64(a))
	}
	gone := func(t *testing.T, a uint) {
		t.Helper()
		var n int64
		must(t, g.db.Model(&domain.Auth{}).Where("id = ?", a).Count(&n).Error)
		if n != 0 {
			t.Errorf("identity %d not deleted", a)
		}
		var ids []uint
		must(t, g.db.Model(&domain.AuthGroup{}).Where("kb_id = ?", g.kb).Where(g.db.IntArrayContains("auth_ids"), a).Pluck("id", &ids).Error)
		if len(ids) > 0 {
			t.Errorf("deleted identity %d still in groups %v", a, ids)
		}
	}
	// added after the delete committed: the member check refuses it
	notMember := func(t *testing.T, what string, err error) {
		t.Helper()
		wantErr(t, what, err, domain.ErrInvalidAuthMember)
	}

	t.Run("delete first, then add to a group", func(t *testing.T) {
		a := g.auth(t, g.kb, "a")
		grp := mustRet[*domain.AuthGroup](t)(g.auths.CreateAuthGroup(g.ctx, g.kb, "g", 0, nil))
		p, ctx := pauseTx(t, g.db.DB, "query", "auth_groups")
		errDel, errAdd := race(t, p,
			func() error { return g.auths.DeleteAuth(ctx, g.kb, int64(a)) },
			func() error {
				return g.auths.UpdateAuthGroup(g.ctx, g.kb, grp.ID, "", AuthGroupMemberChange{Add: []uint{a}})
			})
		must(t, errDel)
		notMember(t, "add", errAdd)
		if has(grp.ID, a) {
			t.Errorf("group %d took identity %d while it was being deleted (add: %v)", grp.ID, a, errAdd)
		}
		gone(t, a)
	})

	t.Run("delete first, then replace the members", func(t *testing.T) {
		a, b := g.auth(t, g.kb, "a"), g.auth(t, g.kb, "b")
		grp := mustRet[*domain.AuthGroup](t)(g.auths.CreateAuthGroup(g.ctx, g.kb, "g", 0, []uint{b}))
		p, ctx := pauseTx(t, g.db.DB, "query", "auth_groups")
		errDel, errSet := race(t, p,
			func() error { return g.auths.DeleteAuth(ctx, g.kb, int64(a)) },
			func() error {
				return g.auths.UpdateAuthGroup(g.ctx, g.kb, grp.ID, "", AuthGroupMemberChange{Replace: &[]uint{a, b}})
			})
		must(t, errDel)
		notMember(t, "replace", errSet)
		if has(grp.ID, a) {
			t.Errorf("group %d took identity %d while it was being deleted (replace: %v)", grp.ID, a, errSet)
		}
		gone(t, a)
	})

	t.Run("delete first, then create a group with it", func(t *testing.T) {
		a := g.auth(t, g.kb, "a")
		p, ctx := pauseTx(t, g.db.DB, "query", "auth_groups")
		var created *domain.AuthGroup
		errDel, errCreate := race(t, p,
			func() error { return g.auths.DeleteAuth(ctx, g.kb, int64(a)) },
			func() (err error) {
				created, err = g.auths.CreateAuthGroup(g.ctx, g.kb, "new", 0, []uint{a})
				return err
			})
		must(t, errDel)
		notMember(t, "create", errCreate)
		if created != nil && has(created.ID, a) {
			t.Errorf("group %d created with identity %d while it was being deleted", created.ID, a)
		}
		gone(t, a)
	})

	t.Run("add to a group first, then delete", func(t *testing.T) {
		a := g.auth(t, g.kb, "a")
		grp := mustRet[*domain.AuthGroup](t)(g.auths.CreateAuthGroup(g.ctx, g.kb, "g", 0, nil))
		p, ctx := pauseTx(t, g.db.DB, "update", "auth_groups")
		errAdd, errDel := race(t, p,
			func() error {
				return g.auths.UpdateAuthGroup(ctx, g.kb, grp.ID, "", AuthGroupMemberChange{Add: []uint{a}})
			},
			func() error { return g.auths.DeleteAuth(g.ctx, g.kb, int64(a)) })
		must(t, errAdd)
		must(t, errDel)
		if has(grp.ID, a) {
			t.Errorf("group %d keeps identity %d deleted after it was added", grp.ID, a)
		}
		gone(t, a)
	})

	t.Run("create a group with it first, then delete", func(t *testing.T) {
		a := g.auth(t, g.kb, "a")
		p, ctx := pauseTx(t, g.db.DB, "create", "auth_groups")
		var created *domain.AuthGroup
		errCreate, errDel := race(t, p,
			func() (err error) {
				created, err = g.auths.CreateAuthGroup(ctx, g.kb, "new", 0, []uint{a})
				return err
			},
			func() error { return g.auths.DeleteAuth(g.ctx, g.kb, int64(a)) })
		must(t, errCreate)
		must(t, errDel)
		if has(created.ID, a) {
			t.Errorf("group %d keeps identity %d deleted after the group was created", created.ID, a)
		}
		gone(t, a)
	})
}

// DeleteAuth only touches the groups of its own knowledge base: a group of
// another knowledge base listing the same id (ids are global, but nothing
// stops stored data from holding it) keeps it.
func TestIntegrationDeleteAuthOtherKBGroups(t *testing.T) {
	g := newGroupFixture(t)
	a := g.auth(t, g.kb, "a")
	mine := mustRet[*domain.AuthGroup](t)(g.auths.CreateAuthGroup(g.ctx, g.kb, "mine", 0, []uint{a}))
	other := newTreeKB(t, g.db)
	x := g.auth(t, other, "x")
	theirs := mustRet[*domain.AuthGroup](t)(g.auths.CreateAuthGroup(g.ctx, other, "theirs", 0, []uint{x}))
	t.Cleanup(func() { g.db.Where("kb_id = ?", other).Delete(&domain.AuthGroup{}) })
	// the member check refuses a's id in the other knowledge base: written
	// directly, as stale or imported data would be
	must(t, g.db.Model(&domain.AuthGroup{}).Where("id = ?", theirs.ID).
		Update("auth_ids", pq.Int64Array{int64(a), int64(x)}).Error)
	before := g.group(t, theirs.ID)

	// it neither reads nor locks that group: with the other group's row
	// locked elsewhere, the delete does not wait for it
	hold := g.db.Begin()
	must(t, hold.Error)
	var locked domain.AuthGroup
	must(t, hold.Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).Where("id = ?", theirs.ID).First(&locked).Error)
	ctx, cancel := context.WithTimeout(g.ctx, 3*time.Second)
	err := g.auths.DeleteAuth(ctx, g.kb, int64(a))
	cancel()
	must(t, hold.Rollback().Error)
	if err != nil {
		t.Fatalf("delete with another knowledge base's group locked: %v", err)
	}
	if got := g.group(t, mine.ID); len(got.AuthIDs) != 0 {
		t.Errorf("own group after the delete: %s", members(got))
	}
	after := g.group(t, theirs.ID)
	if members(after) != members(before) || !after.UpdatedAt.Equal(before.UpdatedAt) {
		t.Errorf("another knowledge base's group changed: %s (updated %v), was %s (updated %v)",
			members(after), after.UpdatedAt, members(before), before.UpdatedAt)
	}
}
