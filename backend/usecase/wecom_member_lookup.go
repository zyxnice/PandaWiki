package usecase

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/robfig/cron/v3"

	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/pkg/wecomauth"
)

// memberState is what WeCom says about a member.
type memberState int

const (
	// memberInCorp: in the corp and active
	memberInCorp memberState = iota
	// memberRefused: disabled, not activated, or outside the visible range
	// of the app. Refused for now; nothing is removed, the state may change
	// back.
	memberRefused
	// memberLeft: left the corp (status "已退出", or WeCom says the userid
	// does not exist). WeCom may give the userid to someone else later, so
	// the account loses its knowledge-base memberships.
	memberLeft
)

const (
	// a failed WeCom lookup is answered from memory for this long: when
	// WeCom is down every request of every console account would call it
	wecomLookupErrorTTL = 45 * time.Second
	// the daily check of departures stops when more than this many members
	// and more than 1/wecomReconcileMaxGoneRatio of them appear to have left
	wecomReconcileMaxGone      = 3
	wecomReconcileMaxGoneRatio = 5
	// the daily check runs at 03:17 server time
	wecomReconcileSpec = "17 3 * * *"
	// a day is claimed once in the shared store: one check per day also with
	// several replicas
	wecomReconcileKeyPrefix = "wecom:reconcile:"
	wecomReconcileClaimTTL  = 25 * time.Hour
)

// ErrWecomUnavailable: WeCom could not be asked whether a member is still
// in the corp.
var ErrWecomUnavailable = errors.New("企业微信暂时无法连接，请稍后再试")

type lookupFailure struct {
	err error
	at  time.Time
}

type memberLookup struct {
	member *wecomauth.User
	state  memberState
}

// fetchMember asks WeCom about a member, without side effects. Concurrent
// calls for the same userid share one WeCom call, and a failure is
// remembered for wecomLookupErrorTTL.
func (u *WecomAuthUsecase) fetchMember(ctx context.Context, userID string) (*wecomauth.User, memberState, error) {
	u.lookupMu.Lock()
	failed, ok := u.lookupErrs[userID]
	u.lookupMu.Unlock()
	if ok && u.now().Sub(failed.at) < wecomLookupErrorTTL {
		return nil, 0, failed.err
	}
	// the call is shared: one caller going away must not fail the others
	shared := context.WithoutCancel(ctx)
	v, err, _ := u.lookups.Do(userID, func() (any, error) {
		m, state, err := u.classifyMember(shared, userID)
		u.lookupMu.Lock()
		if err != nil {
			u.lookupErrs[userID] = lookupFailure{err: err, at: u.now()}
		} else {
			delete(u.lookupErrs, userID)
		}
		u.lookupMu.Unlock()
		return memberLookup{member: m, state: state}, err
	})
	if err != nil {
		return nil, 0, err
	}
	r := v.(memberLookup)
	if r.member != nil {
		cp := *r.member
		r.member = &cp
	}
	return r.member, r.state, nil
}

func (u *WecomAuthUsecase) classifyMember(ctx context.Context, userID string) (*wecomauth.User, memberState, error) {
	member, err := u.api.GetUser(ctx, userID)
	if err != nil {
		var apiErr *wecomauth.APIError
		if errors.As(err, &apiErr) {
			switch apiErr.Code {
			case 60111: // userid not found: deleted from the corp
				return nil, memberLeft, nil
			case 60011: // no privilege: outside the visible range of the app
				return nil, memberRefused, nil
			}
		}
		return nil, 0, err
	}
	member.UserID = userID
	switch member.Status {
	case 0, 1: // 0: not returned
		return member, memberInCorp, nil
	case 5:
		return nil, memberLeft, nil
	default: // 2 disabled, 4 not activated
		return nil, memberRefused, nil
	}
}

// lookupMember returns the member if it is in the corp and active, nil
// otherwise. A member who left loses every knowledge-base membership of its
// admin-console account.
func (u *WecomAuthUsecase) lookupMember(ctx context.Context, userID string) (*wecomauth.User, error) {
	member, state, err := u.fetchMember(ctx, userID)
	if err != nil {
		return nil, err
	}
	if state == memberLeft {
		u.removeMemberships(ctx, userID)
	}
	return member, nil
}

// removeMemberships removes the admin-console account of a member who left
// from every knowledge base; adding it again is needed to sign in. A failure
// is logged: the member is refused anyway, and found again on the next check.
func (u *WecomAuthUsecase) removeMemberships(ctx context.Context, userID string) {
	if u.members == nil {
		return
	}
	n, err := u.members.RemoveConsoleMemberships(ctx, userID)
	if err != nil {
		u.logger.Error("remove knowledge base memberships of a member who left failed", log.String("userid", userID), log.Error(err))
		return
	}
	if n > 0 {
		u.logger.Warn("member left the corp: removed from knowledge bases", log.String("userid", userID), log.Int64("memberships", n))
	}
}

// ReconcileConsoleMembers looks, once a day, for members who left the corp
// among the admin-console accounts that are a member of a knowledge base:
// someone who left may never sign in again, so the check on each request
// would not find them. If any WeCom call fails, or an unusual share of the
// members appear to have left (e.g. the app was pointed at another corp),
// nothing is removed in this round and the reason is logged.
func (u *WecomAuthUsecase) ReconcileConsoleMembers(ctx context.Context) error {
	if !u.Enabled() || u.members == nil {
		return nil
	}
	ids, err := u.members.ListConsoleMembersWithKB(ctx)
	if err != nil {
		u.logger.Error("wecom member reconcile: list members failed", log.Error(err))
		return err
	}
	var left []string
	for i, id := range ids {
		if i > 0 && u.reconcilePause > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(u.reconcilePause):
			}
		}
		_, state, err := u.fetchMember(ctx, id)
		if err != nil {
			u.logger.Error("wecom member reconcile aborted: WeCom lookup failed, nothing removed",
				log.String("userid", id), log.Int("checked", i), log.Int("total", len(ids)), log.Error(err))
			return fmt.Errorf("look up %s: %w", id, err)
		}
		if state == memberLeft {
			left = append(left, id)
		}
	}
	if len(left) > wecomReconcileMaxGone && len(left)*wecomReconcileMaxGoneRatio > len(ids) {
		u.logger.Error("wecom member reconcile aborted: too many members appear to have left, nothing removed",
			log.Int("left", len(left)), log.Int("total", len(ids)), log.Any("userids", left))
		return fmt.Errorf("%d of %d members appear to have left", len(left), len(ids))
	}
	now := u.now()
	for _, id := range left {
		u.removeMemberships(ctx, id)
		u.memberMu.Lock()
		u.consoleCache[id] = memberCheck{allowed: false, checked: now}
		u.memberCache[id] = memberCheck{allowed: false, checked: now}
		u.memberMu.Unlock()
	}
	u.logger.Info("wecom member reconcile done", log.Int("total", len(ids)), log.Int("left", len(left)))
	return nil
}

// startReconcile schedules ReconcileConsoleMembers once a day.
func (u *WecomAuthUsecase) startReconcile() {
	c := cron.New()
	if _, err := c.AddFunc(wecomReconcileSpec, u.reconcileToday); err != nil {
		u.logger.Error("schedule wecom member reconcile failed", log.Error(err))
		return
	}
	c.Start()
}

func (u *WecomAuthUsecase) reconcileToday() {
	ctx := context.Background()
	key := wecomReconcileKeyPrefix + u.now().Format("2006-01-02")
	if err := u.kv.Put(ctx, key, "1", wecomReconcileClaimTTL); err != nil {
		// claimed by another replica, or Redis unreachable: skipped today
		u.logger.Info("wecom member reconcile skipped: today's run not claimed", log.Error(err))
		return
	}
	_ = u.ReconcileConsoleMembers(ctx)
}
