//go:build integration

package pg

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	stdlog "log"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/store/pg"
)

// TestIntegrationAPITokenRepo: every APITokenRepo method, and the tokens
// deleted with their creator's membership, account or knowledge base,
// against PostgreSQL or MySQL.
func TestIntegrationAPITokenRepo(t *testing.T) {
	const (
		full = consts.UserKBPermissionFullControl
		doc  = consts.UserKBPermissionDocManage
		data = consts.UserKBPermissionDataOperate
	)
	e := newITEnv(t)
	ctx := e.ctx
	sock, _ := fakeCaddyAdmin(t)
	users := NewUserRepository(e.db, e.logger)
	kbRepo := NewKnowledgeBaseRepository(e.db, &config.Config{CaddyAPI: sock}, e.logger, nil)
	wecom := NewWecomAuthRepo(e.db, e.logger)
	r := NewAPITokenRepo(e.db, e.logger, e.cache)

	kbA, adminID, _ := e.newKB(t, kbRepo, users, "tok-a")
	kbB, _, _ := e.newKB(t, kbRepo, users, "tok-b")
	addMember := func(kb, name string, perm consts.UserKBPermission) *domain.User {
		t.Helper()
		u := &domain.User{ID: uuid.NewString(), Account: e.id(name), Password: "Passw0rd!", Role: consts.UserRoleUser}
		must(t, users.CreateUser(ctx, u, consts.LicenseEditionEnterprise))
		must(t, kbRepo.CreateKBUser(ctx, &domain.KBUsers{KBId: kb, UserId: u.ID, Perm: perm}))
		return u
	}
	member := addMember(kbA, "tok-member", full)
	must(t, e.db.Create(&domain.UserIdentity{UserID: member.ID, SourceType: consts.SourceTypeWeCom, UnionID: e.id("tok-wecom"), Name: "成员甲"}).Error)
	t.Cleanup(func() {
		e.db.Where("kb_id IN ?", []string{kbA, kbB}).Delete(&domain.APIToken{})
		e.db.Where("user_id = ?", member.ID).Delete(&domain.UserIdentity{})
	})

	base := time.Now().UTC()
	created := 0
	add := func(user, kb string, perm consts.UserKBPermission, max int) (raw string, tok *domain.APIToken, err error) {
		raw = domain.APITokenPrefix + strings.ReplaceAll(uuid.NewString(), "-", "")
		created++ // later tokens are newer
		at := base.Add(time.Duration(created) * time.Millisecond)
		tok = &domain.APIToken{ID: uuid.NewString(), Name: "it", UserID: user, Token: domain.StoredAPIToken(raw), KbId: kb,
			Permission: perm, CreatedAt: at, UpdatedAt: at}
		return raw, tok, r.Create(ctx, tok, max)
	}
	mustAdd := func(user, kb string, perm consts.UserKBPermission) (string, *domain.APIToken) {
		t.Helper()
		raw, tok, err := add(user, kb, perm, 100)
		must(t, err)
		return raw, tok
	}
	auth := func(raw string) *domain.APITokenAuthRow {
		t.Helper()
		return mustRet[*domain.APITokenAuthRow](t)(r.GetAuthRow(ctx, raw))
	}
	uses := func(id string) (n int64) {
		t.Helper()
		must(t, e.db.Model(&domain.APITokenUse{}).Where("token_id = ?", id).Count(&n).Error)
		return n
	}

	// Create and GetAuthRow
	raw1, t1 := mustAdd(member.ID, kbA, doc)
	row := auth(raw1)
	if row == nil || row.ID != t1.ID || row.UserID != member.ID || row.KbId != kbA || row.Permission != doc || row.CreatorPerm != full || row.LastUsedAt != nil {
		t.Fatalf("auth row: %+v", row)
	}
	var stored string
	must(t, e.db.Model(&domain.APIToken{}).Where("id = ?", t1.ID).Pluck("token", &stored).Error)
	if strings.Contains(stored, raw1) || !strings.HasPrefix(stored, "sha256.") {
		t.Fatalf("stored token: %q", stored)
	}
	// what the database holds does not work as a token
	if row := auth(stored); row != nil {
		t.Fatalf("the stored form is accepted: %+v", row)
	}
	for _, other := range []string{"", raw1 + "x", strings.ToUpper(raw1), domain.APITokenPrefix} {
		if row := auth(other); row != nil {
			t.Fatalf("%q accepted: %+v", other, row)
		}
	}
	// a system administrator has full control everywhere
	rawAdmin, _ := mustAdd(adminID, kbB, full)
	if row := auth(rawAdmin); row == nil || row.CreatorPerm != full {
		t.Fatalf("admin token: %+v", row)
	}
	// a token made by an older build: stored unhashed, still found, and
	// matched exactly
	legacy := e.id("LegacyToken")
	must(t, e.db.Create(&domain.APIToken{ID: uuid.NewString(), Name: "old", UserID: member.ID, Token: legacy, KbId: kbA, Permission: full, CreatedAt: base, UpdatedAt: base}).Error)
	if row := auth(legacy); row == nil || row.Permission != full {
		t.Fatalf("legacy token: %+v", row)
	}
	if row := auth(strings.ToLower(legacy)); row != nil {
		t.Fatal("legacy lookup must be case-sensitive")
	}

	// Create refuses more than the creator has, a stranger, a missing
	// knowledge base, and more than max tokens
	docUser := addMember(kbA, "tok-doc", doc)
	for _, c := range []struct {
		user string
		perm consts.UserKBPermission
	}{{docUser.ID, full}, {docUser.ID, data}, {uuid.NewString(), data}} {
		if _, _, err := add(c.user, kbA, c.perm, 100); !errors.Is(err, domain.ErrAPITokenPermission) {
			t.Fatalf("token %q above its creator's permission: %v", c.perm, err)
		}
	}
	if _, _, err := add(member.ID, kbB, data, 100); !errors.Is(err, domain.ErrAPITokenPermission) {
		t.Fatalf("token of another knowledge base: %v", err)
	}
	if _, _, err := add(member.ID, uuid.NewString(), data, 100); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("token of a missing knowledge base: %v", err)
	}
	if _, _, err := add(member.ID, kbA, data, 2); !errors.Is(err, domain.ErrAPITokenLimit) {
		t.Fatalf("token over the limit: %v", err)
	}
	// concurrent creations do not exceed the limit (kbB has one token)
	var wg sync.WaitGroup
	errs := make([]error, 8)
	for i := range errs {
		_, tok, _ := add(adminID, kbB, full, 0) // refused; only builds the row
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = r.Create(ctx, tok, 3)
		}()
	}
	wg.Wait()
	ok := 0
	for _, err := range errs {
		if err == nil {
			ok++
		} else if !errors.Is(err, domain.ErrAPITokenLimit) {
			t.Fatalf("concurrent create: %v", err)
		}
	}
	if ok != 2 {
		t.Fatalf("%d concurrent creations succeeded, want 2", ok)
	}

	// ListByKB: newest first, with the creator, only this knowledge base
	_, t2 := mustAdd(member.ID, kbA, full)
	list := mustRet[[]*domain.APITokenListRow](t)(r.ListByKB(ctx, kbA, 10))
	if len(list) != 3 || list[0].ID != t2.ID || list[1].ID != t1.ID {
		t.Fatalf("list of A: %+v", list)
	}
	for _, it := range list {
		if it.KbId != kbA || it.UserAccount != member.Account || it.UserName != "成员甲" || it.CreatorPerm != full || it.LastUsedAt != nil || it.LastUsedIP != "" {
			t.Fatalf("list item: %+v", it)
		}
	}
	if l := mustRet[[]*domain.APITokenListRow](t)(r.ListByKB(ctx, kbA, 1)); len(l) != 1 || l[0].ID != t2.ID {
		t.Fatalf("limit 1: %+v", l)
	}

	// TouchLastUsed: one row per token, not moved within the interval
	now := time.Now()
	must(t, r.TouchLastUsed(ctx, t1.ID, "10.0.0.1", nil, now, now.Add(-time.Minute)))
	must(t, r.TouchLastUsed(ctx, t1.ID, "10.0.0.2", nil, now.Add(time.Second), now)) // two first uses at once
	row = auth(raw1)
	if row.LastUsedAt == nil || row.LastUsedAt.Sub(now).Abs() > time.Millisecond {
		t.Fatalf("last use: %v, want %v", row.LastUsedAt, now)
	}
	must(t, r.TouchLastUsed(ctx, t1.ID, "10.0.0.3", row.LastUsedAt, now.Add(30*time.Second), now.Add(-30*time.Second)))
	if got := auth(raw1).LastUsedAt; got.Sub(now).Abs() > time.Millisecond {
		t.Fatalf("written again within the interval: %v", got)
	}
	later := now.Add(2 * time.Minute)
	must(t, r.TouchLastUsed(ctx, t1.ID, "10.0.0.4", row.LastUsedAt, later, later.Add(-time.Minute)))
	list = mustRet[[]*domain.APITokenListRow](t)(r.ListByKB(ctx, kbA, 10))
	if got := list[1]; got.LastUsedAt == nil || got.LastUsedAt.Sub(later).Abs() > time.Millisecond || got.LastUsedIP != "10.0.0.4" {
		t.Fatalf("last use in the list: %+v", got)
	}

	// Update: scoped to the knowledge base, at most the creator's permission
	name, perm := "改名", data
	must(t, r.Update(ctx, kbA, t1.ID, &name, nil, now))
	if row := auth(raw1); row.Name != name || row.Permission != doc {
		t.Fatalf("after the rename: %+v", row)
	}
	must(t, r.Update(ctx, kbA, t1.ID, nil, &perm, now))
	if row := auth(raw1); row.Name != name || row.Permission != data {
		t.Fatalf("after the permission change: %+v", row)
	}
	for _, kb := range []string{kbB, ""} {
		if err := r.Update(ctx, kb, t1.ID, &name, nil, now); !errors.Is(err, domain.ErrAPITokenNotFound) {
			t.Fatalf("update through knowledge base %q: %v", kb, err)
		}
	}
	must(t, kbRepo.UpdateKBUserPerm(ctx, kbA, member.ID, doc))
	perm = full
	if err := r.Update(ctx, kbA, t1.ID, nil, &perm, now); !errors.Is(err, domain.ErrAPITokenPermission) {
		t.Fatalf("permission above the creator's: %v", err)
	}
	// the tokens of a demoted member stay and report the new permission
	if row := auth(raw1); row == nil || row.CreatorPerm != doc || row.Permission != data {
		t.Fatalf("after the demotion: %+v", row)
	}

	// Update and Delete drop what an older image cached under an unhashed
	// token
	legacyID := auth(legacy).ID
	cached := func() bool { return e.cache.Exists(ctx, "api_token:"+legacy).Val() == 1 }
	must(t, e.cache.Set(ctx, "api_token:"+legacy, "{}", time.Minute).Err())
	must(t, r.Update(ctx, kbA, legacyID, &name, nil, now))
	if cached() {
		t.Fatal("cached copy kept after an update")
	}
	must(t, e.cache.Set(ctx, "api_token:"+legacy, "{}", time.Minute).Err())
	if err := r.Delete(ctx, kbB, legacyID); !errors.Is(err, domain.ErrAPITokenNotFound) {
		t.Fatalf("delete through another knowledge base: %v", err)
	}
	must(t, r.Delete(ctx, kbA, legacyID))
	if cached() || auth(legacy) != nil {
		t.Fatal("legacy token left after its deletion")
	}
	must(t, r.Delete(ctx, kbA, t1.ID))
	if auth(raw1) != nil || uses(t1.ID) != 0 {
		t.Fatal("token or its use left after its deletion")
	}
	if err := r.Delete(ctx, kbA, t1.ID); !errors.Is(err, domain.ErrAPITokenNotFound) {
		t.Fatalf("delete twice: %v", err)
	}

	// removing the creator deletes their tokens of that knowledge base only,
	// and adding them again does not bring the tokens back
	must(t, kbRepo.UpdateKBUserPerm(ctx, kbA, member.ID, full))
	must(t, kbRepo.CreateKBUser(ctx, &domain.KBUsers{KBId: kbB, UserId: member.ID, Perm: full}))
	rawA, tA := mustAdd(member.ID, kbA, full)
	rawB, _ := mustAdd(member.ID, kbB, full)
	rawDoc, _ := mustAdd(docUser.ID, kbA, doc)
	must(t, r.TouchLastUsed(ctx, tA.ID, "10.0.0.1", nil, now, now))
	must(t, kbRepo.DeleteKBUser(ctx, kbA, member.ID))
	must(t, kbRepo.CreateKBUser(ctx, &domain.KBUsers{KBId: kbA, UserId: member.ID, Perm: full}))
	if auth(rawA) != nil || uses(tA.ID) != 0 {
		t.Fatal("token of a removed member is back")
	}
	if auth(rawB) == nil || auth(rawDoc) == nil {
		t.Fatal("other tokens deleted with the member")
	}
	// the member left the corp
	mustRet[int64](t)(wecom.RemoveConsoleMemberships(ctx, e.id("tok-wecom")))
	if auth(rawB) != nil {
		t.Fatal("token of a member who left")
	}
	// the account is deleted
	must(t, users.DeleteUser(ctx, docUser.ID))
	if auth(rawDoc) != nil {
		t.Fatal("token of a deleted account")
	}
	// the knowledge base is deleted
	must(t, kbRepo.DeleteKnowledgeBase(ctx, kbB))
	if auth(rawAdmin) != nil {
		t.Fatal("token of a deleted knowledge base")
	}
	// a token left behind by an older image (which does not delete them):
	// its creator has no permission
	orphan := e.id("OrphanToken")
	must(t, e.db.Create(&domain.APIToken{ID: uuid.NewString(), Name: "old", UserID: docUser.ID, Token: orphan, KbId: kbA, Permission: full, CreatedAt: base, UpdatedAt: base}).Error)
	if row := auth(orphan); row == nil || row.CreatorPerm != "" {
		t.Fatalf("token of a missing account: %+v", row)
	}
	for _, it := range mustRet[[]*domain.APITokenListRow](t)(r.ListByKB(ctx, kbA, 10)) {
		if it.UserID == docUser.ID && (it.UserAccount != "" || it.CreatorPerm != "") {
			t.Fatalf("list item of a missing account: %+v", it)
		}
	}
}

// TestIntegrationAPITokenCreateDuringRemoval: a token created while its
// creator is being removed from the knowledge base never survives the
// removal.
func TestIntegrationAPITokenCreateDuringRemoval(t *testing.T) {
	e := newITEnv(t)
	ctx := e.ctx
	sock, _ := fakeCaddyAdmin(t)
	users := NewUserRepository(e.db, e.logger)
	kbRepo := NewKnowledgeBaseRepository(e.db, &config.Config{CaddyAPI: sock}, e.logger, nil)
	r := NewAPITokenRepo(e.db, e.logger, e.cache)
	kb, _, _ := e.newKB(t, kbRepo, users, "tok-race")
	u := &domain.User{ID: uuid.NewString(), Account: e.id("tok-racer"), Password: "Passw0rd!", Role: consts.UserRoleUser}
	must(t, users.CreateUser(ctx, u, consts.LicenseEditionEnterprise))
	t.Cleanup(func() { e.db.Where("kb_id = ?", kb).Delete(&domain.APIToken{}) })

	for i := range 20 {
		must(t, kbRepo.CreateKBUser(ctx, &domain.KBUsers{KBId: kb, UserId: u.ID, Perm: consts.UserKBPermissionFullControl}))
		var wg sync.WaitGroup
		wg.Add(2)
		var createErr, removeErr error
		go func() {
			defer wg.Done()
			createErr = r.Create(ctx, &domain.APIToken{ID: uuid.NewString(), Name: "race", UserID: u.ID, Token: e.id(uuid.NewString()), KbId: kb,
				Permission: consts.UserKBPermissionFullControl}, 100)
		}()
		go func() {
			defer wg.Done()
			removeErr = kbRepo.DeleteKBUser(ctx, kb, u.ID)
		}()
		wg.Wait()
		must(t, removeErr)
		if createErr != nil && !errors.Is(createErr, domain.ErrAPITokenPermission) {
			t.Fatalf("create: %v", createErr)
		}
		var n int64
		must(t, e.db.Model(&domain.APIToken{}).Where("kb_id = ? AND user_id = ?", kb, u.ID).Count(&n).Error)
		if n != 0 {
			t.Fatalf("round %d: %d tokens left after the removal (create: %v)", i, n, createErr)
		}
	}
}

// TestIntegrationAPITokenLockOrder: changing the permission of a token and
// creating one while their creator is being removed, by any of the three
// ways, wait for the removal instead of ending in a deadlock.
func TestIntegrationAPITokenLockOrder(t *testing.T) {
	e := newITEnv(t)
	ctx := e.ctx
	sock, _ := fakeCaddyAdmin(t)
	users := NewUserRepository(e.db, e.logger)
	kbRepo := NewKnowledgeBaseRepository(e.db, &config.Config{CaddyAPI: sock}, e.logger, nil)
	wecom := NewWecomAuthRepo(e.db, e.logger)
	r := NewAPITokenRepo(e.db, e.logger, e.cache)
	kb, _, _ := e.newKB(t, kbRepo, users, "tok-lock")
	t.Cleanup(func() { e.db.Where("kb_id = ?", kb).Delete(&domain.APIToken{}) })

	for i, c := range []struct {
		name   string
		remove func(userID, wecomID string) error
	}{
		{"removed from the knowledge base", func(userID, _ string) error { return kbRepo.DeleteKBUser(ctx, kb, userID) }},
		{"account deleted", func(userID, _ string) error { return users.DeleteUser(ctx, userID) }},
		{"left the corp", func(_, wecomID string) error {
			_, err := wecom.RemoveConsoleMemberships(ctx, wecomID)
			return err
		}},
	} {
		u := &domain.User{ID: uuid.NewString(), Account: e.id(fmt.Sprintf("tok-lock-%d", i)), Password: "Passw0rd!", Role: consts.UserRoleUser}
		wecomID := e.id(fmt.Sprintf("tok-lock-wecom-%d", i))
		must(t, users.CreateUser(ctx, u, consts.LicenseEditionEnterprise))
		must(t, e.db.Create(&domain.UserIdentity{UserID: u.ID, SourceType: consts.SourceTypeWeCom, UnionID: wecomID, Name: "it"}).Error)
		t.Cleanup(func() { e.db.Where("user_id = ?", u.ID).Delete(&domain.UserIdentity{}) })
		member := &domain.KBUsers{KBId: kb, UserId: u.ID, Perm: consts.UserKBPermissionFullControl}
		must(t, kbRepo.CreateKBUser(ctx, member))
		newToken := func() *domain.APIToken {
			return &domain.APIToken{ID: uuid.NewString(), Name: "lock", UserID: u.ID, Token: e.id(uuid.NewString()), KbId: kb, Permission: consts.UserKBPermissionDocManage}
		}
		tok := newToken()
		must(t, r.Create(ctx, tok, 1000))

		// while the membership is held, the removal queues for it first, then
		// the others; each has then locked all it locks before the membership
		held := e.db.Begin()
		must(t, held.Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).First(&domain.KBUsers{}, member.ID).Error)
		var wg sync.WaitGroup
		start := func(run func()) {
			wg.Add(1)
			go func() {
				defer wg.Done()
				run()
			}()
			time.Sleep(400 * time.Millisecond)
		}
		var removeErr, updateErr, createErr error
		start(func() { removeErr = c.remove(u.ID, wecomID) })
		start(func() {
			perm := consts.UserKBPermissionDataOperate
			updateErr = r.Update(ctx, kb, tok.ID, nil, &perm, time.Now())
		})
		start(func() { createErr = r.Create(ctx, newToken(), 1000) })
		must(t, held.Rollback().Error)
		wg.Wait()

		if removeErr != nil {
			t.Errorf("%s: %v", c.name, removeErr)
		}
		if !errors.Is(updateErr, domain.ErrAPITokenNotFound) && !errors.Is(updateErr, domain.ErrAPITokenPermission) {
			t.Errorf("%s: update: %v", c.name, updateErr)
		}
		if !errors.Is(createErr, domain.ErrAPITokenPermission) {
			t.Errorf("%s: create: %v", c.name, createErr)
		}
		var n int64
		must(t, e.db.Model(&domain.APIToken{}).Where("user_id = ?", u.ID).Count(&n).Error)
		if n != 0 {
			t.Errorf("%s: %d tokens left", c.name, n)
		}
	}
}

// TestIntegrationAPITokenNotInSQLLogs: slow and failed statements are
// logged; the lookup of an unhashed token must not carry it there.
func TestIntegrationAPITokenNotInSQLLogs(t *testing.T) {
	e := newITEnv(t)
	var logs bytes.Buffer
	db := &pg.DB{DB: e.db.Session(&gorm.Session{Logger: logger.New(stdlog.New(&logs, "", 0), logger.Config{
		SlowThreshold: time.Nanosecond, // everything is slow
		LogLevel:      logger.Warn,
	})})}
	r := NewAPITokenRepo(db, e.logger, e.cache)
	legacy := e.id("SecretLegacyToken")
	if row := mustRet[*domain.APITokenAuthRow](t)(r.GetAuthRow(e.ctx, legacy)); row != nil {
		t.Fatalf("unknown token: %+v", row)
	}
	canceled, cancel := context.WithCancel(e.ctx)
	cancel()
	if _, err := r.GetAuthRow(canceled, legacy); err == nil {
		t.Fatal("no error")
	}
	if n := strings.Count(logs.String(), "t.token = "); n != 2 {
		t.Fatalf("%d lookups logged, want 2: %s", n, logs.String())
	}
	if strings.Contains(logs.String(), legacy) {
		t.Fatalf("the token is in the SQL log: %s", logs.String())
	}
}
