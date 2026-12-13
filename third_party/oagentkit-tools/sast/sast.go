// Package sast 确定性 SAST 前置扫描（收编自 argus internal/sastscan，v0.10.39，
// 对标 CodeRabbit 的 Semgrep/Snyk 集成）：在工作副本上执行 gitleaks / semgrep，
// 产出归一为结构化 Finding——全程零 LLM，作为独立信号注入嵌入方的合并/裁决层。
//
// 安全纪律（供应链）：二进制路径只来自部署方信任源（服务级配置），仓库级配置
// 不可启用/替换；gitleaks 全程 --redact 且 Secret/Commit 字段绝不进 Finding
// （密钥原文不进任何下游分发面）；子进程环境走白名单（EnvAllow，叠加在
// procx 基础集之上），不继承宿主密钥。
package sast

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/oagentkit/guardx/logredact"
	"github.com/oagentkit/textx/reportutil"
	"github.com/oagentkit/textx/textutil"
	"github.com/oekit/concurrency/async"
	"github.com/oekit/logx"
	pkgprocx "github.com/oekit/pkg/procx"
)

// Config SAST 工具配置（bin 路径来自部署方信任源；全空 = 功能关闭）。
type Config struct {
	GitleaksBin   string        // gitleaks 绝对路径
	SemgrepBin    string        // semgrep 绝对路径
	SemgrepConfig string        // semgrep --config 值（路径/registry 名）
	Timeout       time.Duration // 单工具超时（0 = 120s）
	EnvAllow      []string      // 子进程环境白名单（按名透传当前进程变量；nil = 仅 procx 基础集）
}

// Enabled 任一工具 bin 已配置即启用。
func (c Config) Enabled() bool { return c.GitleaksBin != "" || c.SemgrepBin != "" }

// TimeoutResolved 生效超时。
func (c Config) TimeoutResolved() time.Duration {
	if c.Timeout > 0 {
		return c.Timeout
	}
	return 120 * time.Second
}

// Logger 最小日志口（logx.Logger 满足）。Scan 对 nil 安全：nil = 静默
// （tools#61，走 logx.Nop 兜底）。
type Logger interface {
	Info(msg string, kv ...any)
	Warn(msg string, kv ...any)
}

// Finding SAST 单条产出（与嵌入方 finding 契约解耦，嵌入方自行映射）。
// Severity 为 reportutil 词表（high/medium/low）。
type Finding struct {
	Tool     string // gitleaks | semgrep
	File     string
	Line     int
	RuleID   string // gitleaks 规则 ID / semgrep check_id
	Severity string
	Comment  string // 人读评语（已含工具名前缀）
}

// ToolResult 单工具扫描结果（失败置 Err 不中断其它工具）。
type ToolResult struct {
	Tool     string
	Findings []Finding
	Notes    string // 截断等非致命告警
	Err      error
}

// maxFindingsPerTool 单工具 findings 封顶（防全仓扫描刷爆合并层）。
const maxFindingsPerTool = 50

// Scan 执行全部已配置工具，每工具产出一个 ToolResult。dir 为工作副本根；
// baseRef 非空时 gitleaks 按 origin/<base>..HEAD 提交范围扫描（工作副本已
// deepen 到 merge-base），为空退化为全仓 --no-git 扫描。paths 为本次审查实际
// 覆盖的变更文件清单（diff 聚焦——全仓扫描在大仓上既慢又淹没信噪比；nil/空 =
// 全仓）。未配置 config 的 semgrep 不产结果（不算覆盖缺口，只告警）。
// log nil 安全（tools#61；nil-safe logger 约定：可选形象的 logger 传 nil 走
// logx.Nop 静默兜底，workcopy.NewPool 同款，tools#103 修正了此前指向不存在的
// Pool.logger() 的注释）——Config「全空 = 功能关闭」导向最小装配，传 nil 不得 panic。
func Scan(ctx context.Context, cfg Config, dir, baseRef string, paths []string, log Logger) []ToolResult {
	if log == nil {
		log = logx.Nop()
	}
	if !cfg.Enabled() {
		return nil
	}
	timeout := cfg.TimeoutResolved()
	// 两工具并行（第九轮审计速赢：互不依赖、状态零共享，墙钟 max 而非 sum
	// ——串行最坏 2×Timeout）；结果按固定序重组（gitleaks 在前）保确定性
	var wg sync.WaitGroup
	var gRes, sRes ToolResult
	var gRan, sRan bool
	if cfg.GitleaksBin != "" {
		gRan = true
		wg.Add(1)
		async.GoSafeLabeled("sast.gitleaks", func() {
			defer wg.Done()
			gRes = scanTool("gitleaks", func() ToolResult {
				return runGitleaks(ctx, cfg, dir, baseRef, timeout, log)
			})
		})
	}
	if cfg.SemgrepBin != "" {
		if strings.TrimSpace(cfg.SemgrepConfig) == "" {
			log.Warn("sast.semgrep_no_config",
				"hint", "semgrep bin 已配但 config 为空，semgrep 跳过")
		} else {
			sRan = true
			wg.Add(1)
			async.GoSafeLabeled("sast.semgrep", func() {
				defer wg.Done()
				sRes = scanTool("semgrep", func() ToolResult {
					return runSemgrep(ctx, cfg, dir, paths, timeout, log)
				})
			})
		}
	}
	wg.Wait()
	var out []ToolResult
	if gRan {
		out = append(out, gRes)
	}
	if sRan {
		out = append(out, sRes)
	}
	return out
}

// scanTool 跑一个扫描工具并把 panic 收编为该工具结果的 Err（tools#234）。
//
// 并行面此前只用 async.GoSafe 兜底：panic 被全局兜底 recover 掉，赋值不发生，
// 收口处把**零值** ToolResult（Tool 空串、Err nil、Findings nil）当正常产出
// 追加——消费方（合并/裁决层）无法区分「工具跑完且干净」与「工具崩了」，
// 安全信号面静默丢失，方向与本包「独立信号注入裁决层」的定位相反。
//
// 收编后 panic 变成该工具自己的 Err（*async.PanicError，可用 errors.As 辨），
// 工具名照旧保留在 Tool 字段——「崩了哪个工具」必须可定位。正常路径产出逐字
// 不变（RunSafeRet 原样透传返回值）。
func scanTool(tool string, fn func() ToolResult) ToolResult {
	res, err := async.RunSafeRetLabeled("sast."+tool, func() (ToolResult, error) {
		return fn(), nil
	})
	if err != nil {
		return ToolResult{
			Tool:     tool,
			Findings: []Finding{},
			Err:      fmt.Errorf("%s 扫描 panic: %w", tool, err),
		}
	}
	return res
}

// runGitleaks gitleaks detect（JSON 报告落临时文件后解析）。
func runGitleaks(ctx context.Context, cfg Config, dir, baseRef string,
	timeout time.Duration, log Logger) ToolResult {

	res := ToolResult{Tool: "gitleaks", Findings: []Finding{}}
	tmp, err := os.CreateTemp("", "sast-gitleaks-*.json")
	if err != nil {
		res.Err = fmt.Errorf("创建报告临时文件失败: %w", err)
		return res
	}
	reportPath := tmp.Name()
	_ = tmp.Close()
	defer func() { _ = os.Remove(reportPath) }()

	logOpts := ""
	if baseRef != "" {
		if badRefName(baseRef) {
			res.Err = fmt.Errorf("baseRef %q 含空白/控制字符或以 - 开头，拒绝构造 git log 范围（引用名卫生）", baseRef)
			return res
		}
		logOpts = "origin/" + baseRef + "..HEAD"
	}
	args := append(GitleaksArgs(dir, logOpts), "--report-path", reportPath)
	probe, err := pkgprocx.RunDetailed(ctx, pkgprocx.RunRequest{
		Argv:    append([]string{cfg.GitleaksBin}, args...),
		Dir:     dir,
		Env:     cfg.EnvAllow,
		Timeout: timeout,
	})
	stdout, stderr, code := probe.Stdout, probe.Stderr, probe.ExitCode
	if err != nil {
		res.Err = fmt.Errorf("gitleaks 执行失败: %v: %s", err, truncLine(stderr, 300))
		return res
	}
	if code != 0 {
		res.Err = fmt.Errorf("gitleaks 退出码 %d: %s", code, truncLine(stdout+"\n"+stderr, 300))
		return res
	}
	// 报告文件旁路了 procx 的 stdout 限容——回读设同口径硬上限（8MB）：
	// 恶意 diff 铺百万行伪造命中可产出数十万条 finding，全量读入+Unmarshal
	// 的内存放大一个量级（第八轮审计）。超限**显式报错**而非截断——截断产物
	// 必是残缺 JSON，Unmarshal 必败且丢失真实根因（第九轮审计修正）。
	f, err := os.Open(reportPath)
	if err != nil {
		res.Err = fmt.Errorf("读取 gitleaks 报告失败: %w", err)
		return res
	}
	data, err := io.ReadAll(io.LimitReader(f, reportCap+1))
	_ = f.Close()
	if err != nil {
		res.Err = fmt.Errorf("读取 gitleaks 报告失败: %w", err)
		return res
	}
	if len(data) > reportCap {
		res.Err = fmt.Errorf("gitleaks 报告超 %dMB 上限（疑似伪造命中洪泛），拒绝解析", reportCap>>20)
		return res
	}
	var entries []struct {
		RuleID      string `json:"RuleID"`
		Description string `json:"Description"`
		File        string `json:"File"`
		StartLine   int    `json:"StartLine"`
		// Secret / Commit 刻意不消费：密钥原文绝不进 Finding（--redact 之外的
		// 第二道防线——评论是比日志更广的分发面）。
	}
	if err := json.Unmarshal(data, &entries); err != nil {
		res.Err = fmt.Errorf("gitleaks 报告解析失败: %w", err)
		return res
	}
	for i, e := range entries {
		if i >= maxFindingsPerTool {
			res.Notes = fmt.Sprintf("gitleaks 产出超 %d 条已截断", maxFindingsPerTool)
			break
		}
		res.Findings = append(res.Findings, Finding{
			Tool: "gitleaks", File: e.File, Line: e.StartLine,
			Severity: reportutil.High, RuleID: e.RuleID,
			Comment: fmt.Sprintf("疑似硬编码敏感信息（gitleaks 规则 %s）：请将凭证移出源码并轮换已泄漏密钥。", e.RuleID),
		})
	}
	log.Info("sast.gitleaks_done", "findings", len(res.Findings))
	return res
}

// GitleaksArgs 命令行构造（logOpts 非空走提交范围扫描——--no-git 与
// --log-opts 互斥，真机 gitleaks 以 --log-opts 优先）。
func GitleaksArgs(dir, logOpts string) []string {
	if logOpts != "" {
		return []string{"detect", "--source", dir,
			"--report-format", "json", "--redact", "--exit-code", "0",
			"--log-opts", logOpts}
	}
	return []string{"detect", "--source", dir, "--no-git",
		"--report-format", "json", "--redact", "--exit-code", "0"}
}

// semgrepMaxPaths 聚焦扫描的文件数上限（防巨型 PR 撑爆 argv；超出回退全仓——
// 变更面已经足够大，聚焦收益归零）。
const semgrepMaxPaths = 100

// runSemgrep semgrep scan --json（dir 为扫描根；paths 非空时聚焦变更文件）。
func runSemgrep(ctx context.Context, cfg Config, dir string, paths []string,
	timeout time.Duration, log Logger) ToolResult {

	res := ToolResult{Tool: "semgrep", Findings: []Finding{}}
	args := []string{"scan", "--json", "--quiet", "--config", cfg.SemgrepConfig}
	// 目标清单前必须插 "--" 端界符（tools#62，argument injection——与 procx
	// 拒绝 "-" 开头 argv[0]、badRefName 守卫 --log-opts 同一纪律）：聚焦路径
	// 是 PR diff 的攻击者可影响清单（PR 可创建 "--exclude" 这类 POSIX 合法
	// 文件名），无端界符时 argparse/click 把 "-" 开头 token 当 flag——已知
	// 取值 flag（semgrep --exclude 等）会静默吞掉后续真实路径，含硬编码密钥
	// 的文件被排除出扫描、finding 永不进裁决层（fail-open 规避）。"--" 之后
	// 一律按 positional 目标处理（semgrep CLI 支持，argparse/click 标准行为），
	// "-" 开头文件名照常入扫。
	if focused := FocusPaths(paths); len(focused) > 0 {
		args = append(args, "--")
		args = append(args, focused...)
	} else {
		args = append(args, "--", ".")
	}
	probe, err := pkgprocx.RunDetailed(ctx, pkgprocx.RunRequest{
		Argv:    append([]string{cfg.SemgrepBin}, args...),
		Dir:     dir,
		Env:     cfg.EnvAllow,
		Timeout: timeout,
	})
	stdout, stderr, code := probe.Stdout, probe.Stderr, probe.ExitCode
	if err != nil || code != 0 {
		res.Err = fmt.Errorf("semgrep 执行失败: exit=%d err=%v: %s", code, err, truncLine(stdout+"\n"+stderr, 300))
		return res
	}
	var parsed struct {
		Results []struct {
			CheckID string `json:"check_id"`
			Path    string `json:"path"`
			Start   struct {
				Line int `json:"line"`
			} `json:"start"`
			Extra struct {
				Severity string `json:"severity"`
				Message  string `json:"message"`
			} `json:"extra"`
		} `json:"results"`
		Errors []any `json:"errors"`
	}
	if err := json.Unmarshal([]byte(stdout), &parsed); err != nil {
		res.Err = fmt.Errorf("semgrep 输出解析失败: %w", err)
		return res
	}
	for i, r := range parsed.Results {
		if i >= maxFindingsPerTool {
			res.Notes = fmt.Sprintf("semgrep 产出超 %d 条已截断", maxFindingsPerTool)
			break
		}
		res.Findings = append(res.Findings, Finding{
			Tool: "semgrep", File: r.Path, Line: r.Start.Line,
			Severity: SemgrepSeverity(r.Extra.Severity), RuleID: r.CheckID,
			// extra.message 可内插 metavariable（匹配内容即仓库原文，secrets
			// 类规则集尤甚）——Comment 进 PR 评论等分发面，统一过 logredact
			//（第八轮审计：gitleaks 侧防得住的泄漏路径这条不能敞着）
			Comment: logredact.Redact(fmt.Sprintf("静态分析（semgrep %s）：%s", r.CheckID, r.Extra.Message)),
		})
	}
	log.Info("sast.semgrep_done", "findings", len(res.Findings), "errors", len(parsed.Errors))
	return res
}

// FocusPaths 聚焦文件清单整形（存在性不做校验——以 diff 清单为准，缺失文件
// semgrep 自行忽略；>semgrepMaxPaths 回退 nil = 全仓；绝对路径与含 ".." 的
// 路径一律剔除防路径穿越出工作副本——绝对路径不含 .. 段却同样越界，semgrep
// 的位置参数不受 Dir 约束，tools#177）。"-" 开头的文件名刻意保留：
// option-inert 由 runSemgrep 的 argv "--" 端界符保证（tools#62），在此剔除
// 反而留下「改个名就逃出聚焦扫描」的内容逃出面。
func FocusPaths(paths []string) []string {
	if len(paths) == 0 || len(paths) > semgrepMaxPaths {
		return nil
	}
	out := make([]string, 0, len(paths))
	seen := map[string]bool{}
	for _, p := range paths {
		p = strings.TrimSpace(p)
		// 按路径段判 ..（v1..v2.go 这类合法文件名不误伤；整串 Contains 会剔除）
		if p == "" || seen[p] || hasDotDotSegment(p) || absLikePath(p) {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// SemgrepSeverity semgrep 三档（ERROR/WARNING/其余）→ reportutil 词表。
func SemgrepSeverity(s string) string {
	switch strings.ToUpper(strings.TrimSpace(s)) {
	case "ERROR":
		return reportutil.High
	case "WARNING":
		return reportutil.Medium
	default:
		return reportutil.Low
	}
}

// truncLine 错误输出截断（进 Err 链，最终上报告警）。
func truncLine(s string, n int) string {
	return textutil.TruncEllipsis(strings.TrimSpace(s), n)
}

// reportCap gitleaks 报告文件回读上限（与 procx stdout 限容同口径）。
const reportCap = 8 << 20

// badRefName 引用名卫生（与 workcopy 对 DefaultBranch 的守卫同款纪律）：
// 合法 ref 名不含空白/控制字符，且经 "origin/" 前缀后不得引入 "-" 开头的
// 独立参数（gitleaks --log-opts 按空格切分后直传 git log——纵深防御）。
func badRefName(ref string) bool {
	if strings.HasPrefix(ref, "-") {
		return true
	}
	for _, r := range ref {
		if r <= ' ' || r == 0x7f {
			return true
		}
	}
	return false
}

// hasDotDotSegment 路径任一段为 ".." 即穿越形态。
func hasDotDotSegment(p string) bool {
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

// absLikePath 绝对路径形态判定（tools#177）：本机绝对路径（filepath.IsAbs）
// 加 Windows 盘符形态（C:/… 与 C:\…——Go 的 filepath.IsAbs 在 unix 构建下
// 不认盘符）。清单来源不止 git-diff（agent 产出、消费方拼接），绝对路径作为
// semgrep 位置参数不受 Dir（工作副本根）约束，会越出工作副本扫描——与 ..
// 段同规剔除。
func absLikePath(p string) bool {
	if filepath.IsAbs(p) {
		return true
	}
	if len(p) >= 3 && isDriveLetter(p[0]) && p[1] == ':' && (p[2] == '/' || p[2] == '\\') {
		return true
	}
	return false
}

func isDriveLetter(c byte) bool {
	return (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')
}
