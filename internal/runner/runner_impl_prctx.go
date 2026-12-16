// runner_impl_prctx.go —— Runner PR 上下文与仓库配置的包级实现。

package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/oagentkit/textx/textutil"
	datacache "github.com/oekit/data/cache"
	"github.com/yi-nology/argus/internal/argusctx"
	"github.com/yi-nology/argus/internal/codeowners"
	"github.com/yi-nology/argus/internal/dispatch"
	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/storage"
	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"
)

// buildPRContext 的包级实现（转发壳见原文件）。
func buildPRContext(r *Runner, ctx context.Context, task *storage.Task) (*plugin.PRContext, error) {
	cr, err := r.SDK.GetCR(ctx, task.Platform, task.Owner, task.Repo, task.Number)
	if err != nil {
		return nil, fmt.Errorf("获取 PR 详情失败: %w", err)
	}
	// draft 权威守卫（#138）：API/MCP 等任务源此前只靠 poller/webhook 拦 draft，
	// 直建任务会把草稿审一遍并回帖。此处是所有源的必经点，SkipDraft 生效即短路。
	if cr.Draft && r.Cfg != nil && r.Cfg.SkipDraft {
		return nil, ErrDraftSkipped
	}
	repo, err := r.SDK.GetRepo(ctx, task.Platform, task.Owner, task.Repo)
	if err != nil {
		return nil, fmt.Errorf("获取仓库信息失败: %w", err)
	}
	headSHA := cr.HeadSHA
	if headSHA == "" {
		headSHA = task.HeadSHA
	}
	// #208/#209 评审上下文增量：MR 既有讨论与提交列表（best-effort，15s 超时，
	// 失败/无能力静默降级为空；不参与任何裁决）。
	discussions, omitted := fetchPRDiscussions(r, ctx, task.Platform, task.Owner, task.Repo, task.Number)
	commits := fetchPRCommits(r, ctx, task.Platform, task.Owner, task.Repo, task.Number, cr.SourceBranch)
	return &plugin.PRContext{
		Platform:           task.Platform,
		Owner:              task.Owner,
		Repo:               task.Repo,
		Number:             task.Number,
		Title:              cr.Title,
		Body:               cr.Description,
		Author:             authorName(cr.Author),
		Labels:             cr.Labels,
		HeadSHA:            headSHA,
		BaseBranch:         cr.TargetBranch,
		HeadBranch:         cr.SourceBranch,
		DefaultBranch:      repo.DefaultBranch,
		EventType:          task.EventType,
		State:              string(cr.State),
		MergeStatus:        cr.MergeStatus,
		Draft:              cr.Draft,
		CIStatus:           r.fetchCIStatus(ctx, task.Platform, task.Owner, task.Repo, headSHA),
		Commits:            commits,
		Discussions:        discussions,
		DiscussionsOmitted: omitted,
	}, nil
}

// fetchCIStatus 的包级实现（转发壳见原文件）。
func fetchCIStatus(r *Runner, ctx context.Context, platform, owner, repo, sha string) string {
	if sha == "" || r.SDK == nil {
		return ""
	}
	p, err := r.SDK.Provider(platform)
	if err != nil || p == nil {
		return ""
	}
	cs, ok := p.(provider.CommitStatusManager)
	if !ok || !p.Capabilities().CommitStatuses {
		return ""
	}
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	statuses, err := cs.ListCommitStatuses(cctx, owner, repo, sha)
	if err != nil || len(statuses) == 0 {
		return ""
	}
	states := make([]model.CommitStatusState, len(statuses))
	for i, s := range statuses {
		states[i] = s.State
	}
	return string(model.CombineCommitStatusStates(states))
}

// buildDiffIncremental 的包级实现（转发壳见原文件）。
func buildDiffIncremental(r *Runner, ctx context.Context, pr *plugin.PRContext, task *storage.Task,
	totalLimit int, opts ...argusctx.PrepareOptions) (*plugin.DiffContext, error) {
	md, err := r.SDK.GetCRDiff(ctx, pr.Platform, pr.Owner, pr.Repo, pr.Number)
	if err != nil {
		return nil, fmt.Errorf("获取 diff 失败: %w", err)
	}
	// 任一路径只要 Prepare 成功即视为 diffprep 执行（活检）
	defer plugin.ReportLayerExec(ctx, plugin.LayerDiffprep)

	// 非 synchronize 事件 → 全量审查（首次审查 / reopen 等）
	if task.EventType != "cr.synchronize" {
		return argusctx.Prepare(ctx, md, totalLimit, opts...), nil
	}

	// 查询同 PR 最近一次 done 任务的 diff 文本
	lastDiff, err := r.Store.GetLastReviewedDiff(ctx, task.Platform, task.Owner, task.Repo, task.Number)
	if err != nil {
		r.Log.Warn("argus.runner.get_last_diff_failed", "task", task.ID, "error", err.Error())
		return argusctx.Prepare(ctx, md, totalLimit, opts...), nil // 降级全量
	}

	if lastDiff == "" {
		return argusctx.Prepare(ctx, md, totalLimit, opts...), nil // 无前置记录 → 全量
	}

	r.Log.Info("argus.runner.incremental_diff", "task", task.ID,
		"last_diff_chars", len(lastDiff))
	return argusctx.PrepareIncremental(ctx, md, lastDiff, totalLimit, opts...), nil
}

// loadRepoConfig 的包级实现（转发壳见原文件）。
func loadRepoConfig(r *Runner, ctx context.Context, pr *plugin.PRContext) *plugin.RepoConfig {
	branch, err := r.SDK.ResolveBranch(ctx, pr.Platform, pr.Owner, pr.Repo, pr.DefaultBranch)
	if err != nil {
		r.Log.Warn("argus.runner.repo_fetch_failed", "error", err.Error())
		return plugin.EmptyRepoConfig()
	}
	pr.DefaultBranch = branch
	rc, err := r.SDK.LoadRepoConfig(ctx, pr.Platform, pr.Owner, pr.Repo, branch)
	if err != nil {
		r.Log.Warn("argus.runner.repo_config_failed", "error", err.Error())
		return plugin.EmptyRepoConfig()
	}
	if warns := dispatch.ResolveRepoConfig(rc, r.Dispatcher.Registry()); len(warns) > 0 {
		for _, wn := range warns {
			r.Log.Warn("argus.runner.repo_config_warning", "warning", wn)
		}
	}
	return rc
}

// RepoGuideFor 的包级实现（转发壳见原文件）。
func repoGuideFor(r *Runner, ctx context.Context, platform, owner, repo, headSHA string) string {
	if r.SDK == nil || r.Cfg.RepoGuideOff || headSHA == "" {
		return ""
	}
	key := platform + "/" + owner + "/" + repo + "@" + headSHA
	if cached, _ := repoGuideCache.Get(ctx, key); cached != nil {
		return *cached
	}
	var sections []string
	content := r.repoGuideFile(ctx, platform, owner, repo, headSHA, ".argus/REVIEW.md", repoGuideMaxBytes)
	if content != "" {
		sections = append(sections, content)
	} else {
		r.Log.Debug("argus.runner.repo_guide_absent", "repo", owner+"/"+repo)
	}
	for _, path := range repoGuideAgentFiles {
		agent := r.repoGuideFile(ctx, platform, owner, repo, headSHA, path, repoGuideAgentMaxBytes)
		if agent != "" {
			r.Log.Info("argus.runner.agent_guide_loaded", "repo", owner+"/"+repo, "file", path)
			sections = append(sections, "## Agent 通用规范（来自 "+path+"）\n\n"+agent)
			break
		}
	}
	merged := strings.Join(sections, "\n\n")
	_ = repoGuideCache.Set(ctx, key, &merged)
	return merged
}

// repoGuideFile 的包级实现（转发壳见原文件）。
func repoGuideFile(r *Runner, ctx context.Context, platform, owner, repo, headSHA, path string, maxBytes int) string {
	raw, err := r.SDK.GetFileContent(ctx, platform, owner, repo, path, headSHA)
	if err != nil || strings.TrimSpace(raw) == "" {
		return ""
	}
	if len(raw) > maxBytes {
		// rune 安全截断：字节切分会腰斩多字节 UTF-8 出非法序列进 R3/R4 prompt。
		var trunc string
		trunc, _ = textutil.TruncRunes(raw, maxBytes/3) // rune≈3 字节，与旧字节预算同量级
		raw = trunc + "\n…（截断：" + path + " 超上限）"
	}
	r.Log.Info("argus.runner.repo_guide_loaded", "repo", owner+"/"+repo, "file", path, "bytes", len(raw))
	return plugin.EscapeReminderTags(raw)
}

// codeOwnersPaths CODEOWNERS 常规落点（git 官方惯例，依次探测，命中即止）。
var codeOwnersPaths = []string{".github/CODEOWNERS", "CODEOWNERS", "docs/CODEOWNERS"}

// codeOwnersCache CODEOWNERS 内容缓存（repo@sha → 原文；同 sha 多任务复用，
// 负缓存空串防反复打平台 API）。与 repoGuideCache 同范式。
var codeOwnersCache = datacache.NewLocalCache(datacache.LocalConfig[string]{MaxSize: 64})

// CodeOwnersFor G12：读被评审仓库的 CODEOWNERS @ head（平台 blob，常规三路径
// 依次探测）。缺失/失败返回空串（best-effort——没有 CODEOWNERS 是常态）。
func (r *Runner) CodeOwnersFor(ctx context.Context, platform, owner, repo, headSHA string) string {
	if r.SDK == nil || headSHA == "" {
		return ""
	}
	key := platform + "/" + owner + "/" + repo + "@" + headSHA
	if cached, _ := codeOwnersCache.Get(ctx, key); cached != nil {
		return *cached
	}
	var content string
	for _, p := range codeOwnersPaths {
		raw, err := r.SDK.GetFileContent(ctx, platform, owner, repo, p, headSHA)
		if err == nil && strings.TrimSpace(raw) != "" {
			content = raw
			r.Log.Info("argus.runner.codeowners_loaded", "repo", owner+"/"+repo, "file", p)
			break
		}
	}
	_ = codeOwnersCache.Set(ctx, key, &content)
	return content
}

// recordCodeOwners G12：CODEOWNERS × 变更路径 → 人工复核者，合并进任务
// artifacts（codeowners 键，JSON 数组字符串）。best-effort：解析/写入失败
// 只留日志，绝不阻断审查主流程。
func recordCodeOwners(r *Runner, ctx context.Context, task *storage.Task, pr *plugin.PRContext, diff *plugin.DiffContext) {
	if r.Store == nil || diff == nil || len(diff.Files) == 0 {
		return
	}
	raw := r.CodeOwnersFor(ctx, pr.Platform, pr.Owner, pr.Repo, pr.HeadSHA)
	if strings.TrimSpace(raw) == "" {
		return
	}
	paths := make([]string, 0, len(diff.Files))
	for _, f := range diff.Files {
		if f.Path != "" {
			paths = append(paths, f.Path)
		}
	}
	owners := codeowners.OwnersFor(codeowners.Parse(raw), paths)
	if len(owners) == 0 {
		return
	}
	encoded, err := json.Marshal(owners)
	if err != nil {
		r.Log.Warn("argus.runner.codeowners_marshal_failed", "task", task.ID, "error", err.Error())
		return
	}
	if err := r.Store.MergeTaskArtifacts(ctx, task.ID, map[string]string{
		plugin.ArtifactCodeOwners: string(encoded),
	}); err != nil {
		r.Log.Warn("argus.runner.codeowners_persist_failed", "task", task.ID, "error", err.Error())
		return
	}
	r.Log.Info("argus.runner.codeowners_assigned", "task", task.ID,
		"owners", strings.Join(owners, ","), "files", len(paths))
}
