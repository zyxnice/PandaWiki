//go:build integration

package pg

import (
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm/clause"

	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/internal/mysqlit"
)

// lockWaitPoll: MySQL refreshes information_schema.innodb_trx only when it
// has not been read for 0.1 s, so polling faster would read a stale copy
// forever.
const lockWaitPoll = 150 * time.Millisecond

// lockWaiters returns a counter of the transactions waiting for a row or
// table lock (call it at most every lockWaitPoll).
func (g *groupFixture) lockWaiters(t *testing.T) func() int {
	t.Helper()
	var admin *sql.DB
	if g.db.IsMySQL() {
		admin, _ = mysqlit.Admin(t) // information_schema.innodb_trx needs PROCESS
	}
	return func() int {
		var got int
		if admin != nil {
			must(t, admin.QueryRow("SELECT COUNT(*) FROM information_schema.innodb_trx WHERE trx_state = 'LOCK WAIT'").Scan(&got))
			return got
		}
		must(t, g.db.Raw("SELECT COUNT(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'").Scan(&got).Error)
		return got
	}
}

// waitLockWaiters waits until n transactions wait for a row or table lock.
func (g *groupFixture) waitLockWaiters(t *testing.T, n int) {
	t.Helper()
	count := g.lockWaiters(t)
	deadline := time.Now().Add(10 * time.Second)
	for count() < n {
		if time.Now().After(deadline) {
			t.Fatalf("%d transactions did not start waiting for a lock", n)
		}
		time.Sleep(lockWaitPoll)
	}
}

// A release and a move that recomputes permissions lock the same document
// rows. Interleaving, deterministic: folder m (ids x < c < m, all
// inheriting) is moved into a closed folder while x is held by another
// transaction, so the move holds m (its own update) and waits for x in the
// recompute; then c and m are published. A release that locks its rows
// without the tree lock takes c and waits for m, and once x is free the
// move waits for c: a deadlock, one of them fails. Publishing takes the tree
// lock first, so it waits for the move and both succeed.
func TestIntegrationNodeReleaseRacesACLMove(t *testing.T) {
	g := newGroupFixture(t)
	target := g.create(t, "", domain.NodeTypeFolder, "")
	_ = mustRet[*domain.NodeACLChange](t)(g.edit(NodeACLEdit{IDs: []string{target}, ACL: aclOf(pClosed)}))

	prefix := "zz" + strings.ReplaceAll(uuid.NewString(), "-", "")
	x, c, m := prefix+"-1", prefix+"-2", prefix+"-3"
	open := aclOf(pOpen).Permissions
	// stored in id order (PostgreSQL may scan in storage order)
	for _, n := range []struct{ id, parent string }{{x, m}, {c, m}, {m, ""}} {
		typ := domain.NodeTypeDocument
		if n.id == m {
			typ = domain.NodeTypeFolder
		}
		must(t, g.db.Create(&domain.Node{ID: n.id, KBID: g.kb, NavId: g.nav, ParentID: n.parent, Name: n.id, Type: typ, Position: 1,
			Permissions: open, Status: domain.NodeStatusDraft, EditTime: time.Now(), CreatedAt: time.Now(), UpdatedAt: time.Now()}).Error)
		must(t, g.db.Create(&domain.NodeACLInherit{NodeID: n.id, KBID: g.kb, Inherit: true, UpdatedAt: time.Now()}).Error)
	}

	hold := g.db.Begin()
	t.Cleanup(func() { hold.Rollback() })
	var held []string
	must(t, hold.Model(&domain.Node{}).Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).
		Where("id = ?", x).Pluck("id", &held).Error)

	moved := make(chan error, 1)
	go func() { moved <- g.repo.MoveNodeBetween(g.ctx, m, target, "", "", g.kb) }()
	select {
	case err := <-moved:
		t.Fatalf("the move did not wait: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	g.waitLockWaiters(t, 1) // the move holds m and waits for x

	published := make(chan error, 1)
	go func() {
		_, err := g.repo.CreateNodeReleases(g.ctx, g.kb, "u", []string{c, m})
		published <- err
	}()
	select {
	case err := <-published:
		t.Fatalf("the release did not wait: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	g.waitLockWaiters(t, 2)
	must(t, hold.Commit().Error)

	for what, ch := range map[string]chan error{"move": moved, "release": published} {
		select {
		case err := <-ch:
			if err != nil {
				t.Errorf("%s: %v", what, err)
			}
		case <-time.After(30 * time.Second):
			t.Fatalf("%s did not finish", what)
		}
	}
	for _, id := range []string{x, c, m} {
		g.wantACL(t, "moved into the closed folder", id, aclOf(pClosed))
	}
	var status []domain.NodeStatus
	must(t, g.db.Model(&domain.Node{}).Where("id IN ?", []string{c, m}).Pluck("status", &status).Error)
	if len(status) != 2 {
		t.Fatalf("published nodes: %v", status)
	}
	var releases int64
	must(t, g.db.Model(&domain.NodeRelease{}).Where("node_id IN ?", []string{c, m}).Count(&releases).Error)
	if releases != 2 {
		t.Errorf("releases: %d, want 2", releases)
	}
}
