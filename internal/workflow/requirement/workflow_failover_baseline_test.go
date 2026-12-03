package requirement

import (
	"context"
	"testing"

	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/dispatch"
	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/obs"
	"github.com/yi-nology/argus/internal/plugin"
)

type cleanApproveAgent struct{}

func (cleanApproveAgent) Manifest() plugin.AgentManifest {
	return plugin.AgentManifest{
		Name:   "clean-expert",
		Skills: []string{plugin.SkillCodeReview},
	}
}
func (cleanApproveAgent) Invoke(context.Context, plugin.Task) (plugin.Result, error) {
	return plugin.Result{}, nil
}

// TestRunReviewOnlyFailoverBaseline 验证进程生命周期内曾发生过 LLM 主备切换后，
// 新一轮未发生切换的 RunReviewOnly（code_review）不会因 llmFailoverBase 未初始化
// 永久触发 R5.L 把 APPROVE 降级为 COMMENT。
func TestRunReviewOnlyFailoverBaseline(t *testing.T) {
	ctx := context.Background()
	obs.Init()
	// 制造一次历史主备切换，使全局单调计数 > 0
	obs.IncrLLMFailover(ctx, "r3")

	reg := dispatch.NewRegistry()
	ag := cleanApproveAgent{}
	if err := reg.Register(&dispatch.Registration{
		Manifest: ag.Manifest(),
		Plugin:   ag,
		Enabled:  true,
	}); err != nil {
		t.Fatal(err)
	}
	wf := &Workflow{
		Dispatcher: dispatch.NewDispatcher(reg, logx.Nop()),
		Merger:     dispatch.NewMerger(nil, logx.Nop()),
		RepoConfig: &plugin.RepoConfig{},
		Log:        logx.Nop(),
	}
	task := plugin.Task{
		ID:   "ro-failover-1",
		Kind: domain.TaskKindCodeReview,
		PR:   plugin.PRContext{Platform: "gitea", Owner: "o", Repo: "r", Number: "1", HeadSHA: "abc"},
		Diff: &plugin.DiffContext{Text: "+ok", Files: []plugin.DiffFile{{Path: "a.go", Included: true}}},
	}
	out, err := wf.RunReviewOnly(ctx, task, nil)
	if err != nil {
		t.Fatalf("RunReviewOnly: %v", err)
	}
	if out.Rule == "R5.L" || out.Verdict != VerdictApprove {
		t.Fatalf("历史 failover 不应永久降级后续 RunReviewOnly: verdict=%s rule=%s degraded=%v",
			out.Verdict, out.Rule, out.Merged.Degraded)
	}
}
