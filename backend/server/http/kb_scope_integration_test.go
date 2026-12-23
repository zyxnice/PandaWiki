//go:build integration

package http_test

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	mysqldriver "github.com/go-sql-driver/mysql"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	kbv1 "github.com/chaitin/panda-wiki/api/kb/v1"
	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/middleware"
	pgrepo "github.com/chaitin/panda-wiki/repo/pg"
	pwhttp "github.com/chaitin/panda-wiki/server/http"
	"github.com/chaitin/panda-wiki/store/cache"
	"github.com/chaitin/panda-wiki/store/pg"
)

func newKBScopeDB(t *testing.T) *pg.DB {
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

// TestIntegrationKBScopeSameValue runs the real JWT / API token middleware
// (permissions from the database) in front of handlers that bind the real
// request structs with the real binder. A user (and an API token) with
// permissions on knowledge base A only must never reach a handler that got
// another knowledge base.
func TestIntegrationKBScopeSameValue(t *testing.T) {
	db := newKBScopeDB(t)
	mr := miniredis.RunT(t)
	rdb, err := cache.NewCache(&config.Config{Redis: config.RedisConfig{Addr: mr.Addr()}})
	if err != nil {
		t.Fatal(err)
	}
	logger := &log.Logger{Logger: slog.Default()}
	cfg := &config.Config{}
	cfg.Auth.JWT.Secret = "it-secret-" + uuid.NewString()

	kbA, kbB := "kb-a-"+uuid.NewString(), "kb-b-"+uuid.NewString()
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
	must(db.Create(&domain.User{ID: userID, Account: "it-" + userID, Role: consts.UserRoleUser, CreatedAt: time.Now(), LastAccess: time.Now()}).Error)
	must(db.Create(&domain.User{ID: adminID, Account: "it-" + adminID, Role: consts.UserRoleAdmin, CreatedAt: time.Now(), LastAccess: time.Now()}).Error)
	must(db.Create(&domain.KBUsers{KBId: kbA, UserId: userID, Perm: consts.UserKBPermissionFullControl, CreatedAt: time.Now()}).Error)
	// a token of a knowledge base that does not exist is refused
	must(db.Create(&domain.KnowledgeBase{ID: kbA, Name: "it", CreatedAt: time.Now(), UpdatedAt: time.Now()}).Error)
	must(db.Create(&domain.APIToken{ID: uuid.NewString(), Name: "it", UserID: userID, Token: token, KbId: kbA, Permission: consts.UserKBPermissionFullControl, CreatedAt: time.Now(), UpdatedAt: time.Now()}).Error)

	auth := middleware.NewJWTMiddleware(cfg, logger, pgrepo.NewUserAccessRepository(db, logger), pgrepo.NewAPITokenRepo(db, logger, rdb))
	e := echo.New()
	e.Binder = &pwhttp.MyBinder{}
	var reached []string // knowledge bases the handlers got
	bindKB := func(dst any, get func() string) echo.HandlerFunc {
		return func(c echo.Context) error {
			if err := c.Bind(dst); err != nil {
				return c.String(http.StatusBadRequest, err.Error())
			}
			reached = append(reached, get())
			return c.String(http.StatusOK, get())
		}
	}
	full := consts.UserKBPermissionFullControl
	e.POST("/api/v1/node/action", func(c echo.Context) error {
		req := &domain.NodeActionReq{}
		return bindKB(req, func() string { return req.KBID })(c)
	}, auth.Authorize, auth.ValidateKBUserPerm(consts.UserKBPermissionDocManage))
	e.GET("/api/v1/node/list", func(c echo.Context) error {
		req := &domain.GetNodeListReq{}
		return bindKB(req, func() string { return req.KBID })(c)
	}, auth.Authorize, auth.ValidateKBUserPerm(consts.UserKBPermissionDocManage))
	e.POST("/api/v1/knowledge_base/user/invite", func(c echo.Context) error {
		req := &kbv1.KBUserInviteReq{}
		return bindKB(req, func() string { return req.KBId })(c)
	}, auth.Authorize, auth.ValidateKBUserPerm(full))
	e.DELETE("/api/v1/knowledge_base/user/delete", func(c echo.Context) error {
		req := &kbv1.KBUserDeleteReq{}
		return bindKB(req, func() string { return req.KBId })(c)
	}, auth.Authorize, auth.ValidateKBUserPerm(full))
	e.PUT("/api/v1/knowledge_base/detail", func(c echo.Context) error {
		req := &domain.UpdateKnowledgeBaseReq{}
		return bindKB(req, func() string { return req.ID })(c)
	}, auth.Authorize, auth.ValidateKBUserPermField(full, middleware.KBFieldID))
	e.GET("/api/v1/knowledge_base/detail", func(c echo.Context) error {
		id := c.QueryParam("id")
		reached = append(reached, id)
		return c.String(http.StatusOK, id)
	}, auth.Authorize, auth.ValidateKBUserPermField(consts.UserKBPermissionNotNull, middleware.KBFieldID))

	jwtFor := func(id string) string {
		s, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"id": id, "exp": time.Now().Add(time.Hour).Unix()}).SignedString([]byte(cfg.Auth.JWT.Secret))
		must(err)
		return s
	}
	do := func(bearer, method, target, body string) (int, string) {
		var req *http.Request
		if body == "" {
			req = httptest.NewRequest(method, target, nil)
		} else {
			req = httptest.NewRequest(method, target, strings.NewReader(body))
			req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		}
		req.Header.Set(echo.HeaderAuthorization, "Bearer "+bearer)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		return rec.Code, rec.Body.String()
	}

	A, B := kbA, kbB
	type tc struct {
		name, method, target, body string
		want                       int
	}
	cases := []tc{
		{"json normal", "POST", "/api/v1/node/action", `{"kb_id":"` + A + `","action":"delete","ids":["x"]}`, 200},
		{"json other kb", "POST", "/api/v1/node/action", `{"kb_id":"` + B + `","action":"delete","ids":["x"]}`, 403},
		{"json upper duplicate", "POST", "/api/v1/node/action", `{"kb_id":"` + A + `","KB_ID":"` + B + `","action":"delete","ids":["x"]}`, 400},
		{"json kelvin duplicate", "POST", "/api/v1/node/action", `{"kb_id":"` + A + `","\u212ab_id":"` + B + `","action":"delete","ids":["x"]}`, 400},
		{"json trailing", "POST", "/api/v1/node/action", `{"kb_id":"` + A + `"}{"kb_id":"` + B + `"}`, 400},
		{"json other kb_id in query", "POST", "/api/v1/node/action?kb_id=" + B, `{"kb_id":"` + A + `","action":"delete","ids":["x"]}`, 400},
		{"json same kb_id in query", "POST", "/api/v1/node/action?kb_id=" + A, `{"kb_id":"` + A + `","action":"delete","ids":["x"]}`, 200},
		{"json same kb_id in query twice", "POST", "/api/v1/node/action?kb_id=" + A + "&kb_id=" + A, `{"kb_id":"` + A + `","action":"delete","ids":["x"]}`, 400},
		{"json other kb in query, other kb in body", "POST", "/api/v1/node/action?kb_id=" + B, `{"kb_id":"` + B + `","action":"delete","ids":["x"]}`, 403},
		{"json empty body", "POST", "/api/v1/node/action", ``, 400},
		{"query normal", "GET", "/api/v1/node/list?kb_id=" + A, "", 200},
		{"query repeated", "GET", "/api/v1/node/list?kb_id=" + A + "&kb_id=" + B, "", 400},
		{"query upper", "GET", "/api/v1/node/list?kb_id=" + A + "&KB_ID=" + B, "", 400},
		{"query missing", "GET", "/api/v1/node/list", "", 400},
		{"member id vs kb_id (query)", "DELETE", "/api/v1/knowledge_base/user/delete?id=" + A + "&kb_id=" + B + "&user_id=u", "", 403},
		{"member id vs kb_id (body)", "POST", "/api/v1/knowledge_base/user/invite", `{"id":"` + A + `","kb_id":"` + B + `","user_id":"u","perm":"full_control"}`, 403},
		{"member normal", "POST", "/api/v1/knowledge_base/user/invite", `{"kb_id":"` + A + `","user_id":"u","perm":"full_control"}`, 200},
		{"kb detail normal", "PUT", "/api/v1/knowledge_base/detail", `{"id":"` + A + `","name":"n"}`, 200},
		{"kb detail kb_id differs", "PUT", "/api/v1/knowledge_base/detail", `{"id":"` + A + `","kb_id":"` + B + `"}`, 400},
		{"kb detail same id in query", "PUT", "/api/v1/knowledge_base/detail?id=" + A, `{"id":"` + A + `","name":"n"}`, 200},
		{"kb detail other id in query", "PUT", "/api/v1/knowledge_base/detail?id=" + B, `{"id":"` + A + `","name":"n"}`, 400},
		{"kb detail upper id", "PUT", "/api/v1/knowledge_base/detail", `{"id":"` + A + `","ID":"` + B + `"}`, 400},
		{"kb detail get", "GET", "/api/v1/knowledge_base/detail?id=" + A, "", 200},
		{"kb detail get kb_id differs", "GET", "/api/v1/knowledge_base/detail?id=" + A + "&kb_id=" + B, "", 400},
	}
	for _, who := range []struct{ name, bearer string }{{"user", jwtFor(userID)}, {"api token", token}} {
		for _, c := range cases {
			reached = nil
			code, body := do(who.bearer, c.method, c.target, c.body)
			if code != c.want {
				t.Errorf("%s / %s: status %d (%s), want %d", who.name, c.name, code, strings.TrimSpace(body), c.want)
			}
			for _, kb := range reached {
				if kb != A {
					t.Errorf("%s / %s: handler reached with knowledge base %q", who.name, c.name, kb)
				}
			}
		}
	}

	// an administrator passes every knowledge base check, but a request
	// without a readable knowledge base is still refused
	if code, _ := do(jwtFor(adminID), "GET", "/api/v1/node/list", ""); code != http.StatusBadRequest {
		t.Errorf("admin without kb_id: status %d, want 400", code)
	}
	if code, _ := do(jwtFor(adminID), "GET", "/api/v1/node/list?kb_id="+B, ""); code != http.StatusOK {
		t.Errorf("admin with kb_id: status %d, want 200", code)
	}
}
