package share

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/labstack/echo/v4"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/handler"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/pkg/captcha"
	"github.com/chaitin/panda-wiki/pkg/ratelimit"
	"github.com/chaitin/panda-wiki/store/cache"
)

// M4: every public endpoint that runs retrieval is rate limited per client
// address. A client already at its limit gets 429 before the handler runs.
func TestShareChatEndpointsAreRateLimited(t *testing.T) {
	mr := miniredis.RunT(t)
	cfg := &config.Config{Redis: config.RedisConfig{Addr: mr.Addr()}}
	cfg.HTTP.ShareChatPerMinute = 1
	c, err := cache.NewCache(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	logger := log.NewLogger(cfg)
	e := echo.New()
	e.IPExtractor = echo.ExtractIPDirect()
	NewShareChatHandler(e, handler.NewBaseHandler(e, logger, cfg, nil, nil, captcha.NewCaptcha()), logger, nil, nil, nil, nil, nil, c, cfg)
	used := ratelimit.NewChatLimiter(c, 1, logger)

	for i, path := range []string{"/message", "/search", "/completions", "/widget", "/widget/search"} {
		ip := "203.0.113." + string(rune('1'+i))
		used.Allow(context.Background(), ip) // the client's one request this minute
		req := httptest.NewRequest(http.MethodPost, "/share/v1/chat"+path, strings.NewReader("{}"))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = ip + ":1000"
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Code != http.StatusTooManyRequests {
			t.Errorf("%s: status %d, want 429", path, rec.Code)
		}
	}
}

func TestChatLimiter(t *testing.T) {
	mr := miniredis.RunT(t)
	cfg := &config.Config{Redis: config.RedisConfig{Addr: mr.Addr()}}
	c, err := cache.NewCache(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	l := ratelimit.NewChatLimiter(c, 3, log.NewLogger(cfg))
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if !l.Allow(ctx, "2001:db8:5:6::"+string(rune('1'+i))) {
			t.Fatalf("request %d refused", i+1)
		}
	}
	if l.Allow(ctx, "2001:db8:5:6:abcd::1") {
		t.Fatal("4th request of the same /64 allowed")
	}
	if !l.Allow(ctx, "198.51.100.7") {
		t.Fatal("other client refused")
	}
	mr.Close()
	if !l.Allow(ctx, "2001:db8:5:6::1") {
		t.Fatal("limiter outage must not refuse requests")
	}
}
