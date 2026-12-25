package usecase

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"

	navv1 "github.com/chaitin/panda-wiki/api/nav/v1"
	v1 "github.com/chaitin/panda-wiki/api/node/v1"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/pkg/ratelimit"
)

// fakeMCPNodes is one document "d1" of kb "kb" (and nothing else).
type fakeMCPNodes struct {
	mcpNodeStore
	node   v1.NodeDetailResp
	events *[]string
	// updateErr: what UpdateNodeDraft answers
	updateErr error
	written   *domain.NodeDraftWrite
	// noSnaps: the document has no draft record yet
	noSnaps bool
	// grouped: what GetNodeGroupedPerms answers; groupedAsked: the ids it
	// was asked for
	grouped      map[string]map[consts.NodePermName]bool
	groupedAsked [][]string
}

func (f *fakeMCPNodes) GetNodeGroupedPerms(_ context.Context, _ string, ids []string) (map[string]map[consts.NodePermName]bool, error) {
	f.groupedAsked = append(f.groupedAsked, ids)
	return f.grouped, nil
}

func (f *fakeMCPNodes) GetByID(_ context.Context, id, kb string) (*v1.NodeDetailResp, error) {
	if id != f.node.ID || kb != f.node.KbID {
		return nil, gorm.ErrRecordNotFound
	}
	n := f.node
	return &n, nil
}

func (f *fakeMCPNodes) UpdateNodeDraft(_ context.Context, w *domain.NodeDraftWrite) (*domain.NodeDraftWriteResult, error) {
	*f.events = append(*f.events, "write")
	if f.updateErr != nil {
		return nil, f.updateErr
	}
	f.written = w
	name, content := f.node.Name, f.node.Content
	if w.Name != nil {
		name = *w.Name
	}
	if w.Content != nil {
		content = *w.Content
	}
	return &domain.NodeDraftWriteResult{Version: domain.NodeDraftVersion(name, content, f.node.Meta.ContentType), Changed: true, SnapshotID: 7}, nil
}

func (f *fakeMCPNodes) ListNodeDraftSnapshots(context.Context, string, string) ([]*domain.NodeDraftSnapshotListItem, error) {
	if f.noSnaps {
		return nil, nil
	}
	return []*domain.NodeDraftSnapshotListItem{{ID: 3, OperatorID: "u-other", OperatorAccount: "other"}}, nil
}

// GetNodeDraftConflict: "other" wrote the draft; not known without records.
func (f *fakeMCPNodes) GetNodeDraftConflict(_ context.Context, kb, id string) (*domain.NodeDraftConflict, error) {
	if id != f.node.ID || kb != f.node.KbID {
		return nil, gorm.ErrRecordNotFound
	}
	c := &domain.NodeDraftConflict{CurrentVersion: domain.NodeDraftVersion(f.node.Name, f.node.Content, f.node.Meta.ContentType), UpdatedAt: f.node.UpdatedAt}
	if !f.noSnaps {
		c.EditorID, c.EditorAccount = "u-other", "other"
	}
	return c, nil
}

type fakeMCPAudit struct {
	events    *[]string
	rows      []domain.MCPAuditLog
	finishes  []domain.MCPAuditFinish
	insertErr error
	finishErr error
}

func (a *fakeMCPAudit) InsertMCPAuditLog(_ context.Context, row *domain.MCPAuditLog) error {
	*a.events = append(*a.events, "audit:"+string(row.Result))
	if a.insertErr != nil {
		return a.insertErr
	}
	row.ID = int64(len(a.rows) + 1)
	a.rows = append(a.rows, *row)
	return nil
}

func (a *fakeMCPAudit) FinishMCPAuditLog(_ context.Context, id int64, f domain.MCPAuditFinish) error {
	*a.events = append(*a.events, "finish:"+string(f.Result))
	if a.finishErr != nil {
		return a.finishErr
	}
	a.finishes = append(a.finishes, f)
	a.rows[id-1].Result = f.Result
	a.rows[id-1].Reason = f.Reason
	a.rows[id-1].NewVersion = f.NewVersion
	return nil
}

type fakeMCPLimiter struct {
	d   ratelimit.MCPDecision
	err error
	// once: keys FirstThisMinute has seen; onceErr: Redis down
	once    map[string]bool
	onceErr error
}

func (l *fakeMCPLimiter) AllowWrite(context.Context, string) (ratelimit.MCPDecision, error) {
	return l.d, l.err
}

func (l *fakeMCPLimiter) FirstThisMinute(_ context.Context, key string) (bool, error) {
	if l.onceErr != nil {
		return false, l.onceErr
	}
	if l.once == nil {
		l.once = map[string]bool{}
	}
	first := !l.once[key]
	l.once[key] = true
	return first, nil
}

// fakeMCPMover answers moves with change (or err) and records them.
type fakeMCPMover struct {
	events *[]string
	moved  []domain.MoveNodeReq
	change *domain.NodeACLChange
	err    error
}

func (m *fakeMCPMover) MoveNodeACL(_ context.Context, req *domain.MoveNodeReq) (*domain.NodeACLChange, error) {
	*m.events = append(*m.events, "move")
	m.moved = append(m.moved, *req)
	if m.err != nil {
		return nil, m.err
	}
	if m.change == nil {
		return &domain.NodeACLChange{}, nil
	}
	return m.change, nil
}

// GetNodeBriefs: d1 at the root and the folder f1 of kb.
func (f *fakeMCPNodes) GetNodeBriefs(_ context.Context, kb string, ids []string) (map[string]*domain.MCPNodeBrief, error) {
	out := map[string]*domain.MCPNodeBrief{}
	for _, id := range ids {
		switch {
		case kb != "kb":
		case id == f.node.ID:
			out[id] = &domain.MCPNodeBrief{ID: id, KBID: kb, Type: domain.NodeTypeDocument}
		case id == "f1":
			out[id] = &domain.MCPNodeBrief{ID: id, KBID: kb, Type: domain.NodeTypeFolder}
		}
	}
	return out, nil
}

func (f *fakeMCPNodes) GetNodeSiblingNeighbor(context.Context, string, string, string, string, bool) (string, error) {
	return "", nil
}

type fakeMCPNavs struct{}

func (fakeMCPNavs) GetList(context.Context, string) ([]navv1.NavListResp, error) { return nil, nil }

type mcpDocEnv struct {
	uc     *MCPDocUsecase
	nodes  *fakeMCPNodes
	mover  *fakeMCPMover
	audit  *fakeMCPAudit
	lim    *fakeMCPLimiter
	events []string
	caller *domain.MCPCaller
}

func newMCPDocEnv(body string) *mcpDocEnv {
	env := &mcpDocEnv{caller: &domain.MCPCaller{TokenID: "t1", UserID: "u1", KBID: "kb", IP: "10.0.0.1", UserAgent: strings.Repeat("ü", 200)}}
	env.nodes = &fakeMCPNodes{events: &env.events, node: v1.NodeDetailResp{ID: "d1", KbID: "kb", Type: domain.NodeTypeDocument,
		Name: "doc", Content: body, Meta: domain.NodeMeta{ContentType: domain.ContentTypeMD}, EditorAccount: "editor", UpdatedAt: time.Now()}}
	env.audit = &fakeMCPAudit{events: &env.events}
	env.lim = &fakeMCPLimiter{d: ratelimit.MCPDecision{Allowed: true}}
	env.mover = &fakeMCPMover{events: &env.events}
	env.uc = newMCPDocUsecase(env.nodes, env.mover, fakeMCPNavs{}, env.audit, env.lim, &log.Logger{Logger: slog.Default()})
	return env
}

func (env *mcpDocEnv) version() string {
	n := env.nodes.node
	return domain.NodeDraftVersion(n.Name, n.Content, n.Meta.ContentType)
}

func strp(s string) *string { return &s }

// wantToolError returns a copy of the refusal (a value, not an error).
func wantToolError(t *testing.T, err error, reason, text string) MCPToolError {
	t.Helper()
	var te *MCPToolError
	if !errors.As(err, &te) || te.Reason != reason || !strings.Contains(te.Msg, text) {
		t.Fatalf("got %v, want tool error %s containing %q", err, reason, text)
	}
	return *te
}

// The audit row is inserted (pending) before the write and finished after
// it; the write never starts without its row.
func TestMCPUpdateAuditsAroundTheWrite(t *testing.T) {
	env := newMCPDocEnv("hello world")
	base := env.version()
	resp, err := env.uc.UpdateDoc(context.Background(), env.caller, &domain.MCPUpdateDocReq{DocID: "d1", BaseVersion: base,
		Edits: []domain.MCPEdit{{OldText: "world", NewText: "there"}}})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(env.events, ","); got != "audit:pending,write,finish:success" {
		t.Fatalf("order: %s", got)
	}
	row := env.audit.rows[0]
	if row.Tool != "update_doc" || row.NodeID != "d1" || row.BaseVersion != base || row.NewVersion != resp.Version ||
		row.Result != domain.MCPAuditSuccess || row.TokenID != "t1" || row.UserID != "u1" || row.KBID != "kb" || row.IP != "10.0.0.1" {
		t.Fatalf("row: %+v", row)
	}
	if len(row.UserAgent) > domain.MCPAuditUserAgentMax || !strings.HasPrefix(row.UserAgent, "ü") {
		t.Fatalf("user agent not cut on a rune: %d bytes", len(row.UserAgent))
	}
	if *env.nodes.written.Content != "hello there" || env.nodes.written.Source != domain.NodeDraftSourceMCP || env.nodes.written.BaseVersion != base {
		t.Fatalf("written: %+v", env.nodes.written)
	}
	if resp.DraftID != 7 || !resp.Changed {
		t.Fatalf("resp: %+v", resp)
	}
}

func TestMCPUpdateNotWrittenWithoutAudit(t *testing.T) {
	env := newMCPDocEnv("hello")
	env.audit.insertErr = errors.New("db down")
	_, err := env.uc.UpdateDoc(context.Background(), env.caller, &domain.MCPUpdateDocReq{DocID: "d1", BaseVersion: env.version(), Content: strp("new")})
	if err == nil {
		t.Fatal("write went ahead")
	}
	for _, e := range env.events {
		if e == "write" {
			t.Fatalf("written without an audit row: %v", env.events)
		}
	}
}

// A result that cannot be recorded leaves the row pending (with the
// version the write was going to produce); the write itself stands.
func TestMCPUpdateFinishFailureLeavesPending(t *testing.T) {
	env := newMCPDocEnv("hello")
	env.audit.finishErr = errors.New("db down")
	resp, err := env.uc.UpdateDoc(context.Background(), env.caller, &domain.MCPUpdateDocReq{DocID: "d1", BaseVersion: env.version(), Content: strp("new")})
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(strings.Join(env.events, ","), "finish:"); n != mcpAuditFinishTries {
		t.Fatalf("finish tried %d times: %v", n, env.events)
	}
	if r := env.audit.rows[0]; r.Result != domain.MCPAuditPending || r.NewVersion != resp.Version {
		t.Fatalf("row: %+v", r)
	}
}

func TestMCPUpdateConflicts(t *testing.T) {
	env := newMCPDocEnv("hello")
	// stale base version: refused before writing, with who changed it last
	_, err := env.uc.UpdateDoc(context.Background(), env.caller, &domain.MCPUpdateDocReq{DocID: "d1", BaseVersion: "stale", Content: strp("x")})
	te := wantToolError(t, err, domain.MCPAuditReasonConflict, "版本冲突")
	if te.Conflict.CurrentVersion != env.version() || te.Conflict.EditorAccount != "other" {
		t.Fatalf("conflict: %+v", te.Conflict)
	}
	if r := env.audit.rows[0]; r.Result != domain.MCPAuditConflict || r.BaseVersion != "stale" {
		t.Fatalf("row: %+v", r)
	}
	// without a draft record who changed the body is not known: never
	// nodes.editor_id, which may only have changed the summary
	env.nodes.noSnaps = true
	_, err = env.uc.UpdateDoc(context.Background(), env.caller, &domain.MCPUpdateDocReq{DocID: "d1", BaseVersion: "stale", Content: strp("x")})
	if te := wantToolError(t, err, domain.MCPAuditReasonConflict, "（未知）"); te.Conflict.EditorAccount != "" || te.Conflict.EditorID != "" {
		t.Fatalf("conflict without a record: %+v", te.Conflict)
	}
	env.nodes.noSnaps = false
	// changed between the read and the locked write: the repository's
	// conflict is reported and audited as such
	env.nodes.updateErr = &domain.NodeDraftConflictError{Conflict: domain.NodeDraftConflict{CurrentVersion: "v9", EditorAccount: "bob"}}
	_, err = env.uc.UpdateDoc(context.Background(), env.caller, &domain.MCPUpdateDocReq{DocID: "d1", BaseVersion: env.version(), Content: strp("x")})
	te = wantToolError(t, err, domain.MCPAuditReasonConflict, "bob")
	if te.Conflict.CurrentVersion != "v9" {
		t.Fatalf("conflict: %+v", te.Conflict)
	}
	if f := env.audit.finishes[len(env.audit.finishes)-1]; f.Result != domain.MCPAuditConflict || f.NewVersion != "" {
		t.Fatalf("finish: %+v", f)
	}
}

func TestMCPUpdateEdits(t *testing.T) {
	env := newMCPDocEnv("aaa b aaa c")
	base := env.version()
	upd := func(edits ...domain.MCPEdit) error {
		_, err := env.uc.UpdateDoc(context.Background(), env.caller, &domain.MCPUpdateDocReq{DocID: "d1", BaseVersion: base, Edits: edits})
		return err
	}
	wantToolError(t, upd(domain.MCPEdit{OldText: "aaa", NewText: "x"}), domain.MCPAuditReasonManyMatches, "出现了 2 次")
	wantToolError(t, upd(domain.MCPEdit{OldText: "zzz", NewText: "x"}), domain.MCPAuditReasonNoMatch, "没有找到")
	// overlapping occurrences count: "aa" is in "xaaay" twice
	wantToolError(t, upd(domain.MCPEdit{OldText: "aaa b", NewText: "xaaay b"}, domain.MCPEdit{OldText: "aa", NewText: "y"}), domain.MCPAuditReasonManyMatches, "第 2 处")
	// the second edit sees the result of the first; a later failure
	// saves nothing
	wantToolError(t, upd(domain.MCPEdit{OldText: "aaa b", NewText: "q"}, domain.MCPEdit{OldText: "nope", NewText: "x"}), domain.MCPAuditReasonNoMatch, "第 2 处")
	for _, e := range env.events {
		if e == "write" {
			t.Fatalf("written: %v", env.events)
		}
	}
	if err := upd(domain.MCPEdit{OldText: "aaa b", NewText: "q"}, domain.MCPEdit{OldText: "aaa", NewText: "r"}); err != nil {
		t.Fatal(err)
	}
	if got := *env.nodes.written.Content; got != "q r c" {
		t.Fatalf("content %q", got)
	}
	wantToolError(t, upd(domain.MCPEdit{OldText: "", NewText: "x"}), domain.MCPAuditReasonInvalid, "为空")
	for _, r := range env.audit.rows[:4] {
		if r.Result != domain.MCPAuditRefused {
			t.Fatalf("refusal audited as %+v", r)
		}
	}
}

func TestMCPUpdateRefusals(t *testing.T) {
	env := newMCPDocEnv("<p>old</p>")
	base := env.version()
	ctx := context.Background()
	upd := func(req domain.MCPUpdateDocReq) error {
		req.DocID, req.BaseVersion = orDefault(req.DocID, "d1"), orDefault(req.BaseVersion, base)
		_, err := env.uc.UpdateDoc(ctx, env.caller, &req)
		return err
	}
	wantToolError(t, upd(domain.MCPUpdateDocReq{DocID: "other", Content: strp("x")}), domain.MCPAuditReasonNotFound, "不存在")
	wantToolError(t, upd(domain.MCPUpdateDocReq{Content: strp(strings.Repeat("x", MCPMaxDocBytes+1))}), domain.MCPAuditReasonTooLarge, "1 MB")
	wantToolError(t, upd(domain.MCPUpdateDocReq{Content: strp("x"), Edits: []domain.MCPEdit{{OldText: "a"}}}), domain.MCPAuditReasonInvalid, "只能选一个")
	wantToolError(t, upd(domain.MCPUpdateDocReq{}), domain.MCPAuditReasonInvalid, "没有要修改")
	wantToolError(t, upd(domain.MCPUpdateDocReq{Title: strp("a\nb")}), domain.MCPAuditReasonInvalid, "换行")
	wantToolError(t, upd(domain.MCPUpdateDocReq{Content: strp("ok\n<script>x</script>")}), domain.MCPAuditReasonHTMLForbidden, "第 2 行")
	// Markdown documents: the Markdown rules
	wantToolError(t, upd(domain.MCPUpdateDocReq{Content: strp("a\n\n[x](javascript:alert(1))")}), domain.MCPAuditReasonHTMLForbidden, "第 3 行：链接地址")
	// limits: over the limit or Redis down, nothing is written
	env.lim.d = ratelimit.MCPDecision{RetryAfter: 12 * time.Second}
	te := wantToolError(t, upd(domain.MCPUpdateDocReq{Content: strp("new")}), domain.MCPAuditReasonRateLimited, "12 秒")
	if te.RetryAfter != 12*time.Second {
		t.Fatalf("retry after %s", te.RetryAfter)
	}
	wantToolError(t, upd(domain.MCPUpdateDocReq{Content: strp("new")}), domain.MCPAuditReasonRateLimited, "12 秒")
	env.lim.d, env.lim.err = ratelimit.MCPDecision{}, ratelimit.ErrMCPLimiterUnavailable
	wantToolError(t, upd(domain.MCPUpdateDocReq{Content: strp("new")}), domain.MCPAuditReasonLimiterDown, "拒绝")
	wantToolError(t, upd(domain.MCPUpdateDocReq{Content: strp("new")}), domain.MCPAuditReasonLimiterDown, "拒绝")
	// refusals by the write limits: one audit row a minute per reason
	limited := map[string]int{}
	for _, r := range env.audit.rows {
		limited[r.Reason]++
	}
	if limited[domain.MCPAuditReasonRateLimited] != 1 || limited[domain.MCPAuditReasonLimiterDown] != 1 || limited[domain.MCPAuditReasonInvalid] != 3 {
		t.Fatalf("audit rows by reason: %v", limited)
	}
	for _, e := range env.events {
		if e == "write" || e == "audit:pending" {
			t.Fatalf("refused write started: %v", env.events)
		}
	}
	// an unchanged body is no write (and spends no write quota)
	env.lim.err = errors.New("must not be asked")
	resp, err := env.uc.UpdateDoc(ctx, env.caller, &domain.MCPUpdateDocReq{DocID: "d1", BaseVersion: base, Content: strp("<p>old</p>")})
	if err != nil || resp.Changed {
		t.Fatalf("unchanged: %+v %v", resp, err)
	}
}

func orDefault(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

func TestMCPReadPages(t *testing.T) {
	env := newMCPDocEnv(strings.Repeat("字", 25000))
	ctx := context.Background()
	r, err := env.uc.ReadDoc(ctx, env.caller, &domain.MCPReadDocReq{DocID: "d1"})
	if err != nil {
		t.Fatal(err)
	}
	if r.TotalChars != 25000 || len([]rune(r.Content)) != mcpReadDefault || r.NextOffset != mcpReadDefault || r.Version != env.version() || r.Notice == "" {
		t.Fatalf("first page: total %d len %d next %d", r.TotalChars, len([]rune(r.Content)), r.NextOffset)
	}
	r, err = env.uc.ReadDoc(ctx, env.caller, &domain.MCPReadDocReq{DocID: "d1", Offset: r.NextOffset, MaxChars: 1 << 30})
	if err != nil || len([]rune(r.Content)) != 5000 || r.NextOffset != -1 {
		t.Fatalf("last page: %d %d %v", len([]rune(r.Content)), r.NextOffset, err)
	}
	if row := env.audit.rows[len(env.audit.rows)-1]; row.Tool != "read_doc" || row.Result != domain.MCPAuditSuccess || row.BaseVersion != env.version() {
		t.Fatalf("read audit: %+v", row)
	}
	_, err = env.uc.ReadDoc(ctx, env.caller, &domain.MCPReadDocReq{DocID: "d1", Offset: 25001})
	wantToolError(t, err, domain.MCPAuditReasonInvalid, "offset")
	// reads are answered even when the audit row cannot be written
	env.audit.insertErr = errors.New("db down")
	if _, err := env.uc.ReadDoc(ctx, env.caller, &domain.MCPReadDocReq{DocID: "d1"}); err != nil {
		t.Fatal(err)
	}
}

func TestMCPReadMarkdownView(t *testing.T) {
	env := newMCPDocEnv(`<h2>标题</h2><p>段落 <strong>粗</strong></p><span data-tag="attachment" data-url="/static-file/a.pdf" data-title="a.pdf">a.pdf</span>`)
	env.nodes.node.Meta.ContentType = domain.ContentTypeHTML
	r, err := env.uc.ReadDoc(context.Background(), env.caller, &domain.MCPReadDocReq{DocID: "d1", View: "markdown"})
	if err != nil {
		t.Fatal(err)
	}
	if !r.Lossy || r.View != "markdown" || !strings.Contains(r.Content, "## 标题") || !strings.Contains(r.Content, "**粗**") {
		t.Fatalf("markdown view: %+v", r)
	}
	if r.Version != env.version() {
		t.Fatal("version of the view, not of the stored body")
	}
	env = newMCPDocEnv(strings.Repeat("<ul><li>a", 200) + strings.Repeat("</li></ul>", 200))
	env.nodes.node.Meta.ContentType = domain.ContentTypeHTML
	_, err = env.uc.ReadDoc(context.Background(), env.caller, &domain.MCPReadDocReq{DocID: "d1", View: "markdown"})
	wantToolError(t, err, domain.MCPAuditReasonTooLarge, "不带 view")
	if r, err := env.uc.ReadDoc(context.Background(), env.caller, &domain.MCPReadDocReq{DocID: "d1"}); err != nil || r.View != "raw" {
		t.Fatalf("the source: %v", err)
	}
}

// Refusals of a known token are recorded once a minute per token and
// reason, also when Redis cannot tell (then per process, bounded).
func TestMCPAuditKeyRefusalOncePerMinute(t *testing.T) {
	env := newMCPDocEnv("")
	ctx := context.Background()
	now := time.Date(2026, 12, 23, 10, 0, 5, 0, time.UTC)
	env.uc.now = func() time.Time { return now }
	refuse := func(token, reason string) {
		env.uc.AuditKeyRefusal(ctx, &domain.MCPCaller{TokenID: token, UserID: "u", KBID: "kb", IP: "10.0.0.2", UserAgent: "ua"},
			domain.MCPAuditToolRequest, reason)
	}
	for i := 0; i < 5; i++ {
		refuse("t1", domain.MCPAuditReasonTokenRevoked)
		refuse("t1", domain.MCPAuditReasonRateLimited)
		refuse("t2", domain.MCPAuditReasonTokenRevoked)
	}
	if len(env.audit.rows) != 3 {
		t.Fatalf("%d rows", len(env.audit.rows))
	}
	r := env.audit.rows[0]
	if r.TokenID != "t1" || r.UserID != "u" || r.KBID != "kb" || r.Tool != domain.MCPAuditToolRequest || r.Result != domain.MCPAuditRefused ||
		r.Reason != domain.MCPAuditReasonTokenRevoked || r.IP != "10.0.0.2" || r.UserAgent != "ua" {
		t.Fatalf("row %+v", r)
	}

	// Redis down: once per minute in this process
	env.lim.onceErr = ratelimit.ErrMCPLimiterUnavailable
	env.audit.rows = nil
	for i := 0; i < 5; i++ {
		refuse("t1", domain.MCPAuditReasonTokenRevoked)
	}
	if len(env.audit.rows) != 1 {
		t.Fatalf("redis down: %d rows", len(env.audit.rows))
	}
	now = now.Add(time.Minute)
	refuse("t1", domain.MCPAuditReasonTokenRevoked)
	refuse("t1", domain.MCPAuditReasonTokenRevoked)
	if len(env.audit.rows) != 2 {
		t.Fatalf("next minute: %d rows", len(env.audit.rows))
	}
	// and at most mcpMinuteSetMax keys a minute
	env.audit.rows = nil
	for i := 0; i < mcpMinuteSetMax+50; i++ {
		refuse(fmt.Sprintf("k%d", i), domain.MCPAuditReasonTokenExpired)
	}
	if len(env.audit.rows) != mcpMinuteSetMax-1 {
		t.Fatalf("bounded: %d rows", len(env.audit.rows))
	}
}

// A move goes through the console's move (permissions recomputed, index
// synced) and never confirms a widening: one that would widen access is
// refused, telling to use the console.
func TestMCPMoveDocAccessWiden(t *testing.T) {
	env := newMCPDocEnv("body")
	f1 := "f1"
	resp, err := env.uc.MoveDoc(context.Background(), env.caller, &domain.MCPMoveDocReq{DocID: "d1", ParentID: &f1})
	if err != nil || !resp.Changed {
		t.Fatalf("move: %+v %v", resp, err)
	}
	if len(env.mover.moved) != 1 || env.mover.moved[0] != (domain.MoveNodeReq{ID: "d1", KbID: "kb", ParentID: "f1"}) {
		t.Fatalf("moved %+v", env.mover.moved)
	}
	// nothing inherits, or the new folder allows the same: no permission
	// changed, so none is said to have
	if strings.Contains(resp.Message, "权限") {
		t.Errorf("move without permission changes: %q", resp.Message)
	}
	env.mover.change = &domain.NodeACLChange{ChangedIDs: []string{"d1", "d2"}, Impact: domain.NodeACLImpact{Changed: 2}}
	resp, err = env.uc.MoveDoc(context.Background(), env.caller, &domain.MCPMoveDocReq{DocID: "d1", ParentID: &f1})
	if err != nil || !strings.Contains(resp.Message, "2 个跟随上级目录权限的文档或目录已改用新目录的权限（不会让更多人看到）") ||
		strings.Contains(resp.Message, "收紧") {
		t.Fatalf("move that narrowed 2: %+v %v", resp, err)
	}

	for _, refusal := range []error{
		fmt.Errorf("move: %w", &domain.NodeACLWidenError{Impact: domain.NodeACLImpact{Changed: 3, Widened: 2, Token: "t"}}),
		&domain.NodeACLTooManyError{Changed: 2500, Widened: 2500},
	} {
		env.mover.err = refusal
		root := ""
		_, err = env.uc.MoveDoc(context.Background(), env.caller, &domain.MCPMoveDocReq{DocID: "d1", ParentID: &root})
		var te *MCPToolError
		if !errors.As(err, &te) || te.Reason != domain.MCPAuditReasonAccessWiden || !strings.HasPrefix(te.Msg, "访问范围会变大，请到后台操作") {
			t.Fatalf("widening move: %v", err)
		}
		if last := env.audit.rows[len(env.audit.rows)-1]; last.Result != domain.MCPAuditRefused || last.Reason != domain.MCPAuditReasonAccessWiden {
			t.Errorf("audit of the refused move: %+v", last)
		}
	}
	for _, m := range env.mover.moved {
		if m.ConfirmWiden != "" {
			t.Errorf("MCP move sent a confirmation: %+v", m)
		}
	}
}

// access describes the permission of opening (visitable) as scope and the
// other two as they are; unset and unknown levels are closed; a partial
// one that names no user group lets nobody in and says so.
func TestMCPAccess(t *testing.T) {
	g := func(names ...consts.NodePermName) map[consts.NodePermName]bool {
		m := map[consts.NodePermName]bool{}
		for _, n := range names {
			m[n] = true
		}
		return m
	}
	p := func(visible, visitable, answerable string) domain.NodePermissions {
		return domain.NodePermissions{Visible: consts.NodeAccessPerm(visible), Visitable: consts.NodeAccessPerm(visitable), Answerable: consts.NodeAccessPerm(answerable)}
	}
	for _, c := range []struct {
		name    string
		perms   domain.NodePermissions
		grouped map[consts.NodePermName]bool
		want    MCPAccess
	}{
		{"three levels", p("open", "partial", "closed"), g(consts.NodePermNameVisitable),
			MCPAccess{Scope: "partial", ScopeText: "部分开放", Visible: "open", Answerable: "closed"}},
		{"another three", p("closed", "open", "partial"), g(consts.NodePermNameAnswerable),
			MCPAccess{Scope: "open", ScopeText: "开放", Visible: "closed", Answerable: "partial"}},
		{"unknown values", p("public", "everyone", "open"), nil,
			MCPAccess{Scope: "closed", ScopeText: "完全禁止", Visible: "closed", Answerable: "open"}},
		{"empty", domain.NodePermissions{}, nil,
			MCPAccess{Scope: "closed", ScopeText: "完全禁止", Visible: "closed", Answerable: "closed"}},
		{"partial without groups", p("partial", "partial", "partial"), nil,
			MCPAccess{Scope: "partial", ScopeText: MCPPartialNobodyText, Visible: "partial", Answerable: "partial",
				Note: "导航内可见、可被访问、可被问答设为部分开放，但没有选择任何用户组，目前没人能在导航里看到、访问、问答"}},
		{"only answering without groups", p("open", "partial", "partial"), g(consts.NodePermNameVisitable),
			MCPAccess{Scope: "partial", ScopeText: "部分开放", Visible: "open", Answerable: "partial",
				Note: "可被问答设为部分开放，但没有选择任何用户组，目前没人能问答"}},
		{"a group of another permission does not count", p("partial", "partial", "closed"), g(consts.NodePermNameVisible),
			MCPAccess{Scope: "partial", ScopeText: MCPPartialNobodyText, Visible: "partial", Answerable: "closed",
				Note: "可被访问设为部分开放，但没有选择任何用户组，目前没人能访问"}},
	} {
		if got := mcpAccess(c.perms, c.grouped); got != c.want {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
}

// read_doc asks for the user groups only when a permission is partial.
func TestMCPReadDocAccess(t *testing.T) {
	env := newMCPDocEnv("body")
	ctx := context.Background()
	env.nodes.node.Permissions = domain.NodePermissions{Visible: consts.NodeAccessPermOpen, Visitable: consts.NodeAccessPermClosed, Answerable: "x"}
	r, err := env.uc.ReadDoc(ctx, env.caller, &domain.MCPReadDocReq{DocID: "d1"})
	if err != nil || r.Access != (MCPAccess{Scope: "closed", ScopeText: "完全禁止", Visible: "open", Answerable: "closed"}) || len(env.nodes.groupedAsked) != 0 {
		t.Fatalf("no partial: %+v %v, asked %v", r, err, env.nodes.groupedAsked)
	}
	env.nodes.node.Permissions = domain.NodePermissions{Visible: consts.NodeAccessPermPartial, Visitable: consts.NodeAccessPermPartial, Answerable: consts.NodeAccessPermPartial}
	r, err = env.uc.ReadDoc(ctx, env.caller, &domain.MCPReadDocReq{DocID: "d1"})
	if err != nil || r.Access.ScopeText != MCPPartialNobodyText || len(env.nodes.groupedAsked) != 1 || env.nodes.groupedAsked[0][0] != "d1" {
		t.Fatalf("partial without groups: %+v %v, asked %v", r.Access, err, env.nodes.groupedAsked)
	}
	env.nodes.grouped = map[string]map[consts.NodePermName]bool{"d1": {consts.NodePermNameVisible: true, consts.NodePermNameVisitable: true, consts.NodePermNameAnswerable: true}}
	r, err = env.uc.ReadDoc(ctx, env.caller, &domain.MCPReadDocReq{DocID: "d1"})
	if err != nil || r.Access != (MCPAccess{Scope: "partial", ScopeText: "部分开放", Visible: "partial", Answerable: "partial"}) {
		t.Fatalf("partial with groups: %+v %v", r.Access, err)
	}
}
