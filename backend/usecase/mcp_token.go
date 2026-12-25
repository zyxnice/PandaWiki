package usecase

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/repo/pg"
)

const (
	// MCPTokenPrefix starts every MCP token, so that the admin console can
	// refuse one before looking it up and people can recognise it.
	MCPTokenPrefix = "pwmcp_"
	// mcpTokenSecretBytes random bytes follow the prefix (base64url, 43
	// characters).
	mcpTokenSecretBytes = 32
	// mcpTokenShownPrefix characters of the token are kept to tell tokens
	// apart (the prefix and 8 characters of the secret).
	mcpTokenShownPrefix = len(MCPTokenPrefix) + 8

	// MCPTokenDefaultDays / MCPTokenMaxDays: validity of a new token.
	MCPTokenDefaultDays = 30
	MCPTokenMaxDays     = 90
	// MCPTokenMaxActive tokens per account and knowledge base may be valid
	// (neither revoked nor expired) at the same time.
	MCPTokenMaxActive = 5
	// MCPTokenMaxActivePerUser tokens per account, over all knowledge
	// bases, may be valid at the same time (each request reading its body
	// counts against its account, see handler/mcp).
	MCPTokenMaxActivePerUser = 10
	// mcpTokenListLimit: the newest tokens listed.
	mcpTokenListLimit = 200
	// mcpTokenTouchInterval: last_used_at / last_used_ip are written at most
	// this often per token, not on every request.
	mcpTokenTouchInterval = time.Minute
)

var mcpTokenLen = len(MCPTokenPrefix) + base64.RawURLEncoding.EncodedLen(mcpTokenSecretBytes)

// ErrMCPTokenRefused: the bearer is not a valid MCP token (unknown, revoked,
// expired, or its creator lost the account, the knowledge base or the
// permission). The reason is logged, not returned.
var ErrMCPTokenRefused = errors.New("mcp token refused")

// MCPTokenRefusedError is ErrMCPTokenRefused for a token that exists: whose
// it is and why it was refused (for the audit log).
type MCPTokenRefusedError struct {
	Refusal domain.MCPKeyRefusal
}

func (e *MCPTokenRefusedError) Error() string {
	return ErrMCPTokenRefused.Error() + ": " + e.Refusal.Reason
}

func (e *MCPTokenRefusedError) Is(target error) bool { return target == ErrMCPTokenRefused }

// IsMCPToken reports whether s looks like an MCP token (by its prefix).
func IsMCPToken(s string) bool { return strings.HasPrefix(s, MCPTokenPrefix) }

func hashMCPToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// newMCPKey returns a new random key that starts with prefix.
func newMCPKey(prefix string) (string, error) {
	secret := make([]byte, mcpTokenSecretBytes)
	if _, err := rand.Read(secret); err != nil {
		return "", fmt.Errorf("generate mcp key: %w", err)
	}
	return prefix + base64.RawURLEncoding.EncodeToString(secret), nil
}

type mcpTokenStore interface {
	Create(ctx context.Context, t *domain.MCPToken, maxPerKB, maxPerUser int, now time.Time) error
	GetAuthRow(ctx context.Context, tokenHash string) (*domain.MCPTokenAuthRow, error)
	ListByUser(ctx context.Context, userID string, limit int) ([]*domain.MCPTokenListItem, error)
	ListByKB(ctx context.Context, kbID string, limit int) ([]*domain.MCPTokenListItem, error)
	Revoke(ctx context.Context, id, ownerID, kbID, by string, now time.Time) error
	TouchLastUsed(ctx context.Context, id, ip string, now, notBefore time.Time) (bool, error)
}

type mcpTokenKBLookup interface {
	GetKnowledgeBaseByID(ctx context.Context, kbID string) (*domain.KnowledgeBase, error)
}

type mcpTokenPermLookup interface {
	ValidateKBPerm(kbId, userId string, perm consts.UserKBPermission) (bool, error)
}

// MCPTokenUsecase manages personal MCP tokens and decides on every MCP
// request whether its token is still valid. Token validity is never
// cached: removing, demoting or deleting the creator, or revoking the
// token, takes effect on the next request.
type MCPTokenUsecase struct {
	store  mcpTokenStore
	kbs    mcpTokenKBLookup
	perms  mcpTokenPermLookup
	logger *log.Logger
	now    func() time.Time
}

func NewMCPTokenUsecase(repo *pg.MCPTokenRepo, kbRepo *pg.KnowledgeBaseRepository, userAccess *pg.UserAccessRepository, logger *log.Logger) *MCPTokenUsecase {
	return newMCPTokenUsecase(repo, kbRepo, userAccess, logger)
}

func newMCPTokenUsecase(store mcpTokenStore, kbs mcpTokenKBLookup, perms mcpTokenPermLookup, logger *log.Logger) *MCPTokenUsecase {
	return &MCPTokenUsecase{store: store, kbs: kbs, perms: perms, logger: logger.WithModule("usecase.mcp_token"), now: time.Now}
}

// Create makes a token for userID (a signed-in account, never a token) on
// req.KBID. The permission may not exceed what userID has on the knowledge
// base now. The returned Token is the only copy of the secret.
func (u *MCPTokenUsecase) Create(ctx context.Context, userID string, req *domain.MCPTokenCreateReq) (*domain.MCPTokenCreateResp, error) {
	name := strings.TrimSpace(req.Name)
	if name == "" || len([]rune(name)) > 64 {
		return nil, errors.New("名称须为 1 到 64 个字")
	}
	if !domain.MCPTokenGrantable(req.Permission) {
		return nil, domain.ErrMCPTokenInvalidPerm
	}
	days := req.ExpiresInDays
	if days == 0 {
		days = MCPTokenDefaultDays
	}
	if days < 1 || days > MCPTokenMaxDays {
		return nil, domain.ErrMCPTokenInvalidValid
	}
	kb, err := u.kbs.GetKnowledgeBaseByID(ctx, req.KBID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, domain.ErrMCPTokenKBNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get knowledge base: %w", err)
	}
	if ok, err := u.MayCreate(userID, req); err != nil || !ok {
		u.logger.Info("mcp token refused: permission above the creator's", log.String("user_id", userID),
			log.String("kb_id", req.KBID), log.String("permission", string(req.Permission)), log.Any("error", err))
		return nil, domain.ErrMCPTokenPermission
	}

	token, err := newMCPKey(MCPTokenPrefix)
	if err != nil {
		return nil, err
	}
	now := u.now()
	t := &domain.MCPToken{
		ID:          uuid.NewString(),
		UserID:      userID,
		KBID:        req.KBID,
		Name:        name,
		TokenHash:   hashMCPToken(token),
		TokenPrefix: token[:mcpTokenShownPrefix],
		Permission:  req.Permission,
		ExpiresAt:   now.AddDate(0, 0, days),
		CreatedAt:   now,
	}
	if err := u.store.Create(ctx, t, MCPTokenMaxActive, MCPTokenMaxActivePerUser, now); err != nil {
		return nil, err
	}
	u.logger.Info("mcp token created", log.String("id", t.ID), log.String("user_id", userID),
		log.String("kb_id", t.KBID), log.String("permission", string(t.Permission)), log.Int("days", days))
	return &domain.MCPTokenCreateResp{
		MCPTokenListItem: domain.MCPTokenListItem{MCPToken: *t, KBName: kb.Name, Status: domain.MCPTokenStatusActive},
		Token:            token,
	}, nil
}

// MayCreate tells whether userID has the permission req asks for on the
// knowledge base now: a token cannot have more than its creator.
func (u *MCPTokenUsecase) MayCreate(userID string, req *domain.MCPTokenCreateReq) (bool, error) {
	return u.perms.ValidateKBPerm(req.KBID, userID, req.Permission)
}

func (u *MCPTokenUsecase) withStatus(items []*domain.MCPTokenListItem) []*domain.MCPTokenListItem {
	now := u.now()
	for _, it := range items {
		it.Status = it.MCPToken.Status(now)
	}
	return items
}

// ListMine lists the tokens userID created, on every knowledge base.
func (u *MCPTokenUsecase) ListMine(ctx context.Context, userID string) ([]*domain.MCPTokenListItem, error) {
	items, err := u.store.ListByUser(ctx, userID, mcpTokenListLimit)
	if err != nil {
		return nil, err
	}
	return u.withStatus(items), nil
}

// ListKB lists the tokens of every member on kbID (for its full-control
// members and system administrators).
func (u *MCPTokenUsecase) ListKB(ctx context.Context, kbID string) ([]*domain.MCPTokenListItem, error) {
	items, err := u.store.ListByKB(ctx, kbID, mcpTokenListLimit)
	if err != nil {
		return nil, err
	}
	return u.withStatus(items), nil
}

// Revoke revokes one of userID's own tokens.
func (u *MCPTokenUsecase) Revoke(ctx context.Context, userID, id string) error {
	if err := u.store.Revoke(ctx, id, userID, "", userID, u.now()); err != nil {
		return err
	}
	u.logger.Info("mcp token revoked by its creator", log.String("id", id), log.String("user_id", userID))
	return nil
}

// RevokeInKB revokes any token of kbID on behalf of by (a full-control
// member of kbID or a system administrator).
func (u *MCPTokenUsecase) RevokeInKB(ctx context.Context, by, kbID, id string) error {
	if err := u.store.Revoke(ctx, id, "", kbID, by, u.now()); err != nil {
		return err
	}
	u.logger.Info("mcp token revoked in its knowledge base", log.String("id", id), log.String("kb_id", kbID), log.String("by", by))
	return nil
}

// Authenticate returns the token raw stands for if it may be used now: it
// exists, is neither revoked nor expired, its creator's account and the
// knowledge base still exist, and the creator still has the token's
// permission there (system administrators have every permission). Anything
// else is ErrMCPTokenRefused; other errors mean the check could not be
// made. Whether the creator's WeCom member is still active is checked by
// the caller (the same check as for admin-console sessions).
func (u *MCPTokenUsecase) Authenticate(ctx context.Context, raw string) (*domain.MCPToken, error) {
	if !IsMCPToken(raw) || len(raw) != mcpTokenLen {
		return nil, ErrMCPTokenRefused
	}
	row, err := u.store.GetAuthRow(ctx, hashMCPToken(raw))
	if err != nil {
		return nil, err
	}
	if row == nil {
		u.logger.Info("mcp token refused", log.String("reason", "unknown token"))
		return nil, ErrMCPTokenRefused
	}
	refuse := func(reason, code string) (*domain.MCPToken, error) {
		u.logger.Info("mcp token refused", log.String("reason", reason),
			log.String("id", row.ID), log.String("user_id", row.UserID), log.String("kb_id", row.KBID))
		return nil, &MCPTokenRefusedError{Refusal: domain.MCPKeyRefusal{TokenID: row.ID, UserID: row.UserID, KBID: row.KBID, Reason: code}}
	}
	switch row.Status(u.now()) {
	case domain.MCPTokenStatusRevoked:
		return refuse("revoked", domain.MCPAuditReasonTokenRevoked)
	case domain.MCPTokenStatusExpired:
		return refuse("expired", domain.MCPAuditReasonTokenExpired)
	}
	if !row.UserFound {
		return refuse("account deleted", domain.MCPAuditReasonAccountInactive)
	}
	if !row.KBFound {
		return refuse("knowledge base deleted", domain.MCPAuditReasonKBDeleted)
	}
	if !domain.MCPTokenGrantable(row.Permission) {
		return refuse("permission not grantable", domain.MCPAuditReasonNoPermission)
	}
	if row.UserRole != consts.UserRoleAdmin && !domain.KBPermCovers(row.KBPerm, row.Permission) {
		return refuse("creator lacks the permission", domain.MCPAuditReasonNoPermission)
	}
	t := row.MCPToken
	return &t, nil
}

// Touch records that t was used from ip, at most once per
// mcpTokenTouchInterval (decided from the row just read, so most requests
// write nothing). A failure is logged and does not refuse the request.
func (u *MCPTokenUsecase) Touch(ctx context.Context, t *domain.MCPToken, ip string) {
	now := u.now()
	if t.LastUsedAt != nil && now.Sub(*t.LastUsedAt) < mcpTokenTouchInterval {
		return
	}
	if _, err := u.store.TouchLastUsed(ctx, t.ID, ip, now, now.Add(-mcpTokenTouchInterval)); err != nil {
		u.logger.Warn("record mcp token use failed", log.String("id", t.ID), log.Error(err))
	}
}
