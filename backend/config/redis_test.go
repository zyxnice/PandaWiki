package config

import (
	"strings"
	"testing"
)

func TestRedisEnv(t *testing.T) {
	t.Setenv("REDIS_ADDR", "r-bp1xxxx.redis.rds.aliyuncs.com:6379")
	t.Setenv("REDIS_USERNAME", "pandawiki")
	t.Setenv("REDIS_PASSWORD", "pw")
	t.Setenv("REDIS_DB", " 5 ")
	t.Setenv("REDIS_KEY_PREFIX", "pandawiki:")
	c := &Config{}
	if err := overrideWithEnv(c); err != nil {
		t.Fatal(err)
	}
	want := RedisConfig{Addr: "r-bp1xxxx.redis.rds.aliyuncs.com:6379", Username: "pandawiki", Password: "pw", DB: 5, KeyPrefix: "pandawiki:"}
	if c.Redis != want {
		t.Fatalf("Redis = %+v, want %+v", c.Redis, want)
	}
}

func TestRedisDefaultsUnchanged(t *testing.T) {
	t.Chdir(t.TempDir())
	c, err := NewConfig()
	if err != nil {
		t.Fatal(err)
	}
	if c.Redis != (RedisConfig{Addr: "panda-wiki-redis:6379"}) {
		t.Fatalf("unexpected redis defaults: %+v", c.Redis)
	}
}

func TestRedisDBRejectsBadValue(t *testing.T) {
	for _, v := range []string{"abc", "-1", "1.5", "0x1", "one"} {
		t.Run(v, func(t *testing.T) {
			t.Chdir(t.TempDir())
			t.Setenv("REDIS_DB", v)
			if _, err := NewConfig(); err == nil || !strings.Contains(err.Error(), "REDIS_DB") {
				t.Fatalf("REDIS_DB=%q: want startup error, got %v", v, err)
			}
		})
	}
}
