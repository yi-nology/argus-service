// service_learns_impl.go —— service_learns.go 转发壳的包级实现（G5 透明面）。
// 流程与 fix-approvals 同族：校验 → 档位 → 仓库维度 → 存储 → 投影。
package service

import (
	"context"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yi-nology/argus/internal/learning"
	"github.com/yi-nology/argus/internal/storage"
)

// listLearnings 的包级实现。读侧档位 = read_repository（service_learns.go
// 选型注释）：requiredScope GET→read 档已由 BearerMiddleware 收口，仓库维度
// 走 AuthorizeRowFilter 行过滤（token 约束外仓库的行不可见——跨仓元数据泄露
// 的历史形态，P0-02）。过滤在行投影后做（limit 截断在过滤后，防约束内条目
// 被约束外条目挤出页）。
func listLearnings(s *Service, ctx context.Context, req LearningsListRequest) (any, int) {
	state := strings.TrimSpace(req.ReviewState)
	if state != "" && !learning.ReviewStateValid(state) && state != learning.ReviewPending {
		return learningsBadRequest("review_state 必须是 pending|approved|rejected")
	}
	limit := learningsListPage(req.Limit)
	rows, err := s.Store.ListLearnings(ctx, storage.LearningsFilter{
		Platform: strings.TrimSpace(req.Platform), Owner: strings.TrimSpace(req.Owner),
		Repo: strings.TrimSpace(req.Repo), ReviewState: state,
	})
	if err != nil {
		s.log().Error("argus.learnings.list_failed", "error", err.Error())
		return nil, http.StatusInternalServerError
	}
	rowFilter := s.AuthorizeRowFilter(ctx)
	out := &LearningsListData{Limit: limit, Items: []LearningItem{}}
	for i := range rows {
		if rowFilter != nil && !rowFilter(rows[i].Platform, rows[i].Owner, rows[i].Repo) {
			continue
		}
		if len(out.Items) >= limit {
			break
		}
		out.Items = append(out.Items, learningItemOf(rows[i]))
	}
	return out, http.StatusOK
}

// getLearningDetail 的包级实现。仓坐标先于查库判定（Authorize 用**请求**坐
// 标）：跨仓探测先吃 403，不靠 404/403 差异泄漏他仓条目存在性。
func getLearningDetail(s *Service, ctx context.Context, req LearningDetailRequest) (any, int) {
	key, platform, owner, repo := strings.TrimSpace(req.Key),
		strings.TrimSpace(req.Platform), strings.TrimSpace(req.Owner), strings.TrimSpace(req.Repo)
	if key == "" || platform == "" || owner == "" || repo == "" {
		return learningsBadRequest("key 与 platform/owner/repo 必填（pattern_key 不含仓库分量，明细须带仓坐标）")
	}
	if !s.Authorize(ctx, platform, owner, repo) {
		learningsDeny(s, ctx, "detail", platform+":"+owner+"/"+repo)
		return nil, http.StatusForbidden
	}
	entry, err := s.Store.GetLearning(ctx, platform, owner, repo, strings.TrimSpace(req.Plugin), key)
	if err != nil {
		s.log().Error("argus.learnings.detail_failed", "error", err.Error())
		return nil, http.StatusInternalServerError
	}
	if entry == nil {
		return nil, http.StatusNotFound
	}
	out := &LearningDetailData{Learning: learningItemOf(*entry)}
	prov, err := s.Store.ListLearningProvenance(ctx, platform, owner, repo,
		strings.TrimSpace(req.Plugin), key, learningProvenanceMax)
	if err != nil {
		// 溯源是 best-effort 附属面：反查失败不拖垮明细（主体数据已就位）。
		s.log().Warn("argus.learnings.provenance_failed", "error", err.Error())
		return out, http.StatusOK
	}
	for i := range prov {
		out.Provenance = append(out.Provenance, LearningProvenanceItem{
			Number: prov[i].Number, File: prov[i].File, Line: prov[i].Line,
			Sample:      prov[i].Sample,
			FirstSeenAt: unixSec(prov[i].FirstSeenAt), LastSeenAt: unixSec(prov[i].LastSeenAt),
		})
	}
	return out, http.StatusOK
}

// reviewLearning 的包级实现（审批写回）。顺序：参数 → 档位（admin 裁定面）
// → 仓库维度 → 存在性 → 写回 → 重读。写回不动计数列（记账面/信任面正交），
// rejected 即「不再降噪」的生效开关（消费侧 learning.FilterConsumable）。
func reviewLearning(s *Service, ctx context.Context, req LearningReviewRequest) (any, int) {
	key, platform, owner, repo := strings.TrimSpace(req.Key),
		strings.TrimSpace(req.Platform), strings.TrimSpace(req.Owner), strings.TrimSpace(req.Repo)
	state := strings.TrimSpace(req.State)
	note := strings.TrimSpace(req.Note)
	if key == "" || platform == "" || owner == "" || repo == "" {
		return learningsBadRequest("key 与 platform/owner/repo 必填（pattern_key 不含仓库分量）")
	}
	if !learning.ReviewStateValid(state) {
		return learningsBadRequest("state 必须是 approved|rejected（pending 是自动学习初始态，不是人工裁决目标）")
	}
	if utf8.RuneCountInString(note) > learningNoteMax {
		return learningsBadRequest("note 超长（≤255）")
	}
	if !learningsReviewAdmin(ctx) {
		learningsDeny(s, ctx, "review", key)
		return nil, http.StatusForbidden
	}
	if !s.Authorize(ctx, platform, owner, repo) {
		learningsDeny(s, ctx, "review.repo", platform+":"+owner+"/"+repo)
		return nil, http.StatusForbidden
	}
	plugin := strings.TrimSpace(req.Plugin)
	entry, err := s.Store.GetLearning(ctx, platform, owner, repo, plugin, key)
	if err != nil {
		s.log().Error("argus.learnings.review_lookup_failed", "error", err.Error())
		return nil, http.StatusInternalServerError
	}
	if entry == nil {
		return nil, http.StatusNotFound
	}
	at := time.Now().UTC()
	actor := learningsActor(ctx)
	affected, err := s.Store.SetLearningReview(ctx, platform, owner, repo, plugin, key,
		state, note, actor, at)
	if err != nil {
		s.log().Error("argus.learnings.review_write_failed", "error", err.Error())
		return nil, http.StatusInternalServerError
	}
	if s.Audit != nil {
		s.Audit.Log(auditLearningReview, "key", key,
			"repo", platform+":"+owner+"/"+repo, "plugin", plugin,
			"state", state, "affected", affected, "actor", actor,
			"token_fp", TokenFPFromContext(ctx))
	}
	fresh, err := s.Store.GetLearning(ctx, platform, owner, repo, plugin, key)
	if err != nil || fresh == nil {
		// 写回已落库，重读失败只降级返回最小确认（不把成功报成失败）。
		s.log().Warn("argus.learnings.review_reread_failed", "key", key)
		return &LearningReviewData{Learning: LearningItem{
			PatternKey: key, Platform: platform, Owner: owner, Repo: repo,
			Plugin: plugin, ReviewState: state, ReviewNote: note,
			ReviewedBy: actor, ReviewedAt: unixSec(at),
		}}, http.StatusOK
	}
	return &LearningReviewData{Learning: learningItemOf(*fresh)}, http.StatusOK
}

// learningItemOf 存储条目 → JSON 投影（时间 Unix 秒；零值审阅字段省略）。
func learningItemOf(e storage.LearningEntry) LearningItem {
	item := LearningItem{
		Platform: e.Platform, Owner: e.Owner, Repo: e.Repo, Plugin: e.Plugin,
		PatternKey: e.Pattern, PatternText: e.PatternText,
		Posted: e.Posted, Regret: e.Regret, Suppress: e.Suppress, Restore: e.Restore,
		Confidence: e.Confidence, Samples: e.Samples,
		ReviewState: e.ReviewState, ReviewNote: e.ReviewNote, ReviewedBy: e.ReviewedBy,
		FirstSeenAt: unixSec(e.FirstSeenAt), LastSeenAt: unixSec(e.LastSeenAt),
	}
	if !e.ReviewedAt.IsZero() {
		item.ReviewedAt = unixSec(e.ReviewedAt)
	}
	return item
}

// unixSec 时间 → Unix 秒（零值原样 0——JSON omitempty 语义）。
func unixSec(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}
