# /agents 能力开关（插件覆盖层）实现计划

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** /agents 页面可直接开/关已装配插件，DB 持久化、立即生效、重启不丢、双副本一致。

**Architecture:** Registry 装配语义不动；新增 `plugin_overrides` DB 覆盖层，dispatch 入选门前由 provider 套用（effective = 装配 ∧ 覆盖）；新 service 块 `AgentControlService` 挂 `POST /agents/set-enabled`（admin 档）；前端 /agents 表格加 Switch（admin 可操作、unavailable 置灰）。

**Tech Stack:** Go + GORM（sqlite/pg/mysql 双方言）+ hz/thrift IDL + antd Umi4 前端

**Spec:** `docs/superpowers/specs/2026-12-01-agents-capability-toggle-design.md`

## Global Constraints

- 信任锚点 §3.4/§8：控制台只能开/关已装配插件，不新增 endpoint/cmd——写端点必须校验插件名存在于 Registry
- unavailablePlugin（装配期不可用）拒绝切换；原因透传 UI
- requiredScope fail-closed 纪律：新写路由显式 case 收口 admin，不落 ci 兜底
- hz 既有 service 新方法不补路由 → 新 service 块（RepoSettings/ShareService 先例）
- storage 写走 `s.withWrite(func() error)`；AutoMigrate 模型清单单源在 `store_open.go autoMigrateModels()`
- 双方言：storage 测试 sqlite 基线（`openTestStore`），MySQL/PG 由 CI 矩阵兜
- 提交纪律：每个任务一提交；中文提交信息，仓内 conventional 前缀（feat/fix/chore/docs/test）
- 前端在独立仓 argus-frontend，单独提交

---

### Task 1: storage 覆盖层（模型 + API + 测试）

**Files:**
- Modify: `internal/storage/models.go`（追加 PluginOverride 模型）
- Modify: `internal/storage/store_open.go`（autoMigrateModels 追加 `&PluginOverride{}`）
- Modify: `internal/storage/store.go`（转发壳）
- Create: `internal/storage/store_impl_plugin_overrides.go`
- Test: `internal/storage/plugin_overrides_test.go`
- Modify: `deploy/migrations/schema.sql`（参考表）

**Interfaces:**
- Consumes: 既有 `s.withWrite(func() error) error`（store_impl_core.go:72）
- Produces:
  - `type PluginOverride struct { PluginName string(primaryKey,size:128); Enabled bool; Note string(size:255); UpdatedBy string(size:128); UpdatedAt time.Time }`，TableName=`plugin_overrides`
  - `func (s *Store) GetPluginOverrides(ctx context.Context) (map[string]bool, error)`
  - `func (s *Store) UpsertPluginOverride(ctx context.Context, name string, enabled bool, updatedBy, note string) error`

- [ ] **Step 1: 写失败测试**（`internal/storage/plugin_overrides_test.go`）

```go
// plugin_overrides_test.go —— 插件覆盖层 upsert 幂等 + 回读（v9.4.0 /agents 能力开关）。
package storage

import (
	"context"
	"testing"
)

func TestPluginOverridesUpsertRoundtrip(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()

	if err := s.UpsertPluginOverride(ctx, "security", false, "tester", "止损临时关"); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	got, err := s.GetPluginOverrides(ctx)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if v, ok := got["security"]; !ok || v {
		t.Fatalf("期望 security=false 覆盖行，got %v", got)
	}

	// 二次 upsert 改值 + 审计字段随行更新（幂等覆盖，不产生第二行）
	if err := s.UpsertPluginOverride(ctx, "security", true, "tester2", "恢复启用"); err != nil {
		t.Fatalf("upsert2: %v", err)
	}
	if got, err = s.GetPluginOverrides(ctx); err != nil {
		t.Fatalf("get2: %v", err)
	}
	if !got["security"] {
		t.Fatalf("期望 security=true，got %v", got)
	}

	var n int64
	if err := s.db.WithContext(ctx).Model(&PluginOverride{}).Count(&n).Error; err != nil {
		t.Fatalf("count: %v", err)
	}
	if n != 1 {
		t.Fatalf("期望 1 行覆盖记录，got %d", n)
	}
}
```

- [ ] **Step 2: 跑测试确认失败**：`go test ./internal/storage/ -run TestPluginOverrides -v` → FAIL（UpsertPluginOverride 未定义）

- [ ] **Step 3: 最小实现**

`models.go` 追加模型；`store_open.go autoMigrateModels()` 追加 `&PluginOverride{}`；`store.go` 转发壳；`store_impl_plugin_overrides.go` 实现（upsert 用 `clause.OnConflict` + `DoUpdates: enabled/note/updated_by/updated_at` 列）。

- [ ] **Step 4: 跑测试确认通过** + `go test ./internal/storage/ -count=1` 全绿

- [ ] **Step 5: Commit** `feat(storage): plugin_overrides 覆盖层表 + get/upsert API`

---

### Task 2: dispatch 覆盖层生效语义（provider 注入 + selector 套用）

**Files:**
- Modify: `internal/dispatch/dispatcher.go`（Dispatcher 增 overridesProvider + WithEnabledOverrides；dispatcher.go:259/279/345 三处 Enabled 判定点）
- Modify: `internal/dispatch/dispatcher_run.go`（selector 构造读 provider + effectiveEnabled）
- Test: `internal/dispatch/dispatcher_overrides_test.go`

**Interfaces:**
- Produces:
  - `func (d *Dispatcher) WithEnabledOverrides(p func(ctx context.Context) map[string]bool) *Dispatcher`
  - selector 生效值 `effectiveEnabled(reg) = reg.Enabled ∧ overrides[name]（缺省 true）`

- [ ] **Step 1: 失败测试**（先 grep `dispatcher_test.go` 既有装配 helper，复用构造路径）两用例：
  1. 装配 enabled=true + 覆盖 false → Run 不入选该插件（且压过按仓 use）
  2. 装配 enabled=false + 覆盖 true → 仍不入选（覆盖不能救活装配层 disabled——unavailable/装配停用由装配层定夺？否：装配 enabled=false 是 yaml 显式停用，覆盖可开；此用例改钉「覆盖 true + 装配 false（unavailablePlugin 形态）→ 不入选」，保持 unavailable 不可救活语义）

  用例 2 语义拍板：装配 false 分两种——yaml 显式停用 vs unavailablePlugin（运行期必报错）。覆盖 true 只能救活前者？**不能**：v1 从简，effective = 装配 ∧ 覆盖 一条规则全覆盖，覆盖无法救活任何装配 false（yaml 停用/unavailable 一致）。控制台「开」只对装配 true 的插件有当前生效意义——UI 上装配 false（含 unavailable）的开关展示为置灰，避免「开了没效果」的误导。

- [ ] **Step 2: 跑测试确认失败**：`go test ./internal/dispatch/ -run Overrides -v` → FAIL

- [ ] **Step 3: 最小实现**：Dispatcher 增 `overridesProvider` 字段 + 链式 setter；selector 构造处取一次覆盖表存 selector 字段；`selector.effectiveEnabled(reg)` helper；Run 期入选判定（add/base/squads/bestofn 全路径 `grep -n "reg.Enabled" internal/dispatch/*.go`）统一走 effectiveEnabled。

- [ ] **Step 4: 跑测试确认通过**：`go test ./internal/dispatch/ -count=1` 全绿（provider=nil 既有语义不变）

- [ ] **Step 5: Commit** `feat(dispatch): 覆盖层生效语义——effective = 装配 ∧ 覆盖`

---

### Task 3: bootstrap 接线 + Registration unavailable 标记

**Files:**
- Modify: `internal/bootstrap/assemble_build.go:139`（Dispatcher 链式 `.WithEnabledOverrides(...)`，provider 读 Store 覆盖表，读库失败降级空表+告警 fail-open）
- Modify: `internal/bootstrap/bootstrap.go`（各工厂 unavailable 路径收集 reason，Register 补传）
- Modify: `internal/dispatch/registry.go`（Registration 增 `Unavailable bool` + `UnavailableReason string`）
- Test: `internal/bootstrap/bootstrap_registry_test.go`（cli 二进制缺失 → Unavailable=true + reason 非空）

**Interfaces:**
- Consumes: Task 2 `WithEnabledOverrides`
- Produces: Registration 增两字段（Task 4 校验与 ListAgents 透传共用）；assemble_build 的 Store 访问形态（Deps 无 Store 则本任务加字段）

- [ ] **Step 1: Registration 增字段** + bootstrap.go 三工厂（cli/remote/acpx）unavailable 返回路径收集 `(plugin, enabled=false, reason)`，Register 调用点补传 Unavailable/UnavailableReason。

- [ ] **Step 2: assemble_build.go 接线** provider（核对 assemble_build Deps 是否已持有 Store，无则加）；读库失败 log warn + 返回空表（fail-open：覆盖层是运维便利层不是正确性依赖，不阻断审查可用性）。

- [ ] **Step 3: 测试**：bootstrap_registry_test 增用例钉 unavailable 标记；`go test ./internal/bootstrap/ -count=1` 全绿。

- [ ] **Step 4: Commit** `feat(bootstrap): 覆盖层接线 + Registration unavailable 标记透传`

---

### Task 4: IDL + handler + service 写端点 + ListAgents 联动

**Files:**
- Modify: `idl/agents.thrift`（AgentManifestDTO 追加 `12: optional bool override`、`13: optional string unavailableReason`；新增 SetAgentEnabledRequest/Response）
- Modify: `idl/argus.thrift`（新 service 块 AgentControlService：`POST /agents/set-enabled`）
- Create: `biz/handler/argus/agent_control_service.go`
- Modify: `internal/service/service_agents.go`（转发壳 SetAgentEnabled）
- Create: `internal/service/service_impl_agents_toggle.go`
- Modify: `internal/service/service_impl_agents.go`（listAgents 读覆盖层）
- Modify: `internal/service/service_auth.go`（requiredScope 显式 case）
- Test: `internal/service/service_agents_toggle_test.go`

**Interfaces:**
- Consumes: Task 1 storage API、Task 3 Registration.Unavailable/UnavailableReason
- Produces:
  - `POST /agents/set-enabled`（admin）：`SetAgentEnabledRequest{name, enabled, note?}` → `SetAgentEnabledResponse{name, enabled, unavailableReason?}`
  - `func (s *Service) SetAgentEnabled(ctx context.Context, name string, enabled bool, note string) (*argus.SetAgentEnabledResponse, int)`
  - ListAgents：DTO Enabled=生效值、Override=覆盖行值（缺行省略）、UnavailableReason 透传

- [ ] **Step 1: IDL 修改 + hz 生成**（命令 grep Makefile/scripts/ 的 hz update 形态；生成产物 biz/model + handler 路由，AgentControlService 为新块全量生成——RepoSettings/ShareService 先例）
- [ ] **Step 2: handler**（agent_control_service.go，沿 agent_service.go 模式：ensureSvc → BindAndValidate → service → mw.SuccessRespMsg；错误回包走 respond.go helper）
- [ ] **Step 3: requiredScope 显式 case**：`case method == http.MethodPost && path == "/agents/set-enabled": return "admin"`
- [ ] **Step 4: service 实现**（校验链：scope≠admin→403（方法级二次判定，requiredScope 之上再收一道）；name 空→400；registry 无名→404「插件 %s 未装配」；reg.Unavailable→409 带装配期原因；note 截 255；UpsertPluginOverride 落库，operator=TokenFPFromContext(ctx)，audit logx 日志）
- [ ] **Step 5: ListAgents 联动**（listAgents 读一次 GetPluginOverrides；读库失败降级空表+warn，不 5xx；DTO Enabled=生效值/Override/unavailableReason）
- [ ] **Step 6: service 测试**（非 admin→403；未知名→404；unavailable→409 带原因；admin+可用→200 且 DB 回读一致；ListAgents 覆盖 disabled→DTO.Enabled=false+Override=false；ListAgents 读库失败降级不 5xx）——harness 复用 internal/service 既有测试构造 helper
- [ ] **Step 7: Commit** `feat(agents): AgentControlService 插件开关端点 + ListAgents 联动覆盖层`

---

### Task 5: 前端 /agents Switch

**Files:**
- Modify: `argus-frontend/src/api/client.ts`（AgentManifest 增 override/unavailable_reason 字段 + setAgentEnabled API）
- Modify: `argus-frontend/src/pages/Agents.tsx`（操作列 Switch；EnabledDot 保留为状态列）

**Interfaces:**
- Consumes: Task 4 `POST /agents/set-enabled`（snake_case 回包——前端 client 现用 snake_case 映射，见 listAgents 返回形态）
- Produces: 页面操作列；`setAgentEnabled(payload: { name: string; enabled: boolean; note?: string })`

- [ ] **Step 1: client.ts** 增类型与 API；**Step 2: Agents.tsx** 增 `canWrite = user?.scope === 'admin' || user?.role === 'admin'`（Findings.tsx:53 先例）+ EnabledSwitch 组件（true→false 方向 Popconfirm 二次确认，开启直接切；unavailable/非 admin 置灰 + Tooltip 原因）+ handleToggle（成功 message + `void refresh()` 后端单源全刷，失败 message.error）。
- [ ] **Step 3: 前端构建验证**（`npm run build` 或仓内既有命令）+ 实弹过三态（admin 可操作/unavailable 置灰/非 admin 只读）
- [ ] **Step 4: Commit（argus-frontend 仓）** `feat(agents): /agents 操作列插件开关（admin 门控 + unavailable 置灰）`

---

### Task 6: 全量回归 + 发版 + 部署 43

- [ ] `go build ./... && go vet ./... && go test ./... -count=1` 全绿（-race 关键包）
- [ ] CHANGELOG 生成（仓内自动生成器先例）或手写条目
- [ ] 版本号 bump（v9.4.0）+ tag + 镜像构建
- [ ] 43 部署：迁移 Job 先行（新表 plugin_overrides 由 Job 建）→ swap-deploy.sh 换镜像
- [ ] 实弹验证：admin token 开/关 security 双向 + 非 admin 403 + Pod 重启后状态保持（DB 覆盖行）；/agents 页 Switch 三态视觉验证
