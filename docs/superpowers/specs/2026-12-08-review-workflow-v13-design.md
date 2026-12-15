# Review Workflow 编排 V13 设计（工作流层多 Bot 组合）

- 日期：2026-12-08
- 状态：V13-a 已实施并部署（PR #167/#168）；V13-b workflow dry-run 已实施；
  V13-c 已实施（风险路由/步骤预算 PR #170；报告成本分解——步骤归因标签
  `wf_step` → CostRecord.Stage → 报告逐步 `≈$X`，步骤成本 `WorkflowStepSummary.CostUSD`）
- 上游：总纲 [#148](https://github.com/yi-nology/argus-service/issues/148)（V13 Review Workflow）、
  V12 ReviewBot Studio 设计稿（`2026-12-07-reviewbot-studio-v12-design.md`）
- 边界：**Bot 保持单 Harness 的信任锚点不变**；多插件/多步骤只在工作流层组合

## 1. 背景与目标

V12 已把「单一 Harness + 指令 + 触发 + 门禁」做成版本化 ReviewBot，并支持：
- 一个仓库绑定多个 native Bot → R4 并行 fan-out + Merger 合并；
- advisory/blocking 语义、dry-run、版本回滚、triggers。

V13 解决 V12 明确留给后续的**编排能力**：

1. **并行**：多 Bot 同轮执行（V12 已有，V13 纳入工作流一等表达）；
2. **串行**：后一步能读取前一步产出（findings/摘要），做补充审查；
3. **DAG**：步骤依赖、按层执行、失败/缺失输入的确定性处理；
4. **条件路由**：按 diff 路径/标签/事件（以及后续风险等级）选择步骤；
5. **交叉复核（Cross Review）**：一个复核 Bot 读取目标步骤的 findings，判断真伪/严重度，
   产出复核结论（不改变 R5 真值表）。

非目标（V13 不做）：
- 不做可视化 DAG 编辑器（前端 V13-d；后端先提供 JSON DSL）；
- 不做分布式 Runner / 队列分片（V14）；
- 不做 LLM 自主路由（V13 条件全部是**确定性谓词**，不信任模型自判）；
- 不允许工作流声明可执行文件/endpoint/凭证（信任面仍只有已装配 Harness）；
- 不改变 R5 裁决规则、advisory 语义、证据等级语义。

## 2. 设计原则

1. **Bot 仍是执行原子**：Bot = 单 Harness + instructions + gate + triggers；
   工作流只引用 Bot（slug + 可选 version），不新增执行体。
2. **工作流也是版本化配置**：与 Bot 相同的 draft → publish → rollback 语义，
   任务运行时按发布快照执行（可复现）。
3. **确定性**：DAG 拓扑、条件谓词、失败处理全部确定性；不使用模型选路。
4. **fail-closed**：未知 Bot/版本、环、缺失依赖、非法 DSL、混绑歧义 → 拒绝发布/任务失败。
5. **预算共享**：一个任务一个 token 预算；步骤共享，超预算按既有裁剪/降级语义处理。
6. **可追溯**：任务 artifacts 与报告记录 workflow 版本、每步 Bot/版本/状态/耗时。

## 3. 现状接缝（2026-12-08 源码核对）

| 接缝 | 现状 | V13 用法 |
|---|---|---|
| `Runner.resolveReviewBots` | 读 bot 绑定 → 显式 Selection 集 / delegated 路由 | 新增 workflow 绑定解析，产出**步骤计划** |
| `Workflow.BotSelections/BotSelectionActive` | R4 跳过 SelectCtx，直接执行显式选择集 | 编排器按步骤构造 Selection（每步仍走 `BotSelectionEnv`） |
| `Dispatcher.Run` | 一轮并发执行一组 Selection，返回 outcomes | DAG 每个「就绪层」调用一次，多步共享预算/超时 |
| `Dispatcher.Merger` | findings 归一化/去重/抑制/blocking 合并 | 工作流全部步骤 outcomes 一次性 Merger（语义不变） |
| `Workflow.finishWithOutcomes` | R5 裁决 + 报告 + 证据校验 | 编排器产出 outcomes/sel 后复用它，不改 R5 |
| 任务 artifacts | `bot_*`、`prev_findings`、`squad_board` 等 | 串行/交叉复核复用 findings 注入面 |

## 4. 领域模型

### 4.1 ReviewWorkflow（工作副本 + 版本快照）

表 `review_workflows`（租户列第一列、进唯一索引）：
`id, tenant_id, slug, name, description, status(draft|published|disabled),
current_version, dirty, schema_version, config_json, created_by, updated_by,
created_at, updated_at, deleted_at`。

表 `review_workflow_versions`：`bot_id → workflow_id`, `version` 从 1 递增，
`config_json` 不可变，`(workflow_id,version)` 唯一。

表 `review_workflow_bindings`：`tenant_id, platform, owner, repo, workflow_id,
enabled, priority, created_by, created_at`；`(tenant_id,platform,owner,repo,workflow_id)` 唯一。

### 4.2 Workflow DSL（`argus.workflow/v1`，严格解析）

```json
{
  "schema_version": "argus.workflow/v1",
  "slug": "backend-deep",
  "name": "后端深度审查",
  "description": "并发 + 安全 + 交叉复核",
  "steps": [
    {"id": "concurrency", "bot": "go-expert", "mode": "review"},
    {"id": "security", "bot": "security-reviewer", "mode": "review",
     "when": {"paths": ["**/*.go"], "labels": ["backend"]}},
    {"id": "cross", "bot": "cross-reviewer", "mode": "cross_review",
     "needs": ["concurrency", "security"], "input_from": ["concurrency", "security"]}
  ],
  "limits": {"max_parallel": 3}
}
```

字段约束：
- `steps[].id`：`^[a-z0-9][a-z0-9-]{1,31}$`，全局唯一，1..8 步（`max_steps` 硬上限 8）；
- `bot`：Bot slug（同租户）；可选 `bot_version` 固定版本（缺省 = 运行时 current_version）；
- `mode`：`review`（默认）| `cross_review`；
- `needs`：依赖步骤 id 列表；缺省 = 无依赖（与所有无依赖步骤同层并行）；
- `input_from`：仅 `cross_review` 必填非空；必须是 `needs` 的子集；
- `when`：确定性谓词，全部可选、类型间 AND、同类型值 OR：
  - `paths`：仓内相对 glob（复用 V12 triggers 校验）；
  - `labels`：PR/MR 标签；
  - `events`：平台事件词表（复用 V12）；
  - `min_impact_risk`（V13-c）：`low|medium|high`，来自 impact view（确定性规则评分）；
- `limits.max_parallel`：1..4，缺省 3；仅限制单层并行度（全任务仍受
  `ARGUS_PLUGIN_MAX_CONCURRENT` 约束）；
- 禁止字段：`cmd`/`endpoint`/`env`/`token`/`model`（model 属于 Bot 配置）。

校验（发布时 fail-closed）：
1. 环检测（拓扑排序）；2. 依赖存在；3. 步数/并行度边界；
4. Bot 存在且已发布、harness 生效启用（复用 V12 信任锚）；
5. `cross_review` 的 `input_from` 合法；6. 未知字段/尾随 JSON 拒绝。

### 4.3 绑定与优先级

- 一个仓库最多绑定 **1 个** workflow；多个 → 拒绝绑定。
- 同一仓库**同时存在 workflow 绑定与 Bot 绑定** → 绑定/解绑时均拒绝（409），
  要求先清空另一类（避免“谁覆盖谁”的静默歧义）。
- 解析优先级（运行时）：workflow 绑定 > （无 workflow 时）V12 bot 绑定 > 旧选择面。
- workflow 绑定存在但步骤全部条件不命中 → 显式空选择集（同 V12 语义），不回退旧选择面。

## 5. 执行语义

### 5.1 拓扑执行

```
resolve workflow 发布快照
  → 步骤条件过滤（when）
  → 拓扑分层（needs）
  → 每层就绪步骤按 max_parallel 分批 → Dispatcher.Run（共享 budget）
  → 依赖步骤的 findings 注入下游步骤 artifacts
  → 全部步骤 outcomes 一次性 Merger → R5（V12/R5 规则不变）
```

- **review 步骤**：等于 V12 native Bot 的一轮执行（BotSelectionEnv + instructions/gate）；
- **cross_review 步骤**：额外注入 `workflow_input_findings` artifact（结构化 JSON +
  渲染文本）与 `workflow_input_steps`；复核 Bot 产出 findings 以自身 `bot:<slug>` 归属，
  建议在 comment 中标注 `[复核]`（提示词约束，不强制改输出契约）；
- 依赖步骤失败/被裁剪：下游仍执行，但 artifacts 标注「输入缺失」；
  若全部步骤失败 → 沿用 R5.0（无插件实际产出，不可作为合并依据）。

### 5.2 报告与裁决

- 报告新增「工作流」块：`workflow:<slug>@vN`、步骤表（bot@version/mode/状态/耗时/findings 数）；
- 每个 finding 仍按 Bot 归属（`by=bot:<slug>`），advisory/blocking 语义不变；
- 同一 finding 多步报告：Merger 既有去重/blocking 优先逻辑不变；
- R5 只读 Merger 结果，**不读** workflow 的结构化自评；不改真值表。

### 5.3 预算、超时与失败

- 共享任务预算；步骤超时 = 该 Bot 的 `execution.timeout_seconds`；
- 步骤失败（插件错误/超时）：记录 degraded，不自动中止同层其他步骤；
  下游 `input_from` 缺失时明确注明；全部失败 → R5.0；
- 单任务总步骤上限 8、`max_parallel` 上限 4；超出校验期拒绝；
- 任务级取消（ctx）→ 取消所有在跑步骤，已产出结果保留（同 V12）。

## 6. API / IDL / 存储

参照 V12 ReviewBot 路由范式（原始 JSON body + 服务层严格 Parse）：

- `POST /workflows`、`PUT /workflows/:id`、`GET /workflows`、`GET /workflows/:id`、
  `DELETE /workflows/:id`；
- `POST /workflows/:id/publish`、`POST /workflows/:id/rollback`、
  `GET /workflows/:id/versions`；
- `GET /workflows/:id/export`、`POST /workflows/import`、`POST /workflows/:id/clone`；
- `POST /workflows/:id/bind`、`DELETE /workflows/:id/bind`、`GET /workflows/:id/bindings`；
- `POST /workflows/:id/dry-run?platform&owner&repo&number`（V13-b，异步任务，零副作用）。

RBAC/审计复用 V12：写 `canManage`，读 read；审计动作 `reviewworkflow.*`。
列表/详情/导入导出契约与 Bot 一致；`config_json` 是唯一配置真源。

## 7. 批次与验收

### V13-a：注册面 + DAG 并行/串行（后端）

- `internal/workflowcfg`（或 `internal/reviewflow`）：schema/词表/严格 Parse/环检测/
  模板（3 个：parallel-only、serial、cross-review）；
- storage 三表 + 发布事务（行锁 + `(workflow_id,version)` 唯一键 CAS）；
- service/IDL 路由（CRUD/publish/rollback/export/import/clone/bind/unbind/list）；
- runner 解析 workflow 绑定 → 步骤计划；workflow 执行器按层并行/串行（native Bot）；
- 报告工作流块 + artifacts（`workflow_plan`/`workflow_summary`）；
- e2e：创建→发布→绑定→真实 dry-run（两 Bot 串行）→报告步骤表；混绑 fail-closed。

验收：`go test -race` 全绿；`make arch`；43 dry-run 报告含两步 Bot 且顺序/输入正确。

### V13-b：条件路由 + 交叉复核 + 工作流 dry-run（已实施）

- `when` 谓词接入（paths/labels/events）；
- `cross_review` findings 注入（builtin/acpx 提示词消费）；
- workflow dry-run：`POST /workflows/:id/dry-run?platform&owner&repo&number`
  异步建 `dry_run=true` 任务，artifacts 写 `workflow_override`
  （`{"workflow_id":"...","version":N}`）；工作流无需绑定仓库，运行时跳过绑定/
  互斥与 Bot triggers（同 V12 Bot 试跑），但保留 workflow `when` 条件；
  version=0 跟随 current_version，>0 固定历史发布快照；
- `required` 决策：**不引入**。保持“步骤失败降级不中止、全部失败落 R5.0”的
  fail-closed 语义；需要硬失败时由调用方按报告/结果判断，避免 DSL 早期膨胀；
- e2e：条件不命中跳过步骤；交叉复核产出的 finding 归复核 Bot；零回帖。

### V13-c：风险路由 + 策略版本化增强（可选）

- `min_impact_risk` 接入 impact view；步骤级预算上限；报告成本分解；
- 前端 V13-d（argus-frontend）另行立项。

## 8. 风险与开放问题

- **绑定互斥**：workflow 与 Bot 绑定同时存在时选择 fail-closed；迁移需先解绑 Bot。
  备选：workflow 覆盖并在报告注记（更平滑但需产品确认）。
- **版本钉定**：默认跟随 Bot `current_version`；workflow 发布快照是否必须钉死 Bot 版本？
  建议默认跟随 + 可选 `bot_version` 钉定（本稿采用）。
- **交叉复核的输入规模**：findings 全文可能过长；需截断与优先级（按严重度/证据等级），
  预算计入任务总预算。
- **失败语义**：本稿选择“步骤失败降级不中止”；V13-b 决策**不加** `required: true`，
  全部失败仍落 R5.0（不让编排层擅自定义任务级硬失败）。
- **报告复杂度**：步骤表可能让报告变长；沿用瘦身策略（折叠/单行摘要）。

## 9. 关联

- V12 设计稿：`docs/superpowers/specs/2026-12-07-reviewbot-studio-v12-design.md`
- V11 Harness 契约：`docs/superpowers/specs/2026-12-06-harness-native-v11-design.md`
- 路线现状：`docs/design/roadmap.md`（V13 未启动 → 本稿转正后更新）