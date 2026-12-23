package domain

import (
	"fmt"
	"slices"
	"testing"
)

func TestPlanNavRelease(t *testing.T) {
	navs := []*Nav{
		{ID: "same", Name: "Same", Position: 1},
		{ID: "renamed", Name: "New name", Position: 2},
		{ID: "moved", Name: "Moved", Position: 3},
		{ID: "new", Name: "New", Position: 4},
	}
	prev := []*NavRelease{
		{ID: "x", ReleaseID: "r", NavID: "moved", Name: "Moved", Position: 0.5},
		{NavID: "same", Name: "Same", Position: 1},
		{NavID: "renamed", Name: "Old name", Position: 2},
		{NavID: "deleted", Name: "Deleted", Position: 9},
	}
	for _, c := range []struct {
		what   string
		prev   []*NavRelease
		ticked []string
		want   string
		held   string
	}{
		{"not said: all as they are now", prev, nil, "same/Same/1 renamed/New name/2 moved/Moved/3 new/New/4", "map[]"},
		{"none", prev, []string{}, "same/Same/1 renamed/Old name/2 moved/Moved/0.5", "map[new:true]"},
		{"the new one", prev, []string{"new"}, "same/Same/1 renamed/Old name/2 moved/Moved/0.5 new/New/4", "map[]"},
		{"the renamed one", prev, []string{"renamed"}, "same/Same/1 renamed/New name/2 moved/Moved/0.5", "map[new:true]"},
		{"first release", nil, []string{"same", "moved"}, "same/Same/1 moved/Moved/3", "map[new:true renamed:true]"},
	} {
		plan := PlanNavRelease(navs, c.prev, c.ticked)
		var got string
		for i, n := range plan.Navs {
			if n.ID != "" || n.ReleaseID != "" {
				t.Errorf("%s: %+v carries ids of another release", c.what, n)
			}
			got += fmt.Sprintf("%s/%s/%v", n.NavID, n.Name, n.Position)
			if i < len(plan.Navs)-1 {
				got += " "
			}
		}
		if got != c.want || fmt.Sprint(plan.Held) != c.held {
			t.Errorf("%s: %q held %v, want %q held %s", c.what, got, plan.Held, c.want, c.held)
		}
	}
	if !slices.ContainsFunc(prev, func(n *NavRelease) bool { return n.ReleaseID == "r" }) {
		t.Error("the previous release was changed")
	}
}
