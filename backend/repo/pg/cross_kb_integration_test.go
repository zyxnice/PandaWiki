//go:build integration

package pg

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
)

// crossKB has two knowledge bases. The caller only has permission on A; the
// middleware checks kb_id, not the node ids in the request, so every repo
// method that takes kb_id plus node ids must leave B's data alone.
type crossKB struct {
	kbA, kbB         string
	nodeA, nodeB     string
	childB           string
	releaseA         *domain.NodeRelease
	releaseB         *domain.NodeRelease
	releaseChildB    *domain.NodeRelease
	nodeBPos, childP float64
}

func newCrossKB(t *testing.T, ctx context.Context, repo *NodeRepository) *crossKB {
	t.Helper()
	db := repo.db
	c := &crossKB{kbA: uuid.NewString(), kbB: uuid.NewString(), nodeA: uuid.NewString(), nodeB: uuid.NewString(), childB: uuid.NewString(), nodeBPos: 100, childP: 200}
	t.Cleanup(func() {
		for _, kb := range []string{c.kbA, c.kbB} {
			db.Where("kb_id = ?", kb).Delete(&domain.NodeRelease{})
			db.Where("kb_id = ?", kb).Delete(&domain.NodeReleaseBackup{})
			db.Where("kb_id = ?", kb).Delete(&domain.Node{})
			db.Where("kb_id = ?", kb).Delete(&domain.Comment{})
			db.Where("id = ?", kb).Delete(&domain.KnowledgeBase{})
		}
		db.Where("node_id IN ?", []string{c.nodeA, c.nodeB, c.childB}).Delete(&domain.NodeAuthGroup{})
	})
	// knowledge base rows: moves lock them
	for _, kb := range []string{c.kbA, c.kbB} {
		must(t, db.WithContext(ctx).Create(&domain.KnowledgeBase{ID: kb, Name: "cross", CreatedAt: time.Now(), UpdatedAt: time.Now()}).Error)
	}
	node := func(kb, id, parent, docID string, pos float64) *domain.Node {
		return &domain.Node{ID: id, KBID: kb, ParentID: parent, Name: "n-" + docID, Type: domain.NodeTypeDocument, DocID: docID,
			Position: pos, Status: domain.NodeStatusPublished, EditTime: time.Now()}
	}
	must(t, db.WithContext(ctx).Create(node(c.kbA, c.nodeA, "", "doc-node-a", 1)).Error)
	must(t, db.WithContext(ctx).Create(node(c.kbB, c.nodeB, "", "doc-node-b", c.nodeBPos)).Error)
	must(t, db.WithContext(ctx).Create(node(c.kbB, c.childB, c.nodeB, "doc-child-b", c.childP)).Error)
	c.releaseA = newRelease(c.kbA, c.nodeA, "doc-rel-a")
	c.releaseB = newRelease(c.kbB, c.nodeB, "doc-rel-b")
	c.releaseChildB = newRelease(c.kbB, c.childB, "doc-rel-child-b")
	for _, r := range []*domain.NodeRelease{c.releaseA, c.releaseB, c.releaseChildB} {
		must(t, db.WithContext(ctx).Create(r).Error)
	}
	return c
}

// assertBUntouched: B's nodes and releases are exactly as created.
func (c *crossKB) assertBUntouched(t *testing.T, repo *NodeRepository) {
	t.Helper()
	var nodes []domain.Node
	must(t, repo.db.Where("kb_id = ?", c.kbB).Order("position").Find(&nodes).Error)
	if len(nodes) != 2 || nodes[0].ID != c.nodeB || nodes[0].Position != c.nodeBPos || nodes[0].ParentID != "" || nodes[0].Status != domain.NodeStatusPublished ||
		nodes[1].ID != c.childB || nodes[1].Position != c.childP || nodes[1].ParentID != c.nodeB || nodes[1].Status != domain.NodeStatusPublished {
		t.Fatalf("knowledge base B's nodes changed: %+v", nodes)
	}
	var releases []string
	must(t, repo.db.Model(&domain.NodeRelease{}).Where("kb_id = ?", c.kbB).Order("doc_id").Pluck("doc_id", &releases).Error)
	if fmt.Sprint(releases) != "[doc-rel-b doc-rel-child-b]" {
		t.Fatalf("knowledge base B's releases changed: %v", releases)
	}
}

func TestIntegrationCrossKBNodeDelete(t *testing.T) {
	db := newIntegrationDB(t)
	ctx := context.Background()
	repo := NewNodeRepository(db, &log.Logger{Logger: slog.Default()})
	c := newCrossKB(t, ctx, repo)

	// a user of A sends kb_id=A with A's node and B's (parent) node
	got, err := repo.Delete(ctx, c.kbA, []string{c.nodeA, c.nodeB})
	must(t, err)
	sort.Strings(got)
	if fmt.Sprint(got) != "[doc-node-a doc-rel-a]" {
		t.Fatalf("returned doc_ids %v; want only knowledge base A's", got)
	}
	c.assertBUntouched(t, repo)
	var backups []string
	must(t, db.Model(&domain.NodeReleaseBackup{}).Where("node_id IN ?", []string{c.nodeA, c.nodeB, c.childB}).Pluck("doc_id", &backups).Error)
	if fmt.Sprint(backups) != "[doc-rel-a]" {
		t.Fatalf("backed up %v; want only A's release", backups)
	}
}

func TestIntegrationCrossKBMoveNodeBetween(t *testing.T) {
	db := newIntegrationDB(t)
	ctx := context.Background()
	repo := NewNodeRepository(db, &log.Logger{Logger: slog.Default()})
	c := newCrossKB(t, ctx, repo)

	// move B's child to the root of A's tree, then B's root under A's node
	if err := repo.MoveNodeBetween(ctx, c.childB, "", "", "", c.kbA); err == nil {
		t.Fatal("moving another knowledge base's node succeeded")
	}
	if err := repo.MoveNodeBetween(ctx, c.nodeB, c.nodeA, "", "", c.kbA); err == nil {
		t.Fatal("moving another knowledge base's node succeeded")
	}
	c.assertBUntouched(t, repo)
	// A's own node still moves
	must(t, repo.MoveNodeBetween(ctx, c.nodeA, "", "", "", c.kbA))
}

func TestIntegrationCrossKBNodeGroupsAndNames(t *testing.T) {
	db := newIntegrationDB(t)
	ctx := context.Background()
	repo := NewNodeRepository(db, &log.Logger{Logger: slog.Default()})
	c := newCrossKB(t, ctx, repo)
	groupA := &domain.AuthGroup{Name: "ga-" + c.kbA, KbID: c.kbA, CreatedAt: time.Now(), UpdatedAt: time.Now()}
	groupB := &domain.AuthGroup{Name: "gb-" + c.kbB, KbID: c.kbB, CreatedAt: time.Now(), UpdatedAt: time.Now()}
	must(t, db.WithContext(ctx).Create(groupA).Error)
	must(t, db.WithContext(ctx).Create(groupB).Error)
	t.Cleanup(func() {
		db.Where("id IN ?", []uint{groupA.ID, groupB.ID}).Delete(&domain.AuthGroup{})
		db.Where("node_id IN ?", []string{c.nodeA, c.nodeB}).Delete(&domain.NodeAuthGroup{})
	})
	gA, gB := int(groupA.ID), int(groupB.ID)
	must(t, db.WithContext(ctx).Create(&domain.NodeAuthGroup{NodeID: c.nodeB, AuthGroupID: gB, Perm: consts.NodePermNameVisitable}).Error)

	// permission groups: B's node keeps its group, gets none of A's
	must(t, repo.UpdateNodeGroupByKbIDAndNodeIds(ctx, c.kbA, []string{c.nodeA, c.nodeB}, []int{gA}, consts.NodePermNameVisitable))
	var groups []domain.NodeAuthGroup
	must(t, db.Where("node_id IN ?", []string{c.nodeA, c.nodeB}).Order("node_id").Find(&groups).Error)
	byNode := map[string]int{}
	for _, g := range groups {
		byNode[g.NodeID] = g.AuthGroupID
	}
	if len(groups) != 2 || byNode[c.nodeB] != gB || byNode[c.nodeA] != gA {
		t.Fatalf("node groups after editing A: %+v", groups)
	}
	// clearing A's groups does not clear B's either
	must(t, repo.UpdateNodeGroupByKbIDAndNodeIds(ctx, c.kbA, []string{c.nodeB}, nil, consts.NodePermNameVisitable))
	var n int64
	must(t, db.Model(&domain.NodeAuthGroup{}).Where("node_id = ?", c.nodeB).Count(&n).Error)
	if n != 1 {
		t.Fatalf("B's node has %d groups left, want 1", n)
	}

	// B's group cannot be given to A's node (write), and a row linking them
	// written before the check grants nothing (reads)
	if err := repo.UpdateNodeGroupByKbIDAndNodeIds(ctx, c.kbA, []string{c.nodeA}, []int{gA, gB}, consts.NodePermNameVisitable); !errors.Is(err, domain.ErrInvalidAuthGroup) {
		t.Fatalf("giving B's group to A's node: %v, want ErrInvalidAuthGroup", err)
	}
	if err := repo.ValidateAuthGroups(ctx, c.kbA, []int{gA, 0}); err != nil {
		t.Fatalf("A's group refused: %v", err)
	}
	if err := repo.ValidateAuthGroups(ctx, c.kbA, []int{gB}); !errors.Is(err, domain.ErrInvalidAuthGroup) {
		t.Fatalf("B's group accepted for A: %v", err)
	}
	if byNode := func() map[string]int {
		var g []domain.NodeAuthGroup
		must(t, db.Where("node_id = ?", c.nodeA).Find(&g).Error)
		m := map[string]int{}
		for _, x := range g {
			m[x.NodeID] = x.AuthGroupID
		}
		return m
	}(); byNode[c.nodeA] != gA {
		t.Fatalf("refused edit changed A's groups: %v", byNode)
	}
	must(t, db.WithContext(ctx).Create(&domain.NodeAuthGroup{NodeID: c.nodeA, AuthGroupID: gB, Perm: consts.NodePermNameVisitable}).Error)
	visitable, err := repo.GetNodeGroupsByGroupIdsPerm(ctx, []uint{groupB.ID}, consts.NodePermNameVisitable)
	must(t, err)
	for _, g := range visitable {
		if g.NodeID == c.nodeA {
			t.Fatal("B's group grants A's node")
		}
	}
	details, err := repo.GetNodeGroupByNodeId(ctx, c.nodeA)
	must(t, err)
	if len(details) != 1 || details[0].AuthGroupId != gA {
		t.Fatalf("groups shown for A's node: %+v", details)
	}

	// node names (page-view records carry unchecked node ids)
	names, err := repo.GetNodeNameByNodeIDs(ctx, c.kbA, []string{c.nodeA, c.nodeB})
	must(t, err)
	if len(names) != 1 || names[c.nodeA] == "" {
		t.Fatalf("names for A: %v", names)
	}

	// share comments: a comment of B's node is not listed under A
	comments := NewCommentRepository(db, &log.Logger{Logger: slog.Default()})
	must(t, comments.CreateComment(ctx, &domain.Comment{ID: uuid.NewString(), KbID: c.kbB, NodeID: c.nodeB, Content: "B", Status: domain.CommentStatusAccepted, CreatedAt: time.Now()}))
	list, total, err := comments.GetCommentList(ctx, c.kbA, c.nodeB)
	must(t, err)
	if total != 0 || len(list) != 0 {
		t.Fatalf("A lists %d comments of B's node", total)
	}
	if _, total, err := comments.GetCommentList(ctx, c.kbB, c.nodeB); err != nil || total != 1 {
		t.Fatalf("B lists %d comments (%v)", total, err)
	}
}

// Releases of one node with exactly the same updated_at: every "latest
// release" query picks the one with the largest id, on both databases.
func TestIntegrationLatestReleaseTieLargestID(t *testing.T) {
	db := newIntegrationDB(t)
	ctx := context.Background()
	repo := NewNodeRepository(db, &log.Logger{Logger: slog.Default()})
	// not NewKnowledgeBaseRepository: it would sync every knowledge base to Caddy
	kbRepo := &KnowledgeBaseRepository{db: db, logger: &log.Logger{Logger: slog.Default()}}
	kbID, nodeID := uuid.NewString(), uuid.NewString()
	t.Cleanup(func() {
		db.Where("kb_id = ?", kbID).Delete(&domain.NodeRelease{})
		db.Where("kb_id = ?", kbID).Delete(&domain.Node{})
		db.Where("kb_id = ?", kbID).Delete(&domain.KBRelease{})
		db.Where("kb_id = ?", kbID).Delete(&domain.KBReleaseNodeRelease{})
	})
	must(t, db.WithContext(ctx).Create(&domain.Node{ID: nodeID, KBID: kbID, Name: "n", Type: domain.NodeTypeDocument, EditTime: time.Now()}).Error)
	at := time.Now().UTC().Truncate(time.Microsecond)
	ids := []string{uuid.NewString(), uuid.NewString(), uuid.NewString()}
	sort.Strings(ids)
	// insert the largest id last and the smallest not first, so neither
	// insertion order nor the smallest id can pass for the rule
	for _, id := range []string{ids[1], ids[0], ids[2]} {
		r := newRelease(kbID, nodeID, "doc-"+id)
		r.ID, r.CreatedAt, r.UpdatedAt = id, at, at
		must(t, db.WithContext(ctx).Create(r).Error)
	}
	want := ids[2]

	latest, err := repo.GetLatestNodeReleaseByNodeIDs(ctx, kbID, []string{nodeID})
	must(t, err)
	if len(latest) != 1 || latest[0].ID != want {
		t.Fatalf("GetLatestNodeReleaseByNodeIDs picked %+v, want %s", latest, want)
	}
	if ok, err := repo.IsLatestNodeRelease(ctx, nodeID, want); err != nil || !ok {
		t.Fatalf("IsLatestNodeRelease(largest id) = %v, %v", ok, err)
	}
	one, err := repo.GetLatestNodeReleaseByNodeID(ctx, nodeID)
	must(t, err)
	if one.ID != want {
		t.Fatalf("GetLatestNodeReleaseByNodeID picked %s, want %s", one.ID, want)
	}
	withPublisher, err := repo.GetLatestNodeReleaseWithPublishAccount(ctx, nodeID)
	must(t, err)
	if withPublisher.ID != want {
		t.Fatalf("GetLatestNodeReleaseWithPublishAccount picked %s, want %s", withPublisher.ID, want)
	}
	var traversed []string
	must(t, repo.TraverseNodesByCursor(ctx, func(nr *domain.NodeRelease) error {
		if nr.NodeID == nodeID {
			traversed = append(traversed, nr.ID)
		}
		return nil
	}))
	if fmt.Sprint(traversed) != "["+want+"]" {
		t.Fatalf("TraverseNodesByCursor picked %v, want %s", traversed, want)
	}
	rel := &domain.KBRelease{ID: uuid.NewString(), KBID: kbID, Tag: "v1"}
	must(t, kbRepo.CreateKBRelease(ctx, rel))
	var inRelease []string
	must(t, db.Model(&domain.KBReleaseNodeRelease{}).Where("release_id = ?", rel.ID).Pluck("node_release_id", &inRelease).Error)
	if fmt.Sprint(inRelease) != "["+want+"]" {
		t.Fatalf("CreateKBRelease picked %v, want %s", inRelease, want)
	}
}

// PUT /api/v1/app: an app is found and updated only within its knowledge
// base; saving unchanged values matches the row (RowsAffected counts
// matched rows on MySQL too: clientFoundRows).
func TestIntegrationCrossKBApp(t *testing.T) {
	db := newIntegrationDB(t)
	ctx := context.Background()
	apps := NewAppRepository(db, &log.Logger{Logger: slog.Default()})
	kbA, kbB := uuid.NewString(), uuid.NewString()
	t.Cleanup(func() { db.Where("kb_id IN ?", []string{kbA, kbB}).Delete(&domain.App{}) })
	appA := &domain.App{ID: uuid.NewString(), KBID: kbA, Name: "a", Type: domain.AppTypeWeb}
	appB := &domain.App{ID: uuid.NewString(), KBID: kbB, Name: "b", Type: domain.AppTypeWeb}
	must(t, db.Create(appA).Error)
	must(t, db.Create(appB).Error)

	if _, err := apps.GetAppDetailByKBID(ctx, appB.ID, kbA); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("B's app found under A: %v", err)
	}
	if got, err := apps.GetAppDetailByKBID(ctx, appA.ID, kbA); err != nil || got.ID != appA.ID {
		t.Fatalf("own app: %v %v", got, err)
	}
	name := "x"
	if err := apps.UpdateApp(ctx, appB.ID, kbA, &domain.UpdateAppReq{Name: &name}); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("update of B's app under A: %v", err)
	}
	settings := &domain.AppSettings{Title: "t"}
	for i := 0; i < 2; i++ {
		if err := apps.UpdateApp(ctx, appA.ID, kbA, &domain.UpdateAppReq{Name: &name, Settings: settings}); err != nil {
			t.Fatalf("save %d of unchanged values: %v", i+1, err)
		}
	}
	var b domain.App
	must(t, db.Where("id = ?", appB.ID).First(&b).Error)
	if b.Name != "b" {
		t.Fatalf("B's app renamed to %q", b.Name)
	}
}
