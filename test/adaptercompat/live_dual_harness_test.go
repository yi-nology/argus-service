// live_dual_harness_test.go —— 双真实 Harness 实弹（ARGUS_COMPAT_LIVE=1 显式开启）。
//
// 覆盖 #351 验收：Claude Code 与第二可用 CLI Harness（Codex）在同一 MR（同一
// 任务/同一 diff）上分别经 delegated envelope（argus.harness.review/v1）产出
// 可比较报告，结构字段（终态/覆盖/证据等级/findings/用量/耗时）逐项留档。
//
// OpenCode 1.18.3 的 CLI 已改为 --format json（旧 --json 已移除），与当前 acpx
// 适配器固定参数不兼容，本期未实弹，改用 Codex 作为第二可用 CLI Harness。
//
// 模型端点为局域网 vLLM（同时兼容 Anthropic/OpenAI 协议），配置经临时目录注入，
// 不依赖用户 HOME 下的登录态，不写入真实密钥（dummy token "local"）：
//   - claude：CLAUDE_CONFIG_DIR 下 settings.json 的 env 段；
//   - codex：临时 HOME 下 .codex/config.toml（experimental_bearer_token 内联，
//     避免依赖不在 procx 白名单内的自定义环境变量）。
//
// 断言口径与 live_acpx_test.go 一致：链路面恒断言（收敛/词表/归属），内容面只做
// 结构性校验（envelope 已由严格解析器 fail-closed 把关）。模型产出有方差，重试
// 只重新调用模型，不绕过任何协议校验。
package adaptercompat

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/harness"
	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/plugin/adapter_acpx"
)

const (
	// liveDefaultBaseURL 局域网 vLLM 根地址（Anthropic /v1/messages 与 OpenAI
	// /v1 共用同一端口）。
	liveDefaultBaseURL = "http://10.10.30.20:8000"
	// liveDefaultModel 模型名必须原样透传（含路径前缀）。
	liveDefaultModel = "/home/zhangyi/models/Qwen4-35B-A3B-FP8"
	// liveDummyToken 局域网 vLLM 不校验鉴权，仅满足 CLI 必填字段。
	liveDummyToken = "local"
	// liveEnvelopeAttempts envelope 实弹最多尝试次数（只重试模型调用，不放宽解析）。
	liveEnvelopeAttempts = 3
)

// liveDualDiff 同一 MR 的统一 diff 夹具：两个明显缺陷（越界循环 + 越界下标），
// 供两种 Harness 在完全相同的输入上对照。
const liveDualDiff = `diff --git a/internal/pricing/calc.go b/internal/pricing/calc.go
--- a/internal/pricing/calc.go
+++ b/internal/pricing/calc.go
@@ -1,10 +1,15 @@
 package pricing
 
-func Total(items []int) int {
-	var sum int
-	for _, v := range items {
-		sum += v
-	}
-	return sum
+func Total(items []int) int {
+	var sum int
+	for i := 0; i <= len(items); i++ {
+		sum += items[i]
+	}
+	return sum
+}
+
+func First(items []int) int {
+	return items[1]
 }
`

// liveBaseURL 实弹基地址（可用 ARGUS_LIVE_BASE_URL 覆盖，缺省局域网 vLLM）。
func liveBaseURL() string {
	if v := strings.TrimSpace(os.Getenv("ARGUS_LIVE_BASE_URL")); v != "" {
		return strings.TrimRight(v, "/")
	}
	return liveDefaultBaseURL
}

// liveModelName 实弹模型名（可用 ARGUS_LIVE_MODEL 覆盖，缺省局域网模型）。
func liveModelName() string {
	if v := strings.TrimSpace(os.Getenv("ARGUS_LIVE_MODEL")); v != "" {
		return v
	}
	return liveDefaultModel
}

// liveClaudePlugin 构造真实 claude 只读插件：临时 CLAUDE_CONFIG_DIR 下写
// settings.json（env 段指向局域网 vLLM），不触碰用户自己的 ~/.claude。
func liveClaudePlugin(t *testing.T) plugin.AgentPlugin {
	t.Helper()
	cfgDir := t.TempDir()
	settings := map[string]any{
		"env": map[string]string{
			"ANTHROPIC_BASE_URL":                       liveBaseURL(),
			"ANTHROPIC_AUTH_TOKEN":                     liveDummyToken,
			"ANTHROPIC_API_KEY":                        liveDummyToken,
			"ANTHROPIC_MODEL":                          liveModelName(),
			"ANTHROPIC_SMALL_FAST_MODEL":               liveModelName(),
			"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC": "1",
		},
	}
	raw, err := json.Marshal(settings)
	if err != nil {
		t.Fatalf("序列化 claude settings.json: %v", err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "settings.json"), raw, 0o600); err != nil {
		t.Fatalf("写 claude settings.json: %v", err)
	}
	// CLAUDE_CONFIG_DIR 在 acpx run.go envExtras 白名单内，可透传到子进程。
	t.Setenv("CLAUDE_CONFIG_DIR", cfgDir)
	p, err := adapter_acpx.NewWithOptions(plugin.AgentManifest{
		Name: "live-claude", Skills: []string{plugin.SkillCodeReview},
	}, adapter_acpx.Options{Agent: "claude", Sandbox: "readonly"}, nil, logx.Nop())
	if err != nil {
		if errors.Is(err, adapter_acpx.ErrBinaryMissing) {
			t.Skip("claude 二进制缺失")
		}
		t.Fatalf("构造 claude 插件: %v", err)
	}
	return p
}

// liveCodexLANPlugin 构造真实 codex 只读插件（指向局域网 vLLM）：临时 HOME 下
// 写 .codex/config.toml 与 .codex/model-catalog.json。HOME 在 procx 基础白名单
// 内、CODEX_HOME 不在——用临时 HOME 隔离用户 ~/.codex，provider 令牌以
// experimental_bearer_token 内联在配置里（LAN_API_KEY 等自定义变量不在 procx
// 白名单内，透传不到子进程）。
//
// model_catalog_json 是 codex 0.159 自定义模型必需项：缺模型元数据时 codex 会
// 在事件流里输出 item.type=error 告警（"Model metadata not found"），acpx 将其
// 判为运行错误；且目录里 tool_mode 需设为 direct_model_only（默认工具集会带
// custom 类型工具，vLLM Responses 解析器不支持）。
func liveCodexLANPlugin(t *testing.T) plugin.AgentPlugin {
	t.Helper()
	home := t.TempDir()
	codexDir := filepath.Join(home, ".codex")
	if err := os.MkdirAll(codexDir, 0o700); err != nil {
		t.Fatalf("创建临时 .codex 目录: %v", err)
	}
	catalogPath := filepath.Join(codexDir, "model-catalog.json")
	catalog := fmt.Sprintf(`{
  "models": [
    {
      "slug": %q,
      "display_name": "LAN Qwen4",
      "description": "LAN vLLM model for live acceptance",
      "default_reasoning_level": "low",
      "supported_reasoning_levels": [{"effort": "low", "description": "Fast responses with lighter reasoning"}],
      "shell_type": "shell_command",
      "visibility": "list",
      "supported_in_api": true,
      "priority": 0,
      "base_instructions": "",
      "supports_reasoning_summaries": false,
      "default_reasoning_summary": "none",
      "support_verbosity": false,
      "truncation_policy": {"mode": "bytes", "limit": 10000},
      "context_window": 32768,
      "max_context_window": 32768,
      "effective_context_window_percent": 95,
      "supports_parallel_tool_calls": false,
      "experimental_supported_tools": [],
      "input_modalities": ["text"],
      "tool_mode": "direct_model_only",
      "use_responses_lite": false
    }
  ]
}`, liveModelName())
	if err := os.WriteFile(catalogPath, []byte(catalog), 0o600); err != nil {
		t.Fatalf("写 codex model-catalog.json: %v", err)
	}
	cfg := fmt.Sprintf(`model = %q
model_provider = "lan"
model_reasoning_effort = "low"
model_catalog_json = %q
web_search = "disabled"

[model_providers.lan]
name = "lan-vllm"
base_url = %q
experimental_bearer_token = %q
wire_api = "responses"
`, liveModelName(), catalogPath, liveBaseURL()+"/v1", liveDummyToken)
	if err := os.WriteFile(filepath.Join(codexDir, "config.toml"), []byte(cfg), 0o600); err != nil {
		t.Fatalf("写 codex config.toml: %v", err)
	}
	t.Setenv("HOME", home)
	p, err := adapter_acpx.NewWithOptions(plugin.AgentManifest{
		Name: "live-codex", Skills: []string{plugin.SkillCodeReview},
	}, adapter_acpx.Options{Agent: "codex", Sandbox: "readonly"}, nil, logx.Nop())
	if err != nil {
		if errors.Is(err, adapter_acpx.ErrBinaryMissing) {
			t.Skip("codex 二进制缺失")
		}
		t.Fatalf("构造 codex 插件: %v", err)
	}
	return p
}

// liveDualTask 双 Harness 共用任务：同一 PR 上下文 + 同一 diff（mode 非空进
// delegated envelope 契约）。
func liveDualTask(mode string) plugin.Task {
	task := plugin.Task{
		ID:   "live-dual-" + strconv.FormatInt(time.Now().UnixNano(), 10),
		Kind: "code_review",
		PR:   plugin.PRContext{Platform: "live", Owner: "acme", Repo: "demo", Number: "1"},
		Diff: &plugin.DiffContext{
			Text: liveDualDiff,
			Files: []plugin.DiffFile{
				{Path: "internal/pricing/calc.go", Additions: 9, Deletions: 6, Included: true},
			},
		},
	}
	task.Artifacts = map[string]string{}
	if mode != "" {
		task.Artifacts[plugin.ArtifactDelegatedMode] = mode
		// 局域网模型对契约的遵守有方差（曾产出未知字段 line_note、reported=false
		// 却填非零计数，均被协议 fail-closed 拒绝）：以任务级输出要求重申契约
		// 并列出字段白名单，不放宽解析器；实弹重试只重新调用模型。
		task.Artifacts[plugin.ArtifactBotInstructions] = "只输出单个合法 JSON 对象（无 markdown 围栏、无前后缀文本）。" +
			"顶层只允许这些字段：schema_version,status,summary,missing,reason,coverage,findings,requirement_spec,compliance_report,external_session,usage,artifacts,notes；禁止任何其他顶层字段。" +
			"coverage 只允许 files_total,files_reviewed,files_skipped,truncated；" +
			"findings 每条只允许 file,line,severity,comment,evidence,suggested_fix 六个字段，不要输出 confidence/line_note/id/category/rule 等其它字段（confidence 若出现必须是 0 到 1 的数字，不能是字符串）。" +
			"usage 不知道真实用量时必须严格写成 {\"reported\":false,\"input_tokens\":0,\"output_tokens\":0,\"tool_calls\":0}（reported=false 时所有计数必须为 0，不得填非零 token）；" +
			"status=completed 时 coverage.files_reviewed 必须等于 files_total 且 truncated=false、不得带 missing/reason；" +
			"findings 的 file 使用 diff 中的仓内相对路径，severity 仅取 critical|high|medium|low。"
	}
	return task
}

// liveRun 一次 envelope 实弹的结构化记录（供单跑断言与双 Harness 对比）。
type liveRun struct {
	name     string
	res      plugin.Result
	dur      time.Duration
	attempts int
}

// liveInvokeEnvelope 以 delegated 模式实弹并要求产出合法 envelope——严格解析
// 失败或走了 legacy 解析路径都重试，最终仍不达标即失败（不做宽松兜底）。
func liveInvokeEnvelope(t *testing.T, label string, p plugin.AgentPlugin, task plugin.Task) liveRun {
	t.Helper()
	var lastErr error
	start := time.Now()
	for attempt := 1; attempt <= liveEnvelopeAttempts; attempt++ {
		ctx, cancel := context.WithTimeout(context.Background(), liveTimeout)
		res, err := p.Invoke(ctx, task)
		cancel()
		if err != nil {
			lastErr = err
			t.Logf("%s 第 %d/%d 次实弹失败: %v", label, attempt, liveEnvelopeAttempts, err)
			var ee *plugin.ExecutionError
			if errors.As(err, &ee) && (ee.Status == plugin.StatusTimeout || ee.Status == plugin.StatusCancelled) {
				break // 超时/取消不再重试，避免拉长实弹窗口
			}
			continue
		}
		if res.Artifact == nil {
			// envelope 分支恒初始化 Artifact 映射；nil 说明走了 legacy findings 解析。
			lastErr = fmt.Errorf("输出未命中 %s 契约（走了 legacy findings 解析）", plugin.HarnessSchemaV1)
			t.Logf("%s 第 %d/%d 次%s，重试", label, attempt, liveEnvelopeAttempts, lastErr)
			continue
		}
		return liveRun{name: label, res: res, dur: time.Since(start), attempts: attempt}
	}
	t.Fatalf("%s 实弹未产出合法 %s envelope（%d 次尝试）: %v", label, plugin.HarnessSchemaV1, liveEnvelopeAttempts, lastErr)
	return liveRun{}
}

// liveAssertEnvelopeShape 断言 envelope 解析结果的结构字段（链路面/协议面）。
func liveAssertEnvelopeShape(t *testing.T, r liveRun, wantBy string) {
	t.Helper()
	if !r.res.Status.Valid() {
		t.Fatalf("%s 终态 %q 不在执行状态词表内", r.name, r.res.Status)
	}
	if r.dur <= 0 {
		t.Fatalf("%s 耗时异常: %s", r.name, r.dur)
	}
	if r.res.Coverage != nil {
		c := r.res.Coverage
		if c.FilesTotal < 0 || c.FilesReviewed < 0 || c.FilesReviewed > c.FilesTotal {
			t.Fatalf("%s coverage 不自洽: %+v", r.name, c)
		}
	}
	for _, f := range r.res.Findings {
		if f.By != wantBy {
			t.Fatalf("%s findings 归属失真: %+v", r.name, f)
		}
		if f.File == "" || f.Comment == "" {
			t.Fatalf("%s finding 字段缺失: %+v", r.name, f)
		}
		switch f.Severity {
		case "critical", "high", "medium", "low":
		default:
			t.Fatalf("%s finding severity 越界: %+v", r.name, f)
		}
	}
	if r.res.Usage != nil && !r.res.Usage.Reported {
		u := r.res.Usage
		if u.InputTokens != 0 || u.OutputTokens != 0 || u.ToolCalls != 0 {
			t.Fatalf("%s usage.reported=false 但计量非零: %+v", r.name, u)
		}
	}
}

// liveSummarize 把一次实弹的对比字段渲染成单行（终态/耗时/findings/证据等级/
// 覆盖/用量/备注）。
func liveSummarize(r liveRun) string {
	cov := "nil"
	if r.res.Coverage != nil {
		cov = fmt.Sprintf("%d/%d truncated=%t skipped=%d",
			r.res.Coverage.FilesReviewed, r.res.Coverage.FilesTotal,
			r.res.Coverage.Truncated, len(r.res.Coverage.FilesSkipped))
	}
	counts := map[string]int{}
	for _, f := range r.res.Findings {
		counts[plugin.EvidenceLevel(f)]++
	}
	var levels []string
	for _, lv := range []string{"E0", "E1", "E2", "E3"} {
		if counts[lv] > 0 {
			levels = append(levels, fmt.Sprintf("%s=%d", lv, counts[lv]))
		}
	}
	ev := "none"
	if len(levels) > 0 {
		ev = strings.Join(levels, ",")
	}
	usage := "nil"
	if r.res.Usage != nil {
		usage = fmt.Sprintf("reported=%t in=%d out=%d tools=%d",
			r.res.Usage.Reported, r.res.Usage.InputTokens,
			r.res.Usage.OutputTokens, r.res.Usage.ToolCalls)
	}
	notes := strings.TrimSpace(r.res.Notes)
	if notes == "" {
		notes = "-"
	}
	return fmt.Sprintf("%s: status=%s duration=%s attempts=%d findings=%d evidence=%s coverage=%s usage=%s notes=%q",
		r.name, r.res.Status, r.dur.Round(time.Millisecond), r.attempts,
		len(r.res.Findings), ev, cov, usage, notes)
}

// TestLiveAcpxClaudeFindings 实弹：真实 Claude Code 只读审查 → legacy findings JSON。
func TestLiveAcpxClaudeFindings(t *testing.T) {
	liveSkip(t)
	p := liveClaudePlugin(t)
	ctx, cancel := context.WithTimeout(context.Background(), liveTimeout)
	defer cancel()

	start := time.Now()
	var events int
	res, err := p.(harness.StreamingPlugin).InvokeStream(ctx, liveDualTask(""), func(harness.Event) { events++ })
	if err != nil {
		t.Fatalf("claude findings 实弹失败: %v", err)
	}
	dur := time.Since(start)
	if res.Status != plugin.StatusCompleted && res.Status != plugin.StatusPartial {
		t.Fatalf("终态 %q 应为 completed/partial（findings 模式）", res.Status)
	}
	for _, f := range res.Findings {
		if f.By != "live-claude" {
			t.Fatalf("findings 归属失真: %+v", f)
		}
	}
	t.Logf("claude findings: status=%s duration=%s findings=%d events=%d usage=%+v",
		res.Status, dur.Round(time.Millisecond), len(res.Findings), events, res.Usage)
}

// TestLiveAcpxClaudeEnvelope 实弹：真实 Claude Code delegated 模式 →
// argus.harness.review/v1 envelope 解析（完整委派契约）。
func TestLiveAcpxClaudeEnvelope(t *testing.T) {
	liveSkip(t)
	p := liveClaudePlugin(t)
	run := liveInvokeEnvelope(t, "claude", p, liveDualTask("code_review"))
	liveAssertEnvelopeShape(t, run, "live-claude")
	t.Log(liveSummarize(run))
}

// TestLiveAcpxDualHarnessComparable 实弹：同一 MR（同一任务/同一 diff）上
// Claude Code 与第二可用 CLI Harness（Codex）分别产出 argus.harness.review/v1
// envelope，结构字段（终态/覆盖/证据等级/findings/用量/耗时）对照并落日志。
func TestLiveAcpxDualHarnessComparable(t *testing.T) {
	liveSkip(t)
	claude := liveClaudePlugin(t)
	codex := liveCodexLANPlugin(t)
	task := liveDualTask("code_review")

	sum := sha256.Sum256([]byte(task.Diff.Text))
	t.Logf("同一 MR 输入: pr=%s/%s#%s diff_files=%d diff_sha256=%s",
		task.PR.Owner, task.PR.Repo, task.PR.Number, len(task.Diff.Files), hex.EncodeToString(sum[:]))

	cr := liveInvokeEnvelope(t, "claude", claude, task)
	liveAssertEnvelopeShape(t, cr, "live-claude")
	xr := liveInvokeEnvelope(t, "codex", codex, task)
	liveAssertEnvelopeShape(t, xr, "live-codex")

	t.Logf("对比表（同一 diff）:")
	t.Logf("  %s", liveSummarize(cr))
	t.Logf("  %s", liveSummarize(xr))
	t.Logf("可比性结论: 两种真实 Harness 在同一 diff 上均产出合法 %s；status/coverage/evidence/findings/usage/duration 结构字段可直接对照",
		plugin.HarnessSchemaV1)
}
