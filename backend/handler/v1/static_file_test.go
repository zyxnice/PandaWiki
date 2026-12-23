package v1

import (
	"bytes"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/labstack/echo/v4"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/store/s3"
	"github.com/chaitin/panda-wiki/usecase"
)

func TestAnydocUploadAllowed(t *testing.T) {
	legacy := &config.CrawlerConfig{}
	if !anydocUploadAllowed(legacy, "169.254.15", "169.254.15.17", "") {
		t.Error("legacy crawler IP should be allowed")
	}
	if anydocUploadAllowed(legacy, "169.254.15", "169.254.15.18", "anything") {
		t.Error("legacy mode must ignore tokens and reject other IPs")
	}

	tokenOnly := &config.CrawlerConfig{UploadToken: "s3cret"}
	if !anydocUploadAllowed(tokenOnly, "169.254.15", "10.1.2.3", "s3cret") {
		t.Error("matching token should be allowed")
	}
	for _, tok := range []string{"", "s3cre", "s3cret2"} {
		if anydocUploadAllowed(tokenOnly, "169.254.15", "169.254.15.17", tok) {
			t.Errorf("token %q should be rejected (and legacy IP no longer applies)", tok)
		}
	}

	cidrs := &config.CrawlerConfig{UploadAllowedCIDRs: []string{"10.0.0.0/8", "fd00::/8", "192.168.1.5", "bad"}}
	for ip, want := range map[string]bool{
		"10.9.8.7": true, "fd00::1": true, "192.168.1.5": true,
		"192.168.1.6": false, "11.0.0.1": false, "": false, "not-an-ip": false,
	} {
		if got := anydocUploadAllowed(cidrs, "169.254.15", ip, ""); got != want {
			t.Errorf("cidr check %q = %v, want %v", ip, got, want)
		}
	}

	both := &config.CrawlerConfig{UploadToken: "t", UploadAllowedCIDRs: []string{"10.0.0.0/8"}}
	if !anydocUploadAllowed(both, "", "10.0.0.1", "") || !anydocUploadAllowed(both, "", "1.1.1.1", "t") {
		t.Error("either token or CIDR should be enough")
	}
	if anydocUploadAllowed(both, "", "1.1.1.1", "x") {
		t.Error("wrong token outside CIDR should be rejected")
	}
}

type fakeObject struct {
	body        []byte
	contentType string
}

// newFakeS3 serves presigned GET/HEAD requests in path style and records what
// the proxy forwarded.
func newFakeS3(t *testing.T, objects map[string]fakeObject, seen *http.Header) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*seen = r.Header.Clone()
		if r.URL.Query().Get("X-Amz-Signature") == "" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Header().Set("X-Amz-Request-Id", "req-1")
		w.Header().Set("Server", "FakeS3")
		obj, ok := objects[r.URL.Path]
		if !ok {
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, "<Error><Code>NoSuchKey</Code><BucketName>secret-bucket</BucketName></Error>")
			return
		}
		w.Header().Set("Content-Type", obj.contentType)
		w.Header().Set("ETag", `"etag-1"`)
		http.ServeContent(w, r, "", time.Unix(1700000000, 0), bytes.NewReader(obj.body))
	}))
}

func newStaticFileTestHandler(t *testing.T, endpoint string) (*echo.Echo, *FileHandler) {
	t.Helper()
	u, err := url.Parse(endpoint)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{S3: config.S3Config{
		Endpoint: u.Host, AccessKey: "ak", SecretKey: "sk", Region: "us-east-1",
		Bucket: "wiki", BucketLookup: "path", External: true,
	}}
	client, err := s3.NewMinioClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	logger := &log.Logger{Logger: slog.Default()}
	h := &FileHandler{logger: logger, config: cfg, fileUsecase: usecase.NewFileUsecase(logger, client, cfg, nil, nil), fileAccess: &stubFileAccess{decision: usecase.FileDecision{Allowed: true}}}
	e := echo.New()
	e.GET("/static-file/*", h.StaticFile)
	e.HEAD("/static-file/*", h.StaticFile)
	return e, h
}

func TestStaticFileProxy(t *testing.T) {
	png := []byte("\x89PNG\r\n\x1a\nfake-image-bytes")
	var seen http.Header
	srv := newFakeS3(t, map[string]fakeObject{
		"/wiki/kb/a.png":     {png, "image/png"},
		"/wiki/kb/doc.pdf":   {[]byte("%PDF-1.4"), "application/pdf"},
		"/wiki/kb/中文 名.html": {[]byte("<script>alert(1)</script>"), "text/html"},
	}, &seen)
	defer srv.Close()
	e, _ := newStaticFileTestHandler(t, srv.URL)

	do := func(method, target string, hdr map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, nil)
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		return rec
	}

	t.Run("get image", func(t *testing.T) {
		rec := do(http.MethodGet, "/static-file/kb/a.png", map[string]string{
			"Cookie": "session=abc", "Authorization": "Bearer x",
		})
		if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), png) {
			t.Fatalf("status=%d body=%q", rec.Code, rec.Body.String())
		}
		if ct := rec.Header().Get("Content-Type"); ct != "image/png" {
			t.Errorf("content-type = %q", ct)
		}
		if rec.Header().Get("X-Amz-Request-Id") != "" || rec.Header().Get("Server") != "" {
			t.Errorf("storage headers leaked: %v", rec.Header())
		}
		if rec.Header().Get("Content-Disposition") != "attachment" || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("missing download policy headers: %v", rec.Header())
		}
		if seen.Get("Accept-Encoding") != "" {
			t.Errorf("proxy must not negotiate compression: %v", seen)
		}
		if rec.Header().Get("Content-Length") != strconv.Itoa(len(png)) {
			t.Errorf("content-length = %q", rec.Header().Get("Content-Length"))
		}
		if seen.Get("Cookie") != "" || seen.Get("Authorization") != "" {
			t.Errorf("client credentials forwarded to storage: %v", seen)
		}
	})

	t.Run("range", func(t *testing.T) {
		rec := do(http.MethodGet, "/static-file/kb/a.png", map[string]string{"Range": "bytes=0-3"})
		if rec.Code != http.StatusPartialContent || rec.Body.String() != string(png[:4]) {
			t.Fatalf("status=%d body=%q", rec.Code, rec.Body.String())
		}
		if seen.Get("Range") != "bytes=0-3" {
			t.Errorf("Range not forwarded: %v", seen)
		}
	})

	t.Run("conditional", func(t *testing.T) {
		rec := do(http.MethodGet, "/static-file/kb/a.png", map[string]string{"If-None-Match": `"etag-1"`})
		if rec.Code != http.StatusNotModified {
			t.Fatalf("status=%d", rec.Code)
		}
	})

	t.Run("head", func(t *testing.T) {
		rec := do(http.MethodHead, "/static-file/kb/a.png", nil)
		if rec.Code != http.StatusOK || rec.Body.Len() != 0 {
			t.Fatalf("status=%d len=%d", rec.Code, rec.Body.Len())
		}
	})

	t.Run("pdf inline", func(t *testing.T) {
		rec := do(http.MethodGet, "/static-file/kb/doc.pdf", nil)
		if rec.Code != http.StatusOK || rec.Header().Get("Content-Disposition") != "inline" || rec.Header().Get("Content-Security-Policy") != "" {
			t.Fatalf("status=%d headers=%v", rec.Code, rec.Header())
		}
	})

	t.Run("html sandboxed, unicode key", func(t *testing.T) {
		rec := do(http.MethodGet, "/static-file/kb/"+url.PathEscape("中文 名.html"), nil)
		if rec.Code != http.StatusOK || rec.Header().Get("Content-Disposition") != "attachment" ||
			!strings.Contains(rec.Header().Get("Content-Security-Policy"), "sandbox") {
			t.Fatalf("status=%d headers=%v", rec.Code, rec.Header())
		}
	})

	t.Run("unsatisfiable range has no storage body", func(t *testing.T) {
		rec := do(http.MethodGet, "/static-file/kb/a.png", map[string]string{"Range": "bytes=9999-"})
		if rec.Code != http.StatusRequestedRangeNotSatisfiable || rec.Body.Len() != 0 {
			t.Fatalf("status=%d body=%q", rec.Code, rec.Body.String())
		}
		if rec.Header().Get("Content-Range") == "" || rec.Header().Get("X-Amz-Request-Id") != "" {
			t.Errorf("headers=%v", rec.Header())
		}
	})

	t.Run("precondition failed has no storage body", func(t *testing.T) {
		rec := do(http.MethodGet, "/static-file/kb/a.png", map[string]string{"If-Match": `"other"`})
		if rec.Code != http.StatusPreconditionFailed || rec.Body.Len() != 0 {
			t.Fatalf("status=%d body=%q", rec.Code, rec.Body.String())
		}
	})

	t.Run("missing object hides storage error", func(t *testing.T) {
		rec := do(http.MethodGet, "/static-file/kb/none.png", nil)
		if rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "secret-bucket") {
			t.Fatalf("status=%d body=%q", rec.Code, rec.Body.String())
		}
	})

	t.Run("traversal rejected", func(t *testing.T) {
		rec := do(http.MethodGet, "/static-file/kb/%2e%2e/%2e%2e/etc/passwd", nil)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status=%d", rec.Code)
		}
	})
}

func TestStaticFileProxyStorageDown(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	endpoint := srv.URL
	srv.Close()
	e, _ := newStaticFileTestHandler(t, endpoint)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/static-file/kb/a.png", nil))
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("status=%d", rec.Code)
	}
}

func TestUploadAnydocRejectsInvalidPath(t *testing.T) {
	var seen http.Header
	srv := newFakeS3(t, map[string]fakeObject{}, &seen)
	defer srv.Close()
	e, h := newStaticFileTestHandler(t, srv.URL)
	h.config.Crawler.UploadToken = "tok"
	e.POST("/api/v1/file/upload/anydoc", h.UploadAnydoc)

	for _, p := range []string{"/../../etc/passwd", "/not-a-kb/a.png", "/static-file/x/a.png"} {
		var body bytes.Buffer
		w := multipart.NewWriter(&body)
		part, _ := w.CreateFormFile("file", "a.png")
		_, _ = part.Write([]byte("x"))
		_ = w.WriteField("path", p)
		_ = w.Close()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/file/upload/anydoc?token=tok", &body)
		req.Header.Set("Content-Type", w.FormDataContentType())
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("path %q: status=%d body=%s", p, rec.Code, rec.Body.String())
		}
	}
	if seen != nil {
		t.Errorf("storage must not be touched for invalid paths, saw %v", seen)
	}
}
