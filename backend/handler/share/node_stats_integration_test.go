//go:build integration

package share

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/utils"
)

// showPageViews turns the page views on in the app settings of K0.
func (env *accessEnv) showPageViews() {
	env.t.Helper()
	var web domain.App
	env.must(env.db.Where("kb_id = ? AND type = ?", env.k0.ID, domain.AppTypeWeb).First(&web).Error)
	web.Settings.StatsSetting.PVEnable = true
	env.must(env.db.Model(&domain.App{}).Where("id = ?", web.ID).Update("settings", web.Settings).Error)
}

// pageViews opens a document of K0 and returns the page views in it.
func (env *accessEnv) pageViews(doc string) int64 {
	env.t.Helper()
	rec := env.do(http.MethodGet, "/share/v1/node/detail?id="+doc, env.k0.ID, "", "")
	var resp struct {
		Success bool `json:"success"`
		Data    struct {
			PV int64 `json:"pv"`
		} `json:"data"`
	}
	if json.Unmarshal(rec.Body.Bytes(), &resp) != nil || !resp.Success {
		env.t.Errorf("detail: %d %s", rec.Code, rec.Body.String())
	}
	return resp.Data.PV
}

// The page views of a document are shown on its page once they are turned
// on in the app settings; other knowledge bases' visits are not counted.
func TestIntegrationNodePageViews(t *testing.T) {
	env := newAccessEnv(t)
	doc := env.node["D0"]
	t.Cleanup(func() {
		env.db.Where("node_id = ?", doc).Delete(&domain.StatPage{})
		env.db.Where("node_id = ?", doc).Delete(&domain.NodeStats{})
	})
	env.must(env.db.Create(&domain.NodeStats{NodeID: doc, PV: 40}).Error)
	for _, kb := range []string{env.k0.ID, env.k0.ID, env.k1.ID} {
		env.must(env.db.Create(&domain.StatPage{KBID: kb, NodeID: doc, SessionID: uuid.NewString(), Scene: domain.StatPageSceneNodeDetail, CreatedAt: time.Now()}).Error)
	}
	// yesterday's visits are already in node_stats
	now := utils.Now()
	yesterday := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()).Add(-time.Minute)
	env.must(env.db.Create(&domain.StatPage{KBID: env.k0.ID, NodeID: doc, SessionID: uuid.NewString(), Scene: domain.StatPageSceneNodeDetail, CreatedAt: yesterday}).Error)
	if got := env.pageViews(doc); got != 0 {
		t.Fatalf("not turned on: %d page views in the response", got)
	}
	env.showPageViews()
	if got := env.pageViews(doc); got != 42 {
		t.Fatalf("%d page views, want the 40 up to yesterday and today's 2", got)
	}
}

// Opening a document does not count its visits every time: the readers of
// about a minute share one count.
func TestIntegrationNodePageViewsCountedOnce(t *testing.T) {
	env := newAccessEnv(t)
	doc := env.node["D0"]
	t.Cleanup(func() { env.db.Where("node_id = ?", doc).Delete(&domain.StatPage{}) })
	env.showPageViews()
	visit := func() {
		t.Helper()
		env.must(env.db.Create(&domain.StatPage{KBID: env.k0.ID, NodeID: doc, SessionID: uuid.NewString(), Scene: domain.StatPageSceneNodeDetail, CreatedAt: time.Now()}).Error)
	}
	visit()
	var counts atomic.Int32
	env.must(env.db.Callback().Query().After("gorm:query").Register("it:count_visits", func(tx *gorm.DB) {
		// DryRun: gorm only builds a part of the statement
		if !tx.DryRun && strings.Contains(tx.Statement.SQL.String(), "stat_pages") {
			counts.Add(1)
		}
	}))
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if got := env.pageViews(doc); got != 1 {
				t.Errorf("%d page views, want 1", got)
			}
		}()
	}
	wg.Wait()
	visit()
	// the admin's page of the document uses the same count
	node, err := env.nodeUC.GetNodeByKBID(env.ctx, doc, env.k0.ID, "raw")
	env.must(err)
	if node.PV != 1 {
		t.Errorf("admin page: %d page views", node.PV)
	}
	if n := counts.Load(); n != 1 {
		t.Fatalf("the visits were counted %d times", n)
	}

	// a document that cannot be counted opens without the number
	other := env.node["D"]
	env.must(env.db.Callback().Query().Before("gorm:query").Register("it:fail_visits", func(tx *gorm.DB) {
		if tx.Statement.Table == "node_stats" {
			_ = tx.AddError(errors.New("read failed"))
		}
	}))
	if node, err := env.nodeUC.GetNodeByKBID(env.ctx, other, env.k1.ID, "raw"); err != nil || node.ID != other {
		t.Fatalf("document whose visits cannot be counted: %+v, %v", node, err)
	}
}

// A document opens without its page views when counting them is slow, for
// readers and in the admin console; they are shown once they are counted.
func TestIntegrationNodePageViewsSlow(t *testing.T) {
	env := newAccessEnv(t)
	doc := env.node["D0"]
	t.Cleanup(func() { env.db.Where("node_id = ?", doc).Delete(&domain.StatPage{}) })
	env.showPageViews()
	env.must(env.db.Create(&domain.StatPage{KBID: env.k0.ID, NodeID: doc, SessionID: uuid.NewString(), Scene: domain.StatPageSceneNodeDetail, CreatedAt: time.Now()}).Error)
	var counts atomic.Int32
	counted := make(chan struct{})
	env.must(env.db.Callback().Query().Before("gorm:query").Register("it:slow_visits", func(tx *gorm.DB) {
		if tx.Statement.Table == "node_stats" {
			counts.Add(1)
			select {
			case <-counted:
			case <-time.After(5 * time.Second):
			}
		}
	}))
	opened := func(what string, open func()) {
		t.Helper()
		start := time.Now()
		open()
		if took := time.Since(start); took > 2*time.Second {
			t.Errorf("%s opened after %v", what, took)
		}
	}
	var wg sync.WaitGroup
	for range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			opened("the page", func() {
				if got := env.pageViews(doc); got != 0 {
					t.Errorf("%d page views before they are counted", got)
				}
			})
		}()
	}
	wg.Wait()
	opened("the admin page", func() {
		if node, err := env.nodeUC.GetNodeByKBID(env.ctx, doc, env.k0.ID, "raw"); err != nil || node.ID != doc || node.PV != 0 {
			t.Errorf("admin page: %+v, %v", node, err)
		}
	})
	close(counted)
	deadline := time.Now().Add(5 * time.Second)
	for env.pageViews(doc) != 1 {
		if time.Now().After(deadline) {
			t.Fatal("no page views after they were counted")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if n := counts.Load(); n != 1 {
		t.Errorf("counted %d times", n)
	}
}
