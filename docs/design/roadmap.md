# Argus 演进路线（2026-11-25）

> **评审基准**：`main@270a8da`（2026-11-25），最新发布 `v8.5.1`（2026-11-25）。
> **实测基线**：`internal/` 非测试 Go 代码 52,861 行、48 个包；`Test` / `CI` 工作流在 `761a46e` 通过。
> **文档定位**：本文件是研发方向、阶段划分与验收标准的计划文档，不是已承诺的版本计划。具体缺陷与验收以 GitHub issues 为准，阶段完成后回写本文件。

## v8.0.0（2026-11-18）：多租户就绪度

多租户审计（#80 母票）全量实施：**30 子票关闭 28**（P0×10/P1×13/P2×5 全清），
仅 #109（软删除/FK 级联留存设计）/#110（obs 指标 tenant label）留口径。

- **地基**：共享库 + `tenant_id` 贯穿维度（GORM 回调谓词机制面/调度面跨租户/
  tenant_repos 映射/TenantProfiles 差量配置）；存量单租户零变化（default 租户
  legacy 无前缀形态）
- **凭证**：出站调用链全链路透传（ProviderFor）+ 每租户 workcopy 池 +
  webhook 每租户目的地/签名密钥
- **隔离**：副作用资源串/记忆/知识键/share 令牌（租户域+撤销清单+RevokeShare）/
  缓存/文件路径全租户分桶
- **消费**：per-tenant LLM 栈/租户预算旋钮/出站白名单/旁路出口路由/Bot 身份/
  GitHub App/CORS/事件租户维度
- **breaking**：`/metrics` 默认开鉴权（#106，显式 `=0` 可回退）
- 验收：PR#111 16 检查全绿；CI 双方言实锤修复（MySQL DATABASE()/PG pkey 实查）；
  本地 docker pg/mysql 全量实弹双绿
- 残余：#109/#110（issue 评论口径在案）；插件无 ctx 路径默认模型视图、
  acpx/QA 默认 workcopy 池（残余面注释在案）

## Harness-native 路线（V11–V15，2026-12-06 起）

> **本节基准**：`main@c54056b`（2026-12-07），最新发布 `v10.0.1`。
> **路线总纲**：[yi-nology/argus-service#148](https://github.com/yi-nology/argus-service/issues/148)（三平面架构 / V11–V15 验收标准）
> **下游验收锚点**：[yi-nology/argus-service#149](https://github.com/yi-nology/argus-service/issues/149)（V11 委派审查 + V12 Bot Studio）
> **批次级落地状态**：[V11 设计稿 §11.1](../superpowers/specs/2026-12-06-harness-native-v11-design.md)
> **2026-12-28 更新**：V14 分布式执行已落地并完成 20 环境双副本实弹（#349，`docs/acceptance/2026-12-28-v14-live.md`）；V15 Review Intelligence 设计稿 + 切片 1/2 已落地（#350）；双真实 Harness 同 MR 实弹补齐（#351，`docs/acceptance/2026-12-28-dual-harness-live.md`）。

本节只回答**路线级**问题：总纲列的五个缺口现在各自什么状态。
批次表说「V11 的哪几批落了」，本节说「五个缺口闭合到哪一步」——两者分开，避免重复建设。

### 现状校准（2026-12-07 源码核对）

| 总纲缺口 | 状态 | 证据 |
|---|---|---|
| 1. `AgentPlugin.Invoke` 是一次同步调用，表达不了长任务生命周期 / 事件流 / 取消恢复 | 🟡 部分闭合 | **契约层已具备**：`internal/harness`（PR #154）给出 `ExecutionID`/`AttemptID`/`SessionID` 透传、事件词表 `EventStarted/Output/Tool/Finished/Failed`、取消语义、不支持续跑时显式 `ErrUnsupported`（`internal/harness/harness.go`）；ACPX 侧 `SessionID`/`OnEvent` 透传与
  `StreamingPlugin`/`SessionResumer` 实现已落地（B2-b ✅，非 Provider 路径）；
  `Invoke` 同步接缝本身未改（长任务生命周期由 harness 层包裹） |
| 2. `plugin.Result` 没有显式执行状态 | ✅ 已闭合 | PR #152：`internal/plugin/execution.go` 的 `ExecutionStatus` 七值（`completed`/`partial`/`failed`/`timeout`/`cancelled`/`unsupported`/`uncertain`）+ `Coverage`/`ExecutionError`；四适配器显式落状态 |
| 3. 没有 ReviewBot 实体 | ✅ 已闭合 | PR #161（V12a）：`internal/bot` 注册面 + `biz/handler/argus/review_bot_service.go`（创建/更新/绑定/advisory/试跑）+ e2e `test/e2e/reviewbot_http_test.go` |
| 4. 没有 Runner / 分布式执行平面 | ⛔ 未闭合 | 仓内**无** lease / fencing / 分布式执行面实现（`internal/` 全量检索无命中）；`internal/runner` 是**审查任务**执行体（取消 / 预算），不是 V14 的分布式执行平面 ⇒ 属 V14 范围，不在 V11–V12 |
| 5. best-of-N 把「复现」翻译成升严重度 | ✅ 已闭合 | PR #153：best-of-N 改为聚合执行状态（`internal/dispatch/bestofn.go` 的 `aggregateSampleStatus`），不再 `BumpSeverity` |

### 本路线当前未闭合项

| 项 | 归属 | 状态 |
|---|---|---|
| B2-b：ACPX `SessionID`/`OnEvent` 能力映射 | 本仓（非 Provider 路径） | ✅ 已闭合：acpx 域字段经 ctx 侧信道透传（guardx 通用协议不掺领域语义）+ `StreamingPlugin`/`SessionResumer` 实现 + 事件映射 + unsupported fail-closed |
| 真实 Codex / Claude Code / OpenCode envelope 实弹 | 本机 + ARGUS_COMPAT_LIVE | 🟡 Codex ✅（2026-12-15 首轮）；2026-12-28 补 Claude Code 2.1.201 findings/envelope 实弹与 Claude+Codex **同 MR 同 diff 可比较报告**（`live_dual_harness_test.go`，见 `docs/acceptance/2026-12-28-dual-harness-live.md`）；OpenCode 1.18.3 已移除 `--json`（改 `--format json`）与当前 acpx 适配器不兼容，**未实弹**、第二 Harness 采用 Codex（#351） |
| V12 Bot Studio 余下部分（观测工作台 / 成本视图等） | 本仓 + argus-frontend | 🟡 进行中（V12-a/b/c 后端 + 前端 Bots/Workflows/执行观测面板已落地；余成本与配额视图深化） |
| V13 Review Workflow（V13-a 注册面+DAG、V13-b 条件/交叉复核/dry-run、V13-c 风险路由/步骤预算/报告成本分解） | 本仓 | ✅ 全批次落地（V13-c 成本分解：步骤归因标签 wf_step → CostRecord.Stage → 报告逐步 ≈$X） |
| V14 分布式执行 | 本仓 | ✅ 已闭合：V14-a/b/c/d 随 v10.4.0 发布；2026-12-28 在 20 环境 argus-rpi5（v10.4.1 双副本）实弹验收通过——跨 pod 主动接管零外部写/无重复评论、陈旧结果 `finish_fenced` 拒写、事件断连补读 + truncated 哨兵（#349，`docs/acceptance/2026-12-28-v14-live.md`，随 v10.5.0 归档） |
| V15 Review Intelligence | 本仓 | 🟡 设计稿 + 切片 1/2 已落地（#350，随 v10.5.0 发布）：`2026-12-28-review-intelligence-v15-design.md`、`internal/reviewintel` Harness Benchmark（≥2 Harness 可复现报告）、`argus_eval_bot_*` 指标、`finding_feedbacks` + `/feedback` API、风险路由 `candidates`/`route_policy`；余量：真实历史 MR 扩样与持续真实反馈回流、默认路由策略调参（后续批次） |
| OCR 专岗对接（`--rule` 规则层 + `--background-file` 指令层 + effort 画像层） | 本仓 + OCR 上游 | 📝 设计稿已出（`2026-12-15-ocr-specialist-bots-design.md`）；B1 指令接缝待实施 |

## 0. 结论先行

> **北极星（2026-12-15 定稿）**：终局是**审查域的协议与治理平台**——可信度 /
> 治理面 / 质量飞轮三条轴心的投资基线、负面清单与风险对冲见
> [`docs/superpowers/specs/2026-12-15-review-platform-north-star.md`](../superpowers/specs/2026-12-15-review-platform-north-star.md)。
> 执行序列：**V14 执行平面 → OCR 专岗落地（设计稿
> `2026-12-15-ocr-specialist-bots-design.md`，B1 指令接缝起步）→ V15 质量飞轮**。

Argus 下一阶段的主线不是继续横向增加功能，而是让现有能力在**多副本、并发修改、失败重试、权限受限**的环境下仍然表现正确。

优先级从高到低：

1. **控制面权限边界**（跨仓库越权，见 #60）；
2. **自动修复的 Git 更新语义**（组合验证 #61、非快进更新 #62）；
3. **取消与外部写入的围栏**（#63、#64）；
4. **双副本实时事件一致性**（#67）；
5. **成本硬约束与真实质量验证**（#68、#69 及评测基线）。

外部评审将当前工程成熟度评为 **8.5/10**（上一轮 8.2）。该分数是评审输入，不是本仓自评；扣分集中在控制面权限、自动修复的 Git 更新语义、跨 Pod 实时事件一致性。本文件不把评分当作验收指标，只采用其问题清单与方向判断。

## 1. 这一轮已经改变什么

与上一轮评审基准 `eef394d8` 相比，`main` 前进 55 个提交，以下能力已有实质代码，不再作为待办重复列出：

| 方向 | 已落地 |
|---|---|
| 预算与成本 | 预留额度传递、`soft / hard` 预算模式、稳定的逐调用计费标识 |
| 审查可信度 | Evidence v2：源码读取、证据四态、HTTP/MCP 出口带 `evidence_status` |
| 质量评测 | 未标注意见（Unlabeled）单列，干净样例误报率口径修正 |
| 自动修复 | 修复任务状态管理、按 PR 收敛、写入凭证分离 |
| 分布式可靠性 | 真数据库混沌测试、外部副作用对账、执行失败分类 |
| 架构治理 | 过长函数拆分、架构 Policy / 包检查、覆盖率门禁 |
| 控制面 | 管理 API（#48）、ReAct/QA 流式能力（#49）；仓库维度两级权限（#60，repo_admin/system_admin） |
| v7.4.x 正确性收口 | 控制面越权封堵（#60）；组合补丁最终验证（#61）；修复分支 CAS 连续更新（#62）；取消窗口收紧（#63）；版本一致性门禁（#65）；凭证 env 化+失败分类（#66）——`v7.4.1` 落地 |

## 2. 本轮核实后的缺口

以下条目已对照 `761a46e` 源码复核；除特别标注外，均为**源码已确认**，不是推测。

| 优先级 | 缺口 | Issue | 核实结论 |
|---|---|---|---|
| ~~P0~~✅ | 仓库受限 `admin` Token 可操作全局控制面 | #60 | 已修复（v7.4.1）：admin 两级语义 + 资源身份解析 + 四层拒绝矩阵 |
| ~~P1~~✅ | 自动修复缺少组合补丁的最终验证 | #61 | 已修复（v7.4.1）：VerifyCombined + diff 范围校验，组合失败零推送 |
| ~~P1~~✅ | 修复分支固定命名导致非快进更新失败 | #62 | 已修复（v7.4.1）：归属校验 + `--force-with-lease` CAS，人工提交拒覆盖 |
| ~~P1~~✅ | 取消与外部写入存在竞态窗口 | #63 | 已收紧（v7.4.1）：闸内 Prepare 复查 + 回帖前复查；epoch/Intent 绑定留 v7.5 |
| ~~P1~~✅ | 强制释放租约协议不足；push/PR 未知态无对账 | #64 | 已修复：dry-run 预估 + confirm/reason + 持久化审计；Unsafe+在飞默认转 uncertain；push（ls-remote）/修复 PR（源分支查询）resolver 自动对账 |
| ~~P1~~✅ | 版本与交付物一致性漂移 | #65 | 已修复（v7.4.1）：sync/check 脚本 + CI 门禁，五处同源 |
| ~~P1~~✅ | Git 写凭证经 argv 暴露；失败步骤分类失真 | #66 | 已修复（v7.4.1）：GIT_CONFIG_* env 注入 + gitStep 显式分类 |
| ~~P1~~✅ | `agent.delta` 仅单实例实时；reasoning 无授权边界 | #67 | 已修复：delta 与可靠事件同管道（Outbox 跨实例 fanout，ARGUS_DELTA_FANOUT 回滚）；reasoning 相位 admin 档授权面（ARGUS_DELTA_REASONING）+ SSE 出口过滤 |
| ~~P2~~✅ | Evidence v2 的 `verified` 只证明引用可定位 | #68 | 已修复（v7.5.0）：verified 内容对账 |
| ~~P2~~✅ | 源码证据读取缺少资源预算与缓存 | #69 | 已修复（v7.5.0）：读取预算与缓存 |

## 3. 目标架构：模块化单体，不拆微服务

当前继续维持**模块化单体 + 共享 PostgreSQL + 多个 Worker 副本**。理由：

- 领域边界仍在快速变化，拆分会把领域复杂度转成分布式复杂度；
- 现有可靠性问题（权限、围栏、事件一致性）不是拆分能解决的，拆分只会放大；
- 代码规模已进入需要治理复杂度的阶段，应减少重复机制，而不是增加横向抽象。

目标结构：

```text
        ┌──────────────────────────────────────────────┐
        │ API / Webhook / MCP / Console                │
        │ Hertz + IDL + AuthN/AuthZ                    │
        └──────────────────┬───────────────────────────┘
                           │
        ┌──────────────────▼───────────────────────────┐
        │ Review Domain                                │
        │ Evidence / Verdict / Quality                 │
        └──────────────────┬───────────────────────────┘
                           │
        ┌──────────────────▼───────────────────────────┐
        │ Execution Domain                             │
        │ Task / Budget / Fix / Fencing                │
        └──────────────────┬───────────────────────────┘
                           │
        ┌──────────────────▼───────────────────────────┐
        │ PostgreSQL                                   │
        │ 状态 / Outbox / 账本                         │
        └──────────────────┬───────────────────────────┘
                           │
        ┌──────────────────▼───────────────────────────┐
        │ Event Transport                              │
        │ 可靠事件（Outbox） / 流式事件（临时通道）    │
        └──────────────────────────────────────────────┘
```

边界规则：

- **机制下沉、决策上浮**：goagent-kernel、OAgentKit、Git SDK 提供执行机制；Argus 保留领域决策权。
- **单一事实源**：任务状态、修复状态、副作用状态、预算预留状态各自只有一个写入者，跨状态机转换必须走显式 API。
- **事件分层**：可靠状态事件走 PostgreSQL Outbox；高频流式增量走低延迟临时通道，不把两者混在一条链路上。
- **权限分层**：仓库管理员（`repo_admin`）与系统管理员（`system_admin`）分离，不再让 `admin` 一词兼两义。

## 4. 阶段路线

以下为研发排期建议，不是已确定的版本承诺。

### v7.4.x —— 正确性收口 ✅（2026-11-17 完成，v7.4.1）

- #60 控制面跨仓库越权（P0）✅
- #61 组合补丁最终验证 ✅
- #62 修复分支连续更新（CAS）✅
- #63 取消与外部写入围栏 ✅（epoch/Intent 绑定深化留 v7.5）
- #65 版本与交付物一致性 ✅
- #66 Git 凭证 argv / 失败步骤分类 ✅

**退出标准达成**：关键跨仓越权与修复分支更新问题关闭；组合验证失败不得 Push（端到端测试钉住）；版本一致性进入 CI（`check-version-consistency.sh` 步骤 + `make version-check`）。

### v7.5 —— 分布式一致性 ✅（2026-11-17 完成，随 v7.5.0 发布）

- #64 强制释放协议 + push/PR 未知态自动对账 ✅（两段式协议+持久化审计+resolver 自动对账）
- #67 跨 Pod 实时流 ✅（delta 走 Outbox 跨实例 fanout；reasoning 相位授权+SSE 过滤）
- execution epoch 与副作用 Intent 绑定（#63 加固延续）——部分达成：闸内 Prepare 复查落地，强绑定留后续

**退出标准**：双副本故障、任务迁移、强制释放场景可验证；未裁决的 Unsafe 动作不会被再次执行。

### v7.6 —— 质量与成本 ✅（代码面完成，随 v7.5.0 发布；评测/压测基线转 §8 常态门禁）

- #68 Evidence 语义增强 ✅（verified 内容对账）
- #69 源码证据读取预算与缓存 ✅
- 真实 PR 质量评测：P / R / F1、干净样例误报率、Unlabeled 口径
- 成本预算压力测试：soft/hard 预算、并发任务、网关限流

**退出标准**：建立可信质量指标与资源消耗基线；大文件/大量证据引用有明确上界。

### v8.0 —— 组织级治理（4–6 周）

- 组织级策略与仓库分级
- 受控自动修复（组合验证 + CAS + 审计闭环）
- 质量趋势与研发平台集成
- 稳定发布、回滚与运营契约

**退出标准**：形成可复制的企业级发布/运营契约，而不是新增单点功能。

### v8.5 —— 质量运营闭环 v2（✅ 2026-11-25 发布 v8.5.1）

主线：**让每个审查旋钮的生效结果可见、可解释、可回归**——v8.4.0 的仓级
回复控制解决了「能调」，v8.5 解决「调了之后发生了什么」。

- 批次 1（✅ 2026-11-25）：报告尾注静默计数——floor/cap 过滤条数在
  standard/analyst/minimal 三模板如实展示（修复 v8.4.0「静默留计数」承诺
  在默认模板未兑现）；不受 `ARGUS_REPORT_META` 开关影响。
- 批次 2（✅ 2026-11-25）：任务落库 `reply_state` / `silenced_floor` /
  `silenced_cap`（窄写口，best-effort）；`/stats/overview` 按仓聚合 +
  全局合计，口径入 `docs/ops/quality-ops.md`。
- 批次 3（✅ 2026-11-25）：前端「仓库设置 → 近 30 天生效情况」面板；
  任务详情报告升级 Markdown 渲染（表格/代码块/链接）。
- 批次 4（部分完成 2026-11-25）：`make quality-gate` 同口径门禁落地
  （最新两批 F1 跌 >0.05 / 干净样例误报率涨 >0.05 / Unlabeled 增 >10 即失败，
  跨口径线自动跳过）；Langfuse GenAI span 生产实测脚本（43 部署后首个真实任务）
  与评测基线在 v8.5.0 重跑待网络恢复。
- 批次 5（✅ 2026-11-25）：意见治理台——`GET /findings` 按仓跨 PR 列出
  `finding_prints`（open/suppressed 过滤 + limit 钳制 + 三计数），前端
  「意见治理」页可浏览并抑制/恢复；同时修复前端平台词表漂移（仓库设置页
  曾把 bitbucket/azure-devops/tencentcode 当可选项，与后端装配词表不一致）。
- 批次 6（✅ 2026-11-25）：`GetTaskResponse` 透出 `replyState` /
  `silencedFloor` / `silencedCap`；任务详情展示「回帖」（已回帖/节流跳过）
  与「静默」条数——控制台可回答「为什么这轮没回帖」。
- 批次 7（✅ 2026-11-25）：Prometheus 指标
  `argus_reply_throttled_total` / `argus_findings_silenced_total`（repo 维度，
  不进 /console 白名单）+ 总览页全局效果卡 + 告警规则（节流率/静默率 >50%
  提醒检查配置）；顺修两条既有告警 status 词表错位（success/failure→done/failed，
  此前永不触发）。
- 批次 8（✅ 2026-11-25）：租户隔离修复——`PrintRepoSummary` 的 GORM `Scan`
  绕过 Query 回调导致跨租户计数合并，改 `Model+Find`；同坐标隔离测试扩展
  （prints 列表/计数/回复频次时间查询）。

**退出标准**：任一仓的回复控制旋钮均可在控制台看到窗口内生效数据；报告
静默条数与落库统计一致；Langfuse 能按 task_id 查到真实任务的 generation。

## 5. 六项验收任务

| # | 验收任务 | Issue | 通过标准 |
|---|---|---|---|
| 1 | 跨仓库管理权限隔离 ✅ | #60 | `admin@repo-A` 无法读取、取消、裁决 repo-B 资源（e2e HTTP + service 直调双路径矩阵） |
| 2 | 修复分支连续更新 | #62 | 同一 PR 两轮修复安全更新既有 Draft PR，不覆盖人工提交 |
| 3 | 组合补丁最终验证 ✅ | #61 | 单项通过、组合失败的补丁不得 Push（组合失败/越界/通过三例端到端） |
| 4 | 取消与旧执行者围栏 ✅（v7.4 口径） | #63 | 取消后旧执行者不能重新获得外部写入许可（闸内复查；强围栏待 v7.5 epoch） |
| 5 | 跨 Pod 实时流 | #67 | 任务在 Pod A 执行，Pod B 的 SSE 客户端获得正确事件 |
| 6 | 版本与交付物一致性 ✅ | #65 | Tag、镜像、Helm、Migration Job、文档版本自动对账（CI 门禁 + 单源派生脚本） |

## 6. 工程治理两条规则

### 6.1 状态机单一事实源

下一轮代码审计逐项钉住「唯一写入者」与「允许的跨状态机转换」。当前状态词表（以代码为准）：

| 状态机 | 词表 | 目标唯一写入者 |
|---|---|---|
| 任务 | `pending` / `running` / `done` / `failed` / `stale` | runner 终态写入 + 控制面条件取消 |
| 修复状态 | `pushing` / `pushed` / `push_failed` / `push_skipped` / `skipped_stale` / `pr_created` / `cr_existed` / `pr_failed` / `pr_skipped` | runner `setFixStatus` |
| 副作用动作 | `pending` / `done` / `uncertain` | `internal/effect` + `internal/storage/side_effects*` |
| 预算预留 | `reserved` / `settled` / `released` | `internal/storage/budget_reserve.go` |

规则：

- 禁止跨包直接写状态列；所有转换必须经过带审计的 API。
- 每个状态机标注「允许谁转换」「失败时落到哪里」「谁负责对账」。
- 新增状态必须先更新本表，再写代码。

### 6.2 拆分按职责，不按行数

近期重构把部分方法拆成很短的转发壳，真正实现移入 `*_impl_*.go`。这降低了单文件体积，但不一定降低认知复杂度。后续拆分以**业务职责与变化原因**为准：

- 同一变化原因放一起，不同变化原因分开；
- 转发壳只在需要稳定门面/跨包契约时保留；
- 拆分后必须能用一句话说清两个模块的职责差异，否则不拆。

## 7. 明确不做

- **不拆微服务**：当前问题是正确性与治理，不是部署粒度。
- **不做无条件 `--force`**：修复分支更新必须 CAS（`--force-with-lease` + 期望旧 SHA）。
- **不在组合验证通过前推送**：单条修复验证通过不等于组合可构建。
- **不让 `admin` 一词继续兼两义**：仓库管理员与系统管理员必须可区分。
- **不引入第二套事件通道而不做取舍**：可靠事件与流式事件分层，但每类只保留一条主链路。
- **不以行数作为拆分唯一目标**：长函数治理以职责与可测性为准。

## 8. 度量与门禁

发布前至少保留以下门禁：

- `make test` / `make arch` / `helm lint` / 版本一致性检查；
- 三方言数据库矩阵（SQLite / PostgreSQL / MySQL）；
- 混沌场景：进程死亡、租约过期、取消竞态、复制延迟；
- 质量指标：P / R / F1、干净样例误报率、Unlabeled 占比、Evidence 各状态分布；
- 成本指标：每任务 token、soft/hard 预算触发次数、网关限流/降级次数；
- 延迟指标：审查尾段 p95、SSE 首事件延迟、跨 Pod 事件延迟上界。

## 9. 维护规则

- 每个阶段完成后更新本文件的阶段状态与「已落地」表。
- Issue 关闭时回写对应条目；新发现先建 Issue，再决定是否进入本路线。
- 架构判断（是否拆分、是否引入新组件）每季度复核一次；复核结论写入本文件，避免重复讨论。
- 本文件与 `ARCHITECTURE.md` 分工：本文件回答「往哪走、先做什么」，`ARCHITECTURE.md` 回答「现在是什么样」。