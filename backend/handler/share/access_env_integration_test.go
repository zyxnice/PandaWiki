//go:build integration

package share

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/go-playground/validator"
	mysqldriver "github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
	"github.com/gorilla/sessions"
	"github.com/labstack/echo-contrib/session"
	"github.com/labstack/echo/v4"
	"github.com/lib/pq"
	"gorm.io/gorm"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/handler"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/middleware"
	"github.com/chaitin/panda-wiki/pkg/captcha"
	"github.com/chaitin/panda-wiki/pkg/wecomauth"
	"github.com/chaitin/panda-wiki/pkg/wecomauth/wecomtest"
	cacherepo "github.com/chaitin/panda-wiki/repo/cache"
	ipdbrepo "github.com/chaitin/panda-wiki/repo/ipdb"
	mqrepo "github.com/chaitin/panda-wiki/repo/mq"
	pgrepo "github.com/chaitin/panda-wiki/repo/pg"
	"github.com/chaitin/panda-wiki/store/cache"
	"github.com/chaitin/panda-wiki/store/ipdb"
	"github.com/chaitin/panda-wiki/store/pg"
	"github.com/chaitin/panda-wiki/store/rag"
	"github.com/chaitin/panda-wiki/usecase"
)

// Front-end access test environment: the real share handlers, the real
// share login middleware, real usecases and repositories on a real
// database (MySQL or PostgreSQL), a fake retrieval service that applies
// the "answerable" permission the way the built-in retrieval does, and a
// fake OpenAI-compatible model that records every prompt.
//
//	PW_IT_MYSQL_DSN=user:pw@tcp(host)/db go test -tags integration ./handler/share -run IntegrationAccess
//	PW_IT_PG_DSN=postgres://...          go test -tags integration ./handler/share -run IntegrationAccess
//
// Fixed data (every name, summary and body carries a unique marker so a
// test can assert that a whole response does not contain it):
//
//	K1: enterprise login. Groups: dev (研发) > be (后端), mkt (市场).
//	    jia is in be, wu directly in dev, yi is in mkt, both in be and
//	    mkt, ding is in no group.
//	    D open; R all three only for dev; C all closed;
//	    V visible open, visitable and answerable only for dev;
//	    A visible and answerable open, visitable only for dev;
//	    L visible closed, visitable and answerable open;
//	    folder F (open) holds R, V and FD (open);
//	    folder H (visible closed, rest open) holds HD (open);
//	    BE all three only for be; MK all three only for mkt;
//	    P all three partial with no group.
//	K2: enterprise login, user k2u, document K2D open; group k2g grants K2R.
//	K0: no login. D0 open, P0 partial with no group, C0 closed.
type accessEnv struct {
	t      *testing.T
	ctx    context.Context
	db     *pg.DB
	rdb    *cache.Cache
	mr     *miniredis.Miniredis // behind rdb
	e      *echo.Echo
	tag    string
	logger *log.Logger

	k1, k2, k0 *domain.KnowledgeBase
	node       map[string]string // label -> node id
	group      map[string]uint   // label -> auth group id
	auth       map[string]uint   // label -> auths.id

	llm *fakeLLM
	rag *fakeRAG

	appUC  *usecase.AppUsecase
	chatUC *usecase.ChatUsecase
	words  *pgrepo.BlockWordRepo // the one chatUC uses
	chatH  *ShareChatHandler
	// nodeUC: the admin node usecase (permission edits, moves); its message
	// queue is down, so the retrieval index is updated directly (fakeRAG)
	nodeUC  *usecase.NodeUsecase
	convUC  *usecase.ConversationUsecase
	cookies map[string][]*http.Cookie // login label -> session cookies
	cap     *captcha.Captcha
	// corp and wecom: WeCom login for tests that switch a knowledge base to
	// it (K1 to K2 use another login)
	corp  *wecomtest.Corp
	wecom *usecase.WecomAuthUsecase
	// base, cfg, files: for the attachment tests, which add their routes
	base  *handler.BaseHandler
	cfg   *config.Config
	files *usecase.FileAccessUsecase
}

func newAccessDB(t *testing.T) *pg.DB {
	t.Helper()
	var db *pg.DB
	var err error
	if dsn := os.Getenv("PW_IT_MYSQL_DSN"); dsn != "" {
		cfg, perr := mysqldriver.ParseDSN(dsn)
		if perr != nil {
			t.Fatal(perr)
		}
		db, err = pg.NewDB(&config.Config{DB: config.DBConfig{Driver: config.DBDriverMySQL, MySQLDSN: dsn, MySQLDatabase: cfg.DBName}})
	} else if dsn := os.Getenv("PW_IT_PG_DSN"); dsn != "" {
		wd, _ := os.Getwd()
		t.Chdir(filepath.Join(wd, "..", "..", "store", "pg"))
		db, err = pg.NewDB(&config.Config{PG: config.PGConfig{DSN: dsn}})
	} else {
		t.Skip("PW_IT_PG_DSN / PW_IT_MYSQL_DSN not set")
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if sqlDB, err := db.DB.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

func accessFakeCaddy(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "cdy")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return sock
}

// fakeRAG returns every chunk of the queried dataset whose document the
// given groups may ask about, reading the live permissions like the
// built-in retrieval's final check does.
type fakeRAG struct {
	rag.RAGService
	db   *pg.DB
	mu   sync.Mutex
	docs map[string][]*domain.NodeContentChunk // dataset id -> chunks
	// only: when set, only chunks of these node ids are retrieved
	only map[string]bool
	// stale: the index still has every document as answerable for everyone
	stale bool
	// groups: doc id -> answerable groups written to the index directly
	groups map[string][]int
	// asked: the question and the history (used to rewrite it) of the last
	// query
	asked string
	// queries, and how many of them were document searches
	queries, docSearches int
}

// counts returns how many queries came since the last call, and how many of
// them were document searches (rag.QueryRecordsRequest.ListableDocs).
func (f *fakeRAG) counts() (queries, docSearches int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	queries, docSearches = f.queries, f.docSearches
	f.queries, f.docSearches = 0, 0
	return queries, docSearches
}

func (f *fakeRAG) lastAsked() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.asked
}

// retrieveOnly limits retrieval to the given node ids (none: everything).
func (f *fakeRAG) retrieveOnly(nodeIDs ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.only = nil
	if len(nodeIDs) > 0 {
		f.only = map[string]bool{}
		for _, id := range nodeIDs {
			f.only[id] = true
		}
	}
}

func (f *fakeRAG) QueryRecords(ctx context.Context, req *rag.QueryRecordsRequest) (string, []*domain.NodeContentChunk, error) {
	f.mu.Lock()
	chunks := f.docs[req.DatasetID]
	only, stale := f.only, f.stale
	var asked strings.Builder
	for _, m := range req.HistoryMsgs {
		fmt.Fprintf(&asked, "[%s] %s\n", m.Role, m.Content)
	}
	f.asked = asked.String() + "[question] " + req.Query
	f.queries++
	if req.ListableDocs != nil {
		f.docSearches++
	}
	f.mu.Unlock()
	var out []*domain.NodeContentChunk
	for _, c := range chunks {
		var n domain.Node
		if err := f.db.WithContext(ctx).Where("doc_id = ?", c.DocID).First(&n).Error; err != nil {
			continue
		}
		if only != nil && !only[n.ID] {
			continue
		}
		if stale {
			out = append(out, c)
			continue
		}
		// like the built-in retrieval (store/rag/builtin_authority.go):
		// open is everyone, partial the granted groups, anything else
		// (closed, empty, unknown) nobody
		switch n.Permissions.Answerable {
		case consts.NodeAccessPermOpen:
			out = append(out, c)
		case consts.NodeAccessPermPartial:
			if len(req.GroupIDs) == 0 {
				continue
			}
			var cnt int64
			if err := f.db.WithContext(ctx).Model(&domain.NodeAuthGroup{}).
				Where("node_id = ? AND perm = ? AND auth_group_id IN ?", n.ID, consts.NodePermNameAnswerable, req.GroupIDs).
				Count(&cnt).Error; err != nil {
				return "", nil, err
			}
			if cnt > 0 {
				out = append(out, c)
			}
		}
	}
	return req.Query, out, nil
}

// UpdateDocumentGroupIDs records the retrieval index copy of the
// answerable groups (retrieval above reads the live permissions anyway).
func (f *fakeRAG) UpdateDocumentGroupIDs(_ context.Context, _ string, docID string, groupIDs []int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.groups == nil {
		f.groups = map[string][]int{}
	}
	f.groups[docID] = groupIDs
	return nil
}

// downProducer is a message queue that is down.
type downProducer struct{}

func (downProducer) Produce(context.Context, string, string, []byte) error {
	return errors.New("nats: no responders available")
}

// fakeLLM is an OpenAI-compatible streaming chat endpoint that records
// the messages of every request.
type fakeLLM struct {
	srv     *httptest.Server
	mu      sync.Mutex
	prompts []string
	// pieces: the answer, chunk by chunk (none: "answer-<n>")
	pieces []string
	// respond, when set, answers instead of pieces
	respond http.HandlerFunc
}

func (f *fakeLLM) setRespond(h http.HandlerFunc) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.respond = h
}

func newFakeLLM(t *testing.T) *fakeLLM {
	f := &fakeLLM{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []struct {
				Role    string `json:"role"`
				Content any    `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		var sb strings.Builder
		for _, m := range body.Messages {
			fmt.Fprintf(&sb, "[%s] %v\n", m.Role, m.Content)
		}
		f.mu.Lock()
		f.prompts = append(f.prompts, sb.String())
		n := len(f.prompts)
		pieces, respond := f.pieces, f.respond
		f.mu.Unlock()
		if respond != nil {
			respond(w, r)
			return
		}
		if len(pieces) == 0 {
			pieces = []string{fmt.Sprintf("answer-%d", n)}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		chunk := func(content string, finish any) {
			b, _ := json.Marshal(map[string]any{
				"id": "x", "object": "chat.completion.chunk", "created": time.Now().Unix(), "model": "m",
				"choices": []map[string]any{{"index": 0, "delta": map[string]any{"role": "assistant", "content": content}, "finish_reason": finish}},
			})
			_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
		}
		for _, piece := range pieces {
			chunk(piece, nil)
		}
		chunk("", "stop")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(f.srv.Close)
	return f
}

// answer sets the chunks every later answer is sent in.
func (f *fakeLLM) answer(pieces ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pieces = pieces
}

func (f *fakeLLM) last() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.prompts) == 0 {
		return ""
	}
	return f.prompts[len(f.prompts)-1]
}

func (f *fakeLLM) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.prompts)
}

// marker strings of a node label; the leading "_" keeps the marker of D
// from matching inside the one of HD
func mk(tag, label, part string) string { return "_" + label + "-" + part + "-" + tag }

func (env *accessEnv) markers(label string) []string {
	return []string{mk(env.tag, label, "title"), mk(env.tag, label, "summary"), mk(env.tag, label, "content"), env.node[label]}
}

func perms(visible, visitable, answerable consts.NodeAccessPerm) domain.NodePermissions {
	return domain.NodePermissions{Visible: visible, Visitable: visitable, Answerable: answerable}
}

const (
	pOpen    = consts.NodeAccessPermOpen
	pPartial = consts.NodeAccessPermPartial
	pClosed  = consts.NodeAccessPermClosed
)

func newAccessEnv(t *testing.T) *accessEnv {
	t.Helper()
	db := newAccessDB(t)
	mr := miniredis.RunT(t)
	rdb, err := cache.NewCache(&config.Config{Redis: config.RedisConfig{Addr: mr.Addr(), KeyPrefix: "pandawiki:"}})
	if err != nil {
		t.Fatal(err)
	}
	env := &accessEnv{
		t: t, ctx: context.Background(), db: db, rdb: rdb, mr: mr,
		tag:    strings.ReplaceAll(uuid.NewString(), "-", "")[:10],
		logger: &log.Logger{Logger: slog.Default()},
		node:   map[string]string{}, group: map[string]uint{}, auth: map[string]uint{},
		cookies: map[string][]*http.Cookie{},
	}
	env.llm = newFakeLLM(t)
	env.rag = &fakeRAG{db: db, docs: map[string][]*domain.NodeContentChunk{}}
	env.seed()
	env.wire()
	return env
}

func (env *accessEnv) must(err error) {
	env.t.Helper()
	if err != nil {
		env.t.Fatal(err)
	}
}

func (env *accessEnv) seed() {
	t, db, tag := env.t, env.db, env.tag
	now := time.Now()
	login := domain.AccessSettings{EnterpriseAuth: domain.EnterpriseAuth{Enabled: true}, SourceType: consts.SourceTypeGitHub}
	mkKB := func(label string, as domain.AccessSettings) *domain.KnowledgeBase {
		as.BaseURL = "https://" + label + "-" + tag + ".example.com"
		as.Hosts = []string{label + "-" + tag + ".example.com"}
		as.Ports = []int{80}
		kb := &domain.KnowledgeBase{ID: uuid.NewString(), Name: label + tag, DatasetID: "ds-" + label + "-" + tag, AccessSettings: as, CreatedAt: now, UpdatedAt: now}
		env.must(db.Create(kb).Error)
		return kb
	}
	env.k1 = mkKB("k1", login)
	env.k2 = mkKB("k2", login)
	env.k0 = mkKB("k0", domain.AccessSettings{})
	kbIDs := []string{env.k1.ID, env.k2.ID, env.k0.ID}
	t.Cleanup(func() {
		for _, m := range []any{&domain.Node{}, &domain.NodeRelease{}, &domain.KBRelease{}, &domain.KBReleaseNodeRelease{},
			&domain.Nav{}, &domain.NavRelease{}, &domain.App{}, &domain.Auth{}, &domain.AuthGroup{}, &domain.Comment{}, &domain.DocumentFeedback{},
			&domain.Conversation{}, &domain.ConversationMessage{}} {
			db.Where("kb_id IN ?", kbIDs).Delete(m)
		}
		db.Where("id IN ?", kbIDs).Delete(&domain.KnowledgeBase{})
		db.Where("node_id IN ?", lo_values(env.node)).Delete(&domain.NodeAuthGroup{})
		db.Exec("DELETE FROM conversation_message_sources WHERE kb_id IN ?", kbIDs)
	})

	// users and groups
	mkAuth := func(label, kbID string, src consts.SourceType) uint {
		a := &domain.Auth{KBID: kbID, UnionID: label + "-" + tag, SourceType: src, LastLoginTime: now, CreatedAt: now, UpdatedAt: now,
			UserInfo: domain.AuthUserInfo{Username: label}}
		env.must(db.Create(a).Error)
		env.auth[label] = a.ID
		return a.ID
	}
	// K2's widget identity is created first, so an unscoped lookup by
	// source type finds it instead of K1's
	mkAuth("k2widget", env.k2.ID, consts.SourceTypeWidget)
	mkAuth("k2u", env.k2.ID, consts.SourceTypeGitHub)
	mkAuth("jia", env.k1.ID, consts.SourceTypeGitHub)
	mkAuth("yi", env.k1.ID, consts.SourceTypeGitHub)
	mkAuth("ding", env.k1.ID, consts.SourceTypeGitHub)
	mkAuth("wu", env.k1.ID, consts.SourceTypeGitHub)
	mkAuth("both", env.k1.ID, consts.SourceTypeGitHub)
	mkAuth("k1widget", env.k1.ID, consts.SourceTypeWidget)
	mkGroup := func(label, kbID string, parent *uint, members ...uint) uint {
		ids := make(pq.Int64Array, 0, len(members))
		for _, m := range members {
			ids = append(ids, int64(m))
		}
		g := &domain.AuthGroup{Name: label + "-" + tag, KbID: kbID, ParentID: parent, AuthIDs: ids, SourceType: consts.SourceTypeGitHub, CreatedAt: now, UpdatedAt: now}
		env.must(db.Create(g).Error)
		env.group[label] = g.ID
		return g.ID
	}
	dev := mkGroup("dev", env.k1.ID, nil, env.auth["wu"])
	be := mkGroup("be", env.k1.ID, &dev, env.auth["jia"], env.auth["both"])
	mkt := mkGroup("mkt", env.k1.ID, nil, env.auth["yi"], env.auth["both"])
	k2g := mkGroup("k2g", env.k2.ID, nil, env.auth["k2u"], env.auth["k2widget"])
	mkGroup("k0g", env.k0.ID, nil)

	// documents
	type spec struct {
		label, parent string
		folder        bool
		p             domain.NodePermissions
		grant         map[consts.NodePermName]uint // permission -> group
	}
	all := func(g uint) map[consts.NodePermName]uint {
		return map[consts.NodePermName]uint{consts.NodePermNameVisible: g, consts.NodePermNameVisitable: g, consts.NodePermNameAnswerable: g}
	}
	specs := map[*domain.KnowledgeBase][]spec{
		env.k1: {
			{label: "D", p: perms(pOpen, pOpen, pOpen)},
			{label: "F", folder: true, p: perms(pOpen, pOpen, pOpen)},
			{label: "R", parent: "F", p: perms(pPartial, pPartial, pPartial), grant: all(dev)},
			{label: "C", p: perms(pClosed, pClosed, pClosed)},
			{label: "V", parent: "F", p: perms(pOpen, pPartial, pPartial), grant: map[consts.NodePermName]uint{consts.NodePermNameVisitable: dev, consts.NodePermNameAnswerable: dev}},
			{label: "A", p: perms(pOpen, pPartial, pOpen), grant: map[consts.NodePermName]uint{consts.NodePermNameVisitable: dev}},
			{label: "L", p: perms(pClosed, pOpen, pOpen)},
			{label: "FD", parent: "F", p: perms(pOpen, pOpen, pOpen)},
			{label: "H", folder: true, p: perms(pClosed, pOpen, pOpen)},
			{label: "HD", parent: "H", p: perms(pOpen, pOpen, pOpen)},
			{label: "BE", p: perms(pPartial, pPartial, pPartial), grant: all(be)},
			{label: "MK", p: perms(pPartial, pPartial, pPartial), grant: all(mkt)},
			{label: "P", p: perms(pPartial, pPartial, pPartial)},
		},
		env.k2: {
			{label: "K2D", p: perms(pOpen, pOpen, pOpen)},
			{label: "K2R", p: perms(pPartial, pPartial, pPartial), grant: all(k2g)},
		},
		env.k0: {
			{label: "D0", p: perms(pOpen, pOpen, pOpen)},
			{label: "P0", p: perms(pPartial, pPartial, pPartial)},
			{label: "C0", p: perms(pClosed, pClosed, pClosed)},
		},
	}
	for kb, list := range specs {
		navID := uuid.NewString()
		releaseID := uuid.NewString()
		env.must(db.Create(&domain.Nav{ID: navID, Name: "nav-" + kb.Name, KbID: kb.ID, CreatedAt: now, UpdatedAt: now}).Error)
		env.must(db.Create(&domain.KBRelease{ID: releaseID, KBID: kb.ID, Tag: "v1", Message: "m", CreatedAt: now}).Error)
		env.must(db.Create(&domain.NavRelease{ID: uuid.NewString(), NavID: navID, ReleaseID: releaseID, KbID: kb.ID, Name: "nav-" + kb.Name, CreatedAt: now}).Error)
		for _, s := range list {
			env.node[s.label] = uuid.NewString()
		}
		for i, s := range list {
			id := env.node[s.label]
			typ := domain.NodeTypeDocument
			if s.folder {
				typ = domain.NodeTypeFolder
			}
			parent := ""
			if s.parent != "" {
				parent = env.node[s.parent]
			}
			meta := domain.NodeMeta{Summary: mk(tag, s.label, "summary")}
			docID := "doc-" + id
			n := &domain.Node{ID: id, KBID: kb.ID, NavId: navID, Type: typ, Name: mk(tag, s.label, "title"), Content: mk(tag, s.label, "content"),
				Meta: meta, ParentID: parent, Position: float64(i), DocID: docID, Permissions: s.p, CreatedAt: now, UpdatedAt: now, EditTime: now}
			env.must(db.Create(n).Error)
			nr := &domain.NodeRelease{ID: uuid.NewString(), KBID: kb.ID, NodeID: id, DocID: docID, Type: typ, Name: n.Name, Meta: meta,
				Content: n.Content, Position: n.Position, ParentID: parent, CreatedAt: now, UpdatedAt: now}
			env.must(db.Create(nr).Error)
			env.must(db.Create(&domain.KBReleaseNodeRelease{ID: uuid.NewString(), KBID: kb.ID, ReleaseID: releaseID, NodeID: id, NodeReleaseID: nr.ID, NavID: navID, CreatedAt: now}).Error)
			for perm, g := range s.grant {
				env.must(db.Create(&domain.NodeAuthGroup{NodeID: id, AuthGroupID: int(g), Perm: perm, CreatedAt: now}).Error)
			}
			if !s.folder {
				env.rag.docs[kb.DatasetID] = append(env.rag.docs[kb.DatasetID], &domain.NodeContentChunk{
					ID: uuid.NewString(), KBID: kb.ID, DocID: docID, Name: n.Name, Content: n.Content})
			}
		}
	}

	// apps: recommendations on the home page and in the widget, comments on
	recommend := []string{env.node["D"], env.node["R"], env.node["C"], env.node["V"], env.node["L"], env.node["F"]}
	for _, kb := range []*domain.KnowledgeBase{env.k1, env.k2, env.k0} {
		ids := recommend
		switch kb {
		case env.k2:
			ids = []string{env.node["K2D"], env.node["K2R"]}
		case env.k0:
			ids = []string{env.node["D0"], env.node["P0"], env.node["C0"]}
		}
		web := &domain.App{ID: uuid.NewString(), KBID: kb.ID, Name: "web", Type: domain.AppTypeWeb, CreatedAt: now, UpdatedAt: now,
			Settings: domain.AppSettings{Title: "site-" + kb.Name, RecommendNodeIDs: ids,
				WebAppLandingConfigs:  []domain.WebAppLandingConfig{{Type: "basic_doc", NodeIds: ids}},
				WebAppCommentSettings: domain.WebAppCommentSettings{IsEnable: true}}}
		widget := &domain.App{ID: uuid.NewString(), KBID: kb.ID, Name: "widget", Type: domain.AppTypeWidget, CreatedAt: now, UpdatedAt: now,
			Settings: domain.AppSettings{WidgetBotSettings: domain.WidgetBotSettings{IsOpen: true, RecommendNodeIDs: ids}}}
		env.must(db.Create(web).Error)
		env.must(db.Create(widget).Error)
	}

	// the active chat model answers through the fake endpoint
	modelRepo := pgrepo.NewModelRepository(db, env.logger)
	if m, err := modelRepo.GetChatModel(env.ctx); errors.Is(err, gorm.ErrRecordNotFound) {
		nm := &domain.Model{ID: uuid.NewString(), Provider: "OpenAI", Model: "m", BaseURL: env.llm.srv.URL + "/v1", Type: domain.ModelTypeChat, IsActive: true}
		env.must(modelRepo.Create(env.ctx, nm))
		t.Cleanup(func() { db.Delete(&domain.Model{}, "id = ?", nm.ID) })
	} else {
		env.must(err)
		old := *m
		env.must(db.Model(&domain.Model{}).Where("id = ?", m.ID).Updates(map[string]any{"provider": "OpenAI", "base_url": env.llm.srv.URL + "/v1", "api_key": ""}).Error)
		t.Cleanup(func() {
			db.Model(&domain.Model{}).Where("id = ?", old.ID).Updates(map[string]any{"provider": old.Provider, "base_url": old.BaseURL, "api_key": old.APIKey})
		})
	}
}

func lo_values(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for _, v := range m {
		out = append(out, v)
	}
	return out
}

func (env *accessEnv) wire() {
	db, logger, rdb := env.db, env.logger, env.rdb
	cfg := &config.Config{CaddyAPI: accessFakeCaddy(env.t)}
	cfg.Auth.JWT.Secret = "it-secret-of-the-test-environment-" + env.tag // 32 characters at least (share links)
	env.cfg = cfg
	nodeRepo := pgrepo.NewNodeRepository(db, logger)
	navRepo := pgrepo.NewNavRepository(db, logger)
	appRepo := pgrepo.NewAppRepository(db, logger)
	authRepo := pgrepo.NewAuthRepo(db, logger, rdb)
	userRepo := pgrepo.NewUserRepository(db, logger)
	modelRepo := pgrepo.NewModelRepository(db, logger)
	convRepo := pgrepo.NewConversationRepository(db, logger)
	kbRepo := pgrepo.NewKnowledgeBaseRepository(db, cfg, logger, env.rag)
	ipRepo := ipdbrepo.NewIPAddressRepo(ipdb.NewFromBytes(nil, logger), logger)

	llmUC := usecase.NewLLMUsecase(cfg, env.rag, convRepo, kbRepo, nodeRepo, modelRepo, pgrepo.NewPromptRepo(db, logger), logger)
	modelUC := usecase.NewModelUsecase(modelRepo, nodeRepo, nil, env.rag, logger, cfg, kbRepo, pgrepo.NewSystemSettingRepo(db, logger))
	access := usecase.NewShareAccessUsecase(nodeRepo, authRepo, convRepo, logger)
	env.convUC = usecase.NewConversationUsecase(convRepo, nodeRepo, cacherepo.NewGeoCache(rdb, db, logger), logger, ipRepo, authRepo, access)
	env.words = pgrepo.NewBlockWordRepo(db, logger)
	chatUC, err := usecase.NewChatUsecase(llmUC, kbRepo, env.convUC, modelUC, appRepo, env.words, nodeRepo, authRepo, logger, access)
	env.must(err)
	env.chatUC = chatUC
	nodeUC := usecase.NewNodeUsecase(nodeRepo, navRepo, appRepo, mqrepo.NewRAGRepository(downProducer{}), userRepo, kbRepo, llmUC, env.rag, logger, nil, modelRepo, authRepo, modelUC, access)
	env.nodeUC = nodeUC
	env.appUC = usecase.NewAppUsecase(appRepo, authRepo, navRepo, nodeRepo, kbRepo, nodeUC, logger, cfg, chatUC, rdb, access)
	kbUC, err := usecase.NewKnowledgeBaseUsecase(kbRepo, nodeRepo, navRepo, nil, userRepo, env.rag, cacherepo.NewKBRepo(rdb), logger, cfg)
	env.must(err)

	e := echo.New()
	e.Validator = itValidator{validator.New()} // as server/http registers it
	store := sessions.NewCookieStore([]byte("it-session-key-" + env.tag))
	e.Use(session.Middleware(store))
	// test-only login: puts the values the real login handlers put in the
	// session (kb_id, and user_id for an enterprise login)
	e.GET("/it/login", func(c echo.Context) error {
		sess, _ := session.Get(domain.SessionName, c)
		sess.Values["kb_id"] = c.QueryParam("kb")
		if uid := c.QueryParam("uid"); uid != "" {
			var id uint
			_, _ = fmt.Sscan(uid, &id)
			sess.Values["user_id"] = id
		}
		if wecom := c.QueryParam("wecom"); wecom != "" {
			sess.Values["source_type"] = string(consts.SourceTypeWeCom)
			sess.Values[domain.SessionWecomUserIDKey] = wecom
		}
		_ = sess.Save(c.Request(), c.Response())
		return c.NoContent(http.StatusOK)
	})
	env.corp = wecomtest.New()
	corpSrv := httptest.NewServer(env.corp)
	env.t.Cleanup(corpSrv.Close)
	env.wecom = usecase.NewWecomAuthUsecaseWith(config.WecomConfig{CorpID: "ww1", AgentID: "1", Secret: "s", CallbackBaseURL: "https://wiki.example.com"},
		wecomauth.New("ww1", "1", "s", corpSrv.URL, corpSrv.Client()), pgrepo.NewWecomAuthRepo(db, logger), nil, kbRepo, nil, logger)
	shareAuth := middleware.NewShareAuthMiddleware(logger, kbUC, env.wecom)
	env.cap = captcha.NewCaptcha()
	base := handler.NewBaseHandler(e, logger, cfg, nil, shareAuth, env.cap)
	env.base = base
	files := usecase.NewFileAccessUsecase(pgrepo.NewFileAccessRepository(db, logger), nodeRepo, kbRepo, access, rdb, cfg, logger)
	env.files = files
	NewShareAppHandler(e, base, logger, env.appUC)
	NewShareSitemapHandler(e, base, usecase.NewSitemapUsecase(nodeRepo, kbRepo, access, logger), env.appUC, logger)
	NewShareNodeHandler(base, e, nodeUC, logger)
	NewShareNavHandler(base, e, usecase.NewNavUsecase(navRepo, nodeRepo, nil, kbRepo, env.rag, logger), logger)
	NewShareCommentHandler(e, base, logger, usecase.NewCommentUsecase(pgrepo.NewCommentRepository(db, logger), logger, nodeRepo, ipRepo, authRepo, access), env.appUC, files)
	NewShareDocFeedbackHandler(e, base, logger, usecase.NewDocumentFeedbackUsecase(pgrepo.NewDocumentFeedbackRepository(db, logger), nodeRepo, authRepo, ipRepo, access, logger), env.appUC, rdb)
	NewShareConversationHandler(base, e, env.convUC, logger)
	env.chatH = NewShareChatHandler(e, base, logger, env.appUC, chatUC, nil, env.convUC, modelUC, rdb, cfg, files)
	NewShareWechatHandler(e, base, logger, env.appUC, env.convUC, nil, nil, nil)
	NewShareContributeHandler(e, base, logger, usecase.NewContributeUsecase(pgrepo.NewContributeRepo(db, nodeRepo, logger), nodeRepo, nodeUC, access, logger), env.appUC, rdb)
	NewShareCommonHandler(e, base, logger, nil, env.appUC, files)
	env.e = e
}

type itValidator struct{ v *validator.Validate }

func (v itValidator) Validate(i any) error {
	if err := v.v.Struct(i); err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, err.Error())
	}
	return nil
}

// login returns the label used with get/post for a session of kbID
// (uid 0: password login, no personal identity).
func (env *accessEnv) login(label, kbID string, uid uint) string {
	return env.loginWecom(label, kbID, uid, "")
}

// loginWecom is login for a WeCom login of userID ("" = another login).
func (env *accessEnv) loginWecom(label, kbID string, uid uint, userID string) string {
	q := url.Values{"kb": {kbID}, "wecom": {userID}}
	if uid != 0 {
		q.Set("uid", fmt.Sprint(uid))
	}
	rec := httptest.NewRecorder()
	env.e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/it/login?"+q.Encode(), nil))
	if rec.Code != http.StatusOK {
		env.t.Fatalf("login %s: %d", label, rec.Code)
	}
	env.cookies[label] = rec.Result().Cookies()
	return label
}

// do sends a request with the X-KB-ID header the front-end proxy sets and
// the cookies of the login label ("" = no session).
func (env *accessEnv) do(method, target, kbID, who string, body string) *httptest.ResponseRecorder {
	env.t.Helper()
	var r io.Reader
	if body != "" {
		r = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, target, r)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if kbID != "" {
		req.Header.Set("X-KB-ID", kbID)
	}
	req.RemoteAddr = "203.0.113.7:1000"
	for _, c := range env.cookies[who] {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	env.e.ServeHTTP(rec, req)
	return rec
}

// chat runs the chat usecase like the web handler does (user_id of an
// enterprise session becomes AuthUserID) and returns its events.
func (env *accessEnv) chat(req *domain.ChatRequest) []domain.SSEEvent {
	env.t.Helper()
	ch, err := env.chatUC.Chat(env.ctx, req)
	env.must(err)
	var out []domain.SSEEvent
	timeout := time.After(30 * time.Second)
	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				return out
			}
			out = append(out, ev)
		case <-timeout:
			env.t.Fatal("chat stream did not end")
		}
	}
}

func eventOf(events []domain.SSEEvent, typ string) string {
	for _, ev := range events {
		if ev.Type == typ {
			return ev.Content
		}
	}
	return ""
}

func eventsJSON(events []domain.SSEEvent) string {
	b, _ := json.Marshal(events)
	return string(b)
}

// sseBody concatenates the data lines of an SSE response.
func sseBody(rec *httptest.ResponseRecorder) string {
	var sb strings.Builder
	s := bufio.NewScanner(strings.NewReader(rec.Body.String()))
	for s.Scan() {
		sb.WriteString(strings.TrimPrefix(s.Text(), "data: "))
		sb.WriteString("\n")
	}
	return sb.String()
}

func (env *accessEnv) assertNone(where, body string, labels ...string) {
	env.t.Helper()
	for _, l := range labels {
		for _, m := range env.markers(l) {
			if m != "" && strings.Contains(body, m) {
				env.t.Errorf("%s: response contains %q of %s:\n%s", where, m, l, body)
				return
			}
		}
	}
}

func (env *accessEnv) assertHas(where, body string, needles ...string) {
	env.t.Helper()
	for _, n := range needles {
		if !strings.Contains(body, n) {
			env.t.Errorf("%s: response lacks %q:\n%s", where, n, body)
		}
	}
}
