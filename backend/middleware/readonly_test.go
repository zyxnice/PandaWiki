package middleware

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/labstack/echo/v4"

	"github.com/chaitin/panda-wiki/log"
)

// With READONLY set the console can still log in and get its attachment
// cookie; everything else that changes data is refused.
func TestReadOnly(t *testing.T) {
	t.Setenv("READONLY", "1")
	e := echo.New()
	e.Use(NewReadonlyMiddleware(&log.Logger{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}).ReadOnly)
	e.Any("/*", func(c echo.Context) error { return c.NoContent(http.StatusOK) })
	for req, want := range map[[2]string]int{
		{http.MethodPost, "/api/v1/user/login"}:     http.StatusOK,
		{http.MethodPost, "/api/v1/file/session"}:   http.StatusOK,
		{http.MethodDelete, "/api/v1/file/session"}: http.StatusOK,
		{http.MethodPost, "/api/v1/file/session/x"}: http.StatusServiceUnavailable,
		{http.MethodPost, "/api/v1/file/upload"}:    http.StatusServiceUnavailable,
		{http.MethodPut, "/api/v1/file/access"}:     http.StatusServiceUnavailable,
		{http.MethodGet, "/api/v1/file/access"}:     http.StatusOK,
	} {
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, httptest.NewRequest(req[0], req[1], nil))
		if rec.Code != want {
			t.Errorf("%s %s: %d, want %d", req[0], req[1], rec.Code, want)
		}
	}
}
