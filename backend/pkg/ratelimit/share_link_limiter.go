package ratelimit

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/store/cache"
)

// ShareLinkLimits bound the wrong passwords of a share link: per client
// address (ClientKey) within ClientWindow, and of everybody within
// LinkWindow. Beyond, every try is refused until the window passes, without
// the password being checked.
type ShareLinkLimits struct {
	ClientFailures int
	ClientWindow   time.Duration
	LinkFailures   int
	LinkWindow     time.Duration
}

// ShareLinkLimiter counts wrong passwords in Redis, in fixed windows. Unlike
// the other limiters it fails closed: when Redis cannot be asked, no
// password is checked (an outage must not open the link to guessing).
type ShareLinkLimiter struct {
	cache   *cache.Cache
	limits  ShareLinkLimits
	logger  *log.Logger
	now     func() time.Time
	timeout time.Duration
}

func NewShareLinkLimiter(c *cache.Cache, limits ShareLinkLimits, logger *log.Logger) *ShareLinkLimiter {
	return &ShareLinkLimiter{cache: c, limits: limits, logger: logger.WithModule("ratelimit.share_link"), now: time.Now, timeout: MCPRedisTimeout}
}

type shareLinkWindow struct {
	key   string
	limit int
	ttl   time.Duration
	end   time.Time
}

func (l *ShareLinkLimiter) windows(linkID, ip string) []shareLinkWindow {
	now := l.now()
	w := func(prefix string, limit int, size time.Duration) shareLinkWindow {
		n := now.UnixNano() / int64(size)
		return shareLinkWindow{
			key:   fmt.Sprintf("%s:%d", prefix, n),
			limit: limit,
			ttl:   size + time.Minute,
			end:   time.Unix(0, (n+1)*int64(size)),
		}
	}
	return []shareLinkWindow{
		w("share_link_pw_client:"+linkID+":"+ClientKey(ip), l.limits.ClientFailures, l.limits.ClientWindow),
		w("share_link_pw_link:"+linkID, l.limits.LinkFailures, l.limits.LinkWindow),
	}
}

// Blocked reports how long tries of ip on linkID are refused; 0 when one is
// allowed now. An error means it is not known: refuse the try.
func (l *ShareLinkLimiter) Blocked(ctx context.Context, linkID, ip string) (time.Duration, error) {
	var wait time.Duration
	for _, w := range l.windows(linkID, ip) {
		n, err := withTimeout(ctx, l.timeout, func(ctx context.Context) (int64, error) {
			v, err := l.cache.Get(ctx, w.key).Int64()
			if errors.Is(err, redis.Nil) {
				return 0, nil
			}
			return v, err
		})
		if err != nil {
			return 0, fmt.Errorf("read wrong passwords: %w", err)
		}
		if n >= int64(w.limit) {
			if d := roundUpSecond(w.end.Sub(l.now())); d > wait {
				wait = d
			}
		}
	}
	return wait, nil
}

// Failed counts a wrong password of ip on linkID.
func (l *ShareLinkLimiter) Failed(ctx context.Context, linkID, ip string) error {
	for _, w := range l.windows(linkID, ip) {
		if _, err := withTimeout(ctx, l.timeout, func(ctx context.Context) (int64, error) {
			return l.cache.RunScript(ctx, incrWindow, w.key, w.ttl.Milliseconds()).Int64()
		}); err != nil {
			l.logger.Warn("count wrong password failed", log.String("link_id", linkID), log.Error(err))
			return err
		}
	}
	return nil
}
