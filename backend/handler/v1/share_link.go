package v1

import (
	"errors"
	"net/http"

	"github.com/labstack/echo/v4"

	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/handler"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/middleware"
	"github.com/chaitin/panda-wiki/usecase"
)

// ShareLinkHandler manages the external share links of a knowledge base
// (docs/adr/ADR-0002-external-share-links.md). Console sessions only, no API
// token. Seeing the links takes document management; changing one also
// being its creator or having full control (checked by the usecase);
// switching them on or off full control; the list of every knowledge base a
// system administrator.
type ShareLinkHandler struct {
	*handler.BaseHandler
	logger  *log.Logger
	usecase *usecase.ShareLinkUsecase
}

func NewShareLinkHandler(e *echo.Echo, baseHandler *handler.BaseHandler, logger *log.Logger, auth middleware.AuthMiddleware, uc *usecase.ShareLinkUsecase) *ShareLinkHandler {
	h := &ShareLinkHandler{BaseHandler: baseHandler, logger: logger.WithModule("handler.v1.share_link"), usecase: uc}
	// the knowledge base check comes first, as for the readers' keys: a
	// caller without the permission learns nothing more from the token check
	g := e.Group("/api/v1/share_link", auth.Authorize)
	doc := auth.ValidateKBUserPerm(consts.UserKBPermissionDocManage)
	full := auth.ValidateKBUserPerm(consts.UserKBPermissionFullControl)
	refuse := middleware.RefuseToken
	g.GET("/setting", h.GetSetting, doc, refuse)
	g.PUT("/setting", h.UpdateSetting, full, refuse)
	g.GET("/preview", h.Preview, doc, refuse)
	g.POST("", h.Create, doc, refuse, h.Idem.Once(h.createdUnchanged))
	g.GET("/list", h.List, doc, refuse)
	g.GET("/all", h.ListAll, auth.ValidateUserRole(consts.UserRoleAdmin), refuse)
	g.GET("/secret", h.Secret, doc, refuse)
	g.POST("/update", h.Update, doc, refuse)
	g.POST("/disable", h.Disable, doc, refuse)
	g.POST("/enable", h.Enable, doc, refuse)
	g.POST("/delete", h.Delete, doc, refuse)
	g.GET("/visits", h.Visits, doc, refuse)
	g.GET("/audits", h.Audits, doc, refuse)
	return h
}

// shareLinkErrors are refusals shown to the caller as they are.
var shareLinkErrors = []error{
	domain.ErrShareLinkOff, domain.ErrShareLinkNoSecret, domain.ErrShareLinkNotFound, domain.ErrShareLinkNodeNotFound,
	domain.ErrShareLinkUnpublished, domain.ErrShareLinkRestricted, domain.ErrShareLinkUnsettled, domain.ErrShareLinkPassword, domain.ErrShareLinkExpiry,
	domain.ErrShareLinkExpiryChoice, domain.ErrShareLinkConfirmOpen, domain.ErrShareLinkLimit, domain.ErrShareLinkNotOwner,
	domain.ErrShareLinkKBNotFound, domain.ErrShareLinkChanged, domain.ErrShareLinkPartialRight, domain.ErrShareLinkPartial,
	domain.ErrShareLinkPartialOwner, domain.ErrShareLinkPasswordBytes,
}

func (h *ShareLinkHandler) fail(c echo.Context, msg string, err error) error {
	for _, known := range shareLinkErrors {
		if errors.Is(err, known) {
			return h.NewResponseWithError(c, known.Error(), nil)
		}
	}
	return h.NewResponseWithError(c, msg, err)
}

func (h *ShareLinkHandler) bind(c echo.Context, req any) (bool, error) {
	if err := c.Bind(req); err != nil {
		return false, h.NewResponseWithError(c, "request params is invalid", err)
	}
	if err := c.Validate(req); err != nil {
		return false, h.NewResponseWithError(c, "validate request failed", err)
	}
	return true, nil
}

// GetSetting
//
//	@Summary		对外分享的开关
//	@Description	这个知识库是否允许对外分享（默认关闭）。available 为 false 表示部署的 JWT_SECRET 没有配置、少于 32 个字符或还是模板占位值，不能使用，unavailable 是给后台显示的原因；can_change 表示调用者能改开关（完全控制）；can_see_ip 表示能看到访问记录的来源 IP。需要文档管理权限，不接受 API Token。
//	@Tags			share_link
//	@Produce		json
//	@Security		bearerAuth
//	@Param			kb_id	query		string	true	"知识库 ID"
//	@Success		200		{object}	domain.PWResponse{data=domain.ShareLinkSettingResp}
//	@Router			/api/v1/share_link/setting [get]
func (h *ShareLinkHandler) GetSetting(c echo.Context) error {
	var req domain.ShareLinkKBReq
	if ok, err := h.bind(c, &req); !ok {
		return err
	}
	resp, err := h.usecase.Setting(c.Request().Context(), req.KBID, callerID(c))
	if err != nil {
		return h.fail(c, "获取设置失败", err)
	}
	return h.NewResponseWithData(c, resp)
}

// UpdateSetting
//
//	@Summary		打开或关闭对外分享
//	@Description	关闭后，这个知识库的全部分享链接从下一次请求起打不开（不删除），重新打开后没过期、没停用的恢复。只读维护期间只能关闭。需要完全控制权限，不接受 API Token。
//	@Tags			share_link
//	@Accept			json
//	@Produce		json
//	@Security		bearerAuth
//	@Param			body	body		domain.UpdateShareLinkSettingReq	true	"开关"
//	@Success		200		{object}	domain.PWResponse
//	@Router			/api/v1/share_link/setting [put]
func (h *ShareLinkHandler) UpdateSetting(c echo.Context) error {
	var req domain.UpdateShareLinkSettingReq
	if ok, err := h.bind(c, &req); !ok {
		return err
	}
	if *req.Enabled && middleware.ReadOnlyMode() {
		return c.JSON(http.StatusServiceUnavailable, domain.PWResponse{Message: "系统维护中，暂时只能关闭，不能打开"})
	}
	if err := h.usecase.SetEnabled(c.Request().Context(), req.KBID, *req.Enabled, callerID(c)); err != nil {
		return h.fail(c, "保存设置失败", err)
	}
	return h.NewResponseWithData(c, nil)
}

// Preview
//
//	@Summary		分享前预览
//	@Description	对这个目录或文档创建分享链接，现在会让外部人员看到多少篇文档（visible_docs）、目录下有多少篇因为访问范围不是「完全开放」被排除（excluded_docs）；partial_visible_docs / partial_excluded_docs 是勾选「同时包含只给部分成员看的内容」（include_partial）后的数量，「完全禁止」始终排除。partial_required 表示目录或文档本身（或上级目录）是「部分开放」，必须带 include_partial 和 confirm_partial；can_include_partial 表示调用者能这样做（完全控制或系统管理员）。shareable 为 false 时 reason 说明原因（没有发布、完全禁止、需要完全控制）。需要文档管理权限，不接受 API Token。
//	@Tags			share_link
//	@Produce		json
//	@Security		bearerAuth
//	@Param			kb_id	query		string	true	"知识库 ID"
//	@Param			node_id	query		string	true	"目录或文档 ID"
//	@Success		200		{object}	domain.PWResponse{data=domain.ShareLinkPreviewResp}
//	@Router			/api/v1/share_link/preview [get]
func (h *ShareLinkHandler) Preview(c echo.Context) error {
	var req domain.ShareLinkPreviewReq
	if ok, err := h.bind(c, &req); !ok {
		return err
	}
	resp, err := h.usecase.Preview(c.Request().Context(), req.KBID, req.NodeID, callerID(c))
	if err != nil {
		return h.fail(c, "获取预览失败", err)
	}
	return h.NewResponseWithData(c, resp)
}

// Create
//
//	@Summary		创建对外分享链接
//	@Description	对一个已发布的目录或文档创建链接：「完全禁止」的（或上级目录是）不能分享；「部分开放」的（或上级目录是）、或要同时包含目录下「部分开放」的内容，须 include_partial 和 confirm_partial 都为 true，且只有完全控制权限和系统管理员能这样做。expires_at 和 permanent 二选一；access 为 password 时 password 为 6 到 32 位；永久且匿名时 confirm_open 须为 true。返回里的 token（地址 /s#{token}）和 password 之后可以用 /secret 再取。知识库须已打开对外分享。需要文档管理权限，不接受 API Token。
//	@Tags			share_link
//	@Accept			json
//	@Produce		json
//	@Security		bearerAuth
//	@Param			Idempotency-Key	header		string						false	"one per submission (16 to 64 letters, digits, - or _): sent again with the same key and content, it is carried out only once, unless what it created has been changed or removed since"
//	@Param			body			body		domain.CreateShareLinkReq	true	"链接"
//	@Success		200				{object}	domain.PWResponse{data=domain.CreateShareLinkResp}
//	@Router			/api/v1/share_link [post]
func (h *ShareLinkHandler) Create(c echo.Context) error {
	var req domain.CreateShareLinkReq
	if ok, err := h.bind(c, &req); !ok {
		return err
	}
	resp, err := h.usecase.Create(c.Request().Context(), &req, callerID(c))
	if err != nil {
		return h.fail(c, "创建分享链接失败", err)
	}
	middleware.SetCreated(c, resp.ID)
	return h.NewResponseWithData(c, resp)
}

// createdUnchanged: the link is still as it was created and the caller may
// still copy it, so the earlier answer with its password is still true (see
// middleware.Unchanged); the check in front of the route has been passed
// again.
func (h *ShareLinkHandler) createdUnchanged(c echo.Context, id string) (bool, error) {
	var req domain.CreateShareLinkReq
	if err := c.Bind(&req); err != nil {
		return false, err
	}
	return h.usecase.Unchanged(c.Request().Context(), req.KBID, id, callerID(c))
}

func (h *ShareLinkHandler) list(c echo.Context, req *domain.ShareLinkListReq) error {
	if err := c.Validate(req); err != nil {
		return h.NewResponseWithError(c, "validate request failed", err)
	}
	resp, err := h.usecase.List(c.Request().Context(), req, callerID(c))
	if err != nil {
		return h.fail(c, "获取分享链接失败", err)
	}
	return h.NewResponseWithData(c, resp)
}

// List
//
//	@Summary		分享链接列表
//	@Description	这个知识库的全部分享链接（停用、过期的也在），可按状态、访问方式、创建人、目录或文档筛选，按名称搜索，按创建时间、到期时间（永久排最后）、访问次数排序。summary 是筛选前的数量：有效（含即将到期）、其中匿名、永久、永久且匿名、3 天内到期、含部分开放内容。partial 为 yes / no 时只看带 / 不带 include_partial 的。creator_access 为 lost 时只看创建人已没有这个知识库的文档管理权限（或账号已删除）的（creator_without_access，summary 里也有数量），账号删除后 creator_name 仍是原来的名称。can_manage 表示调用者能停用、删除这条（创建人或完全控制），can_change 表示能修改、恢复、复制（带 include_partial 的只有完全控制和系统管理员）。不返回标识和密码。需要文档管理权限，不接受 API Token。
//	@Tags			share_link
//	@Produce		json
//	@Security		bearerAuth
//	@Param			kb_id			query		string	true	"知识库 ID"
//	@Param			node_id			query		string	false	"目录或文档 ID"
//	@Param			status			query		string	false	"active、expiring、expired、disabled、switched_off、unavailable"
//	@Param			access			query		string	false	"password 或 anonymous"
//	@Param			creator_id		query		string	false	"创建人"
//	@Param			creator_access	query		string	false	"lost：创建人已无权限"
//	@Param			query			query		string	false	"名称包含"
//	@Param			sort			query		string	false	"created_at、expires_at 或 visit_count"
//	@Param			order			query		string	false	"desc 或 asc"
//	@Param			page			query		int		true	"第几页，从 1 开始"
//	@Param			per_page		query		int		true	"每页几条"
//	@Success		200				{object}	domain.PWResponse{data=domain.ShareLinkListResp}
//	@Router			/api/v1/share_link/list [get]
func (h *ShareLinkHandler) List(c echo.Context) error {
	var req domain.ShareLinkListReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "request params is invalid", err)
	}
	if req.KBID == "" {
		return h.NewResponseWithError(c, "kb_id is required", nil)
	}
	return h.list(c, &req)
}

// ListAll
//
//	@Summary		全部知识库的分享链接
//	@Description	和 /list 一样，kb_id 可以不填（全部知识库）。只有系统管理员能用，不接受 API Token。
//	@Tags			share_link
//	@Produce		json
//	@Security		bearerAuth
//	@Param			kb_id			query		string	false	"知识库 ID，不填为全部"
//	@Param			status			query		string	false	"状态"
//	@Param			access			query		string	false	"password 或 anonymous"
//	@Param			creator_id		query		string	false	"创建人"
//	@Param			creator_access	query		string	false	"lost：创建人已无权限"
//	@Param			query			query		string	false	"名称包含"
//	@Param			sort			query		string	false	"created_at、expires_at 或 visit_count"
//	@Param			order			query		string	false	"desc 或 asc"
//	@Param			page			query		int		true	"第几页，从 1 开始"
//	@Param			per_page		query		int		true	"每页几条"
//	@Success		200				{object}	domain.PWResponse{data=domain.ShareLinkListResp}
//	@Router			/api/v1/share_link/all [get]
func (h *ShareLinkHandler) ListAll(c echo.Context) error {
	var req domain.ShareLinkListReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "request params is invalid", err)
	}
	return h.list(c, &req)
}

// Secret
//
//	@Summary		取分享链接的标识和密码
//	@Description	用于复制链接（地址 /s#{token}）和密码。token 或 password 为空表示不能再显示（换过 JWT_SECRET），需要重新设置密码或重新创建链接。只有创建人和完全控制权限能取（带 include_partial 的只有完全控制和系统管理员），不接受 API Token。
//	@Tags			share_link
//	@Produce		json
//	@Security		bearerAuth
//	@Param			kb_id	query		string	true	"知识库 ID"
//	@Param			id		query		string	true	"链接 ID"
//	@Success		200		{object}	domain.PWResponse{data=domain.ShareLinkSecretResp}
//	@Router			/api/v1/share_link/secret [get]
func (h *ShareLinkHandler) Secret(c echo.Context) error {
	var req domain.ShareLinkIDReq
	if ok, err := h.bind(c, &req); !ok {
		return err
	}
	resp, err := h.usecase.Secret(c.Request().Context(), req.KBID, req.ID, callerID(c))
	if err != nil {
		return h.fail(c, "获取链接失败", err)
	}
	return h.NewResponseWithData(c, resp)
}

// Update
//
//	@Summary		修改分享链接
//	@Description	修改有效期（expires_at 和 permanent 二选一）和访问方式。updated_at 填打开修改窗口时链接的 updated_at：链接在那之后被改过（包括停用、启用）时不保存，返回「分享链接刚被修改过，请刷新后再试」。密码最多 72 个字节（一个汉字 3 个字节）。access 为 password 时，password 为空表示不改密码（原来是匿名的必须填）。改密码或访问方式后，已经打开的会话立即失效。永久且匿名时 confirm_open 须为 true。include_partial 不填表示不改，改成 true 时同创建一样须 confirm_partial 和完全控制；改动后已经打开的会话失效。只有创建人和完全控制权限能改（带 include_partial 的只有完全控制和系统管理员），不接受 API Token。
//	@Tags			share_link
//	@Accept			json
//	@Produce		json
//	@Security		bearerAuth
//	@Param			body	body		domain.UpdateShareLinkReq	true	"修改"
//	@Success		200		{object}	domain.PWResponse
//	@Router			/api/v1/share_link/update [post]
func (h *ShareLinkHandler) Update(c echo.Context) error {
	var req domain.UpdateShareLinkReq
	if ok, err := h.bind(c, &req); !ok {
		return err
	}
	if err := h.usecase.Update(c.Request().Context(), &req, callerID(c)); err != nil {
		return h.fail(c, "修改分享链接失败", err)
	}
	return h.NewResponseWithData(c, nil)
}

// Disable
//
//	@Summary		停用分享链接
//	@Description	停用一条或多条（最多 200 条），已经打开的会话立即失效；已停用的不变。不能管理的（不是创建人又没有完全控制）跳过并在 skipped 里说明。不接受 API Token。
//	@Tags			share_link
//	@Accept			json
//	@Produce		json
//	@Security		bearerAuth
//	@Param			body	body		domain.ShareLinkIDsReq	true	"链接"
//	@Success		200		{object}	domain.PWResponse{data=domain.ShareLinkBatchResp}
//	@Router			/api/v1/share_link/disable [post]
func (h *ShareLinkHandler) Disable(c echo.Context) error {
	var req domain.ShareLinkIDsReq
	if ok, err := h.bind(c, &req); !ok {
		return err
	}
	resp, err := h.usecase.Disable(c.Request().Context(), req.KBID, req.IDs, callerID(c))
	if err != nil {
		return h.fail(c, "停用分享链接失败", err)
	}
	return h.NewResponseWithData(c, resp)
}

// Enable
//
//	@Summary		重新启用分享链接
//	@Description	停用前打开的会话不会恢复，需要重新输入密码。只有创建人和完全控制权限能用（带 include_partial 的只有完全控制和系统管理员），不接受 API Token。
//	@Tags			share_link
//	@Accept			json
//	@Produce		json
//	@Security		bearerAuth
//	@Param			body	body		domain.ShareLinkIDReq	true	"链接"
//	@Success		200		{object}	domain.PWResponse
//	@Router			/api/v1/share_link/enable [post]
func (h *ShareLinkHandler) Enable(c echo.Context) error {
	var req domain.ShareLinkIDReq
	if ok, err := h.bind(c, &req); !ok {
		return err
	}
	if err := h.usecase.Enable(c.Request().Context(), req.KBID, req.ID, callerID(c)); err != nil {
		return h.fail(c, "启用分享链接失败", err)
	}
	return h.NewResponseWithData(c, nil)
}

// Delete
//
//	@Summary		删除分享链接
//	@Description	删除后链接打不开，访问记录一起删除，操作记录保留。只有创建人和完全控制权限能删，不接受 API Token。
//	@Tags			share_link
//	@Accept			json
//	@Produce		json
//	@Security		bearerAuth
//	@Param			body	body		domain.ShareLinkIDReq	true	"链接"
//	@Success		200		{object}	domain.PWResponse
//	@Router			/api/v1/share_link/delete [post]
func (h *ShareLinkHandler) Delete(c echo.Context) error {
	var req domain.ShareLinkIDReq
	if ok, err := h.bind(c, &req); !ok {
		return err
	}
	if err := h.usecase.Delete(c.Request().Context(), req.KBID, req.ID, callerID(c)); err != nil {
		return h.fail(c, "删除分享链接失败", err)
	}
	return h.NewResponseWithData(c, nil)
}

// Visits
//
//	@Summary		分享链接的访问记录
//	@Description	最近 90 天的访问记录，新的在前：打开的文档（view）和输错密码（wrong_password）。来源 IP 只给完全控制权限和系统管理员（ip_visible），其他人为空。需要文档管理权限，不接受 API Token。
//	@Tags			share_link
//	@Produce		json
//	@Security		bearerAuth
//	@Param			kb_id		query		string	true	"知识库 ID"
//	@Param			id			query		string	true	"链接 ID"
//	@Param			page		query		int		true	"第几页，从 1 开始"
//	@Param			per_page	query		int		true	"每页几条"
//	@Success		200			{object}	domain.PWResponse{data=domain.ShareLinkVisitsResp}
//	@Router			/api/v1/share_link/visits [get]
func (h *ShareLinkHandler) Visits(c echo.Context) error {
	var req domain.ShareLinkVisitsReq
	if ok, err := h.bind(c, &req); !ok {
		return err
	}
	resp, err := h.usecase.Visits(c.Request().Context(), &req, callerID(c))
	if err != nil {
		return h.fail(c, "获取访问记录失败", err)
	}
	return h.NewResponseWithData(c, resp)
}

// Audits
//
//	@Summary		分享链接的操作记录
//	@Description	谁在什么时候创建、修改、停用、启用、删除了哪条链接，以及开关的打开和关闭，新的在前；链接删除后仍保留。不含密码和完整标识。需要文档管理权限，不接受 API Token。
//	@Tags			share_link
//	@Produce		json
//	@Security		bearerAuth
//	@Param			kb_id		query		string	true	"知识库 ID"
//	@Param			link_id		query		string	false	"只看这条链接"
//	@Param			page		query		int		true	"第几页，从 1 开始"
//	@Param			per_page	query		int		true	"每页几条"
//	@Success		200			{object}	domain.PWResponse{data=domain.ShareLinkAuditsResp}
//	@Router			/api/v1/share_link/audits [get]
func (h *ShareLinkHandler) Audits(c echo.Context) error {
	var req domain.ShareLinkAuditsReq
	if ok, err := h.bind(c, &req); !ok {
		return err
	}
	resp, err := h.usecase.Audits(c.Request().Context(), &req)
	if err != nil {
		return h.fail(c, "获取操作记录失败", err)
	}
	return h.NewResponseWithData(c, resp)
}
