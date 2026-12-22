package utils

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

// ErrForbiddenModelURL: a model base URL points at a cloud metadata
// service or a link-local address.
var ErrForbiddenModelURL = errors.New("模型地址不能指向云服务器元数据服务或链路本地地址")

// metadataHosts are cloud instance metadata endpoints reachable from any
// VM or pod; a model base URL pointing at one would leak instance
// credentials through the model check / embedding requests.
var metadataHosts = map[string]bool{
	"metadata":                 true,
	"metadata.google.internal": true,
	"metadata.tencentyun.com":  true,
	"100-100-100-200":          true,
}

var metadataAddrs = []netip.Prefix{
	netip.MustParsePrefix("100.100.100.200/32"), // Alibaba Cloud
	netip.MustParsePrefix("fd00:ec2::254/128"),  // AWS IPv6
}

// CheckModelBaseURL rejects model base URLs that resolve to a cloud
// metadata service, a link-local or an unspecified address. Private
// network addresses stay allowed: self-hosted models on the intranet are
// a normal setup.
func CheckModelBaseURL(ctx context.Context, raw string) error {
	if raw == "" {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return fmt.Errorf("模型地址格式不正确: %q", raw)
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if metadataHosts[host] {
		return ErrForbiddenModelURL
	}
	var addrs []netip.Addr
	if a, err := netip.ParseAddr(host); err == nil {
		addrs = []netip.Addr{a}
	} else {
		rctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		ips, err := net.DefaultResolver.LookupNetIP(rctx, "ip", host)
		if err != nil {
			return nil // unresolvable: the request itself fails
		}
		addrs = ips
	}
	for _, a := range addrs {
		if forbiddenModelAddr(a) {
			return ErrForbiddenModelURL
		}
	}
	return nil
}

func forbiddenModelAddr(a netip.Addr) bool {
	a = a.Unmap()
	if a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() || a.IsUnspecified() || a.IsMulticast() {
		return true
	}
	for _, p := range metadataAddrs {
		if p.Contains(a) {
			return true
		}
	}
	return false
}
