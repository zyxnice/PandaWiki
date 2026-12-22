package pg

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/samber/lo"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/chaitin/panda-wiki/domain"
)

// MySQL replacements for PostgreSQL-only queries (DISTINCT ON, RETURNING,
// WITH RECURSIVE). They avoid CTEs and window functions so they run on
// MySQL 5.7, and keep IN lists and result sets in small batches so no
// statement holds the shared instance for long.

// mysqlBatchSize bounds IN lists, multi-row INSERTs and DELETEs on MySQL.
const mysqlBatchSize = 500

// contentSearchSlots caps how many admin "name LIKE '%x%' OR content LIKE
// '%x%'" searches one process runs on MySQL at a time. Each one scans every
// document body of the knowledge base (about 1s for 2000 x 12KB documents on
// a small 5.7 instance), so without a cap a burst of admin searches would
// tie up the whole connection pool and several CPU cores of the shared
// instance. Extra searches wait in the process, bounded by their context.
var contentSearchSlots = make(chan struct{}, 2)

// contentSearchWait bounds the wait for a slot when the caller's context has
// no deadline of its own.
const contentSearchWait = 10 * time.Second

// findWithContentSearch runs query.Find(dest). When search is set on MySQL it
// first takes a contentSearchSlot, waiting at most until ctx is done (or
// contentSearchWait if ctx has no deadline). PostgreSQL behaves exactly as
// before.
func (r *NodeRepository) findWithContentSearch(ctx context.Context, query *gorm.DB, search string, dest any) error {
	if search != "" && r.db.IsMySQL() {
		if _, ok := ctx.Deadline(); !ok {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, contentSearchWait)
			defer cancel()
		}
		select {
		case contentSearchSlots <- struct{}{}:
			defer func() { <-contentSearchSlots }()
		case <-ctx.Done():
			return fmt.Errorf("wait for document search slot: %w", ctx.Err())
		}
		// Once started, the scan runs under the statement timeout (equal to
		// the server's max_execution_time) rather than the caller's context:
		// cancelling mid-query would drop the connection while the server
		// keeps scanning, and the pool would open another one.
		query = query.WithContext(context.WithoutCancel(ctx))
	}
	return query.Find(dest).Error
}

// latestNodeReleasesMySQL is the MySQL form of
//
//	SELECT DISTINCT ON (node_id) <cols> FROM node_releases WHERE <scope>
//	ORDER BY node_id, updated_at DESC, id DESC
//
// cols are plain node_releases column names; scope adds conditions on
// unqualified node_releases columns.
//
// node_releases.updated_at is NOT NULL on MySQL, so the NULL-first ordering
// of PostgreSQL's DESC never comes into play. Releases of one node that share
// the same updated_at (to the microsecond) are a tie: the one with the
// largest id wins, as in every other "latest release" query (the PostgreSQL
// forms order by updated_at DESC, id DESC too).
func latestNodeReleasesMySQL(tx *gorm.DB, cols []string, scope func(*gorm.DB) *gorm.DB) ([]*domain.NodeRelease, error) {
	db := tx.Session(&gorm.Session{NewDB: true})
	latest := scope(db.Model(&domain.NodeRelease{})).
		Select("node_id, MAX(updated_at) AS max_updated_at").
		Group("node_id")
	qualified := make([]string, len(cols))
	for i, c := range cols {
		qualified[i] = "nr." + c
	}
	var rows []*domain.NodeRelease
	if err := db.Table("node_releases AS nr").
		Joins("JOIN (?) AS latest ON latest.node_id = nr.node_id AND nr.updated_at = latest.max_updated_at", latest).
		Select(strings.Join(qualified, ", ")).
		Order("nr.node_id, nr.id DESC").
		Find(&rows).Error; err != nil {
		return nil, err
	}
	// ties on updated_at: rows are ordered by id descending, keep the first
	// (largest id) per node
	return lo.UniqBy(rows, func(nr *domain.NodeRelease) string { return nr.NodeID }), nil
}

// traverseLatestNodeReleasesMySQL walks the latest release of every node in
// node_id order, one keyset page at a time instead of one long cursor.
func traverseLatestNodeReleasesMySQL(ctx context.Context, db *gorm.DB, callback func(*domain.NodeRelease) error) error {
	after := ""
	for {
		var nodeIDs []string
		if err := db.WithContext(ctx).Model(&domain.NodeRelease{}).
			Distinct("node_id").
			Where("node_id > ?", after).
			Order("node_id").
			Limit(mysqlBatchSize).
			Pluck("node_id", &nodeIDs).Error; err != nil {
			return err
		}
		if len(nodeIDs) == 0 {
			return nil
		}
		releases, err := latestNodeReleasesMySQL(db.WithContext(ctx), []string{"id", "node_id", "kb_id"}, func(q *gorm.DB) *gorm.DB {
			return q.Where("node_id IN ?", nodeIDs)
		})
		if err != nil {
			return err
		}
		for _, nr := range releases {
			if err := callback(nr); err != nil {
				return err
			}
		}
		after = nodeIDs[len(nodeIDs)-1]
	}
}

// nodePathsMySQL replaces the WITH RECURSIVE path query: starting from the
// releases of docIDs it walks parent_id upwards one level per query, at
// most 20 levels, and reports the paths that reach a root node.
func nodePathsMySQL(ctx context.Context, db *gorm.DB, docIDs []string) (map[string]*NodePathInfo, error) {
	type row struct {
		NodeID   string `gorm:"column:node_id"`
		ParentID string `gorm:"column:parent_id"`
		Name     string `gorm:"column:name"`
		DocID    string `gorm:"column:doc_id"`
	}
	type walk struct {
		docID string
		ids   []string
		names []string
		next  string // parent still to resolve
	}

	var walks []*walk
	for _, chunk := range lo.Chunk(lo.Uniq(docIDs), mysqlBatchSize) {
		var starts []row
		if err := db.WithContext(ctx).Model(&domain.NodeRelease{}).
			Select("node_id, COALESCE(parent_id, '') AS parent_id, COALESCE(name, '') AS name, doc_id").
			Where("doc_id IN ?", chunk).
			Order("updated_at").
			Find(&starts).Error; err != nil {
			return nil, err
		}
		for _, s := range starts {
			walks = append(walks, &walk{docID: s.DocID, ids: []string{s.NodeID}, names: []string{s.Name}, next: s.ParentID})
		}
	}

	result := make(map[string]*NodePathInfo, len(docIDs))
	finish := func(w *walk) {
		result[w.docID] = &NodePathInfo{DocID: w.docID, PathIDs: w.ids, PathNames: w.names, Depth: len(w.ids)}
	}
	for depth := 1; depth <= 20 && len(walks) > 0; depth++ {
		pending := make([]*walk, 0, len(walks))
		for _, w := range walks {
			if w.next == "" {
				finish(w)
				continue
			}
			pending = append(pending, w)
		}
		if depth == 20 || len(pending) == 0 {
			break
		}
		parentIDs := lo.Uniq(lo.Map(pending, func(w *walk, _ int) string { return w.next }))
		parents := make(map[string]row, len(parentIDs))
		for _, chunk := range lo.Chunk(parentIDs, mysqlBatchSize) {
			var rows []row
			if err := db.WithContext(ctx).Model(&domain.NodeRelease{}).
				Select("node_id, COALESCE(parent_id, '') AS parent_id, COALESCE(name, '') AS name, doc_id").
				Where("node_id IN ? AND doc_id != ''", chunk).
				Order("updated_at").
				Find(&rows).Error; err != nil {
				return nil, err
			}
			for _, p := range rows {
				parents[p.NodeID] = p // latest release wins
			}
		}
		walks = walks[:0]
		for _, w := range pending {
			p, ok := parents[w.next]
			if !ok {
				continue // dangling parent: no complete path, as in the CTE
			}
			w.ids = append([]string{p.NodeID}, w.ids...)
			w.names = append([]string{p.Name}, w.names...)
			w.next = p.ParentID
			walks = append(walks, w)
		}
	}
	return result, nil
}

// mysqlDeleteMaxPasses bounds the re-check loop of deleteReturningDocIDsMySQL.
// Each pass only finds rows committed by other transactions during the
// previous pass; if writers keep up for this long the transaction is rolled
// back instead of looping on the shared instance.
const mysqlDeleteMaxPasses = 10

// errMySQLDeleteMaxPasses: rows were still being inserted after
// mysqlDeleteMaxPasses passes; the transaction must be rolled back.
var errMySQLDeleteMaxPasses = fmt.Errorf("rows still being inserted after %d passes", mysqlDeleteMaxPasses)

// mysqlDeleteLockedHook, when set (tests only), runs after a batch of rows has
// been locked and before it is deleted.
var mysqlDeleteLockedHook func(tx *gorm.DB, model any, lockedIDs []string)

type mysqlLockedDocRow struct {
	ID    string
	DocID string
}

// deleteReturningDocIDsMySQL replaces DELETE ... RETURNING doc_id. tx must be
// a transaction. It must not lose a doc_id under either isolation level:
//
//   - the rows are read with SELECT id, doc_id ... FOR UPDATE (a plain SELECT
//     under REPEATABLE READ reads the snapshot, not the latest rows);
//   - only the locked primary keys are deleted. Under READ COMMITTED there
//     are no gap locks, so another transaction can still commit a new row
//     matching column IN (...) after the locking read; deleting by the
//     column condition would delete it without returning its doc_id;
//   - after a pass it checks again and deletes rows committed in the
//     meantime, until a pass finds nothing (at most mysqlDeleteMaxPasses).
//
// beforeDelete, when not nil, runs on each batch of locked rows before they
// are deleted (e.g. to back up exactly the rows being deleted).
func deleteReturningDocIDsMySQL(tx *gorm.DB, model any, column string, ids []string, scope func(*gorm.DB) *gorm.DB, beforeDelete func(tx *gorm.DB, lockedIDs []string) error) ([]string, error) {
	var docIDs []string
	for pass := 0; ; pass++ {
		found := false
		for _, chunk := range lo.Chunk(ids, mysqlBatchSize) {
			var rows []mysqlLockedDocRow
			if err := scope(tx.Model(model)).Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).
				Select("id", "doc_id").Where(column+" IN ?", chunk).Find(&rows).Error; err != nil {
				return nil, err
			}
			if len(rows) == 0 {
				continue
			}
			if pass >= mysqlDeleteMaxPasses {
				return nil, fmt.Errorf("delete %T: %w", model, errMySQLDeleteMaxPasses)
			}
			found = true
			lockedIDs := make([]string, len(rows))
			for i, row := range rows {
				lockedIDs[i] = row.ID
				docIDs = append(docIDs, row.DocID)
			}
			if mysqlDeleteLockedHook != nil {
				mysqlDeleteLockedHook(tx, model, lockedIDs)
			}
			if beforeDelete != nil {
				if err := beforeDelete(tx, lockedIDs); err != nil {
					return nil, err
				}
			}
			// one batch of nodes can have far more release rows than
			// mysqlBatchSize: keep each IN list (placeholders) bounded
			for _, idChunk := range lo.Chunk(lockedIDs, mysqlBatchSize) {
				if err := scope(tx.Model(model)).Where("id IN ?", idChunk).Delete(model).Error; err != nil {
					return nil, err
				}
			}
		}
		if !found {
			return docIDs, nil
		}
	}
}
