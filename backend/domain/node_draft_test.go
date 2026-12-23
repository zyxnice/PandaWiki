package domain

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestNodeDraftVersion(t *testing.T) {
	v := NodeDraftVersion("标题", "正文", "md")
	if len(v) != 32 {
		t.Fatalf("version %q: want 32 hex characters", v)
	}
	if v != NodeDraftVersion("标题", "正文", "md") {
		t.Fatal("not deterministic")
	}
	// every field counts, and field boundaries cannot be shifted
	for _, other := range [][3]string{
		{"标题 ", "正文", "md"},
		{"标题", "正文 ", "md"},
		{"标题", "正文", "html"},
		{"标题", "正文", ""},
		{"标题正", "文", "md"},
		{"", "标题正文", "md"},
	} {
		if NodeDraftVersion(other[0], other[1], other[2]) == v {
			t.Fatalf("%q has the same version", other)
		}
	}
}

func TestNodeDraftSnapshotPolicy(t *testing.T) {
	now := time.Now()
	cur := NodeDraftSnapshotCandidate{Version: "v2", Name: "t", Content: "body"}
	recent := &NodeDraftSnapshot{Version: "v1", Source: NodeDraftSourceAdmin, OperatorID: "a", CreatedAt: now.Add(-time.Minute)}
	same := NodeDraftSnapshotWriter{UserID: "a", Source: NodeDraftSourceAdmin, Name: "t"}
	with := func(f func(*NodeDraftSnapshot)) *NodeDraftSnapshot { s := *recent; f(&s); return &s }
	writer := func(f func(*NodeDraftSnapshotWriter)) NodeDraftSnapshotWriter { w := same; f(&w); return w }
	empty := NodeDraftSnapshotCandidate{Version: "v0", Name: "t"}

	cases := []struct {
		name string
		cur  NodeDraftSnapshotCandidate
		w    NodeDraftSnapshotWriter
		last *NodeDraftSnapshot
		want bool
	}{
		{"same person, source, within interval: merged", cur, same, recent, false},
		{"first snapshot", cur, same, nil, true},
		{"another person writes", cur, writer(func(w *NodeDraftSnapshotWriter) { w.UserID = "b" }), recent, true},
		{"newest snapshot taken by someone else", cur, same, with(func(s *NodeDraftSnapshot) { s.OperatorID = "b" }), true},
		{"another source", cur, writer(func(w *NodeDraftSnapshotWriter) { w.Source = NodeDraftSourceMCP }), recent, true},
		{"interval passed", cur, same, with(func(s *NodeDraftSnapshot) { s.CreatedAt = now.Add(-NodeDraftSnapshotInterval) }), true},
		{"forced overwrite", cur, writer(func(w *NodeDraftSnapshotWriter) { w.Force = true }), recent, true},
		{"restore", cur, writer(func(w *NodeDraftSnapshotWriter) { w.Source = NodeDraftSourceRestore }), recent, true},
		// restoring twice in a row: the newest snapshot is the same person's
		// restore, within the interval
		{"restore after own restore", cur, writer(func(w *NodeDraftSnapshotWriter) { w.Source = NodeDraftSourceRestore }),
			with(func(s *NodeDraftSnapshot) { s.Source = NodeDraftSourceRestore }), true},
		{"already kept by this writer", NodeDraftSnapshotCandidate{Version: "v1", Content: "body"}, writer(func(w *NodeDraftSnapshotWriter) { w.Force = true }), recent, false},
		// the same draft kept by someone else: the snapshot records who
		// replaces it now
		{"already kept by someone else", NodeDraftSnapshotCandidate{Version: "v1", Content: "body"}, writer(func(w *NodeDraftSnapshotWriter) { w.UserID = "c" }), recent, true},
		{"new document, empty body, title kept", empty, same, nil, false},
		{"empty body, title changed", empty, writer(func(w *NodeDraftSnapshotWriter) { w.Name = "t2" }), nil, true},
		{"empty body, someone else writes", empty, writer(func(w *NodeDraftSnapshotWriter) { w.UserID = "b" }), recent, true},
		{"empty body, forced", empty, writer(func(w *NodeDraftSnapshotWriter) { w.Force = true }), nil, true},
	}
	for _, c := range cases {
		if got := NodeDraftSnapshotPolicy(c.cur, c.w, c.last, now); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

func TestNodeDraftAuthorOf(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 4, 5, 678901000, time.UTC)
	stamp := NewNodeDraftStamp("v1", "a", NodeDraftSourceMCP, at)
	last := func(user string, source NodeDraftSource) *NodeDraftSnapshot {
		return &NodeDraftSnapshot{OperatorID: user, Source: source}
	}
	for _, c := range []struct {
		what    string
		stamp   NodeDraftStamp
		version string
		last    *NodeDraftSnapshot
		want    NodeDraftAuthor
	}{
		{"new document", stamp, "v1", nil, NodeDraftAuthor{"a", NodeDraftSourceMCP, &at}},
		{"same writer as the newest snapshot", stamp, "v1", last("a", NodeDraftSourceMCP), NodeDraftAuthor{"a", NodeDraftSourceMCP, &at}},
		// written by a version without stamps: the snapshot knows who, not when
		{"stale stamp", stamp, "v2", last("b", NodeDraftSourceAdmin), NodeDraftAuthor{"b", NodeDraftSourceAdmin, nil}},
		{"stale stamp, no snapshot", stamp, "v2", nil, NodeDraftAuthor{}},
		// ... also when it wrote the stamped content again
		{"stamp older than the newest snapshot", stamp, "v1", last("b", NodeDraftSourceRestore), NodeDraftAuthor{"b", NodeDraftSourceRestore, nil}},
		{"old data", NodeDraftStamp{}, "v1", nil, NodeDraftAuthor{}},
		{"old data with a snapshot", NodeDraftStamp{}, "v1", last("b", NodeDraftSourceAdmin), NodeDraftAuthor{"b", NodeDraftSourceAdmin, nil}},
	} {
		got := NodeDraftAuthorOf(c.stamp, c.version, c.last)
		if got.EditorID != c.want.EditorID || got.Source != c.want.Source || (got.EditedAt == nil) != (c.want.EditedAt == nil) ||
			(got.EditedAt != nil && !got.EditedAt.Equal(*c.want.EditedAt)) {
			t.Errorf("%s: %+v, want %+v", c.what, got, c.want)
		}
	}
}

func TestNodeDraftContentSource(t *testing.T) {
	stamp := NodeDraftStamp{FirstSnapshotID: "7", FirstSnapshotSource: NodeDraftSourceImport}
	item := func(id int64, editor, operator string, source NodeDraftSource) *NodeDraftSnapshotListItem {
		return &NodeDraftSnapshotListItem{ID: id, EditorID: editor, OperatorID: operator, Source: source}
	}
	restored := item(8, "a", "b", NodeDraftSourceRestore)
	for _, c := range []struct {
		what    string
		s, prev *NodeDraftSnapshotListItem
		want    NodeDraftSource
	}{
		{"the first one", item(7, "a", "a", NodeDraftSourceAdmin), nil, NodeDraftSourceImport},
		// its own source, not that of the restore that replaced it
		{"replaced by a restore", restored, item(7, "", "a", NodeDraftSourceMCP), NodeDraftSourceMCP},
		{"after the restore", item(9, "b", "b", NodeDraftSourceAdmin), restored, NodeDraftSourceRestore},
		{"the one before is gone", restored, nil, ""},
		{"the one before is of someone else", item(9, "c", "c", NodeDraftSourceAdmin), restored, ""},
		{"nobody recorded", item(9, "", "c", NodeDraftSourceAdmin), item(8, "", "", NodeDraftSourceAdmin), ""},
	} {
		if got := NodeDraftContentSource(c.s, c.prev, stamp); got != c.want {
			t.Errorf("%s: %q, want %q", c.what, got, c.want)
		}
	}
	if got := NodeDraftContentSource(item(7, "", "a", NodeDraftSourceAdmin), nil, NodeDraftStamp{}); got != "" {
		t.Errorf("old data: %q", got)
	}
}

func TestNodeDraftTimedSnapshots(t *testing.T) {
	timed := func(s NodeDraftStamp) string {
		var ids []int64
		for id := int64(1); id <= 9; id++ {
			if s.Timed(id) {
				ids = append(ids, id)
			}
		}
		return fmt.Sprint(ids)
	}
	last := func(id int64) *NodeDraftSnapshot { return &NodeDraftSnapshot{ID: id} }
	none := NodeDraftStamp{}
	first := none.SnapshotTaken(3, none, last(2)) // 2: of a version without stamps
	next := none.SnapshotTaken(4, first, last(3))
	for _, c := range []struct {
		what  string
		stamp NodeDraftStamp
		want  string
	}{
		{"old data", none, "[]"},
		{"the first one", first, "[3]"},
		{"in a row", next, "[3 4]"},
		{"a version without stamps took 5", none.SnapshotTaken(6, next, last(5)), "[6]"},
		{"the ones before expired", none.SnapshotTaken(6, next, nil), "[6]"},
		{"unusable", NodeDraftStamp{TimedFrom: "x", TimedTo: "9"}, "[]"},
	} {
		if got := timed(c.stamp); got != c.want {
			t.Errorf("%s: timed %s, want %s", c.what, got, c.want)
		}
	}
}

func TestNodeDraftEditedAt(t *testing.T) {
	edited := time.Date(2026, 1, 2, 3, 4, 5, 678901234, time.UTC)
	row := time.Date(2026, 1, 2, 11, 4, 5, 678903000, time.FixedZone("", 8*3600))
	stamp := NodeDraftStamp{EditedAt: edited.Format(time.RFC3339Nano), RowTime: NodeDraftRowTime(row)}
	later := row.Add(time.Microsecond)
	for _, c := range []struct {
		what     string
		stamp    NodeDraftStamp
		editTime time.Time
		want     time.Time
	}{
		{"recorded", stamp, row, edited},
		{"read in another zone", stamp, row.UTC(), edited},
		{"read from a column without a zone", stamp, time.Date(2026, 1, 2, 11, 4, 5, 678903000, time.UTC), edited},
		{"written later without a stamp", stamp, later, later},
		{"no stamp", NodeDraftStamp{}, row, row},
		{"no row time", NodeDraftStamp{EditedAt: stamp.EditedAt}, row, row},
	} {
		if got := NodeDraftEditedAt(c.stamp, c.editTime); !got.Equal(c.want) {
			t.Errorf("%s: %v, want %v", c.what, got, c.want)
		}
	}
}

// The stamp is stored in nodes.meta and never part of an API answer.
func TestNodeMetaDraftStamp(t *testing.T) {
	m := NodeMeta{Summary: "s", ContentType: ContentTypeMD, NodeDraftStamp: NewNodeDraftStamp("v1", "u1", NodeDraftSourceMCP, time.Now())}
	stored, err := m.Value()
	if err != nil {
		t.Fatal(err)
	}
	var back NodeMeta
	if err := back.Scan(stored); err != nil || back != m {
		t.Fatalf("stored %s, read %+v (%v), want %+v", stored, back, err, m)
	}
	if !strings.Contains(string(stored.([]byte)), `"draft_editor_id":"u1"`) {
		t.Errorf("stored %s", stored)
	}
	api, err := json.Marshal(m)
	if err != nil || string(api) != `{"summary":"s","emoji":"","content_type":"md"}` {
		t.Errorf("api %s (%v)", api, err)
	}
	if stored, _ = (NodeMeta{Summary: "s"}).Value(); string(stored.([]byte)) != `{"summary":"s","emoji":"","content_type":""}` {
		t.Errorf("without a stamp: %s", stored)
	}
}

func TestNodeDraftSnapshotsToPrune(t *testing.T) {
	rows := func(n int, size int64) []NodeDraftSnapshotSize {
		out := make([]NodeDraftSnapshotSize, n)
		for i := range out {
			out[i] = NodeDraftSnapshotSize{ID: int64(n - i), ContentSize: size} // newest first
		}
		return out
	}
	if got := NodeDraftSnapshotsToPrune(rows(NodeDraftSnapshotMaxPerNode, 1)); len(got) != 0 {
		t.Fatalf("at the limit: %v", got)
	}
	got := NodeDraftSnapshotsToPrune(rows(NodeDraftSnapshotMaxPerNode+2, 1))
	if fmt.Sprint(got) != "[2 1]" {
		t.Fatalf("over the count: %v, want the two oldest", got)
	}
	// bytes: oldest dropped first, the newest always kept
	if got := NodeDraftSnapshotsToPrune(rows(3, 30<<20)); fmt.Sprint(got) != "[1]" {
		t.Fatalf("over the size: %v", got)
	}
	if got := NodeDraftSnapshotsToPrune(rows(2, 100<<20)); fmt.Sprint(got) != "[1]" {
		t.Fatalf("one huge body: %v", got)
	}
}

func TestNodeDraftConflictError(t *testing.T) {
	err := fmt.Errorf("save: %w", &NodeDraftConflictError{Conflict: NodeDraftConflict{CurrentVersion: "v9"}})
	if !errors.Is(err, ErrNodeDraftConflict) {
		t.Fatal("errors.Is")
	}
	var c *NodeDraftConflictError
	if !errors.As(err, &c) || c.Conflict.CurrentVersion != "v9" {
		t.Fatal("errors.As")
	}
}
