// service_impl_reviewbot_binding.go —— Bot ↔ 仓库绑定（V12-b）。
package service

import (
	"context"
	"errors"
	"net/http"
	"strings"

	argus "github.com/yi-nology/argus/biz/model/argus"
	"github.com/yi-nology/argus/internal/bot"
	"github.com/yi-nology/argus/internal/storage"
)

func bindReviewBot(s *Service, ctx context.Context, botID, platform, owner, repo string, priority int) (any, int) {
	if !canManage(ctx) {
		reviewBotAdminDeny(s, ctx, "bind", botID)
		return apiErr("需要平台管理权（admin）"), http.StatusForbidden
	}
	platform, owner, repo = strings.TrimSpace(platform), strings.TrimSpace(owner), strings.TrimSpace(repo)
	if platform == "" || owner == "" || repo == "" {
		return apiErr("platform/owner/repo 不能为空"), http.StatusBadRequest
	}
	if strings.ContainsAny(platform+owner+repo, " \t\r\n") || strings.Contains(owner, "/") || strings.Contains(repo, "/") {
		return apiErr("platform/owner/repo 含非法字符"), http.StatusBadRequest
	}
	if !s.Authorize(ctx, platform, owner, repo) {
		authzDeniedMetric(ctx, "/bots/bindings")
		return apiErr(ErrAuthzDenied.Error()), http.StatusForbidden
	}
	rb, err := s.Store.GetReviewBot(ctx, botID)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return apiErr("ReviewBot 不存在"), http.StatusNotFound
		}
		return apiErr("查询 ReviewBot 失败（内部错误）"), http.StatusInternalServerError
	}
	if rb.Status != bot.StatusPublished || rb.CurrentVersion == 0 {
		return apiErr("Bot 尚未发布，请先发布版本再绑定"), http.StatusConflict
	}
	// V12 设计 §11.1：triggers 全空 = 永不触发。绑定一个永不触发的 Bot
	// 是静默空转，明确拒绝（运行配置以当前发布版本快照为准）。
	snap, err := s.Store.GetReviewBotVersion(ctx, rb.ID, rb.CurrentVersion)
	if err != nil {
		return apiErr("读取 Bot 当前版本失败（内部错误）"), http.StatusInternalServerError
	}
	cfg, err := bot.ParseConfig([]byte(snap.ConfigJSON))
	if err != nil {
		return apiErr("Bot 当前版本配置非法：" + err.Error()), http.StatusConflict
	}
	cfg.Normalize()
	if len(cfg.Triggers.Paths) == 0 && len(cfg.Triggers.Labels) == 0 && len(cfg.Triggers.Events) == 0 {
		return apiErr("Bot triggers 全空（按设计永不触发），请先配置 paths/labels/events 并发布再绑定"), http.StatusConflict
	}
	// V13-a：工作流与 Bot 绑定互斥（同仓已绑 workflow 时拒绝 Bot 绑定）。
	if rows, err := s.Store.ListReviewWorkflowBindingsForRepo(ctx, platform, owner, repo); err != nil {
		return apiErr("查询工作流绑定失败（内部错误）"), http.StatusInternalServerError
	} else if len(rows) > 0 {
		return apiErr("该仓库已绑定 Review Workflow，工作流与 Bot 绑定互斥（请先解绑工作流）"), http.StatusConflict
	}
	binding := &storage.ReviewBotBinding{
		BotID:     rb.ID,
		Platform:  platform,
		Owner:     owner,
		Repo:      repo,
		Enabled:   true,
		Priority:  priority,
		CreatedBy: TokenFPFromContext(ctx),
	}
	if err := s.Store.UpsertReviewBotBinding(ctx, binding); err != nil {
		s.log().Error("argus.reviewbot.bind_failed", "bot_id", botID, "error", err.Error())
		return apiErr("绑定 ReviewBot 失败（内部错误）"), http.StatusInternalServerError
	}
	if s.Audit != nil {
		s.audit(ctx, "reviewbot.bind", "bot_id", botID, "repo", platform+":"+owner+"/"+repo, "priority", priority)
	}
	return &argus.BindReviewBotResponse{Binding: toIDLReviewBotBinding(binding)}, http.StatusOK
}

func unbindReviewBot(s *Service, ctx context.Context, botID, platform, owner, repo string) (any, int) {
	if !canManage(ctx) {
		reviewBotAdminDeny(s, ctx, "unbind", botID)
		return apiErr("需要平台管理权（admin）"), http.StatusForbidden
	}
	platform, owner, repo = strings.TrimSpace(platform), strings.TrimSpace(owner), strings.TrimSpace(repo)
	if platform == "" || owner == "" || repo == "" {
		return apiErr("platform/owner/repo 不能为空"), http.StatusBadRequest
	}
	if !s.Authorize(ctx, platform, owner, repo) {
		authzDeniedMetric(ctx, "/bots/bindings")
		return apiErr(ErrAuthzDenied.Error()), http.StatusForbidden
	}
	if err := s.Store.DeleteReviewBotBinding(ctx, botID, platform, owner, repo); err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return apiErr("绑定不存在"), http.StatusNotFound
		}
		s.log().Error("argus.reviewbot.unbind_failed", "bot_id", botID, "error", err.Error())
		return apiErr("解除绑定失败（内部错误）"), http.StatusInternalServerError
	}
	if s.Audit != nil {
		s.audit(ctx, "reviewbot.unbind", "bot_id", botID, "repo", platform+":"+owner+"/"+repo)
	}
	return &argus.DeleteReviewBotBindingResponse{Deleted: true}, http.StatusOK
}

func listReviewBotBindings(s *Service, ctx context.Context, botID string) (any, int) {
	if strings.TrimSpace(botID) == "" {
		return apiErr("botId 不能为空"), http.StatusBadRequest
	}
	if _, err := s.Store.GetReviewBot(ctx, botID); err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return apiErr("ReviewBot 不存在"), http.StatusNotFound
		}
		return apiErr("查询 ReviewBot 失败（内部错误）"), http.StatusInternalServerError
	}
	rows, err := s.Store.ListReviewBotBindings(ctx, botID)
	if err != nil {
		return apiErr("查询绑定失败（内部错误）"), http.StatusInternalServerError
	}
	filter := s.AuthorizeRowFilter(ctx)
	if filter != nil {
		authzDeniedMetric(ctx, "/bots/bindings")
	}
	out := &argus.ListReviewBotBindingsResponse{Bindings: make([]*argus.ReviewBotBinding, 0, len(rows))}
	for i := range rows {
		if filter != nil && !filter(rows[i].Platform, rows[i].Owner, rows[i].Repo) {
			continue
		}
		out.Bindings = append(out.Bindings, toIDLReviewBotBinding(&rows[i]))
	}
	return out, http.StatusOK
}
