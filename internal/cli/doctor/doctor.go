// Package doctor 提供面向企业运维的一键自检子命令（argus doctor）。
// 检查运行配置、数据库连通性、安全基线（凭据加密主密钥/SSRF/CORS/鉴权）、
// git 依赖与工作目录可写性，输出结构化 PASS/WARN/FAIL 报告。
package doctor

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/egress"
	"github.com/yi-nology/argus/internal/storage"
)

// Status 单项检查结论。
type Status string

const (
	StatusPass Status = "PASS"
	StatusWarn Status = "WARN"
	StatusFail Status = "FAIL"
)

// CheckItem 单项自检结果。
type CheckItem struct {
	Name   string `json:"name"`
	Status Status `json:"status"`
	Detail string `json:"detail"`
}

// Report 完整自检报告。
type Report struct {
	Passed int         `json:"passed"`
	Warned int         `json:"warned"`
	Failed int         `json:"failed"`
	Items  []CheckItem `json:"items"`
}

func (r *Report) add(name string, st Status, detail string) {
	r.Items = append(r.Items, CheckItem{Name: name, Status: st, Detail: detail})
	switch st {
	case StatusPass:
		r.Passed++
	case StatusWarn:
		r.Warned++
	case StatusFail:
		r.Failed++
	}
}

// Run 子命令入口：返回 0（无 FAIL）或 1（存在阻断项）。
func Run(args []string) int {
	return runWith(args, os.Stdout, os.Stderr)
}

func runWith(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "以 JSON 格式输出自检报告")
	checkDB := fs.Bool("check-db", true, "检测数据库连通性")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	config.LoadDotEnv()
	cfg := config.Load()
	rep := Diagnose(context.Background(), cfg, *checkDB)
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(rep)
	} else {
		fmt.Fprintln(stdout, "== Argus 企业运维环境自检 (doctor) ==")
		for _, it := range rep.Items {
			fmt.Fprintf(stdout, "  [%-4s] %-22s %s\n", it.Status, it.Name, it.Detail)
		}
		fmt.Fprintf(stdout, "\n汇总: PASS=%d  WARN=%d  FAIL=%d\n", rep.Passed, rep.Warned, rep.Failed)
	}
	if rep.Failed > 0 {
		return 1
	}
	return 0
}

// Diagnose 执行全部静态与运行态环境自检（纯函数式输入，便于单测）。
func Diagnose(ctx context.Context, cfg *config.Config, checkDB bool) Report {
	var rep Report
	if cfg == nil {
		rep.add("config", StatusFail, "配置对象为空")
		return rep
	}
	if err := cfg.Validate(); err != nil {
		rep.add("config", StatusFail, fmt.Sprintf("配置校验失败: %v", err))
	} else {
		rep.add("config", StatusPass, fmt.Sprintf("配置合法（监听 %s，并发上限 %d）", cfg.Addr, cfg.MaxConcurrentTasks))
	}

	// 1. 鉴权入口检查
	hasStatic := cfg.APIToken != "" || len(cfg.APITokens) > 0
	hasBootstrap := strings.TrimSpace(os.Getenv("ARGUS_BOOTSTRAP_ADMIN_USER")) != "" &&
		strings.TrimSpace(os.Getenv("ARGUS_BOOTSTRAP_ADMIN_PASS")) != ""
	if hasStatic || hasBootstrap {
		rep.add("auth", StatusPass, "已配置静态 API 令牌或引导管理员账号")
	} else {
		rep.add("auth", StatusWarn, "未配置 ARGUS_APITOKEN 或 ARGUS_BOOTSTRAP_ADMIN_*（若数据库已有用户可忽略）")
	}

	// 2. 凭据静态加密主密钥检查
	if strings.TrimSpace(os.Getenv("ARGUS_SECRETS_MASTER_KEY")) != "" {
		rep.add("secrets_encryption", StatusPass, "已启用 platform_accounts AES-256-GCM 静态加密")
	} else {
		rep.add("secrets_encryption", StatusWarn, "未配置 ARGUS_SECRETS_MASTER_KEY：数据库中的平台令牌将以明文存储，生产强烈建议配置")
	}

	// 3. 出站 SSRF 守卫模式
	mode := strings.ToLower(strings.TrimSpace(os.Getenv("ARGUS_OUTBOUND_MODE")))
	switch mode {
	case "", "enforce":
		rep.add("ssrf_guard", StatusPass, "出站 SSRF 防护处于 enforce（fail-closed）模式")
	case "warn":
		rep.add("ssrf_guard", StatusWarn, "ARGUS_OUTBOUND_MODE=warn 仅告警不拦截，生产建议切回 enforce")
	case "off":
		rep.add("ssrf_guard", StatusWarn, "ARGUS_OUTBOUND_MODE=off 已旁路出站 SSRF 防护，仅建议在受控测试环境使用")
	default:
		rep.add("ssrf_guard", StatusWarn, fmt.Sprintf("ARGUS_OUTBOUND_MODE=%q 未知，运行时将回落 enforce", mode))
	}

	// 3.5 LLM 出站同意门（与 internal/egress 同一口径；外部端点未显式同意时
	// 运行时只告警不拦截，运维自检应提前可见）。
	llmMode := egress.ModeFromEnv()
	llmBase := strings.TrimSpace(os.Getenv("OPENAI_BASE_URL"))
	switch {
	case llmBase == "":
		rep.add("llm_egress", StatusWarn, "未配置 OPENAI_BASE_URL：审查 LLM 能力不可用（除非由数据库/模型档案提供端点）")
	case egress.IsLoopbackURL(llmBase):
		rep.add("llm_egress", StatusPass, "LLM 端点为本机 loopback，免出站同意")
	case llmMode == egress.ConsentYes:
		rep.add("llm_egress", StatusPass, "外部 LLM 出站已显式同意 (ARGUS_LLM_EGRESS_CONSENT=yes)")
	case llmMode == egress.ConsentDeny || llmMode == egress.ConsentRequire:
		rep.add("llm_egress", StatusWarn, "外部 LLM 端点将被 ARGUS_LLM_EGRESS_CONSENT="+llmMode+" 拒绝（需设为 yes 才放行外部端点）")
	default:
		rep.add("llm_egress", StatusWarn, "外部 LLM 出站未显式同意：建议在配置中设 ARGUS_LLM_EGRESS_CONSENT=yes")
	}

	// 4. CORS 跨站白名单
	if len(cfg.CORSAllowOrigins) > 0 {
		rep.add("cors", StatusPass, fmt.Sprintf("已配置 %d 条 CORS 允许来源", len(cfg.CORSAllowOrigins)))
	} else {
		rep.add("cors", StatusWarn, "ARGUS_CORS_ALLOW_ORIGINS 为空（兼容放行所有 Origin）；若暴露给浏览器直连建议配置白名单")
	}

	// 5. git 可执行文件检查（克隆/影响面/SAST 依赖；纯 PATH 遍历遵守 exec 单入口规则）
	if gitPath, ok := lookupExecutable("git"); ok {
		rep.add("git_binary", StatusPass, "已找到 git: "+gitPath)
	} else {
		rep.add("git_binary", StatusWarn, "PATH 中未找到 git：源码克隆、SAST 与代码影响面分析将被自动跳过")
	}

	// 6. 工作目录可写性
	workRoot := strings.TrimSpace(cfg.WorkRoot)
	if workRoot == "" {
		workRoot = filepath.Join(os.TempDir(), "argus-work")
	}
	if err := checkDirWritable(workRoot); err != nil {
		rep.add("work_dir", StatusFail, fmt.Sprintf("工作目录 %s 不可写: %v", workRoot, err))
	} else {
		rep.add("work_dir", StatusPass, "工作目录可写: "+workRoot)
	}

	// 7. 数据库连通性检查
	if checkDB {
		st, err := storage.Open(cfg.DBDSN)
		if err != nil {
			rep.add("database", StatusFail, fmt.Sprintf("数据库打开或校验失败: %v", err))
		} else {
			// Ping 预算只覆盖连通性探测本身：storage.Open 在 SQLite 首启会跑
			// 全量幂等迁移（-race / 低配盘上可能 >5s），把它算进 Ping 超时会
			// 在健康库上误报「Ping 失败: deadline exceeded」。
			pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			perr := st.Ping(pctx)
			cancel()
			if perr != nil {
				rep.add("database", StatusFail, fmt.Sprintf("数据库 Ping 失败: %v", perr))
			} else {
				rep.add("database", StatusPass, "数据库连接与 Schema 校验正常")
			}
			_ = st.Close()
		}
	}
	return rep
}

func checkDirWritable(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".argus-doctor-*")
	if err != nil {
		return err
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return nil
}

// lookupExecutable 沿 PATH 查找可执行文件（不引入 os/exec，遵守 argus-exec-single-entry）。
func lookupExecutable(name string) (string, bool) {
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" {
			continue
		}
		candidate := filepath.Join(dir, name)
		fi, err := os.Stat(candidate)
		if err == nil && !fi.IsDir() && fi.Mode().Perm()&0o111 != 0 {
			return candidate, true
		}
	}
	return "", false
}
