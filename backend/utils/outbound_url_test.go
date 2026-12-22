package utils

import (
	"context"
	"errors"
	"testing"
)

func TestCheckModelBaseURL(t *testing.T) {
	for _, raw := range []string{
		"http://100.100.100.200/latest/meta-data",
		"http://169.254.169.254/v1",
		"http://[fe80::1]:8080/v1",
		"http://[::ffff:169.254.169.254]/v1",
		"http://metadata.google.internal/v1",
		"http://0.0.0.0:11434/v1",
	} {
		if err := CheckModelBaseURL(context.Background(), raw); !errors.Is(err, ErrForbiddenModelURL) {
			t.Errorf("%s: %v, want forbidden", raw, err)
		}
	}
	for _, raw := range []string{"", "https://api.openai.com/v1", "http://10.0.0.5:11434/v1", "http://127.0.0.1:8000/v1"} {
		if err := CheckModelBaseURL(context.Background(), raw); err != nil {
			t.Errorf("%s: %v", raw, err)
		}
	}
	if err := CheckModelBaseURL(context.Background(), "file:///etc/passwd"); err == nil {
		t.Error("file scheme accepted")
	}
}
