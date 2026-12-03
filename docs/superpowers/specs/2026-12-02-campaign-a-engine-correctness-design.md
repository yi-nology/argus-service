# 战役 A：Argus 后端引擎正确性与线上止血设计规格

- **日期**：2026-12-02
- **状态**：已批准（待实施）
- **仓库**：`argus`（`/Users/zhangyi/my_project/lacus/argus`）
- **方案路线**：方案 1 —— 零破坏性 Schema 变更的纵深止血（不新增数据库表、不破坏外部 HTTP/IDL 契约，支持现有 43 / 20 环境滚动升级）

---

## 1. 背景与目标

全景代码体检在 `argus` 核心审查引擎中定位了 5 项 P0 级正确性/可靠性破口及多项 P1 级线上隐患：

1. 优雅停机排水（`ARGUS_WORKER_GRACE`）在 `SIGTERM` 时因共享 `app.Context()` 而完全失效；
2. 多副本启动即复位阈值（30s）过短且无毒任务死信隔离，导致误抢双跑或 OOM `CrashLoopBackOff` 死循环；
3. `report_mode=simple` 违约仍发全量深度报告，`both` 顺序相反，且 `severityCounts` 漏判 `"critical"` 导致高危漏洞落入 `low` 并可能被放行 `Go`；
4. `DryRun` 评测模式在真实 PR 发出并永久残留“🔍 审查中”僵尸评论；
5. `RunReviewOnly` 漏初始化 `llmFailoverBase` 致单次 LLM 切换永久瘫痪后续 `code_review` 自动通过；简报与写作路径直调全局 `r.LLM` 击穿多租户 LLM 与 Token 计费隔离；
6. 预算超限与 401/403/404 永久性错误被盲目排期自动重试；僵尸 Worker 被 DB fencing 拒绝后仍覆写 PR 评论；原始 Go 错误直出用户面；
7. 行内评论不校 diff hunk 行号，1 条越界导致整批行内意见蒸发且无条件伪造“当前账号与 PR 作者相同”报错；决策简报每次新建刷屏；大报告缺 65KB 截断保护；
8. `/readyz` 把外部 LLM 可达性绑死进 Pod Readiness，外部抖动导致控制台与 Webhook 全站 503；`verifySchemaReady` 只验表不验列，漏跑加列迁移照常放行 Ready；
9. Poller 三振跳过未生效、只认静态 env 仓且分页写死 90 条；`progress.Event` 两处漏填 `Tenant`；克隆失败 5 处重复重试并静默吞掉；评论问答错误未脱敏且 `suppress`/`restore` 绕过写权限门控。

**战役 A 的目标**：在不引入破坏性 Schema 迁移或 API 变更的前提下，将以上全部 9 类缺陷系统性根治，并为每一项建立确定性的自动化回归单测，确保 `go test -race ./...`、`archcheck`、`covergate`、`modcheck` 全绿。

---

## 2. 模块 1：运行时生命周期、任务调度与容错状态机

### 2.1 真优雅停机排水
- **文件**：`internal/bootstrap/subsys_tickers.go`
- **根因**：`startWorkerPool` 将 `app.Context()` 传给 `wp.Start(ctx)`。`oekit/bootstrap` 收到 `SIGTERM` 后先 cancel `app.Context()`，随后进入 `PhaseClose` 调 `wp.Close(closeCtx)`。上游 `oagentkit/queue/worker.Pool` 将 `runCtx` / `hbCtx` 派生自 `Start(ctx)` 入参，导致 `Close` 未执行时在途任务已被瞬间硬杀。
- **设计**：
  - 在 `startWorkerPool` 内创建独立根上下文 `poolCtx, poolCancel := context.WithCancel(context.Background())`，调用 `wp.Start(poolCtx)`；
  - 在 `app.AddResourceTimeout("worker", cfg.WorkerGrace, ...)` 回调内执行：
    ```go
    defer poolCancel()
    return wp.Close(closeCtx)
    ```
  - 上游 `wp.Close(closeCtx)` 会先停止领取新任务，等待所有在途 Worker 自然完成（同时 `hbCtx` 保持存活继续续心跳）；仅当超过 `closeCtx`（即 `cfg.WorkerGrace`）时才强制取消 `runCtx`。
- **不变量**：`app.Context()` 取消后，已在执行中的任务不会立刻观察到 `ctx.Done()`，直到自然收尾或达到 `cfg.WorkerGrace`。

### 2.2 多副本安全复位与毒任务死信隔离
- **文件**：`main.go`、`internal/storage/store_impl_task_lifecycle.go`、`internal/storage/store.go`
- **设计**：
  - 将 `main.go` 中 `resetRunningOnBoot` 的失联阈值从 `30*time.Second` 提升至常量 `bootStaleTaskAfter = 90 * time.Second`（对齐 `oagentkit/queue` 心跳 15s × 5 安全线），避免健康副本因短时 DB/GC 抖动被新启动副本误抢双跑。
  - `Store` 暴露 `ResetRunningToPendingWithLimit(ctx context.Context, staleAfter time.Duration, maxAttempts int) (requeued int64, deadLettered int64, err error)`（保留原有 `ResetRunningToPending(ctx, staleAfter)` 兼容入口，内部委托 `maxAttempts = defaultMaxReclaims = 3`）：
    - 逐条原子复核 `id = ? AND status = 'running' AND (heartbeat_at IS NULL OR heartbeat_at < ?)`；
    - 预取当前 `attempt`：
      - 若 `maxAttempts > 0 && attempt+1 >= maxAttempts`：直接原子更新为 `status = 'failed'`、`attempt = attempt + 1`、`next_retry_at = NULL`、`finished_at = now`、`fail_reason = "任务多次异常中断（疑似进程 OOM 或运行超时），已停止自动重试；请检查 PR 规模与服务日志后手动重审"`；计入 `deadLettered`；
      - 否则：原子更新为 `status = 'pending'`、`attempt = attempt + 1`、`runner_id = ''`；计入 `requeued`；
    - 对所有复位与死信任务释放预算预留 `releaseTaskReservations(..., ReservationReleased, now)`。
  - `main.go` 的 `resetRunningOnBoot` 传入 `cfg.TaskMaxRetries`（若 `<= 0` 则默认 3），并在 `deadLettered > 0` 时输出 `WARN argus.boot.running_dead_lettered`。

### 2.3 永久性失败禁止自动重试、Fencing 守卫评论与可读故障诊断
- **文件**：`internal/storage/store_impl_task_lifecycle.go`、`internal/storage/store.go`、`internal/runner/finalize.go`、`internal/runner/runner_impl_execute.go`、`internal/runner/runner_impl_usage.go`、`internal/runner/runner_failure_classify.go`（新文件）
- **设计**：
  1. **禁止重试语义**：
     - 在 `storage` 新增 `FinishOptions { NoRetry bool }` 与 `FinishTaskFencedWithOpts(ctx, id, status, verdict, report, resultJSON, failReason, tokensUsed, summaryCommentID, opts)`（原有 `FinishTaskFenced` 透传零值 `FinishOptions{}` 保持向后兼容）。
     - 当 `status == StatusFailed` 时仍递增 `attempt`；仅当 `!opts.NoRetry` 时写入 `next_retry_at = now + retryBackoff(5m, attempt+1)`，当 `opts.NoRetry` 时显式写入 `next_retry_at = nil`。
  2. **永久错误分类与用户友好文案（`runner_failure_classify.go`）**：
     - 提供 `classifyUserFailure(err error) (noRetry bool, userSummary string)`：
       - 先经 `logredact.Redact(err.Error())` 脱敏；
       - 命中认证/授权失败（`401`、`403`、`unauthorized`、`forbidden`、`invalid token`、`permission denied`、`bad credentials`）→ `noRetry=true`，文案：“平台访问令牌无效或缺少仓库权限，请管理员检查平台账户凭据后重试”；
       - 命中资源不存在（`404`、`not found`、`repo gone`）→ `noRetry=true`，文案：“目标仓库或 PR/MR 不存在，任务已终止”；
       - 命中显式预算/配置永久错误 → `noRetry=true`；
       - 命中 LLM 限流（`429`、`rate limit`、`too many requests`）→ `noRetry=false`，文案：“上游模型接口触发限流，系统将自动退避重试”；
       - 命中超时（`deadline exceeded`、`timeout`）→ `noRetry=false`，文案：“审查执行超时，系统将自动退避重试”；
       - 其余未知错误 → `noRetry=false`，保留脱敏后截断摘要（≤240 字符）。
     - `rejectByBudget` 显式传 `NoRetry: true`。
     - `handleRunFailure` 据 `noRetry` 决定 PR marker 文案：若 `noRetry` 或已达 `TaskMaxRetries`，直接提示终态失败与排查建议，不再谎称“数分钟后将自动重试”。
  3. **Fencing 守卫 PR 评论**：
     - 将 `handleRunFailure` 和 `rejectByBudget` 的 `updateMarker` 全部从 `terminalWrite.AfterWrite` 迁移至 `terminalWrite.AfterWriteLive`；
     - 仅当 DB 原子终态写入未被 fencing（当前 Worker 仍是合法持有者）时才更新 PR 状态评论，杜绝僵尸 Worker 覆写新接管实例的 PR 状态。

---

## 3. 模块 2：审查管线正确性与多租户隔离

### 3.1 `report_mode` 完整履约与 `critical` 裁决修正
- **文件**：`internal/runner/runner_impl_decision.go`、`internal/runner/runner_impl_report.go`、`internal/reportview/report.go`、`internal/poster/poster.go`
- **设计**：
  1. **修复 `critical` 计数与裁决**：
     - `severityCounts(fs []domain.Finding) (critical, high, medium, low int)`：显式匹配 `"critical"` 归入 `critical`，`"high"` 归入 `high`，`"medium"` 归入 `medium`，其余归入 `low`。
     - `decisionConclusion(verdict string, critical, high int) string`：
       - `verdict == "request_changes" || critical > 0` → `DecisionNoGo`（`"No-Go"`）；
       - `verdict == "approve" && critical == 0 && high == 0` → `DecisionGo`（`"Go"`）；
       - 其余 → `DecisionCondGo`（`"有条件 Go"`）。
     - 简报头部与降级文案同步输出四档统计：`critical %d · high %d · medium %d · low %d`。
     - 当 `mode == reportmode.Simple` 且 LLM 降级时，文案改为 `（简报生成降级：共发现 %d 条意见，请前往控制台任务详情查看完整明细）`，不再出现误导性的“逐条见下方深度报告”。
  2. **`reportview.Report.ReportMode` 驱动 `Poster.Post` 真分流**：
     - `reportview.Report` 新增 `ReportMode string` 字段（由 `runner` 在 `assembleReport` 写入 `reportmode.Resolve(knobs.reportMode, r.Cfg.ReportMode)`，空默认 `detailed`）。
     - `Poster.Post` 行为严格对齐 `reportmode` 契约：
       - `detailed`（默认/空）：保持现行逻辑（行内评审 + 总结深度报告，无简报）；
       - `both`：**先发/更新决策简报**（锚点评论，见 §4.2），再发行内评审与深度总结报告，实现“简报在前、深度在后”；
       - `simple`：**仅发/更新决策简报**（将其评论 ID 作为 `SummaryCommentID` 写回 `review_targets`）+ 提交**不含行内评论的评审事件**（`sendReview(..., nil)`，确保 PR 审批状态与合并门禁语义不丢），**不发深度总结报告与行内评论**。

### 3.2 `DryRun` 零外部副作用守卫
- **文件**：`internal/runner/runner_impl_announce.go`
- **设计**：
  - 在 `setStartMarker` 入口增加统一守卫：
    ```go
    if r.SDK == nil || task == nil || task.DryRun || task.Kind == domain.TaskKindDiffPreview || task.Number == "" {
        return
    }
    ```
  - 覆盖任务开始、阶段推进、失败告知、预算拒载、CI 归因全部 marker 更新路径，确保 `dry_run=true` 对远端代码托管平台严格执行 0 次写调用。

### 3.3 `RunReviewOnly` 永久降级修复与多租户 LLM / 预算隔离
- **文件**：`internal/workflow/requirement/workflow_impl_orchestrate.go`、`internal/runner/runner_impl_decision.go`、`internal/runner/runner_impl_writing.go`
- **设计**：
  1. `runReviewOnly` 入口补全 `w.llmFailoverBase = obs.LLMFailoverTotal()`（与 `run` 保持一致）。
  2. `buildDecisionReport`、`runCIAnalysis`、`runDiffPreview` 及 `runWriting` 统一通过 `b := r.modelBundle(ctx)` 获取当前租户的 `b.LLM`：
     - 若 `b == nil || b.LLM == nil`：`buildDecisionReport` 走优雅降级（规则版简报），写作路径返回显式错误 `"当前租户未配置可用 LLM 模型"`，杜绝 nil 解引用 panic。
  3. Token 计费隔离：
     - 为写作路径与简报路径按调用前后 `before := b.LLM.UsedTokens(); ...; delta := max(0, b.LLM.UsedTokens()-before)` 或优先使用传入任务 `budget.Used()` 统计单次任务消耗，并把写作路径消耗记入 `budget`（若非 nil），彻底消除将进程全局累计 Token 误记到单任务的跨租户串账问题。

---

## 4. 模块 3：PR 评论精准降级、防刷屏与 Poller / 评论安全补齐

### 4.1 行内评论 Diff Hunk 校验与精准降级
- **文件**：`internal/poster/poster_inline.go`、`internal/poster/poster.go`、`internal/runner/runner_impl_execute_post.go`
- **设计**：
  1. **Diff Hunk 行号解析**：
     - 新增纯函数 `parseDiffHunkLines(diffText string) map[string]map[int]struct{}`（独立文件 `internal/poster/poster_hunk.go`），解析 unified diff 全文（`diff.Text`）中每个文件的 `+++ b/<path>` 与 `@@ -oldStart[,oldLen] +newStart[,newLen] @@` 及后续行：空格上下文行与 `+` 新增行推进 newLine 并加入该文件合法集合；`-` 删除行不推进 newLine；`diff --git` 开启新文件段。
     - 在 `prepareInline` 中，当 `diff != nil` 且 `diff.Text != ""` 且该文件存在解析出的 hunk 集合时，校验 `f.Line` 是否在合法集合内；不在 hunk 内的 finding 提前剔除出 `inlineFindings`，并累计 `droppedOutOfHunk`，将清晰说明写入 `rep.Degraded`（如 `"%d 条意见的行号不在本次变更 diff 上下文中，仅在总结报告中展示"`）。若 `diff.Text == ""`（无 diff 文本的单测或截断场景），保持原文件名校验不误伤。
  2. **精准分类降级（杜绝伪造“同作者”告警）**：
     - 新增 `isSelfReviewError(err error) bool`：匹配各平台自审限制特征（`own pull`、`reject your own`、`approve your own`、`cannot review your own`、`author cannot`、`self-approval`、`can not approve your own`）。
     - `createReviewWithFallback` 逻辑：
       - 第 1 次按原 `event` + `comments` 提交；成功则返回 `(true, len(comments))`；
       - 若失败且 `isSelfReviewError(err) && event != "COMMENT"`：
         - 降级为 `COMMENT` + `comments`，附加真实原因提示“⚠️ 平台限制：当前机器人账号与 PR 作者相同，无法提交 `<event>` 评审，已降级为评论”；
         - 若仍失败（行内评论本身 422）：去 `comments` 并以 `inlineCount=0` 重建 `reviewBody` 再提纯 `COMMENT`；
       - 若失败且非自审错误（例如行内位置 422）且 `len(comments) > 0`：
         - **保留原始 `event`**（不削弱 `REQUEST_CHANGES` 门禁！），去 `comments` 并用 `inlineCount=0` 重建 `reviewBody` 提交纯评审事件；
         - 若保留原 `event` 仍触发 `isSelfReviewError(err2) && event != "COMMENT"`，再降级为纯 `COMMENT` 并附自审提示；
       - `Poster.Result` 增加 `Degraded []string`（携带 `prepareInline` 新增的降级条目），`runner` 在落库渲染报告时合并进去，确保数据库报告与 PR 评论事实一致。

### 4.2 决策简报锚点更新与 60K 字符平台长度守卫
- **文件**：`internal/poster/poster.go`、`internal/poster/poster_summary.go`、`internal/poster/poster_decision.go`（新文件）
- **设计**：
  1. **决策简报锚点更新（防刷屏）**：
     - 决策简报正文末尾固定附机器锚点 `<!-- argus:decision task_id=<id> head=<sha> -->`（校验正则 `decisionHeaderRe`）；
     - 投递简报走 `postDecisionFor(ctx, taskID, pr, decisionBody)`：先扫描既有评论（同 `summaryByScan` 限 5s 超时 + 作者校验），命中同 PR 旧简报评论则原地更新（同 head）或轮换删旧建新（新 head，删除失败降级原地更新），未命中时经副作用闸新建 `comment:decision:<taskID>:<headSHA>`。
  2. **平台评论 60,000 runes 安全截断**：
     - 新增纯函数 `clampCommentBody(body string, maxRunes int) (string, bool)`（默认 `maxCommentRunes = 60000`，为 GitHub/Gitea/Forgejo 65,536 限制留足余量）；
     - 超限时优先保留 HTML 锚点注释头（首行 `<!-- argus:report ... -->` 或尾行 `<!-- argus:decision ... -->`），截断正文尾部并闭合任何未闭合的 `<details>` / 代码围栏，附加清晰尾注：`> ⚠️ 本报告内容超过代码托管平台单条评论长度上限，已自动精简尾部明细；完整报告请在 Argus 控制台查看。`
     - 在 `postSummaryFor` 与 `postDecisionFor` 投递前统一调用。

### 4.3 Poller 闭环、克隆单次短路显式降级与评论安全止血
- **文件**：`internal/poller/poller.go`、`internal/bootstrap/subsys_startup.go`、`internal/runner/runner_impl_announce.go`、`internal/runner/runner_impl_inject.go`、`internal/runner/runner_impl_lifecycle.go`、`internal/service/service_impl_comment.go`
- **设计**：
  1. **Poller 三修 + 租户事件修复**：
     - 三振真跳过：`missStreak[key]` 增加 `pausedUntil time.Time`；当 `st.n >= 3` 且 `now.Before(st.pausedUntil)` 时，在调用 `ListCRs` **之前**直接 `continue` 跳过（不再每轮狂发 404），`pausedUntil = now + 1*time.Hour` 满冷却后允许探测 1 次以支持仓库恢复自愈。
     - 动态仓库并集：`Poller` 新增可选字段 `DynamicTargets func(context.Context) []Target`，`bootstrap.startPoller` 注入从 `store.ListTenantRepos` 读取动态登记仓库的回调，每轮与静态 `Targets` 按 `platform:owner/repo` 去重合并；启动条件从 `len(targets) == 0` 放宽为只要 `cfg.PollInterval > 0` 即启动（若某轮合并目标为空则静默跳过该轮）。
     - 分页上限可配：`Poller` 新增 `MaxPages int`（默认 `5`，即 150 个 open PR，替换写死的 `3`）。
     - `poller.publishCreated` 与 `runner.publishDelta` 补齐 `Tenant: t.TenantID`（确保多租户 SSE 事件归属正确）。
  2. **克隆失败单任务级缓存 + 用户可见降级**：
     - 在 `runner` 准备上下文阶段（`prepareContext` / `buildPluginTask`）增加任务级 `workcopyFailed` 标记（挂载在任务局部上下文或 `ptask.Artifacts[plugin.ArtifactWorkcopyFailed]`）：首个需要 workcopy 的注入点克隆失败后记录原因，后续注入点（SAST / CodeGraph / ImpactView / CodeSearch / OCR）直接短路跳过（不再 5 处重复克隆退避），并在 `assembleReport` 时向 `rep.Degraded` 写入一条明确提示：“仓库源码拉取失败，静态安全扫描与代码影响面分析已跳过，本轮仅基于 PR Diff 审查”。
  3. **评论安全止血与脱敏**：
     - `service_impl_comment.go` 的 `answerComment` 报错回帖出口统一走 `logredact.Redact` 且截断为安全摘要（不把原始内部错误栈发到 PR 上）。
     - 将 `dispatchSuppression` 移到 `actorCanDrive` 权限门校验之后，并在 `dispatchSuppression` 执行前强制校验 `s.actorCanDrive(...)`（无写权限者返回 `commentcmd.GateDeniedText`），彻底封堵公开仓路人 `@argus suppress` 消音安全告警漏洞。

---

## 5. 模块 4：探针解耦与迁移真验列门禁

### 5.1 `/readyz` 解耦外部 LLM 依赖
- **文件**：`main.go`、`internal/obs/obs.go`
- **设计**：
  - `/readyz` 移除 `llm` Checker，仅保留本服务不可替代的硬依赖：`db`（`store.Ping`）和（严格模式下）`in_flight_guard`。外部 LLM 上游抖动不再导致 K8s 摘光 Argus Pod 瘫痪 Web 控制台与 Webhook 接收。
  - 新增只读非鉴权（或同 `/healthz` 基础设施探针级）依赖诊断端点 `GET /health/deps`：返回 `{db: "ok|fail", llm: "ok|degraded|disabled"}`（HTTP 200，脱敏不泄露 URL/Key），同时更新 Prometheus Gauge `argus_llm_reachable`（`1` 可达 / `0` 不可达）供告警消费。

### 5.2 `verifySchemaReady()` 升级为“表 + 列”真校验
- **文件**：`internal/storage/store_impl_migrations.go`
- **设计**：
  - 在 `verifySchemaReady` 遍历 `autoMigrateModels()` 时，先确认 `HasTable(m)`，随后通过 `stmt := &gorm.Statement{DB: s.db}; stmt.Parse(m)` 取得 `stmt.Schema.Fields`，对每个非忽略持久化列（`field.DBName != "" && !field.IgnoreMigration`）执行 `s.db.Migrator().HasColumn(m, field.DBName)`；
  - 缺失任一列立即 fail-closed 返回明确错误：`storage: ARGUS_MIGRATE_MODE=verify 校验失败：列 %s.%s 缺失——先以 ARGUS_MIGRATE_MODE=job 跑 Migration Job`；
  - 三方言安全（SQLite / PostgreSQL / MySQL 均由 GORM Migrator 原生支持 `HasColumn`）。

---

## 6. 测试与验证门禁

所有修改遵循 TDD（先写失败单测验证缺陷复现，再实现修复，再回归验证）：

1. **单元测试清单**：
   - `internal/bootstrap`：验证 `SIGTERM`（取消 `appCtx`）后在途 Worker 不被立刻掐断，而是自然完成直到 `Close(graceCtx)`；
   - `internal/storage`：验证 `ResetRunningToPendingWithLimit` 递增 `attempt` 且达到上限转 `failed`（`next_retry_at == nil`）并释放预留；验证 `FinishTaskFencedWithOpts(NoRetry: true)` 落 `failed` 但 `next_retry_at == nil`；验证 `verifySchemaReady` 删掉某列后必报错拒启；
   - `internal/runner`：验证 `severityCounts` 区分 `critical` 且 `critical > 0` 判 `No-Go`；验证 `DryRun=true` 下 `setStartMarker` 零 SDK 写调用；验证 `handleRunFailure` 与 `rejectByBudget` 在 `fenced=true` 时不更新 PR marker；验证 `rejectByBudget` 设 `NoRetry=true`；验证 `DecisionBrief` / `runDiffPreview` 走租户 `modelBundle(ctx)` 且不混用全局 `UsedTokens`；验证克隆失败单次短路并写入 `rep.Degraded`；
   - `internal/workflow/requirement`：验证 `RunReviewOnly` 在进程历史发生过 failover 后不再误触发 `R5.L` 降级；
   - `internal/poster`：验证 `report_mode=simple` 不发深度报告和行内评论、`both` 先发简报再发深度报告；验证 `parseDiffHunkLines` 精确剔除越界行号；验证非自审 422 不伪造“账号与 PR 作者相同”且保留 `REQUEST_CHANGES`；验证简报锚点更新防刷屏；验证 `clampCommentBody` 超过 60K runes 安全截断且保锚点；
   - `internal/poller`：验证三振后在冷却期内真实跳过 `ListCRs` 调用、合并动态 `DynamicTargets`、自定义 `MaxPages`、`publishCreated` 携带 `Tenant`；
   - `internal/service`：验证无写权限用户发 `@argus suppress` 被 `actorCanDrive` 拒绝；验证 QA 报错经 `logredact.Redact` 脱敏；
   - `main_test.go`：验证 LLM 不可达时 `/readyz` 仍返回 200 且 `/health/deps` 如实上报 `llm=degraded`。
2. **全仓门禁**：
   - `go test -race ./...` 全绿；
   - `go run . archcheck`、`go run . modcheck`、`go run . covergate` 全绿。
