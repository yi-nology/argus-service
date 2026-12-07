package dispatch

import (
	"context"
	"strings"
	"testing"

	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/plugin"
)

type botSelTestPlugin struct {
	sawInstructions string
	sawSlug         string
	sawGate         string
	finding         domain.Finding
}

func (p *botSelTestPlugin) Manifest() plugin.AgentManifest {
	return plugin.AgentManifest{Name: "inner", Skills: []string{plugin.SkillCodeReview}}
}

func (p *botSelTestPlugin) Invoke(_ context.Context, task plugin.Task) (plugin.Result, error) {
	p.sawInstructions = task.Artifacts[plugin.ArtifactBotInstructions]
	p.sawSlug = task.Artifacts[plugin.ArtifactBotSlug]
	p.sawGate = task.Artifacts[plugin.ArtifactBotGateMode]
	return plugin.Result{Findings: []domain.Finding{p.finding}}, nil
}

func TestBotSelectionWraps(t *testing.T) {
	inner := &botSelTestPlugin{finding: domain.Finding{
		File: "a.go", Line: 1, Severity: plugin.SeverityHigh, Comment: "问题",
	}}
	reg := NewRegistry()
	if err := reg.Register(&Registration{
		Manifest: plugin.AgentManifest{Name: "codex", Skills: []string{plugin.SkillCodeReview}},
		Plugin:   inner, Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	d := NewDispatcher(reg, logx.NewSlogLogger("test"))
	ctx := context.Background()
	sel, err := d.BotSelection(ctx, "codex", BotSpec{
		Slug: "go-expert", Version: 3, Instructions: "只查并发", GateMode: "advisory", Advisory: true,
	})
	if err != nil {
		t.Fatalf("BotSelection: %v", err)
	}
	if sel.Reg.Manifest.Name != "bot:go-expert" || sel.Reason != "bot:go-expert" {
		t.Fatalf("selection=%+v", sel)
	}
	if sel.Reg.Manifest.Skills[0] != plugin.SkillCodeReview {
		t.Fatalf("skills not inherited: %+v", sel.Reg.Manifest.Skills)
	}
	res, err := sel.Reg.Plugin.Invoke(context.Background(), plugin.Task{})
	if err != nil {
		t.Fatalf("invoke: %v", err)
	}
	if inner.sawInstructions != "只查并发" || inner.sawSlug != "go-expert" || inner.sawGate != "advisory" {
		t.Fatalf("artifacts: instr=%q slug=%q gate=%q", inner.sawInstructions, inner.sawSlug, inner.sawGate)
	}
	if len(res.Findings) != 1 {
		t.Fatalf("findings=%d", len(res.Findings))
	}
	if res.Findings[0].By != "bot:go-expert" || !res.Findings[0].Advisory {
		t.Fatalf("finding=%+v", res.Findings[0])
	}

	// blocking Bot 不置 advisory
	sel2, err := d.BotSelection(ctx, "codex", BotSpec{Slug: "blocker", Version: 1})
	if err != nil {
		t.Fatal(err)
	}
	res2, _ := sel2.Reg.Plugin.Invoke(context.Background(), plugin.Task{})
	if res2.Findings[0].Advisory {
		t.Fatal("blocking bot should not set advisory")
	}

	// 未知/停用 harness fail-closed
	if _, err := d.BotSelection(ctx, "nope", BotSpec{Slug: "x"}); err == nil || !strings.Contains(err.Error(), "未装配") {
		t.Fatalf("unknown harness: %v", err)
	}
	_ = reg.Register(&Registration{
		Manifest: plugin.AgentManifest{Name: "off"}, Plugin: inner, Enabled: false,
	})
	if _, err := d.BotSelection(ctx, "off", BotSpec{Slug: "x"}); err == nil || !strings.Contains(err.Error(), "不可用") {
		t.Fatalf("disabled harness: %v", err)
	}

	// 覆盖层与 native 选择面同源（43 实测回归）：yaml 停用 + 覆盖启用 → 可用；
	// 装配启用 + 覆盖停用 → 不可用；Unavailable 覆盖也救不活。
	d.WithEnabledOverrides(func(context.Context) map[string]bool {
		return map[string]bool{"off": true, "codex": false, "broken": true}
	})
	if _, err := d.BotSelection(ctx, "off", BotSpec{Slug: "x"}); err != nil {
		t.Fatalf("覆盖启用应放行: %v", err)
	}
	if _, err := d.BotSelection(ctx, "codex", BotSpec{Slug: "x"}); err == nil || !strings.Contains(err.Error(), "不可用") {
		t.Fatalf("覆盖停用应拦截: %v", err)
	}
	_ = reg.Register(&Registration{
		Manifest: plugin.AgentManifest{Name: "broken"}, Plugin: inner,
		Enabled: true, Unavailable: true, UnavailableReason: "二进制缺失",
	})
	if _, err := d.BotSelection(ctx, "broken", BotSpec{Slug: "x"}); err == nil || !strings.Contains(err.Error(), "不可用") {
		t.Fatalf("Unavailable 不可救活: %v", err)
	}
}
