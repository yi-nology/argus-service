// service_suppress_throttle_test.go —— #316 抑制类指令（suppress/restore）免节流回归。
package service

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/oekit/logx"
	gpmodel "github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"

	"github.com/yi-nology/argus/internal/argusctx"
	"github.com/yi-nology/argus/internal/commentcmd"
	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/storage"
)

// TestSuppressionBypassesThrottleWindow：冷却窗内 suppress/restore 仍必须执行
// （不是被 ThrottleNoticeText 吞掉），且普通指令照旧被节流。
func TestSuppressionBypassesThrottleWindow(t *testing.T) {
	store, err := storage.Open(filepath.Join(t.TempDir(), "sup-throttle.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	plat := &commentGateProvider{collabs: []*gpmodel.Collaborator{{Username: "maintainer"}}}
	sdk := argusctx.NewSDKCtxStubbed(logx.Nop(), map[string]provider.Provider{"gitea": plat})
	svc := &Service{
		Store: store,
		SDK:   sdk,
		Model: failingChatModel{err: errors.New("unused")},
		Cfg: &config.Config{
			CommentGate: "collaborator", CommentRouter: false, BotUsername: "argus",
			Platforms: map[string]config.PlatformConfig{"gitea": {Token: "test-token"}},
		},
		Log: logx.Nop(),
	}
	ctx := context.Background()

	// ① 普通问答进入 30s 冷却窗（LLM 打桩失败无碍，节流已登记）。
	svc.HandleComment(ctx, makePRCommentEvent("maintainer", "@argus 看看这个改动"), "d-qa")
	// ② 冷却窗内普通指令仍被节流（豁免只开给抑制类）。
	svc.HandleComment(ctx, makePRCommentEvent("maintainer", "@argus review"), "d-review")
	if reply := plat.lastReply(); !strings.Contains(reply, commentcmd.ThrottleNoticeText) {
		t.Fatalf("冷却窗内 review 应被节流，实得 reply=%q", reply)
	}

	// ③ 冷却窗内 suppress 不得被吞：进入抑制路径并回帖处置结果。
	svc.HandleComment(ctx, makePRCommentEvent("maintainer", "@argus suppress fp:abcdef12"), "d-suppress")
	reply := plat.lastReply()
	if strings.Contains(reply, commentcmd.ThrottleNoticeText) {
		t.Fatalf("suppress 被节流吞掉: reply=%q", reply)
	}
	if !strings.Contains(reply, "未找到匹配的意见指纹") && !strings.Contains(reply, "已标记为误报") {
		t.Fatalf("suppress 应进入抑制指令路径，实得 reply=%q", reply)
	}

	// ④ 冷却窗内 restore 同样免节流。
	svc.HandleComment(ctx, makePRCommentEvent("maintainer", "@argus restore fp:abcdef12"), "d-restore")
	reply = plat.lastReply()
	if strings.Contains(reply, commentcmd.ThrottleNoticeText) {
		t.Fatalf("restore 被节流吞掉: reply=%q", reply)
	}
	if !strings.Contains(reply, "未找到匹配的已抑制指纹") && !strings.Contains(reply, "已恢复") {
		t.Fatalf("restore 应进入恢复指令路径，实得 reply=%q", reply)
	}
}
