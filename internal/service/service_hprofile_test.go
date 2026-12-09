// service_hprofile_test.go —— HarnessProfile 注册面服务层测试（V13.3）：
// 权限门 / 配置校验 / 信任锚 / model 保留位 / 发布 CAS / 回滚 / 版本历史。
package service

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	argus "github.com/yi-nology/argus/biz/model/argus"
	"github.com/yi-nology/argus/internal/hprofile"
)

func harnessProfileBody(t *testing.T, slug, harness string, mutate func(*hprofile.Config)) []byte {
	t.Helper()
	cfg := hprofile.Config{
		SchemaVersion: hprofile.SchemaV1,
		Slug:          slug,
		Name:          "画像 " + slug,
		Harness:       harness,
		Execution:     hprofile.Execution{TimeoutSeconds: 1800, Sandbox: "readonly", MaxReviewN: 2},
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

func mustCreateHarnessProfile(t *testing.T, s *Service, ctx context.Context, body []byte) *argus.HarnessProfile {
	t.Helper()
	resp, status := s.CreateHarnessProfile(ctx, body)
	if status != 200 {
		t.Fatalf("create status=%d resp=%v", status, resp)
	}
	return resp.(*argus.CreateHarnessProfileResponse).Profile
}

func TestHarnessProfileCreateAndAnchors(t *testing.T) {
	s := reviewBotTestService(t)
	admin := adminCtx()

	// 非 admin → 403
	if _, status := s.CreateHarnessProfile(context.Background(),
		harnessProfileBody(t, "p1", "codex", nil)); status != 403 {
		t.Fatalf("非 admin 应 403，得到 %d", status)
	}

	hp := mustCreateHarnessProfile(t, s, admin, harnessProfileBody(t, "p1", "codex", nil))
	if hp.Slug != "p1" || hp.Status != hprofile.StatusDraft || hp.CurrentVersion != 0 {
		t.Fatalf("创建投影失真：%+v", hp)
	}

	// slug 重复 → 409
	if _, status := s.CreateHarnessProfile(admin, harnessProfileBody(t, "p1", "codex", nil)); status != 409 {
		t.Fatalf("重复 slug 应 409，得到 %d", status)
	}
	// 未知 harness → 400
	if _, status := s.CreateHarnessProfile(admin,
		harnessProfileBody(t, "p2", "ghost-harness", nil)); status != 400 {
		t.Fatalf("未知 harness 应 400，得到 %d", status)
	}
	// 停用 harness → 409
	if _, status := s.CreateHarnessProfile(admin,
		harnessProfileBody(t, "p3", "off", nil)); status != 409 {
		t.Fatalf("停用 harness 应 409，得到 %d", status)
	}
	// 装配期不可用 → 409
	if _, status := s.CreateHarnessProfile(admin,
		harnessProfileBody(t, "p4", "broken", nil)); status != 409 {
		t.Fatalf("不可用 harness 应 409，得到 %d", status)
	}
	// model 保留位 → 400
	if _, status := s.CreateHarnessProfile(admin,
		harnessProfileBody(t, "p5", "codex", func(c *hprofile.Config) { c.Model = "gpt-x" })); status != 400 {
		t.Fatalf("model 非空应 400，得到 %d", status)
	}
	// 坏 JSON → 400
	if _, status := s.CreateHarnessProfile(admin, []byte("{")); status != 400 {
		t.Fatalf("坏 JSON 应 400，得到 %d", status)
	}
}

func TestHarnessProfilePublishRollbackVersions(t *testing.T) {
	s := reviewBotTestService(t)
	ctx := adminCtx()
	hp := mustCreateHarnessProfile(t, s, ctx,
		harnessProfileBody(t, "pub-p", "codex", nil))

	// 发布 v1
	pub, status := s.PublishHarnessProfile(ctx, hp.ID, "v1")
	if status != 200 {
		t.Fatalf("publish status=%d resp=%v", status, pub)
	}
	pv := pub.(*argus.PublishHarnessProfileResponse)
	if pv.Version.Version != 1 || pv.Profile.CurrentVersion != 1 || pv.Profile.Status != hprofile.StatusPublished {
		t.Fatalf("发布投影失真：%+v %+v", pv.Profile, pv.Version)
	}

	// 更新工作副本（改超时）→ dirty
	cfg := hprofile.Config{
		SchemaVersion: hprofile.SchemaV1, Slug: "pub-p", Name: "画像 pub-p",
		Harness:   "codex",
		Execution: hprofile.Execution{TimeoutSeconds: 300, Sandbox: "readonly", MaxReviewN: 1},
	}
	cfg.Normalize()
	raw, _ := json.Marshal(cfg)
	upd, status := s.UpdateHarnessProfile(ctx, hp.ID, raw)
	if status != 200 {
		t.Fatalf("update status=%d resp=%v", status, upd)
	}
	if u := upd.(*argus.UpdateHarnessProfileResponse).Profile; !u.Dirty {
		t.Fatalf("改动后应 dirty：%+v", u)
	}
	// slug 不可变
	badMsg := strings.Replace(string(raw), `"pub-p"`, `"pub-p2"`, 1)
	if _, status := s.UpdateHarnessProfile(ctx, hp.ID, []byte(badMsg)); status != 400 {
		t.Fatalf("改 slug 应 400，得到 %d", status)
	}

	// 发布 v2（服务层每次读现行 current；陈旧 CAS 冲突已在存储层测试钉住）
	if _, status := s.PublishHarnessProfile(ctx, hp.ID, "v2"); status != 200 {
		t.Fatal("publish v2 失败")
	}

	// 回滚到 v1：工作副本回写 + 发布 v3
	rb, status := s.RollbackHarnessProfile(ctx, hp.ID, 1, "back")
	if status != 200 {
		t.Fatalf("rollback status=%d resp=%v", status, rb)
	}
	rr := rb.(*argus.RollbackHarnessProfileResponse)
	if rr.Version.Version != 3 {
		t.Fatalf("回滚应发布 v3：%+v", rr.Version)
	}
	// 不存在版本 → 404
	if _, status := s.RollbackHarnessProfile(ctx, hp.ID, 99, ""); status != 404 {
		t.Fatalf("回滚不存在版本应 404，得到 %d", status)
	}

	// 版本历史
	vers, status := s.ListHarnessProfileVersions(ctx, &argus.ListHarnessProfileVersionsRequest{ProfileId: hp.ID})
	if status != 200 {
		t.Fatalf("versions status=%d", status)
	}
	vr := vers.(*argus.ListHarnessProfileVersionsResponse)
	if vr.Total != 3 || len(vr.Versions) != 3 || vr.Versions[0].Version != 3 {
		t.Fatalf("版本历史失真：%d %+v", vr.Total, vr.Versions)
	}

	// 列表过滤 + 详情 + 删除
	list, status := s.ListHarnessProfiles(ctx, &argus.ListHarnessProfilesRequest{Harness: strptr("codex")})
	if status != 200 || list.(*argus.ListHarnessProfilesResponse).Total != 1 {
		t.Fatalf("list harness 过滤失真：%d", status)
	}
	got, status := s.GetHarnessProfile(ctx, hp.ID)
	if status != 200 || got.(*argus.GetHarnessProfileResponse).Profile.ID != hp.ID {
		t.Fatalf("详情失真：%d", status)
	}
	del, status := s.DeleteHarnessProfile(ctx, hp.ID)
	if status != 200 || !del.(*argus.DeleteHarnessProfileResponse).Deleted {
		t.Fatalf("删除失真：%d", status)
	}
	if _, status := s.GetHarnessProfile(ctx, hp.ID); status != 404 {
		t.Fatalf("软删后常规读应 404，得到 %d", status)
	}
}
