package usecase

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/samber/lo"

	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/pkg/wecomauth"
	"github.com/chaitin/panda-wiki/repo/pg"
)

// planSource is a corp given as department id -> direct members.
type planSource struct {
	departments []wecomauth.Department
	members     map[int64][]string
	// root: WeCom reports the root department for everybody
	root bool
}

func (s planSource) ListDepartments(context.Context) ([]wecomauth.Department, error) {
	return s.departments, nil
}

func (s planSource) ListDepartmentMembers(_ context.Context, id int64) ([]wecomauth.DepartmentMember, error) {
	return lo.Map(s.members[id], func(u string, _ int) wecomauth.DepartmentMember {
		in := []int64{}
		for _, d := range s.departments {
			if slices.Contains(s.members[d.ID], u) {
				in = append(in, d.ID)
			}
		}
		if s.root {
			in = []int64{wecomauth.RootDepartmentID}
		}
		return wecomauth.DepartmentMember{UserID: u, Name: u, Department: in}
	}), nil
}

var planTime = time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)

func planCorp(t *testing.T, s planSource) *deptSyncCorp {
	t.Helper()
	dir, err := wecomauth.FetchDirectory(context.Background(), s, 1, planTime)
	if err != nil {
		t.Fatal(err)
	}
	return &deptSyncCorp{dir: dir, inactive: map[string]time.Time{}}
}

func many(n int) []string {
	return lo.Times(n, func(i int) string { return fmt.Sprintf("u%d", i) })
}

// Every answer of WeCom that cannot be the real corp is refused.
func TestDeptSyncCorpRefuse(t *testing.T) {
	root := wecomauth.Department{ID: 1, Name: "示例公司"}
	two := []wecomauth.Department{root, {ID: 2, Name: "研发", ParentID: 1}}
	departments := func(n int) []wecomauth.Department {
		return lo.Times(n, func(i int) wecomauth.Department { return wecomauth.Department{ID: int64(i + 1)} })
	}
	for name, tc := range map[string]struct {
		corp     planSource
		inactive []string
		want     string
	}{
		"normal":                          {corp: planSource{departments: two, members: map[int64][]string{1: {"a"}, 2: {"b"}}}},
		"no department":                   {corp: planSource{}, want: domain.WecomDeptSyncReasonNoDepartments},
		"no member":                       {corp: planSource{departments: two}, want: domain.WecomDeptSyncReasonNoMembers},
		"nobody active":                   {corp: planSource{departments: two, members: map[int64][]string{2: {"a", "b"}}}, inactive: []string{"a", "b"}, want: domain.WecomDeptSyncReasonNoMembers},
		"one active":                      {corp: planSource{departments: two, members: map[int64][]string{2: {"a", "b"}}}, inactive: []string{"a"}},
		"everybody only listed in root":   {corp: planSource{departments: two, members: map[int64][]string{1: {"a", "b"}}}, want: domain.WecomDeptSyncReasonAllInRoot},
		"everybody only reported in root": {corp: planSource{departments: two, members: map[int64][]string{1: {"a"}, 2: {"b"}}, root: true}, want: domain.WecomDeptSyncReasonAllInRoot},
		"largest department":              {corp: planSource{departments: two, members: map[int64][]string{2: many(domain.MaxAuthGroupMembers)}}},
		"a department too large":          {corp: planSource{departments: two, members: map[int64][]string{2: many(domain.MaxAuthGroupMembers + 1)}}, want: domain.WecomDeptSyncReasonTooManyMembers},
		"most departments":                {corp: planSource{departments: departments(deptSyncMaxDepartments), members: map[int64][]string{2: {"a"}}}},
		"too many departments":            {corp: planSource{departments: departments(deptSyncMaxDepartments + 1), members: map[int64][]string{2: {"a"}}}, want: domain.WecomDeptSyncReasonTooLarge},
	} {
		c := planCorp(t, tc.corp)
		for _, u := range tc.inactive {
			c.inactive[u] = planTime
		}
		if got := c.refuse(); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

// Parents come first, an unknown parent makes a top-level group, a loop in
// the data does not become a loop of groups, and names fit the column.
func TestDeptSyncCorpDepartments(t *testing.T) {
	c := planCorp(t, planSource{departments: []wecomauth.Department{
		{ID: 5, Name: "五", ParentID: 2}, {ID: 2, Name: strings.Repeat("长", 150), ParentID: 1, Order: 1}, {ID: 1, Name: "示例公司"},
		{ID: 9, Name: "九", ParentID: 77}, {ID: 6, ParentID: 1, Order: 9},
		{ID: 20, Name: "环一", ParentID: 21}, {ID: 21, Name: "环二", ParentID: 20},
	}})
	got := map[int64]string{}
	seen := map[int64]bool{}
	for _, d := range c.departments() {
		if d.GroupParent != 0 && !seen[d.GroupParent] {
			t.Errorf("department %d before its parent %d", d.ID, d.GroupParent)
		}
		seen[d.ID] = true
		got[d.ID] = fmt.Sprintf("%d:%s", d.GroupParent, d.Name)
	}
	want := map[int64]string{1: "0:示例公司", 2: "1:" + strings.Repeat("长", 100), 5: "2:五", 6: "1:部门 6", 9: "0:九", 20: "0:环一", 21: "20:环二"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v\nwant %v", got, want)
	}
}

// 30 % fewer than the last time is held back, 29 % is not; so is 30 % gone
// although others came instead.
func TestDeptSyncDropped(t *testing.T) {
	for _, tc := range []struct {
		last, now, gone int
		want            bool
	}{
		{0, 0, 0, false}, {0, 10, 0, false}, {0, 10, 5, false}, {100, 100, 0, false}, {100, 130, 0, false},
		{100, 71, 29, false}, {100, 70, 30, true}, {100, 70, 0, true}, {100, 0, 100, true},
		{10, 8, 2, false}, {10, 7, 3, true}, {3, 2, 1, true}, {4, 3, 1, false},
		{100, 100, 29, false}, {100, 100, 30, true}, {100, 200, 100, true},
	} {
		if got := deptSyncDropped(tc.last, tc.now, tc.gone); got != tc.want {
			t.Errorf("%d -> %d, %d gone: %v", tc.last, tc.now, tc.gone, got)
		}
	}
}

// After a confirmed round that was interrupted only what was not confirmed
// counts, compared with the corp as it was confirmed.
func TestDeptSyncHeldBackAfterConfirmed(t *testing.T) {
	diff := func(departments []int64, members ...string) deptSyncDiff {
		return deptSyncDiff{
			removedGroups:  lo.Map(departments, func(d int64, _ int) pg.WecomSyncedGroup { return pg.WecomSyncedGroup{DepartmentID: d} }),
			removedMembers: lo.Map(members, func(u string, _ int) pg.WecomIdentity { return pg.WecomIdentity{UserID: u} }),
		}
	}
	all := diff([]int64{3, 4}, "a", "b", "c", "d")
	last := &domain.WecomDeptSync{Departments: 4, Members: 10}
	if !all.heldBack(last, 2, 6) {
		t.Fatal("not held back without a confirmation")
	}
	last.Pending = &domain.WecomDeptSyncPending{DepartmentsAfter: 2, MembersAfter: 6}
	if !all.heldBack(last, 2, 6) {
		t.Fatal("not held back while it waits for confirmation")
	}
	last.Pending.Confirmed = all.confirmed()
	for _, tc := range []struct {
		what                 string
		diff                 deptSyncDiff
		departments, members int
		want                 bool
	}{
		{"nothing written yet", all, 2, 6, false},
		{"partly written", diff([]int64{3}, "d"), 2, 6, false},
		{"all removals written", diff(nil), 2, 6, false},
		{"one more left", diff([]int64{3, 4}, "a", "b", "c", "d", "e"), 2, 5, false},
		{"two more left", diff([]int64{3, 4}, "a", "b", "c", "d", "e", "f"), 2, 4, true},
		{"two others left, two came", diff([]int64{3, 4}, "a", "b", "c", "d", "e", "f"), 2, 6, true},
		{"another department is gone", diff([]int64{2, 3, 4}), 1, 6, true},
	} {
		if got := tc.diff.heldBack(last, tc.departments, tc.members); got != tc.want {
			t.Errorf("%s: held back %v", tc.what, got)
		}
	}
}

// A login newer than the directory decides where its member is, an older one
// does not; so does it for somebody who was not active when WeCom was asked.
func TestDeptSyncWantedAfterLogin(t *testing.T) {
	c := planCorp(t, planSource{
		departments: []wecomauth.Department{{ID: 1}, {ID: 2, ParentID: 1}, {ID: 3, ParentID: 1}},
		members:     map[int64][]string{2: {"moved", "stale", "activated", "off"}, 3: {"two"}},
	})
	c.inactive["activated"], c.inactive["off"] = planTime.Add(2*time.Minute), planTime.Add(2*time.Minute)
	got := c.wanted(map[string]deptSyncLogin{
		"moved":     {departments: []int64{3, 99}, at: planTime.Add(time.Minute)},
		"stale":     {departments: []int64{3}, at: planTime.Add(-time.Minute)},
		"activated": {departments: []int64{2, 3}, at: planTime.Add(3 * time.Minute)},
		"off":       {departments: []int64{2, 3}, at: planTime.Add(time.Minute)},
		"new":       {departments: []int64{2}, at: planTime.Add(time.Minute)},
		"left":      {departments: []int64{2}, at: planTime.Add(-time.Minute)},
	})
	for _, users := range got {
		slices.Sort(users)
	}
	if want := (map[int64][]string{2: {"activated", "new", "stale"}, 3: {"activated", "moved", "two"}}); !reflect.DeepEqual(got, want) {
		t.Errorf("got %v\nwant %v", got, want)
	}
}

// A transaction writes at most deptSyncTxGroups groups, and stops adding
// groups beyond deptSyncTxMembers members.
func TestDeptSyncBatches(t *testing.T) {
	var groups []pg.WecomSyncedGroup
	want := map[int64][]string{}
	add := func(n, now, next int) {
		for range n {
			id := int64(len(groups) + 1)
			groups = append(groups, pg.WecomSyncedGroup{ID: uint(id), DepartmentID: id, AuthIDs: make([]int64, now)})
			want[id] = make([]string, next)
		}
	}
	add(120, 1, 2)
	add(3, 900, 10)
	add(1, 0, 5000)
	add(2, 0, 1000)
	got := deptSyncBatches(groups, want)
	sizes := lo.Map(got, func(b []uint, _ int) int { return len(b) })
	if !reflect.DeepEqual(sizes, []int{50, 50, 22, 1, 1, 2}) {
		t.Errorf("batches of %v", sizes)
	}
	if all := lo.Flatten(got); len(all) != len(groups) || !slices.IsSorted(all) || len(lo.Uniq(all)) != len(groups) {
		t.Errorf("groups %v", all)
	}
	if deptSyncBatches(nil, want) != nil {
		t.Error("batches of nothing")
	}
}

// The confirmation token stands for exactly what would be removed.
func TestDeptSyncToken(t *testing.T) {
	group := func(id int64) pg.WecomSyncedGroup { return pg.WecomSyncedGroup{DepartmentID: id} }
	who := func(u string) pg.WecomIdentity { return pg.WecomIdentity{UserID: u} }
	base := deptSyncDiff{removedGroups: []pg.WecomSyncedGroup{group(1), group(23)}, removedMembers: []pg.WecomIdentity{who("a"), who("b")}}
	same := deptSyncDiff{removedGroups: []pg.WecomSyncedGroup{group(23), group(1)}, removedMembers: []pg.WecomIdentity{who("b"), who("a")}, joined: 3}
	if base.token() == "" || base.token() != same.token() {
		t.Errorf("order or additions matter: %s %s", base.token(), same.token())
	}
	for name, other := range map[string]deptSyncDiff{
		"one member more":      {removedGroups: base.removedGroups, removedMembers: []pg.WecomIdentity{who("a"), who("b"), who("c")}},
		"another member":       {removedGroups: base.removedGroups, removedMembers: []pg.WecomIdentity{who("a"), who("c")}},
		"another department":   {removedGroups: []pg.WecomSyncedGroup{group(1), group(24)}, removedMembers: base.removedMembers},
		"ids run together":     {removedGroups: []pg.WecomSyncedGroup{group(12), group(3)}, removedMembers: base.removedMembers},
		"department as member": {removedGroups: base.removedGroups[:1], removedMembers: []pg.WecomIdentity{who("23"), who("a"), who("b")}},
	} {
		if other.token() == base.token() {
			t.Errorf("%s: same token", name)
		}
	}
}
