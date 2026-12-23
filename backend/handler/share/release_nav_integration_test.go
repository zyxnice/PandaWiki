//go:build integration

package share

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/domain"
	pgrepo "github.com/chaitin/panda-wiki/repo/pg"
)

// The nav block of the custom home page shows the navs of the live release,
// like the catalog: a nav left out of it is not there, a renamed one keeps
// its published name, a moved document stays where the site has it.
func TestIntegrationReleaseNavHomePage(t *testing.T) {
	env := newAccessEnv(t)
	kb := env.k0.ID
	navs := pgrepo.NewNavRepository(env.db, env.logger)
	kbs := pgrepo.NewKnowledgeBaseRepository(env.db, &config.Config{}, env.logger, nil)
	var old domain.Nav
	env.must(env.db.Where("kb_id = ?", kb).First(&old).Error)
	other := &domain.Nav{ID: uuid.NewString(), KbID: kb, Name: "别人的新栏目", CreatedAt: time.Now(), UpdatedAt: time.Now()}
	env.must(navs.Create(env.ctx, other, nil))
	doc := func(nav string) string {
		id := uuid.NewString()
		now := time.Now()
		env.must(env.db.Create(&domain.Node{ID: id, KBID: kb, NavId: nav, Type: domain.NodeTypeDocument, Name: "doc-" + id[:8], Content: "x",
			Permissions: perms(pOpen, pOpen, pOpen), CreatedAt: now, UpdatedAt: now, EditTime: now}).Error)
		return id
	}
	release := func(ticked []string, nodeIDs ...string) {
		t.Helper()
		_, err := pgrepo.NewNodeRepository(env.db, env.logger).CreateNodeReleases(env.ctx, kb, "u", nodeIDs)
		env.must(err)
		env.must(kbs.CreateKBReleaseWithNavs(env.ctx, &domain.KBRelease{ID: uuid.NewString(), KBID: kb, Tag: "v", CreatedAt: time.Now()}, ticked))
	}
	var app domain.App
	env.must(env.db.Where("kb_id = ? AND type = ?", kb, domain.AppTypeWeb).First(&app).Error)
	app.Settings.WebAppLandingConfigs = []domain.WebAppLandingConfig{{Type: "nav_doc", NavDocConfig: &domain.NavDocConfig{NavIds: []string{other.ID, old.ID}}}}
	env.must(env.db.Model(&domain.App{}).Where("id = ?", app.ID).Update("settings", app.Settings).Error)

	// the block as "nav:documents nav:documents"; every nav in it is also in
	// the site's nav list, with the same documents as in the catalog
	block := func() string {
		t.Helper()
		var info struct {
			Data domain.AppInfoResp `json:"data"`
		}
		body := env.do(http.MethodGet, "/share/v1/app/web/info", kb, "", "").Body.String()
		env.must(json.Unmarshal([]byte(body), &info))
		if len(info.Data.Settings.WebAppLandingConfigs) != 1 {
			t.Fatalf("web/info: %s", body)
		}
		var out []string
		for _, n := range info.Data.Settings.WebAppLandingConfigs[0].Nodes {
			var ids []string
			for _, d := range n.RecommendNodes {
				ids = append(ids, d.ID)
			}
			slices.Sort(ids)
			out = append(out, n.NavName+":"+strings.Join(ids, ","))
		}
		return strings.Join(out, " ")
	}
	want := func(what string, parts ...string) {
		t.Helper()
		if got := block(); got != strings.Join(parts, " ") {
			t.Fatalf("%s: the home page shows %q, want %q", what, got, strings.Join(parts, " "))
		}
	}
	nav := func(name string, ids ...string) string {
		slices.Sort(ids)
		return name + ":" + strings.Join(ids, ",")
	}

	d0, d1, d2, dn := env.node["D0"], doc(old.ID), doc(old.ID), doc(other.ID)
	release([]string{}, d1, d2)
	want("new nav not ticked", nav(old.Name, d0, d1, d2))

	// renamed, one document moved into the new nav: not on the site yet
	env.must(navs.Update(env.ctx, kb, old.ID, "没弄好的新名字"))
	env.must(env.db.Model(&domain.Node{}).Where("id = ?", d2).Update("nav_id", other.ID).Error)
	want("not released", nav(old.Name, d0, d1, d2))
	release([]string{})
	want("released, nothing ticked", nav(old.Name, d0, d1, d2))

	// ticked: as in the console, in the order of the block's settings
	release([]string{other.ID, old.ID}, dn)
	want("ticked", nav("别人的新栏目", d2, dn), nav("没弄好的新名字", d0, d1))

	// deleted, but still on the site
	env.must(navs.Delete(env.ctx, kb, other.ID))
	want("deleted, not released", nav("别人的新栏目", d2, dn), nav("没弄好的新名字", d0, d1))
}
