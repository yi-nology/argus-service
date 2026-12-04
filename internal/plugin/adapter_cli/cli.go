// Package adapter_cli cli 形态适配器（design §3.2）：包装外部命令行（首个实战对象是
// alibaba/open-code-review v1.14+）。子进程托管整体委托 internal/execx 的 procx 门面——
// 进程组（Setpgid）→ 超时/取消 TERM 整组 → 3s grace 后 KILL、环境白名单、stdout 限容、
// ErrProcessTimeout/ErrProcessCanceled sentinel 全部由底座提供。
// 供应链信任（§8）：cmd 只能来自 Hub plugins.yaml 白名单，仓库配置无权声明（§3.4 红线 2）。
package adapter_cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/oagentkit/guardx/logredact"
	"github.com/oagentkit/textx/textutil"
	"github.com/oagentkit/tools/workcopy"
	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/execx"
	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/workcopyx"
)

const (
	// findingCommentMaxRunes 单条 finding 文本上限（rune）。
	findingCommentMaxRunes = 2000
	// unshallowTimeout 浅克隆补全 merge-base 的独立超时预算（与 ocrshim/adapter_remote 同口径）。
	unshallowTimeout = 5 * time.Minute
)

// maxCLIStdout CLI 输出上限（8MB，与 ocrshim 对齐，防大 PR 完整 JSON 被截断；测试可收窄覆盖截断守门）。
var maxCLIStdout = 8 << 20

// WorkcopyPool CLI 插件按需的工作副本能力（*workcopy.Pool 结构性满足）。
// EnsureMergeBase 自带工作副本池凭证，解决私有仓库浅克隆下 `ocr review --from origin/<base>`
// 计算 merge-base 失败的问题。
type WorkcopyPool interface {
	Ensure(ctx context.Context, key workcopy.WorktreeKey) (string, error)
	Release(key workcopy.WorktreeKey)
	EnsureMergeBase(ctx context.Context, dir string, key workcopy.WorktreeKey, baseBranch string, timeout time.Duration, opts ...workcopy.DeepenOption) error
}

// CLIPlugin 通用 cli 插件。
type CLIPlugin struct {
	manifest plugin.AgentManifest
	Cmd      []string
	Mode     string   // full | delegate（delegate 已由 runner 前置实装：ARGUS_OCR_BIN）
	Env      []string // 额外透传的环境变量名白名单（来自 plugins.yaml env 声明）
	wc       WorkcopyPool
	log      logx.Logger
}

// New 构造 cli 插件。
func New(m plugin.AgentManifest, cmd []string, mode string, env []string,
	wc WorkcopyPool, log logx.Logger) *CLIPlugin {
	if m.Timeout <= 0 {
		m.Timeout = 300 * time.Second
	}
	if log == nil {
		log = logx.Nop()
	}
	return &CLIPlugin{manifest: m, Cmd: cmd, Mode: mode, Env: env, wc: wc, log: log}
}

func (p *CLIPlugin) Manifest() plugin.AgentManifest { return p.manifest }

// Invoke 执行链：工作副本就绪 →（OCR review 自动补齐 merge-base + 注入 range/background/预算）
// → 白名单环境 exec → 截断守门 → 解析 JSON（含 token 记账）→ Result。
func (p *CLIPlugin) Invoke(ctx context.Context, task plugin.Task) (plugin.Result, error) {
	if strings.EqualFold(p.Mode, "delegate") {
		return plugin.Result{}, fmt.Errorf("cli 插件不支持 delegate 模式（delegate 已由 runner 前置实装：ARGUS_OCR_BIN）")
	}
	if isNilPool(p.wc) {
		return plugin.Result{}, fmt.Errorf("cli 插件未接入工作副本服务")
	}
	key := plugin.PRToKey(task.PR)
	dir, err := p.wc.Ensure(ctx, key)
	if err != nil {
		return plugin.Result{}, fmt.Errorf("准备工作副本失败: %w", err)
	}
	defer p.wc.Release(key)

	argv := append([]string(nil), p.Cmd...)
	if isOCRReviewCmd(argv) {
		base := reviewBaseBranch(task.PR)
		if base != "" && !hasDiffModeFlag(argv) {
			// workcopyx：上游 Pool.EnsureMergeBase 不读 InsecureTLSOf（自签/过期
			// 证书平台 deepen 必死），走 TLS 感知补全（#OCR 适配）。
			if merr := ensureMergeBaseTLS(ctx, p.wc, dir, key, base, unshallowTimeout); merr != nil {
				p.log.Warn("cli.workcopy_unshallow_failed",
					"plugin", p.manifest.Name, "error", logredact.Redact(merr.Error()))
			}
			argv = append(argv, "--from", "origin/"+base, "--to", "HEAD")
		}
		if title := strings.TrimSpace(task.PR.Title); title != "" && !hasBackgroundFlag(argv) {
			argv = append(argv, "--background", title)
		}
		if task.Budget != nil && task.Budget.Remaining() > 0 && !hasFlag(argv, "--max-tokens-budget") {
			argv = append(argv, "--max-tokens-budget", strconv.Itoa(task.Budget.Remaining()))
		}
	}

	env := resolveCLIEnv(p.Env, argv)
	// 平台免 TLS（自签/过期证书）时子进程 git 同步豁免：OCR 内部 merge-base/
	// fetch 与父进程同判据，否则父级补全好了、子级照样撞证书墙（#OCR 适配）。
	if poolInsecureTLS(p.wc, task.PR.Platform) {
		env = append(env, "GIT_SSL_NOVERIFY=1")
	}

	rr, err := execx.ProcessRunDetailed(ctx, execx.ProcessRequest{
		Argv:      argv,
		Dir:       dir,
		Env:       env,
		Timeout:   p.manifest.Timeout,
		MaxStdout: maxCLIStdout,
	})
	if err != nil {
		switch {
		case errors.Is(err, execx.ErrProcessTimeout):
			return plugin.Result{}, fmt.Errorf("cli 执行超时（%s）", p.manifest.Name)
		case errors.Is(err, execx.ErrProcessCanceled) || errors.Is(err, context.Canceled):
			return plugin.Result{}, fmt.Errorf("cli 执行被取消（%s）: %w", p.manifest.Name, err)
		}
		// OCR v1.14+ 部分分组超时但其余分组已审完时，会返回 exit 1 并在 stdout 输出
		// status="partial" 的有效 findings：挽救保留已产出的意见与 token 记账，
		// 仅在零有效意见时按完整失败上抛。
		if !rr.StdoutTruncated && strings.TrimSpace(rr.Stdout) != "" {
			if salvaged, tok, perr := ParseOutput(rr.Stdout); perr == nil && len(salvaged) > 0 {
				if task.Budget != nil && tok > 0 {
					task.Budget.Add(tok)
				}
				p.finalizeFindings(salvaged)
				p.log.Warn("cli.partial_result_salvaged",
					"plugin", p.manifest.Name, "findings", len(salvaged), "tokens", tok,
					"error", logredact.Redact(err.Error()))
				return plugin.Result{
					Findings: salvaged,
					Notes:    "部分文件审查未完成，已保留已完成分组的审查意见",
				}, nil
			}
		}
		// 报告面降噪（43 实弹 2026-12-03）：procx 错误串自身内嵌整段 stderr 尾巴
		//（OCR 的 JSON 进度可达数 KB），直接 %w 会把它双份带进报告「插件降级说明」。
		// RunResult 已带结构化 ExitCode/Stderr——拼紧凑错误：退出码 + stderr 里
		// 最后一条有意义行（优先 Error: 前缀行）。
		if line := lastMeaningfulLine(rr.Stderr); line != "" {
			return plugin.Result{}, fmt.Errorf("cli 执行失败（exit %d）: %s", rr.ExitCode, logredact.Redact(line))
		}
		return plugin.Result{}, fmt.Errorf("cli 执行失败（exit %d）", rr.ExitCode)
	}
	if rr.StdoutTruncated {
		return plugin.Result{}, fmt.Errorf("cli 输出超过采集上限被截断，拒绝解析不完整 JSON（%s）", p.manifest.Name)
	}

	findings, tokensUsed, err := ParseOutput(rr.Stdout)
	if err != nil {
		return plugin.Result{}, fmt.Errorf("解析 cli JSON 输出失败: %w", err)
	}
	if task.Budget != nil && tokensUsed > 0 {
		task.Budget.Add(tokensUsed)
	}
	p.finalizeFindings(findings)
	return plugin.Result{Findings: findings}, nil
}

func (p *CLIPlugin) finalizeFindings(findings []domain.Finding) {
	for i := range findings {
		findings[i].By = p.manifest.Name
		findings[i].Comment = textutil.TruncNote(findings[i].Comment, findingCommentMaxRunes, "截断")
	}
}

// isOCRReviewCmd 判定是否为 open-code-review 的 review 子命令调用。
func isOCRReviewCmd(argv []string) bool {
	if len(argv) < 2 {
		return false
	}
	base := strings.ToLower(filepath.Base(argv[0]))
	if base != "ocr" && base != "opencodereview" && base != "open-code-review" &&
		!strings.HasPrefix(base, "opencodereview-") {
		return false
	}
	for _, a := range argv[1:] {
		if a == "review" || a == "r" {
			return true
		}
		if !strings.HasPrefix(a, "-") {
			return false
		}
	}
	return false
}

// resolveCLIEnv 严格遵守 §8 白名单纪律构建子进程透传环境：
//   - 保留 plugins.yaml 声明的全部白名单条目；
//   - 针对 OCR review：确保 HOME 透传（以便读取 ~/.opencodereview/config.json）；
//   - 若白名单显式授权了 OCR_LLM_URL/OCR_LLM_TOKEN/OCR_LLM_MODEL 且 cmd 未显式指定 --provider，
//     在宿主未单独设置 OCR_LLM_* 时自动回落桥接 Argus 自身的 OPENAI_BASE_URL/OPENAI_API_KEY/OPENAI_MODEL，
//     并在未显式设置 OCR_LLM_PROTOCOL/OCR_USE_ANTHROPIC 时自动注入 OCR_LLM_PROTOCOL=openai
//     （避免 OCR v1.14+ 缺省走 Anthropic 协议把 OpenAI 兼容网关打 404）。
func resolveCLIEnv(allow []string, argv []string) []string {
	out := make([]string, 0, len(allow)+4)
	seen := make(map[string]bool, len(allow)+4)
	addEntry := func(entry string) {
		k := entry
		if i := strings.IndexByte(entry, '='); i >= 0 {
			k = entry[:i]
		}
		if k == "" || seen[k] {
			return
		}
		seen[k] = true
		out = append(out, entry)
	}

	ocrReview := isOCRReviewCmd(argv)
	hasProviderFlag := hasFlag(argv, "--provider")
	bridgedAny := false

	openaiFallbacks := map[string]string{
		"OCR_LLM_URL":   "OPENAI_BASE_URL",
		"OCR_LLM_TOKEN": "OPENAI_API_KEY",
		"OCR_LLM_MODEL": "OPENAI_MODEL",
	}

	for _, name := range allow {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		if strings.ContainsRune(name, '=') {
			addEntry(name)
			continue
		}
		if ocrReview && !hasProviderFlag {
			if fbKey, ok := openaiFallbacks[name]; ok {
				// 桥接目标（OCR_LLM_URL/TOKEN/MODEL）：宿主未设时从 OPENAI_* 桥；
				// 桥不出也不注入裸名（空值条目只会误导 OCR 的配置判定）。
				if strings.TrimSpace(os.Getenv(name)) == "" {
					if v := strings.TrimSpace(os.Getenv(fbKey)); v != "" {
						addEntry(name + "=" + v)
						bridgedAny = true
					}
				}
				continue
			}
			// 协议桥接（#OCR 适配修复）：白名单声明 OCR_LLM_PROTOCOL 但宿主未设时
			// 直接注入 openai——此前裸名 pass-through 先把 seen 占掉，尾部补协议
			// 永不触发，OCR v1.14+ 缺省 Anthropic 协议打 OpenAI 兼容网关必
			// "check your LLM configuration"。
			if name == "OCR_LLM_PROTOCOL" && strings.TrimSpace(os.Getenv("OCR_LLM_PROTOCOL")) == "" &&
				strings.TrimSpace(os.Getenv("OCR_USE_ANTHROPIC")) == "" {
				addEntry("OCR_LLM_PROTOCOL=openai")
				continue
			}
		}
		addEntry(name)
	}

	if ocrReview {
		addEntry("HOME")
		if bridgedAny &&
			strings.TrimSpace(os.Getenv("OCR_LLM_PROTOCOL")) == "" &&
			strings.TrimSpace(os.Getenv("OCR_USE_ANTHROPIC")) == "" &&
			!seen["OCR_LLM_PROTOCOL"] {
			addEntry("OCR_LLM_PROTOCOL=openai")
		}
	}
	return out
}

func reviewBaseBranch(pr plugin.PRContext) string {
	if b := strings.TrimSpace(pr.BaseBranch); b != "" {
		return b
	}
	return strings.TrimSpace(pr.DefaultBranch)
}

func hasDiffModeFlag(argv []string) bool {
	return hasFlag(argv, "--from") || hasFlag(argv, "--to") || hasFlag(argv, "--commit") || hasFlag(argv, "-c")
}

func hasBackgroundFlag(argv []string) bool {
	return hasFlag(argv, "--background") || hasFlag(argv, "-b") || hasFlag(argv, "--background-file") || hasFlag(argv, "-B")
}

func hasFlag(argv []string, flag string) bool {
	prefix := flag + "="
	for _, a := range argv[1:] {
		if a == flag || strings.HasPrefix(a, prefix) {
			return true
		}
	}
	return false
}

func isNilPool(wc WorkcopyPool) bool {
	if wc == nil {
		return true
	}
	v := reflect.ValueOf(wc)
	return v.Kind() == reflect.Ptr && v.IsNil()
}

// ensureMergeBaseTLS TLS 感知的 merge-base 补全（#OCR 适配）：真池走 workcopyx
// （凭证注入 + InsecureTLSOf 透传），测试替身（非 *workcopy.Pool）回缝接口原路。
func ensureMergeBaseTLS(ctx context.Context, wc WorkcopyPool, dir string,
	key workcopy.WorktreeKey, baseBranch string, timeout time.Duration) error {
	if pool, ok := wc.(*workcopy.Pool); ok {
		return workcopyx.EnsureMergeBase(ctx, pool, dir, key, baseBranch, timeout)
	}
	return wc.EnsureMergeBase(ctx, dir, key, baseBranch, timeout)
}

// poolInsecureTLS 平台是否免 TLS 校验（池的 InsecureTLSOf；缝接口/无池 = false）。
func poolInsecureTLS(wc WorkcopyPool, platform string) bool {
	if pool, ok := wc.(*workcopy.Pool); ok {
		return pool.InsecureTLSOf != nil && pool.InsecureTLSOf(platform)
	}
	return false
}

func tailString(s string, maxRunes int) string {
	rs := []rune(s)
	if len(rs) <= maxRunes {
		return s
	}
	return "…" + string(rs[len(rs)-maxRunes:])
}

// lastMeaningfulLine 从 stderr 取一条可读的诊断行：优先最后一条 Error: 前缀行
// （OCR/CLI 的收口错误行），否则最后一条非空非纯符号行。报告降级说明只留这一行。
func lastMeaningfulLine(s string) string {
	lines := strings.Split(s, "\n")
	var fallback string
	for i := len(lines) - 1; i >= 0; i-- {
		l := strings.TrimSpace(lines[i])
		if l == "" {
			continue
		}
		if isPunctOnly(l) && fallback == "" {
			continue
		}
		if fallback == "" {
			fallback = l
		}
		if strings.HasPrefix(l, "Error:") || strings.HasPrefix(l, "error:") {
			return tailString(l, 200)
		}
	}
	return tailString(fallback, 200)
}

// isPunctOnly 纯符号行（JSON 尾随的 "}" / "}," 等）不可读，跳过。
func isPunctOnly(s string) bool {
	for _, r := range s {
		switch r {
		case '{', '}', '[', ']', ',', '"', ' ', '\t', ':':
		default:
			return false
		}
	}
	return true
}
