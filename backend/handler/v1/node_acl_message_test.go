package v1

import (
	"fmt"
	"strings"
	"testing"

	"github.com/chaitin/panda-wiki/domain"
)

// A change over the limit that also narrows says the total is counted and
// to do the narrowing apart; one that only widens says to split it.
func TestTooManyACLChangesMessage(t *testing.T) {
	limit := fmt.Sprint(domain.MaxNodeACLChanges)
	mixed := tooManyACLChangesMessage(fmt.Errorf("edit: %w", &domain.NodeACLTooManyError{Changed: 2500, Widened: 3}))
	for _, want := range []string{"共涉及 2500 个", "其中 3 个访问范围会变大", limit, "按总数计", "把收紧和放开分开操作", "只收紧的改动不限数量"} {
		if !strings.Contains(mixed, want) {
			t.Errorf("mixed change: %q lacks %q", mixed, want)
		}
	}
	wide := tooManyACLChangesMessage(&domain.NodeACLTooManyError{Changed: 2500, Widened: 2500})
	if !strings.Contains(wide, "放大 2500 个") || !strings.Contains(wide, "分批") || strings.Contains(wide, "收紧") {
		t.Errorf("widening only: %q", wide)
	}
	if plain := tooManyACLChangesMessage(domain.ErrNodeACLTooManyChanges); !strings.Contains(plain, limit) {
		t.Errorf("without counts: %q", plain)
	}
}
