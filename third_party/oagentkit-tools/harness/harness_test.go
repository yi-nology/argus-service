package harness

import (
	"strings"
	"testing"
)

// 三条不可协商（tools#226）：超时不是完成、取消不是完成、截断不是完整成功。

func TestApplyProcessFacts_Timeout(t *testing.T) {
	d := ApplyProcessFacts(Facts{TimedOut: true, Stderr: "killed after grace"}, Draft{
		Lifecycle: LifecycleCompleted, Completeness: CompletenessFull, Reason: "已有摘要",
		Missing: []string{"已有缺失面"},
	})
	if d.Lifecycle != LifecycleTimeout || d.Completeness != CompletenessPartial {
		t.Fatalf("超时打回 partial: %+v", d)
	}
	if !strings.Contains(d.Reason, "执行超时") || !strings.Contains(d.Reason, "killed after grace") {
		t.Fatalf("原因拼接: %q", d.Reason)
	}
	if len(d.Missing) != 2 || d.Missing[0] != "已有缺失面" {
		t.Fatalf("缺失面保留并追加: %v", d.Missing)
	}
}

func TestApplyProcessFacts_Cancelled(t *testing.T) {
	d := ApplyProcessFacts(Facts{Cancelled: true}, Draft{Lifecycle: LifecycleCompleted, Completeness: CompletenessFull})
	if d.Lifecycle != LifecycleCancelled || d.Completeness != CompletenessPartial {
		t.Fatalf("取消打回 partial: %+v", d)
	}
}

// TestApplyProcessFacts_Truncation 截断三态：full 降 partial（追加缺失面）、
// 非完成态保留判据只追加截断说明、无截断原样返回。
func TestApplyProcessFacts_Truncation(t *testing.T) {
	f := Facts{StdoutTruncated: true, StderrTruncated: true}
	d := ApplyProcessFacts(f, Draft{Lifecycle: LifecycleCompleted, Completeness: CompletenessFull})
	if d.Lifecycle != LifecycleCompleted || d.Completeness != CompletenessPartial {
		t.Fatalf("截断降级完整性（生命周期不动）: %+v", d)
	}
	if len(d.Missing) != 1 {
		t.Fatalf("缺失面: %v", d.Missing)
	}
	d2 := ApplyProcessFacts(f, Draft{Lifecycle: LifecycleFailed, Completeness: CompletenessPartial, Reason: "执行失败"})
	if d2.Reason == "执行失败" || !strings.Contains(d2.Reason, "输出被截断") || !strings.Contains(d2.Reason, "执行失败") {
		t.Fatalf("非完成态截断追加说明: %q", d2.Reason)
	}
	d3 := ApplyProcessFacts(Facts{}, Draft{Lifecycle: LifecycleCompleted, Completeness: CompletenessFull})
	if d3.Lifecycle != LifecycleCompleted || d3.Completeness != CompletenessFull || len(d3.Missing) != 0 {
		t.Fatalf("无进程事实不覆盖: %+v", d3)
	}
}

func TestSynthesize(t *testing.T) {
	// 解析失败 + stderr 取样 + 超时收刀
	d := Synthesize(Facts{TimedOut: true, Stderr: "  tail 样本  "}, "协议无法解析")
	if d.Lifecycle != LifecycleTimeout || d.Completeness != CompletenessPartial {
		t.Fatalf("合成（超时）: %+v", d)
	}
	if !strings.Contains(d.Reason, "协议无法解析") || !strings.Contains(d.Reason, "tail 样本") {
		t.Fatalf("原因拼接: %q", d.Reason)
	}
	// 什么都没有：落「无输出」而不是空串
	d = Synthesize(Facts{}, "")
	if d.Lifecycle != LifecycleFailed || !strings.Contains(d.Reason, "无输出") {
		t.Fatalf("合成（空）: %+v", d)
	}
	// 解析失败即使执行失败也不报 full——完整性恒 partial
	if d.Completeness != CompletenessPartial {
		t.Fatalf("解析失败恒 partial: %+v", d)
	}
}

// TestStartupFailed 启动/托管失败判据：产不出退出码且非超时/取消收刀
// ⇒ 基础设施故障（宿主上抛，不伪造 failed 结果）；超时/取消收的刀不算。
func TestStartupFailed(t *testing.T) {
	if !(Facts{ExitCode: -1}).StartupFailed() {
		t.Fatal("无退出码应判启动失败")
	}
	if (Facts{ExitCode: -1, TimedOut: true}).StartupFailed() {
		t.Fatal("超时收刀不是启动失败")
	}
	if (Facts{ExitCode: -1, Cancelled: true}).StartupFailed() {
		t.Fatal("取消收刀不是启动失败")
	}
	if (Facts{ExitCode: 1}).StartupFailed() {
		t.Fatal("有退出码（执行失败）不是启动失败")
	}
	if (Facts{ExitCode: 0}).StartupFailed() {
		t.Fatal("成功退出不是启动失败")
	}
}
