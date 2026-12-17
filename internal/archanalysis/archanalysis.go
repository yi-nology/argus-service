// Package archanalysis 可选架构静态诊断前置（#229 / argus-service#226 Layer 2）：
// 对 JS/TS/Python/Java 工作副本调用 Archify `code-analysis check --json`，提取
// 增量循环依赖 / 分层越界 / 耦合集中 / 高复杂度函数等确定性事实，经 DataFence
// 包成数据区 section 供 R4 注入。不替代 Go AST 影响面（impactview）与 R5 裁决。
//
// 纯 Go、零新增 Go 依赖；外部二进制只来自服务级配置（ARGUS_ARCHIFY_BIN），
// 未配置 / 无工作副本 / 语言不命中 / 超时 / 非零退出码一律降级，不阻断审查。
package archanalysis

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/yi-nology/argus/internal/execx"
)

const (
	// DefaultTimeout 单语言 code-analysis 默认超时预算。
	DefaultTimeout = 60 * time.Second
	// maxFindings 注入提示词的诊断条数上限（按严重级/规则优先级排序后截断）。
	maxFindings = 25
	// maxMessageRunes 单条诊断文案截断上限（避免提示词被超长文本撑爆）。
	maxMessageRunes = 320
)

// Config 静态架构诊断配置（来自服务级 env；Bin 为空 = 关闭）。
type Config struct {
	Bin     string
	Timeout time.Duration
}

// Finding 归一化后的一条确定性诊断事实。
type Finding struct {
	Code     string
	Severity string
	File     string
	Line     int
	Files    []string
	Message  string
}

// Result 一次扫描的确定性结果；Section 已含 DataFence 数据区围栏。
type Result struct {
	Languages    []string
	Files        int
	Verdict      string
	ErrorCount   int
	WarningCount int
	InfoCount    int
	Findings     []Finding
	Section      string
}

// Scan 执行可选静态架构诊断。cfg.Bin 为空 / 工作副本为空 / 未命中支持语言时
// 静默返回零结果（nil error）；调用失败/超时/退出码非零返回 error 由调用方降级。
func Scan(ctx context.Context, cfg Config, dir string, changed []string) (Result, error) {
	bin := strings.TrimSpace(cfg.Bin)
	dir = strings.TrimSpace(dir)
	if bin == "" || dir == "" {
		return Result{}, nil
	}
	langs := DetectLanguages(dir, changed)
	if len(langs) == 0 {
		return Result{}, nil
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}

	res := Result{Languages: langs}
	seen := map[string]bool{}
	for _, lang := range langs {
		r, err := scanLanguage(ctx, bin, timeout, dir, lang, changed)
		if err != nil {
			return Result{}, err
		}
		res.Files += r.Files
		res.ErrorCount += r.ErrorCount
		res.WarningCount += r.WarningCount
		res.InfoCount += r.InfoCount
		if res.Verdict == "" {
			res.Verdict = r.Verdict
		}
		for _, f := range r.Findings {
			key := f.Code + "\x00" + f.Severity + "\x00" + strings.Join(f.Files, ",") + "\x00" +
				itoa(f.Line) + "\x00" + f.Message
			if seen[key] {
				continue
			}
			seen[key] = true
			res.Findings = append(res.Findings, f)
		}
	}
	sortFindings(res.Findings)
	if len(res.Findings) > maxFindings {
		res.Findings = res.Findings[:maxFindings]
	}
	res.Section = Render(ctx, res)
	return res, nil
}

// DetectLanguages 识别受支持语言（ts/py/java）：先看变更文件扩展名；变更无
// 受支持扩展名时回落工作副本清单文件探测（package.json/tsconfig/pyproject/pom…）。
func DetectLanguages(dir string, changed []string) []string {
	set := map[string]bool{}
	for _, p := range changed {
		if lang := languageOfPath(p); lang != "" {
			set[lang] = true
		}
	}
	if len(set) == 0 {
		for _, m := range []struct{ lang, file string }{
			{"ts", "package.json"}, {"ts", "tsconfig.json"},
			{"py", "pyproject.toml"}, {"py", "setup.py"}, {"py", "requirements.txt"},
			{"java", "pom.xml"}, {"java", "build.gradle"}, {"java", "build.gradle.kts"},
		} {
			if fi, err := os.Stat(filepath.Join(dir, m.file)); err == nil && !fi.IsDir() {
				set[m.lang] = true
			}
		}
	}
	langs := make([]string, 0, len(set))
	for l := range set {
		langs = append(langs, l)
	}
	sort.Strings(langs)
	return langs
}

func languageOfPath(p string) string {
	switch strings.ToLower(filepath.Ext(strings.TrimSpace(p))) {
	case ".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs":
		return "ts"
	case ".py":
		return "py"
	case ".java":
		return "java"
	default:
		return ""
	}
}

func scanLanguage(ctx context.Context, bin string, timeout time.Duration, dir, lang string, changed []string) (Result, error) {
	tmp, err := os.MkdirTemp("", "argus-archify-*")
	if err != nil {
		return Result{}, err
	}
	defer os.RemoveAll(tmp)

	argv := []string{bin, "code-analysis", "check", dir, "--language", lang, "--json", "--out", tmp, "--fail-on", "never"}
	switch strings.ToLower(filepath.Ext(bin)) {
	case ".mjs", ".js":
		argv = append([]string{"node"}, argv...)
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	rr, err := execx.ProcessRunDetailed(runCtx, execx.ProcessRequest{
		Argv:      argv,
		Dir:       dir,
		Timeout:   timeout,
		MaxStdout: 4 << 20,
	})
	if err != nil {
		if IsTimeout(err) || errors.Is(err, execx.ErrProcessCanceled) {
			return Result{}, err
		}
		if rr.ExitCode > 0 {
			return Result{}, fmt.Errorf("archify code-analysis check 退出码 %d: %s",
				rr.ExitCode, cliFailureMessage(rr, err))
		}
		return Result{}, err
	}
	if rr.ExitCode != 0 {
		return Result{}, fmt.Errorf("archify code-analysis check 退出码 %d: %s",
			rr.ExitCode, cliFailureMessage(rr, nil))
	}

	var rec receipt
	_ = json.Unmarshal([]byte(rr.Stdout), &rec)
	out := Result{Files: rec.Files, Verdict: rec.Verdict,
		ErrorCount: rec.Counts.Error, WarningCount: rec.Counts.Warning, InfoCount: rec.Counts.Info}

	// 完整 findings 在 --out <dir>/findings.json 的 diagnostics 数组；stdout 只有
	// receipt 汇总。被截断/旧版输出缺 findings.json 时用 receipt.ruleCounts 兜底。
	var diags []diag
	if b, rerr := os.ReadFile(filepath.Join(tmp, "findings.json")); rerr == nil {
		var doc struct {
			Diagnostics []diag `json:"diagnostics"`
		}
		if json.Unmarshal(b, &doc) == nil {
			diags = doc.Diagnostics
		}
	}
	changes := normalizeSet(changed)
	for _, d := range diags {
		if f, ok := normalizeFinding(d, changes); ok {
			out.Findings = append(out.Findings, f)
		}
	}
	if len(diags) == 0 {
		for _, rc := range rec.RuleCounts {
			sev := strings.ToLower(strings.TrimSpace(rc.Severity))
			if rc.Count <= 0 || !relevantCode(rc.Code) || (sev != "error" && sev != "warning") {
				continue
			}
			out.Findings = append(out.Findings, Finding{
				Code: rc.Code, Severity: sev,
				Message: fmt.Sprintf("receipt 汇总计数 × %d", rc.Count),
			})
		}
	}
	sortFindings(out.Findings)
	return out, nil
}

// cliFailureMessage 提取 Archify CLI 失败原因：优先解析 stdout 的 JSON
// diagnostics（如 extract/tsconfig-invalid；退出码非零时 stderr 常为空），
// 否则回落 stderr / stdout / 执行错误；截断防日志膨胀。
func cliFailureMessage(rr execx.ProcessResult, runErr error) string {
	var doc struct {
		Diagnostics []struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"diagnostics"`
	}
	if json.Unmarshal([]byte(rr.Stdout), &doc) == nil && len(doc.Diagnostics) > 0 {
		parts := make([]string, 0, 2)
		for i, d := range doc.Diagnostics {
			if i >= 2 {
				break
			}
			code := strings.TrimSpace(d.Code)
			msg := strings.TrimSpace(d.Message)
			switch {
			case code != "" && msg != "":
				parts = append(parts, code+": "+msg)
			case msg != "":
				parts = append(parts, msg)
			case code != "":
				parts = append(parts, code)
			}
		}
		if len(parts) > 0 {
			return truncateRunes(strings.Join(parts, "; "), 240)
		}
	}
	msg := strings.TrimSpace(rr.Stderr)
	if msg == "" {
		msg = strings.TrimSpace(rr.Stdout)
	}
	if msg == "" && runErr != nil {
		msg = strings.TrimSpace(runErr.Error())
	}
	return truncateRunes(msg, 240)
}

// IsTimeout 辅助判定 error 是否由超时预算触发（供调用方选日志级别/测试）。
func IsTimeout(err error) bool {
	return errors.Is(err, execx.ErrProcessTimeout) || errors.Is(err, context.DeadlineExceeded)
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
