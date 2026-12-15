# ReviewBot Studio 后端 V12 设计

日期：2026-12-07
状态：V12-a/V12-b/V12-c 已实施并全门禁验收（2026-12-07）；V12-d 前端
（argus-frontend：Bots/Workflows/Profiles 管理页 + 任务详情「执行观测」面板
消费 `GET /tasks/:id/run`）已落地，余成本与配额视图深化
上游：V11 Harness-native（argus-service#149 / PR #156）
依赖：PR #158（报告标签 + delegated e2e）、PR #159（V11 设计稿转正）

## 1. 背景与目标

V11 已把执行引擎抽象为 Harness 生命周期契约（`internal/harness`），并支持
`review_execution=delegated` + `review_harness=<插件名>` 的仓库级单 Harness
审查。但审查者仍然只能由 `plugins.yaml` 声明、由 `.reviewagents.yaml`
选择——用户无法在不改配置文件、不重启服务的前提下创建"某角色 + 某 Harness +
某提示词 + 某触发条件"的审查 Bot。

V12 的目标是 Orca 式 Bot 产品化的后端：

1. **V12-a**：ReviewBot 实体、版本发布/回滚、CRUD、严格校验、模板、导入导出、
   审计。Bot 是"已装配插件 + 版本化配置"的持久化实体，不新增执行面。
2. **V12-b**：仓库绑定 + 分派解析 + 执行语义（advisory/blocking、native/
   delegated、触发条件），让 Bot 真正参与审查。
3. **V12-c**：Bot Dry Run + 评测取样（不产生平台副作用）。
4. **V12-d**：前端 Bot Studio（argus-frontend 仓，另行立项）。

本 spec 覆盖 V12-a/V12-b/V12-c 的后端设计；实施按批次推进，V12-a 可独立验收。

## 2. 现状事实（2026-12-07 核对 `github/main@ad896e9`）

- 插件登记簿在装配期一次性构建：`bootstrap.BuildRegistry` → `dispatch.Registry`；
  `Registry.Snapshot()` 暴露 `Registration{Manifest, Enabled, Unavailable}`
  （`internal/dispatch/registry.go:13`）。
- 生效启用值 = 装配值 ∧ DB `plugin_overrides`，单源
  `effectiveAgentEnabled(reg, overrides)`（`internal/service/service_impl_agents.go:37`）。
- `Dispatcher.HarnessSelection(name)` 已对 delegated 做 fail-closed 校验
  （未装配/停用返回错误，`internal/dispatch/registry.go:127`）。
- Harness 生命周期契约 + Registry 已存在（`internal/harness/harness.go`,
  `registry.go`），但 **尚未接线到 bootstrap/service**（生产路径只经
  `plugin.AgentPlugin` + `Dispatcher`）。
- 仓库级旋钮 `review_execution`/`review_harness` 已存在
  （`internal/reposettings/reposettings.go:72`），按仓 JSON 落 `repo_settings`。
- 多租户贯穿（`internal/tenant`）、审计（`internal/audit`）、RBAC
  （repo_admin/system_admin）、IDL+Hertz 生成链均为既有能力。
- 现有实体范式：`plugin_overrides`（覆盖层，简单 KV）与 `fix_approvals`
  （状态机 + 审批），均走 GORM AutoMigrate + IDL service + hertz handler。

## 3. 非目标

- 不新增 Harness/cmd/endpoint/凭证的信任面：Bot 只能引用**已装配且启用**的
  插件，不能声明可执行文件、远端地址、环境变量或长期 Token。
- 不实现可视化 DAG / 多 Bot 并行编排（V13）。
- 不实现分布式 Runner（V14）、评测中心（V15）。
- 不修改 R5 真值表；advisory 只影响 findings 是否进入否决面，不改规则阈值。
- 不在本仓实现前端页面；V12-d 在 argus-frontend。
- 不改变 `.reviewagents.yaml` 的既有语义（Bot 为增量面，V12-b 再定义优先级）。

## 4. 领域模型

### 4.1 ReviewBot（工作副本）

`review_bots` 保存可编辑的当前配置；发布时快照到版本表。

| 字段 | 类型 | 说明 |
|---|---|---|
| id | varchar(40) PK | 与任务/修复审批实体同风格（`size:40`） |
| tenant_id | varchar(64) | 租户域；唯一键 `(tenant_id, slug)` |
| slug | varchar(64) | URL 标识，`^[a-z0-9][a-z0-9-]{1,63}$` |
| name | varchar(128) | 展示名 |
| description | varchar(512) | 可选 |
| status | varchar(16) | `draft` / `published` / `disabled` |
| role | varchar(32) | 审查角色词表（见 6.2） |
| harness | varchar(128) | 已装配插件名（信任锚点，见 10.3） |
| execution_mode | varchar(16) | `native` / `delegated` |
| gate_mode | varchar(16) | `advisory` / `blocking` |
| instructions | text | Bot 专属审查指令（≤32 KiB） |
| skill_refs | text (JSON) | 方法论引用名列表（≤16）；storage 侧 marshal |
| triggers | text (JSON) | `{paths:[], labels:[], events:[]}` |
| execution | text (JSON) | `{timeout_seconds, sandbox, max_review_n}` |
| model | varchar(128) | 可选；Harness 支持模型覆盖时才生效 |
| schema_version | varchar(32) | `argus.bot/v1` |
| current_version | int | 最近发布的版本号（0 = 从未发布） |
| dirty | bool | 工作副本与 current_version 快照不一致 |
| created_by / updated_by | varchar(128) | 操作者 |
| created_at / updated_at / deleted_at | datetime | 软删除，版本保留 |

### 4.2 ReviewBotVersion（不可变快照）

`review_bot_versions`：

| 字段 | 类型 | 说明 |
|---|---|---|
| id | varchar(40) PK | |
| bot_id | varchar(40) | 关联 `review_bots.id` |
| version | int | 从 1 递增；唯一键 `(bot_id, version)` |
| config_json | longtext | 发布时的完整配置快照（含 schema_version） |
| note | varchar(255) | 发布说明 |
| created_by / created_at | | |

### 4.3 ReviewBotBinding（V12-b）

`review_bot_bindings`：Bot 与仓库的绑定。

| 字段 | 类型 | 说明 |
|---|---|---|
| id | varchar(40) PK | |
| tenant_id | varchar(64) | |
| bot_id | varchar(40) | |
| platform / owner / repo | varchar | 目标仓库 |
| enabled | bool | 绑定开关 |
| priority | int | 同仓多 Bot 的顺序（大者先；仅影响展示/预算裁剪） |
| created_by / created_at | | |

唯一键 `(tenant_id, platform, owner, repo, bot_id)`。

## 5. 配置 schema v1（`argus.bot/v1`）

```json
{
  "schema_version": "argus.bot/v1",
  "slug": "go-concurrency-reviewer",
  "name": "Go 并发安全审查",
  "description": "",
  "role": "go-concurrency",
  "harness": "codex",
  "execution_mode": "native",
  "gate_mode": "blocking",
  "instructions": "检查 goroutine 泄漏、context 取消、channel 阻塞与竞态。所有问题必须给出代码证据。",
  "skill_refs": ["go-concurrency"],
  "triggers": {
    "paths": ["**/*.go"],
    "labels": ["backend"],
    "events": ["cr.opened", "cr.synchronize"]
  },
  "execution": {
    "timeout_seconds": 900,
    "sandbox": "readonly",
    "max_review_n": 1
  },
  "model": ""
}
```

校验规则（fail-closed）：

- 未知字段拒绝（`DisallowUnknownFields`）；`schema_version` 必须精确匹配。
- `slug` 正则 + 租户内唯一；`name` 非空 ≤128；`description` ≤512。
- `role` 必须在词表内（6.2）；`harness` 必须已装配且生效启用（10.3）。
- `execution_mode=delegated`：V12-a 校验 harness **非 builtin**（builtin 无
  envelope 输出契约）且角色技能匹配；能力矩阵（StructuredOutput 等）与
  「每仓最多一个启用的 delegated Bot」在 V12-b 由 runtime 失败关闭（V13 再
  做多 Bot 并行）。
- `gate_mode=blocking` 时 `instructions` 不得为空（阻断面必须有明确审查目标）。
- `triggers.paths` 为 gitignore 语义 glob；`events` 词表与平台事件同源。
- `execution.timeout_seconds ∈ [30, 3600]`；`sandbox ∈ {readonly, write,
  network}`；`max_review_n ∈ [1, 5]`。
- `model` 仅允许 `^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$` 且不得含 `..`；
  不执行、不拼 shell、不参与路径拼接。

## 6. 词表

### 6.1 status / execution_mode / gate_mode

| 词表 | 值 |
|---|---|
| status | `draft` / `published` / `disabled` |
| execution_mode | `native` / `delegated` |
| gate_mode | `advisory` / `blocking` |
| sandbox | `readonly` / `write` / `network` |

### 6.2 role（内置模板角色，可扩展自定义）

`general` / `security` / `architecture` / `correctness` / `performance` /
`requirement` / `go-concurrency` / `database` / `kubernetes` /
`api-contract` / `test` / `distributed` / `dependency` / `release` /
`custom`。

role 映射到插件 `skills`：
- `requirement` → `requirement-compliance`；
- 其余 → `code-review`；
- `custom` → `code-review`，由 instructions 定义目标。

## 7. 版本与发布语义

- 创建 Bot → `status=draft`，`current_version=0`，不可被绑定执行。
- 更新 Bot → 修改工作副本；若已有发布版本且配置差异非空，`dirty=true`。
- 发布 `POST /bots/{id}/publish`：
  1. 校验配置（第 5 节）；
  2. 在事务内 `SELECT ... FOR UPDATE` 锁 Bot 行；
  3. 新版本号 = `current_version+1`；插入版本快照；
  4. 更新 `current_version`、`status=published`、`dirty=false`；
  5. 审计 `bot.publish`。
- 回滚 `POST /bots/{id}/rollback {version}`：取目标版本快照覆盖工作副本，
  再走一次发布（新版本号，历史不丢）；审计 `bot.rollback`。
- 停用/启用：`status=disabled|published`，绑定仍保留但不参与分派。
- 删除：软删除；已发布版本保留；绑定级联停用（不物理删）。
- 并发发布：唯一键 `(bot_id, version)` + 行锁；冲突返回 409。

## 8. API 与 IDL

- 域类型文件 `idl/reviewbot.thrift`（只放 struct/enum，`namespace go argus`）；
  **service 必须声明在 master `idl/argus.thrift`**（hz 只为 `--idl` 顶层文件生成
  路由），新增独立 `service ReviewBotService`，不改既有 service 块——hz 对既有
  service 新增方法不补路由，这是本仓反复踩过的坑。
- 路径参数用 `(api.path="botId")`，query 用 `(api.query="...")`；生成链：
  `make idl-gen` → `biz/model/argus/reviewbot.go`、
  `biz/handler/argus/reviewbot_service.go`、`biz/router/argus/argus.go`；
  `biz/router/argus/middleware.go` 的新 `_xxxMw` 必须手填 `authMw()`。
- `make openapi-gen` 更新 `docs/api/openapi.yaml`。

| 方法 | HTTP | 权限 | 说明 |
|---|---|---|---|
| CreateBot | POST /bots | 写 | 创建草稿 |
| UpdateBot | PUT /bots/{botId} | 写 | 更新工作副本 |
| GetBot | GET /bots/{botId} | 读 | 含当前配置/版本摘要/dirty |
| ListBotVersions | GET /bots/{botId}/versions | 读 | 版本历史（分页） |
| ListBots | GET /bots | 读 | 过滤 status/role/harness/q，分页 |
| DeleteBot | DELETE /bots/{botId} | 写 | 软删除 |
| PublishBot | POST /bots/{botId}/publish | 写 | 发布新版本 |
| RollbackBot | POST /bots/{botId}/rollback | 写 | 回滚到指定版本并发布 |
| CloneBot | POST /bots/{botId}/clone | 写 | 复制为新草稿 |
| ExportBot | GET /bots/{botId}/export | 写 | 导出 schema v1 JSON |
| ImportBot | POST /bots/import | 写 | 导入 schema v1 JSON（新 slug） |
| ListBotTemplates | GET /bot-templates | 读 | 内置模板列表 |

- 写接口用 `canManage(ctx)`（静态 admin token 或会话 admin）；maintainer/
  operator/viewer 一律 403。读接口按 `requiredScope` 的 `read` 档
  （viewer/operator/auditor）。
- `internal/service/service_auth.go` 的 `requiredScope` 必须为每条新路由显式加
  case；否则 GET 落 `read`、POST/DELETE 落 `ci`、PUT 落 `admin` 的默认档会与
  意图不符（admin-only GET 尤其容易漏）。
- `internal/service/service_authorizer.go` 的 `routeAuthzMatrix` 必须为每条新
  路由补行（Bot 尚无仓库坐标，用 `AuthzGateExempt` + note），否则
  `TestAuthzMatrixCoversIDL` 红；匿名探针自动覆盖新路由，middleware 漏挂
  `authMw` 即红。
- 列表默认排除软删除；`tenant_id` 由鉴权上下文注入，不接受客户端传参。
- create/update/import 的 body 是 schema v1 **原始 JSON**（与 `/repo-settings`
  同范式），服务层 `bot.ParseConfig` 严格校验；GET export 含 instructions
  正文，按写面收 admin 档。
- 错误返回沿用 FixApproval 风格：service 返回 `apiErr(可读原因), status`，
  handler `reply` 透出；需要稳定机器码时再走 `internal/errcode` + `mw.Fail`。
- OpenAPI 生成物随 IDL 更新（CI `OpenAPI drift` 门禁）。

## 9. 存储与迁移

- 新模型文件 `internal/storage/reviewbot.go`：`ReviewBot`、
  `ReviewBotVersion`、`ReviewBotBinding` + `TableName()` + 状态词表 +
  `NewReviewBotID()`（前缀 `rb-`，与 `NewTaskID`/`NewFixApprovalID` 同风格）。
- 持久化方法按仓内 façade 纪律拆两份：`store_reviewbot.go`（纯转发壳）+
  `store_impl_reviewbot.go`（包级实现）——Store 的实质方法数受
  `max_methods_per_type` 棘轮约束，带实现体的方法会顶破阈值。
- 租户业务表：`tenant_id varchar(64) NOT NULL DEFAULT 'default'`，放唯一索引
  首列；查询依赖 GORM tenant callback 自动拼谓词，不手写 `tenant.Scoped`。
- ID `size:40`；owner/repo `size:128`；软删除用 `DeletedAt *time.Time`
  （`column:deleted_at;index`；tenant callback 对带该列的表自动追加
  `deleted_at IS NULL`）。
- 写操作统一 `s.withWrite(...)`；无结果转 `storage.ErrNotFound`；时间字段
  显式 `time.Now()`（不依赖 GORM 自动时间）。
- `internal/storage/store_open.go` 的 `autoMigrateModels()` 追加三个模型
  （`verifySchemaReady` 复用同一清单，只加一处两面同步）。
- 索引：
  - `review_bots`：`uniqueIndex(tenant_id, slug)`、`index(tenant_id, status)`；
  - `review_bot_versions`：`uniqueIndex(bot_id, version)`；
  - `review_bot_bindings`：`uniqueIndex(tenant_id, platform, owner, repo, bot_id)`。
- `deploy/migrations/schema.sql`：补三表 DDL（MySQL 参考）；
  `TestSchemaSQLMatchesAutoMigrate` 只比较表集合，列/索引/类型必须人工对齐。
- 不做数据回填：Bot 是新实体，存量仓库行为不变。

## 10. 权限、租户、审计与信任

### 10.1 RBAC

- 写：`canManage(ctx)`（静态 admin token 或会话 admin）；maintainer/operator/
  viewer 403。
- 读：`read` scope（viewer/operator/auditor）。
- 跨租户访问一律 404（不泄露存在性）。

### 10.2 审计

复用 `Service.audit(ctx, action, fields...)`（`internal/service/service_audit_tenant.go`：
自动注入租户/操作者/客户端信息，写 OBS audit 并 best-effort 落
`control_plane_audits`），动作词表：

`reviewbot.create` / `reviewbot.update` / `reviewbot.publish` /
`reviewbot.rollback` / `reviewbot.delete` / `reviewbot.clone` /
`reviewbot.import` / `reviewbot.bind` / `reviewbot.unbind`。

审计载荷：bot id、slug、from/to version、变更字段名（**不含 instructions
正文与任何凭证**）、操作者、租户。

### 10.3 信任锚点（关键）

- `harness` 只能是 `dispatch.Registry` 中已装配且生效启用的插件；校验口径与
  `/agents` 一致（`effectiveAgentEnabled` + `Unavailable=false`）。
- Bot 配置**没有** `cmd`/`endpoint`/`env`/`token` 字段；导入时未知字段拒绝。
- `instructions` 是审查指令数据，不是可执行配置；注入提示词时必须包数据区，
  不得改变工具权限/沙箱档位。
- `sandbox` 只能收窄不能放宽部署默认：Bot 请求 `write/network` 时，实际档位
  取 `min(部署允许, Bot 请求)`；部署未允许则发布失败并给出原因。
- `model` 只作为 Harness 的可选覆盖参数；Harness 不支持模型覆盖时发布失败
  （不静默忽略）。

## 11. V12-b：绑定与执行语义

### 11.1 选择顺序

```
仓库绑定且启用的 Bot（按 priority 降序）
  → triggers 匹配（paths/labels/events 任一命中；全空 = 永不触发）
  → role/harness 生效校验（装配期已校验，运行期再 fail-closed）
  → native：合成 Selection（manifest.Name = "bot:<slug>"，底层插件 = harness）
  → delegated：若恰好一个 delegated Bot，走 RunDelegated；多于一个 → 任务失败
```

- 无 Bot 绑定：回退现有 `.reviewagents.yaml` + 仓库旋钮（完全兼容）。
- 有 Bot 绑定：Bot 集合是**增量**还是**替换**？V12 定为**替换**
  （绑定即显式接管该仓的审查者选择），避免两套选择面叠加导致重复审查；
  `.reviewagents.yaml` 的 disable/exclude 仍然生效（收窄），routing 不生效。
- 每次任务记录 `bot_id`/`bot_version`/`harness` 到任务 artifacts 与报告，
  保证可追溯；回滚 Bot 后新任务使用新 current_version。

### 11.2 advisory / blocking

- `blocking`：findings 正常进入 Merger/R5（证据核验、严重度门不变）。
- `advisory`：findings 进入 Merger 与报告，但**不进入 R5 否决面**；报告行内
  标注「（建议，不阻断合入）」。实现上给 `domain.Finding` 增加 `Advisory bool`
  （渲染属性，不入指纹），`VerdictScoped` 入口过滤 advisory。独立"建议"分区
  留给前端/V13；V12-b 先保证语义与可追溯。
- 同一 finding 同时被 advisory 与 blocking Bot 报告：合并后按 blocking 处理
  （去重键不变，取更严格归属）。

### 11.3 native 与 delegated

- native Bot：复用现有 R4 fan-out；每 Bot 一个 Selection，`By=bot:<slug>`，
  instructions 经 `Task.Artifacts["bot_instructions"]` 注入适配器提示词。
- delegated Bot：复用 V11 `RunDelegated`；Bot 的 harness/instructions 作为
  输入，envelope 协议 `argus.harness.review/v1` 不变。
- 同一仓库混绑 native 与 delegated Bot：V12-b **fail-closed**（任务失败并给出
  原因）；多 Bot 编排留 V13。同一仓库多个 delegated Bot 同样失败。

## 12. 模板、导入导出、Dry Run

### 12.1 内置模板（V12-a）

静态 Go 列表（`internal/bot/template.go`），不落库：

| 模板 | role | 默认 gate | 默认 triggers |
|---|---|---|---|
| General Reviewer | general | advisory | 无（全量） |
| Security Auditor | security | blocking | 命中 auth/iam/permission 路径 |
| Architecture Reviewer | architecture | advisory | 无 |
| Requirement Reviewer | requirement | blocking | 无 |
| Go Expert | go-concurrency | blocking | `**/*.go` |
| Database Reviewer | database | advisory | migration/sql 路径 |
| Kubernetes Reviewer | kubernetes | advisory | yaml/helm 路径 |
| API Contract Reviewer | api-contract | blocking | idl/openapi 路径 |
| Test Reviewer | test | advisory | test 路径 |
| Distributed System Reviewer | distributed | advisory | scheduler/worker 路径 |
| Dependency Auditor | dependency | advisory | go.mod/go.sum 路径 |
| Release Auditor | release | blocking | release 分支事件 |

模板不含 harness（部署相关），克隆时由用户选择；模板只提供 role/instructions/
triggers/gate 建议值。

### 12.2 导入/导出（V12-a）

- 导出：`argus.bot/v1` JSON + `{exported_at, source_bot_id, current_version}`。
- 导入：只接受 schema v1；新 slug 或显式 `slug`；harness 必须在当前部署存在；
  导入结果为 draft，不自动发布。
- 大小上限 64 KiB；未知字段拒绝。

### 12.3 Dry Run（V12-c）

`POST /bots/:botId/dry-run?platform=&owner=&repo=&number=`：校验 Bot 已发布后，
经既有 `CreateTaskDirect(..., dryRun=true)` 建一个 **dry-run 任务**，返回
`{task_id,status,dry_run}`；客户端用既有 `GET /tasks/:taskId` 轮询
findings/coverage/status/用量。**零平台副作用**（dry-run 跳过回帖、fix 分支
与外部写，`internal/runner/runner_impl_execute_post.go:22`），不新增执行旁路；
预算照常计入租户账本。

任务 artifacts 写 `bot_override={bot_id,version}`，runner 的
`resolveReviewBots` 优先读它（不依赖仓库绑定），因此试跑可针对任意已发布
版本，且 native/delegated 都走同一条链路。异步契约避免 HTTP 长阻塞。

## 13. 测试与验收

### 13.1 V12-a 验收

- 通过 API 创建 → 发布 → 更新（dirty）→ 回滚 → 克隆 → 导出/导入，全程
  不改 YAML、不重启。
- 校验拒绝：未知 harness、停用 harness、未装配 harness、非法 role、
  非法 gate/execution_mode、未知字段、超长 instructions、重复 slug。
- 租户隔离：A 租户看不到/改不到 B 租户 Bot（404）。
- 权限：viewer/operator 写 403；admin（`canManage`）写成功。
- 审计：每次写操作一条 `reviewbot.*`，载荷无 instructions 正文。
- 并发发布：两个 publish 并发，一个成功一个 409，版本号不跳号。
- 软删除后列表不可见、版本历史仍可查（read scope）。

### 13.2 V12-b 验收

- 绑定 Bot 后，PR 任务只跑绑定 Bot；无绑定回退旧选择面。
- advisory Bot 的 high/critical finding 不触发 request_changes，但出现在报告
  建议段；blocking Bot 的同类 finding 正常进入 R5。
- delegated Bot 走 RunDelegated，报告带执行引擎与 bot 版本标签。
- 同一仓库两个 delegated Bot → 任务失败并给出明确原因（fail-closed）。

### 13.3 门禁

- `make test` / `make covergate` / `make arch` / `go vet` / `staticcheck` 全绿。
- IDL/OpenAPI 生成物同步（CI `OpenAPI drift`）。
- golden 68 条不退化；新增 Bot 用例走 fixture。
- MySQL/PostgreSQL/SQLite 三方言迁移测试（CI 矩阵）。

## 14. 风险与开放问题

| 风险 | 缓解 |
|---|---|
| 新表迁移在三方言不一致 | 按现有迁移范式 + CI 三方言；唯一键/软删除逐方言验证 |
| 并发发布跳号/覆盖 | 行锁 + 唯一键 + 409 |
| Bot 配置成为第二套插件声明面 | 只引用已装配插件；无 cmd/endpoint 字段；未知字段拒绝 |
| advisory 被误用于绕过质量门 | advisory 只对"该 Bot 的 findings"生效；R5 规则不变；审计留痕 |
| 绑定替代旧选择面造成行为突变 | 绑定为显式操作；无绑定完全回退；发布说明与报告标注 |
| instructions 注入污染系统提示 | 数据区围栏 + 长度上限；不改工具权限 |
| harness Registry 未接线 | V12-a 先接线 bootstrap→service，仅用于校验/能力查询 |

开放问题（V12-a 前确认）：

1. Bot 版本绑定：仓库绑定跟随 `current_version`，还是 pin 到绑定时的版本？
   建议跟随当前发布，报告记录版本号（回滚即生效）。
2. advisory 范围：该 Bot 的全部 findings 退出否决面，还是仅 high/critical？
   建议全部退出（"仅提供建议"语义最清晰），blocking Bot 兜底。
3. 同一仓库 native + delegated 并存：已定 **V12-b fail-closed**（混绑任务失败），
   多 Bot 编排留 V13。
4. 导入是否允许携带 `harness` 且不存在时降级为 draft？建议拒绝导入
   （fail-closed），由用户改 harness 后重试。

## 15. 批次与落地清单

| 批次 | 内容 | 验收 |
|---|---|---|
| V12-a1 | `internal/bot` 配置 schema/词表/校验 + 内置模板 + policy/doc.go 登记 | 单测覆盖校验矩阵；新包覆盖率 ≥70% |
| V12-a2 | storage 三表 + AutoMigrate/schema.sql + CRUD/版本/租户 | 三方言 + 并发发布测试 |
| V12-a3 | IDL `reviewbot.thrift` + master service + service/RBAC/审计 + hertz 路由 | API 全链 + OpenAPI 同步 + 授权矩阵 |
| V12-a4 | 导出/导入/克隆 | round-trip + 未知字段拒绝 |
| V12-b1 | 绑定表 + 选择器（替换/回退/触发匹配） | 绑定/回退 e2e |
| V12-b2 | native Bot 注入 + advisory 语义 + 报告标签 | advisory/blocking 对照 |
| V12-b3 | delegated Bot 接线 + 单仓唯一性门 | delegated e2e |
| V12-c | Dry Run + 评测取样 | 零副作用 + 用量入账 |

预计触碰文件（按层，实施计划细化到函数）：

- IDL/生成物：`idl/reviewbot.thrift`（结构）、`idl/argus.thrift`（include +
  `service ReviewBotService`）、`biz/model/argus/reviewbot.go`、
  `biz/handler/argus/reviewbot_service.go`、`biz/router/argus/argus.go`、
  `biz/router/argus/middleware.go`（手填 `authMw()`）、`docs/api/openapi.yaml`。
- 领域/校验：`internal/bot/*.go`（schema、vocab、validate、template、doc.go）；
  `architecture-policy.yaml` 新增 `bot` 模块。**该包只做纯规则校验**，依赖
  stdlib（必要时 + plugin 词表），不 import dispatch/storage/service；信任锚点
  校验留在 service 层。
- 存储：`internal/storage/reviewbot.go`、`internal/storage/store_open.go`
  （`autoMigrateModels`）、`deploy/migrations/schema.sql`。
- 服务：`internal/service/service_reviewbot.go`、
  `internal/service/service_reviewbot_api.go`、`internal/service/service_auth.go`
  （requiredScope）、`internal/service/service_authorizer.go`（routeAuthzMatrix）。
- 装配：`internal/bootstrap`（harness Registry 接线、bot service 注入）。
- 分派（V12-b）：`internal/dispatch`（Bot 选择器/Selection 合成）、
  `internal/runner`（bot artifacts/报告）、`internal/domain/finding.go`
  （Advisory 渲染属性）、`internal/workflow/requirement/verdict.go`
  （advisory 过滤）。
- 测试：`internal/bot/*_test.go`、`internal/storage/reviewbot_test.go`、
  `internal/service/service_reviewbot_test.go`、`test/e2e/reviewbot_http_test.go`。

## 16. 落地状态（2026-12-07）

| 批次 | 状态 | 证据 |
|---|---|---|
| V12-a1 | ✅ | `internal/bot`：schema/词表/校验/12 模板；单测覆盖率 95.9% |
| V12-a2 | ✅ | `internal/storage` 三表 + AutoMigrate/schema.sql + CRUD/发布事务/租户隔离；storage 覆盖率 69.0% |
| V12-a3 | ✅ | `idl/reviewbot.thrift` + master `service ReviewBotService`（12 路由）+ service/RBAC/审计；`requiredScope`/`routeAuthzMatrix`/`authMw` 三处已登记，authz probe/matrix 绿 |
| V12-a4 | ✅ | 导出/导入/克隆/模板已接；e2e `TestScenarioReviewBotRegistry` 全链过 |
| V12-b1 | ✅ | 绑定表 + 3 条路由（bind/unbind/bindings）+ storage/service/e2e；发布门（草稿不可绑） |
| V12-b2 | ✅ | `domain.Finding.Advisory` + `VerdictScoped` 过滤 + Merger「blocking 优先」+ 报告标注「建议，不阻断合入」；单测覆盖 |
| V12-b3 | ✅ | `Runner.resolveReviewBots`：native 显式选择集（跳过 SelectCtx/互斥）、delegated 覆盖旋钮、混绑/多 delegated/未发布 fail-closed；`bot:<slug>` 归属 + instructions 注入 + BotSummary 报告行 |
| V12-c | ✅ | `POST /bots/:botId/dry-run` → `CreateTaskDirect(dryRun=true)`；`bot_override` 让 runner 只跑指定 Bot/版本；e2e 断言 task_id/dry_run，service 单测断言任务 `DryRun=true` + artifacts override |
| 质量治理 | ✅ | 证据等级 E0-E3：`plugin.EvidenceLevel` + 报告「📎 证据 …（E3 内容对账通过）」+ MCP/GetTask `evidence_level` + `argus_findings_evidence_total{level,status,tenant}` 指标 |
| 门禁 | ✅ | `go build ./...`、`go vet`、`make arch`、`make docs-check`、`make openapi-gen` 稳定、IDL 重生成 diff 为空；dispatch/runner/workflow/reportview/domain/plugin/service/storage/e2e 全绿 |
| 待办 | ⏳ | 前端 Bot Studio（V12-d，argus-frontend） |

本轮已验证：不改 YAML、不重启，经 HTTP 完成 创建 → 发布 → 回滚 → 导出 →
导入 → 克隆 → 删除；未部署任何环境。