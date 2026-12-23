package usecase

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/pkg/wecomauth"
)

// gatedSource is a directory that stops reading when its context ends, like
// the WeCom client. With gate set, a read signals entered and waits for
// release (or its context).
type gatedSource struct {
	mu      sync.Mutex
	err     error
	gate    bool
	entered chan struct{}
	release chan struct{}
	reads   atomic.Int32
}

func (s *gatedSource) ListDepartments(ctx context.Context) ([]wecomauth.Department, error) {
	s.reads.Add(1)
	s.mu.Lock()
	gate, err := s.gate, s.err
	s.mu.Unlock()
	if gate {
		s.entered <- struct{}{}
		select {
		case <-s.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if err != nil {
		return nil, err
	}
	return []wecomauth.Department{{ID: 1, Name: "示例公司"}}, nil
}

func (s *gatedSource) ListDepartmentMembers(ctx context.Context, _ int64) ([]wecomauth.DepartmentMember, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return []wecomauth.DepartmentMember{{UserID: "zhangsan", Name: "张三", Department: []int64{1}}}, nil
}

func (s *gatedSource) setErr(err error) {
	s.mu.Lock()
	s.err = err
	s.mu.Unlock()
}

func newGatedDirectory() (*wecomDirectory, *gatedSource, *time.Time) {
	src := &gatedSource{entered: make(chan struct{}, 4), release: make(chan struct{})}
	now := time.Now()
	return newWecomDirectory(src, func() time.Time { return now }, log.NewLogger(&config.Config{})), src, &now
}

// A caller going away while the directory is read does not fail the read
// for the others waiting on it.
func TestWecomDirectoryCallerCancelled(t *testing.T) {
	d, src, _ := newGatedDirectory()
	src.gate = true
	ctxA, cancelA := context.WithCancel(context.Background())
	errA := make(chan error, 1)
	go func() {
		_, err := d.Get(ctxA, false)
		errA <- err
	}()
	<-src.entered // A started the read
	type result struct {
		dir *wecomauth.Directory
		err error
	}
	resB := make(chan result, 1)
	go func() {
		dir, err := d.Get(context.Background(), false)
		resB <- result{dir, err}
	}()
	time.Sleep(100 * time.Millisecond) // B waits on the same read
	cancelA()
	if err := <-errA; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled caller: %v", err)
	}
	close(src.release)
	b := <-resB
	if b.err != nil || b.dir == nil || b.dir.Member("zhangsan") == nil {
		t.Fatalf("the other caller: %+v %v", b.dir, b.err)
	}
	if n := src.reads.Load(); n != 1 {
		t.Fatalf("%d reads, want 1 shared", n)
	}
}

// A failed read is a failure, not the previous directory passed off as
// fresh once it has expired; the failure is returned again, without
// reading, for wecomDirectoryFailCooldown, and WeCom working again is seen
// right after.
func TestWecomDirectoryFailure(t *testing.T) {
	d, src, now := newGatedDirectory()
	ctx := context.Background()
	if _, err := d.Get(ctx, false); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(wecomDirectoryTTL + time.Second)
	src.setErr(&wecomauth.APIError{Code: 45009, Message: "api freq out of limit"})
	dir, err := d.Get(ctx, false)
	if !errors.Is(err, ErrWecomDirectoryLimited) || dir != nil {
		t.Fatalf("expired directory and a failed read: %+v %v", dir, err)
	}
	if n := src.reads.Load(); n != 2 {
		t.Fatalf("%d reads", n)
	}

	// within the cooldown: the same failure, nothing read, refresh or not
	*now = now.Add(wecomDirectoryFailCooldown - time.Second)
	for _, refresh := range []bool{false, true} {
		if dir, err := d.Get(ctx, refresh); !errors.Is(err, ErrWecomDirectoryLimited) || dir != nil {
			t.Fatalf("refresh=%v in the cooldown: %+v %v", refresh, dir, err)
		}
	}
	if n := src.reads.Load(); n != 2 {
		t.Fatalf("read %d times in the cooldown", n)
	}

	// after it: read again, and WeCom is back
	src.setErr(nil)
	*now = now.Add(2 * time.Second)
	if dir, err := d.Get(ctx, false); err != nil || dir == nil {
		t.Fatalf("after the cooldown: %v", err)
	}
	if n := src.reads.Load(); n != 3 {
		t.Fatalf("%d reads", n)
	}

	// a failed refresh leaves the directory still within its TTL usable
	*now = now.Add(wecomDirectoryMinRefresh + time.Second)
	src.setErr(errors.New("dial tcp: i/o timeout"))
	if _, err := d.Get(ctx, true); !errors.Is(err, ErrWecomDirectoryUnavailable) {
		t.Fatalf("failed refresh: %v", err)
	}
	if dir, err := d.Get(ctx, false); err != nil || dir == nil {
		t.Fatalf("directory within its TTL after a failed refresh: %v", err)
	}
}

// A refresh that reads the directory again forgets the statuses the picker
// remembered, so that a member disabled since is not offered; members are
// checked again only as they are shown.
func TestWecomPickerRefreshForgetsStatuses(t *testing.T) {
	u, api, _ := newPickerUsecase(t)
	now := time.Now()
	u.now = func() time.Time { return now }
	ctx := context.Background()
	r, err := u.SearchWecomMembers(ctx, testKB, "张三", 0)
	if err != nil || len(r.Members) != 2 {
		t.Fatalf("search: %+v %v", r, err)
	}
	hits := api.getUserHits()
	api.mu.Lock()
	api.users["zhangsan"].Status = 2 // disabled since
	api.mu.Unlock()

	// a refresh right after the read reuses it: nothing forgotten
	if _, err := u.WecomDirectory(ctx, true); err != nil {
		t.Fatal(err)
	}
	if r, _ := u.SearchWecomMembers(ctx, testKB, "张三", 0); len(r.Members) != 2 || api.getUserHits() != hits {
		t.Fatalf("refresh reusing the read: %v, statuses %d -> %d", ids(r.Members), hits, api.getUserHits())
	}

	now = now.Add(wecomDirectoryMinRefresh + time.Second)
	if _, err := u.WecomDirectory(ctx, true); err != nil {
		t.Fatal(err)
	}
	if n := api.getUserHits(); n != hits {
		t.Fatalf("the refresh itself asked %d statuses", n-hits)
	}
	r, err = u.SearchWecomMembers(ctx, testKB, "张三", 0)
	if err != nil || len(r.Members) != 1 || r.Members[0].WecomUserID != "zhangsan2" {
		t.Fatalf("after the refresh: %+v %v", r, err)
	}
	// only the members matched were asked again
	if n := api.getUserHits() - hits; n != r.Matched {
		t.Fatalf("%d statuses asked, %d matched", n, r.Matched)
	}
}
