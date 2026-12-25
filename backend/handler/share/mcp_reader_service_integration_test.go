//go:build integration

package share

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/getsentry/sentry-go"
	sentryecho "github.com/getsentry/sentry-go/echo"
	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/lib/pq"

	v1 "github.com/chaitin/panda-wiki/api/node/v1"
	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	mcphandler "github.com/chaitin/panda-wiki/handler/mcp"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/pkg/wecomauth/wecomtest"
	pgrepo "github.com/chaitin/panda-wiki/repo/pg"
	"github.com/chaitin/panda-wiki/store/rag"
	"github.com/chaitin/panda-wiki/usecase"
)

// The readers' MCP service (POST /mcp) with real keys, through the real
// handler: what it returns to a reader next to what the site shows them.

// readerMCP: the readers of K1 (see accessEnv) signed in with WeCom, each
// with a key; jia2 is jia in K2.
type readerMCP struct {
	*readerKeyEnv
	key map[string]string // reader -> key
	// clock moves the time of the WeCom checks
	clock *usecase.WecomDeptSyncTester
	h     *mcphandler.ReaderHandler
	audit *usecase.MCPDocUsecase
}

func newReaderMCP(t *testing.T) *readerMCP {
	env := &readerMCP{readerKeyEnv: newReaderKeyEnv(t), key: map[string]string{}}
	members := []string{"jia", "yi", "wu", "both", "ding"}
	env.corp.Update(func(c *wecomtest.Corp) {
		for _, m := range members {
			c.Members[m] = &wecomtest.Member{Name: m, Status: 1, Departments: []int64{1}}
		}
	})
	for _, m := range members[2:] {
		env.signIn(m, m, env.k1)
	}
	env.groupOf("dev", "wu")
	env.groupOf("be", "jia", "both")
	env.groupOf("mkt", "yi", "both")
	env.clock = usecase.NewWecomDeptSyncTester(nil, env.rdb, env.wecom, env.nodeUC, env.logger)
	env.serve(env.e, env.chatUC, env.wecom)
	for _, m := range members {
		env.key[m] = env.newKey(env.k1, m).Token
	}
	env.key["jia2"] = env.newKey(env.k2, "jia2").Token
	kbs := []string{env.k1.ID, env.k2.ID, env.k0.ID}
	t.Cleanup(func() { env.db.Where("kb_id IN ?", kbs).Delete(&domain.MCPAuditLog{}) })
	return env
}

// serve adds the service to e, like NewReaderHandler in the api, with its
// logs going to env.logged.
func (env *readerMCP) serve(e *echo.Echo, chat *usecase.ChatUsecase, wecom *usecase.WecomAuthUsecase) {
	logs := &log.Logger{Logger: slog.New(slog.NewTextHandler(env.logged, &slog.HandlerOptions{Level: slog.LevelDebug}))}
	nodes := pgrepo.NewNodeRepository(env.db, logs)
	env.audit = usecase.NewMCPDocUsecase(nodes, nil, nil, pgrepo.NewMCPAuditRepo(env.db, logs), env.rdb, logs)
	cfg := &config.Config{}
	cfg.MCP.ReaderEnabled = true
	cfg.MCP.ReaderMaxConcurrent = 8
	env.h = mcphandler.NewReaderHandler(e, cfg, env.uc, wecom, usecase.NewMCPReaderDocUsecase(env.nodeUC, chat, nodes, env.audit, env.rdb, logs), env.audit, env.rdb, logs)
}

// again serves the same knowledge bases from a second api process.
func (env *readerMCP) again(chat *usecase.ChatUsecase, wecom *usecase.WecomAuthUsecase) *echo.Echo {
	e := echo.New()
	env.serve(e, chat, wecom)
	return e
}

func (env *readerMCP) groupOf(group string, who ...string) {
	env.t.Helper()
	ids := pq.Int64Array{}
	for _, w := range who {
		ids = append(ids, int64(env.auth[w]))
	}
	env.must(env.db.Model(&domain.AuthGroup{}).Where("id = ?", env.group[group]).Update("auth_ids", ids).Error)
}

// post sends a JSON-RPC message with key to the site of kb; header overrides
// ("" removes, Host included).
func (env *readerMCP) post(e *echo.Echo, kb *domain.KnowledgeBase, key, body string, header ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, mcphandler.ReaderPath, strings.NewReader(body))
	req.Host = kb.AccessSettings.Hosts[0]
	req.RemoteAddr = "203.0.113.7:1000"
	req.Header.Set("X-KB-ID", kb.ID)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer "+key)
	for i := 0; i < len(header); i += 2 {
		if header[i] == "Host" {
			req.Host = header[i+1]
			continue
		}
		req.Header.Del(header[i])
		if header[i+1] != "" {
			req.Header.Set(header[i], header[i+1])
		}
	}
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	return rec
}

func toolCall(tool string, args map[string]any) string {
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": tool, "arguments": args}})
	return string(b)
}

// toolAnswer is an answer to a tools/call: its text and whether it is an
// error; raw is all of it.
type toolAnswer struct {
	status  int
	raw     string
	text    string
	refused bool
}

func (env *readerMCP) toolAt(e *echo.Echo, kb *domain.KnowledgeBase, key, tool string, args map[string]any) toolAnswer {
	rec := env.post(e, kb, key, toolCall(tool, args))
	out := toolAnswer{status: rec.Code, raw: rec.Body.String()}
	var msg struct {
		Result struct {
			IsError bool `json:"isError"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
	}
	if json.Unmarshal(rec.Body.Bytes(), &msg) == nil && len(msg.Result.Content) == 1 {
		out.text, out.refused = msg.Result.Content[0].Text, msg.Result.IsError
	}
	return out
}

// tool calls a tool for a reader of K1. The limits start over every time.
func (env *readerMCP) tool(who, tool string, args map[string]any) toolAnswer {
	env.t.Helper()
	env.mr.FlushAll()
	r := env.toolAt(env.e, env.k1, env.key[who], tool, args)
	if r.status != http.StatusOK || r.text == "" {
		env.t.Fatalf("%s of %s: %d %s", tool, who, r.status, r.raw)
	}
	return r
}

// got decodes the result of a call that succeeded.
func got[T any](env *readerMCP, r toolAnswer) (v T) {
	env.t.Helper()
	if r.refused {
		env.t.Fatalf("refused: %s", r.text)
	}
	env.must(json.Unmarshal([]byte(r.text), &v))
	return v
}

func (env *readerMCP) read(who, id string) toolAnswer {
	env.t.Helper()
	return env.tool(who, "read_doc", map[string]any{"id": id})
}

// tree is everything list_docs shows who, by id.
func (env *readerMCP) tree(who string) map[string]usecase.MCPReaderListItem {
	env.t.Helper()
	all := map[string]usecase.MCPReaderListItem{}
	var walk func(parent string)
	walk = func(parent string) {
		cursor := ""
		for {
			page := got[usecase.MCPReaderListResp](env, env.tool(who, "list_docs", map[string]any{"parent_id": parent, "cursor": cursor}))
			if len(page.Items) == 0 {
				env.t.Errorf("%s: %q is listed and has nothing in it", who, parent)
			}
			for _, it := range page.Items {
				if _, ok := all[it.ID]; ok {
					env.t.Fatalf("%s: %s listed twice", who, it.ID)
				}
				all[it.ID] = it
				if it.Type != "doc" {
					walk(it.ID)
				}
			}
			if cursor = page.NextCursor; cursor == "" {
				return
			}
		}
	}
	walk("")
	return all
}

func (env *readerMCP) search(who, query string) []usecase.MCPReaderSearchItem {
	env.t.Helper()
	return got[usecase.MCPReaderSearchResp](env, env.tool(who, "search_docs", map[string]any{"query": query, "limit": 10})).Items
}

// put adds a published document or folder to the first section of K1.
func (env *readerMCP) put(typ domain.NodeType, parent, title, content string, p domain.NodePermissions, grant ...string) string {
	env.t.Helper()
	id := env.document(env.k1, title, content, p, false)
	nav := map[string]any{"nav_id": env.navOf(env.k1)}
	env.must(env.db.Model(&domain.KBReleaseNodeRelease{}).Where("node_id = ?", id).Updates(nav).Error)
	env.must(env.db.Model(&domain.Node{}).Where("id = ?", id).Updates(map[string]any{"nav_id": nav["nav_id"], "parent_id": parent, "type": typ}).Error)
	env.must(env.db.Model(&domain.NodeRelease{}).Where("node_id = ?", id).Updates(map[string]any{"parent_id": parent, "type": typ}).Error)
	for _, perm := range domain.NodePermNames {
		for _, g := range grant {
			env.must(env.db.Create(&domain.NodeAuthGroup{NodeID: id, AuthGroupID: int(env.group[g]), Perm: perm, CreatedAt: time.Now()}).Error)
		}
	}
	if typ == domain.NodeTypeDocument {
		env.rag.mu.Lock()
		env.rag.docs[env.k1.DatasetID] = append(env.rag.docs[env.k1.DatasetID], &domain.NodeContentChunk{
			ID: uuid.NewString(), KBID: env.k1.ID, DocID: "doc-" + id, Name: title, Content: content})
		env.rag.mu.Unlock()
	}
	return id
}

func (env *readerMCP) navOf(kb *domain.KnowledgeBase) string {
	env.t.Helper()
	var nav domain.Nav
	env.must(env.db.Where("kb_id = ?", kb.ID).First(&nav).Error)
	return nav.ID
}

func (env *readerMCP) allow(id string, p domain.NodePermissions) {
	env.t.Helper()
	req := v1.NodePermissionEditReq{KbId: env.k1.ID, IDs: []string{id}, Permissions: &p}
	_, err := env.nodeUC.NodePermissionsEdit(env.ctx, req)
	var widen *domain.NodeACLWidenError
	if errors.As(err, &widen) {
		req.ConfirmWiden = widen.Impact.Token
		_, err = env.nodeUC.NodePermissionsEdit(env.ctx, req)
	}
	env.must(err)
}

// TestIntegrationReaderMCPSameAsSite compares, document by document and for
// every reader, the catalog, the pages and the search of the site with the
// tools. The tools never show more; they show less only where a document may
// not be used by AI. What a reader may not know of is answered, to the byte,
// like what does not exist.
func TestIntegrationReaderMCPSameAsSite(t *testing.T) {
	env := newReaderMCP(t)
	// every combination of the permissions, at the top, in a hidden folder and
	// in one that only some see
	levels := []consts.NodeAccessPerm{pOpen, pPartial, pClosed}
	partial := env.put(domain.NodeTypeFolder, "", "部分人的文件夹", "", perms(pPartial, pPartial, pPartial), "mkt")
	n := 0
	for _, visible := range levels {
		for _, visitable := range levels {
			for _, answerable := range levels {
				for _, parent := range []string{"", env.node["H"], partial} {
					n++
					env.put(domain.NodeTypeDocument, parent, fmt.Sprintf("组合%d", n), fmt.Sprintf("组合%d的正文", n), perms(visible, visitable, answerable), "dev")
				}
			}
		}
	}
	env.put(domain.NodeTypeFolder, "", "空文件夹", "", perms(pOpen, pOpen, pOpen))
	unpublished := env.draftOnly(env.k1.ID)

	ids := []string{unpublished}
	for _, id := range env.node {
		ids = append(ids, id)
	}
	missing := uuid.NewString()
	type counts struct{ listed, opened, closedToAI, found, hidden int }
	var total counts
	for _, who := range []string{"jia", "wu", "yi", "both", "ding"} {
		site := env.catalogItems(env.k1, who)
		listed := env.tree(who)
		notFound := env.read(who, missing)
		noFolder := env.tool(who, "list_docs", map[string]any{"parent_id": missing})
		if !notFound.refused || !noFolder.refused {
			t.Fatalf("missing: %s, %s", notFound.raw, noFolder.raw)
		}
		for _, id := range ids {
			var node domain.Node
			env.must(env.db.Where("id = ?", id).First(&node).Error)
			doc := node.Type == domain.NodeTypeDocument
			at := fmt.Sprintf("%s, %s (%s %+v)", who, node.Name, id, node.Permissions)
			may := func(perm consts.NodeAccessPerm) bool {
				inGroup := map[string][]string{"dev": {"jia", "wu", "both"}}
				return perm == pOpen || perm == pPartial && slices.Contains(inGroup["dev"], who) && strings.HasPrefix(node.Name, "组合")
			}

			inSite, inTree := false, false
			if _, inSite = site[id]; inSite {
				total.listed++
			}
			it, inTree := listed[id]
			if inTree && !inSite || doc && inSite != inTree {
				t.Errorf("%s: in the catalog of the site %v, of the tool %v", at, inSite, inTree)
			}
			if inTree && it.Title != site[id].Name {
				t.Errorf("%s: title %q, on the site %q", at, it.Title, site[id].Name)
			}

			var page struct {
				Success bool `json:"success"`
				Data    struct {
					Name    string `json:"name"`
					Content string `json:"content"`
				} `json:"data"`
			}
			env.must(json.Unmarshal(env.do(http.MethodGet, "/share/v1/node/detail?format=raw&id="+id, env.k1.ID, who, "").Body.Bytes(), &page))
			r := env.read(who, id)
			switch {
			case !doc:
				if !r.refused {
					t.Errorf("%s: a folder was read: %s", at, r.text)
				}
			case !r.refused:
				total.opened++
				d := got[usecase.MCPReaderReadResp](env, r)
				if !page.Success || d.Title != page.Data.Name || strings.ReplaceAll(d.Content, `\`, "") != page.Data.Content {
					t.Errorf("%s: read %+v, the site shows %+v", at, d, page)
				}
				if inTree && !*it.CanRead {
					t.Errorf("%s: read, but listed as not readable", at)
				}
			case page.Success:
				total.closedToAI++
				if strings.HasPrefix(node.Name, "组合") && may(node.Permissions.Answerable) {
					t.Errorf("%s: open on the site and to AI, refused: %s", at, r.text)
				}
				if strings.Contains(r.raw, page.Data.Content) || inTree && (*it.CanRead || !strings.Contains(it.Note, "AI")) {
					t.Errorf("%s: closed to AI: %s, listed as %+v", at, r.raw, it)
				}
			}
			below := env.tool(who, "list_docs", map[string]any{"parent_id": id})
			// not on the site in any way
			if !inTree && !page.Success {
				total.hidden++
				if r != notFound || below != noFolder {
					t.Errorf("%s: hidden, but answered\n%s\n%s\nwhat does not exist:\n%s\n%s", at, r.raw, below.raw, notFound.raw, noFolder.raw)
				}
			}
			// nor does a folder say that it holds something the reader cannot see
			if !inTree && (!below.refused || !doc && (r != notFound || below != noFolder)) {
				t.Errorf("%s: not listed, but answered %s, %s", at, r.text, below.text)
			}

			if !doc {
				continue
			}
			// alone in the index, so no other document takes its place; first
			// as it is, then with an index that lets everybody ask about it
			env.rag.retrieveOnly(id)
			for _, stale := range []bool{false, true} {
				env.rag.mu.Lock()
				env.rag.stale = stale
				env.rag.mu.Unlock()
				resp, err := env.chatUC.Search(env.ctx, &domain.ChatSearchReq{KBID: env.k1.ID, Message: "正文", AuthUserID: env.auth[who]})
				env.must(err)
				found := env.search(who, "正文")
				if len(found) != len(resp.NodeResult) || len(found) == 1 && (found[0].ID != id || found[0].Snippet == "" || r.refused) {
					t.Errorf("%s: found %+v, on the site %+v", at, found, resp.NodeResult)
				}
				total.found += len(found)
			}
		}
	}
	env.rag.stale = false
	env.rag.retrieveOnly()
	t.Logf("%d documents and folders, 5 readers: %+v", len(ids), total)
	if total.listed < 100 || total.opened < 50 || total.closedToAI < 20 || total.found < 100 || total.hidden < 50 {
		t.Errorf("hardly anything was compared: %+v", total)
	}
}

// TestIntegrationReaderMCPPublished: only what is published now is shown: no
// drafts, no part of an older version from the index, no mix of two versions
// in the parts of a long document.
func TestIntegrationReaderMCPPublished(t *testing.T) {
	env := newReaderMCP(t)
	nodes := pgrepo.NewNodeRepository(env.db, env.logger)
	kbs := pgrepo.NewKnowledgeBaseRepository(env.db, &config.Config{}, env.logger, nil)
	id := env.node["D"]
	env.rag.retrieveOnly(id)
	edit := func(name, content string) {
		t.Helper()
		typ := domain.ContentTypeMD
		_, err := nodes.UpdateNodeContent(env.ctx, &domain.UpdateNodeReq{ID: id, KBID: env.k1.ID, Name: &name, Content: &content, ContentType: &typ}, "u")
		env.must(err)
	}
	publish := func() {
		t.Helper()
		_, err := kbs.PublishRelease(env.ctx, &domain.KBRelease{ID: uuid.NewString(), KBID: env.k1.ID, Tag: "v", PublisherId: "u"}, nil, []string{id})
		env.must(err)
	}
	everything := func() string {
		t.Helper()
		b, err := json.Marshal(env.tree("jia"))
		env.must(err)
		return string(b) + env.read("jia", id).raw + env.tool("jia", "search_docs", map[string]any{"query": "x"}).raw
	}
	old := mk(env.tag, "D", "content")
	if s := everything(); strings.Count(s, old) != 2 {
		t.Fatalf("before the edit: %s", s)
	}

	long := strings.Repeat("新版正文，", 100) + "\n\n尾"
	edit("新标题", long)
	if s := everything(); strings.Contains(s, "新") || strings.Count(s, old) != 2 {
		t.Fatalf("a draft is shown: %s", s)
	}
	publish()
	// the index still has the version before
	if s := everything(); strings.Contains(s, old) || strings.Contains(s, mk(env.tag, "D", "title")) || !strings.Contains(s, "新标题") {
		t.Fatalf("after publishing: %s", s)
	}
	if f := env.search("jia", "x"); len(f) != 1 || f[0].Snippet != "" || !strings.Contains(f[0].Note, "read_doc") {
		t.Fatalf("found in the old index: %+v", f)
	}
	// indexed
	var nr domain.NodeRelease
	env.must(env.db.Where("node_id = ? AND doc_id = ''", id).First(&nr).Error)
	env.must(env.db.Model(&domain.NodeRelease{}).Where("id = ?", nr.ID).Update("doc_id", "doc2-"+id).Error)
	env.must(env.db.Model(&domain.Node{}).Where("id = ?", id).Update("doc_id", "doc2-"+id).Error)
	env.rag.mu.Lock()
	env.rag.docs[env.k1.DatasetID] = append(env.rag.docs[env.k1.DatasetID], &domain.NodeContentChunk{ID: uuid.NewString(), KBID: env.k1.ID, DocID: "doc2-" + id,
		Content: "前 [链接字](/node/secret-target) <b>粗</b> " + long})
	env.rag.mu.Unlock()
	if f := env.search("jia", "x"); len(f) != 1 || !strings.HasPrefix(f[0].Snippet, "前 链接字 粗 新版正文") || f[0].Title != "新标题" || len([]rune(f[0].Snippet)) != 301 ||
		!strings.HasPrefix(f[0].Path, "nav-") || f[0].URL != env.k1.AccessSettings.BaseURL+"/node/"+id {
		t.Fatalf("found in the new index: %+v", f)
	}

	// in parts: together the whole document, and not across two versions
	var text, first string
	cursor := ""
	for i := 0; ; i++ {
		args := map[string]any{"id": id, "max_chars": 200, "cursor": cursor}
		part := got[usecase.MCPReaderReadResp](env, env.tool("jia", "read_doc", args))
		text += part.Content
		if n := len([]rune(part.Content)); n > 200 || i > 5 {
			t.Fatalf("part %d has %d characters", i, n)
		}
		if first == "" {
			first = part.NextCursor
		}
		if cursor = part.NextCursor; cursor == "" {
			break
		}
	}
	if text != long {
		t.Fatalf("the parts make %q", text)
	}
	raw, err := base64.RawURLEncoding.DecodeString(first)
	env.must(err)
	for _, offset := range []string{"-1", "99999"} {
		bad := base64.RawURLEncoding.EncodeToString([]byte(strings.Replace(string(raw), `"o":200`, `"o":`+offset, 1)))
		if r := env.tool("jia", "read_doc", map[string]any{"id": id, "cursor": bad}); bad == first || !r.refused || !strings.Contains(r.text, "从头读") {
			t.Errorf("offset %s: %s", offset, r.text)
		}
	}
	edit("新标题", "又改了，"+long)
	publish()
	if r := env.tool("jia", "read_doc", map[string]any{"id": id, "cursor": first}); !r.refused || strings.Contains(r.text, "新版") {
		t.Fatalf("next part of the version before: %s", r.text)
	}
	for _, bad := range []string{"x", "eyJ0IjoiIiwibyI6LTF9", "-1"} {
		if r := env.tool("jia", "read_doc", map[string]any{"id": id, "cursor": bad}); !r.refused {
			t.Errorf("cursor %q: %s", bad, r.text)
		}
		if r := env.tool("jia", "list_docs", map[string]any{"cursor": bad}); !r.refused {
			t.Errorf("list cursor %q: %s", bad, r.text)
		}
	}
}

// TestIntegrationReaderMCPPages: more than 50 entries come in pages, in the
// order of the site.
func TestIntegrationReaderMCPPages(t *testing.T) {
	env := newReaderMCP(t)
	folder := env.put(domain.NodeTypeFolder, "", "很多", "", perms(pOpen, pOpen, pOpen))
	var want []string
	for i := range 103 {
		id := env.put(domain.NodeTypeDocument, folder, fmt.Sprint(i), "x", perms(pOpen, pOpen, pOpen))
		env.must(env.db.Model(&domain.Node{}).Where("id = ?", id).Update("position", 1000-i).Error)
		want = append([]string{id}, want...)
	}
	var ids []string
	var sizes []int
	cursor := ""
	for {
		p := got[usecase.MCPReaderListResp](env, env.tool("jia", "list_docs", map[string]any{"parent_id": folder, "cursor": cursor}))
		sizes = append(sizes, len(p.Items))
		for _, it := range p.Items {
			ids = append(ids, it.ID)
		}
		if cursor = p.NextCursor; cursor == "" {
			break
		}
	}
	if !slices.Equal(sizes, []int{50, 50, 3}) || !slices.Equal(ids, want) {
		t.Fatalf("pages of %v: %v", sizes, ids)
	}
}

// TestIntegrationReaderMCPAtOnce: permissions, groups, the release, keys and
// the switch count from the next request on.
func TestIntegrationReaderMCPAtOnce(t *testing.T) {
	env := newReaderMCP(t)
	// shows: what jia gets of a document from each tool
	shows := func(label string) string {
		t.Helper()
		id := env.node[label]
		env.rag.retrieveOnly(id)
		var out []string
		if _, ok := env.tree("jia")[id]; ok {
			out = append(out, "listed")
		}
		if !env.read("jia", id).refused {
			out = append(out, "read")
		}
		if len(env.search("jia", "x")) > 0 {
			out = append(out, "found")
		}
		return strings.Join(out, " ")
	}
	want := func(what, label, want string) {
		t.Helper()
		if s := shows(label); s != want {
			t.Errorf("%s: %s is %q, want %q", what, label, s, want)
		}
	}
	const all = "listed read found"
	want("at first", "D", all)
	env.allow(env.node["D"], perms(pOpen, pOpen, pClosed))
	want("closed to AI", "D", "listed")
	env.allow(env.node["D"], perms(pOpen, pClosed, pOpen))
	want("may not be opened", "D", "listed")
	env.allow(env.node["D"], perms(pClosed, pClosed, pClosed))
	want("closed", "D", "")
	env.allow(env.node["D"], perms(pOpen, pOpen, pOpen))
	want("open again", "D", all)

	want("in the group", "BE", all)
	env.groupOf("be", "both")
	want("out of the group", "BE", "")
	env.groupOf("be", "jia", "both")
	want("in the group again", "BE", all)

	want("published", "FD", all)
	env.must(env.db.Where("node_id = ?", env.node["FD"]).Delete(&domain.KBReleaseNodeRelease{}).Error)
	want("not published any more", "FD", "")
	env.must(env.db.Where("id = ?", env.node["D"]).Delete(&domain.Node{}).Error)
	want("deleted", "D", "")

	status := func(what, who string, want int) {
		t.Helper()
		if r := env.toolAt(env.e, env.k1, env.key[who], "list_docs", nil); r.status != want {
			t.Errorf("%s: %d %s, want %d", what, r.status, r.raw, want)
		}
	}
	status("before", "wu", 200)
	env.on(env.k1, false)
	status("switched off", "wu", 403)
	env.on(env.k1, true)
	status("switched on again", "wu", 200)
	env.access(env.k1, func(s *domain.AccessSettings) { s.IsForbidden = true })
	status("site closed", "wu", 403)
	env.access(env.k1, func(s *domain.AccessSettings) { s.IsForbidden = false })
	keyIs := func(who, column string, v any) {
		t.Helper()
		env.must(env.db.Model(&domain.MCPReaderToken{}).Where("kb_id = ? AND auth_id = ?", env.k1.ID, env.auth[who]).Update(column, v).Error)
	}
	keyIs("wu", "expires_at", time.Now().Add(-time.Second))
	status("expired", "wu", 401)
	keyIs("wu", "expires_at", time.Now().Add(time.Hour))
	status("valid again", "wu", 200)
	keys := env.keys(env.k1, "wu").Keys
	if r := env.send("POST", readerKeyPath+"/revoke", env.k1, "wu", `{"id":"`+keys[0].ID+`"}`); !r.Success {
		t.Fatalf("revoke: %s", r.raw)
	}
	status("revoked", "wu", 401)
	status("before", "yi", 200)
	env.must(env.uc.RevokeAll(env.ctx, env.k1.ID, "adm"))
	status("all revoked", "yi", 401)
	if r := env.toolAt(env.e, env.k2, env.key["jia2"], "list_docs", nil); r.status != 200 {
		t.Errorf("key of another knowledge base: %d %s", r.status, r.raw)
	}
}

// audited returns the audit rows of K1 and K2 since the last call, oldest
// first, as "who tool result reason node".
func (env *readerMCP) audited() (short []string, all string) {
	env.t.Helper()
	var rows []domain.MCPAuditLog
	kbs := []string{env.k1.ID, env.k2.ID}
	env.must(env.db.Where("kb_id IN ?", kbs).Order("id").Find(&rows).Error)
	env.must(env.db.Where("kb_id IN ?", kbs).Delete(&domain.MCPAuditLog{}).Error)
	for _, r := range rows {
		short = append(short, strings.TrimSpace(strings.Join([]string{r.UserID, r.Tool, string(r.Result), r.Reason, r.NodeID}, " ")))
	}
	b, err := json.Marshal(rows)
	env.must(err)
	return short, string(b)
}

// TestIntegrationReaderMCPDoor: which requests get in, what the others are
// told and what is recorded of them.
func TestIntegrationReaderMCPDoor(t *testing.T) {
	env := newReaderMCP(t)
	list := toolCall("list_docs", nil)
	host := env.k1.AccessSettings.Hosts[0]
	jia := env.key["jia"]
	env.access(env.k2, func(s *domain.AccessSettings) { s.Hosts = append(s.Hosts, "*.wild.example.com") })
	env.audited()
	actor := "auth:" + fmt.Sprint(env.auth["jia"])
	var refused string // the answer to a key that is not accepted
	for _, c := range []struct {
		name    string
		kb      *domain.KnowledgeBase
		key     string
		header  []string
		status  int
		audited string
	}{
		{"own site", env.k1, jia, nil, 200, actor + " list_docs success"},
		{"with a port, in capitals", env.k1, jia, []string{"Host", strings.ToUpper(host) + ":8443"}, 200, actor + " list_docs success"},
		{"no such key", env.k1, "pwread_" + strings.Repeat("A", 43), nil, 401, ""},
		{"too long", env.k1, jia + "x", nil, 401, ""},
		{"too short", env.k1, jia[:49], nil, 401, ""},
		{"another knowledge base's site", env.k2, jia, nil, 401, actor + " request refused other_kb"},
		{"another host", env.k1, jia, []string{"Host", env.k2.AccessSettings.Hosts[0]}, 401, ""}, // recorded once a minute
		{"another host, forwarded", env.k1, jia, []string{"Host", "other.example.com", "X-Forwarded-Host", host}, 401, ""},
		{"another X-KB-ID", env.k1, jia, []string{"X-KB-ID", env.k2.ID}, 401, ""},
		{"no X-KB-ID", env.k1, jia, []string{"X-KB-ID", ""}, 401, ""},
		{"wildcard host", env.k2, env.key["jia2"], []string{"Host", "a.wild.example.com"}, 200, "auth:" + fmt.Sprint(env.auth["jia2"]) + " list_docs success"},
		{"below the wildcard", env.k2, env.key["jia2"], []string{"Host", "a.b.wild.example.com"}, 401, "auth:" + fmt.Sprint(env.auth["jia2"]) + " request refused other_kb"},
		{"no key", env.k1, "", []string{"Authorization", ""}, 401, ""},
		{"a maintainer's key", env.k1, "pwmcp_" + strings.Repeat("A", 43), nil, 401, ""},
		{"a page of the site", env.k1, jia, []string{"Origin", "https://" + host}, 403, ""},
		{"a sandboxed page", env.k1, jia, []string{"Origin", "null"}, 403, ""},
	} {
		rec := env.post(env.e, c.kb, c.key, list, c.header...)
		if rec.Code != c.status {
			t.Errorf("%s: %d %s, want %d", c.name, rec.Code, rec.Body, c.status)
		}
		if a, _ := env.audited(); strings.Join(a, "\n") != c.audited {
			t.Errorf("%s: audited %q, want %q", c.name, a, c.audited)
		}
		if c.status == 401 && strings.HasPrefix(c.key, "pwread_") {
			if refused == "" {
				refused = rec.Body.String()
			}
			if rec.Body.String() != refused {
				t.Errorf("%s: told %s, others %s", c.name, rec.Body, refused)
			}
		}
	}

	// what cannot be a key is not looked up
	for key, lookups := range map[string]int{jia + "x": 0, jia[:49]: 0, "pwmcp_" + jia[7:]: 0, jia: 1} {
		before := len(env.logged.String())
		env.post(env.e, env.k1, key, list)
		if n := strings.Count(env.logged.String()[before:], "mcp_reader_tokens AS t"); n != lookups {
			t.Errorf("a key of %d characters was looked up %d times", len(key), n)
		}
	}

	for _, method := range []string{http.MethodGet, http.MethodDelete, http.MethodPut, http.MethodOptions} {
		req := httptest.NewRequest(method, mcphandler.ReaderPath, nil)
		req.Header.Set("Authorization", "Bearer "+jia)
		rec := httptest.NewRecorder()
		env.e.ServeHTTP(rec, req)
		if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != http.MethodPost {
			t.Errorf("%s: %d %s", method, rec.Code, rec.Body)
		}
	}
	if rec := env.post(env.e, env.k1, jia, toolCall("search_docs", map[string]any{"query": strings.Repeat("x", 64<<10)})); rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("large body: %d %s", rec.Code, rec.Body)
	}

	// what an AI tool sends first
	rec := env.post(env.e, env.k1, jia, `{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"it","version":"1"}}}`)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"protocolVersion":"2025-06-18"`) || rec.Header().Get("Mcp-Session-Id") != "" {
		t.Errorf("initialize: %d %s", rec.Code, rec.Body)
	}
	var tools struct {
		Result struct {
			Tools []struct {
				Name        string `json:"name"`
				Annotations struct {
					ReadOnlyHint bool `json:"readOnlyHint"`
				} `json:"annotations"`
			} `json:"tools"`
		} `json:"result"`
	}
	env.must(json.Unmarshal(env.post(env.e, env.k1, jia, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`).Body.Bytes(), &tools))
	var names []string
	for _, tool := range tools.Result.Tools {
		names = append(names, tool.Name)
		if !tool.Annotations.ReadOnlyHint {
			t.Errorf("%s is not marked as read-only", tool.Name)
		}
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"list_docs", "read_doc", "search_docs"}) {
		t.Errorf("tools %v", names)
	}

	// what is recorded of the other refusals
	env.mr.FlushAll()
	env.audited()
	env.on(env.k1, false)
	env.post(env.e, env.k1, jia, list)
	env.on(env.k1, true)
	env.must(env.db.Model(&domain.MCPReaderToken{}).Where("auth_id = ?", env.auth["jia"]).Update("expires_at", time.Now().Add(-time.Hour)).Error)
	env.post(env.e, env.k1, jia, list)
	env.must(env.uc.RevokeAll(env.ctx, env.k1.ID, "adm"))
	env.post(env.e, env.k1, jia, list)
	env.post(env.e, env.k1, jia, list)
	if a, _ := env.audited(); !slices.Equal(a, []string{actor + " request refused service_off", actor + " request refused token_expired", actor + " request refused token_revoked"}) {
		t.Errorf("audited %q", a)
	}

	// MCP_READER_ENABLED=false
	off := echo.New()
	logs := env.logger
	mcphandler.NewReaderHandler(off, &config.Config{}, env.uc, env.wecom, nil, env.audit, env.rdb, logs)
	if rec := env.post(off, env.k1, jia, list); rec.Code != http.StatusNotFound {
		t.Errorf("service off: %d %s", rec.Code, rec.Body)
	}

	// the check itself fails: refused, but not as a bad key
	closed := newAccessDB(t)
	sqlDB, err := closed.DB.DB()
	env.must(err)
	env.must(sqlDB.Close())
	cfg := &config.Config{}
	cfg.MCP.ReaderEnabled = true
	down := echo.New()
	mcphandler.NewReaderHandler(down, cfg, usecase.NewMCPReaderUsecase(pgrepo.NewMCPReaderRepo(closed, logs), pgrepo.NewKnowledgeBaseRepository(closed, env.cfg, logs, env.rag), cfg, logs),
		env.wecom, nil, env.audit, env.rdb, logs)
	rec = env.post(down, env.k1, env.key["yi"], list)
	if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), "编号") {
		t.Errorf("database fails: %d %s", rec.Code, rec.Body)
	}
}

// TestIntegrationReaderMCPLimits: requests and searches per person whatever the
// key, searches per knowledge base, wrong keys per address, requests at the
// same time; without Redis reading goes on.
func TestIntegrationReaderMCPLimits(t *testing.T) {
	env := newReaderMCP(t)
	env.rag.retrieveOnly(uuid.NewString())
	second := env.newKey(env.k1, "jia").Token
	// inOneMinute repeats f when the minute changed under it: the limits count
	// calendar minutes
	inOneMinute := func(f func()) {
		for {
			env.mr.FlushAll()
			if left := 60 - time.Now().Second(); left < 15 {
				time.Sleep(time.Duration(left) * time.Second)
			}
			minute := time.Now().Unix() / 60
			f()
			if time.Now().Unix()/60 == minute {
				return
			}
		}
	}
	// allowed: how many of n calls went through
	allowed := func(n int, key func(i int) string, tool string, args map[string]any) (ok int, last toolAnswer) {
		for i := range n {
			last = env.toolAt(env.e, env.k1, key(i), tool, args)
			if last.status == 200 && !last.refused {
				ok++
			}
		}
		return ok, last
	}
	either := func(i int) string { return []string{env.key["jia"], second}[i%2] }
	var calls, searches, kb int
	var overCalls, overSearches toolAnswer
	inOneMinute(func() {
		calls, overCalls = allowed(62, either, "list_docs", map[string]any{"cursor": "0"})
	})
	inOneMinute(func() {
		searches, overSearches = allowed(22, either, "search_docs", map[string]any{"query": "x"})
	})
	if calls != 60 || !overCalls.refused || !strings.Contains(overCalls.text, "秒后再试") {
		t.Errorf("%d calls in a minute, then %d %s", calls, overCalls.status, overCalls.raw)
	}
	if searches != 20 || !overSearches.refused || !strings.Contains(overSearches.text, "秒后再试") {
		t.Errorf("%d searches in a minute, then %s", searches, overSearches.raw)
	}
	inOneMinute(func() {
		env.must(env.rdb.Set(env.ctx, fmt.Sprintf("mcp_read:kb_search:%s:%d", env.k1.ID, time.Now().Unix()/60), 119, time.Minute).Err())
		kb, _ = allowed(3, func(int) string { return env.key["yi"] }, "search_docs", map[string]any{"query": "x"})
	})
	if kb != 1 {
		t.Errorf("%d searches past 119 of the knowledge base", kb)
	}

	var codes []int
	inOneMinute(func() {
		codes = nil
		for range 32 {
			codes = append(codes, env.post(env.e, env.k1, "pwread_"+strings.Repeat("B", 43), "{}").Code)
		}
		codes = append(codes, env.post(env.e, env.k1, env.key["jia"], toolCall("list_docs", nil)).Code) // a good key from there
	})
	if codes[29] != 401 || codes[30] != 429 || codes[31] != 429 || codes[32] != 200 {
		t.Errorf("wrong keys: %v", codes)
	}

	// two at a time for a person; another person is not held up
	hold, inside := make(chan struct{}), make(chan struct{}, 8)
	env.h.SetTestHooks(200*time.Millisecond, func() {
		inside <- struct{}{}
		<-hold
	})
	var wg sync.WaitGroup
	start := func(who string) *toolAnswer {
		r := &toolAnswer{}
		wg.Add(1)
		go func() {
			defer wg.Done()
			*r = env.toolAt(env.e, env.k1, env.key[who], "list_docs", nil)
		}()
		return r
	}
	a, b := start("jia"), start("jia")
	<-inside
	<-inside
	third := env.toolAt(env.e, env.k1, second, "list_docs", nil)
	other := start("yi")
	<-inside
	close(hold)
	wg.Wait()
	env.h.SetTestHooks(2*time.Second, nil)
	if third.status != http.StatusServiceUnavailable || a.status != 200 || b.status != 200 || other.status != 200 {
		t.Errorf("at the same time: %d %d, then %d; another reader %d", a.status, b.status, third.status, other.status)
	}
	if r := env.toolAt(env.e, env.k1, second, "list_docs", nil); r.status != 200 {
		t.Errorf("afterwards: %d %s", r.status, r.raw)
	}

	env.mr.SetError("LOADING")
	defer env.mr.SetError("")
	for tool, args := range map[string]map[string]any{"list_docs": nil, "search_docs": {"query": "x"}, "read_doc": {"id": env.node["D"]}} {
		if r := env.toolAt(env.e, env.k1, env.key["jia"], tool, args); r.status != 200 || r.refused {
			t.Errorf("%s without Redis: %d %s", tool, r.status, r.raw)
		}
	}
	if rec := env.post(env.e, env.k1, "pwread_"+strings.Repeat("B", 43), "{}"); rec.Code != 401 {
		t.Errorf("wrong key without Redis: %d", rec.Code)
	}
}

// TestIntegrationReaderMCPWecom: a member who left or was disabled is refused
// within 10 minutes. Without WeCom a member checked in the last hour goes on;
// later, or after a restart, nobody is let in.
func TestIntegrationReaderMCPWecom(t *testing.T) {
	env := newReaderMCP(t)
	status := func(what string, e *echo.Echo, who string, want int) {
		t.Helper()
		if r := env.toolAt(e, env.k1, env.key[who], "list_docs", nil); r.status != want {
			t.Errorf("%s: %d %s, want %d", what, r.status, r.raw, want)
		}
	}
	for _, m := range []string{"jia", "yi", "wu"} {
		status("active", env.e, m, 200)
	}
	env.audited()
	env.corp.Update(func(c *wecomtest.Corp) {
		c.Members["yi"].Status = 2
		delete(c.Members, "wu")
	})
	env.clock.Advance(10*time.Minute + time.Second)
	status("disabled", env.e, "yi", 403)
	status("deleted", env.e, "wu", 403)
	if a, _ := env.audited(); len(a) != 2 || !strings.HasSuffix(a[0], " request refused account_inactive") {
		t.Errorf("audited %q", a)
	}
	status("still active", env.e, "jia", 200)

	env.corp.Update(func(c *wecomtest.Corp) { c.Fail = func(string, url.Values) int { return -1 } })
	env.clock.Advance(59 * time.Minute)
	status("WeCom down for 59 minutes", env.e, "jia", 200)
	status("disabled, WeCom down", env.e, "yi", 503)
	status("never checked, WeCom down", env.e, "both", 503)
	env.clock.Advance(2 * time.Minute)
	status("WeCom down for 61 minutes", env.e, "jia", 503)
	// the site itself goes on for a day
	if rec := env.do(http.MethodGet, "/share/v1/node/list", env.k1.ID, "jia", ""); !decode(t, rec.Body.String()).Success {
		t.Errorf("the site after 61 minutes: %s", rec.Body)
	}
	env.corp.Update(func(c *wecomtest.Corp) { c.Fail = nil })
	env.clock.Advance(time.Minute) // failures are remembered for 45 seconds
	status("WeCom back", env.e, "jia", 200)
}

// failingSearch fails and, like some services, repeats what it was asked.
type failingSearch struct{ rag.RAGService }

func (failingSearch) QueryRecords(_ context.Context, req *rag.QueryRecordsRequest) (string, []*domain.NodeContentChunk, error) {
	if strings.HasPrefix(req.Query, "panic") {
		panic("retrieval of " + req.Query)
	}
	body, _ := json.Marshal(req.Query)
	return "", nil, fmt.Errorf("API error (status 400): bad request: %s", body)
}

// duringSearch does something between the retrieval and the answer.
type duringSearch struct {
	rag.RAGService
	do func()
}

func (s duringSearch) QueryRecords(ctx context.Context, req *rag.QueryRecordsRequest) (string, []*domain.NodeContentChunk, error) {
	query, chunks, err := s.RAGService.QueryRecords(ctx, req)
	s.do()
	return query, chunks, err
}

// TestIntegrationReaderMCPAccessDuringSearch: what is closed to the reader
// while a search runs is not in its answer.
func TestIntegrationReaderMCPAccessDuringSearch(t *testing.T) {
	env := newReaderMCP(t)
	doc := env.put(domain.NodeTypeDocument, "", "组内文档", "只给一个组看", perms(pPartial, pPartial, pPartial), "be")
	closed := env.put(domain.NodeTypeDocument, "", "不给 AI 用", "只在网页上看", perms(pOpen, pOpen, pOpen))
	do := func() {}
	e := env.again(env.chatWith(duringSearch{env.rag, func() { do() }}), env.wecom)
	search := func() string {
		env.mr.FlushAll()
		return env.toolAt(e, env.k1, env.key["jia"], "search_docs", map[string]any{"query": "看", "limit": 10}).text
	}
	if s := search(); !strings.Contains(s, doc) || !strings.Contains(s, closed) {
		t.Fatalf("setup: %s", s)
	}
	do = func() {
		env.groupOf("be", "both")
		env.allow(closed, perms(pOpen, pOpen, pClosed))
	}
	if s := search(); strings.Contains(s, doc) || strings.Contains(s, closed) || !strings.Contains(s, `"items"`) {
		t.Errorf("found after it was closed: %s", s)
	}
}

// TestIntegrationReaderMCPContent: a document keeps its meaning, what Markdown
// cannot say is named, and one that is too complex is not converted.
func TestIntegrationReaderMCPContent(t *testing.T) {
	env := newReaderMCP(t)
	all := perms(pOpen, pOpen, pOpen)
	id := env.put(domain.NodeTypeDocument, "", "额度", `<p>容量 10<sup>6</sup> 次；额度 <s>1000 元</s> 2000 元 <span style="color: rgb(255, 0, 0);">不含税</span></p>`+
		`<table><tbody><tr><th><p>费用</p></th><th><p>可报销</p></th><th><p>备注</p></th></tr><tr><td><p>酒水</p></td><td><p></p></td><td><ul><li><p>甲</p></li><li><p>乙</p></li></ul></td></tr></tbody></table>`, all)
	const want = "容量 10<sup>6</sup> 次；额度 ~~1000 元~~ 2000 元 不含税\n\n| 费用 | 可报销 | 备注 |\n| --- | --- | --- |\n| 酒水 |  | - 甲<br>- 乙 |"
	text, cursor := "", ""
	for { // in parts
		part := got[usecase.MCPReaderReadResp](env, env.tool("jia", "read_doc", map[string]any{"id": id, "cursor": cursor, "max_chars": 7}))
		if !strings.Contains(part.LossNote, "文字颜色") {
			t.Fatalf("no note: %+v", part)
		}
		text += part.Content
		if cursor = part.NextCursor; cursor == "" {
			break
		}
	}
	if text != want {
		t.Errorf("read:\n%s\nwant:\n%s", text, want)
	}
	id = env.put(domain.NodeTypeDocument, "", "表格", `<table><tbody><tr><td colspan="3000" rowspan="3000"><p>x</p></td></tr></tbody></table>`, all)
	start := time.Now()
	if r := env.read("jia", id); !r.refused || !strings.Contains(r.text, "请在网页上查看") || !strings.Contains(r.text, "/node/"+id) || time.Since(start) > 2*time.Second {
		t.Errorf("a complex document: %s", r.text)
	}
}

// TestIntegrationReaderMCPSecrets: keys, what was searched for, titles and
// texts are not in the logs, in the audit log, in Redis or in error reports.
// Failing retrieval is reported under a number that is in the log.
func TestIntegrationReaderMCPSecrets(t *testing.T) {
	var env *readerMCP
	{ // everything the usecases log, too
		all, old := &lockedBuffer{}, slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(all, &slog.HandlerOptions{Level: slog.LevelDebug})))
		t.Cleanup(func() { slog.SetDefault(old) })
		env = newReaderMCP(t)
		defer func() {
			if strings.Contains(all.String(), "机密词") {
				t.Errorf("the usecases log what was searched for: %s", all)
			}
		}()
	}
	var reports []*sentry.Event
	client, err := sentry.NewClient(sentry.ClientOptions{Dsn: "https://k@sentry.example.com/1", BeforeSend: func(e *sentry.Event, _ *sentry.EventHint) *sentry.Event {
		reports = append(reports, e)
		return nil
	}})
	env.must(err)
	hub := sentry.CurrentHub()
	old := hub.Client()
	hub.BindClient(client)
	t.Cleanup(func() { hub.BindClient(old) })

	broken := echo.New()
	broken.Use(func(next echo.HandlerFunc) echo.HandlerFunc { // recovers after Sentry, like the api
		return func(c echo.Context) (err error) {
			defer func() { _ = recover() }()
			return next(c)
		}
	}, sentryecho.New(sentryecho.Options{Repanic: true}))
	env.serve(broken, env.chatWith(failingSearch{env.rag}), env.wecom)
	// a panic outside the tools, which is what gets reported
	env.h.SetTestHooks(time.Second, func() {
		if strings.Contains(env.logged.String(), "now panic") {
			panic("outside the tools")
		}
	})

	key := env.key["jia"]
	const word = "机密词"
	env.audited()
	if r := env.tool("jia", "search_docs", map[string]any{"query": word}); r.refused || !strings.Contains(r.text, mk(env.tag, "D", "title")) {
		t.Fatalf("search: %s", r.text)
	}
	env.read("jia", env.node["D"])
	env.read("jia", env.node["C"])
	env.read("jia", word)
	env.tree("jia")
	env.toolAt(env.e, env.k1, key, "read_doc", map[string]any{"id": []string{word}})
	for _, q := range []string{word, "panic " + word} {
		r := env.toolAt(broken, env.k1, key, "search_docs", map[string]any{"query": q})
		id := between(r.text, "编号 ", "）")
		if !r.refused || strings.Contains(r.text, word) || len(id) != 8 || !strings.Contains(env.logged.String(), "error_id="+id) {
			t.Errorf("retrieval fails: %s", r.raw)
		}
	}
	// also when the service writes it another way
	env.toolAt(broken, env.k1, key, "search_docs", map[string]any{"query": `离职 "补偿"`})
	if s := env.logged.String(); !strings.Contains(s, "search: get records from raglite failed, status 400") || strings.Contains(s, "补偿") || strings.Contains(s, "bad request") {
		t.Errorf("the log of a failed retrieval: %s", s)
	}
	rows, audit := env.audited()
	if len(rows) < 6 || !strings.Contains(strings.Join(rows, "\n"), "search_docs error server_error") {
		t.Errorf("audited %q", rows)
	}
	if !strings.Contains(strings.Join(rows, "\n"), "read_doc refused not_found "+env.node["C"]) {
		t.Errorf("a hidden document is not named in the audit log: %q", rows)
	}

	_, _ = env.logged.Write([]byte("now panic"))
	env.post(broken, env.k1, key, toolCall("search_docs", map[string]any{"query": word}), "Cookie", "sid=cookie-value")
	if len(reports) != 1 {
		t.Fatalf("%d error reports", len(reports))
	}
	report, err := json.Marshal(reports[0])
	env.must(err)
	if !strings.Contains(string(report), "outside the tools") {
		t.Fatalf("report: %s", report)
	}

	places := map[string]string{"logs": env.logged.String(), "audit log": audit, "error report": string(report)}
	for _, name := range env.mr.Keys() {
		v, _ := env.mr.Get(name)
		places["Redis "+name] = name + v
	}
	for where, text := range places {
		for _, s := range []string{word, key[15:], "cookie-value", mk(env.tag, "D", "title"), mk(env.tag, "D", "content"), mk(env.tag, "C", "title")} {
			if strings.Contains(text, s) {
				t.Errorf("%s: holds %q", where, s)
			}
		}
	}
}

func between(s, a, b string) string {
	_, s, _ = strings.Cut(s, a)
	s, _, _ = strings.Cut(s, b)
	return s
}

// TestIntegrationReaderMCPReadOnly: READONLY does not keep readers from
// reading. When a key was used is written at most once a minute.
func TestIntegrationReaderMCPReadOnly(t *testing.T) {
	env := newReaderMCP(t)
	t.Setenv("READONLY", "1")
	if env.read("jia", env.node["D"]).refused || len(env.tree("jia")) == 0 || len(env.search("jia", "x")) == 0 {
		t.Error("refused while read-only")
	}
	used := func() *time.Time {
		var k domain.MCPReaderToken
		env.must(env.db.Where("kb_id = ? AND auth_id = ?", env.k1.ID, env.auth["jia"]).First(&k).Error)
		if k.LastUsedAt != nil && (k.LastUsedIP == nil || *k.LastUsedIP != "203.0.113.7") {
			t.Errorf("used from another address")
		}
		return k.LastUsedAt
	}
	set := func(at time.Time) {
		env.must(env.db.Model(&domain.MCPReaderToken{}).Where("auth_id = ?", env.auth["jia"]).Update("last_used_at", at).Error)
	}
	if at := used(); at == nil || time.Since(*at) > time.Minute {
		t.Fatalf("last used %v", at)
	}
	recent := time.Now().Add(-50 * time.Second).Truncate(time.Second)
	set(recent)
	before := len(env.logged.String())
	env.read("jia", env.node["D"])
	if s := env.logged.String()[before:]; !strings.Contains(s, "mcp_reader_tokens") || strings.Contains(s, "UPDATE") {
		t.Errorf("statements within the minute: %s", s)
	}
	if at := used(); !at.Equal(recent) {
		t.Errorf("written again within the minute: %v", at)
	}
	// two requests at the same time: the second one read the key before the
	// first one wrote
	env.uc.Touch(env.ctx, &domain.MCPReaderToken{ID: env.keys(env.k1, "jia").Keys[0].ID}, "198.51.100.1")
	if at := used(); !at.Equal(recent) {
		t.Errorf("written twice: %v", at)
	}
	set(recent.Add(-20 * time.Second))
	env.read("jia", env.node["D"])
	if at := used(); time.Since(*at) > 30*time.Second {
		t.Errorf("not written after a minute: %v", at)
	}
}

// TestIntegrationReaderMCPBuiltinSearch: with the built-in retrieval, found
// documents have the kind of match of the site and a part of the text.
func TestIntegrationReaderMCPBuiltinSearch(t *testing.T) {
	env := newReaderMCP(t)
	r := env.builtin(env.k1)
	open := env.document(env.k1, "报销流程", "差旅报销需要先提交申请单。", perms(pOpen, pOpen, pOpen), false)
	closed := env.document(env.k1, "报销标准", "差旅报销的内部标准。", perms(pOpen, pOpen, pClosed), false)
	env.index(r, env.k1, open)
	env.index(r, env.k1, closed)
	complex := env.document(env.k1, "补贴标准", strings.Repeat("<ul><li>", 300)+"<p>高温补贴每月发放。</p>"+strings.Repeat("</li></ul>", 300), perms(pOpen, pOpen, pOpen), false)
	env.index(r, env.k1, complex) // by its text
	chat := env.chatWith(r)
	e := env.again(chat, env.wecom)
	resp, err := chat.Search(env.ctx, &domain.ChatSearchReq{KBID: env.k1.ID, Message: "差旅报销", AuthUserID: env.auth["jia"]})
	env.must(err)
	found := got[usecase.MCPReaderSearchResp](env, env.toolAt(e, env.k1, env.key["jia"], "search_docs", map[string]any{"query": "差旅报销"})).Items
	if len(resp.NodeResult) != 2 || len(found) != 2 || found[0].ID != open || found[0].Match != resp.NodeResult[0].Match || found[0].Match == "" || !strings.Contains(found[0].Snippet, "提交申请单") {
		t.Fatalf("found %+v, on the site %+v", found, resp.NodeResult)
	}
	found = got[usecase.MCPReaderSearchResp](env, env.toolAt(e, env.k1, env.key["jia"], "search_docs", map[string]any{"query": "高温补贴"})).Items
	if len(found) == 0 || found[0].ID != complex || !strings.Contains(found[0].Snippet, "每月发放") {
		t.Errorf("a complex document: found %+v", found)
	}
}
