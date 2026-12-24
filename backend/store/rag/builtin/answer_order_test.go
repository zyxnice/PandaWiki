package builtin

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"hash/fnv"
	"math"
	"math/rand"
	"os"
	"strings"
	"testing"
)

var updateAnswerOrder = flag.Bool("update-answer-order", false, "rewrite testdata/answer_order.json from the current code")

// embedFunc is an embedding model made of one function.
type embedFunc struct {
	key string
	fn  func(text string) []float32
	// down: every call fails (indexing needs it up, set it afterwards)
	down bool
}

func (e *embedFunc) Key() string { return e.key }
func (e *embedFunc) Embed(_ context.Context, texts []string) ([][]float32, error) {
	if e.down {
		return nil, errMock
	}
	out := make([][]float32, len(texts))
	for i, t := range texts {
		out[i] = e.fn(t)
	}
	return out, nil
}

// vectorKinds are the four kinds of query vectors the search tests run with.
var vectorKinds = []string{"hash", "high baseline", "random", "embedding down"}

// newVectors returns the embedding model of a kind:
//   - hash: texts sharing words are similar, unrelated ones are around 0;
//   - high baseline: the same, but unrelated texts are around 0.4, as real
//     models score them;
//   - random: similarity says nothing about the content;
//   - embedding down: hash; the caller sets down once the documents are in.
func newVectors(kind string) *embedFunc {
	const dim = 256
	e := &embedFunc{key: kind, fn: func(s string) []float32 { return hashEmbed(s, dim) }}
	switch kind {
	case "high baseline":
		e.fn = func(s string) []float32 {
			v := append(hashEmbed(s, dim), 0)
			for i := range v {
				v[i] *= float32(math.Sqrt(0.6))
			}
			v[dim] = float32(math.Sqrt(0.4))
			return v
		}
	case "random":
		e.fn = func(s string) []float32 {
			h := fnv.New64a()
			_, _ = h.Write([]byte(s))
			r := rand.New(rand.NewSource(int64(h.Sum64())))
			v := make([]float32, dim)
			for i := range v {
				v[i] = float32(r.NormFloat64())
			}
			Normalize(v)
			return v
		}
	}
	return e
}

type corpusDoc struct{ id, title, body string }

// searchCorpus is the question fixture plus 60 documents that share
// everyday words with it and with each other, so that every query has more
// candidates than are returned (10) or reranked (30).
func searchCorpus(t testing.TB) []corpusDoc {
	t.Helper()
	var docs []corpusDoc
	for _, d := range loadQA(t).Docs {
		if d.ACL == nil {
			docs = append(docs, corpusDoc{d.ID, d.Title, d.Markdown})
		}
	}
	systems := []string{"订单系统", "库存系统", "支付网关", "客服平台", "数据中台", "监控平台"}
	topics := []string{"部署", "升级", "备份", "巡检", "扩容", "回滚", "告警", "权限", "日志", "接口"}
	for i, s := range systems {
		for j, topic := range topics {
			docs = append(docs, corpusDoc{
				id:    fmt.Sprintf("sys-%d%d", i, j),
				title: s + topic + "说明",
				body: fmt.Sprintf("# 概述\n\n%s的%s由运维负责，服务器配置和账号密码见交接清单。\n\n## 步骤\n\n第 %d 步检查服务状态，然后执行%s，完成后通知负责人并记录时间。",
					s, topic, j+1, topic),
			})
		}
	}
	return docs
}

func indexCorpus(t testing.TB, e *Engine, docs []corpusDoc) string {
	t.Helper()
	ds, err := e.CreateDataset(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range docs {
		if _, err := e.IndexDocument(context.Background(), IndexRequest{DatasetID: ds, DocID: d.id, Title: d.title, Markdown: d.body, ACL: DocACL{Open: true}}); err != nil {
			t.Fatal(err)
		}
	}
	return ds
}

// TestAnswerOrderUnchanged: retrieval for answers (questions, bots, the
// question API) returns exactly the chunks, in the order recorded
// before the document search got its own ranking.
func TestAnswerOrderUnchanged(t *testing.T) {
	const file = "testdata/answer_order.json"
	queries := []string{"查无此词9xq", "请假制度", "部署说明", "出差住宿标准是多少", "VPN", "锁", "ＶＰＮ", "？？？",
		"服务器账号密码忘记了应该找谁处理", "支付网关 回滚"}
	docs := searchCorpus(t)
	got := map[string]string{}
	for _, kind := range vectorKinds {
		for _, reranked := range []bool{false, true} {
			emb := newVectors(kind)
			models := &mockModels{emb: emb}
			if reranked {
				models.rr = &mockReranker{prefer: "交接清单"}
			}
			e := newTestEngine(newMemStore(), models)
			ds := indexCorpus(t, e, docs)
			emb.down = kind == "embedding down"
			// as questions (0.2), and as "documents only" (0, one per document)
			for _, req := range []SearchRequest{{Threshold: 0.2}, {MaxPerDoc: 1}} {
				for _, q := range queries {
					req.DatasetID, req.Query = ds, q
					_, rs, err := e.Search(context.Background(), req)
					if err != nil {
						t.Fatal(err)
					}
					out := []string{}
					for _, r := range rs {
						out = append(out, fmt.Sprintf("%s#%d", r.DocID, r.Seq))
					}
					got[fmt.Sprintf("%s, rerank %v, threshold %v: %s", kind, reranked, req.Threshold, q)] = strings.Join(out, " ")
				}
			}
		}
	}
	if *updateAnswerOrder {
		b, err := json.MarshalIndent(got, "", " ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, append(b, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var want map[string]string
	if err := json.Unmarshal(b, &want); err != nil {
		t.Fatal(err)
	}
	if len(want) != len(got) {
		t.Fatalf("%d recorded searches, %d run", len(want), len(got))
	}
	for k, w := range want {
		if got[k] != w {
			t.Errorf("%s\n got %s\nwant %s", k, got[k], w)
		}
	}
}
