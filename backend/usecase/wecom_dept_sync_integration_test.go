//go:build integration

package usecase

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/samber/lo"
	"gorm.io/gorm"

	v1 "github.com/chaitin/panda-wiki/api/auth/v1"
	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/pkg/wecomauth"
	"github.com/chaitin/panda-wiki/pkg/wecomauth/wecomtest"
	pgrepo "github.com/chaitin/panda-wiki/repo/pg"
	"github.com/chaitin/panda-wiki/store/cache"
	"github.com/chaitin/panda-wiki/store/pg"
)

// indexRecorder stands in for NodeUsecase.SyncRetrievalGroups.
type indexRecorder struct {
	mu    sync.Mutex
	pages [][]string
}

func (r *indexRecorder) SyncRetrievalGroups(_ context.Context, _ string, nodeIDs []string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pages = append(r.pages, nodeIDs)
	return nil
}

func (r *indexRecorder) take() [][]string {
	r.mu.Lock()
	defer r.mu.Unlock()
	p := r.pages
	r.pages = nil
	return p
}

type deptSyncEnv struct {
	t     *testing.T
	ctx   context.Context
	db    *pg.DB
	mr    *miniredis.Miniredis
	corp  *wecomtest.Corp
	index *indexRecorder
	wecom *WecomAuthUsecase
	u     *WecomDeptSyncUsecase
	repo  *pgrepo.WecomDeptSyncRepo
	auths *pgrepo.AuthRepo
	kb    string
	// offset moves the clock of the usecases ahead of the real one
	offset atomic.Int64
}

func deptSyncMust(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// newDeptSyncEnv serves a corp over HTTP and a knowledge base with WeCom
// login. The corp has departments 1 (root), 2 研发 with 3 后端 below it, 4
// 市场, and ten active members.
func newDeptSyncEnv(t *testing.T) *deptSyncEnv {
	db := newE2EDB(t)
	t.Cleanup(func() {
		if s, err := db.DB.DB(); err == nil {
			_ = s.Close()
		}
	})
	e := &deptSyncEnv{t: t, ctx: context.Background(), db: db, mr: miniredis.RunT(t), corp: wecomtest.New(), index: &indexRecorder{}}
	e.corp.Update(func(c *wecomtest.Corp) {
		c.Departments[2] = wecomtest.Department{Name: "研发", Parent: 1, Order: 30}
		c.Departments[3] = wecomtest.Department{Name: "后端", Parent: 2, Order: 10}
		c.Departments[4] = wecomtest.Department{Name: "市场", Parent: 1, Order: 20}
		c.Members["Boss"] = &wecomtest.Member{Name: "甲", Status: 1, Departments: []int64{1}}
		for i := range 3 {
			c.Members[fmt.Sprintf("dev%d", i)] = &wecomtest.Member{Name: fmt.Sprintf("研发%d", i), Status: 1, Departments: []int64{2}}
			c.Members[fmt.Sprintf("be%d", i)] = &wecomtest.Member{Name: fmt.Sprintf("后端%d", i), Status: 1, Departments: []int64{3}}
			c.Members[fmt.Sprintf("mkt%d", i)] = &wecomtest.Member{Name: fmt.Sprintf("市场%d", i), Status: 1, Departments: []int64{4}}
		}
	})
	srv := httptest.NewServer(e.corp)
	t.Cleanup(srv.Close)
	logger := log.NewLogger(&config.Config{})
	rdb, err := cache.NewCache(&config.Config{Redis: config.RedisConfig{Addr: e.mr.Addr(), KeyPrefix: "pandawiki:"}})
	deptSyncMust(t, err)
	t.Cleanup(func() { _ = rdb.Close() })
	kbs := pgrepo.NewKnowledgeBaseRepository(db, &config.Config{}, logger, nil)
	now := func() time.Time { return time.Now().Add(time.Duration(e.offset.Load())) }
	e.wecom = newWecomAuthUsecase(config.WecomConfig{CorpID: "corp", AgentID: "1", Secret: "secret", CallbackBaseURL: "https://wiki.example.com"},
		wecomauth.New("corp", "1", "secret", srv.URL, srv.Client()), pgrepo.NewWecomAuthRepo(db, logger), redisOneTimeStore{c: rdb}, kbs, nil, logger)
	e.wecom.now = now
	e.repo = pgrepo.NewWecomDeptSyncRepo(db, logger)
	e.auths = pgrepo.NewAuthRepo(db, logger, rdb)
	e.u = newWecomDeptSyncUsecase(e.repo, rdb, e.wecom, e.index, logger)
	e.u.now = now
	e.u.statusEvery = 0
	e.u.sleep = func(ctx context.Context, _ time.Duration) error { return ctx.Err() }
	e.kb = e.newKB()
	return e
}

func (e *deptSyncEnv) newKB() string {
	e.t.Helper()
	id := uuid.NewString()
	settings := domain.AccessSettings{SourceType: consts.SourceTypeWeCom}
	settings.EnterpriseAuth.Enabled = true
	deptSyncMust(e.t, e.db.Create(&domain.KnowledgeBase{ID: id, Name: "dept sync", AccessSettings: settings, CreatedAt: time.Now(), UpdatedAt: time.Now()}).Error)
	e.t.Cleanup(func() {
		e.u.background.Wait()
		e.db.Exec("DELETE FROM node_auth_groups WHERE auth_group_id IN (SELECT id FROM auth_groups WHERE kb_id = ?)", id)
		for _, m := range []any{&domain.WecomDeptSync{}, &domain.WecomDeptGroup{}, &domain.AuthGroup{}, &domain.Auth{}, &domain.Node{}} {
			e.db.Where("kb_id = ?", id).Delete(m)
		}
		e.db.Where("id = ?", id).Delete(&domain.KnowledgeBase{})
	})
	return id
}

// tick lets the limits, the shared directory and the lock expire.
func (e *deptSyncEnv) tick() {
	e.offset.Add(int64(11 * time.Minute))
	e.mr.FastForward(11 * time.Minute)
}

func (e *deptSyncEnv) enable(kb string) *v1.AuthGroupSyncStatusResp {
	e.t.Helper()
	e.tick()
	deptSyncMust(e.t, e.u.SetEnabled(e.ctx, kb, true, "admin"))
	e.u.background.Wait()
	return e.status(kb)
}

func (e *deptSyncEnv) sync(confirm string) *v1.AuthGroupSyncStatusResp {
	e.t.Helper()
	e.tick()
	deptSyncMust(e.t, e.u.Sync(e.ctx, e.kb, confirm))
	e.u.background.Wait()
	return e.status(e.kb)
}

func (e *deptSyncEnv) status(kb string) *v1.AuthGroupSyncStatusResp {
	e.t.Helper()
	s, err := e.u.Status(e.ctx, kb)
	deptSyncMust(e.t, err)
	return s
}

func (e *deptSyncEnv) wantStatus(what string, s *v1.AuthGroupSyncStatusResp, status, reason string) {
	e.t.Helper()
	if s.Status != status || s.Reason != reason || (reason != "" && s.Message == "") {
		e.t.Fatalf("%s: status %q reason %q message %q, want %q %q", what, s.Status, s.Reason, s.Message, status, reason)
	}
}

func (e *deptSyncEnv) groups(kb string) map[int64]pgrepo.WecomSyncedGroup {
	e.t.Helper()
	list, err := e.repo.ListSyncedGroups(e.ctx, kb)
	deptSyncMust(e.t, err)
	return lo.KeyBy(list, func(g pgrepo.WecomSyncedGroup) int64 { return g.DepartmentID })
}

func (e *deptSyncEnv) identities(kb string) map[string]pgrepo.WecomIdentity {
	e.t.Helper()
	list, err := e.repo.ListWecomIdentities(e.ctx, kb)
	deptSyncMust(e.t, err)
	return lo.KeyBy(list, func(i pgrepo.WecomIdentity) string { return i.UserID })
}

// outline renders the synced groups: department<parent:name[members], ! when
// disabled.
func (e *deptSyncEnv) outline(kb string) string {
	e.t.Helper()
	groups := e.groups(kb)
	dept := lo.MapEntries(groups, func(d int64, g pgrepo.WecomSyncedGroup) (uint, int64) { return g.ID, d })
	names := lo.MapEntries(e.identities(kb), func(u string, i pgrepo.WecomIdentity) (int64, string) { return int64(i.ID), u })
	keys := lo.Keys(groups)
	slices.Sort(keys)
	return strings.Join(lo.Map(keys, func(d int64, _ int) string {
		g := groups[d]
		m := lo.Map(g.AuthIDs, func(id int64, _ int) string { return names[id] })
		slices.Sort(m)
		return fmt.Sprintf("%d<%d:%s[%s]%s", d, dept[g.ParentID], g.Name, strings.Join(m, " "), lo.Ternary(g.Disabled, "!", ""))
	}), " ")
}

func (e *deptSyncEnv) wantOutline(what, want string) {
	e.t.Helper()
	if got := e.outline(e.kb); got != want {
		e.t.Fatalf("%s:\n got %s\nwant %s", what, got, want)
	}
}

const deptSyncStart = "1<0:示例公司[boss] 2<1:研发[dev0 dev1 dev2] 3<2:后端[be0 be1 be2] 4<1:市场[mkt0 mkt1 mkt2]"

// The first round creates the groups and an identity for everybody, the
// next one changes nothing; every change in WeCom ends up in the groups,
// with the counts shown.
func TestIntegrationWecomDeptSyncChanges(t *testing.T) {
	e := newDeptSyncEnv(t)
	early, err := e.wecom.store.UpsertKBAuth(e.ctx, e.kb, "dev0", "192.0.2.1", domain.AuthUserInfo{Username: "研发0"})
	deptSyncMust(t, err)
	manual, err := e.auths.CreateAuthGroup(e.ctx, e.kb, "手工组", 0, []uint{early.ID})
	deptSyncMust(t, err)

	if s := e.status(e.kb); s.Enabled || s.Status != "" || !s.Available {
		t.Fatalf("before: %+v", s)
	}
	if err := e.u.Sync(e.ctx, e.kb, ""); !errors.Is(err, domain.ErrWecomDeptSyncOff) {
		t.Fatalf("sync while off: %v", err)
	}
	s := e.enable(e.kb)
	e.wantStatus("first round", s, domain.WecomDeptSyncStatusSuccess, "")
	e.wantOutline("first round", deptSyncStart)
	if s.Departments != 4 || s.Members != 10 || s.LastSuccessAt == nil || s.FinishedAt == nil || s.Trigger != "manual" ||
		s.Result != (v1.AuthGroupSyncResult{GroupsCreated: 4, MembersJoined: 10}) {
		t.Fatalf("first round: %+v", s)
	}
	ids := e.identities(e.kb)
	if len(ids) != 10 || ids["dev0"].ID != early.ID {
		t.Fatalf("identities: %v", ids)
	}
	groups := e.groups(e.kb)

	if s := e.sync(""); s.Result != (v1.AuthGroupSyncResult{}) || s.Status != domain.WecomDeptSyncStatusSuccess {
		t.Fatalf("nothing changed: %+v", s)
	}

	step := func(what string, change func(c *wecomtest.Corp), want string, result v1.AuthGroupSyncResult) {
		t.Helper()
		e.corp.Update(change)
		s := e.sync("")
		e.wantStatus(what, s, domain.WecomDeptSyncStatusSuccess, "")
		e.wantOutline(what, want)
		if s.Result != result {
			t.Errorf("%s: result %+v, want %+v", what, s.Result, result)
		}
	}
	step("a member joins, one is in two departments", func(c *wecomtest.Corp) {
		c.Members["dev3"] = &wecomtest.Member{Name: "研发3", Status: 1, Departments: []int64{2, 4}}
	}, "1<0:示例公司[boss] 2<1:研发[dev0 dev1 dev2 dev3] 3<2:后端[be0 be1 be2] 4<1:市场[dev3 mkt0 mkt1 mkt2]", v1.AuthGroupSyncResult{MembersJoined: 1})
	step("a member changes department", func(c *wecomtest.Corp) { c.Members["dev3"].Departments = []int64{3} },
		"1<0:示例公司[boss] 2<1:研发[dev0 dev1 dev2] 3<2:后端[be0 be1 be2 dev3] 4<1:市场[mkt0 mkt1 mkt2]", v1.AuthGroupSyncResult{MembersMoved: 1})
	step("left, disabled", func(c *wecomtest.Corp) { delete(c.Members, "dev3"); c.Members["be2"].Status = 2 },
		"1<0:示例公司[boss] 2<1:研发[dev0 dev1 dev2] 3<2:后端[be0 be1] 4<1:市场[mkt0 mkt1 mkt2]", v1.AuthGroupSyncResult{MembersLeft: 2})
	step("enabled again, outside the visible range", func(c *wecomtest.Corp) { c.Members["be2"].Status = 1; c.Members["mkt2"].Hidden = true },
		"1<0:示例公司[boss] 2<1:研发[dev0 dev1 dev2] 3<2:后端[be0 be1 be2] 4<1:市场[mkt0 mkt1]", v1.AuthGroupSyncResult{MembersJoined: 1, MembersLeft: 1})
	step("visible again, not activated", func(c *wecomtest.Corp) { c.Members["mkt2"].Hidden = false; c.Members["mkt0"].Status = 4 },
		"1<0:示例公司[boss] 2<1:研发[dev0 dev1 dev2] 3<2:后端[be0 be1 be2] 4<1:市场[mkt1 mkt2]", v1.AuthGroupSyncResult{MembersJoined: 1, MembersLeft: 1})
	step("activated, and a new name", func(c *wecomtest.Corp) { c.Members["mkt0"].Status = 1; c.Members["dev1"].Name = "新名字" },
		deptSyncStart, v1.AuthGroupSyncResult{MembersJoined: 1})
	if n := e.identities(e.kb)["dev1"].Name; n != "新名字" {
		t.Errorf("name of a member: %q", n)
	}
	step("department renamed and moved", func(c *wecomtest.Corp) {
		c.Departments[3] = wecomtest.Department{Name: "服务端", Parent: 4}
	}, "1<0:示例公司[boss] 2<1:研发[dev0 dev1 dev2] 3<4:服务端[be0 be1 be2] 4<1:市场[mkt0 mkt1 mkt2]", v1.AuthGroupSyncResult{GroupsRenamed: 1, GroupsMoved: 1})
	step("department created", func(c *wecomtest.Corp) {
		c.Departments[5] = wecomtest.Department{Name: "前端", Parent: 2}
		c.Members["dev0"].Departments = []int64{5}
	}, "1<0:示例公司[boss] 2<1:研发[dev1 dev2] 3<4:服务端[be0 be1 be2] 4<1:市场[mkt0 mkt1 mkt2] 5<2:前端[dev0]", v1.AuthGroupSyncResult{GroupsCreated: 1, MembersMoved: 1})
	step("department deleted", func(c *wecomtest.Corp) {
		delete(c.Departments, 5)
		c.Members["dev0"].Departments = []int64{2}
	}, "1<0:示例公司[boss] 2<1:研发[dev0 dev1 dev2] 3<4:服务端[be0 be1 be2] 4<1:市场[mkt0 mkt1 mkt2] 5<2:前端[]!", v1.AuthGroupSyncResult{GroupsDisabled: 1, MembersMoved: 1})
	step("department restored", func(c *wecomtest.Corp) {
		c.Departments[5] = wecomtest.Department{Name: "前端", Parent: 2}
		c.Members["dev0"].Departments = []int64{5}
	}, "1<0:示例公司[boss] 2<1:研发[dev1 dev2] 3<4:服务端[be0 be1 be2] 4<1:市场[mkt0 mkt1 mkt2] 5<2:前端[dev0]", v1.AuthGroupSyncResult{GroupsRestored: 1, MembersMoved: 1})
	// the parent out of the visible range: its child is a top-level group
	step("parent not visible", func(c *wecomtest.Corp) { delete(c.Departments, 1); delete(c.Members, "Boss") },
		"1<0:示例公司[]! 2<0:研发[dev1 dev2] 3<4:服务端[be0 be1 be2] 4<0:市场[mkt0 mkt1 mkt2] 5<2:前端[dev0]", v1.AuthGroupSyncResult{GroupsDisabled: 1, GroupsMoved: 2, MembersLeft: 1})

	for d, g := range e.groups(e.kb) {
		if d <= 4 && g.ID != groups[d].ID {
			t.Errorf("department %d got another group", d)
		}
	}
	after := e.identities(e.kb)
	for u, i := range ids {
		if after[u].ID != i.ID {
			t.Errorf("identity of %s changed", u)
		}
	}
	m, err := e.auths.GetKBAuthGroup(e.ctx, e.kb, manual.ID)
	deptSyncMust(t, err)
	if m.Name != "手工组" || len(m.AuthIDs) != 1 || m.AuthIDs[0] != int64(early.ID) || m.ParentID != nil {
		t.Errorf("manual group changed: %+v", m)
	}
}

// Whatever could make people look absent stops the round before its first
// write: groups, members, identities and the numbers of the last round stay.
func TestIntegrationWecomDeptSyncProtections(t *testing.T) {
	for _, c := range []struct {
		name, status, reason string
		change               func(c *wecomtest.Corp)
	}{
		{"department list fails", domain.WecomDeptSyncStatusFailed, domain.WecomDeptSyncReasonUnavailable, func(c *wecomtest.Corp) {
			c.Fail = func(path string, _ url.Values) int { return lo.Ternary(path == "/cgi-bin/department/list", -1, 0) }
		}},
		{"members of one department fail", domain.WecomDeptSyncStatusFailed, domain.WecomDeptSyncReasonUnavailable, func(c *wecomtest.Corp) {
			c.Fail = func(path string, q url.Values) int {
				return lo.Ternary(path == "/cgi-bin/user/simplelist" && q.Get("department_id") == "3", -1, 0)
			}
		}},
		{"status of one member fails", domain.WecomDeptSyncStatusFailed, domain.WecomDeptSyncReasonUnavailable, func(c *wecomtest.Corp) {
			c.Fail = func(path string, q url.Values) int {
				return lo.Ternary(path == "/cgi-bin/user/get" && q.Get("userid") == "be1", -1, 0)
			}
		}},
		{"rate limited", domain.WecomDeptSyncStatusFailed, domain.WecomDeptSyncReasonLimited, func(c *wecomtest.Corp) {
			c.Fail = func(path string, _ url.Values) int { return lo.Ternary(path == "/cgi-bin/user/get", 45009, 0) }
		}},
		{"permission refused", domain.WecomDeptSyncStatusFailed, domain.WecomDeptSyncReasonForbidden, func(c *wecomtest.Corp) {
			c.Fail = func(path string, _ url.Values) int { return lo.Ternary(path == "/cgi-bin/department/list", 60020, 0) }
		}},
		{"no departments", domain.WecomDeptSyncStatusBlocked, domain.WecomDeptSyncReasonNoDepartments, func(c *wecomtest.Corp) { clear(c.Departments) }},
		{"no members", domain.WecomDeptSyncStatusBlocked, domain.WecomDeptSyncReasonNoMembers, func(c *wecomtest.Corp) { clear(c.Members) }},
		{"nobody active", domain.WecomDeptSyncStatusBlocked, domain.WecomDeptSyncReasonNoMembers, func(c *wecomtest.Corp) {
			for _, m := range c.Members {
				m.Status = 2
			}
		}},
		{"成员授权模式", domain.WecomDeptSyncStatusBlocked, domain.WecomDeptSyncReasonAllInRoot, func(c *wecomtest.Corp) { c.MemberAuthorized = true }},
		{"everybody only in the root department", domain.WecomDeptSyncStatusBlocked, domain.WecomDeptSyncReasonAllInRoot, func(c *wecomtest.Corp) {
			for _, m := range c.Members {
				m.Departments = []int64{1}
			}
		}},
		{"30% fewer members", domain.WecomDeptSyncStatusBlocked, domain.WecomDeptSyncReasonDrop, func(c *wecomtest.Corp) {
			delete(c.Members, "be0")
			c.Members["be1"].Status = 2
			c.Members["be2"].Hidden = true
		}},
		{"30% fewer departments", domain.WecomDeptSyncStatusBlocked, domain.WecomDeptSyncReasonDrop, func(c *wecomtest.Corp) {
			delete(c.Departments, 3)
			delete(c.Departments, 4)
			for i := range 3 {
				c.Members[fmt.Sprintf("be%d", i)].Departments = []int64{2}
				c.Members[fmt.Sprintf("mkt%d", i)].Departments = []int64{2}
			}
		}},
		{"30% other members instead", domain.WecomDeptSyncStatusBlocked, domain.WecomDeptSyncReasonDrop, func(c *wecomtest.Corp) {
			for i := range 3 {
				delete(c.Members, fmt.Sprintf("be%d", i))
				c.Members[fmt.Sprintf("other%d", i)] = &wecomtest.Member{Name: "别人", Status: 1, Departments: []int64{3}}
			}
		}},
		{"30% other departments instead", domain.WecomDeptSyncStatusBlocked, domain.WecomDeptSyncReasonDrop, func(c *wecomtest.Corp) {
			for i, d := range []int64{3, 4} {
				c.Departments[d+10] = c.Departments[d]
				delete(c.Departments, d)
				for n := range 3 {
					c.Members[fmt.Sprintf("%s%d", []string{"be", "mkt"}[i], n)].Departments = []int64{d + 10}
				}
			}
		}},
		{"too many members in a department", domain.WecomDeptSyncStatusBlocked, domain.WecomDeptSyncReasonTooManyMembers, func(c *wecomtest.Corp) {
			for i := range domain.MaxAuthGroupMembers + 1 {
				c.Members[fmt.Sprintf("x%d", i)] = &wecomtest.Member{Name: "x", Status: 1, Departments: []int64{2}}
			}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newDeptSyncEnv(t)
			first := e.enable(e.kb)
			e.wantOutline("before", deptSyncStart)
			// a harmless change that must not be applied either
			e.corp.Update(func(corp *wecomtest.Corp) {
				corp.Departments[2] = wecomtest.Department{Name: "改名", Parent: 1, Order: 30}
				corp.Members["new"] = &wecomtest.Member{Name: "新人", Status: 1, Departments: []int64{2}}
				corp.Members["new2"] = &wecomtest.Member{Name: "新人", Status: 5, Departments: []int64{2}}
				c.change(corp)
				if c.reason == domain.WecomDeptSyncReasonDrop {
					delete(corp.Members, "new")
				}
			})
			s := e.sync("")
			e.wantStatus(c.name, s, c.status, c.reason)
			e.wantOutline("after", deptSyncStart)
			if n := len(e.identities(e.kb)); n != 10 {
				t.Errorf("%d identities, want 10", n)
			}
			if s.Departments != first.Departments || s.Members != first.Members || s.Result != first.Result || !s.LastSuccessAt.Equal(*first.LastSuccessAt) {
				t.Errorf("the last applied round is not shown any more: %+v", s)
			}
			if (s.Pending != nil) != (c.reason == domain.WecomDeptSyncReasonDrop) {
				t.Errorf("pending: %+v", s.Pending)
			}
			// only a reduction can be confirmed
			if c.reason != domain.WecomDeptSyncReasonDrop {
				e.tick()
				if err := e.u.Sync(e.ctx, e.kb, "any"); !errors.Is(err, ErrWecomDeptSyncConfirm) {
					t.Errorf("confirmed: %v", err)
				}
			}
		})
	}
}

// Just below the threshold the round is applied.
func TestIntegrationWecomDeptSyncSmallReduction(t *testing.T) {
	e := newDeptSyncEnv(t)
	e.enable(e.kb)
	e.corp.Update(func(c *wecomtest.Corp) {
		delete(c.Members, "be0")
		delete(c.Members, "mkt0")
		delete(c.Departments, 3)
		c.Members["be1"].Departments = []int64{2}
		c.Members["be2"].Departments = []int64{2}
	})
	e.wantStatus("20% members, 25% departments", e.sync(""), domain.WecomDeptSyncStatusSuccess, "")
	e.wantOutline("after", "1<0:示例公司[boss] 2<1:研发[be1 be2 dev0 dev1 dev2] 3<2:后端[]! 4<1:市场[mkt1 mkt2]")
}

// A large reduction shows what would go; it is applied only with the token
// of exactly that reduction.
func TestIntegrationWecomDeptSyncConfirm(t *testing.T) {
	e := newDeptSyncEnv(t)
	e.enable(e.kb)
	doc := e.grant(e.kb, e.groups(e.kb)[3].ID)
	e.corp.Update(func(c *wecomtest.Corp) {
		delete(c.Departments, 3)
		for i := range 3 {
			delete(c.Members, fmt.Sprintf("be%d", i))
		}
	})
	s := e.sync("")
	e.wantStatus("held back", s, domain.WecomDeptSyncStatusBlocked, domain.WecomDeptSyncReasonDrop)
	p := s.Pending
	if p == nil || p.DepartmentsBefore != 4 || p.DepartmentsAfter != 3 || p.MembersBefore != 10 || p.MembersAfter != 7 ||
		p.RemovedDepartments != 1 || !slices.Equal(p.RemovedDepartmentNames, []string{"后端"}) ||
		p.RemovedMembers != 3 || !slices.Equal(p.RemovedMemberNames, []string{"后端0", "后端1", "后端2"}) || p.GrantedNodes != 1 {
		t.Fatalf("pending: %+v", p)
	}
	// another token starts nothing, so it is no way around the limit of
	// rounds by hand either
	e.corp.Calls("/cgi-bin/user/get")
	for _, token := range []string{"0123", p.Token[1:], p.Token + "0"} {
		if err := e.u.Sync(e.ctx, e.kb, token); !errors.Is(err, ErrWecomDeptSyncConfirm) {
			t.Errorf("token %q: %v", token, err)
		}
	}
	e.u.background.Wait()
	if n := e.corp.Calls("/cgi-bin/user/get"); n != 0 || e.mr.Exists("pandawiki:"+deptSyncConfirmKeyPrefix+e.kb) {
		t.Errorf("wrong token: %d calls", n)
	}
	e.wantOutline("wrong token", deptSyncStart)

	// one more left since the administrator looked
	e.corp.Update(func(c *wecomtest.Corp) { delete(c.Members, "mkt0") })
	// (the limit of rounds by hand is separate, a confirmation has its own)
	deptSyncMust(t, e.u.Sync(e.ctx, e.kb, p.Token))
	e.u.background.Wait()
	s = e.status(e.kb)
	e.wantStatus("changed since", s, domain.WecomDeptSyncStatusBlocked, domain.WecomDeptSyncReasonDrop)
	e.wantOutline("changed since", deptSyncStart)
	if s.Pending.RemovedMembers != 4 || s.Pending.Token == p.Token {
		t.Fatalf("pending: %+v", s.Pending)
	}
	if err := e.u.Sync(e.ctx, e.kb, s.Pending.Token); !errors.Is(err, ErrWecomDeptSyncTooOften) {
		t.Fatalf("confirmed twice at once: %v", err)
	}
	e.index.take()
	s = e.sync(s.Pending.Token)
	e.wantStatus("confirmed", s, domain.WecomDeptSyncStatusSuccess, "")
	e.wantOutline("confirmed", "1<0:示例公司[boss] 2<1:研发[dev0 dev1 dev2] 3<2:后端[]! 4<1:市场[mkt1 mkt2]")
	if s.Pending != nil || s.Members != 6 || s.Result.GroupsDisabled != 1 || s.Result.MembersLeft != 4 {
		t.Fatalf("confirmed: %+v", s)
	}
	if got := e.index.take(); len(got) != 1 || !slices.Equal(got[0], []string{doc}) {
		t.Errorf("index updates: %v", got)
	}
	// the confirmation was for this one round
	e.corp.Update(func(c *wecomtest.Corp) { delete(c.Members, "mkt1"); delete(c.Members, "mkt2") })
	e.tick()
	if err := e.u.Sync(e.ctx, e.kb, p.Token); !errors.Is(err, ErrWecomDeptSyncConfirm) {
		t.Errorf("old token: %v", err)
	}
	e.wantStatus("next reduction", e.sync(""), domain.WecomDeptSyncStatusBlocked, domain.WecomDeptSyncReasonDrop)
}

// grant creates a document of kb open to the members of groups only.
func (e *deptSyncEnv) grant(kb string, groups ...uint) string {
	e.t.Helper()
	id := uuid.NewString()
	partial := consts.NodeAccessPermPartial
	deptSyncMust(e.t, e.db.Create(&domain.Node{ID: id, KBID: kb, Name: "d", Type: domain.NodeTypeDocument, Position: 1, EditTime: time.Now(),
		Permissions: domain.NodePermissions{Visible: partial, Visitable: partial, Answerable: partial}}).Error)
	for _, g := range groups {
		for _, perm := range domain.NodePermNames {
			deptSyncMust(e.t, e.db.Create(&domain.NodeAuthGroup{NodeID: id, AuthGroupID: int(g), Perm: perm}).Error)
		}
	}
	return id
}

// One failed call among many does not cost the round.
func TestIntegrationWecomDeptSyncRetries(t *testing.T) {
	e := newDeptSyncEnv(t)
	failed := map[string]int{}
	e.corp.Update(func(c *wecomtest.Corp) {
		c.Fail = func(path string, q url.Values) int {
			if u := q.Get("userid"); path == "/cgi-bin/user/get" && failed[u] < 2 {
				failed[u]++
				return -1
			}
			return 0
		}
	})
	e.wantStatus("two failures per member", e.enable(e.kb), domain.WecomDeptSyncStatusSuccess, "")
	e.wantOutline("two failures per member", deptSyncStart)
	// a refusal is not tried again: it would only make the limit worse
	e.corp.Update(func(c *wecomtest.Corp) {
		c.Fail = func(path string, _ url.Values) int { return lo.Ternary(path == "/cgi-bin/user/get", 45009, 0) }
	})
	e.corp.Calls("/cgi-bin/user/get")
	e.sync("")
	if n := e.corp.Calls("/cgi-bin/user/get"); n > deptSyncStatusConcurrency {
		t.Errorf("%d calls after the rate limit was hit", n)
	}
}

// login signs userID in to kb through the OAuth callback.
func (e *deptSyncEnv) login(kb, userID string) *domain.Auth {
	e.t.Helper()
	to, err := e.wecom.ShareAuthURL(e.ctx, kb, "https://wiki.example.com/x", "nonce", false)
	deptSyncMust(e.t, err)
	parsed, err := url.Parse(to)
	deptSyncMust(e.t, err)
	auth, _, err := e.wecom.ShareCallback(e.ctx, "", userID, parsed.Query().Get("state"), "nonce", "192.0.2.9")
	deptSyncMust(e.t, err)
	return auth
}

// Signing in uses the prepared identity and corrects the person's groups at
// once; it is not undone by a round that read the directory before.
func TestIntegrationWecomDeptSyncLoginCorrects(t *testing.T) {
	e := newDeptSyncEnv(t)
	other := e.newKB() // switched off
	e.enable(e.kb)
	prepared := e.identities(e.kb)["dev0"].ID
	a := e.login(e.kb, "dev0")
	if a.ID != prepared || !a.HasLoggedIn() {
		t.Fatalf("login: identity %d (%v), prepared %d", a.ID, a.LastLoginTime, prepared)
	}
	e.wantOutline("same departments", deptSyncStart)
	e.corp.Update(func(c *wecomtest.Corp) { c.Members["dev0"].Departments = []int64{4} })
	e.login(e.kb, "Dev0")
	e.wantOutline("moved", "1<0:示例公司[boss] 2<1:研发[dev1 dev2] 3<2:后端[be0 be1 be2] 4<1:市场[dev0 mkt0 mkt1 mkt2]")
	e.login(other, "dev1")
	if len(e.groups(other)) != 0 {
		t.Error("groups in a knowledge base that is off")
	}
	// "成员授权模式" gives the root department for everybody: says nothing
	e.corp.Update(func(c *wecomtest.Corp) { c.MemberAuthorized = true })
	e.login(e.kb, "dev0")
	e.wantOutline("only the root department", "1<0:示例公司[boss] 2<1:研发[dev1 dev2] 3<2:后端[be0 be1 be2] 4<1:市场[dev0 mkt0 mkt1 mkt2]")
	e.corp.Update(func(c *wecomtest.Corp) { c.MemberAuthorized = false })

	// a round reads the directory, then dev1 changes department and signs
	// in, then the round writes
	reading, resume := make(chan struct{}), make(chan struct{})
	var once sync.Once
	e.corp.Update(func(c *wecomtest.Corp) {
		c.Before = func(path string, q url.Values) {
			if path == "/cgi-bin/user/get" && q.Get("userid") == "mkt2" {
				once.Do(func() { close(reading); <-resume })
			}
		}
	})
	e.tick()
	deptSyncMust(t, e.u.Sync(e.ctx, e.kb, ""))
	<-reading
	if s := e.status(e.kb); s.Status != domain.WecomDeptSyncStatusRunning {
		t.Errorf("status during a round: %+v", s)
	}
	e.corp.Update(func(c *wecomtest.Corp) {
		c.Members["dev1"].Departments = []int64{3}
		c.Members["late"] = &wecomtest.Member{Name: "刚入职", Status: 1, Departments: []int64{2}}
	})
	e.login(e.kb, "dev1")
	e.login(e.kb, "late")
	close(resume)
	e.u.background.Wait()
	e.wantStatus("round during the login", e.status(e.kb), domain.WecomDeptSyncStatusSuccess, "")
	e.wantOutline("login during a round", "1<0:示例公司[boss] 2<1:研发[dev2 late] 3<2:后端[be0 be1 be2 dev1] 4<1:市场[dev0 mkt0 mkt1 mkt2]")
	e.sync("")
	e.wantOutline("next round", "1<0:示例公司[boss] 2<1:研发[dev2 late] 3<2:后端[be0 be1 be2 dev1] 4<1:市场[dev0 mkt0 mkt1 mkt2]")
}

// The corp is read once for all knowledge bases, without a database
// connection, and a knowledge base that is off, or without WeCom login, is
// left alone.
func TestIntegrationWecomDeptSyncHourly(t *testing.T) {
	e := newDeptSyncEnv(t)
	kbs := []string{e.kb, e.newKB(), e.newKB()}
	off, noLogin := e.newKB(), e.newKB()
	for _, kb := range append(kbs[1:], noLogin) {
		_, _, err := e.repo.SetEnabled(e.ctx, kb, true, "")
		deptSyncMust(t, err)
	}
	deptSyncMust(t, e.db.Model(&domain.KnowledgeBase{}).Where("id = ?", noLogin).Update("access_settings", domain.AccessSettings{}).Error)
	_, _, err := e.repo.SetEnabled(e.ctx, e.kb, true, "")
	deptSyncMust(t, err)

	sqlDB, err := e.db.DB.DB()
	deptSyncMust(t, err)
	var busy atomic.Int32
	e.corp.Update(func(c *wecomtest.Corp) {
		c.Before = func(string, url.Values) { busy.Add(int32(sqlDB.Stats().InUse)) }
	})
	e.u.syncHourly()
	for _, kb := range kbs {
		if got := e.outline(kb); got != deptSyncStart {
			t.Errorf("%s: %s", kb, got)
		}
		if s := e.status(kb); s.Trigger != domain.WecomDeptSyncTriggerSchedule || s.Status != domain.WecomDeptSyncStatusSuccess {
			t.Errorf("%+v", s)
		}
	}
	if d, m, s := e.corp.Calls("/cgi-bin/department/list"), e.corp.Calls("/cgi-bin/user/simplelist"), e.corp.Calls("/cgi-bin/user/get"); d != 1 || m != 4 || s != 10 {
		t.Errorf("WeCom calls: %d department lists, %d member lists, %d members; want 1, 4, 10", d, m, s)
	}
	if busy.Load() != 0 {
		t.Errorf("a database connection was in use during %d WeCom calls", busy.Load())
	}
	if len(e.outline(off)) != 0 || len(e.outline(noLogin)) != 0 {
		t.Error("groups in a knowledge base that is off or has no WeCom login")
	}
	s := e.status(noLogin)
	e.wantStatus("no WeCom login", s, domain.WecomDeptSyncStatusFailed, domain.WecomDeptSyncReasonLoginOff)
	if s.Available {
		t.Error("available without WeCom login")
	}
	if err := e.u.SetEnabled(e.ctx, noLogin, true, ""); !errors.Is(err, ErrWecomNotEnabledForKB) {
		t.Errorf("switched on without WeCom login: %v", err)
	}

	// the hour is claimed: another process, or a restart, does not run again
	// (the departments may come from the shared directory, the status of
	// the members is asked every round)
	e.u.syncHourly()
	if n := e.corp.Calls("/cgi-bin/user/get"); n != 0 {
		t.Errorf("a second round in the same hour")
	}
	e.offset.Add(int64(time.Hour))
	e.u.syncHourly()
	if n := e.corp.Calls("/cgi-bin/department/list"); n != 1 {
		t.Errorf("%d rounds in the next hour, want 1", n)
	}
}

// One round at a time, and a limit per knowledge base for rounds by hand.
func TestIntegrationWecomDeptSyncLockAndLimit(t *testing.T) {
	e := newDeptSyncEnv(t)
	other := e.newKB()
	_, _, err := e.repo.SetEnabled(e.ctx, other, true, "")
	deptSyncMust(t, err)
	e.enable(e.kb)
	if err := e.u.Sync(e.ctx, e.kb, ""); !errors.Is(err, ErrWecomDeptSyncTooOften) {
		t.Fatalf("again at once: %v", err)
	}
	if e.mr.Exists("pandawiki:" + deptSyncLockKey) {
		t.Fatal("lock kept")
	}
	e.tick()

	reading, resume := make(chan struct{}), make(chan struct{})
	var once sync.Once
	e.corp.Update(func(c *wecomtest.Corp) {
		c.Before = func(string, url.Values) { once.Do(func() { close(reading); <-resume }) }
	})
	deptSyncMust(t, e.u.Sync(e.ctx, e.kb, ""))
	if s := e.status(e.kb); s.Status != domain.WecomDeptSyncStatusRunning {
		t.Errorf("status right after the start: %+v", s)
	}
	<-reading
	// another process of the same deployment
	second := newWecomDeptSyncUsecase(e.repo, e.u.cache, e.wecom, e.index, log.NewLogger(&config.Config{}))
	if err := second.Sync(e.ctx, other, ""); !errors.Is(err, ErrWecomDeptSyncRunning) {
		t.Errorf("two rounds at once: %v", err)
	}
	if ttl := e.mr.TTL("pandawiki:" + deptSyncLockKey); ttl <= 0 || ttl > deptSyncLockTTL {
		t.Errorf("lock lifetime %v", ttl)
	}
	// a refused start does not use up the limit
	if e.mr.Exists("pandawiki:" + deptSyncManualKeyPrefix + other) {
		t.Error("limit used by a refused start")
	}
	close(resume)
	e.u.background.Wait()
	if e.mr.Exists("pandawiki:" + deptSyncLockKey) {
		t.Error("lock kept after the round")
	}

	// Redis gone: refused, nothing runs without the lock
	e.mr.SetError("down")
	if err := e.u.Sync(e.ctx, other, ""); err == nil {
		t.Error("started without a lock")
	}
	e.corp.Calls("/cgi-bin/department/list")
	e.offset.Add(int64(time.Hour))
	e.u.syncHourly()
	if n := e.corp.Calls("/cgi-bin/department/list"); n != 0 {
		t.Error("hourly round without a lock")
	}
	e.mr.SetError("")
}

// holdRound makes the next round stop at its first WeCom call until the
// returned function is called; reading is closed once it is there.
func (e *deptSyncEnv) holdRound() (reading chan struct{}, release func()) {
	reading, resume := make(chan struct{}), make(chan struct{})
	var once sync.Once
	e.corp.Update(func(c *wecomtest.Corp) {
		c.Before = func(string, url.Values) { once.Do(func() { close(reading); <-resume }) }
	})
	return reading, func() { close(resume) }
}

// Switched on while another round is running: the first round waits for its
// turn, which the status says, unless it is switched off again meanwhile.
func TestIntegrationWecomDeptSyncFirstRoundWaits(t *testing.T) {
	e := newDeptSyncEnv(t)
	e.u.sleep = func(ctx context.Context, _ time.Duration) error { return sleepCtx(ctx, time.Millisecond) }
	other, dropped := e.newKB(), e.newKB()
	reading, release := e.holdRound()
	deptSyncMust(t, e.u.SetEnabled(e.ctx, e.kb, true, "admin"))
	<-reading
	for _, kb := range []string{other, dropped} {
		deptSyncMust(t, e.u.SetEnabled(e.ctx, kb, true, "admin"))
		if s := e.status(kb); !s.Enabled || s.Status != domain.WecomDeptSyncStatusQueued {
			t.Errorf("switched on during another round: %+v", s)
		}
	}
	deptSyncMust(t, e.u.SetEnabled(e.ctx, other, false, "admin"))
	if s := e.status(other); s.Enabled || s.Status != "" {
		t.Errorf("switched off while waiting: %+v", s)
	}
	deptSyncMust(t, e.u.SetEnabled(e.ctx, other, true, "admin"))
	deptSyncMust(t, e.u.SetEnabled(e.ctx, dropped, false, "admin"))
	if len(e.groups(other)) != 0 {
		t.Error("two rounds at once")
	}
	release()
	e.u.background.Wait()
	for _, kb := range []string{e.kb, other} {
		e.wantStatus("after waiting", e.status(kb), domain.WecomDeptSyncStatusSuccess, "")
		if got := e.outline(kb); got != deptSyncStart {
			t.Errorf("%s: %s", kb, got)
		}
	}
	if s := e.status(dropped); s.Status != "" || len(e.groups(dropped)) != 0 {
		t.Errorf("switched off for good: %+v", s)
	}
	if e.mr.Exists("pandawiki:" + deptSyncLockKey) {
		t.Error("lock kept")
	}

	// Redis is away for a moment: the round starts once it is back
	e.mr.SetError("down")
	deptSyncMust(t, e.u.SetEnabled(e.ctx, dropped, true, "admin"))
	if s := e.status(dropped); s.Status != domain.WecomDeptSyncStatusQueued {
		t.Errorf("without redis: %+v", s)
	}
	e.mr.SetError("")
	e.u.background.Wait()
	if got := e.outline(dropped); got != deptSyncStart {
		t.Errorf("redis is back: %s", got)
	}

	// so is the database: it is tried again
	deptSyncMust(t, e.u.SetEnabled(e.ctx, dropped, false, "admin"))
	var refused atomic.Bool
	deptSyncMust(t, e.db.Callback().Update().Before("gorm:update").Register("refuse_once", func(tx *gorm.DB) {
		if m, ok := tx.Statement.Dest.(map[string]any); ok && m["status"] == domain.WecomDeptSyncStatusRunning && refused.CompareAndSwap(false, true) {
			_ = tx.AddError(errors.New("database is away"))
		}
	}))
	deptSyncMust(t, e.u.SetEnabled(e.ctx, dropped, true, "admin"))
	e.u.background.Wait()
	if got := e.outline(dropped); !refused.Load() || got != deptSyncStart {
		t.Errorf("database is back (refused: %v): %s", refused.Load(), got)
	}
}

// Switched off and on again right after a round: everybody is back at once,
// the limit of rounds by hand does not count. Switching on what is on
// already starts nothing, so it is no way around that limit.
func TestIntegrationWecomDeptSyncOnAgainAtOnce(t *testing.T) {
	e := newDeptSyncEnv(t)
	e.enable(e.kb)
	deptSyncMust(t, e.u.SetEnabled(e.ctx, e.kb, false, "admin"))
	e.wantOutline("off", "1<0:示例公司[]! 2<1:研发[]! 3<2:后端[]! 4<1:市场[]!")
	deptSyncMust(t, e.u.SetEnabled(e.ctx, e.kb, true, "admin"))
	e.u.background.Wait()
	e.wantStatus("on again", e.status(e.kb), domain.WecomDeptSyncStatusSuccess, "")
	e.wantOutline("on again", deptSyncStart)

	e.corp.Calls("/cgi-bin/user/get")
	e.tick()
	deptSyncMust(t, e.u.SetEnabled(e.ctx, e.kb, true, "admin"))
	e.u.background.Wait()
	if n := e.corp.Calls("/cgi-bin/user/get"); n != 0 {
		t.Errorf("%d calls although it was on already", n)
	}
}

// A knowledge base that waits is done by whatever round comes first, and
// not again.
func TestIntegrationWecomDeptSyncWaitsForHourly(t *testing.T) {
	e := newDeptSyncEnv(t)
	wake := make(chan struct{})
	e.u.sleep = func(context.Context, time.Duration) error { <-wake; return nil }
	deptSyncMust(t, e.mr.Set("pandawiki:"+deptSyncLockKey, "another process"))
	deptSyncMust(t, e.u.SetEnabled(e.ctx, e.kb, true, "admin"))
	if s := e.status(e.kb); s.Status != domain.WecomDeptSyncStatusQueued {
		t.Errorf("waiting: %+v", s)
	}
	// a round that began before it was switched off and on again does not
	// take the new entry out of the queue
	entry := e.u.queued(e.kb)
	deptSyncMust(t, e.u.SetEnabled(e.ctx, e.kb, false, "admin"))
	deptSyncMust(t, e.u.SetEnabled(e.ctx, e.kb, true, "admin"))
	e.u.dequeue(e.kb, entry)
	if s := e.status(e.kb); s.Status != domain.WecomDeptSyncStatusQueued {
		t.Errorf("switched off and on again: %+v", s)
	}
	e.mr.Del("pandawiki:" + deptSyncLockKey)
	e.u.syncHourly()
	e.wantStatus("hourly round", e.status(e.kb), domain.WecomDeptSyncStatusSuccess, "")
	e.wantOutline("hourly round", deptSyncStart)
	e.corp.Calls("/cgi-bin/user/get")
	close(wake)
	e.u.background.Wait()
	if n := e.corp.Calls("/cgi-bin/user/get"); n != 0 {
		t.Errorf("%d calls for a second round", n)
	}
}

// A round interrupted at any time writes nothing more: switched off, or the
// lock taken over by another process.
func TestIntegrationWecomDeptSyncInterrupted(t *testing.T) {
	e := newDeptSyncEnv(t)
	e.enable(e.kb)
	pause := func(act func()) {
		t.Helper()
		reading, resume := make(chan struct{}), make(chan struct{})
		var once sync.Once
		e.corp.Update(func(c *wecomtest.Corp) {
			c.Before = func(path string, _ url.Values) {
				if path == "/cgi-bin/user/get" {
					once.Do(func() { close(reading); <-resume })
				}
			}
		})
		e.tick()
		deptSyncMust(t, e.u.Sync(e.ctx, e.kb, ""))
		<-reading
		act()
		close(resume)
		e.u.background.Wait()
	}
	e.corp.Update(func(c *wecomtest.Corp) { c.Members["dev0"].Departments = []int64{4} })
	pause(func() {
		ok, err := e.repo.StartRun(e.ctx, e.kb, "another", domain.WecomDeptSyncTriggerSchedule, time.Now())
		if err != nil || !ok {
			t.Fatal(ok, err)
		}
	})
	e.wantOutline("another process took over", deptSyncStart)
	e.wantStatus("its process is gone", e.status(e.kb), domain.WecomDeptSyncStatusFailed, domain.WecomDeptSyncReasonInterrupted)

	pause(func() { deptSyncMust(t, e.u.SetEnabled(e.ctx, e.kb, false, "")) })
	e.wantOutline("switched off", "1<0:示例公司[]! 2<1:研发[]! 3<2:后端[]! 4<1:市场[]!")
	if s := e.status(e.kb); s.Enabled || s.Status != "" || s.Members != 0 || s.LastSuccessAt != nil {
		t.Errorf("switched off: %+v", s)
	}
	if n := len(e.identities(e.kb)); n != 10 {
		t.Errorf("%d identities after switching off, want 10", n)
	}
	// on again: nothing to compare with, everybody back in the same groups
	e.corp.Update(func(c *wecomtest.Corp) {
		c.Before = nil
		delete(c.Departments, 3)
		for i := range 3 {
			delete(c.Members, fmt.Sprintf("be%d", i))
		}
	})
	e.wantStatus("on again", e.enable(e.kb), domain.WecomDeptSyncStatusSuccess, "")
	e.wantOutline("on again", "1<0:示例公司[boss] 2<1:研发[dev1 dev2] 3<2:后端[]! 4<1:市场[dev0 mkt0 mkt1 mkt2]")
}

// A round that stops between any two transactions never leaves somebody in a
// department (or below one) they neither were in nor are to be in, and the
// next round completes it.
func TestIntegrationWecomDeptSyncStopsBetweenWrites(t *testing.T) {
	e := newDeptSyncEnv(t)
	m := meterSQL(t, e.db.DB)
	e.enable(e.kb)
	// the departments of everybody, with those above
	in := func() map[string]map[int64]bool {
		groups := e.groups(e.kb)
		byID := lo.MapEntries(groups, func(_ int64, g pgrepo.WecomSyncedGroup) (uint, pgrepo.WecomSyncedGroup) { return g.ID, g })
		out := map[string]map[int64]bool{}
		for u, i := range e.identities(e.kb) {
			out[u] = map[int64]bool{}
			for _, g := range groups {
				if !slices.Contains(g.AuthIDs, int64(i.ID)) {
					continue
				}
				for ok := true; ok; g, ok = byID[g.ParentID] {
					out[u][g.DepartmentID] = true
				}
			}
		}
		return out
	}
	// 后端 moves from 研发 to 市场; at the same time one leaves it for 研发
	// and one joins it from 市场
	reorganize := func(back bool) {
		e.corp.Update(func(c *wecomtest.Corp) {
			c.Departments[3] = wecomtest.Department{Name: "后端", Parent: lo.Ternary[int64](back, 2, 4), Order: 10}
			c.Members["be1"].Departments = []int64{lo.Ternary[int64](back, 3, 2)}
			c.Members["mkt1"].Departments = []int64{lo.Ternary[int64](back, 4, 3)}
			c.Members["dev1"].Departments = []int64{lo.Ternary[int64](back, 2, 4)}
		})
	}
	before := in()
	reorganize(false)
	e.sync("")
	after := in()
	reorganize(true)
	e.sync("")
	stopped := 0
	for n := 1; ; n++ {
		reorganize(false)
		m.take()
		m.mu.Lock()
		m.refuseAfter = n
		m.mu.Unlock()
		e.tick()
		deptSyncMust(t, e.u.start(e.ctx, e.kb, ""))
		e.u.background.Wait()
		m.mu.Lock()
		m.refuseAfter = 0
		m.mu.Unlock()
		for u, departments := range in() {
			for d := range departments {
				if !before[u][d] && !after[u][d] {
					t.Errorf("stopped after %d transactions: %s has department %d", n, u, d)
				}
			}
		}
		s := e.status(e.kb)
		if s.Status == domain.WecomDeptSyncStatusSuccess {
			break
		}
		if s.Status != domain.WecomDeptSyncStatusFailed || s.Message == "" {
			t.Errorf("stopped after %d transactions: %+v", n, s)
		}
		stopped++
		e.sync("")
		if got := in(); !reflect.DeepEqual(got, after) {
			t.Fatalf("stopped after %d transactions, the next round: %v\nwant %v", n, got, after)
		}
		reorganize(true)
		e.sync("")
	}
	if stopped < 2 {
		t.Errorf("stopped %d times only", stopped)
	}
}

// A confirmed reduction that is interrupted between any two transactions is
// completed by the next hourly round without another confirmation, and the
// page says so meanwhile. Only what was confirmed: a further reduction waits
// for its own.
func TestIntegrationWecomDeptSyncConfirmedInterrupted(t *testing.T) {
	e := newDeptSyncEnv(t)
	m := meterSQL(t, e.db.DB)
	refuseAfter := func(n int) {
		m.take()
		m.mu.Lock()
		defer m.mu.Unlock()
		m.refuseAfter = n
	}
	e.enable(e.kb)
	// 后端 goes with its people, one of them and one of 市场 change to 研发
	reorganize := func(back bool) {
		e.corp.Update(func(c *wecomtest.Corp) {
			if back {
				c.Departments[3] = wecomtest.Department{Name: "后端", Parent: 2, Order: 10}
			} else {
				delete(c.Departments, 3)
			}
			for i := range 3 {
				c.Members[fmt.Sprintf("be%d", i)] = &wecomtest.Member{Name: fmt.Sprintf("后端%d", i), Status: lo.Ternary(back || i == 0, 1, 2),
					Departments: []int64{lo.Ternary[int64](back, 3, 2)}}
			}
			c.Members["mkt0"].Departments = []int64{lo.Ternary[int64](back, 4, 2)}
			c.Members["mkt1"].Status = lo.Ternary(back, 1, 2)
		})
	}
	const want = "1<0:示例公司[boss] 2<1:研发[be0 dev0 dev1 dev2 mkt0] 3<2:后端[]! 4<1:市场[mkt2]"
	hourly := func() *v1.AuthGroupSyncStatusResp {
		e.tick()
		e.offset.Add(int64(time.Hour))
		e.mr.FastForward(time.Hour)
		e.u.syncHourly()
		return e.status(e.kb)
	}
	hold := func(what string) *v1.AuthGroupSyncPending {
		t.Helper()
		s := e.sync("")
		e.wantStatus(what, s, domain.WecomDeptSyncStatusBlocked, domain.WecomDeptSyncReasonDrop)
		if s.Pending == nil {
			t.Fatalf("%s: nothing to confirm", what)
		}
		return s.Pending
	}
	// its process is gone while it reads WeCom: nothing was written, and it
	// has to be confirmed again
	reorganize(false)
	p := hold("before it is confirmed")
	reading, release := e.holdRound()
	e.tick()
	deptSyncMust(t, e.u.Sync(e.ctx, e.kb, p.Token))
	<-reading
	_, err := e.repo.StartRun(e.ctx, e.kb, "gone", domain.WecomDeptSyncTriggerManual, time.Now())
	deptSyncMust(t, err)
	release()
	e.u.background.Wait()
	if s := e.status(e.kb); s.Status != domain.WecomDeptSyncStatusFailed || s.Message != deptSyncUnconfirmedMessage || s.Pending == nil || s.Pending.Token != p.Token {
		t.Fatalf("not begun: %+v", s)
	}
	e.wantOutline("not begun", deptSyncStart)
	e.wantStatus("not begun, next round", hourly(), domain.WecomDeptSyncStatusBlocked, domain.WecomDeptSyncReasonDrop)
	e.wantOutline("not begun, next round", deptSyncStart)
	reorganize(true)
	e.sync("")

	interrupted, partly := 0, 0
	for n := 1; ; n++ {
		reorganize(false)
		p := hold(fmt.Sprintf("round %d", n))
		refuseAfter(n)
		s := e.sync(p.Token)
		refuseAfter(0)
		if s.Status == domain.WecomDeptSyncStatusSuccess {
			e.wantOutline("not interrupted", want)
			break
		}
		if e.outline(e.kb) != deptSyncStart {
			partly++
		}
		if s.Message == deptSyncUnconfirmedMessage {
			// PostgreSQL counts single statements as transactions too: the
			// confirmation itself was not stored
			e.wantOutline("not begun", deptSyncStart)
		} else {
			interrupted++
			// its process is gone (database gone: the outcome is not stored)
			if s.Status != domain.WecomDeptSyncStatusFailed || !strings.Contains(s.Message, deptSyncConfirmedMessage) || s.Pending != nil {
				t.Fatalf("interrupted after %d transactions: %+v", n, s)
			}
			// a round that cannot read WeCom in between changes nothing
			e.corp.Update(func(c *wecomtest.Corp) {
				c.Fail = func(path string, _ url.Values) int { return lo.Ternary(path == "/cgi-bin/department/list", 60020, 0) }
			})
			before := e.outline(e.kb)
			if s := e.sync(""); s.Status == domain.WecomDeptSyncStatusSuccess || !strings.Contains(s.Message, deptSyncConfirmedMessage) {
				t.Fatalf("WeCom refused: %+v", s)
			}
			e.wantOutline("WeCom refused", before)
			e.corp.Update(func(c *wecomtest.Corp) { c.Fail = nil })
			s = hourly()
			e.wantStatus(fmt.Sprintf("the round after one interrupted after %d transactions", n), s, domain.WecomDeptSyncStatusSuccess, "")
			if s.Pending != nil || s.Message != "" || s.Departments != 3 || s.Members != 7 || s.Trigger != domain.WecomDeptSyncTriggerSchedule {
				t.Fatalf("completed: %+v", s)
			}
			e.wantOutline("completed", want)
		}
		reorganize(true)
		if s := e.sync(""); s.Status != domain.WecomDeptSyncStatusSuccess {
			t.Fatalf("back: %+v", s)
		}
		e.wantOutline("back", deptSyncStart)
	}
	if interrupted < 2 || partly < 2 {
		t.Errorf("interrupted %d times, %d of them with something written", interrupted, partly)
	}

	// more people are gone when the next round comes: they were not confirmed
	reorganize(true)
	e.sync("")
	reorganize(false)
	p = hold("again")
	refuseAfter(3)
	e.sync(p.Token)
	refuseAfter(0)
	e.corp.Update(func(c *wecomtest.Corp) {
		for _, u := range []string{"dev0", "dev1", "dev2"} {
			c.Members[u].Status = 2
		}
	})
	before := e.outline(e.kb)
	s := hourly()
	e.wantStatus("a further reduction", s, domain.WecomDeptSyncStatusBlocked, domain.WecomDeptSyncReasonDrop)
	if s.Pending == nil || strings.Contains(s.Message, deptSyncConfirmedMessage) {
		t.Fatalf("a further reduction: %+v", s)
	}
	e.wantOutline("a further reduction", before)
	e.wantStatus("confirmed too", e.sync(s.Pending.Token), domain.WecomDeptSyncStatusSuccess, "")
	e.wantOutline("confirmed too", "1<0:示例公司[boss] 2<1:研发[be0 mkt0] 3<2:后端[]! 4<1:市场[mkt2]")
	// done: the next reduction needs a confirmation again
	e.corp.Update(func(c *wecomtest.Corp) { c.Members["be0"].Status = 2; c.Members["mkt0"].Status = 2 })
	hold("after it was completed")
}

// A process that lost the lock (Redis restarted, the process was paused)
// gives its round up.
func TestIntegrationWecomDeptSyncLosesLock(t *testing.T) {
	e := newDeptSyncEnv(t)
	e.enable(e.kb)
	e.u.lockRenew = 5 * time.Millisecond
	e.corp.Update(func(c *wecomtest.Corp) {
		c.Members["dev0"].Departments = []int64{4}
		var once sync.Once
		c.Before = func(path string, _ url.Values) {
			if path == "/cgi-bin/user/get" {
				once.Do(func() {
					_ = e.mr.Set("pandawiki:"+deptSyncLockKey, "another")
					time.Sleep(200 * time.Millisecond)
				})
			}
		}
	})
	s := e.sync("")
	if s.Status != domain.WecomDeptSyncStatusFailed {
		t.Errorf("%+v", s)
	}
	e.wantOutline("lock lost", deptSyncStart)
	if v, _ := e.mr.Get("pandawiki:" + deptSyncLockKey); v != "another" {
		t.Errorf("the lock of the other process is gone: %q", v)
	}
}

// Grants stay when a department goes, and the retrieval index is updated in
// pages for the documents whose groups moved, were disabled or restored.
func TestIntegrationWecomDeptSyncIndexPages(t *testing.T) {
	e := newDeptSyncEnv(t)
	e.enable(e.kb)
	g := e.groups(e.kb)
	const docs = deptSyncIndexPage + 20
	nodes, grants := []domain.Node{}, []domain.NodeAuthGroup{}
	for range docs {
		id := uuid.NewString()
		nodes = append(nodes, domain.Node{ID: id, KBID: e.kb, Name: "d", Type: domain.NodeTypeDocument, EditTime: time.Now()})
		for _, perm := range domain.NodePermNames {
			grants = append(grants, domain.NodeAuthGroup{NodeID: id, AuthGroupID: int(g[4].ID), Perm: perm})
		}
	}
	deptSyncMust(t, e.db.CreateInBatches(&nodes, 200).Error)
	deptSyncMust(t, e.db.CreateInBatches(&grants, 200).Error)
	e.sync("")
	if got := e.index.take(); len(got) != 0 {
		t.Fatalf("index updates without a change: %d", len(got))
	}
	e.corp.Update(func(c *wecomtest.Corp) {
		delete(c.Departments, 4)
		for i := range 3 {
			c.Members[fmt.Sprintf("mkt%d", i)].Departments = []int64{2}
		}
	})
	e.wantStatus("department gone", e.sync(""), domain.WecomDeptSyncStatusSuccess, "")
	pages := e.index.take()
	if len(pages) != 2 || len(pages[0]) != deptSyncIndexPage || len(pages[1]) != 20 || len(lo.Uniq(slices.Concat(pages...))) != docs {
		t.Fatalf("index pages: %v", lo.Map(pages, func(p []string, _ int) int { return len(p) }))
	}
	var left int64
	deptSyncMust(t, e.db.Model(&domain.NodeAuthGroup{}).Where("auth_group_id = ?", g[4].ID).Count(&left).Error)
	if left != docs*3 {
		t.Errorf("%d grants left, want %d", left, docs*3)
	}
	deptSyncMust(t, e.u.SetEnabled(e.ctx, e.kb, false, ""))
	e.u.background.Wait()
	if n := len(slices.Concat(e.index.take()...)); n != 0 {
		t.Errorf("%d documents of a group that was disabled before updated again", n)
	}
	deptSyncMust(t, e.db.Model(&domain.NodeAuthGroup{}).Where("auth_group_id = ?", g[4].ID).Count(&left).Error)
	if left != docs*3 {
		t.Errorf("%d grants left after switching off, want %d", left, docs*3)
	}
}

// Nothing but names, accounts and departments is stored for people who never
// signed in, or shown.
func TestIntegrationWecomDeptSyncPrivacy(t *testing.T) {
	e := newDeptSyncEnv(t)
	e.enable(e.kb)
	e.corp.Update(func(c *wecomtest.Corp) {
		delete(c.Members, "dev0")
		delete(c.Members, "dev1")
		delete(c.Members, "dev2")
	})
	s := e.sync("")
	e.wantStatus("held back", s, domain.WecomDeptSyncStatusBlocked, domain.WecomDeptSyncReasonDrop)
	shown, err := json.Marshal(s)
	deptSyncMust(t, err)
	var stored []string
	deptSyncMust(t, e.db.Model(&domain.Auth{}).Where("kb_id = ?", e.kb).Pluck("user_info", &stored).Error)
	if len(stored) != 10 {
		t.Fatalf("%d identities", len(stored))
	}
	detail, err := (&AuthGroupUsecase{authRepo: e.auths}).Detail(e.ctx, e.kb, e.groups(e.kb)[2].ID, true)
	deptSyncMust(t, err)
	if len(detail.Auths) != 3 || !detail.Auths[0].NeverLoggedIn || detail.Auths[0].Account == "" || detail.Auths[0].OutOfSync {
		t.Errorf("detail: %+v", detail.Auths)
	}
	members, err := json.Marshal(detail)
	deptSyncMust(t, err)
	all := string(shown) + strings.Join(stored, "") + string(members)
	for u := range e.identities(e.kb) {
		for _, p := range wecomtest.Private(u) {
			if strings.Contains(strings.ToLower(all), p) {
				t.Errorf("%s stored or shown", p)
			}
		}
	}
}
