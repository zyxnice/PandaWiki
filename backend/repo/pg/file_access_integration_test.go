//go:build integration

package pg

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/samber/lo"
	"gorm.io/gorm"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
)

// Registration of uploaded files with the content that uses them, and the
// background registration of existing content, on PostgreSQL and MySQL (see
// all_repos_integration_test.go for how to run).

type fileFixture struct {
	*draftFixture
	files *FileAccessRepository
	kb2   string
	ctx   context.Context

	logger *log.Logger
}

func newFileFixture(t *testing.T) *fileFixture {
	t.Helper()
	f := &fileFixture{draftFixture: newDraftFixture(t), ctx: context.Background()}
	f.logger = &log.Logger{Logger: slog.Default()}
	f.files = NewFileAccessRepository(f.db, f.logger)
	f.kb2 = newTreeKB(t, f.db)
	kbs := []string{f.kb, f.kb2}
	t.Cleanup(func() {
		for _, kb := range kbs {
			f.forgetKB(t, kb)
			f.db.Where("kb_id = ?", kb).Delete(&domain.KBUsers{})
			f.db.Where("kb_id = ?", kb).Delete(&domain.Comment{})
			f.db.Where("kb_id = ?", kb).Delete(&domain.App{})
			f.db.Where("kb_id = ?", kb).Delete(&domain.NodeRelease{})
		}
	})
	return f
}

// forgetKB deletes everything recorded about the files of kb.
func (f *fileFixture) forgetKB(t *testing.T, kb string) {
	t.Helper()
	// first: with it the owners stay
	must(t, f.db.Where("kb_id = ?", kb).Delete(&domain.FileAccessSetting{}).Error)
	must(t, deleteKBFileRows(f.db.DB, kb, 0))
}

// recorded counts the rows about the files of kb.
func (f *fileFixture) recorded(t *testing.T, kb string) (total int64) {
	t.Helper()
	for _, m := range []any{&domain.FileOwner{}, &domain.FileRef{}, &domain.FileAccessSetting{}} {
		var n int64
		must(t, f.db.Model(m).Where("kb_id = ?", kb).Count(&n).Error)
		total += n
	}
	return total
}

// as is the context of a request made by console account userID.
func as(userID string) context.Context {
	return context.WithValue(context.Background(), domain.CtxAuthInfoKey, &domain.CtxAuthInfo{UserId: userID})
}

// asToken is the context of a request made with a token of one knowledge
// base that stands for userID.
func asToken(userID, kbID string) context.Context {
	return context.WithValue(context.Background(), domain.CtxAuthInfoKey,
		&domain.CtxAuthInfo{IsToken: true, UserId: userID, KBId: kbID, Permission: consts.UserKBPermissionFullControl})
}

// upload is a registered console upload to kb ("" for none) and its key.
func (f *fileFixture) upload(t *testing.T, kb, user string) string {
	t.Helper()
	prefix := kb
	if kb == "" {
		prefix = uuid.NewString()
	}
	key := prefix + "/" + uuid.NewString() + ".png"
	must(t, f.files.RegisterUpload(f.ctx, key, kb, domain.FileOwnerUpload, domain.ConsoleUploader(user)))
	if kb == "" {
		t.Cleanup(func() { f.db.Where("key_hash = ?", domain.FileKeyHash(key)).Delete(&domain.FileOwner{}) })
	}
	return key
}

// unregistered is a file from before registration, as its key looks for an
// upload to kb ("" for none).
func unregistered(kb string) string {
	if kb == "" {
		kb = uuid.NewString()
	}
	return kb + "/" + uuid.NewString() + ".png"
}

func imgs(keys ...string) string {
	var b strings.Builder
	b.WriteString("<p>text</p>")
	for _, k := range keys {
		fmt.Fprintf(&b, `<img src="/static-file/%s">`, k)
	}
	return b.String()
}

func (f *fileFixture) create(t *testing.T, ctx context.Context, user, content string) string {
	t.Helper()
	id, err := f.repo.Create(ctx, &domain.CreateNodeReq{KBID: f.kb, NavId: f.nav, Name: "doc", Type: domain.NodeTypeDocument, Content: content, MaxNode: 1 << 20}, user)
	must(t, err)
	return id
}

func (f *fileFixture) update(t *testing.T, ctx context.Context, user, id, content string) {
	t.Helper()
	_, err := f.repo.UpdateNodeContent(ctx, &domain.UpdateNodeReq{ID: id, KBID: f.kb, Content: &content}, user)
	must(t, err)
}

// refs returns the keys registered for a piece of content, among known.
func (f *fileFixture) refs(t *testing.T, refType domain.FileRefType, refID string, known ...string) []string {
	t.Helper()
	var rows []domain.FileRef
	must(t, f.db.Where("ref_type = ? AND ref_id = ?", refType, refID).Find(&rows).Error)
	byHash := lo.SliceToMap(known, func(k string) (string, string) { return domain.FileKeyHash(k), k })
	out := lo.Map(rows, func(r domain.FileRef, _ int) string {
		if k, ok := byHash[r.KeyHash]; ok {
			return k
		}
		return "unexpected " + r.KeyHash
	})
	sort.Strings(out)
	return out
}

func (f *fileFixture) wantRefs(t *testing.T, what string, refType domain.FileRefType, refID string, want ...string) {
	t.Helper()
	sort.Strings(want)
	if got := f.refs(t, refType, refID, want...); !slices.Equal(got, want) {
		t.Errorf("%s: registered %q, want %q", what, got, want)
	}
}

func (f *fileFixture) wantBelongs(t *testing.T, what, key, kb string, want bool) {
	t.Helper()
	own, err := f.files.GetOwnership(f.ctx, key)
	must(t, err)
	if own.BelongsTo(kb) != want {
		t.Errorf("%s: belongs = %v, want %v (%+v)", what, !want, want, own)
	}
}

func (f *fileFixture) grant(t *testing.T, kb, user string, perm consts.UserKBPermission) {
	t.Helper()
	must(t, f.db.Create(&domain.KBUsers{KBId: kb, UserId: user, Perm: perm, CreatedAt: time.Now()}).Error)
}

// Every way a draft is written registers exactly the files it links to, in
// the transaction that saves it.
func TestIntegrationFileRefsFollowDraft(t *testing.T) {
	f := newFileFixture(t)
	ctx := as(f.userA)
	a, b, c := f.upload(t, f.kb, f.userA), f.upload(t, f.kb, f.userA), f.upload(t, f.kb, f.userA)

	id := f.create(t, ctx, f.userA, imgs(a, b))
	f.wantRefs(t, "create", domain.FileRefDraft, id, a, b)
	var row domain.FileRef
	must(t, f.db.Where("key_hash = ? AND ref_id = ?", domain.FileKeyHash(a), id).First(&row).Error)
	if row.KBID != f.kb || row.NodeID != id {
		t.Errorf("ref row %+v", row)
	}
	plain := f.create(t, ctx, f.userA, "<p>none</p>")
	f.wantRefs(t, "create without files", domain.FileRefDraft, plain)

	f.update(t, ctx, f.userA, id, imgs(b, c))
	f.wantRefs(t, "save", domain.FileRefDraft, id, b, c)
	name := "renamed"
	_, err := f.repo.UpdateNodeContent(ctx, &domain.UpdateNodeReq{ID: id, KBID: f.kb, Name: &name}, f.userA)
	must(t, err)
	f.wantRefs(t, "rename", domain.FileRefDraft, id, b, c)

	draft := imgs(a)
	_, err = f.repo.UpdateNodeDraft(ctx, &domain.NodeDraftWrite{KBID: f.kb, NodeID: id, UserID: f.userA, Source: domain.NodeDraftSourceMCP, BaseVersion: f.version(t, id), Content: &draft})
	must(t, err)
	f.wantRefs(t, "draft write", domain.FileRefDraft, id, a)

	snaps := f.snaps(t, id)
	restored := snaps[len(snaps)-1] // the draft that was replaced last
	_, err = f.repo.RestoreNodeDraftSnapshot(ctx, &domain.NodeDraftRestore{KBID: f.kb, NodeID: id, SnapshotID: restored.ID, UserID: f.userA, BaseVersion: f.version(t, id)})
	must(t, err)
	f.wantRefs(t, "restore", domain.FileRefDraft, id, domain.ExtractFileKeys(restored.Content)...)

	// a published version, restored after the draft went on without its files
	f.update(t, ctx, f.userA, id, imgs(a, c))
	published, err := f.repo.CreateNodeReleases(ctx, f.kb, f.userA, []string{id})
	must(t, err)
	f.update(t, ctx, f.userA, id, imgs(b))
	_, err = f.repo.RestoreNodeDraftFromRelease(ctx, &domain.NodeDraftReleaseRestore{KBID: f.kb, NodeID: id, ReleaseID: published[0], UserID: f.userA, BaseVersion: f.version(t, id)})
	must(t, err)
	f.wantRefs(t, "restored version", domain.FileRefDraft, id, a, c)

	f.update(t, ctx, f.userA, id, "<p>none</p>")
	f.wantRefs(t, "all removed", domain.FileRefDraft, id)

	// a save that fails to register its files saves nothing, also not who
	// wrote the draft and when, nor a draft record
	before, records := f.node(t, id), len(f.snaps(t, id))
	const hook = "it_fail_file_refs"
	must(t, f.db.Callback().Create().Before("gorm:create").Register(hook, func(tx *gorm.DB) {
		if tx.Statement.Table == (domain.FileRef{}).TableName() {
			_ = tx.AddError(errors.New("no registration"))
		}
	}))
	t.Cleanup(func() { _ = f.db.Callback().Create().Remove(hook) })
	content := imgs(c)
	if _, err := f.repo.UpdateNodeContent(ctx, &domain.UpdateNodeReq{ID: id, KBID: f.kb, Content: &content}, f.userB); err == nil {
		t.Error("save without registration must fail")
	}
	if _, err := f.repo.RestoreNodeDraftFromRelease(ctx, &domain.NodeDraftReleaseRestore{KBID: f.kb, NodeID: id, ReleaseID: published[0], UserID: f.userB, BaseVersion: f.version(t, id)}); err == nil {
		t.Error("restore without registration must fail")
	}
	if _, err := f.repo.UpdateNodeDraft(ctx, &domain.NodeDraftWrite{KBID: f.kb, NodeID: id, UserID: f.userB, Source: domain.NodeDraftSourceMCP, BaseVersion: f.version(t, id), Content: &content}); err == nil {
		t.Error("draft write without registration must fail")
	}
	if _, err := f.repo.Create(ctx, &domain.CreateNodeReq{KBID: f.kb, NavId: f.nav, Name: "doc", Type: domain.NodeTypeDocument, Content: content, MaxNode: 1 << 20}, f.userA); err == nil {
		t.Error("create without registration must fail")
	}
	if after := f.node(t, id); after.Content != before.Content {
		t.Errorf("content changed to %q although its files were not registered", after.Content)
	} else if after.Meta != before.Meta || after.EditorId != before.EditorId || len(f.snaps(t, id)) != records {
		t.Errorf("draft recorded as written although its files were not registered: %+v, was %+v", after.Meta, before.Meta)
	}
	var n int64
	must(t, f.db.Model(&domain.Node{}).Where("kb_id = ? AND content = ?", f.kb, content).Count(&n).Error)
	if n != 0 {
		t.Error("document created although its files were not registered")
	}
}

// Linking to a file makes it a file of the knowledge base only when whoever
// saves the link may use the file there.
func TestIntegrationFileLinkRights(t *testing.T) {
	f := newFileFixture(t)
	manager, reader, full, admin := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	for id, role := range map[string]consts.UserRole{manager: consts.UserRoleUser, reader: consts.UserRoleUser, full: consts.UserRoleUser, admin: consts.UserRoleAdmin} {
		must(t, f.db.Create(&domain.User{ID: id, Account: "it-file-" + id, Password: "x", Role: role, CreatedAt: time.Now()}).Error)
		t.Cleanup(func() { f.db.Where("id = ?", id).Delete(&domain.User{}) })
	}
	f.grant(t, f.kb2, manager, consts.UserKBPermissionDocManage)
	f.grant(t, f.kb2, reader, consts.UserKBPermissionDataOperate)
	f.grant(t, f.kb2, full, consts.UserKBPermissionFullControl)

	tests := []struct {
		name string
		ctx  context.Context
		user string
		key  func() string
		want bool
	}{
		{"own knowledge base", as(f.userA), f.userA, func() string { return f.upload(t, f.kb, f.userB) }, true},
		{"own knowledge base, unregistered", as(f.userA), f.userA, func() string { return unregistered(f.kb) }, true},
		{"own upload without a knowledge base", as(f.userA), f.userA, func() string { return f.upload(t, "", f.userA) }, true},
		{"someone else's upload without a knowledge base", as(f.userA), f.userA, func() string { return f.upload(t, "", f.userB) }, false},
		{"nobody's file", as(f.userA), f.userA, func() string { return unregistered("") }, false},
		{"other knowledge base, no member", as(f.userA), f.userA, func() string { return f.upload(t, f.kb2, f.userB) }, false},
		{"other knowledge base, own upload, no member any more", as(f.userA), f.userA, func() string { return f.upload(t, f.kb2, f.userA) }, false},
		{"other knowledge base, unregistered, no member", as(f.userA), f.userA, func() string { return unregistered(f.kb2) }, false},
		{"other knowledge base, document manager", as(manager), manager, func() string { return f.upload(t, f.kb2, f.userB) }, true},
		{"other knowledge base, full control", as(full), full, func() string { return unregistered(f.kb2) }, true},
		{"other knowledge base, data only", as(reader), reader, func() string { return f.upload(t, f.kb2, f.userB) }, false},
		{"other knowledge base, system administrator", as(admin), admin, func() string { return f.upload(t, f.kb2, f.userB) }, true},
		{"nobody's file, system administrator", as(admin), admin, func() string { return unregistered("") }, true},
		{"token of this knowledge base for its manager", asToken(manager, f.kb), manager, func() string { return f.upload(t, f.kb2, f.userB) }, false},
		{"token of this knowledge base for an administrator", asToken(admin, f.kb), admin, func() string { return f.upload(t, f.kb2, f.userB) }, false},
		{"no login information", context.Background(), admin, func() string { return f.upload(t, f.kb2, f.userB) }, false},
		{"login of somebody else", as(f.userA), admin, func() string { return f.upload(t, f.kb2, f.userB) }, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ways := map[string]func(t *testing.T, content string) string{
				"create": func(t *testing.T, content string) string { return f.create(t, tt.ctx, tt.user, content) },
				"save": func(t *testing.T, content string) string {
					id := f.create(t, tt.ctx, tt.user, "<p>x</p>")
					f.update(t, tt.ctx, tt.user, id, content)
					return id
				},
				"draft write": func(t *testing.T, content string) string {
					id := f.create(t, tt.ctx, tt.user, "<p>x</p>")
					_, err := f.repo.UpdateNodeDraft(tt.ctx, &domain.NodeDraftWrite{KBID: f.kb, NodeID: id, UserID: tt.user, Source: domain.NodeDraftSourceMCP, BaseVersion: f.version(t, id), Content: &content})
					must(t, err)
					return id
				},
			}
			for way, save := range ways {
				key := tt.key()
				id := save(t, imgs(key))
				// the link is recorded either way, only its effect differs
				f.wantRefs(t, way, domain.FileRefDraft, id, key)
				f.wantBelongs(t, way, key, f.kb, tt.want)
			}
		})
	}
}

// A link that may not be used stays that way whoever saves or publishes the
// document later: they do not vouch for a link they did not add.
func TestIntegrationFileLinkNotAdoptedLater(t *testing.T) {
	f := newFileFixture(t)
	admin := uuid.NewString()
	must(t, f.db.Create(&domain.User{ID: admin, Account: "it-file-" + admin, Password: "x", Role: consts.UserRoleAdmin, CreatedAt: time.Now()}).Error)
	t.Cleanup(func() { f.db.Where("id = ?", admin).Delete(&domain.User{}) })
	// a link to the second one would be trusted had it been there before
	// files were registered
	foreign, nobodys := f.upload(t, f.kb2, f.userB), unregistered("")
	refused := func(what string) {
		t.Helper()
		f.wantBelongs(t, what, foreign, f.kb, false)
		f.wantBelongs(t, what+", nobody's file", nobodys, f.kb, false)
	}
	id := f.create(t, as(f.userA), f.userA, imgs(foreign, nobodys))
	refused("planted link")

	f.update(t, as(admin), admin, id, "<p>edited</p>"+imgs(foreign, nobodys))
	refused("saved by an administrator")
	_, err := f.repo.CreateNodeReleases(as(admin), f.kb, admin, []string{id})
	must(t, err)
	refused("published by an administrator")

	// removed and restored by the administrator: still not theirs
	f.update(t, as(admin), admin, id, "<p>gone</p>")
	snaps := f.snaps(t, id)
	_, err = f.repo.RestoreNodeDraftSnapshot(as(admin), &domain.NodeDraftRestore{KBID: f.kb, NodeID: id, SnapshotID: snaps[len(snaps)-1].ID, UserID: admin, BaseVersion: f.version(t, id)})
	must(t, err)
	f.wantRefs(t, "restored", domain.FileRefDraft, id, foreign, nobodys)
	refused("restored by an administrator")

	nodes, err := f.files.GetUnusableNodes(f.ctx, f.kb, "", 20)
	must(t, err)
	if len(nodes) != 1 || nodes[0].NodeID != id || nodes[0].Files != 2 || nodes[0].Name != "doc" {
		t.Errorf("unusable documents %+v", nodes)
	}
	// the version of the latest release counts too, older ones do not
	version, err := f.repo.CreateNodeReleases(as(admin), f.kb, admin, []string{id})
	must(t, err)
	f.update(t, as(admin), admin, id, "<p>gone</p>")
	for _, tt := range []struct {
		name, release string
		want          int
	}{
		{"no release", "", 0},
		{"latest release", f.kbRelease(t, f.kb, "shown", "", time.Now(), map[string]string{id: version[0]}), 1},
		{"a release without it", f.kbRelease(t, f.kb, "empty", "", time.Now(), nil), 0},
	} {
		if nodes, err = f.files.GetUnusableNodes(f.ctx, f.kb, tt.release, 20); err != nil || len(nodes) != tt.want {
			t.Errorf("%s: unusable documents %+v, %v", tt.name, nodes, err)
		}
	}
	// inserted anew by the administrator: theirs to give
	f.update(t, as(admin), admin, id, imgs(foreign, nobodys))
	f.wantBelongs(t, "inserted by an administrator", foreign, f.kb, true)
	f.wantBelongs(t, "inserted by an administrator, nobody's file", nobodys, f.kb, true)
	if nodes, err = f.files.GetUnusableNodes(f.ctx, f.kb, "", 20); err != nil || len(nodes) != 0 {
		t.Errorf("unusable documents %+v, %v", nodes, err)
	}
}

// Links that were in the document before files were registered are kept, but
// never for a file uploaded to another knowledge base.
func TestIntegrationFileLinksFromBefore(t *testing.T) {
	f := newFileFixture(t)
	own, loose, foreign := unregistered(f.kb), unregistered(""), unregistered(f.kb2)
	content := imgs(own, loose, foreign)
	id := f.doc(t, f.kb, "old", content, "html", f.userA, domain.NodeStatusDraft)

	taken := f.upload(t, "", f.userB) // registered since, by somebody else
	oldTaken := f.doc(t, f.kb, "old", imgs(taken), "html", f.userA, domain.NodeStatusDraft)

	f.update(t, as(f.userA), f.userA, id, content+"<p>more</p>")
	f.wantRefs(t, "old draft", domain.FileRefDraft, id, own, loose, foreign)
	f.wantBelongs(t, "own", own, f.kb, true)
	f.wantBelongs(t, "without a knowledge base", loose, f.kb, true)
	f.wantBelongs(t, "of another knowledge base", foreign, f.kb, false)
	f.update(t, as(f.userA), f.userA, oldTaken, imgs(taken)+"<p>more</p>")
	f.wantBelongs(t, "registered by somebody else", taken, f.kb, false)

	// published without having been saved since
	loose2, foreign2 := unregistered(""), unregistered(f.kb2)
	old := f.doc(t, f.kb, "old", imgs(loose2, foreign2), "html", f.userA, domain.NodeStatusDraft)
	releases, err := f.repo.CreateNodeReleases(as(f.userA), f.kb, f.userA, []string{old})
	must(t, err)
	f.wantRefs(t, "published old draft", domain.FileRefRelease, releases[0], loose2, foreign2)
	f.wantRefs(t, "its draft", domain.FileRefDraft, old, loose2, foreign2)
	f.wantBelongs(t, "published, without a knowledge base", loose2, f.kb, true)
	f.wantBelongs(t, "published, of another knowledge base", foreign2, f.kb, false)
}

// Published versions, and which of them the latest release shows.
func TestIntegrationPublishedFileRefs(t *testing.T) {
	f := newFileFixture(t)
	ctx := as(f.userA)
	a, b := f.upload(t, f.kb, f.userA), f.upload(t, f.kb, f.userA)
	doc := f.create(t, ctx, f.userA, imgs(a))
	v1, err := f.repo.CreateNodeReleases(ctx, f.kb, f.userA, []string{doc})
	must(t, err)
	f.update(t, ctx, f.userA, doc, imgs(b))
	v2, err := f.repo.CreateNodeReleases(ctx, f.kb, f.userA, []string{doc})
	must(t, err)
	f.wantRefs(t, "first version", domain.FileRefRelease, v1[0], a)
	f.wantRefs(t, "second version", domain.FileRefRelease, v2[0], b)

	r1 := f.kbRelease(t, f.kb, "r1", "", time.Now().Add(-time.Minute), map[string]string{doc: v1[0]})
	r2 := f.kbRelease(t, f.kb, "r2", "", time.Now(), map[string]string{doc: v2[0]})
	published := func(release, key string) []string {
		t.Helper()
		refs, err := f.files.GetPublishedRefs(f.ctx, f.kb, release, domain.FileKeyHash(key), "", 10)
		must(t, err)
		return lo.Map(refs, func(r PublishedFileRef, _ int) string { return r.NodeID })
	}
	for _, tt := range []struct {
		release, key string
		want         []string
	}{{r1, a, []string{doc}}, {r1, b, []string{}}, {r2, a, []string{}}, {r2, b, []string{doc}}} {
		if got := published(tt.release, tt.key); !slices.Equal(got, tt.want) {
			t.Errorf("release shows %q, want %q", got, tt.want)
		}
	}
	if refs, err := f.files.GetPublishedRefs(f.ctx, f.kb2, r2, domain.FileKeyHash(b), "", 10); err != nil || len(refs) != 0 {
		t.Errorf("another knowledge base sees %+v, %v", refs, err)
	}

	// many documents: pages follow the version id
	shared := f.upload(t, f.kb, f.userA)
	versions := map[string]string{}
	var ids []string
	for range 5 {
		id := f.create(t, ctx, f.userA, imgs(shared))
		ids = append(ids, id)
	}
	rel, err := f.repo.CreateNodeReleases(ctx, f.kb, f.userA, ids)
	must(t, err)
	var rows []domain.NodeRelease
	must(t, f.db.Select("id, node_id").Where("id IN ?", rel).Find(&rows).Error)
	for _, r := range rows {
		versions[r.NodeID] = r.ID
	}
	r3 := f.kbRelease(t, f.kb, "r3", "", time.Now().Add(time.Minute), versions)
	var seen []string
	after := ""
	for range 4 {
		refs, err := f.files.GetPublishedRefs(f.ctx, f.kb, r3, domain.FileKeyHash(shared), after, 2)
		must(t, err)
		for _, r := range refs {
			seen = append(seen, r.NodeID)
			after = r.RefID
		}
	}
	sort.Strings(seen)
	sort.Strings(ids)
	if !slices.Equal(seen, ids) {
		t.Errorf("pages give %q, want %q", seen, ids)
	}

	// deleting the document forgets its links; the file stays in the
	// knowledge base
	_, err = f.repo.Delete(f.ctx, f.kb, []string{doc})
	must(t, err)
	f.wantRefs(t, "deleted draft", domain.FileRefDraft, doc)
	f.wantRefs(t, "deleted version", domain.FileRefRelease, v2[0])
	f.wantBelongs(t, "file of a deleted document", b, f.kb, true)
	if got := published(r2, b); len(got) != 0 {
		t.Errorf("deleted document still published: %q", got)
	}
}

// Settings of a site: a file it uses is public, so the same rules apply to
// who may put one there, and it stops being public when removed.
func TestIntegrationSiteFiles(t *testing.T) {
	f := newFileFixture(t)
	apps := NewAppRepository(f.db, f.logger)
	app := &domain.App{ID: uuid.NewString(), KBID: f.kb, Name: "web", Type: domain.AppTypeWeb}
	must(t, f.db.Create(app).Error)
	icon, banner, foreign := f.upload(t, f.kb, f.userA), f.upload(t, "", f.userA), f.upload(t, f.kb2, f.userB)
	save := func(ctx context.Context, s domain.AppSettings) {
		t.Helper()
		must(t, apps.UpdateApp(ctx, app.ID, f.kb, &domain.UpdateAppReq{Settings: &s}))
	}
	public := func(key string) bool {
		t.Helper()
		own, err := f.files.GetOwnership(f.ctx, key)
		must(t, err)
		ok, err := f.files.UsedBySite(f.ctx, domain.FileKeyHash(key), own.KBs())
		must(t, err)
		return ok
	}
	save(as(f.userA), domain.AppSettings{Icon: "/static-file/" + icon, Title: "/static-file/" + foreign,
		WebAppLandingConfigs: []domain.WebAppLandingConfig{{Type: "banner", BannerConfig: &domain.BannerConfig{BgURL: "/static-file/" + banner}}}})
	f.wantRefs(t, "site", domain.FileRefSite, app.ID, icon, banner, foreign)
	if !public(icon) || !public(banner) {
		t.Error("icon and banner must be public")
	}
	f.wantBelongs(t, "banner uploaded without a knowledge base", banner, f.kb, true)
	if public(foreign) {
		t.Error("a site must not publish a file of another knowledge base")
	}
	if ok, err := f.files.UsedBySite(f.ctx, domain.FileKeyHash(icon), nil); err != nil || ok {
		t.Errorf("file of no knowledge base: %v, %v", ok, err)
	}
	// a change that leaves the settings alone keeps them registered
	name := "renamed"
	must(t, apps.UpdateApp(as(f.userA), app.ID, f.kb, &domain.UpdateAppReq{Name: &name}))
	f.wantRefs(t, "renamed site", domain.FileRefSite, app.ID, icon, banner, foreign)
	save(as(f.userA), domain.AppSettings{Icon: "/static-file/" + icon})
	if !public(icon) || public(banner) {
		t.Error("the removed banner must not stay public")
	}
	// the settings and their registration belong together
	var other = domain.AppSettings{Icon: "/static-file/" + banner}
	if err := apps.UpdateApp(as(f.userA), app.ID, f.kb2, &domain.UpdateAppReq{Settings: &other}); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Errorf("site of another knowledge base: %v", err)
	}
	f.wantRefs(t, "refused save", domain.FileRefSite, app.ID, icon)

	must(t, apps.DeleteApp(f.ctx, app.ID, f.kb))
	f.wantRefs(t, "deleted site", domain.FileRefSite, app.ID)
	if public(icon) {
		t.Error("the icon of a deleted site must not stay public")
	}
}

// Pictures of comments: only the keys the caller vouches for are linked.
func TestIntegrationCommentFiles(t *testing.T) {
	f := newFileFixture(t)
	comments := NewCommentRepository(f.db, f.logger)
	doc := f.create(t, as(f.userA), f.userA, "<p>x</p>")
	mine, other := f.kb+"/"+uuid.NewString()+".png", f.kb+"/"+uuid.NewString()+".png"
	uploader := domain.VisitorUploader(7)
	must(t, f.files.RegisterUpload(f.ctx, mine, f.kb, domain.FileOwnerVisitor, uploader))
	own, err := f.files.GetOwnership(f.ctx, mine)
	must(t, err)
	if !own.FromVisitor() || !own.UploadedBy(uploader) || own.UploadedBy(domain.VisitorUploader(8)) {
		t.Errorf("visitor upload %+v", own)
	}
	comment := &domain.Comment{ID: uuid.NewString(), KbID: f.kb, NodeID: doc, Content: "c", Status: domain.CommentStatusPending,
		PicUrls: pq.StringArray{"/static-file/" + mine, "/static-file/" + other}, CreatedAt: time.Now()}
	must(t, comments.CreateComment(f.ctx, comment, mine))
	f.wantRefs(t, "comment", domain.FileRefComment, comment.ID, mine)

	nodesOf := func(ctx context.Context, key string) []string {
		t.Helper()
		ids, err := f.files.GetCommentNodes(ctx, f.kb, domain.FileKeyHash(key), 10)
		must(t, err)
		return ids
	}
	// comments are reviewed: only an accepted one shows its pictures, and it
	// stops doing so when it is refused later
	for _, step := range []struct {
		status domain.CommentStatus
		want   []string
	}{
		{domain.CommentStatusPending, nil},
		{domain.CommentStatusAccepted, []string{doc}},
		{domain.CommentStatusReject, nil},
		{domain.CommentStatusAccepted, []string{doc}},
	} {
		must(t, comments.ModerateComments(f.ctx, f.kb, []string{comment.ID}, step.status))
		if got := nodesOf(f.ctx, mine); !slices.Equal(got, step.want) {
			t.Errorf("picture of a comment with status %d shown in %q, want %q", step.status, got, step.want)
		}
		// the references do not depend on the status
		f.wantRefs(t, fmt.Sprintf("status %d", step.status), domain.FileRefComment, comment.ID, mine)
	}
	if got := nodesOf(f.ctx, other); len(got) != 0 {
		t.Errorf("a picture nobody vouched for is shown in %q", got)
	}
	// an edition without comment review shows every comment, and its pictures
	must(t, comments.ModerateComments(f.ctx, f.kb, []string{comment.ID}, domain.CommentStatusPending))
	unreviewed := context.WithValue(f.ctx, domain.ContextKeyEditionLimitation, []byte(`{"allow_comment_audit":false}`))
	if got := nodesOf(unreviewed, mine); !slices.Equal(got, []string{doc}) {
		t.Errorf("without review the comment is shown in %q", got)
	}

	must(t, comments.CommentDelete(f.ctx, f.kb2, []string{comment.ID}))
	f.wantRefs(t, "deletion in another knowledge base", domain.FileRefComment, comment.ID, mine)
	must(t, comments.CommentDelete(f.ctx, f.kb, []string{comment.ID}))
	f.wantRefs(t, "deleted comment", domain.FileRefComment, comment.ID)
}

func TestIntegrationFileAccessSettings(t *testing.T) {
	f := newFileFixture(t)
	mode := func(kb string) domain.FileAccessMode {
		t.Helper()
		modes, err := f.files.GetModes(f.ctx)
		must(t, err)
		if modes.Deleted[kb] {
			t.Errorf("%s reported as deleted", kb)
		}
		return modes.KBs[kb]
	}
	if mode(f.kb) != "" {
		t.Error("the default must be off")
	}
	for _, m := range []domain.FileAccessMode{domain.FileAccessObserve, domain.FileAccessEnforce} {
		must(t, f.files.SetMode(f.ctx, f.kb, m, f.userA))
		if mode(f.kb) != m || mode(f.kb2) != "" {
			t.Errorf("modes %q %q after setting %q", mode(f.kb), mode(f.kb2), m)
		}
	}
	must(t, f.files.SetMode(f.ctx, f.kb, domain.FileAccessOff, f.userB))
	if mode(f.kb) != "" {
		t.Error("off must not be reported as a mode")
	}
	var row domain.FileAccessSetting
	must(t, f.db.Where("kb_id = ?", f.kb).First(&row).Error)
	if row.UpdatedBy != f.userB || row.Mode != domain.FileAccessOff {
		t.Errorf("setting %+v", row)
	}
	missing := uuid.NewString()
	if err := f.files.SetMode(f.ctx, missing, domain.FileAccessEnforce, f.userA); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Errorf("missing knowledge base: %v", err)
	}

	// what an account may do
	f.grant(t, f.kb, f.userA, consts.UserKBPermissionDocManage)
	rights, err := f.files.GetConsoleRights(f.ctx, f.userA, []string{f.kb, f.kb2})
	must(t, err)
	if rights.Admin || !rights.ManagesDocs(f.kb) || rights.ManagesDocs(f.kb2) || rights.ReadsData(f.kb) {
		t.Errorf("rights %+v", rights)
	}
	if rights, err = f.files.GetConsoleRights(f.ctx, uuid.NewString(), []string{f.kb}); err != nil || rights.Admin || rights.ManagesDocs(f.kb) {
		t.Errorf("rights of a deleted account %+v, %v", rights, err)
	}
}

// Deleting a knowledge base that does not enforce removes everything
// recorded for it, and nothing of another one.
func TestIntegrationDeleteKBFiles(t *testing.T) {
	f := newFileFixture(t)
	e := &itEnv{t: t, db: f.db, logger: f.logger, tag: uuid.NewString()[:8], ctx: f.ctx}
	sock, _ := fakeCaddyAdmin(t)
	kbRepo := NewKnowledgeBaseRepository(e.db, &config.Config{CaddyAPI: sock}, e.logger, nil)
	kbID, _, authCtx := e.newKB(t, kbRepo, NewUserRepository(e.db, e.logger), "files")
	shared := f.upload(t, f.kb, f.userA)
	must(t, f.files.RegisterUpload(f.ctx, shared, kbID, domain.FileOwnerContent, ""))
	gone := kbID + "/" + uuid.NewString() + ".png"
	must(t, f.files.RegisterUpload(f.ctx, gone, kbID, domain.FileOwnerUpload, ""))
	must(t, insertFileRefsTx(f.db.DB, fileContent{kbID: kbID, refType: domain.FileRefDraft, refID: uuid.NewString()}, []string{shared, gone}))
	must(t, f.files.SetMode(f.ctx, kbID, domain.FileAccessObserve, ""))
	keep := f.create(t, as(f.userA), f.userA, imgs(shared))

	// more than one statement may delete at a time: one for all of them can
	// take longer than a statement may
	var owners []domain.FileOwner
	var refs []domain.FileRef
	for range 2500 {
		k := domain.FileKeyHash(uuid.NewString())
		owners = append(owners, domain.FileOwner{KeyHash: k, KBID: kbID, Kind: domain.FileOwnerUpload, CreatedAt: time.Now()})
		refs = append(refs, domain.FileRef{KeyHash: k, RefType: domain.FileRefDraft, RefID: uuid.NewString(), KBID: kbID, CreatedAt: time.Now()})
	}
	must(t, f.db.CreateInBatches(owners, 500).Error)
	must(t, f.db.CreateInBatches(refs, 500).Error)
	var most atomic.Int64
	const hook = "it_deleted_file_rows"
	must(t, f.db.Callback().Delete().After("gorm:delete").Register(hook, func(tx *gorm.DB) {
		if strings.HasPrefix(tx.Statement.Table, "file_") && tx.RowsAffected > most.Load() {
			most.Store(tx.RowsAffected)
		}
	}))
	t.Cleanup(func() { _ = f.db.Callback().Delete().Remove(hook) })

	// the rows go in the background; from the start nothing follows from them
	release := make(chan struct{})
	nodeDraftCleanupHook = func() { <-release }
	t.Cleanup(func() { nodeDraftCleanupHook = nil })
	must(t, kbRepo.DeleteKnowledgeBase(authCtx, kbID))
	if n := f.recorded(t, kbID); n < 5000 {
		t.Errorf("the request deleted the rows itself, %d left", n)
	}
	if modes, err := f.files.GetModes(f.ctx); err != nil || modes.KBs[kbID] != "" || modes.Deleted[kbID] {
		t.Errorf("mode of a deleted knowledge base: %+v, %v", modes, err)
	}
	for _, k := range []string{gone, shared} {
		f.wantBelongs(t, "file of the deleted knowledge base", k, kbID, false)
		f.wantClosed(t, "file of the deleted knowledge base", k, false)
	}
	close(release)
	draftSnapshotCleanups.Wait()
	nodeDraftCleanupHook = nil
	if n := most.Load(); n == 0 || n > fileDeleteRows {
		t.Errorf("a statement deleted %d rows", n)
	}
	if n := f.recorded(t, kbID); n != 0 {
		t.Errorf("%d rows left", n)
	}
	f.wantBelongs(t, "file shared with another one", shared, f.kb, true)
	f.wantRefs(t, "document of another one", domain.FileRefDraft, keep, shared)
}

// Deleting documents while one of them is being saved: both work, in the
// order their locks allow (the document first, then its links).
func TestIntegrationNodeDeleteWhileSaving(t *testing.T) {
	f := newFileFixture(t)
	before, after := f.upload(t, f.kb, f.userA), f.upload(t, f.kb, f.userA)
	folder := f.treeFixture.node(t, f.kb, "", domain.NodeTypeFolder)
	var docs []string
	for range 3 {
		doc := f.create(t, as(f.userA), f.userA, imgs(before))
		must(t, f.db.Model(&domain.Node{}).Where("id = ?", doc).Update("parent_id", folder).Error)
		docs = append(docs, doc)
	}
	_, err := f.repo.CreateNodeReleases(f.ctx, f.kb, f.userA, docs)
	must(t, err)

	deleted := make(chan error, 1)
	nodeDraftCheckedHook = func() {
		// the save holds its document: the delete gets as far as it can
		nodeDraftCheckedHook = nil
		go func() {
			_, err := f.repo.Delete(f.ctx, f.kb, []string{folder})
			deleted <- err
		}()
		time.Sleep(time.Second)
	}
	t.Cleanup(func() { nodeDraftCheckedHook = nil })
	content := imgs(after)
	if _, err := f.repo.UpdateNodeDraft(as(f.userA), &domain.NodeDraftWrite{KBID: f.kb, NodeID: docs[1], UserID: f.userA,
		BaseVersion: f.version(t, docs[1]), Content: &content, Source: domain.NodeDraftSourceMCP}); err != nil {
		t.Errorf("save: %v", err)
	}
	if err := <-deleted; err != nil {
		t.Errorf("delete: %v", err)
	}
	var left int64
	must(t, f.db.Model(&domain.FileRef{}).Where("kb_id = ? AND node_id IN ?", f.kb, docs).Count(&left).Error)
	if left != 0 {
		t.Errorf("%d links of deleted documents left", left)
	}
}

// A save holds the document only for as long as its writes take, whatever
// the body contains.
func TestIntegrationSaveLongContent(t *testing.T) {
	f := newFileFixture(t)
	doc := f.create(t, as(f.userA), f.userA, "<p>x</p>")
	key := f.upload(t, f.kb, f.userA)
	long := "/" + strings.Repeat("static-file/", 20_000)
	for i, content := range []string{long, long + imgs(key), "<p>short</p>"} {
		start := time.Now()
		f.update(t, as(f.userA), f.userA, doc, content)
		if took := time.Since(start); took > 4*time.Second {
			t.Errorf("save %d took %v", i, took)
		}
		want := []string{}
		if i == 1 {
			want = append(want, key)
		}
		f.wantRefs(t, fmt.Sprintf("save %d", i), domain.FileRefDraft, doc, want...)
	}
}

// Of a knowledge base that enforced when it was deleted, what tells its
// files apart stays, so that they never open again: also when an older
// image deleted it, which leaves everything it does not know about (after a
// rollback). Its mode must not apply to anybody else's files.
func TestIntegrationFilesOfDeletedEnforcingKB(t *testing.T) {
	f := newFileFixture(t)
	admin := uuid.NewString()
	must(t, f.db.Create(&domain.User{ID: admin, Account: "it-file-" + admin, Password: "x", Role: consts.UserRoleAdmin, CreatedAt: time.Now()}).Error)
	t.Cleanup(func() { f.db.Where("id = ?", admin).Delete(&domain.User{}) })
	sock, _ := fakeCaddyAdmin(t)
	kbRepo := NewKnowledgeBaseRepository(f.db, &config.Config{CaddyAPI: sock}, f.logger, nil)
	for name, remove := range map[string]func(t *testing.T, kb string){
		"this version": func(t *testing.T, kb string) { must(t, kbRepo.DeleteKnowledgeBase(f.ctx, kb)) },
		"older image": func(t *testing.T, kb string) {
			must(t, f.db.Where("id = ?", kb).Delete(&domain.KnowledgeBase{}).Error)
		},
	} {
		for _, mode := range []domain.FileAccessMode{domain.FileAccessEnforce, domain.FileAccessObserve, domain.FileAccessOff} {
			t.Run(name+", "+string(mode), func(t *testing.T) {
				closed := mode == domain.FileAccessEnforce
				kb := newTreeKB(t, f.db)
				t.Cleanup(func() { f.forgetKB(t, kb) })
				loose, shared := f.upload(t, "", f.userA), f.upload(t, f.kb, f.userA)
				under, unknown := f.upload(t, kb, f.userA), unregistered(kb)
				other, nobodys := f.upload(t, f.kb, f.userA), unregistered("")
				must(t, insertFileOwnersTx(f.db.DB, []domain.FileOwner{
					{KeyHash: domain.FileKeyHash(loose), KBID: kb, Kind: domain.FileOwnerContent, CreatedAt: time.Now()},
					{KeyHash: domain.FileKeyHash(shared), KBID: kb, Kind: domain.FileOwnerContent, CreatedAt: time.Now()},
				}))
				must(t, insertFileRefsTx(f.db.DB, fileContent{kbID: kb, refType: domain.FileRefDraft, refID: uuid.NewString()}, []string{under, shared}))
				must(t, f.files.SetMode(f.ctx, kb, mode, f.userA))
				f.wantBelongs(t, "used by it", loose, kb, true)
				f.wantClosed(t, "not deleted yet", loose, false)
				doc := f.create(t, as(f.userA), f.userA, imgs(shared))
				kept := f.recorded(t, f.kb)
				remove(t, kb)

				check := func(when string) {
					t.Helper()
					modes, err := f.files.GetModes(f.ctx)
					must(t, err)
					if m, ok := modes.KBs[kb]; ok || modes.Deleted[kb] != closed {
						t.Errorf("%s: mode %q, deleted while enforcing = %v", when, m, modes.Deleted[kb])
					}
					for _, k := range []string{loose, shared, under, unknown} {
						f.wantBelongs(t, when, k, kb, false)
						f.wantClosed(t, when, k, closed)
					}
					for _, k := range []string{other, nobodys} {
						f.wantClosed(t, when+", another file", k, false)
					}
					f.wantBelongs(t, when+", shared file", shared, f.kb, true)
				}
				check("deleted")
				draftSnapshotCleanups.Wait()
				must(t, f.files.DeleteOrphanFileRows(f.ctx))
				check("cleaned up")
				// the setting and the two uploads and one link of others
				want := int64(0)
				if closed {
					want = 4
				}
				if n := f.recorded(t, kb); n != want {
					t.Errorf("%d rows of the deleted knowledge base left, want %d", n, want)
				}
				var links int64
				must(t, f.db.Model(&domain.FileRef{}).Where("kb_id = ?", kb).Count(&links).Error)
				if links != 0 {
					t.Errorf("%d links of the deleted knowledge base left", links)
				}
				if n := f.recorded(t, f.kb); n != kept || kept < 3 {
					t.Errorf("%d rows of another knowledge base, had %d", n, kept)
				}
				f.wantRefs(t, "document of another one", domain.FileRefDraft, doc, shared)
				f.wantUploadedBy(t, loose, f.userA)

				// a document of another one gives nobody the files: not when it
				// was saved without registration, nor when the uploader adds them
				f.saveOld(t, f.doc(t, f.kb, "old", imgs(under, unknown, loose), "html", f.userA, domain.NodeStatusDraft))
				f.wantBelongs(t, "linked by old content, uploaded to it", unknown, f.kb, !closed)
				f.wantBelongs(t, "linked by old content, uploaded without a knowledge base", loose, f.kb, false)
				f.create(t, as(f.userA), f.userA, imgs(loose))
				f.wantBelongs(t, "linked by its uploader", loose, f.kb, !closed)
				f.create(t, as(admin), admin, imgs(unknown, loose))
				f.wantBelongs(t, "linked by an administrator", unknown, f.kb, true)
				f.wantBelongs(t, "linked by an administrator", loose, f.kb, true)
			})
		}
	}
	// an upload made without a knowledge base is no leftover
	loose := f.upload(t, "", f.userA)
	must(t, deleteKBFileRows(f.db.DB, "", 0))
	f.wantUploadedBy(t, loose, f.userA)
}

// saveOld saves a document again that was saved without registration.
func (f *fileFixture) saveOld(t *testing.T, doc string) {
	t.Helper()
	var n domain.Node
	must(t, f.db.Where("id = ?", doc).First(&n).Error)
	f.update(t, as(f.userB), f.userB, doc, n.Content+"<p>more</p>")
}

func (f *fileFixture) wantClosed(t *testing.T, what, key string, want bool) {
	t.Helper()
	own, err := f.files.GetOwnership(f.ctx, key)
	must(t, err)
	if own.Closed != want {
		t.Errorf("%s: closed = %v, want %v (%+v)", what, own.Closed, want, own)
	}
}

func (f *fileFixture) wantUploadedBy(t *testing.T, key, user string) {
	t.Helper()
	own, err := f.files.GetOwnership(f.ctx, key)
	must(t, err)
	if !own.UploadedBy(domain.ConsoleUploader(user)) {
		t.Errorf("%s: uploaded by %s = false (%+v)", key, user, own)
	}
}

// Several files at once: the same answers as one by one, with a fixed
// number of queries.
func TestIntegrationFileOwnerships(t *testing.T) {
	f := newFileFixture(t)
	keys := []string{f.upload(t, f.kb, f.userA), f.upload(t, "", f.userA), f.upload(t, f.kb2, f.userB), unregistered(f.kb), unregistered("")}
	must(t, insertFileOwnersTx(f.db.DB, []domain.FileOwner{{KeyHash: domain.FileKeyHash(keys[2]), KBID: f.kb, Kind: domain.FileOwnerContent, CreatedAt: time.Now()}}))
	var queries atomic.Int64
	const hook = "it_ownership_queries"
	must(t, f.db.Callback().Query().After("gorm:query").Register(hook, func(*gorm.DB) { queries.Add(1) }))
	t.Cleanup(func() { _ = f.db.Callback().Query().Remove(hook) })
	owned, err := f.files.GetOwnerships(f.ctx, keys)
	must(t, err)
	if n := queries.Load(); n != 3 {
		t.Errorf("%d queries, want 3", n)
	}
	for i, want := range [][]string{{f.kb}, nil, {f.kb, f.kb2}, {f.kb}, nil} {
		got := owned[keys[i]].KBs()
		sort.Strings(got)
		sort.Strings(want)
		one, err := f.files.GetOwnership(f.ctx, keys[i])
		must(t, err)
		if !slices.Equal(got, want) || len(one.KBs()) != len(want) {
			t.Errorf("file %d belongs to %q, alone to %q, want %q", i, got, one.KBs(), want)
		}
	}
	if owned, err := f.files.GetOwnerships(f.ctx, nil); err != nil || len(owned) != 0 {
		t.Errorf("no files: %v, %v", owned, err)
	}
}
