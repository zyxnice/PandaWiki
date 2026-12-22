package usecase

import (
	"context"
	"strings"
	"testing"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/store/cache"
	"github.com/chaitin/panda-wiki/store/cache/cachetest"
)

// OAuth state (GitHub) and the WeCom one-time state / login code live under
// REDIS_KEY_PREFIX and never touch another system's keys of the same name.
func TestOAuthStateAndWecomOneTimeKeysUsePrefix(t *testing.T) {
	const prefix = "pandawiki:"
	srv := cachetest.Start(t)
	srv.Flush(t, 0)
	admin := srv.Admin(t, 0)
	rdb, err := cache.NewCache(srv.Config("", "", 0, prefix))
	if err != nil {
		t.Fatal(err)
	}
	defer rdb.Close()
	ctx := context.Background()

	auth, err := NewAuthUsecase(nil, log.NewLogger(&config.Config{}), nil, rdb)
	if err != nil {
		t.Fatal(err)
	}
	state, err := auth.genState(ctx, StateInfo{KbId: "kb-1", RedirectUrl: "https://wiki.example.com/"})
	if err != nil {
		t.Fatal(err)
	}
	kv := redisOneTimeStore{c: rdb}
	if err := kv.Put(ctx, wecomStateKeyPrefix+"s1", "v1", wecomStateTTL); err != nil {
		t.Fatal(err)
	}

	// another system already uses the very same (unprefixed) names
	foreign := cachetest.Seed(t, admin, map[string]any{
		state:                          "other system's value",
		wecomStateKeyPrefix + "s1":     "other",
		wecomLoginCodeKeyPrefix + "c1": "other",
	})

	info, err := auth.getStateInfo(ctx, state)
	if err != nil || info.KbId != "kb-1" {
		t.Fatalf("getStateInfo = %+v, %v", info, err)
	}
	if v, ok, err := kv.Take(ctx, wecomStateKeyPrefix+"s1"); err != nil || !ok || v != "v1" {
		t.Fatalf("Take = %q %v %v", v, ok, err)
	}
	if _, ok, _ := kv.Take(ctx, wecomStateKeyPrefix+"s1"); ok {
		t.Fatal("one-time key taken twice")
	}
	if _, ok, _ := kv.Take(ctx, wecomLoginCodeKeyPrefix+"c1"); ok {
		t.Fatal("read another system's unprefixed key")
	}

	cachetest.AssertUnchanged(t, admin, foreign)
	for _, k := range cachetest.AssertOwnKeysPrefixed(t, admin, foreign, prefix) {
		if !strings.HasPrefix(k, prefix) {
			t.Errorf("unprefixed key %q", k)
		}
	}
	cachetest.MustContain(t, cachetest.AllKeys(t, admin), prefix+state)
}
