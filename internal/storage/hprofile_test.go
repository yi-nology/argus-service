// hprofile_test.go —— HarnessProfile 存储行为：CRUD / slug 唯一 / 发布 CAS /
// 版本历史 / 软删除 / profile 快照解析。
package storage

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/yi-nology/argus/internal/hprofile"
)

func hprofileTestStore(t *testing.T) *Store {
	t.Helper()
	return openTestStore(t)
}

func hprofileTestConfig(t *testing.T, slug string) hprofile.Config {
	t.Helper()
	cfg := hprofile.Config{
		SchemaVersion: hprofile.SchemaV1,
		Slug:          slug,
		Name:          slug + " 画像",
		Harness:       "codex",
		Execution:     hprofile.Execution{TimeoutSeconds: 1800, Sandbox: "readonly", MaxReviewN: 2},
	}
	cfg.Normalize()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("测试配置非法: %v", err)
	}
	return cfg
}

func hprofileFromConfig(t *testing.T, cfg hprofile.Config, createdBy string) *HarnessProfile {
	t.Helper()
	hp := NewHarnessProfile(createdBy)
	hp.Slug = cfg.Slug
	hp.Name = cfg.Name
	hp.Description = cfg.Description
	hp.Harness = cfg.Harness
	hp.Model = cfg.Model
	hp.SchemaVersion = cfg.SchemaVersion
	raw, err := json.Marshal(cfg.Execution)
	if err != nil {
		t.Fatal(err)
	}
	hp.ExecutionJSON = string(raw)
	return hp
}

func TestHarnessProfileCRUD(t *testing.T) {
	st := hprofileTestStore(t)
	ctx := context.Background()
	cfg := hprofileTestConfig(t, "codex-longrun")
	hp := hprofileFromConfig(t, cfg, "tester")
	if err := st.CreateHarnessProfile(ctx, hp); err != nil {
		t.Fatalf("create: %v", err)
	}
	// slug 唯一
	dup := hprofileFromConfig(t, cfg, "tester")
	if err := st.CreateHarnessProfile(ctx, dup); !errors.Is(err, ErrConflict) {
		t.Fatalf("重复 slug 应 ErrConflict：%v", err)
	}
	got, err := st.GetHarnessProfileBySlug(ctx, "codex-longrun")
	if err != nil || got.ID != hp.ID || got.Harness != "codex" {
		t.Fatalf("bySlug: %v %+v", err, got)
	}
	// 列表过滤
	rows, total, err := st.ListHarnessProfiles(ctx, ListHarnessProfilesFilter{Harness: "codex"})
	if err != nil || total != 1 || len(rows) != 1 {
		t.Fatalf("list: %v %d %d", err, total, len(rows))
	}
	// 更新工作副本（slug 不可变 → Update 集里无 slug）
	u := HarnessProfileUpdate{
		Name:          "改名",
		Description:   "desc",
		Harness:       cfg.Harness,
		ExecutionJSON: hp.ExecutionJSON,
		SchemaVersion: cfg.SchemaVersion,
		Dirty:         true,
		UpdatedBy:     "tester",
	}
	if err := st.UpdateHarnessProfile(ctx, hp.ID, u); err != nil {
		t.Fatalf("update: %v", err)
	}
	fresh, _ := st.GetHarnessProfile(ctx, hp.ID)
	if fresh.Name != "改名" || !fresh.Dirty {
		t.Fatalf("更新未生效：%+v", fresh)
	}
	// 更新不存在的行 → ErrNotFound
	if err := st.UpdateHarnessProfile(ctx, "ghost", u); !errors.Is(err, ErrNotFound) {
		t.Fatalf("更新不存在应 ErrNotFound：%v", err)
	}
}

func TestHarnessProfilePublishCASAndVersions(t *testing.T) {
	st := hprofileTestStore(t)
	ctx := context.Background()
	cfg := hprofileTestConfig(t, "codex-cas")
	hp := hprofileFromConfig(t, cfg, "tester")
	if err := st.CreateHarnessProfile(ctx, hp); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(cfg)
	v1, err := st.PublishHarnessProfileVersion(ctx, hp.ID, 0, string(raw), "v1", "tester")
	if err != nil || v1.Version != 1 {
		t.Fatalf("publish v1: %v %+v", err, v1)
	}
	// 陈旧 expectedCurrent → ErrConflict
	if _, err := st.PublishHarnessProfileVersion(ctx, hp.ID, 0, string(raw), "", "tester"); !errors.Is(err, ErrConflict) {
		t.Fatalf("陈旧发布应 ErrConflict：%v", err)
	}
	v2, err := st.PublishHarnessProfileVersion(ctx, hp.ID, 1, string(raw), "v2", "tester")
	if err != nil || v2.Version != 2 {
		t.Fatalf("publish v2: %v %+v", err, v2)
	}
	fresh, ferr := st.GetHarnessProfile(ctx, hp.ID)
	if ferr != nil {
		t.Fatalf("发布后读取: %v", ferr)
	}
	if fresh.Status != hprofile.StatusPublished || fresh.CurrentVersion != 2 || fresh.Dirty {
		t.Fatalf("发布态失真：%+v", fresh)
	}
	// 版本历史 + 快照可解析
	rows, total, err := st.ListHarnessProfileVersions(ctx, hp.ID, 10, 0)
	if err != nil || total != 2 || len(rows) != 2 || rows[0].Version != 2 {
		t.Fatalf("版本历史: %v %d %d", err, total, len(rows))
	}
	snap, err := st.GetHarnessProfileVersion(ctx, hp.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	var back hprofile.Config
	if err := json.Unmarshal([]byte(snap.ConfigJSON), &back); err != nil {
		t.Fatalf("快照非法: %v", err)
	}
	if back.Harness != "codex" {
		t.Fatalf("快照内容失真：%+v", back)
	}
	if _, err := st.GetHarnessProfileVersion(ctx, hp.ID, 9); !errors.Is(err, ErrNotFound) {
		t.Fatalf("缺版本应 ErrNotFound：%v", err)
	}
}

func TestHarnessProfileSoftDelete(t *testing.T) {
	st := hprofileTestStore(t)
	ctx := context.Background()
	cfg := hprofileTestConfig(t, "codex-del")
	hp := hprofileFromConfig(t, cfg, "tester")
	if err := st.CreateHarnessProfile(ctx, hp); err != nil {
		t.Fatal(err)
	}
	if err := st.SoftDeleteHarnessProfile(ctx, hp.ID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	// 常规查询面自动排除 deleted_at 非空行（与 Task/ReviewBot 同语义）；
	// 审计回溯走 tenant.WithDeleted 逃生门，这里钉常规读面。
	if _, derr := st.GetHarnessProfile(ctx, hp.ID); !errors.Is(derr, ErrNotFound) {
		t.Fatalf("软删后常规读应 ErrNotFound：%v", derr)
	}
	if err := st.SoftDeleteHarnessProfile(ctx, "ghost"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("删除不存在应 ErrNotFound：%v", err)
	}
}

func TestHarnessProfileSchemaTablesExist(t *testing.T) {
	// AutoMigrate 已建两表：用一次真查询钉住表名（防 TableName 漂移）。
	st := hprofileTestStore(t)
	ctx := context.Background()
	if _, _, err := st.ListHarnessProfiles(ctx, ListHarnessProfilesFilter{}); err != nil {
		t.Fatalf("harness_profiles 表不可用: %v", err)
	}
	if _, _, err := st.ListHarnessProfileVersions(ctx, "none", 1, 0); err != nil {
		t.Fatalf("harness_profile_versions 表不可用: %v", err)
	}
}
