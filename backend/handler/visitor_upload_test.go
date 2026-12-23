package handler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"

	"github.com/chaitin/panda-wiki/domain"
)

// Only a cookie value this service could have issued identifies a visitor;
// anything else gets a new one instead of sharing an identity others can
// guess.
func TestVisitorUploader(t *testing.T) {
	good := strings.Repeat("0a", 32)
	for _, tt := range []struct {
		cookie, want string
		authID       uint
	}{
		{"", "", 0},
		{"1", "", 0},
		{strings.ToUpper(good), "", 0},
		{good, domain.AnonymousUploader(good), 0},
		{good, domain.VisitorUploader(7), 7},
	} {
		req := httptest.NewRequest(http.MethodPost, "/", nil)
		if tt.cookie != "" {
			req.AddCookie(&http.Cookie{Name: visitorUploadCookie, Value: tt.cookie})
		}
		rec := httptest.NewRecorder()
		c := echo.New().NewContext(req, rec)
		if got := VisitorUploader(c, tt.authID); got != tt.want {
			t.Errorf("cookie %q, login %d: %q, want %q", tt.cookie, tt.authID, got, tt.want)
		}
		id, err := EnsureVisitorUploader(c, tt.authID)
		if err != nil || id == "" || (tt.want != "" && id != tt.want) {
			t.Errorf("cookie %q, login %d: upload as %q, %v", tt.cookie, tt.authID, id, err)
		}
		if issued := len(rec.Result().Cookies()) == 1; issued != (tt.want == "") {
			t.Errorf("cookie %q, login %d: cookie issued %v", tt.cookie, tt.authID, issued)
		}
	}
}
