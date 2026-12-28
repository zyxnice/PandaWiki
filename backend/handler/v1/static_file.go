package v1

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httputil"
	"strings"

	"github.com/labstack/echo/v4"

	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/handler"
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

// fileAccess is what storing and serving files needs from
// usecase.FileAccessUsecase.
type fileAccess interface {
	RegisterUpload(ctx context.Context, key, kbID string, kind domain.FileOwnerKind, uploader string) error
	Decide(ctx context.Context, key, siteKB string, who func() usecase.FileRequester) (usecase.FileDecision, error)
	SplitSignature(key string) (rest string, signed, ok bool)
	ConsoleSessionUser(ctx context.Context, token string, active func(ctx context.Context, userID string) bool) string
}

// StaticFile serves /static-file/<key> by proxying to a short-lived presigned
// URL, so the bucket (e.g. Aliyun OSS) stays private and the browser stays on
// the same origin. Who may read an object is decided first
// (usecase.FileAccessUsecase): in a knowledge base in mode off everyone with
// the link, as with the bundled public-read MinIO bucket. A refused request
// gets the same answer as one for an object that does not exist, before
// object storage is asked (so never a 304 or a range error). No database
// connection is held while the object is transferred.
func (h *FileHandler) StaticFile(c echo.Context) error {
	req := c.Request()
	key, err := usecase.NormalizeStaticFileKey(req.URL.Path)
	if err != nil {
		return c.NoContent(http.StatusNotFound)
	}
	key, signed, ok := h.fileAccess.SplitSignature(key)
	if !ok {
		return staticFileNotFound(c)
	}
	cacheControl := usecase.FileCachePrivate
	if !signed {
		decision, err := h.fileAccess.Decide(req.Context(), key, req.Header.Get("X-KB-ID"), func() usecase.FileRequester {
			return h.fileRequester(c)
		})
		if err != nil {
			h.logger.Error("check file access failed", log.Error(err))
			c.Response().Header().Set(echo.HeaderCacheControl, usecase.FileCachePrivate)
			return c.NoContent(http.StatusServiceUnavailable)
		}
		if !decision.Allowed {
			return staticFileNotFound(c)
		}
		cacheControl = decision.CacheControl
	}
	target, err := h.fileUsecase.PresignStaticFile(req.Context(), req.Method, key)
	if err != nil {
		if errors.Is(err, usecase.ErrInvalidStaticFileKey) {
			return c.NoContent(http.StatusNotFound)
		}
		h.logger.Error("presign static file failed", log.Error(err), log.String("path", domain.RedactFileSignatures(req.URL.Path)))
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
			if cacheControl != "" {
				if resp.StatusCode == http.StatusNotFound {
					// like staticFileNotFound
					resp.Header.Set(echo.HeaderCacheControl, usecase.FileCachePrivate)
				} else {
					resp.Header.Set(echo.HeaderCacheControl, cacheControl)
				}
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			h.logger.Error("proxy static file failed", log.Error(err), log.String("path", domain.RedactFileSignatures(r.URL.Path)))
			w.WriteHeader(http.StatusBadGateway)
		},
	}
	proxy.ServeHTTP(c.Response(), req)
	return nil
}

// staticFileNotFound answers a request that may not have the file, the same
// way as one for a file that does not exist.
func staticFileNotFound(c echo.Context) error {
	c.Response().Header().Set(echo.HeaderCacheControl, usecase.FileCachePrivate)
	return c.NoContent(http.StatusNotFound)
}

// fileRequester reads who asks for a file: the front-end login of the site
// the request came through, the visitor's upload identity, and the
// attachment cookie of the admin console.
func (h *FileHandler) fileRequester(c echo.Context) usecase.FileRequester {
	who := usecase.FileRequester{Visitor: domain.ShareVisitor{SignedOut: true}}
	if h.ShareAuthMiddleware != nil {
		who.Visitor, who.OpenSite = h.ShareAuthMiddleware.Visitor(c)
	}
	who.Uploader = handler.VisitorUploader(c, who.Visitor.AuthID)
	if cookie, err := c.Cookie(fileSessionCookie); err == nil {
		who.ConsoleUser = h.fileAccess.ConsoleSessionUser(c.Request().Context(), cookie.Value, h.auth.AccountActive)
	}
	if h.shareLinks != nil {
		cookies := map[string]string{}
		for _, ck := range c.Cookies() {
			if strings.HasPrefix(ck.Name, domain.ShareLinkCookiePrefix) {
				cookies[ck.Name] = ck.Value
			}
		}
		viewing := ""
		if ck, err := c.Cookie(domain.ShareLinkViewingCookie); err == nil {
			viewing = ck.Value
		}
		if sessions := usecase.FileSessions(cookies, viewing); len(sessions) > 0 {
			siteKB := c.Request().Header.Get("X-KB-ID")
			who.ShareLinks = func(ctx context.Context, hash string, own domain.FileOwnership) (bool, error) {
				return h.shareLinks.MayOpenFile(ctx, siteKB, hash, own, sessions)
			}
		}
	}
	return who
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
