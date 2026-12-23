package http

import (
	"strings"
	"testing"
)

func TestRedactURI(t *testing.T) {
	cases := map[string]string{
		"/api/v1/file/upload/anydoc?token=s3cret": "/api/v1/file/upload/anydoc?token=***",
		"/cb?code=abc&state=xyz":                  "/cb?code=***&state=xyz",
		"/x?a=1&TOKEN=t&b=2":                      "/x?a=1&TOKEN=***&b=2",
		"/x?access_token=t&password=p":            "/x?access_token=***&password=***",
		"/plain":                                  "/plain",
		"/x?":                                     "/x?",
		"/x?token":                                "/x?token",
		"/static-file/kb/a.png?X-Amz-Signature=sig&tokenx=1":                       "/static-file/kb/a.png?X-Amz-Signature=sig&tokenx=1",
		"/static-file/sig-1800000000-" + strings.Repeat("a", 64) + "/kb/a.png?x=1": "/static-file/sig-***/kb/a.png?x=1",
	}
	for in, want := range cases {
		if got := RedactURI(in); got != want {
			t.Errorf("RedactURI(%q) = %q, want %q", in, got, want)
		}
	}
}
