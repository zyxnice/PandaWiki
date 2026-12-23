package usecase

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/sync/errgroup"

	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/pkg/wecomauth"
)

// Picking members of the corp to add to a knowledge base: the directory is
// searched in memory (wecomDirectory); WeCom gives no status there, so each
// member shown is checked with user/get first (cached for
// wecomDirectoryTTL), and members who are disabled, not activated or gone
// are not shown. Only userids, names and department names leave the
// usecase.

const (
	// members shown at most for a search, and for a department
	wecomPickerSearchLimit = 20
	wecomPickerDeptLimit   = 100
	// at most this many WeCom calls at once while checking members shown
	wecomPickerCheckConcurrency = 4
	// members added at most in one request
	WecomBatchInviteMax = 50
	// longest search text, in characters
	wecomPickerKeywordMax = 64
)

var (
	ErrWecomDirectoryOff     = errors.New("企业微信通讯录不可用，请按账号添加")
	ErrWecomPickerNoQuery    = errors.New("请输入姓名或账号，或选择部门")
	ErrWecomPickerNoDept     = errors.New("通讯录里没有这个部门，请刷新通讯录")
	ErrWecomBatchTooMany     = fmt.Errorf("一次最多添加 %d 人", WecomBatchInviteMax)
	ErrWecomBatchEmpty       = errors.New("请选择要添加的成员")
	ErrWecomInviteNotChecked = errors.New("企业微信暂时无法连接，这个人没有添加，请稍后再试")
)

// WecomDirectoryDepartment is a department of the directory.
type WecomDirectoryDepartment struct {
	ID int64
	// ParentID: 0, or a department that is not visible, for a top-level one
	ParentID int64
	Name     string
	// MemberCount: members of the department and its sub-departments, each
	// counted once, as WeCom lists them (including those not active)
	MemberCount int
}

// WecomDirectoryView is the directory without its members.
type WecomDirectoryView struct {
	// Departments: parents before children, siblings in WeCom order
	Departments []WecomDirectoryDepartment
	// MemberCount: members of the visible departments, as WeCom lists them
	MemberCount int
	FetchedAt   time.Time
	// AllInRoot: WeCom puts every member in the root department only
	// (see wecomauth.Directory.AllInRoot)
	AllInRoot bool
}

// WecomPickerMember is a member of the corp who can be picked.
type WecomPickerMember struct {
	// WecomUserID: lower case
	WecomUserID string
	Name        string
	// Departments: the departments with their parents, e.g. "研发中心 / 前端组"
	Departments []string
	// Added: already a member of the knowledge base
	Added bool
	// Admin: a system administrator (WECOM_ADMIN_USERIDS), not to be added
	Admin bool
}

// WecomPickerResult is a page of members.
type WecomPickerResult struct {
	Members []WecomPickerMember
	// Matched: members of the directory that matched, before members not
	// active were left out
	Matched int
	// Truncated: more matched than were looked at
	Truncated bool
}

// WecomInviteResult is the outcome for one member of a batch.
type WecomInviteResult struct {
	WecomUserID string
	// Name: from WeCom, or the directory, or the userid
	Name string
	// Err: nil when added; otherwise one of the errors listed by
	// WecomInviteErrors, or another failure (to be logged, not shown)
	Err error
}

// WecomInviteErrors are the refusals of adding a member whose text is shown.
var WecomInviteErrors = []error{ErrWecomAdminDisabled, ErrWecomInvalidUserID, ErrWecomMemberInactive,
	ErrWecomMemberIsAdmin, ErrWecomMemberExists, ErrWecomInviteNotChecked}

func (u *WecomAuthUsecase) pickerDirectory() (*wecomDirectory, error) {
	if !u.AdminEnabled() || u.members == nil {
		return nil, ErrWecomAdminDisabled
	}
	if u.directory == nil {
		return nil, ErrWecomDirectoryOff
	}
	return u.directory, nil
}

// WecomDirectory returns the departments of the corp directory, read again
// with refresh (see wecomDirectory.Get). A refresh that read the directory
// again also forgets which members the picker found active, so that someone
// who left or was disabled since is not offered: the next lists shown check
// their members again (at most wecomPickerDeptLimit per list, and a
// refresh reads at most once per wecomDirectoryMinRefresh).
func (u *WecomAuthUsecase) WecomDirectory(ctx context.Context, refresh bool) (*WecomDirectoryView, error) {
	d, err := u.pickerDirectory()
	if err != nil {
		return nil, err
	}
	prev := d.Cached()
	dir, err := d.Get(ctx, refresh)
	if err != nil {
		return nil, err
	}
	if refresh && dir != prev {
		u.memberMu.Lock()
		clear(u.pickerCache)
		u.memberMu.Unlock()
	}
	v := &WecomDirectoryView{MemberCount: len(dir.Members), FetchedAt: dir.FetchedAt, AllInRoot: dir.AllInRoot()}
	for _, dept := range dir.Departments {
		v.Departments = append(v.Departments, WecomDirectoryDepartment{
			ID: dept.ID, ParentID: dept.ParentID, Name: dir.DepartmentName(dept.ID), MemberCount: dir.SubtreeMemberCount(dept.ID),
		})
	}
	return v, nil
}

// SearchWecomMembers returns the members of the directory whose name or
// userid contains keyword (case-insensitive; exact and prefix matches
// first), or, with departmentID, the members of that department and its
// sub-departments (at most wecomPickerDeptLimit; Truncated beyond).
// Members not active in WeCom are left out; each member says whether it is
// already in the knowledge base or a system administrator. A failure to
// ask WeCom is an error, never an empty result.
func (u *WecomAuthUsecase) SearchWecomMembers(ctx context.Context, kbID, keyword string, departmentID int64) (*WecomPickerResult, error) {
	d, err := u.pickerDirectory()
	if err != nil {
		return nil, err
	}
	keyword = strings.ToLower(strings.TrimSpace(keyword))
	if keyword == "" && departmentID == 0 {
		return nil, ErrWecomPickerNoQuery
	}
	if utf8.RuneCountInString(keyword) > wecomPickerKeywordMax {
		keyword = string([]rune(keyword)[:wecomPickerKeywordMax])
	}
	dir, err := d.Get(ctx, false)
	if err != nil {
		return nil, err
	}
	var found []*wecomauth.DirectoryMember
	limit := wecomPickerSearchLimit
	if departmentID != 0 {
		if dir.Department(departmentID) == nil {
			return nil, ErrWecomPickerNoDept
		}
		found = dir.SubtreeMembers(departmentID)
		if keyword != "" {
			found = slices.DeleteFunc(slices.Clone(found), func(m *wecomauth.DirectoryMember) bool { return matchRank(m, keyword) < 0 })
		}
		limit = wecomPickerDeptLimit
	} else {
		found = searchDirectory(dir, keyword)
	}
	res := &WecomPickerResult{Matched: len(found), Truncated: len(found) > limit}
	if len(found) > limit {
		found = found[:limit]
	}
	active, err := u.pickerActive(ctx, found)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(found))
	for _, m := range found {
		ids = append(ids, m.UserID)
	}
	added, err := u.members.KBMemberWecomUserIDs(ctx, kbID, ids)
	if err != nil {
		return nil, fmt.Errorf("list members of the knowledge base: %w", err)
	}
	res.Members = []WecomPickerMember{}
	for i, m := range found {
		if !active[i] {
			continue
		}
		pm := WecomPickerMember{
			WecomUserID: m.UserID,
			Name:        m.Name,
			Departments: make([]string, 0, len(m.Departments)),
			Added:       slices.Contains(added, m.UserID),
			Admin:       slices.Contains(u.cfg.AdminUserIDs, m.UserID),
		}
		for _, id := range m.Departments {
			pm.Departments = append(pm.Departments, dir.DepartmentPath(id))
		}
		res.Members = append(res.Members, pm)
	}
	return res, nil
}

// matchRank: 0 exact, 1 prefix, 2 contains, -1 no match (name or userid).
func matchRank(m *wecomauth.DirectoryMember, keyword string) int {
	name := strings.ToLower(m.Name)
	switch {
	case name == keyword || m.UserID == keyword:
		return 0
	case strings.HasPrefix(name, keyword) || strings.HasPrefix(m.UserID, keyword):
		return 1
	case strings.Contains(name, keyword) || strings.Contains(m.UserID, keyword):
		return 2
	}
	return -1
}

func searchDirectory(dir *wecomauth.Directory, keyword string) []*wecomauth.DirectoryMember {
	var ranked [3][]*wecomauth.DirectoryMember
	for _, m := range dir.Members {
		if r := matchRank(m, keyword); r >= 0 {
			ranked[r] = append(ranked[r], m)
		}
	}
	return slices.Concat(ranked[0], ranked[1], ranked[2])
}

// pickerActive tells, for each member, whether WeCom says it is active,
// asking at most wecomPickerCheckConcurrency at once and remembering the
// answers for wecomDirectoryTTL. Any failed call fails all: a member must
// not disappear because WeCom did not answer.
func (u *WecomAuthUsecase) pickerActive(ctx context.Context, ms []*wecomauth.DirectoryMember) ([]bool, error) {
	out := make([]bool, len(ms))
	now := u.now()
	var todo []int
	u.memberMu.Lock()
	for i, m := range ms {
		if c, ok := u.pickerCache[m.UserID]; ok && now.Sub(c.checked) < wecomDirectoryTTL {
			out[i] = c.allowed
		} else {
			todo = append(todo, i)
		}
	}
	u.memberMu.Unlock()
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(wecomPickerCheckConcurrency)
	for _, i := range todo {
		g.Go(func() error {
			_, state, err := u.fetchMember(gctx, ms[i].UserID)
			if err != nil {
				return err
			}
			out[i] = state == memberInCorp
			u.memberMu.Lock()
			u.pickerCache[ms[i].UserID] = memberCheck{allowed: out[i], checked: now}
			u.memberMu.Unlock()
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		u.logger.Error("wecom picker: member status check failed", log.Error(err))
		return nil, fmt.Errorf("%w: %w", ErrWecomUnavailable, err)
	}
	return out, nil
}

// WecomBatchUserIDs is the members a batch adds: the userids normalized
// (WeCom userids are case-insensitive), blanks and repeats dropped, in the
// order given.
func WecomBatchUserIDs(wecomUserIDs []string) []string {
	var ids []string
	for _, id := range wecomUserIDs {
		if n := normalizeUserID(id); n != "" && !slices.Contains(ids, n) {
			ids = append(ids, n)
		}
	}
	return ids
}

// AreKBMembers tells whether all of the members of the corp, by userid as
// InviteConsoleMembers returns them, are members of the knowledge base.
func (u *WecomAuthUsecase) AreKBMembers(ctx context.Context, kbID string, wecomUserIDs []string) (bool, error) {
	found, err := u.members.KBMemberWecomUserIDs(ctx, kbID, wecomUserIDs)
	return len(found) == len(wecomUserIDs), err
}

// InviteConsoleMembers adds members of the corp, by userid, to a knowledge
// base with perm, one by one as InviteConsoleMember: one refused or failed
// does not stop the others. Userids are deduplicated (case-insensitive) in
// the order given; at most WecomBatchInviteMax. Once WeCom fails to answer,
// the members left are not tried (ErrWecomInviteNotChecked): each would
// wait for WeCom again. The caller has full control of the knowledge base
// (checked by the route).
func (u *WecomAuthUsecase) InviteConsoleMembers(ctx context.Context, kbID string, wecomUserIDs []string, perm consts.UserKBPermission) ([]WecomInviteResult, error) {
	if !u.AdminEnabled() || u.members == nil {
		return nil, ErrWecomAdminDisabled
	}
	ids := WecomBatchUserIDs(wecomUserIDs)
	if len(ids) == 0 {
		return nil, ErrWecomBatchEmpty
	}
	if len(ids) > WecomBatchInviteMax {
		return nil, ErrWecomBatchTooMany
	}
	var dir *wecomauth.Directory
	if u.directory != nil {
		dir = u.directory.Cached()
	}
	results := make([]WecomInviteResult, len(ids))
	wecomDown := false
	added := 0
	for i, id := range ids {
		r := &results[i]
		r.WecomUserID, r.Name = id, id
		if dir != nil {
			if m := dir.Member(id); m != nil {
				r.Name = m.Name
			}
		}
		if wecomDown || ctx.Err() != nil {
			r.Err = ErrWecomInviteNotChecked
			continue
		}
		m, err := u.LookupConsoleMember(ctx, id)
		switch {
		case errors.Is(err, ErrWecomInvalidUserID), errors.Is(err, ErrWecomMemberInactive):
			r.Err = err
			continue
		case err != nil:
			// WeCom did not answer: not added, and the rest not tried
			u.logger.Error("wecom batch invite: lookup failed", log.String("kb_id", kbID), log.String("userid", id), log.Error(err))
			wecomDown = true
			r.Err = ErrWecomInviteNotChecked
			continue
		}
		r.Name = m.Name
		if _, err := u.addConsoleMember(ctx, kbID, m, perm); err != nil {
			r.Err = err
			continue
		}
		added++
	}
	u.logger.Info("wecom batch invite", log.String("kb_id", kbID), log.Int("requested", len(ids)), log.Int("added", added))
	return results, nil
}
