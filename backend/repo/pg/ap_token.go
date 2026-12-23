package pg

import (
	"context"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/store/cache"
	"github.com/chaitin/panda-wiki/store/pg"
)

// APITokenRepo stores the API tokens of the admin console's API (tables
// api_tokens and api_token_uses). Nothing is cached: every request with a
// token reads it here, so changing or deleting one takes effect on the next
// request, and no concurrent request can write an old copy back.
type APITokenRepo struct {
	db     *pg.DB
	logger *log.Logger
	cache  *cache.Cache
}

func NewAPITokenRepo(db *pg.DB, logger *log.Logger, cache *cache.Cache) *APITokenRepo {
	return &APITokenRepo{
		db:     db,
		logger: logger,
		cache:  cache,
	}
}

// apiTokenCreatorPerm is the creator's current permission on the token's
// knowledge base; needs the joins of apiTokenJoins.
const apiTokenCreatorPerm = "CASE WHEN kb.id IS NULL OR u.id IS NULL THEN '' WHEN u.role = ? THEN ? ELSE COALESCE(ku.perm, '') END AS creator_perm"

func apiTokenJoins(tx *gorm.DB) *gorm.DB {
	return tx.Table("api_tokens AS t").
		Joins("LEFT JOIN users u ON u.id = t.user_id").
		Joins("LEFT JOIN knowledge_bases kb ON kb.id = t.kb_id").
		Joins("LEFT JOIN kb_users ku ON ku.kb_id = t.kb_id AND ku.user_id = t.user_id").
		Joins("LEFT JOIN api_token_uses us ON us.token_id = t.id")
}

// GetAuthRow returns the token a request carries as raw, with its creator's
// current permission on the knowledge base and its last use, in one query;
// nil when there is no such token.
func (r *APITokenRepo) GetAuthRow(ctx context.Context, raw string) (*domain.APITokenAuthRow, error) {
	if strings.Contains(raw, ".") {
		// no token has a dot, but the stored form of a hashed one does: what
		// is read from the database must not work as a token
		return nil, nil
	}
	var rows []domain.APITokenAuthRow
	// the parameter is the token itself when it was made by an older build
	err := apiTokenJoins(pg.HideParams(r.db.WithContext(ctx))).
		Select("t.*, us.last_used_at, "+apiTokenCreatorPerm, consts.UserRoleAdmin, consts.UserKBPermissionFullControl).
		Where("t.token = ?", domain.StoredAPIToken(raw)).
		Limit(1).
		Find(&rows).Error // not Scan, see HideParams
	if err != nil {
		return nil, fmt.Errorf("get api token: %w", err)
	}
	if len(rows) == 0 {
		return nil, nil
	}
	return &rows[0], nil
}

// Create inserts t unless its knowledge base already has maxPerKB tokens
// (domain.ErrAPITokenLimit) or its creator no longer has t.Permission there
// (domain.ErrAPITokenPermission). The knowledge base and the membership are
// locked, so concurrent creations cannot exceed the limit, and a member
// removed at the same time either loses the new token too or gets none.
func (r *APITokenRepo) Create(ctx context.Context, t *domain.APIToken, maxPerKB int) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockNodeTreeTx(tx, t.KbId); err != nil {
			return err
		}
		perm, err := lockCreatorPermTx(tx, t.KbId, t.UserID)
		if err != nil {
			return err
		}
		if !domain.KBPermCovers(perm, t.Permission) {
			return domain.ErrAPITokenPermission
		}
		var n int64
		if err := tx.Model(&domain.APIToken{}).Where("kb_id = ?", t.KbId).Count(&n).Error; err != nil {
			return fmt.Errorf("count api tokens: %w", err)
		}
		if n >= int64(maxPerKB) {
			return domain.ErrAPITokenLimit
		}
		if err := tx.Create(t).Error; err != nil {
			return fmt.Errorf("create api token: %w", err)
		}
		return nil
	})
}

// lockCreatorPermTx returns userID's permission on kbID (full control for a
// system administrator, empty when not a member) and locks the membership
// for the rest of the transaction.
func lockCreatorPermTx(tx *gorm.DB, kbID, userID string) (consts.UserKBPermission, error) {
	var roles []consts.UserRole
	if err := tx.Model(&domain.User{}).Where("id = ?", userID).Limit(1).Pluck("role", &roles).Error; err != nil {
		return "", fmt.Errorf("get creator role: %w", err)
	}
	if len(roles) == 0 {
		return consts.UserKBPermissionNull, nil
	}
	if roles[0] == consts.UserRoleAdmin {
		return consts.UserKBPermissionFullControl, nil
	}
	// Locked by its id, not by kb_id and user_id: InnoDB would then lock the
	// entry of that index before the row, while deleting the memberships of an
	// account (by user_id alone) takes the row first, and the two could
	// deadlock.
	var ids []int64
	if err := tx.Model(&domain.KBUsers{}).Where("kb_id = ? AND user_id = ?", kbID, userID).Limit(1).Pluck("id", &ids).Error; err != nil {
		return "", fmt.Errorf("get creator membership: %w", err)
	}
	if len(ids) == 0 {
		return consts.UserKBPermissionNull, nil
	}
	var perms []consts.UserKBPermission
	if err := tx.Model(&domain.KBUsers{}).Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).
		Where("id = ?", ids[0]).Limit(1).Pluck("perm", &perms).Error; err != nil {
		return "", fmt.Errorf("get creator permission: %w", err)
	}
	if len(perms) == 0 {
		return consts.UserKBPermissionNull, nil
	}
	return perms[0], nil
}

// ListByKB returns the newest limit tokens of kbID, of every creator.
func (r *APITokenRepo) ListByKB(ctx context.Context, kbID string, limit int) ([]*domain.APITokenListRow, error) {
	var rows []*domain.APITokenListRow
	err := apiTokenJoins(r.db.WithContext(ctx)).
		Select("t.*, us.last_used_at, COALESCE(us.last_used_ip, '') AS last_used_ip, COALESCE(u.account, '') AS user_account, COALESCE(ui.name, '') AS user_name, "+
			apiTokenCreatorPerm, consts.UserRoleAdmin, consts.UserKBPermissionFullControl).
		Joins("LEFT JOIN user_identities ui ON ui.user_id = t.user_id AND ui.source_type = ?", consts.SourceTypeWeCom).
		Where("t.kb_id = ?", kbID).
		Order("t.created_at DESC, t.id").
		Limit(limit).
		Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("list api tokens: %w", err)
	}
	return rows, nil
}

// Update changes the name and / or the permission (nil: unchanged) of token
// id of kbID at now. The permission may not exceed what the token's creator
// has now (domain.ErrAPITokenPermission). domain.ErrAPITokenNotFound when
// kbID has no such token.
func (r *APITokenRepo) Update(ctx context.Context, kbID, id string, name *string, perm *consts.UserKBPermission, now time.Time) error {
	var stored string
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var creator consts.UserKBPermission
		if perm != nil {
			// the creator's membership before the token, the order in which
			// removing a member takes them; the other order can deadlock.
			// The creator of a token never changes, the rest is read again
			// once the token is locked.
			t, err := getAPITokenTx(tx, kbID, id)
			if err != nil {
				return err
			}
			if creator, err = lockCreatorPermTx(tx, kbID, t.UserID); err != nil {
				return err
			}
		}
		t, err := lockAPITokenTx(tx, kbID, id)
		if err != nil {
			return err
		}
		stored = t.Token
		updates := map[string]any{"updated_at": now}
		if name != nil {
			updates["name"] = *name
		}
		if perm != nil && *perm != t.Permission {
			if !domain.KBPermCovers(creator, *perm) {
				return domain.ErrAPITokenPermission
			}
			updates["permission"] = *perm
		}
		if err := tx.Model(&domain.APIToken{}).Where("id = ?", id).Updates(updates).Error; err != nil {
			return fmt.Errorf("update api token: %w", err)
		}
		return nil
	})
	if err != nil {
		return err
	}
	r.dropOldCache(ctx, stored)
	return nil
}

// Delete deletes token id of kbID; domain.ErrAPITokenNotFound when kbID has
// no such token.
func (r *APITokenRepo) Delete(ctx context.Context, kbID, id string) error {
	var stored string
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		t, err := lockAPITokenTx(tx, kbID, id)
		if err != nil {
			return err
		}
		stored = t.Token
		return deleteAPITokensTx(tx, "id = ?", id)
	})
	if err != nil {
		return err
	}
	r.dropOldCache(ctx, stored)
	return nil
}

func lockAPITokenTx(tx *gorm.DB, kbID, id string) (*domain.APIToken, error) {
	return getAPITokenTx(tx.Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}), kbID, id)
}

func getAPITokenTx(tx *gorm.DB, kbID, id string) (*domain.APIToken, error) {
	var rows []domain.APIToken
	if err := tx.Where("id = ? AND kb_id = ?", id, kbID).Limit(1).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("get api token: %w", err)
	}
	if len(rows) == 0 {
		return nil, domain.ErrAPITokenNotFound
	}
	return &rows[0], nil
}

// dropOldCache removes the copy an older image kept in Redis for up to 30
// minutes under the unhashed token (this build neither reads nor writes
// it), so that going back to that image does not bring back a token changed
// or deleted here.
func (r *APITokenRepo) dropOldCache(ctx context.Context, stored string) {
	if _, legacy := domain.APITokenTail(stored); !legacy || r.cache == nil {
		return
	}
	if err := r.cache.Del(ctx, "api_token:"+stored).Err(); err != nil {
		r.logger.Warn("drop cached api token failed", log.Error(err))
	}
}

// TouchLastUsed records a request of token id from ip at now. last is the
// recorded last use the caller has just read (nil: none); a use another
// request recorded at or after notBefore is kept.
func (r *APITokenRepo) TouchLastUsed(ctx context.Context, id, ip string, last *time.Time, now, notBefore time.Time) error {
	db := r.db.WithContext(ctx)
	var err error
	if last == nil {
		err = db.Clauses(clause.OnConflict{DoNothing: true}).
			Create(&domain.APITokenUse{TokenID: id, LastUsedAt: now, LastUsedIP: ip}).Error
	} else {
		err = db.Model(&domain.APITokenUse{}).Where("token_id = ? AND last_used_at < ?", id, notBefore).
			Updates(map[string]any{"last_used_at": now, "last_used_ip": ip}).Error
	}
	if err != nil {
		return fmt.Errorf("touch api token: %w", err)
	}
	return nil
}

// deleteAPITokensTx deletes the API tokens matching query and their use
// records: their creator was removed from the knowledge base, left the corp
// or was deleted, or the knowledge base was. Such tokens are refused anyway
// (every request re-checks the creator), but a deleted one stays dead if its
// creator is added again later.
func deleteAPITokensTx(tx *gorm.DB, query string, args ...any) error {
	var ids []string
	if err := tx.Model(&domain.APIToken{}).Where(query, args...).Pluck("id", &ids).Error; err != nil {
		return fmt.Errorf("find api tokens: %w", err)
	}
	if len(ids) == 0 {
		return nil
	}
	if err := tx.Where("id IN ?", ids).Delete(&domain.APIToken{}).Error; err != nil {
		return fmt.Errorf("delete api tokens: %w", err)
	}
	if err := tx.Where("token_id IN ?", ids).Delete(&domain.APITokenUse{}).Error; err != nil {
		return fmt.Errorf("delete api token uses: %w", err)
	}
	return nil
}
