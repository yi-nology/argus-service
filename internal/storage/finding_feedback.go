// finding_feedback.go —— V15 误报反馈账本（#350）：人工标注/反馈入库模型。
//
// 分层：本文件只定 GORM 形状/表名/ID 与 Store 门面；标注词表与业务校验在
// service（复用 reviewintel.ValidLabel），租户谓词由既有 tenant callback 注入。
// 唯一键 (tenant_id, platform, owner, repo, finding_fp)：同一意见再标 = 更新。

package storage

import (
	"context"
	"strings"
	"time"

	"github.com/oekit/pkg/stringx"
)

// FindingFeedback 一条人工误报/采纳标注（finding 粒度）。
type FindingFeedback struct {
	TenantID  string    `gorm:"column:tenant_id;size:64;not null;default:default;uniqueIndex:idx_finding_feedback_fp,priority:1;index:idx_finding_feedback_repo,priority:1"`
	ID        string    `gorm:"column:id;primaryKey;size:40"`
	Platform  string    `gorm:"column:platform;size:32;not null;uniqueIndex:idx_finding_feedback_fp,priority:2;index:idx_finding_feedback_repo,priority:2"`
	Owner     string    `gorm:"column:owner;size:128;not null;uniqueIndex:idx_finding_feedback_fp,priority:3;index:idx_finding_feedback_repo,priority:3"`
	Repo      string    `gorm:"column:repo;size:128;not null;uniqueIndex:idx_finding_feedback_fp,priority:4;index:idx_finding_feedback_repo,priority:4"`
	Number    string    `gorm:"column:number;size:32"`
	TaskID    string    `gorm:"column:task_id;size:40;index"`
	FindingFP string    `gorm:"column:finding_fp;size:80;not null;uniqueIndex:idx_finding_feedback_fp,priority:5"`
	Bot       string    `gorm:"column:bot;size:64;index"`
	Harness   string    `gorm:"column:harness;size:128"`
	Label     string    `gorm:"column:label;size:24;not null;index"`
	Note      string    `gorm:"column:note;size:1000"`
	Annotator string    `gorm:"column:annotator;size:128"`
	CreatedAt time.Time `gorm:"column:created_at"`
	UpdatedAt time.Time `gorm:"column:updated_at"`
}

// TableName 表名。
func (FindingFeedback) TableName() string { return "finding_feedbacks" }

// FeedbackFilter 反馈查询/聚合过滤（平台/仓库/标签/Bot/Harness 维度）。
type FeedbackFilter struct {
	Platform string
	Owner    string
	Repo     string
	Label    string
	Bot      string
	Harness  string
	Limit    int
}

// FeedbackSummaryRow 聚合行：同 bot/harness/label 的条数。
type FeedbackSummaryRow struct {
	Bot     string `gorm:"column:bot"`
	Harness string `gorm:"column:harness"`
	Label   string `gorm:"column:label"`
	Count   int64  `gorm:"column:count"`
}

// NewFindingFeedbackID 生成反馈 ID（fb- 前缀，与 reviewbot ID 同构）。
func NewFindingFeedbackID() string {
	return "fb-" + strings.ToLower(strings.ReplaceAll(stringx.UUIDv4(), "-", ""))[:16] +
		time.Now().Format("01021504")
}

// UpsertFindingFeedback 写入或更新一条标注（同租户+仓+指纹唯一键聚合；返回写入后的行）。
func (s *Store) UpsertFindingFeedback(ctx context.Context, fb *FindingFeedback) error {
	return upsertFindingFeedback(s, ctx, fb)
}

// GetFindingFeedback 按 id 读一条（租户隔离；不存在返回 ErrNotFound）。
func (s *Store) GetFindingFeedback(ctx context.Context, id string) (*FindingFeedback, error) {
	return getFindingFeedback(s, ctx, id)
}

// ListFindingFeedback 按过滤条件列反馈（租户隔离；limit 缺省 50 上限 200）。
func (s *Store) ListFindingFeedback(ctx context.Context, f FeedbackFilter) ([]FindingFeedback, error) {
	return listFindingFeedback(s, ctx, f)
}

// DeleteFindingFeedback 物理删除一条反馈（租户隔离；不存在返回 false,nil）。
func (s *Store) DeleteFindingFeedback(ctx context.Context, id string) (bool, error) {
	return deleteFindingFeedback(s, ctx, id)
}

// SummarizeFindingFeedback 聚合统计（bot/harness/label 分组计数；供 Bot 评测/风险路由消费）。
func (s *Store) SummarizeFindingFeedback(ctx context.Context, f FeedbackFilter) ([]FeedbackSummaryRow, error) {
	return summarizeFindingFeedback(s, ctx, f)
}
