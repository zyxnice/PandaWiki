package pg

import (
	"context"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/store/pg"
)

// MCPReaderRepo stores the read-only MCP keys of readers and the switch of
// each knowledge base (mcp_reader_tokens, mcp_reader_settings). Nothing is
// cached.
type MCPReaderRepo struct {
	db     *pg.DB
	logger *log.Logger
}

func NewMCPReaderRepo(db *pg.DB, logger *log.Logger) *MCPReaderRepo {
	return &MCPReaderRepo{db: db, logger: logger.WithModule("repo.pg.mcp_reader")}
}

// readerJoin finds the visitor identity of key t, only if it still belongs to
// the same person: MySQL 5.7 can hand out the id of a deleted one again.
const readerJoin = "LEFT JOIN auths a ON a.id = t.auth_id AND a.kb_id = t.kb_id AND a.union_id = t.wecom_userid AND a.source_type = '" + string(consts.SourceTypeWeCom) + "'"

// ofReader limits a query to the keys of r.
func ofReader(q *gorm.DB, r domain.MCPReader) *gorm.DB {
	return q.Where("kb_id = ? AND auth_id = ? AND wecom_userid = ?", r.KBID, r.AuthID, r.WecomUserID)
}

// Create inserts t unless its reader already has limit keys that are neither
// revoked nor expired at now (domain.ErrMCPReaderKeyLimit). The reader's
// identity is locked while counting, so concurrent creations cannot exceed the
// limit, and AuthRepo.DeleteAuth revokes what was created before it.
func (r *MCPReaderRepo) Create(ctx context.Context, t *domain.MCPReaderToken, limit int, now time.Time) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var ids []uint
		if err := tx.Model(&domain.Auth{}).Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).
			Where("id = ? AND kb_id = ? AND union_id = ? AND source_type = ?", t.AuthID, t.KBID, t.WecomUserID, consts.SourceTypeWeCom).
			Limit(1).Pluck("id", &ids).Error; err != nil {
			return fmt.Errorf("lock reader: %w", err)
		}
		if len(ids) == 0 {
			return domain.ErrMCPReaderNotSignedIn
		}
		var n int64
		if err := ofReader(tx.Model(&domain.MCPReaderToken{}), domain.MCPReader{KBID: t.KBID, AuthID: t.AuthID, WecomUserID: t.WecomUserID}).
			Where("revoked_at IS NULL AND expires_at > ?", now).Count(&n).Error; err != nil {
			return fmt.Errorf("count reader keys: %w", err)
		}
		if n >= int64(limit) {
			return domain.ErrMCPReaderKeyLimit
		}
		if err := pg.HideParams(tx).Create(t).Error; err != nil {
			return fmt.Errorf("create reader key: %w", err)
		}
		return nil
	})
}

// GetAuthRow returns the key whose hash is tokenHash with what deciding on a
// request needs; nil when no key has that hash.
func (r *MCPReaderRepo) GetAuthRow(ctx context.Context, tokenHash string) (*domain.MCPReaderAuthRow, error) {
	var rows []struct {
		domain.MCPReaderToken
		FoundAuthID *uint                  `gorm:"column:found_auth_id"`
		Enabled     *bool                  `gorm:"column:enabled"`
		FoundKBID   *string                `gorm:"column:found_kb_id"`
		Access      *domain.AccessSettings `gorm:"column:access_settings"`
	}
	err := pg.HideParams(r.db.WithContext(ctx)).Table("mcp_reader_tokens AS t").
		Select("t.*, a.id AS found_auth_id, s.enabled, kb.id AS found_kb_id, kb.access_settings").
		Joins(readerJoin).
		Joins("LEFT JOIN knowledge_bases kb ON kb.id = t.kb_id").
		Joins("LEFT JOIN mcp_reader_settings s ON s.kb_id = t.kb_id").
		Where("t.token_hash = ?", tokenHash).
		Limit(1).Find(&rows).Error // not Scan, see HideParams
	if err != nil {
		return nil, fmt.Errorf("get reader key: %w", err)
	}
	if len(rows) == 0 {
		return nil, nil
	}
	row := rows[0]
	out := &domain.MCPReaderAuthRow{MCPReaderToken: row.MCPReaderToken, ReaderFound: row.FoundAuthID != nil, Enabled: row.Enabled != nil && *row.Enabled}
	if row.FoundKBID != nil {
		out.Access = row.Access
	}
	return out, nil
}

// listQuery selects keys with the name of their reader, those usable at now
// first, then the newest.
func (r *MCPReaderRepo) listQuery(ctx context.Context, now time.Time) *gorm.DB {
	return r.db.WithContext(ctx).Table("mcp_reader_tokens AS t").
		Select("t.*, COALESCE(" + r.db.JSONText("a.user_info", "username") + ", '') AS reader_name").
		Joins(readerJoin).
		Order(clause.OrderBy{Expression: clause.Expr{
			SQL:  "CASE WHEN t.revoked_at IS NULL AND t.expires_at > ? THEN 0 ELSE 1 END, t.created_at DESC, t.id",
			Vars: []any{now},
		}})
}

// ListByReader returns up to limit keys of reader, including revoked and
// expired ones.
func (r *MCPReaderRepo) ListByReader(ctx context.Context, reader domain.MCPReader, limit int, now time.Time) ([]*domain.MCPReaderTokenItem, error) {
	items := []*domain.MCPReaderTokenItem{}
	if err := r.listQuery(ctx, now).
		Where("t.kb_id = ? AND t.auth_id = ? AND t.wecom_userid = ?", reader.KBID, reader.AuthID, reader.WecomUserID).
		Limit(limit).Scan(&items).Error; err != nil {
		return nil, fmt.Errorf("list keys of reader: %w", err)
	}
	return items, nil
}

// ListByKB returns one page of the keys of every reader of kbID, how many
// there are, and how many of them are usable at now.
func (r *MCPReaderRepo) ListByKB(ctx context.Context, kbID string, p domain.Pager, now time.Time) (*domain.MCPReaderKBKeysResp, error) {
	resp := &domain.MCPReaderKBKeysResp{Data: []*domain.MCPReaderTokenItem{}}
	all := r.db.WithContext(ctx).Model(&domain.MCPReaderToken{}).Where("kb_id = ?", kbID).Session(&gorm.Session{})
	if err := all.Count(&resp.Total).Error; err != nil {
		return nil, fmt.Errorf("count reader keys of kb: %w", err)
	}
	if err := all.Where("revoked_at IS NULL AND expires_at > ?", now).Count(&resp.Active).Error; err != nil {
		return nil, fmt.Errorf("count usable reader keys of kb: %w", err)
	}
	if err := r.listQuery(ctx, now).Where("t.kb_id = ?", kbID).
		Offset(p.Offset()).Limit(p.Limit()).Scan(&resp.Data).Error; err != nil {
		return nil, fmt.Errorf("list reader keys of kb: %w", err)
	}
	return resp, nil
}

// revoke revokes key id among those scope selects; revoking a revoked one
// changes nothing and succeeds. domain.ErrMCPReaderKeyNotFound when scope does
// not contain it.
func (r *MCPReaderRepo) revoke(ctx context.Context, scope func(*gorm.DB) *gorm.DB, id, by string, now time.Time) error {
	q := func() *gorm.DB {
		return scope(r.db.WithContext(ctx).Model(&domain.MCPReaderToken{})).Where("id = ?", id)
	}
	res := q().Where("revoked_at IS NULL").Updates(map[string]any{"revoked_at": now, "revoked_by": by})
	if res.Error != nil {
		return fmt.Errorf("revoke reader key: %w", res.Error)
	}
	if res.RowsAffected > 0 {
		return nil
	}
	var n int64
	if err := q().Count(&n).Error; err != nil {
		return fmt.Errorf("revoke reader key: %w", err)
	}
	if n == 0 {
		return domain.ErrMCPReaderKeyNotFound
	}
	return nil
}

// RevokeOwn revokes key id of reader.
func (r *MCPReaderRepo) RevokeOwn(ctx context.Context, reader domain.MCPReader, id, by string, now time.Time) error {
	return r.revoke(ctx, func(q *gorm.DB) *gorm.DB { return ofReader(q, reader) }, id, by, now)
}

// RevokeInKB revokes key id of any reader of kbID.
func (r *MCPReaderRepo) RevokeInKB(ctx context.Context, kbID, id, by string, now time.Time) error {
	return r.revoke(ctx, func(q *gorm.DB) *gorm.DB { return q.Where("kb_id = ?", kbID) }, id, by, now)
}

// RevokeAll revokes every key of kbID.
func (r *MCPReaderRepo) RevokeAll(ctx context.Context, kbID, by string, now time.Time) error {
	if err := r.db.WithContext(ctx).Model(&domain.MCPReaderToken{}).Where("kb_id = ? AND revoked_at IS NULL", kbID).
		Updates(map[string]any{"revoked_at": now, "revoked_by": by}).Error; err != nil {
		return fmt.Errorf("revoke reader keys of kb: %w", err)
	}
	return nil
}

// TouchLastUsed: see MCPTokenRepo.TouchLastUsed.
func (r *MCPReaderRepo) TouchLastUsed(ctx context.Context, id, ip string, now, notBefore time.Time) (bool, error) {
	return touchMCPKey(r.db.WithContext(ctx).Model(&domain.MCPReaderToken{}), id, ip, now, notBefore)
}

// Enabled reports whether readers of kbID may use their keys (no row = no).
func (r *MCPReaderRepo) Enabled(ctx context.Context, kbID string) (bool, error) {
	var on []bool
	if err := r.db.WithContext(ctx).Model(&domain.MCPReaderSetting{}).Where("kb_id = ?", kbID).Limit(1).
		Pluck("enabled", &on).Error; err != nil {
		return false, fmt.Errorf("get mcp reader setting: %w", err)
	}
	return len(on) > 0 && on[0], nil
}

// SetEnabled switches kbID on or off; gorm.ErrRecordNotFound when there is no
// such knowledge base.
func (r *MCPReaderRepo) SetEnabled(ctx context.Context, kbID string, enabled bool, by string, now time.Time) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// a deletion at the same time must not leave a setting behind
		if err := lockNodeTreeTx(tx, kbID); err != nil {
			return err
		}
		return tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "kb_id"}},
			DoUpdates: clause.AssignmentColumns([]string{"enabled", "updated_by", "updated_at"}),
		}).Create(&domain.MCPReaderSetting{KBID: kbID, Enabled: enabled, UpdatedBy: by, UpdatedAt: now}).Error
	})
}

// revokeMCPReaderTokensTx revokes, on behalf of the system (revoked_by NULL),
// the reader keys matching query that are not revoked yet. It runs after the
// identities they belong to are deleted: MCPReaderRepo.Create holds those
// while it inserts.
func revokeMCPReaderTokensTx(tx *gorm.DB, query string, args ...any) error {
	if err := tx.Model(&domain.MCPReaderToken{}).Where("revoked_at IS NULL").Where(query, args...).
		Update("revoked_at", time.Now()).Error; err != nil {
		return fmt.Errorf("revoke reader keys: %w", err)
	}
	return nil
}
