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

// The term filter of a chunk passes about 1.2% of the words that are not in
// it. These tests have so many chunks that every search meets such mistakes:
// many chunks in one document, and many documents.

// everydayText returns n characters that say nothing.
func everydayText(r *rand.Rand, n int) string {
	vocab := []rune(benchWords)
	out := make([]rune, n)
	for i := range out {
		out[i] = vocab[r.Intn(len(vocab))]
		if i%20 == 19 {
			out[i] = '。'
		}
	}
	return string(out)
}

// officeDocs are some 60 short documents of a company.
func officeDocs() []corpusDoc {
	var docs []corpusDoc
	for _, d := range [][2]string{
		{"账号密码重置指南", "忘记密码时，在登录页点忘记密码，按提示重新设置密码。账号被锁定时联系管理员。"},
		{"Redis 配置说明", "Redis 的地址和密码写在配置文件里，改完以后重启服务。"},
		{"信息安全管理规范", "密码至少八位，每季度更换一次，不要把密码写在纸上。"},
		{"无线网络连接指南", "选择办公网络，输入账号和密码。访客使用访客网络。"},
		{"VPN 使用说明", "安装 VPN 客户端，填写服务器地址，用账号和密码登录 VPN。"},
		{"新员工入职指引", "第一天领取电脑和工牌，开通账号，参加入职培训。"},
		{"员工离职流程", "提前三十天提交离职申请，交接工作，归还电脑。"},
		{"ERP 登录指南", "打开 ERP 首页，输入账号，第一次登录 ERP 要修改密码。"},
		{"CRM 登录指南", "打开 CRM 首页，输入账号登录。"},
		{"退换货处理流程", "收到退货后先验货，再办理退款，换货由仓库重新发出。"},
		{"物流发货流程", "打单、拣货、复核、发货，发货后填写运单号。"},
		{"食堂菜单", "周一到周五的午饭和晚饭。"}, {"班车时刻表", "早上七点半发车。"},
		{"会议室预订", "提前一天预订，用完后关灯。"}, {"办公用品领用", "每月领取一次，填写登记表。"},
		{"采购审批流程", "填写采购单，部门负责人审批。"}, {"合同审批流程", "法务审核以后盖章。"},
	} {
		docs = append(docs, corpusDoc{d[0], d[0], d[1]})
	}
	for i := range 45 {
		docs = append(docs, corpusDoc{fmt.Sprintf("minutes-%02d", i), fmt.Sprintf("第 %d 周例会纪要", i+1), "本周完成的事情和下周的计划，负责人见附件。"})
	}
	return docs
}

// rareWords: words, numbers and single characters that are nowhere else.
var rareWords = []string{
	"jenkins", "prometheus", "hikari", "rabbitmq", "sentinel", "1043", "9527", "nacos", "dubbo", "grafana", "kibana", "tomcat",
	"nginx", "skywalking", "zookeeper", "elasticsearch", "E2077", "canal", "seata", "minio", "ORA-01555", "harbor", "k8s", "etcd",
	"萃", "钥", "舱", "熔",
}

// One word in one section of a long document: the document is the only
// direct match, although the filters of other sections pass the word too.
func TestDocSearchWordInOneSection(t *testing.T) {
	for _, sections := range []int{5, 20, 50, 100} {
		r := rand.New(rand.NewSource(int64(sections)))
		var body strings.Builder
		for i := range sections {
			fmt.Fprintf(&body, "## 第 %d 节\n\n%s", i+1, everydayText(r, 300+r.Intn(250)))
			for k, w := range rareWords {
				if k%sections == i {
					fmt.Fprintf(&body, "再检查 %s 的状态。", w)
				}
			}
			body.WriteString("\n\n")
		}
		docs := append(officeDocs(), corpusDoc{"manual", "平台运维大全", body.String()})
		for _, kind := range vectorKinds {
			emb := newVectors(kind)
			e := newTestEngine(newMemStore(), &mockModels{emb: emb})
			ds := indexCorpus(t, e, docs)
			emb.down = kind == "embedding down"
			var missed []string
			for _, w := range rareWords {
				rs := docSearch(t, e, ds, w, Access{})
				if !slices.Equal(directOf(rs), []string{"manual"}) {
					missed = append(missed, fmt.Sprintf("%s %v", w, directOf(rs)))
				} else if !strings.Contains(rs[0].Content, w) && kind == "embedding down" {
					t.Errorf("%d sections, %s: %s is not in the chunk found", sections, kind, w)
				}
			}
			if len(missed) > 0 {
				t.Errorf("%d sections, %s: %d of %d words not found: %v", sections, kind, len(missed), len(rareWords), missed)
			}
			if n := e.loaded(ds).docChunks("manual"); n < sections {
				t.Fatalf("%d sections: %d chunks", sections, n)
			}
		}
	}
}

// readCounter counts what is read for a search.
type readCounter struct {
	Store
	textReads, docReads, texts, docs int
}

func (c *readCounter) ChunkTexts(ctx context.Context, ds string, ids []int64) ([]ChunkRecord, error) {
	c.textReads++
	c.texts += len(ids)
	return c.Store.ChunkTexts(ctx, ds, ids)
}

func (c *readCounter) GetDocs(ctx context.Context, ds string, ids []string) ([]DocRecord, error) {
	c.docReads++
	c.docs += len(ids)
	return c.Store.GetDocs(ctx, ds, ids)
}

// 2,000 documents, 10,000 chunks. Words that are in the text of three
// documents only are found in all three, alone and next to everyday words,
// and nothing else is a direct match. No search reads more than two pages of
// chunks and one of documents, and one for an everyday word no more than it
// needs.
func TestDocSearchRareWordsInLargeKnowledgeBase(t *testing.T) {
	const docs, dim = 2000, 64
	want := map[string][]string{}
	at := map[int][]string{}
	r := rand.New(rand.NewSource(5))
	for _, w := range rareWords {
		for range 3 {
			i := r.Intn(docs)
			at[i] = append(at[i], w)
			if id := fmt.Sprintf("doc-%04d", i); !slices.Contains(want[w], id) {
				want[w] = append(want[w], id)
			}
		}
		slices.Sort(want[w])
	}
	titles := map[int]string{100: "VPN 使用说明", 300: "Redis 配置说明", 500: "10060 错误处理"}

	store := newMemStore()
	emb := newVectors("random")
	random := emb.fn
	emb.fn = func(s string) []float32 { return random(s)[:dim] }
	reads := &readCounter{Store: store}
	e := NewEngine(reads, &mockModels{emb: emb}, testLogger(), Config{LoadPause: -1})
	ctx, ds := context.Background(), "large"
	if _, err := store.ClaimDatasetModel(ctx, ds, emb.key, dim); err != nil {
		t.Fatal(err)
	}
	for i := range docs {
		title := everydayText(r, 12)
		texts := make([]string, 5)
		for k := range texts {
			texts[k] = everydayText(r, 200+r.Intn(400))
		}
		for k, w := range at[i] {
			if w == "tomcat" || w == "9527" {
				w = fullWidth(w)
			}
			texts[(i+k)%5] += "再检查 " + w + " 的状态。"
		}
		switch {
		case titles[i] != "":
			title = titles[i]
		case i%80 == 7:
			title = fmt.Sprintf("系统 %d 账号密码说明", i)
		case i%80 == 9:
			texts[i%5] += "登录时要输入账号和密码。"
		case i%10 == 3:
			texts[i%5] += "服务部署在 linux 上。"
		}
		doc := &DocRecord{ID: fmt.Sprintf("doc-%04d", i), DatasetID: ds, Title: title, ACL: DocACL{Open: true}, Status: StatusSucceeded, Chunks: len(texts)}
		var chunks []ChunkRecord
		for k, text := range texts {
			v := emb.fn(title + "\n" + text)
			Normalize(v)
			q := quantize(v)
			f := newBloom(termSet(title, text))
			chunks = append(chunks, ChunkRecord{Seq: k, Content: text, Q: q.q, QScale: q.scale, Terms: f.bits, TermCount: int(f.terms), TermFormat: termFormat})
		}
		if err := errors.Join(store.SaveDocStatus(ctx, doc), store.PublishDoc(ctx, doc, chunks)); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.Warmup(ctx); err != nil {
		t.Fatal(err)
	}

	for _, down := range []bool{false, true} {
		emb.down = down
		search := func(q string) []string {
			*reads = readCounter{Store: store}
			d := directOf(docSearch(t, e, ds, q, Access{}))
			if reads.textReads > 2 || reads.docReads > 1 || reads.texts > 120+chunkTextsBatch || reads.docs > 120 {
				t.Errorf("%q: %d chunks read in %d calls, %d documents in %d", q, reads.texts, reads.textReads, reads.docs, reads.docReads)
			}
			slices.Sort(d)
			return d
		}
		for _, w := range rareWords {
			// a single character weighs half as much as a word
			queries := []string{w}
			if len([]rune(w)) > 1 {
				queries = append(queries, w+" 密码", w+" linux", "请问"+w+"怎么部署？")
			}
			for _, q := range queries {
				if got := search(q); !slices.Equal(got, want[w]) {
					t.Errorf("vectors down %v: %q: want %v, got direct matches %v", down, q, want[w], got)
				}
			}
		}
		for q, id := range map[string]string{"VPN 密码": "doc-0100", "VPN 账号": "doc-0100", "Redis 密码": "doc-0300", "10060 密码": "doc-0500"} {
			if got := search(q); !slices.Equal(got, []string{id}) {
				t.Errorf("vectors down %v: %q: want %s only, got direct matches %v", down, q, id, got)
			}
		}
		if d := search("部署"); len(d) != 10 || reads.textReads != 1 {
			t.Errorf("a word in many documents: %d direct matches, %d chunks read in %d calls", len(d), reads.texts, reads.textReads)
		}
		if d := search("linux"); len(d) != 10 || reads.docs < 60 {
			t.Errorf("a Latin word in many documents: %d direct matches, %d documents read", len(d), reads.docs)
		}
	}
}

// A word in Latin letters next to a Chinese one: the document about both is
// the only direct match, not the ones that share the everyday word.
func TestDocSearchLatinAndChineseWords(t *testing.T) {
	docs := officeDocs()
	r := rand.New(rand.NewSource(1))
	for i := range docs {
		for k := range 6 {
			docs[i].body += fmt.Sprintf("\n\n## 附录 %d\n\n%s", k+1, everydayText(r, 200+r.Intn(300)))
		}
	}
	for _, kind := range vectorKinds {
		emb := newVectors(kind)
		e := newTestEngine(newMemStore(), &mockModels{emb: emb})
		ds := indexCorpus(t, e, docs)
		emb.down = kind == "embedding down"
		for q, want := range map[string]string{
			"VPN 密码": "VPN 使用说明", "VPN 账号": "VPN 使用说明", "vpn密码忘了怎么办": "VPN 使用说明", "Redis 密码": "Redis 配置说明",
			"ERP 登录": "ERP 登录指南", "ERP 账号": "ERP 登录指南", "crm 登录": "CRM 登录指南",
		} {
			if rs := docSearch(t, e, ds, q, Access{}); !slices.Equal(directOf(rs), []string{want}) {
				t.Errorf("%s: %q: want %s only, got %v (direct %v)", kind, q, want, docsOf(rs), directOf(rs))
			}
		}
	}
}

// "退货流程" is not in "发货流程", although three of its four characters are:
// "货流" is the end of one word and the beginning of the next.
func TestDocSearchCharactersOfOtherWords(t *testing.T) {
	for _, kind := range vectorKinds {
		emb := newVectors(kind)
		e := newTestEngine(newMemStore(), &mockModels{emb: emb})
		ds := indexCorpus(t, e, append(officeDocs(), corpusDoc{"打印机使用说明", "打印机使用说明", "卡纸时打开后盖。"}))
		emb.down = kind == "embedding down"
		for q, want := range map[string]string{
			"退货流程": "退换货处理流程", "入职流程": "新员工入职指引", "离职流程": "员工离职流程", "发货流程": "物流发货流程",
			"新打印机卡纸": "打印机使用说明", // a word of three characters is still found as a whole
		} {
			if rs := docSearch(t, e, ds, q, Access{}); !slices.Equal(directOf(rs), []string{want}) {
				t.Errorf("%s: %q: want %s only, got %v (direct %v)", kind, q, want, docsOf(rs), directOf(rs))
			}
		}
	}
}

// Which chunks are read first: every document's best one before the second
// best of any, and what has the word in the width typed before what only has
// it in the other (which is more often a mistake).
func TestDocSearchReadsMostPromisingFirst(t *testing.T) {
	emb := newVectors("embedding down")
	e := newTestEngine(newMemStore(), &mockModels{emb: emb})
	section := func(n int, text string) string {
		return fmt.Sprintf("## 第 %d 节\n\n%s。%s\n\n", n, text, strings.Repeat("别的事情。", 30*n))
	}
	ds := indexCorpus(t, e, []corpusDoc{
		{"wide", "甲", section(1, "ｔｏｍｃａｔ")},
		{"long", "乙", section(1, "tomcat") + section(2, "tomcat") + section(3, "tomcat")},
		{"typed", "丙", section(4, "tomcat")},
		{"both", "丁", section(4, "tomcat 端口")},
	})
	emb.down = true
	docSearch(t, e, ds, "tomcat", Access{}) // loads the index
	ids, _ := listable(t, e, ds, everything)(context.Background())
	got := []string{}
	for _, h := range e.loaded(ds).searchDocs(nil, newDocQuery("tomcat 端口"), Access{}, ids, 60, 60).keyword {
		got = append(got, fmt.Sprintf("%s#%d", h.doc, h.seq))
	}
	if want := []string{"both#0", "long#0", "typed#0", "wide#0", "long#1", "long#2"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// The words counted in a text are those the index has of it.
func TestDocQueryCountsLikeTheIndex(t *testing.T) {
	r := rand.New(rand.NewSource(9))
	parts := []string{"请假", "假", "流程", "锁", "vpn", "VPN2", "v", "2", "10", "a10", " ", "，", "-", "+", "Ｖpn", "é", "の"}
	random := func(n int) string {
		var b strings.Builder
		for range n {
			b.WriteString(parts[r.Intn(len(parts))])
		}
		return b.String()
	}
	for range 2000 {
		q := newDocQuery(random(4))
		if q == nil {
			continue
		}
		text := normalizeText(random(30))
		tf := map[string]int{}
		for _, term := range IndexTerms(text) {
			tf[term]++
		}
		counts, found := q.count(text)
		for i, term := range q.terms {
			// repeated characters overlap in the index: 假假 is twice in 假假假
			if n := tf[term.text]; (counts[i] > 0) != (n > 0) || counts[i] > n || found&(1<<i) != 0 != (n > 0) {
				t.Fatalf("%q in %q: counted %d, in the index %d", term.text, text, counts[i], n)
			}
		}
	}
}
