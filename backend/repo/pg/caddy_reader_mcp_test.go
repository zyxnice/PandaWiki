package pg

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/domain"
)

// What Caddy does with the route is tested in cmd/api
// (TestIntegrationClientIPChainMarkedPaths).
func TestReaderMCPRouteBelowBasePath(t *testing.T) {
	for baseURL, want := range map[string]string{
		"": "", "https://a.example": "", "https://a.example/": "",
		"https://a.example/docs": "/docs/mcp", "https://a.example:8443/docs/kb/": "/docs/kb/mcp", "https://a.example/文档": "/%E6%96%87%E6%A1%A3/mcp",
		// wildcards of Caddy would take other paths as well
		"https://a.example/*": "", "https://a.example/a[1]": "",
	} {
		kb := &domain.KnowledgeBaseListItem{ID: "kb1", AccessSettings: domain.AccessSettings{BaseURL: baseURL}}
		got := ""
		if r := readerMCPRoute(kb, "api:8000"); r != nil {
			got = r["match"].([]map[string]any)[0]["path"].([]string)[0]
			if b, _ := json.Marshal(r); !strings.Contains(string(b), `"X-KB-ID":["kb1"]`) || !strings.Contains(string(b), `"uri":"/mcp"`) || !strings.Contains(string(b), `"dial":"api:8000"`) {
				t.Errorf("%s: %s", baseURL, b)
			}
		}
		if got != want {
			t.Errorf("%s: %q, want %q", baseURL, got, want)
		}
	}
	if body := captureCaddyLoad(t, &config.Config{}, "https://wiki.example.com/docs"); strings.Count(body, `"/docs/mcp"`) != 2 {
		t.Errorf("not for the host and by default: %s", body)
	}
}
