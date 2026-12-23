package usecase

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	v1 "github.com/chaitin/panda-wiki/api/token/v1"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/repo/pg"
)

const (
	// apiTokenSecretBytes random bytes follow domain.APITokenPrefix
	// (base64url, 43 characters).
	apiTokenSecretBytes = 32
	// APITokenMaxPerKB tokens of one knowledge base may exist at a time.
	APITokenMaxPerKB = 50
	// apiTokenListLimit: the newest tokens listed; more than
	// APITokenMaxPerKB because older builds had no limit.
	apiTokenListLimit = 200
)

type apiTokenStore interface {
	Create(ctx context.Context, t *domain.APIToken, maxPerKB int) error
	ListByKB(ctx context.Context, kbID string, limit int) ([]*domain.APITokenListRow, error)
	Update(ctx context.Context, kbID, id string, name *string, perm *consts.UserKBPermission, now time.Time) error
	Delete(ctx context.Context, kbID, id string) error
}

// APITokenUsecase manages the API tokens of a knowledge base on behalf of
// its full-control members. Whether a request's token is accepted is
// decided by the authentication middleware on every request.
type APITokenUsecase struct {
	store  apiTokenStore
	logger *log.Logger
	now    func() time.Time
}

func NewAPITokenUsecase(repo *pg.APITokenRepo, logger *log.Logger) *APITokenUsecase {
	return &APITokenUsecase{store: repo, logger: logger.WithModule("usecase.api_token"), now: time.Now}
}

func apiTokenName(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" || len([]rune(s)) > 64 {
		return "", domain.ErrAPITokenInvalidName
	}
	return s, nil
}

// newBearerSecret returns prefix followed by n random bytes (base64url
// without padding, so never a dot).
func newBearerSecret(prefix string, n int) (string, error) {
	secret := make([]byte, n)
	if _, err := rand.Read(secret); err != nil {
		return "", fmt.Errorf("generate secret: %w", err)
	}
	return prefix + base64.RawURLEncoding.EncodeToString(secret), nil
}

// Create makes a token of req.KBID that acts for userID, a signed-in
// account whose permission there covers req.Permission. The returned Token
// is the only copy of the secret.
func (u *APITokenUsecase) Create(ctx context.Context, userID string, req *v1.APITokenCreateReq) (*v1.APITokenCreateResp, error) {
	name, err := apiTokenName(req.Name)
	if err != nil {
		return nil, err
	}
	if !domain.APITokenGrantable(req.Permission) {
		return nil, domain.ErrAPITokenInvalidPerm
	}
	token, err := newBearerSecret(domain.APITokenPrefix, apiTokenSecretBytes)
	if err != nil {
		return nil, err
	}
	now := u.now().UTC()
	t := &domain.APIToken{
		ID:         uuid.NewString(),
		Name:       name,
		UserID:     userID,
		Token:      domain.StoredAPIToken(token),
		KbId:       req.KBID,
		Permission: req.Permission,
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	if err := u.store.Create(ctx, t, APITokenMaxPerKB); err != nil {
		return nil, err
	}
	u.logger.Info("api token created", log.String("id", t.ID), log.String("user_id", userID),
		log.String("kb_id", t.KbId), log.String("permission", string(t.Permission)))
	return &v1.APITokenCreateResp{ID: t.ID, Token: token}, nil
}

// List lists the tokens of kbID, of every creator, newest first.
func (u *APITokenUsecase) List(ctx context.Context, kbID string) ([]*v1.APITokenListItem, error) {
	rows, err := u.store.ListByKB(ctx, kbID, apiTokenListLimit)
	if err != nil {
		return nil, err
	}
	items := make([]*v1.APITokenListItem, 0, len(rows))
	for _, r := range rows {
		tail, legacy := domain.APITokenTail(r.Token)
		items = append(items, &v1.APITokenListItem{
			ID:                  r.ID,
			Name:                r.Name,
			TokenTail:           tail,
			Legacy:              legacy,
			Permission:          r.Permission,
			EffectivePermission: domain.EffectiveAPITokenPerm(r.Permission, r.CreatorPerm),
			UserID:              r.UserID,
			UserAccount:         r.UserAccount,
			UserName:            r.UserName,
			LastUsedAt:          r.LastUsedAt,
			LastUsedIP:          r.LastUsedIP,
			CreatedAt:           r.CreatedAt,
			UpdatedAt:           r.UpdatedAt,
		})
	}
	return items, nil
}

// Update changes the name and / or the permission of a token of req.KBID on
// behalf of by.
func (u *APITokenUsecase) Update(ctx context.Context, by string, req *v1.APITokenUpdateReq) error {
	var name *string
	if req.Name != nil {
		n, err := apiTokenName(*req.Name)
		if err != nil {
			return err
		}
		name = &n
	}
	if req.Permission != nil && !domain.APITokenGrantable(*req.Permission) {
		return domain.ErrAPITokenInvalidPerm
	}
	if name == nil && req.Permission == nil {
		return nil
	}
	if err := u.store.Update(ctx, req.KBID, req.ID, name, req.Permission, u.now().UTC()); err != nil {
		return err
	}
	perm := "unchanged"
	if req.Permission != nil {
		perm = string(*req.Permission)
	}
	u.logger.Info("api token updated", log.String("id", req.ID), log.String("kb_id", req.KBID), log.String("by", by),
		log.String("permission", perm))
	return nil
}

// Delete deletes a token of kbID on behalf of by.
func (u *APITokenUsecase) Delete(ctx context.Context, by, kbID, id string) error {
	if err := u.store.Delete(ctx, kbID, id); err != nil {
		return err
	}
	u.logger.Info("api token deleted", log.String("id", id), log.String("kb_id", kbID), log.String("by", by))
	return nil
}
