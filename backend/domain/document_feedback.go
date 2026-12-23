package domain

import (
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
)

// Document feedback: what readers report about a document ("wrong", "hard
// to follow", ...). It is separate from the feedback on AI answers
// (conversation messages). Off unless AppSettings.DocumentFeedBackIsEnabled
// of the knowledge base's web app is true. The text is plain text.

// DocumentFeedback is a row of document_feedbacks. Its user_id column is
// not used (NULL): the reader is in Info.
type DocumentFeedback struct {
	ID     int64  `gorm:"primaryKey"`
	KbID   string `gorm:"column:kb_id"`
	NodeID string `gorm:"column:node_id"`
	// Content: the problem, at most 1000 characters
	Content string
	// CorrectionSuggestion: how the reader would change it, at most 1000
	// characters, "" when none was given
	CorrectionSuggestion string
	Info                 DocumentFeedbackInfo `gorm:"type:jsonb"`
	CreatedAt            time.Time
}

func (DocumentFeedback) TableName() string {
	return "document_feedbacks"
}

// DocumentFeedbackInfo is who sent a feedback, from where. Name, email and
// avatar are not stored; the list fills them in from the identity.
type DocumentFeedbackInfo struct {
	// AuthUserID: enterprise-login user (auths.id), 0 without one
	AuthUserID uint   `json:"auth_user_id"`
	UserName   string `json:"user_name"`
	Email      string `json:"email"`
	Avatar     string `json:"avatar"`
	RemoteIP   string `json:"remote_ip"`
	// NodeName: the document's title when the feedback was sent, shown when
	// the document has been deleted
	NodeName string `json:"node_name"`
}

func (d DocumentFeedbackInfo) Value() (driver.Value, error) {
	return json.Marshal(d)
}

func (d *DocumentFeedbackInfo) Scan(value any) error {
	if value == nil {
		return nil
	}
	bytes, ok := value.([]byte)
	if !ok {
		return errors.New(fmt.Sprint("invalid document feedback info type:", value))
	}
	return json.Unmarshal(bytes, d)
}

// ShareDocumentFeedbackReq is a reader's feedback on one document.
type ShareDocumentFeedbackReq struct {
	NodeID string `json:"node_id" validate:"required"`
	// Content: the problem, plain text, 1 to 1000 characters
	Content string `json:"content" validate:"required,max=1000"`
	// CorrectionSuggestion: plain text, at most 1000 characters, optional
	CorrectionSuggestion string `json:"correction_suggestion" validate:"max=1000"`
	// CaptchaToken: a solved captcha (/share/v1/captcha), used once
	CaptchaToken string `json:"captcha_token" validate:"required"`
}

// Normalize trims the texts and drops control characters other than line
// breaks and tabs (PostgreSQL refuses U+0000), so that the length limits
// and the "not empty" check apply to what is stored.
func (r *ShareDocumentFeedbackReq) Normalize() {
	r.Content = plainText(r.Content)
	r.CorrectionSuggestion = plainText(r.CorrectionSuggestion)
}

func plainText(s string) string {
	return strings.TrimSpace(strings.Map(func(c rune) rune {
		if unicode.IsControl(c) && c != '\n' && c != '\t' {
			return -1
		}
		return c
	}, s))
}

// DocumentFeedbackListReq lists the feedback of one knowledge base, or of
// one of its documents, newest first (at most 100 per page).
type DocumentFeedbackListReq struct {
	KbID string `json:"kb_id" query:"kb_id" validate:"required"`
	// NodeID: only this document (also after it was deleted)
	NodeID string `json:"node_id" query:"node_id"`
	Pager
}

type DocumentFeedbackListItem struct {
	ID     int64  `json:"id,string"`
	KbID   string `json:"kb_id"`
	NodeID string `json:"node_id"`
	// NodeName: the current title, or the one at the time of the feedback
	// when the document has been deleted
	NodeName string `json:"node_name"`
	// NodeDeleted: the document no longer exists
	NodeDeleted          bool                 `json:"node_deleted"`
	Content              string               `json:"content"`
	CorrectionSuggestion string               `json:"correction_suggestion"`
	Info                 DocumentFeedbackInfo `json:"info" gorm:"type:jsonb"`
	IPAddress            *IPAddress           `json:"ip_address" gorm:"-"`
	CreatedAt            time.Time            `json:"created_at"`
}

// DocumentFeedbackDeleteReq deletes feedback of one knowledge base, all of
// it or (when any is not of kb_id) none.
type DocumentFeedbackDeleteReq struct {
	KbID string `json:"kb_id" query:"kb_id" validate:"required"`
	// IDs: at most 100 (one page of the list), as ids=1&ids=2
	IDs []int64 `json:"ids" query:"ids" collectionFormat:"multi" validate:"required,min=1,max=100,dive,min=1"`
}
