package builtin

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"testing"
)

// rerankFunc is a rerank model made of one function; it keeps what it was
// asked last.
type rerankFunc struct {
	score func(i int, doc string) float64
	got   []string
}

func (r *rerankFunc) Rerank(_ context.Context, _ string, docs []string) ([]float64, error) {
	r.got = docs
	out := make([]float64, len(docs))
	for i, d := range docs {
		out[i] = r.score(i, d)
	}
	return out, nil
}

// docSearch runs the document search as the front end does and checks what
// holds for every result: at most 10 documents, each once, direct matches
// first.
func docSearch(t testing.TB, e *Engine, ds, query string, acc Access) []Result {
	t.Helper()
	_, rs, err := e.Search(context.Background(), SearchRequest{DatasetID: ds, Query: query, Threshold: 0.2, Access: acc, DocSearch: true})
	if err != nil {
		t.Fatalf("%q: %v", query, err)
	}
	if len(rs) > 10 {
		t.Errorf("%q: %d results", query, len(rs))
	}
	seen := map[string]bool{}
	for i, r := range rs {
		if seen[r.DocID] {
			t.Errorf("%q: %s listed twice", query, r.DocID)
		}
		seen[r.DocID] = true
		if r.Direct && i > 0 && !rs[i-1].Direct {
			t.Errorf("%q: direct match %s after a similar one", query, r.DocID)
		}
	}
	return rs
}

func directOf(rs []Result) []string {
	out := []string{}
	for _, r := range rs {
		if r.Direct {
			out = append(out, r.DocID)
		}
	}
	return out
}

// Every kind of vector, without a rerank model and with one that likes the
// documents about something else best.
func TestDocSearchKindsOfQueries(t *testing.T) {
	docs := searchCorpus(t)
	questions := loadQA(t).Questions
	for _, kind := range vectorKinds {
		for _, reranked := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, rerank %v", kind, reranked), func(t *testing.T) {
				emb := newVectors(kind)
				models := &mockModels{emb: emb}
				if reranked {
					models.rr = &rerankFunc{score: func(_ int, doc string) float64 { return float64(strings.Count(doc, "系统")) }}
				}
				e := newTestEngine(newMemStore(), models)
				ds := indexCorpus(t, e, docs)
				emb.down = kind == "embedding down"

				for _, q := range []string{"查无此词9xq", "asdfqwer", "zxcv1234", "啊啊啊", "龘靐齉"} {
					rs := docSearch(t, e, ds, q, Access{})
					if d := directOf(rs); len(d) != 0 {
						t.Errorf("%q matches nothing, got direct matches %v", q, d)
					}
					// without vectors only words count, and there are none
					if emb.down && len(rs) != 0 {
						t.Errorf("%q: %v listed although none of the words is in them", q, docsOf(rs))
					}
				}
				for q, want := range map[string]string{
					"请假制度":                  "doc-leave", // whole titles
					"支付网关回滚说明":              "sys-25",
					"PandaWiki 部署：Redis 配置": "doc-redis",
					"无线网络":                  "doc-wifi", // parts of titles
					"打印机故障":                 "doc-printer",
					"入职须知":                  "doc-onboard",
					"网关回滚说明":                "sys-25",
				} {
					rs := docSearch(t, e, ds, q, Access{})
					if len(rs) == 0 || rs[0].DocID != want || !rs[0].Direct {
						t.Errorf("%q: want %s first, got %v (direct %v)", q, want, docsOf(rs), directOf(rs))
					}
				}
				for _, q := range questions {
					if rs := docSearch(t, e, ds, q.Q, Access{}); !slices.Contains(directOf(rs), q.Expect) ||
						!reranked && rs[0].DocID != q.Expect {
						t.Errorf("%q: want %s, got %v (direct %v)", q.Q, q.Expect, docsOf(rs), directOf(rs))
					}
				}
			})
		}
	}
}

// Case, width, spaces, punctuation, single characters, short words and
// very long questions.
func TestDocSearchSpellings(t *testing.T) {
	emb := newVectors("high baseline")
	e := newTestEngine(newMemStore(), &mockModels{emb: emb})
	ds := indexCorpus(t, e, append(searchCorpus(t),
		corpusDoc{"docker", "Docker 部署指南", "用容器运行服务的步骤。"},
		corpusDoc{"wide", "ＯＡ 使用手册（２０２６）", "登录 ＯＡ 后点击ＥＲＰ图标。"},
		corpusDoc{"email", "Email 签名规范", "邮件签名的格式要求。"},
		corpusDoc{"ai", "AI 助手介绍", "可以回答问题。"},
		corpusDoc{"cpp", "C++ 编码规范", "命名和缩进。"},
		corpusDoc{"c", "C 语言入门", "指针和数组。"},
		corpusDoc{"deploy", "Deployment checklist", "Before you ship."},
		corpusDoc{"handbook", "《员工手册》第 3 版", "行为准则。"},
	))
	for q, want := range map[string]string{
		"docker部署":  "docker",
		"DOCKER 部署": "docker",
		"ｄｏｃｋｅｒ":    "docker",
		"oa使用手册":    "wide",
		"OA":        "wide",
		"2026":      "wide",
		"erp":       "wide", // full-width in the text only
		"ＥＲＰ":       "wide",
		"ai":        "ai",
		"AI助手":      "ai",
		"c++":       "cpp",
		"deploy":    "deploy",
		"员工 手册":     "handbook",
		"《员工手册》":    "handbook",
		"员工手册第3版":   "handbook",
		"锁":         "doc-vpn", // one character of the text
		"  请假制度？ ":  "doc-leave",
		"请假、制度":     "doc-leave",
		"E-1043":    "doc-printer",
		"请问差旅报销流程里出差住宿标准是多少？我下周要去上海出差三天，住宿费和交通费分别能报多少，发票有什么要求，报销单最晚要在多少天内提交？": "doc-reimburse",
		strings.Repeat("Redis 的连接地址、密码、键前缀 REDIS_KEY_PREFIX 和数据库编号怎么配置？", 60): "doc-redis",
	} {
		rs := docSearch(t, e, ds, q, Access{})
		if len(rs) == 0 || rs[0].DocID != want || !rs[0].Direct {
			t.Errorf("%.40q: want %s first, got %v (direct %v)", q, want, docsOf(rs), directOf(rs))
		}
	}
	for q, not := range map[string]string{"ai": "email", "c++": "c", "C#": "c"} {
		if d := directOf(docSearch(t, e, ds, q, Access{})); slices.Contains(d, not) {
			t.Errorf("%q: %s is no direct match: %v", q, not, d)
		}
	}
	for _, q := range []string{"？？？", "...", "***", "+", "🚀", "　"} {
		if rs := docSearch(t, e, ds, q, Access{}); len(rs) != 0 {
			t.Errorf("%q: nothing to search for, got %v", q, docsOf(rs))
		}
	}
	// everyday words alone are looked for like any other
	if d := directOf(docSearch(t, e, ds, "可以", Access{})); !slices.Contains(d, "ai") {
		t.Errorf("可以: %v", d)
	}
}

func TestDocQueryInTitle(t *testing.T) {
	for _, c := range []struct {
		query, title string
		want         bool
	}{
		{"制度", "请假制度", true},
		{"请假制度", "制度", false},
		{"部署 手册", "部署手册", true},
		{"部署手册", "部署 手册", true},
		{"手册2026", "员工手册（2026）", true},
		{"日报", "工作日 报告", false}, // two words of the title
		{"日报", "日报模板", true},
		{"sql", "MySQL 配置", true},
		{"my sql", "MySQL 配置", true},
		{"v2", "部署手册v2", true},
		{"v2", "部署手册 v20", false},
		{"10", "第10章", true},
		{"10", "2010 年度总结", false},
		{"IT", "Edit 权限", false},
		{"IT", "it 支持", true},
	} {
		if got := newDocQuery(c.query).inTitle(normalizeText(c.title)); got != c.want {
			t.Errorf("%q in %q: %v", c.query, c.title, got)
		}
	}
}

// A document whose title is what was typed is listed first even when the
// rerank model never gets it, because more than 30 others score better; and
// the others keep the order the model gave them.
func TestDocSearchTitleBeyondRerank(t *testing.T) {
	var docs []corpusDoc
	for i := range 50 {
		docs = append(docs, corpusDoc{fmt.Sprintf("body-%02d", i), fmt.Sprintf("系统 %d 的说明", i), strings.Repeat("网关回滚 ", 5+i%3)})
	}
	docs = append(docs, corpusDoc{"titled", "网关回滚", strings.Repeat("这一段写的是别的事情，和标题没有关系。", 25)})
	for _, kind := range vectorKinds {
		emb := newVectors(kind)
		rr := &rerankFunc{score: func(i int, _ string) float64 { return float64(i * 7 % 30) }}
		e := newTestEngine(newMemStore(), &mockModels{emb: emb, rr: rr})
		ds := indexCorpus(t, e, docs)
		emb.down = kind == "embedding down"
		rs := docSearch(t, e, ds, "网关回滚", Access{})
		if len(rr.got) != 30 {
			t.Fatalf("%s: %d texts reranked", kind, len(rr.got))
		}
		if slices.ContainsFunc(rr.got, func(s string) bool { return strings.HasPrefix(s, "网关回滚\n") }) {
			t.Fatalf("%s: the document is among the reranked ones, the test shows nothing", kind)
		}
		if len(rs) != 10 || rs[0].DocID != "titled" || len(directOf(rs)) != 10 {
			t.Fatalf("%s: got %v (direct %v)", kind, docsOf(rs), directOf(rs))
		}
		for i, r := range rs[1:] {
			if want := float64(29 - i); r.Score != want {
				t.Errorf("%s: result %d has score %v, want %v", kind, i+2, r.Score, want)
			}
		}
	}
}

// openAuthority lists the documents whose id starts with "open-".
type openAuthority struct {
	staticAuthority
	asked []string
	err   error
}

func (a *openAuthority) ListableDocs(_ context.Context, _ string, ids []string, _ []int) (map[string]bool, error) {
	a.asked = ids
	out := map[string]bool{}
	for _, id := range ids {
		out[id] = strings.HasPrefix(id, "open-")
	}
	return out, a.err
}

// Documents the searcher may not open take no place, however well and
// however many of them match.
func TestDocSearchHiddenDocumentsTakeNoPlace(t *testing.T) {
	var docs []corpusDoc
	for i := range 200 {
		docs = append(docs, corpusDoc{fmt.Sprintf("hidden-%03d", i), "网关回滚", "网关回滚 网关回滚"})
	}
	for i := range 12 {
		docs = append(docs, corpusDoc{fmt.Sprintf("open-%02d", i), fmt.Sprintf("运维记录 %d", i), "先检查服务，再执行网关回滚，最后通知负责人。"})
	}
	docs = append(docs, corpusDoc{"open-title", "网关回滚", "见附件。"})
	for _, kind := range vectorKinds {
		emb := newVectors(kind)
		store := newMemStore()
		e := newTestEngine(store, &mockModels{emb: emb})
		authority := &openAuthority{staticAuthority: staticAuthority{acl: DocACL{Open: true}}}
		e.SetAuthority(authority)
		ds := indexCorpus(t, e, docs)
		emb.down = kind == "embedding down"
		rs := docSearch(t, e, ds, "网关回滚", Access{})
		if len(rs) != 10 || rs[0].DocID != "open-title" || len(directOf(rs)) != 10 {
			t.Errorf("%s: got %v", kind, docsOf(rs))
		}
		if len(authority.asked) > 500 {
			t.Errorf("%s: %d documents checked, more than one statement", kind, len(authority.asked))
		}
		for _, r := range rs {
			if !strings.HasPrefix(r.DocID, "open-") {
				t.Errorf("%s: %s listed", kind, r.DocID)
			}
		}
		// the check failing: nothing is listed
		authority.err = errors.New("database gone")
		if _, rs, err := e.Search(context.Background(), SearchRequest{DatasetID: ds, Query: "网关回滚", DocSearch: true}); err == nil || len(rs) != 0 {
			t.Errorf("%s: %v %v", kind, err, docsOf(rs))
		}
	}
}

// Permissions of the index, tags and a changed title.
func TestDocSearchFollowsTheIndex(t *testing.T) {
	e := newTestEngine(newMemStore(), &mockModels{emb: newVectors("high baseline")})
	ctx := context.Background()
	ds := indexCorpus(t, e, []corpusDoc{{"a", "旧标题甲", "正文"}, {"b", "别的文档", "内容"}})
	index := func(id, title string, acl DocACL) {
		t.Helper()
		if _, err := e.IndexDocument(ctx, IndexRequest{DatasetID: ds, DocID: id, Title: title, Markdown: "正文", ACL: acl}); err != nil {
			t.Fatal(err)
		}
	}
	docSearch(t, e, ds, "x", Access{}) // loads the index
	index("a", "新标题乙", DocACL{Open: true})
	index("c", "新标题丙", DocACL{Groups: []int{3}, Tags: []string{"ops"}})
	if d := directOf(docSearch(t, e, ds, "旧标题甲", Access{})); slices.Contains(d, "b") || slices.Contains(d, "c") {
		t.Errorf("旧标题甲: %v", d)
	}
	if d := directOf(docSearch(t, e, ds, "新标题", Access{})); !slices.Equal(d, []string{"a"}) {
		t.Errorf("anonymous: %v", d)
	}
	if d := directOf(docSearch(t, e, ds, "新标题", Access{Groups: []int{3}})); len(d) != 2 {
		t.Errorf("group 3: %v", d)
	}
	if d := docsOf(docSearch(t, e, ds, "新标题", Access{Groups: []int{3}, Tags: []string{"ops"}})); !slices.Equal(d, []string{"c"}) {
		t.Errorf("group 3, tag ops: %v", d)
	}
}

// BenchmarkSearch compares the document search with the retrieval for
// answers on 2,000 documents / 10,000 chunks of 1024 dimensions:
//
//	go test ./store/rag/builtin -run '^$' -bench Search -benchmem
func BenchmarkSearch(b *testing.B) {
	const dim = 1024
	store := newMemStore()
	emb := &embedFunc{key: "bench", fn: func(s string) []float32 { return hashEmbed(s, dim) }}
	e := NewEngine(store, &mockModels{emb: emb}, testLogger(), Config{LoadPause: -1})
	ctx := context.Background()
	r := rand.New(rand.NewSource(7))
	vocab := []rune(benchWords)
	text := func(n int) string {
		out := make([]rune, n)
		for i := range out {
			out[i] = vocab[r.Intn(len(vocab))]
		}
		return string(out)
	}
	ds := "bench"
	if _, err := store.ClaimDatasetModel(ctx, ds, emb.key, dim); err != nil {
		b.Fatal(err)
	}
	for d := range 2000 {
		doc := &DocRecord{ID: fmt.Sprintf("doc-%04d", d), DatasetID: ds, Title: text(12), ACL: DocACL{Open: true}, Status: StatusSucceeded}
		var chunks []ChunkRecord
		for i := range 5 {
			content := text(600)
			q := quantize(hashEmbed(content, dim))
			f := newBloom(termSet(doc.Title, content))
			chunks = append(chunks, ChunkRecord{Seq: i, Content: content, Q: q.q, QScale: q.scale, Terms: f.bits, TermCount: int(f.terms), TermFormat: termFormat})
		}
		if err := errors.Join(store.SaveDocStatus(ctx, doc), store.PublishDoc(ctx, doc, chunks)); err != nil {
			b.Fatal(err)
		}
	}
	if err := e.Warmup(ctx); err != nil {
		b.Fatal(err)
	}
	for name, q := range map[string]string{"word": text(2), "question": text(20), "long": text(300)} {
		for _, docs := range []bool{false, true} {
			b.Run(fmt.Sprintf("%s/documents=%v", name, docs), func(b *testing.B) {
				b.ReportAllocs()
				for range b.N {
					if _, _, err := e.Search(ctx, SearchRequest{DatasetID: ds, Query: q, Threshold: 0.2, DocSearch: docs}); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}

// the characters the benchmark texts are made of
const benchWords = "一是在不了有和人这中大为上个国我以要他时来用们生到作地于出就分对成会可主发年动同工也能下过子说产种面而方后多定行学法所民得经十三之进着等部度家电力里如水化高自二理起小物现实加量都两体制机当使点从业本去把性好应开它合还因由其些然前外天政四日那社义事平形相全表间样与关各重新线内数正心反你明看原又么利比或但质气第向道命此变条只没结解问意建月公无系军很情者最立代想已通并提直题党程展五果料象员革位入常文总次品式活设及管特件长求"
