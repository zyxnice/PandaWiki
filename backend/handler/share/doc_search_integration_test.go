//go:build integration

package share

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	pgrepo "github.com/chaitin/panda-wiki/repo/pg"
	"github.com/chaitin/panda-wiki/store/rag"
	"github.com/chaitin/panda-wiki/usecase"
)

// The document search of the front end ("仅搜索文档") from the usecase down
// to the database: what it lists, in which order, for whom.

// chatWith is env.chatUC with another retrieval service.
func (env *accessEnv) chatWith(r rag.RAGService) *usecase.ChatUsecase {
	env.t.Helper()
	db, logger := env.db, env.logger
	nodeRepo := pgrepo.NewNodeRepository(db, logger)
	convRepo := pgrepo.NewConversationRepository(db, logger)
	kbRepo := pgrepo.NewKnowledgeBaseRepository(db, env.cfg, logger, r)
	authRepo := pgrepo.NewAuthRepo(db, logger, env.rdb)
	modelRepo := pgrepo.NewModelRepository(db, logger)
	access := usecase.NewShareAccessUsecase(nodeRepo, authRepo, convRepo, logger)
	llm := usecase.NewLLMUsecase(env.cfg, r, convRepo, kbRepo, nodeRepo, modelRepo, pgrepo.NewPromptRepo(db, logger), logger)
	uc, err := usecase.NewChatUsecase(llm, kbRepo, env.convUC, nil, pgrepo.NewAppRepository(db, logger), env.words, nodeRepo, authRepo, logger, access)
	env.must(err)
	return uc
}

// answerRetrieval turns the document search into the retrieval for answers,
// which the search page used before.
type answerRetrieval struct{ rag.RAGService }

func (r answerRetrieval) QueryRecords(ctx context.Context, req *rag.QueryRecordsRequest) (string, []*domain.NodeContentChunk, error) {
	plain := *req
	plain.ListableDocs = nil
	return r.RAGService.QueryRecords(ctx, &plain)
}

// foundChunks is a retrieval service that finds these chunks.
type foundChunks struct {
	rag.RAGService
	chunks []*domain.NodeContentChunk
}

func (f foundChunks) QueryRecords(_ context.Context, req *rag.QueryRecordsRequest) (string, []*domain.NodeContentChunk, error) {
	return req.Query, f.chunks, nil
}

// embeddings answers with vectors that are 0.4 similar for unrelated texts,
// more for texts sharing characters.
func embeddings(t *testing.T) string {
	const dim = 128
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Input []string `json:"input"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		data := []map[string]any{}
		for i, in := range req.Input {
			v := make([]float64, dim+1)
			prev := rune(0)
			for _, c := range in {
				h := fnv.New32a()
				_, _ = h.Write([]byte(string([]rune{prev, c})))
				v[h.Sum32()%dim] += 1 - 2*float64(h.Sum32()>>31)
				prev = c
			}
			var n float64
			for _, x := range v {
				n += x * x
			}
			for j := range v {
				v[j] *= math.Sqrt(0.6 / max(n, 1))
			}
			v[dim] = math.Sqrt(0.4)
			data = append(data, map[string]any{"object": "embedding", "index": i, "embedding": v})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "model": "m", "data": data, "usage": map[string]int{"prompt_tokens": 1, "total_tokens": 1}})
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/v1"
}

// builtin returns the built-in retrieval with an empty dataset for each of
// the knowledge bases.
func (env *accessEnv) builtin(kbs ...*domain.KnowledgeBase) *rag.BuiltinRAG {
	env.t.Helper()
	if !env.db.IsMySQL() {
		env.t.Skip("the built-in retrieval needs MySQL")
	}
	r, err := rag.NewBuiltinRAG(&config.Config{}, env.logger, env.db)
	env.must(err)
	// the retrieval tests may have left their models in the same database
	var others []string
	env.must(env.db.Table("rag_models").Where("is_active").Pluck("id", &others).Error)
	setActive := func(active bool) error {
		if len(others) == 0 {
			return nil
		}
		return env.db.Table("rag_models").Where("id IN ?", others).Update("is_active", active).Error
	}
	env.must(setActive(false))
	env.t.Cleanup(func() { _ = setActive(true) })
	id, err := r.AddModel(env.ctx, &domain.Model{Provider: "OpenAI", Model: "it-embed", BaseURL: embeddings(env.t), APIKey: "sk", Type: domain.ModelTypeEmbedding, IsActive: true})
	env.must(err)
	env.t.Cleanup(func() { _ = r.DeleteModel(env.ctx, &domain.Model{ID: id}) })
	for _, kb := range kbs {
		ds, err := r.CreateKnowledgeBase(env.ctx)
		env.must(err)
		env.must(env.db.Model(&domain.KnowledgeBase{}).Where("id = ?", kb.ID).Update("dataset_id", ds).Error)
		env.t.Cleanup(func() { _ = r.DeleteKnowledgeBase(env.ctx, ds) })
		kb.DatasetID = ds
	}
	return r
}

// index puts the published version of a node into the retrieval index, as
// the consumer does.
func (env *accessEnv) index(r rag.RAGService, kb *domain.KnowledgeBase, nodeID string) {
	env.t.Helper()
	var nr domain.NodeRelease
	env.must(env.db.Where("node_id = ?", nodeID).First(&nr).Error)
	groups, err := pgrepo.NewNodeRepository(env.db, env.logger).GetNodeAuthGroupIdsByNodeId(env.ctx, nodeID, consts.NodePermNameAnswerable)
	env.must(err)
	_, err = r.UpsertRecords(env.ctx, &rag.UpsertRecordsRequest{ID: nr.ID, DatasetID: kb.DatasetID, DocID: nr.DocID, Title: nr.Name, Content: nr.Content, GroupIDs: groups})
	env.must(err)
}

// document creates a node with one version, in the current release of kb
// unless unreleased is set.
func (env *accessEnv) document(kb *domain.KnowledgeBase, title, content string, p domain.NodePermissions, unreleased bool) string {
	env.t.Helper()
	now := time.Now()
	id := uuid.NewString()
	env.node[id] = id // cleaned up with the environment
	n := &domain.Node{ID: id, KBID: kb.ID, Type: domain.NodeTypeDocument, Name: title, Content: content, DocID: "doc-" + id, Permissions: p, CreatedAt: now, UpdatedAt: now, EditTime: now}
	env.must(env.db.Create(n).Error)
	nr := &domain.NodeRelease{ID: uuid.NewString(), KBID: kb.ID, NodeID: id, DocID: n.DocID, Type: n.Type, Name: title, Content: content, CreatedAt: now, UpdatedAt: now}
	env.must(env.db.Create(nr).Error)
	if !unreleased {
		var release domain.KBRelease
		env.must(env.db.Where("kb_id = ?", kb.ID).Order("created_at DESC").First(&release).Error)
		env.must(env.db.Create(&domain.KBReleaseNodeRelease{ID: uuid.NewString(), KBID: kb.ID, ReleaseID: release.ID, NodeID: id, NodeReleaseID: nr.ID, CreatedAt: now}).Error)
	}
	return id
}

func (env *accessEnv) searchWith(uc *usecase.ChatUsecase, kb *domain.KnowledgeBase, uid uint, text string) []domain.NodeContentChunkSSE {
	env.t.Helper()
	resp, err := uc.Search(env.ctx, &domain.ChatSearchReq{KBID: kb.ID, Message: text, AuthUserID: uid})
	env.must(err)
	return resp.NodeResult
}

func names(found []domain.NodeContentChunkSSE) []string {
	out := []string{}
	for _, f := range found {
		out = append(out, f.Match+" "+f.Name)
	}
	return out
}

// Whatever the retrieval service returns: 10 documents at most, each once,
// hidden ones neither listed nor counted, and "match" only when the service
// tells.
func TestIntegrationDocSearchResults(t *testing.T) {
	env := newAccessEnv(t)
	kb := env.k0
	hidden := perms(pOpen, pClosed, pOpen) // answers may use it, nobody opens it
	var chunks []*domain.NodeContentChunk
	add := func(title string, p domain.NodePermissions, match string, times int) {
		id := env.document(kb, title, "正文", p, false)
		for i := range times {
			chunks = append(chunks, &domain.NodeContentChunk{ID: fmt.Sprintf("%s-%d", id, i), DocID: "doc-" + id, Match: match})
		}
	}
	for i := range 12 {
		add(fmt.Sprintf("看不到的 %d", i), hidden, domain.SearchMatchDirect, 1)
	}
	for i := range 3 {
		add(fmt.Sprintf("命中 %d", i), perms(pOpen, pOpen, pOpen), domain.SearchMatchDirect, 2)
	}
	for i := range 9 {
		add(fmt.Sprintf("相近 %d", i), perms(pOpen, pOpen, pOpen), domain.SearchMatchRelated, 1)
	}
	env.rag.docs[kb.DatasetID] = chunks

	want := []string{"direct 命中 0", "direct 命中 1", "direct 命中 2"}
	for i := range 7 {
		want = append(want, fmt.Sprintf("related 相近 %d", i))
	}
	found := env.searchWith(env.chatUC, kb, 0, "q")
	if !slices.Equal(names(found), want) {
		t.Fatalf("got %v", names(found))
	}
	b, _ := json.Marshal(found)
	if !strings.Contains(string(b), `"match":"direct"`) || strings.Contains(string(b), "看不到的") {
		t.Fatalf("response: %s", b)
	}

	// a service that does not tell (ct): in its order, without the field
	for _, c := range chunks {
		c.Match = ""
	}
	b, _ = json.Marshal(env.searchWith(env.chatUC, kb, 0, "q"))
	if strings.Contains(string(b), "match") || strings.Count(string(b), "node_id") != 10 {
		t.Fatalf("response of a service without match: %s", b)
	}

	// two versions of a document in the index: listed once
	first := strings.TrimPrefix(chunks[12].DocID, "doc-")
	env.must(env.db.Create(&domain.NodeRelease{ID: uuid.NewString(), KBID: kb.ID, NodeID: first, DocID: "doc-old-" + first, Type: domain.NodeTypeDocument, Name: "命中 0", CreatedAt: time.Now(), UpdatedAt: time.Now()}).Error)
	both := foundChunks{env.rag, []*domain.NodeContentChunk{{ID: "1", DocID: "doc-old-" + first}, {ID: "2", DocID: "doc-" + first}}}
	if found := env.searchWith(env.chatWith(both), kb, 0, "q"); len(found) != 1 || found[0].NodeID != first {
		t.Fatalf("two versions of a document: %v", names(found))
	}

	// only hidden documents: like no documents at all
	env.rag.docs[kb.DatasetID] = chunks[:12]
	resp, err := env.chatUC.Search(env.ctx, &domain.ChatSearchReq{KBID: kb.ID, Message: "q"})
	env.must(err)
	env.rag.docs[kb.DatasetID] = nil
	none, err := env.chatUC.Search(env.ctx, &domain.ChatSearchReq{KBID: kb.ID, Message: "q"})
	env.must(err)
	got, _ := json.Marshal(resp)
	empty, _ := json.Marshal(none)
	if string(got) != string(empty) {
		t.Fatalf("hidden documents show: %s, nothing found: %s", got, empty)
	}
}

// With the built-in retrieval, every visitor finds exactly the documents
// they may ask about and open.
func TestIntegrationDocSearchPermissions(t *testing.T) {
	env := newAccessEnv(t)
	visitors := map[string]uint{"anonymous": 0, "jia": env.auth["jia"], "wu": env.auth["wu"], "yi": env.auth["yi"], "both": env.auth["both"], "ding": env.auth["ding"], "k2u": env.auth["k2u"]}
	labels := []string{"D", "R", "C", "V", "A", "L", "FD", "HD", "BE", "MK", "P"}
	ids := func(uc *usecase.ChatUsecase, uid uint, text string) []string {
		out := []string{}
		for _, f := range env.searchWith(uc, env.k1, uid, text) {
			out = append(out, f.NodeID)
		}
		slices.Sort(out)
		return out
	}
	// fakeRAG and ShareAccessUsecase on the live permissions
	want := map[string][]string{}
	for who, uid := range visitors {
		want[who] = ids(env.chatUC, uid, env.tag)
	}
	// a group of another knowledge base linked to a document grants nothing,
	// not even to a user of this knowledge base who is listed in the group
	k2g := domain.AuthGroup{ID: env.group["k2g"]}
	env.must(env.db.First(&k2g).Error)
	env.must(env.db.Model(&k2g).Update("auth_ids", append(k2g.AuthIDs, int64(env.auth["wu"]))).Error)
	for _, p := range []consts.NodePermName{consts.NodePermNameVisitable, consts.NodePermNameAnswerable} {
		env.must(env.db.Create(&domain.NodeAuthGroup{NodeID: env.node["P"], AuthGroupID: int(env.group["k2g"]), Perm: p, CreatedAt: time.Now()}).Error)
	}
	r := env.builtin(env.k1)
	for _, l := range labels {
		env.index(r, env.k1, env.node[l])
	}
	uc, before := env.chatWith(r), env.chatWith(answerRetrieval{r})
	ids(uc, 0, env.tag) // loads the index
	statements := env.countStatements()
	for who, uid := range visitors {
		// the tag is in every title and text
		var got []string
		now := statements(func() { got = ids(uc, uid, env.tag) })
		if !slices.Equal(got, want[who]) || len(got) == 0 {
			t.Errorf("%s: got %v, want %v", who, got, want[who])
		}
		if old := statements(func() { ids(before, uid, env.tag) }); now > old {
			t.Errorf("%s: %d statements, %d before", who, now, old)
		}
	}
	for who, found := range want {
		if slices.Contains(found, env.node["P"]) {
			t.Errorf("%s finds the document of another knowledge base's group", who)
		}
	}
	if len(want["wu"]) <= len(want["anonymous"]) {
		t.Fatalf("the visitors all see the same: %v", want)
	}

	// changed permissions apply at once, before the index knows
	env.must(env.db.Model(&domain.Node{}).Where("id = ?", env.node["D"]).Update("permissions", perms(pOpen, pClosed, pOpen)).Error)
	if got := ids(uc, 0, env.tag); slices.Contains(got, env.node["D"]) || len(got) != len(want["anonymous"])-1 {
		t.Errorf("after closing D: %v", got)
	}
}

// countStatements returns a function that counts the statements run on the
// database while f runs.
func (env *accessEnv) countStatements() func(f func()) int {
	env.t.Helper()
	n := 0
	count := func(*gorm.DB) { n++ }
	cb := env.db.Callback()
	env.must(errors.Join(cb.Query().Register("it:count", count), cb.Row().Register("it:count", count), cb.Raw().Register("it:count", count)))
	return func(f func()) int {
		n = 0
		f()
		return n
	}
}

// The built-in retrieval with more hidden and unreleased documents matching
// than any list holds: the ones the visitor may open are found, titles
// first, nothing matches a made-up word, and no more statements are run
// than before.
func TestIntegrationDocSearchBuiltin(t *testing.T) {
	env := newAccessEnv(t)
	kb := env.k0
	r := env.builtin(kb)
	open, closed := perms(pOpen, pOpen, pOpen), perms(pOpen, pClosed, pOpen)
	index := func(title, content string, p domain.NodePermissions, unreleased bool) {
		t.Helper()
		env.index(r, kb, env.document(kb, title, content, p, unreleased))
	}
	for i := range 70 {
		index("网关回滚", "网关回滚 网关回滚", closed, i%2 == 0)
	}
	for i := range 15 {
		index(fmt.Sprintf("没有上线的网关回滚 %d", i), "网关回滚", open, true)
	}
	for i := range 11 {
		index(fmt.Sprintf("值班记录 %d", i), "先检查服务状态，再执行网关回滚，最后通知负责人。", open, false)
	}
	index("支付网关回滚说明", "见附件。", open, false)
	for i := range 20 {
		index(fmt.Sprintf("食堂菜单 %d", i), "周一到周五的午饭和晚饭。", open, false)
	}
	index("年休假补充规定", "工作满一年后享受年休假。", open, false)
	index("调班办法", "休假期间不安排调班，休假结束后补上。", open, false)
	index("物流发货手册", "先拣货，再按发货流程登记，当天发货。", open, false)
	index("采购审批流程", "填写采购单，由负责人审批。", open, false)
	index("合同审批流程", "法务审核以后盖章。", open, false)
	// documents about something else with 请年, 工年 and 州分, where two words meet
	index("考勤系统操作说明", "在系统里申请年假、病假和事假。", open, false)
	index("体检通知", "职工年度体检在五月。", open, false)
	index("杭州分公司设立办法", "先报总部批准，再办执照。", open, false)
	index("仓储网点清单", "广州分拨中心、杭州分拨中心的地址和电话。", open, false)
	uc, before := env.chatWith(r), env.chatWith(answerRetrieval{r})

	// 年休假 and 分公司 are words, 货流程 is not
	for q, want := range map[string]string{
		"请年休假": "年休假补充规定", "请年休假要提前几天": "年休假补充规定",
		"开分公司": "杭州分公司设立办法", "办分公司要什么材料": "杭州分公司设立办法",
	} {
		got := names(env.searchWith(uc, kb, 0, q))
		if len(got) == 0 || got[0] != "direct "+want || slices.Contains(got, "direct 考勤系统操作说明") || slices.Contains(got, "direct 仓储网点清单") {
			t.Errorf("%s: %v", q, got)
		}
	}
	for _, f := range env.searchWith(uc, kb, 0, "退货流程") {
		if f.Match != domain.SearchMatchRelated {
			t.Errorf("退货流程 matches %s: %s", f.Name, f.Match)
		}
	}
	found := env.searchWith(uc, kb, 0, "网关回滚")
	if got := names(found); len(got) != 10 || got[0] != "direct 支付网关回滚说明" ||
		slices.ContainsFunc(got[1:], func(s string) bool { return !strings.HasPrefix(s, "direct 值班记录") }) {
		t.Errorf("网关回滚: %v", got)
	}
	// what the search listed before
	if got := names(env.searchWith(before, kb, 0, "查无此词9xq")); len(got) == 0 {
		t.Error("the test does not show the problem: nothing was listed for a made-up word before either")
	}
	for _, f := range env.searchWith(uc, kb, 0, "查无此词9xq") {
		if f.Match != domain.SearchMatchRelated {
			t.Errorf("a made-up word matches %s: %s", f.Name, f.Match)
		}
	}
	if got := env.searchWith(uc, kb, 0, "？？？"); len(got) != 0 {
		t.Errorf("punctuation: %v", names(got))
	}

	statements := env.countStatements()
	for _, q := range []string{"网关回滚", "食堂菜单 3", "查无此词9xq", "网关回滚之后应该通知谁", "请年休假", "退货流程"} {
		old := statements(func() { env.searchWith(before, kb, 0, q) })
		now := statements(func() { env.searchWith(uc, kb, 0, q) })
		if now > old || now == 0 {
			t.Errorf("%s: %d statements, %d before", q, now, old)
		}
	}
}

// Closed documents, documents whose page is closed and documents that are
// not published neither show in the results nor in how the other documents
// match: every search answers as if they were not there.
func TestIntegrationDocSearchHiddenWordsDoNotShow(t *testing.T) {
	env := newAccessEnv(t)
	kb := env.k0
	r := env.builtin(kb)
	open := perms(pOpen, pOpen, pOpen)
	add := func(title, content string, p domain.NodePermissions, unreleased bool) {
		t.Helper()
		env.index(r, kb, env.document(kb, title, content, p, unreleased))
	}
	for i := range 20 {
		add(fmt.Sprintf("食堂菜单 %d", i), "周一到周五的午饭和晚饭。", open, false)
	}
	for _, title := range []string{"投影仪使用说明", "会议室投影仪借用", "班车时刻表", "请假制度", "采购审批流程", "合同审批流程"} {
		add(title, title+"的具体内容见附件。", open, false)
	}
	uc := env.chatWith(r)
	var queries []string
	for _, known := range []string{"投影", "班车"} {
		for _, probe := range []string{"薪酬", "青鸟", "裁员", "股权", "白虎", "朱雀"} {
			queries = append(queries, known+" "+probe)
		}
	}
	answers := func() map[string][]string {
		out := map[string][]string{}
		for _, q := range queries {
			out[q] = names(env.searchWith(uc, kb, 0, q))
		}
		return out
	}
	before := answers()
	for _, h := range []struct {
		p          domain.NodePermissions
		unreleased bool
	}{{perms(pClosed, pClosed, pClosed), false}, {perms(pOpen, pClosed, pOpen), false}, {perms(pPartial, pPartial, pPartial), false}, {open, true}} {
		content := ""
		for i := range 4 {
			content += fmt.Sprintf("## 第 %d 节\n\n%s\n\n", i, strings.Repeat("薪酬调整方案、青鸟项目和裁员名单，暂不公开。", 40))
		}
		add("薪酬调整方案", content, h.p, h.unreleased)
	}
	for q, got := range answers() {
		if !slices.Equal(got, before[q]) {
			t.Errorf("%s: %v, %v before the hidden documents were added", q, got, before[q])
		}
	}

	// a word with a character that is also a function word finds its document
	if got := names(env.searchWith(uc, kb, 0, "请假审批")); len(got) == 0 || got[0] != "direct 请假制度" ||
		slices.ContainsFunc(got[1:], func(s string) bool { return strings.HasPrefix(s, "direct") }) {
		t.Errorf("请假审批: %v", got)
	}
}

// A word that is in one section of a long document only, and a word in Latin
// letters next to a Chinese one: the keyword filters are often wrong about
// them, the texts are not.
func TestIntegrationDocSearchLongDocument(t *testing.T) {
	env := newAccessEnv(t)
	kb := env.k0
	r := env.builtin(kb)
	open := perms(pOpen, pOpen, pOpen)
	add := func(title, content string) {
		t.Helper()
		env.index(r, kb, env.document(kb, title, content, open, false))
	}
	words := []string{"jenkins", "prometheus", "hikari", "rabbitmq", "sentinel", "1043", "9527", "nacos", "dubbo", "grafana", "kibana",
		"tomcat", "nginx", "skywalking", "zookeeper", "elasticsearch", "E2077", "canal", "seata", "minio", "harbor", "k8s", "etcd", "舱", "钥"}
	common := []rune("一是在不了有和人这中大为上个国我以要他时来用们生到作地于出就分对成会可主发年动同工也能下过子说产种面而方后多定行学法所民得经十三之进着等部度家电力里如水化高自二理起小物现实加量都两体制机当使点从业本去把性好应开它合还因由其些然前外天政四日那社义事平形相全表间样与关各重新线内数正心反你明看原又么利比或但质气第向道命此变条只没结解问意建月公无系军很情者最立代想已通并提直题党程展五果料象员革位入常文总次品式活设及管特件长求")
	next := uint32(1)
	filler := func() string {
		var b strings.Builder
		for range 400 {
			next = next*1664525 + 1013904223
			b.WriteRune(common[next>>8%uint32(len(common))])
		}
		return b.String()
	}
	manual := ""
	for i := range 40 {
		manual += fmt.Sprintf("## 第 %d 节\n\n%s", i+1, filler())
		if i < len(words) {
			manual += "。再检查 " + words[i] + " 的状态。"
		}
		manual += "\n\n"
	}
	add("平台运维大全", manual)
	for title, content := range map[string]string{
		"账号密码重置指南":   "忘记密码时，在登录页点忘记密码，按提示重新设置密码。",
		"Redis 配置说明": "Redis 的地址和密码写在配置文件里，改完以后重启服务。",
		"信息安全管理规范":   "密码至少八位，每季度更换一次，不要把密码写在纸上。",
		"无线网络连接指南":   "选择办公网络，输入账号和密码。访客使用访客网络。",
		"VPN 使用说明":   "安装 VPN 客户端，填写服务器地址，用账号和密码登录 VPN。",
	} {
		add(title, content+"\n\n## 附录\n\n"+filler())
	}
	uc := env.chatWith(r)
	expect := map[string]string{"Redis 密码": "Redis 配置说明", "VPN 密码": "VPN 使用说明", "VPN 账号": "VPN 使用说明"}
	for _, w := range words {
		expect[w] = "平台运维大全"
	}
	for q, want := range expect {
		var direct []string
		for _, f := range env.searchWith(uc, kb, 0, q) {
			if f.Match == domain.SearchMatchDirect {
				direct = append(direct, f.Name)
			}
		}
		if !slices.Equal(direct, []string{want}) {
			t.Errorf("%s: want %s only, got direct matches %v", q, want, direct)
		}
	}
}

// Documents that may no longer be used for answers, while the index does not
// know yet: they take no place in the results, and the words in them do not
// count.
func TestIntegrationDocSearchIndexBehind(t *testing.T) {
	env := newAccessEnv(t)
	kb := env.k0
	r := env.builtin(kb)
	open := perms(pOpen, pOpen, pOpen)
	add := func(title, content string) string {
		t.Helper()
		id := env.document(kb, title, content, open, false)
		env.index(r, kb, id)
		return id
	}
	for i := range 5 {
		add(fmt.Sprintf("值班记录 %d", i), "先检查服务状态，再执行网关回滚，最后通知负责人。")
	}
	add("班车时刻表", "早上七点半发车。")
	uc := env.chatWith(r)
	queries := []string{"网关回滚", "班车 薪酬"}
	var want [][]string
	for _, q := range queries {
		want = append(want, names(env.searchWith(uc, kb, 0, q)))
	}
	if len(want[0]) < 5 {
		t.Fatalf("网关回滚: %v", want[0])
	}
	var closed []string
	for range 40 {
		closed = append(closed, add("网关回滚", "网关回滚，薪酬调整方案。"))
	}
	// the api process, which loads its index from the database
	api, err := rag.NewBuiltinRAG(&config.Config{}, env.logger, env.db)
	env.must(err)
	uc = env.chatWith(api)
	if got := names(env.searchWith(uc, kb, 0, "网关回滚")); got[0] != "direct 网关回滚" {
		t.Fatalf("the index does not have the new documents: %v", got)
	}
	env.must(env.db.Model(&domain.Node{}).Where("id IN ?", closed).Update("permissions", perms(pOpen, pOpen, pClosed)).Error)
	for i, q := range queries {
		if got := names(env.searchWith(uc, kb, 0, q)); !slices.Equal(got, want[i]) {
			t.Errorf("%s: %v, %v before", q, got, want[i])
		}
	}
}

// Only the search page asks for a document search. Answers (web, widget,
// question API) and the "documents only" endpoint keep the plain retrieval.
func TestIntegrationDocSearchNotForAnswers(t *testing.T) {
	env := newAccessEnv(t)
	kb := env.k1
	key := env.enableBot(kb)
	user := domain.UserInfo{AuthUserID: env.auth["jia"]}
	env.rag.counts()
	for name, ask := range map[string]func(){
		"web": func() {
			env.chat(&domain.ChatRequest{KBID: kb.ID, Message: "q", AppType: domain.AppTypeWeb, Info: domain.ConversationInfo{UserInfo: user}})
		},
		"widget": func() { env.chat(&domain.ChatRequest{KBID: kb.ID, Message: "q", AppType: domain.AppTypeWidget}) },
		"question API": func() {
			if rec := env.complete(kb.ID, key, askHi); rec.Code != http.StatusOK {
				t.Errorf("question API: %d %s", rec.Code, rec.Body)
			}
		},
		"documents only": func() {
			events, err := env.chatUC.ChatRagOnly(env.ctx, &domain.ChatRagOnlyRequest{KBID: kb.ID, AppType: domain.AppTypeWeb, Message: "q", UserInfo: user})
			env.must(err)
			for range events {
			}
		},
	} {
		ask()
		if queries, docSearches := env.rag.counts(); queries == 0 || docSearches != 0 {
			t.Errorf("%s: %d queries, %d of them document searches", name, queries, docSearches)
		}
	}
	env.waitIdle()
	env.searchWith(env.chatUC, kb, 0, "q")
	if rec := env.do(http.MethodPost, "/share/v1/chat/widget/search", kb.ID, "", `{"message":"q"}`); rec.Code != http.StatusOK {
		t.Errorf("widget search: %d", rec.Code)
	}
	if queries, docSearches := env.rag.counts(); queries != 2 || docSearches != 2 {
		t.Errorf("search: %d queries, %d of them document searches", queries, docSearches)
	}
}
