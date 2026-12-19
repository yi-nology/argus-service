package requirement

import (
	"strings"
	"testing"

	"github.com/oagentkit/llm"
)

// TestRetryBudgetOK 受限补审预算门：剩余不足 10% 时不再启动失败插件重试，
// 避免把最后零头预算交给可能再耗数十万 token 的重型插件。
func TestRetryBudgetOK(t *testing.T) {
	if ok, _ := retryBudgetOK(nil); !ok {
		t.Fatal("nil budget 应允许（无界）")
	}
	b := llm.NewBudget(1000)
	b.Add(800) // 剩余 200 >= 100
	if ok, why := retryBudgetOK(b); !ok {
		t.Fatalf("剩余 20%% 应允许: %s", why)
	}
	b.Add(150) // 剩余 50 < 100
	ok, why := retryBudgetOK(b)
	if ok || !strings.Contains(why, "预算") {
		t.Fatalf("剩余 5%% 应拒绝并说明原因: ok=%v why=%q", ok, why)
	}
	b.Add(50) // 剩余 0
	if ok, why := retryBudgetOK(b); ok || !strings.Contains(why, "耗尽") {
		t.Fatalf("耗尽应拒绝: ok=%v why=%q", ok, why)
	}
	// limit<=0（无界）恒允许
	unbounded := llm.NewBudget(0)
	if ok, _ := retryBudgetOK(unbounded); !ok {
		t.Fatal("limit<=0 应视为无界允许")
	}
}
