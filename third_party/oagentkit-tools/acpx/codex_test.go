package acpx

import (
	"context"
	"strings"
	"testing"
)

// TestCodexErrorOverridesPartialText 回归（v0.10.28 审计）：error 事件与部分
// assistant 文本并存时必须报错——lastText 条件曾让这类跑静默丢错（部分输出后
// 配额耗尽/流中断的常见实弹形态，mimo 纪律同款）。
func TestCodexErrorOverridesPartialText(t *testing.T) {
	bin := fakeCLI(t, `cat <<'JSONL'
{"type":"item.completed","item":{"item_type":"assistant_message","text":"部分输出"}}
{"type":"error","message":"stream interrupted"}
JSONL
`)
	c := NewCodex()
	c.Bin = bin
	_, err := c.Run(context.Background(), RunRequest{Prompt: "x"})
	if err == nil || !strings.Contains(err.Error(), "stream interrupted") {
		t.Fatalf("error 应优先于部分文本如实报错: %v", err)
	}
}

// TestCodexHappyPath 基线：正常流（文本 + usage）不受错误收紧影响。
func TestCodexHappyPath(t *testing.T) {
	bin := fakeCLI(t, `cat <<'JSONL'
{"type":"item.completed","item":{"item_type":"assistant_message","text":"全部输出"}}
{"type":"turn.completed","usage":{"input_tokens":10,"output_tokens":5}}
JSONL
`)
	c := NewCodex()
	c.Bin = bin
	res, err := c.Run(context.Background(), RunRequest{Prompt: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Text == "" || res.Usage.InputTokens != 10 {
		t.Fatalf("正常流结果: %+v", res)
	}
}

// TestCodexSessionAndFailureViaCodexParse tools#225：协议判定单源 codexparse
// 后的新事实面——事件流捕获会话标识、turn.failed 不再被静默放行、用量别名
// 归一（prompt_tokens 变体此前会被漏计）。
func TestCodexSessionAndFailureViaCodexParse(t *testing.T) {
	// ① 事件流带 thread_id ⇒ SessionID 落进结果（此前 codex 永远不产 SessionID）
	bin := fakeCLI(t, `cat <<'JSONL'
{"type":"session.created","thread_id":"th-42"}
{"type":"item.completed","item":{"item_type":"assistant_message","text":"done"}}
{"type":"turn.completed","usage":{"input_tokens":7,"output_tokens":3}}
JSONL
`)
	c := NewCodex()
	c.Bin = bin
	res, err := c.Run(context.Background(), RunRequest{Prompt: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if res.SessionID != "th-42" {
		t.Fatalf("事件流会话标识应落入 SessionID: %q", res.SessionID)
	}
	if res.Usage.InputTokens != 7 || res.Usage.OutputTokens != 3 {
		t.Fatalf("别名累加: %+v", res.Usage)
	}

	// ② prompt_tokens 别名形态此前漏计，现在照常累加
	bin = fakeCLI(t, `cat <<'JSONL'
{"type":"turn.completed","usage":{"prompt_tokens":11,"completion_tokens":4}}
{"type":"item.completed","item":{"item_type":"assistant_message","text":"x"}}
JSONL
`)
	c = NewCodex()
	c.Bin = bin
	res, err = c.Run(context.Background(), RunRequest{Prompt: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Usage.InputTokens != 11 || res.Usage.OutputTokens != 4 {
		t.Fatalf("别名形态累加: %+v", res.Usage)
	}

	// ③ turn.failed：exit 0 的部分输出跑不再静默放行（error 判据加宽）
	bin = fakeCLI(t, `cat <<'JSONL'
{"type":"item.completed","item":{"item_type":"assistant_message","text":"半截"}}
{"type":"turn.failed","message":"配额耗尽"}
JSONL
`)
	c = NewCodex()
	c.Bin = bin
	if _, err := c.Run(context.Background(), RunRequest{Prompt: "x"}); err == nil {
		t.Fatal("turn.failed 必须如实报错（不得静默放行）")
	}
}
