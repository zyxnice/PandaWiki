package usecase

import (
	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/log"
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
