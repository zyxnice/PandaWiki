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

// sectionDoc is a document given chunk by chunk.
type sectionDoc struct {
	id, title string
	texts     []string
	filters   []bloom // of the texts, set by publishSections
}

// publishSections puts the documents into a new knowledge base without
// chunking them, which takes too long for thousands. The search must not
// read more of it than it needs: reads counts.
func publishSections(t *testing.T, emb *embedFunc, docs []*sectionDoc) (e *Engine, ds string, reads *readCounter) {
	t.Helper()
	ds = "large"
	store := newMemStore()
	reads = &readCounter{Store: store}
	e = NewEngine(reads, &mockModels{emb: emb}, testLogger(), Config{LoadPause: -1})
	ctx := context.Background()
	if _, err := store.ClaimDatasetModel(ctx, ds, emb.key, len(emb.fn(""))); err != nil {
		t.Fatal(err)
	}
	for _, d := range docs {
		if d.filters == nil {
			for _, text := range d.texts {
				d.filters = append(d.filters, newBloom(termSet(d.title, text)))
			}
		}
		doc := &DocRecord{ID: d.id, DatasetID: ds, Title: d.title, ACL: DocACL{Open: true}, Status: StatusSucceeded, Chunks: len(d.texts)}
		var chunks []ChunkRecord
		for k, text := range d.texts {
			v := emb.fn(d.title + "\n" + text)
			Normalize(v)
			q, f := quantize(v), d.filters[k]
			chunks = append(chunks, ChunkRecord{Seq: k, Content: text, Q: q.q, QScale: q.scale, Terms: f.bits, TermCount: int(f.terms), TermFormat: termFormat})
		}
		if err := errors.Join(store.SaveDocStatus(ctx, doc), store.PublishDoc(ctx, doc, chunks)); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.Warmup(ctx); err != nil {
		t.Fatal(err)
	}
	return e, ds, reads
}

// everydayDocs are n documents of five chunks that say nothing, but for two
// in twenty: those are about 部署 and about 密码, in every chunk.
func everydayDocs(r *rand.Rand, n int) []*sectionDoc {
	docs := make([]*sectionDoc, n)
	for i := range docs {
		d := &sectionDoc{id: fmt.Sprintf("doc-%04d", i), title: everydayText(r, 12)}
		for range 5 {
			text := everydayText(r, 200+r.Intn(400))
			switch i % 20 {
			case 0:
				d.title = fmt.Sprintf("系统 %d 部署说明", i)
				text = "部署以前先备份。" + text[:600] + "部署完成后检查。"
			case 1:
				d.title = fmt.Sprintf("系统 %d 密码说明", i)
				text = "密码每季度更换。" + text[:600] + "不要把密码写在纸上。"
			}
			d.texts = append(d.texts, text)
		}
		docs[i] = d
	}
	return docs
}

// 2,000 documents, 10,000 chunks. Words that are in the text of three
// documents only are found in all three, alone and next to everyday words,
// however many documents are about the everyday word, and nothing else is a
// direct match. No search reads more than two pages of chunks and one of
// documents, and one for an everyday word no more than it needs.
func TestDocSearchRareWordsInLargeKnowledgeBase(t *testing.T) {
	t.Parallel() // takes long
	r := rand.New(rand.NewSource(5))
	docs := everydayDocs(r, 2000)
	for i, d := range docs {
		switch {
		case i == 102:
			d.title = "VPN 使用说明"
		case i == 302:
			d.title = "Redis 配置说明"
		case i == 502:
			d.title = "10060 错误处理"
		case i%80 == 9:
			d.texts[i%5] += "登录时要输入账号和密码。"
		case i%10 == 3:
			d.texts[i%5] += "服务部署在 linux 上。"
		}
	}
	want := map[string][]string{}
	for _, w := range rareWords {
		typed := w
		if w == "tomcat" || w == "9527" {
			typed = fullWidth(w)
		}
		for len(want[w]) < 3 {
			if d := docs[r.Intn(len(docs))]; !strings.HasPrefix(d.title, "系统") && !slices.Contains(want[w], d.id) {
				want[w] = append(want[w], d.id)
				d.texts[r.Intn(5)] += "再检查 " + typed + " 的状态。"
			}
		}
		slices.Sort(want[w])
	}

	for _, kind := range vectorKinds {
		emb := newVectors(kind)
		e, ds, reads := publishSections(t, emb, docs)
		emb.down = kind == "embedding down"
		search := func(q string) []string {
			*reads = readCounter{Store: reads.Store}
			d := directOf(docSearch(t, e, ds, q, Access{}))
			if reads.textReads > 2 || reads.docReads > 1 || reads.texts > 120+chunkTextsBatch || reads.docs > 120 {
				t.Errorf("%s: %q: %d chunks read in %d calls, %d documents in %d", kind, q, reads.texts, reads.textReads, reads.docs, reads.docReads)
			}
			slices.Sort(d)
			return d
		}
		searches, missed := 0, []string{}
		for _, w := range rareWords {
			// a single character weighs half as much as a word
			queries := []string{w}
			if len([]rune(w)) > 1 {
				queries = append(queries, w+" 部署", w+" 密码", w+" linux", "请问"+w+"怎么部署？")
			}
			for _, q := range queries {
				searches++
				if got := search(q); !slices.Equal(got, want[w]) {
					missed = append(missed, fmt.Sprintf("%q: want %v, got direct matches %v", q, want[w], got))
				}
			}
		}
		if len(missed) > 0 {
			t.Errorf("%s: %d of %d searches, such as %s", kind, len(missed), searches, strings.Join(missed[:min(3, len(missed))], "\n"))
		}
		for q, id := range map[string]string{"VPN 密码": "doc-0102", "VPN 账号": "doc-0102", "Redis 密码": "doc-0302", "10060 密码": "doc-0502"} {
			if got := search(q); !slices.Equal(got, []string{id}) {
				t.Errorf("%s: %q: want %s only, got direct matches %v", kind, q, id, got)
			}
		}
		if d := search("部署"); len(d) != 10 || reads.textReads != 1 {
			t.Errorf("%s: a word in many documents: %d direct matches, %d chunks read in %d calls", kind, len(d), reads.texts, reads.textReads)
		}
		if d := search("linux"); len(d) != 10 || reads.docs < 60 {
			t.Errorf("%s: a Latin word in many documents: %d direct matches, %d documents read", kind, len(d), reads.docs)
		}
	}
}

// Of two words that are equally rare, the documents with either contain
// half of what was typed and are direct matches: in a small knowledge base
// and in a large one, where not every chunk that passes a word is read. The
// same goes for a word next to one that is in no document.
func TestDocSearchHalfOfTheWordsInAnySize(t *testing.T) {
	t.Parallel() // takes long
	words := slices.DeleteFunc(slices.Clone(rareWords), func(w string) bool { return len(newDocQuery(w).units) != 1 || len([]rune(w)) == 1 })
	missing := []string{"restart", "pipeline", "timeout"}
	for _, n := range []int{80, 1000, 2000} {
		r := rand.New(rand.NewSource(int64(n)))
		docs := everydayDocs(r, n)
		at := map[string]string{} // each word is in one document
		for i, w := range words {
			d := docs[i*3+2]
			at[w] = d.id
			d.texts[r.Intn(5)] += "再检查 " + w + " 的状态。"
		}
		kinds := []string{"hash", "embedding down"}
		if n == 2000 { // takes long
			kinds = []string{"high baseline"}
		}
		for _, kind := range kinds {
			emb := newVectors(kind)
			e, ds, _ := publishSections(t, emb, docs)
			emb.down = kind == "embedding down"
			searches, missed := 0, []string{}
			check := func(q string, want ...string) {
				searches++
				slices.Sort(want)
				want = slices.Compact(want)
				got := directOf(docSearch(t, e, ds, q, Access{}))
				if slices.Sort(got); !slices.Equal(got, want) {
					missed = append(missed, fmt.Sprintf("%q: want %v, got direct matches %v", q, want, got))
				}
			}
			for i, w := range words {
				for _, m := range missing {
					check(w+" "+m, at[w])
				}
				for _, other := range words[i+1 : min(i+3, len(words))] {
					check(w+" "+other, at[w], at[other])
				}
			}
			allowed := 0
			if n == 2000 {
				// some pairs pass more chunks by mistake than a search reads
				allowed = searches / 50
			}
			if len(missed) > allowed {
				t.Errorf("%d documents, %s: %d of %d searches, such as %s", n, kind, len(missed), searches, strings.Join(missed[:min(3, len(missed))], "\n"))
			}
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
// "货流" is the end of one word and the beginning of the next. That holds as
// well where no document has the word 退货.
func TestDocSearchCharactersOfOtherWords(t *testing.T) {
	all := append(officeDocs(), corpusDoc{"打印机使用说明", "打印机使用说明", "卡纸时打开后盖。"}, corpusDoc{"系统部署手册", "系统部署手册", "按步骤执行。"})
	without := func(word string) []corpusDoc {
		docs := slices.DeleteFunc(slices.Clone(all), func(d corpusDoc) bool { return strings.Contains(d.title+d.body, word) })
		if len(docs) == len(all) {
			t.Fatalf("no document has %s", word)
		}
		return docs
	}
	for _, c := range []struct {
		name string
		docs []corpusDoc
		want map[string]string // "": no direct match
	}{
		{"all documents", all, map[string]string{
			"退货流程": "退换货处理流程", "入职流程": "新员工入职指引", "离职流程": "员工离职流程", "发货流程": "物流发货流程",
			// in no document
			"调职流程": "", "请问调职流程怎么走": "", "补货流程": "", "订货流程": "",
			// a word of three characters is found as a whole, whatever is next to it
			"打印机": "打印机使用说明", "新打印机": "打印机使用说明", "新打印机卡纸": "打印机使用说明",
			"打印机坏了": "打印机使用说明", "打印机故障": "打印机使用说明", "新系统部署": "系统部署手册",
		}},
		{"nothing about 退货", without("退货"), map[string]string{"退货流程": "", "换货流程": "", "收货流程": "", "请问退货流程怎么走": "", "发货流程": "物流发货流程"}},
		{"nothing about 入职", without("入职"), map[string]string{"入职流程": "", "在职流程": "", "兼职流程": "", "离职流程": "员工离职流程"}},
	} {
		for _, kind := range vectorKinds {
			emb := newVectors(kind)
			e := newTestEngine(newMemStore(), &mockModels{emb: emb})
			ds := indexCorpus(t, e, c.docs)
			emb.down = kind == "embedding down"
			for q, title := range c.want {
				want := []string{}
				if title != "" {
					want = append(want, title)
				}
				if rs := docSearch(t, e, ds, q, Access{}); !slices.Equal(directOf(rs), want) {
					t.Errorf("%s, %s: %q: want %v only, got %v (direct %v)", c.name, kind, q, want, docsOf(rs), directOf(rs))
				}
			}
		}
	}
}

// "年休假" is one word although "休假" is in more documents: 年 in "请年休假"
// belongs to it, not to 请. What a document says next to 年休 tells it from
// "货流", which is in "发货流程" only because one word ends and another begins
// there. The document with the word is a direct match in a knowledge base of
// any size.
func TestDocSearchWordsOfThreeCharacters(t *testing.T) {
	t.Parallel() // takes long
	docs := append(officeDocs(),
		corpusDoc{"年休假", "年休假补充规定", "工作满一年后享受年休假，年休假当年有效。"},
		corpusDoc{"陪产假", "假期规定补充", "男员工享受陪产假十五天，凭出生证明办理。"},
		corpusDoc{"子公司", "工商变更办理", "先由集团准备材料，子公司更名时修正章程，再换营业执照。"},
		corpusDoc{"停车场", "写字楼停车场指引", "访客的车辆停在地下，由前台登记车牌。"},
		corpusDoc{"大客户", "销售分级办法", "大客户由专人负责，每月拜访一次。"},
		corpusDoc{"火车站", "出差交通指引", "从公司到火车站坐三号线，四十分钟。"},
		// the more common words that end the ones above
		corpusDoc{"调班", "调班办法", "休假期间不安排调班，休假结束后补上。"},
		corpusDoc{"产假", "产假待遇", "产假期间工资照发，产假结束后回原岗位。"},
		corpusDoc{"公司介绍", "公司介绍", "公司成立十年，公司地址见官网。"},
		corpusDoc{"车场", "车场收费", "车场按小时收费，车场晚上关闭。"},
		corpusDoc{"客户", "客户回访", "每月回访客户，客户意见写进系统。"},
		corpusDoc{"车站", "公交路线", "离办公楼最近的车站有五条线路，车站旁边有便利店。"},
	)
	want := map[string]string{
		"年休假": "年休假", "请年休假": "年休假", "请年休假有几天": "年休假", "休年休假": "年休假",
		"请陪产假": "陪产假", "请陪产假几天": "陪产假",
		"办子公司": "子公司", "设子公司要什么材料": "子公司", "开子公司": "子公司",
		"去停车场": "停车场", "从停车场怎么进": "停车场", "找停车场": "停车场",
		"跑大客户": "大客户", "谈大客户": "大客户",
		"去火车站坐几号线": "火车站", "到火车站": "火车站",
	}
	// what only looks alike in the documents is still no match
	none := []string{"退货流程", "收货流程", "入职流程", "调职流程", "兼职流程"}
	for _, more := range []int{0, 400, 1900} {
		all := slices.DeleteFunc(slices.Clone(docs), func(d corpusDoc) bool {
			return strings.Contains(d.title+d.body, "退货") || strings.Contains(d.title+d.body, "入职")
		})
		sections := everydayDocs(rand.New(rand.NewSource(int64(more))), more)
		for _, d := range sections { // the characters looked for are nowhere else
			for k := range d.texts {
				d.texts[k] = strings.Map(func(r rune) rune {
					if strings.ContainsRune("子年大", r) {
						return '的'
					}
					return r
				}, d.texts[k])
			}
			d.title = fmt.Sprintf("记录 %s", d.id)
		}
		for i, d := range all {
			sections = append(sections, &sectionDoc{id: d.id, title: d.title, texts: []string{d.body}})
			if more > 0 && i%2 == 0 { // the general words are common
				for k := range more / 40 {
					id := fmt.Sprintf("%s-%d", d.id, k)
					sections = append(sections, &sectionDoc{id: id, title: fmt.Sprintf("工作记录 %d%d", i, k),
						texts: []string{"今天处理了休假、产假、公司、车场、客户、车站的事情，按流程登记。"}})
				}
			}
		}
		kinds := vectorKinds
		if more == 1900 { // takes long
			kinds = []string{"high baseline"}
		}
		for _, kind := range kinds {
			emb := newVectors(kind)
			e, ds, _ := publishSections(t, emb, sections)
			emb.down = kind == "embedding down"
			for q, id := range want {
				if rs := docSearch(t, e, ds, q, Access{}); !slices.Contains(directOf(rs), id) {
					t.Errorf("%d more documents, %s: %q: want %s as a direct match, got %v (direct %v)", more, kind, q, id, docsOf(rs), directOf(rs))
				}
			}
			for _, q := range none {
				if d := directOf(docSearch(t, e, ds, q, Access{})); len(d) != 0 {
					t.Errorf("%d more documents, %s: %q: no document is about it, got direct matches %v", more, kind, q, d)
				}
			}
		}
	}
}

// The words of three characters stay found when other documents, which have
// nothing to do with them, happen to have the pairs that the search text and
// the texts are cut into the wrong way: 请年 in "申请年假", 工年 in "职工年度体检".
// Those documents are no direct match.
func TestDocSearchPairsAcrossWords(t *testing.T) {
	general := []corpusDoc{ // the end of the words is common
		{"调班", "调班办法", "休假期间不安排调班，休假结束后补上。"}, {"公司介绍", "公司介绍", "公司成立十年，公司地址见官网。"},
		{"回访", "客户回访", "每月回访客户，客户意见写进系统。"}, {"车场", "车场收费", "车场按小时收费。"},
		{"员工", "员工活动", "员工自愿报名，员工可以带家属。"}, {"系统", "系统公告", "系统周日维护，系统恢复后通知。"},
		{"材料", "归档要求", "材料按年份归档，由专人保管。"},
	}
	for _, c := range []struct {
		name    string
		docs    []corpusDoc
		queries []string
		want    string
		not     []string // no direct match
	}{
		{"请年 in 申请年假", []corpusDoc{{"年休假", "年休假补充规定", "工作满一年后享受年休假，年休假当年有效。"}, {"考勤", "考勤系统操作说明", "在系统里申请年假、病假和事假。"}},
			[]string{"请年休假", "请年休假要提前几天", "年休假", "怎么请年休假"}, "年休假", []string{"考勤"}},
		{"开分 in 公开分两级", []corpusDoc{{"分公司", "分公司设立办法", "先报总部批准，再办执照。"}, {"披露", "信息披露制度", "公开分两级，由董秘负责。"}},
			[]string{"开分公司", "开分公司要什么材料"}, "分公司", []string{"披露"}},
		{"交公 in 提交公司", []corpusDoc{{"公积金", "公积金缴纳说明", "每月十五日前缴纳。"}, {"报名", "活动报名", "名单提交公司前台。"}},
			[]string{"交公积金", "交公积金要什么材料"}, "公积金", []string{"报名"}},
		{"去停 in 过去停办", []corpusDoc{{"停车场", "停车场指引", "访客的车辆停在地下。"}, {"会议", "会议安排", "过去停办的例会恢复。"}},
			[]string{"去停车场", "去停车场怎么走"}, "停车场", []string{"会议"}},
		{"机坏 in 手机坏了", []corpusDoc{{"打印机", "打印机使用说明", "卡纸时打开后盖。"}, {"手机", "测试设备", "手机坏了找管理员更换。"}},
			[]string{"打印机坏了", "打印机坏了怎么办"}, "打印机", []string{}},
		{"工年 in 职工年度体检", []corpusDoc{{"年休假", "员工年休假管理办法", "按工龄计算天数。"}, {"体检", "体检通知", "职工年度体检在五月。"}},
			[]string{"请年休假", "休年休假"}, "年休假", []string{"体检"}},
		{"州分 in 广州分拨中心", []corpusDoc{{"分公司", "杭州分公司设立办法", "先报总部批准。"}, {"网点", "仓储网点清单", "广州分拨中心、杭州分拨中心的地址和电话。"}},
			[]string{"开分公司", "办分公司要什么材料"}, "分公司", []string{"网点"}},
		{"国大 in 全国大区", []corpusDoc{{"大客户", "全国大客户拜访制度", "每月一次。"}, {"大区", "大区划分", "全国大区共五个，不含中国大陆以外。"}},
			[]string{"跑大客户"}, "大客户", []string{"大区"}},
		{"东总 in 华东总部", []corpusDoc{{"总经理", "华东总经理接待日", "每月第一个周一。"}, {"总部", "办公地址", "华东总部在三楼，广东总部在五楼，经理室在旁边。"}},
			[]string{"找总经理"}, "总经理", []string{}},
		{"海新 in 上海新店", []corpusDoc{{"新员工", "上海新员工报到指引", "带身份证。"}, {"新店", "开店计划", "上海新店和青海新店年底开业。"}},
			[]string{"招新员工"}, "新员工", []string{"新店"}},
		{"台子 in 后台子账号", []corpusDoc{{"子系统", "平台子系统清单", "共十二个。"}, {"子账号", "权限说明", "后台子账号由管理员开通。"}},
			[]string{"建子系统"}, "子系统", []string{"子账号"}},
	} {
		for _, kind := range vectorKinds {
			emb := newVectors(kind)
			e := newTestEngine(newMemStore(), &mockModels{emb: emb})
			ds := indexCorpus(t, e, append(slices.Clone(general), c.docs...))
			emb.down = kind == "embedding down"
			for _, q := range c.queries {
				direct := directOf(docSearch(t, e, ds, q, Access{}))
				if len(direct) == 0 || direct[0] != c.want {
					t.Errorf("%s, %s: %q: want %s first, got direct matches %v", c.name, kind, q, c.want, direct)
				}
				for _, id := range c.not {
					if slices.Contains(direct, id) {
						t.Errorf("%s, %s: %q: %s is a direct match", c.name, kind, q, id)
					}
				}
			}
		}
	}
}

// Whether the first of three characters belongs to the one before it, and
// the last to the one after it, is decided text by text.
func TestDocQueryWordsInTexts(t *testing.T) {
	for _, c := range []struct {
		query string
		texts map[string]bool // whether the three characters are a word there
	}{
		{"请年休假", map[string]bool{"年休假规定": true, "办理年休假": true, "员工年休假": true, "申请年休假": true, "请年休假的人": true,
			"办理年假": false, "申请年假": false, "休假": false, "今年休假安排": false, "计划今年休假": false}},
		{"退货流程", map[string]bool{"物流发货流程": false, "已发货物": false, "流程": false}},
		// 国 belongs to 全国
		{"跑大客户", map[string]bool{"全国大客户拜访": true, "最大客户": false}},
		// no word of the list: another text tells that 直采 is one
		{"集采合同", map[string]bool{"直采合同": false, "改为直采。": false}},
		{"集采合同", map[string]bool{"直采合同": true}},
		// 退货 is a word in one of the texts, 交公 is not
		{"退货流程", map[string]bool{"到货流程": false, "退货的时间": false}},
		{"交公积金", map[string]bool{"办理公积金": true, "提交公司": false}},
		{"打印机坏了", map[string]bool{"打印机使用说明": true, "手机坏了": false, "打印机构": false}},
	} {
		q := newDocQuery(c.query)
		var texts []string
		df := make([]float64, len(q.terms))
		for text := range c.texts {
			texts = append(texts, text)
			_, found := q.count(text)
			for i := range df {
				df[i] += float64(found >> i & 1)
			}
		}
		df[2]++ // the last two characters are the more common word
		q.weighTexts(texts, df, 100)
		for text, want := range c.texts {
			_, found := q.count(text)
			if _, got := q.wordsIn(text, found); got != 0 != want {
				t.Errorf("%q in %q: %v", c.query, text, !want)
			}
		}
	}
}

func TestIsTwoCharWord(t *testing.T) {
	if n := len(twoCharWords()); n < 4000 {
		t.Fatalf("%d first characters", n)
	}
	for w, want := range map[string]bool{"发货": true, "今年": true, "申请": true, "入职": true, "工单": true,
		"请年": false, "工年": false, "州分": false, "机坏": false, "license": false} {
		if r := []rune(w); isTwoCharWord(r[0], r[1]) != want {
			t.Errorf("%s: %v", w, !want)
		}
	}
	if isTwoCharWord(0, '年') || isTwoCharWord('年', 0) || isTwoCharWord(-1, '年') {
		t.Error("nothing is part of a word")
	}
}

// The filters pass two Chinese characters by mistake as well, seldom but in
// every large knowledge base: here "进会" in 90 chunks,
// more than are read. No text has it, so it is
// no word, and 跟进 in "跟进会" stays one.
func TestDocSearchPairsPassedByMistake(t *testing.T) {
	docs := []*sectionDoc{{id: "pool", title: "线索管理办法", texts: []string{"销售三十天没有跟进的线索，自动回到公海。"}}}
	for i := range 2400 {
		text := fmt.Sprintf("第 %d 次例会，大家讨论了预算和人员安排。", i)
		switch {
		case i < 90:
			docs = append(docs, &sectionDoc{id: fmt.Sprintf("mistake-%d", i), title: "例会纪要", texts: []string{text},
				filters: []bloom{newBloom(termSet("例会纪要", text, "进会"))}})
		case i == 90:
			docs = append(docs, &sectionDoc{id: fmt.Sprintf("follow-%d", i), title: "工作记录", texts: []string{text + "继续跟进上周的事项。"}})
		default:
			docs = append(docs, &sectionDoc{id: fmt.Sprintf("other-%d", i), title: "例会纪要", texts: []string{text}})
		}
	}
	for _, kind := range vectorKinds {
		emb := newVectors(kind)
		e, ds, _ := publishSections(t, emb, docs)
		emb.down = kind == "embedding down"
		for _, q := range []string{"多久不跟进会退到公海", "不跟进会掉到公海吗"} {
			if rs := docSearch(t, e, ds, q, Access{}); !slices.Equal(directOf(rs), []string{"pool"}) {
				t.Errorf("%s: %q: got %v (direct %v)", kind, q, docsOf(rs), directOf(rs))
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

// Chunks with a little less than half of the search text are read as well,
// but only for a word whose filters may be wrong: how rare it is may turn out
// different. Two Chinese characters are nearly always right, and a question
// in everyday words would read hundreds of chunks for nothing.
func TestDocQueryWorthReading(t *testing.T) {
	for _, c := range []struct {
		query string // the first word is in 300 of 10,000 chunks, the second in 100
		want  bool   // a chunk with the first one is read
	}{{"jenkins 部署", true}, {"1043 部署", true}, {"密码 部署", false}} {
		q := newDocQuery(c.query)
		if len(q.terms) != 2 {
			t.Fatalf("%q: %d terms", c.query, len(q.terms))
		}
		q.weigh([]float64{300, 100}, 10000)
		if share := q.coverage(1, 0); q.worthReading(1) != c.want || enough(share) || !q.worthReading(2) {
			t.Errorf("%q: chunks with %.2f of it read: %v, with the rest of it: %v", c.query, share, q.worthReading(1), q.worthReading(2))
		}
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
