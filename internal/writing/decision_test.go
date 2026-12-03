package writing

import (
	"context"
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"

	"github.com/cloudwego/eino/components/model"

	"github.com/oagentkit/llm"

	"github.com/yi-nology/argus/internal/domain"
)

// decisionErrModel 固定报错桩（DecisionBrief 的 LLM 失败分支）。
type decisionErrModel struct{}

func (m decisionErrModel) Generate(_ context.Context, _ []*schema.Message, _ ...model.Option) (*schema.Message, error) {
	return nil, context.DeadlineExceeded
}

func (m decisionErrModel) Stream(_ context.Context, _ []*schema.Message, _ ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	return nil, context.DeadlineExceeded
}

func TestDecisionBriefNoLLM(t *testing.T) {
	s := &Service{}
	_, err := s.DecisionBrief(context.Background(), DecisionInput{
		Title:    "t",
		Findings: []domain.Finding{{File: "a.go", Line: 1, Severity: "high", Comment: "boom"}},
	})
	if err == nil || !strings.Contains(err.Error(), "模型未配置") {
		t.Fatalf("want 模型未配置 error, got %v", err)
	}
}

func TestDecisionBriefEmptyInput(t *testing.T) {
	s := newService("x")
	_, err := s.DecisionBrief(context.Background(), DecisionInput{
		Description: "   ",
		Findings:    []domain.Finding{},
	})
	if err == nil || !strings.Contains(err.Error(), "输入为空") {
		t.Fatalf("want 输入为空 error, got %v", err)
	}
}

func TestDecisionBriefOK(t *testing.T) {
	s := newService("  简报正文  ")
	out, err := s.DecisionBrief(context.Background(), DecisionInput{
		Title:       "feat: add cache",
		Description: "加一层缓存",
		Verdict:     "comment",
		Findings: []domain.Finding{
			{File: "a.go", Line: 1, Severity: "high", Comment: "空指针解引用"},
			{File: "b.go", Line: 2, Severity: "low", Comment: "命名风格"},
		},
	})
	if err != nil {
		t.Fatalf("DecisionBrief: %v", err)
	}
	if out != "简报正文" {
		t.Fatalf("out = %q, want 简报正文（TrimSpace 后）", out)
	}
}

func TestDecisionBriefLLMError(t *testing.T) {
	s := &Service{LLM: llm.NewClient(decisionErrModel{}, "stub", nil)}
	_, err := s.DecisionBrief(context.Background(), DecisionInput{
		Description: "d",
		Findings:    []domain.Finding{{File: "a.go", Line: 1, Severity: "high", Comment: "c"}},
	})
	if err == nil || !strings.Contains(err.Error(), "决策简报生成失败") {
		t.Fatalf("want 决策简报生成失败 error, got %v", err)
	}
}

func TestFindingsDigest(t *testing.T) {
	long := strings.Repeat("x", 130)
	out := findingsDigest([]domain.Finding{
		{File: "c1.go", Line: 9, Severity: "CRITICAL", Comment: "命令注入"},
		{File: "h1.go", Line: 1, Severity: "HIGH", Comment: long},
		{File: "h2.go", Line: 2, Severity: "high", Comment: "严重"},
		{File: "m.go", Line: 3, Severity: "Medium", Comment: "中"},
		{File: "l.go", Line: 4, Severity: "low", Comment: "轻"},
		{File: "u.go", Line: 5, Severity: "URGENT", Comment: "未知词表"},
	})
	// 统计行：CRITICAL/HIGH/URGENT/Medium 归一后 critical=1 high=2 medium=1 low=2（共 6 条）。
	if !strings.Contains(out, "意见统计：critical=1 high=2 medium=1 low=2（共 6 条）") {
		t.Fatalf("统计行不符:\n%s", out)
	}
	// HIGH（截断）在 high 段，截断形态 117+"..."。
	if !strings.Contains(out, "h1.go:1 "+long[:117]+"...") {
		t.Fatalf("截断说明不符:\n%s", out)
	}
	// severity 降序：critical 先于 high，high 先于 low；未知词表归 low 末位。
	iCrit := strings.Index(out, "c1.go:9")
	iHigh := strings.Index(out, "h2.go:2")
	iLow := strings.Index(out, "u.go:5")
	if iCrit < 0 || iHigh < 0 || iLow < 0 || iCrit > iHigh || iHigh > iLow {
		t.Fatalf("severity 降序不符: crit@%d high@%d low@%d\n%s", iCrit, iHigh, iLow, out)
	}
}
