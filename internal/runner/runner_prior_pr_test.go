// runner_prior_pr_test.go —— #305 报告「上次审查后」按 PR 计数 + #288 摘要落库出口脱敏。

package runner

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/storage"
)

func seedPrint(t *testing.T, st *storage.Store, ctx context.Context, number string, f domain.Finding) string {
	t.Helper()
	fp := domain.Fingerprint(f.File, f.Comment, f.Line)
	res := st.UpsertPrints(ctx, "github", "acme", "app", number, "task-"+number, time.Now(),
		[]domain.PrintUpsert{{FP: fp, Finding: f}})
	if len(res) != 1 || res[0].Err != nil {
		t.Fatalf("seed print: %+v", res)
	}
	return fp
}

// #305：报告「上次审查后」只统计当前 PR，不受同仓其他 PR 处置记录污染。
func TestBuildReportPriorCountsScopedToPR(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "prior.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()
	r := &Runner{Store: st, Log: logx.Nop(), Cfg: &config.Config{}}

	// PR 1：一条已修复 + 一条被忽略；PR 2：两条已修复（不应计入 PR 1 报告）。
	a1 := domain.Finding{File: "a.go", Line: 1, Severity: "high", Comment: "PR1 甲", By: "p"}
	b1 := domain.Finding{File: "b.go", Line: 2, Severity: "low", Comment: "PR1 乙", By: "p"}
	c2 := domain.Finding{File: "a.go", Line: 3, Severity: "high", Comment: "PR2 丙", By: "p"}
	d2 := domain.Finding{File: "d.go", Line: 4, Severity: "high", Comment: "PR2 丁", By: "p"}
	fpA1 := seedPrint(t, st, ctx, "1", a1)
	fpB1 := seedPrint(t, st, ctx, "1", b1)
	seedPrint(t, st, ctx, "2", c2)
	seedPrint(t, st, ctx, "2", d2)
	for _, num := range []string{"1", "2"} {
		if err := st.MarkPrintsStale(ctx, "github", "acme", "app", num, "h1", nil); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := st.MarkPrintsAddressed(ctx, "github", "acme", "app", "1", "h1", []string{"a.go"}); err != nil || n != 1 {
		t.Fatalf("PR1 addressed: n=%d err=%v", n, err)
	}
	if ok, err := st.MarkPrintIgnored(ctx, "github", "acme", "app", "1", fpB1[:8]); err != nil || !ok {
		t.Fatalf("PR1 ignored: ok=%v err=%v", ok, err)
	}
	if n, err := st.MarkPrintsAddressed(ctx, "github", "acme", "app", "2", "h1", []string{"a.go", "d.go"}); err != nil || n != 2 {
		t.Fatalf("PR2 addressed: n=%d err=%v", n, err)
	}
	_ = fpA1

	task := storage.NewTask(domain.TaskKindCodeReview, "github", "acme", "app", "1")
	task.ID = "t-prior-1"
	pr := &plugin.PRContext{Platform: "github", Owner: "acme", Repo: "app", Number: "1", HeadSHA: "h1"}
	rep := r.buildReport(ctx, task, pr, &plugin.WorkflowOutput{Verdict: "comment"}, nil)
	if rep.PriorAddressed != 1 || rep.PriorIgnored != 1 || rep.PriorPending != 0 {
		t.Fatalf("报告应只统计 PR 1（addressed=1 ignored=1 pending=0），得到 addressed=%d ignored=%d pending=%d",
			rep.PriorAddressed, rep.PriorIgnored, rep.PriorPending)
	}
}

// #288 出口兜底：WorkflowRunSummary 落 result_json 前再次脱敏（上游漏脱也不泄漏）。
func TestToResultPayloadRedactsWorkflowSummary(t *testing.T) {
	out := &plugin.WorkflowOutput{
		Verdict: "comment",
		Workflow: &plugin.WorkflowRunSummary{Slug: "wf", Version: 1, Steps: []plugin.WorkflowStepSummary{{
			ID: "a", Status: "failed",
			Note: "clone failed: https://x-access-token:ghp_SuperSecretToken123456@github.com/o/r.git",
		}}},
	}
	p := toResultPayload(out, "")
	if p.Workflow == nil || len(p.Workflow.Steps) != 1 {
		t.Fatalf("workflow payload 丢失：%+v", p.Workflow)
	}
	note := p.Workflow.Steps[0].Note
	if strings.Contains(note, "ghp_SuperSecretToken123456") {
		t.Fatalf("result_json 步骤摘要泄漏凭据：%q", note)
	}
	if note == "" {
		t.Fatal("脱敏不应清空失败原因")
	}
	// 不得就地改写输出对象（调用方还持原摘要）。
	if !strings.Contains(out.Workflow.Steps[0].Note, "clone failed") {
		t.Fatalf("原摘要被意外改写：%q", out.Workflow.Steps[0].Note)
	}
}
