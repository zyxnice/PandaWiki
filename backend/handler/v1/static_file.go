package v1

import (
	"errors"
	"io"
	"net/http"
	"net/http/httputil"
	"strings"

	"github.com/labstack/echo/v4"

	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/usecase"
)

// staticFileForwardHeaders are the only client headers forwarded to object storage.
var staticFileForwardHeaders = []string{
	"Range",
	"If-Range",
	"If-Match",
	"If-None-Match",
	"If-Modified-Since",
	"If-Unmodified-Since",
}

// staticFileTransport never negotiates gzip itself, so object bytes, Content-Length
// and ETag reach the client unchanged.
var staticFileTransport = func() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.DisableCompression = true
	return t
}()

// StaticFile serves /static-file/<key> by proxying to a short-lived presigned
// URL, so the bucket (e.g. Aliyun OSS) stays private and the browser stays on
// the same origin. Objects are readable without login, as with the bundled
// public-read MinIO bucket.
func (h *FileHandler) StaticFile(c echo.Context) error {
	req := c.Request()
	target, err := h.fileUsecase.PresignStaticFile(req.Context(), req.Method, req.URL.Path)
	if err != nil {
		if errors.Is(err, usecase.ErrInvalidStaticFileKey) {
			return c.NoContent(http.StatusNotFound)
		}
		h.logger.Error("presign static file failed", log.Error(err), log.String("path", req.URL.Path))
		return c.NoContent(http.StatusBadGateway)
	}
	proxy := &httputil.ReverseProxy{
		Transport: staticFileTransport,
		Rewrite: func(pr *httputil.ProxyRequest) {
			header := make(http.Header)
			for _, k := range staticFileForwardHeaders {
				if v := pr.In.Header.Values(k); len(v) > 0 {
					header[k] = v
				}
			}
			pr.Out.Header = header
			pr.Out.URL = target
			pr.Out.Host = target.Host
		},
		ModifyResponse: func(resp *http.Response) error {
			sanitizeStaticFileResponse(resp)
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			h.logger.Error("proxy static file failed", log.Error(err), log.String("path", r.URL.Path))
			w.WriteHeader(http.StatusBadGateway)
		},
	}
	proxy.ServeHTTP(c.Response(), req)
	return nil
}

// sanitizeStaticFileResponse hides storage-specific headers and error bodies and
// applies the same download policy as the bundled nginx/Caddy configuration.
func sanitizeStaticFileResponse(resp *http.Response) {
	switch resp.StatusCode {
	case http.StatusOK, http.StatusPartialContent, http.StatusNotModified:
	case http.StatusPreconditionFailed, http.StatusRequestedRangeNotSatisfiable:
		// keep the status (and Content-Range for 416) but never the storage
		// error body, which names the bucket / endpoint / request id
		contentRange := resp.Header.Get("Content-Range")
		_ = resp.Body.Close()
		resp.Header = make(http.Header)
		if contentRange != "" {
			resp.Header.Set("Content-Range", contentRange)
		}
		resp.Header.Set("X-Content-Type-Options", "nosniff")
		resp.Body = io.NopCloser(strings.NewReader(""))
		resp.ContentLength = 0
		return
	default:
		status := http.StatusBadGateway
		if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusForbidden {
			// a missing key surfaces as 403 when the credentials lack ListBucket
			status = http.StatusNotFound
		}
		_ = resp.Body.Close()
		resp.StatusCode = status
		resp.Status = http.StatusText(status)
		resp.Header = make(http.Header)
		resp.Body = io.NopCloser(strings.NewReader(""))
		resp.ContentLength = 0
		return
	}
	for k := range resp.Header {
		lk := strings.ToLower(k)
		if strings.HasPrefix(lk, "x-amz-") || strings.HasPrefix(lk, "x-oss-") ||
			strings.HasPrefix(lk, "x-minio-") || lk == "server" || lk == "set-cookie" {
			resp.Header.Del(k)
		}
	}
	disposition, csp := "attachment", "sandbox; default-src 'none'"
	if strings.HasSuffix(strings.ToLower(resp.Request.URL.Path), ".pdf") &&
		strings.HasPrefix(strings.ToLower(resp.Header.Get("Content-Type")), "application/pdf") {
		disposition, csp = "inline", ""
	}
	resp.Header.Set("Content-Disposition", disposition)
	resp.Header.Set("X-Content-Type-Options", "nosniff")
	if csp != "" {
		resp.Header.Set("Content-Security-Policy", csp)
	} else {
		resp.Header.Del("Content-Security-Policy")
	}
}
