# ReviewPolicy 版本化设计（评审账本 #16 后半 / V13.4）

日期：2026-12-11　|　状态：设计定稿，批次 1 实施（本 PR）；批次 2-4 按稿续作
关联：V13 Review Workflow（2026-12-08 设计稿）、HarnessProfile（PR #170 playbook）
上游依赖：无新增（复用 severity 词表单源、hprofile 三件套模式）

## 一、问题与定位

审查策略旋钮（severity_floor / findings_cap / report_mode / report_template /
min_impact_risk）目前散落两处：`repo_settings`（按仓 KV 覆盖，admin 单层直改，
无版本无审计无回滚）与 workflow `when.min_impact_risk`（workflow 内嵌）。
需求（评审账本 #16 后半）：把「审查策略」收拢为**版本化领域对象**——命名、
版本化、发布 CAS、可回滚、可审计、可绑定到仓库坐标；repo 级 KV 覆盖仍在其上
（信任分层红线不动：repo_settings 是运行时覆盖层，ReviewPolicy 是命名策略基线层）。

层级语义（低→高）：**实例默认 < 绑定 ReviewPolicy@version < repo_settings KV 覆盖**。
绑定 policy 提供「一组仓共享同一份可审计策略基线」；repo_settings 仍可对单仓
做最后一步覆盖（运维热修语义保留）。

## 二、领域模型（internal/rpolicy）

- schema `argus.review_policy/v1` 严格解析（未知字段/尾随 JSON/64KB 上限；
  词表校验复用 severity 词表单源——不新增词表漂移点）。
- 字段（全部可选，零值=「该维度不设限」，语义与 repo_settings 同名旋钮逐字一致）：
  - `severity_floor`：意见准入档（low<medium<high<critical），词表复用
    `reposettings.severityFloorVocab`（经窄接口注入，rpolicy 不 import
    reposettings——依赖方向 policy 层不依赖存储配置层）。
    依赖方向修正：词表单源在 `internal/severity` 新包（从 reposettings 抽出
    severityFloorVocab + Parse/Compare 为单源；reposettings/rpolicy/runner 三处
    severity 词表消费全部改指新包——**词表单源上移**，防漂移门禁一次到位）。
  - `findings_cap` 1..500；`min_impact_risk` low<medium<high；`advisory` bool
    （true=整任务降级 advisory 不阻断）；`report_mode` simple|detailed|both；
    `report_template` standard|smooth（形状校验委托 reporttmpl.IsValid 同款窄接口）。
  - `description` ≤200 字符自由文本。
- 版本不可变：发布 CAS（current_version 竞态 409）；软删=disabled 且常规读面
  排除、slug 历史保留（同 hprofile）。

## 三、存储（internal/storage 两表 + schema.sql 同步）

- `review_policies`（slug 同租户唯一、current_version、status active/disabled、
  软删=disabled、tenant_id 贯穿）+ `review_policy_versions`（config_json，
  MySQL LONGTEXT 升级机制覆盖）。
- `review_policy_bindings`（platform/owner/repo → policy_id，同租户唯一坐标；
  解绑=删行；绑定校验 policy 必须同租户已发布）。
- DDL 单源进 `deploy/migrations/schema.sql` + AutoMigrate 单源清单
  （autoMigrateModels）双登记（hprofile 同款）。

## 四、HTTP 管理面（IDL `rpolicy.thrift` 8 路由）

`POST /review-policies`（创建草稿）、`GET /review-policies`（列表，status/搜索）、
`GET|PUT|DELETE /review-policies/:policyId`、`POST /review-policies/:policyId/publish`、
`POST /review-policies/:policyId/rollback`（新 head 版本）、
`GET /review-policies/:policyId/versions`。
RBAC：读 read_repository、写 manage_instance（admin 档）——service_auth +
authorizer 双登记；审计 `reviewpolicy.*`。
**hz 已知坑防线**：新增 IDL service 必过 e2e authz 探针（`_xxxMw` 空壳=匿名
放行，TestAuthzProbe 抓获先例）。
绑定路由：`PUT /repo-policy-binding`（坐标→policy）、`DELETE /repo-policy-binding`、
`GET /repo-policy-bindings`（挂 RPService 下，共 11 路由）。

## 五、消费接缝（批次 4）

- taskKnobs 构造点 `runner_impl_workflow.go:353` 一带：解析链
  **repo_settings KV > 绑定 policy@version > 缺省**（绑定快照随任务冻结在
  artifacts：policy slug@version，同 head 重试不漂移——ReviewPlanSnapshot 同款）。
- workflow `when.min_impact_risk` 与 policy 的 `min_impact_risk` 语义分工：
  when 是**步骤路由**（不命中=跳过步骤），policy 是**任务级风险下限**
  （报告裁决面使用），不复用不冲突。

## 六、批次拆分（每批独立可合并、门禁全绿）

1. **批次 1（本 PR）**：`internal/severity` 词表单源上移（reposettings 抽出，
   三消费点改指）+ `internal/rpolicy` schema 严格解析 + 词表校验 + 单测；
   schema.sql DDL + autoMigrateModels 双登记；storage store 门面
   （CRUD/publish CAS/软删/绑定 CRUD）+ 存储单测（含别名复用防污染用例）。
2. 批次 2：service 层（信任锚/审计/权限门）+ IDL/hz handler 11 路由 +
   RBAC 双登记 + e2e authz 探针补注册 + OpenAPI/docs 重生成。
3. 批次 3：绑定 CRUD + 同仓互斥面（与 workflow/Bot 绑定互斥语义对齐评估）。
4. 批次 4：taskKnobs 消费接缝（解析链三层叠 + 任务 artifacts 快照冻结）。

## 七、门禁（每批不变）

`go build`、改动包测试、`make arch`（新包 rpolicy/severity 需 policy 三处登记：
modules + dependency_direction + bootstrap requires 评估）、`make lint`、
`make cover`（新包 ≥70%）、`make docs-check`、`make modcheck`。
