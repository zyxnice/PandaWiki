//go:build integration

package pg

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"sync"
	"testing"
	"time"

	mysqldriver "github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/store/pg"
)

// isolationLevels: production runs READ COMMITTED (and the application
// session sets it), MySQL's default is REPEATABLE READ; the delete must be
// correct under both.
var isolationLevels = []struct {
	name  string
	level sql.IsolationLevel
}{
	{"READ-COMMITTED", sql.LevelReadCommitted},
	{"REPEATABLE-READ", sql.LevelRepeatableRead},
}

func identityScope(q *gorm.DB) *gorm.DB { return q }

// setDeleteLockedHook installs mysqlDeleteLockedHook for one test.
func isMySQLDeadlock(err error) bool {
	var myErr *mysqldriver.MySQLError
	return errors.As(err, &myErr) && myErr.Number == 1213
}

func setDeleteLockedHook(t *testing.T, hook func(tx *gorm.DB, model any, lockedIDs []string)) {
	mysqlDeleteLockedHook = hook
	t.Cleanup(func() { mysqlDeleteLockedHook = nil })
}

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
	for _, iso := range isolationLevels {
		t.Run(iso.name, func(t *testing.T) {
			ctx := context.Background()
			kbID, nodeID := uuid.NewString(), uuid.NewString()
			t.Cleanup(func() { db.Where("kb_id = ?", kbID).Delete(&domain.NodeRelease{}) })
			must(t, db.WithContext(ctx).Create(newRelease(kbID, nodeID, "doc-before")).Error)

			tx := db.WithContext(ctx).Begin(&sql.TxOptions{Isolation: iso.level})
			defer tx.Rollback()
			// the deleting transaction has already read something: under
			// REPEATABLE READ its snapshot is fixed
			var n int64
			must(t, tx.Model(&domain.NodeRelease{}).Where("kb_id = ?", kbID).Count(&n).Error)
			// another process publishes the node and commits
			must(t, db.WithContext(ctx).Create(newRelease(kbID, nodeID, "doc-late")).Error)

			got, err := deleteReturningDocIDsMySQL(tx, &domain.NodeRelease{}, "node_id", []string{nodeID}, identityScope, nil)
			must(t, err)
			must(t, tx.Commit().Error)
			sort.Strings(got)
			var left int64
			must(t, db.Model(&domain.NodeRelease{}).Where("kb_id = ?", kbID).Count(&left).Error)
			if fmt.Sprint(got) != "[doc-before doc-late]" || left != 0 {
				t.Fatalf("returned doc_ids %v with %d releases left; every deleted release's doc_id must be returned", got, left)
			}
		})
	}
}

// A release for the same node committed by another transaction exactly
// between the locking SELECT and the DELETE. Under READ COMMITTED there is no
// gap lock, so the insert commits immediately: a DELETE by node_id would
// delete it without returning its doc_id. Under REPEATABLE READ the insert
// waits for the gap lock and the row stays. Either way:
// returned ∪ remaining == inserted, and nothing returned is still there.
func TestIntegrationMySQLDeleteDocIDsInsertBetweenLockAndDelete(t *testing.T) {
	db := newIntegrationDB(t)
	if !db.IsMySQL() {
		t.Skip("MySQL only")
	}
	for _, iso := range isolationLevels {
		t.Run(iso.name, func(t *testing.T) {
			ctx := context.Background()
			kbID, nodeID := uuid.NewString(), uuid.NewString()
			t.Cleanup(func() { db.Where("kb_id = ?", kbID).Delete(&domain.NodeRelease{}) })
			must(t, db.WithContext(ctx).Create(newRelease(kbID, nodeID, "doc-before")).Error)

			insertDone := make(chan error, 1)
			var once sync.Once
			committedInWindow := false
			setDeleteLockedHook(t, func(_ *gorm.DB, model any, _ []string) {
				once.Do(func() {
					go func() { insertDone <- db.WithContext(ctx).Create(newRelease(kbID, nodeID, "doc-late")).Error }()
					select {
					case err := <-insertDone:
						must(t, err)
						committedInWindow = true
					case <-time.After(time.Second): // blocked by the gap lock
					}
				})
			})

			var backedUp []string
			tx := db.WithContext(ctx).Begin(&sql.TxOptions{Isolation: iso.level})
			defer tx.Rollback()
			got, err := deleteReturningDocIDsMySQL(tx, &domain.NodeRelease{}, "node_id", []string{nodeID}, identityScope,
				func(_ *gorm.DB, lockedIDs []string) error {
					backedUp = append(backedUp, lockedIDs...)
					return nil
				})
			must(t, err)
			must(t, tx.Commit().Error)
			if !committedInWindow {
				must(t, <-insertDone)
			}

			var remaining []string
			must(t, db.Model(&domain.NodeRelease{}).Where("kb_id = ?", kbID).Pluck("doc_id", &remaining).Error)
			sort.Strings(got)
			all := append(append([]string{}, got...), remaining...)
			sort.Strings(all)
			if fmt.Sprint(all) != "[doc-before doc-late]" || len(backedUp) != len(got) {
				t.Fatalf("returned %v, remaining %v, %d rows passed to beforeDelete: every deleted row must be returned (committed in window: %v)",
					got, remaining, len(backedUp), committedInWindow)
			}
			if iso.level == sql.LevelReadCommitted && (!committedInWindow || fmt.Sprint(got) != "[doc-before doc-late]") {
				t.Fatalf("READ COMMITTED: insert committed in window %v, returned %v; want the late row deleted and returned by the re-check", committedInWindow, got)
			}
		})
	}
}

// The same window through NodeRepository.Delete (session isolation level):
// the late release's doc_id is returned and the release is backed up.
func TestIntegrationMySQLNodeDeleteBacksUpReleaseInsertedBeforeDelete(t *testing.T) {
	db := newIntegrationDB(t)
	if !db.IsMySQL() {
		t.Skip("MySQL only")
	}
	ctx := context.Background()
	repo := NewNodeRepository(db, &log.Logger{Logger: slog.Default()})
	kbID, nodeID := newTreeKB(t, db), uuid.NewString() // Delete locks the knowledge base row
	t.Cleanup(func() {
		db.Where("kb_id = ?", kbID).Delete(&domain.NodeRelease{})
		db.Where("kb_id = ?", kbID).Delete(&domain.NodeReleaseBackup{})
		db.Where("kb_id = ?", kbID).Delete(&domain.Node{})
	})
	must(t, db.WithContext(ctx).Create(&domain.Node{ID: nodeID, KBID: kbID, Name: "n", Type: domain.NodeTypeDocument, DocID: "doc-node", EditTime: time.Now()}).Error)
	must(t, db.WithContext(ctx).Create(newRelease(kbID, nodeID, "doc-before")).Error)
	late := newRelease(kbID, nodeID, "doc-late")
	var once sync.Once
	setDeleteLockedHook(t, func(_ *gorm.DB, model any, _ []string) {
		if _, ok := model.(*domain.NodeRelease); !ok {
			return
		}
		once.Do(func() {
			done := make(chan error, 1)
			go func() { done <- db.WithContext(ctx).Create(late).Error }()
			select {
			case err := <-done:
				must(t, err)
			case <-time.After(time.Second):
				t.Errorf("insert blocked: session is not READ COMMITTED?")
				<-done
			}
		})
	})

	got, err := repo.Delete(ctx, kbID, []string{nodeID})
	must(t, err)
	sort.Strings(got)
	var backups, left int64
	must(t, db.Model(&domain.NodeReleaseBackup{}).Where("id = ?", late.ID).Count(&backups).Error)
	must(t, db.Model(&domain.NodeRelease{}).Where("kb_id = ?", kbID).Count(&left).Error)
	if fmt.Sprint(got) != "[doc-before doc-late doc-node]" || backups != 1 || left != 0 {
		t.Fatalf("returned %v, late release backed up %d time(s), %d releases left", got, backups, left)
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
	for _, iso := range isolationLevels {
		t.Run(iso.name, func(t *testing.T) { testDeleteDocIDsUnderConcurrentPublish(t, db, iso.level) })
	}
}

func testDeleteDocIDsUnderConcurrentPublish(t *testing.T, db *pg.DB, level sql.IsolationLevel) {
	ctx := context.Background()
	kbID := uuid.NewString()
	nodes := []string{uuid.NewString(), uuid.NewString(), uuid.NewString()}
	t.Cleanup(func() { db.Where("kb_id = ?", kbID).Delete(&domain.NodeRelease{}) })

	deadline := time.Now().Add(3 * time.Second)
	var mu sync.Mutex
	inserted, returned := map[string]bool{}, map[string]bool{}
	var commits, deadlocks, maxPasses int
	var unexpected error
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
				// flat out, READ COMMITTED deletes chase new rows until the
				// pass limit and almost never commit; real publishes also
				// wait on the node row a delete has locked
				time.Sleep(time.Millisecond)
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
					got, err = deleteReturningDocIDsMySQL(tx, &domain.NodeRelease{}, "node_id", nodes, identityScope, nil)
					return err
				}, &sql.TxOptions{Isolation: level})
				mu.Lock()
				switch {
				case err == nil:
					commits++
					for _, d := range got {
						returned[d] = true
					}
				case isMySQLDeadlock(err):
					deadlocks++ // rolled back, simply retried
				case errors.Is(err, errMySQLDeleteMaxPasses):
					maxPasses++ // rolled back, simply retried
				default:
					if unexpected == nil {
						unexpected = err
					}
				}
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	t.Logf("deletes: %d committed, %d deadlocks, %d over the pass limit; %d inserted", commits, deadlocks, maxPasses, len(inserted))
	if unexpected != nil {
		t.Fatalf("delete failed: %v", unexpected)
	}
	if commits == 0 {
		t.Fatalf("no delete committed (%d deadlocks, %d over the pass limit): the invariant below would hold trivially", deadlocks, maxPasses)
	}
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

// GetOldNodeDocIDsByNodeID clears the doc_ids of older releases. Another
// transaction changes an old release's doc_id and commits while it runs: the
// doc_id that gets cleared must be the one returned (a plain SELECT followed
// by an UPDATE by condition would return the previous value and silently
// clear the new one).
func TestIntegrationMySQLGetOldDocIDsReturnsWhatItClears(t *testing.T) {
	db := newIntegrationDB(t)
	if !db.IsMySQL() {
		t.Skip("MySQL only")
	}
	ctx := context.Background()
	repo := NewNodeRepository(db, &log.Logger{Logger: slog.Default()})
	kbID, nodeID := uuid.NewString(), uuid.NewString()
	t.Cleanup(func() { db.Where("kb_id = ?", kbID).Delete(&domain.NodeRelease{}) })
	old, cur := newRelease(kbID, nodeID, "doc-old"), newRelease(kbID, nodeID, "doc-cur")
	old.UpdatedAt = time.Now().Add(-time.Minute)
	must(t, db.WithContext(ctx).Create(old).Error)
	must(t, db.WithContext(ctx).Create(cur).Error)

	// uncommitted change of the old release's doc_id (row locked)
	other := db.WithContext(ctx).Begin()
	defer other.Rollback()
	must(t, other.Exec("UPDATE node_releases SET doc_id = 'doc-new' WHERE id = ?", old.ID).Error)

	type result struct {
		ids []string
		err error
	}
	done := make(chan result, 1)
	go func() {
		ids, err := repo.GetOldNodeDocIDsByNodeID(ctx, cur.ID, nodeID)
		done <- result{ids, err}
	}()
	time.Sleep(300 * time.Millisecond) // GetOld is now waiting for the row lock
	must(t, other.Commit().Error)
	res := <-done
	must(t, res.err)
	var left []string
	must(t, db.Model(&domain.NodeRelease{}).Where("id = ?", old.ID).Pluck("doc_id", &left).Error)
	if fmt.Sprint(res.ids) != "[doc-new]" || fmt.Sprint(left) != "[]" {
		t.Fatalf("returned %v, old release doc_id now %v; want [doc-new] returned and cleared", res.ids, left)
	}
}
