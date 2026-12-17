// ocr.go —— open-code-review（OCR）CLI 适配的专属参数/环境/helper 面
// （2026-12-14 从 cli.go 拆出：撞 400 行架构阈值；同包零 API 变化）。

package adapter_cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/yi-nology/argus/internal/execx"
	"github.com/yi-nology/argus/internal/plugin"
)

const (
	// defaultOCRExclude OCR 默认噪声排除（上游 --exclude：gitignore 风格，与
	// rule.json excludes 合并）：锁文件/依赖目录/构建产物/压缩产物——降本降噪。
	// OCR_EXCLUDE 环境变量可整体覆盖（逗号分隔）。
	defaultOCRExclude = "**/node_modules/**,**/vendor/**,**/dist/**,**/*.lock,**/package-lock.json,**/go.sum,**/*.min.js,**/*.map"
	// mergeBaseResolveTimeout 父侧 merge-base 预解析的独立超时预算。
	mergeBaseResolveTimeout = 30 * time.Second
)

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
				// 桥接目标（OCR_LLM_URL/TOKEN/MODEL）：宿主**显式设置**时透传宿主值
				// （2026-12-14 20 实弹：显式配置被 continue 吞掉，OCR 报"no valid
				// LLM endpoint"）；宿主未设时从 OPENAI_* 桥，桥不出不注入裸名
				// （空值条目只会误导 OCR 的配置判定）。
				if v := strings.TrimSpace(os.Getenv(name)); v != "" {
					addEntry(name + "=" + v)
				} else if v := strings.TrimSpace(os.Getenv(fbKey)); v != "" {
					addEntry(name + "=" + v)
					bridgedAny = true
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

// SupportsModelOverride 该 CLI 命令是否支持插件级 model 覆盖（目前 OCR review）。
func SupportsModelOverride(argv []string) bool { return isOCRReviewCmd(argv) }

// ocrModelArgs 将插件级模型写入 argv 的 --model（替换 --model v / --model=v；缺省追加）。
// 插件显式 model 优先于 cmd 内既有 --model（43 线上 cmd 曾硬编码默认模型）。
func ocrModelArgs(argv []string, m *ModelConfig) []string {
	if m == nil {
		return argv
	}
	model := strings.TrimSpace(m.Model)
	if model == "" {
		return argv
	}
	return replaceFlagValue(argv, "--model", model)
}

// replaceFlagValue 替换或追加 flag 值（支持 "--flag value" 与 "--flag=value" 两种写法）。
func replaceFlagValue(argv []string, flag, value string) []string {
	out := append([]string(nil), argv...)
	replaced := false
	for i := 0; i < len(out); i++ {
		switch {
		case out[i] == flag:
			if i+1 < len(out) && !strings.HasPrefix(out[i+1], "-") {
				out[i+1] = value
			} else {
				out = append(out, "")
				copy(out[i+2:], out[i+1:])
				out[i+1] = value
			}
			i++
			replaced = true
		case strings.HasPrefix(out[i], flag+"="):
			out[i] = flag + "=" + value
			replaced = true
		}
	}
	if !replaced {
		out = append(out, flag, value)
	}
	return out
}

// mergeOCRModelEnv 将插件级模型映射为 OCR_LLM_* 并覆盖白名单结果：
//   - 先移除既有 OCR_LLM_URL/TOKEN/MODEL/PROTOCOL（以及 protocol=openai 时的
//     OCR_USE_ANTHROPIC）——避免宿主/全局 OPENAI_* 密钥被错发到档案端点；
//   - 再写入档案值；token 为空时不写入（绝不复用旧 token）。
func mergeOCRModelEnv(env []string, m *ModelConfig) []string {
	if m == nil {
		return env
	}
	protocol := strings.TrimSpace(m.Protocol)
	if protocol == "" {
		protocol = "openai"
	}
	overrides := map[string]string{
		"OCR_LLM_URL":      strings.TrimSpace(m.BaseURL),
		"OCR_LLM_TOKEN":    strings.TrimSpace(m.APIKey),
		"OCR_LLM_MODEL":    strings.TrimSpace(m.Model),
		"OCR_LLM_PROTOCOL": protocol,
	}
	out := make([]string, 0, len(env)+4)
	for _, e := range env {
		k := e
		if i := strings.IndexByte(e, '='); i >= 0 {
			k = e[:i]
		}
		if _, hit := overrides[k]; hit {
			continue
		}
		if protocol == "openai" && k == "OCR_USE_ANTHROPIC" {
			continue
		}
		if k == "" {
			continue
		}
		out = append(out, e)
	}
	for _, k := range []string{"OCR_LLM_URL", "OCR_LLM_TOKEN", "OCR_LLM_MODEL", "OCR_LLM_PROTOCOL"} {
		if v := overrides[k]; v != "" {
			out = append(out, k+"="+v)
		}
	}
	return out
}

func hasBackgroundFlag(argv []string) bool {
	return hasFlag(argv, "--background") || hasFlag(argv, "-b") || hasFlag(argv, "--background-file") || hasFlag(argv, "-B")
}

func hasOutputFlag(argv []string) bool {
	return hasFlag(argv, "--output") || hasFlag(argv, "-o")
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

// resolveMergeBase 父侧预解析 merge-base（2026-12-14 20 实弹教训）：
// 平台证书过期/加深失败时浅克隆缺少共有历史，OCR 内部
// `git merge-base origin/<base> HEAD` 直接 exit1（prepare code tools 报错整组
// 失败）。父侧能解出就传显式提交 SHA（--from <sha>）——OCR 无需再算
// merge-base、也不触网，天然规避这类环境故障；解不出则回退分支名旧行为。
func resolveMergeBase(ctx context.Context, dir, baseRef string) (string, bool) {
	rr, err := execx.ProcessRunDetailed(ctx, execx.ProcessRequest{
		Argv:      []string{"git", "merge-base", baseRef, "HEAD"},
		Dir:       dir,
		Timeout:   mergeBaseResolveTimeout,
		MaxStdout: 4096,
	})
	if err != nil {
		return "", false
	}
	sha := strings.TrimSpace(rr.Stdout)
	if len(sha) < 7 || len(sha) > 64 {
		return "", false
	}
	for _, c := range sha {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return "", false
		}
	}
	return sha, true
}

// ocrBackgroundArgs B1 指令接缝：Bot 专岗指令/仓库指引非空时把围栏文体
// （plugin.ComposeReviewBackground）经 --background 内联注入（与 --background-file
// 同入 {{requirement_background}} 占位符；argv 数组直传无引号面，8000 字符上限
// 已在组装侧钳制）。两者皆空保持 --background <title> 旧行为；调用方已设
// background 类 flag 时不覆盖。
func ocrBackgroundArgs(argv []string, task plugin.Task) []string {
	if hasBackgroundFlag(argv) {
		return nil
	}
	doc := plugin.ComposeReviewBackground(task.PR.Title,
		task.Artifacts[plugin.ArtifactBotInstructions],
		task.Artifacts[plugin.ArtifactReviewGuidelines])
	if doc == "" {
		if title := strings.TrimSpace(task.PR.Title); title != "" {
			return []string{"--background", title}
		}
		return nil
	}
	return []string{"--background", doc}
}

// ocrEngineParamArgs B2 规则专岗：消费 bot_engine_params JSON（effort/rules
// 白名单，bot.Config.EngineParams 同构）注入 --effort 与 --rule（规则集对齐上游
// rule.json 格式，只能走文件面——临时文件执行后即清）。调用方已设对应 flag 时
// 不覆盖；规则文件写失败只跳过 --rule（引擎参数注入失败不阻断审查）。
func ocrEngineParamArgs(argv []string, task plugin.Task) ([]string, func()) {
	noop := func() {}
	raw := strings.TrimSpace(task.Artifacts[plugin.ArtifactBotEngineParams])
	if raw == "" {
		return nil, noop
	}
	var p struct {
		Effort string          `json:"effort,omitempty"`
		Rules  json.RawMessage `json:"rules,omitempty"`
	}
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return nil, noop // 形状已在 bot 校验过；此处只透传不重判
	}
	var extra []string
	if e := strings.TrimSpace(p.Effort); e != "" && !hasFlag(argv, "--effort") {
		extra = append(extra, "--effort", e)
	}
	if len(p.Rules) == 0 || hasFlag(argv, "--rule") {
		return extra, noop
	}
	f, err := os.CreateTemp("", "argus-ocr-rule-*.json")
	if err != nil {
		return extra, noop
	}
	name := f.Name()
	_ = f.Close()
	if werr := os.WriteFile(name, p.Rules, 0o600); werr != nil {
		_ = os.Remove(name)
		return extra, noop
	}
	return append(extra, "--rule", name), func() { _ = os.Remove(name) }
}
