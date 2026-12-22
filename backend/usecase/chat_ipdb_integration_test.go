//go:build integration

package usecase

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	cacherepo "github.com/chaitin/panda-wiki/repo/cache"
	ipdbrepo "github.com/chaitin/panda-wiki/repo/ipdb"
	pgrepo "github.com/chaitin/panda-wiki/repo/pg"
	"github.com/chaitin/panda-wiki/store/cache"
	"github.com/chaitin/panda-wiki/store/ipdb"
)

// A public question from a public address with an unusable IP database
// (a Git LFS pointer) runs through Chat to its end: the conversation is
// created, the address is recorded as unknown, and the stream closes. The
// question hits a block word, so the run ends before the model is called.
func TestIntegrationChatWithUnusableIPDB(t *testing.T) {
	db := newE2EDB(t)
	mr := miniredis.RunT(t)
	rdb, err := cache.NewCache(&config.Config{Redis: config.RedisConfig{Addr: mr.Addr(), KeyPrefix: "pandawiki:"}})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	logger := &log.Logger{Logger: slog.Default()}
	tag := strings.ReplaceAll(uuid.NewString(), "-", "")[:10]
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}

	users := pgrepo.NewUserRepository(db, logger)
	kbRepo := pgrepo.NewKnowledgeBaseRepository(db, &config.Config{CaddyAPI: fakeCaddy(t)}, logger, nil)
	admin := &domain.User{ID: uuid.NewString(), Account: "ipdb-admin-" + tag, Password: "Passw0rd!", Role: consts.UserRoleAdmin}
	must(users.CreateUser(ctx, admin, consts.LicenseEditionFree))
	authCtx := context.WithValue(ctx, domain.CtxAuthInfoKey, &domain.CtxAuthInfo{UserId: admin.ID})
	kb := &domain.KnowledgeBase{ID: uuid.NewString(), Name: "IPDB " + tag, AccessSettings: domain.AccessSettings{
		Ports: []int{80}, Hosts: []string{"ipdb-" + tag + ".example.com"}, BaseURL: "https://ipdb-" + tag + ".example.com",
	}}
	must(kbRepo.CreateKnowledgeBase(authCtx, domain.GetBaseEditionLimitation(ctx).MaxKb, kb))
	t.Cleanup(func() { _ = kbRepo.DeleteKnowledgeBase(context.Background(), kb.ID) })
	must(db.WithContext(ctx).Create(&domain.Setting{KBID: kb.ID, Key: domain.SettingBlockWords, Value: []byte(`{"words":["禁止词"]}`)}).Error)

	modelRepo := pgrepo.NewModelRepository(db, logger)
	if _, err := modelRepo.GetChatModel(ctx); errors.Is(err, gorm.ErrRecordNotFound) {
		m := &domain.Model{ID: uuid.NewString(), Provider: "OpenAI", Model: "test-model", BaseURL: "http://127.0.0.1:1/v1", Type: domain.ModelTypeChat, IsActive: true}
		must(modelRepo.Create(ctx, m))
		t.Cleanup(func() { _ = db.WithContext(context.Background()).Delete(&domain.Model{}, "id = ?", m.ID).Error })
	} else {
		must(err)
	}

	authRepo := pgrepo.NewAuthRepo(db, logger, rdb)
	ipRepo := ipdbrepo.NewIPAddressRepo(ipdb.NewFromBytes([]byte("version https://git-lfs.github.com/spec/v1\noid sha256:867b619b567f51bb9dd3c384a4cbf7c33e71a178aa58f13201499aadaf2cf78e\nsize 11070083\n"), logger), logger)
	convRepo := pgrepo.NewConversationRepository(db, logger)
	nodeRepo := pgrepo.NewNodeRepository(db, logger)
	access := NewShareAccessUsecase(nodeRepo, authRepo, convRepo, logger)
	conversations := NewConversationUsecase(convRepo, nodeRepo, cacherepo.NewGeoCache(rdb, db, logger), logger, ipRepo, authRepo, access)
	models := NewModelUsecase(modelRepo, nodeRepo, nil, nil, logger, &config.Config{}, kbRepo, pgrepo.NewSystemSettingRepo(db, logger))
	chat, err := NewChatUsecase(nil, kbRepo, conversations, models, pgrepo.NewAppRepository(db, logger), pgrepo.NewBlockWordRepo(db, logger), nodeRepo, authRepo, logger, access)
	must(err)

	ch, err := chat.Chat(ctx, &domain.ChatRequest{KBID: kb.ID, AppType: domain.AppTypeWeb, Message: "这里有禁止词吗", RemoteIP: "8.8.8.8"})
	must(err)
	events := drain(t, ch)
	var conversationID string
	for _, ev := range events {
		if ev.Type == "conversation_id" {
			conversationID = ev.Content
		}
	}
	last := events[len(events)-1]
	if conversationID == "" || last.Type != "error" || !strings.Contains(last.Content, "敏感词") {
		t.Fatalf("events %+v", events)
	}
	detail, err := conversations.GetConversationDetail(ctx, kb.ID, conversationID)
	must(err)
	if detail.IPAddress == nil || detail.IPAddress.Country != "未知地址" {
		t.Fatalf("conversation address %+v", detail.IPAddress)
	}
}
