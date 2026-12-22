package http

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/labstack/echo/v4"

	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/pkg/ratelimit"
	"github.com/chaitin/panda-wiki/store/cache"
	"github.com/chaitin/panda-wiki/store/cache/cachetest"
)

// The admin login handler counts failures by c.RealIP(); this drives the
// same limiter through an echo instance with ClientIPExtractor, the way the
// admin console reaches the api (ALB -> NodePort -> nginx -> api). Forged
// X-Forwarded-For entries do not escape the address-wide captcha.
func TestLoginCaptchaUsesRealClientIP(t *testing.T) {
	srv := cachetest.Start(t)
	cfg := srv.Config("", "", 0, "pandawiki:")
	rdb, err := cache.NewCache(cfg)
	if err != nil {
		t.Fatal(err)
	}
	limiter := ratelimit.NewRateLimiter(log.NewLogger(cfg), rdb)

	e := echo.New()
	e.IPExtractor = ClientIPExtractor(testTrusted)
	e.POST("/login", func(c echo.Context) error {
		ip := c.RealIP()
		account := c.QueryParam("account")
		attempt, err := limiter.Reserve(c.Request().Context(), ip, account)
		if err != nil {
			return err
		}
		if attempt.NeedsCaptcha() {
			_ = attempt.Release(c.Request().Context())
			return c.String(http.StatusTooManyRequests, "captcha")
		}
		// wrong password every time: the attempt stays counted
		return c.String(http.StatusUnauthorized, "wrong")
	})
	attempt := func(forged, client, account string) int {
		req := httptest.NewRequest(http.MethodPost, "/login?account="+account, nil)
		req.RemoteAddr = "10.244.1.7:5000" // admin nginx pod
		req.Header.Set("X-Forwarded-For", forged+", "+client+", 172.16.3.4")
		req.Header.Set("X-Real-IP", forged)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		return rec.Code
	}
	// spraying accounts with a different forged address on every try
	for i := 0; i < ratelimit.IPCaptchaAccounts; i++ {
		if code := attempt("1.2.3."+string(rune('0'+i)), "203.0.113.9", "user"+string(rune('a'+i))); code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: %d", i+1, code)
		}
	}
	if code := attempt("5.6.7.8", "203.0.113.9", "admin"); code != http.StatusTooManyRequests {
		t.Fatalf("next attempt from the same client should need the captcha, got %d", code)
	}
	// another real client is not affected
	if code := attempt("5.6.7.8", "198.51.100.1", "admin"); code != http.StatusUnauthorized {
		t.Fatalf("other client: %d", code)
	}
}
