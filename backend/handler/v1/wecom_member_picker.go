package v1

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/labstack/echo/v4"

	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/middleware"
	"github.com/chaitin/panda-wiki/usecase"
)

// Picking members of the corp from the WeCom directory to add them to a
// knowledge base. The routes require full control of the knowledge base
// (NewWecomLoginHandler). Members are returned with their userid, name and
// department names only.

// WecomDirectoryReq names the knowledge base members are picked for.
type WecomDirectoryReq struct {
	// KBID: the knowledge base (the caller has full control of it)
	KBID string `query:"kb_id" json:"kb_id" validate:"required"`
}

// WecomDirectoryDepartment is a department of the corp directory.
type WecomDirectoryDepartment struct {
	// ID: the WeCom department id (1 is the corp itself)
	ID int64 `json:"id"`
	// ParentID: the parent department; 0, or a department not in the list,
	// for a top-level department
	ParentID int64 `json:"parent_id"`
	// Name: the department name ("部门 <id>" when WeCom returns none)
	Name string `json:"name"`
	// MemberCount: members of the department and its sub-departments, each
	// counted once, as WeCom lists them, including members not active
	// (those are not shown when picking)
	MemberCount int `json:"member_count"`
}

// WecomDirectoryResp is the corp directory as the self-built app sees it.
type WecomDirectoryResp struct {
	// Departments: the departments of the app's visible range, parents
	// before children, siblings in WeCom order
	Departments []WecomDirectoryDepartment `json:"departments"`
	// MemberCount: members of those departments, as WeCom lists them
	MemberCount int `json:"member_count"`
	// FetchedAt: when the directory was read from WeCom (kept 10 minutes)
	FetchedAt time.Time `json:"fetched_at"`
	// AllInRoot: WeCom reports every member in the corp's root department
	// only; who is in which department may then be incomplete
	AllInRoot bool `json:"all_in_root"`
}

// WecomDirectoryMembersReq searches the directory, or lists a department.
type WecomDirectoryMembersReq struct {
	// KBID: the knowledge base (the caller has full control of it)
	KBID string `query:"kb_id" json:"kb_id" validate:"required"`
	// Keyword: part of the name or of the userid (case-insensitive); at
	// most 64 characters are used
	Keyword string `query:"keyword" json:"keyword"`
	// DepartmentID: list the members of this department and of its
	// sub-departments, each once, by name, at most 100 (Truncated beyond;
	// with Keyword: only those matching it); 0 searches the whole directory.
	// Keyword or DepartmentID is required.
	DepartmentID int64 `query:"department_id" json:"department_id"`
}

// WecomDirectoryMember is a member of the corp who can be picked. Only these
// fields are returned: no mobile, email, position or avatar.
type WecomDirectoryMember struct {
	// WecomUserID: the userid ("账号"), lower case
	WecomUserID string `json:"wecom_userid"`
	// Name: the name in WeCom (the userid when WeCom has none)
	Name string `json:"name"`
	// Departments: the member's departments, each with its parents, e.g.
	// "研发中心 / 前端组" (the corp itself left out)
	Departments []string `json:"departments"`
	// Added: already a member of this knowledge base (cannot be picked)
	Added bool `json:"added"`
	// Admin: a system administrator, who manages every knowledge base
	// already (cannot be picked)
	Admin bool `json:"admin"`
}

// WecomDirectoryMembersResp lists members who are active in WeCom.
type WecomDirectoryMembersResp struct {
	Members []WecomDirectoryMember `json:"members"`
	// Matched: members of the directory that matched, including members
	// not active (not listed)
	Matched int `json:"matched"`
	// Truncated: more matched than were looked at (20 for a search, 100 for
	// a department): search with a longer keyword
	Truncated bool `json:"truncated"`
}

// WecomMemberBatchInviteReq adds members of the corp to a knowledge base.
type WecomMemberBatchInviteReq struct {
	// KBID: the knowledge base (the caller has full control of it)
	KBID string `json:"kb_id" validate:"required"`
	// WecomUserIDs: 1 to 50 userids (case-insensitive; duplicates are
	// added once)
	WecomUserIDs []string `json:"wecom_userids" validate:"required,min=1,max=50,dive,required"`
	// Perm: the permission given to all of them: full_control, doc_manage
	// or data_operate
	Perm consts.UserKBPermission `json:"perm" validate:"required,oneof=full_control doc_manage data_operate"`
}

// WecomMemberInviteResult is the outcome for one member.
type WecomMemberInviteResult struct {
	// WecomUserID: the userid, lower case
	WecomUserID string `json:"wecom_userid"`
	// Name: the name in WeCom (the userid when unknown)
	Name string `json:"name"`
	// Success: the member was added
	Success bool `json:"success"`
	// Message: why the member was not added ("" when added)
	Message string `json:"message"`
}

// WecomMemberBatchInviteResp has one result per distinct userid, in the
// order given.
type WecomMemberBatchInviteResp struct {
	Results []WecomMemberInviteResult `json:"results"`
}

// pickerErrors are the failures of the picker shown as they are.
var pickerErrors = []error{usecase.ErrWecomAdminDisabled, usecase.ErrWecomDirectoryOff,
	usecase.ErrWecomDirectoryUnavailable, usecase.ErrWecomDirectoryLimited, usecase.ErrWecomDirectoryForbidden,
	usecase.ErrWecomUnavailable, usecase.ErrWecomPickerNoQuery, usecase.ErrWecomPickerNoDept,
	usecase.ErrWecomBatchEmpty, usecase.ErrWecomBatchTooMany}

func (h *WecomLoginHandler) pickerError(c echo.Context, msg string, err error) error {
	for _, known := range pickerErrors {
		if errors.Is(err, known) {
			// the cause is logged where it happened
			return h.NewResponseWithError(c, known.Error(), nil)
		}
	}
	return h.NewResponseWithError(c, msg, err)
}

// WecomDirectory returns the departments of the corp directory.
//
//	@Summary		WecomDirectory
//	@Description	Departments of the WeCom directory visible to the self-built app, to pick members to add to a knowledge base (full control of the knowledge base; WeCom login to the admin console configured). The directory is kept 10 minutes.
//	@Tags			knowledge_base
//	@Produce		json
//	@Security		bearerAuth
//	@Param			params	query		v1.WecomDirectoryReq	true	"knowledge base"
//	@Success		200		{object}	domain.PWResponse{data=v1.WecomDirectoryResp}
//	@Router			/api/v1/knowledge_base/user/invite/wecom/directory [get]
func (h *WecomLoginHandler) WecomDirectory(c echo.Context) error {
	return h.directory(c, false)
}

// RefreshWecomDirectory reads the corp directory from WeCom again (a read
// less than 30 seconds old is returned as it is) and returns its
// departments.
//
//	@Summary		RefreshWecomDirectory
//	@Description	Read the WeCom directory again and return its departments (full control of the knowledge base). A read less than 30 seconds old is reused.
//	@Tags			knowledge_base
//	@Accept			json
//	@Produce		json
//	@Security		bearerAuth
//	@Param			param	body		v1.WecomDirectoryReq	true	"knowledge base"
//	@Success		200		{object}	domain.PWResponse{data=v1.WecomDirectoryResp}
//	@Router			/api/v1/knowledge_base/user/invite/wecom/directory/refresh [post]
func (h *WecomLoginHandler) RefreshWecomDirectory(c echo.Context) error {
	return h.directory(c, true)
}

func (h *WecomLoginHandler) directory(c echo.Context, refresh bool) error {
	var req WecomDirectoryReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "invalid request", err)
	}
	if err := c.Validate(&req); err != nil {
		return h.NewResponseWithError(c, "invalid request", err)
	}
	v, err := h.usecase.WecomDirectory(c.Request().Context(), refresh)
	if err != nil {
		return h.pickerError(c, "读取企业微信通讯录失败", err)
	}
	resp := WecomDirectoryResp{Departments: make([]WecomDirectoryDepartment, 0, len(v.Departments)),
		MemberCount: v.MemberCount, FetchedAt: v.FetchedAt, AllInRoot: v.AllInRoot}
	for _, d := range v.Departments {
		resp.Departments = append(resp.Departments, WecomDirectoryDepartment{ID: d.ID, ParentID: d.ParentID, Name: d.Name, MemberCount: d.MemberCount})
	}
	return h.NewResponseWithData(c, resp)
}

// WecomDirectoryMembers searches the corp directory by name or userid, or
// lists the members of a department with its sub-departments. Members who
// are disabled, not activated or gone are left out; members already in the
// knowledge base and system administrators are marked.
//
//	@Summary		WecomDirectoryMembers
//	@Description	Search the WeCom directory by name or userid, or list a department with its sub-departments, to pick members to add to a knowledge base (full control of the knowledge base). Returns userid, name and department names only.
//	@Tags			knowledge_base
//	@Produce		json
//	@Security		bearerAuth
//	@Param			params	query		v1.WecomDirectoryMembersReq	true	"knowledge base, keyword or department"
//	@Success		200		{object}	domain.PWResponse{data=v1.WecomDirectoryMembersResp}
//	@Router			/api/v1/knowledge_base/user/invite/wecom/directory/members [get]
func (h *WecomLoginHandler) WecomDirectoryMembers(c echo.Context) error {
	var req WecomDirectoryMembersReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "invalid request", err)
	}
	if err := c.Validate(&req); err != nil {
		return h.NewResponseWithError(c, "invalid request", err)
	}
	r, err := h.usecase.SearchWecomMembers(c.Request().Context(), req.KBID, req.Keyword, req.DepartmentID)
	if err != nil {
		return h.pickerError(c, "查询企业微信通讯录失败", err)
	}
	resp := WecomDirectoryMembersResp{Members: make([]WecomDirectoryMember, 0, len(r.Members)), Matched: r.Matched, Truncated: r.Truncated}
	for _, m := range r.Members {
		resp.Members = append(resp.Members, WecomDirectoryMember{WecomUserID: m.WecomUserID, Name: m.Name, Departments: m.Departments, Added: m.Added, Admin: m.Admin})
	}
	return h.NewResponseWithData(c, resp)
}

// BatchInviteMembers adds up to 50 members of the corp to a knowledge base
// with one permission. Each member is added on its own: the response tells,
// for each, whether it was added and why not. Not idempotent: a member
// already in the knowledge base is reported as such. Limited to
// wecomInvitePerMinute members per caller and minute, counted per member
// asked for (HTTP 429 beyond; a refused batch counts nothing).
//
//	@Summary		BatchInviteWecomMembers
//	@Description	Add up to 50 WeCom members to a knowledge base with one permission (full control of the knowledge base; WeCom login to the admin console configured). One result per member; one failing does not stop the others. At most 100 members per caller and minute.
//	@Tags			knowledge_base
//	@Accept			json
//	@Produce		json
//	@Security		bearerAuth
//	@Param			Idempotency-Key	header		string							false	"one per submission (16 to 64 letters, digits, - or _): sent again with the same key and content, it is carried out only once, unless what it created has been changed or removed since"
//	@Param			param			body		v1.WecomMemberBatchInviteReq	true	"knowledge base, WeCom userids and permission"
//	@Success		200				{object}	domain.PWResponse{data=v1.WecomMemberBatchInviteResp}
//	@Failure		429				{object}	domain.PWResponse	"too many members added"
//	@Router			/api/v1/knowledge_base/user/invite/wecom/batch [post]
func (h *WecomLoginHandler) BatchInviteMembers(c echo.Context) error {
	var req WecomMemberBatchInviteReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "invalid request", err)
	}
	if len(req.WecomUserIDs) > usecase.WecomBatchInviteMax {
		return h.NewResponseWithError(c, usecase.ErrWecomBatchTooMany.Error(), nil)
	}
	if err := c.Validate(&req); err != nil {
		return h.NewResponseWithError(c, "请选择要添加的成员和权限", err)
	}
	caller := "" // the route requires a signed-in caller (or API token: its creator)
	if info := domain.GetAuthInfoFromCtx(c.Request().Context()); info != nil {
		caller = info.UserId
	}
	if !h.inviteLimit.AllowN(c.Request().Context(), caller, len(usecase.WecomBatchUserIDs(req.WecomUserIDs))) {
		return c.JSON(http.StatusTooManyRequests, domain.PWResponse{Success: false, Message: fmt.Sprintf("一分钟内最多添加 %d 人，请稍后再试", wecomInvitePerMinute)})
	}
	results, err := h.usecase.InviteConsoleMembers(c.Request().Context(), req.KBID, req.WecomUserIDs, req.Perm)
	if err != nil {
		return h.pickerError(c, "添加企业微信成员失败", err)
	}
	resp := WecomMemberBatchInviteResp{Results: make([]WecomMemberInviteResult, 0, len(results))}
	var added []string
	for _, r := range results {
		item := WecomMemberInviteResult{WecomUserID: r.WecomUserID, Name: r.Name, Success: r.Err == nil}
		if r.Err != nil {
			item.Message = inviteResultMessage(r.Err)
			if item.Message == "" {
				h.logger.Error("wecom batch invite: add failed", log.String("kb_id", req.KBID), log.String("userid", r.WecomUserID), log.Error(r.Err))
				item.Message = "添加失败，请稍后再试"
			}
		} else {
			added = append(added, r.WecomUserID)
		}
		resp.Results = append(resp.Results, item)
	}
	middleware.SetCreated(c, strings.Join(added, ","))
	return h.NewResponseWithData(c, resp)
}

// inviteResultMessage is the text shown for a refusal, "" for another
// failure (logged, shown generically).
func inviteResultMessage(err error) string {
	for _, known := range usecase.WecomInviteErrors {
		if errors.Is(err, known) {
			return known.Error()
		}
	}
	return ""
}
