package v1

import (
	"time"
)

// Synchronization of the WeCom departments into the user groups of a
// knowledge base. Every request needs full control of kb_id.

type AuthGroupSyncReq struct {
	KBID string `json:"kb_id" validate:"required"`
	// SourceType: only wecom
	SourceType string `json:"source_type" validate:"required,oneof=wecom"`
	// Confirm: the token of the pending changes (AuthGroupSyncPending) to
	// apply them although much disappears; refused when it is not the
	// pending one. If they are not the same any more once WeCom was read
	// again, nothing is written and the new ones are pending
	Confirm string `json:"confirm" validate:"omitempty,max=64"`
}

type AuthGroupSyncSettingReq struct {
	KBID string `json:"kb_id" validate:"required"`
	// Enabled: true starts a round at once, or as soon as no other one is
	// running (nothing when it was on already); false removes the members of
	// every synced group and marks the groups disabled (document grants stay)
	Enabled *bool `json:"enabled" validate:"required"`
}

type AuthGroupSyncStatusReq struct {
	KBID string `query:"kb_id" json:"kb_id" validate:"required"`
}

type AuthGroupSyncStatusResp struct {
	// Available: WeCom login is configured and on for this knowledge base
	Available bool `json:"available"`
	// Enabled: off by default
	Enabled bool `json:"enabled"`
	// Status of the last round: "" before the first, queued (just switched
	// on, waits for the round of another knowledge base), running, success,
	// blocked (stopped by a protection, nothing written), failed
	Status string `json:"status"`
	// Reason code of a blocked or failed round, "" otherwise; Message is the
	// text to show, also set while queued
	Reason  string `json:"reason"`
	Message string `json:"message"`
	// Trigger of the last round: schedule or manual
	Trigger    string     `json:"trigger"`
	StartedAt  *time.Time `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at"`
	// LastSuccessAt: end of the last round that was applied, null: none yet
	LastSuccessAt *time.Time `json:"last_success_at"`
	// Departments, Members, Result: of the last round that was applied
	Departments int                 `json:"departments"`
	Members     int                 `json:"members"`
	Result      AuthGroupSyncResult `json:"result"`
	// Pending: set while Reason is drop, or when the round that was to apply
	// it was interrupted before it wrote anything. A confirmed one that is
	// not completely written is not in it: the next round goes on with it,
	// and Message says so
	Pending *AuthGroupSyncPending `json:"pending"`
}

// AuthGroupSyncResult counts what a round changed.
type AuthGroupSyncResult struct {
	GroupsCreated  int `json:"groups_created"`
	GroupsRenamed  int `json:"groups_renamed"`
	GroupsMoved    int `json:"groups_moved"`
	GroupsDisabled int `json:"groups_disabled"`
	GroupsRestored int `json:"groups_restored"`
	// MembersJoined / MembersLeft: people who got into a synced group for
	// the first time / are in none any more
	MembersJoined int `json:"members_joined"`
	MembersLeft   int `json:"members_left"`
	// MembersMoved: people in other departments than before
	MembersMoved int `json:"members_moved"`
}

// AuthGroupSyncPending is what a held-back round would remove.
type AuthGroupSyncPending struct {
	// Token: send it back as confirm to apply exactly these changes
	Token             string `json:"token"`
	DepartmentsBefore int    `json:"departments_before"`
	DepartmentsAfter  int    `json:"departments_after"`
	MembersBefore     int    `json:"members_before"`
	MembersAfter      int    `json:"members_after"`
	// RemovedDepartments / RemovedMembers: how many; the names of the first
	// 50 of each
	RemovedDepartments     int      `json:"removed_departments"`
	RemovedDepartmentNames []string `json:"removed_department_names"`
	RemovedMembers         int      `json:"removed_members"`
	RemovedMemberNames     []string `json:"removed_member_names"`
	// GrantedNodes: documents and folders granted to those departments
	GrantedNodes int64 `json:"granted_nodes"`
}
