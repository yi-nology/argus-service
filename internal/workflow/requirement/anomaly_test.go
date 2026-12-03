package requirement

import (
	"context"
	"strings"
	"testing"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"
)

func TestAnomalyGuardBlocksThirdIdenticalCall(t *testing.T) {
	g := newAnomalyGuard()
	if _, blocked := g.check(context.Background(), "get_file", `{"path":"a.go"}`); blocked {
		t.Fatal("第 1 次应放行")
	}
	if _, blocked := g.check(context.Background(), "get_file", `{"path": "a.go"}`); blocked {
		t.Fatal("第 2 次应放行（键序差异规范化后同签名）")
	}
	nudge, blocked := g.check(context.Background(), "get_file", `{"path":"a.go"}`)
	if !blocked {
		t.Fatal("第 3 次连续同签名应短路")
	}
	if !strings.Contains(nudge, "NOT USER INPUT") || !strings.Contains(nudge, "get_file") {
		t.Fatalf("提醒应含反伪装声明与工具名，got %q", nudge)
	}
}

func TestAnomalyGuardChainBreakResets(t *testing.T) {
	g := newAnomalyGuard()
	_, _ = g.check(context.Background(), "get_file", `{"path":"a.go"}`)
	_, _ = g.check(context.Background(), "get_file", `{"path":"a.go"}`)
	_, _ = g.check(context.Background(), "get_diff", `{}`) // 链断
	if _, blocked := g.check(context.Background(), "get_file", `{"path":"a.go"}`); blocked {
		t.Fatal("链断后同签名应重新计数（第 1 次）")
	}
	if _, blocked := g.check(context.Background(), "get_file", `{"path":"a.go"}`); blocked {
		t.Fatal("链断后第 2 次应放行")
	}
	if _, blocked := g.check(context.Background(), "get_file", `{"path":"a.go"}`); !blocked {
		t.Fatal("链断后第 3 次应短路")
	}
}

func TestAnomalyGuardNudgeCapReleases(t *testing.T) {
	g := newAnomalyGuard()
	blockedCount := 0
	for range 6 {
		if _, blocked := g.check(context.Background(), "get_symbol", `{"name":"Foo"}`); blocked {
			blockedCount++
		}
	}
	if blockedCount != anomalyMaxNudges {
		t.Fatalf("提醒封顶后应放行执行，blocked=%d want=%d", blockedCount, anomalyMaxNudges)
	}
}

func TestAnomalyGuardDifferentArgsDifferentChain(t *testing.T) {
	g := newAnomalyGuard()
	_, _ = g.check(context.Background(), "get_file", `{"path":"a.go"}`)
	_, _ = g.check(context.Background(), "get_file", `{"path":"b.go"}`)
	if _, blocked := g.check(context.Background(), "get_file", `{"path":"a.go"}`); blocked {
		t.Fatal("不同参数属不同签名，应放行")
	}
}

func TestCanonicalArgsKeyOrderInvariant(t *testing.T) {
	if canonicalArgs(`{"b":2,"a":1}`) != canonicalArgs(`{"a": 1, "b": 2}`) {
		t.Fatal("键序不同的等价 JSON 应规范化为同一签名")
	}
	if canonicalArgs(`not-json`) != `not-json` {
		t.Fatal("非法 JSON 应原样返回")
	}
}

// fakeNamedTool 仅实现 BaseTool（Info）——验证排序 helper。
type fakeNamedTool struct{ name string }

func (f *fakeNamedTool) Info(context.Context) (*schema.ToolInfo, error) {
	return &schema.ToolInfo{Name: f.name}, nil
}

func TestSortToolsByNameDeterministic(t *testing.T) {
	tools := []tool.BaseTool{
		&fakeNamedTool{name: "zget"}, &fakeNamedTool{name: "aget"}, &fakeNamedTool{name: "mget"},
	}
	sortToolsByName(context.Background(), tools)
	if tools[0].(*fakeNamedTool).name != "aget" || tools[2].(*fakeNamedTool).name != "zget" {
		t.Fatal("应按名升序")
	}
}

func TestAnomalyGuardAlternatingTotalLimit(t *testing.T) {
	g := newAnomalyGuard()
	// 交替调用 A/B：连续计数始终为 1，但累计调用达 anomalyTotalThreshold(5) 应短路
	for i := 1; i < anomalyTotalThreshold; i++ {
		if _, blocked := g.check(context.Background(), "get_file", `{"path":"a.sh"}`); blocked {
			t.Fatalf("第 %d 次交替调用不应提前短路", i)
		}
		if _, blocked := g.check(context.Background(), "get_file", `{"path":"b.sh"}`); blocked {
			t.Fatalf("第 %d 次 b.sh 不应短路", i)
		}
	}
	nudge, blocked := g.check(context.Background(), "get_file", `{"path":"a.sh"}`)
	if !blocked {
		t.Fatal("第 5 次非连续同参调用应短路（防 microcompact 后反复重读死循环）")
	}
	if !strings.Contains(nudge, "get_detail") {
		t.Fatalf("非连续重读提醒应提示改用 get_detail 或收尾，got %q", nudge)
	}
}

func TestAnomalyGuardRepeatedErrorBlocksNonConsecutive(t *testing.T) {
	g := newAnomalyGuard()
	sigArgs := `{"path":"cluster/tests/env_check_test.py"}`
	// 第 1 次失败 + 穿插其他调用 + 第 2 次失败
	if _, blocked := g.check(context.Background(), "get_file", sigArgs); blocked {
		t.Fatal("第 1 次调用应放行")
	}
	g.recordResult("get_file", sigArgs, `{"error":"【tool-error】500"}`, nil)
	_, _ = g.check(context.Background(), "get_file", `{"path":"other.sh"}`)
	if _, blocked := g.check(context.Background(), "get_file", sigArgs); blocked {
		t.Fatal("第 2 次调用应放行（失败累计刚到阈值）")
	}
	g.recordResult("get_file", sigArgs, `{"error":"【tool-error】500"}`, nil)
	_, _ = g.check(context.Background(), "get_file", `{"path":"other.sh"}`)

	// 第 3 次即使不连续，因累计失败 >= 2 应立即短路
	nudge, blocked := g.check(context.Background(), "get_file", sigArgs)
	if !blocked {
		t.Fatal("累计失败达到阈值后即使不连续也应短路")
	}
	if !strings.Contains(nudge, "失败") {
		t.Fatalf("失败短路提醒应说明重复失败，got %q", nudge)
	}
}
