package domain

import (
	"crypto/sha256"
	"database/sql/driver"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Synchronization of the WeCom (企业微信) departments into the visitor user
// groups (auth_groups) of a knowledge base: switched on per knowledge base,
// off by default. A synced group is an auth_groups row with sync_id = the
// WeCom department id and source_type = wecom.

// WecomDeptSync is the switch of one knowledge base and the outcome of its
// last round.
type WecomDeptSync struct {
	KBID    string `gorm:"primaryKey;column:kb_id"`
	Enabled bool   `gorm:"column:enabled"`
	// RunID: the round allowed to write the groups; "" when none is
	// running. Every write checks it, so a round that lost its lock, or
	// whose knowledge base was switched off, writes nothing more.
	RunID string `gorm:"column:run_id"`
	// Status and Reason of the last round (WecomDeptSyncStatus*, Reason*);
	// both "" before the first
	Status string `gorm:"column:status"`
	Reason string `gorm:"column:reason"`
	// Trigger: what started the last round (WecomDeptSyncTrigger*)
	Trigger    string     `gorm:"column:trigger_type"`
	StartedAt  *time.Time `gorm:"column:started_at"`
	FinishedAt *time.Time `gorm:"column:finished_at"`
	// LastSuccessAt: end of the last round that was applied (nil: never)
	LastSuccessAt *time.Time `gorm:"column:last_success_at"`
	// Departments and Members of the last round that was applied: the next
	// one is compared with them (WecomDeptSyncMaxDropPercent)
	Departments int `gorm:"column:departments"`
	Members     int `gorm:"column:members"`
	// Result: what the last applied round changed
	Result WecomDeptSyncResult `gorm:"column:result;type:jsonb"`
	// Pending: the changes of a round not applied because too much would
	// disappear, until replaced by the next round; confirmed ones until they
	// are written completely (WecomDeptSyncPending.Confirmed)
	Pending *WecomDeptSyncPending `gorm:"column:pending;type:jsonb"`
	// UpdatedBy: users.id of who last changed the switch
	UpdatedBy string    `gorm:"column:updated_by"`
	CreatedAt time.Time `gorm:"column:created_at"`
	UpdatedAt time.Time `gorm:"column:updated_at"`
}

func (WecomDeptSync) TableName() string { return "wecom_dept_syncs" }

// WecomDeptGroup links a WeCom department to its user group, one per
// knowledge base and department.
type WecomDeptGroup struct {
	KBID         string `gorm:"primaryKey;column:kb_id"`
	DepartmentID int64  `gorm:"primaryKey;autoIncrement:false;column:department_id"`
	AuthGroupID  uint   `gorm:"column:auth_group_id"`
	// DisabledAt: since when the department is gone from the directory
	// (deleted, or outside the visible range of the app), or the
	// synchronization is switched off. The group then has no members and
	// keeps its document grants; nil while the department exists.
	DisabledAt *time.Time `gorm:"column:disabled_at"`
	CreatedAt  time.Time  `gorm:"column:created_at"`
}

func (WecomDeptGroup) TableName() string { return "wecom_dept_groups" }

const (
	// WecomDeptSyncStatusQueued: switched on, the first round starts as soon
	// as no other one is running. Only shown, never stored.
	WecomDeptSyncStatusQueued  = "queued"
	WecomDeptSyncStatusRunning = "running"
	// WecomDeptSyncStatusSuccess: applied (possibly without any change)
	WecomDeptSyncStatusSuccess = "success"
	// WecomDeptSyncStatusBlocked: a protection stopped the round, nothing
	// was written
	WecomDeptSyncStatusBlocked = "blocked"
	// WecomDeptSyncStatusFailed: WeCom could not be read (nothing was
	// written), or writing failed (the next round completes it)
	WecomDeptSyncStatusFailed = "failed"

	WecomDeptSyncTriggerSchedule = "schedule"
	WecomDeptSyncTriggerManual   = "manual"
)

// Reasons of a round that was not applied.
const (
	WecomDeptSyncReasonUnavailable    = "directory_unavailable"
	WecomDeptSyncReasonLimited        = "directory_limited"
	WecomDeptSyncReasonForbidden      = "directory_forbidden"
	WecomDeptSyncReasonNoDepartments  = "no_departments"
	WecomDeptSyncReasonNoMembers      = "no_members"
	WecomDeptSyncReasonAllInRoot      = "all_in_root"
	WecomDeptSyncReasonTooManyMembers = "too_many_members"
	WecomDeptSyncReasonTooLarge       = "too_large"
	WecomDeptSyncReasonDrop           = "drop"
	WecomDeptSyncReasonLoginOff       = "login_off"
	WecomDeptSyncReasonWriteFailed    = "write_failed"
	WecomDeptSyncReasonInterrupted    = "interrupted"
)

// WecomDeptSyncMaxDropPercent: a round in which the departments or the
// members are fewer than after the last applied round by this many percent
// or more, or in which that many of them are gone although others came
// instead, is not applied unless an administrator confirms it.
const WecomDeptSyncMaxDropPercent = 30

// WecomDeptSyncPendingNames: at most this many names are kept in each list
// of WecomDeptSyncPending.
const WecomDeptSyncPendingNames = 50

// ErrWecomDeptSyncStopped: the round may not write (any more): the switch
// was turned off, or another round took over.
var ErrWecomDeptSyncStopped = errors.New("wecom department sync stopped")

// ErrWecomDeptSyncOff: the knowledge base has the synchronization off.
var ErrWecomDeptSyncOff = errors.New("wecom department sync is off")

// WecomDeptSyncResult counts what an applied round changed.
type WecomDeptSyncResult struct {
	GroupsCreated  int `json:"groups_created"`
	GroupsRenamed  int `json:"groups_renamed"`
	GroupsMoved    int `json:"groups_moved"`
	GroupsDisabled int `json:"groups_disabled"`
	GroupsRestored int `json:"groups_restored"`
	// MembersJoined / MembersLeft: people who are now in a synced group and
	// were in none before / the reverse
	MembersJoined int `json:"members_joined"`
	MembersLeft   int `json:"members_left"`
	// MembersMoved: people in other synced groups than before
	MembersMoved int `json:"members_moved"`
}

// WecomDeptSyncPending is what a round that was not applied would remove.
type WecomDeptSyncPending struct {
	// Token stands for exactly these departments and people; confirming
	// applies the changes only if they are still the same
	Token             string `json:"token"`
	DepartmentsBefore int    `json:"departments_before"`
	DepartmentsAfter  int    `json:"departments_after"`
	MembersBefore     int    `json:"members_before"`
	MembersAfter      int    `json:"members_after"`
	// RemovedDepartments / RemovedMembers: how many, with the names of the
	// first WecomDeptSyncPendingNames
	RemovedDepartments     int      `json:"removed_departments"`
	RemovedDepartmentNames []string `json:"removed_department_names"`
	RemovedMembers         int      `json:"removed_members"`
	RemovedMemberNames     []string `json:"removed_member_names"`
	// GrantedNodes: documents and folders granted to those departments
	GrantedNodes int64 `json:"granted_nodes"`
	// Confirmed: set when an administrator confirmed it, before the first
	// write. A round that is interrupted leaves it here, and the next one
	// goes on without asking again. nil while it waits for confirmation
	Confirmed *WecomDeptSyncConfirmed `json:"confirmed,omitempty"`
}

// WecomDeptSyncConfirmed is all that a confirmed round removes.
type WecomDeptSyncConfirmed struct {
	Departments []int64  `json:"departments"`
	Members     []string `json:"members"` // userids
}

// WecomDeptSyncToken digests what would be removed (department ids and
// userids; the order does not matter).
func WecomDeptSyncToken(departments, members []string) string {
	d, m := slices.Clone(departments), slices.Clone(members)
	slices.Sort(d)
	slices.Sort(m)
	sum := sha256.Sum256([]byte(strings.Join(d, "\n") + "\n\n" + strings.Join(m, "\n")))
	return hex.EncodeToString(sum[:16])
}

func scanJSON(value, dst any) error {
	switch v := value.(type) {
	case nil:
		return nil
	case []byte:
		return json.Unmarshal(v, dst)
	case string:
		return json.Unmarshal([]byte(v), dst)
	}
	return fmt.Errorf("invalid type %T", value)
}

func (r *WecomDeptSyncResult) Scan(value any) error { return scanJSON(value, r) }

func (r WecomDeptSyncResult) Value() (driver.Value, error) { return json.Marshal(r) }

func (p *WecomDeptSyncPending) Scan(value any) error { return scanJSON(value, p) }

func (p WecomDeptSyncPending) Value() (driver.Value, error) { return json.Marshal(p) }
