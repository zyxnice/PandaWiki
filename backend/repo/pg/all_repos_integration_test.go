//go:build integration

// Every exported repo/pg method runs here against a real database, so the
// same assertions prove PostgreSQL and MySQL behave alike:
//
//	PW_IT_PG_DSN=...    go test -tags integration ./repo/pg -run Integration
//	PW_IT_MYSQL_DSN=... go test -tags integration ./repo/pg -run Integration
//
// TestIntegrationRepoMethodCoverage fails when a new repo method is not
// called by any integration test.
package pg

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/cloudwego/eino/schema"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"gorm.io/gorm"

	kbv1 "github.com/chaitin/panda-wiki/api/kb/v1"
	navv1 "github.com/chaitin/panda-wiki/api/nav/v1"
	nodev1 "github.com/chaitin/panda-wiki/api/node/v1"
	statv1 "github.com/chaitin/panda-wiki/api/stat/v1"
	userv1 "github.com/chaitin/panda-wiki/api/user/v1"
	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/store/cache"
	"github.com/chaitin/panda-wiki/store/pg"
	"github.com/chaitin/panda-wiki/utils"
)

type itEnv struct {
	t      *testing.T
	db     *pg.DB
	logger *log.Logger
	cache  *cache.Cache
	tag    string
	ctx    context.Context
}

func newITEnv(t *testing.T) *itEnv {
	t.Helper()
	db := newIntegrationDB(t)
	mr := miniredis.RunT(t)
	c, err := cache.NewCache(&config.Config{Redis: config.RedisConfig{Addr: mr.Addr()}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return &itEnv{
		t:      t,
		db:     db,
		logger: &log.Logger{Logger: slog.Default()},
		cache:  c,
		tag:    strings.ReplaceAll(uuid.NewString(), "-", "")[:10],
		ctx:    context.Background(),
	}
}

func (e *itEnv) id(name string) string { return "it-" + e.tag + "-" + name }

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func mustRet[T any](t *testing.T) func(v T, err error) T {
	return func(v T, err error) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

func ptr[T any](v T) *T { return &v }

// newKB creates an admin user and a knowledge base for the test.
func (e *itEnv) newKB(t *testing.T, kbRepo *KnowledgeBaseRepository, users *UserRepository, name string) (kbID, adminID string, authCtx context.Context) {
	t.Helper()
	admin := &domain.User{ID: uuid.NewString(), Account: e.id(name + "-admin"), Password: "Passw0rd!", Role: consts.UserRoleAdmin}
	must(t, users.CreateUser(e.ctx, admin, consts.LicenseEditionEnterprise))
	authCtx = context.WithValue(e.ctx, domain.CtxAuthInfoKey, &domain.CtxAuthInfo{UserId: admin.ID})
	kb := &domain.KnowledgeBase{
		ID:   uuid.NewString(),
		Name: e.id(name),
		AccessSettings: domain.AccessSettings{
			Ports:   []int{80},
			Hosts:   []string{e.id(name) + ".example.com"},
			BaseURL: "https://" + e.id(name) + ".example.com",
		},
	}
	must(t, kbRepo.CreateKnowledgeBase(authCtx, 1<<20, kb))
	return kb.ID, admin.ID, authCtx
}

func TestIntegrationAllRepos(t *testing.T) {
	e := newITEnv(t)
	ctx := e.ctx
	sock, _ := fakeCaddyAdmin(t)

	users := NewUserRepository(e.db, e.logger)
	kbRepo := NewKnowledgeBaseRepository(e.db, &config.Config{CaddyAPI: sock}, e.logger, nil)
	nodes := NewNodeRepository(e.db, e.logger)
	navs := NewNavRepository(e.db, e.logger)
	apps := NewAppRepository(e.db, e.logger)
	auths := NewAuthRepo(e.db, e.logger, e.cache)
	comments := NewCommentRepository(e.db, e.logger)
	convs := NewConversationRepository(e.db, e.logger)
	models := NewModelRepository(e.db, e.logger)
	stats := NewStatRepository(e.db, e.cache)
	settings := NewSystemSettingRepo(e.db, e.logger)
	prompts := NewPromptRepo(e.db, e.logger)
	blockWords := NewBlockWordRepo(e.db, e.logger)
	tokens := NewAPITokenRepo(e.db, e.logger, e.cache)
	mcp := NewMCPRepository(e.db, e.logger)
	wechat := NewWechatRepository(e.db, e.logger)
	access := NewUserAccessRepository(e.db, e.logger)

	kbID, adminID, authCtx := e.newKB(t, kbRepo, users, "main")

	t.Run("users", func(t *testing.T) {
		u := &domain.User{ID: uuid.NewString(), Account: e.id("Editor"), Password: "Passw0rd!", Role: consts.UserRoleUser}
		must(t, users.CreateUser(ctx, u, consts.LicenseEditionEnterprise))
		// accounts are case-sensitive and unique, like PostgreSQL text
		lower := &domain.User{ID: uuid.NewString(), Account: strings.ToLower(e.id("Editor")), Password: "Passw0rd!", Role: consts.UserRoleUser}
		must(t, users.CreateUser(ctx, lower, consts.LicenseEditionEnterprise))
		dup := &domain.User{ID: uuid.NewString(), Account: e.id("Editor"), Password: "x", Role: consts.UserRoleUser}
		if err := users.CreateUser(ctx, dup, consts.LicenseEditionEnterprise); !errors.Is(err, gorm.ErrDuplicatedKey) {
			t.Fatalf("duplicate account: %v", err)
		}
		if _, err := users.VerifyUser(ctx, e.id("Editor"), "Passw0rd!"); err != nil {
			t.Fatal(err)
		}
		if _, err := users.VerifyUser(ctx, strings.ToUpper(e.id("Editor")), "Passw0rd!"); err == nil {
			t.Fatal("account match must be case-sensitive")
		}
		got := mustRet[*domain.User](t)(users.GetUser(ctx, u.ID))
		if got.Account != u.Account || !got.LastAccess.IsZero() {
			t.Fatalf("get user: %+v", got)
		}
		list := mustRet[[]userv1.UserListItemResp](t)(users.ListUsers(ctx))
		if len(list) < 2 {
			t.Fatalf("list users: %d", len(list))
		}
		m := mustRet[map[string]string](t)(users.GetUsersAccountMap(ctx))
		if m[u.ID] != u.Account {
			t.Fatalf("account map: %v", m[u.ID])
		}
		must(t, users.UpdateUserPassword(ctx, u.ID, "N3wPassw0rd!"))
		if _, err := users.VerifyUser(ctx, u.Account, "N3wPassw0rd!"); err != nil {
			t.Fatal(err)
		}
		def := &domain.User{ID: uuid.NewString(), Account: e.id("default"), Password: "a", Role: consts.UserRoleAdmin}
		must(t, users.UpsertDefaultUser(ctx, def))
		must(t, users.UpsertDefaultUser(ctx, &domain.User{ID: uuid.NewString(), Account: e.id("default"), Password: "b", Role: consts.UserRoleAdmin}))

		// access time sync and permission checks
		access.UpdateAccessTime(u.ID)
		if _, ok := access.GetAccessTime(u.ID); !ok {
			t.Fatal("access time not stored")
		}
		if ok := mustRet[bool](t)(access.ValidateRole(adminID, consts.UserRoleAdmin)); !ok {
			t.Fatal("admin role")
		}
		if ok := mustRet[bool](t)(access.ValidateRole(u.ID, consts.UserRoleAdmin)); ok {
			t.Fatal("user is not admin")
		}
		must(t, kbRepo.CreateKBUser(ctx, &domain.KBUsers{KBId: kbID, UserId: u.ID, Perm: consts.UserKBPermissionDocManage}))
		if err := kbRepo.CreateKBUser(ctx, &domain.KBUsers{KBId: kbID, UserId: u.ID, Perm: consts.UserKBPermissionDocManage}); !errors.Is(err, gorm.ErrDuplicatedKey) {
			t.Fatalf("duplicate kb user: %v", err)
		}
		if ok := mustRet[bool](t)(access.ValidateKBPerm(kbID, u.ID, consts.UserKBPermissionDocManage)); !ok {
			t.Fatal("kb perm")
		}
		must(t, kbRepo.UpdateKBUserPerm(ctx, kbID, u.ID, consts.UserKBPermissionDataOperate))
		kbu := mustRet[*domain.KBUsers](t)(kbRepo.GetKBUser(ctx, kbID, u.ID))
		if kbu.Perm != consts.UserKBPermissionDataOperate {
			t.Fatalf("kb user perm: %s", kbu.Perm)
		}
		userCtx := context.WithValue(ctx, domain.CtxAuthInfoKey, &domain.CtxAuthInfo{UserId: u.ID})
		if p := mustRet[consts.UserKBPermission](t)(kbRepo.GetKBPermByUserId(userCtx, kbID)); p != consts.UserKBPermissionDataOperate {
			t.Fatalf("perm by user: %s", p)
		}
		userKBs := mustRet[[]*domain.KnowledgeBaseListItem](t)(kbRepo.GetKnowledgeBaseListByUserId(userCtx))
		if len(userKBs) != 1 || userKBs[0].ID != kbID {
			t.Fatalf("kbs of user: %+v", userKBs)
		}
		kbUsers := mustRet[[]kbv1.KBUserListItemResp](t)(kbRepo.GetKBUserlist(ctx, kbID))
		if len(kbUsers) < 2 {
			t.Fatalf("kb user list: %+v", kbUsers)
		}
		must(t, kbRepo.DeleteKBUser(ctx, kbID, u.ID))
		must(t, users.DeleteUser(ctx, lower.ID))
		if _, err := users.GetUser(ctx, lower.ID); err == nil {
			t.Fatal("user not deleted")
		}
	})

	t.Run("knowledge base", func(t *testing.T) {
		all := mustRet[[]*domain.KnowledgeBaseListItem](t)(kbRepo.GetKnowledgeBaseList(ctx))
		ids := mustRet[[]string](t)(kbRepo.GetKnowledgeBaseIds(ctx))
		if len(all) == 0 || len(ids) != len(all) {
			t.Fatalf("kb list %d ids %d", len(all), len(ids))
		}
		adminKBs := mustRet[[]*domain.KnowledgeBaseListItem](t)(kbRepo.GetKnowledgeBaseListByUserId(authCtx))
		if len(adminKBs) != len(all) {
			t.Fatalf("admin sees %d of %d", len(adminKBs), len(all))
		}
		must(t, kbRepo.UpdateDatasetID(ctx, kbID, "ds-"+e.tag))
		changed := mustRet[bool](t)(kbRepo.UpdateKnowledgeBase(ctx, &domain.UpdateKnowledgeBaseReq{
			ID:   kbID,
			Name: ptr("知识库 " + e.tag),
			AccessSettings: &domain.AccessSettings{
				Ports: []int{80}, Hosts: []string{e.id("main") + ".example.com"},
				BaseURL: "https://" + e.id("main") + ".example.com", SimpleAuth: domain.SimpleAuth{Enabled: true, Password: "pw"},
			},
		}))
		if !changed {
			t.Fatal("access settings change not detected")
		}
		kb := mustRet[*domain.KnowledgeBase](t)(kbRepo.GetKnowledgeBaseByID(ctx, kbID))
		if kb.DatasetID != "ds-"+e.tag || kb.Name != "知识库 "+e.tag || !kb.AccessSettings.SimpleAuth.Enabled {
			t.Fatalf("kb: %+v", kb)
		}
		must(t, kbRepo.SyncKBAccessSettingsToCaddy(ctx, all))
		if p := mustRet[consts.UserKBPermission](t)(kbRepo.GetKBPermByUserId(authCtx, kbID)); p != consts.UserKBPermissionFullControl {
			t.Fatalf("admin perm: %s", p)
		}
	})

	var docA, folder, docB, navID string
	t.Run("navs and nodes", func(t *testing.T) {
		nav := &domain.Nav{ID: uuid.NewString(), Name: "主导航", KbID: kbID}
		must(t, navs.Create(ctx, nav, nil))
		nav2 := &domain.Nav{ID: uuid.NewString(), Name: "第二", KbID: kbID}
		must(t, navs.Create(ctx, nav2, ptr(10.0)))
		navID = nav.ID
		must(t, navs.Update(ctx, kbID, nav2.ID, "第二导航"))
		must(t, navs.Move(ctx, kbID, nav2.ID, "", nav.ID))
		list := mustRet[[]navv1.NavListResp](t)(navs.GetList(ctx, kbID))
		if len(list) != 2 || list[0].ID != nav2.ID {
			t.Fatalf("nav order after move: %+v", list)
		}
		if n := mustRet[*domain.Nav](t)(navs.GetById(ctx, nav.ID)); n.Name != "主导航" {
			t.Fatalf("nav: %+v", n)
		}
		if l := mustRet[[]navv1.NavListResp](t)(navs.GetListByIds(ctx, kbID, []string{nav.ID})); len(l) != 1 {
			t.Fatalf("navs by ids: %+v", l)
		}

		create := func(name string, typ domain.NodeType, parent string, pos *float64) string {
			id := mustRet[string](t)(nodes.Create(ctx, &domain.CreateNodeReq{
				KBID: kbID, NavId: navID, ParentID: parent, Type: typ, Name: name,
				Content: "内容 " + name + " " + strings.Repeat("长文本", 20000), Emoji: "📄",
				Summary: ptr("摘要"), ContentType: ptr("md"), MaxNode: 1 << 20, Position: pos,
			}, adminID))
			return id
		}
		folder = create("目录", domain.NodeTypeFolder, "", nil)
		docA = create("文档A", domain.NodeTypeDocument, folder, nil)
		docB = create("文档B", domain.NodeTypeDocument, folder, ptr(1.0))
		root := create("Root Doc", domain.NodeTypeDocument, "", nil)

		got := mustRet[[]*domain.NodeListItemResp](t)(nodes.GetList(ctx, &domain.GetNodeListReq{KBID: kbID, Search: "文档"}))
		if len(got) != 2 || got[0].Emoji != "📄" || got[0].Summary != "摘要" || got[0].ContentType != "md" {
			t.Fatalf("node list search: %+v", got)
		}
		// LIKE is case-sensitive in both databases
		if got := mustRet[[]*domain.NodeListItemResp](t)(nodes.GetList(ctx, &domain.GetNodeListReq{KBID: kbID, Search: "root doc"})); len(got) != 0 {
			t.Fatalf("case-insensitive LIKE: %d", len(got))
		}
		if got := mustRet[[]*domain.NodeListItemResp](t)(nodes.GetList(ctx, &domain.GetNodeListReq{KBID: kbID, NavId: navID})); len(got) != 4 {
			t.Fatalf("by nav: %d", len(got))
		}

		mustRet[*domain.NodeDraftWriteResult](t)(nodes.UpdateNodeContent(ctx, &domain.UpdateNodeReq{
			ID: docA, KBID: kbID, Name: ptr("文档A'"), Emoji: ptr("🚀"), Summary: ptr("新摘要"), Content: ptr("新的内容"),
		}, adminID))
		detail := mustRet[*nodev1.NodeDetailResp](t)(nodes.GetByID(ctx, docA, kbID))
		if detail.Name != "文档A'" || detail.Meta.Emoji != "🚀" || detail.Meta.Summary != "新摘要" || detail.Meta.ContentType != "md" {
			t.Fatalf("after update: %+v", detail)
		}
		n := mustRet[*domain.Node](t)(nodes.GetNodeByID(ctx, docA))
		if n.Content != "新的内容" || n.Status != domain.NodeStatusUnreleased {
			t.Fatalf("node: %+v", n)
		}
		if m := mustRet[map[string]*domain.Node](t)(nodes.GetNodesByIDs(ctx, []string{docA, docB})); len(m) != 2 {
			t.Fatalf("nodes by ids: %d", len(m))
		}
		if m := mustRet[map[string]string](t)(nodes.GetNodeNameByNodeIDs(ctx, kbID, []string{docA})); m[docA] != "文档A'" {
			t.Fatalf("names: %v", m)
		}
		must(t, nodes.UpdateNodeSummary(ctx, kbID, docB, "AI 摘要", "ck", "rq"))
		n = mustRet[*domain.Node](t)(nodes.GetNodeByID(ctx, docB))
		if n.Meta.Summary != "AI 摘要" || n.Meta.LastSummaryContentKey != "ck" || n.Meta.LastSummaryRequestID != "rq" || n.Meta.Emoji != "📄" {
			t.Fatalf("summary meta: %+v", n.Meta)
		}
		must(t, nodes.UpdateNodeStatus(ctx, kbID, root, domain.NodeStatusDraft))
		must(t, nodes.UpdateNodeByKbID(ctx, root, kbID, map[string]any{"name": "Root Doc 2"}))
		must(t, nodes.UpdateNodesByKbID(ctx, []string{root}, kbID, map[string]any{"visibility": 2}))
		must(t, nodes.Update(ctx, root, map[string]any{"editor_id": adminID}))
		must(t, nodes.UpdateNodeDocID(ctx, root, "doc-root-"+e.tag))
		must(t, nodes.MoveNodeBetween(ctx, docB, folder, docA, "", kbID))
		must(t, aclErr(nodes.BatchMove(ctx, &domain.BatchMoveReq{IDs: []string{root}, KBID: kbID, ParentID: folder})))
		must(t, aclErr(nodes.BatchMove(ctx, &domain.BatchMoveReq{IDs: []string{root}, KBID: kbID, ParentID: ""})))
		must(t, aclErr(nodes.MoveNodeNav(ctx, kbID, nav2.ID, []string{root}, "")))
		if c := mustRet[int64](t)(nodes.CountNodeByNavId(ctx, kbID, nav2.ID)); c != 1 {
			t.Fatalf("count by nav: %d", c)
		}
		if ids := mustRet[[]string](t)(nodes.GetNodeIDsByNavId(ctx, kbID, nav2.ID)); len(ids) != 1 || ids[0] != root {
			t.Fatalf("ids by nav: %v", ids)
		}
		if c := mustRet[int](t)(nodes.GetNodeCount(ctx)); c < 4 {
			t.Fatalf("node count %d", c)
		}
		for _, status := range []string{"", "released", "unreleased", "unstudied"} {
			if _, err := nodes.GetNodeListByStatus(ctx, kbID, status, "文档"); err != nil {
				t.Fatalf("list by status %q: %v", status, err)
			}
		}
		st := mustRet[*nodev1.NodeStatsResp](t)(nodes.GetNodeStats(ctx, kbID))
		if st == nil {
			t.Fatal("node stats")
		}
		must(t, navs.Delete(ctx, kbID, nav2.ID))
		mustNoRows[*domain.Nav](t)(navs.GetById(ctx, nav2.ID))
		// position reorder: many inserts at the same spot force reorderPositions
		for i := 0; i < 3; i++ {
			create("挤", domain.NodeTypeDocument, folder, ptr(domain.MaxPosition))
		}
	})

	var releaseID string
	t.Run("publish", func(t *testing.T) {
		relIDs := mustRet[[]string](t)(nodes.CreateNodeReleases(ctx, kbID, adminID, []string{folder, docA, docB}))
		if len(relIDs) != 3 {
			t.Fatalf("node releases: %d", len(relIDs))
		}
		// CreateNodeReleases returns IDs in the row order of an unordered
		// "id IN ?" query, which differs between databases and runs (PG's
		// physical order changes after updates), so map them by node.
		relByNode := map[string]string{}
		for _, id := range relIDs {
			relByNode[mustRet[*domain.NodeRelease](t)(nodes.GetNodeReleaseByID(ctx, id)).NodeID] = id
		}
		if len(relByNode) != 3 || relByNode[folder] == "" || relByNode[docA] == "" || relByNode[docB] == "" {
			t.Fatalf("releases by node: %v", relByNode)
		}
		time.Sleep(5 * time.Millisecond)
		relIDs2 := mustRet[[]string](t)(nodes.CreateNodeReleases(ctx, kbID, adminID, []string{docA}))
		latest := mustRet[*domain.NodeRelease](t)(nodes.GetLatestNodeReleaseByNodeID(ctx, docA))
		if latest.ID != relIDs2[0] {
			t.Fatalf("latest release %s want %s", latest.ID, relIDs2[0])
		}
		got := mustRet[[]*domain.NodeRelease](t)(nodes.GetLatestNodeReleaseByNodeIDs(ctx, kbID, []string{docA, docB, folder}))
		if len(got) != 3 {
			t.Fatalf("latest per node: %d", len(got))
		}
		for _, nr := range got {
			if nr.NodeID == docA && nr.ID != relIDs2[0] {
				t.Fatalf("DISTINCT ON picked %s", nr.ID)
			}
		}
		if ok := mustRet[bool](t)(nodes.IsLatestNodeRelease(ctx, docA, relIDs2[0])); !ok {
			t.Fatal("is latest")
		}
		if ok := mustRet[bool](t)(nodes.NodeReleaseExists(ctx, relIDs2[0])); !ok {
			t.Fatal("release exists")
		}
		if ok := mustRet[bool](t)(nodes.NodeReleaseExists(ctx, "no-such-release")); ok {
			t.Fatal("missing release exists")
		}
		// newest release per document (folders excluded), paged by node_id
		var pages [][]*domain.NodeRelease
		for after := ""; ; {
			page, next, err := nodes.ListLatestDocumentReleases(ctx, kbID, after, 1)
			must(t, err)
			if len(page) > 0 {
				pages = append(pages, page)
			}
			if next == "" {
				break
			}
			after = next
		}
		latestByNode := map[string]string{}
		for _, p := range pages {
			if len(p) != 1 {
				t.Fatalf("page size %d", len(p))
			}
			latestByNode[p[0].NodeID] = p[0].ID
		}
		if len(pages) != 2 || latestByNode[docA] != relIDs2[0] || latestByNode[docB] != relByNode[docB] {
			t.Fatalf("latest document releases: %v", latestByNode)
		}
		must(t, nodes.UpdateNodeReleaseDocID(ctx, relIDs2[0], "doc-a2-"+e.tag))
		must(t, nodes.UpdateNodeReleaseDocID(ctx, relByNode[folder], "doc-f-"+e.tag))
		must(t, nodes.UpdateNodeReleaseDocID(ctx, relByNode[docA], "doc-"+e.tag+"-a"))
		must(t, nodes.UpdateNodeReleaseDocID(ctx, relByNode[docB], "doc-"+e.tag+"-b"))
		must(t, nodes.UpdateNodeReleaseVectorState(ctx, relIDs2[0], "vk", "vr"))
		nr := mustRet[*domain.NodeRelease](t)(nodes.GetNodeReleaseByID(ctx, relIDs2[0]))
		if nr.DocID != "doc-a2-"+e.tag || nr.Meta.LastVectorContentKey != "vk" || nr.Meta.Emoji != "🚀" {
			t.Fatalf("release: %+v", nr)
		}
		old := mustRet[[]string](t)(nodes.GetOldNodeDocIDsByNodeID(ctx, relIDs2[0], docA))
		if len(old) != 1 || old[0] != "doc-"+e.tag+"-a" {
			t.Fatalf("old doc ids: %v", old)
		}
		dirPath := mustRet[*domain.NodeReleaseWithDirPath](t)(nodes.GetNodeReleaseWithDirPathByID(ctx, relIDs2[0]))
		if dirPath.Path != "/目录/" {
			t.Fatalf("dir path %q", dirPath.Path)
		}
		withPub := mustRet[*domain.NodeReleaseWithPublisher](t)(nodes.GetLatestNodeReleaseWithPublishAccount(ctx, docA))
		if withPub.PublisherAccount != e.id("main-admin") {
			t.Fatalf("publisher: %+v", withPub)
		}
		pubMap := mustRet[map[string]string](t)(nodes.GetNodeReleasePublisherMap(ctx, kbID))
		if pubMap[docA] != adminID {
			t.Fatalf("publisher map: %v", pubMap)
		}
		if id := mustRet[string](t)(nodes.GetNodeIdByDocId(ctx, "doc-a2-"+e.tag)); id != docA {
			t.Fatalf("node by doc id: %s", id)
		}
		if m := mustRet[map[string]string](t)(nodes.GetNodeIdsByDocIds(ctx, []string{"doc-a2-" + e.tag})); m["doc-a2-"+e.tag] != docA {
			t.Fatalf("node ids by doc ids: %v", m)
		}
		must(t, nodes.Update(ctx, docB, map[string]any{"rag_info": domain.RagInfo{}}))
		if ids := mustRet[[]string](t)(nodes.GetNodeIdsWithoutStatusByKbId(ctx, kbID)); len(ids) != 1 || ids[0] != "doc-"+e.tag+"-b" {
			t.Fatal("nodes without rag status")
		}
		byDoc := mustRet[map[string]*domain.NodeRelease](t)(nodes.GetNodeReleasesByDocIDs(ctx, []string{"doc-a2-" + e.tag}))
		if byDoc["doc-a2-"+e.tag] == nil {
			t.Fatal("releases by doc ids")
		}
		paths := mustRet[map[string]*NodeReleaseWithPath](t)(nodes.GetNodeReleasesWithPathsByDocIDs(ctx, []string{"doc-a2-" + e.tag, "doc-f-" + e.tag}))
		p := paths["doc-a2-"+e.tag]
		if p == nil || p.Depth != 2 || strings.Join(p.PathIDs, ",") != folder+","+docA || strings.Join(p.PathNames, ",") != "目录,文档A'" {
			t.Fatalf("recursive path: %+v", p)
		}
		if f := paths["doc-f-"+e.tag]; f == nil || f.Depth != 1 {
			t.Fatalf("root path: %+v", f)
		}

		rel := &domain.KBRelease{ID: uuid.NewString(), KBID: kbID, Tag: "v1", Message: "首次发布", PublisherId: adminID}
		must(t, kbRepo.CreateKBRelease(ctx, rel))
		releaseID = rel.ID
		if l := mustRet[*domain.KBRelease](t)(kbRepo.GetLatestRelease(ctx, kbID)); l.ID != rel.ID {
			t.Fatalf("latest kb release %s", l.ID)
		}
		total, items, err := kbRepo.GetKBReleaseList(ctx, kbID, 0, 10)
		must(t, err)
		if total != 1 || len(items) != 1 {
			t.Fatalf("kb releases %d %d", total, len(items))
		}
		if ids := mustRet[[]string](t)(nodes.GetNodeIDsByReleaseID(ctx, releaseID)); len(ids) != 3 {
			t.Fatalf("release snapshot: %v", ids)
		}
		if l := mustRet[[]navv1.NavListResp](t)(navs.GetReleaseList(ctx, kbID)); len(l) != 1 {
			t.Fatalf("nav releases: %+v", l)
		}
		share := mustRet[[]*domain.ShareNodeListItemResp](t)(nodes.GetNodeReleaseListByKBID(ctx, kbID))
		if len(share) != 3 {
			t.Fatalf("share list: %d", len(share))
		}
		if d, err := nodes.GetNodeReleaseDetailByKBIDAndID(ctx, kbID, docA); err != nil || d.Name != "文档A'" {
			t.Fatalf("share detail: %+v %v", d, err)
		}
		if l := mustRet[[]*domain.RecommendNodeListResp](t)(nodes.GetRecommendNodeListByIDs(ctx, kbID, releaseID, []string{docA})); len(l) != 1 || l[0].Emoji != "🚀" {
			t.Fatalf("recommend by ids: %+v", l)
		}
		if l := mustRet[[]*domain.RecommendNodeListResp](t)(nodes.GetRecommendNodeListByNavIDs(ctx, kbID, releaseID, []string{navID})); len(l) != 3 {
			t.Fatalf("recommend by nav: %d", len(l))
		}
		if m := mustRet[map[string][]*domain.RecommendNodeListResp](t)(nodes.GetRecommendNodeListByParentIDs(ctx, kbID, releaseID, []string{folder})); len(m[folder]) != 2 {
			t.Fatalf("recommend by parent: %+v", m)
		}
		var seen int
		must(t, nodes.TraverseNodesByCursor(ctx, func(nr *domain.NodeRelease) error {
			if nr.NodeID == docA && nr.ID != relIDs2[0] {
				t.Errorf("traverse returned stale release %s", nr.ID)
			}
			if nr.KBID == kbID {
				seen++
			}
			return nil
		}))
		if seen != 3 {
			t.Fatalf("traversed %d releases of this kb", seen)
		}
	})

	t.Run("permissions", func(t *testing.T) {
		a1 := &domain.Auth{KBID: kbID, UnionID: e.id("u1"), SourceType: consts.SourceTypeDingTalk, IP: "1.1.1.1", LastLoginTime: time.Now(), UserInfo: domain.AuthUserInfo{Username: "张三"}}
		must(t, auths.CreateAuth(ctx, a1))
		edCtx := context.WithValue(context.WithValue(ctx, consts.ContextKeyEdition, consts.LicenseEditionEnterprise),
			domain.ContextKeyEditionLimitation, []byte(`{"max_sso_users":1000}`))
		a2 := mustRet[*domain.Auth](t)(auths.GetOrCreateAuth(edCtx, &domain.Auth{KBID: kbID, UnionID: e.id("u2"), SourceType: consts.SourceTypeDingTalk, UserInfo: domain.AuthUserInfo{Username: "李四"}}, consts.SourceTypeDingTalk))
		a2b := mustRet[*domain.Auth](t)(auths.GetOrCreateAuth(edCtx, &domain.Auth{KBID: kbID, UnionID: e.id("u2"), SourceType: consts.SourceTypeDingTalk, UserInfo: domain.AuthUserInfo{Username: "李四2"}}, consts.SourceTypeDingTalk))
		if a2.ID == 0 || a2b.ID != a2.ID {
			t.Fatalf("get or create: %d %d", a2.ID, a2b.ID)
		}
		// the community path takes the redis lock
		communityCtx := context.WithValue(ctx, domain.ContextKeyEditionLimitation, []byte(`{"max_sso_users":1000}`))
		if _, err := auths.GetOrCreateAuth(communityCtx, &domain.Auth{KBID: kbID, UnionID: e.id("u2"), SourceType: consts.SourceTypeDingTalk}, consts.SourceTypeDingTalk); err != nil {
			t.Fatal(err)
		}
		// GetAuthGroupIdsByAuthId is not scoped to a knowledge base and "other"
		// holds made-up auth ids, so leftover groups could match a later run's
		// real auth ids: remove them.
		t.Cleanup(func() { _ = e.db.WithContext(ctx).Where("kb_id = ?", kbID).Delete(&domain.AuthGroup{}).Error })
		parent := &domain.AuthGroup{Name: e.id("parent"), KbID: kbID, SourceType: consts.SourceTypeDingTalk}
		must(t, e.db.WithContext(ctx).Create(parent).Error)
		child := &domain.AuthGroup{Name: e.id("child"), KbID: kbID, ParentID: &parent.ID, AuthIDs: pq.Int64Array{int64(a1.ID), int64(a2.ID)}, SourceType: consts.SourceTypeDingTalk}
		must(t, e.db.WithContext(ctx).Create(child).Error)
		other := &domain.AuthGroup{Name: e.id("other"), KbID: kbID, AuthIDs: pq.Int64Array{int64(a2.ID) * 10, 1 + int64(a1.ID)*100}, SourceType: consts.SourceTypeDingTalk}
		must(t, e.db.WithContext(ctx).Create(other).Error)

		groups := mustRet[[]domain.AuthGroup](t)(auths.GetAuthGroupByAuthId(ctx, a1.ID))
		if len(groups) != 1 || groups[0].ID != child.ID || len(groups[0].AuthIDs) != 2 {
			t.Fatalf("groups of auth (array contains): %+v", groups)
		}
		if ids := mustRet[[]int](t)(auths.GetAuthGroupIdsByAuthId(ctx, a2.ID)); len(ids) != 1 || ids[0] != int(child.ID) {
			t.Fatalf("group ids: %v", ids)
		}
		withParents := mustRet[[]int](t)(auths.GetAuthGroupIdsWithParentsByAuthId(ctx, a1.ID))
		sort.Ints(withParents)
		if len(withParents) != 2 {
			t.Fatalf("with parents: %v", withParents)
		}
		if g := mustRet[[]domain.AuthGroup](t)(auths.GetAuthGroupWithParentsByAuthId(ctx, a1.ID)); len(g) != 2 {
			t.Fatalf("groups with parents: %d", len(g))
		}
		info := mustRet[map[uint]*domain.AuthInfo](t)(auths.GetAuthUserinfoByIDs(ctx, []uint{a1.ID, a2.ID}))
		if info[a1.ID] == nil || info[a1.ID].AuthUserInfo.Username != "张三" || info[a2.ID] == nil {
			t.Fatalf("auth user info: %+v", info)
		}
		if a := mustRet[*domain.Auth](t)(auths.GetAuthById(ctx, kbID, a1.ID)); a.UserInfo.Username != "张三" {
			t.Fatalf("auth by id: %+v", a)
		}
		if _, err := auths.GetAuthBySourceType(ctx, consts.SourceTypeDingTalk); err != nil {
			t.Fatal(err)
		}
		if _, err := auths.GetAuthByKBIDAndSourceType(ctx, kbID, consts.SourceTypeDingTalk); err != nil {
			t.Fatal(err)
		}
		if l := mustRet[[]domain.Auth](t)(auths.GetAuths(ctx, kbID, consts.SourceTypeDingTalk)); len(l) != 2 {
			t.Fatalf("auths: %d", len(l))
		}
		cfg := &domain.AuthConfig{KbID: kbID, SourceType: consts.SourceTypeDingTalk, AuthSetting: domain.AuthSetting{ClientID: "cid"}}
		must(t, auths.CreateAuthConfig(ctx, cfg))
		must(t, auths.CreateAuthConfig(ctx, &domain.AuthConfig{KbID: kbID, SourceType: consts.SourceTypeDingTalk, AuthSetting: domain.AuthSetting{ClientID: "cid2"}}))
		if c := mustRet[*domain.AuthConfig](t)(auths.GetAuthConfig(ctx, kbID, consts.SourceTypeDingTalk)); c.AuthSetting.ClientID != "cid2" {
			t.Fatalf("auth config: %+v", c)
		}

		// node permissions
		must(t, nodes.UpdateNodeByKbID(ctx, docA, kbID, map[string]any{"permissions": domain.NodePermissions{
			Answerable: consts.NodeAccessPermPartial, Visitable: consts.NodeAccessPermPartial, Visible: consts.NodeAccessPermOpen,
		}}))
		must(t, nodes.UpdateNodeGroupByKbIDAndNodeIds(ctx, kbID, []string{docA}, []int{int(child.ID), int(parent.ID)}, consts.NodePermNameAnswerable))
		must(t, nodes.UpdateNodeGroupByKbIDAndNodeIds(ctx, kbID, []string{docA}, []int{int(child.ID)}, consts.NodePermNameVisitable))
		if ids := mustRet[[]int](t)(nodes.GetNodeAuthGroupIdsByNodeId(ctx, docA, consts.NodePermNameAnswerable)); len(ids) != 2 {
			t.Fatalf("node auth groups (permissions->>'answerable'): %v", ids)
		}
		if g := mustRet[[]domain.NodeAuthGroup](t)(nodes.GetNodeGroupsByGroupIdsPerm(ctx, []uint{child.ID}, consts.NodePermNameVisitable)); len(g) != 1 {
			t.Fatalf("groups by perm: %+v", g)
		}
		detail := mustRet[[]domain.NodeGroupDetail](t)(nodes.GetNodeGroupByNodeId(ctx, docA))
		if len(detail) != 3 {
			t.Fatalf("node group detail: %+v", detail)
		}
		for _, d := range detail {
			if d.AuthGroupId == int(child.ID) && len(d.AuthIDs) != 2 {
				t.Fatalf("auth ids array round trip: %+v", d)
			}
		}
		must(t, auths.DeleteAuth(ctx, kbID, int64(a1.ID)))
	})

	t.Run("apps and settings", func(t *testing.T) {
		web := mustRet[*domain.App](t)(apps.GetOrCreateAppByKBIDAndType(ctx, kbID, domain.AppTypeWeb))
		again := mustRet[*domain.App](t)(apps.GetOrCreateAppByKBIDAndType(ctx, kbID, domain.AppTypeWeb))
		if web.ID != again.ID {
			t.Fatal("app created twice")
		}
		must(t, apps.UpdateApp(ctx, web.ID, kbID, &domain.UpdateAppReq{Name: ptr("门户"), Settings: &domain.AppSettings{Title: "标题", Icon: "icon.png"}}))
		d := mustRet[*domain.App](t)(apps.GetAppDetail(ctx, web.ID))
		if d.Name != "门户" || d.Settings.Title != "标题" {
			t.Fatalf("app detail: %+v", d)
		}
		ws := mustRet[*domain.WechatStatic](t)(wechat.GetWechatStatic(ctx, kbID, domain.AppTypeWeb))
		if ws.ImagePath != "icon.png" || ws.BaseUrl != "https://"+e.id("main")+".example.com" {
			t.Fatalf("wechat static (->>): %+v", ws)
		}
		if u := mustRet[string](t)(wechat.GetWechatBaseURL(ctx, kbID)); u != ws.BaseUrl {
			t.Fatalf("base url %q", u)
		}
		widget := mustRet[*domain.App](t)(apps.GetOrCreateAppByKBIDAndType(ctx, kbID, domain.AppTypeWidget))
		if l := mustRet[[]*domain.App](t)(apps.GetAppsByTypes(ctx, []domain.AppType{domain.AppTypeWidget})); len(l) == 0 {
			t.Fatal("apps by type")
		}
		if m := mustRet[map[string]*domain.App](t)(apps.GetAppList(ctx, kbID)); len(m) != 2 {
			t.Fatalf("app list: %d", len(m))
		}
		must(t, apps.DeleteApp(ctx, widget.ID, kbID))

		st := mustRet[*domain.SystemSetting](t)(settings.GetSystemSetting(ctx, consts.SystemSettingModelMode))
		if !strings.Contains(string(st.Value), "mode") {
			t.Fatalf("seeded system setting: %s", st.Value)
		}
		must(t, settings.UpdateSystemSetting(ctx, string(consts.SystemSettingModelMode), string(st.Value)))
		if err := settings.UpdateSystemSetting(ctx, "no-such-"+e.tag, "{}"); !errors.Is(err, gorm.ErrRecordNotFound) {
			t.Fatalf("missing setting: %v", err)
		}
		must(t, e.db.WithContext(ctx).Create(&domain.Setting{KBID: kbID, Key: domain.SettingKeySystemPrompt, Value: []byte(`{"content":"你是助手"}`)}).Error)
		must(t, e.db.WithContext(ctx).Create(&domain.Setting{KBID: kbID, Key: domain.SettingBlockWords, Value: []byte(`{"words":["坏词"]}`)}).Error)
		if p := mustRet[string](t)(prompts.GetPromptContent(ctx, kbID)); p != "你是助手" {
			t.Fatalf("prompt %q", p)
		}
		if _, err := prompts.GetSummaryPrompt(ctx, kbID); err != nil {
			t.Fatal(err)
		}
		if w := mustRet[[]string](t)(blockWords.GetBlockWords(ctx, kbID)); len(w) != 1 || w[0] != "坏词" {
			t.Fatalf("block words %v", w)
		}

		tok := &domain.APIToken{ID: uuid.NewString(), Name: "t", UserID: adminID, Token: e.id("Token"), KbId: kbID, Permission: consts.UserKBPermissionFullControl}
		must(t, e.db.WithContext(ctx).Create(tok).Error)
		if g := mustRet[*domain.APIToken](t)(tokens.GetByTokenWithCache(ctx, tok.Token)); g == nil || g.ID != tok.ID {
			t.Fatalf("token: %+v", g)
		}
		if g, _ := tokens.GetByTokenWithCache(ctx, strings.ToLower(tok.Token)); g != nil {
			t.Fatal("token lookup must be case-sensitive")
		}
		if _, err := mcp.GetMCPCallCount(ctx); err != nil {
			t.Fatal(err)
		}

		// models
		chat := &domain.Model{ID: uuid.NewString(), Provider: "openai", Model: "gpt", BaseURL: "http://x", Type: domain.ModelType("it-" + e.tag), IsActive: true,
			Parameters: domain.ModelParam{ContextWindow: 1000}}
		must(t, models.Create(ctx, chat))
		must(t, models.Update(ctx, &domain.UpdateModelReq{ID: chat.ID, BaseModelInfo: domain.BaseModelInfo{Provider: "openai", Model: "gpt-2", BaseURL: "http://y", Type: chat.Type}, IsActive: ptr(true), Parameters: &domain.ModelParam{ContextWindow: 1000}}))
		must(t, models.Updates(ctx, chat.ID, map[string]any{"api_version": "v1"}))
		must(t, models.UpdateUsage(ctx, chat.ID, &schema.TokenUsage{PromptTokens: 3, CompletionTokens: 4, TotalTokens: 7}))
		m := mustRet[*domain.Model](t)(models.GetModelByID(ctx, chat.ID))
		if m.Model != "gpt-2" || m.TotalTokens != 7 || m.APIVersion != "v1" || m.Parameters.ContextWindow != 1000 {
			t.Fatalf("model: %+v", m)
		}
		if _, err := models.GetModelByType(ctx, chat.Type); err != nil {
			t.Fatal(err)
		}
		if l := mustRet[[]*domain.ModelListItem](t)(models.GetList(ctx)); len(l) == 0 {
			t.Fatal("model list")
		}
		_, _ = models.GetChatModel(ctx) // may be absent; must not be a SQL error
		if _, err := models.GetChatModel(ctx); err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			t.Fatal(err)
		}
		must(t, models.Delete(ctx, chat.ID))
	})

	t.Run("conversations and stats", func(t *testing.T) {
		web := mustRet[*domain.App](t)(apps.GetOrCreateAppByKBIDAndType(ctx, kbID, domain.AppTypeWeb))
		conv := &domain.Conversation{ID: uuid.NewString(), Nonce: "n", KBID: kbID, AppID: web.ID, Subject: "问题", RemoteIP: "1.2.3.4", CreatedAt: time.Now().Add(-30 * time.Minute),
			Info: domain.ConversationInfo{UserInfo: domain.UserInfo{NickName: "访客"}}}
		must(t, convs.CreateConversation(ctx, conv))
		q := &domain.ConversationMessage{ID: uuid.NewString(), ConversationID: conv.ID, AppID: web.ID, KBID: kbID, Role: schema.User, Content: "怎么用？", CreatedAt: time.Now().Add(-2 * time.Second)}
		must(t, convs.CreateConversationMessage(ctx, q, nil))
		a := &domain.ConversationMessage{ID: uuid.NewString(), ConversationID: conv.ID, AppID: web.ID, KBID: kbID, Role: schema.Assistant, Content: "这样用", ImagePaths: pq.StringArray{"a.png", "b,c.png"}, CreatedAt: time.Now()}
		must(t, convs.CreateConversationMessage(ctx, a, []*domain.ConversationReference{{ConversationID: conv.ID, AppID: web.ID, NodeID: docA, Name: "文档A", URL: "/node/" + docA}}))
		must(t, convs.ValidateConversationNonce(ctx, conv.ID, "n"))
		if err := convs.ValidateConversationNonce(ctx, conv.ID, "N"); err == nil {
			t.Fatal("nonce must be case-sensitive")
		}
		list, total, err := convs.GetConversationList(ctx, &domain.ConversationListReq{KBID: kbID, Subject: ptr("问"), Pager: domain.Pager{Page: 1, PageSize: 10}})
		must(t, err)
		if total != 1 || len(list) != 1 {
			t.Fatalf("conversation list %d %d", total, len(list))
		}
		if d := mustRet[*domain.ConversationDetailResp](t)(convs.GetConversationDetail(ctx, kbID, conv.ID)); d.Subject != "问题" {
			t.Fatalf("detail: %+v", d)
		}
		if r := mustRet[[]*domain.ConversationReference](t)(convs.GetConversationReferences(ctx, conv.ID)); len(r) != 1 {
			t.Fatalf("references: %d", len(r))
		}
		msgs := mustRet[[]*domain.ConversationMessage](t)(convs.GetConversationMessagesByID(ctx, conv.ID))
		if len(msgs) != 2 {
			t.Fatalf("messages: %d", len(msgs))
		}
		for _, m := range msgs {
			if m.ID == a.ID && strings.Join(m.ImagePaths, "|") != "a.png|b,c.png" {
				t.Fatalf("text[] round trip: %#v", m.ImagePaths)
			}
			if m.ID == q.ID && m.ImagePaths == nil {
				t.Fatalf("empty text[] must read back as {}: %#v", m.ImagePaths)
			}
		}
		if d := mustRet[[]domain.ConversationDistribution](t)(convs.GetConversationDistribution(ctx, kbID)); len(d) != 1 || d[0].Count != 1 {
			t.Fatalf("distribution: %+v", d)
		}
		if c := mustRet[int64](t)(convs.GetConversationCount(ctx, kbID)); c != 1 {
			t.Fatalf("count 24h: %d", c)
		}
		must(t, convs.UpdateMessageFeedback(ctx, &domain.FeedbackRequest{ConversationId: conv.ID, MessageId: a.ID, Score: domain.Like, Type: "内容不准确", FeedbackContent: "好"}))
		if m := mustRet[*domain.ConversationMessage](t)(convs.GetConversationMessagesDetailByID(ctx, a.ID)); m.Info.Score != domain.Like {
			t.Fatalf("feedback: %+v", m.Info)
		}
		if _, err := convs.GetConversationMessagesDetailByKbID(ctx, kbID, a.ID); err != nil {
			t.Fatal(err)
		}
		if fb := mustRet[map[string]*domain.FeedBackInfo](t)(convs.GetConversationFeedBackInfoByIDs(ctx, []string{conv.ID})); fb[conv.ID] == nil {
			t.Fatal("feedback by ids (info->>'score')")
		}
		cnt, items, err := convs.GetMessageFeedBackList(ctx, &domain.MessageListReq{KBID: kbID, Pager: domain.Pager{Page: 1, PageSize: 10}})
		must(t, err)
		if cnt != 1 || len(items) != 1 || items[0].Question != "怎么用？" || items[0].ConversationInfo.UserInfo.NickName != "访客" {
			t.Fatalf("feedback list (LATERAL): %d %+v", cnt, items)
		}
		if _, err := convs.GetConversationDistributionByHour(ctx, kbID, 24*7); err != nil {
			t.Fatal(err)
		}
		if m := mustRet[map[domain.AppType]int64](t)(convs.GetConversationCountByAppType(ctx)); m[domain.AppTypeWeb] < 1 {
			t.Fatalf("count by app type: %v", m)
		}

		// Freeze the statistics clock so the "previous hour" window cannot move
		// while the subtest runs, and keep the current-hour rows inside the
		// current hour: rows at now-1m/now-2m used to fall into the previous
		// hour when the test ran in the first minutes after the hour.
		// TestIntegrationStatHourBoundaries covers the boundaries themselves.
		now := time.Now()
		utils.Now = func() time.Time { return now }
		t.Cleanup(func() { utils.Now = time.Now })
		for i, host := range []string{"a.com", "a.com", "b.com"} {
			must(t, stats.CreateStatPage(ctx, &domain.StatPage{KBID: kbID, NodeID: docA, UserID: 1, SessionID: "s" + string(rune('0'+i)), Scene: domain.StatPageSceneNodeDetail,
				IP: "10.0.0." + string(rune('1'+i)), UA: "ua", BrowserName: "Chrome", BrowserOS: "macOS", Referer: "https://" + host + "/x", RefererHost: host, CreatedAt: now.Truncate(time.Hour).Add(time.Duration(i) * time.Second)}))
		}
		lastHour := now.Add(-time.Hour).Truncate(time.Hour).Add(5 * time.Minute)
		must(t, stats.CreateStatPage(ctx, &domain.StatPage{KBID: kbID, NodeID: docB, SessionID: "old", Scene: domain.StatPageSceneNodeDetail, IP: "10.9.9.9", BrowserName: "Safari", BrowserOS: "iOS", RefererHost: "c.com", CreatedAt: lastHour}))
		if hp := mustRet[[]*domain.HotPage](t)(stats.GetHotPages(ctx, kbID)); len(hp) == 0 || hp[0].NodeID != docA || hp[0].Count != 3 {
			t.Fatalf("hot pages: %+v", hp)
		}
		if _, err := stats.GetHotPagesNoLimit(ctx, kbID); err != nil {
			t.Fatal(err)
		}
		// GetHotScene scans into a map, which gorm cannot do ("Scan called
		// without calling Next") on either database; it is unused upstream.
		_, _ = stats.GetHotScene(ctx, kbID)
		if h := mustRet[[]*domain.HotRefererHost](t)(stats.GetHotRefererHosts(ctx, kbID)); len(h) == 0 || h[0].RefererHost != "a.com" {
			t.Fatalf("referer hosts: %+v", h)
		}
		if b := mustRet[*domain.HotBrowser](t)(stats.GetHotBrowsers(ctx, kbID)); b == nil || len(b.Browser) == 0 {
			t.Fatalf("browsers: %+v", b)
		}
		c := mustRet[*statv1.StatCountResp](t)(stats.GetStatPageCount(ctx, kbID))
		if c.IPCount != 4 || c.PageVisitCount != 4 {
			t.Fatalf("stat count: %+v", c)
		}
		ic := mustRet[[]*domain.InstantCountResp](t)(stats.GetInstantCount(ctx, kbID))
		var icTotal int64
		for _, x := range ic {
			ts, err := time.Parse(time.RFC3339Nano, x.Time)
			if err != nil || ts.Second() != 0 || ts.Nanosecond() != 0 {
				t.Fatalf("minute bucket %q: %v", x.Time, err)
			}
			icTotal += x.Count
		}
		if icTotal < 3 {
			t.Fatalf("instant count: %+v", ic)
		}
		if ip := mustRet[[]*domain.InstantPageResp](t)(stats.GetInstantPages(ctx, kbID)); len(ip) != 4 {
			t.Fatalf("instant pages: %d", len(ip))
		}
		if _, err := stats.GetYesterdayPVByNode(ctx); err != nil {
			t.Fatal(err)
		}
		must(t, stats.UpsertNodeStats(ctx, docA, 5))
		must(t, stats.UpsertNodeStats(ctx, docA, 2))
		if ns := mustRet[*domain.NodeStats](t)(nodes.GetNodeStatsByNodeId(ctx, docA)); ns.PV != 7+3 { // node_stats + today's stat_pages
			t.Fatalf("upsert node stats (ON CONFLICT): %+v", ns)
		}
		// hourly aggregation
		if c := mustRet[int64](t)(stats.GetConversationCountOneHour(ctx, kbID)); c < 0 {
			t.Fatal(c)
		}
		if h := mustRet[*domain.StatPageHour](t)(stats.GetStatPageOneHour(ctx, kbID)); h.PageVisitCount != 1 {
			t.Fatalf("one hour pages: %+v", h)
		}
		_, _ = e.cache.HIncrBy(ctx, "geo:"+kbID+":"+now.Add(-time.Hour).Format("2006-01-02-15"), "上海", 2).Result()
		if g := mustRet[map[string]int64](t)(stats.GetGeCountOneHour(ctx, kbID)); g["上海"] != 2 {
			t.Fatalf("geo: %v", g)
		}
		if _, err := stats.GetConversationDistributionOneHour(ctx, kbID); err != nil {
			t.Fatal(err)
		}
		if h := mustRet[map[string]int64](t)(stats.GetHotRefererHostOneHour(ctx, kbID)); h["c.com"] != 1 {
			t.Fatalf("referer one hour: %v", h)
		}
		if h := mustRet[map[string]int64](t)(stats.GetHotPagesOneHour(ctx, kbID)); h[docB] != 1 {
			t.Fatalf("pages one hour: %v", h)
		}
		if h := mustRet[map[string]int64](t)(stats.GetHotBrowsersOneHour(ctx, kbID)); h["Safari"] != 1 {
			t.Fatalf("browsers one hour: %v", h)
		}
		if h := mustRet[map[string]int64](t)(stats.GetHotOSOneHour(ctx, kbID)); h["iOS"] != 1 {
			t.Fatalf("os one hour: %v", h)
		}
		hour := now.Add(-48 * time.Hour).Truncate(time.Hour)
		sph := &domain.StatPageHour{KbID: kbID, Hour: hour, IPCount: 9, SessionCount: 8, PageVisitCount: 7, ConversationCount: 1,
			GeoCount: domain.MapStrInt64{"北京": 1}, ConversationDistribution: domain.MapStrInt64{"1": 3}, HotRefererHost: domain.MapStrInt64{"z.com": 4},
			HotPage: domain.MapStrInt64{docA: 5}, HotBrowser: domain.MapStrInt64{"Edge": 6}, HotOS: domain.MapStrInt64{"Linux": 2}}
		must(t, stats.CreateStatPageHour(ctx, sph))
		if err := stats.CreateStatPageHour(ctx, &domain.StatPageHour{KbID: kbID, Hour: hour}); !errors.Is(err, gorm.ErrDuplicatedKey) {
			t.Fatalf("duplicate hour: %v", err)
		}
		if ok := mustRet[bool](t)(stats.CheckStatPageHourExists(ctx, kbID, hour)); !ok {
			t.Fatal("hour exists (time zone round trip)")
		}
		if h := mustRet[map[string]int64](t)(stats.GetHotRefererHostsByHour(ctx, kbID, 24*7)); h["z.com"] != 4 || h["a.com"] != 2 {
			t.Fatalf("referer by hour: %v", h)
		}
		if h := mustRet[map[string]int64](t)(stats.GetHotPagesByHour(ctx, kbID, 24*7)); h[docA] < 5 {
			t.Fatalf("pages by hour: %v", h)
		}
		if c := mustRet[*statv1.StatCountResp](t)(stats.GetStatPageCountByHour(ctx, kbID, 24*7)); c.PageVisitCount < 7 {
			t.Fatalf("count by hour: %+v", c)
		}
		if b := mustRet[*domain.HotBrowser](t)(stats.GetHotBrowsersByHour(ctx, kbID, 24*7)); b == nil {
			t.Fatal("browsers by hour")
		}
		if d := mustRet[map[domain.AppType]int64](t)(convs.GetConversationDistributionByHour(ctx, kbID, 24*7)); d[domain.AppTypeWeb] != 3 {
			t.Fatalf("distribution by hour: %v", d)
		}
		must(t, e.db.WithContext(ctx).Create(&domain.StatPageHour{KbID: kbID, Hour: now.AddDate(0, 0, -91).Truncate(time.Hour)}).Error)
		must(t, stats.CleanupOldHourlyStats(ctx))
		var old int64
		must(t, e.db.WithContext(ctx).Model(&domain.StatPageHour{}).Where("kb_id = ? AND hour < ?", kbID, now.AddDate(0, 0, -90)).Count(&old).Error)
		if old != 0 {
			t.Fatalf("old hourly stats left: %d", old)
		}
		must(t, e.db.WithContext(ctx).Create(&domain.StatPage{KBID: kbID, NodeID: docA, Scene: domain.StatPageSceneNodeDetail, CreatedAt: now.Add(-25 * time.Hour)}).Error)
		must(t, stats.RemoveOldData(ctx))
	})

	t.Run("comments", func(t *testing.T) {
		c := &domain.Comment{ID: uuid.NewString(), KbID: kbID, NodeID: docA, Content: "评论", Info: domain.CommentInfo{UserName: "访客"}, PicUrls: pq.StringArray{"p.png"}, Status: domain.CommentStatusAccepted, CreatedAt: time.Now()}
		must(t, comments.CreateComment(ctx, c))
		c2 := &domain.Comment{ID: uuid.NewString(), KbID: kbID, NodeID: docA, Content: "无图", Status: domain.CommentStatusAccepted, CreatedAt: time.Now()}
		must(t, comments.CreateComment(ctx, c2))
		l, n, err := comments.GetCommentList(ctx, kbID, docA)
		must(t, err)
		if n != 2 || len(l) != 2 {
			t.Fatalf("comments %d", n)
		}
		for _, x := range l {
			if x.ID == c2.ID && x.PicUrls == nil {
				t.Fatalf("pic_urls default must be {} not NULL")
			}
		}
		items, total, err := comments.GetCommentListByKbID(ctx, &domain.CommentListReq{KbID: kbID, Status: ptr(domain.CommentStatusAccepted), Pager: domain.Pager{Page: 1, PageSize: 10}}, consts.LicenseEditionEnterprise)
		must(t, err)
		if total < 1 || len(items) < 1 || items[0].NodeName == "" {
			t.Fatalf("comments by kb: %d %+v", total, items)
		}
		must(t, comments.CommentDelete(ctx, kbID, []string{c.ID, c2.ID}))
	})

	t.Run("wecom login", func(t *testing.T) {
		wr := NewWecomAuthRepo(e.db, e.logger)
		a := mustRet[*domain.Auth](t)(wr.UpsertKBAuth(ctx, kbID, "ZhangSan", "1.1.1.1", domain.AuthUserInfo{Username: "张三"}))
		b := mustRet[*domain.Auth](t)(wr.UpsertKBAuth(ctx, kbID, "zhangsan", "1.1.1.2", domain.AuthUserInfo{Username: "张三小写"}))
		if a.ID == b.ID {
			t.Fatal("wecom userid must be case-sensitive")
		}
		a2 := mustRet[*domain.Auth](t)(wr.UpsertKBAuth(ctx, kbID, "ZhangSan", "1.1.1.3", domain.AuthUserInfo{Username: "张三2"}))
		if a2.ID != a.ID || a2.IP != "1.1.1.3" || a2.UserInfo.Username != "张三2" {
			t.Fatalf("upsert: %+v", a2)
		}
		// another source type with the same union_id does not collide
		must(t, auths.CreateAuth(ctx, &domain.Auth{KBID: kbID, UnionID: "ZhangSan", SourceType: consts.SourceTypeFeishu, LastLoginTime: time.Now()}))
		must(t, auths.CreateAuth(ctx, &domain.Auth{KBID: kbID, UnionID: "ZhangSan", SourceType: consts.SourceTypeFeishu, LastLoginTime: time.Now()}))
		if g := mustRet[*domain.Auth](t)(wr.GetKBAuth(ctx, kbID, a.ID)); g.UnionID != "ZhangSan" {
			t.Fatalf("get: %+v", g)
		}
		u := mustRet[*domain.User](t)(wr.UpsertConsoleUser(ctx, e.id("boss"), "老板", consts.UserRoleAdmin))
		if u.Account != WecomConsoleAccountPrefix+e.id("boss") {
			t.Fatalf("console user: %+v", u)
		}
		if _, err := wr.DemoteConsoleUsersExcept(ctx, []string{e.id("boss")}); err != nil {
			t.Fatal(err)
		}
		// FK: deleting the user removes its identity
		must(t, users.DeleteUser(ctx, u.ID))
		var idents int64
		must(t, e.db.WithContext(ctx).Model(&domain.UserIdentity{}).Where("user_id = ?", u.ID).Count(&idents).Error)
		if idents != 0 {
			t.Fatalf("identities left after user delete: %d", idents)
		}
	})

	t.Run("delete", func(t *testing.T) {
		docIDs := mustRet[[]string](t)(nodes.Delete(ctx, kbID, []string{folder}))
		if len(docIDs) < 3 {
			t.Fatalf("deleted doc ids (RETURNING): %v", docIDs)
		}
		mustNoRows[*domain.Node](t)(nodes.GetNodeByID(ctx, docA))
		var backups int64
		must(t, e.db.WithContext(ctx).Model(&domain.NodeReleaseBackup{}).Where("kb_id = ?", kbID).Count(&backups).Error)
		if backups != 4 {
			t.Fatalf("release backups: %d", backups)
		}
		must(t, nodes.DeleteOldNodeReleaseBackups(ctx, time.Now().Add(time.Hour)))
		must(t, kbRepo.DeleteKnowledgeBase(ctx, kbID))
		mustNoRows[*domain.KnowledgeBase](t)(kbRepo.GetKnowledgeBaseByID(ctx, kbID))
	})
}

func mustNoRows[T any](t *testing.T) func(T, error) {
	return func(_ T, err error) {
		t.Helper()
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			t.Fatalf("want record not found, got %v", err)
		}
	}
}

// TestIntegrationRepoMethodCoverage keeps the integration suite honest: every
// exported method of every repo in this package must be called by at least
// one *_integration_test.go file.
func TestIntegrationRepoMethodCoverage(t *testing.T) {
	fset := token.NewFileSet()
	methods := map[string]string{}
	called := map[string]bool{}
	files, _ := filepath.Glob("*.go")
	for _, f := range files {
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasSuffix(f, "_integration_test.go") {
			file, err := parser.ParseFile(fset, f, src, 0)
			if err != nil {
				t.Fatal(err)
			}
			ast.Inspect(file, func(n ast.Node) bool {
				if sel, ok := n.(*ast.SelectorExpr); ok {
					called[sel.Sel.Name] = true
				}
				return true
			})
			continue
		}
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, f, src, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range file.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Recv == nil || !fn.Name.IsExported() {
				continue
			}
			methods[fn.Name.Name] = f
		}
	}
	var missing []string
	for m, f := range methods {
		if !called[m] {
			missing = append(missing, f+": "+m)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Fatalf("repo methods not exercised by any integration test:\n%s", strings.Join(missing, "\n"))
	}
}
