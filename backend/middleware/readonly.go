package middleware

import (
	"os"
	"strings"

	"github.com/labstack/echo/v4"

	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
)

type ReadOnlyMiddleware struct {
	logger *log.Logger
}

func NewReadonlyMiddleware(logger *log.Logger) *ReadOnlyMiddleware {
	return &ReadOnlyMiddleware{
		logger: logger.WithModule("middleware.readonly"),
	}
}

// ReadOnlyMode reports whether READONLY is set: the admin API refuses
// changes, and the MCP endpoint refuses its write tools.
func ReadOnlyMode() bool {
	return os.Getenv("READONLY") == "1" || strings.ToLower(os.Getenv("READONLY")) == "true"
}

// echo read only middleware, if request method is not get, return 403 forbidden
func (readonly *ReadOnlyMiddleware) ReadOnly(next echo.HandlerFunc) echo.HandlerFunc {
	readonlyMode := ReadOnlyMode()
	return func(c echo.Context) error {
		if !readonlyMode {
			return next(c)
		}
		path := c.Request().URL.Path
		// only check /api/v1 and /api/pro/v1 paths
		if strings.HasPrefix(path, "/api/v1") || strings.HasPrefix(path, "/api/pro/v1") {
			method := c.Request().Method
			// skip get
			// skip /api/v1/user/login
			// skip /api/v1/file/session: the attachment cookie of a login
			// skip what stops readers' MCP keys (switching the service on is
			// refused by its handler)
			if !isReadOnlyMethod(method) && path != "/api/v1/user/login" && path != "/api/v1/file/session" &&
				path != "/api/v1/mcp_reader/setting" && path != "/api/v1/mcp_reader/keys/revoke" && path != "/api/v1/mcp_reader/keys/revoke_all" {
				readonly.logger.Warn("readonly mode rejected request",
					"method", method,
					"path", path)
				return c.JSON(503, domain.PWResponse{
					Success: false,
					Message: "API is in read-only mode",
				})
			}
		}
		return next(c)
	}
}

func isReadOnlyMethod(method string) bool {
	switch method {
	case "GET", "HEAD", "OPTIONS":
		return true
	default:
		return false
	}
}
