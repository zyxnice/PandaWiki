package usecase

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/pkg/wecomauth"
)

const (
	// the corp directory is read again after this long
	wecomDirectoryTTL = 10 * time.Minute
	// a manual refresh within this long of the last read returns that read
	wecomDirectoryMinRefresh = 30 * time.Second
	// at most this many WeCom calls at once while reading the directory
	// (one member list per department)
	wecomDirectoryConcurrency = 4
	// a read of the directory is given up after this long
	wecomDirectoryTimeout = 2 * time.Minute
	// after a failed read, the directory is not read again for this long:
	// callers get the same failure instead of each starting a full read of
	// a WeCom that is failing (or rate-limiting). Short, so that WeCom
	// working again is seen soon.
	wecomDirectoryFailCooldown = 30 * time.Second
)

// Failures to read the corp directory, as shown to whoever adds members. A
// failure never reads as "nobody found".
var (
	ErrWecomDirectoryUnavailable = errors.New("暂时拉不到企业微信通讯录，请稍后再试，或按账号添加")
	ErrWecomDirectoryLimited     = errors.New("企业微信接口调用太频繁，暂时拉不到通讯录，请几分钟后再试")
	ErrWecomDirectoryForbidden   = errors.New("企业微信拒绝了读取通讯录，请检查自建应用的可见范围、接口权限和企业可信 IP")
)

// wecomDirectory keeps the corp directory (departments and their members,
// as the self-built app sees them) in memory for wecomDirectoryTTL. One
// read runs at a time; callers arriving meanwhile share it. Reading touches
// no database. Meant to be shared by everything that needs the directory
// (adding members now, a synchronization of departments later).
type wecomDirectory struct {
	src         wecomauth.DirectorySource
	ttl         time.Duration
	minRefresh  time.Duration
	concurrency int
	timeout     time.Duration
	// failCooldown: see wecomDirectoryFailCooldown
	failCooldown time.Duration
	now          func() time.Time
	logger       *log.Logger

	mu   sync.Mutex
	snap *wecomauth.Directory
	// lastErr: the failure of the last read, at lastErrAt; nil once a read
	// succeeds (guarded by mu)
	lastErr   error
	lastErrAt time.Time
	flight    singleflight.Group
}

func newWecomDirectory(src wecomauth.DirectorySource, now func() time.Time, logger *log.Logger) *wecomDirectory {
	return &wecomDirectory{
		src:          src,
		ttl:          wecomDirectoryTTL,
		minRefresh:   wecomDirectoryMinRefresh,
		concurrency:  wecomDirectoryConcurrency,
		timeout:      wecomDirectoryTimeout,
		failCooldown: wecomDirectoryFailCooldown,
		now:          now,
		logger:       logger,
	}
}

// Get returns the directory, read again when it is older than the TTL or,
// with refresh, older than minRefresh. A failed read returns one of the
// ErrWecomDirectory* errors and keeps nothing: the previous directory is
// not served once expired. Within failCooldown of a failed read, the
// directory is not read: that failure is returned again.
func (d *wecomDirectory) Get(ctx context.Context, refresh bool) (*wecomauth.Directory, error) {
	d.mu.Lock()
	snap, lastErr, lastErrAt := d.snap, d.lastErr, d.lastErrAt
	d.mu.Unlock()
	now := d.now()
	if snap != nil {
		age := now.Sub(snap.FetchedAt)
		if age < d.minRefresh || (!refresh && age < d.ttl) {
			return snap, nil
		}
	}
	if lastErr != nil && now.Sub(lastErrAt) < d.failCooldown {
		return nil, lastErr
	}
	// the read is shared: a caller going away must not fail the others
	ch := d.flight.DoChan("directory", func() (any, error) {
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), d.timeout)
		defer cancel()
		start := d.now()
		dir, err := wecomauth.FetchDirectory(rctx, d.src, d.concurrency, start)
		if err != nil {
			d.logger.Error("read wecom directory failed", log.Error(err))
			err = classifyDirectoryError(err)
			d.mu.Lock()
			d.lastErr, d.lastErrAt = err, d.now()
			d.mu.Unlock()
			return nil, err
		}
		d.mu.Lock()
		d.snap, d.lastErr = dir, nil
		d.mu.Unlock()
		d.logger.Info("wecom directory read", log.Int("departments", len(dir.Departments)), log.Int("members", len(dir.Members)),
			log.Any("all_in_root", dir.AllInRoot()), log.String("took", d.now().Sub(start).String()))
		return dir, nil
	})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case r := <-ch:
		if r.Err != nil {
			return nil, r.Err
		}
		return r.Val.(*wecomauth.Directory), nil
	}
}

// Cached returns the last directory read, however old, or nil.
func (d *wecomDirectory) Cached() *wecomauth.Directory {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.snap
}

// classifyDirectoryError maps a failed read to the text shown; the cause
// stays wrapped for the log.
func classifyDirectoryError(err error) error {
	var apiErr *wecomauth.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.Code {
		case 45009, 45033: // call frequency / concurrency limit
			return fmt.Errorf("%w: %w", ErrWecomDirectoryLimited, err)
		case 48002, 60011, 60020, 301002: // no API permission, out of visible range, untrusted IP, token of another app
			return fmt.Errorf("%w: %w", ErrWecomDirectoryForbidden, err)
		}
	}
	return fmt.Errorf("%w: %w", ErrWecomDirectoryUnavailable, err)
}
