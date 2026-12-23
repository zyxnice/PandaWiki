//go:build integration

package pg

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/store/pg"
)

// Every question and search asks which of the documents it found are in the
// live release. A document is in every release made since it was published:
// reading its row of each of them would make questions slower with every
// release.
func TestIntegrationPublishedNodesReadCost(t *testing.T) {
	f := newReleaseFixture(t)
	ctx := context.Background()
	// more documents than the documents asked about have rows: like that
	// MySQL looks them up by document rather than reading a whole release
	const documents, releases, asked = 1500, 40, 10
	at := time.Now().Add(-time.Hour)
	ids := make([]string, documents)
	nodes := make([]*domain.Node, documents)
	var versions []*domain.NodeRelease
	for i := range ids {
		ids[i] = uuid.NewString()
		nodes[i] = &domain.Node{ID: ids[i], KBID: f.kb, NavId: f.nav, Name: "doc", Type: domain.NodeTypeDocument, EditTime: at, CreatedAt: at, UpdatedAt: at}
		for v, tag := range []string{"old", "live"} {
			versions = append(versions, &domain.NodeRelease{ID: uuid.NewString(), KBID: f.kb, NodeID: ids[i], Name: tag, ParentID: tag, Type: domain.NodeTypeDocument,
				CreatedAt: at, UpdatedAt: at.Add(time.Duration(v*releases/2) * time.Second)})
		}
	}
	must(t, f.db.CreateInBatches(nodes, 500).Error)
	must(t, f.db.CreateInBatches(versions, 500).Error)
	made := make([]*domain.KBRelease, releases)
	for r := range made {
		made[r] = &domain.KBRelease{ID: uuid.NewString(), KBID: f.kb, Tag: "old", CreatedAt: at.Add(time.Duration(r) * time.Second)}
		if r >= releases/2 {
			made[r].Tag = "live"
		}
	}
	must(t, f.db.Create(made).Error)
	// release by release: a statement has a time limit
	t.Cleanup(func() {
		for _, r := range made {
			f.db.Where("release_id = ?", r.ID).Delete(&domain.KBReleaseNodeRelease{})
		}
	})
	for _, r := range made {
		must(t, f.db.Exec(`INSERT INTO kb_release_node_releases (id, kb_id, release_id, node_id, node_release_id, created_at)
			SELECT CONCAT(r.id, '/', v.node_id), r.kb_id, r.id, v.node_id, v.id, r.created_at
			FROM kb_releases r JOIN node_releases v ON v.kb_id = r.kb_id AND v.name = r.tag WHERE r.id = ?`, r.ID).Error)
	}

	unpublished := f.docIn(t, f.nav)
	check := func(repo *NodeRepository, n int) {
		t.Helper()
		got, err := repo.GetNodeReleaseParentsByIDs(ctx, f.kb, append([]string{unpublished}, ids[:n]...))
		must(t, err)
		if len(got) != n {
			t.Fatalf("%d documents in the live release, want %d", len(got), n)
		}
		for _, id := range ids[:n] {
			if got[id].ParentID != "live" {
				t.Fatalf("parent %q, want that of the live version", got[id].ParentID)
			}
		}
	}
	check(f.repo, asked)
	check(f.repo, documents) // more than one IN list
	if !f.db.IsMySQL() {
		return
	}

	for _, table := range []string{"nodes", "node_releases", "kb_releases", "kb_release_node_releases"} {
		var out []map[string]any
		must(t, f.db.Raw("ANALYZE TABLE "+table).Scan(&out).Error)
	}
	// the counters are those of one connection
	must(t, f.db.Connection(func(conn *gorm.DB) error {
		repo := NewNodeRepository(&pg.DB{DB: conn}, f.repo.logger)
		rowsRead := func() (n int) {
			var status []struct {
				Name  string `gorm:"column:Variable_name"`
				Value int    `gorm:"column:Value"`
			}
			must(t, conn.Raw("SHOW SESSION STATUS LIKE 'Handler_read%'").Scan(&status).Error)
			for _, s := range status {
				n += s.Value
			}
			return n
		}
		// what looking at the counters costs
		before := rowsRead()
		overhead := rowsRead() - before
		before = rowsRead()
		check(repo, asked)
		read := rowsRead() - before - overhead
		t.Logf("%d documents, %d releases: %d rows read", asked, releases, read)
		// the releases, to find the live one, and a few rows a version
		if limit := 2*releases + asked*2*5; read > limit {
			t.Errorf("%d rows read, want at most %d", read, limit)
		}
		return nil
	}))
}

// What was published, but the retrieval index never got, is listed for the
// consumer: the versions of the live release only, within the given time.
func TestIntegrationUnindexedVersions(t *testing.T) {
	f := newReleaseFixture(t)
	ctx := context.Background()
	start := time.Now().Add(-time.Second)
	want := func(what string, since, before time.Time, nodeIDs ...string) {
		t.Helper()
		versions, err := f.repo.ListUnindexedVersions(ctx, since, before)
		must(t, err)
		got := map[string]bool{}
		for _, v := range versions {
			if v.KBID != f.kb { // of other tests
				continue
			}
			var node string
			must(t, f.db.Model(&domain.NodeRelease{}).Where("id = ?", v.ID).Pluck("node_id", &node).Error)
			if latest, err := f.repo.IsLatestNodeRelease(ctx, node, v.ID); err != nil || !latest || v.UpdatedAt.Before(start) {
				t.Errorf("%s: %+v (%v) is not the live version of %s", what, v, err, node)
			}
			got[node] = true
		}
		if len(got) != len(nodeIDs) {
			t.Errorf("%s: %v, want %v", what, got, nodeIDs)
		}
		for _, id := range nodeIDs {
			if !got[id] {
				t.Errorf("%s: %s is missing", what, id)
			}
		}
	}

	indexed, d, folder := f.docIn(t, f.nav), f.docIn(t, f.nav), f.treeFixture.node(t, f.kb, "", domain.NodeTypeFolder)
	f.publish(t, nil, indexed, d, folder)
	f.publish(t, nil, d) // the version before it is not looked at again
	var version string
	must(t, f.db.Model(&domain.NodeRelease{}).Where("node_id = ?", indexed).Pluck("id", &version).Error)
	must(t, f.repo.UpdateNodeReleaseDocID(ctx, version, "doc-"+version))
	later := f.docIn(t, f.nav)
	f.publish(t, nil, later)
	_, err := f.repo.CreateNodeReleases(ctx, f.kb, f.userA, []string{f.docIn(t, f.nav)}) // in no release
	must(t, err)

	soon := time.Now().Add(time.Second)
	want("not indexed", start, soon, d, later)
	want("just published", start, start)
	want("long ago", soon, soon.Add(time.Hour))
}
