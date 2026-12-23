package usecase

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/pkg/wecomauth"
)

// fakeDirAPI is fakeWecomAPI that also reads the directory.
type fakeDirAPI struct {
	*fakeWecomAPI
	mu      sync.Mutex
	depts   []wecomauth.Department
	members map[int64][]wecomauth.DepartmentMember
	dirErr  error
	// block: department reads wait for it to be closed
	block     chan struct{}
	deptReads atomic.Int32
}

func (f *fakeDirAPI) GetUser(ctx context.Context, id string) (*wecomauth.User, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.fakeWecomAPI.GetUser(ctx, id)
}

func (f *fakeDirAPI) ListDepartments(context.Context) ([]wecomauth.Department, error) {
	f.deptReads.Add(1)
	if f.block != nil {
		<-f.block
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.depts, f.dirErr
}

func (f *fakeDirAPI) ListDepartmentMembers(_ context.Context, id int64) ([]wecomauth.DepartmentMember, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.members[id], nil
}

func (f *fakeDirAPI) getUserHits() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.fakeWecomAPI.getUserHits
}

// newPickerUsecase: a corp with two members named 张三 in different
// departments, a member who left, a disabled one, the administrator, and
// lisi already in testKB.
func newPickerUsecase(t *testing.T) (*WecomAuthUsecase, *fakeDirAPI, *fakeMembers) {
	t.Helper()
	_, base, store := newTestWecomUsecase(t, testWecomConfig())
	base.users["zhangsan2"] = &wecomauth.User{UserID: "zhangsan2", Name: "张三", Status: 1, Email: "zs2@corp.example"}
	base.users["disabled"] = &wecomauth.User{UserID: "disabled", Name: "张三停用", Status: 2}
	base.users["wangwu"] = &wecomauth.User{UserID: "wangwu", Name: "王五", Status: 1}
	api := &fakeDirAPI{
		fakeWecomAPI: base,
		depts: []wecomauth.Department{
			{ID: 1, Name: "示例公司"},
			{ID: 2, Name: "研发中心", ParentID: 1, Order: 20},
			{ID: 7, Name: "前端组", ParentID: 2},
			{ID: 3, Name: "销售部", ParentID: 1, Order: 10},
		},
		members: map[int64][]wecomauth.DepartmentMember{
			1: {{UserID: "boss", Name: "老板", Department: []int64{1}}},
			7: {{UserID: "zhangsan", Name: "张三", Department: []int64{7}}, {UserID: "quit", Name: "离职", Department: []int64{7}}},
			3: {{UserID: "zhangsan2", Name: "张三", Department: []int64{3}}, {UserID: "lisi", Name: "李四", Department: []int64{3}},
				{UserID: "disabled", Name: "张三停用", Department: []int64{3}}, {UserID: "wangwu", Name: "王五", Department: []int64{3}}},
		},
	}
	u := newWecomAuthUsecase(testWecomConfig(), api, store, &memOneTime{}, fakeKBs{}, nil, log.NewLogger(&config.Config{}))
	members := newFakeMembers()
	members.users["lisi"] = &domain.User{ID: "uid-lisi", Account: "wecom:lisi", Role: consts.UserRoleUser}
	members.kbs["uid-lisi|"+testKB] = consts.UserKBPermissionDocManage
	SetConsoleMemberStoreForTest(u, members)
	return u, api, members
}

func ids(ms []WecomPickerMember) []string {
	var out []string
	for _, m := range ms {
		out = append(out, m.WecomUserID)
	}
	return out
}

func TestWecomPickerSearch(t *testing.T) {
	u, _, _ := newPickerUsecase(t)
	ctx := context.Background()

	// same name: told apart by department and userid; a disabled member
	// matching the keyword is not shown
	r, err := u.SearchWecomMembers(ctx, testKB, " 张三 ", 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := ids(r.Members); !slices.Equal(got, []string{"zhangsan", "zhangsan2"}) || r.Matched != 3 {
		t.Fatalf("search 张三: %v (matched %d)", got, r.Matched)
	}
	if d := r.Members[0].Departments; !slices.Equal(d, []string{"研发中心 / 前端组"}) {
		t.Errorf("departments of zhangsan: %v", d)
	}
	if d := r.Members[1].Departments; !slices.Equal(d, []string{"销售部"}) {
		t.Errorf("departments of zhangsan2: %v", d)
	}

	// by userid, case-insensitive; exact match first
	r, err = u.SearchWecomMembers(ctx, testKB, "ZhangSan2", 0)
	if err != nil || !slices.Equal(ids(r.Members), []string{"zhangsan2"}) {
		t.Fatalf("search by userid: %v %v", r, err)
	}
	r, _ = u.SearchWecomMembers(ctx, testKB, "zhangsan", 0)
	if !slices.Equal(ids(r.Members), []string{"zhangsan", "zhangsan2"}) {
		t.Fatalf("exact first: %v", ids(r.Members))
	}

	// a member who left (status 5) is not shown
	if r, _ := u.SearchWecomMembers(ctx, testKB, "离职", 0); len(r.Members) != 0 || r.Matched != 1 {
		t.Fatalf("member who left shown: %+v", r)
	}

	// already in the knowledge base, and the administrator, are marked
	r, _ = u.SearchWecomMembers(ctx, testKB, "李四", 0)
	if len(r.Members) != 1 || !r.Members[0].Added || r.Members[0].Admin {
		t.Fatalf("lisi: %+v", r.Members)
	}
	r, _ = u.SearchWecomMembers(ctx, testKBOther, "李四", 0)
	if len(r.Members) != 1 || r.Members[0].Added {
		t.Fatalf("lisi in another kb: %+v", r.Members)
	}
	r, _ = u.SearchWecomMembers(ctx, testKB, "boss", 0)
	if len(r.Members) != 1 || !r.Members[0].Admin || !slices.Equal(r.Members[0].Departments, []string{"示例公司"}) {
		t.Fatalf("boss: %+v", r.Members)
	}

	// nothing found is an empty list, not an error
	if r, err := u.SearchWecomMembers(ctx, testKB, "赵六", 0); err != nil || r.Members == nil || len(r.Members) != 0 {
		t.Fatalf("no match: %+v %v", r, err)
	}
	if _, err := u.SearchWecomMembers(ctx, testKB, "  ", 0); !errors.Is(err, ErrWecomPickerNoQuery) {
		t.Fatalf("empty keyword: %v", err)
	}
}

func TestWecomPickerDepartment(t *testing.T) {
	u, _, _ := newPickerUsecase(t)
	ctx := context.Background()
	v, err := u.WecomDirectory(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, d := range v.Departments {
		names = append(names, fmt.Sprintf("%d:%s:%d", d.ID, d.Name, d.MemberCount))
	}
	// counts include the sub-departments
	if !slices.Equal(names, []string{"1:示例公司:7", "2:研发中心:2", "7:前端组:2", "3:销售部:4"}) || v.MemberCount != 7 || v.AllInRoot {
		t.Fatalf("directory: %v %d %v", names, v.MemberCount, v.AllInRoot)
	}
	r, err := u.SearchWecomMembers(ctx, testKB, "", 3)
	if err != nil {
		t.Fatal(err)
	}
	// by name; the disabled member left out
	if got := ids(r.Members); !slices.Equal(got, []string{"zhangsan2", "lisi", "wangwu"}) && !slices.Equal(got, []string{"lisi", "wangwu", "zhangsan2"}) {
		t.Fatalf("department 3: %v", got)
	}
	r, _ = u.SearchWecomMembers(ctx, testKB, "王", 3)
	if !slices.Equal(ids(r.Members), []string{"wangwu"}) {
		t.Fatalf("department 3 filtered: %v", ids(r.Members))
	}
	if _, err := u.SearchWecomMembers(ctx, testKB, "", 99); !errors.Is(err, ErrWecomPickerNoDept) {
		t.Fatalf("unknown department: %v", err)
	}
	// a department with members only in its sub-departments lists them
	r, _ = u.SearchWecomMembers(ctx, testKB, "", 2)
	if !slices.Equal(ids(r.Members), []string{"zhangsan"}) || r.Matched != 2 || r.Truncated {
		t.Fatalf("研发中心: %+v", r)
	}
	r, _ = u.SearchWecomMembers(ctx, testKB, "", 1)
	if got := ids(r.Members); len(got) != 5 || r.Matched != 7 {
		t.Fatalf("the whole corp: %v %d", got, r.Matched)
	}

	// more than wecomPickerDeptLimit in a department and its
	// sub-departments: the first ones by name, said to be truncated
	u, api, _ := newPickerUsecase(t)
	for i := range wecomPickerDeptLimit + 5 {
		id := fmt.Sprintf("m%03d", i)
		api.users[id] = &wecomauth.User{UserID: id, Name: id, Status: 1}
		api.members[7] = append(api.members[7], wecomauth.DepartmentMember{UserID: id, Name: id, Department: []int64{7}})
	}
	r, err = u.SearchWecomMembers(ctx, testKB, "", 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Members) != wecomPickerDeptLimit || !r.Truncated || r.Matched != wecomPickerDeptLimit+7 || r.Members[0].WecomUserID != "m000" {
		t.Fatalf("truncated: %d members, matched %d, truncated %v", len(r.Members), r.Matched, r.Truncated)
	}
}

// The directory is read once per TTL, at most once at a time; a refresh
// reads again unless the last read is very recent. Member statuses are
// remembered as long.
func TestWecomPickerDirectoryCache(t *testing.T) {
	u, api, _ := newPickerUsecase(t)
	now := time.Now()
	u.now = func() time.Time { return now }
	ctx := context.Background()

	api.block = make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := u.WecomDirectory(ctx, i%2 == 0); err != nil {
				t.Error(err)
			}
		}()
	}
	time.Sleep(100 * time.Millisecond)
	close(api.block)
	wg.Wait()
	if n := api.deptReads.Load(); n != 1 {
		t.Fatalf("concurrent reads: %d, want 1", n)
	}
	api.block = nil

	if _, err := u.SearchWecomMembers(ctx, testKB, "张三", 0); err != nil {
		t.Fatal(err)
	}
	hits := api.getUserHits()
	if _, err := u.SearchWecomMembers(ctx, testKB, "张三", 0); err != nil || api.getUserHits() != hits {
		t.Fatalf("statuses asked again: %d -> %d (%v)", hits, api.getUserHits(), err)
	}
	if n := api.deptReads.Load(); n != 1 {
		t.Fatalf("directory read again within the TTL: %d", n)
	}

	// refresh right after a read: the read is reused
	_, _ = u.WecomDirectory(ctx, true)
	if n := api.deptReads.Load(); n != 1 {
		t.Fatalf("refresh within %s read again", wecomDirectoryMinRefresh)
	}
	now = now.Add(wecomDirectoryMinRefresh + time.Second)
	_, _ = u.WecomDirectory(ctx, true)
	if n := api.deptReads.Load(); n != 2 {
		t.Fatalf("refresh: %d reads", n)
	}
	now = now.Add(wecomDirectoryTTL + time.Second)
	_, _ = u.SearchWecomMembers(ctx, testKB, "张三", 0)
	if n := api.deptReads.Load(); n != 3 || api.getUserHits() == hits {
		t.Fatalf("after the TTL: %d reads, statuses %d -> %d", n, hits, api.getUserHits())
	}
}

// A WeCom failure is an error that says so, never "nobody found".
func TestWecomPickerWecomErrors(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		err  error
		want error
	}{
		{&wecomauth.APIError{Code: 45009, Message: "api freq out of limit"}, ErrWecomDirectoryLimited},
		{&wecomauth.APIError{Code: 60020, Message: "not allow to access from your ip"}, ErrWecomDirectoryForbidden},
		{errors.New("dial tcp: i/o timeout"), ErrWecomDirectoryUnavailable},
	} {
		u, api, _ := newPickerUsecase(t)
		api.dirErr = c.err
		if _, err := u.WecomDirectory(ctx, false); !errors.Is(err, c.want) {
			t.Errorf("%v: directory err = %v", c.err, err)
		}
		if r, err := u.SearchWecomMembers(ctx, testKB, "张三", 0); !errors.Is(err, c.want) || r != nil {
			t.Errorf("%v: search = %+v %v", c.err, r, err)
		}
	}

	// the status check fails: an error, not an empty list
	u, api, _ := newPickerUsecase(t)
	api.down = true
	if r, err := u.SearchWecomMembers(ctx, testKB, "张三", 0); !errors.Is(err, ErrWecomUnavailable) || r != nil {
		t.Fatalf("status check down: %+v %v", r, err)
	}
	api.down = false
	// a failed check is not remembered as "not active"
	now := time.Now().Add(wecomLookupErrorTTL + time.Second)
	u.now = func() time.Time { return now }
	if r, err := u.SearchWecomMembers(ctx, testKB, "张三", 0); err != nil || len(r.Members) != 2 {
		t.Fatalf("after WeCom is back: %+v %v", r, err)
	}
}

func TestWecomPickerOff(t *testing.T) {
	ctx := context.Background()
	// WeCom login to the admin console not configured
	cfg := testWecomConfig()
	cfg.AdminUserIDs = nil
	_, base, store := newTestWecomUsecase(t, cfg)
	u := newWecomAuthUsecase(cfg, &fakeDirAPI{fakeWecomAPI: base}, store, &memOneTime{}, fakeKBs{}, nil, log.NewLogger(&config.Config{}))
	SetConsoleMemberStoreForTest(u, newFakeMembers())
	if _, err := u.SearchWecomMembers(ctx, testKB, "张三", 0); !errors.Is(err, ErrWecomAdminDisabled) {
		t.Fatalf("search: %v", err)
	}
	if _, err := u.InviteConsoleMembers(ctx, testKB, []string{"zhangsan"}, consts.UserKBPermissionDocManage); !errors.Is(err, ErrWecomAdminDisabled) {
		t.Fatalf("batch: %v", err)
	}
	// a WeCom client that cannot read the directory
	u2, _, _ := newTestWecomUsecase(t, testWecomConfig())
	SetConsoleMemberStoreForTest(u2, newFakeMembers())
	if _, err := u2.WecomDirectory(ctx, false); !errors.Is(err, ErrWecomDirectoryOff) {
		t.Fatalf("no directory: %v", err)
	}
}

// Each member is added on its own: refusals do not stop the others.
func TestWecomBatchInvite(t *testing.T) {
	u, _, members := newPickerUsecase(t)
	ctx := context.Background()
	if _, err := u.WecomDirectory(ctx, false); err != nil { // names of members WeCom refuses come from it
		t.Fatal(err)
	}
	res, err := u.InviteConsoleMembers(ctx, testKB,
		[]string{"zhangsan", "ZhangSan", "quit", "boss", "lisi", "bad id", "disabled", "zhangsan2", "ghost"}, consts.UserKBPermissionDocManage)
	if err != nil {
		t.Fatal(err)
	}
	want := []struct {
		id, name string
		err      error
	}{
		{"zhangsan", "张三", nil},
		{"quit", "离职", ErrWecomMemberInactive},
		{"boss", "老板", ErrWecomMemberIsAdmin},
		{"lisi", "李四", ErrWecomMemberExists},
		{"bad id", "bad id", ErrWecomInvalidUserID},
		{"disabled", "张三停用", ErrWecomMemberInactive},
		{"zhangsan2", "张三", nil},
		{"ghost", "ghost", ErrWecomMemberInactive},
	}
	if len(res) != len(want) {
		t.Fatalf("results: %+v", res)
	}
	for i, w := range want {
		r := res[i]
		if r.WecomUserID != w.id || r.Name != w.name || !errors.Is(r.Err, w.err) || (w.err == nil) != (r.Err == nil) {
			t.Errorf("result %d: %+v, want %+v", i, r, w)
		}
	}
	for _, id := range []string{"zhangsan", "zhangsan2"} {
		if p := members.kbs["uid-"+id+"|"+testKB]; p != consts.UserKBPermissionDocManage {
			t.Errorf("%s: perm %q", id, p)
		}
	}
	for _, id := range []string{"quit", "boss", "disabled", "ghost"} {
		if _, ok := members.users[id]; ok {
			t.Errorf("account created for %s", id)
		}
	}

	// at most WecomBatchInviteMax distinct members
	var many []string
	for i := 0; i <= WecomBatchInviteMax; i++ {
		many = append(many, fmt.Sprintf("m%d", i))
	}
	if _, err := u.InviteConsoleMembers(ctx, testKB, many, consts.UserKBPermissionDocManage); !errors.Is(err, ErrWecomBatchTooMany) {
		t.Fatalf("51 members: %v", err)
	}
	if _, err := u.InviteConsoleMembers(ctx, testKB, append(many[:WecomBatchInviteMax], "M0", "m1"), consts.UserKBPermissionDocManage); errors.Is(err, ErrWecomBatchTooMany) {
		t.Fatal("duplicates counted")
	}
	if _, err := u.InviteConsoleMembers(ctx, testKB, []string{" ", ""}, consts.UserKBPermissionDocManage); !errors.Is(err, ErrWecomBatchEmpty) {
		t.Fatalf("empty: %v", err)
	}
}

// WeCom stops answering during a batch: the member being added and the rest
// are reported as not added, and WeCom is not asked about each of them.
func TestWecomBatchInviteWecomDown(t *testing.T) {
	u, api, members := newPickerUsecase(t)
	ctx := context.Background()
	api.errs = map[string]error{"zhangsan2": errors.New("dial tcp: i/o timeout")}
	res, err := u.InviteConsoleMembers(ctx, testKB, []string{"zhangsan", "zhangsan2", "wangwu", "lisi"}, consts.UserKBPermissionDocManage)
	if err != nil {
		t.Fatal(err)
	}
	if res[0].Err != nil {
		t.Fatalf("first: %v", res[0].Err)
	}
	for _, r := range res[1:] {
		if !errors.Is(r.Err, ErrWecomInviteNotChecked) {
			t.Errorf("%s: %v", r.WecomUserID, r.Err)
		}
	}
	if hits := api.getUserHits(); hits != 2 {
		t.Errorf("WeCom asked %d times, want 2", hits)
	}
	if _, ok := members.kbs["uid-wangwu|"+testKB]; ok {
		t.Error("member added after WeCom failed")
	}
}
