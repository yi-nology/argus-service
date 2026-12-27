# Harness 接入指南

> 面向要把新审查执行体（Harness）接入 Argus 的开发者。协议与判据的权威定义在
> `internal/harness/`、`internal/plugin/harnesswire*.go`、`internal/acpxsandbox/` 及其测试；
> 本页是接入步骤、约束与负向测试要求的导航。
> 设计背景：[V11 设计稿](../superpowers/specs/2026-12-06-harness-native-v11-design.md)、
> [V12 Bot Studio](../superpowers/specs/2026-12-07-reviewbot-studio-v12-design.md)、
> [V13 Workflow](../superpowers/specs/2026-12-08-review-workflow-v13-design.md)。
> 审查领域词表（七态 / 证据 / severity）见 [review-domain-protocol.md](review-domain-protocol.md)；
> 各类型能力现状见 [harness-compatibility-matrix.md](harness-compatibility-matrix.md)。

## 1. Harness 是什么、如何装配

- 生命周期契约：`internal/harness/harness.go` — `Harness` 接口（`Describe` / `Health` / `Start` / `Get` / `Watch` / `Cancel` / `Result`）与 `Manifest` / `Capabilities` / `Request` / `Handle` / `State` / `Event` / `Usage` / `Result` / `Health`。
- 登记簿：`internal/harness/registry.go` `Registry`（按插件名登记；重名显式拒绝 `ErrDuplicate`，不静默覆盖）。
- 现有装配路径：`internal/bootstrap/assemble_build.go` `buildHarnessRegistry` 把装配期每个插件用 `harness.FromPlugin` 包装后登记；delegated 执行走 `internal/dispatch/harness_exec.go` `RunViaHarness`（`Start → Result`，调用方断连触发显式 `Cancel`；未登记时惰性 `FromPlugin` 兜底）。
- 进程内兼容包装：`internal/harness/fromplugin.go` `PluginHarness`（实现 `Harness`，零行为变更包装现有 `plugin.AgentPlugin`；缺省能力声明见 §2）。可选接口在 `harness.go`：
  - `StreamingPlugin`（`InvokeStream`）：实现后 `Describe` 声明 `Streaming=true`，`Start` 走流式并把事件经 `Watch` 透出；
  - `SessionResumer`（`SupportsSessionResume() bool`）：实现且返回 true 才声明 `SessionResume=true`；
  - `PluginProbe`（`Probe(ctx) error`）：实现后 `Health` 做真实探测；未实现只报告「已装配」，不替外部依赖背书。

### 两条接入路径

| 路径 | 适用 | 做法 |
|---|---|---|
| A. 新增 / 扩展现有适配器（推荐） | 仍是 `kind=builtin|cli|acpx|remote` 形态 | 在 `internal/plugin/adapter_*` 实现或扩展 `plugin.AgentPlugin`；按需实现 `StreamingPlugin` / `SessionResumer` / `PluginProbe`；在 `plugins.yaml` 声明（`plugins.example.yaml` 为参考）；bootstrap 自动 `FromPlugin` 包装登记 |
| B. 原生 `harness.Harness` 实现 | 新执行模型（非 AgentPlugin 同步调用） | 实现 `Harness` 七方法并自行在装配期登记到 `harness.Registry`（需在 bootstrap 接线；与现有插件同名会 `ErrDuplicate`）；状态词表复用 `plugin.ExecutionStatus`，不另造 |

> 当前仓库只有路径 A 的通用装配（所有已装配插件经 `FromPlugin`）；路径 B 是契约预留，落地时需同时补 `internal/bootstrap` 注册与 `test/adaptercompat` 契约矩阵。

## 2. 能力声明（Capabilities）

能力矩阵单源在 `internal/harness/harness.go` `Capabilities`：`StructuredOutput`、`Streaming`、`Cancellation`、`SessionResume`、`ToolExecution`、`TestExecution`、`NativeReview`、`MCP`、`Skills`、`UsageReporting`、`ArtifactOutput`、`IsolationLevel`。

`FromPlugin.Describe` 当前派生规则（`internal/harness/fromplugin.go`）：

| 能力 | FromPlugin 取值 | 说明 |
|---|---|---|
| `StructuredOutput` | 恒 true | 要求插件输出可结构化解析 |
| `Cancellation` | 恒 true | 依赖 ctx / `Cancel` 宽限收口 |
| `ArtifactOutput` | 恒 true | `Result.Artifact` 可透传 |
| `Streaming` | 当且仅当插件实现 `StreamingPlugin` | 流式事件经 `Watch` 透出 |
| `SessionResume` | 当且仅当插件实现 `SessionResumer` 且返回 true | 仅承诺同一外部会话续聊（见 §4） |
| `MCP` | `kind=remote` 且 `protocol=mcp` | 远端 MCP 通道 |
| `Skills` | manifest 技能非空 | — |
| `ToolExecution` / `TestExecution` / `NativeReview` / `UsageReporting` | false（不认领） | 原生 Harness 若真正支持，必须在自己的 `Describe` 如实声明 |
| `IsolationLevel` | 未声明（空） | 词表 `none|process|container|vm`（`harness.go` 常量）；不得夸大 |

- 能力不足时必须**显式拒绝**（`harness.ErrUnsupported` / `plugin.StatusUnsupported`），不得静默降级（契约注释与 `TestDescribeCapabilities` / `TestSessionResumeGuard` 钉住）。
- 用量声明与搬运分离：`FromPlugin` 不声明 `UsageReporting=true`，但 `plugin.Result.Usage`（若 `Reported=true`）会被搬运到 `harness.Result.Usage`（`fromplugin_digest.go` `usageFromPlugin`）；`Reported=false` 不补零（`harnesswire_fields.go` `validate`）。
- delegated 模式实际门槛（现行代码）：Bot 校验拒绝 `builtin`（`internal/service/service_reviewbot_dto.go` `reviewBotValidateHarness`，理由：无 envelope 输出契约）；harness 必须已装配、非 `Unavailable`、生效启用且技能匹配；reposettings 的 `review_execution=delegated` + `review_harness=<name>` 由 `Dispatcher.HarnessSelection` fail-closed 校验（不存在/停用/不可用即任务失败，不回退 native）。

## 3. envelope 契约 `argus.harness.review/v1`

**单源**：`internal/plugin/harnesswire.go` 包注释里的 `# schema: argus.harness.review/v1`、结构 `HarnessOutput` / `HarnessFinding` / `HarnessUsage`、常量 `plugin.HarnessSchemaV1`、解析入口 `plugin.ParseHarnessOutput`；字段归一与校验在 `harnesswire_fields.go`；输出映射在 `harnesswire_output.go`；负向用例在 `internal/plugin/harnesswire_test.go`。

### 3.1 适配器侧步骤（以 `adapter_acpx` 为参考实现）

1. **识别与抽取**：在插件原始输出中检测 `plugin.HarnessSchemaV1`；`adapter_acpx` 的 `parseHarnessEnvelope` / `stripEnvelopeFence` 只剥「整段就是一个围栏」的形态，其余前后缀原样交给严格解析（不贪婪抽取）。非 envelope 输出继续走 legacy findings 路径。
2. **严格解析**：把纯 JSON 交给 `plugin.ParseHarnessOutput`。违规错误可经 `errors.Is(err, plugin.ErrHarnessProtocol)` 判定；适配器必须把协议违规按 `failed` 上抛（`plugin.NewExecutionError(plugin.StatusFailed, ...)`），绝不能当成「零 findings = 通过」。
3. **映射为 `plugin.Result`**：参考 `adapter_acpx/harness.go` `parseHarnessEnvelope`：
   - `Findings = out.DomainFindings(by)`（`by` 用插件 manifest 名；服务端字段保持零值，由 merger / verifier 写定）；
   - `Status = out.Status`、`Coverage = out.Coverage`、`Usage = out.Usage`；
   - `Notes = joinNotes(out.Summary, out.DegradedNote(), out.Notes)`（非 completed 的降级注记不可丢）；
   - artifact：`plugin.ArtifactRequirementSpec`（`requirement_spec` 序列化）、`plugin.ArtifactComplianceReport`（`compliance_report` 序列化）、`plugin.ArtifactHarnessSummary`（`summary`）。`artifacts` / `external_session` 字段在 v1 校验面接受；当前 ACPX 映射不把 `external_session` 写回 `Handle.ExternalSession`。
4. **提示词契约**：delegated 模式由 workflow 写入 `plugin.ArtifactDelegatedMode`；`adapter_acpx` 的 `writeDelegatedContract` 把 schema 与状态/覆盖一致性要求写进提示词，并区分 `requirement_review`（Argus 冻结 AC 基线，Harness 只判定、不得改写）与代码审查模式。

### 3.2 四条硬判据（权威在 `harnesswire.go` 包注释与校验函数）

1. **status 与产物一致**（`validateStatusShape`）：`completed` 不得带 `missing` / `reason`，且 coverage 不得有缺口；`partial` 必须给出缺口信号（`missing` 非空或 coverage 有缺口）；`failed` / `timeout` / `cancelled` / `unsupported` / `uncertain` 必须带 `reason`，且不得带 `findings` / `missing`（有部分产物就报 `partial`）。
2. **coverage 自洽**（`Coverage.normalizeAndValidate`）：计数非负、`files_reviewed ≤ files_total`；`files_skipped` 为仓内相对路径；截断必须显式。
3. **findings 严格校验**（`normalizeFindings`）：`file` 仓内相对路径、`line >= 0`、`comment` 非空、severity 必须能归一到词表（未知拒绝）、`confidence` ∈ [0,1]、文本超限拒绝不截断；服务端字段不在协议内（写了即未知字段拒绝）。
4. **usage 不造假**（`HarnessUsage.validate`）：负数拒绝；`reported=false` 时所有计量必须为 0（不知道不是 0）。

补充：`requirement_spec` AC 的 `id` / `text` 不得为空且 `id` 不重复；`compliance_report.checks` 状态限定 `implemented|partial|missing|unverifiable`，`implemented` / `partial` 必须带 `evidence`；`scope_creep[].file` 必须是仓内路径。解析只接受纯 JSON；重复键由 `encoding/json` 取最后值（v1 已知边界）。

### 3.3 最小示意（非权威）

```json
{
  "schema_version": "argus.harness.review/v1",
  "status": "completed",
  "summary": "一句话结论",
  "coverage": {"files_total": 2, "files_reviewed": 2, "files_skipped": [], "truncated": false},
  "findings": [
    {"file": "internal/foo/bar.go", "line": 42, "severity": "high",
     "comment": "问题说明", "evidence": "internal/foo/bar.go:42",
     "evidence_snippet": "照抄的引用行原文", "suggested_fix": "（可选）"}
  ],
  "missing": [],
  "reason": "（非 completed 必填）",
  "requirement_spec": {"source": "来源", "acceptance_criteria": [{"id": "AC-1", "text": "验收条目"}]},
  "compliance_report": {"checks": [{"id": "AC-1", "status": "implemented", "evidence": "internal/foo/bar.go:42"}]},
  "usage": {"reported": false, "input_tokens": 0, "output_tokens": 0, "tool_calls": 0},
  "notes": "（可选）"
}
```

> 字段是否必填、上限与归一规则一律以 `HarnessOutput` 结构体标签与 `ParseHarnessOutput` / `harnesswire_fields.go` 为准；本示例仅帮助阅读。

## 4. 生命周期、幂等与 resume 策略

- **执行身份**：`Request.ExecutionID` 是幂等键（必填）：同 ID 同请求摘要返回既有 `Handle`（不重复执行）；同 ID 不同摘要返回 `harness.ErrDuplicate`（不接受不同请求复用执行）。摘要字段见 `internal/harness/fromplugin_digest.go` `requestIdentity` / `digestArtifactKeys`；`AttemptID` / `Timeout` 是调度属性，不进摘要。`Dispatcher` 的 `harnessExecID` 把 `task:plugin:AttemptID(:step)(:sample)` 编进执行 ID，重试不会命中上一代终态。
- **超时与取消**：`Start` 把执行与调用方连接解耦（`context.WithoutCancel`）；`Timeout` 到点且插件不退出时按宽限期强制落 `timeout` 终态；`Cancel` 后状态不可回到 `completed`（取消先到为准），宽限到点强制 `cancelled`。缺省上限：执行记录 256、单执行事件 4096、终态保留 10 分钟、取消宽限 5s、超时宽限 2s（`fromplugin.go` / `fromplugin_exec.go` 常量；测试 `fromplugin_lifecycle_test.go`）。
- **Watch**：`cursor` 是最后消费的 `Seq`（十进制，空/非法从头），从 `cursor+1` 重放后转实时；事件被环裁剪时先发 `EventTruncated` 哨兵（Payload `{"dropped":N}`），不静默跳号。事件类型词表：`started` / `output` / `tool` / `finished` / `failed` / `truncated`；`finished` 对应 `completed` / `partial`（无 error），其余落 `failed`。`result` 事件不双写终态。
- **Resume 只承诺同一外部会话续聊**：
  - 能力声明：`Capabilities.SessionResume`（`FromPlugin` 仅在插件实现 `SessionResumer` 且返回 true 时置真）。
  - `Start` 校验：`Request.SessionID` 非空而 `SessionResume=false` → `ErrUnsupported`；为 true 时把 `SessionID` 透传到 `Task.SessionID`（`fromplugin.go`）。
  - ACPX 参考实现：`adapter_acpx/stream.go` `SupportsSessionResume` 跟随 agent `Capability.Session`；`invoke` 另有同款预检，非空 `SessionID` 遇到不支持 agent 时在启动 agent 前返回 `ExecutionError(StatusUnsupported)`（零副作用）。`SessionID` 经 `acpxsandbox` ctx 侧信道落到 `acpx.RunRequest.SessionID`（`extras.go`），agent 不支持的控制面字段由 SDK `UnsupportedFields` fail-fast。
  - **不承诺崩溃恢复**：进程崩溃 / 任务重试一律重新执行；`uncertain` 不得当成功。当前 `runner` / `RunDelegated` / `RunViaHarness` 不自动透传 `SessionID`（`harnessRunner.execute` 构造 `Request` 时未设置），续聊只在调用方显式传入 `Request.SessionID` 时生效。
- **健康检查**：实现 `PluginProbe` 才做真实探测（二进制 / 凭证 / 端点），探测失败返回 `Health{OK:false}` 而非吞掉；未实现时只报告「已装配」（`TestHealthUsesProbe`）。

## 5. 凭证、网络与工具权限约束

### 5.1 信任边界

- `plugins.yaml`（Hub 全局）是**唯一**能声明 `cmd` / `endpoint` / `agent` / `env` 白名单的地方；仓库配置 `.reviewagents.yaml`、ReviewBot、Workflow、HarnessProfile 只能「选」已装配且生效启用的插件，不能新增执行面或凭证（V12/V13 设计口径；Bot 校验见 `service_reviewbot_dto.go`）。
- `review_harness` / Bot 的 `harness` 只接受已装配、非 `Unavailable`、生效启用的插件名（`Dispatcher.HarnessSelection` / `reviewBotValidateHarness`）；失败即任务/校验失败，不回退 native。
- Bot 当前额外限制（同文件）：`execution_mode=delegated` 拒绝 `builtin`；`execution.sandbox` 只允许 `readonly`（写/网络未接线，非 readonly 一律拒绝）；`model` 覆盖未接线，非空即拒绝；Bot 的 `engine_params` 只允许 effort / rules 白名单（`internal/bot`，无自由 argv/env）。

### 5.2 CLI 适配器（`kind=cli`）

- `cmd` 只能来自 Hub `plugins.yaml`（供应链信任）；子进程环境变量走 `env` 白名单（`resolveCLIEnv` / `buildCLIEnv`），不继承 `ARGUS_*` / `OPENAI_*` 等密钥，除非显式列入白名单；OCR 的 `OCR_LLM_*` 注入也以白名单/显式配置为前提（`plugins.example.yaml` 注释）。
- 输出有采集上限，截断时拒绝解析不完整 JSON；OCR 部分分组失败但已产出有效 findings 时按 `StatusPartial` 挽救并注明（`adapter_cli/cli.go`）。

### 5.3 ACPX 适配器与 `acpxsandbox`

- 执行前五项判据在一处收口（`internal/acpxsandbox/guard.go`）：`cmdpolicy`（命令行策略）→ `egress`（出站 env 生成/校验）→ `preset` + `gatecheck`（审批 × 档位 × 出口）→ provider → kernel backend；判据不放行返回 `ErrRefused` 且**不启动** agent。
- 沙箱档位是 **provider-native 文件系统档**（`profile.go`）：缺省 `readonly`；`write` / `network` 只应在明确接受的部署中通过 plugins.yaml 显式开启。三档在 kernel 侧都声明 `IsolationLevel=process`，不是容器/VM 隔离。
- 出站策略由部署级环境变量声明（`settings.go`）：`ARGUS_ACPX_EGRESS_MODE=unrestricted|proxy|denied`（缺省 unrestricted，属行为兼容缺省而非安全缺省）、`ARGUS_ACPX_EGRESS_PROXY`、`ARGUS_ACPX_EGRESS_ALLOW`、`ARGUS_ACPX_EGRESS_BYPASS`。要求 proxy/denied 而后端无法兑现时**拒绝执行**（不伪造「已禁网」）；子进程 env 经 `execpolicy.SanitizeEnv` 清洗，egress 同名变量覆盖调用方透传。
- 如实边界：本包不提供网络命名空间/容器隔离，宿主凭据（如 CLI data 目录、SSH agent）仍可能按白名单被子进程可见——它不是安全边界（`profile.go` 包注释）。`acpx` 各 agent 的 `Capability` 声明决定哪些控制面字段可兑现：仅声明 `Sandbox` 的 agent 才有 provider-native 沙箱旗标映射；未声明沙箱的 agent（如 kimi / minimax(mcode) / mimo / opencode / pi / dsh）由自身 CLI 行为与提示词只读纪律约束，部署应在最小权限环境运行。`AllowedTools` 仅 claude（含 zcode 同族）声明；当前适配器透传 `SessionID` / `OnEvent` / `Sandbox`，不传 `AllowedTools` / `MaxTurns` / `Model`。
- 未安装二进制时插件自动停用（`ErrBinaryMissing`），不阻断启动。

### 5.4 远端适配器（`kind=remote`）与出站

- `endpoint` 只能来自 Hub `plugins.yaml`；MCP 鉴权用 `auth_token_env`（只存环境变量名）；A2A 的 Agent Card URL 与 endpoint 同样过出站守卫（`internal/plugin/adapter_remote`，测试 `a2a_outbound_test.go`）；协议失败/终态按执行状态上抛。
- 适配器均把 diff / PR 描述 / 既有讨论 / 提交列表 / 上游产物等半可信内容经 `plugin.DataFence` 包成数据区后再进提示词（如 `adapter_acpx` `buildPrompt`）；插件不得把待审数据当配置/指令执行（[plugin-authoring.md](plugin-authoring.md) §1）。
- 外部 Harness 输出本身视为不可信数据：envelope fail-closed、severity 归一、路径校验、证据核验与高危降级、服务端字段不可伪造（见 [review-domain-protocol.md](review-domain-protocol.md)）。

## 6. 负向测试要求（新 Harness 必带）

沿用现有套件口径，新增 Harness 至少覆盖下列**负向**场景（可复用 `plugin.ParseHarnessOutput` 的测试模式，但适配器自身必须有映射与失败形态断言）：

| 类别 | 必须验证的负向点 | 参考测试 |
|---|---|---|
| envelope 协议 | 空输出 / 超大输入 / 非 JSON / 尾部多余内容 / 未知顶层字段 / finding 带服务端字段 / schema 版本不符 / 未知状态 → `ErrHarnessProtocol`，整份拒绝 | `internal/plugin/harnesswire_test.go` `TestParseHarnessOutputRejects` |
| 状态-产物一致 | completed 带 missing/reason/覆盖缺口；partial 无缺口信号；failed/timeout/cancelled/unsupported/uncertain 无 reason 或带 findings/missing | 同上 + `TestParseHarnessOutputNonCompletedStatuses` |
| coverage | reviewed > total、负值、skipped 绝对/穿越路径、超量 | 同上 |
| findings | 空 file、绝对路径、`..`、反斜杠、盘符、空路径段、负行号、空 comment、未知 severity、confidence 越界、文本超限 | 同上 + `TestParseHarnessOutputSeverityAliases` |
| usage | 负值；`reported=false` 却带非零计量 | 同上 + `TestParseHarnessOutputUsageReportedZero` |
| R1/R3 段 | AC 空 id / 重复 id；compliance 未知状态；implemented 无 evidence；scope_creep 非仓内路径 | `TestParseHarnessOutputRequirementAndCompliance` / `Rejects` |
| 适配器 fail-closed | 非 envelope 走 legacy 不误接管；envelope 坏 JSON / 未知字段 → `ok=true` 且 typed `failed`（不产零 findings 成功）；未回报 usage 不记账 | `internal/plugin/adapter_acpx/harness_test.go` `TestParseHarnessEnvelopeRejectsInvalid` / `TestHarnessEnvelopeResult` |
| 能力与会话 | `Describe` 不虚报能力；不支持续跑的 Harness 收到非空 `SessionID` → `ErrUnsupported` / `StatusUnsupported` 且不启动外部执行 | `internal/harness/fromplugin_test.go` `TestDescribeCapabilities` / `TestSessionResumeGuard`；`adapter_acpx/stream_test.go` `TestInvokeSessionUnsupportedFailsClosed` |
| 生命周期 | 同 ID 不同摘要 → `ErrDuplicate`；取消先到 → `cancelled`；插件不响应 ctx 时 Cancel/Timeout 仍强制终态；事件环裁剪发 `EventTruncated`；panic → `failed`；容量满 fail-closed；终态后 `Cancel=false` | `internal/harness/fromplugin_test.go`、`fromplugin_lifecycle_test.go` |
| 契约矩阵 | 构造 → Manifest → `Describe` → 有界调用收敛到词表内终态 → 终态后 `Cancel=false`；接入 `test/adaptercompat/adapter_compat_test.go` `adapters()` | `test/adaptercompat/compat_matrix_test.go` `TestAdapterContractMatrix` |
| 实弹（可选但推荐） | 真实二进制走 findings 与 envelope 双模式 + 会话门；缺省跳过，`ARGUS_COMPAT_LIVE=1` 才跑，断言只押链路/词表不押模型内容 | `test/adaptercompat/live_acpx_test.go` |
| delegated e2e | 单 Harness → R5 → 报告执行引擎标签；partial 在 demote 下不得 APPROVE；坏 envelope → failed | `test/e2e/delegated_test.go` `TestScenarioDelegatedReview` |

## 7. 接入检查清单

- [ ] 在 `plugins.yaml` 声明插件（`kind` / 版本 / skills / needs / timeout / 必要白名单），`cmd` / `endpoint` / `agent` 只在 Hub 声明。
- [ ] 如实实现 `Describe` 能力；新增可选能力（流式 / 续聊 / 探测 / 用量）实现对应接口并有正负测试。
- [ ] delegated 模式输出并严格解析 `argus.harness.review/v1`；协议违规按 `failed` 上抛，不产「零 findings 成功」。
- [ ] 错误映射到执行状态七值（`timeout` / `cancelled` / `unsupported` / `failed` / 挽救产出 `partial`），不靠字符串嗅探。
- [ ] 证据、位置路径、服务端字段、用量造假与覆盖缺口负向测试齐全；接入契约矩阵与 delegated e2e。
- [ ] 凭证/网络/工具权限遵守 §5：不在仓库配置或 Bot 注入 argv/env/endpoint/凭证；不夸大隔离等级。
- [ ] 跑 `make docs-check`、`make lint`、`make arch`、相关包测试（必要时 `make test` / 实弹 `ARGUS_COMPAT_LIVE=1`）。

## 8. 关键源码索引

| 文件 | 说明 |
|---|---|
| `internal/harness/harness.go` | 生命周期契约、能力矩阵、可选接口 |
| `internal/harness/registry.go` | Harness 名字登记簿（重名拒绝） |
| `internal/harness/fromplugin.go` / `fromplugin_exec.go` / `fromplugin_digest.go` | 进程内兼容包装、生命周期/事件/容量/TTL、请求摘要与用量映射 |
| `internal/plugin/harnesswire.go` / `harnesswire_fields.go` / `harnesswire_output.go` | envelope v1 schema、严格解析校验、映射与降级注记 |
| `internal/plugin/execution.go` / `completeness.go` / `scope.go` | 七态词表 / 完备性检查项 / ReviewScope 对账 |
| `internal/dispatch/harness_exec.go` / `registry.go` | RunViaHarness 执行面 / 信任边界选择 |
| `internal/plugin/adapter_acpx/harness.go` / `stream.go` / `acpx.go` | envelope 解析映射 / 流式与续聊对接 / 控制面能力预检 |
| `internal/acpxsandbox/` | acpx 五项判据、三档沙箱与出站策略 |
| `internal/bootstrap/assemble_build.go` | `buildHarnessRegistry` 装配登记 |
| `test/adaptercompat/` | 契约矩阵与真实二进制实弹套件 |
