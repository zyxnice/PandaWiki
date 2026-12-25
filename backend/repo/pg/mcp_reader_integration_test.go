//go:build integration

package pg

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
)

type readerKeysEnv struct {
	*itEnv
	repo  *MCPReaderRepo
	auths *AuthRepo
	kbs   *KnowledgeBaseRepository
	users *UserRepository
	now   time.Time
}

func newReaderKeysEnv(t *testing.T) *readerKeysEnv {
	e := newITEnv(t)
	sock, _ := fakeCaddyAdmin(t)
	return &readerKeysEnv{itEnv: e, repo: NewMCPReaderRepo(e.db, e.logger), auths: NewAuthRepo(e.db, e.logger, e.cache),
		kbs: NewKnowledgeBaseRepository(e.db, &config.Config{CaddyAPI: sock}, e.logger, nil), users: NewUserRepository(e.db, e.logger), now: time.Now()}
}

func (e *readerKeysEnv) kb(t *testing.T, name string) string {
	id, _, _ := e.newKB(t, e.kbs, e.users, name)
	t.Cleanup(func() {
		for _, m := range []any{&domain.MCPReaderToken{}, &domain.MCPReaderSetting{}, &domain.Auth{}} {
			e.db.Where("kb_id = ?", id).Delete(m)
		}
	})
	return id
}

func (e *readerKeysEnv) reader(t *testing.T, kb, userID string, src consts.SourceType) domain.MCPReader {
	t.Helper()
	a := &domain.Auth{KBID: kb, UnionID: userID, SourceType: src, LastLoginTime: e.now, CreatedAt: e.now, UpdatedAt: e.now, UserInfo: domain.AuthUserInfo{Username: "姓名" + userID}}
	must(t, e.db.Create(a).Error)
	return domain.MCPReader{KBID: kb, AuthID: a.ID, WecomUserID: userID}
}

func (e *readerKeysEnv) key(r domain.MCPReader) *domain.MCPReaderToken {
	id := uuid.NewString()
	return &domain.MCPReaderToken{ID: id, KBID: r.KBID, AuthID: r.AuthID, WecomUserID: r.WecomUserID, Name: "it", TokenHash: e.id(id)[:40],
		TokenPrefix: "pwread_" + id[:8], ExpiresAt: e.now.Add(24 * time.Hour), CreatedAt: e.now}
}

func (e *readerKeysEnv) create(t *testing.T, r domain.MCPReader) *domain.MCPReaderToken {
	t.Helper()
	k := e.key(r)
	must(t, e.repo.Create(e.ctx, k, 100, e.now))
	return k
}

// revoked: by whom ("" = the system); ok is false while not revoked.
func (e *readerKeysEnv) revoked(t *testing.T, id string) (by string, ok bool) {
	t.Helper()
	var k domain.MCPReaderToken
	must(t, e.db.Where("id = ?", id).First(&k).Error)
	if k.RevokedBy != nil {
		by = *k.RevokedBy
	}
	return by, k.RevokedAt != nil
}

// TestIntegrationMCPReaderRepo: every method of MCPReaderRepo.
func TestIntegrationMCPReaderRepo(t *testing.T) {
	e := newReaderKeysEnv(t)
	ctx, r, now := e.ctx, e.repo, e.now
	kbA, kbB := e.kb(t, "read-a"), e.kb(t, "read-b")
	jia, yi := e.reader(t, kbA, "jia", consts.SourceTypeWeCom), e.reader(t, kbA, "yi", consts.SourceTypeWeCom)
	jiaB := e.reader(t, kbB, "jia", consts.SourceTypeWeCom)

	// Create: a limit per reader and knowledge base; expired and revoked keys
	// do not count
	k1, k2 := e.key(jia), e.key(jia)
	must(t, r.Create(ctx, k1, 2, now))
	must(t, r.Create(ctx, k2, 2, now))
	if err := r.Create(ctx, e.key(jia), 2, now); !errors.Is(err, domain.ErrMCPReaderKeyLimit) {
		t.Fatalf("third key: %v", err)
	}
	kYi, kB := e.create(t, yi), e.key(jiaB)
	must(t, r.Create(ctx, kB, 1, now))
	must(t, e.db.Model(&domain.MCPReaderToken{}).Where("id = ?", k1.ID).Update("expires_at", now).Error)
	k3 := e.key(jia)
	must(t, r.Create(ctx, k3, 2, now))

	// only for a WeCom identity that is there and belongs to the same person
	other := e.reader(t, kbA, "gh", consts.SourceTypeGitHub)
	for name, who := range map[string]domain.MCPReader{
		"another login":          other,
		"another person's id":    {KBID: kbA, AuthID: yi.AuthID, WecomUserID: "jia"},
		"another knowledge base": {KBID: kbB, AuthID: jia.AuthID, WecomUserID: "jia"},
		"nobody":                 {KBID: kbA},
	} {
		if err := r.Create(ctx, e.key(who), 100, now); !errors.Is(err, domain.ErrMCPReaderNotSignedIn) {
			t.Errorf("key for %s: %v", name, err)
		}
	}

	// lists: usable ones first, with the name; only what was asked for
	mine := mustRet[[]*domain.MCPReaderTokenItem](t)(r.ListByReader(ctx, jia, 10, now))
	if len(mine) != 3 || mine[2].ID != k1.ID || mine[0].ReaderName != "姓名jia" {
		t.Fatalf("keys of jia: %+v", mine)
	}
	if l := mustRet[[]*domain.MCPReaderTokenItem](t)(r.ListByReader(ctx, domain.MCPReader{KBID: kbA, AuthID: jia.AuthID, WecomUserID: "new"}, 10, now)); len(l) != 0 {
		t.Fatalf("the next owner of the id sees %d keys", len(l))
	}
	page := mustRet[*domain.MCPReaderKBKeysResp](t)(r.ListByKB(ctx, kbA, domain.Pager{Page: 2, PageSize: 3}, now))
	if page.Total != 4 || page.Active != 3 || len(page.Data) != 1 || page.Data[0].ID != k1.ID {
		t.Fatalf("second page of A: %+v", page)
	}

	// revoking: only one's own, only in the knowledge base
	if err := r.RevokeOwn(ctx, jia, kYi.ID, "auth:1", now); !errors.Is(err, domain.ErrMCPReaderKeyNotFound) {
		t.Fatalf("another reader's key: %v", err)
	}
	if err := r.RevokeInKB(ctx, kbB, kYi.ID, "adm", now); !errors.Is(err, domain.ErrMCPReaderKeyNotFound) {
		t.Fatalf("key of A within B: %v", err)
	}
	must(t, r.RevokeOwn(ctx, jia, k2.ID, "auth:1", now))
	must(t, r.RevokeInKB(ctx, kbA, k2.ID, "adm", now)) // again: nothing changes
	if by, ok := e.revoked(t, k2.ID); !ok || by != "auth:1" {
		t.Fatalf("k2: %q %v", by, ok)
	}
	must(t, r.RevokeAll(ctx, kbA, "adm", now))
	for id, want := range map[string]string{k2.ID: "auth:1", k3.ID: "adm", kYi.ID: "adm"} {
		if by, ok := e.revoked(t, id); !ok || by != want {
			t.Fatalf("after revoking all: %q %v, want %q", by, ok, want)
		}
	}
	if _, ok := e.revoked(t, kB.ID); ok {
		t.Fatal("key of B revoked with those of A")
	}

	// the switch: off without a row
	if mustRet[bool](t)(r.Enabled(ctx, kbA)) {
		t.Fatal("on by default")
	}
	must(t, r.SetEnabled(ctx, kbA, true, "adm", now))
	if !mustRet[bool](t)(r.Enabled(ctx, kbA)) || mustRet[bool](t)(r.Enabled(ctx, kbB)) {
		t.Fatal("switched on: A only")
	}
	must(t, r.SetEnabled(ctx, kbA, false, "adm", now))
	if mustRet[bool](t)(r.Enabled(ctx, kbA)) {
		t.Fatal("still on")
	}
	if err := r.SetEnabled(ctx, "none-"+e.tag, true, "adm", now); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("no such knowledge base: %v", err)
	}
}

// TestIntegrationMCPReaderKeysEndWithReader: deleting the reader or the
// knowledge base revokes the keys, and the next owner of a reused id does not
// get them.
func TestIntegrationMCPReaderKeysEndWithReader(t *testing.T) {
	e := newReaderKeysEnv(t)
	kbA, kbB := e.kb(t, "read-del-a"), e.kb(t, "read-del-b")
	jia, yi := e.reader(t, kbA, "jia", consts.SourceTypeWeCom), e.reader(t, kbA, "yi", consts.SourceTypeWeCom)
	inB := e.create(t, e.reader(t, kbB, "jia", consts.SourceTypeWeCom))
	kJia, kYi := e.create(t, jia), e.create(t, yi)

	must(t, e.auths.DeleteAuth(e.ctx, kbA, int64(jia.AuthID)))
	if by, ok := e.revoked(t, kJia.ID); !ok || by != "" {
		t.Fatalf("key of a deleted reader: revoked %v by %q", ok, by)
	}
	if _, ok := e.revoked(t, kYi.ID); ok {
		t.Fatal("another reader's key revoked")
	}

	// the id handed out again, to a key that was missed (an older image
	// deletes identities without revoking)
	must(t, e.db.Model(&domain.MCPReaderToken{}).Where("id = ?", kJia.ID).Update("revoked_at", nil).Error)
	must(t, e.db.Create(&domain.Auth{ID: jia.AuthID, KBID: kbA, UnionID: "bing", SourceType: consts.SourceTypeWeCom, LastLoginTime: e.now, CreatedAt: e.now, UpdatedAt: e.now}).Error)
	if row := mustRet[*domain.MCPReaderAuthRow](t)(e.repo.GetAuthRow(e.ctx, kJia.TokenHash)); row == nil || row.ReaderFound {
		t.Fatalf("the old key stands for the next owner of the id: %+v", row)
	}
	if row := mustRet[*domain.MCPReaderAuthRow](t)(e.repo.GetAuthRow(e.ctx, kYi.TokenHash)); !row.ReaderFound || row.Enabled || row.Access == nil {
		t.Fatalf("key of yi: %+v", row)
	}

	must(t, e.repo.SetEnabled(e.ctx, kbA, true, "adm", e.now))
	must(t, e.kbs.DeleteKnowledgeBase(e.ctx, kbA))
	if _, ok := e.revoked(t, kYi.ID); !ok {
		t.Fatal("key kept after its knowledge base was deleted")
	}
	if mustRet[bool](t)(e.repo.Enabled(e.ctx, kbA)) {
		t.Fatal("setting kept after its knowledge base was deleted")
	}
	if row := mustRet[*domain.MCPReaderAuthRow](t)(e.repo.GetAuthRow(e.ctx, kYi.TokenHash)); row.Access != nil {
		t.Fatalf("deleted knowledge base found: %+v", row)
	}
	if _, ok := e.revoked(t, inB.ID); ok {
		t.Fatal("key of another knowledge base revoked")
	}
}

// TestIntegrationMCPReaderCreateConcurrent: several creations at once stay
// within the limit, and a key created while its reader is deleted is revoked.
func TestIntegrationMCPReaderCreateConcurrent(t *testing.T) {
	e := newReaderKeysEnv(t)
	kb := e.kb(t, "read-conc")
	jia := e.reader(t, kb, "jia", consts.SourceTypeWeCom)
	const limit, workers = 3, 8

	// another creation holds the identity and has counted; Create waits for
	// it, then sees its key
	must(t, e.repo.Create(e.ctx, e.key(jia), limit, e.now))
	must(t, e.repo.Create(e.ctx, e.key(jia), limit, e.now))
	hold := func() *gorm.DB {
		tx := e.db.WithContext(context.Background()).Begin()
		must(t, tx.Error)
		t.Cleanup(func() { tx.Rollback() })
		var ids []uint
		must(t, tx.Raw("SELECT id FROM auths WHERE id = ? FOR UPDATE", jia.AuthID).Scan(&ids).Error)
		return tx
	}
	waits := func(what string, f func() error) chan error {
		t.Helper()
		done := make(chan error, 1)
		go func() { done <- f() }()
		select {
		case err := <-done:
			t.Fatalf("%s did not wait for the creation under way (%v)", what, err)
		case <-time.After(500 * time.Millisecond):
		}
		return done
	}
	tx := hold()
	done := waits("Create", func() error { return e.repo.Create(e.ctx, e.key(jia), limit, e.now) })
	must(t, tx.Create(e.key(jia)).Error)
	must(t, tx.Commit().Error)
	if err := <-done; !errors.Is(err, domain.ErrMCPReaderKeyLimit) {
		t.Fatalf("creation after the one under way: %v", err)
	}

	// many at once: exactly the free places are taken
	must(t, e.db.Where("kb_id = ?", kb).Delete(&domain.MCPReaderToken{}).Error)
	start, errs := make(chan struct{}), make(chan error, workers)
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			errs <- e.repo.Create(e.ctx, e.key(jia), limit, e.now)
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	created := 0
	for err := range errs {
		if err == nil {
			created++
		} else if !errors.Is(err, domain.ErrMCPReaderKeyLimit) {
			t.Fatal(err)
		}
	}
	if created != limit {
		t.Fatalf("%d keys created at once, limit %d", created, limit)
	}

	// deleted meanwhile
	tx = hold()
	done = waits("DeleteAuth", func() error { return e.auths.DeleteAuth(e.ctx, kb, int64(jia.AuthID)) })
	late := e.key(jia)
	must(t, tx.Create(late).Error)
	must(t, tx.Commit().Error)
	must(t, <-done)
	if _, ok := e.revoked(t, late.ID); !ok {
		t.Fatal("a key created while its reader was deleted stays valid")
	}
}
