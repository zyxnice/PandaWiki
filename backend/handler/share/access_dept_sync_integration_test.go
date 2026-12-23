//go:build integration

package share

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/pkg/wecomauth/wecomtest"
	pgrepo "github.com/chaitin/panda-wiki/repo/pg"
	"github.com/chaitin/panda-wiki/usecase"
)

// What the department synchronization changes is in effect at the front-end
// exits at once, without a new login: a document granted to a department
// opens for its members and those of its sub-departments; it closes for
// whoever leaves or moves away; a department that is gone leaves it closed to
// everybody, never open; and it opens again when the department is back.
func TestIntegrationAccessDeptSync(t *testing.T) {
	env := newAccessEnv(t)
	kb := env.k1.ID
	env.corp.Update(func(c *wecomtest.Corp) {
		c.Departments[20] = wecomtest.Department{Name: "研发", Parent: 1}
		c.Departments[21] = wecomtest.Department{Name: "后端", Parent: 20}
		c.Departments[30] = wecomtest.Department{Name: "市场", Parent: 1}
		c.Departments[31] = wecomtest.Department{Name: "销售", Parent: 1}
		c.Members["sub"] = &wecomtest.Member{Name: "后端甲", Status: 1, Departments: []int64{21}}
		c.Members["direct"] = &wecomtest.Member{Name: "研发乙", Status: 1, Departments: []int64{20}}
		c.Members["other"] = &wecomtest.Member{Name: "市场丙", Status: 1, Departments: []int64{30}}
		for i := range 5 {
			c.Members[fmt.Sprintf("m%d", i)] = &wecomtest.Member{Name: "市场", Status: 1, Departments: []int64{30}}
		}
	})
	env.must(env.db.Model(&domain.KnowledgeBase{}).Where("id = ?", kb).
		Update("access_settings", domain.AccessSettings{SourceType: consts.SourceTypeWeCom, EnterpriseAuth: domain.EnterpriseAuth{Enabled: true}}).Error)
	repo := pgrepo.NewWecomDeptSyncRepo(env.db, env.logger)
	sync := usecase.NewWecomDeptSyncTester(repo, env.rdb, env.wecom, env.nodeUC, env.logger)
	t.Cleanup(func() {
		env.db.Where("kb_id = ?", kb).Delete(&domain.WecomDeptSync{})
		env.db.Where("kb_id = ?", kb).Delete(&domain.WecomDeptGroup{})
	})
	_, _, err := repo.SetEnabled(env.ctx, kb, true, "")
	env.must(err)
	round := func(what string, change func(c *wecomtest.Corp)) {
		t.Helper()
		env.corp.Update(change)
		sync.Hourly()
		s, err := sync.Status(env.ctx, kb)
		env.must(err)
		if s.Status != domain.WecomDeptSyncStatusSuccess {
			t.Fatalf("%s: %+v", what, s)
		}
	}
	round("first", func(*wecomtest.Corp) {})

	var dept domain.AuthGroup
	env.must(env.db.Where("kb_id = ? AND sync_id = '20'", kb).First(&dept).Error)
	// document C, closed until now, for the department only
	doc := env.node["C"]
	env.must(env.db.Model(&domain.Node{}).Where("id = ?", doc).Update("permissions", perms(pPartial, pPartial, pPartial)).Error)
	for _, perm := range domain.NodePermNames {
		env.must(env.db.Create(&domain.NodeAuthGroup{NodeID: doc, AuthGroupID: int(dept.ID), Perm: perm}).Error)
	}
	people := []string{"sub", "direct", "other"}
	ids := map[string]uint{}
	for _, p := range people {
		var a domain.Auth
		env.must(env.db.Where("kb_id = ? AND union_id = ? AND source_type = 'wecom'", kb, p).First(&a).Error)
		ids[p] = a.ID
		env.loginWecom(p, kb, a.ID, p)
	}
	env.loginWecom("jia", kb, env.auth["jia"], "m0") // in manual groups, not in the department
	want := func(what string, open ...string) {
		t.Helper()
		allowed := map[string]bool{}
		for _, p := range open {
			allowed[p] = true
		}
		for _, p := range append([]string{"jia", ""}, people...) {
			list := env.do(http.MethodGet, "/share/v1/node/list", kb, p, "").Body.String()
			detail := env.do(http.MethodGet, "/share/v1/node/detail?id="+doc, kb, p, "").Body.String()
			found := "nothing"
			if id := ids[p]; id != 0 {
				resp, err := env.chatUC.Search(env.ctx, &domain.ChatSearchReq{KBID: kb, Message: "q", AuthUserID: id})
				env.must(err)
				b, _ := json.Marshal(resp)
				found = string(b)
			}
			if allowed[p] {
				env.assertHas(what+": list of "+p, list, mk(env.tag, "C", "title"))
				env.assertHas(what+": document for "+p, detail, mk(env.tag, "C", "content"))
				env.assertHas(what+": search of "+p, found, mk(env.tag, "C", "title"))
				continue
			}
			env.assertNone(what+": list of "+p, list, "C")
			env.assertNone(what+": document for "+p, detail, "C")
			env.assertNone(what+": search of "+p, found, "C")
		}
	}
	want("granted to the department", "sub", "direct")

	round("sub-department moved away", func(c *wecomtest.Corp) { c.Departments[21] = wecomtest.Department{Name: "后端", Parent: 30} })
	want("sub-department moved away", "direct")
	round("moved back", func(c *wecomtest.Corp) { c.Departments[21] = wecomtest.Department{Name: "后端", Parent: 20} })
	want("moved back", "sub", "direct")
	round("disabled in WeCom", func(c *wecomtest.Corp) { c.Members["direct"].Status = 2 })
	want("disabled in WeCom", "sub")
	round("active again", func(c *wecomtest.Corp) { c.Members["direct"].Status = 1 })
	round("department gone", func(c *wecomtest.Corp) {
		delete(c.Departments, 20)
		c.Departments[21] = wecomtest.Department{Name: "后端", Parent: 1}
		c.Members["direct"].Departments = []int64{21}
	})
	want("only a department that is gone")
	round("department back", func(c *wecomtest.Corp) {
		c.Departments[20] = wecomtest.Department{Name: "研发", Parent: 1}
		c.Members["direct"].Departments = []int64{20}
	})
	want("department back", "direct")
	_, _, err = repo.SetEnabled(env.ctx, kb, false, "")
	env.must(err)
	want("switched off")
}
