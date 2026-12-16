// workflow_impl_gittools.go —— #209 Git 历史检索工具（git_log / git_blame）：
// 复用 workcopy 工作副本（CodeSearchDir），按需经 runner 注入的 DeepenBase 回调
// 加深浅克隆；无工作副本或浅克隆 deepen 不可用时返回可读降级说明，不阻断主流程。
// 唯一子进程出口 internal/execx（参数 argv 直传，不经 shell）。

package requirement

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
	"github.com/oagentkit/textx/textutil"
	"github.com/yi-nology/argus/internal/execx"
	"github.com/yi-nology/argus/internal/plugin"
)

const (
	gitToolDefaultLimit = 20
	gitToolMaxLimit     = 50
	gitToolMaxOutput    = 64 << 10
	gitToolMaxRunes     = 8000
	gitBlameDefaultSpan = 120
	gitBlameMaxSpan     = 200
	gitToolRunTimeout   = 10 * time.Second
)

const gitLogToolDesc = "查看工作副本 Git 提交历史：path 限定文件；function（配 path）或 start_line/end_line 查行范围/函数级历史（git log -L）。浅克隆会按需 deepen，失败返回可读降级说明。命中不代表结论，引用前须 get_file/get_diff 核实。"

const gitBlameToolDesc = "查看工作副本文件行级作者与最近提交（git blame）：path 必填，可选 start_line/end_line（默认 1-120，单次≤200 行）。用于判断某行为是否本 MR 新引入；浅克隆会按需 deepen，失败返回可读降级说明。"

// gitLogIn git_log 工具入参契约。
type gitLogIn struct {
	Path      string `json:"path,omitempty" jsonschema:"description=可选：仓库相对路径（仅该文件历史）"`
	Function  string `json:"function,omitempty" jsonschema:"description=可选：函数名（需配 path，查该函数所在行范围的提交历史）"`
	StartLine int    `json:"start_line,omitempty" jsonschema:"description=可选：行范围起（需配 path，与 end_line 同用）"`
	EndLine   int    `json:"end_line,omitempty" jsonschema:"description=可选：行范围止"`
	Limit     int    `json:"limit,omitempty" jsonschema:"description=可选：提交条数上限（默认 20，最大 50）"`
}

// gitBlameIn git_blame 工具入参契约。
type gitBlameIn struct {
	Path      string `json:"path" jsonschema:"description=仓库相对路径"`
	StartLine int    `json:"start_line,omitempty" jsonschema:"description=可选：起始行（默认 1）"`
	EndLine   int    `json:"end_line,omitempty" jsonschema:"description=可选：结束行（默认 120，单次最多 200 行）"`
}

// gitTools 构造 git_log / git_blame 工具（工作副本未就绪时返回 nil,nil）。
func (w *Workflow) gitTools() (gitLog, gitBlame tool.BaseTool) {
	if w.CodeSearchDir == "" {
		return nil, nil
	}
	gitLog, lerr := utils.InferTool("git_log", gitLogToolDesc,
		func(ctx context.Context, in *gitLogIn) (*symOut, error) {
			return &symOut{Result: w.runGitLog(ctx, in)}, nil
		})
	if lerr != nil {
		w.Log.Warn("argus.r3.git_log_build_failed", "error", lerr.Error())
		gitLog = nil
	}
	gitBlame, berr := utils.InferTool("git_blame", gitBlameToolDesc,
		func(ctx context.Context, in *gitBlameIn) (*symOut, error) {
			return &symOut{Result: w.runGitBlame(ctx, in)}, nil
		})
	if berr != nil {
		w.Log.Warn("argus.r3.git_blame_build_failed", "error", berr.Error())
		gitBlame = nil
	}
	return gitLog, gitBlame
}

// gitHistoryReady 工作副本历史就绪检查：非浅克隆直接通过；浅克隆经
// DeepenBase 回调 deepen，失败/未注入返回可读降级原因（调用方转 Result 文本）。
func (w *Workflow) gitHistoryReady(ctx context.Context) string {
	shallow, err := isShallowRepo(ctx, w.CodeSearchDir)
	if err != nil {
		return "无法判断工作副本历史深度：" + err.Error()
	}
	if !shallow {
		return ""
	}
	if w.DeepenBase == nil {
		return "工作副本为浅克隆（--depth 1）且当前任务未注入 deepen 能力，历史不足"
	}
	if derr := w.DeepenBase(ctx, w.CodeSearchDir); derr != nil {
		return "浅克隆 deepen 失败：" + derr.Error()
	}
	return ""
}

func (w *Workflow) runGitLog(ctx context.Context, in *gitLogIn) string {
	if err := ensureGitDir(w.CodeSearchDir); err != nil {
		return "git_log 不可用：" + err.Error()
	}
	if reason := w.gitHistoryReady(ctx); reason != "" {
		return "git_log 降级（历史不足）：" + reason + "。函数级/行范围历史暂不可用，请改用 get_file/get_diff 核实，不阻断审查。"
	}
	limit := clampGitLimit(in.Limit)
	args := []string{"log", "--no-color", "--date=short", "--format=%h %ad %an %s", "--no-patch", "-n", strconv.Itoa(limit)}
	path, targetArgs, err := gitLogTarget(in)
	if err != nil {
		return plugin.ToolErrNote(err)
	}
	args = append(args, targetArgs...)
	if path != "" && len(targetArgs) == 0 {
		args = append(args, "--", path)
	}
	out, err := runGit(ctx, w.CodeSearchDir, args)
	if err != nil {
		return "git_log 查询失败：" + err.Error()
	}
	out = strings.TrimSpace(out)
	if out == "" {
		return "该范围内没有匹配的提交历史（可放宽 path/行范围，或用 git_log 不传参看近期提交）。"
	}
	return DataFence(ctx, "git_log 提交历史（数据）", clipGitOutput(out))
}

// gitLogTarget 校验入参并组装 -L 目标参数（函数级/行范围）或返回 path。
func gitLogTarget(in *gitLogIn) (path string, args []string, err error) {
	hasFunc := strings.TrimSpace(in.Function) != ""
	hasRange := in.StartLine > 0 || in.EndLine > 0
	if !hasFunc && !hasRange {
		if strings.TrimSpace(in.Path) != "" {
			p, perr := cleanRepoRelPath(in.Path)
			return p, nil, perr
		}
		return "", nil, nil
	}
	p, perr := cleanRepoRelPath(in.Path)
	if perr != nil {
		return "", nil, fmt.Errorf("%w（function/行范围查询需要 path）", perr)
	}
	if hasFunc {
		fn := strings.TrimSpace(in.Function)
		if fn == "" || strings.ContainsAny(fn, "\n\r:") {
			return "", nil, fmt.Errorf("function 非法（不能含冒号/换行）")
		}
		return p, []string{"-L", "/func " + fn + "/,+20:" + p}, nil
	}
	if in.StartLine < 1 || in.EndLine < in.StartLine {
		return "", nil, fmt.Errorf("行范围非法：start_line 须 ≥1 且 end_line ≥ start_line")
	}
	if in.EndLine-in.StartLine > gitBlameMaxSpan {
		return "", nil, fmt.Errorf("行范围过大（单次最多 %d 行）", gitBlameMaxSpan)
	}
	return p, []string{"-L", fmt.Sprintf("%d,%d:%s", in.StartLine, in.EndLine, p)}, nil
}

func (w *Workflow) runGitBlame(ctx context.Context, in *gitBlameIn) string {
	if err := ensureGitDir(w.CodeSearchDir); err != nil {
		return "git_blame 不可用：" + err.Error()
	}
	p, err := cleanRepoRelPath(in.Path)
	if err != nil {
		return plugin.ToolErrNote(err)
	}
	if reason := w.gitHistoryReady(ctx); reason != "" {
		return "git_blame 降级（历史不足）：" + reason + "。请改用 get_file/get_diff 核实，不阻断审查。"
	}
	start := in.StartLine
	if start < 1 {
		start = 1
	}
	end := in.EndLine
	if end < start {
		end = start + gitBlameDefaultSpan - 1
	}
	if end-start+1 > gitBlameMaxSpan {
		end = start + gitBlameMaxSpan - 1
	}
	args := []string{"blame", "--date=short", "-L", fmt.Sprintf("%d,%d", start, end), "--", p}
	out, err := runGit(ctx, w.CodeSearchDir, args)
	if err != nil {
		return "git_blame 查询失败：" + err.Error()
	}
	out = strings.TrimSpace(out)
	if out == "" {
		return "该行范围内没有 blame 结果（检查 path 与行号是否存在）。"
	}
	return DataFence(ctx, "git_blame 行历史（数据）", clipGitOutput(out))
}

func clampGitLimit(n int) int {
	if n <= 0 {
		return gitToolDefaultLimit
	}
	if n > gitToolMaxLimit {
		return gitToolMaxLimit
	}
	return n
}

func clipGitOutput(s string) string {
	out, tr := textutil.TruncRunes(s, gitToolMaxRunes)
	if tr {
		out += "\n…（输出过长截断）"
	}
	return out
}

// cleanRepoRelPath 仓库相对路径围栏：拒绝空/绝对路径/越界（..）与非法字符。
func cleanRepoRelPath(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "", fmt.Errorf("path 不能为空")
	}
	if strings.ContainsAny(p, "\x00\\") || filepath.IsAbs(p) {
		return "", fmt.Errorf("path 须为仓库相对路径（不得为绝对路径或含反斜杠/空字节）")
	}
	clean := filepath.ToSlash(filepath.Clean(p))
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", fmt.Errorf("path 越出仓库目录")
	}
	return clean, nil
}

func ensureGitDir(dir string) error {
	if strings.TrimSpace(dir) == "" {
		return fmt.Errorf("无工作副本（workcopy 未就绪或已关闭）")
	}
	st, err := os.Stat(filepath.Join(dir, ".git"))
	if err != nil {
		return fmt.Errorf("工作副本不是 git 仓库（%s）", dir)
	}
	_ = st
	return nil
}

// isShallowRepo 探测工作副本是否浅克隆（git rev-parse --is-shallow-repository）。
func isShallowRepo(ctx context.Context, dir string) (bool, error) {
	out, err := runGitRaw(ctx, dir, []string{"rev-parse", "--is-shallow-repository"})
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(out) == "true", nil
}

func runGit(ctx context.Context, dir string, args []string) (string, error) {
	out, err := runGitRaw(ctx, dir, args)
	if err != nil {
		return "", err
	}
	return out, nil
}

func runGitRaw(ctx context.Context, dir string, args []string) (string, error) {
	stdout, stderr, err := execx.Run(ctx, "git", args,
		execx.WithDir(dir), execx.WithTimeout(gitToolRunTimeout), execx.WithMaxOutput(gitToolMaxOutput))
	if err != nil {
		msg := strings.TrimSpace(string(stderr))
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("%s", textutil.TruncEllipsis(msg, 300))
	}
	return string(stdout), nil
}
