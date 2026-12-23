package consts

// HeaderProxyMark is set by Caddy on the requests that the front end passes
// on to the api (always overwriting what the client sent) and proves to the
// api that the X-Forwarded-For header of the request was written by its own
// Caddy, although the peer is the front end. The value is
// config.HTTP.ProxyMark, a random string of the running api process; it must
// not reach a log, a response or an external service.
//
// In canonical form: Caddy's log filter compares it as it is.
const HeaderProxyMark = "X-Pw-Proxy-Mark"

// ProxyMarkFrontEndOnly is what Caddy puts into HeaderProxyMark, instead of
// the mark, on the other requests to the front end. It is not a secret. The
// front end has no reason to pass these on to the api, which refuses them.
const ProxyMarkFrontEndOnly = "front-end-only"
