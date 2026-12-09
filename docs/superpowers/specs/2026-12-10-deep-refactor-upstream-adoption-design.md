# 深重构设计稿：执行面/事件面/租约面向 oekit+oagentkit 上游收编（破坏性）

日期：2026-12-10
状态：Phase 1 实施中
输入：https://oekit.github.io/llms.txt 、https://oagentkit.github.io/llms.txt
      （2026-12-10 抓取，能力面以当日上游为准）
原则：用户已拍板「可破坏性重构」。凡 argus 手写面与上游组件语义重叠 ≥60%
者，收编上游并**删除手写面**（不是包一层适配壳长期共存）；
破坏性接口变更直接做，保留旧别名一个版本周期后删除。

## 一、目标对照（手写面 → 上游）

| # | argus 手写面 | 上游组件 | 重叠度 | 相位 |
|---|---|---|---|---|
| R1 | `internal/poller`（手写轮询循环 + 退避 + 停止语义） | oekit **timertask**（分片定时任务 + 可靠投递（租约+Ack）+ local cron） | 高 | Phase 1（本批） |
| R2 | `internal/storage/event_outbox`（手写 outbox 表+投递循环） | oagentkit queue **outbox**（DB 即队列） | 高（PG 形态）/中（SQLite） | Phase 2 |
| R3 | `leader_leases` + 迁移/选主租约（三方言手写） | oagentkit queue **pglease/sqllease** | 高（PG）；MySQL/SQLite 保留手写 | Phase 2 |
| R4 | `internal/worker`（手写任务 worker 池） | oagentkit queue **worker** | 中 | Phase 3 |
| R5 | SSE 进度扇出（progress.Bus + EventSeen 去重 + 单飞） | oekit **pkg/sse**（游标回放）+ **pkg/subhub**（快照订阅表） | 中 | Phase 3 |
| R6 | `internal/harness` PluginHarness 事件/执行记录（V13.1 加固后的手写生命周期） | oagentkit runtime **progress**（有损广播）+ hookx | 中低（V13.1 刚加固，语义已对齐上游形态） | 暂缓——评估后如 runtime 提供等价执行记录再收 |
| R7 | 手写 cron（pg-backup cronjob 等） | oekit timertask **local cron** | 中 | Phase 2 附带 |

不做：R6 暂缓理由——PluginHarness 的容量/TTL/强制终态是 V13.1 刚按评审 P0
加固的语义，上游未见等价「执行记录 + 幂等摘要」面；盲收会丢掉评审要求的
正确性语义。其余低重叠面（guardx/llm/textx/tools/skillkit/rag/mcpkit）
argus 已是直接消费方，无手写面可删。

## 二、Phase 1（本批）：poller → oekit timertask

### 2.1 现状（被破坏面）
- `internal/poller`：手写轮询循环（interval 退避、POLL_REPOS 清单、
  POLL_INTERVAL=0 总闸），runner.Execute 消费 pending 任务。
- 43 已关轮询（webhook 直连），20 仍在轮询形态——收编后两环境行为统一为
  timertask 可靠投递。

### 2.2 目标形态（破坏性）
- `internal/poller` 包删除；新增 `internal/pollertask`：
  - 用 timertask 的**可靠投递（租约+Ack）**替代「取 pending → Execute →
    失败回写」的手写语义：任务分片领取带租约，Execute 成功 = Ack，
    失败 = 租约到期重投（替代手写 next_retry_at 退避的轮询侧职责，
    runner 侧退避语义不变）。
  - POLL_INTERVAL=0 语义保留：timertask 调度器不启动（等价现总闸）。
  - POLL_REPOS 语义保留：分片定义只含清单内仓库。
- **破坏点**：`poller.Start/Stop` API 删除；bootstrap 装配改
  `pollertask.New(scheduler)`；`webhook_ensure` 巡检并入 timertask cron 条目。

### 2.3 验收
- 20 环境等价回归：轮询消费 pending 任务 → done/failed 终态一致；
- 租约回收：worker 崩溃后任务可被重投（新测试）；
- 总闸关闭 = 零 goroutine 泄漏（lifecycle 管理下随优雅关停退出）；
- 门禁：全量 test/race、arch 0 blocking、cover 棘轮不降、lint。

## 三、Phase 2（下批）：outbox/租约收编
- R2：event_outbox 表语义迁 oagentkit queue/outbox（PG 走其原生实现；
  SQLite/MySQL 以 timertask 可靠投递兜底）；表保留只读一个版本后 DROP。
- R3：PG 部署形态（43=PG）把 automigrate/poll 租约切 pglease；非 PG 保留。
- R7：pg-backup cronjob 迁 timertask local cron（同调度面统一观测）。

## 四、Phase 3：SSE/worker 收编
- R5：progress SSE 游标回放切 oekit pkg/sse（替代 EventSeen 手写去重环）；
- R4：internal/worker 并入 oagentkit queue worker。

## 五、全局门禁（每相位不变）
`go test -p4 ./...` 全量、改动包 `-race`、`make arch`（阈值只降不升）、
`make lint`、`make cover`（棘轮不降）、`make docs-check`、e2e authz 探针。

## 六、回滚
每相位独立 PR；保留上一 tag 回滚锚（43: `sha-797fbf6` 系；Phase 1 回滚 =
revert PR + 旧 poller 装配，无表结构变更，零数据迁移）。
