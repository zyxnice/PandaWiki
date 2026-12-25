package pg

import (
	"net/url"
	"path"
	"regexp"

	"github.com/chaitin/panda-wiki/domain"
)

// readerMCPRoute answers <base path>/mcp like /mcp, so that the address made
// of the base_url of a knowledge base works whether or not the proxy in front
// takes the base path off. nil without a base path.
//
// Caddy matches the decoded path, with "." and ".." resolved as browsers and
// AI tools do before they send it. Its plain path matcher would take a base
// path with "%" for the start of the path only, and "*" for a wildcard.
func readerMCPRoute(kb *domain.KnowledgeBaseListItem, api string) map[string]any {
	base, err := url.PathUnescape(frontEndBasePath(kb.AccessSettings.BaseURL))
	if base == "" || err != nil {
		return nil
	}
	if base = path.Clean(base); base == "/" {
		return nil
	}
	return map[string]any{
		"match": []map[string]any{{"path_regexp": map[string]any{"pattern": `^` + regexp.QuoteMeta(base) + `/mcp$`}}},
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
