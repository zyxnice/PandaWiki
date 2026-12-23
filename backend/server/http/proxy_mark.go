package http

import (
	"context"
	"crypto/subtle"
	"net/http"
	"net/netip"

	"github.com/labstack/echo/v4"

	"github.com/chaitin/panda-wiki/consts"
)

type proxyMarkKey struct{}

// Results of checkProxyMark, also the values of proxy_mark in the log.
const (
	proxyMarkOff   = "off"   // PROXY_MARK_ENABLED is not set
	proxyMarkNone  = "none"  // not through Caddy and the front end
	proxyMarkValid = "valid" // through the Caddy this process configured
	proxyMarkWrong = "wrong" // from an earlier api process, or made up
)

// checkProxyMark removes consts.HeaderProxyMark from the request, so nothing
// behind it can log it or pass it on, and remembers whether the value was
// want (the mark this process gave to Caddy). want "" accepts nothing.
//
// Requests to /share/* and page views reach the api as ALB -> Caddy -> front
// end -> api. The peer is then the front end, whose address cannot go into
// TRUSTED_PROXY_CIDRS: it is any address of the pod network, and other pods
// can reach the api as well. Only Caddy and the front end see the mark, and
// Caddy overwrites whatever a client sends under this name.
func checkProxyMark(want string) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			r := c.Request()
			got := r.Header.Values(consts.HeaderProxyMark)
			state := proxyMarkWrong
			switch {
			case want == "":
				state = proxyMarkOff
			case len(got) == 0:
				return next(c)
			case len(got) == 1 && subtle.ConstantTimeCompare([]byte(got[0]), []byte(want)) == 1:
				state = proxyMarkValid
			}
			r.Header.Del(consts.HeaderProxyMark)
			c.SetRequest(r.WithContext(context.WithValue(r.Context(), proxyMarkKey{}, state)))
			return next(c)
		}
	}
}

func proxyMarkState(r *http.Request) string {
	if state, ok := r.Context().Value(proxyMarkKey{}).(string); ok {
		return state
	}
	return proxyMarkNone
}

// markedPeer returns the peer's address if the request brought the right
// proxy mark.
func markedPeer(r *http.Request) (netip.Prefix, bool) {
	if proxyMarkState(r) != proxyMarkValid {
		return netip.Prefix{}, false
	}
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return netip.Prefix{}, false
	}
	a := peer.Addr().Unmap().WithZone("")
	return netip.PrefixFrom(a, a.BitLen()), true
}
