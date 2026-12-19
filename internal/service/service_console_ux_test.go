package service

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/storage"
)

func seedConsoleTask(t *testing.T, st *storage.Store, ctx context.Context, id, repo, verdict string, tokens int, age time.Duration) {
	t.Helper()
	tk := storage.NewTask("code_review", "gitlab", "demo", repo, "1")
	tk.Status = storage.StatusDone
	tk.Verdict = verdict
	tk.TokensUsed = tokens
	tk.CreatedAt = time.Now().Add(-age)
	tk.ID = id
	if err := st.CreateTask(ctx, tk); err != nil {
		t.Fatal(err)
	}
}

// 控制台易用性：时间窗口/仓库筛选/格式化/面向用户文案。
func TestQualityConsoleQueryFiltersAndFormats(t *testing.T) {
	st := openVisStore(t)
	s := &Service{Cfg: &config.Config{}, Store: st}
	ctx := context.Background()
	seedConsoleTask(t, st, ctx, "t-pay", "pay-gateway", "comment", 111286124, 0)
	seedConsoleTask(t, st, ctx, "t-ops", "ops-tool", "approve", 150, 0)
	seedConsoleTask(t, st, ctx, "t-old", "old-repo", "approve", 10, 20*24*time.Hour)

	page, code := s.QualityConsoleHTMLFiltered(ctx, ConsoleQuery{Days: 7, Query: "PAY", Sort: "tokens"})
	if code != http.StatusOK {
		t.Fatalf("status = %d", code)
	}
	for _, want := range []string{
		"统计窗口 7 天", "name=\"days\"", "name=\"q\"", "name=\"sort\"",
		"pay-gateway", "1.11 亿", "显示 1 / 2", "暂无基线", "暂无推送记录",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("页面缺 %q", want)
		}
	}
	for _, bad := range []string{"ops-tool", "old-repo", "零新表", "make eval-baseline-real", "环未启用"} {
		if strings.Contains(page, bad) {
			t.Errorf("页面不应出现 %q", bad)
		}
	}

	// 30 天窗口应包含 20 天前的仓库。
	wide, _ := s.QualityConsoleHTMLFiltered(ctx, ConsoleQuery{Days: 30})
	if !strings.Contains(wide, "old-repo") {
		t.Error("30 天窗口缺 old-repo")
	}
}

// 控制台排序切换：tokens 默认按 Token 降序；tasks 按任务数降序。
func TestQualityConsoleSortByTasks(t *testing.T) {
	st := openVisStore(t)
	s := &Service{Cfg: &config.Config{}, Store: st}
	ctx := context.Background()
	seedConsoleTask(t, st, ctx, "a1", "alpha", "comment", 1000, 0)
	seedConsoleTask(t, st, ctx, "b1", "beta", "comment", 100, 0)
	seedConsoleTask(t, st, ctx, "b2", "beta", "comment", 100, 0)

	byTokens, _ := s.QualityConsoleHTMLFiltered(ctx, ConsoleQuery{Days: 30, Sort: "tokens"})
	if strings.Index(byTokens, "demo/alpha") > strings.Index(byTokens, "demo/beta") {
		t.Error("tokens 排序应 alpha 在 beta 前")
	}
	byTasks, _ := s.QualityConsoleHTMLFiltered(ctx, ConsoleQuery{Days: 30, Sort: "tasks"})
	ib, ia := strings.Index(byTasks, "demo/beta"), strings.Index(byTasks, "demo/alpha")
	if ib < 0 || ia < 0 || ib > ia {
		t.Errorf("tasks 排序应 beta 在 alpha 前（beta=%d alpha=%d）", ib, ia)
	}
}

// 无匹配仓库时给出明确空态，而不是“窗口内无任务”误导。
func TestQualityConsoleNoMatchEmptyState(t *testing.T) {
	st := openVisStore(t)
	s := &Service{Cfg: &config.Config{}, Store: st}
	ctx := context.Background()
	seedConsoleTask(t, st, ctx, "t1", "alpha", "comment", 1000, 0)
	page, _ := s.QualityConsoleHTMLFiltered(ctx, ConsoleQuery{Days: 30, Query: "nomatch"})
	if !strings.Contains(page, "没有匹配") {
		t.Error("筛选无结果应显示明确空态")
	}
}
