package wechat_service

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
)

// The logo is fetched from the signed address, but remembered (and logged)
// without the signature.
func TestLogoSignature(t *testing.T) {
	var requested []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requested = append(requested, r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()
	signer := domain.NewFileSigner("secret")
	var logs bytes.Buffer
	cfg := &WechatServiceConfig{logger: &log.Logger{Logger: slog.New(slog.NewTextHandler(&logs, nil))}, StaticFileBaseURL: srv.URL}
	var signed string
	cfg.StaticFileURL = func(path string) string {
		signed = "/static-file/" + signer.Sign(strings.TrimPrefix(path, "/static-file/"), time.Now().Add(time.Minute))
		return srv.URL + signed
	}
	// what WeChat would answer: nothing is sent to it in this test
	saveUser, saveDefault := UImageCache, DImageCache
	t.Cleanup(func() { UImageCache, DImageCache = saveUser, saveDefault })
	UImageCache = &UserImageCache{}
	DImageCache = &DefaultImageCache{ImageID: "default", ImageExpire: time.Now().Add(time.Hour)}

	if id, err := cfg.getImageID("token", "/static-file/kb/logo.png"); err != nil || id != "default" {
		t.Fatalf("logo that cannot be read: %q, %v", id, err)
	}
	if len(requested) != 1 || requested[0] != signed {
		t.Errorf("fetched %q, want the signed address", requested)
	}
	// the error of a failed connection has the whole address
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	fetchFrom := cfg.StaticFileURL
	cfg.StaticFileURL = func(path string) string { return strings.Replace(fetchFrom(path), srv.URL, closed.URL, 1) }
	if id, err := cfg.getImageID("token", "/static-file/kb/logo.png"); err != nil || id != "default" {
		t.Fatalf("logo that cannot be reached: %q, %v", id, err)
	}
	if out := logs.String(); !strings.Contains(out, closed.URL+"/static-file/sig-***/kb/logo.png") || strings.Contains(out, "sig-1") {
		t.Errorf("log: %s", out)
	}
	UImageCache.ImageID, UImageCache.ImagePath, UImageCache.ImageExpire = "logo", srv.URL+"/static-file/kb/logo.png", time.Now().Add(time.Hour)
	if id, err := cfg.getImageID("token", "/static-file/kb/logo.png"); err != nil || id != "logo" || len(requested) != 1 {
		t.Errorf("remembered logo: %q, %v, %d requests", id, err, len(requested))
	}
	// addresses elsewhere are not signed
	signed = ""
	cfg.StaticFileBaseURL = srv.URL + "/x"
	if _, err := cfg.getImageID("token", "/other.png"); err != nil || signed != "" || requested[len(requested)-1] != "/x/other.png" {
		t.Errorf("another address: %v, %q", err, requested)
	}
}
