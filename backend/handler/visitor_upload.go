package handler

import (
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"regexp"

	"github.com/labstack/echo/v4"

	"github.com/chaitin/panda-wiki/domain"
)

// visitorUploadCookie remembers, for a visitor without a personal login,
// which pictures (comments, questions) they uploaded. Its value is random
// and only its hash is stored.
const (
	visitorUploadCookie       = "pw_upload_id"
	visitorUploadCookieMaxAge = 30 * 24 * 60 * 60
)

var visitorUploadCookieValue = regexp.MustCompile(`^[0-9a-f]{64}$`)

// VisitorUploader returns the domain.FileOwner.Uploader identity of a
// front-end visitor: the enterprise login authID, otherwise the upload
// cookie ("" without one).
func VisitorUploader(c echo.Context, authID uint) string {
	if authID != 0 {
		return domain.VisitorUploader(authID)
	}
	cookie, err := c.Cookie(visitorUploadCookie)
	if err != nil || !visitorUploadCookieValue.MatchString(cookie.Value) {
		return ""
	}
	return domain.AnonymousUploader(cookie.Value)
}

// EnsureVisitorUploader is VisitorUploader for a request that uploads: a
// visitor without an identity gets the upload cookie.
func EnsureVisitorUploader(c echo.Context, authID uint) (string, error) {
	if id := VisitorUploader(c, authID); id != "" {
		return id, nil
	}
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	value := hex.EncodeToString(b[:])
	c.SetCookie(&http.Cookie{
		Name:     visitorUploadCookie,
		Value:    value,
		Path:     "/",
		MaxAge:   visitorUploadCookieMaxAge,
		HttpOnly: true,
		Secure:   c.Scheme() == "https",
		SameSite: http.SameSiteLaxMode,
	})
	return domain.AnonymousUploader(value), nil
}
