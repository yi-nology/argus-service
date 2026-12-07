package e2e

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/yi-nology/argus/internal/storage"
)

// 场景：delegated 执行模式端到端（V11 B3-b）——仓级旋钮选中单 Harness，
// 不跑 R1/R2/R3，Harness 产出 findings 直接进 R5；报告带执行引擎标签。
//
// 这里用内建 correctness agent 充当 Harness（Fake Harness 的最低形态：
// 同一个 AgentPlugin 契约，delegated 路径不关心它是进程内还是外部 CLI）。
func TestScenarioDelegatedReview(t *testing.T) {
	s := newStack(t, stackOpts{
		correctness: `{"findings":[{"file":"main.go","line":3,"severity":"medium","comment":"并发写共享 map 未加锁"}],"notes":""}`,
	})
	row := &storage.RepoSetting{
		TenantID:     "default",
		Platform:     "gitea",
		Owner:        "acme",
		Repo:         "app",
		SettingsJSON: `{"review_execution":"delegated","review_harness":"correctness"}`,
		UpdatedAt:    time.Now(),
	}
	if err := s.store.UpsertRepoSetting(context.Background(), row); err != nil {
		t.Fatalf("写 repo_settings: %v", err)
	}

	taskID := s.createTaskViaAPI(t, 1) // CODE_REVIEW
	if err := s.runner.Execute(context.Background(), taskID); err != nil {
		t.Fatalf("delegated 执行失败: %v", err)
	}
	task := s.waitForStatus(t, taskID, "done")
	if task.Verdict != "comment" {
		t.Fatalf("medium finding 应落 comment，得到 %s", task.Verdict)
	}
	if !strings.Contains(task.Report, "执行引擎：correctness（delegated）") {
		t.Fatalf("报告缺 delegated 执行引擎标签:\n%s", task.Report)
	}
	if !strings.Contains(task.Report, "并发写共享 map 未加锁") {
		t.Fatalf("报告缺 Harness findings:\n%s", task.Report)
	}
}
