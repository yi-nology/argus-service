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
	model    *ModelConfig
	wc       WorkcopyPool
	log      logx.Logger
}

// ModelConfig 插件级模型注入（多模型配置）：CLI 子进程的端点/密钥/模型。
// 目前仅 OCR review 消费（映射为 OCR_LLM_* 并覆盖 --model）；不写入日志。
type ModelConfig struct {
	BaseURL  string
	APIKey   string
	Model    string
	Protocol string
}

// Option 构造选项。
type Option func(*CLIPlugin)

// WithModel 注入插件级模型配置（覆盖宿主 OPENAI_* 桥接与 cmd 显式 --model）。
func WithModel(m ModelConfig) Option {
	return func(p *CLIPlugin) { p.model = &m }
}

// New 构造 cli 插件。
func New(m plugin.AgentManifest, cmd []string, mode string, env []string,
	wc WorkcopyPool, log logx.Logger, opts ...Option) *CLIPlugin {
	if m.Timeout <= 0 {
		m.Timeout = 300 * time.Second
	}
	// Manifest 身份归一（对齐 builtin）：Kind 恒为本适配器类型，调用方漏填
	// 不让「身份不完整」的 manifest 流出（契约矩阵 TestAdapterContractMatrix）。
	m.Kind = plugin.KindCLI
	if log == nil {
		log = logx.Nop()
	}
	p := &CLIPlugin{manifest: m, Cmd: cmd, Mode: mode, Env: env, wc: wc, log: log}
	for _, o := range opts {
		if o != nil {
			o(p)
		}
	}
	return p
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
	var resultFile string
	if isOCRReviewCmd(argv) {
		if p.model != nil {
			argv = ocrModelArgs(argv, p.model)
		}
		base := reviewBaseBranch(task.PR)
		if base != "" && !hasDiffModeFlag(argv) {
			// fork 的 Pool.EnsureMergeBase 已透传 InsecureTLSOf（自签/过期证书平台
			// deepen 不再撞墙）；原 workcopyx 补丁已随修复退役。
			if merr := p.wc.EnsureMergeBase(ctx, dir, key, base, unshallowTimeout); merr != nil {
				p.log.Warn("cli.workcopy_unshallow_failed",
					"plugin", p.manifest.Name, "error", logredact.Redact(merr.Error()))
			}
			// 父侧预解析 merge-base → 传显式 SHA（2026-12-14 20 实弹：平台证书过期
			// 致 deepen 失败，OCR 内部 merge-base 必 exit1 整组失败）。父侧能解出
			// 就不让 OCR 再算、也不触网；解不出回退分支名旧行为。
			if sha, ok := resolveMergeBase(ctx, dir, "origin/"+base); ok {
				p.log.Info("cli.ocr_merge_base_resolved", "plugin", p.manifest.Name, "base", base, "merge_base", sha)
				argv = append(argv, "--from", sha, "--to", "HEAD")
			} else {
				argv = append(argv, "--from", "origin/"+base, "--to", "HEAD")
			}
		}
		// B1 指令接缝：Bot 专岗指令/仓库指引 → --background-file（围栏文体）；
		// 无专岗内容保持 --background <title> 旧行为。B2 规则专岗：engine_params
		// 白名单（effort/rules）→ --effort / --rule。临时文件执行后即清。
		argv = append(argv, ocrBackgroundArgs(argv, task)...)
		epArgs, epCleanup := ocrEngineParamArgs(argv, task)
		argv = append(argv, epArgs...)
		defer epCleanup()
		if task.Budget != nil && task.Budget.Remaining() > 0 && !hasFlag(argv, "--max-tokens-budget") {
			argv = append(argv, "--max-tokens-budget", strconv.Itoa(task.Budget.Remaining()))
		}
		// 噪声排除（上游 --exclude 最佳实践）：锁文件/依赖/产物不进评审，降本降噪。
		if !hasFlag(argv, "--exclude") {
			exclude := strings.TrimSpace(os.Getenv("OCR_EXCLUDE"))
			if exclude == "" {
				exclude = defaultOCRExclude
			}
			argv = append(argv, "--exclude", exclude)
		}
		// --output 文件化结果（上游 README 对 AI host 的推荐用法）：stdout 只留
		// 进度、失败运行惰性不触写——解析面改读文件，规避进度日志混流与
		// stdout 8MB 截断误伤；文件缺失/为空时回退 stdout（兼容旧行为）。
		if !hasOutputFlag(argv) {
			if f, ferr := os.CreateTemp(dir, ".ocr-result-*.json"); ferr == nil {
				resultFile = f.Name()
				_ = f.Close()
				_ = os.Remove(resultFile) // 惰性创建语义：交给 OCR 首次写入时落地
				argv = append(argv, "--output", resultFile)
			}
		}
		// #216 评审上下文对齐：把既有讨论/提交列表落 .argus-context.md（运行后清理）。
		defer prepareOCRContextFile(dir, task, p.log)()
	}
	if resultFile != "" {
		defer func() { _ = os.Remove(resultFile) }()
	}

	env := resolveCLIEnv(p.Env, argv)
	if p.model != nil && isOCRReviewCmd(argv) {
		env = mergeOCRModelEnv(env, p.model)
		// 可观测：记录命中插件级模型（只记模型名与端点，不记 token）。
		p.log.Info("cli.model_override", "plugin", p.manifest.Name,
			"model", strings.TrimSpace(p.model.Model), "base_url", strings.TrimSpace(p.model.BaseURL))
	}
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
	// 结果来源：优先 --output 文件（单文档、无进度混流、不受 stdout 截断影响），
	// 文件缺失/空（失败运行惰性不落地）回退 stdout 旧行为。
	readRaw := func() (string, bool) {
		if resultFile != "" {
			if b, rerr := os.ReadFile(resultFile); rerr == nil && len(b) > 0 {
				if len(b) > maxCLIStdout {
					return "", true
				}
				return string(b), false
			}
		}
		return rr.Stdout, rr.StdoutTruncated
	}
	if err != nil {
		switch {
		case errors.Is(err, execx.ErrProcessTimeout):
			return plugin.Result{}, plugin.NewExecutionError(plugin.StatusTimeout, fmt.Errorf("cli 执行超时（%s）", p.manifest.Name))
		case errors.Is(err, execx.ErrProcessCanceled) || errors.Is(err, context.Canceled):
			return plugin.Result{}, plugin.NewExecutionError(plugin.StatusCancelled, fmt.Errorf("cli 执行被取消（%s）: %w", p.manifest.Name, err))
		}
		// OCR v1.14+ 部分分组超时但其余分组已审完时，会返回 exit 1 并输出
		// status="partial" 的有效 findings（--output 文件或 stdout）：挽救保留
		// 已产出的意见与 token 记账，仅在零有效意见时按完整失败上抛。
		raw, truncated := readRaw()
		if !truncated && strings.TrimSpace(raw) != "" {
			if salvaged, tok, perr := ParseOutput(raw); perr == nil && len(salvaged) > 0 {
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
					Status:   plugin.StatusPartial,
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
	raw, truncated := readRaw()
	if truncated {
		return plugin.Result{}, fmt.Errorf("cli 输出超过采集上限被截断，拒绝解析不完整 JSON（%s）", p.manifest.Name)
	}

	findings, tokensUsed, err := ParseOutput(raw)
	if err != nil {
		return plugin.Result{}, fmt.Errorf("解析 cli JSON 输出失败: %w", err)
	}
	if task.Budget != nil && tokensUsed > 0 {
		task.Budget.Add(tokensUsed)
	}
	p.finalizeFindings(findings)
	return plugin.Result{Findings: findings, Status: plugin.StatusCompleted}, nil
}

func (p *CLIPlugin) finalizeFindings(findings []domain.Finding) {
	for i := range findings {
		findings[i].By = p.manifest.Name
		findings[i].Comment = textutil.TruncWithNote(findings[i].Comment, findingCommentMaxRunes, "截断")
	}
}
func isNilPool(wc WorkcopyPool) bool {
	if wc == nil {
		return true
	}
	v := reflect.ValueOf(wc)
	return v.Kind() == reflect.Ptr && v.IsNil()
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
