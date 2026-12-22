package pg

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"

	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/store/pg"
)

// WecomAuthRepo persists WeCom SSO logins. Unlike AuthRepo.GetOrCreateAuth
// and UserRepository.CreateUser it does not apply the edition seat limits:
// WeCom login is gated by the corp membership and the configured allow lists.
type WecomAuthRepo struct {
	db     *pg.DB
	logger *log.Logger
}

func NewWecomAuthRepo(db *pg.DB, logger *log.Logger) *WecomAuthRepo {
	return &WecomAuthRepo{db: db, logger: logger.WithModule("repo.pg.wecom_auth")}
}

// WecomConsoleAccountPrefix prefixes the local account of a WeCom user.
const WecomConsoleAccountPrefix = "wecom:"

// UpsertKBAuth creates or refreshes the knowledge-base access record of a
// WeCom member and returns it.
func (r *WecomAuthRepo) UpsertKBAuth(ctx context.Context, kbID, userID, ip string, info domain.AuthUserInfo) (*domain.Auth, error) {
	now := time.Now()
	var auth domain.Auth
	if r.db.IsMySQL() {
		// the unique key is (kb_id, wecom_union_id), a generated column that
		// is union_id for source_type 'wecom' and NULL otherwise
		err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if err := tx.Exec(`
INSERT INTO auths (kb_id, union_id, source_type, ip, user_info, last_login_time, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)
ON DUPLICATE KEY UPDATE ip = VALUES(ip), user_info = VALUES(user_info), last_login_time = VALUES(last_login_time), updated_at = VALUES(updated_at)`,
				kbID, userID, consts.SourceTypeWeCom, ip, &info, now, now, now).Error; err != nil {
				return err
			}
			return tx.Where("kb_id = ? AND union_id = ? AND source_type = ?", kbID, userID, consts.SourceTypeWeCom).
				First(&auth).Error
		})
		if err != nil {
			return nil, fmt.Errorf("upsert wecom auth: %w", err)
		}
		return &auth, nil
	}
	err := r.db.WithContext(ctx).Raw(`
INSERT INTO auths (kb_id, union_id, source_type, ip, user_info, last_login_time, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (kb_id, union_id) WHERE source_type = 'wecom'
DO UPDATE SET ip = EXCLUDED.ip, user_info = EXCLUDED.user_info, last_login_time = EXCLUDED.last_login_time, updated_at = EXCLUDED.updated_at
RETURNING *`,
		kbID, userID, consts.SourceTypeWeCom, ip, &info, now, now, now).Scan(&auth).Error
	if err != nil {
		return nil, fmt.Errorf("upsert wecom auth: %w", err)
	}
	if auth.ID == 0 {
		return nil, errors.New("upsert wecom auth: no row returned")
	}
	return &auth, nil
}

// GetKBAuth returns a WeCom access record of a knowledge base.
func (r *WecomAuthRepo) GetKBAuth(ctx context.Context, kbID string, id uint) (*domain.Auth, error) {
	var auth domain.Auth
	if err := r.db.WithContext(ctx).
		Where("id = ? AND kb_id = ? AND source_type = ?", id, kbID, consts.SourceTypeWeCom).
		First(&auth).Error; err != nil {
		return nil, err
	}
	return &auth, nil
}

// UpsertConsoleUser finds the local user mapped to a WeCom userid, creating
// it (account "wecom:<userid>", random unusable password) on first login,
// and sets its role.
func (r *WecomAuthRepo) UpsertConsoleUser(ctx context.Context, wecomUserID, name string, role consts.UserRole) (*domain.User, error) {
	var user domain.User
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var ident domain.UserIdentity
		err := tx.Where("source_type = ? AND union_id = ?", consts.SourceTypeWeCom, wecomUserID).First(&ident).Error
		switch {
		case err == nil:
			if err := tx.Where("id = ?", ident.UserID).First(&user).Error; err != nil {
				return fmt.Errorf("get mapped user: %w", err)
			}
			if user.Role != role {
				if err := tx.Model(&domain.User{}).Where("id = ?", user.ID).Update("role", role).Error; err != nil {
					return err
				}
				user.Role = role
			}
			if ident.Name != name {
				return tx.Model(&domain.UserIdentity{}).Where("id = ?", ident.ID).
					Updates(map[string]any{"name": name, "updated_at": time.Now()}).Error
			}
			return nil
		case errors.Is(err, gorm.ErrRecordNotFound):
		default:
			return err
		}

		account := WecomConsoleAccountPrefix + wecomUserID
		var count int64
		if err := tx.Model(&domain.User{}).Where("account = ?", account).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			// never take over an account that was not created by WeCom login
			return fmt.Errorf("account %q already exists and is not linked to WeCom", account)
		}
		password, err := randomPasswordHash()
		if err != nil {
			return err
		}
		user = domain.User{
			ID:        uuid.New().String(),
			Account:   account,
			Password:  password,
			Role:      role,
			CreatedAt: time.Now(),
		}
		if err := tx.Create(&user).Error; err != nil {
			return fmt.Errorf("create user: %w", err)
		}
		return tx.Create(&domain.UserIdentity{
			UserID:     user.ID,
			SourceType: consts.SourceTypeWeCom,
			UnionID:    wecomUserID,
			Name:       name,
		}).Error
	})
	if err != nil {
		return nil, err
	}
	return &user, nil
}

// DemoteConsoleUsersExcept sets role "user" on every WeCom-mapped admin whose
// userid is not in adminUserIDs, so removing an id from WECOM_ADMIN_USERIDS
// revokes admin rights at the next start even for an unexpired token.
func (r *WecomAuthRepo) DemoteConsoleUsersExcept(ctx context.Context, adminUserIDs []string) (int64, error) {
	sub := r.db.WithContext(ctx).Model(&domain.UserIdentity{}).Select("user_id").
		Where("source_type = ?", consts.SourceTypeWeCom)
	if len(adminUserIDs) > 0 {
		sub = sub.Where("union_id NOT IN ?", adminUserIDs)
	}
	res := r.db.WithContext(ctx).Model(&domain.User{}).
		Where("role = ? AND id IN (?)", consts.UserRoleAdmin, sub).
		Update("role", consts.UserRoleUser)
	return res.RowsAffected, res.Error
}

func randomPasswordHash() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	h, err := bcrypt.GenerateFromPassword([]byte(hex.EncodeToString(b)), bcrypt.DefaultCost)
	if err != nil {
		return "", err
	}
	return string(h), nil
}
