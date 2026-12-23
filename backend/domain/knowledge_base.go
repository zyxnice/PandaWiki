package domain

import (
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/chaitin/panda-wiki/consts"
)

// table: knowledge_bases
type KnowledgeBase struct {
	ID   string `json:"id" gorm:"primaryKey"`
	Name string `json:"name"`

	DatasetID string `json:"dataset_id"`

	// public info for public access
	AccessSettings AccessSettings `json:"access_settings" gorm:"type:jsonb"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type AccessSettings struct {
	Ports          []int             `json:"ports"`
	SSLPorts       []int             `json:"ssl_ports"`
	PublicKey      string            `json:"public_key"`
	PrivateKey     string            `json:"private_key"`
	Hosts          []string          `json:"hosts"`
	BaseURL        string            `json:"base_url"`
	TrustedProxies []string          `json:"trusted_proxies"`
	SimpleAuth     SimpleAuth        `json:"simple_auth"`
	EnterpriseAuth EnterpriseAuth    `json:"enterprise_auth"`
	SourceType     consts.SourceType `json:"source_type"`  // 企业认证来源
	IsForbidden    bool              `json:"is_forbidden"` // 禁止访问
}

type SimpleAuth struct {
	Enabled  bool   `json:"enabled"`
	Password string `json:"password"`
}

type EnterpriseAuth struct {
	Enabled bool `json:"enabled"`
}

// RedactSecrets removes what an admin-console caller may not read. Only
// system administrators change network settings, so only they get the TLS
// certificate and key; the password of password login is kept only for
// callers with full control of the knowledge base, who manage the login.
func (s *AccessSettings) RedactSecrets(isAdmin bool, perm consts.UserKBPermission) {
	if isAdmin {
		return
	}
	s.PrivateKey = ""
	s.PublicKey = ""
	if perm != consts.UserKBPermissionFullControl {
		s.SimpleAuth.Password = ""
	}
}

// KeepNetworkSettings returns req with the network settings of stored: the
// update of a caller who is not a system administrator. It fails with
// ErrNetworkSettingsAdminOnly when req changes one of them. An empty
// certificate or key in req means "unchanged" (they are redacted for such
// callers, see RedactSecrets).
func (s AccessSettings) KeepNetworkSettings(req AccessSettings) (AccessSettings, error) {
	sameInts := func(a, b []int) bool { return slices.Equal(a, b) || (len(a) == 0 && len(b) == 0) }
	sameStrs := func(a, b []string) bool { return slices.Equal(a, b) || (len(a) == 0 && len(b) == 0) }
	if !sameInts(req.Ports, s.Ports) || !sameInts(req.SSLPorts, s.SSLPorts) ||
		!sameStrs(req.Hosts, s.Hosts) || !sameStrs(req.TrustedProxies, s.TrustedProxies) ||
		strings.TrimSpace(req.BaseURL) != strings.TrimSpace(s.BaseURL) ||
		(req.PublicKey != "" && req.PublicKey != s.PublicKey) ||
		(req.PrivateKey != "" && req.PrivateKey != s.PrivateKey) {
		return s, ErrNetworkSettingsAdminOnly
	}
	req.Ports = s.Ports
	req.SSLPorts = s.SSLPorts
	req.Hosts = s.Hosts
	req.TrustedProxies = s.TrustedProxies
	req.BaseURL = s.BaseURL
	req.PublicKey = s.PublicKey
	req.PrivateKey = s.PrivateKey
	return req, nil
}

func (s *AccessSettings) GetAuthType() consts.AuthType {
	if s.EnterpriseAuth.Enabled {
		return consts.AuthTypeEnterprise
	}
	if s.SimpleAuth.Enabled && s.SimpleAuth.Password != "" {
		return consts.AuthTypeSimple
	}
	return consts.AuthTypeNull
}

func (s *AccessSettings) Scan(value any) error {
	if value == nil {
		return nil
	}
	bytes, ok := value.([]byte)
	if !ok {
		return errors.New(fmt.Sprint("invalid access settings value type:", value))
	}
	return json.Unmarshal(bytes, s)
}

func (s AccessSettings) Value() (driver.Value, error) {
	return json.Marshal(s)
}

func (s *AccessSettings) GetBaseUrl() string {
	if strings.TrimSpace(s.BaseURL) != "" {
		return s.BaseURL
	}
	if len(s.Hosts) > 0 {
		if len(s.SSLPorts) > 0 {
			if s.SSLPorts[0] == 443 {
				return fmt.Sprintf("https://%s", s.Hosts[0])
			} else {
				return fmt.Sprintf("https://%s:%d", s.Hosts[0], s.SSLPorts[0])
			}
		}
		if len(s.Ports) > 0 {
			if s.Ports[0] == 80 {
				return fmt.Sprintf("http://%s", s.Hosts[0])
			} else {
				return fmt.Sprintf("http://%s:%d", s.Hosts[0], s.Ports[0])
			}
		}
	}
	return ""
}

type CreateKnowledgeBaseReq struct {
	ID         string   `json:"-"`
	Name       string   `json:"name" validate:"required"`
	Ports      []int    `json:"ports"`
	SSLPorts   []int    `json:"ssl_ports"`
	PublicKey  string   `json:"public_key"`
	PrivateKey string   `json:"private_key"`
	Hosts      []string `json:"hosts"`
	MaxKB      int      `json:"-"`
}

type UpdateKnowledgeBaseReq struct {
	ID             string          `json:"id" validate:"required"`
	Name           *string         `json:"name"`
	AccessSettings *AccessSettings `json:"access_settings"`
}

type KnowledgeBaseListItem struct {
	ID   string `json:"id"`
	Name string `json:"name"`

	DatasetID string `json:"dataset_id"`

	AccessSettings AccessSettings `json:"access_settings" gorm:"type:jsonb"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type KnowledgeBaseDetail struct {
	ID   string `json:"id"`
	Name string `json:"name"`

	DatasetID      string                  `json:"dataset_id"`
	Perm           consts.UserKBPermission `json:"perm"` // 用户对知识库的权限
	AccessSettings AccessSettings          `json:"access_settings" gorm:"type:jsonb"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// table: kb_releases
type KBRelease struct {
	ID          string    `json:"id" gorm:"primaryKey"`
	KBID        string    `json:"kb_id" gorm:"index"`
	Tag         string    `json:"tag"`
	Message     string    `json:"message"`
	PublisherId string    `json:"publisher_id"`
	CreatedAt   time.Time `json:"created_at"`
}

// table: kb_release_node_releases
type KBReleaseNodeRelease struct {
	ID            string    `json:"id" gorm:"primaryKey"`
	KBID          string    `json:"kb_id" gorm:"index"`
	ReleaseID     string    `json:"release_id" gorm:"index"`
	NodeID        string    `json:"node_id"`
	NodeReleaseID string    `json:"node_release_id" gorm:"index"`
	NavID         string    `json:"nav_id"`
	CreatedAt     time.Time `json:"created_at"`
}

func (KBReleaseNodeRelease) TableName() string {
	return "kb_release_node_releases"
}

type CreateKBReleaseReq struct {
	KBID    string   `json:"kb_id" validate:"required"`
	Message string   `json:"message" validate:"required"`
	Tag     string   `json:"tag" validate:"required"`
	NodeIDs []string `json:"node_ids"` // create release after these nodes published
	// NavIDs: the unreleased navs (new, renamed or moved) to publish with this
	// release; a new nav that is not listed stays unreleased, any other one
	// keeps its published name and position. A new nav must be listed when
	// node_ids has nodes of it. Omitted or null = all navs.
	NavIDs []string `json:"nav_ids"`
}

type KBReleaseListItemResp struct {
	ID               string    `json:"id"`
	KBID             string    `json:"kb_id"`
	PublisherAccount string    `json:"publisher_account"`
	Message          string    `json:"message"`
	Tag              string    `json:"tag"`
	CreatedAt        time.Time `json:"created_at"`
}

type GetKBReleaseListReq struct {
	KBID string `json:"kb_id" query:"kb_id" validate:"required"`
	Pager
}

type GetKBReleaseListResp = PaginatedResult[[]KBReleaseListItemResp]
