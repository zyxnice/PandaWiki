//go:build integration

package pg

import (
	"context"
	"maps"
	"sort"
	"testing"
	"time"

	"github.com/cloudwego/eino/schema"
	"github.com/google/uuid"
	"github.com/lib/pq"

	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
)

// The reads behind the front-end access check never let a node, group or
// identity of another knowledge base count.
func TestIntegrationShareAccessRepo(t *testing.T) {
	e := newITEnv(t)
	ctx := context.Background()
	db := e.db
	nodes := NewNodeRepository(db, e.logger)
	auths := NewAuthRepo(db, e.logger, e.cache)
	convs := NewConversationRepository(db, e.logger)
	now := time.Now()

	kbA, kbB := uuid.NewString(), uuid.NewString()
	open, partial := consts.NodeAccessPermOpen, consts.NodeAccessPermPartial
	nOpen, nPartial, nB := uuid.NewString(), uuid.NewString(), uuid.NewString()
	t.Cleanup(func() {
		db.Where("kb_id IN ?", []string{kbA, kbB}).Delete(&domain.Node{})
		db.Where("kb_id IN ?", []string{kbA, kbB}).Delete(&domain.Auth{})
		db.Where("kb_id IN ?", []string{kbA, kbB}).Delete(&domain.AuthGroup{})
		db.Where("node_id IN ?", []string{nOpen, nPartial, nB}).Delete(&domain.NodeAuthGroup{})
		db.Where("kb_id IN ?", []string{kbA, kbB}).Delete(&domain.Conversation{})
		db.Where("kb_id IN ?", []string{kbA, kbB}).Delete(&domain.ConversationMessage{})
		db.Exec("DELETE FROM conversation_message_sources WHERE kb_id IN ?", []string{kbA, kbB})
	})
	mkNode := func(kb, id string, p domain.NodePermissions) {
		must(t, db.WithContext(ctx).Create(&domain.Node{ID: id, KBID: kb, Name: "n", Type: domain.NodeTypeDocument,
			Permissions: p, EditTime: now, CreatedAt: now, UpdatedAt: now}).Error)
	}
	mkNode(kbA, nOpen, domain.NodePermissions{Visible: open, Visitable: open, Answerable: open})
	mkNode(kbA, nPartial, domain.NodePermissions{Visible: open, Visitable: partial, Answerable: partial})
	mkNode(kbB, nB, domain.NodePermissions{Visible: partial, Visitable: partial, Answerable: partial})

	// GetNodePermissionsInKB: ids of another knowledge base are absent
	perms := mustRet[map[string]domain.NodePermissions](t)(nodes.GetNodePermissionsInKB(ctx, kbA, []string{nOpen, nPartial, nB, "missing"}))
	if len(perms) != 2 || perms[nPartial].Visitable != partial || perms[nOpen].Answerable != open {
		t.Fatalf("permissions in A: %+v", perms)
	}

	// KBHasRestrictedNodes
	if r := mustRet[bool](t)(nodes.KBHasRestrictedNodes(ctx, kbA)); !r {
		t.Fatal("A has a partial node")
	}
	kbOpen := uuid.NewString()
	nOnlyOpen := uuid.NewString()
	t.Cleanup(func() { db.Where("kb_id = ?", kbOpen).Delete(&domain.Node{}) })
	mkNode(kbOpen, nOnlyOpen, domain.NodePermissions{Visible: open, Visitable: open, Answerable: open})
	if r := mustRet[bool](t)(nodes.KBHasRestrictedNodes(ctx, kbOpen)); r {
		t.Fatal("all-open knowledge base reported restricted")
	}
	// an empty permission value counts as restricted
	must(t, db.Exec("UPDATE nodes SET permissions = NULL WHERE id = ?", nOnlyOpen).Error)
	if r := mustRet[bool](t)(nodes.KBHasRestrictedNodes(ctx, kbOpen)); !r {
		t.Fatal("node without permissions not reported restricted")
	}

	// identities and groups: parent > child(member); B's group also lists
	// the member, but B's groups never count in A
	mkAuth := func(kb string, src consts.SourceType) uint {
		a := &domain.Auth{KBID: kb, UnionID: uuid.NewString(), SourceType: src, LastLoginTime: now, CreatedAt: now, UpdatedAt: now}
		must(t, db.WithContext(ctx).Create(a).Error)
		return a.ID
	}
	member := mkAuth(kbA, consts.SourceTypeGitHub)
	botB := mkAuth(kbB, consts.SourceTypeWidget)
	mkGroup := func(kb string, parent *uint, ids ...int64) uint {
		g := &domain.AuthGroup{Name: "g-" + uuid.NewString(), KbID: kb, ParentID: parent, AuthIDs: pq.Int64Array(ids),
			SourceType: consts.SourceTypeGitHub, CreatedAt: now, UpdatedAt: now}
		must(t, db.WithContext(ctx).Create(g).Error)
		return g.ID
	}
	parent := mkGroup(kbA, nil)
	child := mkGroup(kbA, &parent, int64(member))
	other := mkGroup(kbA, nil)
	groupB := mkGroup(kbB, nil, int64(member), int64(botB))

	got := mustRet[[]uint](t)(auths.GetKBAuthGroupIDsWithParents(ctx, kbA, member))
	sort.Slice(got, func(i, j int) bool { return got[i] < got[j] })
	want := []uint{parent, child}
	sort.Slice(want, func(i, j int) bool { return want[i] < want[j] })
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("groups of member in A: %v, want %v", got, want)
	}
	if got := mustRet[[]uint](t)(auths.GetKBAuthGroupIDsWithParents(ctx, kbB, member)); len(got) != 0 {
		t.Fatalf("A's identity got groups in B: %v", got)
	}
	if got := mustRet[[]uint](t)(auths.GetKBAuthGroupIDsWithParents(ctx, kbA, 0)); len(got) != 0 {
		t.Fatalf("anonymous got groups: %v", got)
	}

	// GetKBBotAuthID: per knowledge base, 0 when there is none
	if id := mustRet[uint](t)(auths.GetKBBotAuthID(ctx, kbB, consts.SourceTypeWidget)); id != botB {
		t.Fatalf("B's widget identity %d, want %d", id, botB)
	}
	if id := mustRet[uint](t)(auths.GetKBBotAuthID(ctx, kbA, consts.SourceTypeWidget)); id != 0 {
		t.Fatalf("A has no widget identity, got %d", id)
	}

	// GetNodeGrantsForGroups: only grants whose node and group are in A
	for _, g := range []domain.NodeAuthGroup{
		{NodeID: nPartial, AuthGroupID: int(parent), Perm: consts.NodePermNameVisitable, CreatedAt: now},
		{NodeID: nPartial, AuthGroupID: int(other), Perm: consts.NodePermNameAnswerable, CreatedAt: now},
		{NodeID: nB, AuthGroupID: int(groupB), Perm: consts.NodePermNameVisitable, CreatedAt: now},
		// a B group linked to an A node (bad data) grants nothing
		{NodeID: nPartial, AuthGroupID: int(groupB), Perm: consts.NodePermNameAnswerable, CreatedAt: now},
	} {
		must(t, db.WithContext(ctx).Create(&g).Error)
	}
	grants := mustRet[map[string]map[consts.NodePermName]bool](t)(nodes.GetNodeGrantsForGroups(ctx, kbA, []uint{parent, child, groupB}))
	if len(grants) != 1 || !grants[nPartial][consts.NodePermNameVisitable] || grants[nPartial][consts.NodePermNameAnswerable] {
		t.Fatalf("grants in A: %+v", grants)
	}
	if g := mustRet[map[string]map[consts.NodePermName]bool](t)(nodes.GetNodeGrantsForGroups(ctx, kbA, nil)); len(g) != 0 {
		t.Fatalf("grants without groups: %+v", g)
	}

	// conversations: app type lookup is per knowledge base; answers record
	// their sources ("" for none); legacy answers have none
	app := &domain.App{ID: uuid.NewString(), KBID: kbA, Name: "web", Type: domain.AppTypeWeb}
	must(t, db.WithContext(ctx).Create(app).Error)
	t.Cleanup(func() { db.Where("id = ?", app.ID).Delete(&domain.App{}) })
	conv := &domain.Conversation{ID: uuid.NewString(), Nonce: uuid.NewString(), KBID: kbA, AppID: app.ID, CreatedAt: now}
	must(t, db.WithContext(ctx).Create(conv).Error)
	c, appType, err := convs.GetConversationWithAppType(ctx, kbA, conv.ID)
	must(t, err)
	if c.ID != conv.ID || appType != domain.AppTypeWeb {
		t.Fatalf("conversation %+v type %d", c, appType)
	}
	if _, _, err := convs.GetConversationWithAppType(ctx, kbB, conv.ID); err == nil {
		t.Fatal("A's conversation found through B")
	}
	answer := func(sources ...*domain.ConversationMessageSource) string {
		m := &domain.ConversationMessage{ID: uuid.NewString(), ConversationID: conv.ID, KBID: kbA, AppID: app.ID, Role: schema.Assistant, Content: "a", CreatedAt: now}
		for _, s := range sources {
			s.MessageID, s.KBID, s.CreatedAt = m.ID, kbA, now
		}
		must(t, convs.CreateAnswerMessage(ctx, m, nil, sources))
		return m.ID
	}
	withSources := answer(&domain.ConversationMessageSource{NodeID: nOpen, TitleShown: true}, &domain.ConversationMessageSource{NodeID: nPartial})
	noSources := answer(&domain.ConversationMessageSource{NodeID: domain.NoSourceNodeID})
	unknown := answer() // nothing recorded: unknown origin
	legacy := uuid.NewString()
	must(t, db.WithContext(ctx).Create(&domain.ConversationMessage{ID: legacy, ConversationID: conv.ID, KBID: kbA, AppID: app.ID, Role: schema.Assistant, Content: "old", CreatedAt: now}).Error)
	sources := mustRet[map[string][]domain.ConversationMessageSource](t)(convs.GetMessageSources(ctx, []string{withSources, noSources, unknown, legacy}))
	got2 := map[string]bool{}
	for _, s := range sources[withSources] {
		got2[s.NodeID] = s.TitleShown
	}
	if len(got2) != 2 || !got2[nOpen] || got2[nPartial] {
		t.Fatalf("sources of answer: %+v", sources[withSources])
	}
	if v, ok := sources[noSources]; !ok || len(v) != 0 {
		t.Fatalf("answer without documents: %v (recorded %t)", v, ok)
	}
	for _, id := range []string{unknown, legacy} {
		if _, ok := sources[id]; ok {
			t.Fatalf("answer of unknown origin has sources: %v", sources[id])
		}
	}
}

// GetPublishedDocs: what the document search may list, by retrieval id.
func TestIntegrationPublishedDocs(t *testing.T) {
	e := newITEnv(t)
	ctx := context.Background()
	repo := NewNodeRepository(e.db, e.logger)
	kb, otherKB := uuid.NewString(), uuid.NewString()
	t.Cleanup(func() {
		for _, m := range []any{&domain.Node{}, &domain.NodeRelease{}, &domain.KBRelease{}, &domain.KBReleaseNodeRelease{}} {
			e.db.Where("kb_id IN ?", []string{kb, otherKB}).Delete(m)
		}
	})
	now := time.Now().Truncate(time.Second)
	open := consts.NodeAccessPermOpen
	release := func(kbID string, at time.Time) string {
		r := &domain.KBRelease{ID: uuid.NewString(), KBID: kbID, CreatedAt: at}
		must(t, e.db.Create(r).Error)
		return r.ID
	}
	node := func(kbID string, typ domain.NodeType) string {
		n := &domain.Node{ID: uuid.NewString(), KBID: kbID, Type: typ, Permissions: domain.NodePermissions{Answerable: open}, CreatedAt: now, UpdatedAt: now, EditTime: now}
		must(t, e.db.Create(n).Error)
		return n.ID
	}
	// version adds a version of a node, in the release unless that is ""
	version := func(kbID, nodeID, docID, releaseID string, typ domain.NodeType, age time.Duration) {
		r := &domain.NodeRelease{ID: uuid.NewString(), KBID: kbID, NodeID: nodeID, DocID: docID, Type: typ, CreatedAt: now.Add(-age), UpdatedAt: now.Add(-age)}
		must(t, e.db.Create(r).Error)
		if releaseID != "" {
			must(t, e.db.Create(&domain.KBReleaseNodeRelease{ID: uuid.NewString(), KBID: kbID, ReleaseID: releaseID, NodeID: nodeID, NodeReleaseID: r.ID, CreatedAt: now}).Error)
		}
	}
	previous, current := release(kb, now.Add(-time.Hour)), release(kb, now)
	doc, folder := domain.NodeTypeDocument, domain.NodeTypeFolder
	want := map[string]string{}

	published := node(kb, doc)
	version(kb, published, "doc-published", previous, doc, time.Hour)
	version(kb, published, "", current, doc, 2*time.Hour)
	want[published] = "doc-published" // the version of the current release is not indexed
	replaced := node(kb, doc)
	version(kb, replaced, "doc-replaced", current, doc, 0)
	version(kb, replaced, "doc-replaced-old", previous, doc, time.Hour)
	want[replaced] = "doc-replaced"
	newer := node(kb, doc) // two later versions, indexed but not released
	version(kb, newer, "", current, doc, 3*time.Hour)
	version(kb, newer, "doc-newer-1", "", doc, 2*time.Hour)
	version(kb, newer, "doc-newer-2", "", doc, time.Hour)
	want[newer] = "doc-newer-2"

	version(kb, node(kb, doc), "", current, doc, 0)                     // not indexed at all
	version(kb, node(kb, doc), "doc-removed", previous, doc, time.Hour) // not in the current release
	version(kb, node(kb, doc), "doc-unreleased", "", doc, 0)
	version(kb, node(kb, folder), "doc-folder", current, folder, 0)
	version(kb, uuid.NewString(), "doc-deleted", current, doc, 0) // the node is gone
	version(otherKB, node(otherKB, doc), "doc-other", release(otherKB, now.Add(time.Hour)), doc, 0)

	got := map[string]string{}
	for _, d := range mustRet[[]PublishedDoc](t)(repo.GetPublishedDocs(ctx, kb)) {
		if got[d.NodeID] != "" || d.Permissions.Answerable != open || d.Permissions.Visitable != "" {
			t.Errorf("%+v", d)
		}
		got[d.NodeID] = d.DocID
	}
	if !maps.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	if docs := mustRet[[]PublishedDoc](t)(repo.GetPublishedDocs(ctx, uuid.NewString())); len(docs) != 0 {
		t.Errorf("a knowledge base without releases: %v", docs)
	}
}
