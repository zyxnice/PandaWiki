package utils

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strings"
	"syscall"
)

var errorStatus = regexp.MustCompile(`(?i)\bstatus(?: code)?:? ?([45]\d\d)\b`)

// ErrorSummary says for the log what kind of error a request to a service
// ended with: why it got no answer and from which host, or the HTTP status,
// or the code of the database, and the type of the error. It has nothing of
// the message, in which some services repeat what they were sent.
func ErrorSummary(err error) string {
	if err == nil {
		return ""
	}
	var parts []string
	add := func(format string, args ...any) { parts = append(parts, fmt.Sprintf(format, args...)) }
	var (
		netErr net.Error
		urlErr *url.Error
		dnsErr *net.DNSError
		errno  syscall.Errno
		state  interface{ SQLState() string }
	)
	switch {
	case errors.Is(err, context.Canceled):
		add("canceled")
	case errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout()):
		add("timeout")
	case errors.As(err, &dnsErr):
		add("host not found")
	case errors.As(err, &errno):
		add("%s", errno.Error())
	}
	if m := errorStatus.FindStringSubmatch(err.Error()); m != nil {
		add("status %s", m[1])
	}
	if errors.As(err, &urlErr) {
		if u, e := url.Parse(urlErr.URL); e == nil {
			add("host %s", u.Host)
		}
	}
	if errors.As(err, &state) {
		add("SQL state %s", state.SQLState())
	}
	for inner := err; inner != nil; inner = errors.Unwrap(inner) {
		err = inner
	}
	add("%T", err)
	return strings.Join(parts, ", ")
}
