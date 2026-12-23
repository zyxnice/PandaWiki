package usecase

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
)

type fakeMCPStore struct {
	created   []*domain.MCPToken
	createErr error
	rows      map[string]*domain.MCPTokenAuthRow // by hash
	touches   []time.Time
	notBefore []time.Time
}

func (f *fakeMCPStore) Create(_ context.Context, t *domain.MCPToken, maxPerKB, maxPerUser int, _ time.Time) error {
	if maxPerKB != MCPTokenMaxActive || maxPerUser != MCPTokenMaxActivePerUser {
		return errors.New("unexpected limit")
	}
	if f.createErr != nil {
		return f.createErr
	}
	f.created = append(f.created, t)
	return nil
}

func (f *fakeMCPStore) GetAuthRow(_ context.Context, h string) (*domain.MCPTokenAuthRow, error) {
	return f.rows[h], nil
}

func (f *fakeMCPStore) ListByUser(context.Context, string, int) ([]*domain.MCPTokenListItem, error) {
	return nil, nil
}

func (f *fakeMCPStore) ListByKB(context.Context, string, int) ([]*domain.MCPTokenListItem, error) {
	return nil, nil
}

func (f *fakeMCPStore) Revoke(context.Context, string, string, string, string, time.Time) error {
	return nil
}

func (f *fakeMCPStore) TouchLastUsed(_ context.Context, _, _ string, now, notBefore time.Time) (bool, error) {
	f.touches = append(f.touches, now)
	f.notBefore = append(f.notBefore, notBefore)
	return true, nil
}

type fakeMCPKBs map[string]bool

func (f fakeMCPKBs) GetKnowledgeBaseByID(_ context.Context, id string) (*domain.KnowledgeBase, error) {
	if !f[id] {
		return nil, gorm.ErrRecordNotFound
	}
	return &domain.KnowledgeBase{ID: id, Name: "库" + id}, nil
}

// fakeMCPPerms: permission per "kb/user"; "admin" users have every one
type fakeMCPPerms map[string]consts.UserKBPermission

func (f fakeMCPPerms) ValidateKBPerm(kb, user string, perm consts.UserKBPermission) (bool, error) {
	if user == "admin" {
		return true, nil
	}
	return domain.KBPermCovers(f[kb+"/"+user], perm), nil
}

func newTestMCPTokens(t *testing.T) (*MCPTokenUsecase, *fakeMCPStore, *bytes.Buffer, *time.Time) {
	t.Helper()
	var buf bytes.Buffer
	logger := &log.Logger{Logger: slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))}
	store := &fakeMCPStore{rows: map[string]*domain.MCPTokenAuthRow{}}
	u := newMCPTokenUsecase(store, fakeMCPKBs{"A": true}, fakeMCPPerms{
		"A/doc":  consts.UserKBPermissionDocManage,
		"A/full": consts.UserKBPermissionFullControl,
		"A/data": consts.UserKBPermissionDataOperate,
	}, logger)
	now := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	u.now = func() time.Time { return now }
	return u, store, &buf, &now
}

func TestMCPTokenCreate(t *testing.T) {
	u, store, logs, now := newTestMCPTokens(t)
	ctx := context.Background()
	req := func(perm consts.UserKBPermission, days int) *domain.MCPTokenCreateReq {
		return &domain.MCPTokenCreateReq{KBID: "A", Name: " 笔记本 ", Permission: perm, ExpiresInDays: days}
	}

	resp, err := u.Create(ctx, "doc", req(consts.UserKBPermissionDocManage, 0))
	if err != nil {
		t.Fatal(err)
	}
	tok := resp.Token
	if !strings.HasPrefix(tok, MCPTokenPrefix) || len(tok) != len(MCPTokenPrefix)+43 {
		t.Fatalf("token %q", tok)
	}
	stored := store.created[0]
	sum := sha256.Sum256([]byte(tok))
	if stored.TokenHash != hex.EncodeToString(sum[:]) || stored.TokenPrefix != tok[:14] || strings.Contains(stored.TokenPrefix, tok[14:]) {
		t.Fatalf("stored %+v", stored)
	}
	// nothing but the hash and the shown prefix is derived from the token
	for _, v := range []string{stored.ID, stored.Name, stored.UserID, stored.KBID, stored.TokenHash} {
		if strings.Contains(v, tok[len(MCPTokenPrefix):]) {
			t.Fatalf("token stored in %q", v)
		}
	}
	if stored.Name != "笔记本" || stored.UserID != "doc" || stored.KBID != "A" || !stored.ExpiresAt.Equal(now.AddDate(0, 0, 30)) {
		t.Fatalf("stored %+v", stored)
	}
	if resp.KBName != "库A" || resp.Status != domain.MCPTokenStatusActive {
		t.Fatalf("resp %+v", resp)
	}
	if strings.Contains(logs.String(), tok[len(MCPTokenPrefix):]) || strings.Contains(logs.String(), stored.TokenHash) {
		t.Fatalf("token in the logs: %s", logs)
	}

	if resp, err := u.Create(ctx, "full", req(consts.UserKBPermissionFullControl, 90)); err != nil || !resp.ExpiresAt.Equal(now.AddDate(0, 0, 90)) {
		t.Fatalf("90 days of full control: %+v %v", resp, err)
	}
	if _, err := u.Create(ctx, "admin", req(consts.UserKBPermissionFullControl, 1)); err != nil {
		t.Fatalf("system administrator: %v", err)
	}
	refusals := []struct {
		name string
		user string
		req  *domain.MCPTokenCreateReq
		want error
	}{
		{"above the creator's permission", "doc", req(consts.UserKBPermissionFullControl, 30), domain.ErrMCPTokenPermission},
		{"data operation member", "data", req(consts.UserKBPermissionDocManage, 30), domain.ErrMCPTokenPermission},
		{"not a member", "other", req(consts.UserKBPermissionDocManage, 30), domain.ErrMCPTokenPermission},
		{"data operation token", "full", req(consts.UserKBPermissionDataOperate, 30), domain.ErrMCPTokenInvalidPerm},
		{"empty permission", "full", req("", 30), domain.ErrMCPTokenInvalidPerm},
		{"91 days", "full", req(consts.UserKBPermissionDocManage, 91), domain.ErrMCPTokenInvalidValid},
		{"negative days", "full", req(consts.UserKBPermissionDocManage, -1), domain.ErrMCPTokenInvalidValid},
		{"missing knowledge base", "admin", &domain.MCPTokenCreateReq{KBID: "B", Name: "x", Permission: consts.UserKBPermissionDocManage}, domain.ErrMCPTokenKBNotFound},
	}
	for _, c := range refusals {
		if _, err := u.Create(ctx, c.user, c.req); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", c.name, err, c.want)
		}
	}
	if _, err := u.Create(ctx, "doc", &domain.MCPTokenCreateReq{KBID: "A", Name: "   ", Permission: consts.UserKBPermissionDocManage}); err == nil {
		t.Error("blank name accepted")
	}
	store.createErr = domain.ErrMCPTokenLimit
	if _, err := u.Create(ctx, "doc", req(consts.UserKBPermissionDocManage, 30)); !errors.Is(err, domain.ErrMCPTokenLimit) {
		t.Errorf("limit: %v", err)
	}
	if len(store.created) != 3 {
		t.Fatalf("%d tokens created", len(store.created))
	}
}

func TestMCPTokenAuthenticate(t *testing.T) {
	u, store, logs, now := newTestMCPTokens(t)
	ctx := context.Background()
	add := func(perm consts.UserKBPermission, row domain.MCPTokenAuthRow) string {
		tok := MCPTokenPrefix + strings.Repeat("x", 42) + string(rune('a'+len(store.rows)))
		row.ID = "t" + tok[len(tok)-1:]
		row.Permission = perm
		if row.ExpiresAt.IsZero() {
			row.ExpiresAt = now.Add(time.Hour)
		}
		store.rows[hashMCPToken(tok)] = &row
		return tok
	}
	member := func(have consts.UserKBPermission) domain.MCPTokenAuthRow {
		return domain.MCPTokenAuthRow{UserFound: true, UserRole: consts.UserRoleUser, KBFound: true, KBPerm: have}
	}
	revokedAt := now.Add(-time.Minute)
	admin := domain.MCPTokenAuthRow{UserFound: true, UserRole: consts.UserRoleAdmin, KBFound: true}
	cases := []struct {
		name string
		tok  string
		ok   bool
	}{
		{"doc token of a doc member", add(consts.UserKBPermissionDocManage, member(consts.UserKBPermissionDocManage)), true},
		{"doc token of a full member", add(consts.UserKBPermissionDocManage, member(consts.UserKBPermissionFullControl)), true},
		{"full token of a full member", add(consts.UserKBPermissionFullControl, member(consts.UserKBPermissionFullControl)), true},
		{"full token of a system administrator", add(consts.UserKBPermissionFullControl, admin), true},
		{"full token of a member demoted to doc", add(consts.UserKBPermissionFullControl, member(consts.UserKBPermissionDocManage)), false},
		{"doc token of a member demoted to data", add(consts.UserKBPermissionDocManage, member(consts.UserKBPermissionDataOperate)), false},
		{"token of a member removed from the knowledge base", add(consts.UserKBPermissionDocManage, member("")), false},
		{"token of a deleted account", add(consts.UserKBPermissionDocManage, domain.MCPTokenAuthRow{KBFound: true, KBPerm: consts.UserKBPermissionDocManage}), false},
		{"token of a deleted knowledge base", add(consts.UserKBPermissionFullControl, domain.MCPTokenAuthRow{UserFound: true, UserRole: consts.UserRoleAdmin}), false},
		{"data token (never grantable)", add(consts.UserKBPermissionDataOperate, member(consts.UserKBPermissionFullControl)), false},
		{"revoked token", add(consts.UserKBPermissionDocManage, func() domain.MCPTokenAuthRow {
			r := member(consts.UserKBPermissionDocManage)
			r.RevokedAt = &revokedAt
			return r
		}()), false},
		{"expired token", add(consts.UserKBPermissionDocManage, func() domain.MCPTokenAuthRow {
			r := member(consts.UserKBPermissionDocManage)
			r.ExpiresAt = *now
			return r
		}()), false},
		{"unknown token", MCPTokenPrefix + strings.Repeat("y", 43), false},
		{"too short", MCPTokenPrefix + "abc", false},
		{"API token", strings.Repeat("a", 49), false},
		{"JWT", "eyJhbGciOiJIUzI1NiJ9.eyJpZCI6IngifQ.sig", false},
	}
	for _, c := range cases {
		got, err := u.Authenticate(ctx, c.tok)
		if c.ok != (err == nil) {
			t.Errorf("%s: %+v, %v", c.name, got, err)
		}
		if !c.ok && !errors.Is(err, ErrMCPTokenRefused) {
			t.Errorf("%s: %v is not a refusal", c.name, err)
		}
	}
	for _, c := range cases {
		if strings.Contains(logs.String(), c.tok) {
			t.Fatalf("token %q in the logs", c.tok)
		}
	}
}

func TestMCPTokenTouchIsThrottled(t *testing.T) {
	u, store, _, now := newTestMCPTokens(t)
	ctx := context.Background()
	tok := &domain.MCPToken{ID: "t1"}
	u.Touch(ctx, tok, "203.0.113.1") // never used
	recent := now.Add(-59 * time.Second)
	tok.LastUsedAt = &recent
	u.Touch(ctx, tok, "203.0.113.1") // used within the last minute: no write
	old := now.Add(-time.Minute)
	tok.LastUsedAt = &old
	u.Touch(ctx, tok, "203.0.113.1")
	if len(store.touches) != 2 {
		t.Fatalf("%d writes, want 2", len(store.touches))
	}
	if !store.notBefore[1].Equal(now.Add(-time.Minute)) {
		t.Fatalf("notBefore %v", store.notBefore[1])
	}
}
