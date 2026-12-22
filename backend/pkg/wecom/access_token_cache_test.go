package wecom

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/store/cache"
	"github.com/chaitin/panda-wiki/store/cache/cachetest"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// The WeCom access_token cache lives under REDIS_KEY_PREFIX: another system's
// token under the same unprefixed key is neither read nor overwritten.
func TestAccessTokenCacheUsesKeyPrefix(t *testing.T) {
	const prefix = "pandawiki:"
	srv := cachetest.Start(t)
	srv.Flush(t, 0)
	admin := srv.Admin(t, 0)
	rdb, err := cache.NewCache(srv.Config("", "", 0, prefix))
	if err != nil {
		t.Fatal(err)
	}
	defer rdb.Close()

	c, err := NewClient(context.Background(), log.NewLogger(&config.Config{}), "corp", "secret", "1000002", "https://wiki.example.com", rdb, false)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	c.httpClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Host != "qyapi.weixin.qq.com" {
			t.Errorf("unexpected request %s", r.URL)
		}
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(
			`{"errcode":0,"access_token":"ours","expires_in":7200}`))}, nil
	})}

	foreign := cachetest.Seed(t, admin, map[string]any{"wecom-access-token:corp-1000002": "theirs"})
	for range 2 {
		tok, err := c.GetAccessToken(context.Background())
		if err != nil || tok != "ours" {
			t.Fatalf("GetAccessToken = %q, %v", tok, err)
		}
	}
	if calls != 1 {
		t.Errorf("token fetched %d times, want 1 (second call from cache)", calls)
	}
	cachetest.AssertUnchanged(t, admin, foreign)
	own := cachetest.AssertOwnKeysPrefixed(t, admin, foreign, prefix)
	cachetest.MustContain(t, own, prefix+"wecom-access-token:corp-1000002")
}
