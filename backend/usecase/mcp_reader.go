package usecase

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/repo/pg"
)

const (
	// MCPReaderKeyPrefix starts every read-only MCP key of a reader. It must
	// not start with MCPTokenPrefix or the other way round.
	MCPReaderKeyPrefix = "pwread_"
	// mcpReaderKeyShown characters of the key are kept to tell keys apart
	mcpReaderKeyShown = len(MCPReaderKeyPrefix) + 8
	// MCPReaderMaxActive keys per reader and knowledge base may be valid at
	// the same time
	MCPReaderMaxActive = 3
	// mcpReaderListLimit: a reader's keys listed, valid ones first
	mcpReaderListLimit = 50
)

var mcpReaderKeyLen = len(MCPReaderKeyPrefix) + base64.RawURLEncoding.EncodedLen(mcpTokenSecretBytes)

// mcpReaderKeyDays: how long a key may be valid; the last one by default.
var mcpReaderKeyDays = []int{30, 60, 90}

// ErrMCPReaderRefused: the bearer is no key that may be used on this
// knowledge base. The reason is logged, not returned.
var ErrMCPReaderRefused = errors.New("mcp reader key refused")

// MCPReaderKeyError is ErrMCPReaderRefused or domain.ErrMCPReaderOff for a key
// that exists: whose it is and why (for the audit log).
type MCPReaderKeyError struct {
	Err     error
	Refusal domain.MCPKeyRefusal
}

func (e *MCPReaderKeyError) Error() string { return e.Err.Error() + ": " + e.Refusal.Reason }
func (e *MCPReaderKeyError) Unwrap() error { return e.Err }

// IsMCPReaderKey reports whether s looks like a reader's key (by its prefix).
func IsMCPReaderKey(s string) bool { return strings.HasPrefix(s, MCPReaderKeyPrefix) }

// MCPReaderUsecase manages the read-only MCP keys of readers. Only knowledge
// bases with WeCom login have them. Nothing is cached: switching a knowledge
// base off, revoking a key or deleting its reader takes effect on the next
// request.
type MCPReaderUsecase struct {
	repo    *pg.MCPReaderRepo
	kbs     *pg.KnowledgeBaseRepository
	service bool // MCP_READER_ENABLED
	logger  *log.Logger
	now     func() time.Time
}

func NewMCPReaderUsecase(repo *pg.MCPReaderRepo, kbs *pg.KnowledgeBaseRepository, cfg *config.Config, logger *log.Logger) *MCPReaderUsecase {
	return &MCPReaderUsecase{repo: repo, kbs: kbs, service: cfg.MCP.ReaderEnabled, logger: logger.WithModule("usecase.mcp_reader"), now: time.Now}
}

func usesWecomLogin(s *domain.AccessSettings) bool {
	return s.EnterpriseAuth.Enabled && s.SourceType == consts.SourceTypeWeCom
}

// usable tells whether readers may create and use keys now (nil), given the
// login settings and the switch of their knowledge base.
func (u *MCPReaderUsecase) usable(access *domain.AccessSettings, enabled bool) error {
	if !u.service || !enabled || access.IsForbidden || !usesWecomLogin(access) {
		return domain.ErrMCPReaderOff
	}
	return nil
}

// Open is usable for kbID.
func (u *MCPReaderUsecase) Open(ctx context.Context, kbID string) error {
	if !u.service {
		return domain.ErrMCPReaderOff // asked on every page: no query
	}
	_, err := u.open(ctx, kbID)
	return err
}

// open is Open that also returns the login settings, unless they could not be
// read.
func (u *MCPReaderUsecase) open(ctx context.Context, kbID string) (*domain.AccessSettings, error) {
	kb, err := u.kbs.GetKnowledgeBaseByID(ctx, kbID)
	if err != nil {
		return nil, fmt.Errorf("get knowledge base: %w", err)
	}
	enabled, err := u.repo.Enabled(ctx, kbID)
	if err != nil {
		return nil, err
	}
	return &kb.AccessSettings, u.usable(&kb.AccessSettings, enabled)
}

// Create makes a key for a signed-in reader. The returned Token is the only
// copy of the secret.
func (u *MCPReaderUsecase) Create(ctx context.Context, reader domain.MCPReader, req *domain.MCPReaderKeyCreateReq) (*domain.MCPReaderKeyCreateResp, error) {
	name := strings.TrimSpace(req.Name)
	if name == "" || len([]rune(name)) > 64 {
		return nil, domain.ErrMCPReaderKeyName
	}
	days := req.ExpiresInDays
	if days == 0 {
		days = mcpReaderKeyDays[len(mcpReaderKeyDays)-1]
	}
	if !slices.Contains(mcpReaderKeyDays, days) {
		return nil, domain.ErrMCPReaderKeyDays
	}
	if err := u.Open(ctx, reader.KBID); err != nil {
		return nil, err
	}
	key, err := newMCPKey(MCPReaderKeyPrefix)
	if err != nil {
		return nil, err
	}
	now := u.now()
	t := domain.MCPReaderToken{
		ID:          uuid.NewString(),
		KBID:        reader.KBID,
		AuthID:      reader.AuthID,
		WecomUserID: reader.WecomUserID,
		Name:        name,
		TokenHash:   hashMCPToken(key),
		TokenPrefix: key[:mcpReaderKeyShown],
		ExpiresAt:   now.AddDate(0, 0, days),
		CreatedAt:   now,
	}
	if err := u.repo.Create(ctx, &t, MCPReaderMaxActive, now); err != nil {
		return nil, err
	}
	u.logger.Info("mcp reader key created", log.String("id", t.ID), log.String("kb_id", t.KBID), log.Any("auth_id", t.AuthID), log.Int("days", days))
	return &domain.MCPReaderKeyCreateResp{
		MCPReaderTokenItem: domain.MCPReaderTokenItem{MCPReaderToken: t, Status: domain.MCPTokenStatusActive},
		Token:              key,
	}, nil
}

func (u *MCPReaderUsecase) withStatus(items []*domain.MCPReaderTokenItem, now time.Time) {
	for _, it := range items {
		it.Status = it.MCPReaderToken.Status(now)
	}
}

// Keys lists the keys of reader, also while the service is off: they can
// still be revoked. host is the Host the reader's browser asked for.
func (u *MCPReaderUsecase) Keys(ctx context.Context, reader domain.MCPReader, host string) (*domain.MCPReaderKeysResp, error) {
	access, err := u.open(ctx, reader.KBID)
	if err != nil && !errors.Is(err, domain.ErrMCPReaderOff) {
		return nil, err
	}
	now := u.now()
	items, listErr := u.repo.ListByReader(ctx, reader, mcpReaderListLimit, now)
	if listErr != nil {
		return nil, listErr
	}
	u.withStatus(items, now)
	return &domain.MCPReaderKeysResp{Enabled: err == nil, HostServed: servesHost(access, host), Keys: items}, nil
}

// Revoke revokes one of reader's own keys.
func (u *MCPReaderUsecase) Revoke(ctx context.Context, reader domain.MCPReader, id string) error {
	by := domain.MCPReaderActor(reader.AuthID)
	if err := u.repo.RevokeOwn(ctx, reader, id, by, u.now()); err != nil {
		return err
	}
	u.logger.Info("mcp reader key revoked", log.String("id", id), log.String("kb_id", reader.KBID), log.String("by", by))
	return nil
}

// Setting returns the switch of kbID and what it depends on.
func (u *MCPReaderUsecase) Setting(ctx context.Context, kbID string) (*domain.MCPReaderSettingResp, error) {
	kb, err := u.kbs.GetKnowledgeBaseByID(ctx, kbID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, domain.ErrMCPReaderKBNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get knowledge base: %w", err)
	}
	enabled, err := u.repo.Enabled(ctx, kbID)
	if err != nil {
		return nil, err
	}
	return &domain.MCPReaderSettingResp{Enabled: enabled, ServiceEnabled: u.service, WecomLogin: usesWecomLogin(&kb.AccessSettings)}, nil
}

// SetEnabled switches kbID on or off on behalf of the console account by.
// Switching off is always possible and keeps the keys.
func (u *MCPReaderUsecase) SetEnabled(ctx context.Context, kbID string, enabled bool, by string) error {
	if enabled {
		s, err := u.Setting(ctx, kbID)
		switch {
		case err != nil:
			return err
		case !s.ServiceEnabled:
			return domain.ErrMCPReaderServiceOff
		case !s.WecomLogin:
			return domain.ErrMCPReaderNeedsWecom
		}
	}
	err := u.repo.SetEnabled(ctx, kbID, enabled, by, u.now())
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return domain.ErrMCPReaderKBNotFound
	}
	if err != nil {
		return fmt.Errorf("set mcp reader setting: %w", err)
	}
	u.logger.Info("mcp reader setting changed", log.String("kb_id", kbID), log.Any("enabled", enabled), log.String("by", by))
	return nil
}

// ListKB lists the keys of every reader of kbID.
func (u *MCPReaderUsecase) ListKB(ctx context.Context, kbID string, p domain.Pager) (*domain.MCPReaderKBKeysResp, error) {
	now := u.now()
	resp, err := u.repo.ListByKB(ctx, kbID, p, now)
	if err != nil {
		return nil, err
	}
	u.withStatus(resp.Data, now)
	return resp, nil
}

// RevokeInKB revokes any key of kbID on behalf of the console account by.
func (u *MCPReaderUsecase) RevokeInKB(ctx context.Context, kbID, id, by string) error {
	if err := u.repo.RevokeInKB(ctx, kbID, id, by, u.now()); err != nil {
		return err
	}
	u.logger.Info("mcp reader key revoked", log.String("id", id), log.String("kb_id", kbID), log.String("by", by))
	return nil
}

// RevokeAll revokes every key of kbID on behalf of the console account by.
func (u *MCPReaderUsecase) RevokeAll(ctx context.Context, kbID, by string) error {
	if err := u.repo.RevokeAll(ctx, kbID, by, u.now()); err != nil {
		return err
	}
	u.logger.Info("all mcp reader keys revoked", log.String("kb_id", kbID), log.String("by", by))
	return nil
}

// Authenticate returns the key raw stands for if it may be used now on the
// site host (a Host header) of kbID: it belongs to kbID, which has that host,
// is neither revoked nor expired, and the visitor identity it was made for
// still belongs to the same person. Otherwise ErrMCPReaderRefused, the same for
// every reason; domain.ErrMCPReaderOff for such a key while the knowledge base
// does not offer the service (MCPReaderKeyError in both cases, when the key
// exists). Other errors mean the check could not be made. Whether the member is
// still active in WeCom is for the caller to check.
func (u *MCPReaderUsecase) Authenticate(ctx context.Context, kbID, host, raw string) (*domain.MCPReaderAuthRow, error) {
	if !IsMCPReaderKey(raw) || len(raw) != mcpReaderKeyLen {
		return nil, ErrMCPReaderRefused
	}
	row, err := u.repo.GetAuthRow(ctx, hashMCPToken(raw))
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, ErrMCPReaderRefused
	}
	err = ErrMCPReaderRefused
	var reason string
	switch status := row.Status(u.now()); {
	case status == domain.MCPTokenStatusRevoked:
		reason = domain.MCPAuditReasonTokenRevoked
	case status != domain.MCPTokenStatusActive:
		reason = domain.MCPAuditReasonTokenExpired
	case !row.ReaderFound:
		reason = domain.MCPAuditReasonAccountInactive
	case row.Access == nil:
		reason = domain.MCPAuditReasonKBDeleted
	case row.KBID != kbID || !servesHost(row.Access, host):
		reason = domain.MCPAuditReasonOtherKB
	default:
		if err = u.usable(row.Access, row.Enabled); err == nil {
			return row, nil
		}
		reason = domain.MCPAuditReasonServiceOff
	}
	u.logger.Info("mcp reader key refused", log.String("id", row.ID), log.String("kb_id", row.KBID), log.String("asked_kb_id", kbID), log.String("reason", reason))
	return nil, &MCPReaderKeyError{Err: err, Refusal: domain.MCPKeyRefusal{TokenID: row.ID, UserID: row.Actor(), KBID: row.KBID, Reason: reason}}
}

// servesHost reports whether hostport is a host of the knowledge base with the
// login settings s. Caddy sends hosts nobody has to some knowledge base.
func servesHost(s *domain.AccessSettings, hostport string) bool {
	host := func(hostport string) string {
		u := url.URL{Host: hostport}
		return strings.ToLower(u.Hostname())
	}
	asked := host(hostport)
	if asked == "" {
		return false
	}
	if base, err := url.Parse(s.BaseURL); err == nil && host(base.Host) == asked {
		return true
	}
	return slices.ContainsFunc(s.Hosts, func(h string) bool {
		if h == "*" || host(h) == asked {
			return true
		}
		// "*.example.com": one label, as Caddy matches it
		_, parent, ok := strings.Cut(asked, ".")
		return ok && strings.EqualFold(h, "*."+parent)
	})
}

// Touch records that t was used from ip, at most once a minute, like
// MCPTokenUsecase.Touch.
func (u *MCPReaderUsecase) Touch(ctx context.Context, t *domain.MCPReaderToken, ip string) {
	now := u.now()
	if t.LastUsedAt != nil && now.Sub(*t.LastUsedAt) < mcpTokenTouchInterval {
		return
	}
	if _, err := u.repo.TouchLastUsed(ctx, t.ID, ip, now, now.Add(-mcpTokenTouchInterval)); err != nil {
		u.logger.Warn("record mcp reader key use failed", log.String("id", t.ID), log.Error(err))
	}
}
