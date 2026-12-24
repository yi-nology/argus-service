package qconsole

import (
	"context"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/oekit/pkg/httpjson"

	"github.com/yi-nology/argus/internal/storage"
)

// getJSON 统一走 httpjson.DoJSON：限容读体（64 MiB 上限）+ 连接排空复用，
// 2xx 解码进 out，非 2xx 以 StatusError（带状态码与错误体摘要）返回。
func (h *HTTPSource) getJSON(ctx context.Context, path string, out any) error {
	req := httpjson.Request{
		Method: http.MethodGet,
		URL:    strings.TrimRight(h.BaseURL, "/") + path,
	}
	if h.Token != "" {
		req.Header = func(hd http.Header) { hd.Set("Authorization", "Bearer "+h.Token) }
	}
	return httpjson.DoJSON(ctx, h.Client, req, out)
}

// extractCounters prom 文本面提取：metric 名匹配（任一 label 组合）→ 按展示
// 名聚合计数；HELP/TYPE 行跳过。返回非零项（零值计数不上屏）。
func extractCounters(text string, defs []struct {
	metric string
	label  string
}) []ReasonCount {
	out := make([]ReasonCount, 0, len(defs))
	for _, d := range defs {
		total := parseMetricSum(text, d.metric)
		if total > 0 {
			out = append(out, ReasonCount{Name: d.label, Count: total})
		}
	}
	return out
}

// pluginRows 插件表现：按 plugin 标签展开成「插件 × 计数」行（失败等口径
// 合并总量——插件维度的健康一眼面；明细钻取走 /metrics 原面）。缺 plugin
// 标签的 series 由 parseMetricByLabel 跳过，不归入空名行（#332）。
func pluginRows(text string, defs []struct {
	metric string
	label  string
}) []ReasonCount {
	agg := map[string]uint64{}
	for _, d := range defs {
		for name, count := range parseMetricByLabel(text, d.metric, "plugin") {
			agg[name] += count
		}
	}
	return sortedReasonCounts(agg)
}

// labeledRows 按指定 label 维度聚合单指标（#332：插件跳过按 reason 维度，
// 不混入 plugin 行）；名称排序保证输出确定性、零值不上屏。
func labeledRows(text, metric, labelKey string) []ReasonCount {
	return sortedReasonCounts(parseMetricByLabel(text, metric, labelKey))
}

// sortedReasonCounts 计数表 → 排序后的展示行（过滤零值，名称字典序）。
func sortedReasonCounts(agg map[string]uint64) []ReasonCount {
	names := make([]string, 0, len(agg))
	for name, count := range agg {
		if count > 0 {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	out := make([]ReasonCount, 0, len(names))
	for _, name := range names {
		out = append(out, ReasonCount{Name: name, Count: agg[name]})
	}
	return out
}

// parseMetricSum prom 指标总和（跨 label 组合）。
func parseMetricSum(text, metric string) uint64 {
	var total uint64
	for _, v := range parseMetricByLabel(text, metric, "") {
		total += v
	}
	return total
}

// parseMetricByLabel prom 文本解析：返回 series → label 值（labelKey 为空 =
// series 原行计数）。容错口径：只认 `NAME{...} VALUE` 与 `NAME VALUE` 行。
// labelKey 非空而 series 缺该键时明确跳过（#332：否则归入空键产生空名行）。
func parseMetricByLabel(text, metric, labelKey string) map[string]uint64 {
	out := map[string]uint64{}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name, rest, ok := cutMetric(line)
		if !ok || name != metric {
			continue
		}
		labelVal := ""
		if strings.HasPrefix(rest, "{") {
			end := strings.Index(rest, "}")
			if end < 0 {
				continue
			}
			if labelKey != "" {
				v, found := labelValue(rest[1:end], labelKey)
				if !found {
					continue // 缺目标 label：不归属任何键（不归入空键）
				}
				labelVal = v
			}
			rest = rest[end+1:]
		} else if labelKey != "" {
			continue // 无标签 series 不归属任何插件
		}
		fields := strings.Fields(rest)
		if len(fields) == 0 {
			continue
		}
		v, ok := parsePromValue(fields[0])
		if !ok {
			continue
		}
		out[labelVal] += v
	}
	return out
}

// parsePromValue Prometheus 文本样本值解析：expfmt 以 strconv 'g' 输出，≥1e6
// 的值为科学计数法（如 1.234567e+06）——ParseUint 会把整条 series 静默丢弃
// （#331）。改 ParseFloat 后转 uint64；NaN/Inf/负数/超出 uint64 范围视为无效。
func parsePromValue(s string) (uint64, bool) {
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f < 0 || f >= float64(^uint64(0)) {
		return 0, false
	}
	return uint64(f), true
}

// cutMetric 切出指标名与其余部分。
func cutMetric(line string) (name, rest string, ok bool) {
	i := strings.IndexAny(line, "{ ")
	if i < 0 {
		return "", "", false
	}
	return line[:i], line[i:], true
}

// labelValue label 文本里取指定键的值（naive 解析，prom 文本足够）。第二
// 返回值表示键是否存在（#332：缺键与空串值语义不同——缺键 series 不能归入
// 空键）。
func labelValue(labels, key string) (string, bool) {
	for _, part := range strings.Split(labels, ",") {
		part = strings.TrimSpace(part)
		if kv, ok := strings.CutPrefix(part, key+`="`); ok {
			if v, ok2 := strings.CutSuffix(kv, `"`); ok2 {
				return v, true
			}
		}
	}
	return "", false
}

// tenantRows 租户维度展开（#110）：argus_* 关键指标的 tenant label 聚合成
// per-tenant 运营行（任务终态/LLM token/队列深度/预算超限）。无 tenant 标签
// 的 series（旧文本面/基础设施指标）不归属任何租户行——存量 prometheus 数据
// 不会出现 tenant label，qconsole 对老数据只是少了这块视图，其余不动。
func tenantRows(text string) []TenantRow {
	agg := map[string]*TenantRow{}
	order := []string{}
	get := func(t string) *TenantRow {
		if r, ok := agg[t]; ok {
			return r
		}
		r := &TenantRow{Tenant: t}
		agg[t] = r
		order = append(order, t)
		return r
	}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name, rest, ok := cutMetric(line)
		if !ok {
			continue
		}
		// tenant 标签是所有租户行指标的归属判据；无 tenant 的 series 跳过。
		if !strings.HasPrefix(rest, "{") {
			continue
		}
		end := strings.Index(rest, "}")
		if end < 0 {
			continue
		}
		labels, val := rest[1:end], rest[end+1:]
		t, found := labelValue(labels, "tenant")
		if !found || t == "" {
			continue
		}
		r := get(t)
		var field *uint64
		switch name {
		case "argus_tasks_total":
			// status 维度折叠成 done/failed 两列（其余 status 忽略——运营行只
			// 关心成败吞吐；中间态由队列深度列承载）。词表引 storage.Status
			// 单源（metric status label 即任务状态取值，手抄被 word-table 拦）。
			st, _ := labelValue(labels, "status")
			switch st {
			case storage.StatusDone:
				field = &r.TasksDone
			case storage.StatusFailed:
				field = &r.TasksFailed
			default:
				continue
			}
		case "argus_llm_tokens_total":
			field = &r.Tokens
		case "argus_tasks_pending":
			field = &r.Pending
		case "argus_tasks_running":
			field = &r.Running
		case "argus_budget_exceeded_total":
			field = &r.BudgetExceeded
		default:
			continue
		}
		fields := strings.Fields(val)
		if len(fields) == 0 {
			continue
		}
		v, ok := parsePromValue(fields[0])
		if !ok {
			continue
		}
		*field += v
	}
	out := make([]TenantRow, 0, len(order))
	for _, t := range order {
		out = append(out, *agg[t])
	}
	return out
}
