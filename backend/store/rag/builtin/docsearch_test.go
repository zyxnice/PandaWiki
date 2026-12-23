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

// listable returns SearchRequest.ListableDocs for a searcher who may open
// the documents of ds that open accepts.
func listable(t testing.TB, e *Engine, ds string, open func(id string) bool) func(context.Context) (map[string]bool, error) {
	t.Helper()
	docs, err := e.store.LoadDocs(context.Background(), ds, "", 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]bool{}
	for _, d := range docs {
		out[d.ID] = open(d.ID)
	}
	return func(context.Context) (map[string]bool, error) { return out, nil }
}

func everything(string) bool { return true }

// docSearch runs the document search as the front end does and checks what
// holds for every result: at most 10 documents, each once, direct matches
// first.
func docSearch(t testing.TB, e *Engine, ds, query string, acc Access) []Result {
	t.Helper()
	return docSearchOf(t, e, ds, query, acc, everything)
}

// docSearchOf is docSearch for a searcher who may open the documents that
// open accepts.
func docSearchOf(t testing.TB, e *Engine, ds, query string, acc Access, open func(id string) bool) []Result {
	t.Helper()
	_, rs, err := e.Search(context.Background(), SearchRequest{DatasetID: ds, Query: query, Threshold: 0.2, Access: acc, ListableDocs: listable(t, e, ds, open)})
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
		if !r.Direct && r.Cosine != 0 && r.Cosine < 0.2 { // 0: no vectors
			t.Errorf("%q: %s listed with a similarity of %v", query, r.DocID, r.Cosine)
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
// rerank model never gets it, because more than 30 others score better, and
// when more others than are scored at all (60 by vector, 60 by keywords)
// contain the words more often; and the others keep the order the model gave
// them.
func TestDocSearchTitleBeyondRerank(t *testing.T) {
	var docs []corpusDoc
	for i := range 150 {
		docs = append(docs, corpusDoc{fmt.Sprintf("body-%03d", i), fmt.Sprintf("系统 %d 的说明", i), strings.Repeat("网关回滚 ", 5+i%3)})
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

// Of a document two chunks may be candidates, the one closest to the search
// text and the one with the words. It is a direct match whichever of them the
// rerank model puts first.
func TestDocSearchBestChunkDecides(t *testing.T) {
	for _, first := range []string{"接近的一段", "字面的一段"} {
		emb := &embedFunc{key: "two chunks", fn: func(s string) []float32 {
			if s == "网关回滚" || strings.Contains(s, "接近的一段") {
				return []float32{1, 0}
			}
			return []float32{0.5, 0.8}
		}}
		rr := &rerankFunc{score: func(_ int, doc string) float64 { return float64(strings.Count(doc, first)) }}
		e := newTestEngine(newMemStore(), &mockModels{emb: emb, rr: rr})
		ds := indexCorpus(t, e, []corpusDoc{
			{"both", "值班记录", "## 一\n\n接近的一段。" + strings.Repeat("别的事情。", 100) + "\n\n## 二\n\n字面的一段，先执行网关回滚。" + strings.Repeat("其他内容。", 100)},
			{"similar", "食堂菜单", "接近的一段，周一到周五的午饭。"},
		})
		rs := docSearch(t, e, ds, "网关回滚", Access{})
		if len(rr.got) != 3 {
			t.Fatalf("%d texts reranked, want two of one document and one of the other", len(rr.got))
		}
		if !slices.Equal(docsOf(rs), []string{"both", "similar"}) || !slices.Equal(directOf(rs), []string{"both"}) || !strings.Contains(rs[0].Content, first) {
			t.Errorf("%s first: got %v (direct %v)", first, docsOf(rs), directOf(rs))
		}
	}
}

// Documents the searcher may not open take no place, however well and
// however many of them match.
func TestDocSearchHiddenDocumentsTakeNoPlace(t *testing.T) {
	isOpen := func(id string) bool { return strings.HasPrefix(id, "open-") }
	for _, hidden := range []int{200, 1000} {
		var docs []corpusDoc
		for i := range hidden {
			docs = append(docs, corpusDoc{fmt.Sprintf("hidden-%04d", i), "网关回滚", "网关回滚 网关回滚"})
		}
		for i := range 12 {
			docs = append(docs, corpusDoc{fmt.Sprintf("open-%02d", i), fmt.Sprintf("运维记录 %d", i), "先检查服务，再执行网关回滚，最后通知负责人。"})
		}
		docs = append(docs, corpusDoc{"open-title", "网关回滚", "见附件。"})
		for _, kind := range vectorKinds {
			emb := newVectors(kind)
			e := newTestEngine(newMemStore(), &mockModels{emb: emb})
			ds := indexCorpus(t, e, docs)
			emb.down = kind == "embedding down"
			rs := docSearchOf(t, e, ds, "网关回滚", Access{}, isOpen)
			if len(rs) != 10 || rs[0].DocID != "open-title" || len(directOf(rs)) != 10 {
				t.Errorf("%s, %d hidden: got %v", kind, hidden, docsOf(rs))
			}
			for _, r := range rs {
				if !isOpen(r.DocID) {
					t.Errorf("%s, %d hidden: %s listed", kind, hidden, r.DocID)
				}
			}
			// what may be opened cannot be read: nothing is listed
			failing := func(context.Context) (map[string]bool, error) { return nil, errors.New("database gone") }
			if _, rs, err := e.Search(context.Background(), SearchRequest{DatasetID: ds, Query: "网关回滚", ListableDocs: failing}); err == nil || len(rs) != 0 {
				t.Errorf("%s: %v %v", kind, err, docsOf(rs))
			}
		}
	}
}

// What is in documents the searcher may not see changes nothing in what the
// search answers: not which documents it lists, not their order, and not
// whether they count as direct matches. Otherwise a visitor could find out,
// word by word, what a closed document is about.
func TestDocSearchTellsNothingAboutHiddenDocuments(t *testing.T) {
	const words = "薪酬调整方案 青鸟项目 并购 裁员名单"
	hidden := corpusDoc{"closed", "薪酬调整方案", ""}
	for i := range 80 { // as many chunks as all others together
		hidden.body += fmt.Sprintf("## 第 %d 节\n\n%s\n\n", i, strings.Repeat(words+"，投影仪和班车都不要了。", 30))
	}
	open := append(searchCorpus(t),
		corpusDoc{"proj-a", "投影仪使用说明", "先接电源，再选信号源。"},
		corpusDoc{"proj-b", "会议室投影仪借用", "到前台登记。"},
		corpusDoc{"bus", "班车时刻表", "早上七点半发车。"},
	)
	var queries []string
	for _, known := range []string{"投影", "班车", "投影仪 说明", "支付网关"} {
		for _, probe := range []string{"薪酬", "青鸟", "并购", "裁员", "薪酬调整方案", "股权", "白虎", "朱雀"} {
			queries = append(queries, known+" "+probe, known+probe, "请问"+known+"的"+probe+"在哪里")
		}
	}
	for _, kind := range vectorKinds {
		// acl of the hidden document in the index; nil: there is no such document
		answers := func(acl *DocACL, mayOpen func(id string) bool) map[string]string {
			emb := newVectors(kind)
			e := newTestEngine(newMemStore(), &mockModels{emb: emb})
			ds := indexCorpus(t, e, open)
			if acl != nil {
				if _, err := e.IndexDocument(context.Background(), IndexRequest{DatasetID: ds, DocID: hidden.id, Title: hidden.title, Markdown: hidden.body, ACL: *acl}); err != nil {
					t.Fatal(err)
				}
			}
			emb.down = kind == "embedding down"
			out := map[string]string{}
			for _, q := range queries {
				var b strings.Builder
				for _, r := range docSearchOf(t, e, ds, q, Access{}, mayOpen) {
					fmt.Fprintf(&b, "%s %v %v; ", r.DocID, r.Direct, r.Score)
				}
				out[q] = b.String()
			}
			// what the weights and scores are made of
			ids, _ := listable(t, e, ds, mayOpen)(context.Background())
			res := e.loaded(ds).searchDocs(nil, newDocQuery("投影薪酬"), Access{}, ids, 60, 60)
			out["statistics"] = fmt.Sprintf("%v chunks of %.6f terms, %.6f", res.n, res.avgLen, res.df)
			return out
		}
		without := answers(nil, everything)
		for name, h := range map[string]struct {
			acl     DocACL
			mayOpen func(id string) bool
		}{
			"closed":      {DocACL{Groups: []int{}}, everything},
			"page closed": {DocACL{Open: true}, func(id string) bool { return id != hidden.id }},
		} {
			with := answers(&h.acl, h.mayOpen)
			differ := 0
			for q := range with {
				if with[q] != without[q] {
					if differ++; differ <= 3 {
						t.Errorf("%s: %q\nwith the document (%s) %s\nwithout it %s", kind, q, name, with[q], without[q])
					}
				}
			}
			if differ > 0 {
				t.Errorf("%s: %d of %d searches tell that the document (%s) is there", kind, differ, len(with), name)
			}
		}
	}
}

// Many everyday words contain a character that is also a function word
// (请假, 会议, 地址, 个人, 办公, 功能 …). Searching for such a word together
// with a more general one finds the document about the word, not the ones
// that only share the general one.
func TestDocSearchFunctionCharactersInWords(t *testing.T) {
	docs := slices.DeleteFunc(searchCorpus(t), func(d corpusDoc) bool { return !strings.HasPrefix(d.id, "sys-") })
	for _, title := range []string{"采购审批流程", "合同审批流程", "差旅报销流程", "个人信息变更", "合同变更", "供应商信息登记", "访客登记",
		"公司地址与交通", "会议室预订", "请假制度", "食堂菜单"} {
		docs = append(docs, corpusDoc{title, title, title + "的具体内容见附件。"})
	}
	expect := map[string]string{
		"请假审批": "请假制度", "请假流程": "请假制度", "如何请假登记": "请假制度", "请假怎么登记": "请假制度", "地址变更": "公司地址与交通",
		"会议流程": "会议室预订", "会议登记": "会议室预订",
	}
	for i, w := range []string{"办公用品", "会员", "功能", "性能", "纪要", "过期", "通过率", "在线", "在职", "下载", "线下", "许可证",
		"到期", "到货", "还款", "样品", "行为", "转让", "有效期", "多媒体", "和解", "从业", "成都", "得分", "着装", "把手", "想法",
		"没收", "不良", "一次性", "目的地", "了解", "自我", "为期", "就业", "地下", "统一下单", "再生", "几何", "提问", "最终", "认可", "标的",
		"申请问题", "上海", "对账", "所得", "内部", "中期"} {
		id := fmt.Sprintf("word-%02d", i)
		docs = append(docs, corpusDoc{id, w + "须知", "见附件。"})
		for _, q := range []string{"%s审批", "%s流程", "请问%s怎么登记？", "%s的变更"} {
			expect[fmt.Sprintf(q, w)] = id
		}
	}
	for _, kind := range vectorKinds {
		emb := newVectors(kind)
		e := newTestEngine(newMemStore(), &mockModels{emb: emb})
		ds := indexCorpus(t, e, docs)
		emb.down = kind == "embedding down"
		for q, want := range expect {
			if rs := docSearch(t, e, ds, q, Access{}); !slices.Equal(directOf(rs), []string{want}) {
				t.Errorf("%s: %q: want %s only, got %v (direct %v)", kind, q, want, docsOf(rs), directOf(rs))
			}
		}
		// no document is about these: the general word alone is no match
		for _, w := range []string{"报到", "到账", "能耗", "上架", "给水", "要闻", "个税", "离职", "婚假"} {
			for _, q := range []string{w + "审批", w + "流程", "请问" + w + "怎么登记？"} {
				if d := directOf(docSearch(t, e, ds, q, Access{})); len(d) != 0 {
					t.Errorf("%s: %q: no document is about it, got direct matches %v", kind, q, d)
				}
			}
		}
		// words that only connect others do not count against a match
		for q, want := range map[string]string{
			"请问支付网关的回滚要怎么做": "sys-25", "我想在客服平台上看日志该去哪里": "sys-38", "订单系统升级之后还能不能回滚": "sys-01",
			"库存系统扩容需要找谁办": "sys-14", "供应商信息在哪登记": "供应商信息登记", "想看一下采购审批到哪一步了": "采购审批流程",
			"会议室要提前几天预订": "会议室预订", "公司的地址在哪里能查到": "公司地址与交通",
		} {
			// within a tier the vectors have their say
			if rs := docSearch(t, e, ds, q, Access{}); !slices.Contains(directOf(rs), want) || kind != "random" && rs[0].DocID != want {
				t.Errorf("%s: %q: want %s first, got %v (direct %v)", kind, q, want, docsOf(rs), directOf(rs))
			}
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

// A document that another process writes (the consumer indexes, the api
// searches) is found by its title as soon as the change is picked up.
func TestDocSearchTitlesFromOtherProcesses(t *testing.T) {
	store, models := newMemStore(), &mockModels{emb: newVectors("high baseline")}
	api, consumer := newTestEngine(store, models), newTestEngine(store, models)
	ds := indexCorpus(t, consumer, []corpusDoc{{"menu", "食堂菜单", "周一到周五的午饭。"}, {"bus", "旧标题", "早上七点半发车。"}})
	if rs := docSearch(t, api, ds, "班车时刻表", Access{}); len(directOf(rs)) != 0 { // loads the index
		t.Fatalf("before: %v", directOf(rs))
	}
	for _, d := range []corpusDoc{{"bus", "班车时刻表", "早上七点半发车。"}, {"room", "会议室预订", "用完后关灯。"}} {
		if _, err := consumer.IndexDocument(context.Background(), IndexRequest{DatasetID: ds, DocID: d.id, Title: d.title, Markdown: d.body, ACL: DocACL{Open: true}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := api.SyncNow(context.Background()); err != nil {
		t.Fatal(err)
	}
	for q, want := range map[string]string{"班车时刻表": "bus", "会议室预订": "room"} {
		if rs := docSearch(t, api, ds, q, Access{}); !slices.Equal(directOf(rs), []string{want}) || rs[0].DocID != want {
			t.Errorf("%q: want %s, got %v (direct %v)", q, want, docsOf(rs), directOf(rs))
		}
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
	all := listable(b, e, ds, everything)
	for name, q := range map[string]string{"word": text(2), "question": text(20), "long": text(300)} {
		for _, docs := range []bool{false, true} {
			b.Run(fmt.Sprintf("%s/documents=%v", name, docs), func(b *testing.B) {
				b.ReportAllocs()
				req := SearchRequest{DatasetID: ds, Query: q, Threshold: 0.2}
				if docs {
					req.ListableDocs = all
				}
				for range b.N {
					if _, _, err := e.Search(ctx, req); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}

// the characters the benchmark texts are made of
const benchWords = "一是在不了有和人这中大为上个国我以要他时来用们生到作地于出就分对成会可主发年动同工也能下过子说产种面而方后多定行学法所民得经十三之进着等部度家电力里如水化高自二理起小物现实加量都两体制机当使点从业本去把性好应开它合还因由其些然前外天政四日那社义事平形相全表间样与关各重新线内数正心反你明看原又么利比或但质气第向道命此变条只没结解问意建月公无系军很情者最立代想已通并提直题党程展五果料象员革位入常文总次品式活设及管特件长求"
