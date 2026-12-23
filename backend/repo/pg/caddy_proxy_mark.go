package pg

import (
	"context"
	"errors"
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
// Both the path as sent and the decoded one have to match (proxyMarkMatcher).
const proxyMarkPaths = `(?is)^(/[^/]+)?/(share/.+|welcome|auth/login|(node|chat)(/.*)?)/?$`

// ambiguousPath finds what makes Caddy and the front end disagree about a
// path as sent: encoded dots, slashes and backslashes, backslashes, "//",
// and the segments "." and "..".
const ambiguousPath = `(?i)%2e|%2f|%5c|\\|//|/\.\.?(/|$)`

// proxyMarkMatcher matches the requests that get the mark. Caddy's path
// matchers first decode the path and then resolve "//", "." and "..", the
// front end resolves them in the path as sent:
// /node/a%2Fb/../../monitoring is /node/monitoring to Caddy, but /monitoring
// to the front end. So the path as sent has to be one of proxyMarkPaths as
// well, and must not contain anything ambiguous. Browsers never send such a
// path for a page; it is served like the paths that need no mark.
//
// The path as sent is only safe to read in an expression: vars_regexp would
// first replace {placeholders} that the visitor put into it.
func proxyMarkMatcher() map[string]any {
	return map[string]any{
		"path_regexp": map[string]any{"pattern": proxyMarkPaths},
		"expression": "cel.bind(sent, {http.request.orig_uri}.split('?', 2)[0], " +
			"sent.matches(r'" + proxyMarkPaths + "') && !sent.matches(r'" + ambiguousPath + "'))",
	}
}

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

// caddyLogging keeps the proxy mark out of Caddy's log, which contains the
// headers of the proxied request when a client goes away in the middle of a
// response. Everything else is as without this section (JSON on stderr).
func caddyLogging() map[string]any {
	return map[string]any{
		"logs": map[string]any{
			"default": map[string]any{
				"encoder": map[string]any{
					"format": "filter",
					"wrap":   map[string]any{"format": "json"},
					"fields": map[string]any{
						"request>headers>" + consts.HeaderProxyMark: map[string]any{"filter": "delete"},
					},
				},
			},
		},
	}
}
