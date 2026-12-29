package cache

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/chaitin/panda-wiki/config"
)

// Cache is the only way PandaWiki talks to Redis (besides the session store,
// which uses SessionKeyPrefix below). Every key goes through Key(), so
// REDIS_KEY_PREFIX isolates PandaWiki from other systems sharing the same
// Redis database (a cluster-mode Redis only has DB 0). The go-redis client is
// deliberately not embedded: a raw client call would bypass the prefix.
type Cache struct {
	client *redis.Client
	prefix string
}

func NewCache(config *config.Config) (*Cache, error) {
	rdb := redis.NewClient(&redis.Options{
		Addr:     config.Redis.Addr,
		Username: config.Redis.Username,
		Password: config.Redis.Password,
		DB:       config.Redis.DB,
		// RESP2 + no CLIENT SETINFO: the connection handshake is plain
		// AUTH/SELECT, so Redis 5 (Aliyun standard 5.0) and proxies work
		// without relying on HELLO falling back.
		Protocol:        2,
		DisableIdentity: true,
	})
	// test connection
	if err := rdb.Ping(context.Background()).Err(); err != nil {
		_ = rdb.Close()
		return nil, err
	}
	return &Cache{
		client: rdb,
		prefix: config.Redis.KeyPrefix,
	}, nil
}

// Prefix returns REDIS_KEY_PREFIX ("" when not configured).
func (cache *Cache) Prefix() string { return cache.prefix }

// Key returns the Redis key actually used for the logical key k.
func (cache *Cache) Key(k string) string { return cache.prefix + k }

// SessionKeyPrefix is the key prefix for the redistore session store; the
// store's own default is "session_".
func SessionKeyPrefix(cfg *config.Config) string { return cfg.Redis.KeyPrefix + "session_" }

func (cache *Cache) keys(ks []string) []string {
	out := make([]string, len(ks))
	for i, k := range ks {
		out[i] = cache.Key(k)
	}
	return out
}

func (cache *Cache) Close() error { return cache.client.Close() }

func (cache *Cache) Get(ctx context.Context, key string) *redis.StringCmd {
	return cache.client.Get(ctx, cache.Key(key))
}

// GetDel atomically reads and deletes key. It uses MULTI/GET/DEL/EXEC rather
// than GETDEL, which needs Redis 6.2 (Aliyun standard 5.0 lacks it).
func (cache *Cache) GetDel(ctx context.Context, key string) *redis.StringCmd {
	k := cache.Key(key)
	var get *redis.StringCmd
	_, err := cache.client.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
		get = pipe.Get(ctx, k)
		pipe.Del(ctx, k)
		return nil
	})
	if get == nil { // the transaction never ran
		get = redis.NewStringCmd(ctx, "get", k)
		get.SetErr(err)
	}
	return get
}

func (cache *Cache) Set(ctx context.Context, key string, value any, expiration time.Duration) *redis.StatusCmd {
	return cache.client.Set(ctx, cache.Key(key), value, expiration)
}

func (cache *Cache) SetNX(ctx context.Context, key string, value any, expiration time.Duration) *redis.BoolCmd {
	return cache.client.SetNX(ctx, cache.Key(key), value, expiration)
}

func (cache *Cache) Exists(ctx context.Context, keys ...string) *redis.IntCmd {
	return cache.client.Exists(ctx, cache.keys(keys)...)
}

func (cache *Cache) Del(ctx context.Context, keys ...string) *redis.IntCmd {
	return cache.client.Del(ctx, cache.keys(keys)...)
}

func (cache *Cache) TTL(ctx context.Context, key string) *redis.DurationCmd {
	return cache.client.TTL(ctx, cache.Key(key))
}

func (cache *Cache) Incr(ctx context.Context, key string) *redis.IntCmd {
	return cache.client.Incr(ctx, cache.Key(key))
}

func (cache *Cache) Expire(ctx context.Context, key string, expiration time.Duration) *redis.BoolCmd {
	return cache.client.Expire(ctx, cache.Key(key), expiration)
}

func (cache *Cache) HIncrBy(ctx context.Context, key, field string, incr int64) *redis.IntCmd {
	return cache.client.HIncrBy(ctx, cache.Key(key), field, incr)
}

// AddHook adds a go-redis hook (instrumentation, tests). Hooks see the
// commands with their prefixed keys.
func (cache *Cache) AddHook(h redis.Hook) { cache.client.AddHook(h) }

// RunScript runs a Lua script on one key (prefixed like every other key;
// one key per script keeps it valid on cluster-mode Redis). Redis 5.0 has
// EVAL/EVALSHA.
func (cache *Cache) RunScript(ctx context.Context, script *redis.Script, key string, args ...any) *redis.Cmd {
	return script.Run(ctx, cache.client, []string{cache.Key(key)}, args...)
}

func (cache *Cache) HGet(ctx context.Context, key, field string) *redis.StringCmd {
	return cache.client.HGet(ctx, cache.Key(key), field)
}

func (cache *Cache) HGetAll(ctx context.Context, key string) *redis.MapStringStringCmd {
	return cache.client.HGetAll(ctx, cache.Key(key))
}

func (cache *Cache) GetOrSet(ctx context.Context, key string, value interface{}, expiration time.Duration) (interface{}, error) {
	// Try to get the value from cache
	val, err := cache.Get(ctx, key).Result()
	if err == redis.Nil {
		// If not found, set the value
		if err := cache.Set(ctx, key, value, expiration).Err(); err != nil {
			return nil, err
		}
		return value, nil
	} else if err != nil {
		return nil, err
	}
	return val, nil
}

// DeleteKeysWithPrefix deletes every key whose logical name starts with
// prefix. Only keys under REDIS_KEY_PREFIX are scanned; glob characters in
// either prefix are escaped so they match literally.
func (cache *Cache) DeleteKeysWithPrefix(ctx context.Context, prefix string) error {
	iter := cache.client.Scan(ctx, 0, escapeGlob(cache.Key(prefix))+"*", 0).Iterator()
	for iter.Next(ctx) {
		if err := cache.client.Del(ctx, iter.Val()).Err(); err != nil {
			return err
		}
	}
	if err := iter.Err(); err != nil {
		return err
	}
	return nil
}

// DeleteKeysWithPrefixWhere deletes the keys under prefix (see
// DeleteKeysWithPrefix) whose string value matches. Keys that vanish while
// scanning are skipped.
func (cache *Cache) DeleteKeysWithPrefixWhere(ctx context.Context, prefix string, match func(value []byte) bool) error {
	iter := cache.client.Scan(ctx, 0, escapeGlob(cache.Key(prefix))+"*", 0).Iterator()
	for iter.Next(ctx) {
		key := iter.Val()
		v, err := cache.client.Get(ctx, key).Bytes()
		if errors.Is(err, redis.Nil) {
			continue
		}
		if err != nil {
			return err
		}
		if !match(v) {
			continue
		}
		if err := cache.client.Del(ctx, key).Err(); err != nil {
			return err
		}
	}
	return iter.Err()
}

func (cache *Cache) AcquireLock(ctx context.Context, key string) bool {
	result, err := cache.SetNX(ctx, key, true, 10*time.Second).Result()
	if err != nil {
		return false
	}
	return result
}

func (cache *Cache) ReleaseLock(ctx context.Context, key string) bool {
	_, err := cache.Del(ctx, key).Result()
	return err == nil
}

var globEscaper = strings.NewReplacer(`\`, `\\`, `*`, `\*`, `?`, `\?`, `[`, `\[`, `]`, `\]`)

func escapeGlob(s string) string { return globEscaper.Replace(s) }
