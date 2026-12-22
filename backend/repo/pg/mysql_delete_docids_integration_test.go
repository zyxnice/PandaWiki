//go:build integration

package pg

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/chaitin/panda-wiki/domain"
)

func newRelease(kbID, nodeID, docID string) *domain.NodeRelease {
	return &domain.NodeRelease{ID: uuid.NewString(), KBID: kbID, NodeID: nodeID, DocID: docID, Name: "r", Type: domain.NodeTypeDocument}
}

// M3: a release committed by another transaction after the deleting
// transaction took its REPEATABLE READ snapshot must not be deleted without
// its doc_id being returned (that RAG document would never be removed).
func TestIntegrationMySQLDeleteReturnsConcurrentlyCommittedDocIDs(t *testing.T) {
	db := newIntegrationDB(t)
	if !db.IsMySQL() {
		t.Skip("MySQL only: PostgreSQL uses DELETE ... RETURNING")
	}
	ctx := context.Background()
	kbID, nodeID := uuid.NewString(), uuid.NewString()
	t.Cleanup(func() { db.Where("kb_id = ?", kbID).Delete(&domain.NodeRelease{}) })
	must(t, db.WithContext(ctx).Create(newRelease(kbID, nodeID, "doc-before")).Error)

	tx := db.WithContext(ctx).Begin()
	defer tx.Rollback()
	// the deleting transaction has already read something: its snapshot is fixed
	var n int64
	must(t, tx.Model(&domain.NodeRelease{}).Where("kb_id = ?", kbID).Count(&n).Error)
	// another process publishes the node and commits
	must(t, db.WithContext(ctx).Create(newRelease(kbID, nodeID, "doc-late")).Error)

	got, err := deleteReturningDocIDsMySQL(tx, &domain.NodeRelease{}, "node_id", []string{nodeID}, func(q *gorm.DB) *gorm.DB { return q })
	must(t, err)
	must(t, tx.Commit().Error)
	sort.Strings(got)
	var left int64
	must(t, db.Model(&domain.NodeRelease{}).Where("kb_id = ?", kbID).Count(&left).Error)
	if fmt.Sprint(got) != "[doc-before doc-late]" || left != 0 {
		t.Fatalf("returned doc_ids %v with %d releases left; every deleted release's doc_id must be returned", got, left)
	}
}

// M3, concurrently: publishing and deleting the same nodes at the same time,
// every doc_id ever inserted is either returned by a delete or still in the
// table.
func TestIntegrationMySQLDeleteDocIDsUnderConcurrentPublish(t *testing.T) {
	db := newIntegrationDB(t)
	if !db.IsMySQL() {
		t.Skip("MySQL only")
	}
	ctx := context.Background()
	kbID := uuid.NewString()
	nodes := []string{uuid.NewString(), uuid.NewString(), uuid.NewString()}
	t.Cleanup(func() { db.Where("kb_id = ?", kbID).Delete(&domain.NodeRelease{}) })

	deadline := time.Now().Add(3 * time.Second)
	var mu sync.Mutex
	inserted, returned := map[string]bool{}, map[string]bool{}
	var wg sync.WaitGroup
	for w := 0; w < 3; w++ {
		wg.Add(2)
		go func(w int) { // publisher
			defer wg.Done()
			for i := 0; time.Now().Before(deadline); i++ {
				doc := fmt.Sprintf("doc-%d-%d", w, i)
				if err := db.WithContext(ctx).Create(newRelease(kbID, nodes[i%len(nodes)], doc)).Error; err == nil {
					mu.Lock()
					inserted[doc] = true
					mu.Unlock()
				}
			}
		}(w)
		go func() { // deleter
			defer wg.Done()
			for time.Now().Before(deadline) {
				var got []string
				err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
					var n int64
					if err := tx.Model(&domain.NodeRelease{}).Where("kb_id = ?", kbID).Count(&n).Error; err != nil {
						return err
					}
					var err error
					got, err = deleteReturningDocIDsMySQL(tx, &domain.NodeRelease{}, "node_id", nodes, func(q *gorm.DB) *gorm.DB { return q })
					return err
				})
				if err == nil { // deadlocks roll back and are simply retried
					mu.Lock()
					for _, d := range got {
						returned[d] = true
					}
					mu.Unlock()
				}
			}
		}()
	}
	wg.Wait()
	var remaining []string
	must(t, db.Model(&domain.NodeRelease{}).Where("kb_id = ?", kbID).Pluck("doc_id", &remaining).Error)
	for _, d := range remaining {
		returned[d] = true
	}
	var lost []string
	for d := range inserted {
		if !returned[d] {
			lost = append(lost, d)
		}
	}
	if len(inserted) == 0 || len(lost) > 0 {
		sort.Strings(lost)
		if len(lost) > 10 {
			lost = lost[:10]
		}
		t.Fatalf("%d inserted, doc_ids deleted without being returned (first 10): %v", len(inserted), lost)
	}
}
