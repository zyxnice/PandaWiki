package v1

import "github.com/chaitin/panda-wiki/consts"

// SubmitContributeReq is a new document or a change of a published one. It
// goes to review: nothing is shown to readers before a reviewer approves
// the draft and publishes it.
type SubmitContributeReq struct {
	CaptchaToken string                `json:"captcha_token" validate:"required"`
	Type         consts.ContributeType `json:"type" validate:"required,oneof=add edit"`
	// NodeID, BaseReleaseID: the document to change and the published
	// version it was read in (id of the document detail); edit only
	NodeID        string `json:"node_id" validate:"max=191"`
	BaseReleaseID string `json:"base_release_id" validate:"max=191"`
	// ParentID: folder for a new document, "" for the top level; add only
	ParentID string `json:"parent_id" validate:"max=191"`
	// Name, Emoji: title (at most 255 characters) and icon of a new document;
	// ignored for a change, which only replaces the body
	Name  string `json:"name"`
	Emoji string `json:"emoji" validate:"max=32"`
	// Content: at most 1 MiB. Images, attachments, audio, video, embedded
	// pages and uploaded files may only be ones the original already has;
	// styles are limited to colours, fonts, sizes, alignment and indentation
	Content     string `json:"content" validate:"required"`
	ContentType string `json:"content_type" validate:"required,oneof=html md"`
	// Reason: description for the reviewer, at most 500 characters
	Reason string `json:"reason" validate:"required,max=500"`
}

type SubmitContributeResp struct {
	ID string `json:"id"` // id of the contribution
}
