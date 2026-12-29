package pg

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
)

// StartCaddySync pushes every knowledge base's site to Caddy. Only the api
// process calls it, before it accepts requests: the configuration carries
// the proxy mark of the process that pushed it, so a push by the consumer or
// the migration would replace the api's mark by one the api does not know.
//
// When Caddy cannot be reached (its container is restarting too) it is tried
// again every retry until it works: Caddy comes back with the configuration
// it saved, that is with the mark of the previous api process. A
// configuration Caddy refuses is not sent again.
func (r *KnowledgeBaseRepository) StartCaddySync(ctx context.Context, retry time.Duration) {
	sync := func() error {
		kbList, err := r.GetKnowledgeBaseList(ctx)
		if err != nil {
			return err
		}
		return r.SyncKBAccessSettingsToCaddy(ctx, kbList)
	}
	err := sync()
	if err == nil {
		return
	}
	r.logger.Error("failed to sync kb access settings to caddy", "error", err)
	if errors.Is(err, domain.ErrSyncCaddyConfigFailed) {
		return
	}
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(retry):
			}
			switch err := sync(); {
			case err == nil:
				r.logger.Info("kb access settings synced to caddy")
				return
			case errors.Is(err, domain.ErrSyncCaddyConfigFailed):
				return // logged by the sync
			}
		}
	}()
}

// proxyMarkPaths are the requests that the front end passes on to the api
// with the visitor's headers: /share/* and the pages whose views it reports
// (web/app/src/proxy.ts), at the root or below a base path of one segment.
// Only these carry the mark. Others must not: the official front end hands
// /monitoring, also spelled /_next/data/<build>/monitoring.json, over to a
// Sentry host that the visitor chooses, with all headers. So this lists what
// needs the mark, not what must not have it.
//
// Next.js finds these paths in more spellings than Caddy, such as
// /_next/data/x%2Fy/share/v1/comment.json, /share/../_next/data/... or
// /auth/login.rsc. They are not listed: no page uses them, and the api refuses
// what comes through them (frontEndOnlyHeaders).
//
// The path as sent and the decoded one have to match, and what is left
// without the base path of the knowledge base has to be one of proxyMarkPages
// (proxyMarkMatcher).
const (
	proxyMarkPaths = `(?is)^(/[^/]+)?` + markedPages
	proxyMarkPages = `(?is)^` + markedPages
	markedPages    = `/(share/.+|welcome|auth/login|(node|chat)(/.*)?)/?$`
)

// ambiguousPath finds what makes Caddy and the front end disagree about a
// path as sent: encoded dots, slashes and backslashes, backslashes, "//",
// and the segments "." and "..".
const ambiguousPath = `(?i)%2e|%2f|%5c|\\|//|/\.\.?(/|$)`

// sentryPath finds the path that the official front end hands over to Sentry
// below another one. While an administrator changes the base path, Caddy and
// the front end know different ones for a moment, and /chat/monitoring can be
// either a page or /monitoring below /chat. No page has that name.
const sentryPath = `(?i)/monitoring([./]|$)`

// proxyMarkMatcher matches the requests that get the mark, for a knowledge
// base with this base_url.
//
// Caddy's path matchers first decode the path and then resolve "//", "." and
// "..", the front end resolves them in the path as sent:
// /node/a%2Fb/../../monitoring is /node/monitoring to Caddy, but /monitoring
// to the front end. So the path as sent has to be one of proxyMarkPaths as
// well, and must not contain anything ambiguous. Browsers never send such a
// path for a page; it is served like the paths that need no mark.
//
// The front end then takes the base path off and goes by the rest
// (stripBasePath in web/app/src/proxy.ts): below the base path /chat,
// /chat/monitoring is not a page but /monitoring. So the rest has to be one of
// proxyMarkPages. {http.request.uri} is what Caddy sends to the front end: the
// path as sent, or encoded if the client did not do that.
//
// These paths are only safe to read in an expression: vars_regexp would first
// replace {placeholders} that the visitor put into them.
func proxyMarkMatcher(baseURL string) map[string]any {
	page := "uri"
	if base := frontEndBasePath(baseURL); base != "" {
		page = fmt.Sprintf(`(uri == %q ? "/" : uri.startsWith(%q) ? uri.substring(%d) : uri)`, base, base+"/", len(base))
	}
	return map[string]any{
		"path_regexp": map[string]any{"pattern": proxyMarkPaths},
		"expression": "cel.bind(sent, {http.request.orig_uri}.split('?', 2)[0], " +
			"cel.bind(uri, {http.request.uri}.split('?', 2)[0], " +
			"cel.bind(page, " + page + ", " +
			"sent.matches(r'" + proxyMarkPaths + "') && !sent.matches(r'" + ambiguousPath + "') && " +
			"page.matches(r'" + proxyMarkPages + "') && !page.matches(r'" + sentryPath + "'))))",
	}
}

// frontEndBasePath is the base path that the front end reads from the base_url
// of a knowledge base, as in web/app/src/utils/getBasePath.ts; "" if there is
// none, or none that a request can have.
func frontEndBasePath(baseURL string) string {
	base := "/" + strings.TrimPrefix(baseURL, "/") // not a URL: taken as the path
	if u, err := url.Parse(strings.TrimSpace(baseURL)); err == nil && u.IsAbs() {
		if base = u.RawPath; base == "" { // the default encoding is as written
			base = u.EscapedPath()
		}
		base = encodedInPath.ReplaceAllStringFunc(strings.TrimSuffix(base, "/"), url.PathEscape)
	}
	if !requestPath.MatchString(base) {
		return ""
	}
	return base
}

var (
	// what URL() of JavaScript encodes in a path
	encodedInPath = regexp.MustCompile("[^!-~]|[\"<>`{}]")
	// The paths that Caddy passes on as they are, without empty segments. They
	// mean nothing else in a string of an expression.
	requestPath = regexp.MustCompile(`^(/[][\w.~!$&'()*+,;=:@%-]+)+$`)
)

// proxyMarkHeaders are the header changes of a Caddy reverse_proxy handler
// for consts.HeaderProxyMark: set to mark for proxyMarkMatcher, removed ("")
// on every route to the api or the file store. Either way a value sent by
// the client does not get through. It belongs to reverse_proxy, not to a
// headers handler in front of it: reverse_proxy first drops every header the
// client names in Connection.
func proxyMarkHeaders(mark string) map[string]any {
	if mark == "" {
		return map[string]any{"request": map[string]any{"delete": []string{consts.HeaderProxyMark}}}
	}
	return map[string]any{"request": map[string]any{"set": map[string][]string{consts.HeaderProxyMark: {mark}}}}
}

// frontEndOnlyHeaders are the same for the requests to the front end that
// proxyMarkMatcher does not match. A request that the front end passes on to
// the api nevertheless would look as if the front end itself had sent it:
// with this the api can tell and refuses it. Without marks (mark is "")
// every request looks like that and there is nothing to refuse.
func frontEndOnlyHeaders(mark string) map[string]any {
	if mark != "" {
		mark = consts.ProxyMarkFrontEndOnly
	}
	return proxyMarkHeaders(mark)
}

// hideProxyMark masks the mark in an answer of Caddy that goes to the log.
func (r *KnowledgeBaseRepository) hideProxyMark(s string) string {
	if r.config.HTTP.ProxyMark == "" {
		return s
	}
	return strings.ReplaceAll(s, r.config.HTTP.ProxyMark, "***")
}

// caddyLogging keeps the proxy mark and the share link token out of Caddy's
// log, which contains the headers of the proxied request when the upstream
// cannot be reached (a restart, a release) or a client goes away in the
// middle of a response. The share link session is a cookie: Caddy logs
// every Cookie header as REDACTED already (no log_credentials here).
// Everything else is as without this section (JSON on stderr). The api
// pushes it with every site on each start (StartCaddySync), so a new filter
// applies from the first start of a new version on.
func caddyLogging() map[string]any {
	return map[string]any{
		"logs": map[string]any{
			"default": map[string]any{
				"encoder": map[string]any{
					"format": "filter",
					"wrap":   map[string]any{"format": "json"},
					"fields": map[string]any{
						"request>headers>" + consts.HeaderProxyMark:  map[string]any{"filter": "delete"},
						"request>headers>" + domain.HeaderShareToken: map[string]any{"filter": "delete"},
					},
				},
			},
		},
	}
}
