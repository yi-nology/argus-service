package reviewintel

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/yi-nology/argus/internal/evalq"
)

// stubExecutor 依据 case 期望构造确定性输出；fast 模式做劣化（漏检 + 干净样例多报）。
func stubExecutor(mode string) Executor {
	return ExecutorFunc(func(_ context.Context, h HarnessConfig, c evalq.Case) (Outcome, error) {
		out := Outcome{Verdict: c.Expect.Verdict, TokensUsed: 100, CostUSD: 0.01, LatencyMS: 50}
		if h.Name == "harness-b-fast" {
			out.TokensUsed = 40
			out.CostUSD = 0.002
			out.LatencyMS = 10
			if c.Label == evalq.LabelKnownFP {
				out.Verdict = "comment"
				out.Findings = append(out.Findings, evalq.Finding{File: "c.go", Kind: "style-nit", Severity: "low"})
				return out, nil
			}
			if len(c.Expect.MustFind) > 0 {
				out.Findings = nil // 全漏检
			}
			return out, nil
		}
		for _, e := range c.Expect.MustFind {
			out.Findings = append(out.Findings, evalq.Finding(e))
		}
		return out, nil
	})
}

func fixedClock() time.Time {
	return time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC)
}

func TestRunReproducibleTwoHarnesses(t *testing.T) {
	dir := writeIntelFixture(t, false)
	ds, err := LoadDataset(LoadOptions{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	harnesses := []HarnessConfig{
		{Name: "harness-b-fast", Harness: "correctness", Model: "fast-v1", Bot: "bot-fast", Params: map[string]string{"temp": "0"}},
		{Name: "harness-a-strong", Harness: "correctness", Model: "strong-v1", Bot: "bot-strong"},
	}
	opts := Options{Mode: "stub", DatasetName: "unit", Now: fixedClock}
	rep1, err := Run(context.Background(), ds, harnesses, stubExecutor(""), opts)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	rep2, err := Run(context.Background(), ds, harnesses, stubExecutor(""), opts)
	if err != nil {
		t.Fatal(err)
	}
	var b1, b2 []byte
	{
		var sb1, sb2 strings.Builder
		if err := rep1.WriteJSON(&sb1); err != nil {
			t.Fatal(err)
		}
		if err := rep2.WriteJSON(&sb2); err != nil {
			t.Fatal(err)
		}
		b1, b2 = []byte(sb1.String()), []byte(sb2.String())
	}
	if string(b1) != string(b2) {
		t.Fatal("同数据集同 executor 两次报告字节应一致")
	}
	// 输入 Harness 顺序反转不应改变报告（按 name 幂等排序）
	rev, err := Run(context.Background(), ds, []HarnessConfig{harnesses[1], harnesses[0]}, stubExecutor(""), opts)
	if err != nil {
		t.Fatal(err)
	}
	var sb strings.Builder
	if err := rev.WriteJSON(&sb); err != nil {
		t.Fatal(err)
	}
	if sb.String() != string(b1) {
		t.Fatal("Harness 输入顺序变化不应改变报告")
	}
	if rep1.SchemaVersion != SchemaReportV1 || rep1.DatasetDigest != ds.Digest || rep1.Cases != 3 {
		t.Fatalf("报告头不符: %+v", rep1)
	}
	if len(rep1.Harnesses) != 2 || rep1.Harnesses[0].Config.Name != "harness-a-strong" {
		t.Fatalf("harnesses 排序不符: %+v", rep1.Harnesses)
	}
	strong, fast := rep1.Harnesses[0], rep1.Harnesses[1]
	if strong.Metrics.VerdictAccuracy != 1 || strong.Metrics.Confusion.FN != 0 {
		t.Fatalf("strong 应全命中: %+v", strong.Metrics)
	}
	if strong.TotalTokens != 300 || strong.AvgCostUSD != 0.01 || strong.AvgLatencyMS != 50 {
		t.Fatalf("strong 成本/时延/汇总不符: tokens=%d cost=%v latency=%v", strong.TotalTokens, strong.AvgCostUSD, strong.AvgLatencyMS)
	}
	if fast.Metrics.VerdictAccuracy >= 1 || fast.Metrics.Confusion.FN == 0 || fast.Metrics.Confusion.FP == 0 {
		t.Fatalf("fast 应劣化（漏检+误报）: %+v", fast.Metrics)
	}
	if fast.Metrics.CleanCaseFPRate != 1 {
		t.Fatalf("fast 干净样例误报率应=1, got %v", fast.Metrics.CleanCaseFPRate)
	}
	if len(rep1.Bots) != 2 || rep1.Bots[0].Bot != "bot-fast" || rep1.Bots[1].Bot != "bot-strong" {
		t.Fatalf("Bot 维度不符: %+v", rep1.Bots)
	}
	if rep1.Bots[0].FeedbackFalsePos != 1 || rep1.Bots[0].FeedbackFPRate != 1 {
		t.Fatalf("fast 人工反馈统计不符: %+v", rep1.Bots[0])
	}
	if rep1.Bots[1].FeedbackTruePos != 1 || rep1.Bots[1].FeedbackFPRate != 0 {
		t.Fatalf("strong 人工反馈统计不符: %+v", rep1.Bots[1])
	}
	if rep1.Feedback.Total != 3 || rep1.Feedback.FalsePositive != 1 {
		t.Fatalf("反馈汇总不符: %+v", rep1.Feedback)
	}
	var md strings.Builder
	if err := rep1.WriteMarkdown(&md); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Harness 汇总", "Bot 质量", "人工反馈标注", "逐案结果", "intel", "harness-a-strong", "bot-strong"} {
		if !strings.Contains(md.String(), want) {
			t.Fatalf("Markdown 缺 %q:\n%s", want, md.String())
		}
	}
}

func TestRunErrorsAndValidation(t *testing.T) {
	ds := &Dataset{
		Digest: "abc",
		Cases: []evalq.Case{{
			ID: "c1", Language: "intel", Label: evalq.LabelStandard, Diff: "x",
			Expect: evalq.Expectation{Verdict: "comment"},
		}},
	}
	if _, err := Run(context.Background(), nil, []HarnessConfig{{Name: "a"}}, stubExecutor(""), Options{}); err == nil {
		t.Fatal("nil 数据集应报错")
	}
	if _, err := Run(context.Background(), ds, nil, stubExecutor(""), Options{}); err == nil {
		t.Fatal("无 harness 应报错")
	}
	if _, err := Run(context.Background(), ds, []HarnessConfig{{Name: "a"}}, nil, Options{}); err == nil {
		t.Fatal("nil executor 应报错")
	}
	if _, err := Run(context.Background(), ds, []HarnessConfig{{Name: ""}}, stubExecutor(""), Options{}); err == nil {
		t.Fatal("空 harness name 应报错")
	}
	if _, err := Run(context.Background(), ds, []HarnessConfig{{Name: "a"}, {Name: "a"}}, stubExecutor(""), Options{}); err == nil {
		t.Fatal("重复 harness name 应报错")
	}
	dupDS := &Dataset{Cases: []evalq.Case{ds.Cases[0], ds.Cases[0]}}
	if _, err := Run(context.Background(), dupDS, []HarnessConfig{{Name: "a"}}, stubExecutor(""), Options{}); err == nil {
		t.Fatal("重复 case id 应报错")
	}
	// executor 报错：错误样例计入 Errored/Err，不 panic
	errExec := ExecutorFunc(func(context.Context, HarnessConfig, evalq.Case) (Outcome, error) {
		return Outcome{}, os.ErrDeadlineExceeded
	})
	rep, err := Run(context.Background(), ds, []HarnessConfig{{Name: "a"}}, errExec, Options{Now: fixedClock})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if rep.Harnesses[0].Metrics.Cases != 1 || rep.Harnesses[0].Cases[0].Err == "" {
		t.Fatalf("出错样例应留痕: %+v", rep.Harnesses[0].Cases)
	}
	// WriteJSON 往返解析
	var sb strings.Builder
	if err := rep.WriteJSON(&sb); err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal([]byte(sb.String()), &decoded); err != nil {
		t.Fatalf("报告 JSON 非法: %v", err)
	}
}

func TestExecutorFromReviewer(t *testing.T) {
	exec := ExecutorFromReviewer(func(h HarnessConfig) evalq.Reviewer {
		if h.Name != "ok" {
			return nil
		}
		return evalq.ReviewerFunc(func(context.Context, evalq.Case) (evalq.Outcome, error) {
			time.Sleep(15 * time.Millisecond)
			return evalq.Outcome{Verdict: "approve", TokensUsed: 12}, nil
		})
	})
	out, err := exec.Execute(context.Background(), HarnessConfig{Name: "ok"}, evalq.Case{ID: "c"})
	if err != nil || out.Verdict != "approve" || out.TokensUsed != 12 {
		t.Fatalf("适配结果不符: out=%+v err=%v", out, err)
	}
	if out.LatencyMS < 10 {
		t.Fatalf("ExecutorFromReviewer 应实测回填 LatencyMS（>=10ms）, got %v", out.LatencyMS)
	}
	if _, err := exec.Execute(context.Background(), HarnessConfig{Name: "missing"}, evalq.Case{ID: "c"}); err == nil {
		t.Fatal("未装配 reviewer 应报错")
	}
	bad := ExecutorFromReviewer(func(HarnessConfig) evalq.Reviewer {
		return evalq.ReviewerFunc(func(context.Context, evalq.Case) (evalq.Outcome, error) {
			return evalq.Outcome{}, os.ErrInvalid
		})
	})
	if _, err := bad.Execute(context.Background(), HarnessConfig{Name: "x"}, evalq.Case{}); err == nil {
		t.Fatal("reviewer 错误应透传")
	}
	if _, err := ExecutorFromReviewer(nil).Execute(context.Background(), HarnessConfig{}, evalq.Case{}); err == nil {
		t.Fatal("nil provider 应报错")
	}
}

func TestLabelsAndHelpers(t *testing.T) {
	for _, l := range LabelKeys() {
		if !ValidLabel(l) {
			t.Fatalf("词表标签 %q 应合法", l)
		}
	}
	if ValidLabel("bogus") {
		t.Fatal("bogus 不应合法")
	}
	if orDash("") != "-" || orDash("x") != "x" {
		t.Fatal("orDash 不符")
	}
	if ratio(1, 0) != 0 || ratio(1, 2) != 0.5 {
		t.Fatal("ratio 不符")
	}
}
