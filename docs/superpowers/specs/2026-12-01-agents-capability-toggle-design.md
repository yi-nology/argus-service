# /agents 能力开关（插件启用/停用覆盖层）设计

日期：2026-12-01
状态：已批准（方案 A：DB 覆盖层 + 控制台开关）

## 背景与目标

/agents 控制台页（`GET /v1/agents`）是纯只读观测面。运维诉求：临时关闭某插件（省
LLM 成本/止损）、临时启用某可用但被 plugins.yaml 显式停用的插件——不换镜像、不重启、
重启不丢、双副本一致。

镜像层兜底已存在：`plugins.yaml` 缺文件时 `bootstrap` 回退内置默认清单。本设计不改
装配层供给形态。

## 现状事实（2026-12-01 核实）

- 装配链：`plugins.yaml`（43 上由 ConfigMap `argus-plugins` 挂载）→ `bootstrap.BuildRegistry`
  → `dispatch.Registry`，启动期一次性装配
- 入选门：`dispatcher.go` `selector.add/base()` 只看装配期内存值 `reg.Enabled`
- 不可用插件：cli 二进制缺失 / remote 凭证 env 缺失 / acpx 二进制缺失 / protocol 非法
  → `unavailablePlugin`（Enabled=false + reason），运行期必报错
- 43 后端双副本（`strategy: Recreate`）→ 单副本内存开关不成立
- 信任锚点 §3.4/§8：remote endpoint / cli 二进制只能来自 Hub 全局配置（bootstrap），
  仓库配置只能「选」不能「增」

## 非目标

- 控制台**新增**插件（endpoint/cmd 注入 = 破信任锚点，禁止）
- 租户级能力开关（未立项）
- plugins.yaml 文件 watch 热更新（复杂度与收益不匹配，不采纳）
- 改变 `.reviewagents.yaml` 按仓 use/disable/routing 语义

## 架构

```
plugins.yaml ──启动装配──▶ Registry（Enabled=装配值，不变）
                                 │
DB.plugin_overrides ──读──▶ 覆盖层 provider（dispatch 入选门前套用）
                                 │
控制台 Switch ──POST /agents/set-enabled（admin）──▶ 写 DB 覆盖行
```

- **Registry 装配语义不动**：`reg.Enabled` 仍是 plugins.yaml 结论
- 覆盖层是独立持久化层，运行期在入选门前套用
- 双副本一致：dispatch 与 ListAgents 都从 DB 读覆盖，不引进程内缓存

## 数据模型

GORM 模型 `PluginOverride`（storage 包，AutoMigrate 自动补表；schema.sql 同步参考列）：

| 列 | 类型 | 说明 |
|---|---|---|
| plugin_name | varchar(128) PK | 插件名（= plugins.yaml name） |
| enabled | bool | 覆盖后的启用值 |
| note | varchar(255) | 变更备注（审计） |
| updated_by | varchar(128) | 操作者（token 用户名/scope 身份） |
| updated_at | datetime | 变更时间 |

storage 新 API：`GetPluginOverrides() map[string]bool`（批量读）与
`UpsertPluginOverride(name, enabled, updatedBy, note)`。

## 生效语义

- `effective = 装配 enabled ∧ 覆盖 enabled`（覆盖行缺省视为 true）
- **覆盖行只对「可用」插件有意义**：`unavailablePlugin`（装配期判不可用）拒绝切换，
  开关置灰展示原因——运行期必报错的插件不开放开关
- 全局停用压过按仓：`.reviewagents.yaml` `use` 了某插件但全局停用 → 不入选
  （selector 先全局后按仓的现有顺序天然满足）
- plugins.yaml 恢复 enabled=true 后，覆盖行继续生效（覆盖是独立层，不是 yaml 的缓存）

## API 契约

新 service 块 `AgentControlService`（hz 对既有 service 新方法不补路由，RepoSettings/
ShareService 先例）：

- `POST /agents/set-enabled`（IDL agents.thrift 增 SetAgentEnabledRequest/Response）
- `requiredScope` 显式 case：`POST /agents/set-enabled` → `admin`（写语义不落 ci 兜底）
- 校验：插件名存在于 Registry；unavailable 拒绝（错误信息带装配期原因）
- ListAgents 联动：DTO 增 `override`（覆盖值，缺省省略）与 `unavailableReason`
  （装配期不可用原因）；`enabled` 字段语义改为**生效值**（装配 ∧ 覆盖）

## 权限与审计

- 写端点 admin 档（Bearer scope=admin）；列表保持登录可见（read）
- 审计：updated_by/updated_at/note 落库 + logx 审计级日志（操作/目标/前后值）
- token 指纹（v3.137.0 取证面）随审计日志带上

## 前端（/agents 页）

- 表格增「操作」列：antd Switch
- 可用插件：Switch 受控绑定生效值；非 admin 只读禁用（AuthContext role 门控，
  v9.3.1 隐藏按钮先例）
- unavailable 插件：Switch 置灰 + Tooltip 展示 unavailableReason
- 切换成功后本地更新行状态并 message 提示；失败 toast 错误

## 测试策略

- storage：override 表 CRUD/upsert 幂等
- dispatch：覆盖层 provider 注入后 selector 生效语义（关闭压过 use、可用插件可开）
- service：SetAgentEnabled 校验（未知名 404 语义/unavailable 拒绝/admin scope）
- 前端：Switch 渲染/权限禁用/切换刷新（本地实弹过三档）

## 部署

- AutoMigrate 自动补表；43 迁移 Job 先行（ARGUS_MIGRATE_MODE=verify Pod 只校验）
- 无新增 env；ConfigMap `argus-plugins` 语义不变
- Pi 环境同构受益（sqlite AutoMigrate 同路径）
