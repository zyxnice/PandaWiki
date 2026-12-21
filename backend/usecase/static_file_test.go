package usecase

import (
	"errors"
	"testing"
)

func TestNormalizeStaticFileKey(t *testing.T) {
	ok := map[string]string{
		"/static-file/kb/a.png":     "kb/a.png",
		"static-file/kb/a.png":      "kb/a.png",
		"/kb/image/中文 名.png":        "kb/image/中文 名.png",
		"kb/a.png":                  "kb/a.png",
		"/static-file//kb/x.pdf":    "kb/x.pdf",
		"/static-file/static-file1": "static-file1",
	}
	for in, want := range ok {
		got, err := NormalizeStaticFileKey(in)
		if err != nil || got != want {
			t.Errorf("NormalizeStaticFileKey(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", "/static-file/", "/static-file/kb/", "/static-file/../etc/passwd",
		"/static-file/kb/../../x", "/static-file/kb//a", "/static-file/./a", "/static-file/a\x00b"} {
		if _, err := NormalizeStaticFileKey(in); !errors.Is(err, ErrInvalidStaticFileKey) {
			t.Errorf("NormalizeStaticFileKey(%q) err = %v, want ErrInvalidStaticFileKey", in, err)
		}
	}
}
