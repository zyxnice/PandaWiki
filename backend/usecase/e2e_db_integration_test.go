//go:build integration

package usecase

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	mysqldriver "github.com/go-sql-driver/mysql"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/lib/pq"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/pkg/wecomauth"
	pgrepo "github.com/chaitin/panda-wiki/repo/pg"
	"github.com/chaitin/panda-wiki/store/cache"
	"github.com/chaitin/panda-wiki/store/pg"
)

// End-to-end business flow on a real database (PostgreSQL or MySQL):
// create knowledge base -> create documents -> publish -> change permissions
// -> WeCom login (fake WeCom API, real repositories and Redis store)
// -> statistics -> comments -> delete.
//
//	PW_IT_MYSQL_DSN=user:pw@tcp(host)/db go test -tags integration ./usecase -run IntegrationE2E
//	PW_IT_PG_DSN=postgres://...          go test -tags integration ./usecase -run IntegrationE2E
func newE2EDB(t *testing.T) *pg.DB {
	t.Helper()
	if dsn := os.Getenv("PW_IT_MYSQL_DSN"); dsn != "" {
		db, err := pg.NewDB(&config.Config{DB: config.DBConfig{Driver: config.DBDriverMySQL, MySQLDSN: dsn, MySQLDatabase: mysqlDatabaseOf(t, dsn)}})
		if err != nil {
			t.Fatal(err)
		}
		return db
	}
	dsn := os.Getenv("PW_IT_PG_DSN")
	if dsn == "" {
		t.Skip("PW_IT_PG_DSN / PW_IT_MYSQL_DSN not set")
	}
	wd, _ := os.Getwd()
	t.Chdir(filepath.Join(wd, "..", "store", "pg"))
	db, err := pg.NewDB(&config.Config{PG: config.PGConfig{DSN: dsn}})
	if err != nil {
		t.Fatal(err)
	}
	return db
}

func fakeCaddy(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "cdy")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return sock
}

func TestIntegrationE2EBusinessFlow(t *testing.T) {
	db := newE2EDB(t)
	mr := miniredis.RunT(t)
	rdb, err := cache.NewCache(&config.Config{Redis: config.RedisConfig{Addr: mr.Addr(), KeyPrefix: "pandawiki:"}})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	logger := &log.Logger{Logger: slog.Default()}
	tag := strings.ReplaceAll(uuid.NewString(), "-", "")[:10]
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}

	users := pgrepo.NewUserRepository(db, logger)
	kbRepo := pgrepo.NewKnowledgeBaseRepository(db, &config.Config{CaddyAPI: fakeCaddy(t)}, logger, nil)
	nodes := pgrepo.NewNodeRepository(db, logger)
	navs := pgrepo.NewNavRepository(db, logger)
	stats := pgrepo.NewStatRepository(db, rdb)
	comments := pgrepo.NewCommentRepository(db, logger)
	wecomRepo := pgrepo.NewWecomAuthRepo(db, logger)

	// 1. knowledge base
	admin := &domain.User{ID: uuid.NewString(), Account: "e2e-admin-" + tag, Password: "Passw0rd!", Role: consts.UserRoleAdmin}
	check(users.CreateUser(ctx, admin, consts.LicenseEditionFree))
	authCtx := context.WithValue(ctx, domain.CtxAuthInfoKey, &domain.CtxAuthInfo{UserId: admin.ID})
	kb := &domain.KnowledgeBase{ID: uuid.NewString(), Name: "E2E " + tag, AccessSettings: domain.AccessSettings{
		Ports: []int{80}, Hosts: []string{"e2e-" + tag + ".example.com"}, BaseURL: "https://e2e-" + tag + ".example.com",
	}}
	check(kbRepo.CreateKnowledgeBase(authCtx, domain.GetBaseEditionLimitation(ctx).MaxKb, kb))

	// 2. documents
	nav := &domain.Nav{ID: uuid.NewString(), Name: "默认", KbID: kb.ID}
	check(navs.Create(ctx, nav, nil))
	folderID, err := nodes.Create(ctx, &domain.CreateNodeReq{KBID: kb.ID, NavId: nav.ID, Type: domain.NodeTypeFolder, Name: "手册", MaxNode: domain.GetBaseEditionLimitation(ctx).MaxNode}, admin.ID)
	check(err)
	docID, err := nodes.Create(ctx, &domain.CreateNodeReq{KBID: kb.ID, NavId: nav.ID, ParentID: folderID, Type: domain.NodeTypeDocument, Name: "安装", Content: strings.Repeat("步骤。", 50000), MaxNode: domain.GetBaseEditionLimitation(ctx).MaxNode}, admin.ID)
	check(err)

	// 3. publish
	releaseIDs, err := nodes.CreateNodeReleases(ctx, kb.ID, admin.ID, []string{folderID, docID})
	check(err)
	for _, id := range releaseIDs {
		check(nodes.UpdateNodeReleaseDocID(ctx, id, "e2e-doc-"+id))
	}
	check(kbRepo.CreateKBRelease(ctx, &domain.KBRelease{ID: uuid.NewString(), KBID: kb.ID, Tag: "v1", Message: "发布", PublisherId: admin.ID}))
	shared, err := nodes.GetNodeReleaseListByKBID(ctx, kb.ID)
	check(err)
	if len(shared) != 2 {
		t.Fatalf("published nodes: %d", len(shared))
	}
	n, err := nodes.GetNodeByID(ctx, docID)
	check(err)
	if n.Status != domain.NodeStatusPublished || len(n.Content) != len(strings.Repeat("步骤。", 50000)) {
		t.Fatalf("published node: status %d, content %d bytes", n.Status, len(n.Content))
	}

	// 4. permissions: WeCom enterprise auth for the site, doc answerable by one group only
	_, err = kbRepo.UpdateKnowledgeBase(ctx, &domain.UpdateKnowledgeBaseReq{ID: kb.ID, AccessSettings: &domain.AccessSettings{
		Ports: []int{80}, Hosts: kb.AccessSettings.Hosts, BaseURL: kb.AccessSettings.BaseURL,
		EnterpriseAuth: domain.EnterpriseAuth{Enabled: true}, SourceType: consts.SourceTypeWeCom,
	}})
	check(err)
	check(nodes.UpdateNodeByKbID(ctx, docID, kb.ID, map[string]any{"permissions": domain.NodePermissions{
		Answerable: consts.NodeAccessPermPartial, Visitable: consts.NodeAccessPermOpen, Visible: consts.NodeAccessPermOpen,
	}}))

	// 5. WeCom login through the real usecase, repositories and Redis store
	api := &fakeWecomAPI{
		codes: map[string]string{"c-zhang": "ZhangSan", "c-boss": "boss"},
		users: map[string]*wecomauth.User{
			"ZhangSan": {UserID: "ZhangSan", Name: "张三", Department: []int64{7}, Status: 1},
			"boss":     {UserID: "boss", Name: "老板", Department: []int64{1}, Status: 1},
		},
	}
	cfg := testWecomConfig()
	cfg.AdminUserIDs = []string{"boss"}
	sign := func(userID string) (string, error) { return "jwt-" + userID, nil }
	wu := newWecomAuthUsecase(cfg, api, wecomRepo, redisOneTimeStore{c: rdb}, kbRepo, sign, logger)

	authURL, err := wu.ShareAuthURL(ctx, kb.ID, callback+"/node/"+docID, "nonce-e2e", false)
	check(err)
	auth, redirect, err := wu.ShareCallback(ctx, kb.ID, "c-zhang", stateOf(t, authURL), "nonce-e2e", "10.1.1.1")
	check(err)
	if auth.ID == 0 || auth.UnionID != "zhangsan" || auth.UserInfo.Username != "张三" || !strings.HasSuffix(redirect, "/node/"+docID) {
		t.Fatalf("share login: %+v %s", auth, redirect)
	}
	authURL, _ = wu.ShareAuthURL(ctx, kb.ID, callback+"/", "nonce-e2e", true)
	again, _, err := wu.ShareCallback(ctx, kb.ID, "c-zhang", stateOf(t, authURL), "nonce-e2e", "10.1.1.2")
	check(err)
	if again.ID != auth.ID || again.IP != "10.1.1.2" {
		t.Fatalf("second login must reuse the auth row: %+v", again)
	}
	if info, err := wu.ShareAuthInfo(ctx, kb.ID, auth.ID); err != nil || info.UnionID != "zhangsan" {
		t.Fatalf("auth info: %+v %v", info, err)
	}
	group := &domain.AuthGroup{Name: "研发-" + tag, KbID: kb.ID, AuthIDs: pq.Int64Array{int64(auth.ID)}, SourceType: consts.SourceTypeWeCom}
	check(db.WithContext(ctx).Create(group).Error)
	check(nodes.UpdateNodeGroupByKbIDAndNodeIds(ctx, kb.ID, []string{docID}, []int{int(group.ID)}, consts.NodePermNameAnswerable))
	authRepo := pgrepo.NewAuthRepo(db, logger, rdb)
	groupIDs, err := authRepo.GetAuthGroupIdsByAuthId(ctx, auth.ID)
	check(err)
	allowed, err := nodes.GetNodeAuthGroupIdsByNodeId(ctx, docID, consts.NodePermNameAnswerable)
	check(err)
	if len(groupIDs) != 1 || len(allowed) != 1 || groupIDs[0] != allowed[0] {
		t.Fatalf("permission check: user groups %v, node groups %v", groupIDs, allowed)
	}
	adminURL, err := wu.AdminAuthURL(ctx, "nonce-admin", false)
	check(err)
	loginCode, err := wu.AdminCallback(ctx, "c-boss", stateOf(t, adminURL))
	check(err)
	token, err := wu.AdminExchange(ctx, loginCode, "nonce-admin")
	check(err)
	if !strings.HasPrefix(token, "jwt-") {
		t.Fatalf("admin token %q", token)
	}
	defer func() { _ = db.Exec("DELETE FROM users WHERE account = ?", "wecom:boss").Error }()

	// 6. statistics
	for i := 0; i < 3; i++ {
		check(stats.CreateStatPage(ctx, &domain.StatPage{KBID: kb.ID, NodeID: docID, UserID: auth.ID, SessionID: "s", Scene: domain.StatPageSceneNodeDetail, IP: "10.1.1.1", BrowserName: "Chrome", BrowserOS: "Windows", RefererHost: "intranet", CreatedAt: time.Now()}))
	}
	check(stats.UpsertNodeStats(ctx, docID, 4))
	ns, err := nodes.GetNodeStatsByNodeId(ctx, kb.ID, docID)
	check(err)
	if ns.PV != 7 {
		t.Fatalf("pv: %d", ns.PV)
	}
	recent, err := stats.SumRecentVisits(ctx, kb.ID)
	check(err)
	if len(recent.Pages) != 1 || recent.Pages[docID] != 3 {
		t.Fatalf("hot pages: %+v", recent)
	}

	// 7. comments
	check(comments.CreateComment(ctx, &domain.Comment{ID: uuid.NewString(), KbID: kb.ID, NodeID: docID, Content: "写得好", Info: domain.CommentInfo{AuthUserID: auth.ID, UserName: "张三"}, Status: domain.CommentStatusAccepted, CreatedAt: time.Now()}))
	list, total, err := comments.GetCommentList(ctx, kb.ID, docID)
	check(err)
	if total != 1 || list[0].Info.UserName != "张三" {
		t.Fatalf("comments: %d %+v", total, list)
	}

	// 8. delete
	docIDs, err := nodes.Delete(ctx, kb.ID, []string{folderID})
	check(err)
	if len(docIDs) != 2 {
		t.Fatalf("doc ids to remove from the index: %v", docIDs)
	}
	check(kbRepo.DeleteKnowledgeBase(ctx, kb.ID))
	if _, err := kbRepo.GetKnowledgeBaseByID(ctx, kb.ID); err == nil {
		t.Fatal("knowledge base still exists")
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
