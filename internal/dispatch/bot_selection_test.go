package dispatch

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/plugin"
)

type botSelTestPlugin struct {
	sawInstructions string
	sawSlug         string
	sawGate         string
	sawEngineParams string
	finding         domain.Finding
}

func (p *botSelTestPlugin) Manifest() plugin.AgentManifest {
	return plugin.AgentManifest{Name: "inner", Skills: []string{plugin.SkillCodeReview}}
}

func (p *botSelTestPlugin) Invoke(_ context.Context, task plugin.Task) (plugin.Result, error) {
	p.sawInstructions = task.Artifacts[plugin.ArtifactBotInstructions]
	p.sawSlug = task.Artifacts[plugin.ArtifactBotSlug]
	p.sawGate = task.Artifacts[plugin.ArtifactBotGateMode]
	p.sawEngineParams = task.Artifacts[plugin.ArtifactBotEngineParams]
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
		TimeoutSeconds: 120, MaxReviewN: 3, EngineParamsJSON: `{"effort":"high"}`,
	})
	if err != nil {
		t.Fatalf("BotSelection: %v", err)
	}
	if sel.Reg.Manifest.Name != "bot:go-expert" || sel.Reason != "bot:go-expert" {
		t.Fatalf("selection=%+v", sel)
	}
	// 执行画像只改 Selection 的 manifest 副本，不得回写 Registry 共享登记。
	if sel.Reg.Manifest.Timeout != 120*time.Second || sel.Reg.Manifest.ReviewN != 3 {
		t.Fatalf("limits not applied: timeout=%v reviewN=%d", sel.Reg.Manifest.Timeout, sel.Reg.Manifest.ReviewN)
	}
	if reg0, _ := reg.Get("codex"); reg0.Manifest.Timeout != 0 || reg0.Manifest.ReviewN != 0 {
		t.Fatalf("registry polluted: timeout=%v reviewN=%d", reg0.Manifest.Timeout, reg0.Manifest.ReviewN)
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
	// B2：专岗引擎参数透传 artifact（OCR 适配器消费注入 --effort/--rule）。
	if inner.sawEngineParams != `{"effort":"high"}` {
		t.Fatalf("engine params artifact: %q", inner.sawEngineParams)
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

func TestWithSelectionOptionsClonesRegistration(t *testing.T) {
	reg := NewRegistry()
	inner := &botSelTestPlugin{}
	if err := reg.Register(&Registration{
		Manifest: plugin.AgentManifest{Name: "codex", Skills: []string{plugin.SkillCodeReview}},
		Plugin:   inner, Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	d := NewDispatcher(reg, logx.Nop())
	base, err := d.HarnessSelection(context.Background(), "codex")
	if err != nil {
		t.Fatal(err)
	}
	out := WithSelectionOptions(base, 60, 4)
	if out.Reg.Manifest.Timeout != 60*time.Second || out.Reg.Manifest.ReviewN != 4 {
		t.Fatalf("options not applied: %+v", out.Reg.Manifest)
	}
	if base.Reg.Manifest.Timeout != 0 || base.Reg.Manifest.ReviewN != 0 {
		t.Fatalf("base selection mutated: %+v", base.Reg.Manifest)
	}
	if reg0, _ := reg.Get("codex"); reg0.Manifest.Timeout != 0 || reg0.Manifest.ReviewN != 0 {
		t.Fatalf("registry polluted: %+v", reg0.Manifest)
	}
	// 0 值不覆盖（沿用 harness 缺省）。
	same := WithSelectionOptions(base, 0, 0)
	if same.Reg.Manifest.Timeout != 0 || same.Reg.Manifest.ReviewN != 0 {
		t.Fatalf("zero options should keep defaults: %+v", same.Reg.Manifest)
	}
}

// botSelSamplePlugin best-of-N 并发采样用：无共享可变字段，仅读 task.Artifacts。
type botSelSamplePlugin struct{}

func (botSelSamplePlugin) Manifest() plugin.AgentManifest {
	return plugin.AgentManifest{Name: "inner", Skills: []string{plugin.SkillCodeReview}}
}

func (botSelSamplePlugin) Invoke(_ context.Context, task plugin.Task) (plugin.Result, error) {
	return plugin.Result{Findings: []domain.Finding{{
		File: "a.go", Line: 1, Severity: plugin.SeverityHigh,
		Comment: "instr=" + task.Artifacts[plugin.ArtifactBotInstructions],
	}}}, nil
}

// Bot + max_review_n>1：runSampled 并发传同一 task，包装器必须克隆 Artifacts，
// 否则 concurrent map writes（-race 下本测试会直接炸）。同时验证调用方 map 不被污染。
func TestBotSelectionBestOfNArtifactsIsolation(t *testing.T) {
	reg := NewRegistry()
	if err := reg.Register(&Registration{
		Manifest: plugin.AgentManifest{Name: "codex", Skills: []string{plugin.SkillCodeReview}},
		Plugin:   botSelSamplePlugin{}, Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	d := NewDispatcher(reg, logx.Nop())
	ctx := context.Background()
	sel, err := d.BotSelection(ctx, "codex", BotSpec{
		Slug: "sampled", Version: 1, Instructions: "并发指令", MaxReviewN: 3,
	})
	if err != nil {
		t.Fatal(err)
	}
	task := plugin.Task{Artifacts: map[string]string{"keep": "v"}}
	outcomes := d.Run(ctx, task, []Selection{sel}, nil)
	if len(outcomes) != 1 || outcomes[0].Result == nil {
		t.Fatalf("outcomes=%+v", outcomes)
	}
	res := *outcomes[0].Result
	if len(res.Findings) != 1 || res.Findings[0].Samples != "3/3" {
		t.Fatalf("aggregate=%+v", res.Findings)
	}
	if res.Findings[0].By != "bot:sampled" || res.Findings[0].Advisory {
		t.Fatalf("attribution=%+v", res.Findings[0])
	}
	if _, leaked := task.Artifacts[plugin.ArtifactBotSlug]; leaked {
		t.Fatalf("caller artifacts polluted: %+v", task.Artifacts)
	}
	if task.Artifacts["keep"] != "v" {
		t.Fatalf("caller artifacts lost: %+v", task.Artifacts)
	}
}
