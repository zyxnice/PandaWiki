package v1

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	gocap "github.com/ackcoder/go-cap"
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

// fakeVerifier accepts the password "right". With a barrier set, every
// check waits for it, so concurrent requests are all in flight together.
type fakeVerifier struct {
	calls   atomic.Int64
	barrier chan struct{}
	err     error // returned instead of a result when set
	panics  bool
}

func (f *fakeVerifier) VerifyUserAndGenerateToken(_ context.Context, req v1.LoginReq) (string, error) {
	f.calls.Add(1)
	if f.panics {
		panic("verifier broke")
	}
	if f.barrier != nil {
		<-f.barrier
	}
	if f.err != nil {
		return "", f.err
	}
	if req.Password == "right" {
		return "token", nil
	}
	return "", domain.ErrInvalidCredentials
}

type loginEnv struct {
	t        *testing.T
	mr       *miniredis.Miniredis
	e        *echo.Echo
	h        *UserHandler
	verifier *fakeVerifier
	cfg      *config.Config
	captcha  *gatedStorage
}

// gatedStorage is the login captcha's token store. Tests mint valid
// tokens with validToken, and checks of tokens with the id "held" wait
// for the gate (and then fail).
type gatedStorage struct {
	*gocap.MemoryStorage
	gate chan struct{}
	held atomic.Int64
}

func (g *gatedStorage) GetToken(ctx context.Context, key string, isGetDel ...bool) (int64, bool) {
	if strings.HasPrefix(key, "held:") {
		g.held.Add(1)
		<-g.gate
	}
	return g.MemoryStorage.GetToken(ctx, key, isGetDel...)
}

var tokenSeq atomic.Int64

// validToken returns a token the login captcha accepts once (as if the
// challenge had been solved).
func (l *loginEnv) validToken() string {
	id, secret := fmt.Sprintf("id%d", tokenSeq.Add(1)), "solved"
	sum := sha256.Sum256([]byte(secret))
	_ = l.captcha.SetToken(context.Background(), id+":"+hex.EncodeToString(sum[:]), time.Now().Add(time.Minute).Unix())
	return id + ":" + secret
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
	store := &gatedStorage{MemoryStorage: gocap.NewMemoryStorage(), gate: make(chan struct{})}
	h := &UserHandler{
		BaseHandler:  handler.NewBaseHandler(e, logger, cfg, nil, nil, captcha.NewCaptcha()),
		logger:       logger,
		config:       cfg,
		rateLimiter:  ratelimit.NewRateLimiter(logger, c),
		verifier:     f,
		loginCaptcha: &captcha.Captcha{Cap: gocap.New(gocap.WithStorage(store))},
		verifySlots:  newVerifySlots(),
	}
	e.POST("/login", h.Login)
	return &loginEnv{t: t, mr: mr, e: e, h: h, verifier: f, cfg: cfg, captcha: store}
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
	if l.verifier.calls.Load() != 0 {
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
	calls := l.verifier.calls.Load()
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
	if l.verifier.calls.Load() != calls {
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
	if l.verifier.calls.Load() != 0 {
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

// M1: the attempt is counted before the password is checked, so a burst of
// requests without a captcha gets the free attempts only, not one check per
// request. The barrier keeps every admitted check in flight until all
// requests have been answered or admitted.
func TestLoginConcurrentRequestsCannotSkipCaptcha(t *testing.T) {
	cases := map[string]struct {
		account func(i int) string
		limit   int64
	}{
		"same account":                     {func(int) string { return "admin" }, ratelimit.AccountCaptchaThreshold},
		"same address, different accounts": {func(i int) string { return fmt.Sprintf("user%d", i) }, ratelimit.IPCaptchaAccounts},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			l := newLoginEnv(t)
			l.verifier.barrier = make(chan struct{})
			const n = 50
			var answered atomic.Int64
			var wg sync.WaitGroup
			for i := 0; i < n; i++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					l.login("198.51.100.77:1000", tc.account(i), "guess", "")
					answered.Add(1)
				}()
			}
			// wait until every request is either answered or inside the check
			deadline := time.Now().Add(3 * time.Second)
			for answered.Load()+l.verifier.calls.Load() < n && time.Now().Before(deadline) {
				time.Sleep(5 * time.Millisecond)
			}
			close(l.verifier.barrier)
			wg.Wait()
			if got := l.verifier.calls.Load(); got > tc.limit {
				t.Fatalf("%d of %d concurrent requests without a captcha had their password checked, want at most %d", got, n, tc.limit)
			}
		})
	}
}

// M1: a request refused for a missing captcha is taken back: refusals do
// not raise the counters (nobody gets "more locked" by retrying).
func TestLoginRefusedAttemptIsReleased(t *testing.T) {
	l := newLoginEnv(t)
	for i := 0; i < ratelimit.AccountCaptchaThreshold; i++ {
		l.login("203.0.113.5:1000", "admin", "guess", "")
	}
	before := l.counters("203.0.113.5")
	for i := 0; i < 20; i++ {
		if _, resp := l.login("203.0.113.5:1000", "admin", "guess", ""); resp.Code != domain.ErrCodeCaptchaRequired.Code {
			t.Fatalf("want captcha requirement, got %+v", resp)
		}
	}
	if after := l.counters("203.0.113.5"); after != before {
		t.Fatalf("refused attempts changed the counters: %v -> %v", before, after)
	}
}

// M1: a successful login takes its attempt back from the address and clears
// only its own account; a colleague's failures on that address remain.
func TestLoginSuccessReleasesAttempt(t *testing.T) {
	l := newLoginEnv(t)
	l.login("203.0.113.6:1000", "zhangsan", "guess", "")
	before := l.counters("203.0.113.6")
	if _, resp := l.login("203.0.113.6:1000", "admin", "right", ""); !resp.Success {
		t.Fatalf("login: %+v", resp)
	}
	if after := l.counters("203.0.113.6"); after != before {
		t.Fatalf("success left counters changed: %v -> %v", before, after)
	}
	for _, k := range l.mr.Keys() {
		if ttl := l.mr.TTL(k); ttl <= 0 {
			t.Fatalf("key %s has no expiry", k)
		}
	}
}

// A database error during the check is not reported as a wrong password,
// and the attempt stays counted (see the handler) with an expiry.
func TestLoginCheckErrorKeepsAttempt(t *testing.T) {
	l := newLoginEnv(t)
	l.verifier.err = errors.New("db down")
	if code, _ := l.login("203.0.113.7:1000", "admin", "right", ""); code != http.StatusServiceUnavailable {
		t.Fatalf("status %d, want 503", code)
	}
	if c := l.counters("203.0.113.7"); c[0] != "1" {
		t.Fatalf("attempt not counted: %v", c)
	}
}

// counters returns the address failure total and the number of accounts
// with failures from ip.
func (l *loginEnv) counters(ip string) [2]string {
	l.t.Helper()
	total := l.mr.HGet("login_try_ip:"+ip, "n")
	fields, _ := l.mr.HKeys("login_try_ip_accts:" + ip)
	accounts := 0
	for _, f := range fields {
		if strings.HasPrefix(f, "a:") {
			accounts++
		}
	}
	return [2]string{total, fmt.Sprint(accounts)}
}

// Waiting for a password check slot stops when the request is cancelled.
func TestVerifySlotWaitHonoursCancel(t *testing.T) {
	h := &UserHandler{verifySlots: make(chan struct{}, 1)}
	if err := h.acquireVerifySlot(context.Background()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- h.acquireVerifySlot(ctx) }()
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("got %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("still waiting after the request was cancelled")
	}
	h.releaseVerifySlot()
	if err := h.acquireVerifySlot(context.Background()); err != nil {
		t.Fatal("slot not returned")
	}
}

// A successful login clears the account while other requests on it are
// still in flight; when those finish they must not lower the new count:
// afterwards at most AccountCaptchaThreshold attempts without a captcha
// get their password checked.
func TestLoginInFlightAttemptsAfterSuccessfulLogin(t *testing.T) {
	l := newLoginEnv(t)
	for i := 0; i < ratelimit.AccountCaptchaThreshold; i++ {
		l.login(fmt.Sprintf("198.51.100.%d:1000", 100+i), "admin", "guess", "")
	}
	// requests with an invalid token, held while the token is checked
	const held = 10
	var wg sync.WaitGroup
	for i := 0; i < held; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			l.login(fmt.Sprintf("198.51.100.%d:1000", 120+i), "admin", "guess", "held:x")
		}()
	}
	deadline := time.Now().Add(3 * time.Second)
	for l.captcha.held.Load() < held && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if _, resp := l.login("203.0.113.60:1000", "admin", "right", l.validToken()); !resp.Success {
		t.Fatalf("administrator login: %+v", resp)
	}
	before := l.verifier.calls.Load()
	next := 140
	guess := func() {
		l.login(fmt.Sprintf("198.51.100.%d:1000", next), "admin", "guess", "")
		next++
	}
	for i := 0; i < ratelimit.AccountCaptchaThreshold; i++ {
		guess()
	}
	close(l.captcha.gate)
	wg.Wait()
	for i := 0; i < 20; i++ {
		guess()
	}
	if got := l.verifier.calls.Load() - before; got > ratelimit.AccountCaptchaThreshold {
		t.Fatalf("%d passwords checked without a captcha after the reset, want at most %d", got, ratelimit.AccountCaptchaThreshold)
	}
}

// 10 attempts in total from one address: with 9 failures (with captchas,
// on one account) already counted, a burst of requests without a captcha
// on different accounts gets one password check.
func TestLoginConcurrentAddressTotal(t *testing.T) {
	l := newLoginEnv(t)
	const ip = "198.51.100.88:1000"
	for i := 0; i < ratelimit.IPCaptchaFailures-1; i++ {
		l.login(ip, "zhangsan", "guess", l.validToken())
	}
	before := l.verifier.calls.Load()
	if before != ratelimit.IPCaptchaFailures-1 {
		t.Fatalf("%d of %d attempts with a captcha checked", before, ratelimit.IPCaptchaFailures-1)
	}
	l.verifier.barrier = make(chan struct{})
	const n = 50
	var answered atomic.Int64
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			l.login(ip, fmt.Sprintf("user%d", i), "guess", "")
			answered.Add(1)
		}()
	}
	deadline := time.Now().Add(3 * time.Second)
	for answered.Load()+l.verifier.calls.Load()-before < n && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	close(l.verifier.barrier)
	wg.Wait()
	if got := l.verifier.calls.Load() - before; got > 1 {
		t.Fatalf("%d of %d concurrent requests had their password checked, want at most 1", got, n)
	}
}

// A panic in the password check returns the check slot, and the attempt
// stays counted as a failure.
func TestLoginPanicReturnsSlot(t *testing.T) {
	l := newLoginEnv(t)
	l.verifier.panics = true
	func() {
		defer func() { _ = recover() }()
		l.login("203.0.113.8:1000", "admin", "guess", "")
	}()
	if n := len(l.h.verifySlots); n != 0 {
		t.Fatalf("%d check slots still taken after the panic", n)
	}
	if c := l.counters("203.0.113.8"); c[0] != "1" {
		t.Fatalf("attempt not counted after the panic: %v", c)
	}
}
