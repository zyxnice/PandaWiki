//go:build loadtest && integration

// Cost of a permission recompute on MySQL: one folder with PW_ACL_DOCS
// inheriting documents of PW_ACL_CONTENT_BYTES each is restricted, then
// moved under another folder, then opened again (the last only up to
// domain.MaxNodeACLChanges: narrowing is not limited, widening is). For
// each step it reports how long the knowledge base's tree lock was held
// (the transaction), the rows changed and the binlog written (ROW format
// with a full row image logs every changed row twice, body included).
// PW_ACL_CONTENT_BYTES=8192 makes bodies of 14 KB.
//
//	PW_LOAD_MYSQL_DSN='pw:pw@tcp(127.0.0.1:3306)/pandawiki' \
//	PW_LOAD_ROOT_DSN='root:rootpw@tcp(127.0.0.1:3306)/' \
//	PW_ACL_DOCS=1998 PW_ACL_CONTENT_BYTES=8192 \
//	go test -tags "integration loadtest" ./repo/pg -run MeasureMySQLNodeACL -v -timeout 20m
package pg

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	_ "github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/store/pg"
)

func binlogPos(t *testing.T, root *sql.DB) (string, int64) {
	t.Helper()
	rows, err := root.Query("SHOW MASTER STATUS")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	cols, _ := rows.Columns()
	vals := make([]sql.RawBytes, len(cols))
	ptrs := make([]any, len(cols))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	if !rows.Next() {
		t.Fatal("binary log is off")
	}
	if err := rows.Scan(ptrs...); err != nil {
		t.Fatal(err)
	}
	var pos int64
	if _, err := fmt.Sscan(string(vals[1]), &pos); err != nil {
		t.Fatal(err)
	}
	return string(vals[0]), pos
}

func TestMeasureMySQLNodeACL(t *testing.T) {
	dsn, rootDSN := os.Getenv("PW_LOAD_MYSQL_DSN"), os.Getenv("PW_LOAD_ROOT_DSN")
	if dsn == "" || rootDSN == "" {
		t.Skip("PW_LOAD_MYSQL_DSN and PW_LOAD_ROOT_DSN not set")
	}
	// default: as many as one operation may change (the folder, its parent
	// and the documents)
	docs, size := envInt("PW_ACL_DOCS", domain.MaxNodeACLChanges-2), envInt("PW_ACL_CONTENT_BYTES", 8192)
	db, err := pg.NewDB(&config.Config{DB: config.DBConfig{Driver: config.DBDriverMySQL, MySQLDSN: dsn, MySQLDatabase: mysqlDatabaseOf(t, dsn)}})
	if err != nil {
		t.Fatal(err)
	}
	root, err := sql.Open("mysql", rootDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	logger := &log.Logger{Logger: slog.Default()}
	repo := NewNodeRepository(db, logger)
	ctx := context.Background()

	kb, nav := uuid.NewString(), uuid.NewString()
	must(t, db.Create(&domain.KnowledgeBase{ID: kb, Name: "acl-load-" + kb[:8], CreatedAt: time.Now(), UpdatedAt: time.Now()}).Error)
	must(t, db.Create(&domain.Nav{ID: nav, KbID: kb, Name: "nav"}).Error)
	group := &domain.AuthGroup{Name: "dev", KbID: kb, CreatedAt: time.Now(), UpdatedAt: time.Now()}
	must(t, db.Create(group).Error)
	t.Cleanup(func() {
		var ids []string
		db.Model(&domain.Node{}).Where("kb_id = ?", kb).Pluck("id", &ids)
		for start := 0; start < len(ids); start += 500 {
			db.Where("node_id IN ?", ids[start:min(start+500, len(ids))]).Delete(&domain.NodeAuthGroup{})
		}
		db.Where("kb_id = ?", kb).Delete(&domain.NodeACLInherit{})
		db.Where("kb_id = ?", kb).Delete(&domain.Node{})
		db.Where("kb_id = ?", kb).Delete(&domain.Nav{})
		db.Where("kb_id = ?", kb).Delete(&domain.AuthGroup{})
		db.Where("id = ?", kb).Delete(&domain.KnowledgeBase{})
	})

	mkFolder := func(parent string) string {
		id, err := repo.Create(ctx, &domain.CreateNodeReq{KBID: kb, NavId: nav, ParentID: parent, Type: domain.NodeTypeFolder, Name: "f", MaxNode: 1 << 30}, "u")
		must(t, err)
		return id
	}
	folder, target := mkFolder(""), mkFolder("")
	body := strings.Repeat("内容x", size/4)
	start := time.Now()
	for i := 0; i < docs; i += 200 {
		var nodes []domain.Node
		var inherits []domain.NodeACLInherit
		for j := i; j < min(i+200, docs); j++ {
			id := uuid.NewString()
			nodes = append(nodes, domain.Node{ID: id, KBID: kb, NavId: nav, ParentID: folder, Type: domain.NodeTypeDocument, Name: fmt.Sprint("d", j),
				Content: body, Position: float64(j), Permissions: domain.OpenNodeACL().Permissions, EditTime: time.Now(), CreatedAt: time.Now(), UpdatedAt: time.Now()})
			inherits = append(inherits, domain.NodeACLInherit{NodeID: id, KBID: kb, Inherit: true, UpdatedAt: time.Now()})
		}
		must(t, db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Create(&nodes).Error; err != nil {
				return err
			}
			return tx.Create(&inherits).Error
		}))
	}
	t.Logf("seeded %d documents of %d bytes in %s", docs, len(body), time.Since(start).Round(time.Millisecond))

	restricted := aclOf(pPartial, group.ID)
	measure := func(what string, op func() (*domain.NodeACLChange, error)) {
		t.Helper()
		file, before := binlogPos(t, root)
		rowsBefore := globalStatus(t, root, "Innodb_rows_updated")
		start := time.Now()
		c, err := op()
		took := time.Since(start)
		must(t, err)
		file2, after := binlogPos(t, root)
		binlog := "n/a (log rotated)"
		if file2 == file {
			binlog = fmt.Sprintf("%.1f MiB", float64(after-before)/(1<<20))
		}
		t.Logf("%-28s changed %5d nodes, tree lock held %8s, rows updated %6d, binlog %s",
			what, c.Impact.Changed, took.Round(time.Millisecond), globalStatus(t, root, "Innodb_rows_updated")-rowsBefore, binlog)
	}
	measure("restrict the folder", func() (*domain.NodeACLChange, error) {
		return repo.EditNodeACL(ctx, NodeACLEdit{KBID: kb, IDs: []string{folder}, ACL: restricted})
	})
	must(t, aclErr(repo.EditNodeACL(ctx, NodeACLEdit{KBID: kb, IDs: []string{target}, ACL: aclOf(pClosed)})))
	// the folder follows its parent from now on (at the top level: open);
	// setup only, not measured: a widening of more than the limit is
	// refused, so the limit is lifted for this one step
	limit := maxNodeACLChanges
	maxNodeACLChanges = docs + 10
	_ = confirmed(t, func(token string) (*domain.NodeACLChange, error) {
		return repo.EditNodeACL(ctx, NodeACLEdit{KBID: kb, IDs: []string{folder}, Inherit: true, ConfirmWiden: token})
	})
	maxNodeACLChanges = limit
	measure("move it under a closed one", func() (*domain.NodeACLChange, error) {
		return repo.MoveNodeBetweenACL(ctx, folder, target, "", "", kb, "")
	})
	if docs+2 > domain.MaxNodeACLChanges {
		// only narrowing is allowed beyond the limit
		t.Logf("opening %d documents again is over the limit of %d: not measured", docs+2, domain.MaxNodeACLChanges)
		return
	}
	var impact domain.NodeACLImpact
	if _, err := repo.EditNodeACL(ctx, NodeACLEdit{KBID: kb, IDs: []string{target}, ACL: aclOf(pOpen)}); err != nil {
		impact = wantWiden(t, "open the parent again", err, docs+2)
	}
	measure("open the parent again", func() (*domain.NodeACLChange, error) {
		return repo.EditNodeACL(ctx, NodeACLEdit{KBID: kb, IDs: []string{target}, ACL: aclOf(pOpen), ConfirmWiden: impact.Token})
	})
}
