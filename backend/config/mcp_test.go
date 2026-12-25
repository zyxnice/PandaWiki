package config

import (
	"slices"
	"strings"
	"testing"
)

func TestMCPDefaults(t *testing.T) {
	c := &Config{}
	if err := overrideWithEnv(c); err != nil {
		t.Fatal(err)
	}
	if !c.MCP.Enabled || !c.MCP.ReaderEnabled || len(c.MCP.AllowedHosts) != 0 || len(c.MCP.AllowedOrigins) != 0 || c.MCP.MaxConcurrent != 3 || c.MCP.ReaderMaxConcurrent != 3 {
		t.Fatalf("defaults: %+v", c.MCP)
	}
}

func TestMCPEnv(t *testing.T) {
	t.Setenv("MCP_ENABLED", "false")
	t.Setenv("MCP_READER_ENABLED", "false")
	t.Setenv("MCP_ALLOWED_HOSTS", " Wiki.Example.com , wiki.example.com:8443")
	t.Setenv("MCP_ALLOWED_ORIGINS", "https://Tools.example.com/")
	t.Setenv("MCP_MAX_CONCURRENCY", "5")
	t.Setenv("MCP_READER_MAX_CONCURRENCY", "7")
	c := &Config{}
	if err := overrideWithEnv(c); err != nil {
		t.Fatal(err)
	}
	if c.MCP.Enabled || c.MCP.ReaderEnabled || !slices.Equal(c.MCP.AllowedHosts, []string{"wiki.example.com", "wiki.example.com:8443"}) ||
		!slices.Equal(c.MCP.AllowedOrigins, []string{"https://tools.example.com"}) || c.MCP.MaxConcurrent != 5 || c.MCP.ReaderMaxConcurrent != 7 {
		t.Fatalf("env: %+v", c.MCP)
	}
}

// With MySQL and a bounded pool, each MCP service takes at most 3/10 of the pool.
func TestMCPConcurrencyFollowsPool(t *testing.T) {
	for open, want := range map[string]int{"10": 3, "20": 6, "2": 1} {
		t.Setenv("DB_DRIVER", "mysql")
		t.Setenv("MYSQL_DSN", "a:b@tcp(h)/d")
		t.Setenv("MYSQL_DATABASE", "d")
		t.Setenv("DB_MAX_OPEN_CONNS", open)
		c := &Config{}
		if err := overrideWithEnv(c); err != nil {
			t.Fatal(err)
		}
		if c.MCP.MaxConcurrent != want || c.MCP.ReaderMaxConcurrent != want {
			t.Fatalf("pool %s: %+v, want %d", open, c.MCP, want)
		}
	}
}

func TestMCPRejectsBadOrigins(t *testing.T) {
	for _, o := range []string{"tools.example.com", "ftp://x.example.com", "https://x.example.com/path", "https://"} {
		t.Setenv("MCP_ALLOWED_ORIGINS", o)
		if err := overrideWithEnv(&Config{}); err == nil || !strings.Contains(err.Error(), "MCP_ALLOWED_ORIGINS") {
			t.Fatalf("%q: %v", o, err)
		}
	}
	t.Setenv("MCP_ALLOWED_ORIGINS", "")
	t.Setenv("MCP_ENABLED", "maybe")
	if err := overrideWithEnv(&Config{}); err == nil {
		t.Fatal("malformed MCP_ENABLED accepted")
	}
}
