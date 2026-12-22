// Package cachetest provides a Redis for tests and helpers that prove
// PandaWiki leaves other systems' keys in a shared Redis database alone.
// Only imported from _test.go files.
//
// By default every test gets its own in-process miniredis. Set
// PW_IT_REDIS_ADDR (plus PW_IT_REDIS_PASSWORD if the default user has one)
// to run against a real Redis instead; the test FLUSHes the DBs it uses, so
// never point it at a Redis holding real data.
package cachetest

import (
	"context"
	"fmt"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"github.com/chaitin/panda-wiki/config"
)

// Server is a Redis that tests may freely wipe.
type Server struct {
	Addr     string
	Real     bool
	mini     *miniredis.Miniredis
	adminPwd string
}

// Start returns a fresh miniredis, or the real Redis named by PW_IT_REDIS_ADDR.
func Start(t *testing.T) *Server {
	t.Helper()
	if addr := os.Getenv("PW_IT_REDIS_ADDR"); addr != "" {
		return &Server{Addr: addr, Real: true, adminPwd: os.Getenv("PW_IT_REDIS_PASSWORD")}
	}
	m := miniredis.RunT(t)
	return &Server{Addr: m.Addr(), mini: m}
}

// Admin returns a client for db as the default (admin) user.
func (s *Server) Admin(t *testing.T, db int) *redis.Client {
	t.Helper()
	c := redis.NewClient(&redis.Options{Addr: s.Addr, Password: s.adminPwd, DB: db})
	t.Cleanup(func() { _ = c.Close() })
	return c
}

// Flush empties db.
func (s *Server) Flush(t *testing.T, db int) {
	t.Helper()
	if err := s.Admin(t, db).FlushDB(context.Background()).Err(); err != nil {
		t.Fatal(err)
	}
}

// SupportsACL reports whether the server has Redis 6 ACL users (AUTH user
// password). Aliyun standard 5.0 does not; there an account is used as
// REDIS_PASSWORD="account:password" instead.
func (s *Server) SupportsACL(t *testing.T) bool {
	t.Helper()
	if s.mini != nil {
		return true
	}
	info, err := s.Admin(t, 0).Info(context.Background(), "server").Result()
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(info, "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "redis_version:"); ok {
			return !strings.HasPrefix(v, "5.") && !strings.HasPrefix(v, "4.")
		}
	}
	t.Fatal("redis_version not found in INFO")
	return false
}

// AddUser creates an ACL user (like an Aliyun Redis account) allowed to run
// everything on every key.
func (s *Server) AddUser(t *testing.T, user, password string) {
	t.Helper()
	if s.mini != nil {
		// once users exist miniredis wants AUTH from everyone
		if s.adminPwd == "" {
			s.adminPwd = "admin-pw"
			s.mini.RequireAuth(s.adminPwd)
		}
		s.mini.RequireUserAuth(user, password)
		return
	}
	admin := s.Admin(t, 0)
	err := admin.Do(context.Background(), "ACL", "SETUSER", user, "reset", "on", ">"+password, "~*", "&*", "+@all").Err()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { admin.Do(context.Background(), "ACL", "DELUSER", user) })
}

// Config returns a PandaWiki config pointing at this server.
func (s *Server) Config(user, password string, db int, prefix string) *config.Config {
	if user == "" && password == "" {
		password = s.adminPwd
	}
	return &config.Config{Redis: config.RedisConfig{
		Addr: s.Addr, Username: user, Password: password, DB: db, KeyPrefix: prefix,
	}}
}

type value struct {
	Type   string
	Data   any
	HasTTL bool
	TTL    time.Duration
}

// Snapshot is the exact content of a set of keys.
type Snapshot map[string]value

// ForeignKeys are keys "another system" keeps in the same Redis DB. They
// deliberately reuse every unprefixed name PandaWiki itself uses.
func ForeignKeys(kbID, ip string) map[string]any {
	hour := time.Now().Format("2006-01-02-15")
	return map[string]any{
		"session_OTHERAPP1":        "other system login session",
		"session_OTHERAPP2":        "another session",
		"session_":                 "edge case",
		"SessionKey":               "other system cookie secret",
		kbID:                       "other system value under the kb id",
		"login_attempts:" + ip:     "3",
		"login_lock:" + ip:         "1",
		"GetOrCreateAuth:" + kbID:  "other lock",
		"geo:" + kbID + ":" + hour: map[string]string{"CN|Beijing|Beijing": "42"},
		"wecom-aibot-msg-1":        "other",
		"pandawiki":                "looks like the prefix but is not",
		"pandawikisession_x":       "prefix without separator",
		// matches the *unescaped* glob pw[1]*:session_* (prefix "pw[1]*:")
		"pw1x:session_glob":           "would match an unescaped glob",
		"other:list":                  []string{"a", "b"},
		"other:set":                   []string{"x"},
		"access_token:dingtalk:other": "tok",
	}
}

// Seed writes keys into db (strings and hashes; "other:list"/"other:set" as
// list/set) with a one-hour TTL on every second key, and returns their snapshot.
func Seed(t *testing.T, c *redis.Client, keys map[string]any) Snapshot {
	t.Helper()
	ctx := context.Background()
	names := make([]string, 0, len(keys))
	for k := range keys {
		names = append(names, k)
	}
	sort.Strings(names)
	for i, k := range names {
		var err error
		switch v := keys[k].(type) {
		case string:
			err = c.Set(ctx, k, v, 0).Err()
		case map[string]string:
			err = c.HSet(ctx, k, v).Err()
		case []string:
			if strings.HasSuffix(k, ":set") {
				err = c.SAdd(ctx, k, v).Err()
			} else {
				err = c.RPush(ctx, k, v).Err()
			}
		default:
			t.Fatalf("unsupported seed value %T", v)
		}
		if err != nil {
			t.Fatal(err)
		}
		if i%2 == 1 {
			if err := c.Expire(ctx, k, time.Hour).Err(); err != nil {
				t.Fatal(err)
			}
		}
	}
	return Take(t, c, names)
}

// Take snapshots the given keys.
func Take(t *testing.T, c *redis.Client, names []string) Snapshot {
	t.Helper()
	ctx := context.Background()
	snap := Snapshot{}
	for _, k := range names {
		typ, err := c.Type(ctx, k).Result()
		if err != nil {
			t.Fatal(err)
		}
		v := value{Type: typ}
		switch typ {
		case "none":
		case "string":
			v.Data, err = c.Get(ctx, k).Result()
		case "hash":
			v.Data, err = c.HGetAll(ctx, k).Result()
		case "list":
			v.Data, err = c.LRange(ctx, k, 0, -1).Result()
		case "set":
			var m []string
			m, err = c.SMembers(ctx, k).Result()
			sort.Strings(m)
			v.Data = m
		default:
			t.Fatalf("unsupported type %s for %q", typ, k)
		}
		if err != nil {
			t.Fatal(err)
		}
		ttl, err := c.PTTL(ctx, k).Result()
		if err != nil {
			t.Fatal(err)
		}
		v.HasTTL, v.TTL = ttl > 0, ttl
		snap[k] = v
	}
	return snap
}

// AssertUnchanged fails if any snapshotted key changed type, value, or TTL
// (a TTL may only have counted down, and by less than a minute).
func AssertUnchanged(t *testing.T, c *redis.Client, before Snapshot) {
	t.Helper()
	names := make([]string, 0, len(before))
	for k := range before {
		names = append(names, k)
	}
	after := Take(t, c, names)
	for _, k := range names {
		b, a := before[k], after[k]
		if a.Type != b.Type || !reflect.DeepEqual(a.Data, b.Data) || a.HasTTL != b.HasTTL {
			t.Errorf("foreign key %q changed: before %+v, after %+v", k, b, a)
			continue
		}
		if b.HasTTL && (a.TTL > b.TTL || b.TTL-a.TTL > time.Minute) {
			t.Errorf("foreign key %q TTL changed: before %v, after %v", k, b.TTL, a.TTL)
		}
	}
}

// AllKeys lists every key in the client's DB.
func AllKeys(t *testing.T, c *redis.Client) []string {
	t.Helper()
	var keys []string
	iter := c.Scan(context.Background(), 0, "*", 0).Iterator()
	for iter.Next(context.Background()) {
		keys = append(keys, iter.Val())
	}
	if err := iter.Err(); err != nil {
		t.Fatal(err)
	}
	sort.Strings(keys)
	return keys
}

// AssertOwnKeysPrefixed fails if a key that is not in foreign lacks prefix,
// and returns PandaWiki's own keys.
func AssertOwnKeysPrefixed(t *testing.T, c *redis.Client, foreign Snapshot, prefix string) []string {
	t.Helper()
	var own []string
	for _, k := range AllKeys(t, c) {
		if _, ok := foreign[k]; ok {
			continue
		}
		if !strings.HasPrefix(k, prefix) {
			t.Errorf("PandaWiki wrote key %q outside REDIS_KEY_PREFIX %q", k, prefix)
		}
		own = append(own, k)
	}
	return own
}

// MustContain fails unless keys contains want.
func MustContain(t *testing.T, keys []string, want string) {
	t.Helper()
	for _, k := range keys {
		if k == want {
			return
		}
	}
	t.Errorf("expected key %q, have %s", want, fmt.Sprint(keys))
}
