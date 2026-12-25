package pg

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/store/pg"
)

// MCPTokenRepo stores personal MCP tokens (table mcp_tokens). Nothing is
// cached: every MCP request reads its token here.
type MCPTokenRepo struct {
	db     *pg.DB
	logger *log.Logger
}

func NewMCPTokenRepo(db *pg.DB, logger *log.Logger) *MCPTokenRepo {
	return &MCPTokenRepo{db: db, logger: logger.WithModule("repo.pg.mcp_token")}
}

// Create inserts t unless its creator already has maxPerKB tokens on the
// same knowledge base (domain.ErrMCPTokenLimit) or maxPerUser tokens in
// all (domain.ErrMCPTokenUserLimit) that are neither revoked nor expired
// at now. The creator's account row is locked while counting, so
// concurrent creations cannot exceed the limits.
func (r *MCPTokenRepo) Create(ctx context.Context, t *domain.MCPToken, maxPerKB, maxPerUser int, now time.Time) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var ids []string
		if err := tx.Model(&domain.User{}).Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).
			Where("id = ?", t.UserID).Limit(1).Pluck("id", &ids).Error; err != nil {
			return fmt.Errorf("lock account: %w", err)
		}
		if len(ids) == 0 {
			return fmt.Errorf("account %s: %w", t.UserID, gorm.ErrRecordNotFound)
		}
		var n int64
		if err := tx.Model(&domain.MCPToken{}).
			Where("user_id = ? AND kb_id = ? AND revoked_at IS NULL AND expires_at > ?", t.UserID, t.KBID, now).
			Count(&n).Error; err != nil {
			return fmt.Errorf("count mcp tokens: %w", err)
		}
		if n >= int64(maxPerKB) {
			return domain.ErrMCPTokenLimit
		}
		if err := tx.Model(&domain.MCPToken{}).
			Where("user_id = ? AND revoked_at IS NULL AND expires_at > ?", t.UserID, now).
			Count(&n).Error; err != nil {
			return fmt.Errorf("count mcp tokens of the account: %w", err)
		}
		if n >= int64(maxPerUser) {
			return domain.ErrMCPTokenUserLimit
		}
		if err := tx.Create(t).Error; err != nil {
			return fmt.Errorf("create mcp token: %w", err)
		}
		return nil
	})
}

// GetAuthRow returns the token whose hash is tokenHash together with its
// creator's role, whether the knowledge base exists and the creator's
// permission on it, in one query; nil when no token has that hash.
func (r *MCPTokenRepo) GetAuthRow(ctx context.Context, tokenHash string) (*domain.MCPTokenAuthRow, error) {
	var rows []struct {
		domain.MCPToken
		FoundUserID *string `gorm:"column:found_user_id"`
		UserRole    *string `gorm:"column:user_role"`
		FoundKBID   *string `gorm:"column:found_kb_id"`
		KBPerm      *string `gorm:"column:kb_perm"`
	}
	err := r.db.WithContext(ctx).Table("mcp_tokens AS t").
		Select("t.*, u.id AS found_user_id, u.role AS user_role, kb.id AS found_kb_id, ku.perm AS kb_perm").
		Joins("LEFT JOIN users u ON u.id = t.user_id").
		Joins("LEFT JOIN knowledge_bases kb ON kb.id = t.kb_id").
		Joins("LEFT JOIN kb_users ku ON ku.kb_id = t.kb_id AND ku.user_id = t.user_id").
		Where("t.token_hash = ?", tokenHash).
		Limit(1).
		Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("get mcp token: %w", err)
	}
	if len(rows) == 0 {
		return nil, nil
	}
	row := rows[0]
	out := &domain.MCPTokenAuthRow{MCPToken: row.MCPToken, UserFound: row.FoundUserID != nil, KBFound: row.FoundKBID != nil}
	if row.UserRole != nil {
		out.UserRole = consts.UserRole(*row.UserRole)
	}
	if row.KBPerm != nil {
		out.KBPerm = consts.UserKBPermission(*row.KBPerm)
	}
	return out, nil
}

// listQuery selects tokens with the name of their knowledge base and the
// account and WeCom name of their creator, newest first.
func (r *MCPTokenRepo) listQuery(ctx context.Context, limit int) *gorm.DB {
	return r.db.WithContext(ctx).Table("mcp_tokens AS t").
		Select("t.*, COALESCE(kb.name, '') AS kb_name, COALESCE(u.account, '') AS user_account, COALESCE(ui.name, '') AS user_name").
		Joins("LEFT JOIN knowledge_bases kb ON kb.id = t.kb_id").
		Joins("LEFT JOIN users u ON u.id = t.user_id").
		Joins("LEFT JOIN user_identities ui ON ui.user_id = t.user_id AND ui.source_type = ?", consts.SourceTypeWeCom).
		Order("t.created_at DESC, t.id").
		Limit(limit)
}

// ListByUser returns the latest limit tokens created by userID, on every
// knowledge base, including revoked and expired ones.
func (r *MCPTokenRepo) ListByUser(ctx context.Context, userID string, limit int) ([]*domain.MCPTokenListItem, error) {
	var items []*domain.MCPTokenListItem
	if err := r.listQuery(ctx, limit).Where("t.user_id = ?", userID).Scan(&items).Error; err != nil {
		return nil, fmt.Errorf("list mcp tokens of user: %w", err)
	}
	return items, nil
}

// ListByKB returns the latest limit tokens of knowledge base kbID, of every
// creator, including revoked and expired ones.
func (r *MCPTokenRepo) ListByKB(ctx context.Context, kbID string, limit int) ([]*domain.MCPTokenListItem, error) {
	var items []*domain.MCPTokenListItem
	if err := r.listQuery(ctx, limit).Where("t.kb_id = ?", kbID).Scan(&items).Error; err != nil {
		return nil, fmt.Errorf("list mcp tokens of kb: %w", err)
	}
	return items, nil
}

// Revoke revokes token id at now on behalf of by. The token must belong to
// ownerID when it is not empty and to knowledge base kbID when it is not
// empty (at least one of them is required); otherwise, or when there is no
// such token, domain.ErrMCPTokenNotFound. Revoking a revoked token changes
// nothing and succeeds.
func (r *MCPTokenRepo) Revoke(ctx context.Context, id, ownerID, kbID, by string, now time.Time) error {
	if ownerID == "" && kbID == "" {
		return errors.New("revoke mcp token: owner or knowledge base required")
	}
	scope := func() *gorm.DB {
		q := r.db.WithContext(ctx).Model(&domain.MCPToken{}).Where("id = ?", id)
		if ownerID != "" {
			q = q.Where("user_id = ?", ownerID)
		}
		if kbID != "" {
			q = q.Where("kb_id = ?", kbID)
		}
		return q
	}
	res := scope().Where("revoked_at IS NULL").Updates(map[string]any{"revoked_at": now, "revoked_by": by})
	if res.Error != nil {
		return fmt.Errorf("revoke mcp token: %w", res.Error)
	}
	if res.RowsAffected > 0 {
		return nil
	}
	var n int64
	if err := scope().Count(&n).Error; err != nil {
		return fmt.Errorf("revoke mcp token: %w", err)
	}
	if n == 0 {
		return domain.ErrMCPTokenNotFound
	}
	return nil
}

// TouchLastUsed records a request of token id from ip at now, unless its
// last use was recorded at or after notBefore (another request or process
// recorded it meanwhile). It reports whether the row was written.
func (r *MCPTokenRepo) TouchLastUsed(ctx context.Context, id, ip string, now, notBefore time.Time) (bool, error) {
	return touchMCPKey(r.db.WithContext(ctx).Model(&domain.MCPToken{}), id, ip, now, notBefore)
}

func touchMCPKey(keys *gorm.DB, id, ip string, now, notBefore time.Time) (bool, error) {
	res := keys.Where("id = ? AND (last_used_at IS NULL OR last_used_at < ?)", id, notBefore).
		Updates(map[string]any{"last_used_at": now, "last_used_ip": ip})
	if res.Error != nil {
		return false, fmt.Errorf("touch mcp token: %w", res.Error)
	}
	return res.RowsAffected > 0, nil
}

// revokeMCPTokensTx revokes, on behalf of the system (revoked_by NULL), the
// tokens matching query that are not revoked yet: their creator left the
// knowledge base or the corp, lost the permission the token carries, was
// deleted, or the knowledge base was. Such tokens are refused anyway (every
// request re-checks the creator), but a token revoked here stays dead if its
// creator is added again or given the permission back later.
func revokeMCPTokensTx(tx *gorm.DB, query string, args ...any) error {
	if err := tx.Model(&domain.MCPToken{}).Where("revoked_at IS NULL").Where(query, args...).
		Update("revoked_at", time.Now()).Error; err != nil {
		return fmt.Errorf("revoke mcp tokens: %w", err)
	}
	return nil
}
