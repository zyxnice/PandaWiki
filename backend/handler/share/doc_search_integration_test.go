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
	plain.DocSearch = false
	return r.RAGService.QueryRecords(ctx, &plain)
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
	uc, before := env.chatWith(r), env.chatWith(answerRetrieval{r})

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
	for _, q := range []string{"网关回滚", "食堂菜单 3", "查无此词9xq", "网关回滚之后应该通知谁"} {
		old := statements(func() { env.searchWith(before, kb, 0, q) })
		now := statements(func() { env.searchWith(uc, kb, 0, q) })
		if now > old || now == 0 {
			t.Errorf("%s: %d statements, %d before", q, now, old)
		}
	}
}
