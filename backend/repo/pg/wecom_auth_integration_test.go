//go:build integration

package pg

import (
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"sync"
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

// TestIntegrationConsoleMemberRepo covers the admin-console accounts of
// WeCom members who are not system administrators: adding them to a
// knowledge base, their login, the permission and account lookups done on
// every request, and removing them from every knowledge base when they leave.
func TestIntegrationConsoleMemberRepo(t *testing.T) {
	db := newIntegrationDB(t)
	logger := log.NewLogger(&config.Config{})
	r := NewWecomAuthRepo(db, logger)
	access := NewUserAccessRepository(db, logger)
	ctx := context.Background()
	cleanup := func() {
		db.Exec("DELETE FROM kb_users WHERE kb_id LIKE 'kb-cm-%'")
		db.Exec("DELETE FROM api_tokens WHERE kb_id LIKE 'kb-cm-%'")
		db.Exec("DELETE FROM users WHERE account LIKE 'wecom:%' OR id LIKE 'cm-%'")
	}
	cleanup()
	t.Cleanup(cleanup)
	countRows := func(query string, args ...any) int64 {
		t.Helper()
		var n int64
		if err := db.Raw(query, args...).Scan(&n).Error; err != nil {
			t.Fatal(err)
		}
		return n
	}

	// adding creates a "user" account linked to the userid
	alice, err := r.AddConsoleMember(ctx, "alice", "Alice", "kb-cm-1", consts.UserKBPermissionDocManage)
	if err != nil || alice.Account != "wecom:alice" || alice.Role != consts.UserRoleUser {
		t.Fatalf("add: %+v %v", alice, err)
	}
	if _, err := r.AddConsoleMember(ctx, "alice", "Alice", "kb-cm-1", consts.UserKBPermissionFullControl); !errors.Is(err, ErrKBMemberExists) {
		t.Fatalf("add twice: %v", err)
	}
	again, err := r.AddConsoleMember(ctx, "alice", "Alice B", "kb-cm-2", consts.UserKBPermissionDataOperate)
	if err != nil || again.ID != alice.ID {
		t.Fatalf("add to a second kb: %+v %v", again, err)
	}
	var name string
	db.Raw("SELECT name FROM user_identities WHERE union_id = 'alice'").Scan(&name)
	if name != "Alice B" {
		t.Fatalf("name not refreshed: %q", name)
	}
	bob, err := r.AddConsoleMember(ctx, "bob", "Bob", "kb-cm-1", consts.UserKBPermissionDataOperate)
	if err != nil {
		t.Fatal(err)
	}

	// a system administrator is never added as a member
	boss, err := r.UpsertConsoleUser(ctx, "boss", "Boss", consts.UserRoleAdmin)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.AddConsoleMember(ctx, "boss", "Boss", "kb-cm-1", consts.UserKBPermissionDocManage); !errors.Is(err, ErrConsoleUserIsAdmin) {
		t.Fatalf("admin added: %v", err)
	}
	if n := countRows("SELECT count(*) FROM kb_users WHERE user_id = ?", boss.ID); n != 0 {
		t.Fatalf("admin got %d memberships", n)
	}

	// an account that exists but is not linked to the userid is never taken over
	if err := db.Exec("INSERT INTO users (id, account, password, role) VALUES ('cm-manual', 'wecom:manual', 'x', 'user')").Error; err != nil {
		t.Fatal(err)
	}
	if _, err := r.AddConsoleMember(ctx, "manual", "M", "kb-cm-1", consts.UserKBPermissionDocManage); err == nil {
		t.Fatal("took over an unlinked account")
	}
	if n := countRows("SELECT count(*) FROM kb_users WHERE user_id = 'cm-manual'"); n != 0 {
		t.Fatalf("unlinked account got %d memberships", n)
	}

	// login: nobody linked, a member, an administrator no longer listed
	if u, kbs, err := r.LoginConsoleMember(ctx, "nobody", "N"); u != nil || kbs != 0 || err != nil {
		t.Fatalf("login unknown: %+v %d %v", u, kbs, err)
	}
	if n := countRows("SELECT count(*) FROM users WHERE account = 'wecom:nobody'"); n != 0 {
		t.Fatal("login created an account")
	}
	u, kbs, err := r.LoginConsoleMember(ctx, "alice", "Alice C")
	if err != nil || u == nil || u.ID != alice.ID || kbs != 2 {
		t.Fatalf("login member: %+v %d %v", u, kbs, err)
	}
	db.Raw("SELECT name FROM user_identities WHERE union_id = 'alice'").Scan(&name)
	if name != "Alice C" {
		t.Fatalf("login did not refresh the name: %q", name)
	}
	u, kbs, err = r.LoginConsoleMember(ctx, "boss", "Boss")
	if err != nil || u == nil || u.Role != consts.UserRoleUser || kbs != 0 {
		t.Fatalf("login former admin: %+v %d %v", u, kbs, err)
	}
	var role string
	db.Raw("SELECT role FROM users WHERE id = ?", boss.ID).Scan(&role)
	if role != string(consts.UserRoleUser) {
		t.Fatalf("former admin not demoted: %s", role)
	}

	// any-kb permission checks
	if err := db.Exec("INSERT INTO users (id, account, password, role) VALUES ('cm-admin', 'cm-admin', 'x', 'admin')").Error; err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		user string
		perm consts.UserKBPermission
		want bool
	}{
		{alice.ID, consts.UserKBPermissionDocManage, true},
		{alice.ID, consts.UserKBPermissionDataOperate, true},
		{alice.ID, consts.UserKBPermissionFullControl, false},
		{bob.ID, consts.UserKBPermissionDataOperate, true},
		{bob.ID, consts.UserKBPermissionDocManage, false},
		{boss.ID, consts.UserKBPermissionDocManage, false},
		{"cm-admin", consts.UserKBPermissionFullControl, true},
	} {
		if got, err := access.HasAnyKBPerm(ctx, c.user, c.perm); err != nil || got != c.want {
			t.Fatalf("HasAnyKBPerm(%s, %s) = %v %v, want %v", c.user, c.perm, got, err, c.want)
		}
	}
	if _, err := access.HasAnyKBPerm(ctx, "cm-missing", consts.UserKBPermissionDocManage); err == nil {
		t.Fatal("HasAnyKBPerm on a missing user")
	}
	if err := db.Exec("INSERT INTO kb_users (kb_id, user_id, perm) VALUES ('kb-cm-3', ?, 'full_control')", bob.ID).Error; err != nil {
		t.Fatal(err)
	}
	if got, err := access.HasAnyKBPerm(ctx, bob.ID, consts.UserKBPermissionDocManage); err != nil || !got {
		t.Fatalf("full control on one kb should satisfy doc_manage: %v %v", got, err)
	}

	// account lookups done on every request
	for _, c := range []struct {
		user  string
		found bool
		wecom string
	}{
		{alice.ID, true, "alice"},
		{"cm-admin", true, ""},
		{"cm-manual", true, ""},
		{"cm-missing", false, ""},
	} {
		found, wecom, err := access.GetConsoleAccount(ctx, c.user)
		if err != nil || found != c.found || wecom != c.wecom {
			t.Fatalf("GetConsoleAccount(%s) = %v %q %v", c.user, found, wecom, err)
		}
	}

	// the daily check looks only at WeCom "user" accounts with a membership
	if _, err := r.UpsertConsoleUser(ctx, "it", "IT", consts.UserRoleAdmin); err != nil {
		t.Fatal(err)
	}
	db.Exec("INSERT INTO kb_users (kb_id, user_id, perm) SELECT 'kb-cm-1', user_id, 'full_control' FROM user_identities WHERE union_id = 'it'")
	ids, err := r.ListConsoleMembersWithKB(ctx)
	if err != nil || !reflect.DeepEqual(ids, []string{"alice", "bob"}) {
		t.Fatalf("list: %v %v", ids, err)
	}

	// which of a list of userids are already in a knowledge base (the
	// picker marks them): only linked accounts with a membership there
	for _, c := range []struct {
		kb   string
		ids  []string
		want []string
	}{
		{"kb-cm-1", []string{"bob", "alice", "boss", "manual", "nobody"}, []string{"alice", "bob"}},
		{"kb-cm-2", []string{"bob", "alice"}, []string{"alice"}},
		{"kb-cm-9", []string{"alice"}, []string{}},
		{"kb-cm-1", nil, []string{}},
	} {
		got, err := r.KBMemberWecomUserIDs(ctx, c.kb, c.ids)
		if err != nil || got == nil || !reflect.DeepEqual(got, c.want) {
			t.Fatalf("KBMemberWecomUserIDs(%s, %v) = %v %v, want %v", c.kb, c.ids, got, err, c.want)
		}
	}

	// a member who left loses every membership and API token, keeps the account
	if err := db.Create(&domain.APIToken{ID: "cm-token", Name: "t", UserID: alice.ID, Token: "cm-token-secret", KbId: "kb-cm-1", Permission: consts.UserKBPermissionDocManage}).Error; err != nil {
		t.Fatal(err)
	}
	n, err := r.RemoveConsoleMemberships(ctx, "alice")
	if err != nil || n != 2 {
		t.Fatalf("remove: %d %v", n, err)
	}
	if n := countRows("SELECT count(*) FROM kb_users WHERE user_id = ?", alice.ID); n != 0 {
		t.Fatalf("%d memberships left", n)
	}
	if n := countRows("SELECT count(*) FROM api_tokens WHERE user_id = ?", alice.ID); n != 0 {
		t.Fatalf("%d tokens left", n)
	}
	if u, kbs, err := r.LoginConsoleMember(ctx, "alice", "Alice C"); err != nil || u == nil || kbs != 0 {
		t.Fatalf("login after removal: %+v %d %v", u, kbs, err)
	}
	if n := countRows("SELECT count(*) FROM kb_users WHERE user_id = ?", bob.ID); n != 2 {
		t.Fatalf("other members touched: %d", n)
	}
	if n, err := r.RemoveConsoleMemberships(ctx, "nobody"); err != nil || n != 0 {
		t.Fatalf("remove unknown: %d %v", n, err)
	}
	if ids, err := r.ListConsoleMembersWithKB(ctx); err != nil || !reflect.DeepEqual(ids, []string{"bob"}) {
		t.Fatalf("list after removal: %v %v", ids, err)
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

// TestIntegrationConsoleMemberRepoConcurrent: the same member added several
// times at once. Exactly one addition wins; the others are told the member
// is already there, and the permission is the winner's. Adding at once to
// two knowledge bases adds to both. An account that is not linked is still
// refused, not taken for "already a member".
func TestIntegrationConsoleMemberRepoConcurrent(t *testing.T) {
	db := newIntegrationDB(t)
	r := NewWecomAuthRepo(db, log.NewLogger(&config.Config{}))
	ctx := context.Background()
	cleanup := func() {
		db.Exec("DELETE FROM kb_users WHERE kb_id LIKE 'kb-cmc-%'")
		db.Exec("DELETE FROM user_identities WHERE union_id LIKE 'cmc%'")
		db.Exec("DELETE FROM users WHERE account LIKE 'wecom:cmc%'")
	}
	cleanup()
	t.Cleanup(cleanup)
	count := func(query string, args ...any) int64 {
		t.Helper()
		var n int64
		if err := db.Raw(query, args...).Scan(&n).Error; err != nil {
			t.Fatal(err)
		}
		return n
	}
	perms := []consts.UserKBPermission{consts.UserKBPermissionDocManage, consts.UserKBPermissionDataOperate, consts.UserKBPermissionFullControl}
	// together runs add i for i < n at the same moment and returns their errors
	together := func(n int, add func(i int) error) []error {
		errs := make([]error, n)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i := range n {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				errs[i] = add(i)
			}()
		}
		close(start)
		wg.Wait()
		return errs
	}
	const n = 6
	for round := range 4 {
		// a new member (round 0, 2) or one with an account in another
		// knowledge base already (round 1, 3)
		id := fmt.Sprintf("cmc%d", round)
		if round%2 == 1 {
			if _, err := r.AddConsoleMember(ctx, id, "Carol", "kb-cmc-other", consts.UserKBPermissionDocManage); err != nil {
				t.Fatal(err)
			}
		}
		errs := together(n, func(i int) error {
			_, err := r.AddConsoleMember(ctx, id, "Carol", "kb-cmc-1", perms[i%len(perms)])
			return err
		})
		winner := -1
		for i, err := range errs {
			switch {
			case err == nil && winner < 0:
				winner = i
			case err == nil:
				t.Fatalf("round %d: added twice (%d and %d)", round, winner, i)
			case !errors.Is(err, ErrKBMemberExists):
				t.Fatalf("round %d: addition %d: %v", round, i, err)
			}
		}
		if winner < 0 {
			t.Fatalf("round %d: nobody added: %v", round, errs)
		}
		if c := count("SELECT count(*) FROM users WHERE account = ?", "wecom:"+id); c != 1 {
			t.Fatalf("round %d: %d accounts", round, c)
		}
		if c := count("SELECT count(*) FROM user_identities WHERE source_type = ? AND union_id = ?", consts.SourceTypeWeCom, id); c != 1 {
			t.Fatalf("round %d: %d identities", round, c)
		}
		var got []string
		db.Raw(`SELECT kb_users.perm FROM kb_users JOIN user_identities ON user_identities.user_id = kb_users.user_id
			WHERE user_identities.union_id = ? AND kb_users.kb_id = 'kb-cmc-1'`, id).Scan(&got)
		if len(got) != 1 || got[0] != string(perms[winner%len(perms)]) {
			t.Fatalf("round %d: memberships %v, winner's perm %s", round, got, perms[winner%len(perms)])
		}
	}

	// a new member added to two knowledge bases at once: added to both
	for round := range 4 {
		id := fmt.Sprintf("cmcboth%d", round)
		kbs := []string{"kb-cmc-a", "kb-cmc-b"}
		errs := together(len(kbs), func(i int) error {
			_, err := r.AddConsoleMember(ctx, id, "Dave", kbs[i], consts.UserKBPermissionDocManage)
			return err
		})
		if errs[0] != nil || errs[1] != nil {
			t.Fatalf("round %d: %v", round, errs)
		}
		if c := count(`SELECT count(*) FROM kb_users JOIN user_identities ON user_identities.user_id = kb_users.user_id
			WHERE user_identities.union_id = ?`, id); c != 2 {
			t.Fatalf("round %d: %d memberships", round, c)
		}
	}

	// an account not linked to the userid: refused, at once or not
	if err := db.Exec("INSERT INTO users (id, account, password, role) VALUES ('cmc-manual', 'wecom:cmcmanual', 'x', 'user')").Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Exec("DELETE FROM users WHERE id = 'cmc-manual'") })
	for i, err := range together(3, func(int) error {
		_, err := r.AddConsoleMember(ctx, "cmcmanual", "M", "kb-cmc-1", consts.UserKBPermissionDocManage)
		return err
	}) {
		if err == nil || errors.Is(err, ErrKBMemberExists) {
			t.Fatalf("unlinked account, addition %d: %v", i, err)
		}
	}
	if c := count("SELECT count(*) FROM kb_users WHERE user_id = 'cmc-manual'"); c != 0 {
		t.Fatalf("unlinked account added: %d", c)
	}
}
