package v1

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/go-playground/validator"
	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	crawlerv1 "github.com/chaitin/panda-wiki/api/crawler/v1"
	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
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
	drop      []string // requested tasks left out of the answer
	listCalls int
	listIDs   []string // uuid of each list request
	downloads []string
	// the crawler repeats the address of the file it reads: in the title and
	// the text of the document, or (failed) as the error of every answer
	repeatURL bool
	failed    bool
	fileURL   string
}

func (f *fakeCrawler) serve(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		switch {
		case r.URL.Path == "/api/docs/url/list":
			f.listIDs = append(f.listIDs, r.URL.Query().Get("uuid"))
			f.fileURL = r.URL.Query().Get("url")
			if f.repeatURL {
				_ = json.NewEncoder(w).Encode(map[string]any{"success": !f.failed, "msg": "cannot read " + f.fileURL, "data": map[string]any{"docs": map[string]any{
					"value":    map[string]any{"title": f.fileURL},
					"children": []any{map[string]any{"value": map[string]any{"title": f.fileURL, "summary": f.fileURL}}},
				}}})
				return
			}
			_, _ = io.WriteString(w, `{"success":true,"data":{"docs":{}}}`)
		case r.URL.Path == "/api/docs/url/export":
			if f.failed {
				_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "msg": "cannot read " + f.fileURL})
				return
			}
			_, _ = fmt.Fprintf(w, `{"success":true,"data":"task-%s"}`, uuid.NewString())
		case r.URL.Path == "/api/tasks/list":
			f.listCalls++
			var body struct {
				IDs []string `json:"ids"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			var data []map[string]string
			for _, id := range append(append([]string(nil), f.extra...), body.IDs...) {
				if slices.Contains(f.drop, id) {
					continue
				}
				task := map[string]string{"task_id": id, "status": "completed", "markdown": "/" + id + ".md"}
				if f.failed {
					task["status"], task["err"] = "failed", "cannot read "+f.fileURL
				}
				data = append(data, task)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": data})
		case strings.HasPrefix(r.URL.Path, "/api/tasks/download/"):
			name := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/tasks/download/"), ".md")
			f.downloads = append(f.downloads, name)
			_, _ = io.WriteString(w, "content of "+name)
			if f.repeatURL {
				_, _ = io.WriteString(w, " from "+f.fileURL)
			}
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
	logs    *syncBuffer
}

// syncBuffer collects log output from concurrent writers.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

// lines returns the log lines containing msg.
func (s *syncBuffer) lines(msg string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, l := range strings.Split(s.b.String(), "\n") {
		if strings.Contains(l, msg) {
			out = append(out, l)
		}
	}
	return out
}

func newCrawlerEnv(t *testing.T) *crawlerEnv {
	return newCrawlerEnvWithFiles(t, func(cfg *config.Config) usecase.InternalFiles { return unsignedFiles{cfg} })
}

func newCrawlerEnvWithFiles(t *testing.T, files func(cfg *config.Config) usecase.InternalFiles) *crawlerEnv {
	mr := miniredis.RunT(t)
	f := &fakeCrawler{}
	srv := f.serve(t)
	cfg := &config.Config{Redis: config.RedisConfig{Addr: mr.Addr()}, Crawler: config.CrawlerConfig{BaseURL: srv.URL}}
	rdb, err := cache.NewCache(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rdb.Close() })
	logs := &syncBuffer{}
	logger := &log.Logger{Logger: slog.New(slog.NewTextHandler(logs, nil))}
	uc, err := usecase.NewCrawlerUsecase(logger, nil, rdb, cfg, files(cfg))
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
	return &crawlerEnv{t: t, e: e, h: h, crawler: f, uc: uc, logs: logs}
}

// unsignedFiles is usecase.InternalFiles without attachment access control.
type unsignedFiles struct{ cfg *config.Config }

func (f unsignedFiles) InternalFileURL(_ context.Context, _, key string, _ time.Duration) (string, error) {
	return f.cfg.StaticFileInternalURL(key), nil
}

// signedFiles is usecase.InternalFiles where files are protected: usable is
// the only file that may be imported.
type signedFiles struct {
	cfg    *config.Config
	usable string
}

func (f signedFiles) InternalFileURL(_ context.Context, _, key string, ttl time.Duration) (string, error) {
	if key != f.usable {
		return "", usecase.ErrFileNotUsable
	}
	return f.cfg.StaticFileInternalURL(domain.NewFileSigner("secret").Sign(key, time.Now().Add(ttl))), nil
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

// Tasks the crawler does not answer for are reported as an error, not as
// completed: nothing is downloaded, and the log names the missing ids and
// the ids the crawler did return (no download paths). Repeated ids in the
// request are not mistaken for missing ones.
func TestCrawlerResultsMissingTasks(t *testing.T) {
	const missingMsg = "crawler returned no result for requested tasks"
	cases := []struct {
		name      string
		request   []string
		drop      []string
		extra     []string
		missing   []string
		returned  []string
		downloads int
	}{
		{name: "all missing", request: []string{"t1", "t2"}, drop: []string{"t1", "t2"}, extra: []string{"other"},
			missing: []string{"t1", "t2"}, returned: []string{"other"}},
		{name: "some missing", request: []string{"t1", "t2", "t3"}, drop: []string{"t2"},
			missing: []string{"t2"}, returned: []string{"t1", "t3"}},
		{name: "repeated ids", request: []string{"t1", "t1", "t2", "t2"}, downloads: 2},
		{name: "all returned", request: []string{"t1", "t2"}, extra: []string{"other"}, downloads: 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := newCrawlerEnv(t)
			c.crawler.drop, c.crawler.extra = tc.drop, tc.extra
			res, err := c.uc.ScrapeGetResults(context.Background(), tc.request)
			lines := c.logs.lines(missingMsg)
			if len(c.crawler.downloads) != tc.downloads {
				t.Fatalf("downloaded %v, want %d", c.crawler.downloads, tc.downloads)
			}
			if tc.missing == nil {
				if err != nil || res.Status != consts.CrawlerStatusCompleted || len(res.List) != tc.downloads || len(lines) != 0 {
					t.Fatalf("err %v, result %+v, logs %v", err, res, lines)
				}
				return
			}
			if err == nil {
				t.Fatalf("missing tasks reported as %+v", res)
			}
			if len(lines) != 1 {
				t.Fatalf("log lines %v", lines)
			}
			for _, id := range tc.missing {
				if !strings.Contains(lines[0], "missing=") || !strings.Contains(lines[0], `\"`+id+`\"`) {
					t.Fatalf("missing id %s not logged: %s", id, lines[0])
				}
			}
			returnedPart := lines[0][strings.Index(lines[0], "returned="):]
			for _, id := range tc.returned {
				if !strings.Contains(returnedPart, `\"`+id+`\"`) {
					t.Fatalf("returned id %s not logged: %s", id, lines[0])
				}
			}
			if strings.Contains(lines[0], ".md") || strings.Contains(lines[0], "/api/tasks/download") {
				t.Fatalf("download path in the log: %s", lines[0])
			}
		})
	}
}

// The single task query logs a missing task the same way.
func TestCrawlerResultMissingTask(t *testing.T) {
	c := newCrawlerEnv(t)
	c.crawler.drop, c.crawler.extra = []string{"t1"}, []string{"other"}
	if _, err := c.uc.ScrapeGetResult(context.Background(), "t1"); err == nil {
		t.Fatal("missing task not reported")
	}
	lines := c.logs.lines("crawler returned no result for requested tasks")
	if len(lines) != 1 || !strings.Contains(lines[0], `\"t1\"`) || !strings.Contains(lines[0], `\"other\"`) || len(c.crawler.downloads) != 0 {
		t.Fatalf("logs %v, downloads %v", lines, c.crawler.downloads)
	}
}

// Many or long returned ids are cut in the log.
func TestCrawlerMissingTaskLogTruncated(t *testing.T) {
	c := newCrawlerEnv(t)
	long := strings.Repeat("x", 500)
	for i := 0; i < 100; i++ {
		c.crawler.extra = append(c.crawler.extra, fmt.Sprintf("%s-%03d", long, i))
	}
	c.crawler.drop = []string{"t1"}
	if _, err := c.uc.ScrapeGetResults(context.Background(), []string{"t1"}); err == nil {
		t.Fatal("missing task not reported")
	}
	lines := c.logs.lines("crawler returned no result for requested tasks")
	if len(lines) != 1 || len(lines[0]) > 4000 || !strings.Contains(lines[0], "(+80 more)") || strings.Contains(lines[0], long) {
		t.Fatalf("log not truncated (%d bytes): %.300s", len(lines[0]), lines[0])
	}
}

// Where files are protected the crawler gets a signed address. It ends in
// the file's name, and the signature goes no further: not into titles, texts
// or logs, whatever the crawler answers.
func TestCrawlerFileSignature(t *testing.T) {
	kb := uuid.NewString()
	key := kb + "/" + uuid.NewString() + ".docx"
	env := func(t *testing.T) *crawlerEnv {
		return newCrawlerEnvWithFiles(t, func(cfg *config.Config) usecase.InternalFiles { return signedFiles{cfg, key} })
	}
	parse := func(c *crawlerEnv, key string) (bool, string) {
		ok, data := c.call(c.h.CrawlerParse, http.MethodPost, "/", fmt.Sprintf(`{"kb_id":%q,"crawler_source":"file","key":%q,"filename":"a.docx"}`, kb, key))
		return ok, string(data)
	}
	clean := func(c *crawlerEnv, what string, texts ...string) {
		t.Helper()
		sig := domain.RedactFileSignatures(c.crawler.fileURL)
		if sig == c.crawler.fileURL {
			t.Fatalf("the crawler got no signature: %s", c.crawler.fileURL)
		}
		segment, _, _ := strings.Cut(c.crawler.fileURL[strings.Index(c.crawler.fileURL, "sig-"):], "/")
		for _, text := range append(texts, strings.Join(c.logs.lines(""), "\n")) {
			if strings.Contains(text, segment) {
				t.Errorf("%s: signature in %s", what, text)
			}
		}
	}

	t.Run("read", func(t *testing.T) {
		c := env(t)
		c.crawler.repeatURL = true
		ok, data := parse(c, key)
		if !ok || !strings.HasSuffix(c.crawler.fileURL, "/"+key) {
			t.Fatalf("parse %v, crawler reads %s", ok, c.crawler.fileURL)
		}
		var parsed crawlerv1.CrawlerParseResp
		_ = json.Unmarshal([]byte(data), &parsed)
		task, ok := c.export(kb, parsed.ID)
		if !ok {
			t.Fatal("export failed")
		}
		okOne, one := c.call(c.h.CrawlerResult, http.MethodGet, "/?task_id="+task, "")
		okAll, all := c.call(c.h.CrawlerResults, http.MethodPost, "/", fmt.Sprintf(`{"task_ids":[%q]}`, task))
		if !okOne || !okAll || !strings.Contains(string(one), key) || !strings.Contains(string(all), key) || !strings.Contains(data, key) {
			t.Fatalf("results %s %s", one, all)
		}
		clean(c, "read", data, string(one), string(all))
	})
	t.Run("failed", func(t *testing.T) {
		c := env(t)
		ok, data := parse(c, key)
		if !ok {
			t.Fatal("parse failed")
		}
		var parsed crawlerv1.CrawlerParseResp
		_ = json.Unmarshal([]byte(data), &parsed)
		task, ok := c.export(kb, parsed.ID)
		if !ok {
			t.Fatal("export failed")
		}
		c.crawler.repeatURL, c.crawler.failed = true, true
		if ok, _ := parse(c, key); ok {
			t.Error("failed parse reported as done")
		}
		if _, ok := c.export(kb, parsed.ID); ok {
			t.Error("failed export reported as done")
		}
		if ok, _ := c.call(c.h.CrawlerResult, http.MethodGet, "/?task_id="+task, ""); ok {
			t.Error("failed task reported as done")
		}
		if len(c.logs.lines("cannot read")) < 3 {
			t.Fatalf("the failures are not in the log: %q", c.logs.lines(""))
		}
		clean(c, "failed")
	})
	t.Run("not usable", func(t *testing.T) {
		c := env(t)
		if ok, _ := parse(c, uuid.NewString()+"/a.docx"); ok || c.crawler.fileURL != "" {
			t.Errorf("a file that may not be used was given to the crawler: %s", c.crawler.fileURL)
		}
	})
}
