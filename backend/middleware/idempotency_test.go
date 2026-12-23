package middleware

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/labstack/echo/v4"

	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
)

const (
	idemKey  = "0123456789abcdef-key-one"
	idemKey2 = "0123456789abcdef-key-two"
	guestA   = "guest-a-00000000-0000"
	guestB   = "guest-b-00000000-0000"
)

// idemEnv is POST /things behind a login and a permission check, like the
// real routes. handle answers the n-th execution.
type idemEnv struct {
	t      *testing.T
	m      *Idempotency
	e      *echo.Echo
	runs   atomic.Int64
	denied atomic.Bool // the permission check refuses
	handle func(c echo.Context, n int64) error
	// unchanged is asked by /things about what handle has passed to SetCreated
	unchanged Unchanged
	logs      *syncBuffer
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

func newIdemEnv(t *testing.T, change func(*idempotencyLimits)) *idemEnv {
	t.Helper()
	limits := defaultIdempotencyLimits
	if change != nil {
		change(&limits)
	}
	env := &idemEnv{t: t, logs: &syncBuffer{}}
	env.m = newIdempotency(&log.Logger{Logger: slog.New(slog.NewTextHandler(env.logs, nil))}, limits)
	env.handle = func(c echo.Context, n int64) error {
		return c.JSON(http.StatusOK, domain.PWResponse{Success: true, Data: fmt.Sprintf("secret-%d", n)})
	}
	env.e = echo.New()
	env.e.Logger.SetOutput(io.Discard)
	auth := func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			r := c.Request()
			if env.denied.Load() {
				return c.JSON(http.StatusForbidden, domain.PWResponse{Message: "no permission"})
			}
			if user := r.Header.Get("X-User"); user != "" {
				info := &domain.CtxAuthInfo{UserId: user}
				if token := r.Header.Get("X-Token"); token != "" {
					info.IsToken, info.KBId, info.Permission = true, "kb1", consts.UserKBPermissionDocManage
					info.TokenID = strings.TrimPrefix(token, "-")
				}
				c.SetRequest(r.WithContext(context.WithValue(r.Context(), domain.CtxAuthInfoKey, info)))
			}
			if r.Header.Get("X-Reader") != "" {
				c.Set("user_id", uint(len(r.Header.Get("X-Reader"))))
			}
			return next(c)
		}
	}
	h := func(c echo.Context) error { return env.handle(c, env.runs.Add(1)) }
	unchanged := func(c echo.Context, created string) (bool, error) { return env.unchanged(c, created) }
	env.e.POST("/things", h, auth, env.m.Once(unchanged))
	env.e.POST("/other", h, auth, env.m.Once(nil))
	env.e.POST("/documents", h, auth, env.m.OnceUpTo(200<<10, nil))
	return env
}

type idemReq struct {
	key, path, body, ctype string
	header                 map[string]string
	guest                  string
}

func (env *idemEnv) request(q idemReq) *http.Request {
	if q.path == "" {
		q.path = "/things"
	}
	if q.body == "" {
		q.body = `{"name":"a"}`
	}
	if q.ctype == "" {
		q.ctype = "application/json"
	}
	r := httptest.NewRequest(http.MethodPost, q.path, strings.NewReader(q.body))
	r.Header.Set("Content-Type", q.ctype)
	if q.key != "" {
		r.Header.Set("Idempotency-Key", q.key)
	}
	if q.header == nil && q.guest == "" {
		q.header = map[string]string{"X-User": "u1"}
	}
	for k, v := range q.header {
		r.Header.Set(k, v)
	}
	if q.guest != "" {
		r.AddCookie(&http.Cookie{Name: "x-pw-session-id", Value: q.guest})
	}
	return r
}

func (env *idemEnv) send(q idemReq) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	env.e.ServeHTTP(rec, env.request(q))
	return rec
}

func (env *idemEnv) wantRuns(n int64, what string) {
	env.t.Helper()
	if got := env.runs.Load(); got != n {
		env.t.Fatalf("%s: carried out %d times, want %d", what, got, n)
	}
}

func TestIdempotencyAnswersARepeatedRequestFromMemory(t *testing.T) {
	env := newIdemEnv(t, nil)
	first := env.send(idemReq{key: idemKey})
	again := env.send(idemReq{key: idemKey})
	env.wantRuns(1, "same key")
	if first.Code != 200 || again.Code != 200 || again.Body.String() != first.Body.String() ||
		again.Header().Get("Content-Type") != first.Header().Get("Content-Type") {
		t.Fatalf("first %d %s, again %d %s", first.Code, first.Body, again.Code, again.Body)
	}
	if first.Header().Get("Idempotency-Replayed") != "" || again.Header().Get("Idempotency-Replayed") != "true" {
		t.Fatal("only the second answer is marked")
	}
	for _, rec := range env.m.records {
		if rec.request != nil {
			t.Fatal("what was submitted is kept after the answer")
		}
	}
	// what is answered is neither logged nor is the key
	if logs := env.logs.String(); strings.Contains(logs, "secret") || strings.Contains(logs, idemKey) || !strings.Contains(logs, "/things") {
		t.Fatalf("logs: %s", logs)
	}
}

func TestIdempotencyWithoutKeyChangesNothing(t *testing.T) {
	env := newIdemEnv(t, nil)
	env.handle = func(c echo.Context, _ int64) error {
		if _, ok := c.Request().Context().Deadline(); ok {
			t.Error("the context was changed")
		}
		if _, ok := c.Response().Writer.(*httptest.ResponseRecorder); !ok {
			t.Error("the writer was changed")
		}
		return c.NoContent(http.StatusOK)
	}
	env.send(idemReq{})
	env.send(idemReq{})
	env.wantRuns(2, "no key")
	var none *Idempotency
	if err := none.Once(nil)(func(echo.Context) error { return nil })(env.e.NewContext(env.request(idemReq{}), httptest.NewRecorder())); err != nil {
		t.Fatal(err)
	}
}

// 30 at once: one is carried out, the others wait for its answer.
func TestIdempotencyConcurrentRequests(t *testing.T) {
	env := newIdemEnv(t, nil)
	env.handle = func(c echo.Context, n int64) error {
		time.Sleep(50 * time.Millisecond)
		return c.JSON(http.StatusOK, n)
	}
	var wg sync.WaitGroup
	bodies := make(chan string, 30)
	for range 30 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			bodies <- env.send(idemReq{key: idemKey}).Body.String()
		}()
	}
	wg.Wait()
	close(bodies)
	env.wantRuns(1, "30 at once")
	for b := range bodies {
		if strings.TrimSpace(b) != "1" {
			t.Fatalf("answer %q", b)
		}
	}
}

// Another caller, route, content or key is another request, and never gets
// the answer of this one.
func TestIdempotencyKeepsRequestsApart(t *testing.T) {
	env := newIdemEnv(t, nil)
	seen := map[string]string{}
	for name, q := range map[string]idemReq{
		"account":             {key: idemKey},
		"other account":       {key: idemKey, header: map[string]string{"X-User": "u2"}},
		"API token of u1":     {key: idemKey, header: map[string]string{"X-User": "u1", "X-Token": "t1"}},
		"other token of u1":   {key: idemKey, header: map[string]string{"X-User": "u1", "X-Token": "t2"}},
		"token named like u1": {key: idemKey, header: map[string]string{"X-User": "u2", "X-Token": "u1"}},
		"other key":           {key: idemKey2},
		"other content":       {key: idemKey, body: `{"name":"b"}`},
		"other route":         {key: idemKey, path: "/other"},
		"other query":         {key: idemKey, path: "/things?x=1"},
		"signed-in reader":    {key: idemKey, header: map[string]string{"X-KB-ID": "kb1", "X-Reader": "1"}},
		"other reader":        {key: idemKey, header: map[string]string{"X-KB-ID": "kb1", "X-Reader": "22"}},
		"reader of other KB":  {key: idemKey, header: map[string]string{"X-KB-ID": "kb2", "X-Reader": "1"}},
		"visitor":             {key: idemKey, guest: guestA, header: map[string]string{"X-KB-ID": "kb1"}},
		"other visitor":       {key: idemKey, guest: guestB, header: map[string]string{"X-KB-ID": "kb1"}},
		"visitor of other KB": {key: idemKey, guest: guestA, header: map[string]string{"X-KB-ID": "kb2"}},
	} {
		body := env.send(q).Body.String()
		if other, ok := seen[body]; ok {
			t.Fatalf("%s got the answer of %s", name, other)
		}
		seen[body] = name
		before := env.runs.Load()
		if env.send(q).Body.String() != body || env.runs.Load() != before {
			t.Fatalf("%s: repeating it was carried out again", name)
		}
	}
}

// A visitor without the browser id cannot be told from others.
func TestIdempotencyUnknownVisitorIsNotProtected(t *testing.T) {
	env := newIdemEnv(t, nil)
	q := idemReq{key: idemKey, header: map[string]string{"X-KB-ID": "kb1"}}
	env.send(q)
	env.send(q)
	q.guest = "short"
	env.send(q)
	env.wantRuns(3, "visitors that cannot be told apart")
	// nor a token without its id from other tokens of the account
	q = idemReq{key: idemKey, header: map[string]string{"X-User": "u1", "X-Token": "-"}}
	env.send(q)
	env.send(q)
	env.wantRuns(5, "a token that cannot be told apart")
}

func TestIdempotencyChecksPermissionFirst(t *testing.T) {
	env := newIdemEnv(t, nil)
	env.send(idemReq{key: idemKey})
	env.denied.Store(true)
	if rec := env.send(idemReq{key: idemKey}); rec.Code != http.StatusForbidden || strings.Contains(rec.Body.String(), "secret") {
		t.Fatalf("after the permission was taken away: %d %s", rec.Code, rec.Body)
	}
}

// Remembered are successes and definite refusals only.
func TestIdempotencyWhatIsRemembered(t *testing.T) {
	for name, tc := range map[string]struct {
		answer func(c echo.Context) error
		runs   int64
	}{
		"success": {func(c echo.Context) error { return c.JSON(200, domain.PWResponse{Success: true}) }, 1},
		"refusal": {func(c echo.Context) error { return c.JSON(200, domain.PWResponse{Message: "名称已存在"}) }, 1},
		"200 for an unexpected error": {func(c echo.Context) error {
			c.Set(CtxKeyUnexpectedError, true)
			return c.JSON(200, domain.PWResponse{Message: "failed"})
		}, 2},
		"refusal about this moment": {func(c echo.Context) error {
			DoNotRemember(c)
			return c.JSON(200, domain.PWResponse{Message: "验证码已过期"})
		}, 2},
		"500":            {func(c echo.Context) error { return c.JSON(500, domain.PWResponse{}) }, 2},
		"429":            {func(c echo.Context) error { return c.JSON(429, domain.PWResponse{}) }, 2},
		"returned error": {func(echo.Context) error { return errors.New("db down") }, 2},
	} {
		env := newIdemEnv(t, nil)
		env.handle = func(c echo.Context, _ int64) error { return tc.answer(c) }
		first := env.send(idemReq{key: idemKey})
		again := env.send(idemReq{key: idemKey})
		env.wantRuns(tc.runs, name)
		if first.Code != again.Code || first.Body.String() != again.Body.String() || first.Body.Len() == 0 {
			t.Errorf("%s: %d %s, then %d %s", name, first.Code, first.Body, again.Code, again.Body)
		}
	}
}

func TestIdempotencyPanic(t *testing.T) {
	env := newIdemEnv(t, nil)
	started := make(chan struct{})
	release := make(chan struct{})
	env.handle = func(c echo.Context, n int64) error {
		if n == 1 {
			close(started)
			<-release
			panic("boom")
		}
		return c.JSON(200, n)
	}
	panicked := make(chan any, 1)
	go func() {
		defer func() { panicked <- recover() }()
		env.send(idemReq{key: idemKey})
	}()
	<-started
	waiting := make(chan int, 1)
	go func() { waiting <- env.send(idemReq{key: idemKey}).Code }()
	time.Sleep(20 * time.Millisecond)
	close(release)
	if p := <-panicked; p != "boom" {
		t.Fatalf("panic %v", p)
	}
	// 500, or 200 if it only arrived after the panic
	if code := <-waiting; code != 500 && code != 200 {
		t.Fatalf("who waited got %d", code)
	}
	if rec := env.send(idemReq{key: idemKey}); rec.Code != 200 {
		t.Fatalf("after the panic: %d", rec.Code)
	}
}

// The client is gone before the answer (a real connection): the work is
// finished anyway, and asking again gets its result.
func TestIdempotencyClientGone(t *testing.T) {
	env := newIdemEnv(t, nil)
	canceled := make(chan struct{})
	env.handle = func(c echo.Context, n int64) error {
		<-canceled
		time.Sleep(30 * time.Millisecond)
		if err := c.Request().Context().Err(); err != nil {
			t.Errorf("canceled with the client: %v", err)
		}
		if domain.GetAuthInfoFromCtx(c.Request().Context()) == nil {
			t.Error("the login got lost")
		}
		return c.JSON(200, n)
	}
	srv := httptest.NewServer(env.e)
	defer srv.Close()
	do := func(ctx context.Context) (string, error) {
		r, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/things", strings.NewReader(`{"name":"a"}`))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Idempotency-Key", idemKey)
		r.Header.Set("X-User", "u1")
		res, err := srv.Client().Do(r)
		if err != nil {
			return "", err
		}
		defer func() { _ = res.Body.Close() }()
		b, err := io.ReadAll(res.Body)
		return strings.TrimSpace(string(b)), err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := do(ctx); err == nil {
		t.Fatal("the first request should have been cut off")
	}
	close(canceled)
	if got, err := do(context.Background()); err != nil || got != "1" {
		t.Fatalf("asked again: %q %v", got, err)
	}
	env.wantRuns(1, "cut off and asked again")
}

func TestIdempotencyWaitsOnlySoLong(t *testing.T) {
	env := newIdemEnv(t, func(l *idempotencyLimits) { l.wait = 20 * time.Millisecond })
	started, release := make(chan struct{}), make(chan struct{})
	env.handle = func(c echo.Context, n int64) error {
		close(started)
		<-release
		return c.JSON(200, n)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		env.send(idemReq{key: idemKey})
	}()
	<-started
	rec := env.send(idemReq{key: idemKey})
	if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Retry-After") == "" || !strings.Contains(rec.Body.String(), "还在处理") {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	close(release)
	<-done
	if rec := env.send(idemReq{key: idemKey}); rec.Code != 200 {
		t.Fatalf("once it is done: %d", rec.Code)
	}
	env.wantRuns(1, "waited too long")
}

func TestIdempotencyLimits(t *testing.T) {
	send := func(env *idemEnv, i int, guest bool) idemReq {
		q := idemReq{key: fmt.Sprintf("0123456789abcdef-%d", i)}
		if guest {
			q.guest, q.header = fmt.Sprintf("guest-%020d", i), map[string]string{"X-KB-ID": "kb1"}
		}
		env.send(q)
		return q
	}
	state := func(env *idemEnv) (records, answered, quotas, bytes int) {
		env.m.mu.Lock()
		defer env.m.mu.Unlock()
		return len(env.m.records), env.m.answered.Len(), len(env.m.byQuota), env.m.bytes
	}

	// visitors push out each other, never an administrator
	env := newIdemEnv(t, func(l *idempotencyLimits) { l.perGuests = 3 })
	admin := idemReq{key: idemKey}
	env.send(admin)
	var last idemReq
	for i := range 20 {
		last = send(env, i, true)
	}
	if n, answered, quotas, _ := state(env); n != 4 || answered != 4 || quotas != 2 {
		t.Fatalf("%d records, %d answered, %d quotas", n, answered, quotas)
	}
	before := env.runs.Load()
	env.send(admin)
	env.send(last)
	env.wantRuns(before, "the administrator and the latest visitor")

	// so do the tokens of an account, never the account itself
	env = newIdemEnv(t, func(l *idempotencyLimits) { l.perAccount = 3 })
	env.send(admin)
	for i := range 20 {
		last = idemReq{key: fmt.Sprintf("0123456789abcdef-%d", i), header: map[string]string{"X-User": "u1", "X-Token": fmt.Sprintf("t%d", i)}}
		env.send(last)
	}
	if n, answered, quotas, _ := state(env); n != 4 || answered != 4 || quotas != 2 {
		t.Fatalf("tokens: %d records, %d answered, %d quotas", n, answered, quotas)
	}
	before = env.runs.Load()
	env.send(admin)
	env.send(last)
	env.wantRuns(before, "the account and its latest token")

	// number and size altogether
	env = newIdemEnv(t, func(l *idempotencyLimits) { l.total = 5 })
	for i := range 20 {
		send(env, i, false)
	}
	if n, answered, _, _ := state(env); n != 5 || answered != 5 {
		t.Fatalf("%d records, %d answered", n, answered)
	}
	env = newIdemEnv(t, func(l *idempotencyLimits) { l.bytes = 250 })
	env.handle = func(c echo.Context, _ int64) error { return c.String(200, strings.Repeat("x", 100)) }
	for i := range 20 {
		send(env, i, false)
	}
	if n, _, _, size := state(env); n != 2 || size != 200 {
		t.Fatalf("%d records of %d bytes", n, size)
	}

	// time: gone without another request
	env = newIdemEnv(t, func(l *idempotencyLimits) { l.keep = 20 * time.Millisecond })
	send(env, 1, false)
	deadline := time.Now().Add(5 * time.Second)
	for {
		n, answered, quotas, size := state(env)
		if n == 0 && answered == 0 && quotas == 0 && size == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("still there: %d %d %d %d", n, answered, quotas, size)
		}
		time.Sleep(5 * time.Millisecond)
	}
	send(env, 1, false)
	env.wantRuns(2, "after it was forgotten")
}

// The captcha is solved anew for every click, everything else counts.
func TestIdempotencyIgnoresTheCaptcha(t *testing.T) {
	env := newIdemEnv(t, nil)
	env.handle = func(c echo.Context, _ int64) error {
		b, err := io.ReadAll(c.Request().Body)
		if err != nil || !strings.Contains(string(b), `"captcha_token":"one"`) {
			t.Errorf("the handler got %s %v", b, err)
		}
		return c.NoContent(200)
	}
	env.send(idemReq{key: idemKey, body: `{"content":"x","captcha_token":"one"}`})
	env.send(idemReq{key: idemKey, body: `{"content":"x","captcha_token":"two"}`})
	env.wantRuns(1, "another captcha")
	env.send(idemReq{key: idemKey, body: `{"content":"y","captcha_token":"one"}`})
	env.wantRuns(2, "another content")
}

// Bodies that are not compared are passed on as they came.
func TestIdempotencyUnprotectedBodies(t *testing.T) {
	env := newIdemEnv(t, func(l *idempotencyLimits) { l.body = 64 })
	var got string
	env.handle = func(c echo.Context, _ int64) error {
		b, err := io.ReadAll(c.Request().Body)
		got = string(b)
		if err != nil {
			t.Error(err)
		}
		return c.NoContent(200)
	}
	large := `{"content":"` + strings.Repeat("x", 100) + `"}`
	for range 2 {
		env.send(idemReq{key: idemKey, body: large})
	}
	env.wantRuns(2, "too large")
	if got != large {
		t.Fatalf("the handler got %q", got)
	}
	// without a length in front
	r := env.request(idemReq{key: idemKey, body: large})
	r.ContentLength = -1
	env.e.ServeHTTP(httptest.NewRecorder(), r)
	env.wantRuns(3, "too large, length unknown")
	if got != large {
		t.Fatalf("the handler got %q", got)
	}
	for range 2 {
		env.send(idemReq{key: idemKey, body: "a=1", ctype: "application/x-www-form-urlencoded"})
	}
	env.wantRuns(5, "not JSON")

	r = env.request(idemReq{key: idemKey})
	r.Body = io.NopCloser(io.MultiReader(strings.NewReader(`{"na`), brokenReader{}))
	rec := httptest.NewRecorder()
	env.e.ServeHTTP(rec, r)
	env.wantRuns(5, "not received completely")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("not received completely: %d", rec.Code)
	}
}

type brokenReader struct{}

func (brokenReader) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

func TestIdempotencyRefusesOddKeys(t *testing.T) {
	env := newIdemEnv(t, nil)
	for _, key := range []string{"short", strings.Repeat("a", 65), "0123456789abcdef key", "0123456789abcdef\u00e9"} {
		if rec := env.send(idemReq{key: key}); rec.Code != http.StatusBadRequest {
			t.Errorf("%q: %d", key, rec.Code)
		}
	}
	env.wantRuns(0, "odd keys")
}

// What was created may have been changed or removed before the request is
// repeated: then it is a new one.
func TestIdempotencyAfterChanges(t *testing.T) {
	env := newIdemEnv(t, nil)
	const body = `{"name":"a"}`
	readBody := func(c echo.Context) {
		if b, err := io.ReadAll(c.Request().Body); err != nil || string(b) != body {
			t.Errorf("body %q, %v", b, err)
		}
	}
	env.handle = func(c echo.Context, n int64) error {
		readBody(c)
		SetCreated(c, fmt.Sprintf("id-%d", n))
		return c.JSON(http.StatusOK, n)
	}
	var mu sync.Mutex
	changed := map[string]bool{}
	var failing error
	env.unchanged = func(c echo.Context, created string) (bool, error) {
		readBody(c)
		mu.Lock()
		defer mu.Unlock()
		return !changed[created], failing
	}
	change := func(id string, err error) {
		mu.Lock()
		defer mu.Unlock()
		changed[id], failing = true, err
	}
	send := func(want string) *httptest.ResponseRecorder {
		t.Helper()
		rec := env.send(idemReq{key: idemKey, body: body})
		if got := strings.TrimSpace(rec.Body.String()); got != want {
			t.Fatalf("answer %s, want %s", got, want)
		}
		return rec
	}
	send("1")
	send("1")
	change("id-1", nil)
	if rec := send("2"); rec.Header().Get("Idempotency-Replayed") != "" {
		t.Fatal("the new one is marked as an earlier answer")
	}
	send("2")
	env.wantRuns(2, "changed once")

	// not known: neither carried out nor forgotten
	change("other", errors.New("db down"))
	rec := env.send(idemReq{key: idemKey, body: body})
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "不会重复创建") || strings.Contains(rec.Body.String(), "db down") {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	change("other", nil)
	send("2")

	// several at once: one carries it out
	change("id-2", nil)
	var wg sync.WaitGroup
	for range 30 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if got := strings.TrimSpace(env.send(idemReq{key: idemKey, body: body}).Body.String()); got != "3" {
				t.Errorf("at once: %s", got)
			}
		}()
	}
	wg.Wait()
	env.wantRuns(3, "changed twice")

	// a refusal created nothing that could change
	env = newIdemEnv(t, nil)
	env.handle = func(c echo.Context, _ int64) error { return c.JSON(200, domain.PWResponse{Message: "名称已存在"}) }
	env.unchanged = func(echo.Context, string) (bool, error) {
		t.Error("asked about nothing")
		return false, nil
	}
	env.send(idemReq{key: idemKey})
	env.send(idemReq{key: idemKey})
	env.wantRuns(1, "refusal")
}

// What the first request did may be changed before all of it is done, e.g. a
// document that was just published is edited while the release is being made.
// Who asks again meanwhile must not be told that the edit was published.
func TestIdempotencyChangedWhileUnderWay(t *testing.T) {
	env := newIdemEnv(t, nil)
	const body = `{"name":"a"}`
	started, release := make(chan struct{}), make(chan struct{})
	env.handle = func(c echo.Context, n int64) error {
		if b, err := io.ReadAll(c.Request().Body); err != nil || string(b) != body {
			t.Errorf("run %d: body %q, %v", n, b, err)
		}
		if n == 1 {
			close(started)
			<-release
		}
		SetCreated(c, fmt.Sprintf("id-%d", n))
		return c.JSON(http.StatusOK, n)
	}
	var asked atomic.Int64
	env.unchanged = func(c echo.Context, created string) (bool, error) {
		asked.Add(1)
		if b, err := io.ReadAll(c.Request().Body); err != nil || string(b) != body {
			t.Errorf("asked about %s: body %q, %v", created, b, err)
		}
		return created != "id-1", nil
	}
	answers := make(chan string, 10)
	send := func() {
		rec := env.send(idemReq{key: idemKey, body: body})
		answers <- strings.TrimSpace(rec.Body.String()) + rec.Header().Get("Idempotency-Replayed")
	}
	go send()
	<-started
	for range 9 {
		go send()
	}
	time.Sleep(50 * time.Millisecond) // they wait now, or ask right afterwards
	close(release)
	count := map[string]int{}
	for range 10 {
		count[<-answers]++
	}
	// the first, one that is carried out anew, and those who get its answer
	if count["1"] != 1 || count["2"] != 1 || count["2true"] != 8 || asked.Load() == 0 {
		t.Fatalf("answers %v", count)
	}
	env.wantRuns(2, "changed while under way")
}

// However often it has to wait, a request is answered before nginx gives up.
func TestIdempotencyWaitsOnlySoLongAltogether(t *testing.T) {
	const wait = time.Second
	env := newIdemEnv(t, func(l *idempotencyLimits) { l.wait = wait })
	started, over := make(chan int64, 2), make(chan struct{})
	env.handle = func(c echo.Context, n int64) error {
		started <- n
		if n == 1 {
			time.Sleep(wait * 7 / 10)
		} else {
			<-over
		}
		SetCreated(c, fmt.Sprintf("id-%d", n))
		return c.JSON(http.StatusOK, n)
	}
	env.unchanged = func(_ echo.Context, created string) (bool, error) { return created != "id-1", nil }
	var wg sync.WaitGroup
	defer wg.Wait()
	defer close(over)
	send := func(codes chan int) {
		defer wg.Done()
		codes <- env.send(idemReq{key: idemKey}).Code
	}
	wg.Add(3)
	go send(make(chan int, 1))
	<-started
	begin, codes := time.Now(), make(chan int, 2)
	go send(codes) // both wait for the first; then one is
	go send(codes) // carried out, and the other waits for that one
	if code := <-codes; code != http.StatusServiceUnavailable {
		t.Fatalf("code %d", code)
	}
	if took := time.Since(begin); took < wait/2 || took > wait*3/2 {
		t.Fatalf("answered after %v, want about %v", took, wait)
	}
}

// Readers of the web app need no login: what is kept of their requests while
// they are handled is small.
func TestIdempotencyBodiesOfReaders(t *testing.T) {
	env := newIdemEnv(t, nil)
	large := `{"content":"` + strings.Repeat("x", 100<<10) + `"}`
	env.handle = func(c echo.Context, _ int64) error {
		if b, err := io.ReadAll(c.Request().Body); err != nil || string(b) != large {
			t.Errorf("the handler got %d bytes, %v", len(b), err)
		}
		return c.NoContent(200)
	}
	signedIn := map[string]string{"X-KB-ID": "kb1", "X-Reader": "1"}
	for _, q := range []idemReq{{guest: guestA}, {header: signedIn}} {
		q.key, q.body = idemKey, large
		before := env.runs.Load()
		env.send(q)
		env.send(q)
		env.wantRuns(before+2, "not protected")
	}
	before := env.runs.Load()
	env.send(idemReq{key: idemKey, body: large})
	env.send(idemReq{key: idemKey, body: large})
	env.wantRuns(before+1, "an account of the console")

	// a route that takes a whole document says how long it may be
	for _, q := range []idemReq{{guest: guestA}, {header: signedIn}} {
		q.key, q.body, q.path = idemKey, large, "/documents"
		before := env.runs.Load()
		env.send(q)
		env.send(q)
		env.wantRuns(before+1, "a document")
		q.key, q.body = idemKey2, `{"content":"`+strings.Repeat("x", 200<<10)+`"}`
		env.handle = func(c echo.Context, _ int64) error { return c.NoContent(200) }
		env.send(q)
		env.send(q)
		env.wantRuns(before+3, "a document that is too long")
		env.handle = func(c echo.Context, _ int64) error {
			if b, err := io.ReadAll(c.Request().Body); err != nil || string(b) != large {
				t.Errorf("the handler got %d bytes, %v", len(b), err)
			}
			return c.NoContent(200)
		}
	}
}

// Where nothing is compared before an earlier answer is given, neither the
// first request nor those who wait for it keep what was submitted.
func TestIdempotencyKeepsNoBodyNobodyNeeds(t *testing.T) {
	env := newIdemEnv(t, nil)
	env.unchanged = func(echo.Context, string) (bool, error) { return true, nil }
	for path, want := range map[string]bool{"/things": true, "/documents": false} {
		kept := false
		env.handle = func(c echo.Context, _ int64) error {
			env.m.mu.Lock()
			defer env.m.mu.Unlock()
			for _, rec := range env.m.records {
				kept = kept || rec.request != nil
			}
			return c.NoContent(200)
		}
		env.send(idemReq{key: idemKey, path: path})
		if kept != want {
			t.Errorf("%s: kept while under way %v, want %v", path, kept, want)
		}
	}
}

// The page may only promise that repeating is safe to those it is safe for.
func TestAdvertiseIdempotency(t *testing.T) {
	e := echo.New()
	e.Use(AdvertiseIdempotency)
	for _, path := range []string{"/share/v1/comment", "/share/pro/v1/document/feedback", "/api/v1/node", "/api/pro/v1/auth/group/create"} {
		e.POST(path, func(c echo.Context) error { return c.NoContent(200) })
	}
	for _, tc := range []struct{ path, session, want string }{
		{"/api/v1/node", "", "1"},
		{"/api/pro/v1/auth/group/create", "", "1"},
		{"/share/v1/comment", guestA, "1"},
		{"/share/pro/v1/document/feedback", guestA, "1"},
		{"/share/v1/comment", "", ""}, // cookies blocked, or embedded in another site
		{"/share/v1/comment", "short", ""},
		{"/share/pro/v1/document/feedback", "", ""},
	} {
		r := httptest.NewRequest(http.MethodPost, tc.path, nil)
		if tc.session != "" {
			r.AddCookie(&http.Cookie{Name: "x-pw-session-id", Value: tc.session})
		}
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, r)
		if got := rec.Header().Get("Idempotency-Supported"); got != tc.want {
			t.Errorf("%s with session %q: %q, want %q", tc.path, tc.session, got, tc.want)
		}
	}
}
