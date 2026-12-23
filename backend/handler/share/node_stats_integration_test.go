//go:build integration

package share

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/utils"
)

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
	views := func() int64 {
		t.Helper()
		rec := env.do(http.MethodGet, "/share/v1/node/detail?id="+doc, env.k0.ID, "", "")
		var resp struct {
			Success bool `json:"success"`
			Data    struct {
				PV int64 `json:"pv"`
			} `json:"data"`
		}
		if json.Unmarshal(rec.Body.Bytes(), &resp) != nil || !resp.Success {
			t.Fatalf("detail: %d %s", rec.Code, rec.Body.String())
		}
		return resp.Data.PV
	}
	if got := views(); got != 0 {
		t.Fatalf("not turned on: %d page views in the response", got)
	}
	var web domain.App
	env.must(env.db.Where("kb_id = ? AND type = ?", env.k0.ID, domain.AppTypeWeb).First(&web).Error)
	web.Settings.StatsSetting.PVEnable = true
	env.must(env.db.Model(&domain.App{}).Where("id = ?", web.ID).Update("settings", web.Settings).Error)
	if got := views(); got != 42 {
		t.Fatalf("%d page views, want the 40 up to yesterday and today's 2", got)
	}
}
