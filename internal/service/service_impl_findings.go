// service_impl_findings.go —— 意见治理台包级实现（转发壳见 service_findings.go）。
// 读面纪律：平台装配校验 → 仓库三元组词法 → 仓库维度授权 → 状态词表 →
// limit 钳制 → 列表 + 计数单源。注释与 repo_settings 读面同口径。

package service

import (
	"context"
	"github.com/yi-nology/argus/internal/domain"
	"net/http"
	"time"

	"github.com/yi-nology/argus/internal/storage"
)

const (
	defaultListFindingsLimit = 100
	maxListFindingsLimit     = 500
)

// unixOrZero 零值时间返回 0（gorm 未写入时间列时避免 1 年负时间戳）。
func unixOrZero(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

// listFindings 的包级实现（转发壳见 service_findings.go）。
func listFindings(s *Service, ctx context.Context, platform, owner, repo, status string, limit int) (map[string]any, int) {
	// 参数先于装配判定（#140）：裸查询（缺坐标）此前报「platform 未在部署装配」
	// ——把缺参误诊成未配置，运维会去找不存在的 ARGUS_PLATFORM_*。
	if platform == "" || owner == "" || repo == "" {
		return map[string]any{"error": "需要 platform/owner/repo 参数（findings 按仓查询，不支持裸查询）"}, http.StatusBadRequest
	}
	platform, _, ok := s.requirePlatform(platform)
	if !ok {
		return platformNotConfiguredErr(platform), http.StatusBadRequest
	}
	if err := validateRepoSettingsIdentity(platform, owner, repo); err != nil {
		return map[string]any{"error": err.Error()}, http.StatusBadRequest
	}
	switch status {
	case "", storage.PrintOpen, storage.PrintSuppressed:
	default:
		return map[string]any{"error": "status 只支持 open|suppressed（空=全部）"}, http.StatusBadRequest
	}
	if !s.Authorize(ctx, platform, owner, repo) {
		authzDeniedMetric(ctx, "/findings")
		return map[string]any{"error": ErrAuthzDenied.Error()}, http.StatusForbidden
	}
	if limit <= 0 {
		limit = defaultListFindingsLimit
	}
	if limit > maxListFindingsLimit {
		limit = maxListFindingsLimit
	}

	rows, err := s.Store.ListPrintsByRepo(ctx, platform, owner, repo, status, limit)
	if err != nil {
		s.log().Error("argus.api.list_findings_failed", "repo", owner+"/"+repo, "error", err.Error())
		return map[string]any{"error": "查询失败"}, http.StatusInternalServerError
	}
	summary, err := s.Store.PrintRepoSummary(ctx, platform, owner, repo)
	if err != nil {
		// 计数失败不阻断清单：返回空计数并标注，前端仍可操作。
		s.log().Warn("argus.api.list_findings_summary_failed", "repo", owner+"/"+repo, "error", err.Error())
		summary = storage.PrintRepoSummary{}
	}

	items := make([]map[string]any, 0, len(rows))
	for _, r := range rows {
		items = append(items, map[string]any{
			"platform":      r.Platform,
			"owner":         r.Owner,
			"repo":          r.Repo,
			"number":        r.Number,
			"fingerprint":   r.Print,
			"file":          r.File,
			"line":          r.Line,
			"severity":      r.Severity,
			"comment":       r.Comment,
			"status":        r.Status,
			"plugin":        r.Plugin,
			"times_seen":    r.TimesSeen,
			"regret_count":  r.RegretCount,
			"first_seen_at": unixOrZero(r.FirstSeenAt),
			"last_seen_at":  unixOrZero(r.LastSeenAt),
			// 增量重审（G1）：新鲜度与锚点提交，回答「这条是针对哪个提交报的、
			// 最近一轮还看没看见」。
			"staleness":  r.Staleness,
			"anchor_sha": r.AnchorSHA,
			// 建议采纳回流（G3）：处置归因（""|addressed|ignored），与
			// status/staleness 三者正交——词表常量单源，不手抄字面量。
			"resolution": r.Resolution,
		})
	}
	// 处置归因计数（G3）：独立查询（不并进 PrintRepoSummary——那张单子在
	// prints.go，本文件不动它）；失败降级零计数，不阻断清单。
	rc, rcErr := s.Store.PrintResolutionCounts(ctx, platform, owner, repo)
	if rcErr != nil {
		s.log().Warn("argus.api.list_findings_resolution_failed", "repo", owner+"/"+repo, "error", rcErr.Error())
		rc = storage.ResolutionCounts{}
	}
	return map[string]any{
		"platform": platform,
		"owner":    owner,
		"repo":     repo,
		"status":   status,
		"limit":    limit,
		"findings": items,
		"counts": map[string]int64{
			"total":      summary.Total,
			"open":       summary.Open,
			"suppressed": summary.Suppressed,
			// 键名即新鲜度/处置词表（domain.PrintStaleStale / storage.Resolution*），
			// 不手抄字面量。
			domain.PrintStaleStale:      summary.Stale,
			storage.ResolutionAddressed: rc.Addressed,
			storage.ResolutionIgnored:   rc.Ignored,
		},
		// v8.5.2 治理决策辅助：严重度分布 + 噪声最高文件（仓内全量，非当前页）。
		"severity_counts": summary.BySeverity,
		"top_files":       summary.TopFiles,
	}, http.StatusOK
}
