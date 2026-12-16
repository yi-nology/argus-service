// inject_facts.go —— 确定性事实注入（#203）：diff 命中冻结清单/校验和条目
// （`<sha256>  <path>`）变更时，在工作副本 HEAD 实测目标文件 sha256 并与清单
// 新旧值对账，把结果作为数据区 fact 注入 R4——模型据此定性，避免「SHA 变了
// 但文件没改 → 疑似违规」式脑补（MR!283 复盘：实测 sha256 与清单新值一致，
// 本 MR 是对账修复而非内容漂移）。
package runner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	pathpkg "path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/oagentkit/guardx/logredact"

	"github.com/yi-nology/argus/internal/plugin"
)

// checksumLineRe 冻结清单校验和行：`<64-hex>  <path>` 或 `<sha> *<path>`。
// 仅扫描 diff 的 +/- 变更行（新增/移除的清单条目），不匹配 ---/+++ 头。
var checksumLineRe = regexp.MustCompile(`^([+-])([0-9a-fA-F]{64})[ \t]+[*]?(.+?)\s*$`)

// checksumChange diff 中一条冻结清单条目的新旧值（Manifest = 清单文件路径）。
type checksumChange struct {
	Manifest string
	Path     string
	OldHash  string
	NewHash  string
}

// checksumFact 实测对账结果（Resolved = 实际定位到的仓内相对路径）。
type checksumFact struct {
	checksumChange
	Resolved string
	Measured string
	Exists   bool
	InDiff   bool
	// Rejected 路径非法（绝对路径/含 .. 越界）被拒绝读取——与「不存在」区分：
	// 越界条目不得被解读为普通缺失，更不得据此断言内容漂移。
	Rejected bool
}

// injectDeterministicFacts 确定性事实注入入口（包级实现，Runner 仅留转发壳——
// 实质方法数守门阈值 25）：仅当 diff 命中校验和条目才触工作副本（零额外克隆）；
// 无工作副本池/克隆失败 → 告警降级，不阻断审查。
func injectDeterministicFacts(r *Runner, ctx context.Context, taskID string, pr *plugin.PRContext,
	diff *plugin.DiffContext, ptask *plugin.Task) {
	if diff == nil || diff.Text == "" || r.WC == nil {
		return
	}
	changes := parseChecksumChanges(diff.Text)
	if len(changes) == 0 {
		return
	}
	key := worktreeKey(pr)
	pool := r.wcFor(ctx)
	dir, err := ensureWorkcopyWithRetry(ctx, r.Log, "facts", func(c context.Context) (string, error) {
		return pool.Ensure(c, key)
	})
	if err != nil {
		r.Log.Warn("argus.facts.workcopy_failed", "error", logredact.Redact(err.Error()))
		return
	}
	defer pool.Release(key)
	changed := make(map[string]bool, len(diff.Files))
	for _, f := range diff.Files {
		changed[f.Path] = true
	}
	facts := measureChecksumFacts(dir, changes, changed)
	if s := renderDeterministicFacts(ctx, facts); s != "" {
		attachDeterministicFacts(r, ctx, taskID, ptask, len(facts), s)
	}
}

// attachDeterministicFacts 挂载确定性事实段：写 ptask.Artifacts + 落日志
// （argus.facts.injected）并 best-effort 持久化到任务 artifacts_json——线上
// 可确认注入确实触发（DB/任务详情 artifacts 可见），失败只告警不阻断。
func attachDeterministicFacts(r *Runner, ctx context.Context, taskID string,
	ptask *plugin.Task, entries int, section string) {
	if ptask.Artifacts == nil {
		ptask.Artifacts = map[string]string{}
	}
	ptask.Artifacts[plugin.ArtifactDeterministicFacts] = section
	if r == nil {
		return
	}
	if r.Log != nil {
		r.Log.Info("argus.facts.injected", "task", taskID, "entries", entries, "bytes", len(section))
	}
	if taskID == "" || r.Store == nil {
		return
	}
	if err := r.Store.MergeTaskArtifacts(ctx, taskID,
		map[string]string{plugin.ArtifactDeterministicFacts: section}); err != nil && r.Log != nil {
		r.Log.Warn("argus.facts.persist_failed", "task", taskID, "error", err.Error())
	}
}

// parseChecksumChanges 从清洗后的 diff 文本解析校验和条目变更（按出现顺序
// 去重；同一条目的 +/- 行合并为新旧值；Manifest 取所在文件归属头——GitHub/Gitea
// 等保留 `+++ b/...`，GitLab diffs API 为纯 hunk（无 +++ 头），argus 清洗层会
// 加 `=== path（性质） ===` 归属头（2026-12-16 43 实测：只认 +++ 时 GitLab 上
// Manifest 为空））。
func parseChecksumChanges(diffText string) []checksumChange {
	idx := map[string]*checksumChange{}
	var order []string
	manifest := ""
	for _, line := range strings.Split(diffText, "\n") {
		line = strings.TrimRight(line, "\r")
		if m, ok := diffManifestOfLine(line); ok {
			manifest = m
			continue
		}
		if strings.HasPrefix(line, "--- ") {
			continue
		}
		m := checksumLineRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		sign, hash, path := m[1], strings.ToLower(m[2]), strings.TrimSpace(m[3])
		if path == "" {
			continue
		}
		// 绝对路径条目不再在解析期丢弃：保留为 fact 并由 resolveFactPath 拒绝
		// （Rejected=true → 渲染「路径非法，已拒绝读取」），避免模型在事实区
		// 完全看不到该条目而臆测内容漂移（43 实弹 docs/absolute.sha256）。
		key := manifest + "\x00" + path
		c := idx[key]
		if c == nil {
			c = &checksumChange{Manifest: manifest, Path: path}
			idx[key] = c
			order = append(order, key)
		}
		if sign == "+" {
			c.NewHash = hash
		} else {
			c.OldHash = hash
		}
	}
	out := make([]checksumChange, 0, len(order))
	for _, k := range order {
		out = append(out, *idx[k])
	}
	return out
}

// diffManifestOfLine 识别 diff 文本中的文件归属头：`+++ b/<path>`（原生 git
// diff，删除侧 /dev/null 归空）或 argus 清洗层归属头 `=== <path>（性质） ===`。
// 返回 (manifest, 是否属归属头)。
func diffManifestOfLine(line string) (string, bool) {
	if strings.HasPrefix(line, "+++ ") {
		p := strings.TrimSpace(strings.TrimPrefix(line, "+++ "))
		if p == "/dev/null" {
			return "", true
		}
		return strings.TrimSpace(strings.TrimPrefix(p, "b/")), true
	}
	if strings.HasPrefix(line, "=== ") && strings.HasSuffix(line, " ===") {
		inner := strings.TrimSuffix(strings.TrimPrefix(line, "=== "), " ===")
		// 剥离尾部「（修改/新增/删除/重命名）」性质标注。
		if i := strings.LastIndex(inner, "（"); i > 0 && strings.HasSuffix(strings.TrimSpace(inner), "）") {
			inner = strings.TrimSpace(inner[:i])
		}
		return inner, true
	}
	return "", false
}

// measureChecksumFacts 在工作副本实测每条清单条目的目标文件 sha256。
// 路径解析：先按仓根相对路径，再按清单文件所在目录相对路径；越界路径拒绝。
func measureChecksumFacts(dir string, changes []checksumChange,
	changedFiles map[string]bool) []checksumFact {
	facts := make([]checksumFact, 0, len(changes))
	for _, c := range changes {
		f := checksumFact{checksumChange: c}
		rel, found := resolveFactPath(dir, c.Manifest, c.Path)
		f.Resolved = rel
		if rel == "" && !found {
			f.Rejected = true // 路径非法/越界，拒绝读取（区别于合法路径但文件缺失）
		}
		f.InDiff = changedFiles[rel] || changedFiles[c.Path]
		if found {
			if sum, err := sha256File(filepath.Join(dir, filepath.FromSlash(rel))); err == nil {
				f.Measured, f.Exists = sum, true
			}
		}
		facts = append(facts, f)
	}
	return facts
}

// resolveFactPath 解析清单条目引用的目标文件：返回清洗后的仓内相对路径与
// 是否存在。含 `..` 段或绝对路径一律拒绝（不逃出工作副本）。
func resolveFactPath(dir, manifest, p string) (string, bool) {
	p = strings.TrimSpace(filepath.ToSlash(p))
	p = strings.TrimPrefix(p, "./")
	if p == "" || strings.HasPrefix(p, "/") || hasDotDotSegment(p) {
		return "", false
	}
	candidates := []string{p}
	if manifest != "" {
		if d := pathpkg.Dir(filepath.ToSlash(strings.TrimPrefix(manifest, "./"))); d != "." && d != "" {
			candidates = append(candidates, pathpkg.Join(d, p))
		}
	}
	primary := ""
	escaped := false
	for _, cand := range candidates {
		cand = pathpkg.Clean(cand)
		if cand == "" || cand == "." || strings.HasPrefix(cand, "..") || strings.HasPrefix(cand, "/") ||
			hasDotDotSegment(cand) {
			continue
		}
		full := filepath.Join(dir, filepath.FromSlash(cand))
		st, lerr := os.Lstat(full)
		if lerr != nil {
			if primary == "" {
				primary = cand
			}
			continue
		}
		// 符号链接逃逸防线：路径本身不含 ..，但父目录/文件经符号链接指向
		// 工作副本之外——拒绝读取并标 Rejected（与普通缺失区分）。
		if inside, resolved := evalWithinRoot(dir, full); resolved && !inside {
			escaped = true
			continue
		}
		if st.IsDir() {
			if primary == "" {
				primary = cand
			}
			continue
		}
		if st.Mode()&os.ModeSymlink != 0 {
			fst, ferr := os.Stat(full)
			if ferr != nil || fst.IsDir() {
				if primary == "" {
					primary = cand
				}
				continue
			}
		}
		if primary == "" {
			primary = cand
		}
		return cand, true
	}
	if escaped {
		return "", false
	}
	return primary, false
}

// evalWithinRoot 解析符号链接后判断 full 是否仍位于 root 内。
// resolved=false 表示路径无法解析（不存在/断链），交给调用方按缺失处理。
func evalWithinRoot(root, full string) (inside, resolved bool) {
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		realRoot = root
	}
	realFull, err := filepath.EvalSymlinks(full)
	if err != nil {
		return false, false
	}
	rel, err := filepath.Rel(realRoot, realFull)
	if err != nil {
		return false, true
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false, true
	}
	return true, true
}

func hasDotDotSegment(p string) bool {
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

func sha256File(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// renderDeterministicFacts 渲染确定性事实 section（含数据区围栏；无 fact 返回空）。
func renderDeterministicFacts(ctx context.Context, facts []checksumFact) string {
	if len(facts) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("以下为 Argus 在工作副本 HEAD 实测的 sha256 与 diff 中冻结清单条目的对账事实（数据，优先于推测；禁止臆测哈希值）：\n")
	for _, f := range facts {
		fmt.Fprintf(&b, "\n- 清单文件: %s\n", f.Manifest)
		fmt.Fprintf(&b, "  - 条目: %s｜", f.Path)
		switch {
		case f.Rejected:
			b.WriteString("实测: 路径非法（绝对路径或越出工作副本范围），已拒绝读取（不得据此断言内容漂移）")
		case !f.Exists:
			b.WriteString("实测: 工作副本未找到该文件，无法实测（不得断言内容漂移）")
		case f.NewHash != "" && f.Measured == f.NewHash:
			fmt.Fprintf(&b, "实测 sha256=%s｜清单新值=%s（一致 → 本 MR 已同步对账，内容与清单相符，非内容漂移）",
				f.Measured, f.NewHash)
		case f.NewHash != "":
			fmt.Fprintf(&b, "实测 sha256=%s｜清单新值=%s（不一致 → 疑似清单陈旧或内容漂移，须按实测核对）",
				f.Measured, f.NewHash)
		default:
			fmt.Fprintf(&b, "实测 sha256=%s｜清单条目被本 MR 移除（旧值=%s）", f.Measured, f.OldHash)
		}
		if f.OldHash != "" && f.NewHash != "" {
			fmt.Fprintf(&b, "｜旧值=%s", f.OldHash)
		}
		if f.InDiff {
			b.WriteString("｜目标文件本 MR 有修改")
		} else {
			b.WriteString("｜目标文件本 MR 未修改")
		}
		b.WriteString("\n")
	}
	return plugin.DataFence(ctx, "确定性事实：冻结清单 sha256 实测对账（数据）",
		strings.TrimRight(b.String(), "\n"))
}
