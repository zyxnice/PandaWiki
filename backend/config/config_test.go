package config

import (
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestLegacyDefaultsUnchanged(t *testing.T) {
	c := &Config{SubnetPrefix: "169.254.15", S3: S3Config{InternalBaseURL: "http://panda-wiki-minio:9000"}}
	if got := c.APIUpstream(); got != "169.254.15.2:8000" {
		t.Errorf("APIUpstream = %q", got)
	}
	if got := c.AppUpstream(); got != "169.254.15.112:3010" {
		t.Errorf("AppUpstream = %q", got)
	}
	if got := c.StaticFileUpstream(); got != "169.254.15.12:9000" {
		t.Errorf("StaticFileUpstream = %q", got)
	}
	if got := c.StaticFileInternalURL("kb/a.png"); got != "http://panda-wiki-minio:9000/static-file/kb/a.png" {
		t.Errorf("StaticFileInternalURL = %q", got)
	}
	if got := (&Config{}).APIUpstream(); got != "169.254.15.2:8000" {
		t.Errorf("empty subnet APIUpstream = %q", got)
	}
}

func TestUpstreamOverrides(t *testing.T) {
	c := &Config{
		SubnetPrefix: "10.0.0",
		Upstreams:    UpstreamsConfig{API: "127.0.0.1:8000", App: "panda-wiki-app:3010"},
		S3:           S3Config{External: true, InternalBaseURL: "http://panda-wiki-api:8000/"},
	}
	if got := c.APIUpstream(); got != "127.0.0.1:8000" {
		t.Errorf("APIUpstream = %q", got)
	}
	if got := c.AppUpstream(); got != "panda-wiki-app:3010" {
		t.Errorf("AppUpstream = %q", got)
	}
	// external bucket: static files go through the API proxy
	if got := c.StaticFileUpstream(); got != "127.0.0.1:8000" {
		t.Errorf("StaticFileUpstream = %q", got)
	}
	c.Upstreams.StaticFile = "panda-wiki-minio:9000"
	if got := c.StaticFileUpstream(); got != "panda-wiki-minio:9000" {
		t.Errorf("explicit StaticFileUpstream = %q", got)
	}
	if got := c.StaticFileInternalURL("/kb/a.png"); got != "http://panda-wiki-api:8000/static-file/kb/a.png" {
		t.Errorf("StaticFileInternalURL = %q", got)
	}
}

func TestOverrideWithEnv(t *testing.T) {
	env := map[string]string{
		"S3_ENDPOINT":                  "oss-cn-hangzhou-internal.aliyuncs.com",
		"S3_ACCESS_KEY":                "ak",
		"S3_SECRET_KEY":                "sk",
		"S3_REGION":                    "cn-hangzhou",
		"S3_BUCKET":                    "example-wiki",
		"S3_USE_SSL":                   "true",
		"S3_BUCKET_LOOKUP":             "dns",
		"S3_EXTERNAL":                  "1",
		"S3_ALLOW_PUBLIC_POLICY":       "false",
		"S3_SEND_CONTENT_MD5":          "true",
		"S3_INTERNAL_BASE_URL":         "http://panda-wiki-api:8000",
		"UPSTREAM_API":                 "127.0.0.1:8000",
		"UPSTREAM_APP":                 "panda-wiki-app:3010",
		"UPSTREAM_STATIC_FILE":         "127.0.0.1:8000",
		"CRAWLER_BASE_URL":             "http://crawler:8080",
		"CRAWLER_UPLOAD_URL":           "http://api:8000/api/v1/file/upload/anydoc",
		"CRAWLER_UPLOAD_TOKEN":         "tok",
		"CRAWLER_UPLOAD_ALLOWED_CIDRS": " 10.0.0.0/8, ,172.16.0.0/12",
		"SENTRY_ENABLED":               "false",
		"TELEMETRY_ENABLED":            "false",
	}
	for k, v := range env {
		t.Setenv(k, v)
	}
	c := &Config{Sentry: SentryConfig{Enabled: true}}
	if err := overrideWithEnv(c); err != nil {
		t.Fatal(err)
	}
	want := S3Config{
		Endpoint: "oss-cn-hangzhou-internal.aliyuncs.com", AccessKey: "ak", SecretKey: "sk",
		Region: "cn-hangzhou", Bucket: "example-wiki", UseSSL: true, BucketLookup: "dns",
		External: true, InternalBaseURL: "http://panda-wiki-api:8000", SendContentMD5: true,
	}
	if !reflect.DeepEqual(c.S3, want) {
		t.Errorf("S3 = %+v, want %+v", c.S3, want)
	}
	if c.Upstreams != (UpstreamsConfig{API: "127.0.0.1:8000", App: "panda-wiki-app:3010", StaticFile: "127.0.0.1:8000"}) {
		t.Errorf("Upstreams = %+v", c.Upstreams)
	}
	wantCrawler := CrawlerConfig{
		BaseURL: "http://crawler:8080", UploadURL: "http://api:8000/api/v1/file/upload/anydoc",
		UploadToken: "tok", UploadAllowedCIDRs: []string{"10.0.0.0/8", "172.16.0.0/12"},
	}
	if !reflect.DeepEqual(c.Crawler, wantCrawler) {
		t.Errorf("Crawler = %+v", c.Crawler)
	}
	if c.Sentry.Enabled {
		t.Error("SENTRY_ENABLED=false should disable sentry")
	}
	if !c.TelemetryDisabled {
		t.Error("TELEMETRY_ENABLED=false should disable telemetry")
	}
}

func TestNewConfigDefaults(t *testing.T) {
	t.Chdir(t.TempDir())
	c, err := NewConfig()
	if err != nil {
		t.Fatal(err)
	}
	if c.S3.Bucket != "static-file" || c.S3.External || c.S3.UseSSL || c.S3.BucketLookup != "auto" {
		t.Errorf("unexpected S3 defaults: %+v", c.S3)
	}
	if c.Crawler.BaseURL != "http://panda-wiki-crawler:8080" ||
		c.Crawler.UploadURL != "http://panda-wiki-api:8000/api/v1/file/upload/anydoc" {
		t.Errorf("unexpected crawler defaults: %+v", c.Crawler)
	}
	if c.TelemetryDisabled {
		t.Error("telemetry should stay enabled by default")
	}
}

func TestOverrideWithEnvRejectsMalformedBool(t *testing.T) {
	for _, key := range []string{"S3_EXTERNAL", "S3_USE_SSL", "S3_ALLOW_PUBLIC_POLICY", "S3_SEND_CONTENT_MD5", "TELEMETRY_ENABLED", "PROXY_MARK_ENABLED"} {
		t.Run(key, func(t *testing.T) {
			t.Setenv(key, "yes")
			if err := overrideWithEnv(&Config{}); err == nil || !strings.Contains(err.Error(), key) {
				t.Fatalf("expected error naming %s, got %v", key, err)
			}
		})
	}
}

func TestSentryEnabledKeepsUpstreamSemantics(t *testing.T) {
	for v, want := range map[string]bool{"true": true, "false": false, "1": false, "yes": false} {
		t.Setenv("SENTRY_ENABLED", v)
		c := &Config{Sentry: SentryConfig{Enabled: true}}
		if err := overrideWithEnv(c); err != nil {
			t.Fatal(err)
		}
		if c.Sentry.Enabled != want {
			t.Errorf("SENTRY_ENABLED=%q -> %v, want %v", v, c.Sentry.Enabled, want)
		}
	}
}

func TestNewConfigFailsOnMalformedBool(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("S3_EXTERNAL", "ture")
	if _, err := NewConfig(); err == nil {
		t.Fatal("NewConfig should fail on S3_EXTERNAL=ture")
	}
}

// There is no proxy mark unless it is asked for: with the official front end
// it would reach an outside host (see HTTPConfig.ProxyMark).
func TestProxyMarkIsOffByDefault(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, v := range []string{"", "false"} {
		t.Setenv("PROXY_MARK_ENABLED", v)
		if c, err := NewConfig(); err != nil || c.HTTP.ProxyMark != "" {
			t.Errorf("PROXY_MARK_ENABLED=%q: %v, a mark of %d characters", v, err, len(c.HTTP.ProxyMark))
		}
	}
}

// Every process has its own proxy mark; it cannot be set from outside.
func TestProxyMarkIsRandom(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("PROXY_MARK_ENABLED", "true")
	if err := os.WriteFile("config.yml", []byte("http:\n  proxymark: fixed\n  proxy_mark: fixed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	a, err := NewConfig()
	if err != nil {
		t.Fatal(err)
	}
	b, err := NewConfig()
	if err != nil {
		t.Fatal(err)
	}
	if len(a.HTTP.ProxyMark) < 26 || a.HTTP.ProxyMark == b.HTTP.ProxyMark {
		t.Fatalf("proxy marks of %d and %d characters, equal: %v", len(a.HTTP.ProxyMark), len(b.HTTP.ProxyMark), a.HTTP.ProxyMark == b.HTTP.ProxyMark)
	}
}
