//go:build integration

package mq

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	mqrepo "github.com/chaitin/panda-wiki/repo/mq"
	"github.com/chaitin/panda-wiki/repo/pg"
	pgstore "github.com/chaitin/panda-wiki/store/pg"
	"github.com/chaitin/panda-wiki/store/rag"
	"github.com/chaitin/panda-wiki/usecase"
)

// releaseQueue is the message queue between the api and the consumer.
type releaseQueue struct {
	down     bool
	messages [][]byte
}

func (q *releaseQueue) Produce(_ context.Context, _, _ string, value []byte) error {
	if q.down {
		return errors.New("nats: no responders available")
	}
	q.messages = append(q.messages, value)
	return nil
}

// releaseEnv publishes like the console, indexes like the consumer, with the
// built-in retrieval, and searches and asks like a reader.
type releaseEnv struct {
	t       *testing.T
	ctx     context.Context
	db      *pgstore.DB
	kb, nav string
	queue   *releaseQueue
	nodes   *pg.NodeRepository
	kbUC    *usecase.KnowledgeBaseUsecase
	nodeUC  *usecase.NodeUsecase
	handler *RAGMQHandler
	// reader is the site: another process than the consumer, which reads
	// what is indexed from the database
	reader func() *usecase.ChatUsecase
}

func newReleaseEnv(t *testing.T) *releaseEnv {
	dsn := os.Getenv("PW_IT_MYSQL_DSN")
	if dsn == "" {
		t.Skip("PW_IT_MYSQL_DSN not set (the built-in retrieval needs MySQL)")
	}
	cfg := &config.Config{DB: config.DBConfig{Driver: config.DBDriverMySQL, MySQLDSN: dsn, MySQLDatabase: mysqlDatabaseOf(t, dsn)}}
	db, err := pgstore.NewDB(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if sqlDB, err := db.DB.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	env := &releaseEnv{t: t, ctx: context.Background(), db: db, queue: &releaseQueue{}}
	logger := &log.Logger{Logger: slog.Default()}
	builtin, err := rag.NewBuiltinRAG(cfg, logger, db)
	env.must(err)
	env.must(builtin.UpsertModel(env.ctx, &domain.Model{Type: domain.ModelTypeEmbedding, Provider: "OpenAI", Model: "runes-64", BaseURL: runeEmbeddings(t) + "/v1", APIKey: "sk", IsActive: true}))
	t.Cleanup(func() { db.Exec("DELETE FROM rag_models WHERE model = 'runes-64'") })
	dataset, err := builtin.CreateKnowledgeBase(env.ctx)
	env.must(err)

	env.kb = uuid.NewString()
	env.must(db.Create(&domain.KnowledgeBase{ID: env.kb, Name: "release " + env.kb, DatasetID: dataset}).Error)
	navs := pg.NewNavRepository(db, logger)
	env.nav = env.newNav(navs, "制度")
	t.Cleanup(func() {
		db.Exec("DELETE FROM node_acl_inherits WHERE node_id IN (SELECT id FROM nodes WHERE kb_id = ?)", env.kb)
		for _, m := range []any{&domain.KBReleaseNodeRelease{}, &domain.KBRelease{}, &domain.NavRelease{}, &domain.NodeRelease{}, &domain.Node{}, &domain.Nav{}} {
			db.Where("kb_id = ?", env.kb).Delete(m)
		}
		db.Where("id = ?", env.kb).Delete(&domain.KnowledgeBase{})
		_ = builtin.DeleteKnowledgeBase(env.ctx, dataset)
	})

	env.nodes = pg.NewNodeRepository(db, logger)
	kbs := pg.NewKnowledgeBaseRepository(db, cfg, logger, builtin)
	auths := pg.NewAuthRepo(db, logger, nil)
	conversations := pg.NewConversationRepository(db, logger)
	ragRepo := mqrepo.NewRAGRepository(env.queue)
	env.kbUC, err = usecase.NewKnowledgeBaseUsecase(kbs, env.nodes, navs, ragRepo, nil, builtin, nil, logger, cfg)
	env.must(err)
	access := usecase.NewShareAccessUsecase(env.nodes, auths, conversations, logger)
	env.nodeUC = usecase.NewNodeUsecase(env.nodes, navs, nil, ragRepo, nil, kbs, nil, builtin, logger, nil, nil, auths, nil, access)
	env.reader = func() *usecase.ChatUsecase {
		env.t.Helper()
		index, err := rag.NewBuiltinRAG(cfg, logger, db)
		env.must(err)
		llm := usecase.NewLLMUsecase(cfg, index, conversations, kbs, env.nodes, nil, nil, logger)
		chat, err := usecase.NewChatUsecase(llm, kbs, nil, nil, nil, pg.NewBlockWordRepo(db, logger), env.nodes, auths, logger, access)
		env.must(err)
		return chat
	}
	env.handler = &RAGMQHandler{logger: logger, rag: builtin, nodeRepo: env.nodes, kbRepo: kbs}
	return env
}

// runeEmbeddings is an embedding model: texts that share characters are
// alike.
func runeEmbeddings(t *testing.T) string {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Input []string `json:"input"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		data := make([]map[string]any, len(req.Input))
		for i, in := range req.Input {
			v := make([]float32, 64)
			for _, c := range in {
				h := fnv.New32a()
				_, _ = h.Write([]byte(string(c)))
				v[h.Sum32()%64]++
			}
			data[i] = map[string]any{"object": "embedding", "index": i, "embedding": v}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "model": "runes-64", "data": data, "usage": map[string]int{"prompt_tokens": 1, "total_tokens": 1}})
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func (env *releaseEnv) must(err error) {
	env.t.Helper()
	if err != nil {
		env.t.Fatal(err)
	}
}

func (env *releaseEnv) newNav(navs *pg.NavRepository, name string) string {
	env.t.Helper()
	id := uuid.NewString()
	env.must(navs.Create(env.ctx, &domain.Nav{ID: id, KbID: env.kb, Name: name}, nil))
	return id
}

func (env *releaseEnv) doc(name, content string) string {
	env.t.Helper()
	id, err := env.nodes.Create(env.ctx, &domain.CreateNodeReq{KBID: env.kb, NavId: env.nav, Type: domain.NodeTypeDocument, Name: name, Content: content, MaxNode: 1 << 20}, "u")
	env.must(err)
	return id
}

func (env *releaseEnv) edit(id, name, content string) {
	env.t.Helper()
	_, err := env.nodes.UpdateNodeContent(env.ctx, &domain.UpdateNodeReq{ID: id, KBID: env.kb, Name: &name, Content: &content}, "u")
	env.must(err)
}

// release publishes ids and lets the consumer handle everything sent to it.
func (env *releaseEnv) release(ids ...string) error {
	env.t.Helper()
	_, err := env.kbUC.CreateKBRelease(env.ctx, &domain.CreateKBReleaseReq{KBID: env.kb, Tag: "v", Message: "m", NodeIDs: ids}, "u")
	env.consume()
	return err
}

func (env *releaseEnv) consume() {
	env.t.Helper()
	messages := env.queue.messages
	env.queue.messages = nil
	for _, m := range messages {
		env.must(env.handler.HandleNodeContentVectorRequest(env.ctx, testMessage(m)))
	}
}

// failingRelease is release while writing to table fails.
func (env *releaseEnv) failingRelease(table string, ids ...string) {
	env.t.Helper()
	const hook = "it:broken_release"
	broken := errors.New("the database is gone")
	env.must(env.db.Callback().Create().Before("gorm:create").Register(hook, func(tx *gorm.DB) {
		if tx.Statement.Table == table {
			_ = tx.AddError(broken)
		}
	}))
	err := env.release(ids...)
	env.must(env.db.Callback().Create().Remove(hook))
	if !errors.Is(err, broken) {
		env.t.Fatalf("release while %s cannot be written: %v", table, err)
	}
}

// search returns the titles found for question.
func (env *releaseEnv) search(question string) []string {
	env.t.Helper()
	resp, err := env.reader().Search(env.ctx, &domain.ChatSearchReq{KBID: env.kb, Message: question})
	env.must(err)
	titles := []string{}
	for _, n := range resp.NodeResult {
		titles = append(titles, n.Name)
	}
	return titles
}

// documents returns the documents a prompt for question gets.
func (env *releaseEnv) documents(question string) string {
	env.t.Helper()
	events, err := env.reader().ChatRagOnly(env.ctx, &domain.ChatRagOnlyRequest{KBID: env.kb, AppType: domain.AppTypeWeb, Message: question})
	env.must(err)
	out := ""
	for e := range events {
		if e.Type == "error" {
			env.t.Fatal(e.Content)
		}
		out += e.Content
	}
	return out
}

func (env *releaseEnv) wantFound(what, question string, titles []string, with, without string) {
	env.t.Helper()
	if got := env.search(question); !slices.Equal(got, titles) {
		env.t.Errorf("%s: search finds %q, want %q", what, got, titles)
	}
	if docs := env.documents(question); !strings.Contains(docs, with) || (without != "" && strings.Contains(docs, without)) {
		env.t.Errorf("%s: want %q and not %q in the documents of the prompt: %s", what, with, without, docs)
	}
}

// A release that fails, wherever it does, changes nothing: the site,
// search and answers keep what was published before, and the documents are
// still to be published.
func TestIntegrationFailedReleaseChangesNothing(t *testing.T) {
	const (
		question = "差旅报销流程怎么走"
		online   = "员工出差回来后七天内提交报销单"
		later    = "出差报销一律改为月底集中提交"
	)
	var sections strings.Builder
	for i := range 15 {
		fmt.Fprintf(&sections, "## 差旅报销流程第 %d 步\n\n差旅报销流程怎么走：先走第 %d 步，%s\n\n", i+1, i+1, strings.Repeat("差旅报销流程按新办法走。", 40))
	}
	for _, table := range []string{"node_releases", "kb_releases", "kb_release_node_releases", "nav_releases"} {
		t.Run(table, func(t *testing.T) {
			env := newReleaseEnv(t)
			d := env.doc("差旅报销制度", online)
			env.must(env.release(d))
			env.wantFound("published", question, []string{"差旅报销制度"}, online, "")

			env.edit(d, "差旅报销制度（新版）", later)
			env.failingRelease(table, d)
			env.wantFound("new version not released", question, []string{"差旅报销制度"}, online, later)

			// it would take every place among the search results
			n := env.doc("差旅报销流程（新办法）", sections.String())
			env.failingRelease(table, d, n)
			env.wantFound("new document not released", question, []string{"差旅报销制度"}, online, "新办法")

			var versions int64
			env.must(env.db.Model(&domain.NodeRelease{}).Where("kb_id = ?", env.kb).Count(&versions).Error)
			if versions != 1 {
				t.Errorf("%d versions, want the published one only", versions)
			}
			for id, want := range map[string]domain.NodeStatus{d: domain.NodeStatusDraft, n: domain.NodeStatusUnreleased} {
				if node, err := env.nodes.GetNodeByID(env.ctx, id); err != nil || node.Status != want {
					t.Errorf("status %v (%v), want %v: still to be published", node.Status, err, want)
				}
			}

			env.must(env.release(d))
			env.wantFound("released", question, []string{"差旅报销制度（新版）"}, later, online)
			env.must(env.release(n))
			if got := env.search(question); !slices.Contains(got, "差旅报销流程（新办法）") {
				t.Errorf("the released document is not found: %q", got)
			}
		})
	}
}

// A release made while the message queue is down is on the site all the
// same; its documents are sent to the index as soon as the queue is back,
// once.
func TestIntegrationUnsentVersionsAreSentLater(t *testing.T) {
	env := newReleaseEnv(t)
	const question, before, after = "差旅报销流程怎么走", "员工出差回来后七天内提交报销单", "出差报销一律改为月底集中提交"
	requeue := func(what string, want int) {
		t.Helper()
		_, err := env.nodeUC.RequeueUnsentVersions(env.ctx)
		env.must(err)
		env.queue.messages = slices.DeleteFunc(env.queue.messages, func(m []byte) bool { return !strings.Contains(string(m), env.kb) })
		if n := len(env.queue.messages); n != want {
			t.Fatalf("%s: %d sent again, want %d", what, n, want)
		}
	}
	// later makes everything so far happen that much earlier
	later := func(ago time.Duration) {
		t.Helper()
		seconds := int(ago.Seconds())
		env.must(env.db.Exec("UPDATE node_releases SET updated_at = updated_at - INTERVAL ? SECOND WHERE kb_id = ?", seconds, env.kb).Error)
		env.must(env.db.Exec("UPDATE kb_releases SET created_at = created_at - INTERVAL ? SECOND WHERE kb_id = ?", seconds, env.kb).Error)
		var nodes []domain.Node
		env.must(env.db.Where("kb_id = ?", env.kb).Find(&nodes).Error)
		for _, n := range nodes {
			n.RagInfo.SyncedAt = n.RagInfo.SyncedAt.Add(-ago)
			env.must(env.nodes.Update(env.ctx, n.ID, map[string]any{"rag_info": n.RagInfo}))
		}
	}

	d := env.doc("差旅报销制度", before)
	folder, err := env.nodes.Create(env.ctx, &domain.CreateNodeReq{KBID: env.kb, NavId: env.nav, Type: domain.NodeTypeFolder, Name: "目录", MaxNode: 1 << 20}, "u")
	env.must(err)
	env.must(env.release(d, folder))
	later(time.Hour)
	requeue("everything indexed", 0)

	env.edit(d, "差旅报销制度（新版）", after)
	env.queue.down = true
	env.must(env.release(d, folder))
	env.queue.down = false
	env.wantFound("not sent", question, []string{"差旅报销制度"}, before, after)
	requeue("maybe still on its way", 0)
	later(11 * time.Minute)
	env.queue.down = true
	if n, err := env.nodeUC.RequeueUnsentVersions(env.ctx); err == nil || n != 0 {
		t.Fatalf("queue still down: %d sent, %v", n, err)
	}
	env.queue.down = false
	requeue("queue is back", 1)
	message := env.queue.messages
	env.queue.messages = nil
	requeue("waiting in the queue", 0)
	env.queue.messages = message
	env.consume()
	env.wantFound("sent later", question, []string{"差旅报销制度（新版）"}, after, before)
	requeue("indexed", 0)

	// the consumer had it and gave up: for the user to try again
	failed := env.doc("学不会的文档", "x")
	env.queue.down = true
	env.must(env.release(failed))
	env.queue.down = false
	later(11 * time.Minute)
	env.must(env.nodes.Update(env.ctx, failed, map[string]any{"rag_info": domain.RagInfo{Status: consts.NodeRagStatusFailed, SyncedAt: time.Now()}}))
	requeue("failed", 0)

	// in no release: not on the site, not for the index
	_, err = env.nodes.CreateNodeReleases(env.ctx, env.kb, "u", []string{env.doc("没有上线", "x")})
	env.must(err)
	later(11 * time.Minute)
	requeue("not released", 0)
}

// TestIntegrationDeletedKnowledgeBaseDoesNotHoldUpTheQueue: a knowledge base
// can be deleted while its documents still wait in the queue. Such a message
// is done at once. It must not come back: until it has been given up, five
// minutes later, no document of any other knowledge base is learned. A
// database error is no proof that anything was deleted, so that one does.
func TestIntegrationDeletedKnowledgeBaseDoesNotHoldUpTheQueue(t *testing.T) {
	env := newReleaseEnv(t)
	learned := env.doc("差旅报销制度", "员工出差回来后七天内提交报销单")
	env.must(env.release(learned))
	var version domain.NodeRelease
	env.must(env.db.Where("node_id = ?", learned).First(&version).Error)
	if version.DocID == "" {
		t.Fatal("the released document has not been indexed")
	}
	waiting := env.doc("还没学的文档", "内容")
	_, err := env.kbUC.CreateKBRelease(env.ctx, &domain.CreateKBReleaseReq{KBID: env.kb, Tag: "v", Message: "m", NodeIDs: []string{waiting}}, "u")
	env.must(err)
	if len(env.queue.messages) != 1 {
		t.Fatalf("%d messages, want the one of the released document", len(env.queue.messages))
	}
	message := func(r domain.NodeReleaseVectorRequest) []byte {
		r.KBID = env.kb
		m, err := json.Marshal(r)
		env.must(err)
		return m
	}
	messages := []struct {
		name string
		data []byte
		// the lookups that can tell that it was deleted
		tables []string
	}{
		{"learn", env.queue.messages[0], []string{"node_releases", "knowledge_bases", "nodes"}},
		{"group update", message(domain.NodeReleaseVectorRequest{Action: "update_group_ids", NodeID: learned, DocID: version.DocID}), []string{"nodes", "knowledge_bases"}},
		{"group update of an older build", message(domain.NodeReleaseVectorRequest{Action: "update_group_ids", DocID: version.DocID}), []string{"nodes", "knowledge_bases"}},
		{"delete", message(domain.NodeReleaseVectorRequest{Action: "delete", DocID: version.DocID}), []string{"knowledge_bases"}},
		{"summary", message(domain.NodeReleaseVectorRequest{Action: "summary", NodeID: waiting}), []string{"nodes"}},
	}

	// nothing may be written to or removed from the index any more
	index := &recordingRAG{onUpsert: func() { t.Error("a document was indexed") }}
	env.handler.rag = index

	const hook = "it:broken_lookup"
	broken := errors.New("the database is gone")
	for _, m := range messages {
		for _, table := range m.tables {
			env.must(env.db.Callback().Query().Before("gorm:query").Register(hook, func(tx *gorm.DB) {
				if tx.Statement.Table == table {
					_ = tx.AddError(broken)
				}
			}))
			err := env.handler.HandleNodeContentVectorRequest(env.ctx, testMessage(m.data))
			env.must(env.db.Callback().Query().Remove(hook))
			if !errors.Is(err, broken) {
				t.Errorf("%s while %s cannot be read: %v, want an error to try again", m.name, table, err)
			}
		}
	}

	// the document is deleted, the knowledge base is still there
	env.must(env.handler.HandleNodeContentVectorRequest(env.ctx, testMessage(message(domain.NodeReleaseVectorRequest{Action: "upsert", NodeReleaseID: uuid.NewString()}))))
	env.must(env.handler.HandleNodeContentVectorRequest(env.ctx, testMessage(message(domain.NodeReleaseVectorRequest{Action: "summary", NodeID: uuid.NewString()}))))

	// like KnowledgeBaseRepository.DeleteKnowledgeBase, which keeps the versions
	env.must(env.db.Where("kb_id = ?", env.kb).Delete(&domain.Node{}).Error)
	env.must(env.handler.HandleNodeContentVectorRequest(env.ctx, testMessage(messages[0].data)))
	env.must(env.db.Where("id = ?", env.kb).Delete(&domain.KnowledgeBase{}).Error)
	for _, m := range messages {
		if err := env.handler.HandleNodeContentVectorRequest(env.ctx, testMessage(m.data)); err != nil {
			t.Errorf("%s of a deleted knowledge base comes back: %v", m.name, err)
		}
	}
	if len(index.deleted) > 0 {
		t.Errorf("documents removed from the index: %v", index.deleted)
	}
}
