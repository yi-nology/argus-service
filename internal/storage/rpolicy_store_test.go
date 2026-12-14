// rpolicy_store_test.go —— ReviewPolicy 存储单测（批次 1b）：CRUD/发布 CAS/
// 软删排除（软删后版本可查——hprofile 教训）/绑定坐标唯一与换绑。

package storage

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

func newRPolicyStore(t *testing.T) *Store {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "rpolicy.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestReviewPolicyCRUDAndPublish(t *testing.T) {
	ctx := context.Background()
	s := newRPolicyStore(t)

	p := &ReviewPolicy{
		TenantID: "default", ID: NewReviewPolicyID(), Slug: "strict-main",
		Name: "主干严格策略", SchemaVersion: "argus.review_policy/v1",
		ConfigJSON: `{"severity_floor":"high"}`, CreatedBy: "tester",
	}
	if err := s.CreateReviewPolicy(ctx, p); err != nil {
		t.Fatalf("create: %v", err)
	}
	got, err := s.GetReviewPolicyBySlug(ctx, "strict-main")
	if err != nil || got.ID != p.ID {
		t.Fatalf("get by slug: %v %+v", err, got)
	}
	// slug 重复：唯一索引兜底
	dup := *p
	dup.ID = NewReviewPolicyID()
	if err := s.CreateReviewPolicy(ctx, &dup); err == nil {
		t.Fatal("重复 slug 应被唯一索引拒绝")
	}
	// 更新置 dirty
	name := "改名"
	if err := s.UpdateReviewPolicy(ctx, p.ID, ReviewPolicyUpdate{Name: &name, UpdatedBy: "t2"}); err != nil {
		t.Fatalf("update: %v", err)
	}
	got, _ = s.GetReviewPolicy(ctx, p.ID)
	if !got.Dirty || got.Name != "改名" {
		t.Fatalf("update 未生效: %+v", got)
	}
	// 发布 v1（CAS expected=0）
	v1, err := s.PublishReviewPolicyVersion(ctx, p.ID, 0, `{"severity_floor":"high"}`, "init", "t")
	if err != nil || v1.Version != 1 {
		t.Fatalf("publish v1: %v %+v", err, v1)
	}
	// CAS 冲突（expected 仍 0）
	if _, err := s.PublishReviewPolicyVersion(ctx, p.ID, 0, "{}", "", "t"); !errors.Is(err, ErrConflict) {
		t.Fatalf("过期 CAS 应 ErrConflict, got %v", err)
	}
	// 发布 v2
	if _, err := s.PublishReviewPolicyVersion(ctx, p.ID, 1, `{"findings_cap":20}`, "cap", "t"); err != nil {
		t.Fatalf("publish v2: %v", err)
	}
	vs, total, err := s.ListReviewPolicyVersions(ctx, p.ID, 10, 0)
	if err != nil || total != 2 || vs[0].Version != 2 {
		t.Fatalf("versions: %v total=%d", err, total)
	}
	// current 取（version=0 → current_version=2）
	cur, err := s.GetReviewPolicyVersion(ctx, p.ID, 0)
	if err != nil || cur.Version != 2 || cur.ConfigJSON != `{"findings_cap":20}` {
		t.Fatalf("get current: %v %+v", err, cur)
	}
}

func TestReviewPolicySoftDeleteVisibility(t *testing.T) {
	ctx := context.Background()
	s := newRPolicyStore(t)
	p := &ReviewPolicy{TenantID: "default", ID: NewReviewPolicyID(), Slug: "gone",
		Name: "n", SchemaVersion: "v1", CreatedBy: "t"}
	if err := s.CreateReviewPolicy(ctx, p); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PublishReviewPolicyVersion(ctx, p.ID, 0, "{}", "", "t"); err != nil {
		t.Fatal(err)
	}
	if err := s.SoftDeleteReviewPolicy(ctx, p.ID); err != nil {
		t.Fatalf("soft delete: %v", err)
	}
	// 软删后常规读面排除
	if _, err := s.GetReviewPolicyBySlug(ctx, "gone"); !errors.Is(err, ErrReviewPolicyNotFound) {
		t.Fatalf("软删后 slug 应 404, got %v", err)
	}
	if _, err := s.GetReviewPolicy(ctx, p.ID); !errors.Is(err, ErrReviewPolicyNotFound) {
		t.Fatalf("软删后 ID 应 404, got %v", err)
	}
	// 软删后版本可查（历史保留——hprofile 教训）
	_, total, err := s.ListReviewPolicyVersions(ctx, p.ID, 10, 0)
	if err != nil || total != 1 {
		t.Fatalf("软删后版本应可查: %v total=%d", err, total)
	}
}

func TestReviewPolicyBindingUpsertAndSwap(t *testing.T) {
	ctx := context.Background()
	s := newRPolicyStore(t)
	p1 := &ReviewPolicy{TenantID: "default", ID: NewReviewPolicyID(), Slug: "a-one",
		Name: "n", SchemaVersion: "v1", CreatedBy: "t"}
	p2 := &ReviewPolicy{TenantID: "default", ID: NewReviewPolicyID(), Slug: "b-two",
		Name: "n", SchemaVersion: "v1", CreatedBy: "t"}
	for _, p := range []*ReviewPolicy{p1, p2} {
		if err := s.CreateReviewPolicy(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	u := ReviewPolicyBindingUpsert{TenantID: "default", PolicyID: p1.ID,
		Platform: "gitea", Owner: "o", Repo: "r", CreatedBy: "t"}
	if err := s.UpsertReviewPolicyBinding(ctx, u); err != nil {
		t.Fatalf("bind: %v", err)
	}
	b, err := s.GetReviewPolicyBinding(ctx, "gitea", "o", "r")
	if err != nil || b == nil || b.PolicyID != p1.ID {
		t.Fatalf("get binding: %v %+v", err, b)
	}
	// 幂等重绑
	if err := s.UpsertReviewPolicyBinding(ctx, u); err != nil {
		t.Fatalf("rebind: %v", err)
	}
	// 换绑
	u.PolicyID = p2.ID
	if err := s.UpsertReviewPolicyBinding(ctx, u); err != nil {
		t.Fatalf("swap: %v", err)
	}
	b, _ = s.GetReviewPolicyBinding(ctx, "gitea", "o", "r")
	if b.PolicyID != p2.ID {
		t.Fatalf("换绑未生效: %+v", b)
	}
	// 解绑后 nil
	if err := s.DeleteReviewPolicyBinding(ctx, "gitea", "o", "r"); err != nil {
		t.Fatalf("unbind: %v", err)
	}
	b, err = s.GetReviewPolicyBinding(ctx, "gitea", "o", "r")
	if err != nil || b != nil {
		t.Fatalf("解绑后应 nil: %v %+v", err, b)
	}
}

// TestReviewPolicyBindingTxAnchor 钉 P2-3 事务锚：绑定与软删同锁串行化后的
// 竞态出口——①绑不存在/已删策略被锚拒绝；②有绑定时存储层软删直接
// ErrConflict（service 预检之外的事务内权威防线，防预检后并发落绑）；
// ③拒删不产生半删状态。
func TestReviewPolicyBindingTxAnchor(t *testing.T) {
	ctx := context.Background()
	s := newRPolicyStore(t)
	// ① 绑不存在的策略 → ErrReviewPolicyNotFound
	if err := s.UpsertReviewPolicyBinding(ctx, ReviewPolicyBindingUpsert{
		TenantID: "default", PolicyID: "rp-nonexistent",
		Platform: "gitea", Owner: "o", Repo: "r", CreatedBy: "t",
	}); !errors.Is(err, ErrReviewPolicyNotFound) {
		t.Fatalf("绑不存在策略应 ErrReviewPolicyNotFound, got %v", err)
	}
	p := &ReviewPolicy{TenantID: "default", ID: NewReviewPolicyID(), Slug: "anchor-tx",
		Name: "n", SchemaVersion: "v1", CreatedBy: "t"}
	if err := s.CreateReviewPolicy(ctx, p); err != nil {
		t.Fatal(err)
	}
	u := ReviewPolicyBindingUpsert{TenantID: "default", PolicyID: p.ID,
		Platform: "gitea", Owner: "o", Repo: "r", CreatedBy: "t"}
	if err := s.UpsertReviewPolicyBinding(ctx, u); err != nil {
		t.Fatalf("bind: %v", err)
	}
	// ② 有绑定软删 → ErrConflict（事务内绑定计数权威拒删）
	if err := s.SoftDeleteReviewPolicy(ctx, p.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("有绑定软删应 ErrConflict, got %v", err)
	}
	// ③ 拒删回滚不产生半删：策略仍可读
	if _, err := s.GetReviewPolicy(ctx, p.ID); err != nil {
		t.Fatalf("拒删后策略应仍在: %v", err)
	}
	// 解绑 → 删除成功
	if err := s.DeleteReviewPolicyBinding(ctx, "gitea", "o", "r"); err != nil {
		t.Fatalf("unbind: %v", err)
	}
	if err := s.SoftDeleteReviewPolicy(ctx, p.ID); err != nil {
		t.Fatalf("解绑后删除应成功: %v", err)
	}
	// 删除后再绑定 → 锚拒绝
	if err := s.UpsertReviewPolicyBinding(ctx, u); !errors.Is(err, ErrReviewPolicyNotFound) {
		t.Fatalf("删后绑定应 ErrReviewPolicyNotFound, got %v", err)
	}
}
