// service_feedback.go —— V15 误报反馈闭环（#350）：人工标注提交/查询/删除服务层。
//
// 分层：存储 FindingFeedback 账本（租户隔离 + 唯一键按仓+指纹聚合）+ 本层业务
// 校验/授权/审计；标注词表单源在 reviewintel.ValidLabel（与 benchmark 标注同词表）。
// 写面（提交/删除）admin 档 + Authorize 仓库授权 + 审计；读面 read 档 +
// AuthorizeRowFilter 行过滤（带仓库约束 token 不可见约束外行）。
package service

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/oagentkit/obs/audit"
	"github.com/yi-nology/argus/internal/reviewintel"
	"github.com/yi-nology/argus/internal/storage"
)

// FeedbackSubmitRequest POST /feedback 入参。
type FeedbackSubmitRequest struct {
	Platform  string `json:"platform"`
	Owner     string `json:"owner"`
	Repo      string `json:"repo"`
	Number    string `json:"number,omitempty"`
	TaskID    string `json:"task_id,omitempty"`
	FindingFP string `json:"finding_fp"`
	Bot       string `json:"bot,omitempty"`
	Harness   string `json:"harness,omitempty"`
	Label     string `json:"label"`
	Note      string `json:"note,omitempty"`
}

// FeedbackListRequest GET /feedback 过滤条件（query）。
type FeedbackListRequest struct {
	Platform string
	Owner    string
	Repo     string
	Label    string
	Bot      string
	Harness  string
	Limit    int
}

// FeedbackItem 对外反馈条目（不暴露 tenant_id）。
type FeedbackItem struct {
	ID        string `json:"id"`
	Platform  string `json:"platform"`
	Owner     string `json:"owner"`
	Repo      string `json:"repo"`
	Number    string `json:"number,omitempty"`
	TaskID    string `json:"task_id,omitempty"`
	FindingFP string `json:"finding_fp"`
	Bot       string `json:"bot,omitempty"`
	Harness   string `json:"harness,omitempty"`
	Label     string `json:"label"`
	Note      string `json:"note,omitempty"`
	Annotator string `json:"annotator,omitempty"`
	CreatedAt int64  `json:"created_at"`
	UpdatedAt int64  `json:"updated_at"`
}

// FeedbackListData 反馈清单响应载荷。
type FeedbackListData struct {
	Total int            `json:"total"`
	Items []FeedbackItem `json:"items"`
}

const (
	// feedbackErrAdmin 非 admin 档写面拒绝文案（与 attribution 同语义）。
	feedbackErrAdmin = "误报反馈写操作需 admin 档 token（反馈影响路由与评测统计），当前档位不足"
	// feedbackMaxNoteBytes note 上限（防大字段拖库）。
	feedbackMaxNoteBytes = 1000
	// feedbackErrRepoDenied 仓库授权拒绝文案（与 Authorizer 同源口径）。
	feedbackErrRepoDenied = "仓库不在 token 仓库约束范围内"
)

func feedbackBadRequest(msg string) (map[string]any, int) {
	return map[string]any{"error": msg}, http.StatusBadRequest
}

// feedbackItemOf 行 → 对外条目。
func feedbackItemOf(fb storage.FindingFeedback) FeedbackItem {
	return FeedbackItem{
		ID: fb.ID, Platform: fb.Platform, Owner: fb.Owner, Repo: fb.Repo,
		Number: fb.Number, TaskID: fb.TaskID, FindingFP: fb.FindingFP,
		Bot: fb.Bot, Harness: fb.Harness, Label: fb.Label, Note: fb.Note,
		Annotator: fb.Annotator,
		CreatedAt: unixSec(fb.CreatedAt), UpdatedAt: unixSec(fb.UpdatedAt),
	}
}

// feedbackActor 标注人身份：会话用户名优先，回落 token 指纹（与 learningsActor 同源）。
func feedbackActor(ctx context.Context) string {
	if username, _, ok := SessionFromContext(ctx); ok && username != "" {
		return username
	}
	if fp := TokenFPFromContext(ctx); fp != "" {
		return "fp:" + fp
	}
	return "unknown"
}

// validateFeedbackSubmit 入参校验（路径安全 + 指纹短码 + 标注词表 + 长度边界）。
func validateFeedbackSubmit(req FeedbackSubmitRequest) error {
	if req.Platform == "" {
		return errors.New("platform 不能为空")
	}
	if req.Owner == "" || req.Repo == "" {
		return errors.New("owner/repo 不能为空")
	}
	if !isPlatformPath(req.Owner) || !isPlatformPath(req.Repo) {
		return errors.New("owner/repo 含非法字符")
	}
	if len(req.FindingFP) < 6 || len(req.FindingFP) > 64 {
		return errors.New("finding_fp 须为报告中的指纹短码（6-64 位）")
	}
	if req.Number != "" && (!isDigits(req.Number) || len(req.Number) > 10) {
		return errors.New("number 必须为纯数字 PR 序号")
	}
	if !reviewintel.ValidLabel(req.Label) {
		return errors.New("label 非法（词表 " + strings.Join(reviewintel.LabelKeys(), "|") + "）")
	}
	if len(req.Note) > feedbackMaxNoteBytes {
		return errors.New("note 过长（上限 1000 字节）")
	}
	return nil
}

// SubmitFindingFeedback 提交/更新一条人工误报标注（admin + 仓库授权 + 审计）。
// 同租户+仓+指纹唯一：重复提交为覆盖更新（改标/补注）。
func (s *Service) SubmitFindingFeedback(ctx context.Context, req FeedbackSubmitRequest) (any, int) {
	return submitFindingFeedback(s, ctx, req)
}

// submitFindingFeedback 的包级实现（Service 实质方法数受 archcheck 阈值约束）。
func submitFindingFeedback(s *Service, ctx context.Context, req FeedbackSubmitRequest) (any, int) {
	if ScopeFromContext(ctx) != "admin" {
		authzDeniedMetric(ctx, "feedback.submit")
		return map[string]any{"error": feedbackErrAdmin}, http.StatusForbidden
	}
	req.Platform = strings.TrimSpace(req.Platform)
	req.Owner = strings.TrimSpace(req.Owner)
	req.Repo = strings.TrimSpace(req.Repo)
	req.Number = strings.TrimSpace(req.Number)
	req.TaskID = strings.TrimSpace(req.TaskID)
	req.FindingFP = strings.TrimSpace(req.FindingFP)
	req.Bot = strings.TrimSpace(req.Bot)
	req.Harness = strings.TrimSpace(req.Harness)
	req.Label = strings.TrimSpace(req.Label)
	req.Note = strings.TrimSpace(req.Note)
	if err := validateFeedbackSubmit(req); err != nil {
		return feedbackBadRequest(err.Error())
	}
	if !s.Authorize(ctx, req.Platform, req.Owner, req.Repo) {
		authzDeniedMetric(ctx, "feedback.submit")
		return map[string]any{"error": feedbackErrRepoDenied}, http.StatusForbidden
	}
	fb := &storage.FindingFeedback{
		Platform: req.Platform, Owner: req.Owner, Repo: req.Repo, Number: req.Number,
		TaskID: req.TaskID, FindingFP: req.FindingFP, Bot: req.Bot, Harness: req.Harness,
		Label: req.Label, Note: req.Note, Annotator: feedbackActor(ctx),
	}
	if err := s.Store.UpsertFindingFeedback(ctx, fb); err != nil {
		s.log().Error("argus.feedback.submit_failed", "error", err.Error())
		return map[string]any{"error": "反馈写入失败"}, http.StatusInternalServerError
	}
	s.Audit.Log(audit.Action("feedback.submitted"), "platform", fb.Platform, "owner", fb.Owner,
		"repo", fb.Repo, "finding_fp", fb.FindingFP, "label", fb.Label, "bot", fb.Bot,
		"token_fp", TokenFPFromContext(ctx))
	return map[string]any{"feedback": feedbackItemOf(*fb)}, http.StatusOK
}

// ListFindingFeedback 反馈清单（read 档；仓库三元组给定时 Authorize，未给定时行过滤）。
func (s *Service) ListFindingFeedback(ctx context.Context, req FeedbackListRequest) (any, int) {
	return listFindingFeedback(s, ctx, req)
}

// listFindingFeedback 的包级实现。
func listFindingFeedback(s *Service, ctx context.Context, req FeedbackListRequest) (any, int) {
	platform, owner, repo := strings.TrimSpace(req.Platform), strings.TrimSpace(req.Owner), strings.TrimSpace(req.Repo)
	label := strings.TrimSpace(req.Label)
	if label != "" && !reviewintel.ValidLabel(label) {
		return feedbackBadRequest("label 非法（词表 " + strings.Join(reviewintel.LabelKeys(), "|") + "）")
	}
	anyRepo := platform != "" || owner != "" || repo != ""
	if anyRepo && (platform == "" || owner == "" || repo == "") {
		return feedbackBadRequest("platform/owner/repo 需同时提供或整体省略")
	}
	if platform != "" && !s.Authorize(ctx, platform, owner, repo) {
		authzDeniedMetric(ctx, "feedback.list")
		return map[string]any{"error": feedbackErrRepoDenied}, http.StatusForbidden
	}
	rows, err := s.Store.ListFindingFeedback(ctx, storage.FeedbackFilter{
		Platform: platform, Owner: owner, Repo: repo, Label: label,
		Bot: strings.TrimSpace(req.Bot), Harness: strings.TrimSpace(req.Harness), Limit: req.Limit,
	})
	if err != nil {
		s.log().Error("argus.feedback.list_failed", "error", err.Error())
		return map[string]any{"error": "反馈查询失败"}, http.StatusInternalServerError
	}
	rowFilter := s.AuthorizeRowFilter(ctx)
	out := FeedbackListData{Items: []FeedbackItem{}}
	for i := range rows {
		if rowFilter != nil && !rowFilter(rows[i].Platform, rows[i].Owner, rows[i].Repo) {
			continue
		}
		out.Items = append(out.Items, feedbackItemOf(rows[i]))
	}
	out.Total = len(out.Items)
	return out, http.StatusOK
}

// DeleteFindingFeedback 删除一条反馈（admin + 条目仓库 Authorize + 审计）。
func (s *Service) DeleteFindingFeedback(ctx context.Context, id string) (any, int) {
	return deleteFindingFeedback(s, ctx, id)
}

// deleteFindingFeedback 的包级实现。
func deleteFindingFeedback(s *Service, ctx context.Context, id string) (any, int) {
	if ScopeFromContext(ctx) != "admin" {
		authzDeniedMetric(ctx, "feedback.delete")
		return map[string]any{"error": feedbackErrAdmin}, http.StatusForbidden
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return feedbackBadRequest("反馈 id 不能为空")
	}
	fb, err := s.Store.GetFindingFeedback(ctx, id)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return map[string]any{"error": "反馈不存在"}, http.StatusNotFound
		}
		s.log().Error("argus.feedback.delete_lookup_failed", "error", err.Error())
		return map[string]any{"error": "反馈查询失败"}, http.StatusInternalServerError
	}
	if !s.Authorize(ctx, fb.Platform, fb.Owner, fb.Repo) {
		authzDeniedMetric(ctx, "feedback.delete")
		return map[string]any{"error": feedbackErrRepoDenied}, http.StatusForbidden
	}
	deleted, err := s.Store.DeleteFindingFeedback(ctx, id)
	if err != nil {
		s.log().Error("argus.feedback.delete_failed", "error", err.Error())
		return map[string]any{"error": "反馈删除失败"}, http.StatusInternalServerError
	}
	if !deleted {
		return map[string]any{"error": "反馈不存在"}, http.StatusNotFound
	}
	s.Audit.Log(audit.Action("feedback.deleted"), "platform", fb.Platform, "owner", fb.Owner,
		"repo", fb.Repo, "finding_fp", fb.FindingFP, "id", id, "token_fp", TokenFPFromContext(ctx))
	return map[string]any{"deleted": true, "id": id}, http.StatusOK
}
