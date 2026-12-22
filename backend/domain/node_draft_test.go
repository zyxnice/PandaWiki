package domain

import (
	"errors"
	"fmt"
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
	cur := NodeDraftSnapshotCandidate{Version: "v2", Content: "body", EditorID: "a"}
	recent := &NodeDraftSnapshot{Version: "v1", Source: NodeDraftSourceAdmin, OperatorID: "a", CreatedAt: now.Add(-time.Minute)}
	same := NodeDraftSnapshotWriter{UserID: "a", Source: NodeDraftSourceAdmin}
	with := func(f func(*NodeDraftSnapshot)) *NodeDraftSnapshot { s := *recent; f(&s); return &s }

	cases := []struct {
		name string
		cur  NodeDraftSnapshotCandidate
		w    NodeDraftSnapshotWriter
		last *NodeDraftSnapshot
		want bool
	}{
		{"same person, source, within interval: merged", cur, same, recent, false},
		{"first snapshot", cur, same, nil, true},
		{"another person writes", cur, NodeDraftSnapshotWriter{UserID: "b", Source: NodeDraftSourceAdmin}, recent, true},
		{"draft last edited by someone else", NodeDraftSnapshotCandidate{Version: "v2", Content: "body", EditorID: "b"}, same, recent, true},
		{"newest snapshot taken by someone else", cur, same, with(func(s *NodeDraftSnapshot) { s.OperatorID = "b" }), true},
		{"another source", cur, NodeDraftSnapshotWriter{UserID: "a", Source: NodeDraftSourceMCP}, recent, true},
		{"interval passed", cur, same, with(func(s *NodeDraftSnapshot) { s.CreatedAt = now.Add(-NodeDraftSnapshotInterval) }), true},
		{"forced overwrite", cur, NodeDraftSnapshotWriter{UserID: "a", Source: NodeDraftSourceAdmin, Force: true}, recent, true},
		{"restore", cur, NodeDraftSnapshotWriter{UserID: "a", Source: NodeDraftSourceRestore}, recent, true},
		{"already the newest snapshot", NodeDraftSnapshotCandidate{Version: "v1", Content: "body", EditorID: "b"}, NodeDraftSnapshotWriter{UserID: "c", Force: true}, recent, false},
		{"empty body", NodeDraftSnapshotCandidate{Version: "v2", EditorID: "b"}, NodeDraftSnapshotWriter{UserID: "c", Force: true}, nil, false},
	}
	for _, c := range cases {
		if got := NodeDraftSnapshotPolicy(c.cur, c.w, c.last, now); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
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
