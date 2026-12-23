//go:build integration

package share

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/chaitin/panda-wiki/domain"
)

// Group membership through the front-end exits: a grant to a group covers
// the members of its sub-groups, not the other way round, and a visitor in
// several groups gets all of their grants.

// 1: jia is in be, a sub-group of dev; R is granted to dev. The catalog,
// the document page, search and questions all serve R to jia.
func TestIntegrationAccessParentGroupGrant(t *testing.T) {
	env := newAccessEnv(t)
	env.login("jia", env.k1.ID, env.auth["jia"])

	list := env.do(http.MethodGet, "/share/v1/node/list", env.k1.ID, "jia", "").Body.String()
	env.assertHas("list", list, mk(env.tag, "R", "title"), mk(env.tag, "R", "summary"))
	detail := env.do(http.MethodGet, "/share/v1/node/detail?id="+env.node["R"], env.k1.ID, "jia", "").Body.String()
	env.assertHas("detail", detail, mk(env.tag, "R", "content"))

	resp, err := env.chatUC.Search(env.ctx, &domain.ChatSearchReq{KBID: env.k1.ID, Message: "q", AuthUserID: env.auth["jia"]})
	env.must(err)
	b, _ := json.Marshal(resp)
	env.assertHas("search", string(b), mk(env.tag, "R", "title"))

	env.rag.retrieveOnly(env.node["R"])
	req := &domain.ChatRequest{KBID: env.k1.ID, AppType: domain.AppTypeWeb, Message: "about R", RemoteIP: "203.0.113.7"}
	req.Info.UserInfo.AuthUserID = env.auth["jia"]
	ev := env.chat(req)
	if !hasType(ev, "done") {
		t.Fatalf("chat: %s", eventsJSON(ev))
	}
	env.assertHas("prompt", env.llm.last(), mk(env.tag, "R", "content"))
	env.assertHas("citations", eventsJSON(ev), mk(env.tag, "R", "title"))
}

// 2: wu is a direct member of dev; BE is granted to be (dev's sub-group)
// only. A grant to a sub-group does not reach the members of its parent.
func TestIntegrationAccessSubGroupGrantNotUpward(t *testing.T) {
	env := newAccessEnv(t)
	env.login("wu", env.k1.ID, env.auth["wu"])
	r := decode(t, env.do(http.MethodGet, "/share/v1/node/detail?id="+env.node["BE"], env.k1.ID, "wu", "").Body.String())
	if r.Success || strings.Contains(string(r.Data), mk(env.tag, "BE", "content")) {
		t.Errorf("wu opened BE: %+v", r)
	}
	list := env.do(http.MethodGet, "/share/v1/node/list", env.k1.ID, "wu", "").Body.String()
	env.assertNone("list", list, "BE")
	// what is granted to dev itself is wu's
	env.assertHas("list", list, mk(env.tag, "R", "title"))
}

// 7: "both" is in be and in mkt: documents granted to either open.
func TestIntegrationAccessUnionOfGroups(t *testing.T) {
	env := newAccessEnv(t)
	env.login("both", env.k1.ID, env.auth["both"])
	env.login("jia", env.k1.ID, env.auth["jia"])
	for _, label := range []string{"BE", "MK", "R"} {
		body := env.do(http.MethodGet, "/share/v1/node/detail?id="+env.node[label], env.k1.ID, "both", "").Body.String()
		env.assertHas("both opens "+label, body, mk(env.tag, label, "content"))
	}
	// jia (be only) does not get mkt's
	body := env.do(http.MethodGet, "/share/v1/node/detail?id="+env.node["MK"], env.k1.ID, "jia", "").Body.String()
	env.assertNone("jia opens MK", body, "MK")
}
