//go:build integration

package http_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	mcphandler "github.com/chaitin/panda-wiki/handler/mcp"
	mqrepo "github.com/chaitin/panda-wiki/repo/mq"
	pgrepo "github.com/chaitin/panda-wiki/repo/pg"
	"github.com/chaitin/panda-wiki/usecase"
)

// svcEnv is the console of mcpEnv with the MCP endpoint POST /api/mcp.
type svcEnv struct {
	*mcpEnv
	h          *mcphandler.Handler
	nodes      *pgrepo.NodeRepository
	navA, navB string
	// vectors: the retrieval index updates sent (message queue)
	vectors *vectorRecorder
}

// vectorRecorder is the message queue of the retrieval index: it keeps
// the requests sent.
type vectorRecorder struct {
	mu   sync.Mutex
	reqs []domain.NodeReleaseVectorRequest
}

func (v *vectorRecorder) Produce(_ context.Context, topic, _ string, value []byte) error {
	var r domain.NodeReleaseVectorRequest
	if err := json.Unmarshal(value, &r); err != nil {
		return fmt.Errorf("%s: %w", topic, err)
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	v.reqs = append(v.reqs, r)
	return nil
}

// sent returns the requests sent for nodeID with action.
func (v *vectorRecorder) sent(nodeID, action string) int {
	v.mu.Lock()
	defer v.mu.Unlock()
	n := 0
	for _, r := range v.reqs {
		if r.NodeID == nodeID && r.Action == action {
			n++
		}
	}
	return n
}

const svcHost = "wiki.it.example"

func newSvcEnv(t *testing.T, opts ...func(*config.MCPConfig)) *svcEnv {
	env := &svcEnv{mcpEnv: newMCPEnv(t)}
	env.cfg.MCP = config.MCPConfig{Enabled: true, AllowedHosts: []string{svcHost}, MaxConcurrent: 3}
	for _, o := range opts {
		o(&env.cfg.MCP)
	}
	env.nodes = pgrepo.NewNodeRepository(env.db, env.logger)
	navs := pgrepo.NewNavRepository(env.db, env.logger)
	env.vectors = &vectorRecorder{}
	// moves go through the console's move: permissions recomputed, the
	// retrieval index told (only what a move uses is set)
	nodeUC := usecase.NewNodeUsecase(env.nodes, navs, nil, mqrepo.NewRAGRepository(env.vectors), nil, nil, nil, nil, env.logger, nil, nil, nil, nil, nil)
	docs := usecase.NewMCPDocUsecase(env.nodes, nodeUC, navs, pgrepo.NewMCPAuditRepo(env.db, env.logger), env.rdb, env.logger)
	env.h = mcphandler.NewHandler(env.e, env.cfg, env.auth, docs, env.rdb, env.logger)
	env.navA, env.navB = uuid.NewString(), uuid.NewString()
	env.must(env.db.Create(&domain.Nav{ID: env.navA, KbID: env.kbA, Name: "nav A"}).Error)
	env.must(env.db.Create(&domain.Nav{ID: env.navB, KbID: env.kbB, Name: "nav B"}).Error)
	kbs := []string{env.kbA, env.kbB}
	t.Cleanup(func() {
		env.db.Where("kb_id IN ?", kbs).Delete(&domain.Node{})
		env.db.Where("kb_id IN ?", kbs).Delete(&domain.Nav{})
		env.db.Where("kb_id IN ?", kbs).Delete(&domain.NodeDraftSnapshot{})
		env.db.Where("kb_id IN ?", kbs).Delete(&domain.MCPAuditLog{})
	})
	return env
}

// node creates a node of kb directly.
func (env *svcEnv) node(kb, nav, parent string, typ domain.NodeType, name, content, ct string, pos float64) string {
	env.t.Helper()
	id := uuid.NewString()
	now := time.Now()
	env.must(env.db.Create(&domain.Node{ID: id, KBID: kb, NavId: nav, ParentID: parent, Type: typ, Name: name, Content: content,
		Meta: domain.NodeMeta{ContentType: ct, Summary: "摘要"}, Position: pos, Status: domain.NodeStatusUnreleased,
		CreatorId: env.users[roleFull], EditorId: env.users[roleFull], EditTime: now, CreatedAt: now, UpdatedAt: now,
		Permissions: domain.NodePermissions{Answerable: consts.NodeAccessPermOpen, Visitable: consts.NodeAccessPermOpen, Visible: consts.NodeAccessPermOpen}}).Error)
	return id
}

func (env *svcEnv) stored(id string) domain.Node {
	env.t.Helper()
	var n domain.Node
	env.must(env.db.Where("id = ?", id).First(&n).Error)
	return n
}

func (env *svcEnv) version(id string) string {
	n := env.stored(id)
	return domain.NodeDraftVersion(n.Name, n.Content, n.Meta.ContentType)
}

type rpcOut struct {
	Code   int             `json:"-"`
	Header http.Header     `json:"-"`
	Body   string          `json:"-"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// post sends one JSON-RPC message to /api/mcp; hdr are header pairs
// ("Host" sets the request host).
func (env *svcEnv) post(bearer, method, body string, hdr ...string) rpcOut {
	env.t.Helper()
	req := httptest.NewRequest(method, mcphandler.Path, strings.NewReader(body))
	req.Host = svcHost
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("User-Agent", "it-client/1.0")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		if hdr[i] == "Host" {
			req.Host = hdr[i+1]
			continue
		}
		req.Header.Set(hdr[i], hdr[i+1])
	}
	rec := httptest.NewRecorder()
	env.e.ServeHTTP(rec, req)
	out := rpcOut{Code: rec.Code, Header: rec.Header(), Body: rec.Body.String()}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return out
}

func (env *svcEnv) rpc(bearer, method string, params any) rpcOut {
	env.t.Helper()
	b, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	env.must(err)
	return env.post(bearer, http.MethodPost, string(b))
}

type toolOut struct {
	Code    int
	IsError bool
	Text    string
	// JSON: the text as JSON (results and tool errors are both JSON)
	JSON map[string]any
	Raw  rpcOut
}

func (o toolOut) str(k string) string { s, _ := o.JSON[k].(string); return s }

func (env *svcEnv) tool(bearer, name string, args map[string]any) toolOut {
	env.t.Helper()
	r := env.rpc(bearer, "tools/call", map[string]any{"name": name, "arguments": args})
	out := toolOut{Code: r.Code, Raw: r}
	if r.Code != http.StatusOK || r.Result == nil {
		return out
	}
	var res struct {
		IsError bool `json:"isError"`
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	env.must(json.Unmarshal(r.Result, &res))
	out.IsError = res.IsError
	if len(res.Content) > 0 {
		out.Text = res.Content[0].Text
		_ = json.Unmarshal([]byte(out.Text), &out.JSON)
	}
	return out
}

// ok calls a tool that must succeed.
func (env *svcEnv) ok(bearer, name string, args map[string]any) toolOut {
	env.t.Helper()
	o := env.tool(bearer, name, args)
	if o.Code != http.StatusOK || o.IsError {
		env.t.Fatalf("%s: %d %s %s", name, o.Code, o.Text, o.Raw.Body)
	}
	return o
}

// refused calls a tool that must answer a tool error with reason.
func (env *svcEnv) refused(bearer, name string, args map[string]any, reason string) toolOut {
	env.t.Helper()
	o := env.tool(bearer, name, args)
	if o.Code != http.StatusOK || !o.IsError || o.str("reason") != reason {
		env.t.Fatalf("%s %v: want refusal %s, got %d %s", name, args, reason, o.Code, o.Text)
	}
	return o
}

// waitMinuteStart avoids starting a per-minute count close to the end of a
// minute.
func waitMinuteStart() {
	if s := time.Now().Second(); s > 40 {
		time.Sleep(time.Duration(61-s) * time.Second)
	}
}

// TestIntegrationMCPServiceProtocol: initialize and tools/list on the
// stateless Streamable HTTP endpoint.
func TestIntegrationMCPServiceProtocol(t *testing.T) {
	env := newSvcEnv(t)
	tok := env.mustCreate(roleDoc, env.kbA, consts.UserKBPermissionDocManage).Token

	r := env.rpc(tok, "initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "it", "version": "1"}})
	var init struct {
		ProtocolVersion string `json:"protocolVersion"`
		ServerInfo      struct {
			Name string `json:"name"`
		} `json:"serverInfo"`
		Instructions string `json:"instructions"`
	}
	if r.Code != 200 || json.Unmarshal(r.Result, &init) != nil || init.ServerInfo.Name != "PandaWiki" || init.ProtocolVersion != "2025-06-18" ||
		!strings.Contains(init.Instructions, usecase.MCPUntrustedNotice) {
		t.Fatalf("initialize: %d %s", r.Code, r.Body)
	}
	if r.Header.Get("Mcp-Session-Id") != "" {
		t.Fatal("stateless endpoint handed out a session")
	}

	r = env.rpc(tok, "tools/list", map[string]any{})
	var list struct {
		Tools []struct {
			Name        string `json:"name"`
			Description string `json:"description"`
		} `json:"tools"`
	}
	if r.Code != 200 || json.Unmarshal(r.Result, &list) != nil {
		t.Fatalf("tools/list: %d %s", r.Code, r.Body)
	}
	desc := map[string]string{}
	for _, tl := range list.Tools {
		desc[tl.Name] = tl.Description
	}
	names := slices.Sorted(func(yield func(string) bool) {
		for n := range desc {
			if !yield(n) {
				return
			}
		}
	})
	if want := []string{"create_doc", "list_drafts", "list_tree", "move_doc", "read_doc", "restore_draft", "search_docs", "update_doc"}; !slices.Equal(names, want) {
		t.Fatalf("tools %v", names)
	}
	for _, n := range []string{"search_docs", "list_tree", "read_doc"} {
		if !strings.Contains(desc[n], usecase.MCPUntrustedNotice) {
			t.Errorf("%s does not say bodies are untrusted", n)
		}
	}
	for _, n := range []string{"search_docs", "list_tree", "read_doc"} {
		if !strings.Contains(desc[n], "updated_at 是标题或正文最后一次被编辑的时间") {
			t.Errorf("%s does not say what updated_at is", n)
		}
	}
	for _, n := range []string{"create_doc", "update_doc"} {
		if !strings.Contains(desc[n], usecase.MCPContentRules) {
			t.Errorf("%s does not state the content rules", n)
		}
	}
	if !strings.Contains(desc["move_doc"], "立即影响前台目录") {
		t.Error("move_doc does not say ordering shows at once")
	}
	if !strings.Contains(desc["update_doc"], "base_version") || !strings.Contains(desc["update_doc"], "只出现一次") {
		t.Error("update_doc does not state the version and match rules")
	}
}

// TestIntegrationMCPServiceScope: every tool, with the ids of another
// knowledge base, is refused exactly like a missing id, and changes
// nothing there.
func TestIntegrationMCPServiceScope(t *testing.T) {
	env := newSvcEnv(t)
	A, B := env.kbA, env.kbB
	tokA := env.mustCreate(roleDoc, A, consts.UserKBPermissionDocManage).Token
	tokB := env.mustCreate(roleFullB, B, consts.UserKBPermissionFullControl).Token

	folderA := env.node(A, env.navA, "", domain.NodeTypeFolder, "folder A", "", "", 1)
	docA := env.node(A, env.navA, folderA, domain.NodeTypeDocument, "doc A", "A body", domain.ContentTypeMD, 1)
	folderB := env.node(B, env.navB, "", domain.NodeTypeFolder, "folder B", "", "", 1)
	docB := env.node(B, env.navB, folderB, domain.NodeTypeDocument, "doc B", "B-only-word body", domain.ContentTypeMD, 1)
	// a draft record of B's document
	verB := env.version(docB)
	_, err := env.nodes.UpdateNodeDraft(context.Background(), &domain.NodeDraftWrite{KBID: B, NodeID: docB, UserID: env.users[roleFullB],
		Source: domain.NodeDraftSourceAdmin, BaseVersion: verB, Content: ptrTo("B-only-word body v2")})
	env.must(err)
	var snapB domain.NodeDraftSnapshot
	env.must(env.db.Where("node_id = ?", docB).First(&snapB).Error)
	beforeB := env.stored(docB)
	verB, verA := env.version(docB), env.version(docA)

	missing := "missing-" + uuid.NewString()
	notFound := env.refused(tokA, "read_doc", map[string]any{"doc_id": missing}, domain.MCPAuditReasonNotFound).str("error")
	same := func(name string, o toolOut) {
		t.Helper()
		if o.str("error") != notFound {
			t.Errorf("%s: another knowledge base's id answers %q, a missing id %q", name, o.str("error"), notFound)
		}
	}
	same("read_doc", env.refused(tokA, "read_doc", map[string]any{"doc_id": docB}, domain.MCPAuditReasonNotFound))
	same("update_doc", env.refused(tokA, "update_doc", map[string]any{"doc_id": docB, "base_version": verB, "content": "x"}, domain.MCPAuditReasonNotFound))
	same("update_doc title", env.refused(tokA, "update_doc", map[string]any{"doc_id": docB, "base_version": verB, "title": "x"}, domain.MCPAuditReasonNotFound))
	same("list_drafts", env.refused(tokA, "list_drafts", map[string]any{"doc_id": docB}, domain.MCPAuditReasonNotFound))
	same("restore_draft", env.refused(tokA, "restore_draft", map[string]any{"doc_id": docB, "draft_id": snapB.ID, "base_version": verB}, domain.MCPAuditReasonNotFound))
	same("move_doc", env.refused(tokA, "move_doc", map[string]any{"doc_id": docB, "parent_id": folderA}, domain.MCPAuditReasonNotFound))
	// B's draft record restored into A's document
	env.refused(tokA, "restore_draft", map[string]any{"doc_id": docA, "draft_id": snapB.ID, "base_version": verA}, domain.MCPAuditReasonNotFound)
	// moves and creations into B, or next to B's nodes
	env.refused(tokA, "move_doc", map[string]any{"doc_id": docA, "parent_id": folderB}, domain.MCPAuditReasonInvalidMove)
	env.refused(tokA, "move_doc", map[string]any{"doc_id": docA, "parent_id": "", "after_id": folderB}, domain.MCPAuditReasonInvalidMove)
	env.refused(tokA, "move_doc", map[string]any{"doc_id": docA, "before_id": docB}, domain.MCPAuditReasonInvalidMove)
	env.refused(tokA, "create_doc", map[string]any{"title": "x", "parent_id": folderB}, domain.MCPAuditReasonInvalidMove)
	env.refused(tokA, "create_doc", map[string]any{"title": "x", "parent_id": docB}, domain.MCPAuditReasonInvalidMove)
	env.refused(tokA, "list_tree", map[string]any{"parent_id": folderB}, domain.MCPAuditReasonNotFound)
	if o := env.ok(tokA, "search_docs", map[string]any{"query": "B-only-word"}); len(o.JSON["items"].([]any)) != 0 {
		t.Errorf("search found B: %s", o.Text)
	}
	root := env.ok(tokA, "list_tree", map[string]any{})
	if strings.Contains(root.Text, folderB) || strings.Contains(root.Text, env.navB) || !strings.Contains(root.Text, folderA) || !strings.Contains(root.Text, env.navA) {
		t.Errorf("root of A: %s", root.Text)
	}
	// and the other way round
	env.refused(tokB, "read_doc", map[string]any{"doc_id": docA}, domain.MCPAuditReasonNotFound)
	env.refused(tokB, "update_doc", map[string]any{"doc_id": docA, "base_version": verA, "content": "x"}, domain.MCPAuditReasonNotFound)

	after := env.stored(docB)
	if after.Content != beforeB.Content || after.Name != beforeB.Name || after.ParentID != folderB || !after.UpdatedAt.Equal(beforeB.UpdatedAt) {
		t.Errorf("B's document changed: %+v", after)
	}
	if env.version(docA) != verA || env.stored(docA).ParentID != folderA {
		t.Error("A's document changed by refused calls")
	}
	var nB int64
	env.must(env.db.Model(&domain.Node{}).Where("kb_id = ?", B).Count(&nB).Error)
	var nA int64
	env.must(env.db.Model(&domain.Node{}).Where("kb_id = ?", A).Count(&nA).Error)
	if nB != 2 || nA != 2 {
		t.Errorf("nodes created: A %d, B %d", nA, nB)
	}

	// not authenticated: the same answer whatever the document
	var bodies []string
	for _, bearer := range []string{"", "pwmcp_" + strings.Repeat("x", 43)} {
		for _, id := range []string{docA, docB, missing} {
			o := env.tool(bearer, "read_doc", map[string]any{"doc_id": id})
			if o.Code != http.StatusUnauthorized {
				t.Fatalf("bearer %q: status %d", bearer, o.Code)
			}
			bodies = append(bodies, o.Raw.Body)
		}
	}
	for _, b := range bodies[1:3] {
		if b != bodies[0] {
			t.Errorf("unauthenticated answers differ: %s / %s", bodies[0], b)
		}
	}
	for _, b := range bodies[4:] {
		if b != bodies[3] {
			t.Errorf("invalid token answers differ: %s / %s", bodies[3], b)
		}
	}
	// admin sessions and API tokens are not MCP tokens; MCP tokens are not
	// admin credentials
	apiToken := "it" + strings.ReplaceAll(uuid.NewString(), "-", "")
	env.must(env.db.Create(&domain.APIToken{ID: uuid.NewString(), Name: "it", UserID: env.users[roleFull], Token: apiToken, KbId: A,
		Permission: consts.UserKBPermissionFullControl, CreatedAt: time.Now(), UpdatedAt: time.Now()}).Error)
	t.Cleanup(func() { env.db.Where("token = ?", apiToken).Delete(&domain.APIToken{}) })
	for name, bearer := range map[string]string{"admin session": env.jwt(roleAdmin), "API token": apiToken} {
		if o := env.tool(bearer, "read_doc", map[string]any{"doc_id": docA}); o.Code != http.StatusUnauthorized {
			t.Errorf("%s on /api/mcp: %d", name, o.Code)
		}
	}
	for _, target := range []string{"/api/v1/knowledge_base/list", "/api/v1/user", "/api/v1/mcp_token/service"} {
		if r := env.doBearer(tokA, "GET", target, ""); r.Code != http.StatusUnauthorized {
			t.Errorf("MCP token on %s: %d", target, r.Code)
		}
	}
}

func ptrTo[T any](v T) *T { return &v }

// TestIntegrationMCPServiceTokenChanges: the endpoint refuses the next
// request after a token expires, is revoked, its creator is removed,
// demoted or leaves.
func TestIntegrationMCPServiceTokenChanges(t *testing.T) {
	env := newSvcEnv(t)
	A := env.kbA
	doc := env.node(A, env.navA, "", domain.NodeTypeDocument, "d", "body", domain.ContentTypeMD, 1)
	read := func(tok string) int {
		t.Helper()
		o := env.tool(tok, "read_doc", map[string]any{"doc_id": doc})
		if o.Code == http.StatusOK && o.IsError {
			t.Fatalf("read refused as a tool error: %s", o.Text)
		}
		return o.Code
	}
	works := func(name, tok string) {
		t.Helper()
		if c := read(tok); c != http.StatusOK {
			t.Fatalf("%s: refused (%d) before the change", name, c)
		}
	}
	// refused requests (three each) leave one audit row per token and reason
	// in a minute
	refusedNow := func(name, tok string, want int) {
		t.Helper()
		for i := 0; i < 3; i++ {
			if c := read(tok); c != want {
				t.Errorf("%s: next request answered %d, want %d", name, c, want)
			}
		}
	}
	waitMinuteStart()

	exp := env.mustCreate(roleDoc, A, consts.UserKBPermissionDocManage)
	works("expiry", exp.Token)
	env.must(env.db.Model(&domain.MCPToken{}).Where("id = ?", exp.ID).Update("expires_at", time.Now().Add(-time.Second)).Error)
	refusedNow("expired", exp.Token, http.StatusUnauthorized)

	rev := env.mustCreate(roleDoc, A, consts.UserKBPermissionDocManage)
	works("revocation", rev.Token)
	if r := env.do(roleDoc, "POST", "/api/v1/mcp_token/revoke", `{"id":"`+rev.ID+`"}`); !r.Success {
		t.Fatal(r.Body)
	}
	refusedNow("revoked", rev.Token, http.StatusUnauthorized)

	full := env.mustCreate(roleFull2, A, consts.UserKBPermissionFullControl)
	works("demotion", full.Token)
	if r := env.do(roleAdmin, "PATCH", "/api/v1/knowledge_base/user/update",
		`{"kb_id":"`+A+`","user_id":"`+env.users[roleFull2]+`","perm":"doc_manage"}`); !r.Success {
		t.Fatal(r.Body)
	}
	refusedNow("demoted", full.Token, http.StatusUnauthorized)

	rm := env.mustCreate(roleDoc, A, consts.UserKBPermissionDocManage)
	works("removal", rm.Token)
	if r := env.do(roleFull, "DELETE", "/api/v1/knowledge_base/user/delete?kb_id="+A+"&user_id="+env.users[roleDoc], ""); !r.Success {
		t.Fatal(r.Body)
	}
	refusedNow("removed from the knowledge base", rm.Token, http.StatusUnauthorized)

	wid := "it-wecom-" + uuid.NewString()[:8]
	uid := env.addWecomUser(wid)
	env.must(env.db.Create(&domain.KBUsers{KBId: A, UserId: uid, Perm: consts.UserKBPermissionDocManage, CreatedAt: time.Now()}).Error)
	env.users["wecom"] = uid
	env.members.active[wid] = true
	t.Cleanup(func() { env.db.Where("user_id = ?", uid).Delete(&domain.MCPToken{}) })
	w := env.mustCreate("wecom", A, consts.UserKBPermissionDocManage)
	works("leaving", w.Token)
	env.members.active[wid] = false
	refusedNow("left the company", w.Token, http.StatusUnauthorized)

	// each token: its accepted read, then one refusal row with the reason;
	// none of the refused requests reached a tool
	for _, want := range []struct {
		id, user, reason string
	}{
		{exp.ID, env.users[roleDoc], domain.MCPAuditReasonTokenExpired},
		{rev.ID, env.users[roleDoc], domain.MCPAuditReasonTokenRevoked},
		// demotion and removal revoke the creator's tokens in the knowledge base
		{full.ID, env.users[roleFull2], domain.MCPAuditReasonTokenRevoked},
		{rm.ID, env.users[roleDoc], domain.MCPAuditReasonTokenRevoked},
		{w.ID, uid, domain.MCPAuditReasonAccountInactive},
	} {
		var rows []domain.MCPAuditLog
		env.must(env.db.Where("token_id = ?", want.id).Order("id").Find(&rows).Error)
		if len(rows) != 2 || rows[0].Tool != "read_doc" || rows[0].Result != domain.MCPAuditSuccess ||
			rows[1].Tool != domain.MCPAuditToolRequest || rows[1].Result != domain.MCPAuditRefused || rows[1].Reason != want.reason ||
			rows[1].UserID != want.user || rows[1].KBID != A || rows[1].NodeID != "" || rows[1].IP == "" {
			t.Errorf("audit rows of %s (want a refusal %s): %+v", want.id, want.reason, rows)
		}
	}
	// unknown tokens and broken JSON are only logged
	if c := read(usecase.MCPTokenPrefix + strings.Repeat("0", 40)); c != http.StatusUnauthorized {
		t.Errorf("unknown token: %d", c)
	}
	bad := env.mustCreate(roleFull, A, consts.UserKBPermissionDocManage)
	if r := env.post(bad.Token, http.MethodPost, `{"jsonrpc":`); r.Code == http.StatusOK && r.Error == nil {
		t.Errorf("broken JSON answered: %s", r.Body)
	}
	var n int64
	env.must(env.db.Model(&domain.MCPAuditLog{}).Where("kb_id = ? AND tool = ?", A, domain.MCPAuditToolRequest).Count(&n).Error)
	if n != 5 {
		t.Errorf("%d refusal rows, want 5", n)
	}
	env.must(env.db.Model(&domain.MCPAuditLog{}).Where("token_id = ?", bad.ID).Count(&n).Error)
	if n != 0 {
		t.Errorf("broken JSON audited: %d rows", n)
	}
}

// TestIntegrationMCPServiceNavs: the first document of an empty knowledge
// base goes to the root, in its only nav or the one named; a folder decides
// the nav; nothing moves to another nav.
func TestIntegrationMCPServiceNavs(t *testing.T) {
	env := newSvcEnv(t)
	A := env.kbA
	tok := env.mustCreate(roleDoc, A, consts.UserKBPermissionDocManage).Token
	navs := func(o toolOut) string {
		var ids []string
		for _, n := range o.JSON["navs"].([]any) {
			ids = append(ids, n.(map[string]any)["id"].(string))
		}
		return strings.Join(ids, ",")
	}

	// an empty knowledge base: no items, its nav
	root := env.ok(tok, "list_tree", map[string]any{})
	if items := root.JSON["items"].([]any); len(items) != 0 || navs(root) != env.navA {
		t.Fatalf("empty root: %s", root.Text)
	}
	// one nav: used without asking
	first := env.ok(tok, "create_doc", map[string]any{"title": "第一篇", "content": "正文"})
	if n := env.stored(first.str("id")); n.KBID != A || n.NavId != env.navA || n.ParentID != "" || n.Status != domain.NodeStatusUnreleased {
		t.Fatalf("first: %+v", n)
	}
	second := env.ok(tok, "create_doc", map[string]any{"title": "第二篇", "parent_id": "", "nav_id": env.navA})
	if n := env.stored(second.str("id")); n.NavId != env.navA || n.ParentID != "" {
		t.Fatalf("second: %+v", n)
	}
	// a nav of another knowledge base is not there
	o := env.refused(tok, "create_doc", map[string]any{"title": "x", "nav_id": env.navB}, domain.MCPAuditReasonInvalid)
	if !strings.Contains(o.Text, "nav A") || !strings.Contains(o.Text, env.navA) || strings.Contains(o.Text, env.navB+"）") {
		t.Fatalf("other knowledge base's nav: %s", o.Text)
	}

	// several navs: the root needs nav_id, the error names them
	navA2 := uuid.NewString()
	env.must(env.db.Create(&domain.Nav{ID: navA2, KbID: A, Name: "nav A2", Position: 2}).Error)
	o = env.refused(tok, "create_doc", map[string]any{"title": "x"}, domain.MCPAuditReasonInvalid)
	for _, want := range []string{"nav_id", "nav A（nav_id=" + env.navA + "）", "nav A2（nav_id=" + navA2 + "）"} {
		if !strings.Contains(o.Text, want) {
			t.Fatalf("several navs: %s lacks %s", o.Text, want)
		}
	}
	inA2 := env.ok(tok, "create_doc", map[string]any{"title": "A2", "nav_id": navA2})
	if n := env.stored(inA2.str("id")); n.NavId != navA2 || n.ParentID != "" {
		t.Fatalf("in nav A2: %+v", n)
	}
	if got := navs(env.ok(tok, "list_tree", map[string]any{})); got != env.navA+","+navA2 {
		t.Fatalf("navs: %s", got)
	}

	// under a folder: the folder's nav; a different nav_id is refused
	folder := env.node(A, env.navA, "", domain.NodeTypeFolder, "folder", "", "", 10)
	if got := navs(env.ok(tok, "list_tree", map[string]any{"parent_id": folder})); got != env.navA+","+navA2 {
		t.Fatalf("navs under a folder: %s", got)
	}
	env.refused(tok, "create_doc", map[string]any{"title": "x", "parent_id": folder, "nav_id": navA2}, domain.MCPAuditReasonInvalid)
	under := env.ok(tok, "create_doc", map[string]any{"title": "y", "parent_id": folder, "nav_id": env.navA})
	if n := env.stored(under.str("id")); n.NavId != env.navA || n.ParentID != folder {
		t.Fatalf("under the folder: %+v", n)
	}
	var count int64
	env.must(env.db.Model(&domain.Node{}).Where("kb_id = ?", A).Count(&count).Error)
	if count != 5 {
		t.Fatalf("%d nodes", count)
	}

	// moves stay in the nav: not into a folder of another nav of the same
	// knowledge base, neither for a document nor for a folder
	folderA2 := env.node(A, navA2, "", domain.NodeTypeFolder, "folder A2", "", "", 11)
	for _, id := range []string{first.str("id"), folder} {
		before := env.stored(id)
		o := env.refused(tok, "move_doc", map[string]any{"doc_id": id, "parent_id": folderA2}, domain.MCPAuditReasonInvalidMove)
		if !strings.Contains(o.Text, "另一个栏目") {
			t.Fatalf("cross-nav move: %s", o.Text)
		}
		if after := env.stored(id); after.ParentID != before.ParentID || after.NavId != before.NavId {
			t.Fatalf("moved: %+v", after)
		}
	}
	// within the nav it moves
	env.ok(tok, "move_doc", map[string]any{"doc_id": inA2.str("id"), "parent_id": folderA2})
	if n := env.stored(inA2.str("id")); n.ParentID != folderA2 || n.NavId != navA2 {
		t.Fatalf("moved in nav A2: %+v", n)
	}
}

// TestIntegrationMCPServiceEditing: create, read, partial and whole
// updates, conflicts, drafts and restore, moves.
func TestIntegrationMCPServiceEditing(t *testing.T) {
	env := newSvcEnv(t)
	A := env.kbA
	tok := env.mustCreate(roleDoc, A, consts.UserKBPermissionDocManage)
	folder := env.node(A, env.navA, "", domain.NodeTypeFolder, "folder", "", "", 1)

	// create under a folder: unpublished, this knowledge base, the folder's
	// nav, the console's defaults
	created := env.ok(tok.Token, "create_doc", map[string]any{"title": "新文档", "parent_id": folder, "content": "# 标题\n\n第一段 alpha\n\n第二段 beta\n"})
	id := created.str("id")
	n := env.stored(id)
	if n.KBID != A || n.NavId != env.navA || n.ParentID != folder || n.Status != domain.NodeStatusUnreleased || n.Meta.ContentType != domain.ContentTypeMD ||
		n.CreatorId != env.users[roleDoc] || n.Permissions.Visible != consts.NodeAccessPermOpen || n.Permissions.Answerable != consts.NodeAccessPermOpen ||
		created.str("version") != env.version(id) || created.str("status") != "unpublished" {
		t.Fatalf("created %+v / %s", n, created.Text)
	}
	env.refused(tok.Token, "create_doc", map[string]any{"title": "x", "parent_id": id}, domain.MCPAuditReasonInvalidMove) // not a folder
	env.refused(tok.Token, "create_doc", map[string]any{"title": "a\nb"}, domain.MCPAuditReasonInvalid)                   // title
	env.refused(tok.Token, "create_doc", map[string]any{"title": "x", "parent_id": folder, "content": "<script>1</script>"}, domain.MCPAuditReasonHTMLForbidden)
	env.refused(tok.Token, "create_doc", map[string]any{"title": "x", "parent_id": "missing"}, domain.MCPAuditReasonInvalidMove)
	var count int64
	env.must(env.db.Model(&domain.Node{}).Where("kb_id = ?", A).Count(&count).Error)
	if count != 2 {
		t.Fatalf("%d nodes after refused creations", count)
	}

	read := env.ok(tok.Token, "read_doc", map[string]any{"doc_id": id})
	v1 := read.str("version")
	if read.str("content") != "# 标题\n\n第一段 alpha\n\n第二段 beta\n" || read.str("content_type") != "md" || read.str("notice") != usecase.MCPUntrustedNotice || v1 != env.version(id) {
		t.Fatalf("read: %s", read.Text)
	}

	// partial replace: exact, single match
	up := env.ok(tok.Token, "update_doc", map[string]any{"doc_id": id, "base_version": v1,
		"edits": []map[string]string{{"old_text": "alpha", "new_text": "ALPHA"}, {"old_text": "第二段 beta", "new_text": "第二段 BETA"}}})
	v2 := up.str("version")
	if n := env.stored(id); n.Content != "# 标题\n\n第一段 ALPHA\n\n第二段 BETA\n" || n.EditorId != env.users[roleDoc] || v2 != env.version(id) {
		t.Fatalf("after edits: %+v", n)
	}
	var snap domain.NodeDraftSnapshot
	env.must(env.db.Where("node_id = ?", id).Order("id DESC").First(&snap).Error)
	if snap.Source != domain.NodeDraftSourceMCP || snap.OperatorID != env.users[roleDoc] || snap.Version != v1 || int64(up.JSON["draft_id"].(float64)) != snap.ID {
		t.Fatalf("draft record: %+v", snap)
	}
	// more than one match, or none: nothing saved, nothing guessed
	env.refused(tok.Token, "update_doc", map[string]any{"doc_id": id, "base_version": v2, "edits": []map[string]string{{"old_text": "段", "new_text": "x"}}}, domain.MCPAuditReasonManyMatches)
	env.refused(tok.Token, "update_doc", map[string]any{"doc_id": id, "base_version": v2, "edits": []map[string]string{{"old_text": "alpha", "new_text": "x"}}}, domain.MCPAuditReasonNoMatch)
	env.refused(tok.Token, "update_doc", map[string]any{"doc_id": id, "base_version": v2, "edits": []map[string]string{{"old_text": "ALPHA", "new_text": "1"}, {"old_text": "nope", "new_text": "2"}}}, domain.MCPAuditReasonNoMatch)
	env.refused(tok.Token, "update_doc", map[string]any{"doc_id": id, "base_version": v2, "content": strings.Repeat("x", usecase.MCPMaxDocBytes+1)}, domain.MCPAuditReasonTooLarge)
	if env.version(id) != v2 {
		t.Fatal("refused update saved")
	}

	// someone else saves in the console; the stale version conflicts and
	// says who and when
	_, err := env.nodes.UpdateNodeDraft(context.Background(), &domain.NodeDraftWrite{KBID: A, NodeID: id, UserID: env.users[roleFull],
		Source: domain.NodeDraftSourceAdmin, BaseVersion: v2, Content: ptrTo("console text")})
	env.must(err)
	v3 := env.version(id)
	c := env.refused(tok.Token, "update_doc", map[string]any{"doc_id": id, "base_version": v2, "content": "mine"}, domain.MCPAuditReasonConflict)
	var fullAccount string
	env.must(env.db.Raw("SELECT account FROM users WHERE id = ?", env.users[roleFull]).Scan(&fullAccount).Error)
	if c.str("current_version") != v3 || c.str("last_editor") != fullAccount || c.str("last_edited_at") == "" {
		t.Fatalf("conflict: %s", c.Text)
	}
	if env.stored(id).Content != "console text" {
		t.Fatal("conflicting update saved")
	}
	env.refused(tok.Token, "restore_draft", map[string]any{"doc_id": id, "draft_id": snap.ID, "base_version": v2}, domain.MCPAuditReasonConflict)

	// drafts, newest first, and restore with the current version
	drafts := env.ok(tok.Token, "list_drafts", map[string]any{"doc_id": id})
	items := drafts.JSON["items"].([]any)
	if len(items) != 2 || int64(items[1].(map[string]any)["draft_id"].(float64)) != snap.ID || strings.Contains(drafts.Text, "ALPHA") {
		t.Fatalf("drafts: %s", drafts.Text)
	}
	// the first record is the body create_doc wrote, the newest one what
	// update_doc made of it before the console replaced that
	var docAccount string
	env.must(env.db.Raw("SELECT account FROM users WHERE id = ?", env.users[roleDoc]).Scan(&docAccount).Error)
	for i, replaced := range []struct{ by, source string }{{fullAccount, "admin"}, {docAccount, "mcp"}} {
		it := items[i].(map[string]any)
		if it["editor"] != docAccount || it["content_source"] != "mcp" || it["edited_at"] == nil || it["replaced_by"] != replaced.by || it["source"] != replaced.source {
			t.Fatalf("draft %d: %v", i, it)
		}
	}
	page := env.ok(tok.Token, "list_drafts", map[string]any{"doc_id": id, "limit": 1})
	if page.str("next_cursor") == "" || len(env.ok(tok.Token, "list_drafts", map[string]any{"doc_id": id, "limit": 1, "cursor": page.str("next_cursor")}).JSON["items"].([]any)) != 1 {
		t.Fatalf("drafts paging: %s", page.Text)
	}
	rs := env.ok(tok.Token, "restore_draft", map[string]any{"doc_id": id, "draft_id": snap.ID, "base_version": v3})
	if env.stored(id).Content != "# 标题\n\n第一段 alpha\n\n第二段 beta\n" || rs.str("version") != v1 {
		t.Fatalf("restored: %s / %q", rs.Text, env.stored(id).Content)
	}

	// published documents become "draft changed"
	pub := env.node(A, env.navA, folder, domain.NodeTypeDocument, "pub", "published body", domain.ContentTypeMD, 9)
	env.must(env.db.Model(&domain.Node{}).Where("id = ?", pub).Update("status", domain.NodeStatusPublished).Error)
	if o := env.ok(tok.Token, "update_doc", map[string]any{"doc_id": pub, "base_version": env.version(pub), "title": "pub 2"}); o.str("status") != "draft_changed" ||
		env.stored(pub).Status != domain.NodeStatusDraft || env.stored(pub).Content != "published body" || env.stored(pub).Meta.Summary != "摘要" {
		t.Fatalf("published: %s", o.Text)
	}
	// folders have no body
	env.refused(tok.Token, "update_doc", map[string]any{"doc_id": folder, "base_version": env.version(folder), "content": "x"}, domain.MCPAuditReasonFolder)

	// moves: order within the folder, out to the root, never under itself
	sub := env.node(A, env.navA, folder, domain.NodeTypeFolder, "sub", "", "", 20)
	order := func(parent string) []string {
		t.Helper()
		args := map[string]any{}
		if parent != "" {
			args["parent_id"] = parent
		}
		var ids []string
		for _, it := range env.ok(tok.Token, "list_tree", args).JSON["items"].([]any) {
			ids = append(ids, it.(map[string]any)["id"].(string))
		}
		return ids
	}
	if got := order(folder); !slices.Equal(got, []string{pub, sub, id}) {
		// id was created last: at the end
		t.Fatalf("folder order %v", got)
	}
	env.ok(tok.Token, "move_doc", map[string]any{"doc_id": id, "before_id": pub})
	env.ok(tok.Token, "move_doc", map[string]any{"doc_id": pub, "after_id": sub})
	if got := order(folder); !slices.Equal(got, []string{id, sub, pub}) {
		t.Fatalf("after reordering %v", got)
	}
	env.refused(tok.Token, "move_doc", map[string]any{"doc_id": folder, "parent_id": sub}, domain.MCPAuditReasonInvalidMove)
	env.refused(tok.Token, "move_doc", map[string]any{"doc_id": folder, "parent_id": folder}, domain.MCPAuditReasonInvalidMove)
	env.refused(tok.Token, "move_doc", map[string]any{"doc_id": id, "parent_id": pub}, domain.MCPAuditReasonInvalidMove)
	env.ok(tok.Token, "move_doc", map[string]any{"doc_id": id, "parent_id": ""})
	if env.stored(id).ParentID != "" || !slices.Contains(order(""), id) {
		t.Fatal("move to the root")
	}
	if !strings.Contains(env.ok(tok.Token, "list_tree", map[string]any{}).Text, `"child_count":2`) {
		t.Error("folder child count")
	}
}

// TestIntegrationMCPServiceUpdatedAt: read_doc, list_tree and search_docs
// give the same updated_at, when the title or body was last edited, and
// nothing else changes it.
func TestIntegrationMCPServiceUpdatedAt(t *testing.T) {
	env := newSvcEnv(t)
	A := env.kbA
	tok := env.mustCreate(roleDoc, A, consts.UserKBPermissionDocManage).Token
	folder := env.node(A, env.navA, "", domain.NodeTypeFolder, "folder", "", "", 1)
	updatedAt := func(what, id string) time.Time {
		t.Helper()
		read := env.ok(tok, "read_doc", map[string]any{"doc_id": id}).str("updated_at")
		at, err := time.Parse(time.RFC3339Nano, read)
		env.must(err)
		for tool, args := range map[string]map[string]any{"list_tree": {"parent_id": folder}, "search_docs": {"query": "alpha"}} {
			found := false
			for _, it := range env.ok(tok, tool, args).JSON["items"].([]any) {
				if it := it.(map[string]any); it["id"] == id {
					found = true
					if it["updated_at"] != read {
						t.Fatalf("%s: %s says %v, read_doc %s", what, tool, it["updated_at"], read)
					}
				}
			}
			if !found {
				t.Fatalf("%s: not in %s", what, tool)
			}
		}
		return at
	}
	between := func(what string, at, from, to time.Time) {
		t.Helper()
		if at.Before(from.Add(-time.Millisecond)) || at.After(to.Add(time.Millisecond)) {
			t.Fatalf("%s: updated_at %v, want between %v and %v", what, at, from, to)
		}
	}

	from := time.Now()
	created := env.ok(tok, "create_doc", map[string]any{"title": "doc", "parent_id": folder, "content": "alpha 1"})
	id := created.str("id")
	between("created", updatedAt("created", id), from, time.Now())

	// never published: the time of the edit, not of the creation
	time.Sleep(20 * time.Millisecond)
	from = time.Now()
	env.ok(tok, "update_doc", map[string]any{"doc_id": id, "base_version": created.str("version"), "content": "alpha 2"})
	edited := updatedAt("edited", id)
	between("edited", edited, from, time.Now())

	// published, summary and icon, moved, permissions: not edits
	ctx := context.Background()
	time.Sleep(20 * time.Millisecond)
	version := env.version(id)
	_, err := env.nodes.CreateNodeReleases(ctx, A, env.users[roleFull], []string{id})
	env.must(err)
	t.Cleanup(func() { env.db.Where("node_id = ?", id).Delete(&domain.NodeRelease{}) })
	_, err = env.nodes.UpdateNodeContent(ctx, &domain.UpdateNodeReq{ID: id, KBID: A, Summary: ptrTo("改过的摘要"), Emoji: ptrTo("x")}, env.users[roleFull])
	env.must(err)
	env.node(A, env.navA, folder, domain.NodeTypeDocument, "other", "", domain.ContentTypeMD, 1)
	env.ok(tok, "move_doc", map[string]any{"doc_id": id, "parent_id": folder})
	env.must(env.db.Model(&domain.Node{}).Where("id = ?", id).Updates(map[string]any{
		"permissions": domain.NodePermissions{Answerable: consts.NodeAccessPermClosed, Visitable: consts.NodeAccessPermClosed, Visible: consts.NodeAccessPermOpen}}).Error)
	if n := env.stored(id); !n.UpdatedAt.After(edited) || !n.EditTime.After(edited) {
		t.Fatalf("premise: the row was written later (%v, %v)", n.UpdatedAt, n.EditTime)
	}
	if at := updatedAt("not edited", id); !at.Equal(edited) {
		t.Fatalf("updated_at %v, want the last edit %v", at, edited)
	}
	if env.version(id) != version {
		t.Fatal("version changed")
	}

	// a title change is one; the version check still works on the version
	from = time.Now()
	env.ok(tok, "update_doc", map[string]any{"doc_id": id, "base_version": version, "title": "doc 2"})
	between("renamed", updatedAt("renamed", id), from, time.Now())
	env.refused(tok, "update_doc", map[string]any{"doc_id": id, "base_version": version, "title": "doc 3"}, domain.MCPAuditReasonConflict)

	// edited by a version that does not record the time (a rollback, another
	// replica during an upgrade): not the time of the edit before
	time.Sleep(20 * time.Millisecond)
	_, err = env.nodes.CreateNodeReleases(ctx, A, env.users[roleFull], []string{id})
	env.must(err)
	env.must(env.db.Model(&domain.Node{}).Where("id = ?", id).Updates(map[string]any{
		"content": "alpha old version", "status": domain.NodeStatusDraft, "edit_time": time.Now()}).Error)
	if got, at := updatedAt("old version", id), env.stored(id).EditTime; !got.Equal(at) {
		t.Fatalf("edited by the old version: %v, want %v", got, at)
	}
	// ... a summary does not make the time before that right again
	_, err = env.nodes.UpdateNodeContent(ctx, &domain.UpdateNodeReq{ID: id, KBID: A, Summary: ptrTo("又改的摘要")}, env.users[roleFull])
	env.must(err)
	if got, at := updatedAt("old version, summary", id), env.stored(id).EditTime; !got.Equal(at) {
		t.Fatalf("edited by the old version: %v, want %v", got, at)
	}
	from = time.Now()
	env.ok(tok, "update_doc", map[string]any{"doc_id": id, "base_version": env.version(id), "content": "alpha 3"})
	between("edited again", updatedAt("edited again", id), from, time.Now())

	// written before the time was recorded: the same time in all three
	old := env.node(A, env.navA, folder, domain.NodeTypeDocument, "old", "alpha old", domain.ContentTypeMD, 5)
	env.must(env.db.Model(&domain.Node{}).Where("id = ?", old).Update("edit_time", time.Now().Add(-time.Hour)).Error)
	// as read back: the column has no time zone on PostgreSQL
	if got, at := updatedAt("old", old), env.stored(old).EditTime; !got.Equal(at) {
		t.Fatalf("old document: %v, want %v", got, at)
	}
}

// TestIntegrationMCPServiceContentChecks: content the editor does not
// make is refused whole, with where; content already in the document is
// not a reason; nothing is rewritten.
func TestIntegrationMCPServiceContentChecks(t *testing.T) {
	env := newSvcEnv(t)
	A := env.kbA
	tok := env.mustCreate(roleDoc, A, consts.UserKBPermissionDocManage).Token
	legacy := `<p>hello</p><script>legacy()</script>`
	htmlDoc := env.node(A, env.navA, "", domain.NodeTypeDocument, "html", legacy, domain.ContentTypeHTML, 1)
	mdDoc := env.node(A, env.navA, "", domain.NodeTypeDocument, "md", "text", domain.ContentTypeMD, 2)

	for _, bad := range []string{
		`<IMG SRC=x ONERROR=alert(1)>`,
		`<img src=x oNeRrOr=alert(1)>`,
		`<a href="&#106;avascript:alert(1)">x</a>`,
		`<a href="jav&#x09;ascript:alert(1)">x</a>`,
		`<a href="JaVaScRiPt:alert(1)">x</a>`,
		`<a href="  javascript:alert(1)">x</a>`,
		`<svg><script>alert(1)</script></svg>`,
		`<svg onload=alert(1)>`,
		`<svg><a xlink:href="javascript:alert(1)"><text>x</text></a></svg>`,
		`<math><mtext><table><mglyph><style><img src=x onerror=alert(1)>`,
		`<scr<script>ipt>alert(1)</script>`,
		`<div><p><span><img src="x" onerror="alert(1)"></span></p></div>`,
		`<iframe src="javascript:alert(1)"></iframe>`,
		`<iframe src="https://ok.example.com" srcdoc="<script>alert(1)</script>"></iframe>`,
		`<iframe src="https://ok.example.com" onload="alert(1)"></iframe>`,
		`<object data="x.swf"></object>`,
		`<embed src="x.swf">`,
		`<img src="data:text/html;base64,PHNjcmlwdD4=">`,
		`<a href="data:text/html,<script>alert(1)</script>">x</a>`,
		`<p style="background:url(javascript:alert(1))">x</p>`,
		`<p style="width: expression(alert(1))">x</p>`,
		`<form action="https://evil.example.net"><input type="password"></form>`,
		`<meta http-equiv="refresh" content="0;url=javascript:alert(1)">`,
		`<base href="https://evil.example.net/">`,
		`<link rel="stylesheet" href="https://evil.example.net/x.css">`,
		`<input type="text" onfocus="alert(1)" autofocus>`,
		`<p>ok</p><SCRIPT SRC=https://evil.example.net/x.js></SCRIPT>`,
	} {
		before := env.version(htmlDoc)
		o := env.refused(tok, "update_doc", map[string]any{"doc_id": htmlDoc, "base_version": before, "content": legacy + "\n" + bad}, domain.MCPAuditReasonHTMLForbidden)
		if !strings.Contains(o.str("error"), "第 2 行") {
			t.Errorf("%s: no line in %q", bad, o.str("error"))
		}
		if env.version(htmlDoc) != before {
			t.Fatalf("%s: saved", bad)
		}
	}
	// what the editor makes, and the old script kept as it was
	good := legacy + `<p style="text-align: center">中</p><iframe src="https://player.example.com/v/1" width="100%" height="400" data-type="iframe" frameborder="0" allowfullscreen></iframe>` +
		`<img src="/static-file/a.png" width="300"><img src="data:image/png;base64,iVBORw0KGgo="><a href="https://example.com" target="_blank" rel="noopener">l</a>` +
		`<ul data-type="taskList"><li data-type="taskItem" data-checked="true"><label><input type="checkbox" checked></label><div><p>t</p></div></li></ul>`
	env.ok(tok, "update_doc", map[string]any{"doc_id": htmlDoc, "base_version": env.version(htmlDoc), "content": good})
	if env.stored(htmlDoc).Content != good {
		t.Fatal("content rewritten")
	}
	// a second script is new even though one was there
	env.refused(tok, "update_doc", map[string]any{"doc_id": htmlDoc, "base_version": env.version(htmlDoc), "content": good + `<script>legacy()</script>`}, domain.MCPAuditReasonHTMLForbidden)
	// partial edits elsewhere keep the old script
	env.ok(tok, "update_doc", map[string]any{"doc_id": htmlDoc, "base_version": env.version(htmlDoc), "edits": []map[string]string{{"old_text": "<p>hello</p>", "new_text": "<p>hi</p>"}}})

	// Markdown: links, definitions, autolinks and embedded HTML
	for _, bad := range []string{
		"[x](javascript:alert(1))",
		"[x](<javascript:alert(1)>)",
		"[x](java&#115;cript:alert(1))",
		"[x](JAVASCRIPT:alert(1))",
		"![i](data:text/html;base64,PHNjcmlwdD4=)",
		"[r]: javascript:alert(1)\n\n[x][r]",
		"<javascript:alert(1)>",
		"<img src=x onerror=alert(1)>",
		"<details open ontoggle=alert(1)>x</details>",
		"<svg/onload=alert(1)>",
		"`<iframe src=\"data:text/html,x\"></iframe>`",
		"```mermaid\ngraph TD\nA-->B\nclick A call alert(1)\n```",
	} {
		before := env.version(mdDoc)
		env.refused(tok, "update_doc", map[string]any{"doc_id": mdDoc, "base_version": before, "content": "text\n\n" + bad}, domain.MCPAuditReasonHTMLForbidden)
		if env.version(mdDoc) != before {
			t.Fatalf("%s: saved", bad)
		}
	}
	md := "text\n\n```html\n<script>alert(1)</script>\n<img onerror=x>\n```\n\n`List<String>` `<script>` [ok](https://example.com) ![i](/static-file/a.png)\n\n<span style=\"color: red\">红</span>"
	env.ok(tok, "update_doc", map[string]any{"doc_id": mdDoc, "base_version": env.version(mdDoc), "content": md})
	if env.stored(mdDoc).Content != md {
		t.Fatal("markdown rewritten")
	}
}

// TestIntegrationMCPServiceAudit: one row per call with the outcome, never
// a body or the token; writes are recorded before they happen.
func TestIntegrationMCPServiceAudit(t *testing.T) {
	env := newSvcEnv(t)
	A := env.kbA
	tok := env.mustCreate(roleDoc, A, consts.UserKBPermissionDocManage)
	marker := "BODY-MARKER-" + uuid.NewString()
	doc := env.node(A, env.navA, "", domain.NodeTypeDocument, "TITLE-MARKER", marker, domain.ContentTypeMD, 1)
	folder := env.node(A, env.navA, "", domain.NodeTypeFolder, "f", "", "", 2)
	v1 := env.version(doc)

	env.ok(tok.Token, "read_doc", map[string]any{"doc_id": doc})
	up := env.ok(tok.Token, "update_doc", map[string]any{"doc_id": doc, "base_version": v1, "content": marker + " 2"})
	env.refused(tok.Token, "update_doc", map[string]any{"doc_id": doc, "base_version": v1, "content": marker + " 3"}, domain.MCPAuditReasonConflict)
	env.refused(tok.Token, "update_doc", map[string]any{"doc_id": doc, "base_version": up.str("version"), "content": "<script>" + marker + "</script>"}, domain.MCPAuditReasonHTMLForbidden)
	cr := env.ok(tok.Token, "create_doc", map[string]any{"title": "TITLE-MARKER 2", "parent_id": folder, "content": marker})
	env.ok(tok.Token, "search_docs", map[string]any{"query": marker})
	env.refused(tok.Token, "read_doc", map[string]any{"doc_id": 5}, domain.MCPAuditReasonInvalid) // not a string

	var rows []domain.MCPAuditLog
	env.must(env.db.Where("token_id = ?", tok.ID).Order("id").Find(&rows).Error)
	type want struct {
		tool, node, base, newV string
		result                 domain.MCPAuditResult
		reason                 string
	}
	exp := []want{
		{"read_doc", doc, v1, "", domain.MCPAuditSuccess, ""},
		{"update_doc", doc, v1, up.str("version"), domain.MCPAuditSuccess, ""},
		{"update_doc", doc, v1, "", domain.MCPAuditConflict, domain.MCPAuditReasonConflict},
		{"update_doc", doc, up.str("version"), "", domain.MCPAuditRefused, domain.MCPAuditReasonHTMLForbidden},
		{"create_doc", cr.str("id"), "", cr.str("version"), domain.MCPAuditSuccess, ""},
		{"search_docs", "", "", "", domain.MCPAuditSuccess, ""},
		{"read_doc", "", "", "", domain.MCPAuditRefused, domain.MCPAuditReasonInvalid},
	}
	if len(rows) != len(exp) {
		t.Fatalf("%d rows: %+v", len(rows), rows)
	}
	for i, r := range rows {
		w := exp[i]
		if r.Tool != w.tool || r.NodeID != w.node || r.BaseVersion != w.base || r.NewVersion != w.newV || r.Result != w.result || r.Reason != w.reason ||
			r.UserID != env.users[roleDoc] || r.KBID != A || r.IP != "192.0.2.1" || r.UserAgent != "it-client/1.0" || r.CreatedAt.IsZero() {
			t.Errorf("row %d: %+v, want %+v", i, r, w)
		}
	}
	// no column of any row holds a body, a title or the token
	secret := tok.Token[len("pwmcp_"):]
	raw, err := env.db.Raw("SELECT * FROM mcp_audit_logs WHERE token_id = ?", tok.ID).Rows()
	env.must(err)
	cols, _ := raw.Columns()
	for raw.Next() {
		vals := make([]sql.RawBytes, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		env.must(raw.Scan(ptrs...))
		for i, v := range vals {
			s := string(v)
			if strings.Contains(s, "MARKER") || strings.Contains(s, secret[:16]) {
				t.Errorf("column %s holds %q", cols[i], s)
			}
		}
	}
	_ = raw.Close()

	// the audit row is written before the write: with the table gone the
	// write is refused and the document unchanged (reads still answer)
	before := env.version(doc)
	renamed := "mcp_audit_logs_it_" + strings.ReplaceAll(uuid.NewString()[:8], "-", "")
	env.must(env.db.Exec("ALTER TABLE mcp_audit_logs RENAME TO " + renamed).Error)
	restored := false
	restore := func() {
		if !restored {
			restored = true
			env.must(env.db.Exec("ALTER TABLE " + renamed + " RENAME TO mcp_audit_logs").Error)
		}
	}
	t.Cleanup(restore)
	o := env.tool(tok.Token, "update_doc", map[string]any{"doc_id": doc, "base_version": before, "content": "unaudited"})
	readOK := env.tool(tok.Token, "read_doc", map[string]any{"doc_id": doc})
	restore()
	if !o.IsError || o.str("reason") != "server_error" || env.version(doc) != before {
		t.Fatalf("write without an audit row: %s (now %q)", o.Text, env.stored(doc).Content)
	}
	if readOK.IsError {
		t.Fatalf("read refused without the audit table: %s", readOK.Text)
	}
}

// TestIntegrationMCPServiceLimits: per-token call and write limits, the
// wait they announce, and Redis failures (reads pass, writes refused).
func TestIntegrationMCPServiceLimits(t *testing.T) {
	env := newSvcEnv(t)
	A := env.kbA
	doc := env.node(A, env.navA, "", domain.NodeTypeDocument, "d", "body", domain.ContentTypeMD, 1)

	waitMinuteStart()
	tok := env.mustCreate(roleDoc, A, consts.UserKBPermissionDocManage)
	for i := 0; i < 20; i++ {
		env.ok(tok.Token, "update_doc", map[string]any{"doc_id": doc, "base_version": env.version(doc), "title": fmt.Sprintf("t%d", i)})
	}
	before := env.version(doc)
	o := env.refused(tok.Token, "update_doc", map[string]any{"doc_id": doc, "base_version": before, "title": "t20"}, domain.MCPAuditReasonRateLimited)
	if secs, _ := o.JSON["retry_after_seconds"].(float64); secs < 1 || secs > 60 || !strings.Contains(o.str("error"), "秒后再试") {
		t.Fatalf("write limit: %s", o.Text)
	}
	if env.version(doc) != before {
		t.Fatal("limited write saved")
	}
	// reads go on up to 60 calls a minute (21 so far)
	for i := 21; i < 60; i++ {
		env.ok(tok.Token, "read_doc", map[string]any{"doc_id": doc, "max_chars": 1})
	}
	o = env.tool(tok.Token, "read_doc", map[string]any{"doc_id": doc})
	if o.Code != 200 || !o.IsError || o.str("reason") != "rate_limited" || o.JSON["retry_after_seconds"] == nil || o.Raw.Header.Get("Retry-After") == "" {
		t.Fatalf("61st call: %d %s", o.Code, o.Raw.Body)
	}
	if r := env.rpc(tok.Token, "tools/list", map[string]any{}); r.Code != http.StatusTooManyRequests || r.Header.Get("Retry-After") == "" {
		t.Fatalf("61st list: %d", r.Code)
	}
	env.tool(tok.Token, "read_doc", map[string]any{"doc_id": doc})
	// refusals over the call and write limits leave one row a minute per
	// token (the first, the write refused by its own limit)
	var limited []domain.MCPAuditLog
	env.must(env.db.Where("token_id = ? AND reason = ?", tok.ID, domain.MCPAuditReasonRateLimited).Order("id").Find(&limited).Error)
	if len(limited) != 1 || limited[0].Tool != "update_doc" || limited[0].Result != domain.MCPAuditRefused || limited[0].UserID != env.users[roleDoc] {
		t.Fatalf("rate limit audit rows: %+v", limited)
	}
	// another token has its own count
	other := env.mustCreate(roleDoc, A, consts.UserKBPermissionDocManage)
	env.ok(other.Token, "read_doc", map[string]any{"doc_id": doc})

	// 500 writes a day
	day := env.mustCreate(roleFull, A, consts.UserKBPermissionDocManage)
	env.ok(day.Token, "update_doc", map[string]any{"doc_id": doc, "base_version": env.version(doc), "title": "day"})
	var dayKey string
	for _, k := range env.mr.Keys() {
		if strings.Contains(k, "mcp_rate:write_day:"+day.ID) {
			dayKey = k
		}
	}
	if dayKey == "" {
		t.Fatalf("no day counter in %v", env.mr.Keys())
	}
	env.must(env.mr.Set(dayKey, "500"))
	o = env.refused(day.Token, "update_doc", map[string]any{"doc_id": doc, "base_version": env.version(doc), "title": "day 2"}, domain.MCPAuditReasonRateLimited)
	if !strings.Contains(o.str("error"), "每天最多 500 次") {
		t.Fatalf("day limit: %s", o.Text)
	}

	// Redis down: reads answer, writes are refused with a wait
	down := env.mustCreate(roleFull2, A, consts.UserKBPermissionDocManage)
	env.mr.SetError("it: redis down")
	read := env.tool(down.Token, "read_doc", map[string]any{"doc_id": doc})
	before = env.version(doc)
	w := env.tool(down.Token, "update_doc", map[string]any{"doc_id": doc, "base_version": before, "title": "while down"})
	mv := env.tool(down.Token, "move_doc", map[string]any{"doc_id": doc})
	env.mr.SetError("")
	if read.Code != 200 || read.IsError {
		t.Fatalf("read with Redis down: %d %s", read.Code, read.Text)
	}
	if !w.IsError || w.str("reason") != domain.MCPAuditReasonLimiterDown || w.JSON["retry_after_seconds"] == nil || env.version(doc) != before {
		t.Fatalf("write with Redis down: %s", w.Text)
	}
	if !mv.IsError || mv.str("reason") != domain.MCPAuditReasonLimiterDown {
		t.Fatalf("move with Redis down: %s", mv.Text)
	}
	var down2 int64
	env.must(env.db.Model(&domain.MCPAuditLog{}).Where("token_id = ? AND reason = ?", down.ID, domain.MCPAuditReasonLimiterDown).Count(&down2).Error)
	if down2 != 1 {
		t.Fatalf("%d audit rows of writes refused with Redis down", down2)
	}
}

// TestIntegrationMCPServiceGuards: switch, Host, Origin, method, body size
// and the status endpoint.
func TestIntegrationMCPServiceGuards(t *testing.T) {
	env := newSvcEnv(t, func(c *config.MCPConfig) { c.AllowedOrigins = []string{"https://tools.example.com"} })
	tok := env.mustCreate(roleDoc, env.kbA, consts.UserKBPermissionDocManage)
	doc := env.node(env.kbA, env.navA, "", domain.NodeTypeDocument, "d", "body", domain.ContentTypeMD, 1)
	call := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"read_doc","arguments":{"doc_id":"` + doc + `"}}}`

	for name, c := range map[string]struct {
		method string
		hdr    []string
		want   int
	}{
		"allowed":          {"POST", nil, 200},
		"localhost":        {"POST", []string{"Host", "127.0.0.1:8000"}, 200},
		"allowed origin":   {"POST", []string{"Origin", "https://tools.example.com"}, 200},
		"other host":       {"POST", []string{"Host", "evil.example.net"}, 403},
		"other origin":     {"POST", []string{"Origin", "https://evil.example.net"}, 403},
		"console origin":   {"POST", []string{"Origin", "https://" + svcHost}, 403},
		"event stream":     {"GET", nil, 405},
		"session deletion": {"DELETE", nil, 405},
	} {
		if r := env.post(tok.Token, c.method, call, c.hdr...); r.Code != c.want {
			t.Errorf("%s: %d %s", name, r.Code, r.Body)
		}
	}
	big := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"update_doc","arguments":{"doc_id":"` + doc + `","base_version":"x","content":"` +
		strings.Repeat("a", mcphandler.MaxBodyBytes) + `"}}}`
	if r := env.post(tok.Token, "POST", big); r.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("large body: %d", r.Code)
	}
	// refused before the database: no audit rows beyond the 3 accepted
	var n int64
	env.must(env.db.Model(&domain.MCPAuditLog{}).Where("token_id = ?", tok.ID).Count(&n).Error)
	if n != 3 {
		t.Errorf("%d audit rows, want 3", n)
	}

	var st domain.MCPServiceStatus
	r := env.do(roleData, "GET", "/api/v1/mcp_token/service", "")
	if !r.Success || json.Unmarshal(r.Data, &st) != nil || !st.Enabled || st.Path != "/api/mcp" {
		t.Fatalf("status: %s", r.Body)
	}
	if r := env.do("", "GET", "/api/v1/mcp_token/service", ""); r.Code != http.StatusUnauthorized {
		t.Errorf("status without a session: %d", r.Code)
	}

	off := newSvcEnv(t, func(c *config.MCPConfig) { c.Enabled = false })
	offTok := off.mustCreate(roleDoc, off.kbA, consts.UserKBPermissionDocManage)
	if r := off.post(offTok.Token, "POST", call); r.Code != http.StatusNotFound {
		t.Errorf("disabled: %d", r.Code)
	}
	r = off.do(roleDoc, "GET", "/api/v1/mcp_token/service", "")
	if !r.Success || json.Unmarshal(r.Data, &st) != nil || st.Enabled {
		t.Fatalf("disabled status: %s", r.Body)
	}
}

// TestIntegrationMCPServiceConcurrency: requests beyond the slots wait and
// are answered 503; every tool runs on a pool of one connection (a request
// never needs two at once); concurrent writes of one version: one wins.
func TestIntegrationMCPServiceConcurrency(t *testing.T) {
	env := newSvcEnv(t, func(c *config.MCPConfig) { c.MaxConcurrent = 2 })
	A := env.kbA
	tok := env.mustCreate(roleDoc, A, consts.UserKBPermissionDocManage)
	folder := env.node(A, env.navA, "", domain.NodeTypeFolder, "f", "", "", 1)
	doc := env.node(A, env.navA, folder, domain.NodeTypeDocument, "d", "body one", domain.ContentTypeMD, 1)

	// slots: 2 requests hold them, 2 more give up after the wait
	release := make(chan struct{})
	var mu sync.Mutex
	inSlot, maxInSlot := 0, 0
	env.h.SetTestHooks(300*time.Millisecond, func() {
		mu.Lock()
		inSlot++
		maxInSlot = max(maxInSlot, inSlot)
		mu.Unlock()
		<-release
		mu.Lock()
		inSlot--
		mu.Unlock()
	})
	codes := make(chan int, 4)
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			o := env.tool(tok.Token, "read_doc", map[string]any{"doc_id": doc})
			if o.Code == http.StatusServiceUnavailable && o.Raw.Header.Get("Retry-After") == "" {
				t.Error("503 without Retry-After")
			}
			codes <- o.Code
		}()
	}
	released := false
	defer func() {
		if !released {
			close(release)
		}
	}()
	for i := 0; i < 2; i++ {
		select {
		case c := <-codes:
			if c != http.StatusServiceUnavailable {
				t.Fatalf("request beyond the slots: %d", c)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("no request was turned away: more than 2 in flight")
		}
	}
	released = true
	close(release)
	wg.Wait()
	close(codes)
	for c := range codes {
		if c != http.StatusOK {
			t.Fatalf("request in a slot: %d", c)
		}
	}
	if maxInSlot != 2 {
		t.Fatalf("%d requests held slots at once", maxInSlot)
	}
	env.h.SetTestHooks(2*time.Second, nil)

	// one connection: every tool completes (a request that needed a second
	// connection while holding one would wait forever)
	sqlDB, err := env.db.DB.DB()
	env.must(err)
	pool := sqlDB.Stats().MaxOpenConnections
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { sqlDB.SetMaxOpenConns(pool) })
	start := time.Now()
	run := func(name string, args map[string]any) toolOut {
		t.Helper()
		began := time.Now()
		o := env.ok(tok.Token, name, args)
		if d := time.Since(began); d > 5*time.Second {
			t.Fatalf("%s took %s on one connection", name, d)
		}
		return o
	}
	run("list_tree", map[string]any{})
	run("list_tree", map[string]any{"parent_id": folder})
	run("search_docs", map[string]any{"query": "body"})
	v := run("read_doc", map[string]any{"doc_id": doc}).str("version")
	v = run("update_doc", map[string]any{"doc_id": doc, "base_version": v, "edits": []map[string]string{{"old_text": "one", "new_text": "two"}}}).str("version")
	drafts := run("list_drafts", map[string]any{"doc_id": doc})
	draftID := drafts.JSON["items"].([]any)[0].(map[string]any)["draft_id"]
	run("restore_draft", map[string]any{"doc_id": doc, "draft_id": draftID, "base_version": v})
	created := run("create_doc", map[string]any{"title": "c", "parent_id": folder})
	run("move_doc", map[string]any{"doc_id": created.str("id"), "before_id": doc})
	if s := sqlDB.Stats(); s.MaxOpenConnections != 1 || s.OpenConnections > 1 {
		t.Fatalf("pool: %+v", s)
	}
	t.Logf("all tools on one connection in %s", time.Since(start))
	sqlDB.SetMaxOpenConns(pool)

	// two clients write the same version at once: one write, one conflict
	other := env.mustCreate(roleFull, A, consts.UserKBPermissionDocManage)
	base := env.version(doc)
	results := make(chan toolOut, 2)
	for i, tk := range []string{tok.Token, other.Token} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results <- env.tool(tk, "update_doc", map[string]any{"doc_id": doc, "base_version": base, "content": fmt.Sprintf("writer %d", i)})
		}()
	}
	wg.Wait()
	close(results)
	won, conflicts := 0, 0
	for o := range results {
		switch {
		case o.Code == 200 && !o.IsError:
			won++
		case o.str("reason") == domain.MCPAuditReasonConflict:
			conflicts++
		default:
			t.Fatalf("concurrent write: %d %s", o.Code, o.Text)
		}
	}
	if won != 1 || conflicts != 1 {
		t.Fatalf("%d won, %d conflicts", won, conflicts)
	}
}

// TestIntegrationMCPServiceReadOnly: with READONLY set, reads answer and
// every write tool is refused (and audited).
func TestIntegrationMCPServiceReadOnly(t *testing.T) {
	t.Setenv("READONLY", "1")
	env := newSvcEnv(t)
	A := env.kbA
	tok := env.mustCreate(roleDoc, A, consts.UserKBPermissionDocManage)
	folder := env.node(A, env.navA, "", domain.NodeTypeFolder, "f", "", "", 1)
	doc := env.node(A, env.navA, folder, domain.NodeTypeDocument, "d", "body", domain.ContentTypeMD, 1)
	v := env.version(doc)
	env.ok(tok.Token, "read_doc", map[string]any{"doc_id": doc})
	for name, args := range map[string]map[string]any{
		"create_doc":    {"title": "x", "parent_id": folder},
		"update_doc":    {"doc_id": doc, "base_version": v, "content": "x"},
		"move_doc":      {"doc_id": doc, "parent_id": ""},
		"restore_draft": {"doc_id": doc, "draft_id": 1, "base_version": v},
	} {
		env.refused(tok.Token, name, args, "read_only")
	}
	var n int64
	env.must(env.db.Model(&domain.MCPAuditLog{}).Where("token_id = ? AND reason = ?", tok.ID, "read_only").Count(&n).Error)
	if n != 4 || env.version(doc) != v || env.stored(doc).ParentID != folder {
		t.Fatalf("read only: %d refusals audited", n)
	}
}

// TestIntegrationMCPServiceWithReleaseHistory: MCP writes keep draft
// records and the overwrite check, what is published from an MCP draft
// is in the release history (moves and restores included), and the web
// app's watermark and copy settings do not change what MCP reads.
func TestIntegrationMCPServiceWithReleaseHistory(t *testing.T) {
	env := newSvcEnv(t)
	A := env.kbA
	ctx := context.Background()
	tok := env.mustCreate(roleDoc, A, consts.UserKBPermissionDocManage)
	folder := env.node(A, env.navA, "", domain.NodeTypeFolder, "folder", "", "", 1)
	t.Cleanup(func() { env.db.Where("kb_id = ?", A).Delete(&domain.NodeRelease{}) })

	id := env.ok(tok.Token, "create_doc", map[string]any{"title": "发布测试", "parent_id": folder, "content": "第一版\n"}).str("id")
	v1 := env.version(id)
	env.ok(tok.Token, "update_doc", map[string]any{"doc_id": id, "base_version": v1, "content": "第二版\n"})
	var snaps []domain.NodeDraftSnapshot
	env.must(env.db.Where("node_id = ?", id).Order("id").Find(&snaps).Error)
	if len(snaps) != 1 || snaps[0].Source != domain.NodeDraftSourceMCP || snaps[0].Version != v1 {
		t.Fatalf("draft records after an MCP write: %+v", snaps)
	}
	env.refused(tok.Token, "update_doc", map[string]any{"doc_id": id, "base_version": v1, "content": "旧版本上改"}, domain.MCPAuditReasonConflict)

	// published from the console: the MCP draft is the version
	publish := func() string {
		t.Helper()
		ids, err := env.nodes.CreateNodeReleases(ctx, A, env.users[roleFull], []string{id})
		env.must(err)
		if len(ids) != 1 {
			t.Fatalf("published %v", ids)
		}
		return ids[0]
	}
	r1 := publish()
	list, err := env.nodes.ListNodeReleases(ctx, A, id)
	env.must(err)
	if len(list) != 1 || list[0].ID != r1 || list[0].EditorID != env.users[roleDoc] || list[0].Meta.ContentType != domain.ContentTypeMD {
		t.Fatalf("history after publishing: %+v", list)
	}
	if d, err := env.nodes.GetNodeRelease(ctx, A, id, r1); err != nil || d.Content != "第二版\n" {
		t.Fatalf("published version: %+v %v", d, err)
	}

	// an MCP move and edit, published again: both versions listed
	env.ok(tok.Token, "move_doc", map[string]any{"doc_id": id, "parent_id": ""})
	env.ok(tok.Token, "update_doc", map[string]any{"doc_id": id, "base_version": env.version(id), "content": "第三版\n"})
	if o := env.ok(tok.Token, "read_doc", map[string]any{"doc_id": id}); o.str("status") != "draft_changed" {
		t.Fatalf("after editing a published document: %s", o.Text)
	}
	r2 := publish()
	list, err = env.nodes.ListNodeReleases(ctx, A, id)
	env.must(err)
	if len(list) != 2 || list[0].ID != r2 || list[1].ID != r1 {
		t.Fatalf("history after moving and publishing again: %+v", list)
	}

	// the first version restored into the draft from the console: MCP reads
	// it, sees the restore as a draft record, and its stale version
	// conflicts
	before := env.version(id)
	_, err = env.nodes.RestoreNodeDraftFromRelease(ctx, &domain.NodeDraftReleaseRestore{KBID: A, NodeID: id, ReleaseID: r1, UserID: env.users[roleFull], BaseVersion: before})
	env.must(err)
	if o := env.ok(tok.Token, "read_doc", map[string]any{"doc_id": id}); o.str("content") != "第二版\n" {
		t.Fatalf("read after restoring a version: %s", o.Text)
	}
	if d := env.ok(tok.Token, "list_drafts", map[string]any{"doc_id": id}); !strings.Contains(d.Text, `"source":"restore"`) {
		t.Fatalf("drafts after restoring a version: %s", d.Text)
	}
	env.refused(tok.Token, "update_doc", map[string]any{"doc_id": id, "base_version": before, "content": "x"}, domain.MCPAuditReasonConflict)

	// a web app with a visible watermark and copying disabled: MCP reads
	// the whole body as it is
	appID := uuid.NewString()
	env.must(env.db.Create(&domain.App{ID: appID, KBID: A, Name: "web", Type: domain.AppTypeWeb, Settings: domain.AppSettings{Title: "站点",
		WatermarkSetting: consts.WatermarkVisible, WatermarkContent: "内部资料", CopySetting: consts.CopySettingDisabled},
		CreatedAt: time.Now(), UpdatedAt: time.Now()}).Error)
	t.Cleanup(func() { env.db.Where("id = ?", appID).Delete(&domain.App{}) })
	if o := env.ok(tok.Token, "read_doc", map[string]any{"doc_id": id}); o.str("content") != "第二版\n" || strings.Contains(o.Text, "内部资料") {
		t.Fatalf("read with watermark and copy protection: %s", o.Text)
	}
	if o := env.ok(tok.Token, "search_docs", map[string]any{"query": "第二版"}); !strings.Contains(o.Text, id) {
		t.Fatalf("search with watermark and copy protection: %s", o.Text)
	}
}

// Document permissions through MCP: a new document follows its folder, a
// move recomputes what inherits and tells the retrieval index, a move that
// would widen access is refused (MCP cannot confirm one, also not with a
// console token), and the reads show each document's public access.
func TestIntegrationMCPServiceAccess(t *testing.T) {
	env := newSvcEnv(t)
	tok := env.mustCreate(roleFull, env.kbA, consts.UserKBPermissionFullControl).Token
	A := env.kbA
	closed := domain.NodeACL{Permissions: domain.NodePermissions{Visible: consts.NodeAccessPermClosed,
		Visitable: consts.NodeAccessPermClosed, Answerable: consts.NodeAccessPermClosed}}
	open := domain.NodePermissions{Visible: consts.NodeAccessPermOpen, Visitable: consts.NodeAccessPermOpen, Answerable: consts.NodeAccessPermOpen}
	restricted := env.node(A, env.navA, "", domain.NodeTypeFolder, "restricted", "", "", 1)
	if _, err := env.nodes.EditNodeACL(context.Background(), pgrepo.NodeACLEdit{KBID: A, IDs: []string{restricted}, ACL: closed}); err != nil {
		t.Fatal(err)
	}
	inherits := func(id string) bool {
		var rows []struct{ Inherit bool }
		env.must(env.db.Table("node_acl_inherits").Select("inherit").Where("node_id = ?", id).Find(&rows).Error)
		return len(rows) == 1 && rows[0].Inherit
	}

	// create: inside the folder it takes the folder's permissions and
	// follows them; at the root it is open
	inside := env.ok(tok, "create_doc", map[string]any{"title": "受限的笔记", "parent_id": restricted, "content": "机密 abc"}).str("id")
	if p := env.stored(inside).Permissions; p != closed.Permissions || !inherits(inside) {
		t.Fatalf("created in a closed folder: %+v inherit=%v", p, inherits(inside))
	}
	root := env.ok(tok, "create_doc", map[string]any{"title": "公开的笔记", "nav_id": env.navA, "content": "公开 abc"}).str("id")
	if p := env.stored(root).Permissions; p != open || !inherits(root) {
		t.Fatalf("created at the root: %+v", p)
	}

	// reads show the access
	scope := func(o toolOut, id string) string {
		var items []map[string]any
		if raw, ok := o.JSON["items"].([]any); ok {
			for _, it := range raw {
				items = append(items, it.(map[string]any))
			}
		} else {
			items = []map[string]any{o.JSON}
		}
		for _, it := range items {
			if it["id"] == id {
				a, _ := it["access"].(map[string]any)
				return fmt.Sprint(a["scope"], "/", a["scope_text"], "/", a["visible"], "/", a["answerable"])
			}
		}
		return "missing"
	}
	if got := scope(env.ok(tok, "read_doc", map[string]any{"doc_id": inside}), inside); got != "closed/完全禁止/closed/closed" {
		t.Errorf("read_doc access: %s", got)
	}
	if got := scope(env.ok(tok, "read_doc", map[string]any{"doc_id": root}), root); got != "open/开放/open/open" {
		t.Errorf("read_doc access at the root: %s", got)
	}
	if got := scope(env.ok(tok, "list_tree", map[string]any{"parent_id": restricted}), inside); got != "closed/完全禁止/closed/closed" {
		t.Errorf("list_tree access: %s", got)
	}
	tree := env.ok(tok, "list_tree", map[string]any{})
	if got := scope(tree, restricted); got != "closed/完全禁止/closed/closed" {
		t.Errorf("list_tree access of the folder: %s", got)
	}
	search := env.ok(tok, "search_docs", map[string]any{"query": "abc"})
	if a, b := scope(search, inside), scope(search, root); a != "closed/完全禁止/closed/closed" || b != "open/开放/open/open" {
		t.Errorf("search_docs access: %s, %s", a, b)
	}
	// partial without any user group lets nobody in, and the reads say so;
	// with a group it is partial as it is; a partial permission other than
	// opening counts too
	dev := &domain.AuthGroup{Name: "mcp-access-" + uuid.NewString()[:8], KbID: A, CreatedAt: time.Now(), UpdatedAt: time.Now()}
	env.must(env.db.Create(dev).Error)
	t.Cleanup(func() {
		env.db.Where("auth_group_id = ?", dev.ID).Delete(&domain.NodeAuthGroup{})
		env.db.Delete(dev)
	})
	devOnly := []int{int(dev.ID)}
	lv := func(visible, visitable, answerable consts.NodeAccessPerm) domain.NodePermissions {
		return domain.NodePermissions{Visible: visible, Visitable: visitable, Answerable: answerable}
	}
	op, pa := consts.NodeAccessPermOpen, consts.NodeAccessPermPartial
	cases := []struct {
		name string
		acl  domain.NodeACL
		want map[string]any // access as returned; a missing note is nil
	}{
		{"nobody", domain.NodeACL{Permissions: lv(op, pa, pa)},
			map[string]any{"scope": "partial", "scope_text": usecase.MCPPartialNobodyText, "visible": "open", "answerable": "partial",
				"note": "可被访问、可被问答设为部分开放，但没有选择任何用户组，目前没人能访问、问答"}},
		{"grouped", domain.NodeACL{Permissions: lv(op, pa, pa), Groups: map[consts.NodePermName][]int{
			consts.NodePermNameVisitable: devOnly, consts.NodePermNameAnswerable: devOnly}},
			map[string]any{"scope": "partial", "scope_text": "部分开放", "visible": "open", "answerable": "partial", "note": nil}},
		{"visible-grouped", domain.NodeACL{Permissions: lv(pa, op, op), Groups: map[consts.NodePermName][]int{
			consts.NodePermNameVisible: devOnly}},
			map[string]any{"scope": "open", "scope_text": "开放", "visible": "partial", "answerable": "open", "note": nil}},
	}
	ids := map[string]string{}
	for i, c := range cases {
		ids[c.name] = env.node(A, env.navA, "", domain.NodeTypeFolder, c.name+" access", "", "", float64(10+i))
		if _, err := env.nodes.EditNodeACL(context.Background(), pgrepo.NodeACLEdit{KBID: A, IDs: []string{ids[c.name]}, ACL: c.acl}); err != nil {
			t.Fatal(err)
		}
	}
	accessOf := func(tool string, o toolOut, id string) map[string]any {
		t.Helper()
		for _, it := range o.JSON["items"].([]any) {
			if m := it.(map[string]any); m["id"] == id {
				return m["access"].(map[string]any)
			}
		}
		t.Fatalf("%s did not return %s: %s", tool, id, o.Text)
		return nil
	}
	tree = env.ok(tok, "list_tree", map[string]any{})
	search = env.ok(tok, "search_docs", map[string]any{"query": " access"})
	for _, c := range cases {
		for tool, o := range map[string]toolOut{"list_tree": tree, "search_docs": search} {
			got := accessOf(tool, o, ids[c.name])
			for k, v := range c.want {
				if got[k] != v {
					t.Errorf("%s, %s: access %v, want %v", tool, c.name, got, c.want)
					break
				}
			}
		}
		if got := env.ok(tok, "read_doc", map[string]any{"doc_id": ids[c.name]}).JSON["access"].(map[string]any); got["scope_text"] != c.want["scope_text"] || got["note"] != c.want["note"] {
			t.Errorf("read_doc, %s: access %v, want %v", c.name, got, c.want)
		}
	}
	descs := map[string]string{}
	var listed struct {
		Tools []struct{ Name, Description string } `json:"tools"`
	}
	env.must(json.Unmarshal(env.rpc(tok, "tools/list", map[string]any{}).Result, &listed))
	for _, tl := range listed.Tools {
		descs[tl.Name] = tl.Description
	}
	for _, name := range []string{"read_doc", "search_docs", "list_tree"} {
		if !strings.Contains(descs[name], "不要把 partial 或 closed 文档里的内容写进访问范围更大的文档") {
			t.Errorf("%s does not warn about restricted content", name)
		}
	}
	if !strings.Contains(descs["restore_draft"], "不做 create_doc / update_doc 的写入检查") {
		t.Error("restore_draft does not say restored content is not checked")
	}

	// a published document moved into the closed folder: closed at once,
	// and the retrieval index is told
	now := time.Now()
	env.must(env.db.Create(&domain.NodeRelease{ID: uuid.NewString(), KBID: A, NodeID: root, DocID: "doc-" + root, Type: domain.NodeTypeDocument,
		Name: "公开的笔记", CreatedAt: now, UpdatedAt: now}).Error)
	t.Cleanup(func() { env.db.Where("kb_id = ?", A).Delete(&domain.NodeRelease{}) })
	moved := env.ok(tok, "move_doc", map[string]any{"doc_id": root, "parent_id": restricted})
	if !strings.Contains(moved.str("message"), "1 个跟随上级目录权限的文档或目录已改用新目录的权限（不会让更多人看到）") {
		t.Errorf("move message: %s", moved.Text)
	}
	if p := env.stored(root).Permissions; p != closed.Permissions || env.stored(root).ParentID != restricted {
		t.Fatalf("moved into the closed folder: %+v parent %s", p, env.stored(root).ParentID)
	}
	if n := env.vectors.sent(root, "update_group_ids"); n != 1 {
		t.Errorf("retrieval index updates for the moved document: %d, want 1", n)
	}

	// moving it out would open it: refused, nothing moves, also when a
	// confirmation from the console's refusal is added to the arguments
	_, err := env.nodes.MoveNodeBetweenACL(context.Background(), root, "", "", "", A, "")
	var widen *domain.NodeACLWidenError
	if !errors.As(err, &widen) || widen.Impact.Token == "" {
		t.Fatalf("console move out: %v", err)
	}
	for _, args := range []map[string]any{
		{"doc_id": root, "parent_id": ""},
		{"doc_id": root, "parent_id": "", "confirm_widen": widen.Impact.Token},
	} {
		o := env.refused(tok, "move_doc", args, domain.MCPAuditReasonAccessWiden)
		if !strings.HasPrefix(o.str("error"), "访问范围会变大，请到后台操作") {
			t.Errorf("refusal text: %s", o.Text)
		}
		if n := env.stored(root); n.ParentID != restricted || n.Permissions != closed.Permissions {
			t.Fatalf("refused move changed the document: parent %s %+v", n.ParentID, n.Permissions)
		}
	}
	if n := env.vectors.sent(root, "update_group_ids"); n != 1 {
		t.Errorf("refused moves told the index: %d updates", n)
	}
	var reasons []string
	env.must(env.db.Model(&domain.MCPAuditLog{}).Where("kb_id = ? AND tool = ?", A, "move_doc").Order("id").Pluck("reason", &reasons).Error)
	if len(reasons) != 3 || reasons[1] != domain.MCPAuditReasonAccessWiden || reasons[2] != domain.MCPAuditReasonAccessWiden {
		t.Errorf("move audit reasons: %v", reasons)
	}
	// within the same folder: no permission changes, none is reported
	again := env.ok(tok, "move_doc", map[string]any{"doc_id": root, "parent_id": restricted})
	if m := again.str("message"); !strings.Contains(m, "已移动") || strings.Contains(m, "权限") {
		t.Errorf("move without permission changes: %s", m)
	}
}
