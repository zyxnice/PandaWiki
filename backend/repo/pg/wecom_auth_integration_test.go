//go:build integration

package pg

import (
	"context"
	"os"
	"testing"

	mysqldriver "github.com/go-sql-driver/mysql"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/store/pg"
)

// Integration tests run against a real database:
//
//	PW_IT_PG_DSN=postgres://...            go test -tags integration ./repo/pg -run Integration
//	PW_IT_MYSQL_DSN=user:pw@tcp(host)/db   go test -tags integration ./repo/pg -run Integration
//
// With PW_IT_MYSQL_DSN set the MySQL driver is used.
func newIntegrationDB(t *testing.T) *pg.DB {
	t.Helper()
	closeOnCleanup := func(db *pg.DB) *pg.DB {
		t.Cleanup(func() {
			if sqlDB, err := db.DB.DB(); err == nil {
				_ = sqlDB.Close()
			}
		})
		return db
	}
	if dsn := os.Getenv("PW_IT_MYSQL_DSN"); dsn != "" {
		db, err := pg.NewDB(&config.Config{DB: config.DBConfig{Driver: config.DBDriverMySQL, MySQLDSN: dsn, MySQLDatabase: mysqlDatabaseOf(t, dsn)}})
		if err != nil {
			t.Fatal(err)
		}
		return closeOnCleanup(db)
	}
	dsn := os.Getenv("PW_IT_PG_DSN")
	if dsn == "" {
		t.Skip("PW_IT_PG_DSN / PW_IT_MYSQL_DSN not set")
	}
	wd, _ := os.Getwd()
	t.Chdir(wd + "/../../store/pg") // migrations are loaded from ./migration
	db, err := pg.NewDB(&config.Config{PG: config.PGConfig{DSN: dsn}})
	if err != nil {
		t.Fatal(err)
	}
	return closeOnCleanup(db)
}

func TestIntegrationWecomAuthRepo(t *testing.T) {
	db := newIntegrationDB(t)
	logger := log.NewLogger(&config.Config{})
	r := NewWecomAuthRepo(db, logger)
	ctx := context.Background()
	db.Exec("DELETE FROM auths WHERE source_type = 'wecom'")
	db.Exec("DELETE FROM users WHERE account LIKE 'wecom:%'")

	a1, err := r.UpsertKBAuth(ctx, "kb-it", "zhangsan", "10.0.0.1", domain.AuthUserInfo{Username: "张三"})
	if err != nil {
		t.Fatal(err)
	}
	a2, err := r.UpsertKBAuth(ctx, "kb-it", "zhangsan", "10.0.0.2", domain.AuthUserInfo{Username: "张三丰"})
	if err != nil {
		t.Fatal(err)
	}
	if a1.ID == 0 || a1.ID != a2.ID || a2.IP != "10.0.0.2" || a2.UserInfo.Username != "张三丰" || a2.SourceType != consts.SourceTypeWeCom {
		t.Fatalf("upsert: %+v / %+v", a1, a2)
	}
	a3, err := r.UpsertKBAuth(ctx, "kb-it-2", "zhangsan", "", domain.AuthUserInfo{})
	if err != nil || a3.ID == a1.ID {
		t.Fatalf("other kb: %+v %v", a3, err)
	}
	got, err := r.GetKBAuth(ctx, "kb-it", a1.ID)
	if err != nil || got.UnionID != "zhangsan" {
		t.Fatalf("get: %+v %v", got, err)
	}
	if _, err := r.GetKBAuth(ctx, "kb-it-2", a1.ID); err == nil {
		t.Fatal("auth leaked across kbs")
	}

	u1, err := r.UpsertConsoleUser(ctx, "boss", "老板", consts.UserRoleAdmin)
	if err != nil {
		t.Fatal(err)
	}
	u2, err := r.UpsertConsoleUser(ctx, "boss", "老板2", consts.UserRoleAdmin)
	if err != nil || u2.ID != u1.ID || u1.Account != "wecom:boss" || u1.Role != consts.UserRoleAdmin {
		t.Fatalf("console user: %+v %+v %v", u1, u2, err)
	}
	if _, err := r.UpsertConsoleUser(ctx, "it", "IT", consts.UserRoleAdmin); err != nil {
		t.Fatal(err)
	}

	n, err := r.DemoteConsoleUsersExcept(ctx, []string{"it"})
	if err != nil || n != 1 {
		t.Fatalf("demote: %d %v", n, err)
	}
	var role string
	db.Raw("SELECT role FROM users WHERE id = ?", u1.ID).Scan(&role)
	if role != string(consts.UserRoleUser) {
		t.Fatalf("boss role = %s", role)
	}
	n, err = r.DemoteConsoleUsersExcept(ctx, nil)
	if err != nil || n != 1 {
		t.Fatalf("demote all: %d %v", n, err)
	}

	// an existing local account is never taken over
	if err := db.Exec("INSERT INTO users (id, account, password, role) VALUES ('manual-1', 'wecom:manual', 'x', 'admin')").Error; err != nil {
		t.Fatal(err)
	}
	if _, err := r.UpsertConsoleUser(ctx, "manual", "M", consts.UserRoleAdmin); err == nil {
		t.Fatal("took over an unlinked account")
	}

	// deleting the user removes the identity
	if err := db.Exec("DELETE FROM users WHERE id = ?", u1.ID).Error; err != nil {
		t.Fatal(err)
	}
	var cnt int64
	db.Raw("SELECT count(*) FROM user_identities WHERE user_id = ?", u1.ID).Scan(&cnt)
	if cnt != 0 {
		t.Fatalf("identity not cascaded: %d", cnt)
	}
}

// mysqlDatabaseOf is the database named in dsn; the application requires it
// explicitly as MYSQL_DATABASE.
func mysqlDatabaseOf(t testing.TB, dsn string) string {
	t.Helper()
	cfg, err := mysqldriver.ParseDSN(dsn)
	if err != nil {
		t.Fatal(err)
	}
	return cfg.DBName
}
