package writing

import (
	"context"
	"strings"
	"testing"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
	"github.com/oagentkit/llm"

	"github.com/yi-nology/argus/internal/domain"
)

type captureDecisionModel struct{ prompt string }

func (m *captureDecisionModel) Generate(_ context.Context, msgs []*schema.Message, _ ...model.Option) (*schema.Message, error) {
	if len(msgs) > 0 {
		m.prompt = msgs[0].Content
	}
	return &schema.Message{Content: "### 声称 ↔ 实际对照\n…\n### 风险摘要\n…\n### 必做清单\n（无阻断项）"}, nil
}

func (m *captureDecisionModel) Stream(_ context.Context, _ []*schema.Message, _ ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	return nil, context.Canceled
}

func TestDecisionBriefIncludesCIStatus(t *testing.T) {
	m := &captureDecisionModel{}
	s := &Service{LLM: llm.NewClient(m, "stub", nil)}
	_, err := s.DecisionBrief(context.Background(), DecisionInput{
		Title:       "feat: x",
		Description: "d",
		Verdict:     "approve",
		CIStatus:    "❌ CI 失败",
		Findings:    []domain.Finding{{File: "a.go", Line: 1, Severity: "low", Comment: "c"}},
	})
	if err != nil {
		t.Fatalf("DecisionBrief: %v", err)
	}
	for _, want := range []string{"流水线状态（数据）", "❌ CI 失败", "不得声称 CI 通过"} {
		if !strings.Contains(m.prompt, want) {
			t.Fatalf("提示词缺 %q:\n%s", want, m.prompt)
		}
	}
	// 未取到/空 CI：不注入流水线段（提示词零漂移）。
	m2 := &captureDecisionModel{}
	s2 := &Service{LLM: llm.NewClient(m2, "stub", nil)}
	if _, err := s2.DecisionBrief(context.Background(), DecisionInput{
		Description: "d",
		Findings:    []domain.Finding{{File: "a.go", Line: 1, Severity: "low", Comment: "c"}},
	}); err != nil {
		t.Fatalf("DecisionBrief no ci: %v", err)
	}
	if strings.Contains(m2.prompt, "流水线状态") {
		t.Fatalf("空 CI 不应注入流水线段:\n%s", m2.prompt)
	}
}
