// service_learns_test.go —— G5 学习环透明面：读侧过滤、审批状态迁移、
// rejected 不再降噪的消费过滤接线语义。
package service

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/learning"
	"github.com/yi-nology/argus/internal/storage"
)

func newLearningsSvc(t *testing.T) *Service {
	t.Helper()
	st, err := storage.Open(filepath.Join(t.TempDir(), "learnings.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return &Service{
		Store: st,
		Cfg: &config.Config{Platforms: map[string]config.PlatformConfig{
			"gitea": {Token: "t"},
		}},
		Log: testLogger{},
	}
}

// seedLearning 建一条模式信号（PatternPosted 记账 = 自动学习路径），返回 pattern 键。
func seedLearning(t *testing.T, svc *Service, ctx context.Context, owner, repo, plugin string, f domain.Finding) string {
	t.Helper()
	at := time.Now().UTC().Add(-time.Hour)
	if err := svc.Store.PatternPosted(ctx, "gitea", owner, repo, plugin, f, at); err != nil {
		t.Fatal(err)
	}
	return learning.PatternKey(plugin, f.Comment)
}

// TestLearningsListFilter 读侧过滤（G5）：仓库坐标段 / review_state / limit /
// 仓库约束行过滤（AuthorizeRowFilter）。
func TestLearningsListFilter(t *testing.T) {
	svc := newLearningsSvc(t)
	ctx := ContextWithScope(context.Background(), "read")
	f1 := domain.Finding{File: "a.go", Line: 1, Severity: "low", Comment: "未检查 error 返回", By: "security"}
	f2 := domain.Finding{File: "b.go", Line: 2, Severity: "low", Comment: "魔法数字应提取常量", By: "style"}
	f3 := domain.Finding{File: "c.go", Line: 3, Severity: "low", Comment: "命名不表意", By: "style"}
	key1 := seedLearning(t, svc, ctx, "acme", "app", "security", f1)
	seedLearning(t, svc, ctx, "acme", "app", "style", f2)
	key3 := seedLearning(t, svc, ctx, "acme", "svc", "style", f3)

	mustItems := func(data any, want int) []LearningItem {
		t.Helper()
		d, ok := data.(*LearningsListData)
		if !ok {
			t.Fatalf("载荷类型 %T", data)
		}
		if len(d.Items) != want {
			t.Fatalf("items=%d 想要 %d: %+v", len(d.Items), want, d.Items)
		}
		return d.Items
	}

	// 全量：3 条，坐标/计数/置信度字段齐全。
	items := mustItems(mustList(t, svc, ctx, LearningsListRequest{}), 3)
	if items[0].PatternKey == "" || items[0].Confidence == 0 || items[0].ReviewState != learning.ReviewPending {
		t.Fatalf("条目字段缺失/初始态不对: %+v", items[0])
	}

	// 按仓过滤：app 仓 2 条。
	mustItems(mustList(t, svc, ctx, LearningsListRequest{Owner: "acme", Repo: "app"}), 2)

	// review_state 过滤：先裁定两条。
	admin := ContextWithScope(context.Background(), "admin")
	if _, code := svc.ReviewLearning(admin, LearningReviewRequest{
		Key: key1, Platform: "gitea", Owner: "acme", Repo: "app", State: learning.ReviewApproved,
	}); code != 200 {
		t.Fatalf("approved 裁决 code=%d", code)
	}
	if _, code := svc.ReviewLearning(admin, LearningReviewRequest{
		Key: key3, Platform: "gitea", Owner: "acme", Repo: "svc", State: learning.ReviewRejected,
	}); code != 200 {
		t.Fatalf("rejected 裁决 code=%d", code)
	}
	got := mustItems(mustList(t, svc, ctx, LearningsListRequest{ReviewState: learning.ReviewApproved}), 1)
	if got[0].PatternKey != key1 {
		t.Fatalf("approved 过滤命中 %q 想要 %q", got[0].PatternKey, key1)
	}
	got = mustItems(mustList(t, svc, ctx, LearningsListRequest{ReviewState: learning.ReviewRejected}), 1)
	if got[0].PatternKey != key3 {
		t.Fatalf("rejected 过滤命中 %q 想要 %q", got[0].PatternKey, key3)
	}
	mustItems(mustList(t, svc, ctx, LearningsListRequest{ReviewState: learning.ReviewPending}), 1)

	// 非法 review_state → 400。
	if _, code := svc.ListLearnings(ctx, LearningsListRequest{ReviewState: "bogus"}); code != 400 {
		t.Fatalf("非法 review_state code=%d 想要 400", code)
	}

	// limit 钳制。
	mustItems(mustList(t, svc, ctx, LearningsListRequest{Limit: 1}), 1)

	// 仓库约束行过滤：约束内 token 只见 app 仓 2 条（svc 仓行不可见）。
	scoped := ContextWithTokenRepos(ContextWithScope(context.Background(), "read"), "gitea:acme/app")
	mustItems(mustList(t, svc, scoped, LearningsListRequest{}), 2)
}

// TestLearningReviewTransitions 审批状态迁移（G5）：pending→approved→rejected→
// approved 全回滚链、非法目标 400、缺失 404、档位（admin 裁定面）与仓库维度
// 403、裁定人落 reviewed_by。
func TestLearningReviewTransitions(t *testing.T) {
	svc := newLearningsSvc(t)
	seedCtx := ContextWithScope(context.Background(), "read")
	f := domain.Finding{File: "a.go", Line: 1, Severity: "low", Comment: "未检查 error 返回", By: "security"}
	key := seedLearning(t, svc, seedCtx, "acme", "app", "security", f)

	review := func(ctx context.Context, state string) (any, int) {
		return svc.ReviewLearning(ctx, LearningReviewRequest{
			Key: key, Platform: "gitea", Owner: "acme", Repo: "app", State: state, Note: "人工裁定",
		})
	}
	mustState := func(data any, want string) {
		t.Helper()
		d, ok := data.(*LearningReviewData)
		if !ok {
			t.Fatalf("载荷类型 %T", data)
		}
		if d.Learning.ReviewState != want {
			t.Fatalf("review_state=%q 想要 %q（item=%+v）", d.Learning.ReviewState, want, d.Learning)
		}
	}

	// 档位：read/ci 档 403（canDecide 先决 scope==admin）；admin 角色会话 403
	//（裁定面物理分离：platform_admin 刻意无裁定）；maintainer 会话 200。
	if _, code := review(ContextWithScope(context.Background(), "read"), learning.ReviewApproved); code != 403 {
		t.Fatalf("read 档裁定 code=%d 想要 403", code)
	}
	if _, code := review(ContextWithScope(context.Background(), "ci"), learning.ReviewApproved); code != 403 {
		t.Fatalf("ci 档裁定 code=%d 想要 403", code)
	}
	bob := ContextWithSession(ContextWithScope(context.Background(), "admin"), "bob", storage.RoleAdmin)
	if _, code := review(bob, learning.ReviewApproved); code != 403 {
		t.Fatalf("admin 角色裁定 code=%d 想要 403（物理分离）", code)
	}
	alice := ContextWithSession(ContextWithScope(context.Background(), "admin"), "alice", storage.RoleMaintainer)

	// 非法目标态：pending 不是人工裁决目标；bogus 闭集外。
	for _, bad := range []string{learning.ReviewPending, "bogus", ""} {
		if _, code := review(alice, bad); code != 400 {
			t.Fatalf("state=%q code=%d 想要 400", bad, code)
		}
	}

	// 状态迁移链：pending→approved→rejected→approved（回滚=再裁一次）。
	data, code := review(alice, learning.ReviewApproved)
	if code != 200 {
		t.Fatalf("pending→approved code=%d", code)
	}
	mustState(data, learning.ReviewApproved)
	if d := data.(*LearningReviewData); d.Learning.ReviewedBy != "alice" {
		t.Fatalf("reviewed_by=%q 想要 alice（会话用户名）", d.Learning.ReviewedBy)
	}
	data, _ = review(alice, learning.ReviewRejected)
	mustState(data, learning.ReviewRejected)
	data, _ = review(alice, learning.ReviewApproved)
	mustState(data, learning.ReviewApproved)

	// 静态 token（无会话）裁定人回落 token 指纹。
	fpCtx := ContextWithTokenFP(ContextWithScope(context.Background(), "admin"), "deadbeef")
	data, code = review(fpCtx, learning.ReviewRejected)
	if code != 200 {
		t.Fatalf("静态 token 裁定 code=%d", code)
	}
	if d := data.(*LearningReviewData); d.Learning.ReviewedBy != "fp:deadbeef" {
		t.Fatalf("reviewed_by=%q 想要 fp:deadbeef", d.Learning.ReviewedBy)
	}

	// 缺失键 → 404；仓库约束外 → 403（先于存在性，防 404/403 差异探针）。
	if _, code := svc.ReviewLearning(alice, LearningReviewRequest{
		Key: "ffffffffffffffff", Platform: "gitea", Owner: "acme", Repo: "app", State: learning.ReviewApproved,
	}); code != 404 {
		t.Fatalf("缺失键 code=%d 想要 404", code)
	}
	cross := ContextWithTokenRepos(ContextWithScope(context.Background(), "admin"), "gitea:other/*")
	if _, code := review(cross, learning.ReviewApproved); code != 403 {
		t.Fatalf("仓库约束外裁定 code=%d 想要 403", code)
	}

	// rejected 不再降噪：消费过滤投影（learning.FilterConsumable 接线语义）。
	_, _ = review(alice, learning.ReviewRejected)
	reviews, err := svc.Store.ListLowConfidenceReviews(context.Background(), "gitea", "acme", "app", 0, 2.0, 0)
	if err != nil {
		t.Fatal(err)
	}
	consumable := learning.FilterConsumable(reviews)
	for _, p := range consumable {
		if p.Pattern == key {
			t.Fatalf("rejected 模式 %q 不应出现在降噪消费面: %+v", key, consumable)
		}
	}
	_, _ = review(alice, learning.ReviewApproved)
	reviews, _ = svc.Store.ListLowConfidenceReviews(context.Background(), "gitea", "acme", "app", 0, 2.0, 0)
	if len(learning.FilterConsumable(reviews)) == 0 {
		t.Fatalf("approved 模式应参与降噪消费: %+v", reviews)
	}
}

// TestLearningDetailProvenance 明细 + 溯源反查（G5）：finding_prints 反查
// 首见 PR/文件/原文样本（best-effort 面）。
func TestLearningDetailProvenance(t *testing.T) {
	svc := newLearningsSvc(t)
	ctx := ContextWithScope(context.Background(), "read")
	at := time.Now().UTC().Add(-time.Hour)
	f := domain.Finding{File: "pkg/x.go", Line: 42, Severity: "low", Comment: "未检查 error 返回", By: "security"}
	key := learning.PatternKey("security", f.Comment)
	if _, err := svc.Store.UpsertPrint(ctx, "gitea", "acme", "app", "7", "fp0aaaaaaaaaaaa", f, "t1", at); err != nil {
		t.Fatal(err)
	}
	if err := svc.Store.PatternPosted(ctx, "gitea", "acme", "app", "security", f, at); err != nil {
		t.Fatal(err)
	}
	data, code := svc.GetLearning(ctx, LearningDetailRequest{
		Key: key, Platform: "gitea", Owner: "acme", Repo: "app", Plugin: "security",
	})
	if code != 200 {
		t.Fatalf("明细 code=%d", code)
	}
	d := data.(*LearningDetailData)
	if d.Learning.PatternKey != key {
		t.Fatalf("明细 key=%q 想要 %q", d.Learning.PatternKey, key)
	}
	if len(d.Provenance) != 1 {
		t.Fatalf("溯源样本数=%d 想要 1: %+v", len(d.Provenance), d.Provenance)
	}
	p := d.Provenance[0]
	if p.Number != "7" || p.File != "pkg/x.go" || p.Line != 42 {
		t.Fatalf("溯源样本不符: %+v", p)
	}
	// 明细参数校验：缺仓坐标 → 400（pattern_key 无仓库分量）。
	if _, code := svc.GetLearning(ctx, LearningDetailRequest{Key: key}); code != 400 {
		t.Fatalf("缺仓坐标 code=%d 想要 400", code)
	}
}

func mustList(t *testing.T, svc *Service, ctx context.Context, req LearningsListRequest) any {
	t.Helper()
	data, code := svc.ListLearnings(ctx, req)
	if code != 200 {
		t.Fatalf("清单 code=%d body=%v", code, data)
	}
	return data
}
