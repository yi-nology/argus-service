// service_rpolicy_test.go —— ReviewPolicy 注册面服务层测试（#16 后半批次 2）：
// 权限门 / 配置校验 / 发布 CAS / 回滚版本 / **绑定信任锚（未发布拒绑）** /
// 绑定拒删 / 绑定换绑。
package service

import (
	"context"
	"encoding/json"
	"testing"

	argus "github.com/yi-nology/argus/biz/model/argus"
	"github.com/yi-nology/argus/internal/rpolicy"
)

func rpolicyBody(t *testing.T, slug string, mutate func(*rpolicy.Config)) []byte {
	t.Helper()
	cfg := rpolicy.Config{
		SchemaVersion: rpolicy.SchemaV1,
		Slug:          slug,
		Name:          "策略 " + slug,
		SeverityFloor: "high",
		FindingsCap:   20,
	}
	if mutate != nil {
		mutate(&cfg)
	}
	cfg.Normalize()
	b, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func mustCreateReviewPolicy(t *testing.T, s *Service, ctx context.Context, slug string) *argus.ReviewPolicy {
	t.Helper()
	resp, status := s.CreateReviewPolicy(ctx, rpolicyBody(t, slug, nil))
	if status != 200 {
		t.Fatalf("create status=%d resp=%v", status, resp)
	}
	return resp.(*argus.CreateReviewPolicyResponse).Policy
}

func TestReviewPolicyCreateAndValidation(t *testing.T) {
	s := reviewBotTestService(t)
	admin := adminCtx()

	// 非 admin → 403
	if _, status := s.CreateReviewPolicy(context.Background(),
		rpolicyBody(t, "p1", nil)); status != 403 {
		t.Fatalf("非 admin 应 403，得到 %d", status)
	}

	p := mustCreateReviewPolicy(t, s, admin, "strict-main")
	if p.Slug != "strict-main" || p.Status != rpolicy.StatusDraft || p.CurrentVersion != 0 {
		t.Fatalf("创建投影失真：%+v", p)
	}

	// 坏 JSON → 400
	if _, status := s.CreateReviewPolicy(admin, []byte("{")); status != 400 {
		t.Fatalf("坏 JSON 应 400，得到 %d", status)
	}
	// 词表错 → 400
	if _, status := s.CreateReviewPolicy(admin,
		rpolicyBody(t, "bad-floor", func(c *rpolicy.Config) { c.SeverityFloor = "HIGH" })); status != 400 {
		t.Fatalf("severity_floor 非法应 400，得到 %d", status)
	}
	// findings_cap 越界 → 400
	if _, status := s.CreateReviewPolicy(admin,
		rpolicyBody(t, "bad-cap", func(c *rpolicy.Config) { c.FindingsCap = 999 })); status != 400 {
		t.Fatalf("findings_cap 越界应 400，得到 %d", status)
	}
	// slug 重复 → 409
	if _, status := s.CreateReviewPolicy(admin, rpolicyBody(t, "strict-main", nil)); status != 409 {
		t.Fatalf("重复 slug 应 409，得到 %d", status)
	}
}

func TestReviewPolicyPublishRollback(t *testing.T) {
	s := reviewBotTestService(t)
	admin := adminCtx()
	p := mustCreateReviewPolicy(t, s, admin, "pub-test")

	// 发布 v1
	resp, status := s.PublishReviewPolicy(admin, p.ID, "init")
	if status != 200 {
		t.Fatalf("publish status=%d resp=%v", status, resp)
	}
	pub := resp.(*argus.PublishReviewPolicyResponse)
	if pub.Policy.CurrentVersion != 1 || pub.Version.Version != 1 {
		t.Fatalf("发布后投影失真：%+v", pub)
	}
	// 改配置 → dirty → 发布 v2
	if _, status := s.UpdateReviewPolicy(admin, p.ID,
		rpolicyBody(t, "pub-test", func(c *rpolicy.Config) { c.FindingsCap = 30 })); status != 200 {
		t.Fatalf("update status=%d", status)
	}
	if _, status := s.PublishReviewPolicy(admin, p.ID, "cap30"); status != 200 {
		t.Fatalf("publish v2 status=%d", status)
	}
	// 版本历史 2 条（降序）
	vresp, status := s.ListReviewPolicyVersions(admin, p.ID, 10, 0)
	if status != 200 {
		t.Fatalf("versions status=%d", status)
	}
	vers := vresp.(*argus.ListReviewPolicyVersionsResponse)
	if vers.Total != 2 || vers.Items[0].Version != 2 {
		t.Fatalf("版本历史失真 total=%d items=%+v", vers.Total, vers.Items)
	}
	// 回滚到 v1 → 发布新 head v3（配置回到 v1 形态）
	rb, status := s.RollbackReviewPolicy(admin, p.ID, 1, "back")
	if status != 200 {
		t.Fatalf("rollback status=%d resp=%v", status, rb)
	}
	roll := rb.(*argus.RollbackReviewPolicyResponse)
	if roll.Version.Version != 3 {
		t.Fatalf("回滚应发新 head v3，得到 %d", roll.Version.Version)
	}
	// 版本参数非法 → 400
	if _, status := s.RollbackReviewPolicy(admin, p.ID, 0, ""); status != 400 {
		t.Fatalf("version=0 应 400，得到 %d", status)
	}
}

func TestReviewPolicyBindingTrustAnchor(t *testing.T) {
	s := reviewBotTestService(t)
	admin := adminCtx()
	p := mustCreateReviewPolicy(t, s, admin, "anchor-test")
	bindReq := func(policyID string) *argus.UpsertReviewPolicyBindingRequest {
		return &argus.UpsertReviewPolicyBindingRequest{
			Platform: "gitea", Owner: "o", Repo: "r", PolicyID: &policyID,
		}
	}

	// 信任锚：未发布策略不可绑定 → 409
	if _, status := s.UpsertReviewPolicyBinding(admin, bindReq(p.ID)); status != 409 {
		t.Fatalf("未发布策略绑定应 409，得到 %d", status)
	}
	// 发布后可绑定
	if _, status := s.PublishReviewPolicy(admin, p.ID, "init"); status != 200 {
		t.Fatalf("publish status=%d", status)
	}
	bresp, status := s.UpsertReviewPolicyBinding(admin, bindReq(p.ID))
	if status != 200 {
		t.Fatalf("绑定 status=%d resp=%v", status, bresp)
	}
	b := bresp.(*argus.UpsertReviewPolicyBindingResponse).Binding
	if b.PolicyID != p.ID || b.Platform != "gitea" || b.Repo != "r" {
		t.Fatalf("绑定投影失真：%+v", b)
	}
	// 查绑定回读
	gresp, status := s.GetReviewPolicyBinding(admin, "gitea", "o", "r")
	if status != 200 {
		t.Fatalf("get binding status=%d", status)
	}
	gb := gresp.(*argus.GetReviewPolicyBindingResponse).Binding
	if gb == nil || gb.PolicyID != p.ID {
		t.Fatalf("绑定回读失真：%+v", gb)
	}
	// 绑定拒删：有绑定 → 409
	if _, status := s.DeleteReviewPolicy(admin, p.ID); status != 409 {
		t.Fatalf("有绑定时删除应 409，得到 %d", status)
	}
	// 解绑后可删
	if err := s.Store.DeleteReviewPolicyBinding(context.Background(), "gitea", "o", "r"); err != nil {
		t.Fatalf("解绑失败：%v", err)
	}
	if _, status := s.DeleteReviewPolicy(admin, p.ID); status != 200 {
		t.Fatalf("解绑后删除应 200，得到 %d", status)
	}
	// 软删后绑定锚点失效（策略不可见 → 绑定 404）
	if _, status := s.UpsertReviewPolicyBinding(admin, bindReq(p.ID)); status != 404 {
		t.Fatalf("软删后绑定应 404，得到 %d", status)
	}
}
