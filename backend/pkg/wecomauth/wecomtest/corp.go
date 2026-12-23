// Package wecomtest is a stand-in for the WeCom API in tests: a made-up
// corp served over HTTP with the answers wecomauth.Client reads.
package wecomtest

import (
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// Department of the corp.
type Department struct {
	Name   string
	Parent int64
	Order  int64
}

// Member of the corp.
type Member struct {
	Name string
	// Status: 1 active, 2 disabled, 4 not activated, 5 left
	Status      int
	Departments []int64
	// Hidden: outside the visible range of the app
	Hidden bool
}

// Corp answers as WeCom does for a self-built app. Change it only inside
// Update.
type Corp struct {
	mu sync.Mutex
	// Departments by id, Members by userid
	Departments map[int64]Department
	Members     map[string]*Member
	// MemberAuthorized: "成员授权模式", the department field of every member
	// is the root department
	MemberAuthorized bool
	// Fail, when set, may answer a call with an error code (0: no error)
	Fail func(path string, q url.Values) (errcode int)
	// Before, when set, is called before a call is answered, without a lock
	Before func(path string, q url.Values)
	calls  map[string]int
}

// New returns a corp with only the root department.
func New() *Corp {
	return &Corp{Departments: map[int64]Department{1: {Name: "示例公司"}}, Members: map[string]*Member{}, calls: map[string]int{}}
}

// Update changes the corp.
func (c *Corp) Update(f func(c *Corp)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	f(c)
}

// Calls returns how often path was called since the last call of Calls.
func (c *Corp) Calls(path string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := c.calls[path]
	delete(c.calls, path)
	return n
}

// Private returns values a member's profile has besides name, userid and
// departments; they must not be stored or shown.
func Private(userID string) []string {
	return []string{"mobile-of-" + userID, "position-of-" + userID, userID + "@mail.example.com"}
}

func (c *Corp) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	c.mu.Lock()
	before := c.Before
	c.mu.Unlock()
	if before != nil {
		before(r.URL.Path, q)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls[r.URL.Path]++
	w.Header().Set("Content-Type", "application/json")
	answer := func(code int, msg string, body map[string]any) {
		if body == nil {
			body = map[string]any{}
		}
		body["errcode"], body["errmsg"] = code, msg
		_ = json.NewEncoder(w).Encode(body)
	}
	if c.Fail != nil {
		if code := c.Fail(r.URL.Path, q); code != 0 {
			answer(code, "simulated", nil)
			return
		}
	}
	fields := func(m *Member) []int64 {
		if c.MemberAuthorized {
			return []int64{1}
		}
		return m.Departments
	}
	switch r.URL.Path {
	case "/cgi-bin/gettoken":
		answer(0, "ok", map[string]any{"access_token": "test-token", "expires_in": 7200})
	case "/cgi-bin/department/list":
		list := []map[string]any{}
		for id, d := range c.Departments {
			list = append(list, map[string]any{"id": id, "name": d.Name, "parentid": d.Parent, "order": d.Order})
		}
		answer(0, "ok", map[string]any{"department": list})
	case "/cgi-bin/user/simplelist":
		id, _ := strconv.ParseInt(q.Get("department_id"), 10, 64)
		if _, ok := c.Departments[id]; !ok {
			answer(60003, "department not found", nil)
			return
		}
		list := []map[string]any{}
		for userID, m := range c.Members {
			if m.Status != 5 && !m.Hidden && slices.Contains(m.Departments, id) {
				list = append(list, map[string]any{"userid": userID, "name": m.Name, "department": fields(m)})
			}
		}
		answer(0, "ok", map[string]any{"userlist": list})
	case "/cgi-bin/user/get":
		userID, m := c.member(q.Get("userid"))
		switch {
		case m == nil:
			answer(60111, "userid not found", nil)
		case m.Hidden:
			answer(60011, "no privilege", nil)
		default:
			p := Private(userID)
			answer(0, "ok", map[string]any{"userid": userID, "name": m.Name, "department": fields(m), "status": m.Status,
				"mobile": p[0], "position": p[1], "email": p[2], "biz_mail": p[2]})
		}
	case "/cgi-bin/auth/getuserinfo": // the code is the userid
		userID, m := c.member(q.Get("code"))
		if m == nil {
			answer(40029, "invalid code", nil)
			return
		}
		answer(0, "ok", map[string]any{"userid": userID})
	default:
		http.NotFound(w, r)
	}
}

// member finds a member; userids are case-insensitive.
func (c *Corp) member(userID string) (string, *Member) {
	for id, m := range c.Members {
		if strings.EqualFold(id, userID) {
			return id, m
		}
	}
	return "", nil
}
