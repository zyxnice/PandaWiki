//go:build integration

package usecase

import (
	"context"
	"errors"
	"log/slog"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/pkg/bot/dingtalk"
	pgrepo "github.com/chaitin/panda-wiki/repo/pg"
	"github.com/chaitin/panda-wiki/store/cache"
)

// PUT /api/v1/app runs ValidateUpdateApp then UpdateApp (handler/v1/app.go)
// with the kb_id the middleware checked and the app id from the query.
func updateAppLikeHandler(ctx context.Context, u *AppUsecase, id string, req *domain.UpdateAppReq) error {
	app, err := u.ValidateUpdateApp(ctx, id, req)
	if err != nil {
		return err
	}
	return u.UpdateApp(ctx, app, req)
}

func TestIntegrationUpdateAppScopedToKB(t *testing.T) {
	db := newE2EDB(t)
	mr := miniredis.RunT(t)
	rdb, err := cache.NewCache(&config.Config{Redis: config.RedisConfig{Addr: mr.Addr(), KeyPrefix: "pandawiki:"}})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	logger := &log.Logger{Logger: slog.Default()}
	apps := pgrepo.NewAppRepository(db, logger)
	auths := pgrepo.NewAuthRepo(db, logger, rdb)
	u := &AppUsecase{
		repo: apps, authRepo: auths, logger: logger, cache: rdb,
		dingTalkBots: map[string]*dingtalk.DingTalkClient{},
	}

	kbA, kbB := uuid.NewString(), uuid.NewString()
	t.Cleanup(func() {
		db.Where("kb_id IN ?", []string{kbA, kbB}).Delete(&domain.App{})
		db.Where("kb_id IN ?", []string{kbA, kbB}).Delete(&domain.Auth{})
	})
	off := false
	appA := &domain.App{ID: uuid.NewString(), KBID: kbA, Name: "a", Type: domain.AppTypeDingTalkBot, Settings: domain.AppSettings{Title: "A", DingTalkBotIsEnabled: &off}}
	appB := &domain.App{ID: uuid.NewString(), KBID: kbB, Name: "b", Type: domain.AppTypeDingTalkBot, Settings: domain.AppSettings{Title: "B", DingTalkBotIsEnabled: &off}}
	for _, a := range []*domain.App{appA, appB} {
		if err := db.WithContext(ctx).Create(a).Error; err != nil {
			t.Fatal(err)
		}
	}
	// a running bot of B (never started: its context shows a stop)
	botCtx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	botB, err := dingtalk.NewDingTalkClient(botCtx, cancel, "id", "secret", "", logger, nil)
	if err != nil {
		t.Fatal(err)
	}
	u.dingTalkBots[appB.ID] = botB

	countAuths := func(kb string) int64 {
		var n int64
		if err := db.Model(&domain.Auth{}).Where("kb_id = ?", kb).Count(&n).Error; err != nil {
			t.Fatal(err)
		}
		return n
	}
	on := true

	// permission on A, app id of B: refused, nothing of B changes
	err = updateAppLikeHandler(ctx, u, appB.ID, &domain.UpdateAppReq{
		KbID: kbA, Name: ptrTo("x"),
		Settings: &domain.AppSettings{Title: "changed", DingTalkBotIsEnabled: &on},
	})
	if !errors.Is(err, domain.ErrAppNotFound) {
		t.Fatalf("update of another knowledge base's app: got %v, want ErrAppNotFound", err)
	}
	if n := countAuths(kbB); n != 0 {
		t.Fatalf("%d auths written in B", n)
	}
	var gotB domain.App
	if err := db.Where("id = ?", appB.ID).First(&gotB).Error; err != nil {
		t.Fatal(err)
	}
	if gotB.Name != "b" || gotB.Settings.Title != "B" || gotB.Settings.DingTalkBotIsEnabled == nil || *gotB.Settings.DingTalkBotIsEnabled {
		t.Fatalf("B's app changed: %+v", gotB)
	}
	if botCtx.Err() != nil || u.dingTalkBots[appB.ID] != botB {
		t.Fatal("B's bot was stopped or replaced")
	}

	// the repository refuses too
	if err := apps.UpdateApp(ctx, appB.ID, kbA, &domain.UpdateAppReq{Name: ptrTo("x")}); err == nil {
		t.Fatal("repo.UpdateApp of another knowledge base's app succeeded")
	}
	if err := apps.UpdateApp(ctx, appB.ID, kbA, &domain.UpdateAppReq{}); err == nil {
		t.Fatal("empty repo.UpdateApp of another knowledge base's app succeeded")
	}

	// own app: saving the same values twice succeeds (matched rows, not
	// changed rows), enabling the bot creates A's bot auth
	same := &domain.UpdateAppReq{KbID: kbA, Name: ptrTo("a2"), Settings: &domain.AppSettings{Title: "A2", DingTalkBotIsEnabled: &on}}
	for i := 0; i < 2; i++ {
		if err := updateAppLikeHandler(ctx, u, appA.ID, same); err != nil {
			t.Fatalf("save %d of own app: %v", i+1, err)
		}
	}
	if err := apps.UpdateApp(ctx, appA.ID, kbA, &domain.UpdateAppReq{Name: ptrTo("a2")}); err != nil {
		t.Fatalf("repo save of unchanged name: %v", err)
	}
	if n := countAuths(kbA); n != 1 {
		t.Fatalf("A has %d auths, want 1", n)
	}
	if a, _ := auths.GetAuthByKBIDAndSourceType(ctx, kbA, consts.SourceTypeDingtalkBot); a == nil {
		t.Fatal("A's bot auth missing")
	}

	// name only (no settings): no nil dereference
	if err := updateAppLikeHandler(ctx, u, appA.ID, &domain.UpdateAppReq{KbID: kbA, Name: ptrTo("a3")}); err != nil {
		t.Fatalf("name-only update: %v", err)
	}
	var gotA domain.App
	if err := db.Where("id = ?", appA.ID).First(&gotA).Error; err != nil || gotA.Name != "a3" || gotA.Settings.Title != "A2" {
		t.Fatalf("A after name-only update: %+v (%v)", gotA, err)
	}
}

func ptrTo[T any](v T) *T { return &v }
