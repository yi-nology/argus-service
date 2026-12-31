package storage

import (
	"context"
	"testing"
	"time"

	"github.com/yi-nology/goagent-kernel/sideeffect"

	"github.com/yi-nology/argus/internal/tenant"
)

// TestListUncertainAllMultiTenant 自动对账跨租户枚举：ListUncertainAll 返回全部
// 租户行（带 TenantID），租户收口的 ListUncertain 仍只返回本租户。
func TestListUncertainAllMultiTenant(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	mk := func(tid, key string) {
		t.Helper()
		c := tenant.NewContext(ctx, tid)
		act := sideeffect.Action{Key: sideeffect.Key(key), Resource: "pr:gitea:acme/app#" + tid + "-" + key,
			Payload: []byte("p"), RetrySafety: sideeffect.RetrySafetySafe}
		outcome, lease, _, err := s.SideEffects().Acquire(c, act, time.Minute)
		if err != nil || outcome != sideeffect.OutcomeApplied {
			t.Fatalf("Acquire(%s) outcome=%v err=%v", key, outcome, err)
		}
		if err := s.SideEffects().MarkUncertain(c, act, lease, "boom"); err != nil {
			t.Fatalf("MarkUncertain(%s): %v", key, err)
		}
	}
	mk(tenant.Default, "k-default")
	mk("t2", "k-t2")
	all, err := s.SideEffectAdmin().ListUncertainAll(ctx, time.Now().Add(time.Minute), 50)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]string{}
	for _, r := range all {
		seen[r.Key] = r.TenantID
	}
	if seen["k-default"] != tenant.Default || seen["k-t2"] != "t2" {
		t.Fatalf("ListUncertainAll 应跨租户带 TenantID: %+v", all)
	}
	onlyT2, err := s.SideEffectAdmin().ListUncertain(tenant.NewContext(ctx, "t2"), time.Now().Add(time.Minute), 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(onlyT2) != 1 || onlyT2[0].Key != "k-t2" {
		t.Fatalf("ListUncertain 租户收口失效: %+v", onlyT2)
	}
}
