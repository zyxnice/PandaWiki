package middleware

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/labstack/echo/v4"

	"github.com/chaitin/panda-wiki/log"
)

// READONLY refuses every change through the admin API, also on the
// /api/pro/v1 paths; reading, signing in and getting the attachment cookie
// keep working.
func TestReadOnly(t *testing.T) {
	t.Setenv("READONLY", "true")
	e := echo.New()
	e.Use(NewReadonlyMiddleware(&log.Logger{Logger: slog.Default()}).ReadOnly)
	e.Any("/*", func(c echo.Context) error { return c.NoContent(http.StatusOK) })
	for _, tc := range []struct {
		method, path string
		want         int
	}{
		{http.MethodPost, "/api/v1/node", http.StatusServiceUnavailable},
		{http.MethodPost, "/api/pro/v1/block", http.StatusServiceUnavailable},
		{http.MethodPut, "/api/pro/v1/prompt", http.StatusServiceUnavailable},
		{http.MethodGet, "/api/v1/node", http.StatusOK},
		{http.MethodGet, "/api/pro/v1/block", http.StatusOK},
		{http.MethodPost, "/api/v1/user/login", http.StatusOK},
		{http.MethodPost, "/api/v1/file/session", http.StatusOK},
		{http.MethodDelete, "/api/v1/file/session", http.StatusOK},
		{http.MethodPost, "/api/v1/file/session/x", http.StatusServiceUnavailable},
		{http.MethodPost, "/api/v1/file/upload", http.StatusServiceUnavailable},
		{http.MethodPut, "/api/v1/file/access", http.StatusServiceUnavailable},
		{http.MethodGet, "/api/v1/file/access", http.StatusOK},
		{http.MethodPost, "/share/v1/chat/message", http.StatusOK},
		// to switch readers' MCP off (on is refused by the handler)
		{http.MethodPut, "/api/v1/mcp_reader/setting", http.StatusOK},
		{http.MethodPost, "/api/v1/mcp_reader/keys/revoke", http.StatusOK},
		{http.MethodPost, "/api/v1/mcp_reader/keys/revoke_all", http.StatusOK},
		{http.MethodPost, "/api/v1/mcp_reader/keys/other", http.StatusServiceUnavailable},
		{http.MethodPost, "/api/v1/mcp_token/revoke", http.StatusServiceUnavailable},
	} {
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))
		if rec.Code != tc.want {
			t.Errorf("%s %s: %d, want %d", tc.method, tc.path, rec.Code, tc.want)
		}
	}
}
