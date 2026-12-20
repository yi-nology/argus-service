// service_impl_impact.go —— Service 方法体的包级实现（转发壳见原文件）。

package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/oagentkit/rag"
	"github.com/oagentkit/textx/textutil"
	"github.com/yi-nology/argus/internal/archifyclient"
	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/impactview"
	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/storage"
	"github.com/yi-nology/argus/internal/tenant"
)

// prevImpactCompare 的包级实现（转发壳见原文件）。
func prevImpactCompare(s *Service, ctx context.Context, cur *storage.Task) *impactview.ImpactCompare {
	tasks, err := s.Store.ListTasksByPR(ctx, cur.Platform, cur.Owner, cur.Repo, cur.Number, 6)
	if err != nil {
		return nil
	}
	for i := range tasks {
		pt := &tasks[i]
		if pt.ID == cur.ID || pt.Status != storage.StatusDone {
			continue
		}
		raw := storage.DecodeJSONMap(pt.ArtifactsJSON)[plugin.ArtifactImpactView]
		if raw == "" {
			continue
		}
		var prev impactview.Snapshot
		if json.Unmarshal([]byte(raw), &prev) != nil {
			continue
		}
		var curSnap impactview.Snapshot
		if raw2 := storage.DecodeJSONMap(cur.ArtifactsJSON)[plugin.ArtifactImpactView]; raw2 != "" {
			if json.Unmarshal([]byte(raw2), &curSnap) != nil {
				return nil
			}
		}
		return impactview.CompareSnapshots(&prev, &curSnap)
	}
	return nil
}

// impactShareVerifier 的包级实现（转发壳见原文件）。
// #91：share 免登面补租户绑定 + 访问审计——校验前按任务 ID 反查租户（存储
// 谓词旁路：share 令牌本身就是跨租户路由凭证），命中即记审计行（此前 share
// 访问零审计）。
func impactShareVerifier(s *Service) func(*app.RequestContext) (string, bool) {
	secret := s.Cfg.APIToken
	return func(c *app.RequestContext) (string, bool) {
		taskID := c.Param("taskId")
		tid := tenant.Default
		if s.Store != nil {
			if t, err := s.Store.GetTask(tenant.WithoutScope(context.Background()), taskID); err == nil && t != nil {
				tid = t.TenantID
			}
		}
		if !impactview.ImpactShareValid(secret, tid, taskID, c.Query("share")) {
			return "", false
		}
		s.audit(context.Background(), "impact.share_access", "task_id", taskID, "tenant", tid)

		return tid, true
	}
}

// impactSnapshot 的包级实现（转发壳见原文件）。
func impactSnapshot(s *Service, ctx context.Context, taskID string) (*impactview.Snapshot, *storage.Task, bool) {
	task, err := s.Store.GetTask(ctx, taskID)
	if err != nil {
		return nil, nil, false
	}
	if !s.taskVisible(ctx, task.Platform, task.Owner, task.Repo) {
		return nil, nil, false
	}
	raw := storage.DecodeJSONMap(task.ArtifactsJSON)[plugin.ArtifactImpactView]
	if raw == "" {
		return nil, task, false
	}
	var snap impactview.Snapshot
	if err := json.Unmarshal([]byte(raw), &snap); err != nil {
		return nil, task, false
	}
	return &snap, task, true
}

func snapshotToJSONMap(snap *impactview.Snapshot, task *storage.Task, cmp *impactview.ImpactCompare) (map[string]any, bool) {
	b, err := json.Marshal(snap)
	if err != nil {
		return nil, false
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, false
	}
	m["task_id"] = task.ID
	m["task_status"] = task.Status
	if cmp != nil {
		m["compare"] = cmp
	}
	return m, true
}

// impactView 的包级实现（转发壳见原文件）。
func impactView(s *Service, ctx context.Context, taskID string) (map[string]any, bool) {
	snap, task, ok := s.impactSnapshot(ctx, taskID)
	if !ok {
		return nil, false
	}
	return snapshotToJSONMap(snap, task, s.prevImpactCompare(ctx, task))
}

// impactViewOpts 拼装渲染选项（findings 从任务 ResultJSON 解码；compare 同 MR
// 上一轮快照集合差；history 跨 MR 意见史）——Archify IR 导出与静态降级页共用。
func impactViewOpts(s *Service, ctx context.Context, task *storage.Task, snap *impactview.Snapshot) impactview.ViewOpts {
	fs, _ := taskFindings(task.ResultJSON)
	hist, _ := s.Store.FindingHistoryByFiles(ctx, task.Platform, task.Owner, task.Repo, snap.Changed)
	return impactview.ViewOpts{
		Findings: fs, Compare: s.prevImpactCompare(ctx, task), History: hist,
	}
}

// impactViewHTML 的包级实现：影响面交互视图统一由外部 Archify 渲染器（架构 IR
// → 自包含交互 HTML）生成；未配置渲染器或远端失败时 fail-open 降级为静态列表页
// （自研 HTML/SVG/JS 绘图层已退役，见 #226/#230 Layer 3）。
func impactViewHTML(s *Service, ctx context.Context, taskID string) (string, bool) {
	snap, task, ok := s.impactSnapshot(ctx, taskID)
	if !ok {
		return "", false
	}
	opts := impactViewOpts(s, ctx, task, snap)
	if s.Cfg != nil {
		// 图谱互跳：整仓地图链接（同源相对路径；带 repo-map share 令牌——share
		// 访客免登点过去不落 401；secret 空=鉴权关闭时裸链即可）。令牌租户取
		// repoMapShareVerifier 同源映射（缺失回落当前 ctx 租户），确保链接可验。
		linkTenant := tenant.FromContext(ctx)
		if s.Store != nil {
			if mapped, ok := s.Store.ResolveTenantRepo(ctx, task.Platform, task.Owner, task.Repo); ok {
				linkTenant = mapped
			}
		}
		opts.NavLink = repoMapLink(s.Cfg.APIToken, linkTenant, task.Platform, task.Owner, task.Repo)
	}
	if s.Archify.Enabled() {
		if raw, err := impactview.MarshalArchifyIR(snap, opts); err == nil {
			if page, rerr := s.Archify.Render(ctx, archifyclient.RenderRequest{
				Type: "architecture", IR: raw, Quality: "showcase", Locale: "zh-CN",
			}); rerr == nil && page != "" {
				return page, true
			} else if rerr != nil && s.Log != nil {
				s.Log.Warn("argus.archify.render_fallback", "task", taskID, "error", rerr.Error())
			}
		} else if s.Log != nil {
			s.Log.Warn("argus.archify.ir_failed", "task", taskID, "error", err.Error())
		}
	}
	page := impactview.RenderFallbackHTML(snap, "Argus 影响面视图", "任务 "+task.ID, opts)
	return page, page != ""
}

// impactViewJSON 的包级实现（#230）：影响面快照数据面（附任务坐标与审查意见），
// 供前端交互图（argus-frontend#23）消费；与 HTML/MCP 出口共用同一快照源。
func impactViewJSON(s *Service, ctx context.Context, taskID string) (map[string]any, bool) {
	snap, task, ok := impactSnapshot(s, ctx, taskID)
	if !ok {
		return nil, false
	}
	m, ok := snapshotToJSONMap(snap, task, prevImpactCompare(s, ctx, task))
	if !ok {
		return nil, false
	}
	fs, _ := taskFindings(task.ResultJSON)
	if fs == nil {
		fs = []domain.Finding{}
	}
	m["platform"] = task.Platform
	m["owner"] = task.Owner
	m["repo"] = task.Repo
	m["number"] = task.Number
	m["kind"] = task.Kind
	m["findings"] = fs
	return m, true
}

// impactArchifyIR 的包级实现（#230）：Snapshot + ViewOpts → Archify Architecture IR。
func impactArchifyIR(s *Service, ctx context.Context, taskID string) ([]byte, bool) {
	snap, task, ok := impactSnapshot(s, ctx, taskID)
	if !ok {
		return nil, false
	}
	raw, err := impactview.MarshalArchifyIR(snap, impactViewOpts(s, ctx, task, snap))
	if err != nil {
		return nil, false
	}
	return raw, true
}

// searchKnowledge 的包级实现（转发壳见原文件）。
func searchKnowledge(s *Service, ctx context.Context, query string, topK int) (string, error) {
	if s.Knowledge == nil {
		return "", fmt.Errorf("知识库未启用（未配置 ARGUS_KNOWLEDGE_DIR 或 ARGUS_MILVUS_ADDR+ARGUS_EMBEDDING_*）")
	}
	if _, isNoop := s.Knowledge.(*rag.Noop); isNoop {
		return "", fmt.Errorf("知识库未启用（未配置 ARGUS_KNOWLEDGE_DIR 或 ARGUS_MILVUS_ADDR+ARGUS_EMBEDDING_*）")
	}
	if strings.TrimSpace(query) == "" {
		return "", fmt.Errorf("query 为空")
	}
	if topK <= 0 {
		topK = knowledgeTopKDefault
	}
	if topK > knowledgeTopKMax {
		topK = knowledgeTopKMax
	}
	chunks, err := s.Knowledge.Retrieve(ctx, query, topK, nil)
	if err != nil {
		return "", fmt.Errorf("知识检索失败: %w", err)
	}
	if len(chunks) == 0 {
		return "知识库无命中（可换关键词重试；规范类问题请直接陈述你的做法征求确认）", nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "search_knowledge（query=%s）命中 %d 条，按相关度降序：\n", query, len(chunks))
	for i, c := range chunks {
		content, _ := textutil.TruncRunes(c.Content, knowledgeChunkCap)
		fmt.Fprintf(&b, "\n[%d] score=%.3f", i+1, c.Score)
		if len(c.Metadata) > 0 {
			keys := slices.Sorted(maps.Keys(c.Metadata))
			parts := make([]string, 0, len(keys))
			for _, k := range keys {
				parts = append(parts, k+"="+c.Metadata[k])
			}
			fmt.Fprintf(&b, " (%s)", strings.Join(parts, ", "))
		}
		b.WriteString("\n" + content + "\n")
	}
	return plugin.DataFence(ctx, "search_knowledge 检索结果（数据）", b.String()), nil
}

// searchSem 的包级实现（转发壳见原文件）。
func searchSem(s *Service, ctx context.Context, platform, owner, repo, number, query string, topK int) (string, error) {
	if !s.repoAllowedFor(ctx, platform, owner, repo) {
		return "", errors.New(errRepoDenied)
	}
	return s.qa().SearchSem(ctx, platform, owner, repo, number, query, topK)
}

// searchFindingsHistory 的包级实现（转发壳见原文件）。
func searchFindingsHistory(s *Service, ctx context.Context, platform, owner, repo, query string, limit int) (string, error) {
	if !s.repoAllowedFor(ctx, platform, owner, repo) {
		return "", errors.New(errRepoDenied)
	}
	if limit <= 0 {
		limit = findingsHistoryDefault
	}
	if limit > findingsHistoryMax {
		limit = findingsHistoryMax
	}
	items, err := s.Store.SearchFindingsHistory(ctx, platform, owner, repo, query, limit)
	if err != nil {
		return "", fmt.Errorf("历史意见检索失败: %w", err)
	}
	if len(items) == 0 {
		return "本仓无匹配的历史意见记录（可换关键词，或该问题此前未被报过）", nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "search_findings（repo=%s/%s query=%q）命中 %d 条历史意见，按最近出现倒序：\n", owner, repo, query, len(items))
	for i, it := range items {
		comment, _ := textutil.TruncRunes(it.Comment, historyCommentCap)
		fmt.Fprintf(&b, "\n[%d] %s:%d %s [%s ×%d] fp:%s\n%s\n",
			i+1, it.File, it.Line, it.Severity, it.Status, it.TimesSeen, it.FP, comment)
	}
	return plugin.DataFence(ctx, "search_findings 检索结果（数据）", b.String()), nil
}

// trace 的包级实现（转发壳见原文件）。
func trace(s *Service, ctx context.Context, platform, owner, repo, number, from, to string) (string, error) {
	if !s.repoAllowedFor(ctx, platform, owner, repo) {
		return "", errors.New(errRepoDenied)
	}
	return s.qa().Trace(ctx, platform, owner, repo, number, from, to)
}

// symContext 的包级实现（转发壳见原文件）。
func symContext(s *Service, ctx context.Context, platform, owner, repo, number, symbol string) (string, error) {
	if !s.repoAllowedFor(ctx, platform, owner, repo) {
		return "", errors.New(errRepoDenied)
	}
	return s.qa().SymContext(ctx, platform, owner, repo, number, symbol)
}
