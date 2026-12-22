package domain

import (
	"time"

	"github.com/labstack/echo/v4"
)

// ShareVisitor is the identity a front-end (share) request, a widget or a
// bot acts as when it reads documents of a knowledge base.
type ShareVisitor struct {
	// AuthID is auths.id of an enterprise-login user, or of the bot / widget
	// identity of the knowledge base. 0 means no personal identity
	// (public knowledge base, password login, anonymous bot): only "open"
	// documents. An AuthID that belongs to another knowledge base counts as 0.
	AuthID uint
	// SignedOut: the knowledge base requires login and the request has no
	// valid session. Such a visitor can see, open or ask about no document.
	SignedOut bool
}

// NodeAccess is what a ShareVisitor may do with one node. The zero value
// (nothing allowed) is also the result for nodes of another knowledge base,
// missing nodes and permission values that are empty or unknown.
type NodeAccess struct {
	// Visible: listed in catalogs, recommendations, the sitemap and citation
	// paths (nodes.permissions.visible).
	Visible bool
	// Visitable: body, summary, comments, and title / link in citations and
	// search results (nodes.permissions.visitable).
	Visitable bool
	// Answerable: content may be used to answer the visitor's questions
	// (nodes.permissions.answerable).
	Answerable bool
}

const (
	// ctxShareSignedOutKey is set by the optional share login middleware when
	// the knowledge base requires login and the request has no valid session.
	ctxShareSignedOutKey = "share_signed_out"
)

// SetShareSignedOut marks the request as not signed in to a knowledge base
// that requires login (see GetShareVisitor).
func SetShareSignedOut(c echo.Context) {
	c.Set(ctxShareSignedOutKey, true)
}

// GetShareVisitor returns the visitor identity the share middleware put on
// the request: the enterprise-login user id (0 without one) and whether a
// required login is missing.
func GetShareVisitor(c echo.Context) ShareVisitor {
	signedOut, _ := c.Get(ctxShareSignedOutKey).(bool)
	return ShareVisitor{AuthID: GetAuthID(c), SignedOut: signedOut}
}

// ConversationMessageSource records which documents an assistant answer was
// built from, so that showing the answer again or reusing it in a follow-up
// question can be re-checked against the asker's current permissions.
//
// The sources of an answer are the documents retrieved for it plus the
// sources of the earlier answers of the conversation that were given to the
// model. An answer with at least one row has known sources; when it used no
// document the row has NodeID "" (NoSourceNodeID). An answer without any
// row has unknown sources: written by an older version, or built on such an
// answer.
type ConversationMessageSource struct {
	// MessageID is conversation_messages.id of the assistant answer.
	MessageID string `json:"message_id" gorm:"primaryKey"`
	// NodeID is nodes.id of a document used in the prompt, or "" for an
	// answer that used no document.
	NodeID string `json:"node_id" gorm:"primaryKey"`
	// KBID is the knowledge base of the conversation.
	KBID string `json:"kb_id"`
	// TitleShown: the document's title and link were given to the model
	// (the asker could open it then), so the answer may quote them. Showing
	// or reusing the answer then also requires that the reader may still
	// open the document; otherwise only that the reader may still ask
	// about it. false on the NoSourceNodeID row.
	TitleShown bool      `json:"title_shown" gorm:"column:title_shown"`
	CreatedAt  time.Time `json:"created_at"`
}

func (ConversationMessageSource) TableName() string {
	return "conversation_message_sources"
}

// NoSourceNodeID is the NodeID of the row recorded for an answer that used
// no document.
const NoSourceNodeID = ""

// UnavailableAnswerContent replaces, in conversation history shown to a
// visitor, an answer whose sources the visitor may no longer ask about (or
// whose sources are unknown in a knowledge base with restricted documents).
const UnavailableAnswerContent = "内容已不可用"
