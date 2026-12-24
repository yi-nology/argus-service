package qconsole

// Prom 文本解析内部回归（#331/#332）：科学计数法样本值不得被丢弃；按 label
// 展开时缺键 series 明确跳过（不归入空键产生空名行）。

import "testing"

// TestParsePromValueScientificNotation 值 ≥1e6 以科学计数法输出（expfmt 'g'），
// ParseUint 会整条丢弃（#331）；解析与租户聚合都必须识别。
func TestParsePromValueScientificNotation(t *testing.T) {
	text := `argus_llm_tokens_total{model="m",stage="R3",tenant="acme"} 1.234567e+06
argus_llm_tokens_total{model="m",stage="R3",tenant="acme"} 4321
argus_tasks_total{kind="code_review",platform="gitea",status="done",tenant="acme"} 2e+06
argus_tasks_total{kind="code_review",platform="gitea",status="failed",tenant="acme"} NaN
argus_tasks_pending{tenant="acme"} +Inf
argus_budget_exceeded_total{ledger="real",tenant="beta"} 1000000
argus_plugin_failures_total{plugin="sast",tenant="acme"} 1.5e+06`

	rows := tenantRows(text)
	byTenant := map[string]TenantRow{}
	for _, r := range rows {
		byTenant[r.Tenant] = r
	}
	acme := byTenant["acme"]
	if acme.Tokens != 1234567+4321 {
		t.Errorf("科学计数法 token 被丢弃（#331）: %+v, want %d", acme, 1234567+4321)
	}
	if acme.TasksDone != 2_000_000 {
		t.Errorf("科学计数法 tasks_done 被丢弃: %+v", acme)
	}
	if acme.TasksFailed != 0 || acme.Pending != 0 {
		t.Errorf("NaN/+Inf 应跳过而非污染: %+v", acme)
	}
	if beta := byTenant["beta"]; beta.BudgetExceeded != 1_000_000 {
		t.Errorf("整数百万应正常解析: %+v", beta)
	}

	byPlugin := parseMetricByLabel(text, "argus_plugin_failures_total", "plugin")
	if byPlugin["sast"] != 1_500_000 {
		t.Errorf("parseMetricByLabel 科学计数法被丢弃: %+v", byPlugin)
	}
}

// TestParseMetricByLabelSkipsMissingLabel 缺目标 label 的 series 必须跳过，
// 不得归入空键（#332：argus_plugin_skipped_total 只有 reason/tenant）。
func TestParseMetricByLabelSkipsMissingLabel(t *testing.T) {
	text := `argus_plugin_failures_total{plugin="sast",tenant="acme"} 4
argus_plugin_skipped_total{reason="circuit",tenant="acme"} 2
argus_plugin_skipped_total{reason="budget",tenant="acme"} 1`

	skippedByPlugin := parseMetricByLabel(text, "argus_plugin_skipped_total", "plugin")
	if len(skippedByPlugin) != 0 {
		t.Fatalf("无 plugin 标签的 series 不得归入插件维度: %+v", skippedByPlugin)
	}
	if _, ok := skippedByPlugin[""]; ok {
		t.Fatal("不得产生空键行")
	}
	rows := pluginRows(text, pluginMetrics)
	if len(rows) != 1 || rows[0].Name != "sast" || rows[0].Count != 4 {
		t.Fatalf("插件失败行不符（不得混入 skipped 空名行）: %+v", rows)
	}
	skips := labeledRows(text, pluginSkipsMetric, "reason")
	if len(skips) != 2 || skips[0].Name != "budget" || skips[0].Count != 1 || skips[1].Name != "circuit" || skips[1].Count != 2 {
		t.Fatalf("跳过原因应按 reason 单列并排序: %+v", skips)
	}
}
