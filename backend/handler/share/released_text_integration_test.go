//go:build integration

package share

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/samber/lo"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	pgrepo "github.com/chaitin/panda-wiki/repo/pg"
)

// readerPages is what a visitor of kb gets from every page and answer that
// shows text of its documents: page name -> response.
func (env *accessEnv) readerPages(kb *domain.KnowledgeBase, who string, uid uint, nodeIDs ...string) map[string]string {
	env.t.Helper()
	out := map[string]string{}
	get := func(name, target, who string) {
		rec := env.do(http.MethodGet, target, kb.ID, who, "")
		if rec.Code != http.StatusOK {
			env.t.Fatalf("%s: %d %s", name, rec.Code, rec.Body.String())
		}
		out[name] = rec.Body.String()
	}
	get("catalog", "/share/v1/node/list", who)
	get("navs", "/share/v1/nav/list", who)
	get("home page", "/share/v1/app/web/info", who)
	get("widget", "/share/v1/app/widget/info", "")
	get("sitemap", "/sitemap.xml", "")
	for _, id := range nodeIDs {
		get("page "+id, "/share/v1/node/detail?id="+id, who)
		get("raw page "+id, "/share/v1/node/detail?format=raw&id="+id, who)
	}
	asJSON := func(v any, err error) string {
		env.must(err)
		b, err := json.Marshal(v)
		env.must(err)
		return string(b)
	}
	out["search"] = asJSON(env.chatUC.Search(env.ctx, &domain.ChatSearchReq{KBID: kb.ID, Message: "q", AuthUserID: uid}))
	out["widget search"] = asJSON(env.chatUC.WidgetSearch(env.ctx, &domain.ChatSearchReq{KBID: kb.ID, Message: "q"}))
	for name, app := range map[string]domain.AppType{"answer": domain.AppTypeWeb, "bot answer": domain.AppTypeWechatServiceBot} {
		req := &domain.ChatRequest{KBID: kb.ID, AppType: app, Message: "q", RemoteIP: "203.0.113.7"}
		req.Info.UserInfo.AuthUserID = uid
		if app != domain.AppTypeWeb {
			req.ConversationID = uuid.NewString() // this channel brings its own id
		}
		events := env.chat(req)
		if eventOf(events, "error") != "" {
			env.t.Fatalf("%s: %s", name, eventsJSON(events))
		}
		out[name] = eventsJSON(events)
		out[name+", prompt"] = env.llm.last()
	}
	return out
}

// catalogItems is the catalog of kb by document id.
func (env *accessEnv) catalogItems(kb *domain.KnowledgeBase, who string) map[string]domain.ShareNodeListItemResp {
	env.t.Helper()
	var resp struct {
		Data []struct {
			List []domain.ShareNodeListItemResp `json:"list"`
		} `json:"data"`
	}
	env.must(json.Unmarshal(env.do(http.MethodGet, "/share/v1/node/list", kb.ID, who, "").Body.Bytes(), &resp))
	items := map[string]domain.ShareNodeListItemResp{}
	for _, nav := range resp.Data {
		for _, item := range nav.List {
			items[item.ID] = item
		}
	}
	return items
}

// Title, icon, summary and body of a document are for visitors as they were
// published: what is saved, or generated, afterwards is only in the console
// until the next release. Publishing keeps the summary of every document,
// whether it is in that release for the first time, again, or not edited.
func TestIntegrationReleasedText(t *testing.T) {
	env := newAccessEnv(t)
	nodes := pgrepo.NewNodeRepository(env.db, env.logger)
	kbs := pgrepo.NewKnowledgeBaseRepository(env.db, &config.Config{}, env.logger, nil)
	publish := func(kb string, ids ...string) {
		t.Helper()
		_, err := kbs.PublishRelease(env.ctx, &domain.KBRelease{ID: uuid.NewString(), KBID: kb, Tag: "v", PublisherId: "u"}, nil, ids)
		env.must(err)
	}
	// edit saves a draft of all texts that visitors see
	const mark = "还没发布的"
	edit := func(kb, id string) {
		t.Helper()
		_, err := nodes.UpdateNodeContent(env.ctx, &domain.UpdateNodeReq{ID: id, KBID: kb, Name: lo.ToPtr(mark + "标题"), Content: lo.ToPtr(mark + "正文"),
			Emoji: lo.ToPtr(mark + "图标"), Summary: lo.ToPtr(mark + "摘要"), ContentType: lo.ToPtr(domain.ContentTypeMD)}, "u")
		env.must(err)
	}

	jia := env.login("jia", env.k1.ID, env.auth["jia"])
	for _, site := range []struct {
		kb     *domain.KnowledgeBase
		who    string
		uid    uint
		folder string
		docs   []string
	}{
		{kb: env.k1, who: jia, uid: env.auth["jia"], folder: "F", docs: []string{"D", "FD"}},
		{kb: env.k0, docs: []string{"D0"}},
	} {
		ids := lo.Map(site.docs, func(l string, _ int) string { return env.node[l] })
		pages := ids
		if site.folder != "" {
			pages = append([]string{env.node[site.folder]}, ids...)
		}
		for _, id := range pages {
			edit(site.kb.ID, id)
		}
		// a generated summary is saved by the consumer
		env.must(nodes.UpdateNodeSummary(env.ctx, site.kb.ID, ids[0], mark+"智能摘要", "k", "r"))

		seen := env.readerPages(site.kb, site.who, site.uid, pages...)
		for name, body := range seen {
			if i := strings.Index(body, mark); i >= 0 {
				t.Errorf("%s of %s shows a draft: ...%s", name, site.kb.Name, body[max(0, i-200):min(len(body), i+60)])
			}
		}
		for _, l := range site.docs {
			title, summary := mk(env.tag, l, "title"), mk(env.tag, l, "summary")
			env.assertHas("catalog", seen["catalog"], title, summary)
			env.assertHas("page", seen["page "+env.node[l]], title, summary)
			env.assertHas("raw page", seen["raw page "+env.node[l]], mk(env.tag, l, "content"))
			env.assertHas("search", seen["search"], title, summary)
			env.assertHas("answer", seen["answer"], title, summary)
		}
		if site.folder != "" {
			env.assertHas("folder page", seen["page "+env.node[site.folder]], mk(env.tag, "FD", "title"), mk(env.tag, "FD", "summary"))
		}
		for id, item := range env.catalogItems(site.kb, site.who) {
			if item.Emoji != item.Meta.Emoji || item.Meta.ContentType != "" {
				t.Errorf("catalog item %s has icon %q, meta %+v, want the published ones", id, item.Emoji, item.Meta)
			}
		}

		// the console has the drafts
		list, err := nodes.GetList(env.ctx, &domain.GetNodeListReq{KBID: site.kb.ID})
		env.must(err)
		inConsole := lo.KeyBy(list, func(n *domain.NodeListItemResp) string { return n.ID })
		for i, id := range ids {
			want := mark + "摘要"
			if i == 0 {
				want = mark + "智能摘要"
			}
			if n := inConsole[id]; n == nil || n.Summary != want || n.Name != mark+"标题" || n.Emoji != mark+"图标" {
				t.Errorf("console list, %s: %+v, want the draft", id, n)
			}
		}
		draft, err := nodes.GetByID(env.ctx, ids[0], site.kb.ID)
		env.must(err)
		if draft.Name != mark+"标题" || draft.Meta.Summary != mark+"智能摘要" || draft.Meta.Emoji != mark+"图标" {
			t.Errorf("console document: %q %+v", draft.Name, draft.Meta)
		}
	}

	// published: the new texts are there, documents that were not in this
	// release keep theirs
	kb, d, fd := env.k1, env.node["D"], env.node["FD"]
	publish(kb.ID, d)
	items := env.catalogItems(kb, jia)
	if got := items[d]; got.Name != mark+"标题" || got.Meta.Summary != mark+"智能摘要" || got.Emoji != mark+"图标" || got.Meta.ContentType != domain.ContentTypeMD {
		t.Errorf("catalog after the release: %+v", got)
	}
	if got, want := items[fd].Meta.Summary, mk(env.tag, "FD", "summary"); got != want {
		t.Errorf("not in the release: summary %q, want %q", got, want)
	}

	// only the summary is changed, then published
	_, err := nodes.UpdateNodeContent(env.ctx, &domain.UpdateNodeReq{ID: d, KBID: kb.ID, Summary: lo.ToPtr("只改了摘要")}, "u")
	env.must(err)
	if got := env.catalogItems(kb, jia)[d].Meta.Summary; got != mark+"智能摘要" {
		t.Errorf("only the summary changed, not released: %q", got)
	}
	publish(kb.ID, d)
	if got := env.catalogItems(kb, jia)[d].Meta.Summary; got != "只改了摘要" {
		t.Errorf("only the summary changed, released: %q", got)
	}

	// a document that is published once, and one whose version has no meta
	// (the column may be NULL)
	id, err := nodes.Create(env.ctx, &domain.CreateNodeReq{KBID: kb.ID, NavId: items[d].NavId, Type: domain.NodeTypeDocument, Name: "新文档", Content: "x", Summary: lo.ToPtr("第一次的摘要"), MaxNode: 1000}, "u")
	env.must(err)
	env.node["new"] = id // cleaned up with the environment
	publish(kb.ID, id)
	env.must(env.db.Exec("UPDATE node_releases SET meta = NULL WHERE node_id = ?", fd).Error)
	items = env.catalogItems(kb, jia)
	if got := items[id].Meta.Summary; got != "第一次的摘要" {
		t.Errorf("published once: summary %q", got)
	}
	if got, ok := items[fd]; !ok || got.Meta != (domain.NodeMeta{}) || got.Name != mk(env.tag, "FD", "title") {
		t.Errorf("version without meta: %+v", got)
	}

	// who may see the title only still gets no summary
	if got, ok := env.catalogItems(kb, env.login("ding", kb.ID, env.auth["ding"]))[env.node["V"]]; !ok || got.Permissions.Visitable != consts.NodeAccessPermPartial || got.Meta.Summary != "" {
		t.Errorf("title only: %+v", got)
	}
}
