package pg

import (
	"strings"

	"github.com/chaitin/panda-wiki/domain"
)

// readerMCPRoute answers <base path>/mcp like /mcp, so that the address made
// of the base_url of a knowledge base works whether or not the proxy in front
// takes the base path off. nil without a base path. A base path with a
// wildcard of Caddy has only /mcp.
func readerMCPRoute(kb *domain.KnowledgeBaseListItem, api string) map[string]any {
	base := frontEndBasePath(kb.AccessSettings.BaseURL)
	if base == "" || strings.ContainsAny(base, "*[") {
		return nil
	}
	return map[string]any{
		"match": []map[string]any{{"path": []string{base + "/mcp"}}},
		"handle": []map[string]any{
			{
				"handler": "headers",
				"request": map[string]any{"set": map[string][]any{"X-KB-ID": {kb.ID}}},
			},
			{"handler": "rewrite", "uri": "/mcp"},
			{
				"handler":   "reverse_proxy",
				"upstreams": []map[string]any{{"dial": api}},
				"headers":   proxyMarkHeaders(""),
			},
		},
	}
}
