package cache

import (
	"bytes"
	"context"
	"encoding/gob"
	"testing"

	"github.com/alicebob/miniredis/v2"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/store/cache"
)

func gobSession(t *testing.T, values map[any]any) string {
	t.Helper()
	var buf bytes.Buffer
	if err := gob.NewEncoder(&buf).Encode(values); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

// Changing the access settings of one knowledge base signs out its visitors
// only.
func TestClearKBSessions(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb, err := cache.NewCache(&config.Config{Redis: config.RedisConfig{Addr: mr.Addr(), KeyPrefix: "pw:"}})
	if err != nil {
		t.Fatal(err)
	}
	r := NewKBRepo(rdb)
	ctx := context.Background()
	set := func(k, v string) {
		if err := mr.Set(k, v); err != nil {
			t.Fatal(err)
		}
	}
	set("pw:session_a1", gobSession(t, map[any]any{"kb_id": "A", "user_id": uint(1)}))
	set("pw:session_a2", gobSession(t, map[any]any{"kb_id": "A", "user_id": uint(2), "source_type": "wecom", "wecom_userid": "x"}))
	set("pw:session_b", gobSession(t, map[any]any{"kb_id": "B", "user_id": uint(3)}))
	set("pw:session_none", gobSession(t, map[any]any{"other": "x"}))
	set("pw:session_junk", "not gob")
	set("pw:A", "cached kb")
	set("session_a_foreign", gobSession(t, map[any]any{"kb_id": "A"})) // another system's key

	if err := r.ClearKBSessions(ctx, "A"); err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]bool{
		"pw:session_a1": false, "pw:session_a2": false, "pw:session_junk": false,
		"pw:session_b": true, "pw:session_none": true, "pw:A": true, "session_a_foreign": true,
	} {
		if got := mr.Exists(k); got != want {
			t.Errorf("%s exists = %v, want %v", k, got, want)
		}
	}
}
