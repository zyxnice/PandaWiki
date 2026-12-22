package cache_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorilla/sessions"
	"github.com/labstack/echo/v4"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/middleware"
	"github.com/chaitin/panda-wiki/pkg/ratelimit"
	repocache "github.com/chaitin/panda-wiki/repo/cache"
	"github.com/chaitin/panda-wiki/store/cache"
	"github.com/chaitin/panda-wiki/store/cache/cachetest"
	"github.com/chaitin/panda-wiki/usecase"
)

const (
	testKBID = "0198a2b4-5c6d-7e8f-9a0b-1c2d3e4f5a6b"
	testIP   = "10.0.0.1"
)

// app is the part of PandaWiki that touches Redis: share-side login sessions
// (redistore), admin login rate limiting, the knowledge-base cache with its
// session flush, distributed locks and the geo statistics cache.
type app struct {
	t      *testing.T
	rdb    *cache.Cache
	e      *echo.Echo
	limit  *ratelimit.RateLimiter
	kb     *repocache.KBRepo
	geo    *repocache.GeoRepo
	cookie *http.Cookie
}

func newApp(t *testing.T, cfg *config.Config) *app {
	t.Helper()
	logger := log.NewLogger(&config.Config{})
	rdb, err := cache.NewCache(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rdb.Close() })
	sess, err := middleware.NewSessionMiddleware(logger, cfg, rdb)
	if err != nil {
		t.Fatal(err)
	}
	auth, err := usecase.NewAuthUsecase(nil, logger, nil, rdb)
	if err != nil {
		t.Fatal(err)
	}
	e := echo.New()
	e.Use(sess.Session())
	e.POST("/login", func(c echo.Context) error {
		if err := auth.SaveNewSession(c, &domain.Auth{ID: 7, KBID: testKBID}); err != nil {
			return err
		}
		return c.NoContent(http.StatusNoContent)
	})
	e.GET("/me", func(c echo.Context) error {
		s, err := c.Get(domain.SessionCacheKey).(sessions.Store).Get(c.Request(), domain.SessionName)
		if err != nil || s.IsNew {
			return c.NoContent(http.StatusUnauthorized)
		}
		return c.String(http.StatusOK, fmt.Sprint(s.Values["user_id"]))
	})
	return &app{
		t: t, rdb: rdb, e: e,
		limit: ratelimit.NewRateLimiter(logger, rdb),
		kb:    repocache.NewKBRepo(rdb),
		geo:   repocache.NewGeoCache(rdb, nil, logger),
	}
}

func (a *app) do(method, path string) *httptest.ResponseRecorder {
	a.t.Helper()
	req := httptest.NewRequest(method, path, nil)
	if a.cookie != nil {
		req.AddCookie(a.cookie)
	}
	rec := httptest.NewRecorder()
	a.e.ServeHTTP(rec, req)
	return rec
}

// login performs a share-side login and keeps the session cookie.
func (a *app) login() {
	a.t.Helper()
	rec := a.do(http.MethodPost, "/login")
	if rec.Code != http.StatusNoContent {
		a.t.Fatalf("login: %d %s", rec.Code, rec.Body)
	}
	for _, c := range rec.Result().Cookies() {
		if c.Name == domain.SessionName {
			a.cookie = c
		}
	}
	if a.cookie == nil {
		a.t.Fatal("login set no session cookie")
	}
	if rec := a.do(http.MethodGet, "/me"); rec.Code != http.StatusOK || rec.Body.String() != "7" {
		a.t.Fatalf("session not readable after login: %d %s", rec.Code, rec.Body)
	}
}

// exercise runs every Redis-touching flow once.
func (a *app) exercise() {
	t := a.t
	ctx := context.Background()

	a.login()

	// admin login: failures on several accounts from one address make it
	// need a captcha; an account's success resets that account only
	fail := func(ip, acct string) {
		t.Helper()
		at, err := a.limit.Reserve(ctx, ip, acct, false)
		if err != nil {
			t.Fatal(err)
		}
		if err := at.Failed(ctx); err != nil { // stays counted
			t.Fatal(err)
		}
	}
	needs := func(ip, acct string) bool {
		t.Helper()
		at, err := a.limit.Reserve(ctx, ip, acct, false)
		if err != nil {
			t.Fatal(err)
		}
		if err := at.Release(ctx); err != nil {
			t.Fatal(err)
		}
		return at.Refused()
	}
	for _, acct := range []string{"a1", "a2", "a3"} {
		fail(testIP, acct)
	}
	if !needs(testIP, "someone") {
		t.Fatal("address not asked for a captcha after spraying")
	}
	for range 3 {
		fail("198.51.100.201", "admin")
	}
	if !needs("198.51.100.200", "admin") {
		t.Fatal("account not asked for a captcha after 3 failures")
	}
	at, err := a.limit.Reserve(ctx, "198.51.100.200", "admin", true) // with a verified captcha
	if err != nil {
		t.Fatal(err)
	}
	if err := at.Succeeded(ctx); err != nil {
		t.Fatal(err)
	}
	if needs("198.51.100.200", "admin") {
		t.Fatal("account still needs a captcha after a successful login")
	}

	// distributed lock (GetOrCreateAuth / app update)
	lock := "GetOrCreateAuth:" + testKBID
	if !a.rdb.AcquireLock(ctx, lock) {
		t.Fatal("lock not acquired")
	}
	if a.rdb.AcquireLock(ctx, lock) {
		t.Fatal("lock acquired twice")
	}
	a.rdb.ReleaseLock(ctx, lock)
	if !a.rdb.AcquireLock(ctx, lock) {
		t.Fatal("lock not released")
	}
	a.rdb.ReleaseLock(ctx, lock)

	// geo statistics
	for range 3 {
		if err := a.geo.SetGeo(ctx, testKBID, "CN|Zhejiang|Hangzhou"); err != nil {
			t.Fatal(err)
		}
	}
	geo, err := a.geo.GetLast24HourGeo(ctx, testKBID)
	if err != nil || geo["CN|Zhejiang|Hangzhou"] != 3 || len(geo) != 1 {
		t.Fatalf("geo = %v, %v", geo, err)
	}

	// knowledge-base update: cache the KB, read it back, drop it, log everyone out
	kb := &domain.KnowledgeBase{ID: testKBID, Name: "wiki"}
	if err := a.kb.SetKB(ctx, testKBID, kb); err != nil {
		t.Fatal(err)
	}
	got, err := a.kb.GetKB(ctx, testKBID)
	if err != nil || got == nil || got.Name != "wiki" {
		t.Fatalf("GetKB = %+v, %v", got, err)
	}
	if err := a.kb.DeleteKB(ctx, testKBID); err != nil {
		t.Fatal(err)
	}
	if got, _ := a.kb.GetKB(ctx, testKBID); got != nil {
		t.Fatal("kb still cached after DeleteKB")
	}
	if err := a.kb.SetKB(ctx, testKBID, kb); err != nil {
		t.Fatal(err)
	}
	if err := a.kb.ClearSession(ctx); err != nil {
		t.Fatal(err)
	}
	if rec := a.do(http.MethodGet, "/me"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("own session survived ClearSession: %d", rec.Code)
	}
	a.login() // and a new login works again
}

func TestSharedRedisLeavesForeignKeysAlone(t *testing.T) {
	cases := []struct {
		name   string
		user   string
		db     int
		prefix string
	}{
		// cluster-mode Redis has DB 0 only: the prefix alone must isolate us
		{name: "db0 prefix only", prefix: "pandawiki:"},
		// Aliyun standard 5.0: password only (an account goes into the password)
		{name: "password + db 5", db: 5, prefix: "pandawiki:"},
		// Redis 6+ ACL user (REDIS_USERNAME)
		{name: "acl user + db 5", user: "pandawiki", db: 5, prefix: "pandawiki:"},
		{name: "glob characters in prefix", prefix: "pw[1]*:"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := cachetest.Start(t)
			srv.Flush(t, 0)
			srv.Flush(t, tc.db)
			password := ""
			if tc.user != "" && !srv.SupportsACL(t) {
				t.Skip("no ACL users before Redis 6")
			}
			if tc.user != "" {
				password = "s3cret-" + tc.user
				srv.AddUser(t, tc.user, password)
			}
			admin := srv.Admin(t, tc.db)
			foreign := cachetest.Seed(t, admin, cachetest.ForeignKeys(testKBID, testIP))

			a := newApp(t, srv.Config(tc.user, password, tc.db, tc.prefix))
			a.exercise()

			cachetest.AssertUnchanged(t, admin, foreign)
			own := cachetest.AssertOwnKeysPrefixed(t, admin, foreign, tc.prefix)
			cachetest.MustContain(t, own, tc.prefix+"SessionKey")
			cachetest.MustContain(t, own, tc.prefix+testKBID)
			var sessionsLeft int
			for _, k := range own {
				if strings.HasPrefix(k, tc.prefix+"session_") {
					sessionsLeft++
				}
			}
			if sessionsLeft != 1 {
				t.Errorf("want exactly the post-flush session, have %d in %v", sessionsLeft, own)
			}

			if tc.db != 0 {
				if keys := cachetest.AllKeys(t, srv.Admin(t, 0)); len(keys) != 0 {
					t.Errorf("REDIS_DB=%d but keys landed in DB 0: %v", tc.db, keys)
				}
			}
		})
	}
}

// Without REDIS_KEY_PREFIX / REDIS_DB the keys are exactly the legacy ones.
func TestNoPrefixKeepsLegacyKeys(t *testing.T) {
	srv := cachetest.Start(t)
	srv.Flush(t, 0)
	admin := srv.Admin(t, 0)
	a := newApp(t, srv.Config("", "", 0, ""))
	a.exercise()

	keys := cachetest.AllKeys(t, admin)
	cachetest.MustContain(t, keys, "SessionKey")
	cachetest.MustContain(t, keys, testKBID)
	var sessionKeys int
	for _, k := range keys {
		if strings.HasPrefix(k, "session_") {
			sessionKeys++
		}
	}
	if sessionKeys != 1 {
		t.Errorf("legacy session_* keys = %d in %v", sessionKeys, keys)
	}

	// and the legacy flush still removes every session_* key in the DB
	if err := admin.Set(context.Background(), "session_legacy", "x", 0).Err(); err != nil {
		t.Fatal(err)
	}
	if err := a.kb.ClearSession(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, k := range cachetest.AllKeys(t, admin) {
		if strings.HasPrefix(k, "session_") {
			t.Errorf("legacy ClearSession left %q", k)
		}
	}
}

func TestDeleteKeysWithPrefixEscapesGlob(t *testing.T) {
	srv := cachetest.Start(t)
	srv.Flush(t, 0)
	admin := srv.Admin(t, 0)
	foreign := cachetest.Seed(t, admin, map[string]any{"ab:x": "1", "a?:x": "1", "aXb:x": "1"})
	rdb, err := cache.NewCache(srv.Config("", "", 0, "a*b:"))
	if err != nil {
		t.Fatal(err)
	}
	defer rdb.Close()
	ctx := context.Background()
	if err := rdb.Set(ctx, "x", "mine", 0).Err(); err != nil {
		t.Fatal(err)
	}
	if err := rdb.DeleteKeysWithPrefix(ctx, ""); err != nil {
		t.Fatal(err)
	}
	cachetest.AssertUnchanged(t, admin, foreign)
	if n, _ := admin.Exists(ctx, "a*b:x").Result(); n != 0 {
		t.Error("own key not deleted")
	}
}
