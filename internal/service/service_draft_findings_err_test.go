// service_draft_findings_err_test.go —— #138 API 建任务 draft 前置闸 与
// #140 findings/crs/branches 缺参与未装配报错分流（文案真命名）。
package service

import (
	"context"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/oekit/logx"

	argus "github.com/yi-nology/argus/biz/model/argus"
	"github.com/yi-nology/argus/internal/argusctx"
	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/storage"
	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"
)

// svcDraftProvider 固定回 draft 态 CR 的假平台。
type svcDraftProvider struct {
	provider.Provider
	cr *model.ChangeRequest
}

func (p *svcDraftProvider) GetCR(context.Context, string, string, string) (*model.ChangeRequest, error) {
	return p.cr, nil
}

func svcWithStore(t *testing.T) *Service {
	t.Helper()
	store, err := storage.Open(filepath.Join(t.TempDir(), "draft_findings.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return &Service{
		Store: store,
		Cfg:   &config.Config{APIToken: "tok", SkipDraft: true},
		Log:   logx.Nop(),
	}
}

// TestCreateTaskDraftRejected 建任务前置闸：draft PR 直接 400 明因，不落任务行。
func TestCreateTaskDraftRejected(t *testing.T) {
	svc := svcWithStore(t)
	sdk := argusctx.NewSDKCtxStubbed(logx.Nop(), nil)
	sdk.RegisterProvider("gitea", &svcDraftProvider{cr: &model.ChangeRequest{Draft: true, HeadSHA: "h1"}})
	svc.SDK = sdk

	resp, code := svc.CreateTask(context.Background(), &argus.CreateTaskRequest{
		Kind: 1, Platform: "gitea", Owner: "acme", Repo: "app", Number: "7",
	})
	if code != http.StatusBadRequest {
		t.Fatalf("draft 建任务应 400，got %d", code)
	}
	m, ok := resp.(map[string]any)
	if !ok {
		t.Fatalf("错误载荷应为 map，got %T", resp)
	}
	if msg, _ := m["error"].(string); !strings.Contains(msg, "draft") {
		t.Fatalf("错误文案应说明 draft 原因，got %v", m["error"])
	}
	// 零任务落库（不是建了再失败）
	tasks, _ := svc.Store.ListTasks(context.Background(), "", 10)
	if len(tasks) != 0 {
		t.Fatalf("draft 拒绝不应落任务行，got %d", len(tasks))
	}
}

// TestCreateTaskDraftAllowedWhenSkipOff SkipDraft=false 显式放行草稿（守卫可关）。
func TestCreateTaskDraftAllowedWhenSkipOff(t *testing.T) {
	svc := svcWithStore(t)
	svc.Cfg.SkipDraft = false
	sdk := argusctx.NewSDKCtxStubbed(logx.Nop(), nil)
	sdk.RegisterProvider("gitea", &svcDraftProvider{cr: &model.ChangeRequest{Draft: true, HeadSHA: "h1"}})
	svc.SDK = sdk

	resp, code := svc.CreateTask(context.Background(), &argus.CreateTaskRequest{
		Kind: 1, Platform: "gitea", Owner: "acme", Repo: "app", Number: "7",
	})
	// 放行后走 createTaskDirect：平台未配置凭据 → 400，但绝不是 draft 拒绝语义。
	if code != http.StatusBadRequest {
		t.Fatalf("预期落到装配判定 400，got %d", code)
	}
	if m, ok := resp.(map[string]any); ok {
		if msg, _ := m["error"].(string); strings.Contains(msg, "draft") {
			t.Fatalf("SkipDraft=false 不得 draft 拒绝，got %v", m["error"])
		}
	}
}

// TestListFindingsErrorsHonest 缺参与未装配分报（#140）：
// 裸查询=缺参；带坐标但平台未接入=未接入（真 env 命名，不再指 ARGUS_PLATFORM_*）。
func TestListFindingsErrorsHonest(t *testing.T) {
	svc := svcWithStore(t)

	// 裸查询
	resp, code := svc.ListFindings(context.Background(), "", "", "", "", 10)
	if code != http.StatusBadRequest {
		t.Fatalf("裸查询应 400，got %d", code)
	}
	if msg, _ := resp["error"].(string); !strings.Contains(msg, "platform/owner/repo") {
		t.Fatalf("裸查询应提示缺坐标参数，got %v", resp["error"])
	}

	// 带坐标但平台未接入
	resp2, code2 := svc.ListFindings(context.Background(), "nosuchplat", "acme", "app", "", 10)
	if code2 != http.StatusBadRequest {
		t.Fatalf("未接入平台应 400，got %d", code2)
	}
	msg2, _ := resp2["error"].(string)
	if !strings.Contains(msg2, "未接入") {
		t.Fatalf("应报平台未接入，got %v", resp2["error"])
	}
	if strings.Contains(msg2, "ARGUS_PLATFORM_") {
		t.Fatalf("文案不应再指不存在的 ARGUS_PLATFORM_* 前缀: %q", msg2)
	}
	if !strings.Contains(msg2, "ARGUS_<平台>_*") {
		t.Fatalf("文案应给真实 env 命名，got %q", msg2)
	}

	// crs/branches 同族：缺参同文案口径
	if _, c := svc.RepoCRs(context.Background(), "", "", "", "", 10); c != http.StatusBadRequest {
		t.Fatalf("crs 裸查询应 400，got %d", c)
	}
	if _, c := svc.RepoBranches(context.Background(), "gitea", "", "app"); c != http.StatusBadRequest {
		t.Fatalf("branches 缺 owner 应 400，got %d", c)
	}
}
