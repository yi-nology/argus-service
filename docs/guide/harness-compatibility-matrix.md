# Harness 版本兼容矩阵

> 基准：`main@7cb4baf2`（最新发布 `v10.3.3`，2026-12-25）。
> 口径：`✅` = 代码/契约已接线且有测试背书；`❌` = 未声明 / 未接线；`—` = 不适用或无数据。
> 能力与协议单源在 `internal/harness/`、`internal/plugin/harnesswire*.go`、`internal/plugin/adapter_acpx/`、
> `third_party/oagentkit-tools/acpx/`（分叉 SDK）；版本边界取自 `CHANGELOG.md`。
> 能力口径与接入约束见 [harness-integration.md](harness-integration.md)；领域词表见
> [review-domain-protocol.md](review-domain-protocol.md)。

## 1. Argus 版本 × 协议 / 契约能力

| 能力 / 契约 | 起始 Argus 版本 | 现状（v10.3.3） | 单源（代码 / 测试） |
|---|---|---|---|
| Harness 生命周期契约 + `Registry` + `FromPlugin`（V11 B2-a） | v10.1.0 | 现行 | `internal/harness/harness.go`、`registry.go`、`fromplugin*.go` |
| envelope 协议 `argus.harness.review/v1`（严格解析 / 映射） | v10.1.0 | 现行（v1） | `internal/plugin/harnesswire*.go`、`harnesswire_test.go` |
| 执行状态七值 + `Coverage` + 完备性 `execution_partial` / `coverage_gap`（V11 B1） | v10.1.0 | 现行 | `internal/plugin/execution.go`、`completeness.go` |
| `ReviewScope` 对账 / `coverage_scope`（V13.1） | v10.1.0 | 现行；delegated 强制 `RequireCoverage=true` | `internal/plugin/scope.go`、`workflow_delegated.go` |
| delegated 模式 `review_execution` / `review_harness` + `RunDelegated` + `RunViaHarness`（V11 B3） | v10.1.0 | 现行；未装配/停用/不可用 fail-closed | `internal/reposettings/`、`internal/workflow/requirement/workflow_delegated.go`、`internal/dispatch/harness_exec.go` |
| Bot / Workflow 引用已装配 Harness（V12 / V13） | v10.1.0 | 现行；Bot delegated 拒绝 builtin | `internal/service/service_reviewbot_dto.go`、`internal/workflow/` |
| `StreamingPlugin` 契约 + `FromPlugin` 声明面 | v10.1.0 | 现行（接口可用；适配器接线见下） | `internal/harness/harness.go`、`fromplugin.go` |
| `SessionResumer` 契约 + 非空 `SessionID` fail-closed | 契约 v10.1.0；ACPX 映射 v10.3.0 | 现行（仅声明续聊的 agent 接受 `SessionID`） | `internal/harness/fromplugin.go`、`adapter_acpx/stream.go` |
| ACPX 流式事件映射（`InvokeStream`）+ `SessionID`/`OnEvent` 透传（V11 B2-b） | v10.3.0 | 现行 | `internal/plugin/adapter_acpx/stream.go`、`internal/acpxsandbox/extras.go` |
| envelope `usage` 解析 / 记账 | v10.1.0 | 现行（`reported=true` 才记账，`false` 不补零） | `internal/plugin/harnesswire_fields.go`、`adapter_acpx/harness.go` |
| ACPX legacy findings 路径用量记账 / 预算扣减（#323） | v10.3.3 | 现行 | `internal/plugin/adapter_acpx/acpx.go`（`legacyUsage`） |
| 生命周期加固：TTL / 容量 / 事件环 / 取消与超时强制终态（V13.1） | v10.1.0 | 现行 | `internal/harness/fromplugin_exec.go`、`fromplugin_lifecycle_test.go` |
| 取消与 finish 竞争修复（#320） | v10.3.3 | 现行 | 同上（`TestCancelConcurrentWithFinishNoPanicOrRace`） |
| delegated 画像 / 重试 / 合规证据范围修复（#289 / #291 / #292 / #293） | v10.3.2 | 现行 | `internal/workflow/requirement/workflow_delegated.go` 等 |
| 真实 Codex 二进制实弹套件（findings / envelope / 会话门；Codex 0.174） | v10.3.0 | 现行；`ARGUS_COMPAT_LIVE=1` 显式开启 | `test/adaptercompat/live_acpx_test.go` |

### 版本流水（只列与 Harness 相关的变化）

- **≤ v10.0.1**：无 `internal/harness` 契约、无 envelope 协议、无 delegated 模式（只有 `AgentPlugin.Invoke` 同步调用与 legacy findings）。
- **v10.1.0（2026-12-16）**：V11 全批次（B1 七态/完备性、B2 契约/Registry/FromPlugin、B3 delegated）落地；V13.1 `ReviewScope` 对账与生命周期接管主链；V12 Bot Studio / V13 Workflow 可引用 Harness。
- **v10.2.0（2026-12-17）**：Harness 协议/能力面无变更；ACPX / remote / CLI 提示词上下文补齐（既有讨论、提交列表，#216）。
- **v10.3.0（2026-12-17）**：V11 B2-b 闭合——ACPX `StreamingPlugin` / `SessionResumer` 接线、`acpxsandbox` 的 `SessionID` / `OnEvent` 透传、真实 Codex 实弹套件。
- **v10.3.1（2026-12-18）**：Harness 协议无变更；分片补审覆盖判定（#239）影响 `diff_truncated` 完备性口径。
- **v10.3.2（2026-12-25）**：delegated / Harness 缺陷修复（#289 丢画像与 EngineParams、#291 共识聚合、#292 重试 artifact/checkpoint、#293 合规证据范围核对）；compat-acpx 移出默认实弹矩阵（实弹仍需 `ARGUS_COMPAT_LIVE=1`）。
- **v10.3.3（2026-12-25，当前）**：`harness` 取消/finish 竞争（#320）、ACPX legacy 用量记账（#323）、多引用证据对账（#324）等修复。

## 2. Harness 类型 × 支持能力（v10.3.3 声明面）

> 列含义：**Streaming** = `Capabilities.Streaming`（`FromPlugin` 检测 `StreamingPlugin`）；
> **Resume** = `Capabilities.SessionResume`；**Usage** = `Capabilities.UsageReporting` 声明 / 运行期 `Result.Usage` 搬运；
> **Tool call** = `Capabilities.ToolExecution` 声明 / 工具事件 / 工具权限控制面；**envelope** = 能否产出 `argus.harness.review/v1`。

| Harness 类型 | 装配形态 | 起始 Argus 版本 | Streaming | Resume | Usage（声明 / 运行期） | Tool call（声明 / 事件 / 权限） | envelope v1 | 说明 |
|---|---|---|---|---|---|---|---|---|
| `builtin`（correctness / security / requirement-compliance 等） | `FromPlugin` | v10.1.0（harness/delegated） | ❌ | ❌ | ❌ / 无（`Result` 无 usage） | ❌ / 无 / 无 | ❌ | 走 `FindingsWire` legacy；Bot delegated 明确拒绝 builtin |
| `cli`（OCR 1.14.8） | `FromPlugin` | v10.1.0 | ❌ | ❌ | ❌ / 无（token 只记入任务预算） | ❌ / 无 / `env` 白名单 + Hub `cmd` | ❌ | OCR 部分失败按 `partial` 挽救；返回 `Coverage=nil`，不宜作 delegated `review_harness` |
| `acpx`（任意注册 agent） | `FromPlugin` + `adapter_acpx` | v10.1.0（envelope/delegated）；v10.3.0（streaming/session 接线） | ✅（v10.3.0 起） | 跟随 agent `Capability.Session` | ❌ 声明 / envelope + 已解析 CLI 用量（legacy 记账 v10.3.3） | ❌ 声明（`ToolExecution=false`）/ 见 §3 / 见 §3 | ✅ | 当前**唯一** envelope 生产者；沙箱/工具权限由 `acpxsandbox` 与 agent `Capability` 约束 |
| `remote`（MCP） | `FromPlugin`（`MCP=true`） | v10.1.0 | ❌ | ❌ | ❌ / 无 | ❌ / 无 / endpoint 仅 Hub + 出站守卫 | ❌ | legacy `FindingsWire` |
| `remote`（A2A） | `FromPlugin`（`MCP=false`） | v10.1.0 | ❌ | ❌ | ❌ / 无 | ❌ / 无 / 同上（含 Agent Card URL 校验） | ❌ | legacy `FindingsWire` |
| 原生 `harness.Harness`（预留） | 直接实现契约并登记 | 契约 v10.1.0；当前无实现 | 自定义（如实声明） | 自定义 | 自定义 | 自定义 | 自定义 | 需补 bootstrap 登记与契约矩阵；状态词表复用 `plugin.ExecutionStatus` |

## 3. acpx agent 子矩阵（v10.3.3）

`acpx.NewRegistry` 缺省注册 11 家（`third_party/oagentkit-tools/acpx/registry.go`）；`plugins.yaml` 的 `kind: acpx` + `agent: <名>` 选择其一。所有 acpx 条目：envelope/delegated 自 v10.1.0 起可用；流式/会话接线自 v10.3.0 起可用。

| agent（注册名） | CLI 二进制 | acpx `Capability`（Model/Session/MaxTurns/AllowedTools/Sandbox） | Resume | 正常输出流事件（OnEvent） | 用量（RunResult.Usage） | 工具权限 | 实弹验证 |
|---|---|---|---|---|---|---|---|
| `claude` | claude | M + Session + MaxTurns + AllowedTools + Sandbox | ✅ | text / thinking / tool_call / result | ✅ input/output/cost | AllowedTools ✅；Sandbox ✅（readonly 映射 provider-native 档） | ❌ 本机无二进制 |
| `zcode` | zcode | 同 claude（同族适配器） | ✅ | 同 claude | ✅ input/output/cost | 同 claude | ❌ 本机无二进制 |
| `codex` | codex | M + Sandbox | ❌ | text（无 tool_call 事件） | ✅ prompt/completion | AllowedTools ❌；Sandbox ✅ | ✅ Codex 0.174（findings / envelope completed / 会话门 PASS） |
| `opencode` | opencode | M + Session | ✅ | —（非事件流；单 JSON 信封） | 通用信封 `tokens`（若 CLI 输出） | ❌ / ❌ | ❌ 本机无二进制 |
| `kimi` | kimi | M + Session | ✅ | text | ❌（未解析） | ❌ / ❌ | ❌ |
| `minimax`（内部适配器名 `mcode`） | mcode | M + Session + MaxTurns | ✅ | —（单 JSON 信封；仅错误事件） | ✅ input/output（cacheRead 未映射） | ❌ / ❌ | ❌ |
| `mimo` | mimo | M + Session | ✅ | text / result | ✅ input/output/cost | ❌ / ❌ | ❌ |
| `pi` | pi | M + Session | ✅ | text | ✅ input/output/cost | ❌ / ❌ | ❌ |
| `gemini` | gemini | M + Sandbox | ❌ | —（单 JSON 信封；仅错误事件） | ✅ prompt/candidates | AllowedTools ❌；Sandbox ✅（`--approval-mode`） | ❌ |
| `qwen` | qwen（gemini-cli fork） | M + Sandbox | ❌ | —（单 JSON 信封；仅错误事件） | ✅ prompt/candidates | AllowedTools ❌；Sandbox ✅ | ❌ |
| `dsh` | dsh | 无（GenericAgent：模板无占位符） | ❌ | —（纯文本 stdout） | ❌ | ❌ / ❌ | ❌ |

**读法与边界**

- `Streaming` 声明是适配器级（`adapter_acpx` 恒实现 `StreamingPlugin`），实际能流出多少事件取决于该 agent 的 CLI 协议：单 JSON 输出型 agent 只有终态文本，事件面接近空。
- `UsageReporting` 声明在 `FromPlugin` 下恒为 false（不认领）；运行期用量来自 envelope `usage` 或 CLI 自报 token（`HarnessUsage`），`Reported=false` 不补零、不假装为 0。
- `Tool call`：`Harness.Capabilities.ToolExecution` 目前所有 `FromPlugin` 包装都未声明；acpx agent 的自主工具调用由 agent 自身 CLI 决定。仅声明 `Sandbox` 的 agent（claude/zcode/codex/gemini/qwen）有 provider-native 文件系统档映射；未声明 `Sandbox` 的 agent（opencode/kimi/minimax/mimo/pi/dsh）没有参数级沙箱硬边界，需部署在最小权限环境并用只读提示词纪律约束。`acpxsandbox` 只声明 `IsolationProcess`，不提供容器/VM 或网络命名空间隔离。
- `Resume` 仅表示「同一外部会话续聊」：`SessionResume=true` 且调用方显式传入 `Request.SessionID` 时透传；非空 `SessionID` 遇到不支持 agent 会以 `unsupported` 显式拒绝（零副作用）。崩溃恢复/任务重试一律重新执行（当前 delegated 链路不自动透传 `SessionID`）。
- 实弹验证为真机外部条件结果（Codex 0.174 已过；claude / opencode 等本机无二进制待补），链路正确性由 `test/adaptercompat/` 契约矩阵与 `live_acpx_test.go` 分层断言；模型产出有方差，不押内容。

## 4. 如何维护本矩阵

- 新增/修改 Harness 类型、agent 适配器或能力声明时，同 PR 更新本表；`describe` 取值以 `FromPlugin.Describe` 与各 agent `Capabilities()` 代码为准，实弹状态以 `docs/design/roadmap.md` 与对应测试为准。
- 新增 Argus release 时，只在「起始 Argus 版本」或「版本流水」里记真实落地的版本（以 `CHANGELOG.md` 的分段为准）；不要预填未发布能力。
