//go:build integration

package pg

import (
	"bytes"
	"errors"
	stdlog "log"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/store/pg"
)

// TestIntegrationOpenAIBotRepo: FindAppByKBIDAndType and UpdateOpenAIBot
// against PostgreSQL or MySQL.
func TestIntegrationOpenAIBotRepo(t *testing.T) {
	e := newITEnv(t)
	ctx := e.ctx
	r := NewAppRepository(e.db, e.logger)
	kb, other := uuid.NewString(), uuid.NewString()
	t.Cleanup(func() { e.db.Where("kb_id IN ?", []string{kb, other}).Delete(&domain.App{}) })
	count := func() (n int64) {
		must(t, e.db.Model(&domain.App{}).Where("kb_id IN ?", []string{kb, other}).Count(&n).Error)
		return n
	}

	// finding writes nothing
	if app, err := r.FindAppByKBIDAndType(ctx, kb, domain.AppTypeOpenAIAPI); app != nil || err != nil || count() != 0 {
		t.Fatalf("missing app: %+v %v, %d rows", app, err, count())
	}
	now := time.Now()
	add := func(kb string, typ domain.AppType, s domain.AppSettings) string {
		id := uuid.NewString()
		must(t, e.db.Create(&domain.App{ID: id, KBID: kb, Name: "机器人", Type: typ, Settings: s, CreatedAt: now, UpdatedAt: now}).Error)
		return id
	}
	id := add(kb, domain.AppTypeOpenAIAPI, domain.AppSettings{Title: "保留", OpenAIAPIBotSettings: domain.OpenAIAPIBotSettings{SecretKey: "k1"}})
	web := add(kb, domain.AppTypeWeb, domain.AppSettings{Title: "站点"})
	add(other, domain.AppTypeOpenAIAPI, domain.AppSettings{OpenAIAPIBotSettings: domain.OpenAIAPIBotSettings{SecretKey: "other"}})
	get := func() *domain.App {
		t.Helper()
		app, err := r.FindAppByKBIDAndType(ctx, kb, domain.AppTypeOpenAIAPI)
		must(t, err)
		if app == nil || app.ID != id || app.KBID != kb {
			t.Fatalf("found %+v", app)
		}
		return app
	}
	if get().Settings.OpenAIAPIBotSettings.SecretKey != "k1" {
		t.Fatal("app of another knowledge base or type found")
	}

	// change sees what is stored, the rest is kept
	enable := func(s *domain.OpenAIAPIBotSettings) error { s.IsEnabled = true; return nil }
	name := "新名称"
	before, after, err := r.UpdateOpenAIBot(ctx, id, kb, &name, enable)
	must(t, err)
	app := get()
	if before.IsEnabled || before.SecretKey != "k1" || !after.IsEnabled || after.SecretKey != "k1" ||
		app.Settings.OpenAIAPIBotSettings != after || app.Settings.Title != "保留" || app.Name != name {
		t.Fatalf("before %+v after %+v stored %+v", before, after, app)
	}
	// saving the same again is no error (MySQL reports 0 changed rows)
	_, _, err = r.UpdateOpenAIBot(ctx, id, kb, nil, enable)
	must(t, err)
	if get().Name != name {
		t.Fatal("name lost")
	}
	// refused by change: nothing stored
	refused := errors.New("refused")
	if _, _, err := r.UpdateOpenAIBot(ctx, id, kb, nil, func(s *domain.OpenAIAPIBotSettings) error { s.SecretKey = ""; return refused }); !errors.Is(err, refused) {
		t.Fatalf("change's error: %v", err)
	}
	if get().Settings.OpenAIAPIBotSettings != after {
		t.Fatal("refused change stored")
	}
	// another knowledge base, another type, unknown
	for _, c := range [][2]string{{id, other}, {web, kb}, {uuid.NewString(), kb}} {
		if _, _, err := r.UpdateOpenAIBot(ctx, c[0], c[1], nil, enable); !errors.Is(err, gorm.ErrRecordNotFound) {
			t.Fatalf("%v: %v", c, err)
		}
	}

	// two at the same time: neither overwrites the other's part
	for range 20 {
		key := uuid.NewString()
		must(t, e.db.Model(&domain.App{}).Where("id = ?", id).Update("settings", &domain.AppSettings{OpenAIAPIBotSettings: domain.OpenAIAPIBotSettings{SecretKey: "old"}}).Error)
		var wg sync.WaitGroup
		for _, change := range []func(*domain.OpenAIAPIBotSettings) error{
			enable,
			func(s *domain.OpenAIAPIBotSettings) error { s.SecretKey = key; return nil },
		} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if _, _, err := r.UpdateOpenAIBot(ctx, id, kb, nil, change); err != nil {
					t.Errorf("concurrent change: %v", err)
				}
			}()
		}
		wg.Wait()
		if s := get().Settings.OpenAIAPIBotSettings; !s.IsEnabled || s.SecretKey != key {
			t.Fatalf("a concurrent change was lost: %+v", s)
		}
	}

	// slow or failing statements are logged without the settings
	var buf bytes.Buffer
	lr := NewAppRepository(&pg.DB{DB: e.db.Session(&gorm.Session{Logger: logger.New(stdlog.New(&buf, "", 0), logger.Config{LogLevel: logger.Info})})}, e.logger)
	const secret = "k-secret-in-settings"
	_, _, err = lr.UpdateOpenAIBot(ctx, id, kb, nil, func(s *domain.OpenAIAPIBotSettings) error { s.SecretKey = secret; return nil })
	must(t, err)
	s := get().Settings
	must(t, lr.UpdateApp(ctx, id, kb, &domain.UpdateAppReq{KbID: kb, Settings: &s}))
	if !strings.Contains(buf.String(), "UPDATE") {
		t.Fatal("statements not captured")
	}
	if strings.Contains(buf.String(), secret) {
		t.Error("the key is in the SQL log")
	}
}
