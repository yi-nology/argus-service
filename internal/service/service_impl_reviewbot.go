// service_impl_reviewbot.go —— ReviewBot CRUD 包级实现（V12-a）。
package service

import (
	"context"
	"errors"
	"net/http"
	"strings"

	argus "github.com/yi-nology/argus/biz/model/argus"
	"github.com/yi-nology/argus/internal/storage"
)

func createReviewBot(s *Service, ctx context.Context, body []byte) (any, int) {
	if !canManage(ctx) {
		reviewBotAdminDeny(s, ctx, "create", "")
		return apiErr("需要平台管理权（admin）"), http.StatusForbidden
	}
	cfg, err := reviewBotParseConfig(body)
	if err != nil {
		return apiErr(err.Error()), http.StatusBadRequest
	}
	if status, msg := reviewBotValidateHarness(s, ctx, cfg); status != 0 {
		return apiErr(msg), status
	}
	actor := TokenFPFromContext(ctx)
	rb := reviewBotStorageFromConfig(cfg, actor)
	if err := s.Store.CreateReviewBot(ctx, rb); err != nil {
		if errors.Is(err, storage.ErrConflict) {
			return apiErr("slug 已被占用（同租户 Bot 或已删除 Bot 的历史保留）"), http.StatusConflict
		}
		s.log().Error("argus.reviewbot.create_failed", "error", err.Error())
		return apiErr("创建 ReviewBot 失败（内部错误）"), http.StatusInternalServerError
	}
	if s.Audit != nil {
		s.audit(ctx, "reviewbot.create", "bot_id", rb.ID, "slug", rb.Slug, "harness", rb.Harness)
	}
	dto, err := toIDLReviewBot(rb)
	if err != nil {
		s.log().Error("argus.reviewbot.project_failed", "bot_id", rb.ID, "error", err.Error())
		return apiErr("创建成功但读取配置失败（内部错误）"), http.StatusInternalServerError
	}
	return &argus.CreateReviewBotResponse{Bot: dto}, http.StatusOK
}

func updateReviewBot(s *Service, ctx context.Context, botID string, body []byte) (any, int) {
	if !canManage(ctx) {
		reviewBotAdminDeny(s, ctx, "update", botID)
		return apiErr("需要平台管理权（admin）"), http.StatusForbidden
	}
	if strings.TrimSpace(botID) == "" {
		return apiErr("botId 不能为空"), http.StatusBadRequest
	}
	rb, err := s.Store.GetReviewBot(ctx, botID)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return apiErr("ReviewBot 不存在"), http.StatusNotFound
		}
		s.log().Error("argus.reviewbot.get_failed", "bot_id", botID, "error", err.Error())
		return apiErr("查询 ReviewBot 失败（内部错误）"), http.StatusInternalServerError
	}
	cfg, err := reviewBotParseConfig(body)
	if err != nil {
		return apiErr(err.Error()), http.StatusBadRequest
	}
	if status, msg := reviewBotValidateHarness(s, ctx, cfg); status != 0 {
		return apiErr(msg), status
	}
	dirty := false
	if rb.CurrentVersion > 0 {
		latest, verr := s.Store.GetReviewBotVersion(ctx, rb.ID, rb.CurrentVersion)
		if verr == nil {
			canonical, cerr := reviewBotCanonicalJSON(cfg)
			if cerr != nil {
				return apiErr(cerr.Error()), http.StatusBadRequest
			}
			dirty = canonical != latest.ConfigJSON
		} else if !errors.Is(verr, storage.ErrNotFound) {
			s.log().Error("argus.reviewbot.version_read_failed", "bot_id", rb.ID, "error", verr.Error())
			return apiErr("读取当前版本失败（内部错误）"), http.StatusInternalServerError
		} else {
			dirty = true
		}
	}
	actor := TokenFPFromContext(ctx)
	if err := s.Store.UpdateReviewBot(ctx, rb.ID, reviewBotUpdateFromConfig(cfg, dirty, actor)); err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return apiErr("ReviewBot 不存在"), http.StatusNotFound
		}
		s.log().Error("argus.reviewbot.update_failed", "bot_id", rb.ID, "error", err.Error())
		return apiErr("更新 ReviewBot 失败（内部错误）"), http.StatusInternalServerError
	}
	if s.Audit != nil {
		s.audit(ctx, "reviewbot.update", "bot_id", rb.ID, "slug", cfg.Slug, "dirty", dirty)
	}
	fresh, err := s.Store.GetReviewBot(ctx, rb.ID)
	if err != nil {
		return apiErr("更新成功但读取失败（内部错误）"), http.StatusInternalServerError
	}
	dto, err := toIDLReviewBot(fresh)
	if err != nil {
		return apiErr("更新成功但读取配置失败（内部错误）"), http.StatusInternalServerError
	}
	return &argus.UpdateReviewBotResponse{Bot: dto}, http.StatusOK
}

func getReviewBot(s *Service, ctx context.Context, botID string) (any, int) {
	if strings.TrimSpace(botID) == "" {
		return apiErr("botId 不能为空"), http.StatusBadRequest
	}
	rb, err := s.Store.GetReviewBot(ctx, botID)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return apiErr("ReviewBot 不存在"), http.StatusNotFound
		}
		s.log().Error("argus.reviewbot.get_failed", "bot_id", botID, "error", err.Error())
		return apiErr("查询 ReviewBot 失败（内部错误）"), http.StatusInternalServerError
	}
	dto, err := toIDLReviewBot(rb)
	if err != nil {
		return apiErr("读取配置失败（内部错误）"), http.StatusInternalServerError
	}
	return &argus.GetReviewBotResponse{Bot: dto}, http.StatusOK
}

func listReviewBots(s *Service, ctx context.Context, req *argus.ListReviewBotsRequest) (any, int) {
	f := storage.ListReviewBotsFilter{
		Status:  req.GetStatus(),
		Role:    req.GetRole(),
		Harness: req.GetHarness(),
		Query:   req.GetQuery(),
		Limit:   int(req.GetLimit()),
		Offset:  int(req.GetOffset()),
	}
	rows, total, err := s.Store.ListReviewBots(ctx, f)
	if err != nil {
		s.log().Error("argus.reviewbot.list_failed", "error", err.Error())
		return apiErr("查询 ReviewBot 列表失败（内部错误）"), http.StatusInternalServerError
	}
	out := &argus.ListReviewBotsResponse{Bots: make([]*argus.ReviewBot, 0, len(rows)), Total: total}
	for i := range rows {
		dto, derr := toIDLReviewBot(&rows[i])
		if derr != nil {
			return apiErr("读取配置失败（内部错误）"), http.StatusInternalServerError
		}
		out.Bots = append(out.Bots, dto)
	}
	return out, http.StatusOK
}

func deleteReviewBot(s *Service, ctx context.Context, botID string) (any, int) {
	if !canManage(ctx) {
		reviewBotAdminDeny(s, ctx, "delete", botID)
		return apiErr("需要平台管理权（admin）"), http.StatusForbidden
	}
	if strings.TrimSpace(botID) == "" {
		return apiErr("botId 不能为空"), http.StatusBadRequest
	}
	if err := s.Store.SoftDeleteReviewBot(ctx, botID); err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return apiErr("ReviewBot 不存在"), http.StatusNotFound
		}
		s.log().Error("argus.reviewbot.delete_failed", "bot_id", botID, "error", err.Error())
		return apiErr("删除 ReviewBot 失败（内部错误）"), http.StatusInternalServerError
	}
	if s.Audit != nil {
		s.audit(ctx, "reviewbot.delete", "bot_id", botID)
	}
	return &argus.DeleteReviewBotResponse{Deleted: true}, http.StatusOK
}
