package usecase

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"github.com/robfig/cron/v3"
	"github.com/samber/lo"
	"golang.org/x/sync/errgroup"
	"gorm.io/gorm"

	v1 "github.com/chaitin/panda-wiki/api/auth/v1"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/pkg/wecomauth"
	"github.com/chaitin/panda-wiki/repo/pg"
	"github.com/chaitin/panda-wiki/store/cache"
)

const (
	// every hour at this minute; an hour is claimed in Redis, so that one
	// process runs it also with several replicas
	deptSyncSpec          = "37 * * * *"
	deptSyncHourKeyPrefix = "wecom:deptsync:hour:"
	deptSyncHourTTL       = 2 * time.Hour

	// one round at a time over all knowledge bases. The lock holds the id
	// of the round, is renewed while it runs and expires soon after its
	// process is gone; the writes of a round that lost it are refused by
	// the database (WecomDeptSync.RunID).
	deptSyncLockKey   = "wecom:deptsync:lock"
	deptSyncLockTTL   = 2 * time.Minute
	deptSyncLockRenew = 30 * time.Second
	// the hourly round waits this long for a manual one to end
	deptSyncLockWait = 10 * time.Minute
	deptSyncLockPoll = 15 * time.Second
	// how often the first round after switching on tries to start while
	// another one is running
	deptSyncQueuePoll = 5 * time.Second
	// a round is given up after this long
	deptSyncTimeout = 30 * time.Minute

	// a knowledge base can be synchronized by hand once per
	// deptSyncManualEvery after its last round by hand or by switching on;
	// confirming a held-back round counts separately
	deptSyncManualKeyPrefix  = "wecom:deptsync:manual:"
	deptSyncConfirmKeyPrefix = "wecom:deptsync:confirm:"
	deptSyncManualEvery      = 2 * time.Minute
	deptSyncConfirmEvery     = 30 * time.Second

	// asking WeCom about the status of every member: calls at once, time
	// between two calls (3000 a minute; WeCom allows 10000), tries per
	// member when a call fails
	deptSyncStatusConcurrency = 4
	deptSyncStatusEvery       = 20 * time.Millisecond
	deptSyncStatusTries       = 3
	deptSyncStatusRetryWait   = time.Second

	// identities created per transaction
	deptSyncIdentityBatch = 500
	// documents per page when the retrieval index is updated after a round,
	// with a pause in between
	deptSyncIndexPage  = 500
	deptSyncIndexPause = 200 * time.Millisecond
	// signing in waits at most this long for the correction of the groups
	deptSyncLoginTimeout = 5 * time.Second
	// how long the departments seen at a login are remembered: longer than
	// a round can take
	deptSyncLoginKeep = time.Hour
)

var (
	ErrWecomDeptSyncRunning     = errors.New("正在同步企业微信部门，请稍后再试")
	ErrWecomDeptSyncTooOften    = errors.New("刚刚同步过，请两分钟后再试")
	ErrWecomDeptSyncUnavailable = errors.New("企业微信通讯录不可用，不能同步部门")
	ErrWecomDeptSyncConfirm     = errors.New("等待确认的差异已经变了，请重新查看后再确认")
)

// deptSyncReasons: why a round was not applied, as the page shows it.
var deptSyncReasons = map[string]string{
	domain.WecomDeptSyncReasonUnavailable:    "读取企业微信通讯录失败，本次没有改动，下个整点后会自动重试",
	domain.WecomDeptSyncReasonLimited:        "企业微信接口调用太频繁，本次没有改动，下个整点后会自动重试",
	domain.WecomDeptSyncReasonForbidden:      "企业微信拒绝了读取通讯录，本次没有改动，请检查自建应用的可见范围、接口权限和企业可信 IP",
	domain.WecomDeptSyncReasonNoDepartments:  "企业微信没有返回任何部门，本次没有改动，请检查自建应用的可见范围",
	domain.WecomDeptSyncReasonNoMembers:      "企业微信没有返回任何在职成员，本次没有改动，请检查自建应用的可见范围",
	domain.WecomDeptSyncReasonAllInRoot:      "企业微信显示所有人都只在根部门（成员授权模式下会这样），看不出谁在哪个部门，本次没有改动，请给自建应用按部门设置可见范围",
	domain.WecomDeptSyncReasonTooManyMembers: "有部门的直属成员超过 5000 人，本次没有改动",
	domain.WecomDeptSyncReasonTooLarge:       "部门或成员太多，超过了可以同步的上限，本次没有改动",
	domain.WecomDeptSyncReasonDrop:           "上次同步的部门或成员有 30% 以上这次不见了，本次没有改动，请看过差异后决定是否执行",
	domain.WecomDeptSyncReasonLoginOff:       "这个知识库没有开启企业微信登录，本次没有同步",
	domain.WecomDeptSyncReasonWriteFailed:    "写入时出错，可能只完成了一部分，下个整点后会自动补齐，也可以点“立即同步”",
	domain.WecomDeptSyncReasonInterrupted:    "同步中断（服务重启），下个整点后会自动补齐，也可以点“立即同步”",
}

// deptSyncConfirmedMessage follows the reason while a confirmed reduction is
// not completely written.
const deptSyncConfirmedMessage = "。上次确认的调整还没有写完，部门组里可能缺人，下一次同步会接着写完，不用再确认"

// deptSyncUnconfirmedMessage replaces the reason of an interrupted round
// while a reduction waits for confirmation: that one was not begun, and no
// round does it by itself.
const deptSyncUnconfirmedMessage = "同步中断（服务重启），等待确认的调整还没有执行，请重新查看差异后再确认"

// deptSyncQueuedMessage: the text shown with WecomDeptSyncStatusQueued.
const deptSyncQueuedMessage = "即将开始同步。有其他知识库正在同步时会等它结束，轮到后自动开始"

// memberStatusSource tells whether members are active (*wecomauth.Client).
type memberStatusSource interface {
	MemberStatus(ctx context.Context, userID string) (int, error)
}

// retrievalGroupSyncer updates the retrieval index after grants or groups
// changed (*NodeUsecase).
type retrievalGroupSyncer interface {
	SyncRetrievalGroups(ctx context.Context, kbID string, nodeIDs []string) error
}

// WecomDeptSyncUsecase turns the WeCom departments into synced user groups
// of the knowledge bases that switched it on (off by default): one group per
// department, matched by department id, with the active members of the
// department and an identity prepared for those who never signed in. It
// runs hourly and by hand, in the api process only.
//
// A round first reads the corp, once for all knowledge bases and without
// any database connection, then writes each knowledge base in short
// transactions. Whatever could make people look absent (a failed call, an
// empty or a much smaller directory, "成员授权模式") stops it before the
// first write. It removes before it adds: interrupted anywhere, people have
// less access than they should, never more, and the next round completes it.
type WecomDeptSyncUsecase struct {
	repo   *pg.WecomDeptSyncRepo
	cache  *cache.Cache
	wecom  *WecomAuthUsecase
	nodes  retrievalGroupSyncer
	logger *log.Logger

	now         func() time.Time
	sleep       func(ctx context.Context, d time.Duration) error
	statusEvery time.Duration
	lockRenew   time.Duration
	// background: rounds and index updates started by a request (tests wait
	// for them)
	background sync.WaitGroup

	// logins: who signed in lately and where they were (userid). In the
	// memory of this process, which is where the rounds run.
	loginMu sync.Mutex
	logins  map[string]deptSyncLogin

	// queue: the knowledge bases switched on whose first round has not
	// started, each with the number of its entry (queueSeq). In the memory
	// of this process: after a restart the hourly round does them.
	queueMu  sync.Mutex
	queue    map[string]int
	queueSeq int
	// queueActive: a goroutine is working on the queue
	queueActive bool
}

func NewWecomDeptSyncUsecase(repo *pg.WecomDeptSyncRepo, cache *cache.Cache, wecom *WecomAuthUsecase, nodes *NodeUsecase, logger *log.Logger) *WecomDeptSyncUsecase {
	u := newWecomDeptSyncUsecase(repo, cache, wecom, nodes, logger)
	if u.available() {
		c := cron.New()
		c.Schedule(deptSyncSchedule(), cron.FuncJob(u.syncHourly))
		c.Start()
	}
	return u
}

func newWecomDeptSyncUsecase(repo *pg.WecomDeptSyncRepo, cache *cache.Cache, wecom *WecomAuthUsecase, nodes retrievalGroupSyncer, logger *log.Logger) *WecomDeptSyncUsecase {
	u := &WecomDeptSyncUsecase{
		repo:        repo,
		cache:       cache,
		wecom:       wecom,
		nodes:       nodes,
		logger:      logger.WithModule("usecase.wecom_dept_sync"),
		now:         time.Now,
		sleep:       sleepCtx,
		statusEvery: deptSyncStatusEvery,
		lockRenew:   deptSyncLockRenew,
		logins:      map[string]deptSyncLogin{},
		queue:       map[string]int{},
	}
	wecom.onKBLogin = u.onLogin
	return u
}

func deptSyncSchedule() cron.Schedule {
	s, err := cron.ParseStandard(deptSyncSpec)
	if err != nil {
		panic(err) // a constant
	}
	return s
}

// available: WeCom login is configured and its directory can be read.
func (u *WecomDeptSyncUsecase) available() bool {
	_, ok := u.wecom.api.(memberStatusSource)
	return ok && u.wecom.Enabled() && u.wecom.directory != nil
}

// syncHourly runs the round of this hour for every knowledge base that
// switched it on, if no other process claimed the hour.
func (u *WecomDeptSyncUsecase) syncHourly() {
	ctx, cancel := context.WithTimeout(context.Background(), deptSyncTimeout)
	defer cancel()
	hour := u.now().UTC().Format("2006-01-02T15")
	claimed, err := u.cache.SetNX(ctx, deptSyncHourKeyPrefix+hour, "1", deptSyncHourTTL).Result()
	if err != nil {
		u.logger.Error("wecom department sync skipped: redis", log.Error(err))
		return
	}
	if !claimed {
		return
	}
	kbIDs, err := u.repo.ListEnabledKBs(ctx)
	if err != nil {
		u.logger.Error("wecom department sync skipped", log.Error(err))
		return
	}
	if len(kbIDs) == 0 {
		return
	}
	runID := uuid.NewString()
	for waited := time.Duration(0); ; waited += deptSyncLockPoll {
		locked, err := u.lock(ctx, runID)
		if err != nil {
			u.logger.Error("wecom department sync skipped: redis", log.Error(err))
			return
		}
		if locked {
			break
		}
		if waited >= deptSyncLockWait {
			u.logger.Warn("wecom department sync skipped: another round is still running")
			return
		}
		if u.sleep(ctx, deptSyncLockPoll) != nil {
			return
		}
	}
	u.runLocked(ctx, runID, kbIDs, domain.WecomDeptSyncTriggerSchedule, "", func() {})
}

// Sync starts a round of kbID by hand and returns once it has started (see
// Status). confirm is the token of the held-back round an administrator
// looked at ("" otherwise). Errors: domain.ErrWecomDeptSyncOff,
// ErrWecomNotEnabledForKB, ErrWecomDeptSyncUnavailable,
// ErrWecomDeptSyncRunning, ErrWecomDeptSyncTooOften,
// ErrWecomDeptSyncConfirm.
func (u *WecomDeptSyncUsecase) Sync(ctx context.Context, kbID, confirm string) error {
	if !u.available() {
		return ErrWecomDeptSyncUnavailable
	}
	if _, err := u.wecom.kbUsesWecom(ctx, kbID); err != nil {
		return err
	}
	s, err := u.repo.GetWecomDeptSync(ctx, kbID)
	if err != nil {
		return err
	}
	if s == nil || !s.Enabled {
		return domain.ErrWecomDeptSyncOff
	}
	// only what is really waiting has the shorter limit of a confirmation
	if confirm != "" && (s.Pending == nil || s.Pending.Token != confirm) {
		return ErrWecomDeptSyncConfirm
	}
	return u.start(ctx, kbID, confirm)
}

func (u *WecomDeptSyncUsecase) start(ctx context.Context, kbID, confirm string) error {
	runID := uuid.NewString()
	locked, err := u.lock(ctx, runID)
	if err != nil {
		return fmt.Errorf("lock: %w", err)
	}
	if !locked {
		return ErrWecomDeptSyncRunning
	}
	key, every := deptSyncManualKeyPrefix, deptSyncManualEvery
	if confirm != "" {
		key, every = deptSyncConfirmKeyPrefix, deptSyncConfirmEvery
	}
	allowed, err := u.cache.SetNX(ctx, key+kbID, "1", every).Result()
	if err != nil || !allowed {
		u.unlock(runID)
		if err != nil {
			return fmt.Errorf("limit: %w", err)
		}
		return ErrWecomDeptSyncTooOften
	}
	// Status shows the new round once this returns
	started := make(chan struct{})
	u.inBackground(func(ctx context.Context) {
		u.runLocked(ctx, runID, []string{kbID}, domain.WecomDeptSyncTriggerManual, confirm, func() { close(started) })
	})
	select {
	case <-started:
	case <-ctx.Done():
	}
	return nil
}

// inBackground runs f after the request that asked for it is answered.
func (u *WecomDeptSyncUsecase) inBackground(f func(ctx context.Context)) {
	u.background.Add(1)
	go func() {
		defer u.background.Done()
		ctx, cancel := context.WithTimeout(context.Background(), deptSyncTimeout)
		defer cancel()
		f(ctx)
	}()
}

// SetEnabled switches the synchronization of kbID on (its first round starts
// at once, or when the one that is running ends) or off (the synced groups
// lose their members, see WecomDeptSyncRepo.SetEnabled).
func (u *WecomDeptSyncUsecase) SetEnabled(ctx context.Context, kbID string, enabled bool, by string) error {
	if enabled {
		if !u.available() {
			return ErrWecomDeptSyncUnavailable
		}
		if _, err := u.wecom.kbUsesWecom(ctx, kbID); err != nil {
			return err
		}
	}
	changed, disabled, err := u.repo.SetEnabled(ctx, kbID, enabled, by)
	if err != nil {
		return err
	}
	u.logger.Info("wecom department sync switched", log.String("kb_id", kbID), log.Any("enabled", enabled), log.String("user_id", by))
	if !enabled {
		u.inBackground(func(ctx context.Context) { u.updateIndex(ctx, kbID, disabled) })
	} else if changed { // otherwise it is no way around the limit of Sync
		u.enqueue(kbID)
	}
	return nil
}

// enqueue starts the first round of kbID as soon as no other one is running
// (Status says so meanwhile). The limit of rounds by hand does not hold it
// up: after switching off and on again the groups have no members until this
// round. One goroutine does all that wait, together where possible, so
// switching often gives one round after the other at most.
func (u *WecomDeptSyncUsecase) enqueue(kbID string) {
	u.queueMu.Lock()
	defer u.queueMu.Unlock()
	u.queueSeq++
	u.queue[kbID] = u.queueSeq
	if u.queueActive {
		return
	}
	u.queueActive = true
	u.background.Add(1)
	go func() {
		defer u.background.Done()
		for {
			u.runQueued()
			if u.queueDone() {
				return
			}
			_ = u.sleep(context.Background(), deptSyncQueuePoll)
		}
	}()
}

// runQueued runs one round for all that wait, if no other one is running.
func (u *WecomDeptSyncUsecase) runQueued() {
	ctx, cancel := context.WithTimeout(context.Background(), deptSyncTimeout)
	defer cancel()
	runID := uuid.NewString()
	locked, err := u.lock(ctx, runID)
	if err != nil {
		u.logger.Warn("first wecom department sync waits: redis", log.Error(err))
		return
	}
	if !locked {
		return
	}
	u.queueMu.Lock()
	kbIDs := lo.Keys(u.queue)
	u.queueMu.Unlock()
	for _, kbID := range kbIDs {
		if err := u.cache.Set(ctx, deptSyncManualKeyPrefix+kbID, "1", deptSyncManualEvery).Err(); err != nil {
			u.logger.Warn("count a wecom department sync failed", log.String("kb_id", kbID), log.Error(err))
		}
	}
	u.runLocked(ctx, runID, kbIDs, domain.WecomDeptSyncTriggerManual, "", func() {})
}

// queueDone ends the goroutine of enqueue when nothing waits any more.
func (u *WecomDeptSyncUsecase) queueDone() bool {
	u.queueMu.Lock()
	defer u.queueMu.Unlock()
	u.queueActive = len(u.queue) > 0
	return !u.queueActive
}

// queued returns the number of the entry of kbID, 0 when it does not wait.
func (u *WecomDeptSyncUsecase) queued(kbID string) int {
	u.queueMu.Lock()
	defer u.queueMu.Unlock()
	return u.queue[kbID]
}

// dequeue removes entry of kbID, but not a newer one: switched off and on
// again meanwhile, it needs another round.
func (u *WecomDeptSyncUsecase) dequeue(kbID string, entry int) {
	u.queueMu.Lock()
	defer u.queueMu.Unlock()
	if u.queue[kbID] == entry {
		delete(u.queue, kbID)
	}
}

var (
	deptSyncRenewLock = redis.NewScript(`
if redis.call("GET", KEYS[1]) == ARGV[1] then
  return redis.call("PEXPIRE", KEYS[1], ARGV[2])
end
return 0`)
	deptSyncReleaseLock = redis.NewScript(`
if redis.call("GET", KEYS[1]) == ARGV[1] then
  return redis.call("DEL", KEYS[1])
end
return 0`)
)

func (u *WecomDeptSyncUsecase) lock(ctx context.Context, runID string) (bool, error) {
	return u.cache.SetNX(ctx, deptSyncLockKey, runID, deptSyncLockTTL).Result()
}

func (u *WecomDeptSyncUsecase) unlock(runID string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := u.cache.RunScript(ctx, deptSyncReleaseLock, deptSyncLockKey, runID).Err(); err != nil {
		u.logger.Warn("release wecom department sync lock failed, it expires", log.Error(err))
	}
}

// holdLock renews the lock until stop is called and cancels the returned
// context once the lock is lost.
func (u *WecomDeptSyncUsecase) holdLock(ctx context.Context, runID string) (held context.Context, stop func()) {
	held, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		renewed := time.Now()
		for sleepCtx(held, u.lockRenew) == nil {
			ok, err := u.cache.RunScript(held, deptSyncRenewLock, deptSyncLockKey, runID, deptSyncLockTTL.Milliseconds()).Bool()
			switch {
			case err == nil && ok:
				renewed = time.Now()
			case err == nil || time.Since(renewed) > deptSyncLockTTL-u.lockRenew:
				u.logger.Error("wecom department sync lost its lock", log.Error(err))
				cancel()
			}
		}
	}()
	return held, func() { cancel(); <-done }
}

// runLocked runs round runID, which holds the lock, and releases it. started
// is called once the round is marked as running.
func (u *WecomDeptSyncUsecase) runLocked(ctx context.Context, runID string, kbIDs []string, trigger, confirm string, started func()) {
	defer u.unlock(runID)
	ctx, stop := u.holdLock(ctx, runID)
	defer stop()
	start := u.now()
	var running []string
	for _, kbID := range kbIDs {
		entry := u.queued(kbID)
		ok, err := u.repo.StartRun(ctx, kbID, runID, trigger, start)
		if err != nil {
			u.logger.Error("wecom department sync not started", log.String("kb_id", kbID), log.Error(err))
			continue // one that waits is tried again
		}
		u.dequeue(kbID, entry)
		if !ok {
			continue // switched off meanwhile
		}
		if _, err := u.wecom.kbUsesWecom(ctx, kbID); err != nil {
			reason := domain.WecomDeptSyncReasonWriteFailed
			if errors.Is(err, ErrWecomNotEnabledForKB) {
				reason = domain.WecomDeptSyncReasonLoginOff
			}
			u.finish(ctx, kbID, runID, pg.WecomDeptSyncOutcome{Status: domain.WecomDeptSyncStatusFailed, Reason: reason}, err)
			continue
		}
		running = append(running, kbID)
	}
	started()
	if len(running) == 0 {
		return
	}
	corp, err := u.readCorp(ctx)
	if err != nil {
		reason := domain.WecomDeptSyncReasonUnavailable
		switch {
		case errors.Is(err, ErrWecomDirectoryLimited):
			reason = domain.WecomDeptSyncReasonLimited
		case errors.Is(err, ErrWecomDirectoryForbidden):
			reason = domain.WecomDeptSyncReasonForbidden
		}
		for _, kbID := range running {
			u.finish(ctx, kbID, runID, pg.WecomDeptSyncOutcome{Status: domain.WecomDeptSyncStatusFailed, Reason: reason}, err)
		}
		return
	}
	refused := corp.refuse()
	for _, kbID := range running {
		if refused != "" {
			u.finish(ctx, kbID, runID, pg.WecomDeptSyncOutcome{Status: domain.WecomDeptSyncStatusBlocked, Reason: refused}, nil)
			continue
		}
		outcome, err := u.apply(ctx, runID, kbID, corp, confirm)
		if errors.Is(err, domain.ErrWecomDeptSyncStopped) || errors.Is(err, gorm.ErrRecordNotFound) {
			u.logger.Info("wecom department sync stopped: switched off, or the knowledge base is gone", log.String("kb_id", kbID))
			continue
		}
		if err != nil {
			outcome = pg.WecomDeptSyncOutcome{Status: domain.WecomDeptSyncStatusFailed, Reason: domain.WecomDeptSyncReasonWriteFailed}
		}
		u.finish(ctx, kbID, runID, outcome, err)
	}
}

// finish stores and logs the outcome of a round, also when the round was
// given up because of its time limit.
func (u *WecomDeptSyncUsecase) finish(ctx context.Context, kbID, runID string, o pg.WecomDeptSyncOutcome, cause error) {
	fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err := u.repo.FinishRun(fctx, kbID, runID, o, u.now()); err != nil {
		u.logger.Error("store the outcome of a wecom department sync failed", log.String("kb_id", kbID), log.Error(err))
	}
	fields := []any{log.String("kb_id", kbID), log.String("status", o.Status), log.String("reason", o.Reason),
		log.Int("departments", o.Departments), log.Int("members", o.Members), log.Any("result", o.Result)}
	if o.Status == domain.WecomDeptSyncStatusSuccess {
		u.logger.Info("wecom department sync done", fields...)
		return
	}
	u.logger.Warn("wecom department sync not applied", append(fields, log.Error(cause))...)
}

// readCorp reads the directory and the status of every member; any failure
// fails it. No database is touched.
func (u *WecomDeptSyncUsecase) readCorp(ctx context.Context) (*deptSyncCorp, error) {
	dir, err := u.wecom.directory.Get(ctx, true)
	if err != nil {
		return nil, err
	}
	corp := &deptSyncCorp{dir: dir, inactive: map[string]time.Time{}}
	if corp.refuse() != "" {
		return corp, nil // nothing will be written: not worth asking
	}
	src := u.wecom.api.(memberStatusSource) // available
	pace := time.NewTicker(max(u.statusEvery, time.Microsecond))
	defer pace.Stop()
	var mu sync.Mutex
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(deptSyncStatusConcurrency)
	for _, m := range dir.Members {
		select {
		case <-gctx.Done():
		case <-pace.C:
		}
		if gctx.Err() != nil {
			break
		}
		g.Go(func() error {
			state, err := u.memberState(gctx, src, m.UserID)
			if err != nil {
				return fmt.Errorf("status of a member: %w", err)
			}
			if state != memberInCorp {
				mu.Lock()
				corp.inactive[m.UserID] = u.now()
				mu.Unlock()
			}
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		u.logger.Error("read wecom member status failed", log.Error(err))
		return nil, classifyDirectoryError(err)
	}
	return corp, ctx.Err()
}

// memberState asks WeCom about one member, again after a while when the
// call failed: among thousands of calls one lost connection is likely, and
// it must not cost the round. A refusal by WeCom (rate limit, permission) is
// not tried again.
func (u *WecomDeptSyncUsecase) memberState(ctx context.Context, src memberStatusSource, userID string) (memberState, error) {
	for try := 1; ; try++ {
		status, err := src.MemberStatus(ctx, userID)
		if err == nil {
			return memberStateOfStatus(status), nil
		}
		state, err := memberStateOfError(err)
		if err == nil {
			return state, nil
		}
		var apiErr *wecomauth.APIError
		if try == deptSyncStatusTries || (errors.As(err, &apiErr) && apiErr.Code != -1) { // -1: WeCom is busy
			return 0, err
		}
		if err := u.sleep(ctx, deptSyncStatusRetryWait); err != nil {
			return 0, err
		}
	}
}

// apply writes the corp into the synced groups of kbID.
func (u *WecomDeptSyncUsecase) apply(ctx context.Context, runID, kbID string, corp *deptSyncCorp, confirm string) (pg.WecomDeptSyncOutcome, error) {
	var none pg.WecomDeptSyncOutcome
	last, err := u.repo.GetWecomDeptSync(ctx, kbID)
	if err != nil {
		return none, err
	}
	if last == nil {
		return none, domain.ErrWecomDeptSyncStopped
	}
	groups, err := u.repo.ListSyncedGroups(ctx, kbID)
	if err != nil {
		return none, err
	}
	identities, err := u.repo.ListWecomIdentities(ctx, kbID)
	if err != nil {
		return none, err
	}
	want := corp.wanted(u.recentLogins())
	diff := deptSyncCompare(corp, groups, identities, want)
	if diff.heldBack(last, len(corp.dir.Departments), corp.memberCount()) {
		pending, err := u.pending(ctx, kbID, corp, last, diff)
		if err != nil {
			return none, err
		}
		if confirm == "" || confirm != diff.token() {
			return pg.WecomDeptSyncOutcome{Status: domain.WecomDeptSyncStatusBlocked, Reason: domain.WecomDeptSyncReasonDrop, Pending: pending}, nil
		}
		// before the first write: people are taken out of the groups first,
		// so if this round is interrupted the next one has to go on by itself
		pending.Confirmed = diff.confirmed()
		if err := u.repo.ConfirmRun(ctx, kbID, runID, pending, u.now()); errors.Is(err, domain.ErrWecomDeptSyncStopped) {
			return none, err
		} else if err != nil {
			// nothing is written yet: it waits for confirmation as before
			u.logger.Error("store a confirmed wecom department sync failed", log.String("kb_id", kbID), log.Error(err))
			pending.Confirmed = nil
			return pg.WecomDeptSyncOutcome{Status: domain.WecomDeptSyncStatusBlocked, Reason: domain.WecomDeptSyncReasonDrop, Pending: pending}, nil
		}
		u.logger.Warn("wecom department sync: large reduction confirmed", log.String("kb_id", kbID),
			log.Int("removed_departments", len(diff.removedGroups)), log.Int("removed_members", len(diff.removedMembers)))
	}

	// everything that takes access away first
	if err := u.writeMembers(ctx, runID, kbID, corp, groups, identities, want, true); err != nil {
		return none, err
	}
	if err := u.prepareIdentities(ctx, runID, kbID, corp, identities, want); err != nil {
		return none, err
	}
	change, err := u.repo.WriteStructure(ctx, kbID, runID, corp.departments())
	if err != nil {
		return none, err
	}
	// the groups with their ids and the identities with theirs
	if groups, err = u.repo.ListSyncedGroups(ctx, kbID); err != nil {
		return none, err
	}
	if identities, err = u.repo.ListWecomIdentities(ctx, kbID); err != nil {
		return none, err
	}
	if err := u.writeMembers(ctx, runID, kbID, corp, groups, identities, want, false); err != nil {
		return none, err
	}
	u.updateIndex(ctx, kbID, change.ChangedGroups)
	return pg.WecomDeptSyncOutcome{
		Status:      domain.WecomDeptSyncStatusSuccess,
		Departments: len(corp.dir.Departments),
		Members:     corp.memberCount(),
		Result: domain.WecomDeptSyncResult{
			GroupsCreated: change.Created, GroupsRenamed: change.Renamed, GroupsMoved: change.Moved,
			GroupsDisabled: change.Disabled, GroupsRestored: change.Restored,
			MembersJoined: diff.joined, MembersLeft: len(diff.removedMembers), MembersMoved: diff.moved,
		},
	}, nil
}

// pending describes what a held-back round would remove.
func (u *WecomDeptSyncUsecase) pending(ctx context.Context, kbID string, corp *deptSyncCorp, last *domain.WecomDeptSync, diff deptSyncDiff) (*domain.WecomDeptSyncPending, error) {
	groupIDs := lo.Map(diff.removedGroups, func(g pg.WecomSyncedGroup, _ int) uint { return g.ID })
	granted, err := u.repo.CountGrantedNodes(ctx, kbID, groupIDs)
	if err != nil {
		return nil, err
	}
	return &domain.WecomDeptSyncPending{
		Token:              diff.token(),
		DepartmentsBefore:  last.Departments,
		DepartmentsAfter:   len(corp.dir.Departments),
		MembersBefore:      last.Members,
		MembersAfter:       corp.memberCount(),
		RemovedDepartments: len(diff.removedGroups),
		RemovedDepartmentNames: lo.Map(lo.Slice(diff.removedGroups, 0, domain.WecomDeptSyncPendingNames),
			func(g pg.WecomSyncedGroup, _ int) string { return g.Name }),
		RemovedMembers: len(diff.removedMembers),
		RemovedMemberNames: lo.Map(lo.Slice(diff.removedMembers, 0, domain.WecomDeptSyncPendingNames),
			func(i pg.WecomIdentity, _ int) string { return lo.CoalesceOrEmpty(i.Name, i.UserID) }),
		GrantedNodes: granted,
	}, nil
}

// prepareIdentities creates the identities of the members who have none and
// takes over changed names.
func (u *WecomDeptSyncUsecase) prepareIdentities(ctx context.Context, runID, kbID string, corp *deptSyncCorp, identities []pg.WecomIdentity, want map[int64][]string) error {
	have := lo.KeyBy(identities, func(i pg.WecomIdentity) string { return i.UserID })
	wanted := map[string]bool{}
	for _, users := range want {
		for _, userID := range users {
			wanted[userID] = true
		}
	}
	var missing []pg.WecomMember
	for _, m := range corp.dir.Members {
		if !wanted[m.UserID] {
			continue
		}
		i, ok := have[m.UserID]
		if !ok {
			missing = append(missing, pg.WecomMember{UserID: m.UserID, Name: m.Name})
			continue
		}
		// the directory gives the userid when WeCom returns no name
		if i.Name != m.Name && m.Name != m.UserID {
			if err := u.repo.RenameIdentity(ctx, kbID, i.ID, m.Name); err != nil {
				return err
			}
		}
	}
	for _, batch := range lo.Chunk(missing, deptSyncIdentityBatch) {
		if err := u.repo.CreateIdentities(ctx, kbID, runID, batch); err != nil {
			return err
		}
	}
	return nil
}

// writeMembers writes the members of the groups that differ from want, in
// several transactions; with removeOnly it only takes people out.
func (u *WecomDeptSyncUsecase) writeMembers(ctx context.Context, runID, kbID string, corp *deptSyncCorp, groups []pg.WecomSyncedGroup, identities []pg.WecomIdentity, want map[int64][]string, removeOnly bool) error {
	changed := deptSyncChanged(groups, identities, want, removeOnly)
	for _, batch := range deptSyncBatches(changed, want) {
		// asked again under the lock: somebody may have signed in since
		current := func() map[int64][]string { return corp.wanted(u.recentLogins()) }
		if _, err := u.repo.WriteMembers(ctx, kbID, runID, batch, current, removeOnly); err != nil {
			return err
		}
	}
	return nil
}

// updateIndex updates the retrieval index of the documents granted to
// groups that moved, were disabled or restored. Answers check the live
// groups and members, which the index does not hold, so a failure is only
// logged.
func (u *WecomDeptSyncUsecase) updateIndex(ctx context.Context, kbID string, groupIDs []uint) {
	after, total := "", 0
	for len(groupIDs) > 0 {
		nodeIDs, err := u.repo.ListGrantedNodes(ctx, kbID, groupIDs, after, deptSyncIndexPage)
		if err == nil && len(nodeIDs) > 0 {
			err = u.nodes.SyncRetrievalGroups(ctx, kbID, nodeIDs)
		}
		if err != nil {
			u.logger.Error("sync retrieval groups after wecom department sync", log.String("kb_id", kbID), log.Int("done", total), log.Error(err))
			return
		}
		total += len(nodeIDs)
		if len(nodeIDs) < deptSyncIndexPage {
			break
		}
		after = nodeIDs[len(nodeIDs)-1]
		if u.sleep(ctx, deptSyncIndexPause) != nil {
			return
		}
	}
	if total > 0 {
		u.logger.Info("retrieval index updated after wecom department sync", log.String("kb_id", kbID), log.Int("groups", len(groupIDs)), log.Int("nodes", total))
	}
}

// onLogin puts a member who just signed in to kbID into the synced groups of
// the departments WeCom gave at the login, and out of the others: they need
// not wait for the next round. A failure never stops the login; the next
// round corrects it.
func (u *WecomDeptSyncUsecase) onLogin(ctx context.Context, kbID string, authID uint, member *wecomauth.User) {
	// only the root department: also what "成员授权模式" gives for
	// everybody, so it says nothing
	if len(member.Department) == 0 || lo.EveryBy(member.Department, func(d int64) bool { return d == wecomauth.RootDepartmentID }) {
		return
	}
	u.rememberLogin(member)
	ctx, cancel := context.WithTimeout(ctx, deptSyncLoginTimeout)
	defer cancel()
	changed, err := u.repo.SetMemberDepartments(ctx, kbID, authID, member.Department)
	if err != nil {
		u.logger.Error("correct the departments of a member at login failed", log.String("kb_id", kbID), log.Any("auth_id", authID), log.Error(err))
		return
	}
	if changed {
		u.logger.Info("departments of a member corrected at login", log.String("kb_id", kbID), log.Any("auth_id", authID))
	}
}

// rememberLogin keeps the departments of a login for a running round, whose
// directory may be older.
func (u *WecomDeptSyncUsecase) rememberLogin(member *wecomauth.User) {
	now := u.now()
	u.loginMu.Lock()
	defer u.loginMu.Unlock()
	for id, l := range u.logins {
		if now.Sub(l.at) > deptSyncLoginKeep {
			delete(u.logins, id)
		}
	}
	u.logins[normalizeUserID(member.UserID)] = deptSyncLogin{departments: member.Department, at: now}
}

func (u *WecomDeptSyncUsecase) recentLogins() map[string]deptSyncLogin {
	u.loginMu.Lock()
	defer u.loginMu.Unlock()
	out := make(map[string]deptSyncLogin, len(u.logins))
	for id, l := range u.logins {
		out[id] = l
	}
	return out
}

// Status returns the switch of kbID and the outcome of its last round.
func (u *WecomDeptSyncUsecase) Status(ctx context.Context, kbID string) (*v1.AuthGroupSyncStatusResp, error) {
	resp := &v1.AuthGroupSyncStatusResp{Available: u.available() && u.wecom.KBUsesWecom(ctx, kbID)}
	s, err := u.repo.GetWecomDeptSync(ctx, kbID)
	if err != nil || s == nil {
		return resp, err
	}
	resp.Enabled = s.Enabled
	resp.Status, resp.Reason, resp.Trigger = s.Status, s.Reason, s.Trigger
	resp.StartedAt, resp.FinishedAt, resp.LastSuccessAt = s.StartedAt, s.FinishedAt, s.LastSuccessAt
	resp.Departments, resp.Members = s.Departments, s.Members
	resp.Result = v1.AuthGroupSyncResult(s.Result)
	confirmed := s.Pending != nil && s.Pending.Confirmed != nil
	if p := s.Pending; p != nil && !confirmed {
		resp.Pending = &v1.AuthGroupSyncPending{
			Token:             p.Token,
			DepartmentsBefore: p.DepartmentsBefore, DepartmentsAfter: p.DepartmentsAfter,
			MembersBefore: p.MembersBefore, MembersAfter: p.MembersAfter,
			RemovedDepartments: p.RemovedDepartments, RemovedDepartmentNames: p.RemovedDepartmentNames,
			RemovedMembers: p.RemovedMembers, RemovedMemberNames: p.RemovedMemberNames,
			GrantedNodes: p.GrantedNodes,
		}
	}
	if s.Status == domain.WecomDeptSyncStatusRunning {
		holder, err := u.cache.Get(ctx, deptSyncLockKey).Result()
		if err != nil && !errors.Is(err, redis.Nil) {
			return nil, fmt.Errorf("read lock: %w", err)
		}
		if holder != s.RunID {
			// its process is gone, or it could not store its outcome
			resp.Status, resp.Reason = domain.WecomDeptSyncStatusFailed, domain.WecomDeptSyncReasonInterrupted
		}
	}
	resp.Message = deptSyncReasons[resp.Reason]
	switch {
	case resp.Message == "":
	case confirmed:
		resp.Message += deptSyncConfirmedMessage
	case resp.Reason == domain.WecomDeptSyncReasonInterrupted && resp.Pending != nil:
		resp.Message = deptSyncUnconfirmedMessage
	}
	if s.Enabled && u.queued(kbID) != 0 {
		resp.Status, resp.Reason, resp.Message = domain.WecomDeptSyncStatusQueued, "", deptSyncQueuedMessage
	}
	return resp, nil
}
