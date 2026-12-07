// service_impl_reviewbot_version.go —— ReviewBot 版本发布/回滚/克隆/导入导出/
// 模板/版本历史（V12-a）。
package service

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	argus "github.com/yi-nology/argus/biz/model/argus"
	"github.com/yi-nology/argus/internal/bot"
	"github.com/yi-nology/argus/internal/storage"
)

const reviewBotNoteMaxBytes = 255

func publishReviewBot(s *Service, ctx context.Context, botID, note string) (any, int) {
	if !canManage(ctx) {
		reviewBotAdminDeny(s, ctx, "publish", botID)
		return apiErr("需要平台管理权（admin）"), http.StatusForbidden
	}
	if strings.TrimSpace(botID) == "" {
		return apiErr("botId 不能为空"), http.StatusBadRequest
	}
	note = strings.TrimSpace(note)
	if len(note) > reviewBotNoteMaxBytes {
		return apiErr("note 超过 255 字节"), http.StatusBadRequest
	}
	rb, err := s.Store.GetReviewBot(ctx, botID)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return apiErr("ReviewBot 不存在"), http.StatusNotFound
		}
		return apiErr("查询 ReviewBot 失败（内部错误）"), http.StatusInternalServerError
	}
	cfg, err := reviewBotConfigFromStorage(rb)
	if err != nil {
		return apiErr("存储配置非法（内部错误）"), http.StatusInternalServerError
	}
	// 发布是最后一闸：harness 生效值/角色/执行画像在发布时再校验一次，
	// 防止 DB 直改或早期版本绕过 create/update 的信任锚点。
	if status, msg := reviewBotValidateHarness(s, ctx, cfg); status != 0 {
		return apiErr(msg), status
	}
	cfgJSON, err := reviewBotCanonicalJSON(cfg)
	if err != nil {
		return apiErr("配置校验失败：" + err.Error()), http.StatusBadRequest
	}
	actor := TokenFPFromContext(ctx)
	v, err := s.Store.PublishReviewBotVersion(ctx, rb.ID, rb.CurrentVersion, cfgJSON, note, actor)
	if err != nil {
		if errors.Is(err, storage.ErrConflict) {
			return apiErr("版本已变化（并发发布），请刷新后重试"), http.StatusConflict
		}
		s.log().Error("argus.reviewbot.publish_failed", "bot_id", rb.ID, "error", err.Error())
		return apiErr("发布 ReviewBot 失败（内部错误）"), http.StatusInternalServerError
	}
	if s.Audit != nil {
		s.audit(ctx, "reviewbot.publish", "bot_id", rb.ID, "from_version", rb.CurrentVersion, "to_version", v.Version)
	}
	fresh, err := s.Store.GetReviewBot(ctx, rb.ID)
	if err != nil {
		return apiErr("发布成功但读取失败（内部错误）"), http.StatusInternalServerError
	}
	dto, err := toIDLReviewBot(fresh)
	if err != nil {
		return apiErr("发布成功但读取配置失败（内部错误）"), http.StatusInternalServerError
	}
	return &argus.PublishReviewBotResponse{Bot: dto, Version: toIDLReviewBotVersion(v)}, http.StatusOK
}

func rollbackReviewBot(s *Service, ctx context.Context, botID string, version int, note string) (any, int) {
	if !canManage(ctx) {
		reviewBotAdminDeny(s, ctx, "rollback", botID)
		return apiErr("需要平台管理权（admin）"), http.StatusForbidden
	}
	if strings.TrimSpace(botID) == "" {
		return apiErr("botId 不能为空"), http.StatusBadRequest
	}
	if version <= 0 {
		return apiErr("version 必须为正整数"), http.StatusBadRequest
	}
	note = strings.TrimSpace(note)
	if len(note) > reviewBotNoteMaxBytes {
		return apiErr("note 超过 255 字节"), http.StatusBadRequest
	}
	rb, err := s.Store.GetReviewBot(ctx, botID)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return apiErr("ReviewBot 不存在"), http.StatusNotFound
		}
		return apiErr("查询 ReviewBot 失败（内部错误）"), http.StatusInternalServerError
	}
	snap, err := s.Store.GetReviewBotVersion(ctx, rb.ID, version)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return apiErr("目标版本不存在"), http.StatusNotFound
		}
		return apiErr("查询版本失败（内部错误）"), http.StatusInternalServerError
	}
	cfg, err := bot.ParseConfig([]byte(snap.ConfigJSON))
	if err != nil {
		return apiErr("版本快照非法：" + err.Error()), http.StatusConflict
	}
	cfg.Normalize()
	if err := cfg.Validate(); err != nil {
		return apiErr("版本快照校验失败：" + err.Error()), http.StatusConflict
	}
	if status, msg := reviewBotValidateHarness(s, ctx, cfg); status != 0 {
		return apiErr("目标版本 harness 当前不可用：" + msg), status
	}
	actor := TokenFPFromContext(ctx)
	if err := s.Store.UpdateReviewBot(ctx, rb.ID, reviewBotUpdateFromConfig(cfg, true, actor)); err != nil {
		return apiErr("回写工作副本失败（内部错误）"), http.StatusInternalServerError
	}
	cfgJSON, err := reviewBotCanonicalJSON(cfg)
	if err != nil {
		return apiErr("配置校验失败：" + err.Error()), http.StatusBadRequest
	}
	newV, err := s.Store.PublishReviewBotVersion(ctx, rb.ID, rb.CurrentVersion, cfgJSON, note, actor)
	if err != nil {
		if errors.Is(err, storage.ErrConflict) {
			return apiErr("版本已变化（并发发布），请刷新后重试"), http.StatusConflict
		}
		s.log().Error("argus.reviewbot.rollback_publish_failed", "bot_id", rb.ID, "error", err.Error())
		return apiErr("回滚发布失败（内部错误）"), http.StatusInternalServerError
	}
	if s.Audit != nil {
		s.audit(ctx, "reviewbot.rollback", "bot_id", rb.ID, "target_version", version, "new_version", newV.Version)
	}
	fresh, err := s.Store.GetReviewBot(ctx, rb.ID)
	if err != nil {
		return apiErr("回滚成功但读取失败（内部错误）"), http.StatusInternalServerError
	}
	dto, err := toIDLReviewBot(fresh)
	if err != nil {
		return apiErr("回滚成功但读取配置失败（内部错误）"), http.StatusInternalServerError
	}
	return &argus.RollbackReviewBotResponse{Bot: dto, Version: toIDLReviewBotVersion(newV)}, http.StatusOK
}

func cloneReviewBot(s *Service, ctx context.Context, botID, slug, name string) (any, int) {
	if !canManage(ctx) {
		reviewBotAdminDeny(s, ctx, "clone", botID)
		return apiErr("需要平台管理权（admin）"), http.StatusForbidden
	}
	if strings.TrimSpace(slug) == "" {
		return apiErr("slug 不能为空"), http.StatusBadRequest
	}
	src, err := s.Store.GetReviewBot(ctx, botID)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return apiErr("源 ReviewBot 不存在"), http.StatusNotFound
		}
		return apiErr("查询源 ReviewBot 失败（内部错误）"), http.StatusInternalServerError
	}
	cfg, err := reviewBotConfigFromStorage(src)
	if err != nil {
		return apiErr("源配置非法（内部错误）"), http.StatusInternalServerError
	}
	cfg.Slug = strings.TrimSpace(slug)
	if strings.TrimSpace(name) != "" {
		cfg.Name = strings.TrimSpace(name)
	}
	cfg.Normalize()
	if err := cfg.Validate(); err != nil {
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
		return apiErr("克隆 ReviewBot 失败（内部错误）"), http.StatusInternalServerError
	}
	if s.Audit != nil {
		s.audit(ctx, "reviewbot.clone", "source_id", src.ID, "bot_id", rb.ID, "slug", rb.Slug)
	}
	dto, err := toIDLReviewBot(rb)
	if err != nil {
		return apiErr("克隆成功但读取配置失败（内部错误）"), http.StatusInternalServerError
	}
	return &argus.CloneReviewBotResponse{Bot: dto}, http.StatusOK
}

func exportReviewBot(s *Service, ctx context.Context, botID string) (any, int) {
	rb, err := s.Store.GetReviewBot(ctx, botID)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return apiErr("ReviewBot 不存在"), http.StatusNotFound
		}
		return apiErr("查询 ReviewBot 失败（内部错误）"), http.StatusInternalServerError
	}
	cfg, err := reviewBotConfigFromStorage(rb)
	if err != nil {
		return apiErr("存储配置非法（内部错误）"), http.StatusInternalServerError
	}
	cfgJSON, err := reviewBotCanonicalJSON(cfg)
	if err != nil {
		return apiErr("配置校验失败：" + err.Error()), http.StatusConflict
	}
	return &argus.ExportReviewBotResponse{
		ConfigJSON:     cfgJSON,
		CurrentVersion: int32(rb.CurrentVersion),
		ExportedAt:     i64Ptr(time.Now().Unix()),
	}, http.StatusOK
}

func importReviewBot(s *Service, ctx context.Context, body []byte, slug, name string) (any, int) {
	if !canManage(ctx) {
		reviewBotAdminDeny(s, ctx, "import", "")
		return apiErr("需要平台管理权（admin）"), http.StatusForbidden
	}
	cfg, err := reviewBotParseConfig(body)
	if err != nil {
		return apiErr(err.Error()), http.StatusBadRequest
	}
	if strings.TrimSpace(slug) != "" {
		cfg.Slug = strings.TrimSpace(slug)
	}
	if strings.TrimSpace(name) != "" {
		cfg.Name = strings.TrimSpace(name)
	}
	cfg.Normalize()
	if err := cfg.Validate(); err != nil {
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
		return apiErr("导入 ReviewBot 失败（内部错误）"), http.StatusInternalServerError
	}
	if s.Audit != nil {
		s.audit(ctx, "reviewbot.import", "bot_id", rb.ID, "slug", rb.Slug, "harness", rb.Harness)
	}
	dto, err := toIDLReviewBot(rb)
	if err != nil {
		return apiErr("导入成功但读取配置失败（内部错误）"), http.StatusInternalServerError
	}
	return &argus.ImportReviewBotResponse{Bot: dto}, http.StatusOK
}

func listBotTemplates(s *Service, ctx context.Context) (any, int) {
	_ = ctx
	ts := bot.Templates()
	out := &argus.ListBotTemplatesResponse{Templates: make([]*argus.BotTemplate, 0, len(ts))}
	for i := range ts {
		out.Templates = append(out.Templates, toIDLBotTemplate(ts[i]))
	}
	return out, http.StatusOK
}

func listReviewBotVersions(s *Service, ctx context.Context, botID string, limit, offset int) (any, int) {
	if strings.TrimSpace(botID) == "" {
		return apiErr("botId 不能为空"), http.StatusBadRequest
	}
	// 先查版本（设计 §12：软删除后版本历史仍可查，read scope）。Bot 行本身
	// 被软删后 GetReviewBot 返回 404，但版本快照按 tenant 隔离保留且可追溯。
	rows, total, err := s.Store.ListReviewBotVersions(ctx, botID, limit, offset)
	if err != nil {
		return apiErr("查询版本失败（内部错误）"), http.StatusInternalServerError
	}
	if total == 0 {
		// 无版本：区分「Bot 存在但从未发布」与「完全不存在」。
		if _, err := s.Store.GetReviewBot(ctx, botID); err != nil {
			if errors.Is(err, storage.ErrNotFound) {
				return apiErr("ReviewBot 不存在"), http.StatusNotFound
			}
			return apiErr("查询 ReviewBot 失败（内部错误）"), http.StatusInternalServerError
		}
	}
	out := &argus.ListReviewBotVersionsResponse{Versions: make([]*argus.ReviewBotVersion, 0, len(rows)), Total: total}
	for i := range rows {
		out.Versions = append(out.Versions, toIDLReviewBotVersion(&rows[i]))
	}
	return out, http.StatusOK
}
