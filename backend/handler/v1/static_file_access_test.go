package v1

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/usecase"
)

// stubFileAccess answers every request for a file the same way.
type stubFileAccess struct {
	decision usecase.FileDecision
	err      error
	signer   domain.FileSigner
	asked    []string
}

func (s *stubFileAccess) RegisterUpload(context.Context, string, string, domain.FileOwnerKind, string) error {
	return nil
}

func (s *stubFileAccess) Decide(_ context.Context, key, siteKB string, _ func() usecase.FileRequester) (usecase.FileDecision, error) {
	s.asked = append(s.asked, siteKB+" "+key)
	return s.decision, s.err
}

func (s *stubFileAccess) SplitSignature(key string) (string, bool, bool) {
	rest, signed, valid := s.signer.Split(key, time.Now())
	return rest, signed, !signed || valid
}

func (s *stubFileAccess) ConsoleSessionUser(context.Context, string, func(context.Context, string) bool) string {
	return ""
}

// A refused request is answered before object storage is asked, whatever the
// method and headers, with exactly the answer of a file that does not exist.
func TestStaticFileRefusedLooksMissing(t *testing.T) {
	var seen http.Header
	srv := newFakeS3(t, map[string]fakeObject{"/wiki/kb/a.png": {[]byte("secret"), "image/png"}}, &seen)
	defer srv.Close()
	e, h := newStaticFileTestHandler(t, srv.URL)
	stub := &stubFileAccess{decision: usecase.FileDecision{CacheControl: usecase.FileCachePrivate}}
	h.fileAccess = stub

	do := func(method, target string, hdr map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, nil)
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		return rec
	}
	stub.decision.Allowed = true
	missing := do(http.MethodGet, "/static-file/kb/none.png", nil)
	if missing.Code != http.StatusNotFound || seen == nil {
		t.Fatalf("missing object: %d, storage asked: %v", missing.Code, seen != nil)
	}
	seen = nil
	stub.decision.Allowed = false
	for _, c := range []struct {
		method string
		hdr    map[string]string
	}{
		{http.MethodGet, nil},
		{http.MethodHead, nil},
		{http.MethodGet, map[string]string{"Range": "bytes=0-1"}},
		{http.MethodGet, map[string]string{"Range": "bytes=99999-"}},
		{http.MethodGet, map[string]string{"If-None-Match": `"etag"`}},
		{http.MethodGet, map[string]string{"If-Match": `"other"`}},
		{http.MethodGet, map[string]string{"If-Modified-Since": time.Now().UTC().Format(http.TimeFormat)}},
	} {
		rec := do(c.method, "/static-file/kb/a.png", c.hdr)
		if rec.Code != http.StatusNotFound || rec.Body.Len() != 0 {
			t.Errorf("%s %v: %d %q", c.method, c.hdr, rec.Code, rec.Body)
		}
		if got, want := headerString(rec.Header()), headerString(missing.Header()); got != want {
			t.Errorf("%s %v: headers %q differ from a missing file's %q", c.method, c.hdr, got, want)
		}
		if seen != nil {
			t.Errorf("%s %v: object storage was asked", c.method, c.hdr)
		}
	}
}

func headerString(h http.Header) string {
	var b strings.Builder
	_ = h.Write(&b)
	return b.String()
}

func TestStaticFileCacheControl(t *testing.T) {
	srv := newFakeS3(t, map[string]fakeObject{"/wiki/kb/a.png": {[]byte("0123456789"), "image/png"}}, new(http.Header))
	defer srv.Close()
	e, h := newStaticFileTestHandler(t, srv.URL)
	for _, want := range []string{"", usecase.FileCachePrivate, "public, max-age=300"} {
		h.fileAccess = &stubFileAccess{decision: usecase.FileDecision{Allowed: true, CacheControl: want}}
		req := httptest.NewRequest(http.MethodGet, "/static-file/kb/a.png", nil)
		req.Header.Set("Range", "bytes=2-4")
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Code != http.StatusPartialContent || rec.Body.String() != "234" || rec.Header().Get("Cache-Control") != want ||
			rec.Header().Get("Content-Type") != "image/png" {
			t.Errorf("cache %q: %d %q %v", want, rec.Code, rec.Body, rec.Header())
		}
		// that a file is missing is not remembered by a shared cache
		if want != "" {
			want = usecase.FileCachePrivate
		}
		rec = httptest.NewRecorder()
		e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/static-file/kb/none.png", nil))
		if rec.Code != http.StatusNotFound || rec.Header().Get("Cache-Control") != want {
			t.Errorf("missing file: %d, Cache-Control %q, want %q", rec.Code, rec.Header().Get("Cache-Control"), want)
		}
	}
}

// When the check cannot be made the file is not served.
func TestStaticFileCheckFails(t *testing.T) {
	srv := newFakeS3(t, map[string]fakeObject{"/wiki/kb/a.png": {[]byte("x"), "image/png"}}, new(http.Header))
	defer srv.Close()
	e, h := newStaticFileTestHandler(t, srv.URL)
	h.fileAccess = &stubFileAccess{err: errors.New("database down")}
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/static-file/kb/a.png", nil))
	if rec.Code != http.StatusServiceUnavailable || rec.Body.Len() != 0 {
		t.Fatalf("%d %q", rec.Code, rec.Body)
	}
}

// The object that is served is the one whose access was checked, however
// the path is written.
func TestStaticFileServesCheckedKey(t *testing.T) {
	srv := newFakeS3(t, map[string]fakeObject{"/wiki/kb/a.png": {[]byte("secret"), "image/png"}}, new(http.Header))
	defer srv.Close()
	e, h := newStaticFileTestHandler(t, srv.URL)
	for path, want := range map[string]string{
		"/static-file/kb/a.png":               "kb/a.png",
		"/static-file/kb%2Fa.png":             "kb/a.png",
		"/static-file/%6bb/a.png":             "kb/a.png",
		"/static-file//kb/a.png":              "kb/a.png",
		"/static-file/kb//a.png":              "", // refused as a path
		"/static-file/kb/./a.png":             "",
		"/static-file/x/../kb/a.png":          "",
		"/static-file/x/%2e%2e/kb/a.png":      "",
		"/static-file/kb/a.png/":              "",
		"/static-file/KB/A.PNG":               "KB/A.PNG",
		"/static-file/kb%252Fa.png":           "kb%2Fa.png",
		"/static-file/static-file/kb/a.png":   "static-file/kb/a.png",
		"/static-file/sig-1-ab/kb/a.png":      "sig-1-ab/kb/a.png",
		"/static-file/kb/a.png?X-KB-ID=other": "kb/a.png",
	} {
		stub := &stubFileAccess{decision: usecase.FileDecision{Allowed: true}}
		h.fileAccess = stub
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("X-KB-ID", "site")
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		asked := strings.TrimPrefix(strings.Join(stub.asked, ","), "site ")
		if asked != want {
			t.Errorf("%s: checked %q, want %q", path, asked, want)
		}
		if served := rec.Body.String() == "secret"; served != (want == "kb/a.png") {
			t.Errorf("%s: served=%v, checked %q", path, served, asked)
		}
	}
}

// A signature opens the one file it was made for until it expires; a wrong
// one never falls back to the visitor's own access.
func TestStaticFileSignature(t *testing.T) {
	srv := newFakeS3(t, map[string]fakeObject{
		"/wiki/kb/a.png": {[]byte("a"), "image/png"},
		"/wiki/kb/b.png": {[]byte("b"), "image/png"},
	}, new(http.Header))
	defer srv.Close()
	e, h := newStaticFileTestHandler(t, srv.URL)
	signer := domain.NewFileSigner("secret")
	stub := &stubFileAccess{signer: signer}
	h.fileAccess = stub
	get := func(key string) int {
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/static-file/"+key, nil))
		return rec.Code
	}
	valid := signer.Sign("kb/a.png", time.Now().Add(time.Minute))
	if code := get(valid); code != http.StatusOK {
		t.Fatalf("signed: %d", code)
	}
	if len(stub.asked) != 0 {
		t.Fatalf("a signed request was checked as a visitor's: %v", stub.asked)
	}
	segment, _, _ := strings.Cut(valid, "/")
	stub.decision.Allowed = true // even where the visitor may open it
	for name, key := range map[string]string{
		"other file":     segment + "/kb/b.png",
		"expired":        signer.Sign("kb/a.png", time.Now().Add(-time.Second)),
		"other secret":   domain.NewFileSigner("other").Sign("kb/a.png", time.Now().Add(time.Minute)),
		"changed expiry": "sig-99999999999-" + segment[len(segment)-64:] + "/kb/a.png",
	} {
		if code := get(key); code != http.StatusNotFound {
			t.Errorf("%s: %d", name, code)
		}
	}
}
