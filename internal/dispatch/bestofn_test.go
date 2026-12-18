package dispatch

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/plugin"
)

// ---- aggregateSamples ----

func TestAggregateSamples_ReplicationNoBump(t *testing.T) {
	// 3 采样：2 份报同一 medium 问题（同 file:line 同评语），1 份报另一 low 问题
	same := domain.Finding{File: "a.go", Line: 3, Severity: plugin.SeverityMedium, Comment: "错误处理缺失"}
	results := []plugin.Result{
		{Findings: []domain.Finding{same, {File: "b.go", Line: 1, Severity: plugin.SeverityLow, Comment: "命名风格"}}},
		{Findings: []domain.Finding{same}},
		{Findings: []domain.Finding{same}},
	}
	agg := aggregateSamples(3, 3, results, nil)
	if len(agg.Findings) != 2 {
		t.Fatalf("应聚合为 2 条，got %d", len(agg.Findings))
	}
	first := agg.Findings[0]
	if first.File != "a.go" {
		t.Fatalf("首条应保持采样序 a.go，got %s", first.File)
	}
	if first.Severity != plugin.SeverityMedium {
		t.Fatalf("复现只写 Samples、不上调严重度，got %s", first.Severity)
	}
	if first.Samples != "3/3" {
		t.Fatalf("Samples=3/3，got %q", first.Samples)
	}
	if plugin.Fingerprint(first.File, first.Comment, first.Line) == "" {
		t.Fatal("指纹可计算（评语未被标注污染）")
	}
	second := agg.Findings[1]
	if second.Samples != "1/3" || second.Severity != plugin.SeverityLow {
		t.Fatalf("单次 low 应保留并标注 1/3，got sev=%s samples=%q", second.Severity, second.Samples)
	}
}

func TestAggregateSamples_WordDriftMerges(t *testing.T) {
	// 措辞漂移（规范化后同评语、行号相容）→ 同题合并计数；不相容行号独立成条
	results := []plugin.Result{
		{Findings: []domain.Finding{{File: "a.go", Line: 3, Severity: plugin.SeverityMedium, Comment: "Error handling missing."}}},
		{Findings: []domain.Finding{{File: "a.go", Line: 4, Severity: plugin.SeverityMedium, Comment: "error handling missing"}}},
		{Findings: []domain.Finding{{File: "a.go", Line: 30, Severity: plugin.SeverityLow, Comment: "error handling missing"}}},
	}
	agg := aggregateSamples(3, 3, results, nil)
	if len(agg.Findings) != 2 {
		t.Fatalf("漂移措辞应并为一组 + 独立行号一条，got %d", len(agg.Findings))
	}
	if agg.Findings[0].Samples != "2/3" {
		t.Fatalf("复现 2/3，got %q", agg.Findings[0].Samples)
	}
	if agg.Findings[1].Samples != "1/3" {
		t.Fatalf("不相容行号独立计数 1/3，got %q", agg.Findings[1].Samples)
	}
}

// #253：best-of-N 聚合保留有效行号与后到采样携带的可选字段。
func TestAggregateSamples_PreservesLineAndOptionalFields(t *testing.T) {
	first := domain.Finding{File: "a.go", Line: 0, Severity: plugin.SeverityMedium, Comment: "空值检查缺失"}
	later := domain.Finding{
		File: "a.go", Line: 7, Severity: plugin.SeverityLow, Comment: "空值检查缺失",
		SuggestedFix: "if v == nil { return }", Confidence: 0.85,
		Evidence: "a.go:7 空值检查缺失", EvidenceSnippet: "if v == nil {", EvidenceSHA256: "sha",
		Chain: "改动侧 a.go:7",
	}
	agg := aggregateSamples(4, 4, []plugin.Result{
		{Findings: []domain.Finding{first}},
		{Findings: []domain.Finding{later}},
		{Findings: []domain.Finding{first}},
		{Findings: []domain.Finding{first}},
	}, nil)
	if len(agg.Findings) != 1 {
		t.Fatalf("应聚合为 1 条: %+v", agg.Findings)
	}
	f := agg.Findings[0]
	if f.Line != 7 {
		t.Fatalf("应保留后到采样的有效行号 7，got %d", f.Line)
	}
	if f.SuggestedFix != later.SuggestedFix || f.Confidence != later.Confidence ||
		f.Evidence != later.Evidence || f.EvidenceSnippet != later.EvidenceSnippet ||
		f.EvidenceSHA256 != later.EvidenceSHA256 || f.Chain != later.Chain {
		t.Fatalf("可选字段未补齐: %+v", f)
	}
	if f.Samples != "4/4" {
		t.Fatalf("复现计数应为 4/4，got %q", f.Samples)
	}
}

func TestAggregateSamples_PartialFailureNote(t *testing.T) {
	results := []plugin.Result{
		{Findings: []domain.Finding{{File: "a.go", Line: 3, Severity: plugin.SeverityMedium, Comment: "x"}}},
		{Findings: []domain.Finding{{File: "a.go", Line: 3, Severity: plugin.SeverityMedium, Comment: "x"}}},
	}
	agg := aggregateSamples(3, 2, results, nil)
	if !strings.Contains(agg.Notes, plugin.DegradationMarker) || !strings.Contains(agg.Notes, "2/3") {
		t.Fatalf("部分成功应有降级注记，notes=%q", agg.Notes)
	}
	if agg.Findings[0].Samples != "2/3" {
		t.Fatalf("复现 2/3，got %q", agg.Findings[0].Samples)
	}
}

func TestClampReviewN(t *testing.T) {
	cases := map[int]int{-1: 1, 0: 1, 1: 1, 2: 2, 5: 5, 6: MaxReviewN, 99: MaxReviewN}
	for in, want := range cases {
		if got := ClampReviewN(in); got != want {
			t.Fatalf("ClampReviewN(%d)=%d，want %d", in, got, want)
		}
	}
}

func TestSamplesAnnotation(t *testing.T) {
	if ann := SamplesAnnotation(domain.Finding{Samples: "2/3"}); !strings.Contains(ann, "2/3") {
		t.Fatalf("复现标注错误: %q", ann)
	}
	if ann := SamplesAnnotation(domain.Finding{Samples: "1/3"}); !strings.Contains(ann, "单次") {
		t.Fatalf("单次标注错误: %q", ann)
	}
	if ann := SamplesAnnotation(domain.Finding{}); ann != "" {
		t.Fatalf("无采样应空标注，got %q", ann)
	}
	if ann := SamplesAnnotation(domain.Finding{Samples: "bad"}); ann != "" {
		t.Fatalf("非法格式应空标注，got %q", ann)
	}
}

// ---- Dispatcher.Run best-of-N ----

// seqPlugin 按调用序返回预设结果（并发采样用原子序；failOn 命中的轮次返回错误）。
type seqPlugin struct {
	manifest plugin.AgentManifest
	mu       sync.Mutex
	calls    int
	outputs  []plugin.Result
	failOn   map[int]bool
}

func (p *seqPlugin) Manifest() plugin.AgentManifest { return p.manifest }
func (p *seqPlugin) Invoke(_ context.Context, _ plugin.Task) (plugin.Result, error) {
	p.mu.Lock()
	i := p.calls
	p.calls++
	fail := p.failOn[i]
	var out plugin.Result
	if len(p.outputs) > 0 {
		out = p.outputs[i%len(p.outputs)]
	}
	p.mu.Unlock()
	if fail {
		return plugin.Result{}, errors.New("sample boom")
	}
	return out, nil
}

func sampleReg(name string, n int, p plugin.AgentPlugin) *Registration {
	return &Registration{
		Manifest: plugin.AgentManifest{Name: name, Skills: []string{plugin.SkillCodeReview}, ReviewN: n, Timeout: 5 * time.Second},
		Plugin:   p,
		Enabled:  true,
	}
}

func TestDispatcher_RunBestOfN_Aggregated(t *testing.T) {
	d := NewDispatcher(NewRegistry(), logx.Nop())
	finding := domain.Finding{File: "a.go", Line: 3, Severity: plugin.SeverityMedium, Comment: "同题发现"}
	p := &seqPlugin{manifest: plugin.AgentManifest{Name: "expert", ReviewN: 3}, outputs: []plugin.Result{
		{Findings: []domain.Finding{finding}},
		{Findings: []domain.Finding{finding}},
		{Findings: []domain.Finding{}},
	}}
	_ = d.reg.Register(sampleReg("expert", 3, p))

	sel := d.Select(&plugin.PRContext{Platform: "gitea"}, nil, []string{plugin.SkillCodeReview}, nil)
	outcomes := d.Run(context.Background(), plugin.Task{}, sel, nil)
	if len(outcomes) != 1 || outcomes[0].Err != nil || outcomes[0].Result == nil {
		t.Fatalf("应单 Outcome 成功: %+v", outcomes)
	}
	fs := outcomes[0].Result.Findings
	if len(fs) != 1 || fs[0].Samples != "2/3" {
		t.Fatalf("复现计数 2/3: %+v", fs)
	}
	// 熔断配对：3 次采样共享一次 Allow→Success，熔断仍健康
	if _, _, berr := d.BreakerFor("expert").AllowGen(context.Background()); berr != nil {
		t.Fatal("全成功不应影响熔断健康")
	}
}

func TestDispatcher_RunBestOfN_PartialFailure(t *testing.T) {
	d := NewDispatcher(NewRegistry(), logx.Nop())
	finding := domain.Finding{File: "a.go", Line: 3, Severity: plugin.SeverityMedium, Comment: "同题发现"}
	p := &seqPlugin{manifest: plugin.AgentManifest{Name: "expert", ReviewN: 3}, failOn: map[int]bool{1: true},
		outputs: []plugin.Result{{Findings: []domain.Finding{finding}}, {Findings: []domain.Finding{finding}}, {Findings: []domain.Finding{finding}}}}
	_ = d.reg.Register(sampleReg("expert", 3, p))

	sel := d.Select(&plugin.PRContext{Platform: "gitea"}, nil, []string{plugin.SkillCodeReview}, nil)
	outcomes := d.Run(context.Background(), plugin.Task{}, sel, nil)
	o := outcomes[0]
	if o.Err != nil || o.Result == nil {
		t.Fatalf("部分成功应照常产结果: %+v", o)
	}
	if !strings.Contains(o.Result.Notes, "best-of-N") || !strings.Contains(o.Result.Notes, "2/3") {
		t.Fatalf("部分成功应有降级注记: %q", o.Result.Notes)
	}
	if _, _, berr := d.BreakerFor("expert").AllowGen(context.Background()); berr != nil {
		t.Fatal("部分失败（有成功采样）不应计熔断失败")
	}
}

func TestDispatcher_RunBestOfN_AllFail(t *testing.T) {
	d := NewDispatcher(NewRegistry(), logx.Nop())
	p := &seqPlugin{manifest: plugin.AgentManifest{Name: "expert", ReviewN: 2},
		failOn: map[int]bool{0: true, 1: true}}
	_ = d.reg.Register(sampleReg("expert", 2, p))

	sel := d.Select(&plugin.PRContext{Platform: "gitea"}, nil, []string{plugin.SkillCodeReview}, nil)
	outcomes := d.Run(context.Background(), plugin.Task{}, sel, nil)
	if outcomes[0].Err == nil || outcomes[0].Result != nil {
		t.Fatalf("全失败应透出错误: %+v", outcomes[0])
	}
	if !strings.Contains(outcomes[0].Notes(), "expert 未参与") {
		t.Fatalf("应有未参与注明: %q", outcomes[0].Notes())
	}
}

func TestDispatcher_RunBestOfN_OffByDefault(t *testing.T) {
	// ReviewN=0/1：单次执行语义不变（只 invoke 一次）
	d := NewDispatcher(NewRegistry(), logx.Nop())
	p := &seqPlugin{manifest: plugin.AgentManifest{Name: "expert"}, outputs: []plugin.Result{{Findings: []domain.Finding{
		{File: "a.go", Line: 3, Severity: plugin.SeverityLow, Comment: "x"},
	}}}}
	_ = d.reg.Register(sampleReg("expert", 1, p))

	sel := d.Select(&plugin.PRContext{Platform: "gitea"}, nil, []string{plugin.SkillCodeReview}, nil)
	outcomes := d.Run(context.Background(), plugin.Task{}, sel, nil)
	fs := outcomes[0].Result.Findings
	if len(fs) != 1 || fs[0].Samples != "" {
		t.Fatalf("reviewN=1 不应有采样标注: %+v", fs)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.calls != 1 {
		t.Fatalf("reviewN=1 应只调用一次，got %d", p.calls)
	}
}

func TestConfidenceAnnotation(t *testing.T) {
	if ann := ConfidenceAnnotation(domain.Finding{Confidence: 0}); ann != "" {
		t.Fatalf("未提供信心应无标注: %q", ann)
	}
	if ann := ConfidenceAnnotation(domain.Finding{Confidence: 0.9}); ann != "" {
		t.Fatalf("高信心应无标注: %q", ann)
	}
	ann := ConfidenceAnnotation(domain.Finding{Confidence: 0.4})
	if ann == "" || !strings.Contains(ann, "40%") {
		t.Fatalf("低信心应有百分比标注: %q", ann)
	}
}

// TestDispatcher_RunReviewNTaskOverride G7 任务级采样覆盖（实测断链回归钉）：
// task.ReviewN（effort 档派生）>0 时覆盖 manifest 缺省——effort=low 关采样、
// strict 开采样；0 = 落 manifest 缺省。
func TestDispatcher_RunReviewNTaskOverride(t *testing.T) {
	d := NewDispatcher(NewRegistry(), logx.Nop())
	finding := domain.Finding{File: "a.go", Line: 3, Severity: plugin.SeverityMedium, Comment: "同题发现"}

	// manifest 缺省 1（不采样），任务级 3 → 覆盖开采样（2/3 复现）。
	p := &seqPlugin{manifest: plugin.AgentManifest{Name: "expert", ReviewN: 1}, outputs: []plugin.Result{
		{Findings: []domain.Finding{finding}},
		{Findings: []domain.Finding{finding}},
		{Findings: []domain.Finding{}},
	}}
	_ = d.reg.Register(sampleReg("expert", 1, p))
	sel := d.Select(&plugin.PRContext{Platform: "gitea"}, nil, []string{plugin.SkillCodeReview}, nil)
	outcomes := d.Run(context.Background(), plugin.Task{ReviewN: 3}, sel, nil)
	if len(outcomes) != 1 || outcomes[0].Result == nil {
		t.Fatalf("应单 Outcome 成功: %+v", outcomes)
	}
	if fs := outcomes[0].Result.Findings; len(fs) != 1 || fs[0].Samples != "2/3" {
		t.Fatalf("任务级 3 应覆盖 manifest 1 开采样（2/3）: %+v", fs)
	}

	// manifest 缺省 3，任务级 1 → 覆盖关采样（无复现计数标）。独立
	// dispatcher 防 Select 把两半的插件全捞成多 Outcome。
	d2 := NewDispatcher(NewRegistry(), logx.Nop())
	p2 := &seqPlugin{manifest: plugin.AgentManifest{Name: "expert2", ReviewN: 3}, outputs: []plugin.Result{
		{Findings: []domain.Finding{finding}},
	}}
	_ = d2.reg.Register(sampleReg("expert2", 3, p2))
	sel2 := d2.Select(&plugin.PRContext{Platform: "gitea"}, nil, []string{plugin.SkillCodeReview}, nil)
	outcomes2 := d2.Run(context.Background(), plugin.Task{ReviewN: 1}, sel2, nil)
	if len(outcomes2) != 1 || outcomes2[0].Result == nil {
		t.Fatalf("应单 Outcome 成功: %+v", outcomes2)
	}
	if fs := outcomes2[0].Result.Findings; len(fs) != 1 || fs[0].Samples != "" {
		t.Fatalf("任务级 1 应覆盖 manifest 3 关采样（无 Samples 标）: %+v", fs)
	}
}

func TestAggregateSampleStatus(t *testing.T) {
	cases := []struct {
		name    string
		results []plugin.Result
		failed  []plugin.ExecutionStatus
		want    plugin.ExecutionStatus
	}{
		{"全部 completed", []plugin.Result{{Status: plugin.StatusCompleted}}, nil, plugin.StatusCompleted},
		{"一份 partial", []plugin.Result{{Status: plugin.StatusCompleted}, {Status: plugin.StatusPartial}}, nil, plugin.StatusPartial},
		{"成功+失败采样", []plugin.Result{{Status: plugin.StatusCompleted}}, []plugin.ExecutionStatus{plugin.StatusFailed}, plugin.StatusPartial},
		{"全部失败取最差", nil, []plugin.ExecutionStatus{plugin.StatusTimeout, plugin.StatusFailed}, plugin.StatusFailed},
		{"无结果无失败兜底 failed", nil, nil, plugin.StatusFailed},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := aggregateSampleStatus(c.results, c.failed); got != c.want {
				t.Fatalf("aggregateSampleStatus=%q，期望 %q", got, c.want)
			}
		})
	}
}
