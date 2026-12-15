# 分布式执行平面 V14（多副本执行正确性设计）

- 日期：2026-12-16
- 状态：设计稿（待评审；批次与验收见 §5）
- 上游：总纲 [#148](https://github.com/yi-nology/argus-service/issues/148)（V14）、
  [#149](https://github.com/yi-nology/argus-service/issues/149)（G5 分布式正确性 +
  验收「2 副本接管 + 陈旧结果拒绝 + 事件断连补读」）
- 关联：北极星 `2026-12-15-review-platform-north-star.md`（V14 = 必须投入的可靠性地基）、
  V11 设计稿（委派执行契约）、`docs/design/roadmap.md`（v7.4–v7.5 正确性收口基线）

## 1. 背景与目标

V14 不是「再写一套调度器」，是把**既有围栏机制补成闭环**：当前多副本正确性靠
「心跳复位被动兜底 + RunnerID 终态围栏 + leader 租约」三件拼出来，规模化后四个
缺口会逐一暴露（接管慢、僵尸窗口、意图越权、事件断档）。目标：**执行归属有权威
租约、接管有显式协议、僵尸拿不回写许可、事件可断连补读**——#149 三条验收全过。

## 2. 现状接缝（2026-12-16 源码核对）

| 接缝 | 位置 | 现状 |
|---|---|---|
| 任务领取 | `worker.StoreQueue.ClaimNextPending` | 一次性领取（pending→running），无领取后租约 |
| 心跳复位 | `storage.ResetRunningToPending(staleAfter)`（含 maxAttempts 死信） | **被动兜底**：心跳过期才回 pending，接管延迟 = staleAfter |
| 终态归属围栏 | `storage.FinishTaskFenced(WithOpts)` + `RunnerID` | 归属易主（stale 重置）后旧执行体终态写入被拒，公告/指标一并跳过 |
| leader 租约 | `storage/lease.go`（`TryAcquire`/`Release`，PG 走 pglease：DB 时钟 + fencing 墓碑） | 选主在用（迁移租约亦有失租取消语义），**未覆盖审查任务执行期** |
| 效果围栏 | `internal/effect`（pending/done/uncertain + resolver 对账） | 外部写有闸；**epoch 与 Intent 强绑定留后续**（#63 延续） |
| 可靠事件 | Outbox + 跨实例 fanout（v7.5 #67） | 任务状态事件跨副本实时；delegated 执行事件仍是进程内 ring |
| 委派事件流 | `internal/harness`（Watch 游标 + maxEvents 环 + EventTruncated 哨兵） | **单副本内**可订阅/补读；跨副本无持久补读面 |

## 3. 缺口 → 目标契约

### 3.1 执行租约（任务级，新）

- 领取即授租：`ClaimNextPending` 在同事务内写 `exec_leases(task_id, holder, epoch,
  expires_at)`（复用 leader_leases 的 DB 时钟语义与方言分流，不另造锁原语）；
- 执行期续约：runner 心跳线程按 `TTL/3` 续约；续约失败 = 失租 → 取消执行（复用
  迁移租约的 fencing-cancel 语义），不等 staleAfter；
- 租约与 RunnerID 的关系：lease holder = RunnerID；`FinishTaskFenced` 改按
  （holder, epoch）围栏——租约过期/易主后旧执行体一切写面（终态、公告、效果、
  事件）全被拒。**心跳复位保留**为租约表的对账兜底（双重保险，语义不变）。

### 3.2 接管协议（显式，新）

- **被动接管**（staleAfter 复位重领）保留为兜底；
- **主动接管**（优雅交接，新）：控制面 `POST /tasks/:id/handoff`（canDecide 档）
  把租约 epoch+1 并置接管标记——旧执行体下次续约/围栏点被拒即优雅退场（取消 +
  降级落 failed 让接管方重跑），不硬杀；
- 接管审计：handoff 动作进 audit_log + 任务 artifacts（`handoff_from/to/epoch`）；
- **陈旧结果拒绝** = 3.1 的 epoch 围栏全写面生效（终态/公告/效果 Intent），
  验收断言：旧执行体的终态写入被 fenced 拒绝且零外部写。

### 3.3 epoch × Intent 强绑定（补 #63 延续）

- `internal/effect` 的 Intent 行增 `epoch` 列（默认 0 = 兼容存量）：Prepare 时
  写入当前执行 epoch；Confirm/Commit 时校验 epoch 未易主——**僵尸执行体拿不回
  外部写许可**（#63 的「闸内 Prepare 复查」升级为强绑定）；
- resolver 对账路径不受影响（uncertain 对账不依赖 epoch 归属）。

### 3.4 事件断连补读（delegated 执行事件持久化）

- Watch 的进程内 ring 保留（低延迟实时面）；**事件追加落 outbox 语义的持久表**
  `exec_events(task_id, seq, type, payload, created_at)`（与可靠事件同表族或同
  outbox 分区；上限裁剪口径与 harness ring 一致，EventTruncated 语义前移到存储层）；
- 断连补读 = `GET /tasks/:id/events?after=<seq>`（游标语义与 Watch 一致，返回
  + `truncated` 哨兵）——跨副本/进程重启后仍可补读；
- 写入面：harness publish 时同步 append（best-effort，失败只告警不阻断执行）。

## 4. 明确不做

- 不引入外部协调组件（etcd/redis）：复用 DB 租约原语（pglease 语义），模块化单体不变；
- 不做跨机 exactly-once 执行承诺（沿用「结果未知先对账」纪律）；
- 不改任务状态词表（pending/running/done/failed/stale 不动，接管走租约与 epoch）；
- 不做通用任务调度平台（只服务审查任务执行面）。

## 5. 分批与验收

| 批次 | 内容 | 验收 |
|---|---|---|
| **V14-a 执行租约** | exec_leases 表（三面同步：AutoMigrate/schema.sql/purgeTargets）+ 领取授租 + 续约线程 + 失租取消 + FinishTaskFenced 按（holder,epoch）围栏 | 租约过期/易主后旧执行体终态被拒（单测 + 双副本 e2e） |
| **V14-b 接管协议** | handoff API + 接管标记 + 优雅退场（续约点被拒即取消降级）+ 审计 | 双副本主动接管：旧执行体退场零外部写，接管方重跑成功 |
| **V14-c epoch×Intent** | effect Intent 增 epoch + Confirm 校验 | 僵尸执行体 Confirm 被拒；resolver 对账不受影响 |
| **V14-d 事件补读** | exec_events 持久表 + append + `GET /tasks/:id/events` 游标补读 | 断连/换副本后游标补读完整；裁剪哨兵可见 |

**总验收（#149 三条）**：2 副本接管 + 陈旧结果拒绝 + 事件断连补读，全部实弹验证
（20 环境 argus-rpi5 双副本）。

## 6. 风险

- **租约表与心跳复位的双重机制**：语义必须一致（租约权威、复位兜底）——实现时以
  单测钉住「两者同时生效不产生双写」；
- **PG/SQLite/MySQL 三方言**：exec_leases 复用 leader_leases 的方言分流写法，测试
  矩阵照旧；
- **handoff 权限面**：接管是管理动作（canDecide 档），审计必落——不给「随便谁抢跑」的口子。
