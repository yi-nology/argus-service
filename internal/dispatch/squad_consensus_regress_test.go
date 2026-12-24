// squad_consensus_regress_test.go —— #291 共识成员状态聚合回归测试（+ #286 A/B 对比 nil 守卫）。

package dispatch

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/plugin"
)

// failFirstThenEmptyPlugin 首轮失败、后续轮成功且无新发现。
type failFirstThenEmptyPlugin struct {
	manifest plugin.AgentManifest
	calls    int
}

func (p *failFirstThenEmptyPlugin) Manifest() plugin.AgentManifest { return p.manifest }
func (p *failFirstThenEmptyPlugin) Invoke(context.Context, plugin.Task) (plugin.Result, error) {
	p.calls++
	if p.calls == 1 {
		return plugin.Result{}, errors.New("transient boom")
	}
	return plugin.Result{}, nil
}

// richConsensusPlugin 每轮都返回带完整元信息的同一发现（第二轮回退为重复）。
type richConsensusPlugin struct {
	manifest plugin.AgentManifest
	calls    int
}

func (p *richConsensusPlugin) Manifest() plugin.AgentManifest { return p.manifest }
func (p *richConsensusPlugin) Invoke(context.Context, plugin.Task) (plugin.Result, error) {
	p.calls++
	return plugin.Result{
		Findings: []domain.Finding{findingOf("a.go", "空指针解引用", "high", 10)},
		Status:   plugin.StatusPartial,
		Coverage: &plugin.Coverage{FilesTotal: 2, FilesReviewed: 1, FilesSkipped: []string{"b.go"}},
		Notes:    "ReAct 降级：单轮输出",
		Usage:    &plugin.HarnessUsage{Reported: true, InputTokens: 10, OutputTokens: 5},
		Artifact: map[string]string{"decision": "partial"},
	}, nil
}

// #291(1)：后续轮成功必须清空 lastErr，无新发现也不得被判失败。
func TestRunConsensus_SuccessClearsLastErr(t *testing.T) {
	pa := &failFirstThenEmptyPlugin{manifest: plugin.AgentManifest{
		Name: "expert-a", Skills: []string{"code-review"},
		Triggers: plugin.Trigger{Paths: []string{"excluded/*"}}}}
	pb := newScriptedMember("expert-b",
		[]domain.Finding{findingOf("b.go", "goroutine 泄漏", "medium", 22)},
		[]domain.Finding{},
	)
	d := NewDispatcher(NewRegistry(), logx.Nop())
	_ = d.reg.Register(regWith(pa))
	_ = d.reg.Register(regWith(pb))
	sq := plugin.SquadDecl{Name: "duo", Mode: plugin.SquadModeConsensus, Paths: []string{"**"}, Members: []string{"expert-a", "expert-b"}}
	task := plugin.Task{PR: plugin.PRContext{Platform: "gitea", Owner: "o", Repo: "r", Number: "1"}}
	outcomes := d.RunConsensus(context.Background(), task, sq, nil)
	for _, o := range outcomes {
		if o.Name != "expert-a" {
			continue
		}
		if o.Err != nil {
			t.Fatalf("后续轮成功应清空 lastErr，仍判失败：%v", o.Err)
		}
		if o.Result == nil || o.SkippedReason != "" {
			t.Fatalf("跑过且无新发现应产出空 Result：%+v", o)
		}
		return
	}
	t.Fatal("expert-a outcome 缺失")
}

// #291(2)：Status/Coverage/Notes/Usage/Artifact 必须随 Outcome 透出，不得丢弃。
func TestRunConsensus_PreservesResultMetadata(t *testing.T) {
	pa := &richConsensusPlugin{manifest: plugin.AgentManifest{
		Name: "expert-a", Skills: []string{"code-review"},
		Triggers: plugin.Trigger{Paths: []string{"excluded/*"}}}}
	pb := newScriptedMember("expert-b", []domain.Finding{}, []domain.Finding{})
	d := NewDispatcher(NewRegistry(), logx.Nop())
	_ = d.reg.Register(regWith(pa))
	_ = d.reg.Register(regWith(pb))
	sq := plugin.SquadDecl{Name: "duo", Mode: plugin.SquadModeConsensus, Paths: []string{"**"}, Members: []string{"expert-a", "expert-b"}}
	task := plugin.Task{PR: plugin.PRContext{Platform: "gitea", Owner: "o", Repo: "r", Number: "1"}}
	outcomes := d.RunConsensus(context.Background(), task, sq, nil)
	for _, o := range outcomes {
		if o.Name != "expert-a" {
			continue
		}
		if o.Err != nil || o.Result == nil {
			t.Fatalf("元信息回填失真：%+v", o)
		}
		res := o.Result
		if res.Status != plugin.StatusPartial {
			t.Fatalf("Status 应保留 partial，得到 %q", res.Status)
		}
		if o.Status() != plugin.StatusPartial {
			t.Fatalf("Outcome.Status 应为 partial，得到 %q", o.Status())
		}
		if res.Coverage == nil || res.Coverage.FilesTotal != 2 || res.Coverage.FilesReviewed != 1 ||
			len(res.Coverage.FilesSkipped) != 1 {
			t.Fatalf("Coverage 丢失：%+v", res.Coverage)
		}
		if !strings.Contains(res.Notes, "ReAct 降级") {
			t.Fatalf("Notes 丢失：%q", res.Notes)
		}
		if res.Usage == nil || !res.Usage.Reported || res.Usage.InputTokens != 20 || res.Usage.OutputTokens != 10 {
			t.Fatalf("Usage 应跨轮累计：%+v", res.Usage)
		}
		if res.Artifact["decision"] != "partial" {
			t.Fatalf("Artifact 丢失：%+v", res.Artifact)
		}
		return
	}
	t.Fatal("expert-a outcome 缺失")
}

// #291(3)：首轮前 ctx 取消导致 Convene 失败——成员必须显式未执行，不得空成功。
func TestRunConsensus_ConveneCancelNotSilentSuccess(t *testing.T) {
	pa := newScriptedMember("expert-a",
		[]domain.Finding{findingOf("a.go", "空指针解引用", "high", 10)})
	d := NewDispatcher(NewRegistry(), logx.Nop())
	_ = d.reg.Register(regWith(pa))
	sq := plugin.SquadDecl{Name: "solo", Mode: plugin.SquadModeConsensus, Paths: []string{"**"}, Members: []string{"expert-a"}}
	task := plugin.Task{PR: plugin.PRContext{Platform: "gitea", Owner: "o", Repo: "r", Number: "1"}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	outcomes := d.RunConsensus(ctx, task, sq, nil)
	if len(outcomes) != 1 {
		t.Fatalf("outcomes=%+v", outcomes)
	}
	o := outcomes[0]
	if o.Err == nil && o.SkippedReason == "" && o.Result != nil {
		t.Fatalf("召集取消不得落到空成功：%+v", o)
	}
	if o.SkippedReason == "" || !strings.Contains(o.SkippedReason, "中断") {
		t.Fatalf("应显式标注召集取消原因：%+v", o)
	}
	if o.Result != nil {
		t.Fatalf("未执行成员不得携带 Result：%+v", o.Result)
	}
}

// #286 防御护栏：Selection.Reg=nil（编排跳过节点）不使 BuildABCompare panic。
func TestBuildABCompareNilRegSafe(t *testing.T) {
	rep := BuildABCompare(nil, []Selection{{}, {Reg: &Registration{Manifest: plugin.AgentManifest{Name: "a", Mutex: "g"}}}})
	if rep != nil {
		t.Fatalf("单成员互斥组不应产出 A/B 报告：%+v", rep)
	}
}
