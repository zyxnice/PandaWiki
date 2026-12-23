//go:build integration

package pg

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
)

// The block words and prompts of a knowledge base, on PostgreSQL and MySQL
// (see all_repos_integration_test.go for how to run).

// blockedBy runs the question check the way the chat does; "" when nothing is
// blocked.
func blockedBy(t *testing.T, r *BlockWordRepo, kbID, text string) string {
	t.Helper()
	filter, err := r.GetBlockWordFilter(context.Background(), kbID)
	must(t, err)
	if filter == nil {
		return ""
	}
	if err := filter.DFA.Check(text); err != nil {
		return err.Error()
	}
	return ""
}

func TestIntegrationBlockWords(t *testing.T) {
	db := newIntegrationDB(t)
	ctx := context.Background()
	kb, other := "kb-words-"+uuid.NewString(), "kb-words-"+uuid.NewString()
	t.Cleanup(func() { db.Where("kb_id IN ?", []string{kb, other}).Delete(&domain.Setting{}) })
	// two repos on one database: two processes (a rolling update)
	logger := &log.Logger{Logger: slog.Default()}
	here, there := NewBlockWordRepo(db, logger), NewBlockWordRepo(db, logger)

	// words stored before this process started: used at the first question,
	// without anything having been loaded at startup
	must(t, db.Create(&domain.Setting{KBID: kb, Key: domain.SettingBlockWords, Value: []byte(`{"words":["旧词"]}`)}).Error)
	for name, r := range map[string]*BlockWordRepo{"here": here, "there": there} {
		if blockedBy(t, r, kb, "这里有旧词") == "" {
			t.Fatalf("%s: a word that was already stored is not used", name)
		}
		if got := blockedBy(t, r, other, "这里有旧词"); got != "" {
			t.Fatalf("%s: another knowledge base is filtered: %s", name, got)
		}
	}

	// saved here: applies here at once, replaces the old words, and there
	// within blockWordsMaxAge
	must(t, here.SaveBlockWords(ctx, kb, []string{"新词", "Abc"}))
	if blockedBy(t, here, kb, "这里有新词") == "" || blockedBy(t, here, kb, "这里有旧词") != "" {
		t.Fatal("the saved list does not apply at once")
	}
	if blockedBy(t, here, kb, "Abc") == "" || blockedBy(t, here, kb, "abc") != "" || blockedBy(t, here, kb, "Ａbc") != "" {
		t.Fatal("matching distinguishes upper and lower case, half and full width")
	}
	if got := mustRet[[]string](t)(here.GetBlockWords(ctx, kb)); !slices.Equal(got, []string{"新词", "Abc"}) {
		t.Fatalf("stored %v", got)
	}
	waitFor := func(what string, ok func() bool) {
		t.Helper()
		for start := time.Now(); !ok(); time.Sleep(50 * time.Millisecond) {
			if time.Since(start) > blockWordsMaxAge+3*time.Second {
				t.Fatalf("%s: the other process still uses the old list after %v", what, time.Since(start))
			}
		}
	}
	waitFor("save", func() bool {
		return blockedBy(t, there, kb, "这里有新词") != "" && blockedBy(t, there, kb, "这里有旧词") == ""
	})

	// cleared: no word is left here at once, and there within the same time
	must(t, here.SaveBlockWords(ctx, kb, nil))
	if got := blockedBy(t, here, kb, "这里有新词Abc旧词"); got != "" {
		t.Fatalf("cleared list still filters: %s", got)
	}
	var stored domain.Setting
	must(t, db.Where(map[string]any{"kb_id": kb, "key": domain.SettingBlockWords}).First(&stored).Error)
	if v := strings.ReplaceAll(string(stored.Value), " ", ""); v != `{"words":[]}` {
		t.Fatalf("cleared list is stored as %s", stored.Value)
	}
	waitFor("clear", func() bool { return blockedBy(t, there, kb, "这里有新词Abc旧词") == "" })

	// a list that cannot be read is an error, not "no words"
	must(t, db.Model(&domain.Setting{}).Where(map[string]any{"kb_id": kb, "key": domain.SettingBlockWords}).Update("value", []byte(`[1]`)).Error)
	if f, err := NewBlockWordRepo(db, logger).GetBlockWordFilter(ctx, kb); err == nil {
		t.Fatalf("unreadable list: %+v, no error", f)
	}
	// and saving repairs it, in the one row of the knowledge base
	must(t, here.SaveBlockWords(ctx, kb, []string{"词"}))
	var rows int64
	must(t, db.Model(&domain.Setting{}).Where(map[string]any{"kb_id": kb, "key": domain.SettingBlockWords}).Count(&rows).Error)
	if rows != 1 || blockedBy(t, here, kb, "词") == "" {
		t.Fatalf("%d rows after saving again", rows)
	}
}

// Questions do not read the word list from the database every time.
func TestIntegrationBlockWordsCached(t *testing.T) {
	db := newIntegrationDB(t)
	kb := "kb-words-" + uuid.NewString()
	reads := 0
	must(t, db.Callback().Query().After("gorm:query").Register("count_"+kb, func(*gorm.DB) { reads++ }))
	r := NewBlockWordRepo(db, &log.Logger{Logger: slog.Default()})
	for range 50 {
		blockedBy(t, r, kb, "一个问题")
	}
	if reads != 1 {
		t.Fatalf("50 questions in a row read the list %d times, want 1", reads)
	}
}

func TestIntegrationPromptSetting(t *testing.T) {
	db := newIntegrationDB(t)
	ctx := context.Background()
	kb := "kb-prompt-" + uuid.NewString()
	t.Cleanup(func() { db.Where("kb_id = ?", kb).Delete(&domain.Setting{}) })
	var logged strings.Builder
	r := NewPromptRepo(db, &log.Logger{Logger: slog.New(slog.NewTextHandler(&logged, nil))})

	// never saved: the defaults
	if p := mustRet[*domain.Prompt](t)(r.GetPrompt(ctx, kb)); *p != domain.DefaultPromptSetting() {
		t.Fatalf("default setting %+v", p)
	}
	if got := mustRet[string](t)(r.GetPromptContent(ctx, kb)); got != "" {
		t.Fatalf("default content %q", got)
	}
	if got := mustRet[string](t)(r.GetSummaryPrompt(ctx, kb)); got != domain.SystemDefaultSummaryPrompt {
		t.Fatalf("default summary prompt %q", got)
	}

	// saved, and saved again over it
	for _, p := range []domain.Prompt{
		{Content: "问答 {{.Question}}", SummaryContent: "摘要", EnablePresetReference: true},
		{Content: "第二版"},
	} {
		must(t, r.SavePrompt(ctx, kb, &p))
		if got := mustRet[*domain.Prompt](t)(r.GetPrompt(ctx, kb)); *got != p {
			t.Fatalf("saved %+v, read %+v", p, got)
		}
		if got := mustRet[string](t)(r.GetPromptContent(ctx, kb)); got != p.Content {
			t.Fatalf("content %q", got)
		}
	}
	// the summary prompt was emptied with the second save: the default again
	if got := mustRet[string](t)(r.GetSummaryPrompt(ctx, kb)); got != domain.SystemDefaultSummaryPrompt {
		t.Fatalf("summary prompt after emptying it %q", got)
	}
	// put together from the switches instead of the custom text
	must(t, r.SavePrompt(ctx, kb, &domain.Prompt{Content: "第二版", EnablePreset: true}))
	if got := mustRet[string](t)(r.GetPromptContent(ctx, kb)); strings.Contains(got, "第二版") || domain.CheckSystemPrompt(got) != nil {
		t.Fatalf("preset prompt %q", got)
	}

	// a stored value that is not a prompt setting: the defaults, and a log
	must(t, db.Model(&domain.Setting{}).Where(map[string]any{"kb_id": kb, "key": domain.SettingKeySystemPrompt}).Update("value", []byte(`{"content":5,"summary_content":"x"}`)).Error)
	logged.Reset()
	if got := mustRet[string](t)(r.GetPromptContent(ctx, kb)); got != "" || !strings.Contains(logged.String(), kb) {
		t.Fatalf("unreadable setting: content %q, log %q", got, logged.String())
	}
	if got := mustRet[string](t)(r.GetSummaryPrompt(ctx, kb)); got != domain.SystemDefaultSummaryPrompt {
		t.Fatalf("unreadable setting: summary prompt %q", got)
	}
}
