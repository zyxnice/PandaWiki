//go:build integration

package http_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	v1 "github.com/chaitin/panda-wiki/handler/v1"
	"github.com/chaitin/panda-wiki/pkg/wecomauth"
	"github.com/chaitin/panda-wiki/pkg/wecomauth/wecomtest"
	pgrepo "github.com/chaitin/panda-wiki/repo/pg"
	"github.com/chaitin/panda-wiki/usecase"
)

// TestIntegrationMCPReaderConsole: the switch and the readers' keys in the
// console. Who may call the routes: TestIntegrationDeptKBRouteMatrix. A reader's
// key does not open the maintainers' MCP service.
func TestIntegrationMCPReaderConsole(t *testing.T) {
	env := newMCPEnv(t)
	cfg := &config.Config{}
	cfg.MCP.ReaderEnabled = true
	uc := usecase.NewMCPReaderUsecase(pgrepo.NewMCPReaderRepo(env.db, env.logger), pgrepo.NewKnowledgeBaseRepository(env.db, env.cfg, env.logger, nil), cfg, env.logger)
	corp := wecomtest.New()
	corp.Update(func(c *wecomtest.Corp) {
		c.Members["jia"] = &wecomtest.Member{Name: "jia", Status: 2, Departments: []int64{1}}
	})
	srv := httptest.NewServer(corp)
	t.Cleanup(srv.Close)
	wecom := usecase.NewWecomAuthUsecaseWith(config.WecomConfig{CorpID: "ww1", AgentID: "1", Secret: "s", CallbackBaseURL: "https://wiki.it.example"},
		wecomauth.New("ww1", "1", "s", srv.URL, srv.Client()), nil, nil, nil, nil, env.logger)
	v1.NewMCPReaderHandler(env.e, env.base, env.logger, env.auth, uc, wecom)
	A, B := env.kbA, env.kbB
	t.Cleanup(func() {
		for _, m := range []any{&domain.MCPReaderToken{}, &domain.MCPReaderSetting{}, &domain.Auth{}} {
			env.db.Where("kb_id IN ?", []string{A, B}).Delete(m)
		}
	})
	const base = "/api/v1/mcp_reader"
	setting := func() (s domain.MCPReaderSettingResp) {
		t.Helper()
		r := env.do(roleFull, "GET", base+"/setting?kb_id="+A, "")
		if !r.Success || json.Unmarshal(r.Data, &s) != nil {
			t.Fatalf("setting: %s", r.Body)
		}
		return s
	}
	put := func(on string) deptResp {
		return env.do(roleFull, "PUT", base+"/setting", fmt.Sprintf(`{"kb_id":%q%s}`, A, on))
	}

	// off by default; not without WeCom login
	if s := setting(); s.Enabled || !s.ServiceEnabled || s.WecomLogin {
		t.Fatalf("default: %+v", s)
	}
	if r := put(`,"enabled":true`); r.Success || !strings.HasPrefix(r.Message, domain.ErrMCPReaderNeedsWecom.Error()) {
		t.Fatalf("without WeCom login: %s", r.Body)
	}
	for _, kb := range []string{A, B} {
		env.must(env.db.Model(&domain.KnowledgeBase{}).Where("id = ?", kb).Update("access_settings",
			domain.AccessSettings{Hosts: []string{"it.example.com"}, EnterpriseAuth: domain.EnterpriseAuth{Enabled: true}, SourceType: consts.SourceTypeWeCom}).Error)
	}
	if r := put(""); r.Success {
		t.Fatalf("without a value: %s", r.Body)
	}
	if r := put(`,"enabled":true`); !r.Success || !setting().Enabled {
		t.Fatalf("switch on: %s", r.Body)
	}
	env.must(uc.SetEnabled(t.Context(), B, true, "adm"))

	newKey := func(kb, member string) *domain.MCPReaderKeyCreateResp {
		t.Helper()
		var a domain.Auth
		now := time.Now()
		env.must(env.db.Where(domain.Auth{KBID: kb, UnionID: member, SourceType: consts.SourceTypeWeCom}).
			Attrs(domain.Auth{LastLoginTime: now, CreatedAt: now, UpdatedAt: now, UserInfo: domain.AuthUserInfo{Username: "姓名" + member}}).FirstOrCreate(&a).Error)
		k, err := uc.Create(t.Context(), domain.MCPReader{KBID: kb, AuthID: a.ID, WecomUserID: member}, &domain.MCPReaderKeyCreateReq{Name: "it"})
		env.must(err)
		return k
	}
	k1, k2, inB := newKey(A, "jia"), newKey(A, "yi"), newKey(B, "jia")
	list := func() (l domain.MCPReaderKBKeysResp) {
		t.Helper()
		r := env.do(roleFull, "GET", base+"/keys?page=1&per_page=20&kb_id="+A, "")
		if !r.Success || json.Unmarshal(r.Data, &l) != nil {
			t.Fatalf("keys: %s", r.Body)
		}
		if strings.Contains(r.Body, k1.Token[15:]) || strings.Contains(r.Body, "hash") {
			t.Fatalf("the list holds the key: %s", r.Body)
		}
		return l
	}
	if l := list(); l.Total != 2 || l.Active != 2 || len(l.Data) != 2 || l.Data[1].ReaderName != "姓名jia" || l.Data[1].Status != domain.MCPTokenStatusActive {
		t.Fatalf("keys: %+v", l)
	}

	// jia left the company, which is not known before the next check
	if l := list(); l.Data[0].MemberInactive || l.Data[1].MemberInactive {
		t.Fatalf("inactive without a check: %+v", l)
	}
	if wecom.SessionMemberAllowed(t.Context(), "jia") {
		t.Fatal("jia is still allowed")
	}
	if l := list(); l.Data[0].MemberInactive || !l.Data[1].MemberInactive {
		t.Fatalf("after the check of jia: %+v", l)
	}

	valid := func(kb string, k *domain.MCPReaderKeyCreateResp) bool {
		_, err := uc.Authenticate(t.Context(), kb, "it.example.com", k.Token)
		return err == nil
	}
	revoke := func(path, id string) deptResp {
		return env.do(roleFull, "POST", base+path, fmt.Sprintf(`{"kb_id":%q,"id":%q}`, A, id))
	}
	if r := revoke("/keys/revoke", inB.ID); r.Success || !valid(B, inB) {
		t.Fatalf("key of B revoked within A: %s", r.Body)
	}
	if r := revoke("/keys/revoke", k1.ID); !r.Success || valid(A, k1) || !valid(A, k2) {
		t.Fatalf("revoke one: %s", r.Body)
	}
	if l := list(); l.Active != 1 || l.Data[1].ID != k1.ID || l.Data[1].MemberInactive || l.Data[1].Status != domain.MCPTokenStatusRevoked {
		t.Fatalf("after revoking one: %+v", l)
	}
	if r := revoke("/keys/revoke_all", ""); !r.Success || valid(A, k2) || !valid(B, inB) {
		t.Fatalf("revoke all: %s", r.Body)
	}

	if r := env.call(inB.Token); r.Code != http.StatusUnauthorized {
		t.Fatalf("maintainers' MCP service with a reader's key: %d %s", r.Code, r.Body)
	}
	if r := env.doBearer(inB.Token, "GET", base+"/setting?kb_id="+B, ""); r.Code != http.StatusUnauthorized || !strings.Contains(r.Message, "读者") {
		t.Fatalf("console with a reader's key: %d %s", r.Code, r.Body)
	}
	maintainer := env.mustCreate(roleFull, A, consts.UserKBPermissionDocManage)
	if _, err := uc.Authenticate(t.Context(), A, "it.example.com", maintainer.Token); err == nil {
		t.Fatal("a maintainer's key accepted as a reader's")
	}

	// READONLY: keys can be revoked and the switch turned off, not on
	t.Setenv("READONLY", "1")
	k3, k4 := newKey(A, "jia"), newKey(A, "yi")
	if r := revoke("/keys/revoke", k3.ID); !r.Success || valid(A, k3) || !valid(A, k4) {
		t.Fatalf("revoke one while read-only: %s", r.Body)
	}
	if r := revoke("/keys/revoke_all", ""); !r.Success || valid(A, k4) {
		t.Fatalf("revoke all while read-only: %s", r.Body)
	}
	if r := put(`,"enabled":false`); !r.Success || setting().Enabled {
		t.Fatalf("switch off while read-only: %s", r.Body)
	}
	if r := put(`,"enabled":true`); r.Code != http.StatusServiceUnavailable || !strings.Contains(r.Message, "维护") || setting().Enabled {
		t.Fatalf("switch on while read-only: %d %s", r.Code, r.Body)
	}
	t.Setenv("READONLY", "")
	if r := put(`,"enabled":true`); !r.Success || !setting().Enabled {
		t.Fatalf("switch on again: %s", r.Body)
	}
}
