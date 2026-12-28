package http_test

import (
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/handler"
	"github.com/chaitin/panda-wiki/handler/share"
	v1 "github.com/chaitin/panda-wiki/handler/v1"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/middleware"
)

const (
	setsAState  = "sets a state: again gives the same, and an old answer would hide what was changed since"
	removes     = "removes: again finds nothing, and an old answer would hide that it was added again"
	replacesKey = "replaces the one key of the knowledge base, which full control can always read: again replaces it once more, and an old answer could be a key that is refused by now"
	renews      = "renews the cookie of this login, called by a timer: again gives the same one, and an answer from memory would set none"
	runsAgain   = "only starts the same work again, adds nothing"
	onlyReads   = "only reads (or polls: an old answer would be outdated)"
	streams     = "answered as a stream or by the model; nothing to repeat from memory"
	uploads     = "file upload: not compared in memory; again only leaves an unused object"
	signsIn     = "before or instead of a login: no caller yet, and codes and captchas work once"
	notOurPages = "called by other systems, which send no key"
)

// notOnce are the write routes without Idem.Once, and why they do not need
// it. A new route that creates something gets h.Idem.Once(unchanged) as its
// LAST middleware instead, its handler calls middleware.SetCreated (and "@Param
// Idempotency-Key", see docs/adr/ADR-0001-idempotency-key.md). "*" is a route
// for any method.
var notOnce = map[string]string{
	"DELETE /api/pro/v1/auth/group/delete":                            removes,
	"DELETE /api/pro/v1/document/feedback":                            removes,
	"DELETE /api/pro/v1/token/delete":                                 removes,
	"DELETE /api/v1/app":                                              removes,
	"DELETE /api/v1/auth/delete":                                      removes,
	"DELETE /api/v1/file/session":                                     removes,
	"DELETE /api/v1/knowledge_base/detail":                            removes,
	"DELETE /api/v1/knowledge_base/user/delete":                       removes,
	"DELETE /api/v1/nav/delete":                                       removes,
	"DELETE /api/v1/user/delete":                                      removes,
	"POST /api/v1/comment/delete":                                     removes,
	"POST /api/v1/mcp_token/kb/revoke":                                removes,
	"POST /api/v1/mcp_reader/keys/revoke":                             removes,
	"POST /api/v1/mcp_reader/keys/revoke_all":                         removes,
	"POST /share/v1/mcp/key/revoke":                                   removes,
	"PUT /api/v1/mcp_reader/setting":                                  setsAState,
	"PUT /api/v1/share_link/setting":                                  setsAState,
	"POST /api/v1/share_link/update":                                  setsAState,
	"POST /api/v1/share_link/disable":                                 setsAState,
	"POST /api/v1/share_link/enable":                                  setsAState,
	"POST /api/v1/share_link/delete":                                  removes,
	"POST /share/v1/link/open":                                        signsIn,
	"POST /share/v1/link/verify":                                      signsIn,
	"POST /api/v1/mcp_token/revoke":                                   removes,
	"POST /api/v1/node/action":                                        removes,
	"PATCH /api/pro/v1/auth/group/move":                               setsAState,
	"PATCH /api/pro/v1/auth/group/sync/setting":                       setsAState,
	"PATCH /api/pro/v1/auth/group/update":                             setsAState,
	"PATCH /api/pro/v1/token/update":                                  setsAState,
	"PATCH /api/v1/knowledge_base/user/update":                        setsAState,
	"PATCH /api/v1/nav/update":                                        setsAState,
	"PATCH /api/v1/node/permission/edit":                              setsAState,
	"PUT /api/pro/v1/prompt":                                          setsAState,
	"PUT /api/v1/app":                                                 setsAState,
	"PUT /api/v1/file/access":                                         setsAState,
	"PUT /api/v1/knowledge_base/detail":                               setsAState,
	"PUT /api/v1/model":                                               setsAState,
	"PUT /api/v1/node/detail":                                         setsAState, // saving the same draft again is no conflict (node_draft_integration_test.go)
	"PUT /api/v1/user/reset_password":                                 setsAState,
	"POST /api/pro/v1/block":                                          setsAState,
	"POST /api/pro/v1/comment_moderate":                               setsAState,
	"POST /api/v1/auth/set":                                           setsAState,
	"POST /api/v1/model/switch-mode":                                  setsAState,
	"POST /api/v1/nav/move":                                           setsAState,
	"POST /api/v1/node/batch_move":                                    setsAState,
	"POST /api/v1/node/draft/release/restore":                         setsAState,
	"POST /api/v1/node/draft/snapshot/restore":                        setsAState,
	"POST /api/v1/node/move":                                          setsAState,
	"POST /api/v1/node/move/nav":                                      setsAState,
	"POST /share/v1/chat/feedback":                                    setsAState,
	"POST /api/v1/app/openai_api/reset_secret":                        replacesKey,
	"POST /api/v1/file/session":                                       renews,
	"POST /api/pro/v1/auth/group/sync":                                runsAgain,
	"POST /api/v1/crawler/export":                                     runsAgain,
	"POST /api/v1/crawler/parse":                                      runsAgain,
	"POST /api/v1/knowledge_base/user/invite/wecom/directory/refresh": runsAgain,
	"POST /api/v1/node/restudy":                                       runsAgain,
	"POST /api/v1/node/summary":                                       runsAgain,
	"POST /api/v1/crawler/results":                                    onlyReads,
	"POST /api/v1/model/check":                                        onlyReads,
	"POST /api/v1/model/provider/supported":                           onlyReads,
	"POST /share/v1/chat/search":                                      onlyReads,
	"POST /share/v1/chat/widget/search":                               onlyReads,
	"POST /share/v1/stat/page":                                        "counts a page view; every request is one",
	"POST /api/v1/creation/tab-complete":                              streams,
	"POST /api/v1/creation/text":                                      streams,
	"POST /api/v1/node/summary/stream":                                streams,
	"POST /share/v1/chat/completions":                                 streams,
	"POST /share/v1/chat/message":                                     streams,
	"POST /share/v1/chat/widget":                                      streams,
	"POST /api/v1/file/upload":                                        uploads,
	"POST /api/v1/file/upload/anydoc":                                 uploads,
	"POST /api/v1/file/upload/url":                                    uploads,
	"POST /share/v1/common/file/upload":                               uploads,
	"POST /share/v1/common/file/upload/url":                           uploads,
	"POST /api/v1/user/login":                                         signsIn,
	"POST /api/v1/user/login/captcha/challenge":                       signsIn,
	"POST /api/v1/user/login/captcha/redeem":                          signsIn,
	"POST /api/v1/user/login/wecom":                                   signsIn,
	"POST /api/v1/user/login/wecom/exchange":                          signsIn,
	"POST /share/pro/v1/auth/logout":                                  signsIn,
	"POST /share/pro/v1/auth/wecom":                                   signsIn,
	"POST /share/v1/auth/github":                                      signsIn,
	"POST /share/v1/auth/login/simple":                                signsIn,
	"POST /share/v1/captcha/challenge":                                signsIn,
	"POST /share/v1/captcha/redeem":                                   signsIn,
	"* /share/v1/openapi/github/callback":                             signsIn,
	"POST /share/v1/app/wechat/app":                                   notOurPages,
	"POST /share/v1/app/wechat/official_account":                      notOurPages,
	"POST /share/v1/app/wechat/service":                               notOurPages,
	"POST /share/v1/app/wecom/ai_bot":                                 notOurPages,
	"POST /share/v1/openapi/lark/bot/:kb_id":                          notOurPages,
}

// writeRoutes registers the real routes of the console and the web app (no
// usecases: only the registration matters) and tells for each write route
// whether Idem.Once is its last middleware, the one next to the handler.
func writeRoutes(t *testing.T) map[string]bool {
	t.Helper()
	isOnce := func(m echo.MiddlewareFunc) bool {
		return reflect.ValueOf(m).Pointer() == reflect.ValueOf((*middleware.Idempotency)(nil).Once(nil)).Pointer()
	}
	routes := map[string]bool{}
	e := echo.New()
	e.OnAddRouteHandler = func(_ string, r echo.Route, _ echo.HandlerFunc, ms []echo.MiddlewareFunc) {
		if !slices.Contains([]string{"POST", "PUT", "PATCH", "DELETE"}, r.Method) {
			return
		}
		name := r.Method + " /" + strings.TrimPrefix(r.Path, "/")
		last := len(ms) - 1
		routes[name] = last >= 0 && isOnce(ms[last])
		if last > 0 && slices.ContainsFunc(ms[:last], isOnce) {
			t.Errorf("%s: Idem.Once must be the last middleware, after the login and permission checks", name)
		}
	}
	auth, logger, cfg := recordingAuth{}, &log.Logger{Logger: slog.Default()}, &config.Config{}
	base := &handler.BaseHandler{Router: e, V1Auth: auth, ShareAuthMiddleware: &middleware.ShareAuthMiddleware{}}

	registerV1(e, auth)
	v1.NewUserHandler(e, base, logger, nil, auth, cfg, nil)
	v1.NewModelHandler(e, base, logger, auth, nil, nil)
	v1.NewCreationHandler(e, base, logger, nil)
	v1.NewWecomLoginHandler(e, base, logger, nil, nil)

	share.NewShareAppHandler(e, base, logger, nil)
	share.NewShareAuthHandler(e, base, logger, nil, nil, nil)
	share.NewShareCaptchaHandler(base, e, logger)
	share.NewShareChatHandler(e, base, logger, nil, nil, nil, nil, nil, nil, cfg, nil)
	share.NewShareCommentHandler(e, base, logger, nil, nil, nil)
	share.NewShareCommonHandler(e, base, logger, nil, nil, nil)
	share.NewShareContributeHandler(e, base, logger, nil, nil, nil)
	share.NewShareDocFeedbackHandler(e, base, logger, nil, nil, nil)
	share.NewOpenapiV1Handler(e, base, logger, nil, nil)
	share.NewShareMCPReaderHandler(e, base, logger, nil)
	share.NewShareLinkHandler(e, base, logger, nil)
	share.NewShareStatHandler(base, e, nil, logger)
	share.NewShareWechatHandler(e, base, logger, nil, nil, nil, nil, nil)
	share.NewShareWecomAuthHandler(e, base, logger, nil, nil, cfg)

	// nothing in the source is missing above
	registered, anyMethod := 0, map[string]bool{}
	for name := range routes {
		_, path, _ := strings.Cut(name, " ")
		if _, ok := notOnce["* "+path]; ok {
			delete(routes, name)
			anyMethod["* "+path] = true
			continue
		}
		registered++
	}
	for name := range anyMethod {
		routes[name] = false
		registered++
	}
	inSource := 0
	for _, dir := range []string{"v1", "share"} {
		files, err := filepath.Glob(filepath.Join("../../handler", dir, "*.go"))
		if err != nil || len(files) == 0 {
			t.Fatalf("handler/%s: %v", dir, err)
		}
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			inSource += len(regexp.MustCompile(`(?m)^\s*\w+\.(POST|PUT|PATCH|DELETE|Any)\(`).FindAll(b, -1))
			// what is created in the console can be changed there
			if dir == "v1" && strings.Contains(string(b), "Idem.Once(nil)") {
				t.Errorf("%s: Idem.Once(nil) would answer from memory after what was created has been changed or removed: pass a function that checks it (and add it to TestIntegrationIdempotentCreateAfterChanges)", f)
			}
		}
	}
	if registered != inSource {
		t.Fatalf("%d write routes registered here, %d in the source of handler/v1 and handler/share: register the new handler in writeRoutes", registered, inSource)
	}
	return routes
}

// TestIdempotentRoutes: every write route is either carried out once per
// Idempotency-Key or listed in notOnce, and the API description names the
// same protected routes.
func TestIdempotentRoutes(t *testing.T) {
	routes := writeRoutes(t)
	var once []string
	for name, protected := range routes {
		_, listed := notOnce[name]
		switch {
		case protected && listed:
			t.Errorf("%s has Idem.Once and is in notOnce", name)
		case protected:
			once = append(once, name)
		case !listed:
			t.Errorf("%s: a new write route. If sending it twice adds something twice, make h.Idem.Once(unchanged) its last middleware; otherwise add it to notOnce with the reason", name)
		}
	}
	for name := range notOnce {
		if _, ok := routes[name]; !ok {
			t.Errorf("notOnce: there is no %s", name)
		}
	}
	slices.Sort(once)

	var doc struct {
		Paths map[string]map[string]struct {
			Parameters []struct{ Name, In string }
		}
	}
	b, err := os.ReadFile("../../docs/swagger.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	var described []string
	for path, ops := range doc.Paths {
		for method, op := range ops {
			for _, p := range op.Parameters {
				if p.In == "header" && p.Name == middleware.HeaderIdempotencyKey {
					described = append(described, strings.ToUpper(method)+" "+path)
				}
			}
		}
	}
	slices.Sort(described)
	if !slices.Equal(once, described) {
		t.Errorf("protected routes\n%s\nwith an %s parameter in docs/swagger.json\n%s", strings.Join(once, "\n"), middleware.HeaderIdempotencyKey, strings.Join(described, "\n"))
	}
}
