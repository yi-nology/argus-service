# 平台账户实例化 + 租户平台准入 设计稿

> 状态：已实现（落地版本 v9.7.0 / argus-frontend v9.7.0；**适用于 v9.7.0+**，
> 当前主干 v10.0.1 已含后续审计与合并门修复——本文版本号是落地点标记，非现状声明）
> 日期：2026-12-02
> 背景：`/settings/platforms` 页面与运行时存在多套平台配置（env 装配 / DB
> `platform_accounts` / `ARGUS_TENANT_PROFILES`），且 DB 表按 `tenant_id`
> 分区而运行时 `cfg.Platforms` 是全局单例——多租户下会跨租户串写；页面又
> 只呈现 DB 行，env 装配的平台完全不可见。

## 1. 结论与取舍

| 决策 | 取值 |
|---|---|
| `platform_accounts` 归属 | **实例级**（所有租户共享凭据） |
| 租户差异 | 只走 `ARGUS_TENANT_PROFILES.platforms`（凭据 + 强制启用） |
| 租户准入 | 新增 `tenant_platform_overrides`（租户 × 平台开关） |
| 默认策略 | `platform_enable_baseline` 单行快照：**已装配默认开，新平台默认关** |
| profile 与开关 | profile 出现即显式启用，不受开关约束 |
| 旧租户行 | 保留不删（回滚安全），新代码只认 `tenant_id='default'` 行 |

## 2. 数据模型

### 2.1 `platform_accounts`（沿用表名，语义改实例级）

- Go 模型去掉 `TenantID` 字段：gormx 租户回调按
  `Statement.Schema.LookUpField("tenant_id")` 判定是否注入谓词，去字段后不再
  按租户切分。
- DB 列 `tenant_id` 保留（`DEFAULT 'default'`）：新写入落 default；存储层所有
  读写显式加 `tenant_id = 'default'` 谓词；历史其它租户行保留但不生效。
- 一次性迁移 `platform_accounts_instance_v1`：
  1. 对每个 `key`，若 default 行不存在，从历史行复制一条为 default 行
     （优先 `is_default=true`，其次 `updated_at` 最新）；
  2. 清掉 default 行之间的重复 `is_default`（保留优先级最高的一条）；
  3. **不删除任何历史行**。
- `is_default` 只允许一条：写入事务内先清其余 default 行的 `is_default`。

### 2.2 `tenant_platform_overrides`（新表，租户作用域）

```
tenant_id      VARCHAR(64)  PK
platform_key   VARCHAR(32)  PK
enabled        TINYINT(1)   NOT NULL
updated_by     VARCHAR(64)
updated_at     DATETIME(3)
```

缺行 = 走基线默认。

### 2.3 `platform_enable_baseline`（新表，实例级单行快照）

```
id              INT          PK  -- 恒为 1
platforms_json  TEXT         NOT NULL
captured_at     DATETIME(3)
```

- 首次启动新版本时由 bootstrap 幂等写入：快照 = 当时
  `deployedPlatforms()`（env 有凭证 / DB 账户有 token）。
- 之后新增的平台不在快照内 → 默认关闭。
- 零平台冷启动合法：快照写 `[]`。

## 3. 有效值计算（单点）

```
凭据(tenant, p):
  profile(p) 有 token 或 GitHub App ? profile(p)
  : merge(env(p), account(p))

merge 规则（字段级）：
  BaseURL/Token/WriteToken/Secret/TokenStyle：账户非空则覆盖，空则继承 env
  SkipTLS：账户行存在则用账户值（前端新建时按 env 有效值预填）
  ConditionalRequests/WebhookEvents/GitHubApp 三件套：恒继承 env
  （平台账户页不表达这些字段，覆盖不得把它们清零）

启用(tenant, p):
  profile(p) 有 token 或 GitHub App ? true
  : override(tenant, p) 存在 ? override.enabled
  : p ∈ baseline

说明：profile 是"已装配平台的租户级凭据覆盖"，不单独扩展装配面——
`deployed_platforms` 仍以全局 env/DB 装配为准；profile-only 平台不进入下拉。

默认平台：
  deployed_platforms 排序 = is_default 账户前置（仅实例账户间唯一），
  再按 SupportedPlatforms 序。
```

## 4. 运行时

### 4.1 配置访问器

- `Config` 新增 env 基线快照与访问器：
  - `EnvPlatform(name)`：启动期 env 装配值（不可变）；
  - `Config.MergePlatformAccount(env, row)` 纯函数：字段级 merge；
  - `SetPlatform` / `DeletePlatform` 保留（内部使用）。
- 启动装载 `LoadPlatformAccounts`：`merge(env, account)` 后 `SetPlatform`。
- 热写入：同 merge；SDK `UpsertProvider` 失败时返回 200 +
  `runtime_applied=false` + `warning`，前端黄色告警（不再静默成功）。
- 删除账户：env 存在 → `SetPlatform(env)` + `UpsertProvider(env)`；否则
  `DeletePlatform` + `RemoveProvider`。不再"删覆盖把 env 平台一起下线"。

### 4.2 准入落点

1. `GET /console/options`
   - `deployed_platforms` 按当前租户 `启用(tenant,p)` 过滤；
   - `repos` 过滤掉未启用平台的行。
2. 建任务（`createTaskDirect` 单点，覆盖 CreateTask / MCP / poller）
   - `启用(tenant, platform)` 为 false → 403，错误文案带平台与租户；
   - `platform=local`（diff 预审）不适用。
3. webhook
   - `webhookTenantOf` 解析租户后，未启用 → `skipped` 响应
     `platform_disabled_for_tenant`，不建任务。
4. `/console/platform-repos`（平台侧仓库发现/登记）
   - 实例 admin 面，保持现状（不按租户过滤）。

### 4.3 平台账户管理面（实例级）

- `GET /platforms` 返回**合并视图**：
  - DB 账户行：`source="account"`，附 `env_present`；
  - 仅 env 装配：`source="env"`，只读可测试，可"覆盖为账户"；
  - 凭据仍只出 `has_*` 布尔。
- 新建账户 token 可空**仅当** env 已有 token/App（纯字段覆盖场景）；
- 更新留空 = 保持原值（沿用）；
- 删除仅对 DB 账户行可用；
- `is_default` 写入事务内单值化。

### 4.4 租户平台矩阵

- `GET /console/tenants`：聚合租户 ID（profile / users / sessions /
  tenant_repos / tasks / overrides），admin（`canManage`）限定；
- `GET /console/tenant-platforms`：平台清单 + 租户 × 平台有效开关 +
  基线 + profile 强制位；
- `PUT /console/tenant-platforms/:tenant/:platform` body `{enabled}`：
  upsert override；`DELETE` 恢复基线；审计 `tenant.platform.toggle`。

## 5. 前端

- `/settings/platforms`：
  - 合并卡片：env 装配只读（来源标签、`has_token`、测试连接、覆盖入口）；
  - 账户卡片可编辑/删除；显示"继承 env"标记；
  - 保存成功但运行时未生效 → `message.warning`。
- 新增 `/settings/tenants`：
  - 租户 × 平台矩阵；profile 强制列显示锁定；基线默认与显式覆盖可区分；
  - 开关即写即生效。
- nav 管理组新增"租户平台"。

## 6. 迁移与部署

- `autoMigrateModels` + `deploy/migrations/schema.sql` 双面登记新表。
- `tenantBackfillTables` 增加 `tenant_platform_overrides`；
  `tenant_purge` 清单：移除 `platform_accounts`（实例级），加入
  `tenant_platform_overrides`。
- 部署顺序：Migration Job 先于应用（沿用既有教训）；应用启动 bootstrap
  捕获基线（幂等）。
- 回滚：旧二进制忽略新表；历史租户行未删除，回滚可见。

## 7. 测试

- 存储：default 行过滤、旧行不生效、覆盖/基线 CRUD、单 default。
- 配置：字段级 merge（空串继承、App/ETag/webhook 事件不丢）。
- 服务：
  - 删除覆盖回退 env；
  - 热生效失败透出；
  - `console/options` 按租户过滤；
  - `createTaskDirect` 拒绝未启用平台；
  - 租户矩阵/切换/恢复基线；
  - profile 强制启用。
- 前端：tsc / build / lint。

## 8. 不在本期

- 租户自助管理平台凭据（已定实例级）。
- 为非 default 租户批量登记 `tenant_repos` 的 UI（现有接口只写当前请求租户）。