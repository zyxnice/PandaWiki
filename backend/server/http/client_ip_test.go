package http

import (
	"net/http/httptest"
	"net/netip"
	"testing"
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
