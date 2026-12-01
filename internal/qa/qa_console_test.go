package qa

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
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

// AnswerConsole 降级与淘汰分支（v9.5.0 覆盖率补课）：
// react 失败→single 回退成功仍落库；历史超 maxTurns 触发 rollSummary 淘汰。
func TestAnswerConsole_DegradedFallbackAndEviction(t *testing.T) {
	m := &fakeModel{
		contents: []string{"回退答案", "普通回答", "淘汰摘要"},
		errs:     []error{errors.New("react boom"), nil},
	}
	e, store, _ := newTestEngine(t, m)
	mkDoneTask(t, store, "t-console-2", "## 审查报告\n高危：注入", "")
	ctx := context.Background()

	// 1) 首问 react 失败 → single 回退成功。
	a, err := e.AnswerConsole(ctx, "alice", "gitea", "acme", "app", "7", "q1")
	if err != nil || a != "回退答案" {
		t.Fatalf("fallback: ans=%q err=%v", a, err)
	}
	turns, _ := e.SessionHistory(ctx, ConsoleSessionKey("alice", "gitea", "acme", "app", "7"))
	if len(turns) != 1 {
		t.Fatalf("回退路径未落库: turns=%d", len(turns))
	}

	// 2) 铺到 6 轮（maxTurns），第 7 轮提问触发 evicted→rollSummary。
	for i := 0; i < 5; i++ {
		if _, err := e.AnswerConsole(ctx, "alice", "gitea", "acme", "app", "7",
			fmt.Sprintf("q%d", i+2)); err != nil {
			t.Fatalf("round %d: %v", i+2, err)
		}
	}
	a7, err := e.AnswerConsole(ctx, "alice", "gitea", "acme", "app", "7", "q7")
	if err != nil || a7 == "" {
		t.Fatalf("round7: %v", err)
	}
	turns7, _ := e.SessionHistory(ctx, ConsoleSessionKey("alice", "gitea", "acme", "app", "7"))
	if len(turns7) != 7 {
		t.Fatalf("落库保留全量轮次（淘汰只进滚动摘要窗口）: turns=%d", len(turns7))
	}
}

// cancelAfterModel 首次 Generate 成功后取消 ctx（「返回刹那取消」分支驱动器）。
type cancelAfterModel struct {
	inner  *fakeModel
	mu     sync.Mutex
	n      int
	cancel context.CancelFunc
}

func (f *cancelAfterModel) Generate(ctx context.Context, msgs []*schema.Message, opts ...model.Option) (*schema.Message, error) {
	f.mu.Lock()
	f.n--
	due := f.n <= 0
	f.mu.Unlock()
	resp, err := f.inner.Generate(ctx, msgs, opts...)
	if due && f.cancel != nil {
		f.cancel()
	}
	return resp, err
}

func (f *cancelAfterModel) Stream(ctx context.Context, msgs []*schema.Message, opts ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	return f.inner.Stream(ctx, msgs, opts...)
}

// 「返回刹那取消」分支：answer 已生成但 ctx 已取消——丢弃不落库，
// 下次提问重新完整作答（v9.5.0 工作台契约）。
func TestAnswerConsole_CancelAfterAnswerDiscardsTurn(t *testing.T) {
	inner := &fakeModel{contents: []string{"答案"}}
	m := &cancelAfterModel{inner: inner, n: 1}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m.cancel = cancel
	e, store, _ := newTestEngine(t, m)
	mkDoneTask(t, store, "t-console-3", "## 报告", "")

	a, err := e.AnswerConsole(ctx, "alice", "gitea", "acme", "app", "7", "q")
	if err == nil || a != "" {
		t.Fatalf("取消应丢弃答案: a=%q err=%v", a, err)
	}
	turns, _ := e.SessionHistory(ctx, ConsoleSessionKey("alice", "gitea", "acme", "app", "7"))
	if len(turns) != 0 {
		t.Fatalf("取消不落库: turns=%d", len(turns))
	}
}

// 预算压实分支：HistoryBudgetTokens 极小 → Critical → compactHistory 先压实
// 再拼窗口；答案与落库不受影响。
func TestAnswerConsole_BudgetCriticalCompacts(t *testing.T) {
	m := &fakeModel{contents: []string{"答1", "答2", "摘要", "答8"}}
	e, store, _ := newTestEngine(t, m)
	e.HistoryBudgetTokens = 5 // 阈值 4，任意非空历史即 Critical
	mkDoneTask(t, store, "t-console-4", "## 报告", "")
	ctx := context.Background()

	// 铺 7 轮：BuildPlan KeepTail=maxTurns(6)，items=7 才有 Cutoff>0 可压实。
	for i := 1; i <= 7; i++ {
		if _, err := e.AnswerConsole(ctx, "alice", "gitea", "acme", "app", "7",
			fmt.Sprintf("q%d", i)); err != nil {
			t.Fatalf("q%d: %v", i, err)
		}
	}
	// 第 8 问：Critical → compactHistory 压实前缀（消耗「摘要」调用）再 react。
	a8, err := e.AnswerConsole(ctx, "alice", "gitea", "acme", "app", "7", "q8")
	if err != nil || a8 != "答8" {
		t.Fatalf("q8: ans=%q err=%v", a8, err)
	}
	turns, _ := e.SessionHistory(ctx, ConsoleSessionKey("alice", "gitea", "acme", "app", "7"))
	if len(turns) != 7 { // 压实：前缀并入滚动摘要，历史回缩 tail(6)+本轮=7
		t.Fatalf("turns=%d want 7", len(turns))
	}
}
