package domain

import (
	"time"

	"github.com/chaitin/panda-wiki/consts"
)

// UserIdentity maps an external SSO identity (e.g. a WeCom userid) to a local
// admin-console user.
type UserIdentity struct {
	ID         int64             `gorm:"primaryKey" json:"id"`
	UserID     string            `gorm:"column:user_id;not null" json:"user_id"`
	SourceType consts.SourceType `gorm:"column:source_type;not null" json:"source_type"`
	UnionID    string            `gorm:"column:union_id;not null" json:"union_id"`
	Name       string            `gorm:"column:name;not null" json:"name"`
	CreatedAt  time.Time         `json:"created_at"`
	UpdatedAt  time.Time         `json:"updated_at"`
}

func (UserIdentity) TableName() string {
	return "user_identities"
}
