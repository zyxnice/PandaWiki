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
	// does not exist). Refused at once. WeCom may give the userid to someone
	// else later, so the daily check (ReconcileConsoleMembers) removes the
	// account from its knowledge bases; requests never do: an app pointed at
	// another corp would make everyone look gone.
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
	// the daily check runs at 03:17 Beijing time (wecomReconcileZone)
	wecomReconcileSpec = "17 3 * * *"
	// a round stopped by WeCom errors is tried again this much later, at most
	// wecomReconcileAttempts rounds a day
	wecomReconcileRetryWait = 30 * time.Minute
	wecomReconcileAttempts  = 4
	// a day is claimed once in the shared store: one check per day also with
	// several replicas
	wecomReconcileKeyPrefix = "wecom:reconcile:"
	wecomReconcileClaimTTL  = 25 * time.Hour
)

// wecomReconcileZone: Beijing time (UTC+8, no daylight saving), fixed so
// that neither the container's time zone nor its zone database matters.
var wecomReconcileZone = time.FixedZone("CST", 8*60*60)

// errReconcileUnavailable: a round of the daily check stopped because WeCom
// could not be asked; it is tried again later the same day.
var errReconcileUnavailable = errors.New("wecom unavailable")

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
		state, err := memberStateOfError(err)
		return nil, state, err
	}
	member.UserID = userID
	if state := memberStateOfStatus(member.Status); state != memberInCorp {
		return nil, state, nil
	}
	return member, memberInCorp, nil
}

// memberStateOfError is what a failed lookup says about the member; the
// error is returned when it says nothing.
func memberStateOfError(err error) (memberState, error) {
	var apiErr *wecomauth.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.Code {
		case 60111: // userid not found: deleted from the corp
			return memberLeft, nil
		case 60011: // no privilege: outside the visible range of the app
			return memberRefused, nil
		}
	}
	return 0, err
}

// memberStateOfStatus maps the status WeCom returns for a member.
func memberStateOfStatus(status int) memberState {
	switch status {
	case 0, 1: // 0: not returned
		return memberInCorp
	case 5:
		return memberLeft
	default: // 2 disabled, 4 not activated
		return memberRefused
	}
}

// lookupMember returns the member if it is in the corp and active, nil
// otherwise (refused, or left the corp). It only reads: removing a member
// who left from its knowledge bases is left to the daily check.
func (u *WecomAuthUsecase) lookupMember(ctx context.Context, userID string) (*wecomauth.User, error) {
	member, _, err := u.fetchMember(ctx, userID)
	return member, err
}

// removeMemberships removes the admin-console account of a member who left
// from every knowledge base; adding it again is needed to sign in. A failure
// is logged: the member is refused anyway, and found again the next day.
func (u *WecomAuthUsecase) removeMemberships(ctx context.Context, userID string) {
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
// among the admin-console accounts that are a member of a knowledge base,
// and removes them from their knowledge bases: someone who left may never
// sign in again, and requests only refuse. Nothing is removed in a round,
// and the reason is logged, when
//   - a WeCom call fails (errReconcileUnavailable: tried again later);
//   - an unusual share of the members appear to have left;
//   - none of WECOM_ADMIN_USERIDS is confirmed in the corp: with the app
//     pointed at another corp everyone looks gone, also in a small team
//     where the share above says nothing.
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
		if err := u.pause(ctx, i); err != nil {
			return err
		}
		_, state, err := u.fetchMember(ctx, id)
		if err != nil {
			u.logger.Error("wecom member reconcile aborted: WeCom lookup failed, nothing removed",
				log.String("userid", id), log.Int("checked", i), log.Int("total", len(ids)), log.Error(err))
			return fmt.Errorf("%w: look up %s: %w", errReconcileUnavailable, id, err)
		}
		if state == memberLeft {
			left = append(left, id)
		}
	}
	if len(left) == 0 {
		u.logger.Info("wecom member reconcile done", log.Int("total", len(ids)), log.Int("left", 0))
		return nil
	}
	if len(left) > wecomReconcileMaxGone && len(left)*wecomReconcileMaxGoneRatio > len(ids) {
		u.logger.Error("wecom member reconcile aborted: too many members appear to have left, nothing removed",
			log.Int("left", len(left)), log.Int("total", len(ids)), log.Any("userids", left))
		return fmt.Errorf("%d of %d members appear to have left", len(left), len(ids))
	}
	if err := u.confirmAdminInCorp(ctx); err != nil {
		return err
	}
	now := u.now()
	for _, id := range left {
		u.removeMemberships(ctx, id)
		u.memberMu.Lock()
		u.consoleCache[id] = memberCheck{allowed: false, checked: now}
		u.memberCache[id] = memberCheck{allowed: false, checked: now}
		u.memberMu.Unlock()
	}
	u.logger.Info("wecom member reconcile done", log.Int("total", len(ids)), log.Int("left", len(left)), log.Any("userids", left))
	return nil
}

// confirmAdminInCorp returns nil once one of WECOM_ADMIN_USERIDS is
// confirmed in the corp and active: WeCom answers for the corp it is
// expected to.
func (u *WecomAuthUsecase) confirmAdminInCorp(ctx context.Context) error {
	var lookupErr error
	for i, id := range u.cfg.AdminUserIDs {
		if err := u.pause(ctx, i); err != nil {
			return err
		}
		_, state, err := u.fetchMember(ctx, id)
		if err != nil {
			lookupErr = err
			continue
		}
		if state == memberInCorp {
			return nil
		}
	}
	if lookupErr != nil {
		u.logger.Error("wecom member reconcile aborted: no administrator confirmed in the corp (WeCom lookup failed), nothing removed",
			log.Any("admin_userids", u.cfg.AdminUserIDs), log.Error(lookupErr))
		return fmt.Errorf("%w: look up administrators: %w", errReconcileUnavailable, lookupErr)
	}
	u.logger.Error("wecom member reconcile aborted: none of WECOM_ADMIN_USERIDS is in the corp, nothing removed",
		log.Any("admin_userids", u.cfg.AdminUserIDs))
	return errors.New("no administrator confirmed in the corp")
}

// pause waits reconcilePause before every WeCom call of a round but the first.
func (u *WecomAuthUsecase) pause(ctx context.Context, i int) error {
	if i == 0 || u.reconcilePause <= 0 {
		return nil
	}
	return u.sleep(ctx, u.reconcilePause)
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// reconcileSchedule is 03:17 every day, Beijing time.
func reconcileSchedule() cron.Schedule {
	s, err := cron.ParseStandard(wecomReconcileSpec)
	if err != nil {
		panic(err) // a constant
	}
	s.(*cron.SpecSchedule).Location = wecomReconcileZone
	return s
}

// startReconcile schedules ReconcileConsoleMembers once a day.
func (u *WecomAuthUsecase) startReconcile() {
	c := cron.New()
	c.Schedule(reconcileSchedule(), cron.FuncJob(u.reconcileToday))
	c.Start()
}

// reconcileToday claims today (Beijing date) in the shared store, so that
// one replica runs the check, and runs it; a round stopped by WeCom errors
// is tried again after reconcileRetryWait, wecomReconcileAttempts rounds
// at most.
func (u *WecomAuthUsecase) reconcileToday() {
	ctx := context.Background()
	key := wecomReconcileKeyPrefix + u.now().In(wecomReconcileZone).Format("2006-01-02")
	if err := u.kv.Put(ctx, key, "1", wecomReconcileClaimTTL); err != nil {
		// claimed by another replica, or Redis unreachable: skipped today
		u.logger.Info("wecom member reconcile skipped: today's run not claimed", log.Error(err))
		return
	}
	for attempt := 1; ; attempt++ {
		err := u.ReconcileConsoleMembers(ctx)
		if !errors.Is(err, errReconcileUnavailable) {
			return
		}
		if attempt == wecomReconcileAttempts {
			u.logger.Error("wecom member reconcile gave up for today", log.Int("attempts", attempt))
			return
		}
		u.logger.Warn("wecom member reconcile will be tried again", log.Int("attempt", attempt), log.String("after", u.reconcileRetryWait.String()))
		if err := u.sleep(ctx, u.reconcileRetryWait); err != nil {
			return
		}
	}
}
