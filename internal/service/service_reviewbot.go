// service_reviewbot.go —— ReviewBot 注册面（V12-a）门面：HTTP handler 只看到
// (any, int) 双值；实现拆在 service_impl_reviewbot*.go 与 service_reviewbot_dto.go。
//
// 权限：写 admin（service 内 canManage 二次判定 + requiredScope 路由档），读 read。
// 信任锚点：harness 只能是已装配且生效启用的插件（service 内校验）。
package service

import (
	"context"

	argus "github.com/yi-nology/argus/biz/model/argus"
)

// CreateReviewBot 创建草稿（POST /bots；body 为 schema v1 JSON）。
func (s *Service) CreateReviewBot(ctx context.Context, body []byte) (any, int) {
	return createReviewBot(s, ctx, body)
}

// UpdateReviewBot 更新工作副本（PUT /bots/:botId）。
func (s *Service) UpdateReviewBot(ctx context.Context, botID string, body []byte) (any, int) {
	return updateReviewBot(s, ctx, botID, body)
}

// GetReviewBot Bot 详情（GET /bots/:botId）。
func (s *Service) GetReviewBot(ctx context.Context, botID string) (any, int) {
	return getReviewBot(s, ctx, botID)
}

// ListReviewBots Bot 列表（GET /bots）。
func (s *Service) ListReviewBots(ctx context.Context, req *argus.ListReviewBotsRequest) (any, int) {
	return listReviewBots(s, ctx, req)
}

// DeleteReviewBot 软删除（DELETE /bots/:botId）。
func (s *Service) DeleteReviewBot(ctx context.Context, botID string) (any, int) {
	return deleteReviewBot(s, ctx, botID)
}

// PublishReviewBot 发布新版本（POST /bots/:botId/publish）。
func (s *Service) PublishReviewBot(ctx context.Context, botID, note string) (any, int) {
	return publishReviewBot(s, ctx, botID, note)
}

// RollbackReviewBot 回滚到指定版本并发布（POST /bots/:botId/rollback）。
func (s *Service) RollbackReviewBot(ctx context.Context, botID string, version int, note string) (any, int) {
	return rollbackReviewBot(s, ctx, botID, version, note)
}

// CloneReviewBot 克隆为新草稿（POST /bots/:botId/clone）。
func (s *Service) CloneReviewBot(ctx context.Context, botID, slug, name string) (any, int) {
	return cloneReviewBot(s, ctx, botID, slug, name)
}

// ExportReviewBot 导出 schema v1 JSON（GET /bots/:botId/export）。
func (s *Service) ExportReviewBot(ctx context.Context, botID string) (any, int) {
	return exportReviewBot(s, ctx, botID)
}

// ImportReviewBot 导入 schema v1 JSON（POST /bots/import）。
func (s *Service) ImportReviewBot(ctx context.Context, body []byte, slug, name string) (any, int) {
	return importReviewBot(s, ctx, body, slug, name)
}

// ListBotTemplates 内置模板（GET /bot-templates）。
func (s *Service) ListBotTemplates(ctx context.Context) (any, int) {
	return listBotTemplates(s, ctx)
}

// ListReviewBotVersions 版本历史（GET /bots/:botId/versions）。
func (s *Service) ListReviewBotVersions(ctx context.Context, botID string, limit, offset int) (any, int) {
	return listReviewBotVersions(s, ctx, botID, limit, offset)
}

// BindReviewBot 绑定到仓库（POST /bots/:botId/bind）。
func (s *Service) BindReviewBot(ctx context.Context, botID, platform, owner, repo string, priority int) (any, int) {
	return bindReviewBot(s, ctx, botID, platform, owner, repo, priority)
}

// UnbindReviewBot 解除绑定（DELETE /bots/:botId/bind）。
func (s *Service) UnbindReviewBot(ctx context.Context, botID, platform, owner, repo string) (any, int) {
	return unbindReviewBot(s, ctx, botID, platform, owner, repo)
}

// ListReviewBotBindings 绑定列表（GET /bots/:botId/bindings）。
func (s *Service) ListReviewBotBindings(ctx context.Context, botID string) (any, int) {
	return listReviewBotBindings(s, ctx, botID)
}

// DryRunReviewBot Bot 试跑（POST /bots/:botId/dry-run）：建 dry-run 任务。
func (s *Service) DryRunReviewBot(ctx context.Context, botID, platform, owner, repo, number string) (any, int) {
	return dryRunReviewBot(s, ctx, botID, platform, owner, repo, number)
}
