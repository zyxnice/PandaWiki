package usecase

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/pkg/wecomauth"
)

// membersIn returns a fake store in which each userid has an account that
// is a member of one knowledge base.
func membersIn(ids ...string) *fakeMembers {
	f := newFakeMembers()
	for _, id := range ids {
		f.users[id] = &domain.User{ID: "uid-" + id, Account: "wecom:" + id, Role: consts.UserRoleUser}
		f.kbs["uid-"+id+"|kb-1"] = consts.UserKBPermissionDocManage
	}
	return f
}

func (f *fakeMembers) hasMembership(id string) bool {
	_, ok := f.kbs["uid-"+id+"|kb-1"]
	return ok
}

// Requests only refuse: a member who left (status 5, or userid not found),
// is disabled, outside the visible range, or whose lookup failed keeps the
// memberships. With the app pointed at another corp everyone looks gone;
// removing is left to the daily check and its safeguards.
func TestWecomMemberLeftRefusedNotRemoved(t *testing.T) {
	u, api, _ := newTestWecomUsecase(t, testWecomConfig())
	members := membersIn("quit", "ghost", "disabled", "hidden", "flaky", "lisi")
	SetConsoleMemberStoreForTest(u, members)
	api.users["disabled"] = &wecomauth.User{UserID: "disabled", Status: 2}
	api.errs = map[string]error{
		"hidden": &wecomauth.APIError{Code: 60011, Message: "no privilege to access/modify contact/party/agent"},
		"flaky":  &wecomauth.APIError{Code: -1, Message: "system busy"},
	}
	ctx := context.Background()

	for _, c := range []struct {
		id      string
		unavail bool
		kept    bool
	}{
		{"quit", false, true},     // status 5
		{"ghost", false, true},    // 60111
		{"disabled", false, true}, // status 2
		{"hidden", false, true},   // 60011
		{"flaky", true, true},     // WeCom error
		{"lisi", false, true},     // active
	} {
		ok, err := u.ConsoleMemberActive(ctx, c.id)
		if c.unavail != (err != nil) || ok != (c.id == "lisi") {
			t.Errorf("%s: active = %v, err = %v", c.id, ok, err)
		}
		if members.hasMembership(c.id) != c.kept {
			t.Errorf("%s: membership kept = %v, want %v", c.id, !c.kept, c.kept)
		}
	}

	// the knowledge-base session check, WeCom login and the name lookup
	// before adding refuse the same way, without removing anything
	u2, _, _ := newTestWecomUsecase(t, testWecomConfig())
	SetConsoleMemberStoreForTest(u2, members)
	if u2.SessionMemberAllowed(ctx, "quit") || !members.hasMembership("quit") {
		t.Fatal("session check: member who left accepted, or removed")
	}
	if _, err := adminLogin(t, u2, "c-quit"); !errors.Is(err, ErrWecomForbidden) || !members.hasMembership("quit") {
		t.Fatalf("login of a member who left: %v, or removed", err)
	}
	if _, err := u2.LookupConsoleMember(ctx, "ghost"); !errors.Is(err, ErrWecomMemberInactive) || !members.hasMembership("ghost") {
		t.Fatalf("lookup of a member who left: %v, or removed", err)
	}
}

// A failed WeCom lookup is remembered for wecomLookupErrorTTL: while WeCom
// is down, a console account calls it once, not on every request.
func TestWecomLookupErrorCached(t *testing.T) {
	u, api, _ := newTestWecomUsecase(t, testWecomConfig())
	now := time.Now()
	u.now = func() time.Time { return now }
	ctx := context.Background()
	api.down = true
	for i := 0; i < 5; i++ {
		if _, err := u.ConsoleMemberActive(ctx, "lisi"); !errors.Is(err, ErrWecomUnavailable) {
			t.Fatalf("call %d: %v", i, err)
		}
	}
	if api.getUserHits != 1 {
		t.Fatalf("GetUser hits = %d during the error window, want 1", api.getUserHits)
	}
	api.down = false
	now = now.Add(wecomLookupErrorTTL + time.Second)
	if ok, err := u.ConsoleMemberActive(ctx, "lisi"); !ok || err != nil {
		t.Fatalf("after the error window: %v %v", ok, err)
	}
	if api.getUserHits != 2 {
		t.Fatalf("GetUser hits = %d, want 2", api.getUserHits)
	}
}

// slowWecomAPI blocks GetUser until release is closed.
type slowWecomAPI struct {
	fakeWecomAPI
	hits    atomic.Int32
	release chan struct{}
}

func (f *slowWecomAPI) GetUser(_ context.Context, userID string) (*wecomauth.User, error) {
	f.hits.Add(1)
	<-f.release
	return nil, errors.New("dial tcp: i/o timeout")
}

// Concurrent requests of the same account share one WeCom call.
func TestWecomLookupCoalesced(t *testing.T) {
	_, base, store := newTestWecomUsecase(t, testWecomConfig())
	api := &slowWecomAPI{fakeWecomAPI: *base, release: make(chan struct{})}
	u := newWecomAuthUsecase(testWecomConfig(), api, store, &memOneTime{}, fakeKBs{}, nil, log.NewLogger(&config.Config{}))
	ctx := context.Background()
	const n = 8
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := u.ConsoleMemberActive(ctx, "lisi")
			errs <- err
		}()
	}
	time.Sleep(100 * time.Millisecond) // let every request reach the shared call
	close(api.release)
	wg.Wait()
	close(errs)
	for err := range errs {
		if !errors.Is(err, ErrWecomUnavailable) {
			t.Fatalf("err = %v", err)
		}
	}
	if h := api.hits.Load(); h != 1 {
		t.Fatalf("GetUser hits = %d for %d concurrent requests, want 1", h, n)
	}
}

// The daily check removes members who left, and removes nothing when a
// lookup fails or an unusual share of members appear to have left.
func TestWecomReconcileConsoleMembers(t *testing.T) {
	ctx := context.Background()

	t.Run("removes members who left", func(t *testing.T) {
		u, api, _ := newTestWecomUsecase(t, testWecomConfig())
		api.users["disabled"] = &wecomauth.User{UserID: "disabled", Status: 2}
		members := membersIn("zhangsan", "lisi", "quit", "ghost", "disabled")
		SetConsoleMemberStoreForTest(u, members)
		if err := u.ReconcileConsoleMembers(ctx); err != nil {
			t.Fatal(err)
		}
		for id, kept := range map[string]bool{"zhangsan": true, "lisi": true, "disabled": true, "quit": false, "ghost": false} {
			if members.hasMembership(id) != kept {
				t.Errorf("%s: membership kept = %v, want %v", id, !kept, kept)
			}
		}
		// refused right away, without asking WeCom again
		hits := api.getUserHits
		if ok, err := u.ConsoleMemberActive(ctx, "quit"); ok || err != nil || api.getUserHits != hits {
			t.Fatalf("after reconcile: %v %v hits %d->%d", ok, err, hits, api.getUserHits)
		}
	})

	t.Run("lookup failure removes nothing", func(t *testing.T) {
		u, api, _ := newTestWecomUsecase(t, testWecomConfig())
		api.errs = map[string]error{"zhangsan": &wecomauth.APIError{Code: 45009, Message: "api freq out of limit"}}
		members := membersIn("lisi", "quit", "zhangsan")
		SetConsoleMemberStoreForTest(u, members)
		if err := u.ReconcileConsoleMembers(ctx); err == nil {
			t.Fatal("reconcile with a failed lookup reported success")
		}
		if !members.hasMembership("quit") {
			t.Fatal("removed a member although the round failed")
		}
	})

	t.Run("too many departures removes nothing", func(t *testing.T) {
		u, api, _ := newTestWecomUsecase(t, testWecomConfig())
		var ids []string
		for i := 0; i < 10; i++ {
			id := fmt.Sprintf("m%02d", i)
			ids = append(ids, id)
			if i >= wecomReconcileMaxGone+1 { // 4 of 10 unknown to WeCom
				api.users[id] = &wecomauth.User{UserID: id, Status: 1}
			}
		}
		members := membersIn(ids...)
		SetConsoleMemberStoreForTest(u, members)
		if err := u.ReconcileConsoleMembers(ctx); err == nil {
			t.Fatal("reconcile with 4 of 10 gone reported success")
		}
		for _, id := range ids {
			if !members.hasMembership(id) {
				t.Fatalf("%s removed although the round was aborted", id)
			}
		}
		// the same number among many more members is normal turnover
		for i := 10; i < 40; i++ {
			id := fmt.Sprintf("m%02d", i)
			ids = append(ids, id)
			api.users[id] = &wecomauth.User{UserID: id, Status: 1}
		}
		members = membersIn(ids...)
		SetConsoleMemberStoreForTest(u, members)
		if err := u.ReconcileConsoleMembers(ctx); err != nil {
			t.Fatal(err)
		}
		var gone []string
		for _, id := range ids {
			if !members.hasMembership(id) {
				gone = append(gone, id)
			}
		}
		if !slices.Equal(gone, []string{"m00", "m01", "m02", "m03"}) {
			t.Fatalf("removed %v", gone)
		}
	})

	// someone of WECOM_ADMIN_USERIDS must be confirmed in the corp: with the
	// app pointed at another corp everyone looks gone, also in a team too
	// small for the share above
	t.Run("no administrator in the corp removes nothing", func(t *testing.T) {
		for name, setup := range map[string]func(cfg *config.WecomConfig, api *fakeWecomAPI){
			"administrator unknown":   func(_ *config.WecomConfig, api *fakeWecomAPI) { delete(api.users, "boss") },
			"administrator left":      func(_ *config.WecomConfig, api *fakeWecomAPI) { api.users["boss"].Status = 5 },
			"administrator disabled":  func(_ *config.WecomConfig, api *fakeWecomAPI) { api.users["boss"].Status = 2 },
			"no administrator listed": func(cfg *config.WecomConfig, _ *fakeWecomAPI) { cfg.AdminUserIDs = nil },
		} {
			cfg := testWecomConfig()
			u, api, _ := newTestWecomUsecase(t, cfg)
			setup(&u.cfg, api)
			members := membersIn("zhangsan", "quit")
			SetConsoleMemberStoreForTest(u, members)
			if err := u.ReconcileConsoleMembers(ctx); err == nil || errors.Is(err, errReconcileUnavailable) {
				t.Errorf("%s: err = %v", name, err)
			}
			if !members.hasMembership("quit") {
				t.Errorf("%s: removed a member", name)
			}
		}
		// the administrators cannot be looked up: nothing removed, tried later
		u, api, _ := newTestWecomUsecase(t, testWecomConfig())
		api.errs = map[string]error{"boss": errors.New("dial tcp: i/o timeout")}
		members := membersIn("quit")
		SetConsoleMemberStoreForTest(u, members)
		if err := u.ReconcileConsoleMembers(ctx); !errors.Is(err, errReconcileUnavailable) || !members.hasMembership("quit") {
			t.Fatalf("administrator lookup failed: %v", err)
		}
		// one of several administrators confirmed is enough
		u.cfg.AdminUserIDs = []string{"gone-admin", "boss"}
		delete(api.errs, "boss")
		u.lookupErrs = map[string]lookupFailure{}
		if err := u.ReconcileConsoleMembers(ctx); err != nil || members.hasMembership("quit") {
			t.Fatalf("with an administrator in the corp: %v", err)
		}
	})

	t.Run("once a day", func(t *testing.T) {
		u, api, _ := newTestWecomUsecase(t, testWecomConfig())
		SetConsoleMemberStoreForTest(u, membersIn("lisi"))
		u.reconcileToday()
		u.reconcileToday()
		if api.getUserHits != 1 {
			t.Fatalf("GetUser hits = %d, want 1: the day is claimed once", api.getUserHits)
		}
	})

	t.Run("WeCom switched off", func(t *testing.T) {
		u, api, _ := newTestWecomUsecase(t, config.WecomConfig{})
		members := membersIn("quit")
		SetConsoleMemberStoreForTest(u, members)
		if err := u.ReconcileConsoleMembers(ctx); err != nil || api.getUserHits != 0 || !members.hasMembership("quit") {
			t.Fatalf("reconcile with WeCom off: %v hits %d", err, api.getUserHits)
		}
	})
}

// The daily check runs at 03:17 Beijing time whatever the server's zone.
func TestWecomReconcileSchedule(t *testing.T) {
	from := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC) // 08:00 in Beijing
	want := time.Date(2026, 12, 22, 19, 17, 0, 0, time.UTC)
	if got := reconcileSchedule().Next(from); !got.Equal(want) {
		t.Fatalf("next run = %s, want %s (03:17 Beijing time)", got.UTC(), want)
	}
	// the day claimed is the Beijing date
	u, _, _ := newTestWecomUsecase(t, testWecomConfig())
	kv := &memOneTime{}
	u.kv = kv
	u.now = func() time.Time { return want }
	SetConsoleMemberStoreForTest(u, membersIn("lisi"))
	u.reconcileToday()
	if _, ok := kv.m[wecomReconcileKeyPrefix+"2026-12-23"]; !ok {
		t.Fatalf("claimed %v, want the Beijing date 2026-12-23", kv.m)
	}
}

// A round stopped by WeCom errors is tried again later the same day, a
// limited number of times; a round stopped by a safeguard is not.
func TestWecomReconcileRetry(t *testing.T) {
	setup := func() (*WecomAuthUsecase, *fakeWecomAPI, *fakeMembers, *[]time.Duration) {
		u, api, _ := newTestWecomUsecase(t, testWecomConfig())
		now := time.Date(2026, 12, 22, 19, 17, 0, 0, time.UTC)
		u.now = func() time.Time { return now }
		u.reconcileRetryWait = wecomReconcileRetryWait
		var waits []time.Duration
		u.sleep = func(_ context.Context, d time.Duration) error {
			waits = append(waits, d)
			now = now.Add(d)
			return nil
		}
		members := membersIn("lisi", "quit")
		SetConsoleMemberStoreForTest(u, members)
		return u, api, members, &waits
	}

	// WeCom recovers on the third round
	u, api, members, waits := setup()
	api.errs = map[string]error{"lisi": errors.New("dial tcp: i/o timeout")}
	u.sleep = func(next func(context.Context, time.Duration) error) func(context.Context, time.Duration) error {
		return func(ctx context.Context, d time.Duration) error {
			if len(*waits) == 1 {
				api.errs = nil
			}
			return next(ctx, d)
		}
	}(u.sleep)
	u.reconcileToday()
	if len(*waits) != 2 || (*waits)[0] != wecomReconcileRetryWait || members.hasMembership("quit") {
		t.Fatalf("waits %v, quit kept %v", *waits, members.hasMembership("quit"))
	}

	// WeCom stays down: wecomReconcileAttempts rounds, then nothing more today
	u, api, members, waits = setup()
	api.errs = map[string]error{"lisi": errors.New("dial tcp: i/o timeout")}
	u.reconcileToday()
	if len(*waits) != wecomReconcileAttempts-1 || api.getUserHits != wecomReconcileAttempts || !members.hasMembership("quit") {
		t.Fatalf("waits %v, hits %d", *waits, api.getUserHits)
	}

	// stopped by a safeguard: not tried again
	u, api, members, waits = setup()
	api.users["boss"].Status = 5
	u.reconcileToday()
	if len(*waits) != 0 || !members.hasMembership("quit") {
		t.Fatalf("safeguard: waits %v", *waits)
	}
}
