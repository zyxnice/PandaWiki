//go:build integration

package share

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"gorm.io/gorm"

	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	v1 "github.com/chaitin/panda-wiki/handler/v1"
	"github.com/chaitin/panda-wiki/middleware"
	pgrepo "github.com/chaitin/panda-wiki/repo/pg"
	"github.com/chaitin/panda-wiki/store/s3"
	"github.com/chaitin/panda-wiki/usecase"
)

// memS3 is object storage: presigned reads, and uploads.
type memS3 struct {
	mu      sync.Mutex
	objects map[string][]byte
	// hold, when set, stops every read after the first bytes
	hold    chan struct{}
	reading chan struct{}
}

func (m *memS3) put(key string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.objects[key] = []byte("body of " + key)
	return key
}

func (m *memS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	key := strings.TrimPrefix(r.URL.Path, "/wiki/")
	if r.Method == http.MethodPut {
		_, _ = io.Copy(io.Discard, r.Body)
		m.put(key)
		w.Header().Set("ETag", `"etag"`)
		return
	}
	m.mu.Lock()
	body, ok := m.objects[key]
	hold := m.hold
	m.mu.Unlock()
	if !ok || r.URL.Query().Get("X-Amz-Signature") == "" {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	w.Header().Set("ETag", `"etag"`)
	w.Header().Set("Content-Type", "image/png")
	if hold != nil {
		w.Header().Set("Content-Length", fmt.Sprint(len(body)))
		_, _ = w.Write(body[:1])
		w.(http.Flusher).Flush()
		m.reading <- struct{}{}
		<-hold
		_, _ = w.Write(body[1:])
		return
	}
	http.ServeContent(w, r, "", time.Unix(1700000000, 0), bytes.NewReader(body))
}

// fileEnv is accessEnv with uploads, attachments and the attachment
// settings, served by the real handlers.
type fileEnv struct {
	*accessEnv
	s3    *memS3
	nodes *pgrepo.NodeRepository
	kbs   *pgrepo.KnowledgeBaseRepository
	repo  *pgrepo.FileAccessRepository
	// admin-console accounts by role
	users map[string]string
	// shareLinks: external share links, whose sessions open files as well
	shareLinks  *usecase.ShareLinkUsecase
	consoleAuth middleware.AuthMiddleware
}

const (
	consoleAdmin = "admin" // system administrator
	consoleFull  = "full"  // full control of K1
	consoleDoc   = "doc"   // document management of K1
	consoleData  = "data"  // data operation of K1
	consoleK2    = "k2"    // full control of K2
)

func newFileEnv(t *testing.T) *fileEnv {
	t.Helper()
	env := &fileEnv{accessEnv: newAccessEnv(t), s3: &memS3{objects: map[string][]byte{}}, users: map[string]string{}}
	s3http := httptest.NewServer(env.s3)
	t.Cleanup(s3http.Close)
	s3u, _ := url.Parse(s3http.URL)
	env.cfg.S3.Endpoint, env.cfg.S3.AccessKey, env.cfg.S3.SecretKey, env.cfg.S3.Region = s3u.Host, "ak", "sk", "us-east-1"
	env.cfg.S3.Bucket, env.cfg.S3.BucketLookup, env.cfg.S3.External = "wiki", "path", true
	minioClient, err := s3.NewMinioClient(env.cfg)
	env.must(err)

	db := env.db
	env.nodes = pgrepo.NewNodeRepository(db, env.logger)
	env.kbs = pgrepo.NewKnowledgeBaseRepository(db, env.cfg, env.logger, env.rag)
	env.repo = pgrepo.NewFileAccessRepository(db, env.logger)
	auth := middleware.NewJWTMiddleware(env.cfg, env.logger, pgrepo.NewUserAccessRepository(db, env.logger), pgrepo.NewAPITokenRepo(db, env.logger, env.rdb))
	fileUC := usecase.NewFileUsecase(env.logger, minioClient, env.cfg, pgrepo.NewSystemSettingRepo(db, env.logger), nil)
	env.consoleAuth = auth
	env.shareLinks = usecase.NewShareLinkUsecase(pgrepo.NewShareLinkRepo(db, env.logger), env.repo, env.nodes, pgrepo.NewNavRepository(db, env.logger),
		pgrepo.NewUserRepository(db, env.logger), env.kbs, pgrepo.NewUserAccessRepository(db, env.logger), env.rdb, env.cfg, env.logger)
	v1.NewFileHandler(env.e, env.base, env.logger, auth, minioClient, env.cfg, fileUC, env.files, env.shareLinks)
	v1.NewFileAccessHandler(env.e, env.base, env.logger, auth, env.files)
	NewShareCommonHandler(env.e, env.base, env.logger, fileUC, env.appUC, env.files)

	kbIDs := []string{env.k1.ID, env.k2.ID, env.k0.ID}
	for role, id := range map[string]string{consoleAdmin: "", consoleFull: env.k1.ID, consoleDoc: env.k1.ID, consoleData: env.k1.ID, consoleK2: env.k2.ID} {
		u := &domain.User{ID: uuid.NewString(), Account: "it-" + role + "-" + env.tag, Role: consts.UserRoleUser, CreatedAt: time.Now(), LastAccess: time.Now()}
		if role == consoleAdmin {
			u.Role = consts.UserRoleAdmin
		}
		env.must(db.Create(u).Error)
		env.users[role] = u.ID
		if id != "" {
			perm := map[string]consts.UserKBPermission{consoleDoc: consts.UserKBPermissionDocManage, consoleData: consts.UserKBPermissionDataOperate}[role]
			if perm == "" {
				perm = consts.UserKBPermissionFullControl
			}
			env.must(db.Create(&domain.KBUsers{KBId: id, UserId: u.ID, Perm: perm, CreatedAt: time.Now()}).Error)
		}
	}
	env.backfilled(true)
	t.Cleanup(func() {
		for _, m := range []any{&domain.FileRef{}, &domain.FileOwner{}, &domain.FileAccessSetting{}, &domain.KBUsers{}, &domain.APIToken{}} {
			db.Where("kb_id IN ?", kbIDs).Delete(m)
		}
		for _, id := range env.users {
			db.Where("id = ?", id).Delete(&domain.User{})
		}
		env.backfilled(true)
	})
	env.login("jia", env.k1.ID, env.auth["jia"])
	env.login("wu", env.k1.ID, env.auth["wu"])
	env.login("yi", env.k1.ID, env.auth["yi"])
	env.login("k2u", env.k2.ID, env.auth["k2u"])
	return env
}

// backfilled says whether the files of existing content are registered.
func (env *fileEnv) backfilled(done bool) {
	env.t.Helper()
	var at *time.Time
	if done {
		now := time.Now()
		at = &now
	}
	env.must(env.db.Model(&domain.FileBackfillState{}).Where("id = 1").Updates(map[string]any{"finished_at": at, "phase": ""}).Error)
}

func (env *fileEnv) bearer(role string) string {
	env.t.Helper()
	s, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"id": env.users[role], "exp": time.Now().Add(time.Hour).Unix()}).SignedString([]byte(env.cfg.Auth.JWT.Secret))
	env.must(err)
	return s
}

// console sends an admin request.
func (env *fileEnv) console(bearer, method, target, body string) (*httptest.ResponseRecorder, domain.PWResponse) {
	env.t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	req.Header.Set(echo.HeaderAuthorization, "Bearer "+bearer)
	rec := httptest.NewRecorder()
	env.e.ServeHTTP(rec, req)
	var r domain.PWResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &r)
	return rec, r
}

// openConsole signs role in for attachments: its cookie is used with label
// "console:<role>".
func (env *fileEnv) openConsole(role string) string {
	env.t.Helper()
	rec, r := env.console(env.bearer(role), http.MethodPost, "/api/v1/file/session", "")
	if !r.Success || len(rec.Result().Cookies()) != 1 {
		env.t.Fatalf("attachment session of %s: %s", role, rec.Body)
	}
	env.cookies["console:"+role] = rec.Result().Cookies()
	return "console:" + role
}

// mode switches a knowledge base through the API.
func (env *fileEnv) mode(kb *domain.KnowledgeBase, mode domain.FileAccessMode) {
	env.t.Helper()
	if _, r := env.console(env.bearer(consoleAdmin), http.MethodPut, "/api/v1/file/access", fmt.Sprintf(`{"kb_id":%q,"mode":%q}`, kb.ID, mode)); !r.Success {
		env.t.Fatalf("switch %s to %s: %s", kb.Name, mode, r.Message)
	}
}

// file is an uploaded file of kb.
func (env *fileEnv) file(kb *domain.KnowledgeBase) string {
	env.t.Helper()
	key := env.s3.put(kb.ID + "/" + uuid.NewString() + ".png")
	env.must(env.repo.RegisterUpload(env.ctx, key, kb.ID, domain.FileOwnerUpload, domain.ConsoleUploader(env.users[consoleDoc])))
	return key
}

// draft saves the body of the document label with images of keys.
func (env *fileEnv) draft(kb *domain.KnowledgeBase, label string, keys ...string) {
	env.t.Helper()
	content := mk(env.tag, label, "content")
	for _, k := range keys {
		content += `<img src="/static-file/` + k + `">`
	}
	_, err := env.nodes.UpdateNodeContent(env.ctx, &domain.UpdateNodeReq{ID: env.node[label], KBID: kb.ID, Content: &content}, env.users[consoleDoc])
	env.must(err)
}

// publish releases the drafts of labels; the new release is the latest one.
func (env *fileEnv) publish(kb *domain.KnowledgeBase, labels ...string) {
	env.t.Helper()
	ids := make([]string, len(labels))
	for i, l := range labels {
		ids[i] = env.node[l]
	}
	_, err := env.nodes.CreateNodeReleases(env.ctx, kb.ID, env.users[consoleDoc], ids)
	env.must(err)
	env.must(env.kbs.CreateKBRelease(env.ctx, &domain.KBRelease{ID: uuid.NewString(), KBID: kb.ID, Tag: uuid.NewString()[:8], Message: "m", CreatedAt: time.Now().Add(time.Second)}))
}

func (env *fileEnv) get(kb *domain.KnowledgeBase, who, key string) *httptest.ResponseRecorder {
	env.t.Helper()
	kbID := ""
	if kb != nil {
		kbID = kb.ID
	}
	return env.do(http.MethodGet, "/static-file/"+key, kbID, who, "")
}

func (env *fileEnv) want(what string, kb *domain.KnowledgeBase, who, key string, open bool) {
	env.t.Helper()
	rec := env.get(kb, who, key)
	if open && (rec.Code != http.StatusOK || rec.Body.String() != "body of "+key) {
		env.t.Errorf("%s: %q gets %d, want the file", what, who, rec.Code)
	}
	if !open && (rec.Code != http.StatusNotFound || rec.Body.Len() != 0) {
		env.t.Errorf("%s: %q gets %d %q, want 404", what, who, rec.Code, rec.Body)
	}
}

// eventually waits until the answer for a file is open or not and returns
// how long that took.
func (env *fileEnv) eventually(what string, kb *domain.KnowledgeBase, who, key string, open bool, within time.Duration) {
	env.t.Helper()
	start := time.Now()
	for {
		if (env.get(kb, who, key).Code == http.StatusOK) == open {
			return
		}
		if time.Since(start) > within {
			env.t.Fatalf("%s: %q still gets the old answer after %v", what, who, within)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// Who may open a file where attachment access is enforced.
func TestIntegrationFileAccessRules(t *testing.T) {
	env := newFileEnv(t)
	open, restricted, closed, visitable := env.file(env.k1), env.file(env.k1), env.file(env.k1), env.file(env.k1)
	answerOnly, hidden, shared, old, draft := env.file(env.k1), env.file(env.k1), env.file(env.k1), env.file(env.k1), env.file(env.k1)
	unused, k2File, k2Used, icon := env.file(env.k1), env.file(env.k2), env.file(env.k2), env.file(env.k1)
	nobody := env.s3.put(uuid.NewString() + "/" + uuid.NewString() + ".png")
	env.draft(env.k1, "D", open, shared)
	env.draft(env.k1, "R", restricted, shared, old)
	env.draft(env.k1, "C", closed)
	env.draft(env.k1, "V", visitable)
	env.draft(env.k1, "A", answerOnly, k2File, nobody)
	env.draft(env.k1, "L", hidden, k2File, nobody)
	env.publish(env.k1, "D", "R", "C", "V", "A", "L")
	env.draft(env.k1, "R", restricted, shared)
	env.publish(env.k1, "R")
	env.draft(env.k1, "D", open, shared, draft)
	env.draft(env.k2, "K2D", k2Used)
	env.publish(env.k2, "K2D")
	apps := pgrepo.NewAppRepository(env.db, env.logger)
	var web domain.App
	env.must(env.db.Where("kb_id = ? AND type = ?", env.k1.ID, domain.AppTypeWeb).First(&web).Error)
	web.Settings.Icon = "/static-file/" + icon
	env.must(apps.UpdateApp(env.ctx, web.ID, env.k1.ID, &domain.UpdateAppReq{Settings: &web.Settings}))
	env.mode(env.k1, domain.FileAccessEnforce)
	env.mode(env.k2, domain.FileAccessEnforce)

	const none = ""
	for _, tt := range []struct {
		name string
		key  string
		open []string // who may, on the site of K1
	}{
		{"open document", open, []string{"jia", "wu", "yi"}},
		{"restricted document", restricted, []string{"jia", "wu"}},
		{"closed document", closed, nil},
		{"listed, but may only be opened by a group", visitable, []string{"jia", "wu"}},
		{"used for answers, but may only be opened by a group", answerOnly, []string{"jia", "wu"}},
		{"not listed, but may be opened", hidden, []string{"jia", "wu", "yi"}},
		{"open and restricted document", shared, []string{"jia", "wu", "yi"}},
		{"older version", old, nil},
		{"draft", draft, nil},
		{"uploaded, not used", unused, nil},
		{"of another knowledge base, linked by a published document", k2File, nil},
		{"of another knowledge base", k2Used, nil},
		{"of nobody, linked by a published document", nobody, nil},
		{"site icon", icon, []string{none, "jia", "wu", "yi", "k2u"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			env.t = t
			for _, who := range []string{none, "jia", "wu", "yi", "k2u"} {
				may := false
				for _, o := range tt.open {
					may = may || o == who
				}
				env.want(tt.name, env.k1, who, tt.key, may)
				// nothing else about the request gives it away
				for _, hdr := range []map[string]string{{}, {"Range": "bytes=0-1"}, {"If-None-Match": `"etag"`}, {"Range": "bytes=9999-"}} {
					for _, method := range []string{http.MethodGet, http.MethodHead} {
						req := httptest.NewRequest(method, "/static-file/"+tt.key, nil)
						req.Header.Set("X-KB-ID", env.k1.ID)
						for k, v := range hdr {
							req.Header.Set(k, v)
						}
						for _, c := range env.cookies[who] {
							req.AddCookie(c)
						}
						rec := httptest.NewRecorder()
						env.e.ServeHTTP(rec, req)
						if (rec.Code != http.StatusNotFound) != may {
							t.Errorf("%s %v as %q: %d", method, hdr, who, rec.Code)
						}
						if may && hdr["If-None-Match"] != "" && rec.Code != http.StatusNotModified {
							t.Errorf("revalidation as %q: %d", who, rec.Code)
						}
						wantCache := usecase.FileCachePrivate
						if tt.name == "site icon" {
							wantCache = "public, max-age=300"
						}
						if got := rec.Header().Get("Cache-Control"); got != wantCache {
							t.Errorf("%s %v as %q: Cache-Control %q, want %q", method, hdr, who, got, wantCache)
						}
					}
				}
			}
		})
	}
	env.t = t
	env.want("on its own site", env.k2, "k2u", k2Used, true)

	// administrators: whatever uses the file, if it belongs to a knowledge
	// base whose documents they manage
	admin, full, doc := env.openConsole(consoleAdmin), env.openConsole(consoleFull), env.openConsole(consoleDoc)
	data, other := env.openConsole(consoleData), env.openConsole(consoleK2)
	for _, key := range []string{restricted, closed, old, draft, unused} {
		for who, may := range map[string]bool{admin: true, full: true, doc: true, data: false, other: false} {
			env.want("console", nil, who, key, may)
		}
	}
	for who, may := range map[string]bool{admin: true, full: false, doc: false, data: false, other: true} {
		env.want("console, file of K2", nil, who, k2Used, may)
	}
	env.want("console, file of nobody", nil, doc, nobody, false)
	env.want("console, file of nobody", nil, admin, nobody, true)
	// also on the site of a knowledge base they are not signed in to
	env.want("preview on the site", env.k1, doc, draft, true)
}

// A picture a visitor uploaded opens for that visitor, but not when the site
// needs a login and they are not (or no longer) signed in.
func TestIntegrationFileAccessOwnUploadNeedsLogin(t *testing.T) {
	env := newFileEnv(t)
	id := strings.Repeat("ab", 32)
	env.cookies["uploader"] = []*http.Cookie{{Name: "pw_upload_id", Value: id}}
	env.mode(env.k0, domain.FileAccessEnforce)
	env.mode(env.k1, domain.FileAccessEnforce)
	for _, tt := range []struct {
		kb   *domain.KnowledgeBase
		open bool
	}{{env.k0, true}, {env.k1, false}} {
		key := env.s3.put(tt.kb.ID + "/" + uuid.NewString() + ".png")
		env.must(env.repo.RegisterUpload(env.ctx, key, tt.kb.ID, domain.FileOwnerVisitor, domain.AnonymousUploader(id)))
		env.want(tt.kb.Name, tt.kb, "uploader", key, tt.open)
	}
}

// When the check itself fails, enforcing serves nothing and observing does
// not get in the way.
func TestIntegrationFileAccessCheckFails(t *testing.T) {
	env := newFileEnv(t)
	var broken atomic.Value
	broken.Store("")
	env.must(env.db.Callback().Query().Before("gorm:query").Register("it:broken", func(tx *gorm.DB) {
		if b := broken.Load().(string); b != "" && tx.Statement.Table == b {
			_ = tx.AddError(errors.New("database is away"))
		}
	}))
	for _, tt := range []struct {
		mode domain.FileAccessMode
		want int
	}{{domain.FileAccessEnforce, http.StatusServiceUnavailable}, {domain.FileAccessObserve, http.StatusOK}} {
		env.mode(env.k1, tt.mode)
		// reading whose file it is, and reading who may open it
		for _, table := range []string{"file_owners", "file_refs"} {
			key := env.file(env.k1)
			broken.Store(table)
			rec := env.get(env.k1, "jia", key)
			broken.Store("")
			if rec.Code != tt.want || rec.Header().Get("Cache-Control") != usecase.FileCachePrivate {
				t.Errorf("%s, %s cannot be read: %d, Cache-Control %q, want %d", tt.mode, table, rec.Code, rec.Header().Get("Cache-Control"), tt.want)
			}
			if tt.want != http.StatusOK && rec.Body.Len() != 0 {
				t.Errorf("%s: body %q", tt.mode, rec.Body)
			}
		}
	}
}

// stall takes every database connection until resume is called: whoever
// needs one waits, as when the database does not answer.
func (env *fileEnv) stall() (resume func()) {
	env.t.Helper()
	sqlDB, err := env.db.DB.DB()
	env.must(err)
	sqlDB.SetMaxOpenConns(10) // as with MySQL; PostgreSQL sets no limit
	held := make([]*sql.Conn, 10)
	for i := range held {
		held[i], err = sqlDB.Conn(env.ctx)
		env.must(err)
	}
	resume = sync.OnceFunc(func() {
		for _, c := range held {
			_ = c.Close()
		}
	})
	env.t.Cleanup(resume)
	return resume
}

// While no knowledge base controls access, a database that does not answer
// delays no download, not even the first ones after a start. A switch is
// never missed for it, though: this process knows its own, and one made by
// another process counts from the first request after the database is back.
func TestIntegrationFileAccessDatabaseStalls(t *testing.T) {
	env := newFileEnv(t)
	key := env.file(env.k1)
	quick := func(what string) {
		t.Helper()
		var wg sync.WaitGroup
		for i := range 10 {
			if i >= 5 { // five at once, then one after the other
				wg.Wait()
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				start := time.Now()
				rec := env.get(env.k1, "", key)
				if took := time.Since(start); rec.Code != http.StatusOK || took > time.Second {
					t.Errorf("%s: %d after %v", what, rec.Code, took)
				}
				if cc, ok := rec.Header()["Cache-Control"]; ok {
					t.Errorf("%s: Cache-Control %q", what, cc)
				}
			}()
		}
		wg.Wait()
	}

	resume := env.stall()
	quick("just started")
	resume()
	env.want("answers again", env.k1, "", key, true)
	time.Sleep(3 * time.Second) // what is known is due to be read again
	resume = env.stall()
	quick("off")
	resume()

	// nothing was asked for a while, then another process switched
	time.Sleep(3 * time.Second)
	env.must(env.repo.SetMode(env.ctx, env.k1.ID, domain.FileAccessEnforce, ""))
	env.want("switched elsewhere", env.k1, "", key, false)

	// switched here right before the database stops answering
	env.mode(env.k1, domain.FileAccessOff)
	resume = env.stall()
	quick("switched off")
	resume()
	env.mode(env.k1, domain.FileAccessEnforce)
	key = env.file(env.k1) // one nothing is known about yet
	resume = env.stall()
	start := time.Now()
	rec := env.get(env.k1, "", key)
	// enforcing cannot decide without the database; one decision takes 10
	// seconds at most
	if took := time.Since(start); rec.Code != http.StatusServiceUnavailable || took > 12*time.Second {
		t.Errorf("switched to enforce: %d after %v", rec.Code, took)
	}
	resume()
	env.eventually("enforced", env.k1, "", key, false, 5*time.Second)
	if rec := env.get(env.k1, "", key); rec.Code != http.StatusNotFound {
		t.Errorf("the database is back: %d", rec.Code)
	}
}

// The knowledge base of the request comes from the proxy; naming another
// one, or writing the path differently, opens nothing.
func TestIntegrationFileAccessOtherAddresses(t *testing.T) {
	env := newFileEnv(t)
	restricted, open := env.file(env.k1), env.file(env.k1)
	env.draft(env.k1, "R", restricted)
	env.draft(env.k1, "D", open)
	env.publish(env.k1, "D", "R")
	env.mode(env.k1, domain.FileAccessEnforce)

	for _, kb := range []string{"", env.k0.ID, env.k2.ID, uuid.NewString(), "x"} {
		for _, who := range []string{"", "yi", "k2u", "jia"} {
			for _, key := range []string{restricted, open} {
				if rec := env.do(http.MethodGet, "/static-file/"+key, kb, who, ""); rec.Code != http.StatusNotFound {
					t.Errorf("X-KB-ID %q as %q: %d", kb, who, rec.Code)
				}
			}
		}
	}
	name := strings.TrimPrefix(restricted, env.k1.ID+"/")
	for _, path := range []string{
		"/static-file//" + restricted,
		"/static-file/" + env.k1.ID + "%2F" + name,
		"/static-file/" + strings.Replace(restricted, "-", "%2D", 1),
		"/static-file/" + env.k1.ID + "//" + name,
		"/static-file/" + env.k0.ID + "/../" + restricted,
		"/static-file/" + env.k0.ID + "/%2e%2e/" + restricted,
		"/static-file/./" + restricted,
		"/static-file/" + restricted + "/",
		"/static-file/" + restricted + "?X-KB-ID=" + env.k0.ID,
		"/static-file/" + strings.ToUpper(restricted),
		"/static-file/static-file/" + restricted,
		"/static-file/sig-9999999999-" + strings.Repeat("0", 64) + "/" + restricted,
	} {
		for _, kb := range []string{env.k1.ID, env.k0.ID, ""} {
			if rec := env.do(http.MethodGet, path, kb, "yi", ""); rec.Code != http.StatusNotFound {
				t.Errorf("%s on %q: %d", path, kb, rec.Code)
			}
		}
	}
	env.want("the right visitor", env.k1, "jia", restricted, true)
}

// Rights taken away stop working within the time an answer is reused.
func TestIntegrationFileAccessRevoked(t *testing.T) {
	env := newFileEnv(t)
	shared, restricted := env.file(env.k1), env.file(env.k1)
	env.draft(env.k1, "D", shared)
	env.draft(env.k1, "R", shared, restricted)
	env.publish(env.k1, "D", "R")
	env.mode(env.k1, domain.FileAccessEnforce)
	env.want("before", env.k1, "yi", shared, true)
	env.want("before", env.k1, "jia", restricted, true)
	doc := env.openConsole(consoleDoc)
	env.want("before", nil, doc, restricted, true)

	// the open document no longer uses it; jia leaves the group; the
	// administrator loses the permission
	env.draft(env.k1, "D")
	env.publish(env.k1, "D")
	env.must(env.db.Model(&domain.AuthGroup{}).Where("id = ?", env.group["be"]).Update("auth_ids", "{}").Error)
	env.must(env.db.Where("kb_id = ? AND user_id = ?", env.k1.ID, env.users[consoleDoc]).Delete(&domain.KBUsers{}).Error)
	const within = 11 * time.Second
	env.eventually("document no longer uses it", env.k1, "yi", shared, false, within)
	env.eventually("left the group", env.k1, "jia", restricted, false, within)
	env.eventually("permission taken away", nil, doc, restricted, false, within)
	env.want("still in the group", env.k1, "wu", restricted, true)

	// and given ones start working soon
	env.draft(env.k1, "D", restricted)
	env.publish(env.k1, "D")
	env.eventually("now in an open document", env.k1, "yi", restricted, true, 5*time.Second)
}

// post sends a JSON request of a visitor and returns the message ("" when
// it succeeded).
func (env *fileEnv) comment(kb *domain.KnowledgeBase, who, label string, paths ...string) string {
	env.t.Helper()
	pics, _ := json.Marshal(paths)
	rec := env.do(http.MethodPost, "/share/v1/comment", kb.ID, who, fmt.Sprintf(`{"node_id":%q,"content":"c","pic_urls":%s,"captcha_token":%q}`, env.node[label], pics, solveCaptcha(env.t, env.cap)))
	var r domain.PWResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &r)
	if r.Success {
		return ""
	}
	return r.Message
}

// upload sends a picture as a visitor and returns its key; a new upload
// cookie is kept for who.
func (env *fileEnv) upload(kb *domain.KnowledgeBase, who string) string {
	env.t.Helper()
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	_ = w.WriteField("captcha_token", solveCaptcha(env.t, env.cap))
	part, _ := w.CreateFormFile("file", "a.png")
	_, _ = part.Write([]byte("\x89PNG\r\n\x1a\n"))
	_ = w.Close()
	req := httptest.NewRequest(http.MethodPost, "/share/v1/common/file/upload", &b)
	req.Header.Set(echo.HeaderContentType, w.FormDataContentType())
	req.Header.Set("X-KB-ID", kb.ID)
	for _, c := range env.cookies[who] {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	env.e.ServeHTTP(rec, req)
	var r struct {
		Success bool
		Data    struct{ Key string }
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &r)
	if !r.Success || r.Data.Key == "" {
		env.t.Fatalf("upload: %s", rec.Body)
	}
	for _, c := range rec.Result().Cookies() {
		if c.Name == "pw_upload_id" {
			if !c.HttpOnly || c.SameSite != http.SameSiteLaxMode {
				env.t.Errorf("upload cookie %+v", c)
			}
			env.cookies[who] = append(env.cookies[who], c)
		}
	}
	return r.Data.Key
}

// A visitor cannot give themselves a file by naming it.
func TestIntegrationFileAccessVisitorPictures(t *testing.T) {
	env := newFileEnv(t)
	restricted := env.file(env.k1)
	env.draft(env.k1, "R", restricted)
	env.publish(env.k1, "R")
	jiaPic, yiPic := env.upload(env.k1, "jia"), env.upload(env.k1, "yi")
	env.openConsole(consoleDoc)
	env.openConsole(consoleData)

	t.Run("observe", func(t *testing.T) {
		env.t = t
		env.mode(env.k1, domain.FileAccessObserve)
		// not refused, but it opens nothing once enforced
		if msg := env.comment(env.k1, "yi", "D", "/static-file/"+restricted, "/static-file/"+jiaPic); msg != "" {
			t.Errorf("comment refused: %s", msg)
		}
	})
	env.t = t
	env.mode(env.k1, domain.FileAccessEnforce)
	env.want("named in a comment while observing", env.k1, "yi", restricted, false)
	env.want("named in a comment while observing", env.k1, "yi", jiaPic, false)
	for name, path := range map[string]string{
		"file of a restricted document": "/static-file/" + restricted,
		"picture of another visitor":    "/static-file/" + jiaPic,
		"encoded":                       "/static-file/" + strings.Replace(restricted, "/", "%2F", 1),
		"two in one":                    "/static-file/" + yiPic + ` "/static-file/` + restricted,
		"nobody's":                      "/static-file/" + env.k1.ID + "/" + uuid.NewString() + ".png",
	} {
		if msg := env.comment(env.k1, "yi", "D", path); !strings.Contains(msg, "图片无效") {
			t.Errorf("comment with %s: %q", name, msg)
		}
		before := env.llm.count()
		rec := env.do(http.MethodPost, "/share/v1/chat/message", env.k1.ID, "yi", fmt.Sprintf(`{"message":"q","app_type":1,"image_paths":[%q],"captcha_token":%q}`, path, solveCaptcha(t, env.cap)))
		if !strings.Contains(rec.Body.String(), "图片无效") || env.llm.count() != before {
			t.Errorf("question with %s: %s", name, rec.Body)
		}
	}
	env.want("after the refusals", env.k1, "yi", restricted, false)

	// their own
	env.want("own picture", env.k1, "yi", yiPic, true)
	env.want("picture of another visitor", env.k1, "jia", yiPic, false)
	env.want("picture of a visitor, not signed in", env.k1, "", yiPic, false)
	env.want("picture of a visitor, on another site", env.k2, "k2u", yiPic, false)
	env.want("picture of a visitor, document manager", nil, "console:"+consoleDoc, yiPic, true)
	env.want("picture of a visitor, data operator", nil, "console:"+consoleData, yiPic, true)
	env.want("file of a document, data operator", nil, "console:"+consoleData, restricted, false)
	if rec := env.do(http.MethodPost, "/share/v1/chat/message", env.k1.ID, "yi", fmt.Sprintf(`{"message":"q","app_type":1,"image_paths":[%q],"captcha_token":%q}`, "/static-file/"+yiPic, solveCaptcha(t, env.cap))); strings.Contains(rec.Body.String(), "图片无效") {
		t.Errorf("question with the own picture: %s", rec.Body)
	}
	env.want("asked about by its uploader", env.k1, "jia", yiPic, false)

	// in a comment: whoever may read the document
	if msg := env.comment(env.k1, "jia", "R", "/static-file/"+jiaPic); msg != "" {
		t.Fatalf("comment refused: %s", msg)
	}
	env.eventually("comment on a restricted document", env.k1, "wu", jiaPic, true, 5*time.Second)
	env.want("comment on a restricted document", env.k1, "yi", jiaPic, false)

	// without a personal login the browser that uploaded it is the owner
	env.mode(env.k0, domain.FileAccessEnforce)
	first, second := env.upload(env.k0, "browser1"), env.upload(env.k0, "browser1")
	if n := len(env.cookies["browser1"]); n != 1 {
		t.Errorf("%d upload cookies, want one per browser", n)
	}
	env.upload(env.k0, "browser2")
	for _, key := range []string{first, second} {
		env.want("own picture without a login", env.k0, "browser1", key, true)
		env.want("picture of another browser", env.k0, "browser2", key, false)
		env.want("picture, no cookie", env.k0, "", key, false)
	}
	if msg := env.comment(env.k0, "browser2", "D0", "/static-file/"+first); !strings.Contains(msg, "图片无效") {
		t.Errorf("comment with a picture of another browser: %q", msg)
	}
	elsewhere := env.s3.put(env.k2.ID + "/" + uuid.NewString() + ".png")
	env.must(env.repo.RegisterUpload(env.ctx, elsewhere, env.k2.ID, domain.FileOwnerVisitor, domain.AnonymousUploader(env.cookies["browser1"][0].Value)))
	if msg := env.comment(env.k0, "browser1", "D0", "/static-file/"+elsewhere); !strings.Contains(msg, "图片无效") {
		t.Errorf("comment with the own picture of another site: %q", msg)
	}
	if msg := env.comment(env.k0, "browser1", "D0", "/static-file/"+first); msg != "" {
		t.Errorf("comment with the own picture: %q", msg)
	}
	env.eventually("comment on an open document", env.k0, "", first, true, 5*time.Second)
}

// A comment costs the server little, whatever a visitor puts into its
// pictures, also where attachment access is off.
func TestIntegrationCommentPicturesBounded(t *testing.T) {
	env := newFileEnv(t)
	const hook = "it_count_file_queries"
	var queries atomic.Int64
	env.must(env.db.Callback().Query().After("gorm:query").Register(hook, func(tx *gorm.DB) {
		if tx.Statement.Table == (domain.FileOwner{}).TableName() || tx.Statement.Table == (domain.FileRef{}).TableName() {
			queries.Add(1)
		}
	}))
	t.Cleanup(func() { _ = env.db.Callback().Query().Remove(hook) })
	saved := func() (n int64) {
		env.must(env.db.Model(&domain.Comment{}).Where("kb_id = ?", env.k0.ID).Count(&n).Error)
		return n
	}
	pics := func(n int) []string {
		paths := make([]string, n)
		for i := range paths {
			paths[i] = "/static-file/" + env.k0.ID + "/" + uuid.NewString() + ".png"
		}
		return paths
	}

	// as many as the site lets a visitor add
	own := "/static-file/" + env.upload(env.k0, "browser1")
	queries.Store(0)
	if msg := env.comment(env.k0, "browser1", "D0", append(pics(8), own)...); msg != "" {
		t.Errorf("9 pictures refused: %s", msg)
	}
	if n := queries.Load(); n != 1 {
		t.Errorf("%d queries for the owners of 9 pictures, want 1", n)
	}
	before := saved()
	for name, paths := range map[string][]string{
		"10 pictures":     pics(10),
		"2000 pictures":   pics(2000),
		"a long path":     {"/static-file/" + env.k0.ID + "/" + strings.Repeat("a", 1000) + ".png"},
		"repeated prefix": {"/" + strings.Repeat("static-file/", 20_000)},
	} {
		queries.Store(0)
		start := time.Now()
		msg := env.comment(env.k0, "browser1", "D0", paths...)
		if took := time.Since(start); took > 3*time.Second {
			t.Errorf("%s: took %v", name, took)
		}
		if msg == "" {
			t.Errorf("%s: accepted", name)
		}
		if n := queries.Load(); n != 0 {
			t.Errorf("%s: %d queries before it was refused", name, n)
		}
	}
	if n := saved(); n != before {
		t.Errorf("%d refused comments saved", n-before)
	}
}

// So does a question, on the site and in the widget: an over-long path is
// refused before anything is looked for in it.
func TestIntegrationQuestionPicturesBounded(t *testing.T) {
	env := newFileEnv(t)
	env.mode(env.k1, domain.FileAccessEnforce)
	const hook = "it_count_question_file_queries"
	var queries atomic.Int64
	env.must(env.db.Callback().Query().After("gorm:query").Register(hook, func(tx *gorm.DB) {
		if tx.Statement.Table == (domain.FileOwner{}).TableName() {
			queries.Add(1)
		}
	}))
	t.Cleanup(func() { _ = env.db.Callback().Query().Remove(hook) })
	longest := "/static-file/" + env.k1.ID + "/"
	longest += strings.Repeat("a", 512-len(longest))
	for _, endpoint := range []struct {
		path    string
		appType domain.AppType
	}{{"message", domain.AppTypeWeb}, {"widget", domain.AppTypeWidget}} {
		ask := func(paths ...string) string {
			t.Helper()
			body, err := json.Marshal(map[string]any{"message": "q", "app_type": endpoint.appType, "image_paths": paths, "captcha_token": solveCaptcha(t, env.cap)})
			env.must(err)
			return env.do(http.MethodPost, "/share/v1/chat/"+endpoint.path, env.k1.ID, "yi", string(body)).Body.String()
		}
		for name, paths := range map[string][]string{
			"one character too long": {longest + "a"},
			"repeated prefix":        {"/static-file/" + longest, "/" + strings.Repeat("static-file/", 20_000)},
		} {
			queries.Store(0)
			if got := ask(paths...); !strings.Contains(got, "validate request failed") {
				t.Errorf("%s, %s: %s", endpoint.path, name, got)
			}
			if n := queries.Load(); n != 0 {
				t.Errorf("%s, %s: %d queries before it was refused", endpoint.path, name, n)
			}
		}
		// the limit itself is not in the way
		if got := ask(longest); strings.Contains(got, "validate request failed") {
			t.Errorf("%s, longest path: %s", endpoint.path, got)
		}
	}
}

// The attachment cookie of the admin console.
func TestIntegrationFileAccessConsoleSession(t *testing.T) {
	env := newFileEnv(t)
	draft := env.file(env.k1)
	env.draft(env.k1, "D", draft)
	env.mode(env.k1, domain.FileAccessEnforce)

	bearer := env.bearer(consoleDoc)
	rec, r := env.console(bearer, http.MethodPost, "/api/v1/file/session", "")
	if !r.Success || len(rec.Result().Cookies()) != 1 {
		t.Fatalf("session: %s", rec.Body)
	}
	c := rec.Result().Cookies()[0]
	if c.Path != "/static-file/" || !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteStrictMode || c.MaxAge != 600 || c.Domain != "" ||
		strings.Contains(c.Value, bearer) || strings.Contains(rec.Body.String(), c.Value) {
		t.Errorf("cookie %+v, body %s", c, rec.Body)
	}
	env.cookies["doc"] = []*http.Cookie{c}
	env.want("signed in", nil, "doc", draft, true)
	env.cookies["forged"] = []*http.Cookie{{Name: c.Name, Value: strings.Repeat("0", len(c.Value))}}
	env.want("made-up cookie", nil, "forged", draft, false)
	env.cookies["bearer"] = []*http.Cookie{{Name: c.Name, Value: bearer}}
	env.want("the login token as a cookie", nil, "bearer", draft, false)

	// nothing else accepts the cookie
	req := httptest.NewRequest(http.MethodGet, "/api/v1/file/access?kb_id="+env.k1.ID, nil)
	req.AddCookie(c)
	api := httptest.NewRecorder()
	env.e.ServeHTTP(api, req)
	if api.Code != http.StatusUnauthorized {
		t.Errorf("admin API with the attachment cookie: %d", api.Code)
	}
	// an API token gets none
	token := "it" + strings.ReplaceAll(uuid.NewString(), "-", "")
	env.must(env.db.Create(&domain.APIToken{ID: uuid.NewString(), Name: "it", UserID: env.users[consoleFull], Token: token, KbId: env.k1.ID,
		Permission: consts.UserKBPermissionFullControl, CreatedAt: time.Now(), UpdatedAt: time.Now()}).Error)
	if rec, r := env.console(token, http.MethodPost, "/api/v1/file/session", ""); r.Success || len(rec.Result().Cookies()) != 0 {
		t.Errorf("session for an API token: %d %s", rec.Code, rec.Body)
	}

	// signing out ends it at once, for this login only
	other := env.openConsole(consoleFull)
	rec, r = env.console(bearer, http.MethodDelete, "/api/v1/file/session", "")
	if cs := rec.Result().Cookies(); !r.Success || len(cs) != 1 || cs[0].MaxAge >= 0 || cs[0].Path != "/static-file/" {
		t.Errorf("sign out: %s %+v", rec.Body, cs)
	}
	env.want("signed out", nil, "doc", draft, false)
	env.want("another login", nil, other, draft, true)

	// a deleted account loses it
	env.must(env.db.Where("id = ?", env.users[consoleFull]).Delete(&domain.User{}).Error)
	env.eventually("deleted account", nil, other, draft, false, 5*time.Second)
}

// Modes: what changes for visitors, what is counted, who may switch.
func TestIntegrationFileAccessModes(t *testing.T) {
	env := newFileEnv(t)
	restricted, open := env.file(env.k1), env.file(env.k1)
	env.draft(env.k1, "R", restricted)
	env.draft(env.k1, "D", open)
	env.publish(env.k1, "D", "R")
	nobody := env.s3.put(uuid.NewString() + "/a.png")

	setting := func(role string) (domain.FileAccessResp, bool) {
		t.Helper()
		rec, _ := env.console(env.bearer(role), http.MethodGet, "/api/v1/file/access?kb_id="+env.k1.ID, "")
		var r struct {
			Success bool
			Data    domain.FileAccessResp
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &r)
		return r.Data, r.Success
	}
	set := func(role string, mode string) (int, domain.PWResponse) {
		t.Helper()
		rec, r := env.console(env.bearer(role), http.MethodPut, "/api/v1/file/access", fmt.Sprintf(`{"kb_id":%q,"mode":%q}`, env.k1.ID, mode))
		return rec.Code, r
	}
	counts := func() string {
		t.Helper()
		s, _ := setting(consoleDoc)
		var out []string
		for _, d := range s.Denied {
			out = append(out, fmt.Sprintf("%s %d/%d", d.Reason, d.Observed, d.Refused))
		}
		return strings.Join(out, ", ")
	}

	// off, the default
	if s, ok := setting(consoleDoc); !ok || s.Mode != domain.FileAccessOff || !s.Supported || !s.Backfill.Done || len(s.Denied) != 0 {
		t.Errorf("default setting %+v", s)
	}
	for _, key := range []string{restricted, nobody} {
		env.want("off", env.k1, "", key, true)
		if cc, ok := env.get(env.k1, "", key).Header()["Cache-Control"]; ok {
			t.Errorf("off: Cache-Control %q", cc)
		}
	}
	if got := counts(); got != "" {
		t.Errorf("off counts %s", got)
	}

	// who may switch
	for _, role := range []string{consoleDoc, consoleData, consoleK2} {
		if code, r := set(role, "enforce"); code != http.StatusForbidden || r.Success {
			t.Errorf("switched by %s: %d %+v", role, code, r)
		}
	}
	if _, ok := setting(consoleData); ok {
		t.Error("the setting is for document managers")
	}
	if _, r := set(consoleFull, "on"); r.Success {
		t.Error("unknown mode accepted")
	}

	// observe: served all the same, and counted
	if _, r := set(consoleFull, "observe"); !r.Success {
		t.Fatalf("observe: %s", r.Message)
	}
	env.want("observe", env.k1, "", restricted, true)
	env.want("observe", env.k1, "yi", restricted, true)
	env.want("observe", env.k1, "yi", nobody, true)
	env.want("observe", env.k1, "yi", open, true)
	if got, want := counts(), "signed_out 1/0, no_permission 1/0, unregistered 1/0"; got != want {
		t.Errorf("observed %s, want %s", got, want)
	}
	if cc := env.get(env.k1, "jia", restricted).Header().Get("Cache-Control"); cc != usecase.FileCachePrivate {
		t.Errorf("observe: Cache-Control %q", cc)
	}
	// callers that only need the mode do not pay for the numbers
	if _, r := env.console(env.bearer(consoleDoc), http.MethodGet, "/api/v1/file/access?brief=true&kb_id="+env.k1.ID, ""); !r.Success ||
		!strings.Contains(fmt.Sprint(r.Data), "mode:observe") || !strings.Contains(fmt.Sprint(r.Data), "denied:[]") {
		t.Errorf("brief setting %+v", r.Data)
	}
	// counts only: neither the file nor the visitor is kept, and not for ever
	counter := "file-access-denied:" + env.k1.ID + ":" + time.Now().UTC().Format("20060102")
	fields, err := env.rdb.HGetAll(env.ctx, counter).Result()
	env.must(err)
	if text := fmt.Sprint(fields); len(fields) != 3 || strings.Contains(text, restricted) || strings.Contains(text, domain.FileKeyHash(restricted)) {
		t.Errorf("counter %s", text)
	}
	if ttl := env.rdb.TTL(env.ctx, counter).Val(); ttl <= 0 {
		t.Errorf("counter kept for %v", ttl)
	}

	// enforce needs the old files registered
	env.backfilled(false)
	if _, r := set(consoleFull, "enforce"); r.Success || !strings.Contains(r.Message, "补录") {
		t.Errorf("enforced before the registration was done: %+v", r)
	}
	if s, _ := setting(consoleDoc); s.Mode != domain.FileAccessObserve || s.Backfill.Done {
		t.Errorf("setting %+v", s)
	}
	env.backfilled(true)
	if _, r := set(consoleFull, "enforce"); !r.Success {
		t.Fatalf("enforce: %s", r.Message)
	}
	env.want("enforce", env.k1, "", restricted, false)
	env.want("enforce", env.k1, "yi", restricted, false)
	env.want("enforce", env.k1, "yi", nobody, false)
	if got, want := counts(), "signed_out 1/1, no_permission 1/1, unregistered 1/1"; got != want {
		t.Errorf("enforced %s, want %s", got, want)
	}
	// also through the site of a knowledge base in mode off
	env.want("enforce, other site", env.k0, "", restricted, false)

	// and back, at once
	if _, r := set(consoleFull, "off"); !r.Success {
		t.Fatalf("off: %s", r.Message)
	}
	env.want("off again", env.k1, "", restricted, true)

	// where files do not pass through this service nothing can be enforced
	env.cfg.S3.External = false
	defer func() { env.cfg.S3.External = true }()
	for _, m := range []string{"observe", "enforce"} {
		if _, r := set(consoleFull, m); r.Success || !strings.Contains(r.Message, "不支持") {
			t.Errorf("%s without support: %+v", m, r)
		}
	}
	if s, _ := setting(consoleDoc); s.Supported {
		t.Error("support reported")
	}
	if _, r := set(consoleFull, "off"); !r.Success {
		t.Errorf("switching off must always work: %s", r.Message)
	}
}

// Deleting a knowledge base that enforces opens none of its files, and
// closes nobody else's: they stay in object storage, and whoever has a link
// would get them again.
func TestIntegrationFileAccessKBDeleted(t *testing.T) {
	env := newFileEnv(t)
	loose := env.s3.put(uuid.NewString() + "/" + uuid.NewString() + ".png")
	env.must(env.repo.RegisterUpload(env.ctx, loose, "", domain.FileOwnerUpload, domain.ConsoleUploader(env.users[consoleDoc])))
	restricted, seen, open, unused := env.file(env.k1), env.file(env.k1), env.file(env.k1), env.file(env.k1)
	unregistered := env.s3.put(env.k1.ID + "/" + uuid.NewString() + ".png")
	env.draft(env.k1, "R", restricted, seen, loose)
	env.draft(env.k1, "D", open)
	env.publish(env.k1, "D", "R")
	picture := env.upload(env.k1, "jia")
	closed := map[string]string{"restricted": restricted, "opened before": seen, "of an open document": open, "not used": unused,
		"not registered": unregistered, "uploaded without a knowledge base": loose, "picture of a visitor": picture}

	// K0 stays, in mode off: an own file, one K1 used too, and one of K1
	// that its administrators put into a document of K0
	own, lent, borrowed := env.file(env.k0), env.file(env.k0), env.file(env.k1)
	env.must(env.repo.RegisterUpload(env.ctx, lent, env.k1.ID, domain.FileOwnerContent, ""))
	env.must(env.repo.RegisterUpload(env.ctx, borrowed, env.k0.ID, domain.FileOwnerContent, ""))
	env.draft(env.k0, "D0", own, lent, borrowed)
	env.publish(env.k0, "D0")
	nobody := env.s3.put(uuid.NewString() + "/" + uuid.NewString() + ".png")
	// K2 is deleted by an older image, which leaves everything it does not
	// know about
	k2File := env.file(env.k2)
	env.draft(env.k2, "K2D", k2File)
	env.publish(env.k2, "K2D")

	env.mode(env.k1, domain.FileAccessEnforce)
	env.mode(env.k2, domain.FileAccessEnforce)
	admin, doc := env.openConsole(consoleAdmin), env.openConsole(consoleDoc)
	refused := func(when string) {
		t.Helper()
		for name, key := range closed {
			for _, kb := range []*domain.KnowledgeBase{nil, env.k0} {
				env.want(when+", "+name, kb, "", key, false)
			}
		}
		for _, kb := range []*domain.KnowledgeBase{nil, env.k0} {
			env.want(when+", file of K2", kb, "", k2File, false)
		}
		for _, key := range []string{lent, borrowed} {
			env.want(when+", also in K0, not through its site", nil, "", key, false)
			env.want(when+", also in K0", env.k0, "", key, true)
		}
	}
	refused("before")
	env.want("before", env.k1, "jia", seen, true)
	env.want("before", nil, "", nobody, false)

	env.must(env.kbs.DeleteKnowledgeBase(env.ctx, env.k1.ID))
	env.must(env.db.Where("id = ?", env.k2.ID).Delete(&domain.KnowledgeBase{}).Error)
	// never open, also not for a moment while answers from before are
	// reused and what was recorded is cleaned up
	for start := time.Now(); time.Since(start) < 4*time.Second; time.Sleep(300 * time.Millisecond) {
		refused("deleted")
	}
	for left := int64(1); left > 0; time.Sleep(100 * time.Millisecond) {
		env.must(env.db.Model(&domain.FileRef{}).Where("kb_id = ?", env.k1.ID).Count(&left).Error)
	}
	env.must(env.repo.DeleteOrphanFileRows(env.ctx))
	time.Sleep(10 * time.Second) // everything read before is forgotten
	refused("cleaned up")
	for name, key := range closed {
		env.want("site of K1, "+name, env.k1, "jia", key, false)
		env.want("its document manager, "+name, nil, doc, key, false)
		env.want("system administrator, "+name, nil, admin, key, true)
	}

	// everybody else is back in mode off
	for name, key := range map[string]string{"own file of K0": own, "file of nobody": nobody} {
		for _, kb := range []*domain.KnowledgeBase{nil, env.k0} {
			env.want(name, kb, "", key, true)
			if cc, ok := env.get(kb, "", key).Header()["Cache-Control"]; ok {
				t.Errorf("%s: Cache-Control %q", name, cc)
			}
		}
	}

	// naming one of the files in another knowledge base gets it nowhere
	if _, err := env.files.InternalFileURL(env.ctx, env.k0.ID, restricted, time.Minute); !errors.Is(err, usecase.ErrFileNotUsable) {
		t.Errorf("address for an internal service: %v", err)
	}
	env.draft(env.k0, "D0", own, lent, borrowed, restricted)
	env.publish(env.k0, "D0")
	time.Sleep(3 * time.Second)
	env.want("linked by a document of K0", env.k0, "", restricted, false)

	// when it cannot be read whose file it is, it may be one of them
	unread := env.file(env.k1)
	const hook = "it:broken"
	env.must(env.db.Callback().Query().Before("gorm:query").Register(hook, func(tx *gorm.DB) {
		if tx.Statement.Table == (domain.FileOwner{}).TableName() {
			_ = tx.AddError(errors.New("database is away"))
		}
	}))
	rec := env.get(nil, "", unread)
	_, err := env.files.InternalFileURL(env.ctx, env.k0.ID, unread, time.Minute)
	env.must(env.db.Callback().Query().Remove(hook))
	if rec.Code != http.StatusServiceUnavailable || rec.Body.Len() != 0 {
		t.Errorf("owner cannot be read: %d", rec.Code)
	}
	if err == nil {
		t.Error("owner cannot be read: address for an internal service")
	}
}

// Addresses for services inside the cluster.
func TestIntegrationFileAccessInternalURL(t *testing.T) {
	env := newFileEnv(t)
	env.cfg.S3.InternalBaseURL = "http://api.internal"
	mine, foreign := env.file(env.k1), env.file(env.k2)
	as := func(role string, token bool) context.Context {
		return context.WithValue(env.ctx, domain.CtxAuthInfoKey, &domain.CtxAuthInfo{UserId: env.users[role], IsToken: token})
	}
	address := func(ctx context.Context, key string) string {
		t.Helper()
		u, err := env.files.InternalFileURL(ctx, env.k1.ID, key, time.Minute)
		if err != nil {
			return err.Error()
		}
		return u
	}
	plain := "http://api.internal/static-file/" + mine
	if got := address(env.ctx, mine); got != plain {
		t.Errorf("off: %s", got)
	}
	// observing: signed like enforcing would, so that fetching it is not
	// counted as a request that enforcing refuses
	env.mode(env.k1, domain.FileAccessObserve)
	counted := func() (n int64) {
		t.Helper()
		s, err := env.files.GetSetting(env.ctx, env.k1.ID, false)
		env.must(err)
		for _, d := range s.Denied {
			n += d.Observed + d.Refused
		}
		return n
	}
	observed := address(env.ctx, mine)
	if observed == plain || !strings.HasSuffix(observed, "/"+mine) {
		t.Errorf("observe: %s", observed)
	}
	if rec := env.do(http.MethodGet, strings.TrimPrefix(observed, "http://api.internal"), "", "", ""); rec.Code != http.StatusOK || counted() != 0 {
		t.Errorf("observe, signed address: %d, %d counted", rec.Code, counted())
	}
	// what enforcing would refuse still works, and is counted
	plainForeign := "http://api.internal/static-file/" + foreign
	if got := address(env.ctx, foreign); got != plainForeign {
		t.Errorf("observe, file of another knowledge base: %s", got)
	}
	env.mode(env.k2, domain.FileAccessObserve)
	if got := address(env.ctx, foreign); got != plainForeign {
		t.Errorf("observe in both, file of another knowledge base: %s", got)
	}
	env.mode(env.k2, domain.FileAccessOff)
	env.mode(env.k1, domain.FileAccessEnforce)
	signed := address(env.ctx, mine)
	if signed == plain || !strings.HasSuffix(signed, "/"+mine) {
		t.Fatalf("enforce: %s", signed)
	}
	path := strings.TrimPrefix(signed, "http://api.internal")
	if rec := env.do(http.MethodGet, path, "", "", ""); rec.Code != http.StatusOK || rec.Body.String() != "body of "+mine {
		t.Errorf("signed address: %d", rec.Code)
	}
	env.want("same file without the signature", nil, "", mine, false)
	refused := usecase.ErrFileNotUsable.Error()
	for name, ctx := range map[string]context.Context{"nobody": env.ctx, "manager of K1 only": as(consoleDoc, false), "token of an administrator": as(consoleAdmin, true)} {
		if got := address(ctx, foreign); got != refused {
			t.Errorf("file of another knowledge base for %s: %s", name, got)
		}
	}
	if got := address(as(consoleAdmin, false), foreign); !strings.Contains(got, "/sig-") {
		t.Errorf("file of another knowledge base for an administrator: %s", got)
	}
	for _, key := range []string{"", "../x", env.k1.ID + "/../" + foreign} {
		if got := address(as(consoleAdmin, false), key); got != refused {
			t.Errorf("key %q: %s", key, got)
		}
	}
}

// No database connection is kept while a file is transferred, and a page
// full of pictures leaves most of the pool to others.
func TestIntegrationFileAccessConnections(t *testing.T) {
	env := newFileEnv(t)
	sqlDB, err := env.db.DB.DB()
	env.must(err)
	var keys []string
	for range 50 {
		keys = append(keys, env.file(env.k1))
	}
	env.draft(env.k1, "R", keys...)
	env.publish(env.k1, "R")
	env.mode(env.k1, domain.FileAccessEnforce)
	env.want("warm up", env.k1, "jia", env.file(env.k1), false)

	env.s3.hold, env.s3.reading = make(chan struct{}), make(chan struct{}, len(keys))
	stop, peak := make(chan struct{}), make(chan int)
	go func() {
		most := 0
		for {
			select {
			case <-stop:
				peak <- most
				return
			default:
				most = max(most, sqlDB.Stats().InUse)
				time.Sleep(100 * time.Microsecond)
			}
		}
	}()
	var wg sync.WaitGroup
	codes := make([]int, len(keys))
	for i, key := range keys {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codes[i] = env.get(env.k1, "jia", key).Code
		}()
	}
	for range keys {
		select {
		case <-env.s3.reading:
		case <-time.After(20 * time.Second):
			t.Fatal("the files are not transferred at the same time")
		}
	}
	if n := sqlDB.Stats().InUse; n != 0 {
		t.Errorf("%d database connections in use while the files are transferred", n)
	}
	close(env.s3.hold)
	wg.Wait()
	close(stop)
	if n := <-peak; n > 5 {
		t.Errorf("%d database connections in use for one page", n)
	}
	for i, code := range codes {
		if code != http.StatusOK {
			t.Errorf("file %d: %d", i, code)
		}
	}
}
