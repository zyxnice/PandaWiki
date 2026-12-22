package http

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"github.com/chaitin/panda-wiki/log"
)

// testTrusted: the pod network and the VPC vSwitches (ALB, nodes), as
// TRUSTED_PROXY_CIDRS lists them in deploy/ack.
var testTrusted = []netip.Prefix{netip.MustParsePrefix("10.244.0.0/16"), netip.MustParsePrefix("172.16.0.0/12")}

func TestClientIPCannotBeSpoofed(t *testing.T) {
	extract := ClientIPExtractor(testTrusted)
	cases := []struct {
		name, remote string
		xff          []string
		want         string
	}{
		{
			name:   "admin: ALB -> NodePort (SNAT to node) -> nginx -> api",
			remote: "10.244.1.7:51234", // nginx pod
			xff:    []string{"203.0.113.9, 172.16.3.4"},
			want:   "203.0.113.9",
		},
		{
			name:   "client forges X-Forwarded-For with a public address",
			remote: "10.244.1.7:51234",
			xff:    []string{"1.1.1.1, 203.0.113.9, 172.16.3.4"},
			want:   "203.0.113.9",
		},
		{
			name:   "client forges a private address",
			remote: "10.244.1.7:51234",
			xff:    []string{"10.0.0.1, 203.0.113.9, 172.16.3.4"},
			want:   "203.0.113.9",
		},
		{
			name:   "client sends garbage",
			remote: "10.244.1.7:51234",
			xff:    []string{"not-an-ip, 203.0.113.9, 172.16.3.4"},
			want:   "203.0.113.9",
		},
		{
			name:   "header split over several lines",
			remote: "10.244.1.7:51234",
			xff:    []string{"8.8.8.8", "203.0.113.9", "172.16.3.4"},
			want:   "203.0.113.9",
		},
		{
			name:   "public wiki: ALB -> Caddy (trusted_proxies = VPC) -> api",
			remote: "127.0.0.1:40000", // Caddy sidecar in the same pod
			xff:    []string{"198.51.100.20, 172.16.3.4"},
			want:   "198.51.100.20",
		},
		{
			name:   "no proxy header: the peer",
			remote: "198.51.100.30:443",
			want:   "198.51.100.30",
		},
		{
			// H3: a host on the intranet that is not one of the proxies
			// (another VPC network, an office VPN) reaches the api
			// directly and claims to be someone else
			name:   "untrusted private peer forges X-Forwarded-For",
			remote: "192.168.10.50:40000",
			xff:    []string{"203.0.113.77"},
			want:   "192.168.10.50",
		},
		{
			name:   "untrusted pod outside the pod network forges X-Forwarded-For",
			remote: "10.1.2.3:40000",
			xff:    []string{"198.51.100.99, 10.244.1.7"},
			want:   "10.1.2.3",
		},
		{
			name:   "IPv6 client",
			remote: "10.244.1.7:51234",
			xff:    []string{"2001:db8::1, 172.16.3.4"},
			want:   "2001:db8::1",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			req := httptest.NewRequest("POST", "/api/v1/user/login", nil)
			req.RemoteAddr = c.remote
			for _, v := range c.xff {
				req.Header.Add("X-Forwarded-For", v)
			}
			req.Header.Set("X-Real-IP", "9.9.9.9") // set by clients too; ignored
			if got := extract(req); got != c.want {
				t.Fatalf("got %s, want %s", got, c.want)
			}
		})
	}
}

// A proxied request that resolves to a private client address means a
// proxy is missing from TRUSTED_PROXY_CIDRS (e.g. the ALB got a new
// address); that is logged, at most every 10 minutes.
func TestWarnMissingProxy(t *testing.T) {
	var buf bytes.Buffer
	logger := &log.Logger{Logger: slog.New(slog.NewTextHandler(&buf, nil))}
	alb := []netip.Prefix{netip.MustParsePrefix("172.19.66.29/32")}
	extract := warnMissingProxy(ClientIPExtractor(alb), logger)
	req := func(remote, xff string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = remote
		if xff != "" {
			r.Header.Set("X-Forwarded-For", xff)
		}
		return r
	}
	if ip := extract(req("127.0.0.1:1", "203.0.113.9, 172.19.66.29")); ip != "203.0.113.9" || buf.Len() != 0 {
		t.Fatalf("known ALB: ip %s, log %q", ip, buf.String())
	}
	// new ALB address 172.19.66.31, not listed
	if ip := extract(req("127.0.0.1:1", "203.0.113.9, 172.19.66.31")); ip != "172.19.66.31" || !strings.Contains(buf.String(), "TRUSTED_PROXY_CIDRS") {
		t.Fatalf("unknown ALB: ip %s, log %q", ip, buf.String())
	}
	n := buf.Len()
	extract(req("127.0.0.1:1", "203.0.113.9, 172.19.66.31"))
	if buf.Len() != n {
		t.Fatal("warning not rate limited")
	}
	// a pod calling the api directly without proxy headers is not a warning
	var quiet bytes.Buffer
	logger.Logger = slog.New(slog.NewTextHandler(&quiet, nil))
	if ip := warnMissingProxy(ClientIPExtractor(alb), logger)(req("10.86.3.4:1", "")); ip != "10.86.3.4" || quiet.Len() != 0 {
		t.Fatalf("direct pod: ip %s, log %q", ip, quiet.String())
	}
}

// The deploy/ack chain with the production values: TRUSTED_PROXY_CIDRS
// lists only the ALB's addresses; Caddy and the admin nginx run in the
// api's pod and reach it over loopback; the NodePort Services keep the
// ALB's source address (externalTrafficPolicy: Local).
func TestClientIPACKTopology(t *testing.T) {
	var trusted []netip.Prefix
	for _, a := range []string{"172.19.66.29", "172.19.66.30", "172.19.136.27", "172.19.136.28"} {
		trusted = append(trusted, netip.PrefixFrom(netip.MustParseAddr(a), 32))
	}
	extract := ClientIPExtractor(trusted)
	cases := []struct {
		name, remote, xff, want string
	}{
		{"admin: ALB -> nginx (same pod) -> api", "127.0.0.1:40000", "203.0.113.9, 172.19.66.29", "203.0.113.9"},
		{"admin: forged header through the ALB", "127.0.0.1:40000", "1.1.1.1, 203.0.113.9, 172.19.136.28", "203.0.113.9"},
		{"wiki: ALB -> Caddy (trusted_proxies = ALB) -> api", "127.0.0.1:40001", "198.51.100.20, 172.19.66.30", "198.51.100.20"},
		{"another pod forges the header", "10.86.7.9:5000", "1.1.1.1", "10.86.7.9"},
		{"another pod claims to be the ALB", "10.86.7.9:5000", "1.1.1.1, 172.19.66.29", "10.86.7.9"},
		{"a node (SNAT, hostNetwork) forges the header", "172.19.64.15:5000", "1.1.1.1", "172.19.64.15"},
	}
	for _, c := range cases {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = c.remote
		r.Header.Set("X-Forwarded-For", c.xff)
		if got := extract(r); got != c.want {
			t.Errorf("%s: got %s, want %s", c.name, got, c.want)
		}
	}
}
