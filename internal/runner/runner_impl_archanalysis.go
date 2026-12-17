// runner_impl_archanalysis.go —— 可选静态架构诊断注入（#229）。

package runner

import (
	"context"
	"strings"

	"github.com/oagentkit/guardx/logredact"

	"github.com/yi-nology/argus/internal/archanalysis"
	"github.com/yi-nology/argus/internal/plugin"
)

// injectArchAnalysis 的包级实现：可选静态架构诊断（#229）。仅当
// ARGUS_ARCHIFY_BIN 已配置且工作副本命中 JS/TS/Python/Java 时调用 Archify
// code-analysis；结果作为确定性事实（DataFence 包裹）注入 R4。任何失败只告警降级。
func injectArchAnalysis(r *Runner, ctx context.Context, pr *plugin.PRContext,
	diff *plugin.DiffContext, ptask *plugin.Task) {
	if r.Cfg == nil || !r.Cfg.ArchifyEnabled() || r.WC == nil || ptask == nil || pr == nil {
		return
	}
	paths := includedPaths(diff)
	key := worktreeKey(pr)
	pool := r.wcFor(ctx)
	dir, err := ensureWorkcopyWithRetry(ctx, r.Log, "archanalysis", func(c context.Context) (string, error) {
		return pool.Ensure(c, key)
	})
	if err != nil {
		r.Log.Warn("argus.archanalysis.workcopy_failed", "task", ptask.ID,
			"repo", pr.Owner+"/"+pr.Repo, "error", logredact.Redact(err.Error()))
		return
	}
	defer pool.Release(key)
	cfg := archanalysis.Config{Bin: r.Cfg.ArchifyBin, Timeout: r.Cfg.ArchifyTimeout}
	res, err := archanalysis.Scan(ctx, cfg, dir, paths)
	if err != nil {
		r.Log.Warn("argus.archanalysis.failed", "task", ptask.ID,
			"repo", pr.Owner+"/"+pr.Repo, "error", logredact.Redact(err.Error()))
		return
	}
	if res.Section == "" {
		return
	}
	if ptask.Artifacts == nil {
		ptask.Artifacts = map[string]string{}
	}
	ptask.Artifacts[plugin.ArtifactArchAnalysis] = res.Section
	r.Log.Info("argus.archanalysis.injected", "task", ptask.ID,
		"languages", strings.Join(res.Languages, ","),
		"findings", len(res.Findings), "bytes", len(res.Section))
	if r.Store != nil && ptask.ID != "" {
		if perr := r.Store.MergeTaskArtifacts(ctx, ptask.ID,
			map[string]string{plugin.ArtifactArchAnalysis: res.Section}); perr != nil {
			r.Log.Warn("argus.archanalysis.persist_failed", "error", perr.Error())
		}
	}
}
