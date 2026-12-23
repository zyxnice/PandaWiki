//go:build integration

package pg

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/chaitin/panda-wiki/domain"
)

// topLevelDocs stores n top-level documents of g.kb whose ids, storage
// order and positions all ascend (PostgreSQL may lock in storage order,
// MySQL in id order), positions 1000, 2000, ...; the ids are returned.
func (g *groupFixture) topLevelDocs(t *testing.T, n int) []string {
	t.Helper()
	prefix := "zz" + strings.ReplaceAll(uuid.NewString(), "-", "")
	ids := make([]string, n)
	nodes := make([]*domain.Node, n)
	for i := range ids {
		ids[i] = fmt.Sprintf("%s-%04d", prefix, i)
		nodes[i] = &domain.Node{ID: ids[i], KBID: g.kb, NavId: g.nav, Name: ids[i], Type: domain.NodeTypeDocument, Position: float64(1000 * (i + 1)),
			Permissions: aclOf(pOpen).Permissions, Status: domain.NodeStatusDraft, EditTime: time.Now(), CreatedAt: time.Now(), UpdatedAt: time.Now()}
	}
	must(t, g.db.CreateInBatches(nodes, 100).Error)
	return ids
}

// holdRow locks node id in a transaction of its own until the test commits
// it (or ends).
func (g *groupFixture) holdRow(t *testing.T, id string) *gorm.DB {
	t.Helper()
	hold := g.db.Begin()
	t.Cleanup(func() { hold.Rollback() })
	var held []string
	must(t, hold.Model(&domain.Node{}).Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).
		Where("id = ?", id).Pluck("id", &held).Error)
	return hold
}

func (g *groupFixture) createTopLevel(done chan<- error) {
	_, err := g.repo.Create(g.ctx, &domain.CreateNodeReq{KBID: g.kb, NavId: g.nav, Type: domain.NodeTypeDocument, Name: "new", MaxNode: 1 << 20}, "u")
	done <- err
}

// notYet fails if what finishes within half a second (it must wait for a
// lock).
func (g *groupFixture) notYet(t *testing.T, what string, ch <-chan error) {
	t.Helper()
	select {
	case err := <-ch:
		t.Fatalf("%s did not wait: %v", what, err)
	case <-time.After(500 * time.Millisecond):
	}
}

func wait(t *testing.T, what string, ch <-chan error) error {
	t.Helper()
	select {
	case err := <-ch:
		return err
	case <-time.After(30 * time.Second):
		t.Fatalf("%s did not finish", what)
		return nil
	}
}

// rootOrder is the top-level nodes of g.kb by position.
func (g *groupFixture) rootOrder(t *testing.T) []string {
	t.Helper()
	var ids []string
	must(t, g.db.Model(&domain.Node{}).Where("kb_id = ? AND (parent_id IS NULL OR parent_id = '')", g.kb).
		Order("position, id").Pluck("id", &ids).Error)
	return ids
}

// A top-level document created when the top-level positions are used up
// renumbers every top-level node from the order it read. Interleaving,
// deterministic: the create has read the order and waits for d5 (held by
// another transaction) in the renumbering; d50 is moved between d10 and
// d11. A create without the tree lock lets the move commit and then puts
// d50 back where it was, silently. With the tree lock the move waits for
// the create and is kept.
func TestIntegrationNodeCreateKeepsConcurrentMove(t *testing.T) {
	g := newGroupFixture(t)
	d := g.topLevelDocs(t, 60)
	// the last one at the end of the range: the next one at the end needs a
	// renumbering
	must(t, g.db.Model(&domain.Node{}).Where("id = ?", d[59]).UpdateColumn("position", domain.MaxPosition).Error)

	hold := g.holdRow(t, d[5])
	created := make(chan error, 1)
	go g.createTopLevel(created)
	g.notYet(t, "create", created)
	g.waitLockWaiters(t, 1) // the create waits for d5

	moved := make(chan error, 1)
	go func() { moved <- g.repo.MoveNodeBetween(g.ctx, d[50], "", d[10], d[11], g.kb) }()
	// either the move went through (no tree lock in the create) or it waits
	// for the create
	waiters := g.lockWaiters(t)
	var moveErr error
	movedFirst := false
	for deadline := time.Now().Add(10 * time.Second); ; {
		select {
		case moveErr = <-moved:
			movedFirst = true
		default:
		}
		if movedFirst || waiters() >= 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the move neither finished nor waited")
		}
		time.Sleep(lockWaitPoll)
	}
	must(t, hold.Commit().Error)
	must(t, wait(t, "create", created))
	if !movedFirst {
		moveErr = wait(t, "move", moved)
	}
	must(t, moveErr)

	order := g.rootOrder(t)
	at := map[string]int{}
	for i, id := range order {
		at[id] = i
	}
	if at[d[50]] <= at[d[10]] || at[d[50]] >= at[d[11]] {
		t.Errorf("the move was lost: d10 at %d, d50 at %d, d11 at %d", at[d[10]], at[d[50]], at[d[11]])
	}
	if len(order) != 61 {
		t.Errorf("%d top-level nodes, want 61", len(order))
	}
}

// The renumbering of a top-level create and a release lock the same rows.
// Interleaving, deterministic, 301 top-level documents renumbered in
// batches of 300: q has the lowest id and the last position (the second
// batch), p and x are in the first batch (p before x). The create holds p
// and waits for x (held by another transaction); q and p are published.
// Without the tree lock in the create, the release takes q and waits for
// p, and once x is free the create waits for q: a deadlock, one of them
// fails. With it the release waits for the create and both succeed.
func TestIntegrationNodeCreateRacesRelease(t *testing.T) {
	g := newGroupFixture(t)
	d := g.topLevelDocs(t, 301)
	q, p, x := d[0], d[100], d[200]
	must(t, g.db.Model(&domain.Node{}).Where("id = ?", q).UpdateColumn("position", domain.MaxPosition).Error)

	hold := g.holdRow(t, x)
	created := make(chan error, 1)
	go g.createTopLevel(created)
	g.notYet(t, "create", created)
	g.waitLockWaiters(t, 1) // the create holds p and waits for x

	published := make(chan error, 1)
	go func() {
		_, err := g.repo.CreateNodeReleases(g.ctx, g.kb, "u", []string{q, p})
		published <- err
	}()
	g.notYet(t, "release", published)
	g.waitLockWaiters(t, 2)
	must(t, hold.Commit().Error)
	createErr, releaseErr := wait(t, "create", created), wait(t, "release", published)
	if createErr != nil || releaseErr != nil {
		t.Fatalf("create: %v, release: %v", createErr, releaseErr)
	}
	var n int64
	must(t, g.db.Model(&domain.Node{}).Where("id IN ? AND status = ?", []string{q, p}, domain.NodeStatusPublished).Count(&n).Error)
	if n != 2 {
		t.Errorf("published: %d, want 2", n)
	}
}
