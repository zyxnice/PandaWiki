//go:build integration

package http_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/go-playground/validator"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/handler"
	v1 "github.com/chaitin/panda-wiki/handler/v1"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/middleware"
	pgrepo "github.com/chaitin/panda-wiki/repo/pg"
	pwhttp "github.com/chaitin/panda-wiki/server/http"
	"github.com/chaitin/panda-wiki/store/cache"
	"github.com/chaitin/panda-wiki/store/s3"
	"github.com/chaitin/panda-wiki/usecase"
)

// fakeS3 accepts object PUTs and records their keys.
type fakeS3 struct {
	mu   sync.Mutex
	keys []string
}

func (f *fakeS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPut {
		_, _ = io.Copy(io.Discard, r.Body)
		f.mu.Lock()
		f.keys = append(f.keys, strings.TrimPrefix(r.URL.Path, "/wiki/"))
		f.mu.Unlock()
		w.Header().Set("ETag", `"etag"`)
		return
	}
	w.WriteHeader(http.StatusNotFound)
}

func (f *fakeS3) written() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.keys...)
}

// fakeAnydoc is the crawler service: url parse, export and task results.
func fakeAnydoc(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/docs/url/list":
			_, _ = io.WriteString(w, `{"success":true,"data":{"docs":{}}}`)
		case r.URL.Path == "/api/docs/url/export":
			_, _ = fmt.Fprintf(w, `{"success":true,"data":"task-%s"}`, uuid.NewString())
		case r.URL.Path == "/api/tasks/list":
			var body struct {
				IDs []string `json:"ids"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			var data []map[string]string
			for _, id := range body.IDs {
				data = append(data, map[string]string{"task_id": id, "status": "completed", "markdown": "/" + id + ".md"})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": data})
		case strings.HasPrefix(r.URL.Path, "/api/tasks/download/"):
			_, _ = io.WriteString(w, "# imported")
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

type testValidator struct{ v *validator.Validate }

func (tv testValidator) Validate(i any) error { return tv.v.Struct(i) }

type pwResp struct {
	Success bool            `json:"success"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

// TestIntegrationKBScopeUploadAndCrawler runs the real middleware and the
// real file and crawler handlers: uploads and imports with a knowledge base
// need permission on it, uploads without one go to a random prefix, and
// crawler parse results and tasks stay with their knowledge base.
func TestIntegrationKBScopeUploadAndCrawler(t *testing.T) {
	db := newKBScopeDB(t)
	mr := miniredis.RunT(t)
	rdb, err := cache.NewCache(&config.Config{Redis: config.RedisConfig{Addr: mr.Addr()}})
	if err != nil {
		t.Fatal(err)
	}
	logger := &log.Logger{Logger: slog.Default()}
	s3srv := &fakeS3{}
	s3http := httptest.NewServer(s3srv)
	t.Cleanup(s3http.Close)
	s3u, _ := url.Parse(s3http.URL)
	anydoc := fakeAnydoc(t)
	cfg := &config.Config{
		CaddyAPI: fakeCaddySock(t),
		S3:       config.S3Config{Endpoint: s3u.Host, AccessKey: "ak", SecretKey: "sk", Region: "us-east-1", Bucket: "wiki", BucketLookup: "path", External: true},
		Crawler:  config.CrawlerConfig{BaseURL: anydoc.URL, UploadToken: "upload-token"},
	}
	cfg.Auth.JWT.Secret = "it-secret-" + uuid.NewString()

	kbA, kbB := uuid.NewString(), uuid.NewString()
	userID, adminID := uuid.NewString(), uuid.NewString()
	token := "it" + strings.ReplaceAll(uuid.NewString(), "-", "")
	t.Cleanup(func() {
		db.Where("id IN ?", []string{userID, adminID}).Delete(&domain.User{})
		db.Where("user_id IN ?", []string{userID, adminID}).Delete(&domain.KBUsers{})
		db.Where("token = ?", token).Delete(&domain.APIToken{})
		db.Where("id = ?", kbA).Delete(&domain.KnowledgeBase{})
	})
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(db.Create(&domain.KnowledgeBase{ID: kbA, Name: "it-upload", CreatedAt: time.Now(), UpdatedAt: time.Now()}).Error)
	must(db.Create(&domain.User{ID: userID, Account: "it-" + userID, Role: consts.UserRoleUser, CreatedAt: time.Now(), LastAccess: time.Now()}).Error)
	must(db.Create(&domain.User{ID: adminID, Account: "it-" + adminID, Role: consts.UserRoleAdmin, CreatedAt: time.Now(), LastAccess: time.Now()}).Error)
	must(db.Create(&domain.KBUsers{KBId: kbA, UserId: userID, Perm: consts.UserKBPermissionDocManage, CreatedAt: time.Now()}).Error)
	// a token of a knowledge base that does not exist is refused
	must(db.Create(&domain.KnowledgeBase{ID: kbA, Name: "it", CreatedAt: time.Now(), UpdatedAt: time.Now()}).Error)
	must(db.Create(&domain.APIToken{ID: uuid.NewString(), Name: "it", UserID: userID, Token: token, KbId: kbA, Permission: consts.UserKBPermissionDocManage, CreatedAt: time.Now(), UpdatedAt: time.Now()}).Error)

	auth := middleware.NewJWTMiddleware(cfg, logger, pgrepo.NewUserAccessRepository(db, logger), pgrepo.NewAPITokenRepo(db, logger, rdb))
	minioClient, err := s3.NewMinioClient(cfg)
	must(err)
	fileUsecase := usecase.NewFileUsecase(logger, minioClient, cfg, pgrepo.NewSystemSettingRepo(db, logger), pgrepo.NewKnowledgeBaseRepository(db, cfg, logger, nil))
	fileAccess := usecase.NewFileAccessUsecase(pgrepo.NewFileAccessRepository(db, logger), nil, nil, nil, rdb, cfg, logger)
	crawlerUsecase, err := usecase.NewCrawlerUsecase(logger, nil, rdb, cfg, fileAccess)
	must(err)
	e := echo.New()
	e.Binder = &pwhttp.MyBinder{}
	e.Validator = testValidator{validator.New()}
	base := handler.NewBaseHandler(e, logger, cfg, auth, nil, nil)
	v1.NewFileHandler(e, base, logger, auth, minioClient, cfg, fileUsecase, fileAccess)
	v1.NewCrawlerHandler(e, base, auth, logger, cfg, crawlerUsecase, fileUsecase)

	jwtFor := func(id string) string {
		s, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"id": id, "exp": time.Now().Add(time.Hour).Unix()}).SignedString([]byte(cfg.Auth.JWT.Secret))
		must(err)
		return s
	}
	send := func(bearer string, req *http.Request) (int, pwResp) {
		if bearer != "" {
			req.Header.Set(echo.HeaderAuthorization, "Bearer "+bearer)
		}
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		var r pwResp
		_ = json.Unmarshal(rec.Body.Bytes(), &r)
		return rec.Code, r
	}
	jsonReq := func(method, target, body string) *http.Request {
		req := httptest.NewRequest(method, target, strings.NewReader(body))
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		return req
	}
	// multipart upload; fields are name/value pairs, "file:<name>" a file
	upload := func(target string, fields ...string) *http.Request {
		var b bytes.Buffer
		w := multipart.NewWriter(&b)
		for i := 0; i+1 < len(fields); i += 2 {
			if name, ok := strings.CutPrefix(fields[i], "file:"); ok {
				part, _ := w.CreateFormFile(name, "a.txt")
				_, _ = part.Write([]byte(fields[i+1]))
			} else {
				_ = w.WriteField(fields[i], fields[i+1])
			}
		}
		_ = w.Close()
		req := httptest.NewRequest(http.MethodPost, target, &b)
		req.Header.Set(echo.HeaderContentType, w.FormDataContentType())
		return req
	}
	uploadedKey := func(r pwResp) string {
		var d domain.ObjectUploadResp
		_ = json.Unmarshal(r.Data, &d)
		return d.Key
	}
	A, B := kbA, kbB
	// every stored file is registered with its uploader and knowledge base
	registered := func(what, key, uploader string, kbs ...string) {
		t.Helper()
		t.Cleanup(func() { db.Where("key_hash = ?", domain.FileKeyHash(key)).Delete(&domain.FileOwner{}) })
		var rows []domain.FileOwner
		must(db.Where("key_hash = ?", domain.FileKeyHash(key)).Find(&rows).Error)
		kb := strings.Join(kbs, "")
		if len(rows) != 1 || rows[0].KBID != kb || rows[0].Uploader != uploader || rows[0].Kind != domain.FileOwnerUpload {
			t.Errorf("%s: registered %+v, want knowledge base %q and uploader %q", what, rows, kb, uploader)
		}
	}

	for _, who := range []struct{ name, bearer string }{{"user", jwtFor(userID)}, {"api token", token}} {
		t.Run(who.name, func(t *testing.T) {
			before := len(s3srv.written())
			type upCase struct {
				name   string
				req    *http.Request
				status int
				prefix string // "" = refused; "random" = neither A nor B
			}
			for _, c := range []upCase{
				{"own kb", upload("/api/v1/file/upload", "kb_id", A, "file:file", "x"), 200, A},
				{"other kb", upload("/api/v1/file/upload", "kb_id", B, "file:file", "x"), 403, ""},
				{"no kb", upload("/api/v1/file/upload", "file:file", "x"), 200, "random"},
				{"query only other kb", upload("/api/v1/file/upload?kb_id="+B, "file:file", "x"), 403, ""},
				{"query differs", upload("/api/v1/file/upload?kb_id="+B, "kb_id", A, "file:file", "x"), 400, ""},
				{"query same", upload("/api/v1/file/upload?kb_id="+A, "kb_id", A, "file:file", "x"), 200, A},
				{"repeated", upload("/api/v1/file/upload", "kb_id", A, "kb_id", B, "file:file", "x"), 400, ""},
				{"upper variant", upload("/api/v1/file/upload", "kb_id", A, "KB_ID", B, "file:file", "x"), 400, ""},
				{"upper only", upload("/api/v1/file/upload", "KB_ID", B, "file:file", "x"), 400, ""},
				{"file named kb_id", upload("/api/v1/file/upload", "kb_id", A, "file:kb_id", B, "file:file", "x"), 400, ""},
				{"json body", jsonReq(http.MethodPost, "/api/v1/file/upload", `{"kb_id":"`+A+`"}`), 415, ""},
			} {
				code, r := send(who.bearer, c.req)
				if code != c.status {
					t.Errorf("upload %s: status %d (%s), want %d", c.name, code, r.Message, c.status)
					continue
				}
				key := uploadedKey(r)
				switch c.prefix {
				case "":
					if key != "" {
						t.Errorf("upload %s: refused but stored %q", c.name, key)
					}
				case "random":
					if !r.Success || key == "" || strings.HasPrefix(key, A+"/") || strings.HasPrefix(key, B+"/") {
						t.Errorf("upload %s: key %q (%v %s)", c.name, key, r.Success, r.Message)
					}
					registered(c.name, key, domain.ConsoleUploader(userID))
				default:
					if !r.Success || !strings.HasPrefix(key, c.prefix+"/") {
						t.Errorf("upload %s: key %q, want prefix %s (%s)", c.name, key, c.prefix, r.Message)
					}
					registered(c.name, key, domain.ConsoleUploader(userID), c.prefix)
				}
			}
			for _, k := range s3srv.written()[before:] {
				if strings.HasPrefix(k, B+"/") {
					t.Errorf("object written under B: %s", k)
				}
			}

			// upload by URL: the check runs before the handler
			if code, r := send(who.bearer, jsonReq(http.MethodPost, "/api/v1/file/upload/url", `{"kb_id":"`+B+`","url":"https://example.com/a.png"}`)); code != 403 {
				t.Errorf("upload/url other kb: %d %s", code, r.Message)
			}
			if code, r := send(who.bearer, jsonReq(http.MethodPost, "/api/v1/file/upload/url?kb_id="+B, `{"kb_id":"`+A+`","url":"https://example.com/a.png"}`)); code != 400 {
				t.Errorf("upload/url query differs: %d %s", code, r.Message)
			}

			// crawler: parse and export for A
			code, r := send(who.bearer, jsonReq(http.MethodPost, "/api/v1/crawler/parse", `{"kb_id":"`+A+`","crawler_source":"url","key":"https://example.com"}`))
			if code != 200 || !r.Success {
				t.Fatalf("parse own kb: %d %s", code, r.Message)
			}
			var parsed struct {
				ID string `json:"id"`
			}
			must(json.Unmarshal(r.Data, &parsed))
			if code, r := send(who.bearer, jsonReq(http.MethodPost, "/api/v1/crawler/parse", `{"kb_id":"`+B+`","crawler_source":"url","key":"https://example.com"}`)); code != 403 {
				t.Errorf("parse other kb: %d %s", code, r.Message)
			}
			code, r = send(who.bearer, jsonReq(http.MethodPost, "/api/v1/crawler/export", `{"kb_id":"`+A+`","id":"`+parsed.ID+`","doc_id":"d"}`))
			if code != 200 || !r.Success {
				t.Fatalf("export own kb: %d %s", code, r.Message)
			}
			var exported struct {
				TaskID string `json:"task_id"`
			}
			must(json.Unmarshal(r.Data, &exported))
			if code, r := send(who.bearer, jsonReq(http.MethodPost, "/api/v1/crawler/export", `{"kb_id":"`+B+`","id":"`+parsed.ID+`","doc_id":"d"}`)); code != 403 {
				t.Errorf("export other kb: %d %s", code, r.Message)
			}

			// B's parse result and task (started by the administrator)
			admin := jwtFor(adminID)
			_, r = send(admin, jsonReq(http.MethodPost, "/api/v1/crawler/parse", `{"kb_id":"`+B+`","crawler_source":"url","key":"https://example.com"}`))
			var parsedB struct {
				ID string `json:"id"`
			}
			must(json.Unmarshal(r.Data, &parsedB))
			_, r = send(admin, jsonReq(http.MethodPost, "/api/v1/crawler/export", `{"kb_id":"`+B+`","id":"`+parsedB.ID+`","doc_id":"d"}`))
			var exportedB struct {
				TaskID string `json:"task_id"`
			}
			must(json.Unmarshal(r.Data, &exportedB))
			if exportedB.TaskID == "" {
				t.Fatalf("admin export in B failed: %s", r.Message)
			}
			if code, r := send(who.bearer, jsonReq(http.MethodPost, "/api/v1/crawler/export", `{"kb_id":"`+A+`","id":"`+parsedB.ID+`","doc_id":"d"}`)); code != 200 || r.Success {
				t.Errorf("export of B's parse result into A: %d success=%v", code, r.Success)
			}

			results := func(ids ...string) (int, pwResp) {
				b, _ := json.Marshal(map[string][]string{"task_ids": ids})
				return send(who.bearer, jsonReq(http.MethodPost, "/api/v1/crawler/results", string(b)))
			}
			if code, r := results(exported.TaskID); code != 200 || !r.Success || !strings.Contains(string(r.Data), "# imported") {
				t.Errorf("results own task: %d %s %s", code, r.Message, r.Data)
			}
			if code, r := results(exportedB.TaskID); code != 403 || strings.Contains(string(r.Data), "# imported") {
				t.Errorf("results of B's task: %d %s", code, r.Message)
			}
			if code, r := results(exported.TaskID, exportedB.TaskID); code != 403 {
				t.Errorf("results with B's task among own: %d %s", code, r.Message)
			}
			if code, r := results("task-unknown"); code != 200 || r.Success {
				t.Errorf("results of unknown task: %d success=%v", code, r.Success)
			}
			if code, r := send(who.bearer, httptest.NewRequest(http.MethodGet, "/api/v1/crawler/result?task_id="+exportedB.TaskID, nil)); code != 403 {
				t.Errorf("result of B's task: %d %s", code, r.Message)
			}
		})
	}

	// the crawler's upload callback keeps its own token check (no login)
	cb := func(target string) int {
		req := upload(target, "path", "/not-a-kb/x.png", "file:file", "x")
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		return rec.Code
	}
	if code := cb("/api/v1/file/upload/anydoc"); code != http.StatusUnauthorized {
		t.Errorf("anydoc upload without token: %d", code)
	}
	if code := cb("/api/v1/file/upload/anydoc?token=wrong"); code != http.StatusUnauthorized {
		t.Errorf("anydoc upload with wrong token: %d", code)
	}
	if code := cb("/api/v1/file/upload/anydoc?token=upload-token"); code != http.StatusBadRequest {
		// past the token check: the path is validated next
		t.Errorf("anydoc upload with token: %d, want 400 for the invalid path", code)
	}
	imported := A + "/" + uuid.NewString() + ".png"
	req := upload("/api/v1/file/upload/anydoc?token=upload-token", "path", "/"+imported, "file:file", "x")
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	var answer domain.AnydocUploadResp
	_ = json.Unmarshal(rec.Body.Bytes(), &answer)
	if rec.Code != http.StatusOK || !strings.HasPrefix(answer.Data, "/static-file/"+A+"/") {
		t.Fatalf("anydoc upload: %d %s", rec.Code, rec.Body)
	}
	registered("anydoc upload", strings.TrimPrefix(answer.Data, "/static-file/"), "", A)
}
