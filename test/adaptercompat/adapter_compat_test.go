// Package adaptercompat —— #22 Harness Adapter 兼容测试套件。
//
// 对每个可构造的适配器跑统一契约矩阵（构造 → Manifest → Harness Describe →
// 有界调用 → 状态词表收敛 → Cancel 语义），保证「接入即合规」：
//   - 状态必须落在 plugin 执行词表内（completed/partial/failed/timeout/…）；
//   - 结果必须在有界时间内终止（20s 上界），不把消费者挂死；
//   - Cancel 在完成先到时返回 false。
//
// 环境语义：
//   - acpx/cli 依赖外部二进制：构造失败（ErrBinaryMissing 等）= skip，
//     不算失败——套件随环境自动点亮；
//   - 真实二进制调用（cli/acpx 实弹）由 ARGUS_COMPAT_LIVE=1 显式开启；
//     缺省只跑契约面与 builtin（stub factory，零 LLM）——acpx 缺省只做
//     离线契约面（TestAcpxOfflineContractFace），不启动真实 codex（真实
//     调用会发 LLM 请求且耗时随模型波动，曾把 20s 上界打成抖动）；
//   - 开启 ARGUS_COMPAT_LIVE 后 acpx 实弹走 compatLiveTimeout（3 分钟，
//     与 live_acpx_test 同口径），并把执行超时下发给 harness（可强制收口）。
package adaptercompat

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/oagentkit/llm"
	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/harness"
	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/plugin/adapter_acpx"
	"github.com/yi-nology/argus/internal/plugin/adapter_builtin"
	"github.com/yi-nology/argus/internal/plugin/adapter_cli"
)

const compatTimeout = 20 * time.Second

// compatLiveTimeout 实弹适配器执行上界（真实 CLI agent 调模型，推理 1~3
// 分钟属正常；与 live_acpx_test.go 的 liveTimeout 同口径）。
const compatLiveTimeout = 3 * time.Minute

// acpxCompatPlugin 构造 compat 矩阵用的 acpx 插件（codex 只读）。
// 二进制缺失返回 ErrBinaryMissing（调用方按 skip 处理）。
func acpxCompatPlugin() (plugin.AgentPlugin, error) {
	return adapter_acpx.NewWithOptions(plugin.AgentManifest{
		Name: "compat-acpx", Skills: []string{plugin.SkillCodeReview},
	}, adapter_acpx.Options{Agent: "codex", Sandbox: "readonly"}, nil, logx.Nop())
}

// adapters 返回可构造适配器（name → AgentPlugin）；skip 记录不可用原因。
func adapters(t *testing.T) (map[string]plugin.AgentPlugin, map[string]string) {
	t.Helper()
	avail := map[string]plugin.AgentPlugin{}
	skip := map[string]string{}

	// builtin：stub runner（零 LLM，立即完成）——契约面与 Invoke 通路全覆盖。
	if p, err := adapter_builtin.NewCompliance(plugin.AgentManifest{
		Name: "compat-builtin", Skills: []string{plugin.SkillRequirementCompliance},
	}, func(*llm.Budget) plugin.WorkflowRunner { return stubRunner{} }); err == nil {
		avail["compat-builtin"] = p
	} else {
		skip["builtin"] = err.Error()
	}

	// acpx：二进制缺失 = skip（ErrBinaryMissing）。真实 codex 会发起 LLM
	// 调用（耗时随模型波动，非离线契约面）——缺省不进矩阵，离线契约面由
	// TestAcpxOfflineContractFace 覆盖；实弹需 ARGUS_COMPAT_LIVE=1 显式开启。
	if p, err := acpxCompatPlugin(); err == nil {
		if compatEnv("ARGUS_COMPAT_LIVE") != "" {
			avail["compat-acpx"] = p
		} else {
			skip["acpx"] = "ARGUS_COMPAT_LIVE 未设置（实弹调用真实 codex，缺省零 LLM）"
		}
	} else {
		skip["acpx"] = err.Error()
	}

	// cli：OCR 二进制经 ARGUS_COMPAT_OCR 显式给出才参与（缺省 exec 必失败，
	// 无兼容信息量）；给出时只跑契约面（实弹仍走 ARGUS_COMPAT_LIVE）。
	if ocr := compatEnv("ARGUS_COMPAT_OCR"); ocr != "" {
		avail["compat-cli"] = adapter_cli.New(plugin.AgentManifest{
			Name: "compat-cli", Skills: []string{plugin.SkillCodeReview},
		}, []string{ocr, "delegate", "preview"}, "", nil, nil, logx.Nop())
	} else {
		skip["cli"] = "ARGUS_COMPAT_OCR 未设置"
	}
	return avail, skip
}

func compatEnv(key string) string {
	v := testEnv(key)
	return v
}

// TestAcpxOfflineContractFace acpx 离线契约面（零 LLM）：二进制可用时只验
// 构造 / Manifest 身份 / Harness Describe，不调用 h.Start 启动真实 agent。
// 保证缺省矩阵零模型调用的同时，acpx 的装配与声明面仍有回归覆盖。
func TestAcpxOfflineContractFace(t *testing.T) {
	p, err := acpxCompatPlugin()
	if err != nil {
		if errors.Is(err, adapter_acpx.ErrBinaryMissing) {
			t.Skipf("codex 二进制缺失：%v", err)
		}
		t.Fatalf("构造 compat-acpx 失败：%v", err)
	}
	m := p.Manifest()
	if m.Name == "" || m.Kind == "" {
		t.Fatalf("Manifest 身份缺失：%+v", m)
	}
	h := harness.FromPlugin(p)
	if h == nil {
		t.Fatal("FromPlugin 不应返回 nil")
	}
	desc, err := h.Describe(context.Background())
	if err != nil || desc.Name == "" {
		t.Fatalf("Describe 失败：err=%v desc=%+v", err, desc)
	}
}

// stubRunner builtin 兼容矩阵用的零依赖 WorkflowRunner（立即返回合规产物）。
type stubRunner struct{}

func (stubRunner) Run(context.Context, plugin.Task, *llm.Budget) (*plugin.WorkflowOutput, error) {
	return &plugin.WorkflowOutput{
		Verdict: "comment",
		Merged: &plugin.MergedFindings{Findings: []domain.Finding{{
			File: "a.go", Line: 1, Severity: "high", Comment: "compat",
		}}},
	}, nil
}
