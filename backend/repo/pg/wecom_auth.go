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

		created, err := createConsoleUser(tx, wecomUserID, name, role)
		if err != nil {
			return err
		}
		user = *created
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &user, nil
}

// errConsoleAccountTaken: the account a WeCom userid would get exists and
// is not linked to the userid. Also seen, for a moment, when another
// transaction creates the account and its link at the same time.
var errConsoleAccountTaken = errors.New("already exists and is not linked to WeCom")

// createConsoleUser creates the local account of a WeCom member (account
// "wecom:<userid>", random unusable password) and links it.
func createConsoleUser(tx *gorm.DB, wecomUserID, name string, role consts.UserRole) (*domain.User, error) {
	account := WecomConsoleAccountPrefix + wecomUserID
	var count int64
	if err := tx.Model(&domain.User{}).Where("account = ?", account).Count(&count).Error; err != nil {
		return nil, err
	}
	if count > 0 {
		// never take over an account that was not created by WeCom login
		return nil, fmt.Errorf("account %q %w", account, errConsoleAccountTaken)
	}
	password, err := randomPasswordHash()
	if err != nil {
		return nil, err
	}
	user := domain.User{
		ID:        uuid.New().String(),
		Account:   account,
		Password:  password,
		Role:      role,
		CreatedAt: time.Now(),
	}
	if err := tx.Create(&user).Error; err != nil {
		return nil, fmt.Errorf("create user: %w", err)
	}
	if err := tx.Create(&domain.UserIdentity{
		UserID:     user.ID,
		SourceType: consts.SourceTypeWeCom,
		UnionID:    wecomUserID,
		Name:       name,
	}).Error; err != nil {
		return nil, err
	}
	return &user, nil
}

// linkedConsoleUser returns the account linked to a WeCom userid and its
// identity, or gorm.ErrRecordNotFound.
func linkedConsoleUser(tx *gorm.DB, wecomUserID string) (*domain.User, *domain.UserIdentity, error) {
	var ident domain.UserIdentity
	if err := tx.Where("source_type = ? AND union_id = ?", consts.SourceTypeWeCom, wecomUserID).First(&ident).Error; err != nil {
		return nil, nil, err
	}
	var user domain.User
	if err := tx.Where("id = ?", ident.UserID).First(&user).Error; err != nil {
		return nil, nil, err
	}
	return &user, &ident, nil
}

// LoginConsoleMember prepares the admin-console login of a WeCom member who
// is not in WECOM_ADMIN_USERIDS. It returns the account linked to the userid
// with its display name refreshed and role "user" (an account that was an
// administrator is demoted, as at startup: the admin list no longer names
// it), and the number of knowledge bases the account is a member of. It
// returns a nil user when no account is linked: it never creates one.
func (r *WecomAuthRepo) LoginConsoleMember(ctx context.Context, wecomUserID, name string) (*domain.User, int64, error) {
	var (
		user *domain.User
		kbs  int64
	)
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		u, ident, err := linkedConsoleUser(tx, wecomUserID)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if u.Role != consts.UserRoleUser {
			if err := tx.Model(&domain.User{}).Where("id = ?", u.ID).Update("role", consts.UserRoleUser).Error; err != nil {
				return err
			}
			u.Role = consts.UserRoleUser
		}
		if ident.Name != name {
			if err := tx.Model(&domain.UserIdentity{}).Where("id = ?", ident.ID).
				Updates(map[string]any{"name": name, "updated_at": time.Now()}).Error; err != nil {
				return err
			}
		}
		if err := tx.Model(&domain.KBUsers{}).Where("user_id = ?", u.ID).Count(&kbs).Error; err != nil {
			return err
		}
		user = u
		return nil
	})
	if err != nil {
		return nil, 0, fmt.Errorf("login console member: %w", err)
	}
	return user, kbs, nil
}

// ErrConsoleUserIsAdmin: the account linked to the WeCom userid is a system
// administrator, who manages every knowledge base without being a member.
var ErrConsoleUserIsAdmin = errors.New("console user is a system administrator")

// ErrKBMemberExists: the account is already a member of the knowledge base.
var ErrKBMemberExists = errors.New("already a member of the knowledge base")

// AddConsoleMember makes a WeCom member a member of a knowledge base with
// perm, creating its account (role "user", linked to the userid) when it
// has none. An existing account keeps its role and gets its display name
// refreshed. Account and membership are written in one transaction.
//
// Two additions of the same member at once (two people adding them, or one
// person twice) both find no membership; the one that commits second fails
// on a unique key (the account and its WeCom identity, or the membership),
// or finds the account just created without its link yet. It is tried
// again once, reading what the other committed: the member is
// then found and ErrKBMemberExists returned (their permission left as the
// other set it), or, when the other added the account to another knowledge
// base, the member is added here. A conflict that is still there is
// returned as is, never taken for "already a member".
func (r *WecomAuthRepo) AddConsoleMember(ctx context.Context, wecomUserID, name, kbID string, perm consts.UserKBPermission) (*domain.User, error) {
	user, err := r.addConsoleMember(ctx, wecomUserID, name, kbID, perm)
	if concurrentAddition(err) && ctx.Err() == nil {
		r.logger.Info("console member added concurrently, trying again", log.String("kb_id", kbID), log.String("userid", wecomUserID), log.Error(err))
		if user, again := r.addConsoleMember(ctx, wecomUserID, name, kbID, perm); !concurrentAddition(again) {
			return user, again
		}
	}
	return user, err
}

// concurrentAddition: err may come from another addition of the same member
// committed meanwhile (see AddConsoleMember).
func concurrentAddition(err error) bool {
	return errors.Is(err, gorm.ErrDuplicatedKey) || errors.Is(err, errConsoleAccountTaken)
}

func (r *WecomAuthRepo) addConsoleMember(ctx context.Context, wecomUserID, name, kbID string, perm consts.UserKBPermission) (*domain.User, error) {
	var user *domain.User
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		u, ident, err := linkedConsoleUser(tx, wecomUserID)
		switch {
		case errors.Is(err, gorm.ErrRecordNotFound):
			if u, err = createConsoleUser(tx, wecomUserID, name, consts.UserRoleUser); err != nil {
				return err
			}
		case err != nil:
			return err
		default:
			if u.Role == consts.UserRoleAdmin {
				return ErrConsoleUserIsAdmin
			}
			if ident.Name != name {
				if err := tx.Model(&domain.UserIdentity{}).Where("id = ?", ident.ID).
					Updates(map[string]any{"name": name, "updated_at": time.Now()}).Error; err != nil {
					return err
				}
			}
			var n int64
			if err := tx.Model(&domain.KBUsers{}).Where("kb_id = ? AND user_id = ?", kbID, u.ID).Count(&n).Error; err != nil {
				return err
			}
			if n > 0 {
				return ErrKBMemberExists
			}
		}
		if err := tx.Create(&domain.KBUsers{KBId: kbID, UserId: u.ID, Perm: perm, CreatedAt: time.Now()}).Error; err != nil {
			return fmt.Errorf("add member: %w", err)
		}
		user = u
		return nil
	})
	if err != nil {
		return nil, err
	}
	return user, nil
}

// ListConsoleMembersWithKB returns the WeCom userids of the accounts created
// by WeCom login that have role "user" and are a member of at least one
// knowledge base: the accounts the daily check of departures looks at.
func (r *WecomAuthRepo) ListConsoleMembersWithKB(ctx context.Context) ([]string, error) {
	var ids []string
	err := r.db.WithContext(ctx).Model(&domain.UserIdentity{}).
		Distinct("user_identities.union_id").
		Joins("JOIN users ON users.id = user_identities.user_id").
		Joins("JOIN kb_users ON kb_users.user_id = user_identities.user_id").
		Where("user_identities.source_type = ? AND users.role = ?", consts.SourceTypeWeCom, consts.UserRoleUser).
		Order("user_identities.union_id").
		Pluck("user_identities.union_id", &ids).Error
	if err != nil {
		return nil, fmt.Errorf("list console members: %w", err)
	}
	return ids, nil
}

// RemoveConsoleMemberships removes the account linked to a WeCom userid
// from every knowledge base, deletes its API tokens and revokes its MCP
// tokens, in one transaction: the member left the corp, and WeCom may give
// the same userid to someone else later, who must not inherit anything. The
// account itself stays (its history keeps pointing at it); signing in again
// needs a new addition. It returns the number of memberships removed.
func (r *WecomAuthRepo) RemoveConsoleMemberships(ctx context.Context, wecomUserID string) (int64, error) {
	var removed int64
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var userIDs []string
		if err := tx.Model(&domain.UserIdentity{}).
			Where("source_type = ? AND union_id = ?", consts.SourceTypeWeCom, wecomUserID).
			Pluck("user_id", &userIDs).Error; err != nil {
			return err
		}
		if len(userIDs) == 0 {
			return nil
		}
		res := tx.Where("user_id IN ?", userIDs).Delete(&domain.KBUsers{})
		if res.Error != nil {
			return res.Error
		}
		removed = res.RowsAffected
		if err := tx.Where("user_id IN ?", userIDs).Delete(&domain.APIToken{}).Error; err != nil {
			return err
		}
		return revokeMCPTokensTx(tx, "user_id IN ?", userIDs)
	})
	if err != nil {
		return 0, fmt.Errorf("remove console memberships: %w", err)
	}
	return removed, nil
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

// KBMemberWecomUserIDs returns those of wecomUserIDs whose linked account
// is a member of the knowledge base, sorted.
func (r *WecomAuthRepo) KBMemberWecomUserIDs(ctx context.Context, kbID string, wecomUserIDs []string) ([]string, error) {
	ids := []string{}
	if len(wecomUserIDs) == 0 {
		return ids, nil
	}
	err := r.db.WithContext(ctx).Model(&domain.UserIdentity{}).
		Distinct("user_identities.union_id").
		Joins("JOIN kb_users ON kb_users.user_id = user_identities.user_id").
		Where("user_identities.source_type = ? AND user_identities.union_id IN ? AND kb_users.kb_id = ?", consts.SourceTypeWeCom, wecomUserIDs, kbID).
		Order("user_identities.union_id").
		Pluck("user_identities.union_id", &ids).Error
	if err != nil {
		return nil, fmt.Errorf("list knowledge base members by wecom userid: %w", err)
	}
	return ids, nil
}
