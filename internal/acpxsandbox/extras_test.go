// extras_test.go —— B2-b：会话续跑与流式事件经 ctx 侧信道透传到 acpx.RunRequest。
package acpxsandbox

import (
	"context"
	"testing"
	"time"

	"github.com/oagentkit/tools/acpx"
)

// TestRunCarriesSessionAndEvents Guard.Run 的 Request.SessionID/OnEvent 必须
// 穿过 guardx Provider.Exec 与 kernelbackend.Job 两层通用协议到达 acpx.RunRequest
// （ctx 侧信道，见 extras.go）。
func TestRunCarriesSessionAndEvents(t *testing.T) {
	resetSettings(t)
	sa := &stubAgent{name: "stub", text: "ok"}
	g := mustGuard(t, sa, ProfileReadonly, "stub")

	var gotEvent *acpx.Event
	onEvent := func(ev acpx.Event) { gotEvent = &ev }
	res, err := g.Run(context.Background(), Request{
		Prompt:    "review",
		Timeout:   time.Minute,
		SessionID: "sess-42",
		OnEvent:   onEvent,
	})
	if err != nil || res.Text != "ok" {
		t.Fatalf("Run = %+v, %v", res, err)
	}
	if sa.got.SessionID != "sess-42" {
		t.Fatalf("SessionID 未透传到 RunRequest: %+v", sa.got)
	}
	if sa.got.OnEvent == nil {
		t.Fatal("OnEvent 未透传到 RunRequest")
	}
	sa.got.OnEvent(acpx.Event{Type: acpx.EventText, Text: "hi"})
	if gotEvent == nil || gotEvent.Text != "hi" {
		t.Fatalf("回调未连通: %+v", gotEvent)
	}
}

// TestRunWithoutExtrasLeavesRunRequestClean 不带扩展字段时 RunRequest 保持
// 干净（SessionID 空、OnEvent nil）——侧信道空值不包装、不造假回调。
func TestRunWithoutExtrasLeavesRunRequestClean(t *testing.T) {
	resetSettings(t)
	sa := &stubAgent{name: "stub", text: "ok"}
	g := mustGuard(t, sa, ProfileReadonly, "stub")

	if _, err := g.Run(context.Background(), Request{Prompt: "p", Timeout: time.Minute}); err != nil {
		t.Fatal(err)
	}
	if sa.got.SessionID != "" || sa.got.OnEvent != nil {
		t.Fatalf("空扩展不应写入 RunRequest: %+v", sa.got)
	}
	// 空扩展 = 原 ctx 不包装。
	base := context.Background()
	if withExecExtras(base, execExtras{}) != base {
		t.Fatal("全空扩展应返回原 ctx")
	}
	if _, ok := execExtrasFrom(base); ok {
		t.Fatal("未注入不应读出扩展")
	}
}
