package anydoc

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
)

// The client logs request addresses and answers, which name the file to
// import: its signature must not be in the log.
func TestClientLogHasNoFileSignature(t *testing.T) {
	var out bytes.Buffer
	c, err := NewClient(&log.Logger{Logger: slog.New(slog.NewTextHandler(&out, nil))}, nil, Options{CrawlerBaseURL: "http://crawler"})
	if err != nil {
		t.Fatal(err)
	}
	signed := domain.NewFileSigner("secret").Sign("kb/a.docx", time.Now().Add(time.Hour))
	segment, _, _ := strings.Cut(signed, "/")
	c.logger.With("bound", signed).Info("read "+signed, "requestURL:", "http://crawler?url=http%3A%2F%2Fapi%2Fstatic-file%2F"+strings.ReplaceAll(signed, "/", "%2F"),
		"resp", `{"title":"`+signed+`"}`, "error", errors.New("cannot read "+signed), "n", 3)
	c.logger.WithGroup("g").Error("again", "x", signed)
	if got := out.String(); strings.Contains(got, segment) || strings.Count(got, "sig-***") != 6 || !strings.Contains(got, "n=3") {
		t.Errorf("log: %s", got)
	}
}
