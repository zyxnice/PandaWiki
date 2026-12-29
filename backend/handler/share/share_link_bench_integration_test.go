//go:build integration

package share

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/chaitin/panda-wiki/domain"
)

// TestIntegrationShareLinkColdOpens measures how long a link takes to open
// right after the api starts, many people at once, when many documents
// were moved about: 5000 nodes, 200 documents taken out of a folder that
// was then moved away (their versions published in 10 releases), 50
// visitors at once. Only with PW_IT_SHARE_BENCH=1; prints the times, and
// fails only when a visitor does not see all of them.
func TestIntegrationShareLinkColdOpens(t *testing.T) {
	if os.Getenv("PW_IT_SHARE_BENCH") != "1" {
		t.Skip("PW_IT_SHARE_BENCH=1 to measure")
	}
	const (
		nodes, moved, releases, visitors = 5000, 200, 10, 50
		folders                          = 50
	)
	env := newShareLinkEnv(t)
	k1 := env.k1
	env.switchOn(consoleFull, k1, true)
	open := perms(pOpen, pOpen, pOpen)
	var d domain.Node
	env.must(env.db.Where("id = ?", env.node["D"]).First(&d).Error)
	now := time.Now()
	node := func(parent string, folder bool, i int) *domain.Node {
		typ := domain.NodeTypeDocument
		if folder {
			typ = domain.NodeTypeFolder
		}
		id := uuid.NewString()
		return &domain.Node{ID: id, KBID: k1.ID, NavId: d.NavId, Type: typ, Name: fmt.Sprintf("bench-%s-%d", env.tag, i),
			Content: "<p>bench</p>", ParentID: parent, Position: float64(i), DocID: "doc-" + id, Permissions: open,
			CreatedAt: now, UpdatedAt: now, EditTime: now}
	}
	ids := func(list []*domain.Node) []string {
		out := make([]string, len(list))
		for i, n := range list {
			out[i] = n.ID
		}
		return out
	}
	publish := func(list []*domain.Node) {
		if len(list) > 0 {
			_, err := env.nodes.CreateNodeReleases(env.ctx, k1.ID, env.users[consoleDoc], ids(list))
			env.must(err)
		}
		env.releases++
		env.must(env.kbs.CreateKBRelease(env.ctx, &domain.KBRelease{ID: uuid.NewString(), KBID: k1.ID, Tag: uuid.NewString()[:8], Message: "m",
			CreatedAt: time.Now().Add(time.Duration(env.releases) * time.Second)}))
	}

	// G shared, U below it, X outside; the rest in folders below G and
	// outside
	g, x := node("", true, 0), node("", true, 1)
	u := node(g.ID, true, 2)
	all := []*domain.Node{g, x, u}
	for i := range folders {
		parent := g.ID
		if i%2 == 1 {
			parent = ""
		}
		all = append(all, node(parent, true, 10+i))
	}
	for i := 0; len(all) < nodes-moved; i++ {
		all = append(all, node(all[3+i%folders].ID, false, 100+i))
	}
	env.must(env.db.CreateInBatches(all, 500).Error)
	publish(all)
	// the 200 published in U, in 10 releases
	var docs []*domain.Node
	for r := range releases {
		var these []*domain.Node
		for i := range moved / releases {
			these = append(these, node(u.ID, false, 10000+r*100+i))
		}
		env.must(env.db.Create(these).Error)
		publish(these)
		docs = append(docs, these...)
	}
	// before anything moved: creating looks at the tree too, and would
	// leave what it looked up remembered
	l := env.create(consoleFull, link(k1, g.ID, anonymous))
	// taken out of U to G; U moved away and published there
	env.must(env.db.Model(&domain.Node{}).Where("id IN ?", ids(docs)).Update("parent_id", g.ID).Error)
	env.must(env.db.Model(&domain.Node{}).Where("id = ?", u.ID).Update("parent_id", x.ID).Error)
	publish([]*domain.Node{u})

	// statistics as on a database in use, not right after the inserts
	analyze := "ANALYZE"
	if env.db.IsMySQL() {
		analyze = "ANALYZE TABLE nodes, node_releases, kb_releases, kb_release_node_releases"
	}
	env.must(env.db.Exec(analyze).Error)
	wave := func() []time.Duration {
		took := make([]time.Duration, visitors)
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i := range visitors {
			wg.Add(1)
			go func() {
				defer wg.Done()
				v := newVisitor(fmt.Sprintf("198.51.100.%d", 100+i))
				<-start
				began := time.Now()
				r := decodeResp(env.send(v, k1, l.Token, http.MethodPost, "/share/v1/link/open", ""))
				took[i] = time.Since(began)
				if !r.Success {
					t.Errorf("visitor %d: %s", i, r.Message)
					return
				}
				var o domain.ShareLinkOpenResp
				env.must(json.Unmarshal(r.Data, &o))
				shown := treeIDs(o.Tree)
				missing := 0
				for _, n := range docs {
					if !shown[n.ID] {
						missing++
					}
				}
				if missing > 0 {
					t.Errorf("visitor %d: %d of the %d moved not shown", i, missing, len(docs))
				}
			}()
		}
		close(start)
		wg.Wait()
		slices.Sort(took)
		return took
	}
	for _, name := range []string{"cold", "warm"} {
		took := wave()
		t.Logf("%s, %d at once: median %v, p90 %v, max %v", name, visitors, took[len(took)/2].Round(time.Millisecond),
			took[len(took)*9/10].Round(time.Millisecond), took[len(took)-1].Round(time.Millisecond))
	}
}
