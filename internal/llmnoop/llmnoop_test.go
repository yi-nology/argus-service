package llmnoop

import (
	"context"
	"errors"
	"testing"

	"github.com/cloudwego/eino/schema"
)

// TestGeneratorNoLLM 占位桩四面：Generate/GenerateJSON 返回 ErrNoLLM（调用方
// 走既有降级/失败路径），RawModel nil（ReAct 装配面判空），UsedTokens 0。
func TestGeneratorNoLLM(t *testing.T) {
	var g Generator

	if _, err := g.Generate(context.Background(), "R2", []*schema.Message{}); !errors.Is(err, ErrNoLLM) {
		t.Errorf("Generate 应返回 ErrNoLLM, got %v", err)
	}
	if err := g.GenerateJSON(context.Background(), "R4", []*schema.Message{}, nil); !errors.Is(err, ErrNoLLM) {
		t.Errorf("GenerateJSON 应返回 ErrNoLLM, got %v", err)
	}
	if g.UsedTokens() != 0 {
		t.Errorf("UsedTokens 应为 0, got %d", g.UsedTokens())
	}
	if g.RawModel() != nil {
		t.Error("RawModel 应返回 nil（ReAct 装配面判空）")
	}
}
