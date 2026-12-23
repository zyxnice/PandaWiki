package wecomauth

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"
)

// RootDepartmentID is the department at the top of every corp.
const RootDepartmentID int64 = 1

// Department is an entry of /cgi-bin/department/list
// (https://developer.work.weixin.qq.com/document/path/90208).
type Department struct {
	ID int64 `json:"id"`
	// Name may be empty (WeCom returns it to self-built apps)
	Name string `json:"name"`
	// ParentID: 0 for the root department (ID 1)
	ParentID int64 `json:"parentid"`
	// Order: position among the departments of the same parent, larger first
	Order int64 `json:"order"`
}

// DepartmentMember is an entry of /cgi-bin/user/simplelist
// (https://developer.work.weixin.qq.com/document/path/90200): only the
// userid, the name and the departments are decoded; no status is returned.
type DepartmentMember struct {
	UserID string `json:"userid"`
	Name   string `json:"name"`
	// Department: the departments WeCom reports for the member; in "成员授权
	// 模式" always the root department (see Directory.AllInRoot)
	Department []int64 `json:"department"`
}

// ListDepartments returns the departments in the app's visible range (all
// of them: no id is sent).
func (c *Client) ListDepartments(ctx context.Context) ([]Department, error) {
	var resp struct {
		Department []Department `json:"department"`
	}
	if err := c.callWithToken(ctx, "/cgi-bin/department/list", url.Values{}, &resp); err != nil {
		return nil, err
	}
	return resp.Department, nil
}

// ListDepartmentMembers returns the members directly in a department (not
// those of its sub-departments); the app needs to see the department.
func (c *Client) ListDepartmentMembers(ctx context.Context, departmentID int64) ([]DepartmentMember, error) {
	var resp struct {
		UserList []DepartmentMember `json:"userlist"`
	}
	if err := c.callWithToken(ctx, "/cgi-bin/user/simplelist", url.Values{"department_id": {strconv.FormatInt(departmentID, 10)}}, &resp); err != nil {
		return nil, err
	}
	return resp.UserList, nil
}

// MemberStatus returns the status of a member as /cgi-bin/user/get gives it
// (1 active, 2 disabled, 4 not activated, 5 left; 0 when not returned). The
// rest of the profile is not decoded.
func (c *Client) MemberStatus(ctx context.Context, userID string) (int, error) {
	var resp struct {
		Status int `json:"status"`
	}
	if err := c.callWithToken(ctx, "/cgi-bin/user/get", url.Values{"userid": {userID}}, &resp); err != nil {
		return 0, err
	}
	return resp.Status, nil
}

// DirectorySource reads the corp directory (*Client).
type DirectorySource interface {
	ListDepartments(ctx context.Context) ([]Department, error)
	ListDepartmentMembers(ctx context.Context, departmentID int64) ([]DepartmentMember, error)
}

// DirectoryMember is a member of the corp as seen in the directory.
type DirectoryMember struct {
	// UserID: lower case (WeCom userids are case-insensitive)
	UserID string
	// Name: the userid when WeCom returns none
	Name string
	// Departments: the departments whose member list contains the member,
	// in the order of Directory.Departments
	Departments []int64
}

// Directory is the corp directory as the app sees it: every department of
// its visible range and their direct members. Members put in the visible
// range one by one, outside any visible department, are not in it. WeCom
// returns no status: members who are disabled or not activated are listed
// as well. Read-only once fetched.
type Directory struct {
	// Departments: parents before children, siblings by WeCom order
	Departments []Department
	// Members: by name, then userid
	Members   []*DirectoryMember
	FetchedAt time.Time

	depts       map[int64]*Department
	members     map[string]*DirectoryMember
	deptMembers map[int64][]*DirectoryMember
	// subtreeCount: distinct members of a department and its sub-departments
	subtreeCount map[int64]int
	allInRoot    bool
}

// FetchDirectory reads every visible department and the members of each,
// with at most concurrency calls at once. Any failed call fails the whole
// fetch: a partial directory would make people look absent. No database is
// touched.
func FetchDirectory(ctx context.Context, src DirectorySource, concurrency int, now time.Time) (*Directory, error) {
	depts, err := src.ListDepartments(ctx)
	if err != nil {
		return nil, fmt.Errorf("list departments: %w", err)
	}
	lists := make([][]DepartmentMember, len(depts))
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(max(concurrency, 1))
	for i, d := range depts {
		g.Go(func() error {
			ms, err := src.ListDepartmentMembers(gctx, d.ID)
			if err != nil {
				return fmt.Errorf("list members of department %d: %w", d.ID, err)
			}
			lists[i] = ms
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}
	return newDirectory(depts, lists, now), nil
}

func newDirectory(depts []Department, lists [][]DepartmentMember, now time.Time) *Directory {
	d := &Directory{
		FetchedAt:   now,
		depts:       make(map[int64]*Department, len(depts)),
		members:     map[string]*DirectoryMember{},
		deptMembers: map[int64][]*DirectoryMember{},
	}
	d.Departments = sortDepartments(depts)
	for i := range d.Departments {
		d.depts[d.Departments[i].ID] = &d.Departments[i]
	}
	// whether WeCom reports every member in the root department only,
	// although members were found in other departments
	onlyRoot, elsewhere := true, false
	for i, dept := range depts {
		for _, m := range lists[i] {
			id := strings.ToLower(strings.TrimSpace(m.UserID))
			if id == "" {
				continue
			}
			if len(m.Department) != 1 || m.Department[0] != RootDepartmentID {
				onlyRoot = false
			}
			if dept.ID != RootDepartmentID {
				elsewhere = true
			}
			dm, ok := d.members[id]
			if !ok {
				name := strings.TrimSpace(m.Name)
				if name == "" {
					name = id
				}
				dm = &DirectoryMember{UserID: id, Name: name}
				d.members[id] = dm
				d.Members = append(d.Members, dm)
			}
			if !slices.Contains(dm.Departments, dept.ID) {
				dm.Departments = append(dm.Departments, dept.ID)
				d.deptMembers[dept.ID] = append(d.deptMembers[dept.ID], dm)
			}
		}
	}
	d.allInRoot = len(d.members) > 0 && onlyRoot && elsewhere
	pos := make(map[int64]int, len(d.Departments))
	for i, dept := range d.Departments {
		pos[dept.ID] = i
	}
	for _, m := range d.Members {
		slices.SortFunc(m.Departments, func(a, b int64) int { return pos[a] - pos[b] })
	}
	byName := func(a, b *DirectoryMember) int {
		if c := strings.Compare(a.Name, b.Name); c != 0 {
			return c
		}
		return strings.Compare(a.UserID, b.UserID)
	}
	slices.SortFunc(d.Members, byName)
	for _, ms := range d.deptMembers {
		slices.SortFunc(ms, byName)
	}
	d.subtreeCount = make(map[int64]int, len(d.Departments))
	for _, m := range d.Members {
		in := map[int64]bool{}
		for _, id := range m.Departments {
			d.withParents(id, func(p int64) { in[p] = true })
		}
		for p := range in {
			d.subtreeCount[p]++
		}
	}
	return d
}

// withParents calls f with a department and each of its visible parents,
// up to the top, each once (a cycle in the data stops the walk).
func (d *Directory) withParents(id int64, f func(id int64)) {
	seen := map[int64]bool{}
	for cur := d.depts[id]; cur != nil && !seen[cur.ID]; cur = d.depts[cur.ParentID] {
		seen[cur.ID] = true
		f(cur.ID)
	}
}

// sortDepartments orders departments depth-first: parents before children,
// siblings by WeCom order (larger first), then id. Departments whose parent
// is not visible are top-level.
func sortDepartments(depts []Department) []Department {
	known := make(map[int64]bool, len(depts))
	for _, d := range depts {
		known[d.ID] = true
	}
	children := map[int64][]Department{}
	var tops []Department
	for _, d := range depts {
		if d.ParentID != 0 && d.ParentID != d.ID && known[d.ParentID] {
			children[d.ParentID] = append(children[d.ParentID], d)
		} else {
			tops = append(tops, d)
		}
	}
	bySiblingOrder := func(a, b Department) int {
		if a.Order != b.Order {
			if a.Order > b.Order {
				return -1
			}
			return 1
		}
		if a.ID < b.ID {
			return -1
		}
		if a.ID > b.ID {
			return 1
		}
		return 0
	}
	out := make([]Department, 0, len(depts))
	seen := make(map[int64]bool, len(depts))
	var walk func(ds []Department)
	walk = func(ds []Department) {
		slices.SortFunc(ds, bySiblingOrder)
		for _, d := range ds {
			if seen[d.ID] { // a cycle in the data: listed once
				continue
			}
			seen[d.ID] = true
			out = append(out, d)
			walk(children[d.ID])
		}
	}
	walk(tops)
	// departments only reachable through a cycle
	for _, d := range depts {
		if !seen[d.ID] {
			seen[d.ID] = true
			out = append(out, d)
		}
	}
	return out
}

// Member returns a member by userid (case-insensitive), or nil.
func (d *Directory) Member(userID string) *DirectoryMember {
	return d.members[strings.ToLower(strings.TrimSpace(userID))]
}

// Department returns a department by id, or nil.
func (d *Directory) Department(id int64) *Department { return d.depts[id] }

// DepartmentMembers returns the members directly in a department, by name.
func (d *Directory) DepartmentMembers(id int64) []*DirectoryMember { return d.deptMembers[id] }

// SubtreeMembers returns the members of a department and of all its
// sub-departments, each once, by name.
func (d *Directory) SubtreeMembers(id int64) []*DirectoryMember {
	if d.depts[id] == nil {
		return nil
	}
	var out []*DirectoryMember
	for _, m := range d.Members {
		in := false
		for _, dept := range m.Departments {
			d.withParents(dept, func(p int64) { in = in || p == id })
			if in {
				break
			}
		}
		if in {
			out = append(out, m)
		}
	}
	return out
}

// SubtreeMemberCount is len(SubtreeMembers(id)), computed once.
func (d *Directory) SubtreeMemberCount(id int64) int { return d.subtreeCount[id] }

// AllInRoot reports that WeCom put every member in the root department
// only although members were listed in other departments: in "成员授权模式"
// the department of a member is always the root. Who is in a department
// comes from the member lists of the departments and is not affected; a
// synchronization of departments that relies on the members' own
// department field must not run then.
func (d *Directory) AllInRoot() bool { return d.allInRoot }

// DepartmentPath names a department with its parents, e.g. "研发中心 / 前端组".
// The root department (the corp itself) is left out unless it is the
// department named; an empty name is shown as "部门 <id>".
func (d *Directory) DepartmentPath(id int64) string {
	var names []string
	var top int64
	d.withParents(id, func(p int64) {
		names = append(names, departmentName(d.depts[p]))
		top = p
	})
	if len(names) == 0 {
		return "部门 " + strconv.FormatInt(id, 10)
	}
	if len(names) > 1 && top == RootDepartmentID {
		names = names[:len(names)-1]
	}
	slices.Reverse(names)
	return strings.Join(names, " / ")
}

// DepartmentName names a department alone; an empty name is shown as
// "部门 <id>".
func (d *Directory) DepartmentName(id int64) string {
	if dept := d.depts[id]; dept != nil {
		return departmentName(dept)
	}
	return "部门 " + strconv.FormatInt(id, 10)
}

func departmentName(d *Department) string {
	if n := strings.TrimSpace(d.Name); n != "" {
		return n
	}
	return "部门 " + strconv.FormatInt(d.ID, 10)
}
