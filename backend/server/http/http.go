package http

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/getsentry/sentry-go"
	sentryecho "github.com/getsentry/sentry-go/echo"
	"github.com/go-playground/validator"
	"github.com/labstack/echo/v4"
	"github.com/labstack/echo/v4/middleware"
	echoSwagger "github.com/swaggo/echo-swagger"
	middlewareOtel "go.opentelemetry.io/contrib/instrumentation/github.com/labstack/echo/otelecho"

	_ "github.com/chaitin/panda-wiki/docs"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	PWMiddleware "github.com/chaitin/panda-wiki/middleware"
)

type HTTPServer struct {
	Echo *echo.Echo
}

type echoValidator struct {
	validator *validator.Validate
}

func (v *echoValidator) Validate(i any) error {
	if err := v.validator.Struct(i); err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, err.Error())
	}
	return nil
}

func NewEcho(
	logger *log.Logger,
	config *config.Config,
	pwMiddleware *PWMiddleware.ReadOnlyMiddleware,
	sessionMiddleware *PWMiddleware.SessionMiddleware,
) *echo.Echo {

	// Initialize Sentry if enabled
	if config.Sentry.Enabled && config.Sentry.DSN != "" {
		err := sentry.Init(sentry.ClientOptions{
			Dsn: config.Sentry.DSN,
		})
		if err != nil {
			logger.Error("Failed to initialize Sentry", log.Error(err))
		} else {
			logger.Info("Sentry initialized successfully")
			// Flush buffered events on the default client before the program terminates.
			defer sentry.Flush(2 * time.Second)
		}
	}

	e := echo.New()
	e.HideBanner = true
	e.HidePort = true

	e.Binder = &MyBinder{}
	e.Pre(checkProxyMark(config.HTTP.ProxyMark)) // before anything that logs or forwards headers
	e.IPExtractor = warnMissingProxy(ClientIPExtractor(config.HTTP.TrustedProxyCIDRs), logger)
	if len(config.HTTP.TrustedProxyCIDRs) == 0 {
		logger.Warn("TRUSTED_PROXY_CIDRS is empty: X-Forwarded-For is only believed from loopback; behind other proxies every client looks like the proxy (login limits and statistics then share one address)")
	}

	if os.Getenv("ENV") == "local" {
		e.Debug = true
		e.GET("/swagger/*", echoSwagger.WrapHandler)
	}
	// register validator
	e.Validator = &echoValidator{validator: validator.New()}

	// Add Sentry middleware if enabled
	if config.Sentry.Enabled && config.Sentry.DSN != "" {
		e.Use(sentryecho.New(sentryecho.Options{
			Repanic: true,
			Timeout: 5 * time.Second,
		}))
		sentry.CaptureMessage("It works!")
	}

	if config.GetBool("apm.enabled") {
		e.Use(middlewareOtel.Middleware(config.GetString("apm.service_name")))
	}

	e.Use(middleware.RequestLoggerWithConfig(middleware.RequestLoggerConfig{
		LogStatus:   true,
		LogURI:      true,
		LogLatency:  true,
		LogError:    true,
		LogMethod:   true,
		LogRemoteIP: true,
		HandleError: true, // forwards error to the global error handler, so it can decide appropriate status code
		LogValuesFunc: func(c echo.Context, v middleware.RequestLoggerValues) error {
			// Get the real IP address
			realIP := c.RealIP()
			method := c.Request().Method
			uri := RedactURI(v.URI)
			status := v.Status
			latency := v.Latency.Milliseconds()
			if v.Error == nil {
				logger.LogAttrs(context.Background(), slog.LevelInfo, "REQUEST",
					slog.String("remote_ip", realIP),
					slog.String("method", method),
					slog.String("uri", uri),
					slog.Int("status", status),
					slog.Int("latency", int(latency)),
				)
			} else {
				logger.LogAttrs(context.Background(), slog.LevelError, "REQUEST_ERROR",
					slog.String("remote_ip", realIP),
					slog.String("method", method),
					slog.String("uri", uri),
					slog.Int("status", status),
					slog.Int("latency", int(latency)),
					slog.String("err", v.Error.Error()),
				)
			}
			return nil
		},
	}))

	e.Use(refuseFrontEndOnly) // logged above, before anything else happens
	e.Use(PWMiddleware.AdvertiseIdempotency)
	e.Use(pwMiddleware.ReadOnly)
	e.Use(sessionMiddleware.Session())

	return e
}

// sensitiveQueryKeys are query parameters whose values never reach the logs
// (e.g. the crawler upload token in /api/v1/file/upload/anydoc?token=...).
var sensitiveQueryKeys = map[string]struct{}{
	"token": {}, "access_token": {}, "code": {}, "secret": {}, "password": {}, "signature": {},
}

// RedactURI masks the values of sensitive query parameters and the file
// signatures of internal services in a request URI.
func RedactURI(uri string) string {
	uri = domain.RedactFileSignatures(uri)
	path, rawQuery, ok := strings.Cut(uri, "?")
	if !ok || rawQuery == "" {
		return uri
	}
	parts := strings.Split(rawQuery, "&")
	for i, part := range parts {
		k, _, hasValue := strings.Cut(part, "=")
		name, err := url.QueryUnescape(k)
		if err != nil {
			name = k
		}
		if _, sensitive := sensitiveQueryKeys[strings.ToLower(name)]; sensitive && hasValue {
			parts[i] = k + "=***"
		}
	}
	return path + "?" + strings.Join(parts, "&")
}

type MyBinder struct {
	echo.DefaultBinder
}

func (b *MyBinder) Bind(i interface{}, c echo.Context) (err error) {
	if err := b.BindPathParams(c, i); err != nil {
		return err
	}

	method := c.Request().Method
	if method == http.MethodGet || method == http.MethodDelete || method == http.MethodHead {
		if err = b.BindQueryParams(c, i); err != nil {
			return err
		}
		return nil
	}
	return b.BindBody(c, i)
}

// ClientIPExtractor returns the client address for c.RealIP() (login
// limits, chat rate limits, statistics, comments, logs). X-Forwarded-For
// is believed only as far as it was written by proxies in trusted (from
// TRUSTED_PROXY_CIDRS, plus loopback): walking from the right, the first
// address outside trusted is the client. A peer outside trusted is the
// client itself, whatever headers it sent. Private networks as such are
// not trusted: any pod or host in the VPC could otherwise claim to be
// anyone. The peer of a request that brought the right proxy mark is the
// front end and counts as trusted for this request (see checkProxyMark).
func ClientIPExtractor(trusted []netip.Prefix) echo.IPExtractor {
	opts := []echo.TrustOption{
		echo.TrustLoopback(true),
		echo.TrustLinkLocal(false),
		echo.TrustPrivateNet(false),
	}
	for _, p := range trusted {
		opts = append(opts, echo.TrustIPRange(prefixToIPNet(p)))
	}
	extract := echo.ExtractIPFromXFFHeader(opts...)
	return func(r *http.Request) string {
		if peer, ok := markedPeer(r); ok {
			return echo.ExtractIPFromXFFHeader(append(slices.Clone(opts), echo.TrustIPRange(prefixToIPNet(peer)))...)(r)
		}
		return extract(r)
	}
}

// warnMissingProxy logs (at most every 10 minutes) when a request that
// came through proxies (it carries X-Forwarded-For) resolves to a private
// address: a proxy in front of the api is then missing from
// TRUSTED_PROXY_CIDRS (for example the ALB got new addresses, or a Caddy
// site lacks its trusted proxies), or Caddy sends the proxy mark of another
// api process (proxy_mark=wrong), and every client behind it shares that
// one address for the login and chat limits. Not for requests that
// refuseFrontEndOnly refuses: visitors can cause them in a correct setup.
func warnMissingProxy(next echo.IPExtractor, logger *log.Logger) echo.IPExtractor {
	var last atomic.Int64
	return func(r *http.Request) string {
		ip := next(r)
		if len(r.Header.Values(echo.HeaderXForwardedFor)) == 0 || proxyMarkState(r) == proxyMarkFrontEndOnly {
			return ip
		}
		a, err := netip.ParseAddr(ip)
		if err != nil || (!a.IsPrivate() && !a.IsLoopback() && !a.IsLinkLocalUnicast()) {
			return ip
		}
		now := time.Now().Unix()
		if prev := last.Load(); now-prev >= 600 && last.CompareAndSwap(prev, now) {
			mark := proxyMarkState(r)
			advice := "add the proxy to TRUSTED_PROXY_CIDRS (or the ALB addresses to the knowledge base's trusted proxies for Caddy)"
			switch mark {
			case proxyMarkWrong:
				advice = "Caddy still has the configuration of another api process, restart the api if this goes on"
			case proxyMarkOff:
				advice = "if the peer is the front end, turn on PROXY_MARK_ENABLED (see deploy/ack/README.md 6 first); otherwise " + advice
			}
			logger.Warn("request came through a proxy but its client address is private: "+advice,
				log.String("client_ip", ip), log.String("peer", r.RemoteAddr), log.String("proxy_mark", mark),
				log.String("x_forwarded_for", strings.Join(r.Header.Values(echo.HeaderXForwardedFor), ", ")))
		}
		return ip
	}
}

func prefixToIPNet(p netip.Prefix) *net.IPNet {
	return &net.IPNet{IP: p.Addr().AsSlice(), Mask: net.CIDRMask(p.Bits(), p.Addr().BitLen())}
}
