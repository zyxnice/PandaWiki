//go:build integration

package pg

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
)

// TestIntegrationMCPTokenRepo: every MCPTokenRepo method, and the system
// revocations (member removed, account deleted, knowledge base deleted,
// WeCom member left), against PostgreSQL or MySQL.
func TestIntegrationMCPTokenRepo(t *testing.T) {
	e := newITEnv(t)
	ctx := e.ctx
	sock, _ := fakeCaddyAdmin(t)
	users := NewUserRepository(e.db, e.logger)
	kbRepo := NewKnowledgeBaseRepository(e.db, &config.Config{CaddyAPI: sock}, e.logger, nil)
	r := NewMCPTokenRepo(e.db, e.logger)

	kbA, adminID, _ := e.newKB(t, kbRepo, users, "mcp-a")
	kbB, _, _ := e.newKB(t, kbRepo, users, "mcp-b")
	member := &domain.User{ID: uuid.NewString(), Account: e.id("mcp-member"), Password: "Passw0rd!", Role: consts.UserRoleUser}
	must(t, users.CreateUser(ctx, member, consts.LicenseEditionEnterprise))
	must(t, kbRepo.CreateKBUser(ctx, &domain.KBUsers{KBId: kbA, UserId: member.ID, Perm: consts.UserKBPermissionDocManage}))
	must(t, e.db.Create(&domain.UserIdentity{UserID: member.ID, SourceType: consts.SourceTypeWeCom, UnionID: e.id("wecom"), Name: "成员甲"}).Error)
	t.Cleanup(func() {
		e.db.Where("user_id IN ?", []string{member.ID, adminID}).Delete(&domain.MCPToken{})
		e.db.Where("user_id = ?", member.ID).Delete(&domain.UserIdentity{})
	})

	now := time.Now()
	created := 0
	newToken := func(user, kb string, perm consts.UserKBPermission) *domain.MCPToken {
		id := uuid.NewString()
		created++ // later tokens are newer
		return &domain.MCPToken{ID: id, UserID: user, KBID: kb, Name: "it " + id[:4], TokenHash: e.id(id), TokenPrefix: "pwmcp_" + id[:8],
			Permission: perm, ExpiresAt: now.Add(24 * time.Hour), CreatedAt: now.Add(time.Duration(created) * time.Millisecond)}
	}

	// Create: at most maxActive valid tokens per account and knowledge base
	t1 := newToken(member.ID, kbA, consts.UserKBPermissionDocManage)
	must(t, r.Create(ctx, t1, 2, 100, now))
	t2 := newToken(member.ID, kbA, consts.UserKBPermissionDocManage)
	must(t, r.Create(ctx, t2, 2, 100, now))
	if err := r.Create(ctx, newToken(member.ID, kbA, consts.UserKBPermissionDocManage), 2, 100, now); !errors.Is(err, domain.ErrMCPTokenLimit) {
		t.Fatalf("third token: %v", err)
	}
	// another knowledge base has its own limit
	tB := newToken(member.ID, kbB, consts.UserKBPermissionDocManage)
	must(t, r.Create(ctx, tB, 2, 100, now))
	// expired tokens do not count
	must(t, e.db.Model(&domain.MCPToken{}).Where("id = ?", t2.ID).Update("expires_at", now.Add(-time.Second)).Error)
	t3 := newToken(member.ID, kbA, consts.UserKBPermissionDocManage)
	must(t, r.Create(ctx, t3, 2, 100, now))
	if err := r.Create(ctx, newToken("no-such-user-"+e.tag, kbA, consts.UserKBPermissionDocManage), 2, 100, now); err == nil {
		t.Fatal("token of a missing account created")
	}
	// and at most maxPerUser valid tokens per account over all knowledge
	// bases: t1, tB and t3 are valid (t2 expired)
	if err := r.Create(ctx, newToken(member.ID, kbB, consts.UserKBPermissionDocManage), 2, 3, now); !errors.Is(err, domain.ErrMCPTokenUserLimit) {
		t.Fatalf("token over the account limit: %v", err)
	}
	if n := mustRet[int64](t)(func() (int64, error) {
		var n int64
		err := e.db.Model(&domain.MCPToken{}).Where("user_id = ?", member.ID).Count(&n).Error
		return n, err
	}()); n != 4 {
		t.Fatalf("tokens of the account: %d", n)
	}

	// GetAuthRow: the token with its creator's standing
	row := mustRet[*domain.MCPTokenAuthRow](t)(r.GetAuthRow(ctx, t1.TokenHash))
	if row == nil || row.ID != t1.ID || !row.UserFound || row.UserRole != consts.UserRoleUser || !row.KBFound ||
		row.KBPerm != consts.UserKBPermissionDocManage || row.Permission != consts.UserKBPermissionDocManage ||
		row.RevokedAt != nil || row.LastUsedAt != nil || row.ExpiresAt.Sub(t1.ExpiresAt).Abs() > time.Millisecond {
		t.Fatalf("auth row: %+v", row)
	}
	if row := mustRet[*domain.MCPTokenAuthRow](t)(r.GetAuthRow(ctx, tB.TokenHash)); row == nil || row.KBPerm != "" || !row.KBFound {
		t.Fatalf("auth row without membership: %+v", row)
	}
	if row := mustRet[*domain.MCPTokenAuthRow](t)(r.GetAuthRow(ctx, "unknown-"+e.tag)); row != nil {
		t.Fatalf("unknown hash: %+v", row)
	}

	// ListByUser / ListByKB: newest first, with names, never the hash
	mine := mustRet[[]*domain.MCPTokenListItem](t)(r.ListByUser(ctx, member.ID, 10))
	if len(mine) != 4 {
		t.Fatalf("tokens of member: %d", len(mine))
	}
	for _, it := range mine {
		if it.UserAccount != member.Account || it.UserName != "成员甲" || it.KBName == "" {
			t.Fatalf("list item: %+v", it)
		}
	}
	if l := mustRet[[]*domain.MCPTokenListItem](t)(r.ListByUser(ctx, member.ID, 1)); len(l) != 1 || l[0].ID != t3.ID {
		t.Fatalf("limit 1: %+v", l)
	}
	adminToken := newToken(adminID, kbA, consts.UserKBPermissionFullControl)
	must(t, r.Create(ctx, adminToken, 2, 100, now))
	ofA := mustRet[[]*domain.MCPTokenListItem](t)(r.ListByKB(ctx, kbA, 10))
	if len(ofA) != 4 {
		t.Fatalf("tokens of A: %d", len(ofA))
	}
	for _, it := range ofA {
		if it.KBID != kbA {
			t.Fatalf("token of another knowledge base listed: %+v", it)
		}
		if it.UserID == adminID && (it.UserName != "" || it.UserAccount == "") {
			t.Fatalf("local account: %+v", it)
		}
	}
	if row := mustRet[*domain.MCPTokenAuthRow](t)(r.GetAuthRow(ctx, adminToken.TokenHash)); row.UserRole != consts.UserRoleAdmin || row.KBPerm != "" {
		t.Fatalf("admin auth row: %+v", row)
	}

	// Revoke: scoped to the owner or the knowledge base
	if err := r.Revoke(ctx, t1.ID, adminID, "", adminID, now); !errors.Is(err, domain.ErrMCPTokenNotFound) {
		t.Fatalf("revoke another account's token as owner: %v", err)
	}
	if err := r.Revoke(ctx, t1.ID, "", kbB, adminID, now); !errors.Is(err, domain.ErrMCPTokenNotFound) {
		t.Fatalf("revoke a token of A within B: %v", err)
	}
	if err := r.Revoke(ctx, t1.ID, "", "", adminID, now); err == nil {
		t.Fatal("revoke without scope")
	}
	must(t, r.Revoke(ctx, t1.ID, member.ID, "", member.ID, now))
	must(t, r.Revoke(ctx, t1.ID, member.ID, "", member.ID, now)) // again: nothing changes
	must(t, r.Revoke(ctx, t3.ID, "", kbA, adminID, now))
	var got domain.MCPToken
	must(t, e.db.Where("id = ?", t3.ID).First(&got).Error)
	if got.RevokedAt == nil || got.RevokedBy == nil || *got.RevokedBy != adminID {
		t.Fatalf("revoked token: %+v", got)
	}
	if row := mustRet[*domain.MCPTokenAuthRow](t)(r.GetAuthRow(ctx, t1.TokenHash)); row.RevokedAt == nil {
		t.Fatal("revocation not visible")
	}

	// TouchLastUsed: once, then not again before notBefore
	if ok := mustRet[bool](t)(r.TouchLastUsed(ctx, tB.ID, "203.0.113.7", now, now.Add(-time.Minute))); !ok {
		t.Fatal("first use not recorded")
	}
	if ok := mustRet[bool](t)(r.TouchLastUsed(ctx, tB.ID, "203.0.113.8", now.Add(time.Second), now.Add(-59*time.Second))); ok {
		t.Fatal("use recorded again within the interval")
	}
	if ok := mustRet[bool](t)(r.TouchLastUsed(ctx, tB.ID, "203.0.113.9", now.Add(time.Minute), now.Add(time.Millisecond))); !ok {
		t.Fatal("use after the interval not recorded")
	}
	row = mustRet[*domain.MCPTokenAuthRow](t)(r.GetAuthRow(ctx, tB.TokenHash))
	if row.LastUsedAt == nil || row.LastUsedAt.Sub(now.Add(time.Minute)).Abs() > time.Millisecond || row.LastUsedIP == nil || *row.LastUsedIP != "203.0.113.9" {
		t.Fatalf("last use: %v %v", row.LastUsedAt, row.LastUsedIP)
	}

	// system revocations
	revoked := func(id string) bool {
		var tok domain.MCPToken
		must(t, e.db.Where("id = ?", id).First(&tok).Error)
		return tok.RevokedAt != nil && tok.RevokedBy == nil
	}
	// demoted: tokens the new permission does not cover, on that knowledge
	// base only; given the permission back, they stay revoked
	must(t, kbRepo.UpdateKBUserPerm(ctx, kbA, member.ID, consts.UserKBPermissionFullControl))
	dFull := newToken(member.ID, kbA, consts.UserKBPermissionFullControl)
	must(t, r.Create(ctx, dFull, 5, 100, now))
	dDoc := newToken(member.ID, kbA, consts.UserKBPermissionDocManage)
	must(t, r.Create(ctx, dDoc, 5, 100, now))
	must(t, kbRepo.UpdateKBUserPerm(ctx, kbA, member.ID, consts.UserKBPermissionFullControl)) // unchanged: nothing revoked
	if revoked(dFull.ID) || revoked(dDoc.ID) {
		t.Fatal("token revoked while the member keeps full control")
	}
	must(t, kbRepo.UpdateKBUserPerm(ctx, kbA, member.ID, consts.UserKBPermissionDocManage))
	if !revoked(dFull.ID) || revoked(dDoc.ID) || revoked(tB.ID) {
		t.Fatalf("demoted to document management: full=%v doc=%v B=%v", revoked(dFull.ID), revoked(dDoc.ID), revoked(tB.ID))
	}
	if kbu := mustRet[*domain.KBUsers](t)(kbRepo.GetKBUser(ctx, kbA, member.ID)); kbu.Perm != consts.UserKBPermissionDocManage {
		t.Fatalf("permission not changed: %s", kbu.Perm)
	}
	must(t, kbRepo.UpdateKBUserPerm(ctx, kbA, member.ID, consts.UserKBPermissionDataOperate))
	if !revoked(dDoc.ID) || revoked(tB.ID) {
		t.Fatalf("demoted to data operation: doc=%v B=%v", revoked(dDoc.ID), revoked(tB.ID))
	}
	must(t, kbRepo.UpdateKBUserPerm(ctx, kbA, member.ID, consts.UserKBPermissionFullControl))
	if row := mustRet[*domain.MCPTokenAuthRow](t)(r.GetAuthRow(ctx, dFull.TokenHash)); row.RevokedAt == nil {
		t.Fatal("token revived when the permission came back")
	}
	// removed from a knowledge base: its tokens there only
	t4 := newToken(member.ID, kbA, consts.UserKBPermissionDocManage)
	must(t, r.Create(ctx, t4, 5, 100, now))
	must(t, kbRepo.DeleteKBUser(ctx, kbA, member.ID))
	if !revoked(t4.ID) || revoked(tB.ID) {
		t.Fatalf("after removal from A: A revoked=%v, B revoked=%v", revoked(t4.ID), revoked(tB.ID))
	}
	// the WeCom member left (daily check): every token
	must(t, kbRepo.CreateKBUser(ctx, &domain.KBUsers{KBId: kbB, UserId: member.ID, Perm: consts.UserKBPermissionDocManage}))
	if n := mustRet[int64](t)(NewWecomAuthRepo(e.db, e.logger).RemoveConsoleMemberships(ctx, e.id("wecom"))); n != 1 {
		t.Fatalf("memberships removed: %d", n)
	}
	if !revoked(tB.ID) {
		t.Fatal("token kept after the member left the corp")
	}
	// the knowledge base deleted
	if revoked(adminToken.ID) {
		t.Fatal("admin token revoked too early")
	}
	must(t, kbRepo.DeleteKnowledgeBase(ctx, kbA))
	if !revoked(adminToken.ID) {
		t.Fatal("token kept after its knowledge base was deleted")
	}
	// the account deleted
	t5 := newToken(adminID, kbB, consts.UserKBPermissionFullControl)
	must(t, r.Create(ctx, t5, 5, 100, now))
	must(t, users.DeleteUser(ctx, adminID))
	if !revoked(t5.ID) {
		t.Fatal("token kept after its account was deleted")
	}
	if row := mustRet[*domain.MCPTokenAuthRow](t)(r.GetAuthRow(ctx, t5.TokenHash)); row.UserFound {
		t.Fatalf("deleted account found: %+v", row)
	}
}

// TestIntegrationMCPTokenCreateConcurrent: the per-account limit holds when
// tokens are created at the same time. Create takes the account row for
// update while it counts; with a shared lock two creations could both count
// below the limit and both insert.
func TestIntegrationMCPTokenCreateConcurrent(t *testing.T) {
	e := newITEnv(t)
	ctx := e.ctx
	sock, _ := fakeCaddyAdmin(t)
	users := NewUserRepository(e.db, e.logger)
	kbRepo := NewKnowledgeBaseRepository(e.db, &config.Config{CaddyAPI: sock}, e.logger, nil)
	r := NewMCPTokenRepo(e.db, e.logger)
	kbID, _, _ := e.newKB(t, kbRepo, users, "mcp-conc")
	member := &domain.User{ID: uuid.NewString(), Account: e.id("mcp-conc-member"), Password: "Passw0rd!", Role: consts.UserRoleUser}
	must(t, users.CreateUser(ctx, member, consts.LicenseEditionEnterprise))
	t.Cleanup(func() { e.db.Where("user_id = ?", member.ID).Delete(&domain.MCPToken{}) })

	now := time.Now()
	newToken := func() *domain.MCPToken {
		id := uuid.NewString()
		return &domain.MCPToken{ID: id, UserID: member.ID, KBID: kbID, Name: "it " + id[:4], TokenHash: e.id(id), TokenPrefix: "pwmcp_" + id[:8],
			Permission: consts.UserKBPermissionDocManage, ExpiresAt: now.Add(24 * time.Hour), CreatedAt: now}
	}
	active := func() int64 {
		var n int64
		must(t, e.db.Model(&domain.MCPToken{}).Where("user_id = ? AND kb_id = ? AND revoked_at IS NULL", member.ID, kbID).Count(&n).Error)
		return n
	}
	const limit = 3

	// Two tokens exist; a concurrent creation has counted them while holding
	// the account row shared (what Create itself would do with a shared lock)
	// and has not inserted yet. Create must wait for it, then see its token
	// and refuse.
	must(t, r.Create(ctx, newToken(), limit, 100, now))
	must(t, r.Create(ctx, newToken(), limit, 100, now))
	tx := e.db.WithContext(ctx).Begin()
	must(t, tx.Error)
	defer tx.Rollback()
	shareLock := "SELECT id FROM users WHERE id = ? FOR SHARE"
	if e.db.IsMySQL() {
		shareLock = "SELECT id FROM users WHERE id = ? LOCK IN SHARE MODE"
	}
	var locked []string
	must(t, tx.Raw(shareLock, member.ID).Scan(&locked).Error)
	var counted int64
	must(t, tx.Model(&domain.MCPToken{}).Where("user_id = ? AND kb_id = ? AND revoked_at IS NULL", member.ID, kbID).Count(&counted).Error)
	if len(locked) != 1 || counted != limit-1 {
		t.Fatalf("competing creation: locked %v, counted %d", locked, counted)
	}
	done := make(chan error, 1)
	go func() { done <- r.Create(ctx, newToken(), limit, 100, now) }()
	select {
	case err := <-done:
		t.Fatalf("Create did not wait for the account row held by a concurrent creation (err %v)", err)
	case <-time.After(500 * time.Millisecond):
	}
	must(t, tx.Create(newToken()).Error)
	must(t, tx.Commit().Error)
	select {
	case err := <-done:
		if !errors.Is(err, domain.ErrMCPTokenLimit) {
			t.Fatalf("creation after the concurrent one: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("Create still waiting after the concurrent creation committed")
	}
	if n := active(); n != limit {
		t.Fatalf("active tokens: %d, limit %d", n, limit)
	}

	// Many creations at once: exactly the free places are taken.
	must(t, e.db.Where("user_id = ?", member.ID).Delete(&domain.MCPToken{}).Error)
	const workers = 8
	start := make(chan struct{})
	errs := make(chan error, workers)
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			errs <- r.Create(ctx, newToken(), limit, 100, now)
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	var ok, refused int
	for err := range errs {
		switch {
		case err == nil:
			ok++
		case errors.Is(err, domain.ErrMCPTokenLimit):
			refused++
		default:
			t.Fatalf("concurrent creation: %v", err)
		}
	}
	if ok != limit || refused != workers-limit || active() != limit {
		t.Fatalf("concurrent creations: %d created, %d refused, %d active; limit %d", ok, refused, active(), limit)
	}
}
