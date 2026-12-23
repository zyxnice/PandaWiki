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

// proxyMarkHeaders are the header changes of a Caddy reverse_proxy handler
// for consts.HeaderProxyMark: set to mark on the way to the front end,
// removed ("") where Caddy talks to the api or the file store itself. Either
// way a value sent by the client does not get through. It belongs to
// reverse_proxy, not to a headers handler in front of it: reverse_proxy first
// drops every header the client names in Connection.
func proxyMarkHeaders(mark string) map[string]any {
	if mark == "" {
		return map[string]any{"request": map[string]any{"delete": []string{consts.HeaderProxyMark}}}
	}
	return map[string]any{"request": map[string]any{"set": map[string][]string{consts.HeaderProxyMark: {mark}}}}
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
