package v1

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/go-playground/validator"
	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	crawlerv1 "github.com/chaitin/panda-wiki/api/crawler/v1"
	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/handler"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/middleware"
	"github.com/chaitin/panda-wiki/pkg/captcha"
	"github.com/chaitin/panda-wiki/store/cache"
	"github.com/chaitin/panda-wiki/usecase"
)

// allowKB lets the caller manage every knowledge base (the permission
// itself is covered by the kb scope tests).
type allowKB struct{ middleware.AuthMiddleware }

func (allowKB) CheckKBPerm(echo.Context, string, consts.UserKBPermission) error { return nil }

// fakeCrawler is the crawler service. Task lists answer with the requested
// tasks, preceded by the extra ones; downloads are recorded.
type fakeCrawler struct {
	mu        sync.Mutex
	extra     []string
	listCalls int
	listIDs   []string // uuid of each list request
	downloads []string
}

func (f *fakeCrawler) serve(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		switch {
		case r.URL.Path == "/api/docs/url/list":
			f.listIDs = append(f.listIDs, r.URL.Query().Get("uuid"))
			_, _ = io.WriteString(w, `{"success":true,"data":{"docs":{}}}`)
		case r.URL.Path == "/api/docs/url/export":
			_, _ = fmt.Fprintf(w, `{"success":true,"data":"task-%s"}`, uuid.NewString())
		case r.URL.Path == "/api/tasks/list":
			f.listCalls++
			var body struct {
				IDs []string `json:"ids"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			var data []map[string]string
			for _, id := range append(append([]string(nil), f.extra...), body.IDs...) {
				data = append(data, map[string]string{"task_id": id, "status": "completed", "markdown": "/" + id + ".md"})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": data})
		case strings.HasPrefix(r.URL.Path, "/api/tasks/download/"):
			name := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/tasks/download/"), ".md")
			f.downloads = append(f.downloads, name)
			_, _ = io.WriteString(w, "content of "+name)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

type crawlerEnv struct {
	t       *testing.T
	e       *echo.Echo
	h       *CrawlerHandler
	crawler *fakeCrawler
	uc      *usecase.CrawlerUsecase
}

func newCrawlerEnv(t *testing.T) *crawlerEnv {
	mr := miniredis.RunT(t)
	f := &fakeCrawler{}
	srv := f.serve(t)
	cfg := &config.Config{Redis: config.RedisConfig{Addr: mr.Addr()}, Crawler: config.CrawlerConfig{BaseURL: srv.URL}}
	rdb, err := cache.NewCache(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rdb.Close() })
	logger := log.NewLogger(cfg)
	uc, err := usecase.NewCrawlerUsecase(logger, nil, rdb, cfg)
	if err != nil {
		t.Fatal(err)
	}
	e := echo.New()
	e.Validator = structValidator{validator.New()}
	h := &CrawlerHandler{
		BaseHandler: handler.NewBaseHandler(e, logger, cfg, nil, nil, captcha.NewCaptcha()),
		auth:        allowKB{},
		logger:      logger,
		usecase:     uc,
		config:      cfg,
	}
	return &crawlerEnv{t: t, e: e, h: h, crawler: f, uc: uc}
}

// call runs a handler directly (the routes' auth middleware is covered by
// the kb scope tests).
func (c *crawlerEnv) call(f echo.HandlerFunc, method, target, body string) (bool, json.RawMessage) {
	c.t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	if err := f(c.e.NewContext(req, rec)); err != nil {
		c.t.Fatal(err)
	}
	var resp struct {
		Success bool            `json:"success"`
		Data    json.RawMessage `json:"data"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	return resp.Success, resp.Data
}

func (c *crawlerEnv) export(kbID, parseID string) (string, bool) {
	c.t.Helper()
	ok, data := c.call(c.h.CrawlerExport, http.MethodPost, "/", fmt.Sprintf(`{"kb_id":%q,"id":%q,"doc_id":"d"}`, kbID, parseID))
	var r crawlerv1.CrawlerExportResp
	_ = json.Unmarshal(data, &r)
	return r.TaskId, ok
}

// An empty task list (or an empty task id) is refused before the crawler
// is asked: by request validation, and by the task scope check itself.
func TestCrawlerResultsEmptyTaskIDs(t *testing.T) {
	c := newCrawlerEnv(t)
	for _, body := range []string{`{"task_ids":[]}`, `{"task_ids":[""]}`, `{}`} {
		if ok, _ := c.call(c.h.CrawlerResults, http.MethodPost, "/", body); ok {
			t.Fatalf("%s accepted", body)
		}
	}
	c.e.Validator = noValidation{}
	for _, body := range []string{`{"task_ids":[]}`, `{"task_ids":[""]}`} {
		if ok, _ := c.call(c.h.CrawlerResults, http.MethodPost, "/", body); ok {
			t.Fatalf("%s accepted by the task scope check", body)
		}
	}
	if c.crawler.listCalls != 0 {
		t.Fatalf("crawler asked %d times for an empty task list", c.crawler.listCalls)
	}
}

type noValidation struct{}

func (noValidation) Validate(any) error { return nil }

// Results of tasks that were not requested are neither downloaded nor
// returned; the single result is the requested task's, not the first entry.
func TestCrawlerResultsOnlyRequestedTasks(t *testing.T) {
	c := newCrawlerEnv(t)
	kb := uuid.NewString()
	ok, data := c.call(c.h.CrawlerParse, http.MethodPost, "/", fmt.Sprintf(`{"kb_id":%q,"crawler_source":"url","key":"https://example.com"}`, kb))
	var parsed crawlerv1.CrawlerParseResp
	if _ = json.Unmarshal(data, &parsed); !ok || parsed.ID == "" {
		t.Fatalf("parse: %s", data)
	}
	task, ok := c.export(kb, parsed.ID)
	if !ok {
		t.Fatal("export failed")
	}
	c.crawler.extra = []string{"someone-elses-task"}

	ok, data = c.call(c.h.CrawlerResults, http.MethodPost, "/", fmt.Sprintf(`{"task_ids":[%q]}`, task))
	var results crawlerv1.CrawlerResultsResp
	_ = json.Unmarshal(data, &results)
	if !ok || len(results.List) != 1 || results.List[0].TaskId != task || results.List[0].Content != "content of "+task {
		t.Fatalf("results: %s", data)
	}

	ok, data = c.call(c.h.CrawlerResult, http.MethodGet, "/?task_id="+task, "")
	var result crawlerv1.CrawlerResultResp
	_ = json.Unmarshal(data, &result)
	if !ok || result.Content != "content of "+task {
		t.Fatalf("result: %s", data)
	}
	for _, d := range c.crawler.downloads {
		if d != task {
			t.Fatalf("downloaded %s, which was not requested", d)
		}
	}
}

// The parse id is generated by the server: two knowledge bases parsing the
// same uploaded file key get different ids, and one cannot export with the
// other's id. Parse and export within one knowledge base work.
func TestCrawlerParseIDNotFromRequest(t *testing.T) {
	c := newCrawlerEnv(t)
	kbA, kbB := uuid.NewString(), uuid.NewString()
	key := kbA + "/" + uuid.NewString() + ".docx"
	parse := func(kb string) string {
		t.Helper()
		ok, data := c.call(c.h.CrawlerParse, http.MethodPost, "/", fmt.Sprintf(`{"kb_id":%q,"crawler_source":"file","key":%q,"filename":"a.docx"}`, kb, key))
		var r crawlerv1.CrawlerParseResp
		if _ = json.Unmarshal(data, &r); !ok || r.ID == "" {
			t.Fatalf("parse for %s: %s", kb, data)
		}
		return r.ID
	}
	idA := parse(kbA)
	idB := parse(kbB)
	if idA == idB {
		t.Fatalf("both knowledge bases got parse id %s", idA)
	}
	if strings.Contains(key, idA) || strings.Contains(key, idB) {
		t.Fatal("parse id taken from the request key")
	}
	if _, ok := c.export(kbB, idA); ok {
		t.Fatal("knowledge base B exported with A's parse id")
	}
	if _, ok := c.export(kbA, idA); !ok {
		t.Fatal("export of A's own parse failed")
	}
	if _, ok := c.export(kbB, idB); !ok {
		t.Fatal("export of B's own parse failed")
	}
	if idA2 := parse(kbA); idA2 == idA {
		t.Fatal("a repeated parse reused the id")
	} else if _, ok := c.export(kbA, idA2); !ok {
		t.Fatal("export of a repeated parse failed")
	}
	if len(c.crawler.listIDs) != 3 || c.crawler.listIDs[0] != idA || c.crawler.listIDs[1] != idB {
		t.Fatalf("crawler list ids %v", c.crawler.listIDs)
	}
}

// The request validation refuses an empty list and empty ids by itself.
func TestCrawlerResultsReqValidation(t *testing.T) {
	v := validator.New()
	for _, ids := range [][]string{nil, {}, {""}, {"t1", ""}} {
		if err := v.Struct(crawlerv1.CrawlerResultsReq{TaskIds: ids}); err == nil {
			t.Fatalf("task_ids %q accepted", ids)
		}
	}
	if err := v.Struct(crawlerv1.CrawlerResultsReq{TaskIds: []string{"t1"}}); err != nil {
		t.Fatal(err)
	}
}
