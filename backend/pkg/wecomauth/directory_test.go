package wecomauth

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// The two directory calls as the docs describe them: department/list without
// an id (the whole visible range), user/simplelist with department_id. The
// fake answers with fields the client must not keep (mobile, email,
// position).
func TestDirectoryCalls(t *testing.T) {
	var deptQuery url.Values
	f := &fakeWecom{
		tokens: []string{"tok"},
		handlers: map[string]func(http.ResponseWriter, url.Values){
			"/cgi-bin/department/list": func(w http.ResponseWriter, q url.Values) {
				deptQuery = q
				writeJSON(w, map[string]any{"errcode": 0, "department": []map[string]any{
					{"id": 1, "name": "示例公司", "parentid": 0, "order": 100},
					{"id": 2, "name": "研发中心", "parentid": 1, "order": 50, "department_leader": []string{"boss"}},
				}})
			},
			"/cgi-bin/user/simplelist": func(w http.ResponseWriter, q url.Values) {
				if q.Get("department_id") != "2" || q.Has("fetch_child") {
					writeJSON(w, map[string]any{"errcode": 60003, "errmsg": "department not found"})
					return
				}
				writeJSON(w, map[string]any{"errcode": 0, "userlist": []map[string]any{
					{"userid": "ZhangSan", "name": "张三", "department": []int{2}, "open_userid": "x", "mobile": "13800000000", "email": "zs@corp.example", "position": "工程师"},
				}})
			},
		},
	}
	c := newTestClient(t, f)
	ctx := context.Background()
	depts, err := c.ListDepartments(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if deptQuery.Has("id") {
		t.Errorf("department/list sent id %q: the whole visible range is wanted", deptQuery.Get("id"))
	}
	want := []Department{{ID: 1, Name: "示例公司", Order: 100}, {ID: 2, Name: "研发中心", ParentID: 1, Order: 50}}
	if !reflect.DeepEqual(depts, want) {
		t.Fatalf("departments = %+v", depts)
	}
	ms, err := c.ListDepartmentMembers(ctx, 2)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(ms, []DepartmentMember{{UserID: "ZhangSan", Name: "张三", Department: []int64{2}}}) {
		t.Fatalf("members = %+v", ms)
	}
	_, err = c.ListDepartmentMembers(ctx, 9)
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Code != 60003 {
		t.Fatalf("unknown department: %v", err)
	}
}

// fakeSource is a directory: members by department, failures by
// department, and the largest number of calls seen at once.
type fakeSource struct {
	depts   []Department
	members map[int64][]DepartmentMember
	fail    map[int64]error
	deptErr error
	delay   time.Duration

	running, peak atomic.Int32
	mu            sync.Mutex
	calls         []int64
}

func (f *fakeSource) ListDepartments(context.Context) ([]Department, error) {
	return f.depts, f.deptErr
}

func (f *fakeSource) ListDepartmentMembers(ctx context.Context, id int64) ([]DepartmentMember, error) {
	n := f.running.Add(1)
	defer f.running.Add(-1)
	for {
		p := f.peak.Load()
		if n <= p || f.peak.CompareAndSwap(p, n) {
			break
		}
	}
	f.mu.Lock()
	f.calls = append(f.calls, id)
	f.mu.Unlock()
	if f.delay > 0 {
		select {
		case <-time.After(f.delay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if err := f.fail[id]; err != nil {
		return nil, err
	}
	return f.members[id], nil
}

func testDirectorySource() *fakeSource {
	return &fakeSource{
		depts: []Department{
			{ID: 3, Name: "销售部", ParentID: 1, Order: 10},
			{ID: 1, Name: "示例公司"},
			{ID: 2, Name: "研发中心", ParentID: 1, Order: 20},
			{ID: 4, Name: "前端组", ParentID: 2},
			{ID: 5, Name: "", ParentID: 2},
		},
		members: map[int64][]DepartmentMember{
			1: {{UserID: "boss", Name: "老板", Department: []int64{1}}},
			2: {{UserID: "zhangsan", Name: "张三", Department: []int64{2, 3}}},
			3: {{UserID: "ZhangSan", Name: "张三", Department: []int64{2, 3}}, {UserID: "zhangsan2", Name: "张三", Department: []int64{3}}},
			4: {{UserID: "lisi", Name: "", Department: []int64{4}}},
		},
	}
}

// Only the status is read from a member's profile, and a refusal is an
// APIError.
func TestMemberStatus(t *testing.T) {
	f := &fakeWecom{tokens: []string{"tok"}, handlers: map[string]func(http.ResponseWriter, url.Values){
		"/cgi-bin/user/get": func(w http.ResponseWriter, q url.Values) {
			if q.Get("userid") != "zhangsan" {
				writeJSON(w, map[string]any{"errcode": 60111, "errmsg": "userid not found"})
				return
			}
			writeJSON(w, map[string]any{"errcode": 0, "userid": "ZhangSan", "status": 2, "mobile": "x"})
		},
	}}
	c := newTestClient(t, f)
	if status, err := c.MemberStatus(context.Background(), "zhangsan"); err != nil || status != 2 {
		t.Errorf("status %d, %v", status, err)
	}
	var apiErr *APIError
	if _, err := c.MemberStatus(context.Background(), "lisi"); !errors.As(err, &apiErr) || apiErr.Code != 60111 {
		t.Errorf("unknown member: %v", err)
	}
}

func TestFetchDirectory(t *testing.T) {
	src := testDirectorySource()
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	d, err := FetchDirectory(context.Background(), src, 2, now)
	if err != nil {
		t.Fatal(err)
	}
	var order []int64
	for _, dept := range d.Departments {
		order = append(order, dept.ID)
	}
	// parents first, siblings by order (larger first)
	if !reflect.DeepEqual(order, []int64{1, 2, 4, 5, 3}) {
		t.Fatalf("department order = %v", order)
	}
	if len(src.calls) != 5 {
		t.Fatalf("member lists read: %v", src.calls)
	}
	// a member in two departments is one member (userids case-insensitive)
	if len(d.Members) != 4 {
		t.Fatalf("members = %d", len(d.Members))
	}
	zs := d.Member("ZHANGSAN")
	if zs == nil || zs.UserID != "zhangsan" || !reflect.DeepEqual(zs.Departments, []int64{2, 3}) {
		t.Fatalf("zhangsan = %+v", zs)
	}
	if m := d.Member("lisi"); m == nil || m.Name != "lisi" {
		t.Fatalf("member without a name: %+v", m)
	}
	if got := d.DepartmentMembers(3); len(got) != 2 || got[0].UserID != "zhangsan" || got[1].UserID != "zhangsan2" {
		t.Fatalf("members of 3: %+v %+v", got[0], got[1])
	}
	for id, want := range map[int64]string{1: "示例公司", 2: "研发中心", 4: "研发中心 / 前端组", 5: "研发中心 / 部门 5", 99: "部门 99"} {
		if got := d.DepartmentPath(id); got != want {
			t.Errorf("path of %d = %q, want %q", id, got, want)
		}
	}
	if d.DepartmentName(5) != "部门 5" || d.DepartmentName(4) != "前端组" {
		t.Errorf("names: %q %q", d.DepartmentName(5), d.DepartmentName(4))
	}
	if d.AllInRoot() || !d.FetchedAt.Equal(now) {
		t.Fatalf("all in root %v, fetched %v", d.AllInRoot(), d.FetchedAt)
	}
}

// A visible range below the root: the top department keeps its name in paths.
// A department lists the members of its sub-departments as well, each
// once, by name; the counts are the same members.
func TestDirectorySubtree(t *testing.T) {
	d, err := FetchDirectory(context.Background(), testDirectorySource(), 2, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	userIDs := func(ms []*DirectoryMember) []string {
		var out []string
		for _, m := range ms {
			out = append(out, m.UserID)
		}
		return out
	}
	for id, want := range map[int64][]string{
		1:  {"lisi", "zhangsan", "zhangsan2", "boss"}, // zhangsan is in 2 and 3: once
		2:  {"lisi", "zhangsan"},                      // lisi through 4
		3:  {"zhangsan", "zhangsan2"},
		4:  {"lisi"},
		5:  nil,
		99: nil,
	} {
		got := d.SubtreeMembers(id)
		if !reflect.DeepEqual(userIDs(got), want) {
			t.Errorf("subtree of %d = %v, want %v", id, userIDs(got), want)
		}
		if n := d.SubtreeMemberCount(id); n != len(want) {
			t.Errorf("count of %d = %d, want %d", id, n, len(want))
		}
	}
	// a cycle in the data does not loop
	src := &fakeSource{
		depts:   []Department{{ID: 7, Name: "甲", ParentID: 8}, {ID: 8, Name: "乙", ParentID: 7}},
		members: map[int64][]DepartmentMember{7: {{UserID: "a", Name: "A"}}, 8: {{UserID: "b", Name: "B"}}},
	}
	if d, err = FetchDirectory(context.Background(), src, 1, time.Now()); err != nil {
		t.Fatal(err)
	}
	if got := userIDs(d.SubtreeMembers(7)); !reflect.DeepEqual(got, []string{"a", "b"}) || d.SubtreeMemberCount(8) != 2 {
		t.Fatalf("cycle: %v %d", got, d.SubtreeMemberCount(8))
	}
}

func TestDirectoryPathWithoutRoot(t *testing.T) {
	src := &fakeSource{depts: []Department{{ID: 2, Name: "研发中心", ParentID: 1}, {ID: 4, Name: "前端组", ParentID: 2}}}
	d, err := FetchDirectory(context.Background(), src, 1, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if got := d.DepartmentPath(4); got != "研发中心 / 前端组" {
		t.Fatalf("path = %q", got)
	}
}

// One department failing fails the whole read: no partial directory.
func TestFetchDirectoryFails(t *testing.T) {
	src := testDirectorySource()
	src.fail = map[int64]error{4: &APIError{Code: 45009, Message: "api freq out of limit"}}
	_, err := FetchDirectory(context.Background(), src, 2, time.Now())
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Code != 45009 {
		t.Fatalf("err = %v", err)
	}
	src = testDirectorySource()
	src.deptErr = errors.New("dial tcp: i/o timeout")
	if _, err := FetchDirectory(context.Background(), src, 2, time.Now()); err == nil {
		t.Fatal("department list failure accepted")
	}
}

// The member lists are read with at most the given number of calls at once.
func TestFetchDirectoryConcurrency(t *testing.T) {
	src := &fakeSource{members: map[int64][]DepartmentMember{}, delay: 20 * time.Millisecond}
	for i := int64(1); i <= 20; i++ {
		src.depts = append(src.depts, Department{ID: i, Name: "部门" + strconv.FormatInt(i, 10), ParentID: 1})
	}
	if _, err := FetchDirectory(context.Background(), src, 3, time.Now()); err != nil {
		t.Fatal(err)
	}
	if p := src.peak.Load(); p > 3 || p < 2 {
		t.Fatalf("peak concurrency = %d, want at most 3", p)
	}
	if len(src.calls) != 20 {
		t.Fatalf("calls = %d", len(src.calls))
	}
}

// "成员授权模式": WeCom reports every member in the root department although
// they were listed in other departments.
func TestDirectoryAllInRoot(t *testing.T) {
	src := &fakeSource{
		depts: []Department{{ID: 1, Name: "示例公司"}, {ID: 2, Name: "研发中心", ParentID: 1}},
		members: map[int64][]DepartmentMember{
			1: {{UserID: "a", Name: "甲", Department: []int64{1}}},
			2: {{UserID: "b", Name: "乙", Department: []int64{1}}},
		},
	}
	d, err := FetchDirectory(context.Background(), src, 2, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if !d.AllInRoot() {
		t.Fatal("all in root not detected")
	}
	// who is in a department still comes from the department's list
	if ms := d.DepartmentMembers(2); len(ms) != 1 || ms[0].UserID != "b" {
		t.Fatalf("members of 2: %v", ms)
	}
	// a corp without departments: everyone in the root is no sign of it
	src = &fakeSource{
		depts:   []Department{{ID: 1, Name: "示例公司"}},
		members: map[int64][]DepartmentMember{1: {{UserID: "a", Name: "甲", Department: []int64{1}}}},
	}
	if d, _ := FetchDirectory(context.Background(), src, 2, time.Now()); d.AllInRoot() {
		t.Fatal("flat corp flagged")
	}
}
