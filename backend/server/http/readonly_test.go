package http_test

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/labstack/echo/v4"

	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/middleware"
)

// With READONLY set every admin route refuses changes, also those under
// /api/pro/v1 (API tokens, user groups).
func TestReadOnlyCoversProRoutes(t *testing.T) {
	t.Setenv("READONLY", "1")
	mw := middleware.NewReadonlyMiddleware(&log.Logger{Logger: slog.Default()})
	e := echo.New()
	e.Use(mw.ReadOnly)
	e.Any("/*", func(c echo.Context) error { return c.NoContent(http.StatusOK) })
	for _, c := range []struct {
		method, path string
		want         int
	}{
		{"POST", "/api/pro/v1/token/create", http.StatusServiceUnavailable},
		{"PATCH", "/api/pro/v1/token/update", http.StatusServiceUnavailable},
		{"DELETE", "/api/pro/v1/auth/group/delete", http.StatusServiceUnavailable},
		{"PUT", "/api/v1/app", http.StatusServiceUnavailable},
		{"GET", "/api/pro/v1/token/list", http.StatusOK},
		{"POST", "/api/v1/user/login", http.StatusOK},
		{"POST", "/share/v1/chat/completions", http.StatusOK},
	} {
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, httptest.NewRequest(c.method, c.path, nil))
		if rec.Code != c.want {
			t.Errorf("%s %s: status %d, want %d", c.method, c.path, rec.Code, c.want)
		}
	}
}
