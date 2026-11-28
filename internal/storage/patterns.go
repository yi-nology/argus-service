// patterns.go —— 模式级后悔学习环（docs/design/review-closed-loop-design.md §3）。
// 信号只记账；消费（标注/闸门/注入）由 Merger 与 runner 按置信度阈值执行。
// 写失败由调用方告警，不阻塞主流程。

package storage

import (
	"context"
	"time"

	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/learning"
)

// PatternSignal 仓库级审查模式信任历史：repo × plugin × pattern_key。
// 置信度由计数读时计算（learning.Confidence），表内不持久化 confidence 列。
type PatternSignal struct {
	ID uint `gorm:"column:id;primaryKey"`

	TenantID string `gorm:"column:tenant_id;size:64;not null;default:default;uniqueIndex:idx_pattern,priority:1"`
	Platform string `gorm:"column:platform;size:16;not null;uniqueIndex:idx_pattern,priority:2"`
	Owner    string `gorm:"column:owner;size:128;not null;uniqueIndex:idx_pattern,priority:3"`
	Repo     string `gorm:"column:repo;size:128;not null;uniqueIndex:idx_pattern,priority:4"`
	Plugin   string `gorm:"column:plugin;size:64;not null;uniqueIndex:idx_pattern,priority:5"`
	Pattern  string `gorm:"column:pattern_key;size:32;not null;uniqueIndex:idx_pattern,priority:6"`

	PatternText string `gorm:"column:pattern_text;size:255"`

	Posted   int `gorm:"column:posted"`   // 成功进入报告的次数
	Regret   int `gorm:"column:regret"`   // R3.5 / 证据门剔除
	Suppress int `gorm:"column:suppress"` // 人工 suppress

	// Learnings 透明面（G5）：模式条目对管理员可见、可审批。
	//   ReviewState: pending（默认，自动学到）| approved（管理员确认采纳）
	//                | rejected（管理员否决，学习环不再据此降噪）
	// 自动学习仍在跑，但「它学到了什么、谁批的」现在可查可回滚。
	ReviewState string `gorm:"column:review_state;size:16;not null;default:'pending'"`
	ReviewNote  string `gorm:"column:review_note;size:255"`
	ReviewedBy  string `gorm:"column:reviewed_by;size:64"`
	// ReviewedAt 未裁定 = NULL。必须用指针：time.Time 零值会被写成 '0000-00-00'，
	// MySQL 严格模式直接拒（Error 1292）——SQLite 放行所以只有多方言测试能抓到。
	ReviewedAt *time.Time `gorm:"column:reviewed_at"`
	Restore    int        `gorm:"column:restore"` // 人工 restore

	FirstSeenAt time.Time `gorm:"column:first_seen_at"`
	LastSeenAt  time.Time `gorm:"column:last_seen_at"`
	CreatedAt   time.Time `gorm:"column:created_at"`
	UpdatedAt   time.Time `gorm:"column:updated_at"`
}

func (PatternSignal) TableName() string { return "pattern_signals" }

func (p *PatternSignal) project() learning.PatternState {
	return learning.PatternState{
		Plugin: p.Plugin, Pattern: p.Pattern, PatternText: p.PatternText,
		Posted: p.Posted, Regret: p.Regret, Suppress: p.Suppress, Restore: p.Restore,
		Confidence: learning.Confidence(p.Posted, p.Regret, p.Suppress, p.Restore),
		Samples:    learning.PatternSamples(p.Posted, p.Regret, p.Suppress),
	}
}

// bumpPattern 原子累加一列并刷新 last_seen_at；行不存在则以该信号创建。
func (s *Store) bumpPattern(ctx context.Context, platform, owner, repo, pluginName string,
	f domain.Finding, column string, at time.Time) error {
	return bumpPattern(s, ctx, platform, owner, repo, pluginName, f, column, at)
}

// PatternPosted 意见进入报告（入库后调用；调用方保证非 suppressed）。
func (s *Store) PatternPosted(ctx context.Context, platform, owner, repo, pluginName string, f domain.Finding, at time.Time) error {
	return patternPosted(s, ctx, platform, owner, repo, pluginName, f, at)
}

// PatternRegret R3.5 / 证据门剔除该意见。
func (s *Store) PatternRegret(ctx context.Context, platform, owner, repo, pluginName string, f domain.Finding, at time.Time) error {
	return patternRegret(s, ctx, platform, owner, repo, pluginName, f, at)
}

// PatternSuppress 人工判误报。
func (s *Store) PatternSuppress(ctx context.Context, platform, owner, repo, pluginName string, f domain.Finding, at time.Time) error {
	return patternSuppress(s, ctx, platform, owner, repo, pluginName, f, at)
}

// PatternRestore 撤销误抑制。
func (s *Store) PatternRestore(ctx context.Context, platform, owner, repo, pluginName string, f domain.Finding, at time.Time) error {
	return patternRestore(s, ctx, platform, owner, repo, pluginName, f, at)
}

// ListLowConfidencePatterns 拉取本仓库低于 maxConfidence 且样本量 ≥ minSamples 的模式，
// 按置信度升序（最不可信在前），limit>0 时截断。消费点：R4 注入 + Merger 闸门。
// 实现 domain.PatternStore。
func (s *Store) ListLowConfidencePatterns(ctx context.Context, platform, owner, repo string,
	minSamples int, maxConfidence float64, limit int) ([]learning.PatternState, error) {
	return listLowConfidencePatterns(s, ctx, platform, owner, repo, minSamples, maxConfidence, limit)
}

// GetPattern 单模式查询（测试/观测）。
func (s *Store) GetPattern(ctx context.Context, platform, owner, repo, pluginName, comment string) (*learning.PatternState, error) {
	return getPattern(s, ctx, platform, owner, repo, pluginName, comment)
}

// ListRepoPatterns 拉取某仓库全部模式原始行（dream 整合用；含 ID）。
func (s *Store) ListRepoPatterns(ctx context.Context, platform, owner, repo string) ([]PatternSignal, error) {
	return listRepoPatterns(s, ctx, platform, owner, repo)
}

// ListPatternRepos 列出出现过模式信号的仓库（dream 周期遍历）。
func (s *Store) ListPatternRepos(ctx context.Context) ([]learning.RepoRef, error) {
	return listPatternRepos(s, ctx)
}

// MergePatternInto 把 dup 行的计数并入 keep 行并删除 dup（dream 去重）。
// keep 必须存在；事务内完成，失败整体回滚。
func (s *Store) MergePatternInto(ctx context.Context, platform, owner, repo string, keepID, dupID uint, at time.Time) error {
	return mergePatternInto(s, ctx, platform, owner, repo, keepID, dupID, at)
}

func laterTime(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

func earlierTime(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

// PruneStalePatterns 模式信号保留策略（v3.9.2：pattern_signals 此前只增不删，
// 每个新 pattern_key（repo×plugin×规范化评语）永久一行，随时间慢速无界）。
// 删除 LastSeenAt 早于 cutoff 的行——语义与 PruneStalePrints 同源：长期未复现
// 的模式遗忘后最坏效果是"同型意见重新从头计数"，不会误杀（MinSamples 门槛
// 保护小样本消费）。分批删除（每批 500，长事务占住 SQLite 单写连接）。
func (s *Store) PruneStalePatterns(ctx context.Context, cutoff time.Time) (total int64, err error) {
	return pruneStalePatterns(s, ctx, cutoff)
}

// 编译期：*Store 实现 domain.PatternStore。
var _ domain.PatternStore = (*Store)(nil)

// ListAllPatternSignals 全量模式信号（G1c 训练数据导出用；只读，无仓库过滤）。
func (s *Store) ListAllPatternSignals(ctx context.Context) ([]PatternSignal, error) {
	return listAllPatternSignals(s, ctx)
}

// ListRepoPatternStates 某 PR 全部模式的学习环读侧投影（health 消费；不暴露
// storage 行模型——v3.54.0 消费侧接口补全）。
func (s *Store) ListRepoPatternStates(ctx context.Context, platform, owner, repo string) ([]learning.PatternState, error) {
	return listRepoPatternStates(s, ctx, platform, owner, repo)
}
