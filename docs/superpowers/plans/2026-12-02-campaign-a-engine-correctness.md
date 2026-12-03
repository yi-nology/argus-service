# 战役 A：引擎正确性与线上止血——实施计划

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 在零破坏性 Schema 迁移、零 IDL/HTTP 契约变更的前提下，根治 `argus` 后端 9 类 P0/P1 核心引擎缺陷（优雅停机排水、毒任务死信隔离、`report_mode`/critical 裁决、`DryRun` 零写、`RunReviewOnly` 永久降级与多租户 LLM 串账、永久失败停重试与僵尸评论守卫、行内评论精准降级/简报锚点/60K 截断、`/readyz` 解耦 LLM 与列级迁移校验、Poller 闭环/克隆短路降级/评论安全止血）。

**Architecture:** 严守 `architecture-policy.yaml` 门禁（单文件 `<= 400` 行、`Store`/`Runner` 遵循既有单行转发壳 + 包级实现风格，不违背模块 `requires` 白名单；`poster` 若引用 `reportmode` 同步登记到 `architecture-policy.yaml`）。所有改动分成 4 个独立可测的实施批次（共 12 个原子任务），每任务走 TDD（先写失败单测 → 最小实现 → 竞态测试回归），最后跑全仓 `go test -race ./...` + `archcheck` + `modcheck` + `covergate`。

**Tech Stack:** Go 1.24+、Hertz、GORM（SQLite / PostgreSQL / MySQL 三方言）、`oagentkit/queue/worker`、`oekit/bootstrap`、`prometheus/client_golang`（零新增依赖）。

**Spec:** `docs/superpowers/specs/2026-12-02-campaign-a-engine-correctness-design.md`

## Global Constraints

- 不新增第三方依赖（零 `go.mod` 变更）。
- 不改 `idl/`、`biz/router`、`biz/model` 生成物；不新增/删除数据库表或列。
- 单生产 Go 文件不超过 400 行（`architecture-policy.yaml` `max_file_lines: 400`）；`Store`/`Runner` 新增导出方法采用单行转发壳（<=140 chars）+ 包级实现，不违反 `max_methods_per_type` 检查机制。
- 所有改动涉及新依赖边时，必须同步更新 `architecture-policy.yaml`（如 `poster` 依赖 `reportmode`）。
- 用户面报错文案一律中文、经 `logredact.Redact` 脱敏，不暴露内部包名与裸堆栈；服务端日志保留完整错误。
- 所有验证门禁必须全绿：`gofmt -l .` 为空、`go test -race ./...`、`go run . archcheck`、`go run . modcheck`、`go run . covergate`。

---

## 批次 1：运行时生命周期、调度与容错状态机（Tasks 1–3）

### Task 1: 真优雅停机排水（WorkerPool 独立根上下文）

**Files:**
- Modify: `internal/bootstrap/subsys_tickers.go:37-50`
- Test: `internal/bootstrap/subsys_worker_grace_test.go` (Create)

**Interfaces:**
- Produces: `workerPoolContext()` 辅助构造与 `startWorkerPool` 生命周期契约——`app.Context()` 取消不再级联中断 `wp.Start(poolCtx)`，由 `wp.Close(graceCtx)` 在宽限期内完成排水后再 `poolCancel()`。

- [ ] **Step 1: 写失败测试**（`internal/bootstrap/subsys_worker_grace_test.go`）
  使用 `oagentworker.Pool` + 内存假队列，模拟：启动 Pool 领取一个耗时 120ms 的任务 → 收到任务启动信号后立即取消 `appCtx`（模拟 SIGTERM 第一阶段）→ 等待 30ms 断言任务 `ctx.Err() == nil`（未被级联掐断）→ 调用 `closeFn(graceCtx)` → 断言任务自然完成且 `closeFn` 返回 `nil`。
- [ ] **Step 2: 运行测试验证失败**
  Run: `go test -race ./internal/bootstrap/ -run TestWorkerPoolGracefulDrain -v`
  Expected: FAIL（当前实现把 `appCtx` 直接传给 `wp.Start`，`appCancel()` 会瞬间取消任务 `ctx`）。
- [ ] **Step 3: 实现修复**
  在 `internal/bootstrap/subsys_tickers.go` 抽出 `mountWorkerPool(app, wp, grace)`（或在 `startWorkerPool` 中）：
  ```go
  poolCtx, poolCancel := context.WithCancel(context.Background())
  wp.Start(poolCtx)
  app.AddResourceTimeout("worker", cfg.WorkerGrace, func(closeCtx context.Context) error {
      defer poolCancel()
      return wp.Close(closeCtx)
  })
  ```
- [ ] **Step 4: 运行测试验证通过**
  Run: `go test -race ./internal/bootstrap/ -v`
  Expected: PASS。

---

### Task 2: 启动复位阈值提至 90s + 毒任务死信隔离 + `FinishOptions{NoRetry}`

**Files:**
- Modify: `internal/storage/store_impl_task_lifecycle.go:19-49,178-245`
- Modify: `internal/storage/store.go`（或对应转发壳文件，核对 `ResetRunningToPending` / `FinishTaskFenced` 所在文件）
- Modify: `main.go:281-294`
- Test: `internal/storage/store_task_lifecycle_test.go` (Create)

**Interfaces:**
- Produces:
  - `const DefaultMaxReclaims = 3`
  - `type FinishOptions struct { NoRetry bool }`
  - `(*Store).ResetRunningToPendingWithLimit(ctx context.Context, staleAfter time.Duration, maxAttempts int) (requeued, deadLettered int64, err error)`
  - `(*Store).FinishTaskFencedWithOpts(ctx context.Context, id, status, verdict, report, resultJSON, failReason string, tokensUsed int, summaryCommentID int64, opts FinishOptions) (fenced bool, err error)`
  - 兼容既有 `ResetRunningToPending`（委托 `WithLimit(..., DefaultMaxReclaims)`）与 `FinishTaskFenced`（委托 `WithOpts(..., FinishOptions{})`）。

- [ ] **Step 1: 核对 `ResetRunningToPending` 与 `FinishTaskFenced` 转发壳所在文件**
  Run: `grep -rn "func (s \*Store) ResetRunningToPending\|func (s \*Store) FinishTaskFenced" internal/storage/`
- [ ] **Step 2: 写失败测试**（`internal/storage/store_task_lifecycle_test.go`）
  1. `TestResetRunningDeadLetterAtMaxAttempts`：创建两个 `running` 任务（`attempt=2` 与 `attempt=0`），调 `ResetRunningToPendingWithLimit(ctx, 0, 3)` → 断言 `requeued=1, dead=1`；前者变 `failed`、`attempt=3`、`next_retry_at=nil`、`fail_reason!=""`、`finished_at!=nil`；后者变 `pending`、`attempt=1`、`runner_id=""`；且两者预算预留均被释放。
  2. `TestFinishTaskFencedWithOptsNoRetry`：创建 `running` 任务，调 `FinishTaskFencedWithOpts(..., StatusFailed, ..., FinishOptions{NoRetry: true})` → 断言 `fenced=false`、`status=failed`、`attempt=1`、`next_retry_at==nil`，再调 `ResetFailedForRetry(ctx, 3, time.Now().Add(time.Hour))` 返回 `0`（永不复活）。
- [ ] **Step 3: 运行测试验证失败**
  Run: `go test -race ./internal/storage/ -run 'TestResetRunningDeadLetterAtMaxAttempts|TestFinishTaskFencedWithOptsNoRetry' -v`
  Expected: FAIL（方法未定义）。
- [ ] **Step 4: 实现 `storage` 层与 `main.go` 90s 复位阈值**
  - `store_impl_task_lifecycle.go` 实现 `resetRunningToPendingWithLimit`（逐 id 查 `attempt`，`next >= maxAttempts` 原子转 `failed` + 排障文案 + `next_retry_at=nil`，否则转 `pending` + `attempt=next` + `runner_id=""`；统一释放预算预留）与 `finishTaskFencedWithOpts`（`opts.NoRetry` 时 `updates["next_retry_at"] = nil`）。
  - `main.go` 定义 `const bootStaleTaskAfter = 90 * time.Second`，`resetRunningOnBoot` 传 `cfg.TaskMaxRetries`（`<=0` 兜底 `storage.DefaultMaxReclaims`），并在 `dead > 0` 时记 `WARN argus.boot.running_dead_lettered`。
- [ ] **Step 5: 运行测试验证通过**
  Run: `go test -race ./internal/storage/ -v`
  Expected: PASS（含全部既有 `store_task_test.go` 用例）。

---

### Task 3: 永久失败分类文案 + Fencing 守卫 PR 评论不篡改

**Files:**
- Create: `internal/runner/runner_failure_classify.go`
- Modify: `internal/runner/finalize.go:47-86`
- Modify: `internal/runner/runner_impl_execute.go:246-300`
- Modify: `internal/runner/runner_impl_usage.go:71-91`
- Test: `internal/runner/runner_failure_classify_test.go` (Create)

**Interfaces:**
- Consumes: `(*storage.Store).FinishTaskFencedWithOpts`、`storage.FinishOptions`（Task 2）。
- Produces: `classifyUserFailure(err error) (noRetry bool, userSummary string)`；`terminalWrite.NoRetry bool`。

- [ ] **Step 1: 写失败测试**（`internal/runner/runner_failure_classify_test.go`）
  1. `TestClassifyUserFailure`：验证 401/403/404 返回 `noRetry=true` + 脱敏中文排障文案；429/timeout 返回 `noRetry=false` + 自动重试中文文案；带 Bearer/glpat token 的未知错误输出已脱敏。
  2. `TestHandleRunFailureFencedDoesNotUpdateMarker`：任务已被他副本接管（`runner_id` 变更）触发 `fenced=true`，调 `handleRunFailure` 与 `rejectByBudget` → 断言 SDK 的 `CreateIssueComment` / `UpdateIssueComment` 调用次数为 **0**。
  3. `TestRejectByBudgetNoRetry`：调用 `rejectByBudget` 后查库断言 `status=failed` 且 `next_retry_at == nil`。
- [ ] **Step 2: 运行测试验证失败**
  Run: `go test -race ./internal/runner/ -run 'TestClassifyUserFailure|TestHandleRunFailureFencedDoesNotUpdateMarker|TestRejectByBudgetNoRetry' -v`
  Expected: FAIL。
- [ ] **Step 3: 实现**
  - 新建 `internal/runner/runner_failure_classify.go` 实现 `classifyUserFailure`。
  - `finalize.go`：`terminalWrite` 增加 `NoRetry bool`，`finishTask` 改调 `FinishTaskFencedWithOpts(..., storage.FinishOptions{NoRetry: w.NoRetry})`。
  - `runner_impl_execute.go`：`handleRunFailure` 调用 `noRetry, userMsg := classifyUserFailure(runErr)`，置 `NoRetry: noRetry`，`noRetry` 时 marker 文案使用明确终态终止文案；将 `updateMarker` 从 `AfterWrite` 迁至 `AfterWriteLive`。
  - `runner_impl_usage.go`：`rejectByBudget` 置 `NoRetry: true`，并将 `updateMarker` 从 `AfterWrite` 迁至 `AfterWriteLive`。
- [ ] **Step 4: 运行测试验证通过**
  Run: `go test -race ./internal/runner/ -v`
  Expected: PASS。

---

## 批次 2：审查管线正确性与多租户隔离（Tasks 4–6）

### Task 4: `critical` 四档计数与 `No-Go` 裁决 + `DryRun` 零外部写守卫

**Files:**
- Modify: `internal/runner/runner_impl_decision.go:31-107`
- Modify: `internal/runner/runner_impl_announce.go:86-114`
- Test: `internal/runner/runner_impl_decision_test.go` (Modify)
- Test: `internal/runner/runner_dryrun_marker_test.go` (Create)

**Interfaces:**
- Produces: `severityCounts(fs []domain.Finding) (critical, high, medium, low int)`；`decisionConclusion(verdict string, critical, high int) string`；`setStartMarker` 对 `DryRun / DiffPreview / Number==""` 短路零写。

- [ ] **Step 1: 写失败测试**
  - 在 `runner_impl_decision_test.go` 增加 `TestSeverityCountsCritical`（验证 `critical` 不落 `low`）和 `TestDecisionConclusionCriticalForcesNoGo`（`approve` + `critical=1` 必返 `DecisionNoGo`）以及 `simple` 降级文案不含“见下方深度报告”。
  - 新建 `runner_dryrun_marker_test.go` 验证 `task.DryRun=true`、`task.Kind=diff_preview`、`task.Number=""` 三种场景调用 `postStartMarker` / `setStartMarker` 对 SDK 写调用均为 0。
- [ ] **Step 2: 运行测试验证失败**
  Run: `go test -race ./internal/runner/ -run 'TestSeverityCountsCritical|TestDecisionConclusionCriticalForcesNoGo|TestSetStartMarkerDryRunZeroWrites' -v`
  Expected: FAIL。
- [ ] **Step 3: 实现**
  - `runner_impl_decision.go`：`severityCounts` 补 `"critical"` 档；`decisionConclusion` 判 `verdict == "request_changes" || critical > 0` → `DecisionNoGo`，`verdict == "approve" && critical == 0 && high == 0` → `DecisionGo`，其余 `DecisionCondGo`；简报头输出 `critical %d · high %d · medium %d · low %d`；`mode == reportmode.Simple` 时降级文案改为“请前往控制台任务详情查看完整明细”。
  - `runner_impl_announce.go`：`setStartMarker` 入口增加 `if r.SDK == nil || task == nil || task.DryRun || task.Kind == domain.TaskKindDiffPreview || task.Number == "" { return }`。
- [ ] **Step 4: 运行测试验证通过**
  Run: `go test -race ./internal/runner/ -v`
  Expected: PASS。

---

### Task 5: `RunReviewOnly` failover 基线 + 写作/简报路径多租户 LLM 与 Token 隔离

**Files:**
- Modify: `internal/workflow/requirement/workflow_impl_orchestrate.go:80-100`
- Modify: `internal/runner/runner_impl_decision.go:80-95`
- Modify: `internal/runner/runner_impl_writing.go:20-245`
- Test: `internal/workflow/requirement/workflow_failover_baseline_test.go` (Create)
- Test: `internal/runner/runner_tenant_llm_writing_test.go` (Create)

**Interfaces:**
- Consumes: `obs.LLMFailoverTotal()`、`r.modelBundle(ctx)`（既有）。
- Produces: `RunReviewOnly` 入口记录 `w.llmFailoverBase`；`buildDecisionReport` / `runWriting` / `runCIAnalysis` / `runDiffPreview` 均通过 `r.modelBundle(ctx)` 取租户 LLM、做 nil 守卫、并用 `delta = after - before` 计量单任务 Token。

- [ ] **Step 1: 写失败测试**
  - `workflow_failover_baseline_test.go`：先调用一次 `obs.IncrLLMFailover(...)` 使全局计数器 > 0，再执行一次无切换的 `Workflow.RunReviewOnly` → 断言不会因历史 failover 触发 `R5.L` 把 `approve` 降级为 `comment`。
  - `runner_tenant_llm_writing_test.go`：构造含不同 `TenantStacks["tenant-a"]` 与全局 `r.LLM`（预置历史 `UsedTokens=1000`）的 Runner，带 `tenant.NewContext(ctx, "tenant-a")` 分别调用 `buildDecisionReport` 与 `runDiffPreview` → 断言命中租户 A 模型而非全局 `r.LLM`，且任务落库 `Tokens` 等于本次调用增量（非累加历史 1000）；并验证 `b.LLM == nil` 时不 panic。
- [ ] **Step 2: 运行测试验证失败**
  Run: `go test -race ./internal/workflow/requirement/ -run TestRunReviewOnlyFailoverBaseline -v && go test -race ./internal/runner/ -run TestWritingAndDecisionTenantLLMIsolation -v`
  Expected: FAIL。
- [ ] **Step 3: 实现**
  - `workflow_impl_orchestrate.go`：`runReviewOnly` 顶部补 `w.llmFailoverBase = obs.LLMFailoverTotal()`。
  - `runner_impl_decision.go`：`b := r.modelBundle(ctx)`，若 `b == nil || b.LLM == nil` 直接走规则版降级，否则用 `b.LLM`。
  - `runner_impl_writing.go`：新增包级辅助 `tenantLLMFor(r, ctx) (llm.Generator, error)` 与 `usedDelta(g llm.Generator, before int) int`；`runWriting`/`writeDescribe`/`writeChangelog`/`runCIAnalysis`/`runDiffPreview` 全部切换至 `tenantLLMFor` + delta 计量。
- [ ] **Step 4: 运行测试验证通过**
  Run: `go test -race ./internal/workflow/requirement/ ./internal/runner/ -v`
  Expected: PASS。

---

### Task 6: `report_mode` 三态真分流 + 决策简报锚点更新 + 60K 字符截断保护

**Files:**
- Modify: `architecture-policy.yaml`（`poster.requires` 增加 `reportmode`）
- Modify: `internal/reportview/report.go`（`Report.ReportMode string`）
- Modify: `internal/runner/runner_impl_execute.go:313-325`（`assembleReport` 写入 `rep.ReportMode`）
- Create: `internal/poster/poster_decision.go`（`decisionHeaderRe`、`postDecisionFor`、`clampCommentBody`）
- Modify: `internal/poster/poster.go:48-106`
- Modify: `internal/poster/poster_summary.go:23-45`
- Test: `internal/poster/poster_mode_and_clamp_test.go` (Create)

**Interfaces:**
- Consumes: `reportmode.Simple / Detailed / Both / Resolve`。
- Produces:
  - `reportview.Report.ReportMode string`
  - `clampCommentBody(body string, maxRunes int) (string, bool)`（默认上限 60,000 runes，保留头尾 HTML 锚点、闭合未闭合 `<details>` 与代码围栏、附加控制台提示尾注）
  - `(*Poster).postDecisionFor(ctx, taskID, pr, decisionBody) (int64, error)`（扫描既有 `<!-- argus:decision ... -->` 锚点并更新/轮换，防多轮 push 刷屏）
  - `Poster.Post` 三态分流：`simple` 仅简报 + 无行内评审事件；`both` 简报在前、深度报告与行内评审在后；`detailed` 维持现状。

- [ ] **Step 1: 写失败测试**（`internal/poster/poster_mode_and_clamp_test.go`）
  1. `TestPostSimpleModeOnlyDecision`：`ReportMode="simple"` + 非空 `Decision` + 含行内 `Findings` → 断言只发 1 条评论（即决策简报）、`InlinePosted==0`、评审事件仍提交且 `Comments` 为空、`SummaryCommentID` 指向简报评论。
  2. `TestPostBothModeDecisionBeforeDetailed`：`ReportMode="both"` → 断言 `fp.bodies[0]` 为决策简报、`fp.bodies[1]` 为深度总结报告（简报在前、深度在后）。
  3. `TestPostDecisionUpdatesExistingAnchor`：同 PR 二次调用 `Post`（同 head）→ 断言调用 `UpdateIssueComment` 原地更新旧简报而非再次 `CreateIssueComment` 刷屏。
  4. `TestClampCommentBodyPreservesAnchorsAndClosesFences`：构造 70,000 rune 含 `<!-- argus:report ... -->`、未闭合 `<details>` 与 ```` ```go ```` 的超长正文 → 断言 `clamped=true`、结果长度 `<= 60500` runes、保留报告头、闭合围栏与 `</details>`、包含“控制台”提示。
- [ ] **Step 2: 运行测试验证失败**
  Run: `go test -race ./internal/poster/ -run 'TestPostSimpleModeOnlyDecision|TestPostBothModeDecisionBeforeDetailed|TestPostDecisionUpdatesExistingAnchor|TestClampCommentBody' -v`
  Expected: FAIL。
- [ ] **Step 3: 实现**
  - 更新 `architecture-policy.yaml` 在 `poster.requires` 加入 `reportmode`。
  - `reportview/report.go` 增加 `ReportMode string`。
  - `runner_impl_execute.go` `assembleReport` 赋值 `rep.ReportMode = reportmode.Resolve(knobs.reportMode, r.Cfg.ReportMode)`。
  - 新建 `internal/poster/poster_decision.go` 实现 `decisionHeaderRe`、`appendDecisionAnchor`、`postDecisionFor`、`clampCommentBody`。
  - `poster_summary.go` 在 `postSummaryFor` 入口调用 `body, _ = clampCommentBody(body, maxCommentRunes)`。
  - `poster.go` 按 `reportmode` 重构 `Post` 流程（并确保既有 `poster_decision_test.go` 行为同步自洽——`Decision != ""` 且 `ReportMode == ""` 兼容视为 `both` 以便测试/旧调用方零惊喜）。
- [ ] **Step 4: 运行测试验证通过**
  Run: `go test -race ./internal/poster/ ./internal/runner/ -v`
  Expected: PASS。

---

## 批次 3：PR 评论精准降级、Poller 闭环、克隆降级与评论安全（Tasks 7–10）

### Task 7: 行内评论 Diff Hunk 校验 + 精准分类降级 + `Result.Degraded` 回写

**Files:**
- Create: `internal/poster/poster_hunk.go`（`parseDiffHunkLines`、`isSelfReviewError`）
- Modify: `internal/poster/poster_inline.go:29-214`
- Modify: `internal/poster/poster.go:40-44,64-106`
- Modify: `internal/runner/runner_impl_execute_post.go:40-51`
- Test: `internal/poster/poster_inline_hunk_test.go` (Create)

**Interfaces:**
- Produces:
  - `parseDiffHunkLines(diffText string) map[string]map[int]struct{}`
  - `isSelfReviewError(err error) bool`
  - `poster.Result.Degraded []string`（透出 `prepareInline` 产生的新降级说明，`runner` 合并后写入 DB 报告）。

- [ ] **Step 1: 写失败测试**（`internal/poster/poster_inline_hunk_test.go`）
  1. `TestParseDiffHunkLines`：覆盖多文件、多 hunk、新增行 `+`、上下文行 ` `、删除行 `-`、`\ No newline at end of file`、新建文件 `+++ b/new.go`、删除文件 `+++ /dev/null`。
  2. `TestPrepareInlineDropsOutOfHunkLine`：文件在 diff 内但 `Line: 999` 不在 hunk 内 → 剔除该条、保留同文件合法行、`rep.Degraded` 记录精确条数。
  3. `TestCreateReviewWithFallbackNonSelfReview422PreservesEvent`：首次 `CreateReview(REQUEST_CHANGES, comments)` 返回 `422 Unprocessable Entity: line could not be resolved` → 断言第 2 次重试仍使用 **`REQUEST_CHANGES`**（而非降 `COMMENT`），**不包含**“账号与 PR 作者相同”假报错，且 `reviewBody` 内行内计数更新为 `0`（不谎称“行内已标 1 条”）。
  4. `TestCreateReviewWithFallbackSelfReviewDegradesToComment`：首次返回 `"reject your own pull is not allowed"` → 断言降级为 `COMMENT` 且包含自审说明并保留有效 `comments`。
- [ ] **Step 2: 运行测试验证失败**
  Run: `go test -race ./internal/poster/ -run 'TestParseDiffHunkLines|TestPrepareInlineDropsOutOfHunkLine|TestCreateReviewWithFallback' -v`
  Expected: FAIL。
- [ ] **Step 3: 实现**
  - 新建 `internal/poster/poster_hunk.go` 实现 `parseDiffHunkLines` 与 `isSelfReviewError`（确保 `poster_inline.go` 行数保持在 400 行以内！）。
  - `poster_inline.go`：在 `prepareInline` 中当 `diff != nil && diff.Text != ""` 时按 hunk 集合过滤越界行并记入 `rep.Degraded`；抽出 `buildReviewBody(rep, inlineCount)` 辅助函数；重写 `createReviewWithFallback` 按 `isSelfReviewError` 精确分支，去行内兜底时用 `buildReviewBody(rep, 0)` 重建正文。
  - `poster.go`：`Result` 新增 `Degraded []string` 字段并在返回前回填 `rep.Degraded`；`runner_impl_execute_post.go` 若 `len(res.Degraded) > len(rep.Degraded)` 则同步 `rep.Degraded = res.Degraded` 再进 `finalizeAndAnnounce`。
- [ ] **Step 4: 运行测试验证通过**
  Run: `go test -race ./internal/poster/ ./internal/runner/ -v`
  Expected: PASS。

---

### Task 8: Poller 三振真跳过 + 动态仓库并集 + `MaxPages` 可配 + 事件补租户

**Files:**
- Modify: `internal/poller/poller.go`
- Modify: `internal/bootstrap/subsys_startup.go:132-145`
- Modify: `internal/runner/runner_impl_announce.go:69-84`
- Test: `internal/poller/poller_reliability_test.go` (Create)

**Interfaces:**
- Consumes: `(*storage.Store).ListTenantRepos(ctx)`（已在 `internal/storage/tenant_repo.go:74` 存在）。
- Produces:
  - `Poller.DynamicTargets func(context.Context) []Target`
  - `Poller.MaxPages int`（<=0 默认 5）
  - `Poller.Now func() time.Time`（测试可控时钟，nil 用 `time.Now`）
  - `poller.publishCreated` 与 `runner.publishDelta` 均填充 `ev.Tenant = task.TenantID`。

- [ ] **Step 1: 写失败测试**（`internal/poller/poller_reliability_test.go`）
  1. `TestPollerThreeStrikeActuallySkipsDuringCooldown`：仓库持续返回 404，连跑 5 轮 `pollOnce` → 断言第 1–3 轮调用 `ListCRs` 共 3 次，第 4–5 轮（冷却期内）**0 次调用 `ListCRs`**；推进虚拟时钟 `+61m` 后第 6 轮恢复探测 1 次。
  2. `TestPollerMergesDynamicTargetsDedup`：静态 `Targets` 含 `gitea:o/r1`，`DynamicTargets` 返回 `gitea:o/r1` + `gitea:o/r2` → 断言两仓均被轮询且 `r1` 不重复。
  3. `TestPollerCustomMaxPagesAndTenantEvent`：`MaxPages: 4` 时最多翻 4 页；创建任务后收到的 `progress.Event` 中 `ev.Tenant == "tenant-x"`。
- [ ] **Step 2: 运行测试验证失败**
  Run: `go test -race ./internal/poller/ -run 'TestPollerThreeStrike|TestPollerMergesDynamic|TestPollerCustomMaxPages' -v`
  Expected: FAIL。
- [ ] **Step 3: 实现**
  - `poller.go`：`repoMiss` 加 `pausedUntil time.Time`；进入每仓 `ListCRs` 循环前检查 `st.n >= 3 && now.Before(st.pausedUntil)` 直接 `continue`；达到第 3 次（及冷却后再次 404）设置 `st.pausedUntil = now.Add(time.Hour)`；每轮合并 `Targets` 与 `DynamicTargets(ctx)` 去重；分页上界取 `p.maxPages()`（默认 5）；`publishCreated` 补 `Tenant: t.TenantID`。
  - `subsys_startup.go`：`startPoller` 条件放宽为 `if cfg.PollInterval <= 0 { return }`，注入从 `store.ListTenantRepos` 构建的 `DynamicTargets`。
  - `runner_impl_announce.go`：`publishDelta` 补 `Tenant: task.TenantID`。
- [ ] **Step 4: 运行测试验证通过**
  Run: `go test -race ./internal/poller/ ./internal/bootstrap/ ./internal/runner/ -v`
  Expected: PASS。

---

### Task 9: 克隆失败单任务级短路门 + 显式用户降级提示

**Files:**
- Create: `internal/runner/runner_workcopy_gate.go`
- Modify: `internal/runner/runner_impl_execute.go:32-48,314-375`
- Modify: `internal/runner/runner_impl_inject.go`（5 处 `wcFor(ctx).Ensure` 统一经 gate）
- Test: `internal/runner/runner_workcopy_gate_test.go` (Create)

**Interfaces:**
- Produces:
  - `withWorkcopyGate(ctx context.Context) context.Context`
  - `ensureWorkcopyGated(r *Runner, ctx context.Context, key workcopy.Key, tag string, withRetry bool) (string, error)`
  - `workcopyFailureReason(ctx context.Context) (string, bool)`

- [ ] **Step 1: 写失败测试**（`internal/runner/runner_workcopy_gate_test.go`）
  构造始终失败的 workcopy 池（记录调用计数），在同一个 `withWorkcopyGate(ctx)` 下连续调 5 次 `ensureWorkcopyGated` → 断言底层 `Ensure` 只在首次尝试（后续 4 次直接短路，不再重复克隆退避），且 `workcopyFailureReason(ctx)` 返回 `ok=true`；验证 `assembleReport` 在 `workcopyFailureReason` 命中时向 `rep.Degraded` 追加明确降级说明。
- [ ] **Step 2: 运行测试验证失败**
  Run: `go test -race ./internal/runner/ -run TestWorkcopyGateShortCircuitsAndDegrades -v`
  Expected: FAIL。
- [ ] **Step 3: 实现**
  - 新建 `internal/runner/runner_workcopy_gate.go`（线程安全 `sync.Mutex` 记录首个失败脱敏原因）。
  - `runner_impl_execute.go`：`execute` 中注入 `ctx = withWorkcopyGate(ctx)`；`assembleReport` 检查 `workcopyFailureReason(ctx)`，命中时向 `rep.Degraded` 追加 `"仓库源码拉取失败，静态安全扫描与代码影响面分析已跳过，本轮仅基于 PR Diff 审查"`。
  - `runner_impl_inject.go`：将 OCR / SAST / CodeGraph / ImpactView / CodeSearch 5 处 `pool.Ensure` 收口到 `ensureWorkcopyGated`（读取确认 `runner_impl_inject.go` 全文后精准替换）。
- [ ] **Step 4: 运行测试验证通过**
  Run: `go test -race ./internal/runner/ -v`
  Expected: PASS。

---

### Task 10: 评论安全止血（`suppress`/`restore` 写权限门 + QA 报错脱敏）

**Files:**
- Modify: `internal/commentcmd/catalog.go`（新增 `IsSuppressionCommand`）
- Modify: `internal/service/service_impl_comment.go:98-192`
- Test: `internal/service/service_comment_gate_test.go` (Create)

**Interfaces:**
- Produces: `commentcmd.IsSuppressionCommand(question string) bool`。
- Consumes: `s.actorCanDrive(...)`、`logredact.Redact`、`textutil.TruncEllipsis`。

- [ ] **Step 1: 写失败测试**（`internal/service/service_comment_gate_test.go`）
  1. `TestSuppressCommandRequiresWritePermission`：构造无写权限的外部用户评论 `@argus suppress fp:abcdef12` 与 `@argus restore fp:abcdef12` → 断言返回 `commentcmd.GateDeniedText` 拒绝，且数据库中该 finding 指纹未被抑制。
  2. `TestAnswerCommentRedactsErrorReply`：模拟 LLM 返回包含 `Authorization: Bearer sk-secret-12345` 和 `https://oauth2:glpat-xxxx@git.example.com` 的原始错误 → 断言发上 PR 的错误回复已脱敏，不含任何明文凭据。
- [ ] **Step 2: 运行测试验证失败**
  Run: `go test -race ./internal/service/ -run 'TestSuppressCommandRequiresWritePermission|TestAnswerCommentRedactsErrorReply' -v`
  Expected: FAIL。
- [ ] **Step 3: 实现**
  - `commentcmd/catalog.go` 新增 `IsSuppressionCommand(question string) bool`。
  - `service_impl_comment.go`：
    - 将 `dispatchSuppression` 从第 137 行移至 `actorCanDrive` 权限门之后（权限门条件扩展为 `(commentcmd.IsDriveCommand(question) || commentcmd.IsSuppressionCommand(question)) && !s.actorCanDrive(...)`）；
    - `answerComment` 两处报错出口改为 `safe := textutil.TruncEllipsis(logredact.Redact(err.Error()), 200)`，不暴露凭据与冗长堆栈。
- [ ] **Step 4: 运行测试验证通过**
  Run: `go test -race ./internal/commentcmd/ ./internal/service/ -v`
  Expected: PASS。

---

## 批次 4：探针解耦与迁移真验列门禁（Tasks 11–12）

### Task 11: `/readyz` 解耦外部 LLM + `GET /health/deps` + `argus_llm_reachable` Gauge

**Files:**
- Modify: `internal/obs/obs.go` & `internal/obs/obs_incr.go`（新增 `llmReachable` gauge 与 `SetLLMReachable(ok bool)`，并在 `Init()` 注册）
- Modify: `main.go:370-406`（`/readyz` 移除 `llm` checker；新增 `GET /health/deps`）
- Test: `main_readyz_test.go` (Create)

**Interfaces:**
- Produces:
  - `obs.SetLLMReachable(ok bool)`（Prometheus Gauge `argus_llm_reachable`）
  - `/readyz` 仅校验 `db` +（严格模式）`in_flight_guard`
  - `GET /health/deps`（基础设施诊断探针，HTTP 200 JSON：`{"db":"ok|fail","llm":"ok|degraded|disabled"}`）。

- [ ] **Step 1: 写失败测试**（`main_readyz_test.go`）
  启动测试用 SQLite Store + 指向不可达本地关闭端口的 `cfg.LLM.BaseURL` → 注册 `registerCustom` → 请求 `GET /readyz` 断言 **HTTP 200**；请求 `GET /health/deps` 断言 HTTP 200 且响应中 `db == "ok"`、`llm == "degraded"`。
- [ ] **Step 2: 运行测试验证失败**
  Run: `go test -race . -run TestReadyzDecoupledFromLLM -v`
  Expected: FAIL（当前 `/readyz` 在 LLM 不可达时返回 503，且 `/health/deps` 返回 404）。
- [ ] **Step 3: 实现**
  - `internal/obs/obs.go` 注册 `llmReachable` Gauge（`Name: "argus_llm_reachable"`），`obs_incr.go` 导出 `SetLLMReachable(ok bool)`。
  - `main.go`：`/readyz` 移除 `llm` checker；新增 `h.GET("/health/deps", ...)` 探测 `db` 与 `llmReachableCached`，同步调用 `obs.SetLLMReachable(...)` 并返回脱敏 JSON。
  - 检查 `main.go` 行数（当前 477 行，仓库根目录不在 `archcheck` `internal/` 400 行扫描表内，但仍保持精简，必要时将 deps handler 拆入独立 `health_deps.go`）。
- [ ] **Step 4: 运行测试验证通过**
  Run: `go test -race . ./internal/obs/ -v`
  Expected: PASS。

---

### Task 12: `verifySchemaReady()` 升级为表 + 列真校验 + 全仓门禁收口

**Files:**
- Modify: `internal/storage/store_impl_migrations.go:18-58`
- Test: `internal/storage/store_migrations_verify_test.go` (Create)

**Interfaces:**
- Produces: `verifySchemaReady` 对 `autoMigrateModels()` 全部模型既校验 `HasTable(m)` 又通过 `gorm.Statement.Parse` 逐持久列校验 `HasColumn(m, field.DBName)`，缺列 fail-closed 并输出 `table.column`。

- [ ] **Step 1: 写失败测试**（`internal/storage/store_migrations_verify_test.go`）
  打开临时 SQLite 库完成正常初始化 → 执行 `ALTER TABLE tasks DROP COLUMN reply_state`（若驱动 SQLite 不支持某索引列则挑选无索引列如 `silenced_floor` 或 `fail_reason`）→ 调用 `s.VerifySchemaReady(ctx)` → 断言返回非 nil error 且错误文本包含 `"tasks.silenced_floor"`（精确表名.列名）与 `"ARGUS_MIGRATE_MODE=job"`；完整库调用 `VerifySchemaReady(ctx)` 返回 `nil`。
- [ ] **Step 2: 运行测试验证失败**
  Run: `go test -race ./internal/storage/ -run TestVerifySchemaReadyDetectsMissingColumn -v`
  Expected: FAIL（当前 `verifySchemaReady` 只检表存在，删列后仍返回 `nil`）。
- [ ] **Step 3: 实现**
  在 `internal/storage/store_impl_migrations.go` 的 `verifySchemaReady` 中：
  ```go
  for _, m := range autoMigrateModels() {
      if !s.db.Migrator().HasTable(m) {
          return fmt.Errorf("storage: ARGUS_MIGRATE_MODE=verify 校验失败：表（模型 %T）缺失——先以 ARGUS_MIGRATE_MODE=job 跑 Migration Job", m)
      }
      stmt := &gorm.Statement{DB: s.db}
      if err := stmt.Parse(m); err != nil {
          return fmt.Errorf("storage: verify 解析模型 %T 失败: %w", m, err)
      }
      for _, f := range stmt.Schema.Fields {
          if f.DBName == "" || f.IgnoreMigration {
              continue
          }
          if !s.db.Migrator().HasColumn(m, f.DBName) {
              return fmt.Errorf("storage: ARGUS_MIGRATE_MODE=verify 校验失败：列 %s.%s 缺失——先以 ARGUS_MIGRATE_MODE=job 跑 Migration Job",
                  stmt.Schema.Table, f.DBName)
          }
      }
  }
  ```
- [ ] **Step 4: 全仓最终门禁回归**
  1. `gofmt -l .`（期望为空）
  2. `go test -race ./...`（全仓通过）
  3. `go run . archcheck`（架构策略/依赖/400 行/词表全绿）
  4. `go run . modcheck`（模块门禁全绿）
  5. `go run . covergate`（覆盖率棘轮全绿）
  6. `go run . docgen --check`（若 Makefile 有文档校验，确认零漂移）

---

## Self-Review Checklist（已逐项核对）

1. **Spec 覆盖完整性**：Spec §2.1→Task 1、§2.2→Task 2、§2.3→Tasks 2–3、§3.1→Tasks 4 & 6、§3.2→Task 4、§3.3→Task 5、§4.1→Task 7、§4.2→Task 6、§4.3→Tasks 8–10、§5.1→Task 11、§5.2→Task 12。100% 覆盖无遗漏。
2. **零占位符**：全部任务均有明确文件路径、接口签名、失败测试场景、实现要点与验证命令。
3. **跨任务类型与命名一致**：`FinishOptions{NoRetry}`、`ResetRunningToPendingWithLimit`、`DefaultMaxReclaims`、`reportview.Report.ReportMode`、`poster.Result.Degraded`、`parseDiffHunkLines`、`clampCommentBody`、`Poller.DynamicTargets/MaxPages`、`workcopyGate`、`IsSuppressionCommand`、`obs.SetLLMReachable` 前后完全一致，且与源码真实结构体（如 `plugin.DiffContext.Text`、`storage.ListTenantRepos`、`reportmode.Simple/Both/Detailed`）100% 对齐。
4. **架构合规预检**：提前标注了 `architecture-policy.yaml` 的 `max_file_lines: 400` 与 `poster.requires` 补 `reportmode` 登记，避免返工。
