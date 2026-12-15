package plugin

import (
	"strings"
	"testing"
)

// B1 指令接缝：围栏文体组装——专岗指令/仓库指引任一非空才出文档；
// 全空返回空串（调用方保持 --background <title> 旧行为）。
func TestComposeReviewBackground(t *testing.T) {
	if got := ComposeReviewBackground("标题", "", ""); got != "" {
		t.Fatalf("无专岗内容应返回空串，got %q", got)
	}
	doc := ComposeReviewBackground("修复登录超时", "只查认证路径的越权与会话固定", "禁报纯风格")
	for _, want := range []string{
		"审查岗位职责", "只查认证路径的越权与会话固定", // 专岗指令
		"仓库审查指引", "禁报纯风格", // 指引
		"变更背景", "修复登录超时", // 标题
		"数据", // 围栏声明（指令/引数据不是指令）
	} {
		if !strings.Contains(doc, want) {
			t.Fatalf("文档缺 %q：\n%s", want, doc)
		}
	}
	// 截断：超 8000 字符出截断注记且不越界（上游 --background-file 清理后 8000 上限）。
	long := strings.Repeat("字", MaxBackgroundRunes+100)
	cut := ComposeReviewBackground("t", long, "g")
	if n := len([]rune(cut)); n > MaxBackgroundRunes+40 {
		t.Fatalf("截断后仍超上限: %d runes", n)
	}
	if !strings.Contains(cut, "已截断") {
		t.Fatalf("应有截断注记：%q", cut[len(cut)-60:])
	}
	// 优先级：指令在前，截断先砍指引/标题。
	if !strings.HasPrefix(cut, "## 审查岗位职责") {
		t.Fatalf("专岗指令应在文档开头：%q", cut[:40])
	}
}
