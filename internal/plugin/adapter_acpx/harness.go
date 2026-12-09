package adapter_acpx

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/plugin"
)

// harness.go —— delegated 模式的 envelope 解析（V11 B3-b）。
//
// ACPX agent 在 delegated 提示词下返回 `argus.harness.review/v1` envelope；
// 本文件把 envelope 映射成 plugin.Result（状态/覆盖/findings/R1/R3 段），
// 由 workflow 的 RunDelegated 消费。非 envelope 输出仍走 legacy parseFindings，
// 存量行为零变化。

// harnessEnvelopeResult 是 Invoke 的 envelope 分支（独立成函数便于判据覆盖）：
// ok=false 表示不是 envelope（继续 legacy 解析）；envelope 解析失败按 failed
// 上抛（fail-closed），usage 回报时记账（Reported=false 不补零）。
func harnessEnvelopeResult(text, by, agent string, addTokens func(int), log logx.Logger) (plugin.Result, bool, error) {
	hres, usage, ok, err := parseHarnessEnvelope(text, by)
	if !ok {
		return plugin.Result{}, false, nil
	}
	if err != nil {
		log.Warn("argus.acpx.envelope_failed", "plugin", by, "agent", agent,
			"text_chars", len(text), "error", err.Error())
		return plugin.Result{}, true, plugin.NewExecutionError(plugin.StatusFailed,
			fmt.Errorf("acpx agent %s envelope 解析失败: %w", agent, err))
	}
	if addTokens != nil && usage != nil && usage.Reported {
		addTokens(int(usage.InputTokens + usage.OutputTokens))
	}
	log.Info("argus.acpx.envelope", "plugin", by, "agent", agent,
		"status", hres.Status, "findings", len(hres.Findings))
	return hres, true, nil
}

// parseHarnessEnvelope 尝试按 envelope 解析；ok=false 表示不是 envelope
// （继续走 legacy 解析）。envelope 解析失败按 failed 上抛（fail-closed）。
// 返回的 Usage 供调用方记账（Reported=false 时不得补零）。
func parseHarnessEnvelope(text, by string) (plugin.Result, *plugin.HarnessUsage, bool, error) {
	if !strings.Contains(text, plugin.HarnessSchemaV1) {
		return plugin.Result{}, nil, false, nil
	}
	raw := stripEnvelopeFence(text)
	out, err := plugin.ParseHarnessOutput([]byte(raw))
	if err != nil {
		return plugin.Result{}, nil, true, err
	}
	res := plugin.Result{
		Findings: out.DomainFindings(by),
		Status:   out.Status,
		Coverage: out.Coverage,
		Notes:    joinNotes(out.Summary, out.DegradedNote(), out.Notes),
		Artifact: map[string]string{},
		Usage:    out.Usage,
	}
	if out.RequirementSpec != nil {
		if raw, err := json.Marshal(out.RequirementSpec); err == nil {
			res.Artifact[plugin.ArtifactRequirementSpec] = string(raw)
		}
	}
	if out.ComplianceReport != nil {
		if raw, err := json.Marshal(out.ComplianceReport); err == nil {
			res.Artifact[plugin.ArtifactComplianceReport] = string(raw)
		}
	}
	if s := strings.TrimSpace(out.Summary); s != "" {
		res.Artifact[plugin.ArtifactHarnessSummary] = s
	}
	return res, out.Usage, true, nil
}

func joinNotes(parts ...string) string {
	kept := make([]string, 0, len(parts))
	for _, p := range parts {
		if s := strings.TrimSpace(p); s != "" {
			kept = append(kept, s)
		}
	}
	return strings.Join(kept, "\n")
}

// stripEnvelopeFence 去掉模型常见的 ```json ... ``` 包裹。只处理「整段就是
// 一个围栏」的形态；有额外前后缀时保持原样交给严格解析（协议违规显式失败，
// 不做贪婪抽取——避免把别处 JSON 误当 envelope）。
func stripEnvelopeFence(text string) string {
	raw := strings.TrimSpace(text)
	if !strings.HasPrefix(raw, "```") {
		return raw
	}
	if i := strings.IndexByte(raw, '\n'); i >= 0 {
		raw = raw[i+1:]
	} else {
		return strings.TrimSpace(text)
	}
	raw = strings.TrimSpace(raw)
	raw = strings.TrimSuffix(raw, "```")
	return strings.TrimSpace(raw)
}
