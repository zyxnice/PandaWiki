package domain

import (
	"context"
	"math"
	"testing"
)

func TestBaseEditionLimitationDefaultHasNoQuantityCaps(t *testing.T) {
	l := GetBaseEditionLimitation(context.Background())

	if l.MaxKb != math.MaxInt {
		t.Errorf("MaxKb = %d, want unlimited", l.MaxKb)
	}
	if l.MaxNode != math.MaxInt {
		t.Errorf("MaxNode = %d, want unlimited", l.MaxNode)
	}
	if l.MaxSSOUser != math.MaxInt {
		t.Errorf("MaxSSOUser = %d, want unlimited", l.MaxSSOUser)
	}
	if l.MaxAdmin != math.MaxInt64 {
		t.Errorf("MaxAdmin = %d, want unlimited", l.MaxAdmin)
	}

	// the repo checks are `len(kbs) > MaxKb`, `count >= MaxNode`, `count >= MaxAdmin`
	if 1_000_000 > l.MaxKb || int64(1_000_000) >= int64(l.MaxNode) || int64(1_000_000) >= l.MaxAdmin {
		t.Error("default limitation still caps a large count")
	}
}

// Only the quantity caps and the switches of features this repository
// implements itself may differ from upstream's open-source defaults.
func TestBaseEditionLimitationDefaultKeepsFeatureSwitches(t *testing.T) {
	l := GetBaseEditionLimitation(context.Background())
	want := BaseEditionLimitation{MaxKb: math.MaxInt, MaxNode: math.MaxInt, MaxAdmin: math.MaxInt64,
		AllowAdminPerm: true, AllowCommentAudit: true, AllowWatermark: true, AllowCopyProtection: true, AllowNodeStats: true,
		AllowOpenAIBotSettings: true}
	want.MaxSSOUser, want.AllowCustomDisclaimer, want.AllowAdvancedBot = math.MaxInt, true, true
	if l != want {
		t.Fatalf("unexpected default limitation %+v", l)
	}
}

func TestBaseEditionLimitationFromContext(t *testing.T) {
	ctx := context.WithValue(context.Background(), ContextKeyEditionLimitation,
		[]byte(`{"max_kb":3,"max_node":10,"max_admin":2,"allow_watermark":true}`))
	l := GetBaseEditionLimitation(ctx)
	if l.MaxKb != 3 || l.MaxNode != 10 || l.MaxAdmin != 2 || !l.AllowWatermark {
		t.Fatalf("injected limitation not honored: %+v", l)
	}

	bad := context.WithValue(context.Background(), ContextKeyEditionLimitation, []byte(`{`))
	if GetBaseEditionLimitation(bad) != baseEditionLimitationDefault {
		t.Fatal("invalid injected limitation must fall back to the default")
	}
}
