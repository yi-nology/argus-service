package adapter_cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/oagentkit/llm"
	"github.com/oagentkit/tools/workcopy"
	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/plugin"
)

// fakePool 捕获 Ensure/EnsureMergeBase/Release 调用，验证 OCR review 路径行为。
type fakePool struct {
	dir          string
	ensureErr    error
	mergeBaseErr error
	mergeBaseGot []string
	released     int
}

func (f *fakePool) Ensure(_ context.Context, _ workcopy.WorktreeKey) (string, error) {
	if f.ensureErr != nil {
		return "", f.ensureErr
	}
	return f.dir, nil
}
func (f *fakePool) Release(_ workcopy.WorktreeKey) { f.released++ }
func (f *fakePool) EnsureMergeBase(_ context.Context, _ string, _ workcopy.WorktreeKey, baseBranch string, _ time.Duration, _ ...workcopy.DeepenOption) error {
	f.mergeBaseGot = append(f.mergeBaseGot, baseBranch)
	return f.mergeBaseErr
}

// TestParseOutput_OCRv114Schema 验证 open-code-review v1.14.8 jsonOutput 解析：
// content / start_line / end_line / severity / suggestion_code / summary.total_tokens。
func TestParseOutput_OCRv114Schema(t *testing.T) {
	raw := `{
		"status": "success",
		"summary": {"files_reviewed": 3, "comments": 2, "total_tokens": 12345, "input_tokens": 10000, "output_tokens": 2345},
		"comments": [
			{"path": "pkg/auth.go", "content": "存在 SQL 注入风险", "start_line": 42, "end_line": 45, "severity": "critical", "suggestion_code": "db.Where(\"id = ?\", id)", "category": "security"},
			{"path": "pkg/util.go", "content": "错误未检查", "start_line": 0, "end_line": 19, "severity": "medium"}
		]
	}`
	fs, tokens, err := ParseOutput(raw)
	if err != nil {
		t.Fatalf("ParseOutput: %v", err)
	}
	if tokens != 12345 {
		t.Fatalf("tokens = %d, want 12345", tokens)
	}
	if len(fs) != 2 {
		t.Fatalf("len(findings) = %d, want 2", len(fs))
	}
	if fs[0].File != "pkg/auth.go" || fs[0].Line != 42 || fs[0].Comment != "存在 SQL 注入风险" || fs[0].SuggestedFix != `db.Where("id = ?", id)` {
		t.Fatalf("finding[0] 失真: %+v", fs[0])
	}
	if fs[1].File != "pkg/util.go" || fs[1].Line != 19 || fs[1].Severity != plugin.SeverityMedium {
		t.Fatalf("finding[1] 失真（end_line 回落）: %+v", fs[1])
	}
}

// TestParseOutput_NullCommentsAndFailureGuards 校验 null 空数组合法、failed 与 subtask_error 拒绝静默吞。
func TestParseOutput_NullCommentsAndFailureGuards(t *testing.T) {
	fs, tok, err := ParseOutput(`{"status":"success","comments":null,"summary":{"input_tokens":100,"output_tokens":50}}`)
	if err != nil || len(fs) != 0 || tok != 150 {
		t.Fatalf("comments:null 应合法零意见且合计 tokens=150: fs=%+v tok=%d err=%v", fs, tok, err)
	}
	if _, _, err := ParseOutput(`{"status":"failed","message":"provider 401","comments":[]}`); err == nil || !strings.Contains(err.Error(), "provider 401") {
		t.Fatalf("status=failed 必须报错: %v", err)
	}
	if _, _, err := ParseOutput(`{"status":"completed_with_errors","comments":[],"warnings":[{"type":"subtask_error","message":"timeout"}]}`); err == nil || !strings.Contains(err.Error(), "timeout") {
		t.Fatalf("零意见伴 subtask_error 必须报错: %v", err)
	}
}

// TestInvoke_OCRReviewAutoArgsEnvBridgeAndBudget 验证 OCR v1.14.8 端到端对接：
// 1) 自动 EnsureMergeBase；2) 自动注入 --from origin/<base> --to HEAD / --background / --max-tokens-budget；
// 3) 白名单授权 OCR_LLM_* 且宿主未设时自动从 OPENAI_* 桥接并补 OCR_LLM_PROTOCOL=openai；
// 4) summary.total_tokens 记入 task.Budget。
func TestInvoke_OCRReviewAutoArgsEnvBridgeAndBudget(t *testing.T) {
	t.Setenv("OCR_LLM_URL", "")
	t.Setenv("OCR_LLM_TOKEN", "")
	t.Setenv("OCR_LLM_MODEL", "")
	t.Setenv("OCR_LLM_PROTOCOL", "")
	t.Setenv("OCR_USE_ANTHROPIC", "")
	t.Setenv("OPENAI_BASE_URL", "http://llm.internal/v1")
	t.Setenv("OPENAI_API_KEY", "sk-bridge-test")
	t.Setenv("OPENAI_MODEL", "qwen3.8-flash-2")
	t.Setenv("ARGUS_GITLAB_TOKEN", "glpat-must-not-leak")

	dir := t.TempDir()
	probePath := filepath.Join(dir, "probe.txt")
	ocrBin := filepath.Join(dir, "ocr")
	script := `#!/bin/sh
printf 'ARGS=%s\nURL=%s\nTOK=%s\nMOD=%s\nPROTO=%s\nLEAK=%s\n' "$*" "$OCR_LLM_URL" "$OCR_LLM_TOKEN" "$OCR_LLM_MODEL" "$OCR_LLM_PROTOCOL" "$ARGUS_GITLAB_TOKEN" > "` + probePath + `"
OUT=""
prev=""
for a in "$@"; do
  [ "$prev" = "--output" ] && OUT="$a"
  prev="$a"
done
JSON='{"status":"success","summary":{"total_tokens":4321},"comments":[{"path":"a.go","start_line":10,"severity":"high","content":"发现并发写 map","suggestion_code":"use sync.Mutex"}]}'
if [ -n "$OUT" ]; then printf '%s' "$JSON" > "$OUT"; else printf '%s' "$JSON"; fi
`
	if err := os.WriteFile(ocrBin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	fp := &fakePool{dir: dir}
	p := New(
		plugin.AgentManifest{Name: "ocr", Timeout: 30 * time.Second},
		[]string{ocrBin, "review", "--format", "json", "--audience", "agent"},
		"full",
		[]string{"OCR_LLM_URL", "OCR_LLM_TOKEN", "OCR_LLM_MODEL"},
		fp, logx.Nop(),
	)

	budget := llm.NewBudget(50000)
	task := plugin.Task{
		PR: plugin.PRContext{
			Platform: "gitlab", Owner: "obs", Repo: "app", Number: "7",
			BaseBranch: "develop", DefaultBranch: "main", HeadSHA: "abc", Title: "支持动态限流",
		},
		Budget: budget,
	}

	res, err := p.Invoke(context.Background(), task)
	if err != nil {
		t.Fatalf("Invoke: %v", err)
	}
	if len(fp.mergeBaseGot) != 1 || fp.mergeBaseGot[0] != "develop" || fp.released != 1 {
		t.Fatalf("EnsureMergeBase/Release 行为不符: mergeBase=%v released=%d", fp.mergeBaseGot, fp.released)
	}
	if len(res.Findings) != 1 || res.Findings[0].File != "a.go" || res.Findings[0].Line != 10 || res.Findings[0].By != "ocr" {
		t.Fatalf("Findings 失真: %+v", res.Findings)
	}
	if budget.Used() != 4321 {
		t.Fatalf("Budget.Used = %d, want 4321", budget.Used())
	}

	probeBytes, err := os.ReadFile(probePath)
	if err != nil {
		t.Fatal(err)
	}
	probe := string(probeBytes)
	for _, want := range []string{
		"--from origin/develop --to HEAD",
		"--background 支持动态限流",
		"--max-tokens-budget 50000",
		"--exclude **/node_modules/**",
		"--output ",
		"URL=http://llm.internal/v1",
		"TOK=sk-bridge-test",
		"MOD=qwen3.8-flash-2",
		"PROTO=openai",
		"LEAK=\n",
	} {
		if !strings.Contains(probe, want) {
			t.Fatalf("probe 缺少 %q；实际:\n%s", want, probe)
		}
	}
}

// TestResolveCLIEnv_HonorsExplicitProviderAndOCREnv 验证显式 --provider 或已有 OCR_LLM_* 时不覆盖。
func TestResolveCLIEnv_HonorsExplicitProviderAndOCREnv(t *testing.T) {
	t.Setenv("OPENAI_BASE_URL", "http://openai.example/v1")
	t.Setenv("OPENAI_API_KEY", "sk-openai")
	t.Setenv("OPENAI_MODEL", "gpt-4o")
	t.Setenv("OCR_LLM_URL", "http://custom-ocr.example/v1")

	// 有 --provider 时不做 OPENAI 桥接，避免覆盖 config.json provider 选择
	envWithProvider := resolveCLIEnv(
		[]string{"OCR_LLM_URL", "OCR_LLM_TOKEN", "OCR_LLM_MODEL"},
		[]string{"/opt/argus/bin/ocr", "review", "--provider", "bailian"},
	)
	joined := strings.Join(envWithProvider, "\n")
	if strings.Contains(joined, "sk-openai") || strings.Contains(joined, "OCR_LLM_PROTOCOL=openai") {
		t.Fatalf("显式 --provider 时不应注入 OPENAI 桥接: %v", envWithProvider)
	}
	if !strings.Contains(joined, "HOME") {
		t.Fatalf("OCR review 应透传 HOME 以读取 ~/.opencodereview: %v", envWithProvider)
	}
}

// TestInvoke_TypedNilWorkcopyPool 验证传入 typed-nil *workcopy.Pool 不 panic。
func TestInvoke_TypedNilWorkcopyPool(t *testing.T) {
	var nilPool *workcopy.Pool
	p := New(plugin.AgentManifest{Name: "ocr"}, []string{"true"}, "full", nil, nilPool, nil)
	if _, err := p.Invoke(context.Background(), cliTask()); err == nil || !strings.Contains(err.Error(), "工作副本") {
		t.Fatalf("typed-nil workcopy pool 应明确报错: %v", err)
	}
}

// TestInvoke_ErrorCancelTruncateAndUnshallowWarn 覆盖 Ensure 失败、unshallow 降级 Warn、
// context 取消、无 stderr 失败与 stdout 截断守门。
func TestInvoke_ErrorCancelTruncateAndUnshallowWarn(t *testing.T) {
	// 1. Ensure 失败
	fpErr := &fakePool{ensureErr: os.ErrNotExist}
	pErr := New(plugin.AgentManifest{Name: "ocr"}, []string{"true"}, "full", nil, fpErr, logx.Nop())
	if _, err := pErr.Invoke(context.Background(), cliTask()); err == nil || !strings.Contains(err.Error(), "准备工作副本失败") {
		t.Fatalf("Ensure 失败应上抛: %v", err)
	}

	dir := t.TempDir()
	ocrBin := filepath.Join(dir, "ocr")
	if err := os.WriteFile(ocrBin, []byte("#!/bin/sh\nprintf '{\"status\":\"success\",\"comments\":[]}'\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	// 2. EnsureMergeBase 失败只告警不阻断（使用 DefaultBranch 回落）
	fpWarn := &fakePool{dir: dir, mergeBaseErr: os.ErrPermission}
	pWarn := New(plugin.AgentManifest{Name: "ocr"}, []string{ocrBin, "review"}, "full", nil, fpWarn, logx.Nop())
	if res, err := pWarn.Invoke(context.Background(), cliTask()); err != nil || len(res.Findings) != 0 {
		t.Fatalf("EnsureMergeBase 失败不应硬阻断: res=%+v err=%v", res, err)
	}
	if len(fpWarn.mergeBaseGot) != 1 || fpWarn.mergeBaseGot[0] != "main" {
		t.Fatalf("应回落 DefaultBranch=main: %v", fpWarn.mergeBaseGot)
	}

	// 3. Context 取消
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	slow := writeScript(t, "sleep 5")
	pCancel := New(plugin.AgentManifest{Name: "ocr"}, []string{slow}, "full", nil, &fakePool{dir: dir}, logx.Nop())
	if _, err := pCancel.Invoke(ctx, cliTask()); err == nil || !strings.Contains(err.Error(), "取消") {
		t.Fatalf("已取消 ctx 应报执行被取消: %v", err)
	}

	// 4. 非零退出且 stderr 为空
	silentFail := writeScript(t, "exit 2")
	pSilent := New(plugin.AgentManifest{Name: "ocr"}, []string{silentFail}, "full", nil, &fakePool{dir: dir}, logx.Nop())
	if _, err := pSilent.Invoke(context.Background(), cliTask()); err == nil || !strings.Contains(err.Error(), "cli 执行失败") || strings.Contains(err.Error(), "stderr:") {
		t.Fatalf("空 stderr 失败应只报执行失败: %v", err)
	}

	// 5. Stdout 截断守门拒绝半截 JSON
	oldCap := maxCLIStdout
	maxCLIStdout = 32
	t.Cleanup(func() { maxCLIStdout = oldCap })
	bigOut := writeScript(t, `printf '{"comments":[{"path":"a.go","content":"very long output exceeding 32 bytes cap"}]}'`)
	pBig := New(plugin.AgentManifest{Name: "ocr"}, []string{bigOut}, "full", nil, &fakePool{dir: dir}, logx.Nop())
	if _, err := pBig.Invoke(context.Background(), cliTask()); err == nil || !strings.Contains(err.Error(), "截断") {
		t.Fatalf("超限截断应被守门拒绝: %v", err)
	}
}

// TestHelpersAndParseEdgeCases 覆盖命令/环境/截断/JSON 解析边缘分支。
func TestHelpersAndParseEdgeCases(t *testing.T) {
	if isOCRReviewCmd([]string{"/opt/argus/bin/ocr"}) {
		t.Fatal("缺少子命令不应判为 OCR review")
	}
	if !isOCRReviewCmd([]string{"/opt/argus/bin/opencodereview-linux-arm64", "--verbose", "r"}) {
		t.Fatal("带前置 flag 与别名 r 应识别为 OCR review")
	}
	if isOCRReviewCmd([]string{"/opt/argus/bin/ocr", "delegate", "preview"}) {
		t.Fatal("delegate 子命令不应判为 OCR review")
	}
	if got := tailString("abcdef", 4); got != "…cdef" {
		t.Fatalf("tailString = %q, want …cdef", got)
	}
	env := resolveCLIEnv([]string{"", "FOO=bar", "FOO=dup", "OCR_LANGUAGE"}, []string{"/usr/bin/other", "run"})
	if len(env) != 2 || env[0] != "FOO=bar" || env[1] != "OCR_LANGUAGE" {
		t.Fatalf("resolveCLIEnv 非 OCR 路径去重/字面注入不符: %v", env)
	}

	// 缺 message 的 failed（含无 comments 键形态）与无 message 的 subtask_error
	if _, _, err := ParseOutput(`{"status":"failed"}`); err == nil || !strings.Contains(err.Error(), "failed") {
		t.Fatalf("无 comments 键的 failed 应报错: %v", err)
	}
	if _, _, err := ParseOutput(`{"status":"completed_with_errors","data":{"comments":null},"warnings":["raw-str",{"type":"subtask_error"}]}`); err == nil || !strings.Contains(err.Error(), "零有效结果") {
		t.Fatalf("无 message 的 subtask_error 应兜底报错: %v", err)
	}
	if fs, _, err := ParseOutput(`{"data":{"comments":null}}`); err != nil || len(fs) != 0 {
		t.Fatalf("data.comments:null 应合法零意见: fs=%+v err=%v", fs, err)
	}
	if firstInt(map[string]any{"a": int(7), "b": int64(9)}, "a") != 7 || firstInt(map[string]any{"b": int64(9)}, "b") != 9 {
		t.Fatal("firstInt int/int64 分支失败")
	}
	if firstString(map[string]any{"a": "   ", "b": 42.0}, "a", "b") != "42" {
		t.Fatal("firstString 空白跳过与浮点转换失败")
	}
}

// TestParseOutput_ConcatenatedPartialAndFailedJSON 回归 43 生产 OCR v1.14.8 实弹发现：
// 部分分组超时时上游向 stdout 连续输出 partial JSON（含有效 findings）与 failed JSON。
func TestParseOutput_ConcatenatedPartialAndFailedJSON(t *testing.T) {
	raw := `{"status":"partial","summary":{"total_tokens":1732394},"comments":[{"path":"env.example.yaml","start_line":203,"severity":"low","content":"硬编码 jwt_secret 风险"}]}` + "\n" +
		`{"status":"failed","summary":{"total_tokens":1732394},"comments":null}`
	fs, tok, err := ParseOutput(raw)
	if err != nil {
		t.Fatalf("拼接 partial+failed JSON 应成功解出有效 findings: %v", err)
	}
	if len(fs) != 1 || fs[0].File != "env.example.yaml" || fs[0].Line != 203 || tok != 1732394 {
		t.Fatalf("解析结果失真: fs=%+v tok=%d", fs, tok)
	}
	// 两段均无有效 findings 时仍按 failed 报错
	rawOnlyFailed := `{"status":"partial","comments":[]}` + "\n" + `{"status":"failed","message":"all timed out","comments":null}`
	if _, _, err := ParseOutput(rawOnlyFailed); err == nil {
		t.Fatal("无有效 findings 的拼接 JSON 应继续报错")
	}
}

// TestInvoke_SalvagesPartialFindingsOnNonZeroExit 验证 OCR partial 退出（exit 1）时
// 保留已审出的 findings 与 token 记账并记录 Notes；零有效 findings 时仍报错。
func TestInvoke_SalvagesPartialFindingsOnNonZeroExit(t *testing.T) {
	dir := t.TempDir()
	ocrBin := filepath.Join(dir, "ocr")
	script := `#!/bin/sh
printf '{"status":"partial","summary":{"total_tokens":9876},"comments":[{"path":"kit/pvc.sh","start_line":153,"severity":"medium","content":"缺少 proof.uid 非空校验"}]}\n{"status":"failed","comments":null}\n'
echo "Error: review incomplete: 4 of 12 selected item(s) failed" >&2
exit 1
`
	if err := os.WriteFile(ocrBin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	budget := llm.NewBudget(50000)
	p := New(plugin.AgentManifest{Name: "ocr", Timeout: 10 * time.Second},
		[]string{ocrBin, "review"}, "full", nil, &fakePool{dir: dir}, logx.Nop())
	task := cliTask()
	task.Budget = budget
	res, err := p.Invoke(context.Background(), task)
	if err != nil {
		t.Fatalf("partial 含有效 findings 应挽救保留而非报错: %v", err)
	}
	if len(res.Findings) != 1 || res.Findings[0].By != "ocr" || budget.Used() != 9876 || res.Notes == "" {
		t.Fatalf("挽救结果不符: res=%+v budget=%d", res, budget.Used())
	}
}

// TestInvoke_CompactFailureError 43 实弹回归（2026-12-03）：OCR 整体失败时
// procx 的 *execx.Error 内嵌整段 stderr（JSON 进度尾随），报告降级说明只应保留
// 退出码 + 最后一条 Error: 行，不得把原始 JSON 拖进报告面。
func TestInvoke_CompactFailureError(t *testing.T) {
	dir := t.TempDir()
	ocrBin := filepath.Join(dir, "ocr")
	script := `#!/bin/sh
printf '{"tool_calls":{"by_tool":{"code_search":9}}}\n[ocr] Session: abc (retry with: --resume abc)\nError: review failed: 1 of 1 selected item(s) failed\n' >&2
exit 1
`
	if err := os.WriteFile(ocrBin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	p := New(plugin.AgentManifest{Name: "ocr", Timeout: 10 * time.Second},
		[]string{ocrBin, "review"}, "full", nil, &fakePool{dir: dir}, logx.Nop())
	_, err := p.Invoke(context.Background(), cliTask())
	if err == nil {
		t.Fatal("非零退出应报错")
	}
	msg := err.Error()
	if !strings.Contains(msg, "cli 执行失败（exit 1）") {
		t.Fatalf("缺紧凑退出码错误: %q", msg)
	}
	if !strings.Contains(msg, "review failed") {
		t.Fatalf("应保留最后一条 Error: 行: %q", msg)
	}
	if strings.Contains(msg, "code_search") || strings.Contains(msg, "tool_calls") {
		t.Fatalf("原始 JSON 尾随不得进错误串: %q", msg)
	}
}

// TestResolveCLIEnv_WhitelistDeclaresProtocolStillBridges #OCR 适配防回归：
// 白名单里显式声明 OCR_LLM_PROTOCOL（部署 example 的形态）时，裸名 pass-through
// 此前把 seen 占掉、尾部补协议永不触发——OCR 走默认 Anthropic 协议打 OpenAI
// 兼容网关必败（"check your LLM configuration"）。协议必须注入 =openai。
func TestResolveCLIEnv_WhitelistDeclaresProtocolStillBridges(t *testing.T) {
	t.Setenv("OCR_LLM_URL", "")
	t.Setenv("OCR_LLM_TOKEN", "")
	t.Setenv("OCR_LLM_MODEL", "")
	t.Setenv("OCR_LLM_PROTOCOL", "")
	t.Setenv("OCR_USE_ANTHROPIC", "")
	t.Setenv("OPENAI_BASE_URL", "http://llm.internal/v1")
	t.Setenv("OPENAI_API_KEY", "sk-bridge")
	t.Setenv("OPENAI_MODEL", "m1")

	env := resolveCLIEnv(
		[]string{"HOME", "OCR_HOME", "OCR_LLM_URL", "OCR_LLM_TOKEN", "OCR_LLM_MODEL",
			"OCR_LLM_PROTOCOL", "OCR_LLM_TIMEOUT", "OCR_LANGUAGE"},
		[]string{"/opt/argus/bin/ocr", "review", "--format", "json"},
	)
	joined := strings.Join(env, "\n")
	if !strings.Contains(joined, "OCR_LLM_PROTOCOL=openai") {
		t.Fatalf("白名单含 OCR_LLM_PROTOCOL 也必须注入协议桥接: %v", env)
	}
	for _, e := range env {
		if e == "OCR_LLM_PROTOCOL" || e == "OCR_LLM_URL" || e == "OCR_LLM_TOKEN" || e == "OCR_LLM_MODEL" {
			t.Fatalf("未配置的桥接目标不得注入裸名空值条目: %v", env)
		}
	}
}
