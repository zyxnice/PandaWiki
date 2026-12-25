package middleware

import (
	"bytes"
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/labstack/echo/v4"

	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
)

const (
	// HeaderIdempotencyKey names one submission of a form. A client that does
	// not learn the outcome (connection lost, gateway timeout) sends the same
	// request with the same key again.
	HeaderIdempotencyKey = "Idempotency-Key"
	// HeaderIdempotencyRetry: "1" says that this is another try of the
	// submission with that key, not the same once more, see IsRetry.
	HeaderIdempotencyRetry = "Idempotency-Retry"
	// HeaderIdempotencyReplayed marks an answer that was given before.
	HeaderIdempotencyReplayed = "Idempotency-Replayed"
	// HeaderIdempotencySupported is on every response to someone who can be
	// told from others, so that a web page only promises that repeating is
	// safe when this api keeps the promise (AdvertiseIdempotency).
	HeaderIdempotencySupported = "Idempotency-Supported"

	// CtxKeyUnexpectedError is set by BaseHandler.NewResponseWithError for an
	// error that is not a definite refusal (those pass a nil error): it is
	// answered with HTTP 200 as well, but must not be repeated from memory.
	CtxKeyUnexpectedError = "pw_unexpected_error"

	// ctxKeyCreated: see SetCreated
	ctxKeyCreated = "pw_created"

	// readerSessionCookie is the random id the web app gives each browser
	// (web/app/src/proxy.ts); page scripts cannot read it.
	readerSessionCookie = "x-pw-session-id"
)

// idempotencyLimits bound how long and how much Idempotency remembers.
type idempotencyLimits struct {
	// keep: how long an answer is remembered. Longer than the web pages reuse
	// a key (KEEP_KEY_MS in web/*/src/request/writeGuard.ts).
	keep time.Duration
	// wait: how long a repeated request waits for the first one; below the
	// 60 seconds after which nginx gives up.
	wait time.Duration
	// run: how long a request may go on after its client is gone
	run time.Duration
	// body: larger requests of console accounts are carried out without
	// protection, and those of readers of the web app above readerBody; the
	// web pages know (MAX_CHARS and MAX_READER_CHARS in writeGuard.ts).
	// Protection keeps the body in memory until the request is done, and
	// anyone may send one to the web app, whose protected routes take short
	// texts only, except for a contributed document (OnceUpTo).
	body, readerBody int64
	// answers remembered per console account (and as many for all of its API
	// tokens), for all readers of a knowledge base who have no account, and
	// altogether; bytes: their total size
	perAccount, perGuests, total, bytes int
}

var defaultIdempotencyLimits = idempotencyLimits{
	keep: time.Hour, wait: 45 * time.Second, run: 5 * time.Minute, body: 8 << 20, readerBody: 64 << 10,
	perAccount: 1000, perGuests: 500, total: 10000, bytes: 16 << 20,
}

// Idempotency carries out a request that is sent again with the same
// Idempotency-Key only once. The answers live in the memory of this process
// and nowhere else (some contain a secret that is shown only once): a restart
// forgets them, and a second replica would not know them (the api runs as one
// replica, deploy/ack/README.md 9). See docs/adr/ADR-0001-idempotency-key.md.
type Idempotency struct {
	logger *log.Logger
	limits idempotencyLimits

	mu      sync.Mutex
	records map[[sha256.Size]byte]*idempotencyRecord // under way and answered
	// answered records, oldest first: all, and by who shares a quota
	answered *list.List
	byQuota  map[string]*list.List
	bytes    int
}

// idempotencyRecord is one request. done is closed once it has its answer;
// the answer does not change afterwards.
type idempotencyRecord struct {
	id    [sha256.Size]byte
	quota string
	done  chan struct{}
	// what was submitted, while under way: those who wait for the answer
	// share it instead of keeping their own, up to limits.body each; nil
	// where nobody needs it again (no Unchanged)
	request []byte

	status      int
	contentType string
	body        []byte
	created     string // see SetCreated

	inAll, inQuota *list.Element // nil while under way
	expiry         *time.Timer
}

func NewIdempotency(logger *log.Logger) *Idempotency {
	return newIdempotency(logger, defaultIdempotencyLimits)
}

func newIdempotency(logger *log.Logger, limits idempotencyLimits) *Idempotency {
	return &Idempotency{
		logger:   logger.WithModule("middleware.idempotency"),
		limits:   limits,
		records:  map[[sha256.Size]byte]*idempotencyRecord{},
		answered: list.New(),
		byQuota:  map[string]*list.List{},
	}
}

var idempotencyKeyRe = regexp.MustCompile(`^[A-Za-z0-9_-]{16,64}$`)

// Unchanged tells whether what an earlier request created (SetCreated) is
// still there as that request asked for, and the caller could still ask for
// it, as far as the handler itself checks that. c is the repeated request,
// with the same body.
type Unchanged func(c echo.Context, created string) (bool, error)

// SetCreated is called by the handler of a protected route once it has
// created something: created is what Unchanged finds it by, e.g. its id.
func SetCreated(c echo.Context, created string) { c.Set(ctxKeyCreated, created) }

// DoNotRemember is called by the handler of a protected route before a
// refusal that is about this moment, not about what was submitted (too many
// requests, a captcha that has expired): the next try is decided anew
// instead of being refused from memory.
func DoNotRemember(c echo.Context) { c.Set(CtxKeyUnexpectedError, true) }

// IsRetry tells whether the caller says that c is another try of what was
// submitted before: a button "try again" for just that one, with a key of its
// own. An Unchanged of a route that knows it then only looks whether what was
// created is still there: the user was promised that there will be no second
// one, whatever they or others have done with the first since.
func IsRetry(c echo.Context) bool { return c.Request().Header.Get(HeaderIdempotencyRetry) == "1" }

// Once protects a route that creates something. It must be the LAST
// middleware of the route, i.e. run after the login and permission checks: an
// earlier answer is only given to someone who may still make the request
// (server/http/idempotency_routes_test.go checks that). Requests without a
// key are passed on untouched.
//
// The page keeps the key of a lost answer for a while. If what was created
// has been worked on or removed meanwhile, the user knows of it, and the same
// submission is a new one: answering "created" from memory would hide that
// nothing was created or published this time. So unchanged is asked before an
// earlier answer is given, also when the first request was still under way
// (what it did first may be changed before it is done); nil for what the
// caller cannot change afterwards.
func (m *Idempotency) Once(unchanged Unchanged) echo.MiddlewareFunc {
	return m.OnceUpTo(0, unchanged)
}

// OnceUpTo is Once for a route on which readers of the web app submit a whole
// document: their requests are protected up to readerBody bytes, 0 for the
// usual limit. The handler refuses longer ones: they are carried out
// unprotected.
func (m *Idempotency) OnceUpTo(readerBody int64, unchanged Unchanged) echo.MiddlewareFunc {
	// a method value: the same function on every route, see the test above
	return onceRoute{m, unchanged, readerBody}.handle
}

type onceRoute struct {
	m          *Idempotency
	unchanged  Unchanged
	readerBody int64 // see OnceUpTo
}

func (o onceRoute) handle(next echo.HandlerFunc) echo.HandlerFunc {
	m := o.m
	return func(c echo.Context) error {
		key := c.Request().Header.Get(HeaderIdempotencyKey)
		if key == "" || m == nil {
			return next(c)
		}
		if !idempotencyKeyRe.MatchString(key) {
			return c.JSON(http.StatusBadRequest, domain.PWResponse{Message: HeaderIdempotencyKey + " 格式不正确"})
		}
		who, quota := idempotencyCaller(c)
		if who == "" {
			return next(c)
		}
		limit := m.limits.body
		if domain.GetAuthInfoFromCtx(c.Request().Context()) == nil {
			limit = m.limits.readerBody
			if o.readerBody > 0 {
				limit = o.readerBody
			}
		}
		body, ok, err := idempotencyBody(c.Request(), limit)
		if err != nil {
			// not received completely, so nothing was carried out
			return c.JSON(http.StatusBadRequest, domain.PWResponse{Message: "请求没有传完，请重试"})
		}
		if !ok {
			return next(c)
		}

		r := c.Request()
		id := idempotencyID(withoutCaptcha(body), who, key, r.Method, r.URL.Path, r.URL.RawQuery)
		// altogether, however many requests it waits for
		wait := time.NewTimer(m.limits.wait)
		defer wait.Stop()
		for {
			m.mu.Lock()
			rec, again := m.records[id]
			if !again {
				rec = &idempotencyRecord{id: id, quota: quota, done: make(chan struct{})}
				if o.unchanged != nil {
					rec.request = body
				}
				m.records[id] = rec
			}
			shared := rec.request
			m.mu.Unlock()
			if !again {
				return m.run(c, rec, next)
			}

			if o.unchanged == nil {
				body = nil // not needed again: the answer is the first one's
			} else if bytes.Equal(shared, body) { // not with another captcha
				body = shared
			}
			r.Body = http.NoBody // see idempotencyRecord.request
			select {
			case <-rec.done:
			case <-r.Context().Done():
				return c.NoContent(http.StatusRequestTimeout) // nobody is listening
			case <-wait.C:
				// 5xx: still not known, so the page keeps its key
				c.Response().Header().Set(echo.HeaderRetryAfter, "5")
				return c.JSON(http.StatusServiceUnavailable, domain.PWResponse{Message: "上一次提交还在处理，请稍后再点一次，不会重复创建"})
			}
			if o.unchanged == nil || rec.created == "" {
				return m.repeat(c, rec)
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
			unchanged, err := o.unchanged(c, rec.created)
			if err != nil {
				m.logger.Error("cannot tell whether what a repeated request created has changed",
					log.String("route", c.Path()), log.Error(err))
				// 5xx: the page keeps its key
				return c.JSON(http.StatusServiceUnavailable, domain.PWResponse{Message: "暂时查不到上一次提交的结果，请稍后再点一次，不会重复创建"})
			}
			if unchanged {
				return m.repeat(c, rec)
			}
			// of several at once, the first carries it out, the others wait
			m.logger.Info("repeated request is a new one: what it created before has changed", log.String("route", c.Path()))
			m.mu.Lock()
			m.forget(rec)
			m.mu.Unlock()
			r.Body = io.NopCloser(bytes.NewReader(body)) // read by unchanged
		}
	}
}

// AdvertiseIdempotency adds HeaderIdempotencySupported to the responses of
// the console, whose protected routes all need a login, and to those for
// readers whose browser sends its id. Without it (cookies are blocked, or the
// site is embedded in another one) nothing is protected, see
// idempotencyCaller.
func AdvertiseIdempotency(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		if !strings.HasPrefix(c.Request().URL.Path, "/share/") || readerSession(c) != "" {
			c.Response().Header().Set(HeaderIdempotencySupported, "1")
		}
		return next(c)
	}
}

// run carries the request out and remembers the answer.
func (m *Idempotency) run(c echo.Context, rec *idempotencyRecord, next echo.HandlerFunc) (err error) {
	// to the end even when the client is gone: stopping half way would leave
	// neither the result nor an answer for the next attempt
	ctx, cancel := context.WithTimeout(context.WithoutCancel(c.Request().Context()), m.limits.run)
	defer cancel()
	c.SetRequest(c.Request().WithContext(ctx))

	res := c.Response()
	client := res.Writer
	out := &answerRecorder{ResponseWriter: client, status: http.StatusOK}
	res.Writer = out
	answered := false
	defer func() {
		res.Writer = client
		if !answered { // panic: let go those who wait, and go on with it
			m.answer(rec, http.StatusInternalServerError, echo.MIMEApplicationJSON, []byte(`{"success":false,"message":"Internal Server Error"}`), false)
		}
	}()

	if err = next(c); err != nil {
		c.Error(err) // writes the answer; echo does not write it again
	}
	// 200: a success, or a refusal by the business rules. Everything else is
	// not repeated from memory but decided anew.
	keep := err == nil && out.status == http.StatusOK && c.Get(CtxKeyUnexpectedError) == nil
	rec.created, _ = c.Get(ctxKeyCreated).(string)
	m.answer(rec, out.status, client.Header().Get(echo.HeaderContentType), out.body.Bytes(), keep)
	answered = true

	// after it is remembered: the client may be gone
	client.WriteHeader(out.status)
	_, _ = client.Write(out.body.Bytes())
	return err
}

// repeat answers a request that was sent before like the first one.
func (m *Idempotency) repeat(c echo.Context, rec *idempotencyRecord) error {
	// neither the key nor the content: both may lead to a secret
	m.logger.Info("repeated request answered from memory",
		log.String("method", c.Request().Method), log.String("route", c.Path()), log.Int("status", rec.status))
	c.Response().Header().Set(HeaderIdempotencyReplayed, "true")
	return c.Blob(rec.status, rec.contentType, rec.body)
}

// answer gives rec its answer and lets go those who wait for it. Without keep
// it is for them only: the next request is carried out.
func (m *Idempotency) answer(rec *idempotencyRecord, status int, contentType string, body []byte, keep bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec.status, rec.contentType, rec.body, rec.request = status, contentType, body, nil
	close(rec.done)
	if !keep {
		delete(m.records, rec.id)
		return
	}
	own := m.byQuota[rec.quota]
	if own == nil {
		own = list.New()
		m.byQuota[rec.quota] = own
	}
	rec.inAll, rec.inQuota = m.answered.PushBack(rec), own.PushBack(rec)
	m.bytes += rec.size()
	rec.expiry = time.AfterFunc(m.limits.keep, func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.forget(rec)
	})

	// one account, or the readers of one site, first lose their own answers
	perQuota := m.limits.perAccount
	if strings.HasPrefix(rec.quota, guestsQuota) {
		perQuota = m.limits.perGuests
	}
	for own.Len() > perQuota {
		m.forget(own.Front().Value.(*idempotencyRecord))
	}
	for m.answered.Len() > m.limits.total || m.bytes > m.limits.bytes {
		m.forget(m.answered.Front().Value.(*idempotencyRecord))
	}
}

func (rec *idempotencyRecord) size() int { return len(rec.body) + len(rec.created) }

// forget removes an answered record, if it is still there; m.mu is held.
func (m *Idempotency) forget(rec *idempotencyRecord) {
	if m.records[rec.id] != rec {
		return
	}
	delete(m.records, rec.id)
	rec.expiry.Stop()
	m.answered.Remove(rec.inAll)
	own := m.byQuota[rec.quota]
	own.Remove(rec.inQuota)
	if own.Len() == 0 {
		delete(m.byQuota, rec.quota)
	}
	m.bytes -= rec.size()
}

const guestsQuota = "guests:"

// idempotencyCaller names who sent the request, as the checks in front found
// out, and whose quota the answer counts against. who is "" for a visitor who
// cannot be told from others; such requests are not protected.
func idempotencyCaller(c echo.Context) (who, quota string) {
	if a := domain.GetAuthInfoFromCtx(c.Request().Context()); a != nil {
		if a.UserId == "" || a.IsToken && a.TokenID == "" {
			return "", ""
		}
		if a.IsToken {
			// each token is a program of its own, apart from its creator and
			// from their other tokens; those share the quota
			return "token:" + a.TokenID, "tokens:" + a.UserId
		}
		who = "user:" + a.UserId // not the session: signing in again keeps it
		return who, who
	}
	kbID := c.Request().Header.Get("X-KB-ID")
	if id := domain.GetAuthID(c); id != 0 {
		who = fmt.Sprintf("reader:%s:%d", kbID, id)
		return who, who
	}
	// not signed in, or by the password everyone shares: the browser. The
	// address would mix up everyone behind the same one.
	if session := readerSession(c); session != "" {
		return "guest:" + kbID + ":" + session, guestsQuota + kbID
	}
	return "", ""
}

// readerSession is the id of the reader's browser, "" without a usable one.
func readerSession(c echo.Context) string {
	if ck, err := c.Cookie(readerSessionCookie); err == nil && len(ck.Value) >= 16 {
		return ck.Value
	}
	return ""
}

// idempotencyBody reads what is submitted and puts it back for the handler.
// ok is false for anything but JSON (file uploads, streams) and for bodies
// over limit.
func idempotencyBody(r *http.Request, limit int64) (body []byte, ok bool, err error) {
	ct, _, _ := mime.ParseMediaType(r.Header.Get(echo.HeaderContentType))
	if ct != echo.MIMEApplicationJSON || r.ContentLength > limit {
		return nil, false, nil
	}
	read, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil {
		return nil, false, err
	}
	r.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(read), r.Body), r.Body}
	if int64(len(read)) > limit {
		return nil, false, nil
	}
	return read, true, nil
}

// withoutCaptcha drops the captcha answer from what is compared: the page
// solves a new one for every click. A repeated request does not reach the
// handler, so it needs no valid captcha either.
func withoutCaptcha(body []byte) []byte {
	const field = "captcha_token"
	if !bytes.Contains(body, []byte(`"`+field+`"`)) {
		return body
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(body, &fields) != nil {
		return body
	}
	delete(fields, field)
	rest, err := json.Marshal(fields) // in a fixed order
	if err != nil {
		return body
	}
	return rest
}

// idempotencyID identifies a submission: the same key with anything else
// different (another caller, route or content) is another submission.
func idempotencyID(body []byte, parts ...string) (id [sha256.Size]byte) {
	h := sha256.New()
	for _, p := range parts {
		var n [8]byte
		binary.BigEndian.PutUint64(n[:], uint64(len(p)))
		h.Write(n[:])
		h.Write([]byte(p))
	}
	h.Write(body) // the last one needs no length; it may be large, so no copy
	h.Sum(id[:0])
	return id
}

// answerRecorder keeps an answer until it is remembered. Headers go to the
// client's writer directly; nothing is sent before run does.
type answerRecorder struct {
	http.ResponseWriter
	status int
	body   bytes.Buffer
}

func (r *answerRecorder) WriteHeader(status int)      { r.status = status }
func (r *answerRecorder) Write(b []byte) (int, error) { return r.body.Write(b) }
func (r *answerRecorder) Flush()                      {} // no streams here
