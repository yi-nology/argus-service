package qa

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"github.com/yi-nology/argus/internal/plugin"
)

func TestConsoleSessionKey(t *testing.T) {
	if got := ConsoleSessionKey("alice", "gitlab", "org", "repo", "12"); got != "console:alice|gitlab:org/repo#12" {
		t.Fatalf("got=%q", got)
	}
	if got := ConsoleSessionKey("", "github", "o", "r", "3"); got != "console:local|github:o/r#3" {
		t.Fatalf("empty user fallback got=%q", got)
	}
	// 与评论区会话键不冲突
	if got := ConsoleSessionKey("alice", "gitlab", "org", "repo", "12"); got == "gitlab:org/repo#12" {
		t.Fatal("控制台会话键不得与评论区会话键重合")
	}
}

func TestAnswerConsole_MultiTurnUserIsolationAndClear(t *testing.T) {
	m := &fakeModel{contents: []string{"第一轮回答", "第二轮回答", "Bob 的回答"}}
	e, store, _ := newTestEngine(t, m)
	mkDoneTask(t, store, "t-console-1", "## 审查报告\n高危：SQL 拼接", "")
	ctx := context.Background()

	a1, err := e.AnswerConsole(ctx, "alice", "gitea", "acme", "app", "7", "高危问题有哪些？")
	if err != nil || a1 != "第一轮回答" {
		t.Fatalf("round1: ans=%q err=%v", a1, err)
	}
	a2, err := e.AnswerConsole(ctx, "alice", "gitea", "acme", "app", "7", "怎么修复？")
	if err != nil || a2 != "第二轮回答" {
		t.Fatalf("round2: ans=%q err=%v", a2, err)
	}

	// Bob 同 PR 独立会话，看不到 Alice 的历史
	b1, err := e.AnswerConsole(ctx, "bob", "gitea", "acme", "app", "7", "能合并吗？")
	if err != nil || b1 != "Bob 的回答" {
		t.Fatalf("bob: ans=%q err=%v", b1, err)
	}

	aliceKey := ConsoleSessionKey("alice", "gitea", "acme", "app", "7")
	bobKey := ConsoleSessionKey("bob", "gitea", "acme", "app", "7")
	aliceTurns, _ := e.SessionHistory(ctx, aliceKey)
	bobTurns, _ := e.SessionHistory(ctx, bobKey)
	if len(aliceTurns) != 2 {
		t.Fatalf("alice turns=%d want 2", len(aliceTurns))
	}
	if len(bobTurns) != 1 || bobTurns[0].Question != "能合并吗？" {
		t.Fatalf("bob turns=%+v want 1", bobTurns)
	}

	// 清空 Alice 会话不影响 Bob；再次清空幂等
	if err := e.ClearSession(ctx, aliceKey); err != nil {
		t.Fatalf("clear alice: %v", err)
	}
	if err := e.ClearSession(ctx, aliceKey); err != nil {
		t.Fatalf("clear alice idempotent: %v", err)
	}
	if after, _ := e.SessionHistory(ctx, aliceKey); len(after) != 0 {
		t.Fatalf("清空后应为空: %+v", after)
	}
	if bobAfter, _ := e.SessionHistory(ctx, bobKey); len(bobAfter) != 1 {
		t.Fatalf("清空 Alice 不得误删 Bob: %+v", bobAfter)
	}
}

// toolThenFinalStreamModel 首轮触发工具调用、次轮流式返回终答。
type toolThenFinalStreamModel struct {
	fakeModel
	round int
}

func (f *toolThenFinalStreamModel) Stream(context.Context, []*schema.Message, ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	f.round++
	if f.round == 1 {
		return schema.StreamReaderFromArray([]*schema.Message{{
			Role: schema.Assistant,
			ToolCalls: []schema.ToolCall{{
				ID:       "call-1",
				Function: schema.FunctionCall{Name: "get_diff", Arguments: `{}`},
			}},
		}}), nil
	}
	big := strings.Repeat("答", 260)
	return schema.StreamReaderFromArray([]*schema.Message{
		{Role: schema.Assistant, ReasoningContent: "先看 diff", Content: ""},
		{Role: schema.Assistant, Content: big},
		{Role: schema.Assistant, Content: "尾"},
	}), nil
}

func TestAnswerConsole_StreamDeltaAndToolEvents(t *testing.T) {
	m := &toolThenFinalStreamModel{}
	e, store, _ := newTestEngine(t, m)
	mkDoneTask(t, store, "t-console-stream", "## 报告", "")

	var deltas []plugin.AgentDelta
	var tools []string
	e.DeltaSink = func(_ context.Context, _, _, _, _ string, d plugin.AgentDelta) {
		deltas = append(deltas, d)
	}
	e.ToolEvents = func(name string, dur time.Duration, _ error) {
		if dur < 0 {
			t.Errorf("negative dur: %v", dur)
		}
		tools = append(tools, name)
	}

	ans, err := e.AnswerConsole(context.Background(), "alice", "gitea", "acme", "app", "7", "查 diff")
	if err != nil {
		t.Fatalf("AnswerConsole: %v", err)
	}
	if !strings.HasSuffix(ans, "尾") {
		t.Fatalf("unexpected answer tail: %q", ans)
	}
	if len(tools) == 0 || tools[0] != "get_diff" {
		t.Fatalf("应收到工具取证事件 get_diff, got %v", tools)
	}
	var gotText, gotReasoning bool
	for _, d := range deltas {
		if d.Phase == "text" && d.Final {
			gotText = true
		}
		if d.Phase == "reasoning" {
			gotReasoning = true
		}
	}
	if !gotText || !gotReasoning {
		t.Fatalf("应收到 text 快照与 reasoning 增量: %+v", deltas)
	}
}

func TestAnswerConsole_CancelledDoesNotPersist(t *testing.T) {
	m := &fakeModel{contents: []string{"不该出现"}}
	e, _, _ := newTestEngine(t, m)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := e.AnswerConsole(ctx, "alice", "gitea", "acme", "app", "7", "已取消"); err == nil {
		t.Fatal("已取消 ctx 应报错")
	}
	turns, _ := e.SessionHistory(context.Background(), ConsoleSessionKey("alice", "gitea", "acme", "app", "7"))
	if len(turns) != 0 {
		t.Fatalf("取消轮不得落库: %+v", turns)
	}
}
