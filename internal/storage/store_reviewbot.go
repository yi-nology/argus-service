// store_reviewbot.go —— ReviewBot 持久化门面（V12-a）：方法全部是转发壳，
// 实现在 store_impl_reviewbot.go。
//
// 为什么拆：archcheck 的 max_methods_per_type 只数实质方法，Store 是 façade
// 型胖类型；带实现体的方法会把实质数顶过阈值。本仓既有纪律 = 转发壳 + 包级
// 实现（withWrite/upsertPrint 同款）。

package storage

import "context"

// ReviewBotUpdate Bot 工作副本整字段替换（service 读-改-写；零值也写入）。
type ReviewBotUpdate struct {
	Name          string
	Description   string
	Role          string
	Harness       string
	ExecutionMode string
	GateMode      string
	Instructions  string
	SkillRefsJSON string
	TriggersJSON  string
	ExecutionJSON string
	Model         string
	SchemaVersion string
	Dirty         bool
	UpdatedBy     string
}

// ListReviewBotsFilter 列表过滤（空字段 = 不过滤）。
type ListReviewBotsFilter struct {
	Status  string
	Role    string
	Harness string
	Query   string // name/slug 模糊匹配
	Limit   int
	Offset  int
}

// CreateReviewBot 创建 Bot；同租户 slug 冲突返回 ErrConflict。
func (s *Store) CreateReviewBot(ctx context.Context, rb *ReviewBot) error {
	return createReviewBot(s, ctx, rb)
}

// GetReviewBot 按 ID 取 Bot（软删除行不可见）。
func (s *Store) GetReviewBot(ctx context.Context, id string) (*ReviewBot, error) {
	return getReviewBot(s, ctx, id)
}

// GetReviewBotBySlug 按 slug 取 Bot（同租户内唯一）。
func (s *Store) GetReviewBotBySlug(ctx context.Context, slug string) (*ReviewBot, error) {
	return getReviewBotBySlug(s, ctx, slug)
}

// ListReviewBots 列表（过滤 + 分页）；返回当前页与总数。
func (s *Store) ListReviewBots(ctx context.Context, f ListReviewBotsFilter) ([]ReviewBot, int64, error) {
	return listReviewBots(s, ctx, f)
}

// UpdateReviewBot 整字段替换工作副本；不存在返回 ErrNotFound。
func (s *Store) UpdateReviewBot(ctx context.Context, id string, u ReviewBotUpdate) error {
	return updateReviewBot(s, ctx, id, u)
}

// SoftDeleteReviewBot 软删除（置 deleted_at + status=disabled）；版本保留。
func (s *Store) SoftDeleteReviewBot(ctx context.Context, id string) error {
	return softDeleteReviewBot(s, ctx, id)
}

// PublishReviewBotVersion 发布新版本：expectedCurrent 与库中不一致返回 ErrConflict。
func (s *Store) PublishReviewBotVersion(ctx context.Context, botID string, expectedCurrent int,
	configJSON, note, createdBy string) (*ReviewBotVersion, error) {
	return publishReviewBotVersion(s, ctx, botID, expectedCurrent, configJSON, note, createdBy, nil)
}

// PublishReviewBotVersionWithCopy 发布新版本 + 同事务同步工作副本派生列
// （P2-3③ 同款回滚原子性：copy 非 nil 时其列与快照/指针同事务落库，
// 回滚一步到位，CAS 失败不留分叉态）。
func (s *Store) PublishReviewBotVersionWithCopy(ctx context.Context, botID string, expectedCurrent int,
	configJSON, note, createdBy string, copy *ReviewBotUpdate) (*ReviewBotVersion, error) {
	return publishReviewBotVersion(s, ctx, botID, expectedCurrent, configJSON, note, createdBy, copy)
}

// ListReviewBotVersions 版本历史（新→旧，分页）。
func (s *Store) ListReviewBotVersions(ctx context.Context, botID string, limit, offset int) ([]ReviewBotVersion, int64, error) {
	return listReviewBotVersions(s, ctx, botID, limit, offset)
}

// GetReviewBotVersion 指定版本快照；不存在返回 ErrNotFound。
func (s *Store) GetReviewBotVersion(ctx context.Context, botID string, version int) (*ReviewBotVersion, error) {
	return getReviewBotVersion(s, ctx, botID, version)
}

// UpsertReviewBotBinding 绑定 Bot 到仓库（同坐标幂等；更新 enabled/priority）。
func (s *Store) UpsertReviewBotBinding(ctx context.Context, b *ReviewBotBinding) error {
	return upsertReviewBotBinding(s, ctx, b)
}

// DeleteReviewBotBinding 解除绑定；不存在返回 ErrNotFound。
func (s *Store) DeleteReviewBotBinding(ctx context.Context, botID, platform, owner, repo string) error {
	return deleteReviewBotBinding(s, ctx, botID, platform, owner, repo)
}

// ListReviewBotBindings 某 Bot 的全部绑定。
func (s *Store) ListReviewBotBindings(ctx context.Context, botID string) ([]ReviewBotBinding, error) {
	return listReviewBotBindings(s, ctx, botID)
}

// ListReviewBotBindingsForRepo 某仓库的全部绑定（V12-b 选择器消费）。
func (s *Store) ListReviewBotBindingsForRepo(ctx context.Context, platform, owner, repo string) ([]ReviewBotBinding, error) {
	return listReviewBotBindingsForRepo(s, ctx, platform, owner, repo)
}
