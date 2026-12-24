package builtin

import (
	"fmt"
	"math"
	"math/rand"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSplitMarkdownFollowsStructure(t *testing.T) {
	md := "# 部署\n\n简介段落。\n\n## 外部 Redis\n\n" + strings.Repeat("配置 REDIS_ADDR 和前缀。", 30) +
		"\n\n```yaml\nredis:\n\n  addr: x\n```\n\n| 变量 | 说明 |\n| --- | --- |\n| A | B |\n\n### 账号\n\n" +
		strings.Repeat("阿里云账号写成账号:密码。", 80) + "\n\n## 结尾\n\n短。"
	chunks := SplitMarkdown(md, ChunkOptions{Target: 300, Max: 500, Overlap: 40, MinSection: 40})
	if len(chunks) < 4 {
		t.Fatalf("too few chunks: %d", len(chunks))
	}
	var sawCode, sawTable bool
	for i, c := range chunks {
		if c.Seq != i {
			t.Fatalf("seq %d at %d", c.Seq, i)
		}
		if n := runeLen(c.Text); n > 500 {
			t.Fatalf("chunk %d has %d runes", i, n)
		}
		if strings.Contains(c.Text, "```yaml") {
			sawCode = true
			if !strings.Contains(c.Text, "addr: x\n```") {
				t.Fatalf("code block was split: %q", c.Text)
			}
		}
		if strings.Contains(c.Text, "| 变量 |") {
			sawTable = true
			if !strings.Contains(c.Text, "| A | B |") {
				t.Fatalf("table was split: %q", c.Text)
			}
		}
		if strings.Contains(c.Text, "阿里云账号") && c.Path != "部署 > 外部 Redis > 账号" {
			t.Fatalf("wrong path %q", c.Path)
		}
	}
	if !sawCode || !sawTable {
		t.Fatal("code block or table missing")
	}
	// the intro is tiny and merged into the next section's chunk
	if chunks[0].Path != "部署" || !strings.Contains(chunks[0].Text, "简介段落") {
		t.Fatalf("first chunk: %+v", chunks[0])
	}
	if !strings.Contains(chunks[len(chunks)-1].Text, "短。") {
		t.Fatal("last section lost")
	}
}

func TestSplitMarkdownCodeFenceHashIsNotHeading(t *testing.T) {
	md := "# 脚本\n\n```bash\n# 这是注释，不是标题\necho hi\n```\n"
	chunks := SplitMarkdown(md, DefaultChunkOptions)
	if len(chunks) != 1 || chunks[0].Path != "脚本" || !strings.Contains(chunks[0].Text, "# 这是注释") {
		t.Fatalf("%+v", chunks)
	}
}

func TestSplitMarkdownEmpty(t *testing.T) {
	if c := SplitMarkdown("  \n\n", DefaultChunkOptions); len(c) != 0 {
		t.Fatalf("%+v", c)
	}
}

func TestTerms(t *testing.T) {
	got := Terms("PandaWiki怎么部署？E-1043 锁")
	want := []string{"pandawiki", "怎么", "么部", "部署", "1043", "锁"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v", got)
	}
	idx := IndexTerms("门锁")
	if !slices.Contains(idx, "门锁") || !slices.Contains(idx, "锁") {
		t.Fatalf("index terms %v", idx)
	}
}

func TestBloomHasNoFalseNegativesAndFewFalsePositives(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	set := map[uint64]struct{}{}
	for len(set) < 500 {
		set[r.Uint64()] = struct{}{}
	}
	b := newBloom(set)
	for h := range set {
		if !b.has(h) {
			t.Fatal("false negative")
		}
	}
	fp := 0
	const trials = 200000
	for i := 0; i < trials; i++ {
		if b.has(r.Uint64()) {
			fp++
		}
	}
	rate := float64(fp) / trials
	if rate > 0.03 || math.Abs(rate-b.falsePositiveRate()) > 0.01 {
		t.Fatalf("false positive rate %.4f (estimated %.4f)", rate, b.falsePositiveRate())
	}
}

func TestVectorEncodingAndQuantization(t *testing.T) {
	r := rand.New(rand.NewSource(2))
	v := make([]float32, 1024)
	w := make([]float32, 1024)
	for i := range v {
		v[i] = float32(r.NormFloat64())
		w[i] = v[i] + float32(r.NormFloat64())
	}
	dec, err := DecodeVector(EncodeVector(v))
	if err != nil || !slices.Equal(dec, v) {
		t.Fatal("round trip")
	}
	if _, err := DecodeVector([]byte{1, 2, 3}); err == nil {
		t.Fatal("bad length accepted")
	}
	exact := Cosine(v, w)
	Normalize(v)
	Normalize(w)
	approx := quantize(v).cosine(quantize(w))
	if math.Abs(exact-approx) > 0.01 {
		t.Fatalf("int8 cosine %.4f vs exact %.4f", approx, exact)
	}
}

func TestChangeTrackerOutOfOrderCommits(t *testing.T) {
	var tr changeTracker
	tr.reset(10)
	now := time.Now()
	ch := func(ids ...int64) []Change {
		var out []Change
		for _, id := range ids {
			out = append(out, Change{ID: id, DatasetID: "d", DocID: fmt.Sprint(id)})
		}
		return out
	}
	// 12 committed before 11: 11 becomes a gap
	if f := tr.observe(ch(12), now); len(f) != 1 || tr.cursor != 12 {
		t.Fatalf("fresh=%v cursor=%d", f, tr.cursor)
	}
	if ids := tr.gapIDs(); len(ids) != 1 || ids[0] != 11 {
		t.Fatalf("gaps %v", ids)
	}
	// 11 shows up when asked for by id
	if f := tr.filled(ch(11)); len(f) != 1 || f[0].ID != 11 || len(tr.gaps) != 0 {
		t.Fatalf("fresh=%v gaps=%v", f, tr.gaps)
	}
	// reading forward again returns nothing old
	if f := tr.observe(ch(11, 12), now); len(f) != 0 {
		t.Fatalf("re-applied %v", f)
	}
	// 13 never commits (rolled back): given up after the timeout, counted
	tr.observe(ch(14), now)
	tr.expire(now.Add(gapTimeout - time.Second))
	if len(tr.gaps) != 1 {
		t.Fatal("must keep waiting for 13")
	}
	tr.expire(now.Add(gapTimeout + time.Second))
	if len(tr.gaps) != 0 || tr.skipped != 1 {
		t.Fatalf("gaps=%v skipped=%d", tr.gaps, tr.skipped)
	}
	// a failed application is retried by id
	f := tr.observe(ch(15), now)
	tr.retry(f, now)
	if f := tr.filled(ch(15)); len(f) != 1 {
		t.Fatal("failed change not returned again")
	}
	// a huge jump is not tracked id by id
	tr.observe(ch(15+maxGapSpan+5), now)
	if len(tr.gaps) != 0 || tr.cursor != 15+maxGapSpan+5 {
		t.Fatalf("gaps=%d cursor=%d", len(tr.gaps), tr.cursor)
	}
}

func TestIndexMemoryLayout(t *testing.T) {
	x := newDatasetIndex("k", 8)
	q := quantize([]float32{1, 0, 0, 0, 0, 0, 0, 0})
	x.replaceDoc("a", "a", DocACL{Open: true}, []IndexedChunk{{ID: 1, Vec: q}, {ID: 2, Vec: q}})
	x.replaceDoc("b", "b", DocACL{Open: true}, []IndexedChunk{{ID: 3, Vec: q}})
	x.replaceDoc("a", "a", DocACL{Open: true}, []IndexedChunk{{ID: 4, Vec: q}})
	if s := x.stats(); s.Docs != 2 || s.Chunks != 2 || len(x.chunks) != 3 {
		t.Fatalf("slots should be reused: %+v len=%d", s, len(x.chunks))
	}
	// a chunk of another dimension is never added
	x.replaceDoc("c", "c", DocACL{Open: true}, []IndexedChunk{{ID: 5, Vec: quantize([]float32{1, 0})}})
	if s := x.stats(); s.Chunks != 2 {
		t.Fatalf("%+v", s)
	}
}

// M1: unset configuration (zero) keeps the default write limit.
func TestSetWriteLimitKeepsDefaults(t *testing.T) {
	s := NewMySQLStore(nil, testLogger())
	s.SetWriteLimit(0, 0)
	if s.writes.rows != DefaultWriteRowsPerSec || s.writes.bytes != DefaultWriteBytesPerSec {
		t.Fatalf("limit after SetWriteLimit(0, 0): %v rows/s, %v B/s", s.writes.rows, s.writes.bytes)
	}
	// 200 rows at 200 rows/s cost a second
	if got := s.writes.cost(DefaultWriteRowsPerSec, 0); got != time.Second {
		t.Fatalf("cost: %v", got)
	}
}

// READ COMMITTED (and REPEATABLE READ alike): MAX(id) at start can be read
// while a lower id's transaction is still open; the tracker waits for it,
// but not for ids pruned from the bottom of the log.
func TestChangeTrackerWaitsForOpenIDsAtStart(t *testing.T) {
	var tr changeTracker
	now := time.Now()
	tr.reset(10)
	// window (0, 10]: 1-3 pruned, 7 still open
	present := []Change{{ID: 4}, {ID: 5}, {ID: 6}, {ID: 8}, {ID: 9}, {ID: 10}}
	tr.waitFor(0, present, now)
	if ids := tr.gapIDs(); len(ids) != 1 || ids[0] != 7 {
		t.Fatalf("gaps %v, want [7]", ids)
	}
	if low := tr.lowestGap(); low != 7 {
		t.Fatalf("lowest gap %d", low)
	}
	if f := tr.filled([]Change{{ID: 7, DatasetID: "d", DocID: "x"}}); len(f) != 1 {
		t.Fatal("open id not applied once committed")
	}
	if tr.lowestGap() != 0 {
		t.Fatal("no gap left")
	}
	// empty log: nothing awaited
	var empty changeTracker
	empty.reset(0)
	empty.waitFor(-startWindow, nil, now)
	if len(empty.gaps) != 0 {
		t.Fatal(empty.gaps)
	}
}
