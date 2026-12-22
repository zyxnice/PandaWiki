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
