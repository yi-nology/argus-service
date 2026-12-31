// service_cost_test.go —— 成本与配额视图（#354）：三账口径一致性、Bot/步骤归因、
// 仓库行过滤与租户隔离。
package service

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/storage"
	"github.com/yi-nology/argus/internal/tenant"
)

func newCostSvc(t *testing.T) *Service {
	t.Helper()
	st, err := storage.Open(filepath.Join(t.TempDir(), "cost.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return &Service{
		Store: st,
		Cfg: &config.Config{
			RepoMonthlyTokenBudget: 1000,
			RealTokenBudget:        2000,
		},
		Log: testLogger{},
	}
}

func seedCostTask(t *testing.T, svc *Service, ctx context.Context,
	id, platform, owner, repo, status string, tokens int,
	snapshot, result string, created time.Time) *storage.Task {
	t.Helper()
	arts := ""
	if snapshot != "" {
		raw, err := json.Marshal(map[string]string{"review_plan_snapshot": snapshot})
		if err != nil {
			t.Fatal(err)
		}
		arts = string(raw)
	}
	tk := &storage.Task{
		ID: id, Kind: "code_review", Platform: platform, Owner: owner, Repo: repo,
		Number: "1", HeadSHA: id, Status: status, Verdict: "approve",
		TokensUsed: tokens, ArtifactsJSON: arts, ResultJSON: result,
		CreatedAt: created, UpdatedAt: created,
	}
	if err := svc.Store.CreateTask(ctx, tk); err != nil {
		t.Fatal(err)
	}
	return tk
}

func seedCostUsage(t *testing.T, svc *Service, ctx context.Context,
	taskID, platform, owner, repo, inv string, tokens int, cost float64, at time.Time) {
	t.Helper()
	if err := svc.Store.RecordUsageEvent(ctx, &storage.UsageEvent{
		TaskID: taskID, AttemptID: "0", InvocationID: inv,
		Platform: platform, Owner: owner, Repo: repo,
		Model: "m", InputTokens: tokens, OutputTokens: 0,
		EstimatedCost: cost, Status: storage.UsageSettled, OccurredAt: at,
	}); err != nil {
		t.Fatal(err)
	}
}

func mustCostRows(t *testing.T, body map[string]any, key string) []map[string]any {
	t.Helper()
	raw, err := json.Marshal(body[key])
	if err != nil {
		t.Fatal(err)
	}
	var out []map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func num(t *testing.T, row map[string]any, key string) float64 {
	t.Helper()
	v, ok := row[key]
	if !ok {
		t.Fatalf("字段 %s 缺失: %+v", key, row)
	}
	f, ok := v.(float64)
	if !ok {
		t.Fatalf("字段 %s 非数值: %T", key, v)
	}
	return f
}

// TestUsageCostConsistencyAndAttribution 三账口径与 /usage/monthly 一致；
// 仓库/Bot/步骤维度合计守恒；多 Bot 工作流按 wf_step 成本权重分摊。
func TestUsageCostConsistencyAndAttribution(t *testing.T) {
	svc := newCostSvc(t)
	ctx := ContextWithScope(context.Background(), "read")
	now := time.Now()

	// 单 Bot（delegated）：配额 120 / 实销 150 / 成本 0.03。
	seedCostTask(t, svc, ctx, "t-bot", "gitea", "acme", "app", storage.StatusDone, 120,
		`{"schema":1,"delegated":{"slug":"go-review","version":1}}`, "", now)
	seedCostUsage(t, svc, ctx, "t-bot", "gitea", "acme", "app", "inv-bot-1", 80, 0.01, now)
	seedCostUsage(t, svc, ctx, "t-bot", "gitea", "acme", "app", "inv-bot-2", 70, 0.02, now)
	// 在途任务活跃预留 300（同 Bot）。
	seedCostTask(t, svc, ctx, "t-hold", "gitea", "acme", "app", storage.StatusRunning, 0,
		`{"schema":1,"delegated":{"slug":"go-review","version":1}}`, "", now)
	if res, err := svc.Store.ReserveRepoBudget(ctx, storage.ReserveInput{
		TaskID: "t-hold", AttemptID: "0", Platform: "gitea", Owner: "acme", Repo: "app",
		TaskBudget: 300, QuotaBudget: 1000, Since: now,
	}); err != nil || res.Verdict != storage.ReserveOK {
		t.Fatalf("预留前置: %+v err=%v", res, err)
	}
	// 存量无 Bot 身份任务：归入未归因桶（配额 50）。
	seedCostTask(t, svc, ctx, "t-legacy", "gitea", "acme", "other", storage.StatusDone, 50, "", "", now)
	// 上月任务与上月实销：不得计入本月三账（窗口边界）。
	// 月初锚点再减一月：月末（如 31 日）直接 AddDate(0,-1,0) 会归一化回本月。
	monthStart := time.Date(now.Year(), now.Month(), 1, 12, 0, 0, 0, now.Location())
	prevAt := monthStart.AddDate(0, -1, 0)
	seedCostTask(t, svc, ctx, "t-prev", "gitea", "acme", "app", storage.StatusDone, 30, "", "", prevAt)
	seedCostUsage(t, svc, ctx, "t-prev", "gitea", "acme", "app", "inv-prev", 20, 0.5, prevAt)

	// 工作流任务（多 Bot）：wf_step 成本权重 base=0.03 / sec=0.01（75%/25%），
	// extra 步骤 skipped 不参与分摊但计入 runs/skipped。
	snapWF := `{"schema":1,"workflow":{"slug":"wf-deep","version":2,"steps":[{"id":"base","bot":"go-review"},{"id":"sec","bot":"sec-review"},{"id":"extra","bot":"sec-review"}]}}`
	resWF := `{"workflow":{"slug":"wf-deep","version":2,"steps":[` +
		`{"id":"base","bot":"go-review","status":"completed","tokens_used":60,"cost_usd":0.03,"duration_ms":1000},` +
		`{"id":"sec","bot":"sec-review","status":"failed","tokens_used":40,"cost_usd":0.01,"duration_ms":500},` +
		`{"id":"extra","bot":"sec-review","status":"skipped"}]}}`
	seedCostTask(t, svc, ctx, "t-wf", "gitea", "acme", "app", storage.StatusDone, 200, snapWF, resWF, now)
	seedCostUsage(t, svc, ctx, "t-wf", "gitea", "acme", "app", "inv-wf-1", 100, 0.05, now)
	if res, err := svc.Store.ReserveRepoBudget(ctx, storage.ReserveInput{
		TaskID: "t-wf", AttemptID: "0", Platform: "gitea", Owner: "acme", Repo: "app",
		TaskBudget: 40, QuotaBudget: 1000, Since: now,
	}); err != nil || res.Verdict != storage.ReserveOK {
		t.Fatalf("工作流预留前置: %+v err=%v", res, err)
	}

	body, code := svc.UsageCost(ctx, "")
	if code != http.StatusOK {
		t.Fatalf("UsageCost 应 200，got %d body=%v", code, body)
	}
	// 三账总量与 /usage/monthly 完全一致（不另造口径）。
	monthly, mcode := svc.UsageMonthly(ctx)
	if mcode != http.StatusOK {
		t.Fatalf("UsageMonthly 应 200, got %d", mcode)
	}
	if body["quota_total"].(int64) != 370 || monthly["total"].(int64) != 370 {
		t.Fatalf("配额账应 370: cost=%v monthly=%v", body["quota_total"], monthly["total"])
	}
	if body["real_total"].(int64) != 250 || monthly["real_total"].(int64) != 250 {
		t.Fatalf("实销账应 250: cost=%v monthly=%v", body["real_total"], monthly["real_total"])
	}
	if body["reserved_total"].(int64) != 340 || monthly["reserved_total"].(int64) != 340 {
		t.Fatalf("活跃预留应 340: cost=%v monthly=%v", body["reserved_total"], monthly["reserved_total"])
	}
	if body["quota_budget"].(int) != 1000 || body["real_budget"].(int) != 2000 {
		t.Fatalf("预算面失真: %v / %v", body["quota_budget"], body["real_budget"])
	}
	if got := num(t, body, "cost_usd"); got < 0.079999 || got > 0.080001 {
		t.Fatalf("成本合计应 0.08: %v", got)
	}
	if body["calls"].(int64) != 3 {
		t.Fatalf("调用数应 3: %v", body["calls"])
	}

	// 仓库行：两仓，合计守恒。
	repos := mustCostRows(t, body, "repos")
	if len(repos) != 2 {
		t.Fatalf("仓库行应 2: %+v", repos)
	}
	var repoQ, repoR, repoRes float64
	for _, r := range repos {
		repoQ += num(t, r, "quota_tokens")
		repoR += num(t, r, "real_tokens")
		repoRes += num(t, r, "reserved_tokens")
		if r["repo"] == "app" {
			if num(t, r, "quota_tokens") != 320 || num(t, r, "real_tokens") != 250 ||
				num(t, r, "reserved_tokens") != 340 || num(t, r, "tasks") != 2 {
				t.Fatalf("app 仓库行失真: %+v", r)
			}
		}
	}
	if repoQ != 370 || repoR != 250 || repoRes != 340 {
		t.Fatalf("仓库行合计不守恒: q=%v r=%v res=%v", repoQ, repoR, repoRes)
	}

	// Bot 行：多 Bot 分摊后合计与总量严格一致；未归因桶承载存量任务。
	bots := mustCostRows(t, body, "bots")
	if len(bots) != 3 {
		t.Fatalf("Bot 行应 3: %+v", bots)
	}
	var botQ, botR, botRes, botC float64
	for _, b := range bots {
		botQ += num(t, b, "quota_tokens")
		botR += num(t, b, "real_tokens")
		botRes += num(t, b, "reserved_tokens")
		botC += num(t, b, "cost_usd")
		switch b["slug"] {
		case "go-review":
			// 120+150? 配额 120(单Bot)+150(wf base)=270；实销 150+75=225；
			// 预留 300+30=330；成本 0.03+0.0375=0.0675；tasks=3。
			if num(t, b, "quota_tokens") != 270 || num(t, b, "real_tokens") != 225 ||
				num(t, b, "reserved_tokens") != 330 || num(t, b, "tasks") != 3 {
				t.Fatalf("go-review 归因失真: %+v", b)
			}
			if c := num(t, b, "cost_usd"); c < 0.06749 || c > 0.06751 {
				t.Fatalf("go-review 成本应 0.0675: %v", c)
			}
		case "sec-review":
			// 仅 wf sec 步：配额 50 / 实销 25 / 预留 10 / 成本 0.0125；skipped 不计 tasks。
			if num(t, b, "quota_tokens") != 50 || num(t, b, "real_tokens") != 25 ||
				num(t, b, "reserved_tokens") != 10 || num(t, b, "tasks") != 1 {
				t.Fatalf("sec-review 归因失真: %+v", b)
			}
		case "":
			if num(t, b, "quota_tokens") != 50 || num(t, b, "real_tokens") != 0 {
				t.Fatalf("未归因桶失真: %+v", b)
			}
		default:
			t.Fatalf("未知 Bot 行: %+v", b)
		}
	}
	if botQ != 370 || botR != 250 || botRes != 340 || botC < 0.079999 || botC > 0.080001 {
		t.Fatalf("Bot 行合计不守恒: q=%v r=%v res=%v c=%v", botQ, botR, botRes, botC)
	}

	// 工作流步骤行：wf_step 成本归因 + 三账分摊 + 状态计数。
	steps := mustCostRows(t, body, "workflow_steps")
	if len(steps) != 3 {
		t.Fatalf("步骤行应 3: %+v", steps)
	}
	byStep := map[string]map[string]any{}
	for _, st := range steps {
		byStep[st["step"].(string)] = st
	}
	base := byStep["base"]
	if base == nil || num(t, base, "quota_tokens") != 150 || num(t, base, "real_tokens") != 75 ||
		num(t, base, "reserved_tokens") != 30 || num(t, base, "calls") != 1 ||
		num(t, base, "step_cost_usd") < 0.02999 || num(t, base, "step_tokens_used") != 60 ||
		num(t, base, "completed") != 1 || num(t, base, "duration_ms") != 1000 {
		t.Fatalf("base 步骤失真: %+v", base)
	}
	sec := byStep["sec"]
	if sec == nil || num(t, sec, "quota_tokens") != 50 || num(t, sec, "real_tokens") != 25 ||
		num(t, sec, "reserved_tokens") != 10 ||
		num(t, sec, "step_cost_usd") < 0.00999 || num(t, sec, "failed") != 1 ||
		num(t, sec, "duration_ms") != 500 {
		t.Fatalf("sec 步骤失真: %+v", sec)
	}
	extra := byStep["extra"]
	if extra == nil || num(t, extra, "quota_tokens") != 0 || num(t, extra, "real_tokens") != 0 ||
		num(t, extra, "reserved_tokens") != 0 || num(t, extra, "skipped") != 1 ||
		num(t, extra, "runs") != 1 {
		t.Fatalf("extra 跳过步骤失真: %+v", extra)
	}

	// 非法月份 400；上月为空结果（窗口边界）。
	if _, code := svc.UsageCost(ctx, "2026-13"); code != http.StatusBadRequest {
		t.Fatalf("非法月份应 400，got %d", code)
	}
	prev := monthStart.AddDate(0, -1, 0).Format("2006-01")
	prevBody, code := svc.UsageCost(ctx, prev)
	if code != http.StatusOK {
		t.Fatalf("上月查询应 200，got %d", code)
	}
	// 上月窗口只含上月任务（30/20/0.5），不得混入本月配额/实销。
	if prevBody["quota_total"].(int64) != 30 || prevBody["real_total"].(int64) != 20 ||
		prevBody["calls"].(int64) != 1 || num(t, prevBody, "cost_usd") != 0.5 {
		t.Fatalf("上月窗口数据失真: %+v", prevBody)
	}
	// 活跃预留是当前态（与 /usage/monthly 同口径，不随 month 回溯）；但步骤执行
	// 统计按月窗口，历史月份不得带出本月任务的 runs/成本。
	if prevBody["reserved_total"].(int64) != 340 {
		t.Fatalf("活跃预留应保持当前态 340: %+v", prevBody["reserved_total"])
	}
	for _, st := range mustCostRows(t, prevBody, "workflow_steps") {
		if num(t, st, "runs") != 0 || num(t, st, "step_cost_usd") != 0 {
			t.Fatalf("历史月份步骤统计不应含本月 runs/成本: %+v", st)
		}
	}
	// 更早月份无配额/实销事实（活跃预留仍为当前态）。
	old := now.AddDate(0, -2, 0).Format("2006-01")
	oldBody, code := svc.UsageCost(ctx, old)
	if code != http.StatusOK {
		t.Fatalf("更早月份查询应 200，got %d", code)
	}
	if oldBody["quota_total"].(int64) != 0 || oldBody["real_total"].(int64) != 0 {
		t.Fatalf("更早月份不应含配额/实销: %+v", oldBody)
	}
	// 空库：三维返回空数组（非 null），KPI 归零。
	emptySvc := newCostSvc(t)
	emptyBody, code := emptySvc.UsageCost(ctx, "")
	if code != http.StatusOK {
		t.Fatalf("空库查询应 200，got %d", code)
	}
	if len(mustCostRows(t, emptyBody, "repos")) != 0 || len(mustCostRows(t, emptyBody, "bots")) != 0 ||
		len(mustCostRows(t, emptyBody, "workflow_steps")) != 0 {
		t.Fatalf("空库应返回空数组: %+v", emptyBody)
	}
	if emptyBody["quota_total"].(int64) != 0 || emptyBody["real_total"].(int64) != 0 ||
		emptyBody["reserved_total"].(int64) != 0 {
		t.Fatalf("空库 KPI 应归零: %+v", emptyBody)
	}
}

// TestUsageCostRowFilterAndTenantIsolation 仓库约束行过滤 + 租户隔离。
func TestUsageCostRowFilterAndTenantIsolation(t *testing.T) {
	svc := newCostSvc(t)
	now := time.Now()
	ctxDefault := ContextWithScope(context.Background(), "read")

	// 默认租户两个仓库。
	seedCostTask(t, svc, ctxDefault, "t-app", "gitea", "acme", "app", storage.StatusDone, 100,
		`{"schema":1,"delegated":{"slug":"app-bot"}}`, "", now)
	seedCostUsage(t, svc, ctxDefault, "t-app", "gitea", "acme", "app", "inv-app", 60, 0.01, now)
	seedCostTask(t, svc, ctxDefault, "t-secret", "gitea", "other", "secret", storage.StatusDone, 500,
		`{"schema":1,"delegated":{"slug":"secret-bot"}}`, "", now)
	seedCostUsage(t, svc, ctxDefault, "t-secret", "gitea", "other", "secret", "inv-secret", 300, 0.9, now)

	// 租户 B：同坐标仓库（跨租户同坐标隔离由 GORM 回调保证）。
	ctxB := tenant.NewContext(context.Background(), "tenant-b")
	ctxBRead := ContextWithScope(ctxB, "read")
	seedCostTask(t, svc, ctxB, "t-tb", "gitea", "acme", "app", storage.StatusDone, 333,
		`{"schema":1,"delegated":{"slug":"tb-bot"}}`, "", now)
	seedCostUsage(t, svc, ctxB, "t-tb", "gitea", "acme", "app", "inv-tb", 222, 0.2, now)
	if res, err := svc.Store.ReserveRepoBudget(ctxB, storage.ReserveInput{
		TaskID: "t-tb", AttemptID: "0", Platform: "gitea", Owner: "acme", Repo: "app",
		TaskBudget: 111, QuotaBudget: 1000, Since: now,
	}); err != nil || res.Verdict != storage.ReserveOK {
		t.Fatalf("tenant-b 预留前置: %+v err=%v", res, err)
	}

	// 仓库约束 gitea:acme/app：约束外 other/secret 的行（含 Bot/步骤）不透出。
	ctxScoped := ContextWithTokenRepos(ContextWithScope(context.Background(), "read"), "gitea:acme/app")
	body, code := svc.UsageCost(ctxScoped, "")
	if code != http.StatusOK {
		t.Fatalf("约束内查询应 200，got %d", code)
	}
	if body["quota_total"].(int64) != 100 || body["real_total"].(int64) != 60 {
		t.Fatalf("约束内合计失真: %+v", body)
	}
	raw, _ := json.Marshal(body)
	if strings.Contains(string(raw), "secret") || strings.Contains(string(raw), "other") {
		t.Fatalf("约束外仓库行透出: %s", raw)
	}
	if strings.Contains(string(raw), "secret-bot") {
		t.Fatalf("约束外 Bot 行透出: %s", raw)
	}
	bots := mustCostRows(t, body, "bots")
	if len(bots) != 1 || bots[0]["slug"] != "app-bot" {
		t.Fatalf("约束内 Bot 行应仅 app-bot: %+v", bots)
	}

	// 默认租户全量：含两仓（不含租户 B 数据）。
	body, code = svc.UsageCost(ctxDefault, "")
	if code != http.StatusOK {
		t.Fatalf("默认租户查询应 200，got %d", code)
	}
	if body["quota_total"].(int64) != 600 || body["real_total"].(int64) != 360 ||
		body["reserved_total"].(int64) != 0 {
		t.Fatalf("默认租户合计失真（不得混入租户 B）: %+v", body)
	}
	raw, _ = json.Marshal(body)
	if strings.Contains(string(raw), "tb-bot") {
		t.Fatalf("租户 B 的 Bot 行混入默认租户: %s", raw)
	}

	// 租户 B：仅见自己的同坐标仓库数据。
	body, code = svc.UsageCost(ctxBRead, "")
	if code != http.StatusOK {
		t.Fatalf("租户 B 查询应 200，got %d", code)
	}
	if body["quota_total"].(int64) != 333 || body["real_total"].(int64) != 222 ||
		body["reserved_total"].(int64) != 111 {
		t.Fatalf("租户 B 合计失真: %+v", body)
	}
	bots = mustCostRows(t, body, "bots")
	if len(bots) != 1 || bots[0]["slug"] != "tb-bot" {
		t.Fatalf("租户 B Bot 行失真: %+v", bots)
	}

	// 读面权限档位：GET /usage/cost = read（与 /usage/monthly 同档）。
	if got := requiredScope("GET", "/usage/cost"); got != "read" {
		t.Fatalf("requiredScope(GET /usage/cost)=%q want read", got)
	}
}
