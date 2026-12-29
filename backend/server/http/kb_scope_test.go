package http_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"
	echoMiddleware "github.com/labstack/echo/v4/middleware"

	authv1 "github.com/chaitin/panda-wiki/api/auth/v1"
	contributev1 "github.com/chaitin/panda-wiki/api/contribute/v1"
	convv1 "github.com/chaitin/panda-wiki/api/conversation/v1"
	crawlerv1 "github.com/chaitin/panda-wiki/api/crawler/v1"
	kbv1 "github.com/chaitin/panda-wiki/api/kb/v1"
	navv1 "github.com/chaitin/panda-wiki/api/nav/v1"
	nodev1 "github.com/chaitin/panda-wiki/api/node/v1"
	statv1 "github.com/chaitin/panda-wiki/api/stat/v1"
	tokenv1 "github.com/chaitin/panda-wiki/api/token/v1"
	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/handler"
	v1 "github.com/chaitin/panda-wiki/handler/v1"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/middleware"
	pwhttp "github.com/chaitin/panda-wiki/server/http"
)

// kbRoute is how a route's handler reads the knowledge base id: bound into
// a request struct (req), read with c.QueryParam(param), or (form) the
// checked id, compared here with what c.FormValue reads. scope is the
// middleware configuration (Field is filled in from the binding).
type kbRoute struct {
	req   func() any
	param string
	form  bool
	scope middleware.KBScope
}

// scopeOf is the configuration the route's check must have.
func (r kbRoute) scopeOf(method string) middleware.KBScope {
	sc := r.scope
	sc.Field = r.kbField(method)
	return sc
}

func scopeString(sc middleware.KBScope) string {
	s := sc.Field
	if sc.Multipart {
		s += ";multipart"
	}
	if sc.Optional {
		s += ";optional"
	}
	return s
}

// kbRoutes lists every route that has a knowledge base permission check,
// with what its handler actually reads. TestKBRouteTable keeps it complete.
var kbRoutes = map[string]kbRoute{
	"GET /api/v1/comment":                        {req: func() any { return &domain.CommentListReq{} }},
	"POST /api/v1/comment/delete":                {req: func() any { return &domain.CommentDeleteReq{} }},
	"GET /api/v1/knowledge_base/detail":          {param: "id"},
	"PUT /api/v1/knowledge_base/detail":          {req: func() any { return &domain.UpdateKnowledgeBaseReq{} }},
	"GET /api/v1/knowledge_base/user/list":       {req: func() any { return &kbv1.KBUserListReq{} }},
	"POST /api/v1/knowledge_base/user/invite":    {req: func() any { return &kbv1.KBUserInviteReq{} }},
	"PATCH /api/v1/knowledge_base/user/update":   {req: func() any { return &kbv1.KBUserUpdateReq{} }},
	"DELETE /api/v1/knowledge_base/user/delete":  {req: func() any { return &kbv1.KBUserDeleteReq{} }},
	"POST /api/v1/knowledge_base/release":        {req: func() any { return &domain.CreateKBReleaseReq{} }},
	"GET /api/v1/knowledge_base/release/list":    {req: func() any { return &domain.GetKBReleaseListReq{} }},
	"GET /api/v1/auth/get":                       {req: func() any { return &authv1.AuthGetReq{} }},
	"POST /api/v1/auth/set":                      {req: func() any { return &authv1.AuthSetReq{} }},
	"DELETE /api/v1/auth/delete":                 {req: func() any { return &authv1.AuthDeleteReq{} }},
	"GET /api/v1/nav/list":                       {req: func() any { return &navv1.NavListReq{} }},
	"POST /api/v1/nav/add":                       {req: func() any { return &navv1.NavAddReq{} }},
	"DELETE /api/v1/nav/delete":                  {req: func() any { return &navv1.NavDeleteReq{} }},
	"PATCH /api/v1/nav/update":                   {req: func() any { return &navv1.NavUpdateReq{} }},
	"POST /api/v1/nav/move":                      {req: func() any { return &navv1.NavMoveReq{} }},
	"GET /api/v1/conversation":                   {req: func() any { return &domain.ConversationListReq{} }},
	"GET /api/v1/conversation/detail":            {req: func() any { return &convv1.GetConversationDetailReq{} }},
	"GET /api/v1/conversation/message/list":      {req: func() any { return &domain.MessageListReq{} }},
	"GET /api/v1/conversation/message/detail":    {req: func() any { return &convv1.GetMessageDetailReq{} }},
	"GET /api/v1/app/detail":                     {param: "kb_id"},
	"PUT /api/v1/app":                            {req: func() any { return &domain.UpdateAppReq{} }},
	"DELETE /api/v1/app":                         {param: "kb_id"},
	"POST /api/v1/app/openai_api/reset_secret":   {req: func() any { return &v1.OpenAIBotResetKeyReq{} }},
	"GET /api/v1/stat/instant_count":             {req: func() any { return &statv1.StatInstantCountReq{} }},
	"GET /api/v1/stat/instant_pages":             {req: func() any { return &statv1.StatInstantPagesReq{} }},
	"GET /api/v1/stat/count":                     {req: func() any { return &statv1.StatCountReq{} }},
	"GET /api/v1/stat/geo_count":                 {req: func() any { return &statv1.StatGeoCountReq{} }},
	"GET /api/v1/stat/conversation_distribution": {req: func() any { return &statv1.StatConversationDistributionReq{} }},
	"GET /api/v1/stat/hot_pages":                 {req: func() any { return &statv1.StatHotPagesReq{} }},
	"GET /api/v1/stat/referer_hosts":             {req: func() any { return &statv1.StatRefererHostsReq{} }},
	"GET /api/v1/stat/browsers":                  {req: func() any { return &statv1.StatBrowsersReq{} }},
	"GET /api/v1/stat/trend":                     {req: func() any { return &statv1.StatTrendReq{} }},
	"GET /api/v1/node/list":                      {req: func() any { return &domain.GetNodeListReq{} }},
	"GET /api/v1/node/list/group/nav":            {req: func() any { return &nodev1.NodeListGroupNavReq{} }},
	"GET /api/v1/node/stats":                     {req: func() any { return &nodev1.NodeStatsReq{} }},
	"POST /api/v1/node":                          {req: func() any { return &domain.CreateNodeReq{} }},
	"GET /api/v1/node/detail":                    {req: func() any { return &nodev1.GetNodeDetailReq{} }},
	"PUT /api/v1/node/detail":                    {req: func() any { return &domain.UpdateNodeReq{} }},
	"GET /api/v1/node/draft/snapshot/list":       {req: func() any { return &nodev1.NodeDraftSnapshotListReq{} }},
	"GET /api/v1/node/draft/snapshot/detail":     {req: func() any { return &nodev1.NodeDraftSnapshotDetailReq{} }},
	"POST /api/v1/node/draft/snapshot/restore":   {req: func() any { return &nodev1.NodeDraftSnapshotRestoreReq{} }},
	"POST /api/v1/node/draft/release/restore":    {req: func() any { return &nodev1.NodeDraftReleaseRestoreReq{} }},
	"GET /api/pro/v1/node/release/list":          {req: func() any { return &nodev1.NodeReleaseListReq{} }},
	"GET /api/pro/v1/node/release/detail":        {req: func() any { return &nodev1.NodeReleaseDetailReq{} }},
	"POST /api/v1/node/summary":                  {req: func() any { return &domain.NodeSummaryReq{} }},
	"POST /api/v1/node/summary/stream":           {req: func() any { return &domain.NodeSummaryReq{} }},
	"POST /api/v1/node/action":                   {req: func() any { return &domain.NodeActionReq{} }},
	"POST /api/v1/node/move":                     {req: func() any { return &domain.MoveNodeReq{} }},
	"POST /api/v1/node/move/nav":                 {req: func() any { return &nodev1.NodeMoveNavReq{} }},
	"POST /api/v1/node/batch_move":               {req: func() any { return &domain.BatchMoveReq{} }},
	"GET /api/v1/node/recommend_nodes":           {req: func() any { return &domain.GetRecommendNodeListReq{} }},
	"POST /api/v1/node/restudy":                  {req: func() any { return &nodev1.NodeRestudyReq{} }},
	"GET /api/v1/node/permission":                {req: func() any { return &nodev1.NodePermissionReq{} }},
	"PATCH /api/v1/node/permission/edit":         {req: func() any { return &nodev1.NodePermissionEditReq{} }},
	"POST /api/v1/file/upload":                   {form: true, scope: middleware.KBScope{Multipart: true, Optional: true}},
	"POST /api/v1/file/upload/url":               {req: func() any { return &domain.UploadByUrlReq{} }, scope: middleware.KBScope{Optional: true}},
	"GET /api/v1/file/access":                    {req: func() any { return &domain.FileAccessReq{} }},
	"PUT /api/v1/file/access":                    {req: func() any { return &domain.UpdateFileAccessReq{} }},
	"POST /api/v1/crawler/parse":                 {req: func() any { return &crawlerv1.CrawlerParseReq{} }},
	"POST /api/v1/crawler/export":                {req: func() any { return &crawlerv1.CrawlerExportReq{} }},
	"POST /api/v1/mcp_token":                     {req: func() any { return &domain.MCPTokenCreateReq{} }},
	"GET /api/v1/mcp_token/kb/list":              {req: func() any { return &domain.MCPTokenKBListReq{} }},
	"GET /api/v1/mcp_reader/setting":             {req: func() any { return &domain.MCPReaderSettingReq{} }},
	"PUT /api/v1/mcp_reader/setting":             {req: func() any { return &domain.UpdateMCPReaderSettingReq{} }},
	"GET /api/v1/mcp_reader/keys":                {req: func() any { return &domain.MCPReaderKBKeysReq{} }},
	"POST /api/v1/mcp_reader/keys/revoke":        {req: func() any { return &domain.MCPReaderKBRevokeReq{} }},
	"POST /api/v1/mcp_reader/keys/revoke_all":    {req: func() any { return &domain.MCPReaderKBRevokeAllReq{} }},
	"POST /api/v1/mcp_token/kb/revoke":           {req: func() any { return &domain.MCPTokenKBRevokeReq{} }},
	"GET /api/v1/share_link/setting":             {req: func() any { return &domain.ShareLinkKBReq{} }},
	"PUT /api/v1/share_link/setting":             {req: func() any { return &domain.UpdateShareLinkSettingReq{} }},
	"GET /api/v1/share_link/preview":             {req: func() any { return &domain.ShareLinkPreviewReq{} }},
	"POST /api/v1/share_link":                    {req: func() any { return &domain.CreateShareLinkReq{} }},
	"GET /api/v1/share_link/list":                {req: func() any { return &domain.ShareLinkListReq{} }},
	"GET /api/v1/share_link/secret":              {req: func() any { return &domain.ShareLinkIDReq{} }},
	"POST /api/v1/share_link/update":             {req: func() any { return &domain.UpdateShareLinkReq{} }},
	"POST /api/v1/share_link/disable":            {req: func() any { return &domain.ShareLinkIDsReq{} }},
	"POST /api/v1/share_link/enable":             {req: func() any { return &domain.ShareLinkIDReq{} }},
	"POST /api/v1/share_link/delete":             {req: func() any { return &domain.ShareLinkIDReq{} }},
	"GET /api/v1/share_link/visits":              {req: func() any { return &domain.ShareLinkVisitsReq{} }},
	"GET /api/v1/share_link/audits":              {req: func() any { return &domain.ShareLinkAuditsReq{} }},
	"POST /api/pro/v1/auth/group/create":         {req: func() any { return &authv1.AuthGroupCreateReq{} }},
	"PATCH /api/pro/v1/auth/group/update":        {req: func() any { return &authv1.AuthGroupUpdateReq{} }},
	"PATCH /api/pro/v1/auth/group/move":          {req: func() any { return &authv1.AuthGroupMoveReq{} }},
	"DELETE /api/pro/v1/auth/group/delete":       {req: func() any { return &authv1.AuthGroupDeleteReq{} }},
	"GET /api/pro/v1/auth/group/list":            {req: func() any { return &authv1.AuthGroupListReq{} }},
	"GET /api/pro/v1/auth/group/tree":            {req: func() any { return &authv1.AuthGroupTreeReq{} }},
	"GET /api/pro/v1/auth/group/detail":          {req: func() any { return &authv1.AuthGroupDetailReq{} }},
	"GET /api/pro/v1/contribute/list":            {req: func() any { return &contributev1.ContributeListReq{} }},
	"GET /api/pro/v1/contribute/detail":          {req: func() any { return &contributev1.ContributeDetailReq{} }},
	"POST /api/pro/v1/contribute/audit":          {req: func() any { return &contributev1.ContributeAuditReq{} }},
	"POST /api/pro/v1/comment_moderate":          {req: func() any { return &domain.CommentModerateListReq{} }},
	"GET /api/pro/v1/document/list":              {req: func() any { return &domain.DocumentFeedbackListReq{} }},
	"DELETE /api/pro/v1/document/feedback":       {req: func() any { return &domain.DocumentFeedbackDeleteReq{} }},
	"GET /api/pro/v1/block":                      {req: func() any { return &domain.BlockWordsReq{} }},
	"POST /api/pro/v1/block":                     {req: func() any { return &domain.SaveBlockWordsReq{} }},
	"GET /api/pro/v1/prompt":                     {req: func() any { return &domain.GetPromptReq{} }},
	"PUT /api/pro/v1/prompt":                     {req: func() any { return &domain.UpdatePromptReq{} }},
	"POST /api/pro/v1/auth/group/sync":           {req: func() any { return &authv1.AuthGroupSyncReq{} }},
	"GET /api/pro/v1/auth/group/sync/status":     {req: func() any { return &authv1.AuthGroupSyncStatusReq{} }},
	"PATCH /api/pro/v1/auth/group/sync/setting":  {req: func() any { return &authv1.AuthGroupSyncSettingReq{} }},
	"POST /api/pro/v1/token/create":              {req: func() any { return &tokenv1.APITokenCreateReq{} }},
	"GET /api/pro/v1/token/list":                 {req: func() any { return &tokenv1.APITokenListReq{} }},
	"PATCH /api/pro/v1/token/update":             {req: func() any { return &tokenv1.APITokenUpdateReq{} }},
	"DELETE /api/pro/v1/token/delete":            {req: func() any { return &tokenv1.APITokenDeleteReq{} }},
}

// recordingAuth stands in for the auth middleware: the knowledge base check
// answers with the field it was configured with instead of calling the
// handler, so each route's configuration can be read back.
type recordingAuth struct{}

func (recordingAuth) Authorize(next echo.HandlerFunc) echo.HandlerFunc    { return next }
func (recordingAuth) AuthorizeMCP(next echo.HandlerFunc) echo.HandlerFunc { return next }
func (recordingAuth) ValidateUserRole(consts.UserRole) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc { return next }
}
func (a recordingAuth) ValidateKBUserPerm(p consts.UserKBPermission) echo.MiddlewareFunc {
	return a.ValidateKBUserPermField(p, middleware.KBFieldKBID)
}
func (a recordingAuth) ValidateKBUserPermField(p consts.UserKBPermission, field string) echo.MiddlewareFunc {
	return a.ValidateKBUserPermScope(p, middleware.KBScope{Field: field})
}
func (recordingAuth) ValidateKBUserPermScope(_ consts.UserKBPermission, sc middleware.KBScope) echo.MiddlewareFunc {
	return func(echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error { return c.String(http.StatusTeapot, scopeString(sc)) }
	}
}
func (recordingAuth) CheckKBPerm(echo.Context, string, consts.UserKBPermission) error {
	return errors.New("recording")
}
func (recordingAuth) RequireAnyKBPerm(consts.UserKBPermission) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc { return next }
}
func (recordingAuth) ValidateLicenseEdition(...consts.LicenseEdition) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc { return next }
}
func (recordingAuth) MustGetUserID(echo.Context) (string, bool)  { return "", false }
func (recordingAuth) AccountActive(context.Context, string) bool { return false }

// registerV1 registers the real routes of the handlers that use knowledge
// base checks (usecases are nil: only the routing is exercised).
func registerV1(e *echo.Echo, auth middleware.AuthMiddleware) {
	logger := &log.Logger{Logger: slog.Default()}
	base := &handler.BaseHandler{Router: e, V1Auth: auth}
	v1.NewCommentHandler(e, base, logger, auth, nil)
	v1.NewKnowledgeBaseHandler(base, e, nil, nil, auth, logger)
	v1.NewAuthV1Handler(e, base, logger, nil)
	v1.NewNavHandler(base, e, nil, auth, logger)
	v1.NewConversationHandler(e, base, logger, auth, nil)
	v1.NewAppHandler(e, base, logger, auth, nil, nil, nil, nil)
	v1.NewStatHandler(base, e, nil, logger, auth)
	v1.NewNodeHandler(base, e, nil, auth, logger)
	v1.NewFileHandler(e, base, logger, auth, nil, &config.Config{}, nil, nil, nil)
	v1.NewFileAccessHandler(e, base, logger, auth, nil)
	v1.NewCrawlerHandler(e, base, auth, logger, &config.Config{}, nil, nil)
	v1.NewMCPTokenHandler(e, base, logger, auth, nil)
	v1.NewMCPReaderHandler(e, base, logger, auth, nil, nil)
	v1.NewShareLinkHandler(e, base, logger, auth, nil)
	v1.NewAuthGroupHandler(e, base, logger, auth, nil)
	v1.NewContributeHandler(e, base, logger, auth, nil)
	v1.NewDocFeedbackHandler(e, base, logger, auth, nil)
	v1.NewQASettingHandler(e, base, logger, auth, nil)
	v1.NewAuthGroupSyncHandler(e, base, logger, auth, nil)
	v1.NewAPITokenHandler(e, base, logger, auth, nil)
}

// kbField is the name the handler reads the knowledge base id under, from
// the struct tag that echo's binder uses for the method.
func (r kbRoute) kbField(method string) string {
	if r.param != "" {
		return r.param
	}
	if r.form {
		return middleware.KBFieldKBID
	}
	tag := "json"
	if method == http.MethodGet || method == http.MethodDelete {
		tag = "query"
	}
	t := reflect.TypeOf(r.req()).Elem()
	var names []string
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		goName := strings.ToLower(f.Name)
		if goName == "kbid" || (goName == "id" && (t.Name() == "UpdateKnowledgeBaseReq")) {
			name, _, _ := strings.Cut(f.Tag.Get(tag), ",")
			names = append(names, name)
		}
	}
	if len(names) != 1 {
		return fmt.Sprintf("<%d knowledge base fields>", len(names))
	}
	return names[0]
}

// bound runs the real binder (and c.QueryParam for param routes) on req.
func (r kbRoute) bound(t *testing.T, req *http.Request) (string, error) {
	t.Helper()
	e := echo.New()
	e.Binder = &pwhttp.MyBinder{}
	c := e.NewContext(req, httptest.NewRecorder())
	if r.param != "" {
		return c.QueryParam(r.param), nil
	}
	if r.form {
		return c.FormValue(middleware.KBFieldKBID), nil
	}
	dst := r.req()
	if err := c.Bind(dst); err != nil {
		return "", err
	}
	v := reflect.ValueOf(dst).Elem()
	for i := 0; i < v.NumField(); i++ {
		name := strings.ToLower(v.Type().Field(i).Name)
		if name == "kbid" || (name == "id" && v.Type().Name() == "UpdateKnowledgeBaseReq") {
			return v.Field(i).String(), nil
		}
	}
	t.Fatalf("%T has no knowledge base field", dst)
	return "", nil
}

// TestKBRouteTable: every route with a knowledge base check is in kbRoutes,
// and its check reads the same field its handler binds.
func TestKBRouteTable(t *testing.T) {
	e := echo.New()
	e.Use(echoMiddleware.RecoverWithConfig(echoMiddleware.RecoverConfig{DisablePrintStack: true, DisableErrorHandler: true}))
	registerV1(e, recordingAuth{})
	checked := map[string]string{}
	for _, rt := range e.Routes() {
		// /api/pro/v1: paths of the admin console's pro client implemented here
		console := strings.HasPrefix(rt.Path, "/api/v1/") || strings.HasPrefix(rt.Path, "/api/pro/v1/")
		if !console || rt.Method == echo.RouteNotFound {
			continue
		}
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, httptest.NewRequest(rt.Method, rt.Path, nil))
		if rec.Code == http.StatusTeapot {
			checked[rt.Method+" "+rt.Path] = rec.Body.String()
		}
	}
	var missing, extra []string
	for k, field := range checked {
		r, ok := kbRoutes[k]
		if !ok {
			missing = append(missing, k)
			continue
		}
		method, _, _ := strings.Cut(k, " ")
		if want := scopeString(r.scopeOf(method)); field != want {
			t.Errorf("%s: permission check reads %q, handler reads %q", k, field, want)
		}
	}
	for k := range kbRoutes {
		if _, ok := checked[k]; !ok {
			extra = append(extra, k)
		}
	}
	sort.Strings(missing)
	sort.Strings(extra)
	if len(missing) > 0 || len(extra) > 0 {
		t.Fatalf("route table out of date: checked but not listed %v; listed but not checked %v", missing, extra)
	}
}

type kbCase struct {
	name   string
	query  string // raw query string
	ctype  string
	body   string
	accept bool // the check may accept it (it must then equal the binding)
}

// kbCases builds requests for a route whose knowledge base field is field.
// The checked id is always "A"; "B" is another knowledge base.
func kbCases(method, field string) []kbCase {
	other := "kb_id"
	if field == "kb_id" {
		other = "id"
	}
	kelvin := strings.Replace(field, "k", "\u212a", 1) // KELVIN SIGN folds to k
	upper := strings.ToUpper(field)
	if method == http.MethodGet || method == http.MethodDelete {
		cs := []kbCase{
			{name: "normal", query: field + "=A", accept: true},
			{name: "missing", query: "", accept: false},
			{name: "empty", query: field + "=", accept: false},
			{name: "repeated", query: field + "=A&" + field + "=B"},
			{name: "upper variant", query: field + "=A&" + upper + "=B"},
			{name: "upper only", query: upper + "=A"},
			{name: "unicode fold variant", query: field + "=A&" + url.QueryEscape(kelvin) + "=B"},
		}
		if field == "id" {
			cs = append(cs, kbCase{name: "kb_id differs", query: "id=A&kb_id=B"})
		} else {
			// id is another resource's id there: it may differ
			cs = append(cs, kbCase{name: "resource id", query: "kb_id=A&id=7", accept: true})
		}
		return cs
	}
	j := "application/json"
	cs := []kbCase{
		{name: "normal", ctype: j, body: `{"` + field + `":"A"}`, accept: true},
		{name: "charset", ctype: j + "; charset=utf-8", body: `{"` + field + `":"A"}`, accept: true},
		{name: "empty body", ctype: j, body: ""},
		{name: "missing", ctype: j, body: `{"x":"A"}`},
		{name: "null", ctype: j, body: `{"` + field + `":null}`},
		{name: "number", ctype: j, body: `{"` + field + `":1}`},
		{name: "not an object", ctype: j, body: `["A"]`},
		{name: "invalid", ctype: j, body: `{"` + field + `":"A"`},
		{name: "trailing data", ctype: j, body: `{"` + field + `":"A"} {"` + field + `":"B"}`},
		{name: "repeated", ctype: j, body: `{"` + field + `":"A","` + field + `":"B"}`},
		{name: "upper variant", ctype: j, body: `{"` + field + `":"A","` + upper + `":"B"}`},
		{name: "upper only", ctype: j, body: `{"` + upper + `":"A"}`},
		{name: "unicode fold variant", ctype: j, body: `{"` + field + `":"A","` + kelvin + `":"B"}`},
		{name: "escaped key", ctype: j, body: `{"` + field + `":"A","` + fmt.Sprintf(`\u%04x`, field[0]) + field[1:] + `":"B"}`},
		{name: "query differs", ctype: j, query: field + "=B", body: `{"` + field + `":"A"}`},
		{name: "query same", ctype: j, query: field + "=A", body: `{"` + field + `":"A"}`, accept: true},
		{name: "query same repeated", ctype: j, query: field + "=A&" + field + "=A", body: `{"` + field + `":"A"}`},
		{name: "query same upper", ctype: j, query: upper + "=A", body: `{"` + field + `":"A"}`},
		{name: "query empty", ctype: j, query: field + "=", body: `{"` + field + `":"A"}`},
		{name: "query only", ctype: j, query: field + "=A", body: `{}`},
		{name: "query only empty body", ctype: j, query: field + "=A", body: ""},
		{name: "form", ctype: "application/x-www-form-urlencoded", body: field + "=A"},
		{name: "form repeated", ctype: "application/x-www-form-urlencoded", body: field + "=A&" + field + "=B"},
		{name: "form and query", ctype: "application/x-www-form-urlencoded", query: field + "=B", body: field + "=A"},
		{name: "form variant", ctype: "application/x-www-form-urlencoded", body: field + "=A&" + upper + "=B"},
		{name: "multipart", ctype: "multipart/form-data; boundary=XX", body: "--XX\r\nContent-Disposition: form-data; name=\"" + field + "\"\r\n\r\nA\r\n--XX--\r\n"},
		{name: "multipart and query", ctype: "multipart/form-data; boundary=XX", query: field + "=B", body: "--XX\r\nContent-Disposition: form-data; name=\"" + field + "\"\r\n\r\nA\r\n--XX--\r\n"},
		{name: "text/plain", ctype: "text/plain", body: `{"` + field + `":"A"}`},
		{name: "no content type", ctype: "", body: `{"` + field + `":"A"}`},
	}
	if field == "id" {
		cs = append(cs,
			kbCase{name: "query kb_id same", ctype: j, query: "kb_id=A", body: `{"id":"A"}`, accept: true},
			kbCase{name: "query kb_id differs", ctype: j, query: "kb_id=B", body: `{"id":"A"}`},
			kbCase{name: "kb_id differs", ctype: j, body: `{"id":"A","kb_id":"B"}`},
			kbCase{name: "kb_id same", ctype: j, body: `{"id":"A","kb_id":"A"}`, accept: true})
	} else {
		cs = append(cs, kbCase{name: "resource id", ctype: j, body: `{"kb_id":"A","` + other + `":"7"}`, accept: true})
	}
	return cs
}

// multipartBody builds a multipart body; a part named "file:<name>" is a
// file part.
func multipartBody(parts ...[2]string) string {
	var b strings.Builder
	for _, p := range parts {
		name, isFile := strings.CutPrefix(p[0], "file:")
		if isFile {
			fmt.Fprintf(&b, "--XX\r\nContent-Disposition: form-data; name=%q; filename=\"f.txt\"\r\nContent-Type: text/plain\r\n\r\n%s\r\n", name, p[1])
		} else {
			fmt.Fprintf(&b, "--XX\r\nContent-Disposition: form-data; name=%q\r\n\r\n%s\r\n", name, p[1])
		}
	}
	b.WriteString("--XX--\r\n")
	return b.String()
}

// multipartCases: requests for an upload route (multipart, kb_id field).
func multipartCases() []kbCase {
	m := "multipart/form-data; boundary=XX"
	file := [2]string{"file:file", "content"}
	kb := func(v string) [2]string { return [2]string{"kb_id", v} }
	kelvin := strings.Replace("kb_id", "k", "\u212a", 1)
	return []kbCase{
		{name: "normal", ctype: m, body: multipartBody(kb("A"), file), accept: true},
		{name: "no kb_id", ctype: m, body: multipartBody(file), accept: true},
		{name: "empty kb_id", ctype: m, body: multipartBody(kb(""), file), accept: true},
		{name: "repeated", ctype: m, body: multipartBody(kb("A"), kb("B"), file)},
		{name: "repeated same", ctype: m, body: multipartBody(kb("A"), kb("A"), file)},
		{name: "upper variant", ctype: m, body: multipartBody(kb("A"), [2]string{"KB_ID", "B"}, file)},
		{name: "upper only", ctype: m, body: multipartBody([2]string{"KB_ID", "A"}, file)},
		{name: "unicode fold variant", ctype: m, body: multipartBody(kb("A"), [2]string{kelvin, "B"}, file)},
		{name: "file part named kb_id", ctype: m, body: multipartBody(kb("A"), [2]string{"file:kb_id", "B"}, file)},
		{name: "query same", ctype: m, query: "kb_id=A", body: multipartBody(kb("A"), file), accept: true},
		{name: "query differs", ctype: m, query: "kb_id=B", body: multipartBody(kb("A"), file)},
		{name: "query only", ctype: m, query: "kb_id=A", body: multipartBody(file), accept: true},
		{name: "query with empty form value", ctype: m, query: "kb_id=A", body: multipartBody(kb(""), file)},
		{name: "query repeated", ctype: m, query: "kb_id=A&kb_id=A", body: multipartBody(kb("A"), file)},
		{name: "query upper", ctype: m, query: "KB_ID=B", body: multipartBody(kb("A"), file)},
		{name: "query upper only", ctype: m, query: "KB_ID=A", body: multipartBody(file)},
		{name: "invalid multipart", ctype: m, body: "--XX\r\nbroken"},
		{name: "json", ctype: "application/json", body: `{"kb_id":"A"}`},
		{name: "form urlencoded", ctype: "application/x-www-form-urlencoded", body: "kb_id=A"},
		{name: "empty body", ctype: m, body: "", accept: true},
		{name: "empty body with query", ctype: m, query: "kb_id=A", body: ""},
	}
}

func newKBRequest(method, path string, kc kbCase) *http.Request {
	target := path
	if kc.query != "" {
		target += "?" + kc.query
	}
	req := httptest.NewRequest(method, target, strings.NewReader(kc.body))
	if kc.body == "" {
		req = httptest.NewRequest(method, target, nil)
	}
	if kc.ctype != "" {
		req.Header.Set(echo.HeaderContentType, kc.ctype)
	}
	return req
}

// numericID: the request struct's ID field is a number.
func numericID(req any) bool {
	f, ok := reflect.TypeOf(req).Elem().FieldByName("ID")
	if !ok {
		return false
	}
	switch f.Type.Kind() {
	case reflect.Int, reflect.Int64, reflect.Uint, reflect.Uint64, reflect.Int32, reflect.Uint32:
		return true
	}
	return false
}

// TestKBIDMatchesHandlerBinding: for every checked route and every request
// shape, the knowledge base id the check reads is the one the handler's
// binding reads, or the request is rejected.
func TestKBIDMatchesHandlerBinding(t *testing.T) {
	for key, r := range kbRoutes {
		method, path, _ := strings.Cut(key, " ")
		scope := r.scopeOf(method)
		cases := kbCases(method, scope.Field)
		if r.req != nil && numericID(r.req()) {
			// the resource id of the route is a number (user groups)
			for i := range cases {
				cases[i].body = strings.Replace(cases[i].body, `"id":"7"`, `"id":7`, 1)
			}
		}
		if scope.Multipart {
			cases = multipartCases()
		}
		for _, kc := range cases {
			t.Run(key+"/"+kc.name, func(t *testing.T) {
				e := echo.New()
				c := e.NewContext(newKBRequest(method, path, kc), httptest.NewRecorder())
				checked, err := middleware.ResolveKBIDScope(c, scope)
				if scope.Optional && errors.Is(err, middleware.ErrKBMissing) {
					// runs without a knowledge base: the handler binding
					// must not find one either
					bound, err := r.bound(t, c.Request())
					if err == nil && bound != "" {
						t.Fatalf("no knowledge base checked, handler got %q", bound)
					}
					return
				}
				if err != nil {
					if kc.accept {
						t.Fatalf("rejected: %v", err)
					}
					return
				}
				if !kc.accept {
					t.Fatalf("accepted %q", checked)
				}
				// the handler binds the same request after the check (the
				// check must leave the body readable)
				bound, err := r.bound(t, c.Request())
				if err != nil {
					t.Fatalf("accepted %q but the handler binding failed: %v", checked, err)
				}
				if bound != checked {
					t.Fatalf("permission checked for %q, handler got %q", checked, bound)
				}
			})
		}
	}
}
