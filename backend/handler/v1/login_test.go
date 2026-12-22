package v1

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/go-playground/validator"
	"github.com/labstack/echo/v4"

	v1 "github.com/chaitin/panda-wiki/api/user/v1"
	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/handler"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/pkg/captcha"
	"github.com/chaitin/panda-wiki/pkg/ratelimit"
	"github.com/chaitin/panda-wiki/store/cache"
)

type structValidator struct{ v *validator.Validate }

func (s structValidator) Validate(i any) error { return s.v.Struct(i) }

type fakeVerifier struct{ calls int }

func (f *fakeVerifier) VerifyUserAndGenerateToken(_ context.Context, req v1.LoginReq) (string, error) {
	f.calls++
	if req.Password == "right" {
		return "token", nil
	}
	return "", errors.New("wrong password")
}

type loginEnv struct {
	t        *testing.T
	mr       *miniredis.Miniredis
	e        *echo.Echo
	verifier *fakeVerifier
	cfg      *config.Config
}

func newLoginEnv(t *testing.T) *loginEnv {
	mr := miniredis.RunT(t)
	cfg := &config.Config{Redis: config.RedisConfig{Addr: mr.Addr()}}
	c, err := cache.NewCache(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	logger := log.NewLogger(cfg)
	e := echo.New()
	e.IPExtractor = echo.ExtractIPDirect() // the peer address is the client here
	e.Validator = structValidator{validator.New()}
	f := &fakeVerifier{}
	h := &UserHandler{
		BaseHandler:  handler.NewBaseHandler(e, logger, cfg, nil, nil, captcha.NewCaptcha()),
		logger:       logger,
		config:       cfg,
		rateLimiter:  ratelimit.NewRateLimiter(logger, c),
		verifier:     f,
		loginCaptcha: captcha.NewLoginCaptcha(),
	}
	e.POST("/login", h.Login)
	return &loginEnv{t: t, mr: mr, e: e, verifier: f, cfg: cfg}
}

func (l *loginEnv) login(ip, account, password, captchaToken string) (int, domain.PWResponse) {
	l.t.Helper()
	body, _ := json.Marshal(v1.LoginReq{Account: account, Password: password, CaptchaToken: captchaToken})
	req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = ip
	rec := httptest.NewRecorder()
	l.e.ServeHTTP(rec, req)
	var resp domain.PWResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	return rec.Code, resp
}

// H3: without Redis the limits cannot be enforced, so logins are refused
// (503) instead of being let through unlimited.
func TestLoginRefusedWhenRedisIsDown(t *testing.T) {
	l := newLoginEnv(t)
	l.mr.Close()
	code, _ := l.login("203.0.113.9:1000", "admin", "guess", "")
	if code != http.StatusServiceUnavailable {
		t.Fatalf("status %d, want 503", code)
	}
	if l.verifier.calls != 0 {
		t.Fatal("password was checked without the limiter")
	}
}

// H3: failing on purpose from many addresses does not lock the account;
// it only makes further attempts need a captcha.
func TestLoginAccountFailuresRequireCaptchaNotLockout(t *testing.T) {
	l := newLoginEnv(t)
	for i := 0; i < 20; i++ {
		ip := "198.51.100." + string(rune('1'+i%9)) + ":1000"
		code, resp := l.login(ip, "admin", "guess", "")
		if code != http.StatusOK || resp.Success {
			t.Fatalf("attempt %d: %d %+v", i, code, resp)
		}
		if i == ratelimit.AccountCaptchaThreshold-1 && resp.Code != domain.ErrCodeCaptchaRequired.Code {
			t.Fatalf("failure %d should announce the captcha: %+v", i+1, resp)
		}
	}
	calls := l.verifier.calls
	// the real administrator, from their own address, right password:
	// asked for a captcha, not locked out
	_, resp := l.login("203.0.113.50:1000", "admin", "right", "")
	if resp.Success || resp.Code != domain.ErrCodeCaptchaRequired.Code {
		t.Fatalf("want captcha requirement, got %+v", resp)
	}
	if strings.Contains(resp.Message, "后重试") {
		t.Fatalf("account was locked: %+v", resp)
	}
	_, resp = l.login("203.0.113.50:1000", "admin", "right", "made-up-token")
	if resp.Success || resp.Code != domain.ErrCodeCaptchaRequired.Code {
		t.Fatalf("forged captcha token accepted: %+v", resp)
	}
	if l.verifier.calls != calls {
		t.Fatal("password checked without a captcha")
	}
	// other accounts are unaffected
	if _, resp := l.login("203.0.113.50:1000", "editor", "right", ""); !resp.Success {
		t.Fatalf("other account: %+v", resp)
	}
}

// N4: colleagues share one office egress address. Nothing is locked: one
// person failing again and again only puts a captcha on their own account
// (attempts without a solved captcha are not even counted), and the
// administrator on the same address logs in as usual.
func TestLoginSharedAddressNeverLocked(t *testing.T) {
	l := newLoginEnv(t)
	const office = "198.51.100.7:1000"
	for i := 0; i < 30; i++ {
		code, resp := l.login(office, "zhangsan", "guess", "")
		if code != http.StatusOK || strings.Contains(resp.Message, "后重试") {
			t.Fatalf("attempt %d locked: %d %+v", i+1, code, resp)
		}
	}
	if _, resp := l.login(office, "admin", "right", ""); !resp.Success {
		t.Fatalf("administrator on the same address: %+v", resp)
	}
	// the colleague: asked for the captcha, never told to wait
	if _, resp := l.login(office, "zhangsan", "right", ""); resp.Success || resp.Code != domain.ErrCodeCaptchaRequired.Code || strings.Contains(resp.Message, "后重试") {
		t.Fatalf("want a captcha requirement, got %+v", resp)
	}
}

// N4: two failures of a colleague do not bother anyone else on the same
// address; failures on several accounts (password spraying) do.
func TestLoginAddressCaptchaAfterSpraying(t *testing.T) {
	l := newLoginEnv(t)
	const office = "198.51.100.9:1000"
	l.login(office, "zhangsan", "guess", "")
	l.login(office, "zhangsan", "guess", "")
	if _, resp := l.login(office, "lisi", "right", ""); !resp.Success {
		t.Fatalf("a colleague's typos must not affect others: %+v", resp)
	}
	for i := 0; i < ratelimit.IPCaptchaAccounts; i++ {
		l.login(office, "user"+string(rune('a'+i)), "guess", "")
	}
	if _, resp := l.login(office, "wangwu", "right", ""); resp.Success || resp.Code != domain.ErrCodeCaptchaRequired.Code {
		t.Fatalf("spraying from the address should require the captcha: %+v", resp)
	}
}

// H3: the addresses of one IPv6 /64 count as one client.
func TestLoginIPv6CountsPer64(t *testing.T) {
	l := newLoginEnv(t)
	for i := 1; i <= ratelimit.IPCaptchaAccounts; i++ {
		// a different account and address each time
		l.login("[2001:db8:1:2::"+string(rune('0'+i))+"]:1000", "user"+string(rune('0'+i)), "guess", "")
	}
	_, resp := l.login("[2001:db8:1:2:ffff::99]:1000", "someone", "right", "")
	if resp.Success || resp.Code != domain.ErrCodeCaptchaRequired.Code {
		t.Fatalf("same /64 not counted as one client: %+v", resp)
	}
	if _, resp := l.login("[2001:db8:1:3::1]:1000", "someone", "right", ""); !resp.Success {
		t.Fatalf("other /64: %+v", resp)
	}
}

// N2: with ADMIN_PASSWORD_LOGIN=false the password is never checked.
func TestLoginPasswordLoginDisabled(t *testing.T) {
	l := newLoginEnv(t)
	l.cfg.Auth.PasswordLoginDisabled = true
	code, resp := l.login("203.0.113.9:1000", "admin", "right", "")
	if code != http.StatusForbidden || resp.Success {
		t.Fatalf("got %d %+v", code, resp)
	}
	if l.verifier.calls != 0 {
		t.Fatal("password checked although password login is off")
	}
}

// N2: the admin login captcha is much harder than the public one.
func TestLoginCaptchaIsHarder(t *testing.T) {
	ctx := context.Background()
	login, err := captcha.NewLoginCaptcha().CreateChallenge(ctx)
	if err != nil {
		t.Fatal(err)
	}
	public, err := captcha.NewCaptcha().CreateChallenge(ctx)
	if err != nil {
		t.Fatal(err)
	}
	work := func(c, d int) float64 { return float64(c) * math.Pow(16, float64(d)) }
	lw, pw := work(login.Challenge.C, login.Challenge.D), work(public.Challenge.C, public.Challenge.D)
	if lw < 50*pw || lw > 40e6 {
		t.Fatalf("login captcha work %.0f hashes (public %.0f): want >= 50x the public one and <= 40M", lw, pw)
	}
}
