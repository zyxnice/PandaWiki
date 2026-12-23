package usecase

import (
	"sync/atomic"
	"time"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/repo/pg"
	"github.com/chaitin/panda-wiki/store/cache"
)

// NewWecomAuthUsecaseWith builds the usecase from explicit dependencies; used
// by handler tests to plug in fakes.
func NewWecomAuthUsecaseWith(cfg config.WecomConfig, api wecomAPI, store wecomAuthStore, kv oneTimeStore, kbs knowledgeBaseLookup, sign func(string) (string, error), logger *log.Logger) *WecomAuthUsecase {
	return newWecomAuthUsecase(cfg, api, store, kv, kbs, sign, logger)
}

// SetConsoleMemberStoreForTest sets where the accounts of members who are not
// system administrators are kept (repo.pg.WecomAuthRepo in production).
func SetConsoleMemberStoreForTest(u *WecomAuthUsecase, store consoleMemberStore) {
	u.members = store
}

// WecomDeptSyncTester runs the department synchronization without its hourly
// schedule and lets the time pass that its limits and caches need.
type WecomDeptSyncTester struct {
	*WecomDeptSyncUsecase
	ahead atomic.Int64
}

// NewWecomDeptSyncTester returns the synchronization for tests of other
// packages.
func NewWecomDeptSyncTester(repo *pg.WecomDeptSyncRepo, cache *cache.Cache, wecom *WecomAuthUsecase, nodes *NodeUsecase, logger *log.Logger) *WecomDeptSyncTester {
	u := &WecomDeptSyncTester{WecomDeptSyncUsecase: newWecomDeptSyncUsecase(repo, cache, wecom, nodes, logger)}
	now := func() time.Time { return time.Now().Add(time.Duration(u.ahead.Load())) }
	u.now, wecom.now, u.statusEvery = now, now, 0
	return u
}

// Wait returns once the rounds and index updates requests started are done.
func (u *WecomDeptSyncTester) Wait() { u.background.Wait() }

// Advance moves the clock ahead by d.
func (u *WecomDeptSyncTester) Advance(d time.Duration) { u.ahead.Add(int64(d)) }

// Hourly runs the round of the next hour.
func (u *WecomDeptSyncTester) Hourly() {
	u.Advance(time.Hour)
	u.syncHourly()
}
