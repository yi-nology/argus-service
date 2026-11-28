// store_learns_test.go —— 学习环透明面（G5）存储读写行为。

package storage

import (
	"context"
	"testing"
	"time"
)

// mkPattern 造一条模式信号行。
func mkPattern(t *testing.T, s *Store, platform, owner, repo, plugin, key, text string) {
	t.Helper()
	// 时间戳必填：零值会被写成 '0000-00-00'，MySQL 严格模式拒收（SQLite 放行）。
	now := time.Now()
	if err := s.db.WithContext(context.Background()).Create(&PatternSignal{
		TenantID: "default", Platform: platform, Owner: owner, Repo: repo,
		Plugin: plugin, Pattern: key, PatternText: text,
		Posted: 3, Regret: 1, Suppress: 0,
		FirstSeenAt: now, LastSeenAt: now,
	}).Error; err != nil {
		t.Fatal(err)
	}
}

// TestListLearningsFilter 读侧过滤：仓坐标 + review_state + limit。
func TestListLearningsFilter(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	mkPattern(t, s, "github", "acme", "app", "correctness", "k1", "未处理错误")
	mkPattern(t, s, "github", "acme", "app", "security", "k2", "命令注入")
	mkPattern(t, s, "github", "other", "repo", "correctness", "k3", "别的仓")

	all, err := s.ListLearnings(ctx, LearningsFilter{Platform: "github", Owner: "acme", Repo: "app"})
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 {
		t.Fatalf("应 2 条（限本仓），got %d", len(all))
	}

	// review_state 过滤
	pending, err := s.ListLearnings(ctx, LearningsFilter{
		Platform: "github", Owner: "acme", Repo: "app", ReviewState: "pending",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 2 {
		t.Fatalf("新建模式应 pending，got %d", len(pending))
	}

	// limit
	one, err := s.ListLearnings(ctx, LearningsFilter{
		Platform: "github", Owner: "acme", Repo: "app", Limit: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(one) != 1 {
		t.Fatalf("limit=1 应返回 1 条，got %d", len(one))
	}
}

// TestSetLearningReview 审批状态迁移 + 落账审计字段。
func TestSetLearningReview(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	mkPattern(t, s, "github", "acme", "app", "correctness", "k1", "未处理错误")

	if n, err := s.SetLearningReview(ctx, "github", "acme", "app", "correctness", "k1",
		"approved", "看起来对", "admin1", time.Now()); err != nil || n != 1 {
		t.Fatalf("审批应回写 1 行，got n=%d err=%v", n, err)
	}
	got, err := s.GetLearning(ctx, "github", "acme", "app", "correctness", "k1")
	if err != nil {
		t.Fatal(err)
	}
	if got == nil {
		t.Fatal("应取到条目")
	}
	if got.ReviewState != "approved" {
		t.Fatalf("ReviewState = %q，期望 approved", got.ReviewState)
	}
	if got.ReviewedBy != "admin1" || got.ReviewNote != "看起来对" {
		t.Fatalf("审计字段未落账: %+v", got)
	}
	if got.ReviewedAt.IsZero() {
		t.Fatal("ReviewedAt 应非零")
	}

	// 回滚到 rejected
	if n, err := s.SetLearningReview(ctx, "github", "acme", "app", "correctness", "k1",
		"rejected", "误报", "admin1", time.Now()); err != nil || n != 1 {
		t.Fatalf("回滚应回写 1 行，got n=%d err=%v", n, err)
	}
	got2, _ := s.GetLearning(ctx, "github", "acme", "app", "correctness", "k1")
	if got2.ReviewState != "rejected" {
		t.Fatalf("ReviewState = %q，期望 rejected", got2.ReviewState)
	}
}

// TestListLowConfidenceReviews 低置信模式读面（降噪消费源）。
func TestListLowConfidenceReviews(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	mkPattern(t, s, "github", "acme", "app", "correctness", "k1", "未处理错误")
	// 低置信 = 样本够但 regret 高；这里只验证取数通路
	rows, err := s.ListLowConfidenceReviews(ctx, "github", "acme", "app", 1, 1.0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) == 0 {
		t.Fatal("应至少取到样本≥1 的模式")
	}
	if rows[0].Pattern == "" {
		t.Fatalf("投影缺 pattern: %+v", rows[0])
	}
}

// TestListLearningProvenance 溯源读面（best-effort，允许空）。
func TestListLearningProvenance(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	mkPattern(t, s, "github", "acme", "app", "correctness", "k1", "未处理错误")
	prov, err := s.ListLearningProvenance(ctx, "github", "acme", "app", "correctness", "k1", 10)
	if err != nil {
		t.Fatal(err)
	}
	_ = prov // 空是允许的（溯源 best-effort）
}
