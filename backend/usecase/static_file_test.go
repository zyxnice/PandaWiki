package usecase

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/store/s3"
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

// Only the key whose access was checked is served: one that would be read as
// another key is refused instead of being cleaned up a second time.
func TestPresignStaticFile(t *testing.T) {
	client, err := s3.NewMinioClient(&config.Config{S3: config.S3Config{
		Endpoint: "s3.invalid", AccessKey: "ak", SecretKey: "sk", Region: "us-east-1", Bucket: "wiki", BucketLookup: "path", External: true,
	}})
	if err != nil {
		t.Fatal(err)
	}
	u := &FileUsecase{s3Client: client}
	for key, want := range map[string]string{
		"kb/a.png":             "/wiki/kb/a.png",
		"static-file/kb/a.png": "/wiki/static-file/kb/a.png",
		"/kb/a.png":            "",
		"//kb/a.png":           "",
		"kb/../a.png":          "",
		"kb/":                  "",
	} {
		signed, err := u.PresignStaticFile(context.Background(), http.MethodGet, key)
		if want == "" {
			if !errors.Is(err, ErrInvalidStaticFileKey) {
				t.Errorf("%q: %v, %v; want ErrInvalidStaticFileKey", key, signed, err)
			}
			continue
		}
		if err != nil || signed.Path != want {
			t.Errorf("%q: %v, %v; want %s", key, signed, err, want)
		}
	}
}
