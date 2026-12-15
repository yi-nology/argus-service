# Harness-native V11：执行协议、Harness 契约与委派审查设计

日期：2026-12-06
状态：已批准（2026-12-07；B1–B3 已落地；B2-b 已闭合 2026-12-15，见 §11.1）
上游依赖：yi-nology/goagent-kernel#575、yi-nology/goagent-runtime#79
总纲：yi-nology/argus-service#149

## 1. 背景与目标

Argus 已能通过 `adapter_acpx` 驱动 codex / claude / opencode / kimi / gemini 等
CLI 编码 agent，通过 `adapter_cli` 驱动 OCR，通过 `adapter_remote` 驱动 MCP/A2A。
但这些能力都收敛在 `plugin.AgentPlugin.Invoke(ctx, task) (Result, error)` 这一个
**同步、一次性**调用上：

- 表达不了长任务生命周期、事件流、取消与恢复；
- `Result` 没有执行状态，`Notes` 里的自然语言是唯一完整性信号；
- 部分审查（OCR `status=partial` 已挽救）与完整审查通过无法在结构化层面区分；
- 无法在不改 `plugins.yaml` 的前提下按仓选择执行引擎（Bot Studio 的前置）。

V11 的目标是完成审查引擎解耦，为后续 Bot Studio / Review Workflow / 分布式
Runner 提供稳定地基：

1. **协议层（B1）**：显式执行状态 + 覆盖率 + 完备性门 + 共识语义修正。
2. **契约层（B2）**：`internal/harness` 生命周期契约与 Registry，四类现有适配器
   零行为变更接入。
3. **委派模式（B3）**：单 Harness 完成完整审查，Argus 保留 R5 确定性裁决与
   质量门禁。

## 2. 现状事实（2026-12-06 源码核对）

- `plugin.Result` 只有 `Findings/Verdict/Artifact/Notes` 四个字段
  （`internal/plugin/types_task.go:41`）。
- `dispatch.Outcome` 只有 `Result/Err/SkippedReason/Duration`
  （`internal/dispatch/dispatcher.go:71`），失败/超时/取消都靠 `Err` 字符串。
- 完备性裁判 `JudgeCompleteness` 的 `plugins_missing` 以
  `SkippedReason != "" || Err != nil` 判「未产出」
  （`internal/workflow/requirement/completeness.go:76`）——**部分审查成功
  （Result 非 nil）会通过该项**。
- `bestofn.go` 对复现 ≥2 的发现执行 `BumpSeverity`（low→medium→high）
  （`internal/dispatch/bestofn.go:39`、`:6` 注释）。
- `adapter_cli` 已把 OCR `status=partial` 的有效输出挽救为 `Result` + Notes
  （`internal/plugin/adapter_cli/cli.go:129-145`），但不落状态。
- `acpx.Agent` 已声明 `Capability{Model, Session, MaxTurns, AllowedTools,
  Sandbox}` 与 `RunRequest.OnEvent` 流式回调
  （`third_party/oagentkit-tools/acpx/acpx.go:45`、`run.go:272`）。
- `acpxsandbox.Request` 只有 `Prompt/WorkDir/Timeout/Env`
  （`internal/acpxsandbox/guard.go:58`），未暴露 `SessionID`/`OnEvent`。
- `plugin.Task.SessionID` 已存在（`internal/plugin/types_task.go:20`），但四类
  适配器均未消费——**ACPX 的会话续聊能力 SDK 有、Argus 未接线**。
- `R5.C` 降级门已存在：`CompletenessDemote` 下任一完备性失败会把 APPROVE
  降为 COMMENT（`internal/workflow/requirement/workflow_impl_r5.go:229`）。
- 仓库级旋钮已有成熟四步范式：`reposettings.Settings` 指针字段 + Parse +
  `taskKnobs` + 消费点（`internal/reposettings/reposettings.go`,
  `internal/runner/runner_knobs.go:15`）。
- 任务分流：`requirement_compliance` 走 `Run`（R1→R5）；`code_review` /
  `visual_check` 走 `RunReviewOnly`（R4+R5）
  （`internal/runner/runner_impl_execute.go:198`）。

## 3. 非目标

- 不实现 V12 Bot Studio 实体/UI；本轮只预留 `review.harness` 选择面。
- 不实现 V13 多 Bot DAG 编排、V14 分布式 Runner、V15 评测中心。
- 不修改 R5 真值表（`VerdictScoped` 的规则与阈值不变）。
- 不把「SessionResume」声明成「进程崩溃后可续跑」；只承诺同一外部会话续聊。
- 不新增 Kernel/Runtime 内的审查领域模型（Finding/Evidence/PR/R1–R5 留在 Argus）。
- 不在本轮部署到任何环境。

## 4. 总体架构

```
B1 协议层（plugin / dispatch / completeness / report）
   │  状态 + 覆盖率 + 共识语义
   ▼
B2 契约层（internal/harness）
   │  Manifest/Capabilities/Start/Get/Watch/Cancel/Result
   ▼
B3 委派模式（workflow/requirement + reposettings）
   │  RunDelegated：单 Harness 全量审查 → R5 + 完备性门
   ▼
V12 Bot Studio / V13 Workflow / V14 Runner / V15 Intelligence
```

三批严格按序：B1 的状态词表是 B2 契约的字段，B2 的 `Result` 是 B3 的输出载体。

## 5. B1：执行协议

### 5.1 状态词表（`internal/plugin/execution.go` 新文件）

| 状态 | 含义 | 结果是否可进 R5 | 完备性处理 |
|---|---|---|---|
| `completed` | 声明范围内完整执行 | 是 | 通过 |
| `partial` | 有有效产出，但覆盖不完整 | 是（可见降级） | `execution_partial` 失败 |
| `failed` | 执行失败，无可用结果 | 否 | `plugins_missing` 失败 |
| `timeout` | 超时；有挽救产出则按 `partial` 返回 | 有产出则进 | 对应失败 |
| `cancelled` | 任务/用户取消 | 否 | 对应失败 |
| `unsupported` | 请求能力不被 Harness 支持，显式拒绝 | 否 | 对应失败 |
| `uncertain` | 外部提交结果未知（对账中，V14 启用） | 否 | 对应失败 |

约束：

- 空状态按 `completed` 解释（存量适配器/第三方插件兼容）；四类内建适配器必须
  显式落状态。
- `timeout` 且适配器挽救到有效 findings 时，返回 `Result{Status: partial}` +
  nil error，超时事实写 `Notes`；无挽救产出时返回 typed error。
- `uncertain` 本轮只入词表与判定函数，不产生（留给分布式对账）。

### 5.2 `plugin.Result` 扩展

```go
type Result struct {
    Findings []domain.Finding
    Verdict  string
    Artifact map[string]string
    Notes    string
    // Status 执行完整性（空 = completed，兼容存量）。
    Status ExecutionStatus
    // Coverage 审查覆盖范围（nil = 未知；不因 nil 单独失败）。
    Coverage *Coverage
}

type Coverage struct {
    FilesTotal    int      `json:"files_total"`
    FilesReviewed int      `json:"files_reviewed"`
    FilesSkipped  []string `json:"files_skipped,omitempty"`
    Truncated     bool     `json:"truncated,omitempty"`
}
```

`plugin.ExecutionError`：

```go
type ExecutionError struct {
    Status ExecutionStatus
    Err    error
}
func NewExecutionError(status ExecutionStatus, err error) error
func StatusFromError(err error) ExecutionStatus // typed → context 哨兵 → failed
func (s ExecutionStatus) OrCompleted() ExecutionStatus
func WorstStatus(a, b ExecutionStatus) ExecutionStatus
func IsIncomplete(s ExecutionStatus) bool // != completed
```

适配器改动：

| 适配器 | 改动 |
|---|---|
| `adapter_builtin` | 正常 `completed`；ReAct 降级/单轮回落 `partial`（现有 `DegradationMarker` 同步保留） |
| `adapter_cli` | OCR 部分挽救 → `partial`；超时/取消返回 typed error；正常 `completed` |
| `adapter_acpx` | 正常 `completed`；超时/取消 typed error；解析失败 → `failed` |
| `adapter_remote` | 正常 `completed`；A2A/MCP 部分结果 → `partial`；协议失败 → `failed` |

### 5.3 `dispatch.Outcome` 派生状态

```go
type Outcome struct {
    // ...既有字段
}
func (o Outcome) Status() plugin.ExecutionStatus {
    if o.SkippedReason != "" { return "" } // 未执行，不冒充失败
    if o.Result != nil { return o.Result.Status.OrCompleted() }
    return plugin.StatusFromError(o.Err)
}
```

`executeSelection` 不改控制流；只保证 `Result` 与 `Err` 二选一语义不被采样聚合
破坏（best-of-N 聚合状态见 5.5）。

### 5.4 完备性检查新增

`JudgeCompleteness` 增加两项，沿用 `CompletenessItem`：

| Check | 触发 | 文案 |
|---|---|---|
| `execution_partial` | 任一 outcome 状态 ∈ {partial, uncertain} | `以下插件只完成部分审查：name(partial)` |
| `coverage_gap` | `Coverage != nil` 且 `FilesReviewed < FilesTotal` 或 `Truncated` | `以下插件覆盖不完整：name(8/12 文件)` |

`plugins_missing` 保持「无产出」语义：`SkippedReason`、`Err`、pruned。**不把
partial 混进去**，避免重复失败项。`lock_plugin_missing` 同理。

在 `CompletenessDemote` 策略下，上述任一项失败都会把 APPROVE 降为 COMMENT
（现有 `R5.C` 逻辑，`workflow_impl_r5.go:229`，不改）。

### 5.5 best-of-N 共识语义修正

删除 `BumpSeverity` 调用与函数；复现 ≥2 只做：

- `Finding.Samples = "k/n"`（既有结构化字段，保持）；
- 报告措辞改为「采样复现 k/n（置信度信号，不改变严重度）」；
- 严重度只由模型原始输出 + 证据等级决定，不因采样次数上调。

聚合状态：`n` 次采样中全部 `completed` → `completed`；存在成功结果且有
`partial/timeout/cancelled/failed` → `partial`；全部失败 → 取 `WorstStatus`
（确定性序：`failed > timeout > unsupported > cancelled > uncertain > partial >
completed`，仅用于聚合展示，不参与 R5 严重度）。
`Result.Notes` 继续记录「部分采样失败（k/n）」。

### 5.6 报告展示

- 完备性段直接渲染新增两项（`reportview` 现有 failures 通道）。
- `Coverage != nil` 时渲染一行「覆盖 X/Y 文件（跳过 N）」；nil 不渲染。
- 执行状态不影响 verdict 文案之外的版式；delegated 模式在 B3 增加模式标签。

## 6. B2：Harness 契约（`internal/harness` 新包）

### 6.1 包边界

- 依赖：`internal/plugin`、`internal/domain`、stdlib。**不依赖** storage/service/
  runner/adapter，避免循环。
- `architecture-policy.yaml` 新增模块 `harness`，`requires: [domain, plugin]`。
- `plugin` 不 import `harness`；适配器如需实现流式，用结构化接口（见 6.5），
  不强制依赖 harness 包。

### 6.2 类型

```go
type Manifest struct {
    Name         string
    Version      string
    Vendor       string
    Kind         string // builtin|cli|acpx|remote
    Capabilities Capabilities
}

type Capabilities struct {
    StructuredOutput bool
    Streaming        bool
    Cancellation     bool
    SessionResume    bool
    ToolExecution    bool
    TestExecution    bool
    NativeReview     bool
    MCP              bool
    Skills           bool
    UsageReporting   bool
    ArtifactOutput   bool
    IsolationLevel   string // process|container|vm|none
}

type Request struct {
    ExecutionID string
    AttemptID   string
    Task        plugin.Task
    Prompt      string        // 可选：delegated 模式注入
    SessionID   string        // 可选：仅 SessionResume=true 的 harness 接受
    Timeout     time.Duration
}

type Handle struct {
    ExecutionID       string
    AttemptID         string
    SessionID         string
    ExternalSessionID string
}

type State struct {
    Handle
    Status    plugin.ExecutionStatus
    StartedAt time.Time
    EndedAt   time.Time
    Error     string
}

type Event struct {
    Seq     int64
    Type    string // started|output|tool|finished|failed
    At      time.Time
    Payload []byte
}

type Result struct {
    Status   plugin.ExecutionStatus
    Findings []domain.Finding
    Coverage *plugin.Coverage
    Usage    Usage
    Artifacts map[string]string
    Notes    string
    Error    string
}

type Harness interface {
    Describe(ctx context.Context) (Manifest, error)
    Health(ctx context.Context) (Health, error)
    Start(ctx context.Context, req Request) (Handle, error)
    Get(ctx context.Context, executionID string) (State, error)
    Watch(ctx context.Context, executionID, cursor string) (<-chan Event, error)
    Cancel(ctx context.Context, executionID string) (bool, error)
    Result(ctx context.Context, executionID string) (Result, error)
}
```

`plugin.ExecutionStatus` 是唯一状态词表；harness 不另造。

### 6.3 生命周期

```
Start → running → completed
                 ├ partial
                 ├ failed
                 ├ timeout
                 ├ cancelled
                 └ unsupported
```

- `Start` 幂等键 = `ExecutionID`；重复 `Start` 同 ID 返回既有 Handle（不重复执行）。
- `Cancel` 后状态不可回到 `completed`；取消与完成竞争以 Cancel 先到为准。
- `Watch` 的 `cursor` 是最后消费的 `Seq`（十进制）；从 cursor+1 重放；未知
  cursor 从头。事件有界缓冲（默认 256），溢出丢最旧但保留 `finished/failed`。
- `Result` 在非终态调用等待至终态或 ctx 结束；`uncertain` 不得当成功。
- `SessionResume` 只表示「同一外部会话可继续」（`SessionID` 透传）；崩溃恢复
  一律重新执行，禁止伪造续跑。

### 6.4 `FromPlugin` 兼容包装

```go
func FromPlugin(p plugin.AgentPlugin) Harness
```

- 进程内实现：`Start` 建档 + goroutine 调 `p.Invoke`；`Cancel` 关 ctx；
  `Watch` 推 `started/output/finished` 合成事件；`Result` 收口。
- 能力默认：`StructuredOutput=true`、`Cancellation=true`、`UsageReporting=false`
  （`plugin.Result` 不携带 usage，Wrapper 无从上报——不许冒充）；`Streaming` 仅当
  插件实现可选接口：

```go
type StreamingPlugin interface {
    InvokeStream(ctx context.Context, task plugin.Task, onEvent func(Event)) (plugin.Result, error)
}
```

- `SessionResume=false`（AgentPlugin 无续跑契约）；实现了可选
  `SessionResumer` 的适配器才声明 true。
- 四类现有适配器经 `bootstrap` 包装注册，**零行为变更**；dispatcher 仍走
  `plugin.AgentPlugin`，harness Registry 供 B3/后续 Bot Studio 使用。

### 6.5 ACPX 能力映射

- `Capabilities()` 从 `acpx.Agent.Capabilities()` 派生：
  - `Streaming=true`（`RunRequest.OnEvent` 已支持）；
  - `SessionResume=cap.Session`（仅透传 `SessionID`；不支持时请求非空 SessionID
    返回 `unsupported`，不静默丢弃）；
  - `UsageReporting=true`（仅原生 harness 实现：`acpx.RunResult.Usage` 可映射；
    `FromPlugin` 包装不声明此项）；
  - `ToolExecution=true`、`IsolationLevel=process`（只读沙箱）。
- `acpxsandbox.Request` 增加 `SessionID string` 与 `OnEvent func(acpx.Event)`；
  `Guard.Run` 构造 `RunRequest` 时仅传 agent 声明支持的字段；不支持字段走
  `acpx.UnsupportedFields` 判定，显式拒绝/降级，绝不静默。
- 事件映射：acpx 流式 chunk → `harness.Event{Type:"output"}`；进程启动/退出 →
  `started/finished`。

## 7. B3：委派审查模式

### 7.1 旋钮

`reposettings.Settings` 新增：

```go
// ReviewExecution 执行模式：native|delegated（未设置=native）。
ReviewExecution *string `json:"review_execution,omitempty"`
// ReviewHarness delegated 模式使用的已装配插件名。
ReviewHarness *string `json:"review_harness,omitempty"`
```

- `ReviewExecutionVocab = []string{"native","delegated"}`；`ReviewExecutionOf()`
  非法回落 native（与 Effort 同纪律）。
- `taskKnobs` 增加 `reviewExecution`、`reviewHarness`；`loadTaskKnobs` 读取。
- 消费点：`runWorkflow`（`runner_impl_execute.go:198`）在任务分流前判断；
  delegated 走 `wf.RunDelegated`，native 保持现有 `Run`/`RunReviewOnly`。
- 信任边界：`ReviewHarness` 只能引用 **已装配且启用** 的插件；不存在/停用/
  不可用一律任务失败（fail-closed），不回退 native（静默回退等于偷换执行引擎）。

### 7.2 `RunDelegated` 流程

```
prepareContext（PR/diff/工作副本不变）
  → 解析 review_harness（Registry 查插件）
  → 构造 delegated Task（含 Requirement 文本/AC，若任务有）
  → Dispatcher.Run 单插件（超时/熔断/预算/checkpoint 照旧）
  → 解析输出 envelope（findings/coverage/status/requirement_spec/compliance_report）
  → VerdictScoped（R5 真值表不变）+ JudgeCompleteness（新增两项生效）
  → WorkflowOutput{ExecutionMode:"delegated", Harness:name}
```

- delegated 输出 envelope（harness 必须返回结构化 JSON）：

```json
{
  "status": "completed",
  "coverage": {"files_total": 12, "files_reviewed": 12, "files_skipped": [], "truncated": false},
  "findings": [ ... ],
  "requirement_spec": { ... },
  "compliance_report": { ... },
  "notes": "..."
}
```

- `findings` 复用现有 `findingswire` 解析与 severity 归一化；`requirement_spec`/
  `compliance_report` 复用 `plugin.RequirementSpec`/`plugin.ComplianceReport`。
- envelope 缺 `compliance_report` 且任务有 AC：R5 的 AC 条件按现状（缺失即
  未覆盖）处理，完备性 `ac_uncovered` 失败 → demote 下不能 APPROVE。
- envelope JSON 不可解析：`failed`，不产生「零 findings = 通过」。
- envelope `status` 缺省/未知：按 `failed` 处理（fail-closed），不默认为 completed。

### 7.3 门禁语义

- delegated 模式**强制** `CompletenessDemote`（即使仓库配置 annotate）；理由：
  外部 Harness 的执行完整性不可假定。
- `unsupported`（例如 harness 不支持结构化输出/取消）：任务失败并标注原因。
- 报告增加执行模式标签：「执行引擎：codex（delegated）」，便于 native/delegated
  对照与 V15 评测取样。

## 8. 兼容与迁移

- `plugin.Result` 新字段有零值语义，存量适配器/第三方插件不改也不破坏。
- `plugins.yaml` 格式不变；B3 只引用既有插件名，不新增 endpoint/cmd 信任面。
- 无数据库迁移（`repo_settings` 是既有 JSON 值）。
- 报告 JSON 只增字段，前端不改为本轮前提；`/agents` 能力面后续在 B2 完成后
  增加 capabilities 展示（可选）。
- CHANGELOG 明示两处行为变化：best-of-N 不再升严重度；非 completed 执行在
  demote 策略下不能 APPROVE。

## 9. 测试与验收

### 9.1 单元测试

| 包 | 用例 |
|---|---|
| `plugin` | 七态词表、`StatusFromError`（typed/context/普通错误）、`WorstStatus`、`OrCompleted` |
| `dispatch` | 采样聚合状态（全 completed / 部分失败 / 全失败）、共识不再升严重度、Samples 保留 |
| `workflow/requirement` | `execution_partial`/`coverage_gap` 触发与文案；partial 在 demote 下 APPROVE→COMMENT |
| `harness` | FromPlugin Start/Get/Watch/Cancel/Result；重复 Start 幂等；取消竞争；cursor 重放；不可恢复 Fake Harness 显式 `SessionResume=false` |
| `adapter_acpx` | Capabilities 映射；Session 不支持时非空 SessionID → `unsupported`；OnEvent → Event |
| `adapter_cli` | partial 挽救 → `StatusPartial` + Coverage 可选 |
| `workflow delegated` | Fake Harness completed → R5 正常；partial → 不能 APPROVE；JSON 坏 → failed |

### 9.2 回归

- `eval/golden` 现有 68 条不退化。
- `make test`、`make covergate`、`make arch`、`gofmt`、`go vet` 全绿。
- 现有 `bestofn_test.go` 的「升一级」断言改为「严重度不变 + Samples 保留」。

### 9.3 端到端（本地，不部署）

- 同一 PR fixture：native 与 delegated 各跑一次，报告均进入同一 R5 真值表；
  delegated 报告带执行引擎标签。
- partial Fake Harness 在 demote 下拿到 COMMENT（或 R5.C），绝不 APPROVE。
- 取消一个运行中的 Fake Harness：状态 cancelled，任务收口不留 running。

### 9.4 上游联动

- Kernel#575 / Runtime#79 落地后，B2 契约字段以「可映射」为准做一次对照；
  本轮不替换为上游实现，避免 replace 与未发布版本耦合。

## 10. 风险与开放问题

| 风险 | 缓解 |
|---|---|
| delegated 输出 JSON 不稳定（模型不按 schema） | jsonrepair + 严格校验；坏输出按 failed，不按零 findings 通过 |
| best-of-N 行为变化影响用户预期 | CHANGELOG 明示；报告措辞改为置信度信号 |
| 新增状态字段影响报告/前端 | 只增字段，前端不改；报告模板走现有渲染通道 |
| ACPX 会话续跑被误读为崩溃恢复 | 契约注释 + 测试固定 `SessionResume` 语义；崩溃一律重跑 |
| 委派 Harness 静默降级 | fail-closed；不支持能力 → `unsupported`，不回退 native |
| 新增 `internal/harness` 破坏架构门禁 | 预先登记 architecture-policy，依赖仅 domain/plugin |

开放问题（不阻塞 B1/B2，B3 前确认）：

1. delegated envelope 是否需要 `review_policy_version` 字段（策略版本化留给 V13）。
2. `review.harness` 是单值还是允许 fallback 列表（V13 多 Harness 再定）。
3. 覆盖率口径：按文件数还是按 diff 行数（本轮按文件数，与文档一致）。

## 11. 实施批次

1. **B1-a**：`plugin/execution.go` + Result/Outcome 状态 + 四适配器落状态。
2. **B1-b**：完备性两项 + best-of-N 共识修正 + 报告展示 + 测试。
3. **B2-a**：`internal/harness` 类型/Registry/FromPlugin + 架构策略登记。
4. **B2-b**：ACPX 能力映射 + `acpxsandbox.Request` 扩展 + 测试。
5. **B3-a**：reposettings 旋钮 + taskKnobs + delegated 选择（fail-closed）。
6. **B3-b**：`RunDelegated` + envelope 解析 + R5/完备性接线 + Fake Harness 测试。
7. **验收**：golden/门禁/本地端到端；更新 CHANGELOG 与总纲 Issue 进度。

每批独立提交；B1 完成即可独立验收，不依赖 B2/B3。

## 11.1 落地状态（2026-12-07）

| 批次 | 状态 | 证据 |
|---|---|---|
| B1-a | ✅ | PR #152：`ExecutionStatus`/`Coverage`/`ExecutionError` + 四适配器显式落状态 |
| B1-b | ✅ | PR #153：`execution_partial`/`coverage_gap` + best-of-N 去 `BumpSeverity` + 覆盖范围注记 |
| B2-a | ✅ | PR #154：`internal/harness` 契约/Registry/FromPlugin + architecture-policy 登记 |
| B2-b | ✅ | 非 Provider 路径（2026-12-15）：`acpxsandbox.Request` 增 `SessionID`/`OnEvent` 经 ctx 侧信道落到 `acpx.RunRequest`（guardx `sandbox.Request`/kernel `Job` 是通用协议不掺领域语义）；`adapter_acpx` 实现 `StreamingPlugin`（acpx 事件→harness 事件映射）与 `SessionResumer`（`Capability.Session` 能力映射，非空 SessionID fail-closed 落 `unsupported`）+ 测试 |
| B3-a | ✅ | PR #155：`review_execution`/`review_harness` 旋钮 + fail-closed 守卫 |
| B3-b | ✅ | PR #156：`RunDelegated` + envelope 接线 + ACPX envelope 解析 + usage 记账 |
| 报告标签 | ✅ | PR #158：执行引擎：`name`（delegated） |
| delegated e2e | ✅ | PR #158：`TestScenarioDelegatedReview`（仓级旋钮→RunDelegated→R5→报告标签；单 Harness，无 R1/R2/R3） |
| V12a Bot Studio 后端 | ✅ | PR #161（`feat/reviewbot-registry-v12a`）：`internal/bot` 注册面 + `biz/handler/argus/review_bot_service.go`（创建/更新/绑定/advisory/试跑）+ e2e `test/e2e/reviewbot_http_test.go` |
| 质量治理（证据等级） | ✅ | 提交 `30693d4`：证据等级 E0–E3 在报告 / API / 指标贯通 |

遗留：真实 Claude/OpenCode envelope 实弹（本机无二进制；**Codex 已端到端实弹验证 2026-12-15**——findings/envelope 双模式 PASS，见 test/adaptercompat/live_acpx_test.go）、V12 Bot Studio 余下部分（§3 非目标，另行立项）、V13–V15（路线级，见总纲 #148 与 `docs/design/roadmap.md` 的 Harness-native 路线节）。
