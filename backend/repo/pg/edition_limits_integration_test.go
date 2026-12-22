//go:build integration

// Community-edition quantity caps (knowledge bases, documents per knowledge
// base, admins) are lifted in this fork. Run against a real Postgres (or
// MySQL with PW_IT_MYSQL_DSN, see newIntegrationDB):
//
//	PW_IT_PG_DSN="host=127.0.0.1 port=5432 user=pw password=pw dbname=pw sslmode=disable" \
//	go test -tags integration ./repo/pg -run Integration -v
package pg

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/store/pg"
)

func newEditionLimitsDB(t *testing.T) *pg.DB {
	t.Helper()
	return newIntegrationDB(t)
}

// fakeCaddyAdmin accepts every config push on a unix socket and counts them.
func fakeCaddyAdmin(t *testing.T) (string, *int) {
	t.Helper()
	dir, err := os.MkdirTemp("", "cdy") // unix socket paths are short on macOS
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	loads := new(int)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/load" {
			*loads++
		}
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return sock, loads
}

func TestIntegrationEditionLimitsLifted(t *testing.T) {
	db := newEditionLimitsDB(t)
	logger := &log.Logger{Logger: slog.Default()}
	ctx := context.Background() // no injected license limitation: community defaults
	limits := domain.GetBaseEditionLimitation(ctx)
	tag := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]

	// --- admins: upstream community edition allows exactly one user ---
	users := NewUserRepository(db, logger)
	var adminID string
	for i := range 3 {
		u := &domain.User{
			ID:       uuid.NewString(),
			Account:  fmt.Sprintf("it-limits-%s-%d", tag, i),
			Password: "Passw0rd!",
			Role:     consts.UserRoleAdmin,
		}
		if err := users.CreateUser(ctx, u, consts.LicenseEditionFree); err != nil {
			t.Fatalf("create admin #%d: %v", i+1, err)
		}
		if i == 0 {
			adminID = u.ID
		}
	}
	t.Cleanup(func() { db.Exec("DELETE FROM users WHERE account LIKE ?", "it-limits-"+tag+"-%") })

	// --- knowledge bases: upstream community edition allows exactly one ---
	sock, loads := fakeCaddyAdmin(t)
	kbRepo := NewKnowledgeBaseRepository(db, &config.Config{CaddyAPI: sock}, logger, nil)
	initialLoads := *loads // the constructor pushes once when the database already has knowledge bases
	authCtx := context.WithValue(ctx, domain.CtxAuthInfoKey, &domain.CtxAuthInfo{UserId: adminID})
	kbIDs := make([]string, 0, 3)
	t.Cleanup(func() {
		db.Exec("DELETE FROM nodes WHERE kb_id IN ?", kbIDs)
		db.Exec("DELETE FROM navs WHERE kb_id IN ?", kbIDs)
		db.Exec("DELETE FROM apps WHERE kb_id IN ?", kbIDs)
		db.Exec("DELETE FROM knowledge_bases WHERE id IN ?", kbIDs)
	})
	for i := range 3 {
		kb := &domain.KnowledgeBase{
			ID:   uuid.NewString(),
			Name: fmt.Sprintf("it-limits-%d", i),
			AccessSettings: domain.AccessSettings{
				Ports: []int{80},
				Hosts: []string{fmt.Sprintf("kb%d-%s.example.com", i, tag)},
			},
		}
		kbIDs = append(kbIDs, kb.ID)
		if err := kbRepo.CreateKnowledgeBase(authCtx, limits.MaxKb, kb); err != nil {
			t.Fatalf("create knowledge base #%d: %v", i+1, err)
		}
	}
	if *loads-initialLoads != 3 {
		t.Errorf("caddy config pushed %d times, want 3", *loads-initialLoads)
	}

	// a host+port that is already taken is still rejected
	dup := &domain.KnowledgeBase{
		ID:             uuid.NewString(),
		Name:           "it-limits-dup",
		AccessSettings: domain.AccessSettings{Ports: []int{80}, Hosts: []string{"kb0-" + tag + ".example.com"}},
	}
	if err := kbRepo.CreateKnowledgeBase(authCtx, limits.MaxKb, dup); !errors.Is(err, domain.ErrPortHostAlreadyExists) {
		t.Fatalf("duplicate host: got %v, want ErrPortHostAlreadyExists", err)
	}

	// --- documents: upstream community edition allows 300 per knowledge base ---
	nodes := NewNodeRepository(db, logger)
	navOf := map[string]string{} // documents need a nav of their knowledge base
	for _, kbID := range kbIDs {
		navOf[kbID] = uuid.NewString()
		if err := db.Create(&domain.Nav{ID: navOf[kbID], KbID: kbID, Name: "nav-it"}).Error; err != nil {
			t.Fatal(err)
		}
	}
	newNode := func(kbID string, i, maxNode int) error {
		_, err := nodes.Create(ctx, &domain.CreateNodeReq{
			KBID:    kbID,
			NavId:   navOf[kbID],
			Type:    domain.NodeTypeDocument,
			Name:    fmt.Sprintf("doc-%d", i),
			MaxNode: maxNode,
		}, adminID)
		return err
	}
	for i := range 305 {
		if err := newNode(kbIDs[0], i, limits.MaxNode); err != nil {
			t.Fatalf("create document #%d: %v", i+1, err)
		}
	}
	var count int64
	db.Raw("SELECT count(*) FROM nodes WHERE kb_id = ?", kbIDs[0]).Scan(&count)
	if count != 305 {
		t.Fatalf("documents in kb = %d, want 305", count)
	}

	// an explicitly injected cap (closed-source license module) is still enforced
	for i := range 2 {
		if err := newNode(kbIDs[1], i, 2); err != nil {
			t.Fatalf("create document #%d under cap: %v", i+1, err)
		}
	}
	if err := newNode(kbIDs[1], 2, 2); !errors.Is(err, domain.ErrMaxNodeLimitReached) {
		t.Fatalf("over an injected cap: got %v, want ErrMaxNodeLimitReached", err)
	}
}
