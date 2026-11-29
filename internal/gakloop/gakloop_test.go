package gakloop

// gakloop_test.go —— 在役面（Signal/IsSteered/Classify/Cause 词表）的行为单测。
//
// 循环运行面（Runtime/StageGate/BuildSummary/Decide）已随方向C S1 的废弃代码
// 清偿删除——它们的用例（TestAgentLoopExecutesTasks / TestDepChainBlocksClaim /
// TestStageGate* / TestRuntimeAccessors）随死代码一并清偿：测的是死代码的用例
// 不是资产，是掩盖死代码的噪音。

import (
	"context"
	"testing"

	"github.com/yi-nology/goagent-kernel/steer"
)

// TestSteerClassify 运行收尾三分判据：被接管 / 用户取消 / 正常结束。
func TestSteerClassify(t *testing.T) {
	ctx, fire := Signal(context.Background())
	if IsSteered(ctx) {
		t.Fatal("初始不应 steered")
	}
	fire()
	if !IsSteered(ctx) {
		t.Fatal("触发后应 steered")
	}
	cause, err := Classify(ctx, steer.ErrSteered)
	if cause != CauseSteered || err != nil {
		t.Fatalf("Classify steer: cause=%v err=%v", cause, err)
	}

	// 用户取消：ctx 取消但非 steer。
	ctx2, cancel2 := context.WithCancel(context.Background())
	cancel2()
	cause2, err2 := Classify(ctx2, context.Canceled)
	if cause2 != CauseCancelled || err2 == nil {
		t.Fatalf("Classify cancel: cause=%v err=%v", cause2, err2)
	}

	cause3, err3 := Classify(context.Background(), nil)
	if cause3 != CauseOK || err3 != nil {
		t.Fatalf("Classify ok: %v %v", cause3, err3)
	}
}

// TestCauseString Cause 词表的展示映射（日志/审计读侧依赖）。
func TestCauseString(t *testing.T) {
	cases := map[Cause]string{CauseOK: "ok", CauseSteered: "steered", CauseCancelled: "cancelled"}
	for c, want := range cases {
		if got := c.String(); got != want {
			t.Errorf("Cause(%d).String()=%q want %q", int(c), got, want)
		}
	}
}
