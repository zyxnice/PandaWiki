//go:build integration

package pg

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/domain"
)

type releaseFixture struct {
	*draftFixture
	kbRepo *KnowledgeBaseRepository
	navs   *NavRepository
}

func newReleaseFixture(t *testing.T) *releaseFixture {
	f := &releaseFixture{draftFixture: newDraftFixture(t)}
	f.kbRepo = NewKnowledgeBaseRepository(f.db, &config.Config{}, f.repo.logger, nil)
	f.navs = NewNavRepository(f.db, f.repo.logger)
	must(t, f.navs.Update(context.Background(), f.kb, f.nav, "A"))
	t.Cleanup(func() {
		for _, m := range []any{&domain.KBReleaseNodeRelease{}, &domain.KBRelease{}, &domain.NavRelease{}, &domain.NodeRelease{}} {
			f.db.Where("kb_id = ?", f.kb).Delete(m)
		}
	})
	return f
}

func (f *releaseFixture) newNav(t *testing.T, name string) string {
	t.Helper()
	nav := &domain.Nav{ID: uuid.NewString(), KbID: f.kb, Name: name, CreatedAt: time.Now(), UpdatedAt: time.Now()}
	must(t, f.navs.Create(context.Background(), nav, nil))
	return nav.ID
}

// docIn creates an unpublished document of nav.
func (f *releaseFixture) docIn(t *testing.T, nav string) string {
	t.Helper()
	id := f.doc(t, f.kb, "doc", "body", "md", f.userA, domain.NodeStatusUnreleased)
	f.setNav(t, id, nav)
	return id
}

func (f *releaseFixture) setNav(t *testing.T, id, nav string) {
	t.Helper()
	must(t, f.db.Model(&domain.Node{}).Where("id = ?", id).Update("nav_id", nav).Error)
}

// publish is what the publish dialog does.
func (f *releaseFixture) publish(t *testing.T, ticked []string, nodeIDs ...string) *domain.KBRelease {
	t.Helper()
	rel := &domain.KBRelease{ID: uuid.NewString(), KBID: f.kb, Tag: "v", PublisherId: f.userA}
	versions, err := f.kbRepo.PublishRelease(context.Background(), rel, ticked, nodeIDs)
	must(t, err)
	var published []string
	must(t, f.db.Model(&domain.KBReleaseNodeRelease{}).Where("release_id = ? AND node_id IN ?", rel.ID, nodeIDs).Pluck("node_release_id", &published).Error)
	slices.Sort(versions)
	slices.Sort(published)
	if len(versions) != len(nodeIDs) || !slices.Equal(versions, published) {
		t.Fatalf("new versions %v, the release has %v", versions, published)
	}
	return rel
}

// site is what the site shows: the navs in order, and the nav of every
// published document.
func (f *releaseFixture) site(t *testing.T) (navs []string, navOf map[string]string) {
	t.Helper()
	ctx := context.Background()
	list, err := f.navs.GetReleaseList(ctx, f.kb)
	must(t, err)
	for _, n := range list {
		navs = append(navs, n.Name)
	}
	items, err := f.repo.GetNodeReleaseListByKBID(ctx, f.kb)
	must(t, err)
	navOf = map[string]string{}
	for _, it := range items {
		navOf[it.ID] = it.NavId
	}
	return navs, navOf
}

func (f *releaseFixture) wantSite(t *testing.T, what string, navs []string, navOf map[string]string) {
	t.Helper()
	gotNavs, gotOf := f.site(t)
	if !slices.Equal(gotNavs, navs) || fmt.Sprint(gotOf) != fmt.Sprint(navOf) {
		t.Fatalf("%s: site shows navs %v and documents %v, want %v and %v", what, gotNavs, gotOf, navs, navOf)
	}
}

func TestIntegrationReleaseNavSelection(t *testing.T) {
	f := newReleaseFixture(t)
	ctx := context.Background()
	d1, d2 := f.docIn(t, f.nav), f.docIn(t, f.nav)
	f.publish(t, nil, d1, d2)
	f.wantSite(t, "first release", []string{"A"}, map[string]string{d1: f.nav, d2: f.nav})

	// somebody else's new nav, not ticked: not on the site, whatever else is
	// published; A renamed but not ticked keeps its name there
	n := f.newNav(t, "N")
	dn := f.docIn(t, n)
	must(t, f.navs.Update(ctx, f.kb, f.nav, "A renamed"))
	_, err := f.save(t, d1, "body 2", f.userA, nil)
	must(t, err)
	f.publish(t, []string{}, d1)
	f.wantSite(t, "nothing ticked", []string{"A"}, map[string]string{d1: f.nav, d2: f.nav})
	if d, err := f.repo.GetNodeReleaseDetailByKBIDAndID(ctx, f.kb, d1); err != nil || d.Content != "body 2" {
		t.Fatalf("the ticked document: %+v (%v)", d, err)
	}

	// a published document moved into the unpublished nav stays where the
	// site has it, also when others are published
	f.setNav(t, d2, n)
	f.publish(t, []string{f.nav}, d1)
	f.wantSite(t, "A ticked", []string{"A renamed"}, map[string]string{d1: f.nav, d2: f.nav})

	// published outside a release (as a release that failed halfway used to
	// leave it) in the new nav: stays out with it
	_, err = f.repo.CreateNodeReleases(ctx, f.kb, f.userA, []string{dn})
	must(t, err)
	f.publish(t, []string{})
	f.wantSite(t, "never on the site", []string{"A renamed"}, map[string]string{d1: f.nav, d2: f.nav})

	// ticked: the nav and its documents
	f.publish(t, []string{n}, dn)
	f.wantSite(t, "N ticked", []string{"A renamed", "N"}, map[string]string{d1: f.nav, d2: n, dn: n})

	// a published nav deleted after its documents moved into a new one: until
	// that is ticked the site keeps both as they are
	m := f.newNav(t, "M")
	f.setNav(t, d2, m)
	f.setNav(t, dn, m)
	must(t, f.navs.Delete(ctx, f.kb, n))
	f.publish(t, []string{}, d1)
	f.wantSite(t, "N deleted, M not ticked", []string{"A renamed", "N"}, map[string]string{d1: f.nav, d2: n, dn: n})
	f.publish(t, []string{m})
	f.wantSite(t, "M ticked", []string{"A renamed", "M"}, map[string]string{d1: f.nav, d2: m, dn: m})

	// callers that do not say: every nav as it is now
	f.newNav(t, "P")
	must(t, f.navs.Update(ctx, f.kb, f.nav, "A again"))
	f.publish(t, nil, d1)
	f.wantSite(t, "all", []string{"A again", "M", "P"}, map[string]string{d1: f.nav, d2: m, dn: m})
}

func TestIntegrationReleaseNavFirstRelease(t *testing.T) {
	f := newReleaseFixture(t)
	n := f.newNav(t, "N")
	d, dn := f.docIn(t, f.nav), f.docIn(t, n)
	f.publish(t, []string{f.nav}, d)
	f.wantSite(t, "first release", []string{"A"}, map[string]string{d: f.nav})
	f.publish(t, []string{n}, dn)
	f.wantSite(t, "second release", []string{"A", "N"}, map[string]string{d: f.nav, dn: n})
}

func TestIntegrationReleaseNavCheck(t *testing.T) {
	f := newReleaseFixture(t)
	ctx := context.Background()
	d := f.docIn(t, f.nav)
	f.publish(t, nil, d)
	n, m := f.newNav(t, "N 栏"), f.newNav(t, "M 栏")
	dn, dm := f.docIn(t, n), f.docIn(t, m)
	otherNav := uuid.NewString()
	other := newTreeKB(t, f.db)
	must(t, f.db.Create(&domain.Nav{ID: otherNav, KbID: other, Name: "other"}).Error)

	refused := func(what string, ticked, nodeIDs []string, want ...string) {
		t.Helper()
		var e *domain.ReleaseNavError
		if _, err := f.kbRepo.PublishRelease(ctx, &domain.KBRelease{ID: uuid.NewString(), KBID: f.kb, Tag: "refused"}, ticked, nodeIDs); !errors.As(err, &e) {
			t.Fatalf("%s: %v, want a refusal", what, err)
		}
		for _, w := range want {
			if !strings.Contains(e.Msg, w) {
				t.Errorf("%s: %q does not name %s", what, e.Msg, w)
			}
		}
	}
	refused("a nav of another knowledge base", []string{n, otherNav}, nil, "不属于这个知识库")
	refused("no such nav", []string{"missing"}, nil, "不属于这个知识库")
	refused("a document of a new nav that is not ticked", []string{m}, []string{d, dn}, "「N 栏」", "一起发布")
	refused("documents of two", []string{}, []string{dm, dn}, "「N 栏」", "「M 栏」")

	// many nodes: more than one IN list
	many := []string{d}
	for i := 0; i < 2*mysqlBatchSize; i++ {
		many = append(many, uuid.NewString())
	}
	must(t, checkReleaseNavsTx(f.db.DB, f.kb, []string{}, many))
	refused("in the last chunk", []string{}, append(many, dn), "「N 栏」")

	// refused: nothing published
	var releases, versions int64
	must(t, f.db.Model(&domain.KBRelease{}).Where("kb_id = ?", f.kb).Count(&releases).Error)
	must(t, f.db.Model(&domain.NodeRelease{}).Where("kb_id = ?", f.kb).Count(&versions).Error)
	if status := f.node(t, dn).Status; releases != 1 || versions != 1 || status != domain.NodeStatusUnreleased {
		t.Errorf("after refusals: %d releases, %d versions, status %d", releases, versions, status)
	}

	must(t, checkReleaseNavsTx(f.db.DB, f.kb, []string{n}, []string{d, dn}))
	// a published nav that was renamed keeps its published name: its
	// documents can be published without it
	must(t, f.navs.Update(ctx, f.kb, f.nav, "renamed"))
	must(t, checkReleaseNavsTx(f.db.DB, f.kb, []string{}, []string{d}))
}

// A document moved into an unreleased nav just before it is published: the
// release would leave it out, so it is refused rather than have a version
// that no release has.
func TestIntegrationReleaseNavCheckRacesMove(t *testing.T) {
	f := newReleaseFixture(t)
	f.publish(t, nil, f.docIn(t, f.nav))
	d, n := f.docIn(t, f.nav), f.newNav(t, "N")
	done := make(chan error, 1)
	must(t, f.db.Transaction(func(tx *gorm.DB) error {
		if err := lockNodeTreeTx(tx, f.kb); err != nil {
			return err
		}
		go func() {
			_, err := f.kbRepo.PublishRelease(context.Background(), &domain.KBRelease{ID: uuid.NewString(), KBID: f.kb, Tag: "waits"}, []string{}, []string{d})
			done <- err
		}()
		select {
		case err := <-done:
			t.Fatalf("did not wait for the move (%v)", err)
		case <-time.After(300 * time.Millisecond):
		}
		return tx.Model(&domain.Node{}).Where("id = ?", d).Update("nav_id", n).Error
	}))
	var refused *domain.ReleaseNavError
	if err := <-done; !errors.As(err, &refused) {
		t.Fatalf("published: %v", err)
	}
	var versions int64
	must(t, f.db.Model(&domain.NodeRelease{}).Where("node_id = ?", d).Count(&versions).Error)
	if versions != 0 {
		t.Errorf("%d versions of the document", versions)
	}
}

// ChangedSinceRelease: only what the same release would publish again counts.
func TestIntegrationReleaseChangedSince(t *testing.T) {
	f := newReleaseFixture(t)
	ctx := context.Background()
	n := f.newNav(t, "N")
	d, other := f.docIn(t, f.nav), f.docIn(t, f.nav)
	many := []string{}
	for i := 0; i < 2*mysqlBatchSize; i++ { // more than one IN list
		many = append(many, uuid.NewString())
	}
	many = append(many, d)
	rel := f.publish(t, nil, d)
	want := func(what string, rel *domain.KBRelease, ticked, nodeIDs []string, want bool) {
		t.Helper()
		if got, err := f.kbRepo.ChangedSinceRelease(ctx, f.kb, rel.ID, nodeIDs, ticked); err != nil || got != want {
			t.Errorf("%s: changed %v (%v), want %v", what, got, err, want)
		}
	}
	want("nothing happened, every nav", rel, nil, many, false)
	want("nothing happened, no nav", rel, []string{}, many, false)

	_, err := f.save(t, other, "body 2", f.userA, nil)
	must(t, err)
	want("another document edited", rel, nil, many, false)
	_, err = f.save(t, d, "body 2", f.userA, nil)
	must(t, err)
	want("the document edited", rel, []string{}, many, true)

	rel = f.publish(t, nil, d)
	want("published again", rel, nil, many, false)
	must(t, f.navs.Update(ctx, f.kb, n, "N renamed"))
	want("a nav renamed, every nav", rel, nil, many, true)
	want("a ticked nav renamed", rel, []string{n}, nil, true)
	want("a nav renamed that is not ticked", rel, []string{f.nav}, many, false)
	must(t, f.navs.Update(ctx, f.kb, n, "N"))
	want("renamed to and fro", rel, nil, many, false)
	must(t, f.navs.Move(ctx, f.kb, n, "", f.nav))
	want("a nav moved", rel, nil, many, true)

	// somebody else published it meanwhile
	f.publish(t, nil)
	want("moved, and published by somebody else", rel, nil, many, false)
	m := f.newNav(t, "M")
	want("a new nav", rel, nil, many, true)
	want("a new nav that is not ticked", rel, []string{f.nav, n}, many, false)
	f.publish(t, nil)
	must(t, f.navs.Delete(ctx, f.kb, m))
	want("a nav deleted, every nav", rel, nil, many, true)
	want("a ticked nav deleted", rel, []string{m}, many, true)
	want("a nav deleted that is not ticked", rel, []string{n}, many, false)
	f.publish(t, nil)
	want("the deleted one is gone from the site", rel, nil, many, false)

	want("no such release", &domain.KBRelease{ID: uuid.NewString()}, nil, nil, true)
	want("the document deleted", rel, nil, []string{uuid.NewString()}, false)
}

// The time of a release says nothing about which navs it has: a nav renamed
// while the release is being made does not wait for it, and the time may be
// that of another server's clock.
func TestIntegrationReleaseChangedSinceIsNotAboutTime(t *testing.T) {
	f := newReleaseFixture(t)
	ctx := context.Background()
	d := f.docIn(t, f.nav)
	at := func(what string, created time.Time, before, after string, want bool) {
		t.Helper()
		if before != "" {
			must(t, f.navs.Update(ctx, f.kb, f.nav, before))
		}
		rel := &domain.KBRelease{ID: uuid.NewString(), KBID: f.kb, Tag: "v", CreatedAt: created}
		_, err := f.kbRepo.PublishRelease(ctx, rel, nil, []string{d})
		must(t, err)
		if after != "" {
			must(t, f.navs.Update(ctx, f.kb, f.nav, after))
		}
		if got, err := f.kbRepo.ChangedSinceRelease(ctx, f.kb, rel.ID, []string{d}, nil); err != nil || got != want {
			t.Errorf("%s: changed %v (%v), want %v", what, got, err, want)
		}
	}
	at("renamed after the time of the release, and in it", time.Now().Add(-time.Hour), "in it", "", false)
	at("renamed before the time of the release, and not in it", time.Now().Add(time.Hour), "", "not in it", true)
}

// Without any published document a release has no navs: making it again would
// not change that.
func TestIntegrationReleaseChangedSinceNothingPublished(t *testing.T) {
	f := newReleaseFixture(t)
	rel := f.publish(t, nil)
	if got, err := f.kbRepo.ChangedSinceRelease(context.Background(), f.kb, rel.ID, nil, nil); err != nil || got {
		t.Errorf("changed %v (%v), want false", got, err)
	}
}

// A release that waits for another one follows it: what the other one just
// published stays, and the later one is the live one.
func TestIntegrationReleaseNavConcurrent(t *testing.T) {
	f := newReleaseFixture(t)
	d := f.docIn(t, f.nav)
	f.publish(t, nil, d)
	n := f.newNav(t, "N")

	done := make(chan error, 1)
	rel := &domain.KBRelease{ID: uuid.NewString(), KBID: f.kb, Tag: "waits", PublisherId: f.userA, CreatedAt: time.Now()}
	must(t, f.db.Transaction(func(tx *gorm.DB) error {
		if err := lockNodeTreeTx(tx, f.kb); err != nil {
			return err
		}
		go func() {
			_, err := f.kbRepo.PublishRelease(context.Background(), rel, []string{}, nil)
			done <- err
		}()
		select {
		case err := <-done:
			t.Fatalf("did not wait for the other release (%v)", err)
		case <-time.After(300 * time.Millisecond):
		}
		// the other release publishes N, on a server whose clock is ahead
		at := time.Now().Add(time.Second)
		id := uuid.NewString()
		if err := tx.Create(&domain.KBRelease{ID: id, KBID: f.kb, Tag: "first", CreatedAt: at}).Error; err != nil {
			return err
		}
		for navID, name := range map[string]string{f.nav: "A", n: "N"} {
			if err := tx.Create(&domain.NavRelease{ID: uuid.NewString(), NavID: navID, ReleaseID: id, KbID: f.kb, Name: name, Position: float64(len(name)), CreatedAt: at}).Error; err != nil {
				return err
			}
		}
		return nil
	}))
	must(t, <-done)
	latest, err := f.kbRepo.GetLatestRelease(context.Background(), f.kb)
	must(t, err)
	if latest.ID != rel.ID {
		t.Fatalf("live release %s (%v), want the one that finished last", latest.Tag, latest.CreatedAt)
	}
	navs, _ := f.site(t)
	slices.Sort(navs)
	if !slices.Equal(navs, []string{"A", "N"}) {
		t.Fatalf("navs %v: what the other release published is gone", navs)
	}
}
