//go:build integration

package pg

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
)

// Moderating comments: all of a batch or nothing, only comments of the
// knowledge base, the same result when repeated; readers see approved ones.
func TestIntegrationModerateComments(t *testing.T) {
	ctx := context.Background()
	db := newIntegrationDB(t)
	repo := NewCommentRepository(db, &log.Logger{Logger: slog.Default()})
	kbA, kbB, node := uuid.NewString(), uuid.NewString(), uuid.NewString()
	t.Cleanup(func() { db.Where("kb_id IN ?", []string{kbA, kbB}).Delete(&domain.Comment{}) })
	add := func(kb string, status domain.CommentStatus) string {
		id := uuid.NewString()
		must(t, repo.CreateComment(ctx, &domain.Comment{ID: id, KbID: kb, NodeID: node, Content: "评论", Status: status, CreatedAt: time.Now()}))
		return id
	}
	status := func(id string) domain.CommentStatus {
		var c domain.Comment
		must(t, db.Where("id = ?", id).First(&c).Error)
		return c.Status
	}
	const (
		pending  = domain.CommentStatusPending
		accepted = domain.CommentStatusAccepted
		rejected = domain.CommentStatusReject
	)
	a1, a2, a3, b := add(kbA, pending), add(kbA, pending), add(kbA, accepted), add(kbB, pending)

	shown := func(want int) {
		t.Helper()
		list, total, err := repo.GetCommentList(ctx, kbA, node)
		must(t, err)
		if len(list) != want || total != int64(want) {
			t.Fatalf("readers see %d comments (total %d), want %d", len(list), total, want)
		}
	}
	shown(1)

	// one comment of another knowledge base, or a missing one: nothing changes
	for name, ids := range map[string][]string{"other knowledge base": {a1, b, a2}, "missing": {a1, uuid.NewString()}} {
		if err := repo.ModerateComments(ctx, kbA, ids, accepted); !errors.Is(err, domain.ErrCommentNotInKB) {
			t.Fatalf("%s: %v, want ErrCommentNotInKB", name, err)
		}
		if status(a1) != pending || status(a2) != pending || status(b) != pending {
			t.Fatalf("%s: a refused batch changed something", name)
		}
	}

	// approve, twice (also an id given twice, and one already approved)
	for i := 0; i < 2; i++ {
		must(t, repo.ModerateComments(ctx, kbA, []string{a1, a2, a1, a3}, accepted))
		if status(a1) != accepted || status(a2) != accepted || status(a3) != accepted || status(b) != pending {
			t.Fatalf("round %d: not approved", i)
		}
		shown(3)
	}
	// reject what was approved, twice
	for i := 0; i < 2; i++ {
		must(t, repo.ModerateComments(ctx, kbA, []string{a1, a3}, rejected))
		if status(a1) != rejected || status(a2) != accepted || status(a3) != rejected {
			t.Fatalf("round %d: not rejected", i)
		}
		shown(1)
	}

	// CountAcceptedComments: what a reply may refer to
	for name, tc := range map[string]struct {
		kb, node string
		ids      []string
		want     int64
	}{
		"approved":             {kbA, node, []string{a2}, 1},
		"rejected":             {kbA, node, []string{a1, a2}, 1},
		"pending, other kb":    {kbB, node, []string{b}, 0},
		"other document":       {kbA, uuid.NewString(), []string{a2}, 0},
		"other knowledge base": {kbB, node, []string{a2}, 0},
	} {
		n, err := repo.CountAcceptedComments(ctx, tc.kb, tc.node, tc.ids)
		must(t, err)
		if n != tc.want {
			t.Errorf("%s: %d, want %d", name, n, tc.want)
		}
	}
}
