package builtin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"
)

type qaFixture struct {
	Docs []struct {
		ID       string `json:"id"`
		Title    string `json:"title"`
		Markdown string `json:"markdown"`
		ACL      *[]int `json:"acl"`
	} `json:"docs"`
	Questions []struct {
		Q      string `json:"q"`
		Expect string `json:"expect"`
	} `json:"questions"`
	ACLQuestions []struct {
		Q      string `json:"q"`
		Expect string `json:"expect"`
		Forbid string `json:"forbid"`
		Groups []int  `json:"groups"`
	} `json:"acl_questions"`
}

func loadQA(t testing.TB) qaFixture {
	t.Helper()
	b, err := os.ReadFile("testdata/zh_qa.json")
	if err != nil {
		t.Fatal(err)
	}
	var f qaFixture
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	return f
}

func testLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func newTestEngine(store Store, models Models) *Engine {
	return NewEngine(store, models, testLogger(), Config{SyncInterval: time.Nanosecond, LoadPause: -1, EmbedBackoff: time.Millisecond})
}

// indexQA indexes the fixture; it returns the dataset id.
func indexQA(t testing.TB, e *Engine, f qaFixture) string {
	t.Helper()
	ctx := context.Background()
	ds, err := e.CreateDataset(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range f.Docs {
		acl := DocACL{Open: true}
		if d.ACL != nil {
			acl = DocACL{Groups: *d.ACL}
		}
		if _, err := e.IndexDocument(ctx, IndexRequest{DatasetID: ds, DocID: d.ID, Title: d.Title, Markdown: d.Markdown, ACL: acl}); err != nil {
			t.Fatalf("index %s: %v", d.ID, err)
		}
	}
	return ds
}

func docsOf(rs []Result) []string {
	var out []string
	for _, r := range rs {
		if len(out) == 0 || out[len(out)-1] != r.DocID {
			out = append(out, r.DocID)
		}
	}
	return out
}

func rankOf(rs []Result, doc string) int {
	for i, d := range docsOf(rs) {
		if d == doc {
			return i + 1
		}
	}
	return 0
}

// evalQA returns hit@1 and hit@3 over the fixture questions.
func evalQA(t testing.TB, e *Engine, ds string, f qaFixture) (hit1, hit3 int) {
	t.Helper()
	for _, q := range f.Questions {
		_, rs, err := e.Search(context.Background(), SearchRequest{DatasetID: ds, Query: q.Q, MaxPerDoc: 1})
		if err != nil {
			t.Fatalf("search %q: %v", q.Q, err)
		}
		r := rankOf(rs, q.Expect)
		if r == 1 {
			hit1++
		}
		if r >= 1 && r <= 3 {
			hit3++
		} else {
			t.Logf("miss: %q want %s got %v", q.Q, q.Expect, docsOf(rs))
		}
	}
	return
}

func TestChineseQAHits(t *testing.T) {
	f := loadQA(t)
	e := newTestEngine(newMemStore(), &mockModels{emb: &mockEmbedder{dim: 256, key: "mock|hash|256"}})
	ds := indexQA(t, e, f)
	hit1, hit3 := evalQA(t, e, ds, f)
	t.Logf("中文问答样例: %d 题, hit@1=%d, hit@3=%d", len(f.Questions), hit1, hit3)
	if hit3 < len(f.Questions)-1 {
		t.Fatalf("hit@3 = %d/%d", hit3, len(f.Questions))
	}
}

func TestPermissionsAreEnforced(t *testing.T) {
	f := loadQA(t)
	e := newTestEngine(newMemStore(), &mockModels{emb: &mockEmbedder{dim: 256, key: "k"}})
	ds := indexQA(t, e, f)
	for _, q := range f.ACLQuestions {
		_, rs, err := e.Search(context.Background(), SearchRequest{DatasetID: ds, Query: q.Q, Access: Access{Groups: q.Groups}})
		if err != nil {
			t.Fatal(err)
		}
		if q.Expect != "" && rankOf(rs, q.Expect) == 0 {
			t.Errorf("%q groups %v: want %s, got %v", q.Q, q.Groups, q.Expect, docsOf(rs))
		}
		if q.Forbid != "" && rankOf(rs, q.Forbid) != 0 {
			t.Errorf("%q groups %v: must not see %s", q.Q, q.Groups, q.Forbid)
		}
	}
	// nobody without groups sees group-restricted or closed documents
	for _, q := range []string{"工资几号发", "并购项目代号青鸟", "保密文档"} {
		_, rs, _ := e.Search(context.Background(), SearchRequest{DatasetID: ds, Query: q})
		for _, d := range docsOf(rs) {
			if d == "doc-salary" || d == "doc-expense-closed" {
				t.Errorf("%q leaked %s", q, d)
			}
		}
	}
}

func TestPermissionChangeAppliesBeforeIndexSync(t *testing.T) {
	store := newMemStore()
	e := newTestEngine(store, &mockModels{emb: &mockEmbedder{dim: 64, key: "k"}})
	ctx := context.Background()
	ds, _ := e.CreateDataset(ctx)
	if _, err := e.IndexDocument(ctx, IndexRequest{DatasetID: ds, DocID: "d1", Title: "季度预算", Markdown: "季度预算草案在这里", ACL: DocACL{Open: true}}); err != nil {
		t.Fatal(err)
	}
	if _, rs, _ := e.Search(ctx, SearchRequest{DatasetID: ds, Query: "季度预算"}); rankOf(rs, "d1") != 1 {
		t.Fatalf("setup: %v", docsOf(rs))
	}
	// Another process restricts the document; this process has not polled
	// the change log yet (sync interval far in the future).
	e.cfg.SyncInterval = time.Hour
	store.mu.Lock()
	store.docs[dk(ds, "d1")].ACL = DocACL{Groups: []int{9}}
	store.mu.Unlock()
	if _, rs, _ := e.Search(ctx, SearchRequest{DatasetID: ds, Query: "季度预算"}); len(rs) != 0 {
		t.Fatalf("stale index must not leak a restricted document: %v", docsOf(rs))
	}
	if _, rs, _ := e.Search(ctx, SearchRequest{DatasetID: ds, Query: "季度预算", Access: Access{Groups: []int{9}}}); rankOf(rs, "d1") != 1 {
		t.Fatalf("group 9 should see it: %v", docsOf(rs))
	}
}

func TestTagsFilter(t *testing.T) {
	e := newTestEngine(newMemStore(), &mockModels{emb: &mockEmbedder{dim: 64, key: "k"}})
	ctx := context.Background()
	ds, _ := e.CreateDataset(ctx)
	_, _ = e.IndexDocument(ctx, IndexRequest{DatasetID: ds, DocID: "a", Title: "部署手册", Markdown: "部署步骤一二三", ACL: DocACL{Open: true, Tags: []string{"ops"}}})
	_, _ = e.IndexDocument(ctx, IndexRequest{DatasetID: ds, DocID: "b", Title: "部署手册 v2", Markdown: "部署步骤四五六", ACL: DocACL{Open: true, Tags: []string{"dev"}}})
	_, rs, _ := e.Search(ctx, SearchRequest{DatasetID: ds, Query: "部署步骤", Access: Access{Tags: []string{"dev"}}})
	if got := docsOf(rs); len(got) != 1 || got[0] != "b" {
		t.Fatalf("tag filter: %v", got)
	}
}

func TestThresholdAndMaxPerDoc(t *testing.T) {
	e := newTestEngine(newMemStore(), &mockModels{emb: &mockEmbedder{dim: 256, key: "k"}})
	ctx := context.Background()
	ds, _ := e.CreateDataset(ctx)
	long := "# 网络\n\n" + strings.Repeat("## 交换机配置\n\n交换机端口配置需要先进入特权模式，然后配置 VLAN。\n\n", 6)
	_, _ = e.IndexDocument(ctx, IndexRequest{DatasetID: ds, DocID: "net", Title: "网络", Markdown: long, ACL: DocACL{Open: true}})
	_, _ = e.IndexDocument(ctx, IndexRequest{DatasetID: ds, DocID: "food", Title: "食堂菜单", Markdown: "周三有红烧肉和清蒸鱼", ACL: DocACL{Open: true}})

	_, rs, _ := e.Search(ctx, SearchRequest{DatasetID: ds, Query: "交换机 VLAN 配置", MaxPerDoc: 2})
	if n := countDoc(rs, "net"); n != 2 {
		t.Fatalf("max per doc: %d chunks of net", n)
	}
	_, rs, _ = e.Search(ctx, SearchRequest{DatasetID: ds, Query: "交换机 VLAN 配置", Threshold: 0.3})
	if countDoc(rs, "food") != 0 {
		t.Fatalf("threshold should drop the unrelated document: %v", docsOf(rs))
	}
}

func countDoc(rs []Result, doc string) int {
	n := 0
	for _, r := range rs {
		if r.DocID == doc {
			n++
		}
	}
	return n
}

func TestRerankAndRewrite(t *testing.T) {
	f := loadQA(t)
	rr := &mockReranker{prefer: "高铁二等座"}
	chat := &mockChat{answer: "差旅报销交通标准"}
	e := newTestEngine(newMemStore(), &mockModels{emb: &mockEmbedder{dim: 256, key: "k"}, rr: rr, chat: chat})
	ds := indexQA(t, e, f)
	q, rs, err := e.Search(context.Background(), SearchRequest{
		DatasetID: ds, Query: "那交通呢",
		History: []Turn{{Role: "user", Content: "出差住宿标准是多少"}, {Role: "assistant", Content: "一线城市每晚不超过 600 元"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if q != "差旅报销交通标准" || !strings.Contains(chat.got, "出差住宿标准") || !strings.Contains(chat.got, "那交通呢") {
		t.Fatalf("rewrite: q=%q prompt=%q", q, chat.got)
	}
	if rr.calls != 1 || len(rs) == 0 || !strings.Contains(rs[0].Content, "高铁二等座") {
		t.Fatalf("rerank should put the preferred chunk first: calls=%d first=%v", rr.calls, rs)
	}

	// a failing reranker falls back to the fused order
	rr.err = errors.New("rerank down")
	if _, rs, err := e.Search(context.Background(), SearchRequest{DatasetID: ds, Query: "出差住宿标准"}); err != nil || rankOf(rs, "doc-reimburse") != 1 {
		t.Fatalf("fallback: %v %v", err, docsOf(rs))
	}
}

func TestEmbeddingRetryAndFailure(t *testing.T) {
	store := newMemStore()
	emb := &mockEmbedder{dim: 32, key: "k", fails: 2}
	e := newTestEngine(store, &mockModels{emb: emb})
	ctx := context.Background()
	ds, _ := e.CreateDataset(ctx)
	if _, err := e.IndexDocument(ctx, IndexRequest{DatasetID: ds, DocID: "ok", Title: "t", Markdown: "能重试成功", ACL: DocACL{Open: true}}); err != nil {
		t.Fatalf("two transient failures should be retried: %v", err)
	}
	emb.fails = 10
	_, err := e.IndexDocument(ctx, IndexRequest{DatasetID: ds, DocID: "bad", Title: "t", Markdown: "一直失败", ACL: DocACL{Open: true}})
	if err == nil {
		t.Fatal("expected failure")
	}
	docs, _ := e.GetDocuments(ctx, ds, []string{"ok", "bad"})
	st := map[string]DocRecord{}
	for _, d := range docs {
		st[d.ID] = d
	}
	if st["ok"].Status != StatusSucceeded || st["bad"].Status != StatusFailed || !strings.Contains(st["bad"].Message, "向量模型") {
		t.Fatalf("statuses: %+v", st)
	}
}

func TestModelMismatchIsRejected(t *testing.T) {
	store := newMemStore()
	models := &mockModels{emb: &mockEmbedder{dim: 32, key: "model-a"}}
	e := newTestEngine(store, models)
	ctx := context.Background()
	ds, _ := e.CreateDataset(ctx)
	if _, err := e.IndexDocument(ctx, IndexRequest{DatasetID: ds, DocID: "1", Title: "t", Markdown: "第一篇", ACL: DocACL{Open: true}}); err != nil {
		t.Fatal(err)
	}
	for _, emb := range []*mockEmbedder{{dim: 32, key: "model-b"}, {dim: 64, key: "model-a"}} {
		models.emb = emb
		_, err := e.IndexDocument(ctx, IndexRequest{DatasetID: ds, DocID: "2", Title: "t", Markdown: "第二篇", ACL: DocACL{Open: true}})
		if !errors.Is(err, ErrModelMismatch) {
			t.Fatalf("%s/%d: want ErrModelMismatch, got %v", emb.key, emb.dim, err)
		}
	}
	// searching with another model never compares vectors of different
	// spaces; keyword recall still answers
	models.emb = &mockEmbedder{dim: 64, key: "model-b"}
	_, rs, err := e.Search(ctx, SearchRequest{DatasetID: ds, Query: "第一篇"})
	if err != nil || rankOf(rs, "1") != 1 {
		t.Fatalf("keyword fallback: %v %v", err, docsOf(rs))
	}
}

func TestNoEmbeddingModel(t *testing.T) {
	e := newTestEngine(newMemStore(), &mockModels{embErr: ErrNoEmbeddingModel})
	ctx := context.Background()
	ds, _ := e.CreateDataset(ctx)
	_, err := e.IndexDocument(ctx, IndexRequest{DatasetID: ds, Title: "t", Markdown: "内容", ACL: DocACL{Open: true}})
	if !errors.Is(err, ErrNoEmbeddingModel) {
		t.Fatal(err)
	}
}

// Two engines on one store stand for the api and consumer processes.
func TestOtherProcessUpdatesAreSeen(t *testing.T) {
	store := newMemStore()
	models := &mockModels{emb: &mockEmbedder{dim: 64, key: "k"}}
	consumer := newTestEngine(store, models)
	api := newTestEngine(store, models)
	ctx := context.Background()
	ds, _ := consumer.CreateDataset(ctx)
	_, _ = consumer.IndexDocument(ctx, IndexRequest{DatasetID: ds, DocID: "a", Title: "考勤", Markdown: "打卡时间九点", ACL: DocACL{Open: true}})
	// the api's background loop (Start) does this every SyncInterval
	sync := func() {
		t.Helper()
		if err := api.SyncNow(ctx); err != nil {
			t.Fatal(err)
		}
	}

	if _, rs, _ := api.Search(ctx, SearchRequest{DatasetID: ds, Query: "打卡时间"}); rankOf(rs, "a") != 1 {
		t.Fatalf("initial load: %v", docsOf(rs))
	}
	// new document, updated document, permission change, deletion
	_, _ = consumer.IndexDocument(ctx, IndexRequest{DatasetID: ds, DocID: "b", Title: "加班", Markdown: "加班调休规则", ACL: DocACL{Open: true}})
	_, _ = consumer.IndexDocument(ctx, IndexRequest{DatasetID: ds, DocID: "a", Title: "考勤", Markdown: "打卡时间改为九点半", ACL: DocACL{Open: true}})
	sync()
	if _, rs, _ := api.Search(ctx, SearchRequest{DatasetID: ds, Query: "加班调休"}); rankOf(rs, "b") != 1 {
		t.Fatalf("new doc not seen: %v", docsOf(rs))
	}
	if _, rs, _ := api.Search(ctx, SearchRequest{DatasetID: ds, Query: "九点半"}); len(rs) == 0 || !strings.Contains(rs[0].Content, "九点半") {
		t.Fatalf("updated doc not seen: %v", rs)
	}
	_ = consumer.SetDocumentACL(ctx, ds, "b", DocACL{Groups: []int{1}})
	sync()
	if _, rs, _ := api.Search(ctx, SearchRequest{DatasetID: ds, Query: "加班调休"}); rankOf(rs, "b") != 0 {
		t.Fatalf("acl change not applied: %v", docsOf(rs))
	}
	_ = consumer.DeleteDocuments(ctx, ds, []string{"a"})
	sync()
	if _, rs, _ := api.Search(ctx, SearchRequest{DatasetID: ds, Query: "打卡时间"}); rankOf(rs, "a") != 0 {
		t.Fatalf("deleted doc still found: %v", docsOf(rs))
	}
	idx := api.loaded(ds)
	if s := idx.stats(); s.Docs != 1 {
		t.Fatalf("api index should hold 1 doc, has %+v", s)
	}
	// dataset deleted elsewhere: the api drops its index
	_ = consumer.DeleteDataset(ctx, ds)
	sync()
	_, _, _ = api.Search(ctx, SearchRequest{DatasetID: ds, Query: "x"})
	if api.loaded(ds) != nil && api.loaded(ds).stats().Docs != 0 {
		t.Fatal("deleted dataset still loaded")
	}
}

func TestDatabaseDownFailsFastAndRecovers(t *testing.T) {
	store := newMemStore()
	e := newTestEngine(store, &mockModels{emb: &mockEmbedder{dim: 32, key: "k"}})
	e.cfg.LoadRetryAfter = time.Hour
	ctx := context.Background()
	ds, _ := e.CreateDataset(ctx)
	_, _ = e.IndexDocument(ctx, IndexRequest{DatasetID: ds, DocID: "a", Title: "t", Markdown: "数据库", ACL: DocACL{Open: true}})

	store.failNext = errors.New("connection refused")
	if _, _, err := e.Search(ctx, SearchRequest{DatasetID: ds, Query: "数据库"}); err == nil {
		t.Fatal("load error expected")
	}
	before := store.calls
	if _, _, err := e.Search(ctx, SearchRequest{DatasetID: ds, Query: "数据库"}); err == nil {
		t.Fatal("should fail fast while backing off")
	}
	if store.calls-before > 2 {
		t.Fatalf("backing off must not hit the store again for the load (%d calls)", store.calls-before)
	}
	e.cfg.LoadRetryAfter = time.Nanosecond
	if _, rs, err := e.Search(ctx, SearchRequest{DatasetID: ds, Query: "数据库"}); err != nil || len(rs) != 1 {
		t.Fatalf("recovery: %v %v", err, rs)
	}
	// the permission check reads the database; if that fails, nothing is returned
	store.failNext, store.failN = errors.New("timeout"), 1
	if _, rs, err := e.Search(ctx, SearchRequest{DatasetID: ds, Query: "数据库"}); err == nil || len(rs) != 0 {
		t.Fatalf("must fail closed: %v %v", err, rs)
	}
}

func TestSingleCharacterQuery(t *testing.T) {
	e := newTestEngine(newMemStore(), &mockModels{emb: &mockEmbedder{dim: 64, key: "k"}})
	ctx := context.Background()
	ds, _ := e.CreateDataset(ctx)
	_, _ = e.IndexDocument(ctx, IndexRequest{DatasetID: ds, DocID: "lock", Title: "门禁", Markdown: "门锁坏了请找行政", ACL: DocACL{Open: true}})
	_, _ = e.IndexDocument(ctx, IndexRequest{DatasetID: ds, DocID: "other", Title: "食堂", Markdown: "午饭十二点开始", ACL: DocACL{Open: true}})
	_, rs, _ := e.Search(ctx, SearchRequest{DatasetID: ds, Query: "锁"})
	if rankOf(rs, "lock") != 1 {
		t.Fatalf("单字检索: %v", docsOf(rs))
	}
}

func TestWarmupLoadsInBatches(t *testing.T) {
	store := newMemStore()
	models := &mockModels{emb: &mockEmbedder{dim: 16, key: "k"}}
	w := newTestEngine(store, models)
	ctx := context.Background()
	ds, _ := w.CreateDataset(ctx)
	for i := 0; i < 30; i++ {
		_, _ = w.IndexDocument(ctx, IndexRequest{DatasetID: ds, Title: "t", Markdown: strings.Repeat("段落内容。\n\n", 3), ACL: DocACL{Open: true}})
	}
	r := NewEngine(store, models, testLogger(), Config{LoadBatch: 7, LoadPause: -1})
	if err := r.Warmup(ctx); err != nil {
		t.Fatal(err)
	}
	docs, chunks, _ := r.Stats()
	if docs != 30 || chunks != 30 {
		t.Fatalf("warmup loaded %d docs %d chunks", docs, chunks)
	}
}

// staticAuthority publishes every document with the given ACL.
type staticAuthority struct{ acl DocACL }

func (a staticAuthority) DocACLs(_ context.Context, _ string, ids []string) (map[string]DocACL, error) {
	out := map[string]DocACL{}
	for _, id := range ids {
		out[id] = a.acl
	}
	return out, nil
}

// L-f: the authority knows groups but not tags; a tag filter in the request
// must not hide every document.
func TestTagsFilterWithAuthority(t *testing.T) {
	e := newTestEngine(newMemStore(), &mockModels{emb: &mockEmbedder{dim: 64, key: "k"}})
	e.SetAuthority(staticAuthority{acl: DocACL{Open: true}})
	ctx := context.Background()
	ds, _ := e.CreateDataset(ctx)
	_, _ = e.IndexDocument(ctx, IndexRequest{DatasetID: ds, DocID: "a", Title: "部署手册", Markdown: "部署步骤一二三", ACL: DocACL{Open: true, Tags: []string{"ops"}}})
	_, _ = e.IndexDocument(ctx, IndexRequest{DatasetID: ds, DocID: "b", Title: "部署手册 v2", Markdown: "部署步骤四五六", ACL: DocACL{Open: true, Tags: []string{"dev"}}})
	_, rs, _ := e.Search(ctx, SearchRequest{DatasetID: ds, Query: "部署步骤", Access: Access{Tags: []string{"dev"}}})
	if got := docsOf(rs); len(got) != 1 || got[0] != "b" {
		t.Fatalf("tag filter with authority: %v", got)
	}
	// groups still come from the authority
	e.SetAuthority(staticAuthority{acl: DocACL{Groups: []int{3}}})
	if _, rs, _ := e.Search(ctx, SearchRequest{DatasetID: ds, Query: "部署步骤", Access: Access{Groups: []int{4}, Tags: []string{"dev"}}}); len(rs) != 0 {
		t.Fatalf("authority groups ignored: %v", docsOf(rs))
	}
}

// repeatingModels fail and, like some services, repeat what they were sent.
type repeatingModels struct{ mockEmbedder }

func (m *repeatingModels) fail(sent ...any) error {
	b, _ := json.Marshal(sent)
	return fmt.Errorf("status code: 422, message: invalid input: %s", b)
}

func (m *repeatingModels) Embed(_ context.Context, texts []string) ([][]float32, error) {
	return nil, m.fail(texts)
}

func (m *repeatingModels) Rerank(_ context.Context, query string, docs []string) ([]float64, error) {
	return nil, m.fail(query, docs)
}

// What a model service answers is not logged when it fails: it may repeat what
// was searched for and the texts of documents.
func TestSearchTextNotLogged(t *testing.T) {
	models := &mockModels{emb: &mockEmbedder{dim: 64, key: "k"}}
	e := newTestEngine(newMemStore(), models)
	ds := indexQA(t, e, loadQA(t))
	var logs bytes.Buffer
	e.log = slog.New(slog.NewTextHandler(&logs, nil))
	failing := &repeatingModels{mockEmbedder{dim: 64, key: "k"}}
	models.emb, models.rr = failing, failing
	const query = `出差报销 "怎么" 申请`
	_, found, err := e.Search(context.Background(), SearchRequest{DatasetID: ds, Query: query, MaxPerDoc: 1})
	if err != nil || len(found) < 2 {
		t.Fatalf("found %d: %v", len(found), err)
	}
	s := logs.String()
	if !strings.Contains(s, "rerank failed") || !strings.Contains(s, "embedding the query failed") || strings.Count(s, "status 422") != 2 {
		t.Errorf("logged: %s", s)
	}
	for _, text := range []string{"invalid input", "怎么", "申请", found[0].Content} {
		if strings.Contains(s, text) {
			t.Errorf("logged %q: %s", text, s)
		}
	}
}
