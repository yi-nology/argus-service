# 审查领域协议（Findings / 证据 / 执行状态）

> 本页是 Argus 审查领域协议的**导航与口径摘要**，不是第二份协议定义。
> 字段、词表、判据与上限的权威定义在代码与测试；设计背景见
> [V11 设计稿](../superpowers/specs/2026-12-06-harness-native-v11-design.md)。
> 本文与代码冲突时以代码为准，并在同一 PR 修正本文。
> 对外稳定性分级与破坏性变更流程见 [API-COMPAT.md](API-COMPAT.md)。

## 1. 单源清单

| 议题 | 权威定义（代码 / 测试） | 说明 |
|---|---|---|
| 内部 Finding 模型 | `internal/domain/finding.go`（`Finding`）、`internal/domain/finding_test.go` | 跨层共享的领域结构；指纹与证据状态也在本包 |
| 模型侧 findings JSON（宽容解析） | `internal/plugin/findingswire.go`（`FindingsWire`、`DecodeFindingsJSON`） | builtin / CLI / remote 与 ACPX legacy 路径共用；jsonrepair 容错 |
| 外部 Harness envelope（fail-closed） | `internal/plugin/harnesswire.go`（`HarnessSchemaV1`、`HarnessOutput`、`ParseHarnessOutput`）、`harnesswire_fields.go`、`harnesswire_output.go`、`internal/plugin/harnesswire_test.go` | 结构/词表/路径/用量任一违规拒绝整份输出 |
| severity 归一与排序 | `internal/domain/finding.go`（`NormalizeSeverity`、`SeverityRank`、`HigherSeverity`）、`internal/plugin/severity.go`（门面） | 实现委托 `github.com/oagentkit/textx/reportutil` |
| 位置锚点与 Evidence 引用 | `internal/plugin/evidence_refparse.go`（`EvidenceRef`、`ParseEvidenceRefs`）、`evidence_content.go`（`assessEvidenceStatus`、`reconcileRefAssessment`）、`evidence.go`（`VerifyFindingEvidence`、`VerifyFindingsEvidence`、`EvidenceLevel`）、`evidence_budget.go` | 纯函数 + 显式 `SourceReader` I/O 边界 |
| 证据四态 | `internal/domain/finding.go`（`EvidenceStatus`、`EvidenceStatusRank`）；对外词表见 [API-COMPAT.md](API-COMPAT.md) §1.3 | invalid / unverified / structurally_valid / verified |
| 执行状态七值 | `internal/plugin/execution.go`（`ExecutionStatus`、`Coverage`、`ExecutionError`）、`internal/plugin/execution_test.go` | 空状态兼容解释为 completed |
| 覆盖与完备性 | `internal/plugin/completeness.go`（检查项与策略词表）、`internal/plugin/scope.go`（`ReviewScope`、`VerifyCoverage`）、`internal/workflow/requirement/completeness.go`（`JudgeCompleteness`） | 判定是确定性 Go 代码，不调模型 |
| 报告 / 任务 JSON 契约 | [API-COMPAT.md](API-COMPAT.md) §1.3 | status / verdict / severity / evidence_status 词表 |

## 2. Findings JSON Schema

### 2.1 两条 wire 通道

| 通道 | 入口 | 纪律 |
|---|---|---|
| 模型输出（builtin / CLI / remote / ACPX legacy） | `plugin.FindingsWire` + `DecodeFindingsJSON` | 宽容解析（jsonrepair：全角标点、尾逗号、围栏等不致命）；severity 越界归一为 low；输出完全不可解析不当作「零 findings」（ACPX legacy 按 `failed` 上抛，见 `adapter_acpx/acpx.go`） |
| 外部 Harness envelope（delegated） | `plugin.ParseHarnessOutput` | **fail-closed**：只接受纯 JSON；未知字段 / 多余内容 / 词表外值 / 坏路径 / 用量矛盾任一命中即返回 `ErrHarnessProtocol`，不静默降级、不跳过坏条目 |

- 字段权威表：模型通道看 `FindingsWire` 与 `domain.Finding`；Harness 通道看 `HarnessOutput` / `HarnessFinding`（`internal/plugin/harnesswire.go`）与 `harnesswire_fields.go` 的归一校验。
- Harness 通道**不接受服务端字段**：`HarnessFinding` 故意不含 `by` / `fp` / `samples` / `verified` / `evidence_status`，试图写入会被未知字段拒绝（测试 `internal/plugin/harnesswire_test.go` `TestParseHarnessOutputRejects` 的「finding 含服务端字段」）。
- 字段语义分工：
  - 模型 / Harness 可产出：`file`、`line`、`severity`、`comment`、`suggested_fix`、`confidence`、`chain`、`evidence`、`evidence_snippet`、`evidence_sha256`；
  - 服务端写定：`by`（归属）、`fp`（入库指纹）、`samples`（best-of-N 复现计数）、`verified`（沙箱验证）、`evidence_status`（证据核验结果）、`advisory`（V12 Bot gate_mode 渲染属性）。
- 路径约束（`validateHarnessPath`）：只接受仓内相对路径，禁止绝对路径、`..` / `.` / 空路径段、反斜杠、盘符/冒号、控制字符；适用于 `findings[].file`、`coverage.files_skipped[]`、`compliance_report.scope_creep[].file`。
- 上限单源在 `internal/plugin/harnesswire.go` 的常量族（`maxHarnessInputBytes`、`maxHarnessFindings`、`maxHarnessTextBytes`、`maxHarnessFixBytes`、`maxHarnessPathBytes` 等）；超限拒绝整份输出（finding 文本不截断，避免改指纹与证据）。
- Harness envelope 的协议硬判据（status 与产物一致 / coverage 自洽 / findings 严格 / usage 不造假）写在 `internal/plugin/harnesswire.go` 包注释与 `validateStatusShape`，接入步骤见 [harness-integration.md](harness-integration.md)。

### 2.2 身份与指纹

- `domain.Fingerprint`（v2）：`file + line + 规范化 comment` 的 SHA-256 前 16 字节（32 位十六进制）；`FP` 由 Merger 写定、只读贯穿，短码只是前 8 位展示。
- 指纹身份**不包含**渲染 / 证据属性（`samples` / `confidence` / `chain` / `evidence` / `evidence_status` / `advisory` 等）；标注后不得重算指纹（v3.8.0 / v3.9.1 教训写在 `domain.Finding` 字段注释）。
- 证据 JSON 序列化测试见 `internal/domain/finding_test.go` `TestFindingEvidenceJSON`。

## 3. Severity 归一

- 词表四档：`critical` / `high` / `medium` / `low`（常量 `domain.SeverityCritical` 等，单一来源 `oagentkit/textx/reportutil`；`plugin/severity.go` 只是门面）。
- 归一与排序：`NormalizeSeverity` 返回 `(值, 是否在词表内)`；`SeverityRank` / `HigherSeverity` 定义高低序。测试：`internal/domain/finding_test.go`、`internal/plugin/harnesswire_test.go` `TestParseHarnessOutputSeverityAliases`（如 `blocker`→critical、`error`→high、`warning`→medium、`info`→low 等别名）。
- 两条路径的越界处理不同，不要混用：
  - 宽容通道（`FindingsWire` / legacy）：越界值归 `low`，第二个返回值为 false 供调用方告警；
  - 严格通道（`ParseHarnessOutput`）：别名归一，未知值**拒绝整份输出**（`ErrHarnessProtocol`）。
- R5 影响面：`critical` / `high` 是 R5 否决面（`plugin.HighRiskFindingSeverity`）；证据不可验证时降级为 `medium` 退出否决面（见 §4）。best-of-N 复现只写 `Finding.Samples = "k/n"`，**不再上调严重度**（`internal/dispatch/bestofn.go` `aggregateSamples`）。

## 4. 位置锚点与 Evidence 引用

权威解析在 `internal/plugin/evidence_refparse.go` 与 `evidence_content.go`；校验入口为 `VerifyFindingEvidence` / `VerifyFindingsEvidence`。

### 4.1 引用形态与解析

- 自由文本字段 `evidence` 可含叙述；`ParseEvidenceRefs` 抽出全部 `file:line` 形态：
  - `path:12`、`path:12-15`（行范围）；
  - GitHub 风格行号锚点 `path#L12`、`path:L12`、`path#L12-L15` 先归一为 `:12` / `:12-15`；
  - 支持带装饰符（反引号/引号）、`./` 前缀、中文路径、无扩展名工程文件；过滤时间/URL/`host:port` 等伪 token（`looksLikeEvidencePath`）。
- 行号 1-based；`Line` 必须 > 0 才算有效引用，`EndLine` 仅在 > `Line` 时生效。
- 裸文件名（`a.go:12`）可按改动集/触达集唯一 basename 补全为完整相对路径；同名多文件不猜（`resolveBareEvidenceRefs`，测试 `TestEvidenceBasenameResolution`）。

### 4.2 内容对账（`verified` 的语义来源）

- `evidence_snippet`：引用行预期原文，服务端做空白归一后的包含比对；`evidence_sha256`：引用行归一行内容的 SHA-256（可选 `sha256:` 前缀、大小写不敏感）。两者都给时都必须通过。
- 行范围 `path:16-46` 在范围内逐行匹配；单行引用未命中时允许 ±30 行窗口内**唯一**非空非注释精确匹配（歧义不放行）。
- 没有 `snippet` / `sha256` 时无法完成内容对账，`verified` 不可达，上限 `structurally_valid`。
- 批级读取预算（引用数 / 总字节）单源在 `internal/plugin/evidence_budget.go`；超限条目按 `unverified` + 显式预算截断原因，不误判 `invalid`（`ErrSourceFileTooLarge` / `ErrSourceBudgetExceeded` 口径）。

### 4.3 证据四态与降级

| 状态 | 含义（详见 `domain/finding.go` 注释） | 等级（`EvidenceLevel`） |
|---|---|---|
| `invalid` | 引用根本不可用（文件不存在 / 读取失败） | E0 |
| `unverified` | 有引用但未证实（行号越界 / 不在改动/触达集 / 空行或纯注释行 / 内容对账失败 / 预算截断），或未提供结构化证据 | E1 |
| `structurally_valid` | 文件 + 行号结构全对，但未提供内容对账输入或版本未与 head 对齐 | E2 |
| `verified` | 结构全对 + 检出版本对齐 + 内容对账通过 | E3 |

- 多引用聚合取最差（`domain.EvidenceStatusRank`：invalid 0 < unverified 1 < structurally_valid 2 < verified 3）。
- `SourceReader` 是显式 I/O 注入面（`HeadSHA()` / `ReadLines`）；`reader == nil` 只能走集合级降级（上限 `structurally_valid`），不冒充 `verified`。
- 降级纪律：`invalid` / `unverified` 的 `critical` / `high` 降为 `medium`（退出 R5 否决面），并幂等追加 `⚠️ 证据待验证` 软标注；`structurally_valid` / `verified` 放行；空/纯文字证据回写 `unverified` 但不挂警示占位（报告瘦身约定，见 `evidence_content.go`）。
- 单条多引用任一 ref 对账失败必须落到该 ref 的 assessment（#324 修复，测试 `TestAssessEvidenceStatusMultiRefForgedNotVerified`）。
- 测试面：`evidence_test.go`、`evidence_anchor_test.go`、`evidence_content_test.go`、`evidence_content_multi_ref_test.go`、`evidence_range_test.go`、`evidence_budget_test.go`、`evidence_level_test.go`。

## 5. 执行状态七值与完整性语义

### 5.1 词表（单源：`internal/plugin/execution.go`）

| 状态 | 含义 | 产出进 R5？ | 完备性 / 处置 |
|---|---|---|---|
| `completed` | 声明范围内完整执行 | 是 | 通过 |
| `partial` | 有有效产出但覆盖不完整（必须能说出缺什么） | 是（可见降级） | `execution_partial` 失败 |
| `failed` | 执行失败，无可用结果 | 否 | `plugins_missing` |
| `timeout` | 超时；有挽救产出时调用方按 `partial` 返回 | 有产出则进 | 无产出归 `plugins_missing` |
| `cancelled` | 任务/用户取消 | 否 | `plugins_missing` |
| `unsupported` | 请求能力不被执行体支持，显式拒绝 | 否 | `plugins_missing` |
| `uncertain` | 外部提交结果未知（对账中，V14 预留；不得当成功） | 否 | `execution_partial` |

辅助语义（同一文件，均有 `execution_test.go` 覆盖）：

- 空状态按 `completed` 解释（`OrCompleted`，存量兼容）；内建适配器必须显式落状态。
- `WorstStatus` 确定性序：`failed > timeout > unsupported > cancelled > uncertain > partial > completed`；词表外按 `failed`（fail-closed）。
- `StatusFromError`：typed `ExecutionError` → `context.Canceled` → `cancelled` / `context.DeadlineExceeded` → `timeout` → 其余 `failed`；`NewExecutionError` 把词表外状态收为 `failed`。
- best-of-N 聚合状态（`internal/dispatch/bestofn.go` `aggregateSampleStatus`）：全 `completed` → `completed`；部分成功且有失败 → `partial`；全失败 → `WorstStatus`。复现只写 `Samples`，不改严重度。

### 5.2 Coverage 与 ReviewScope 对账

- `plugin.Coverage`（字段 `files_total` / `files_reviewed` / `files_skipped` / `truncated`）；`Coverage.Gap()` 在 `truncated` 或 `files_reviewed < files_total` 时报缺口。`nil` = 未知，native 存量路径不因 nil 单独失败（`RequireCoverage=false`）。
- V13.1 起 Argus 独立生成 `ReviewScope`（`internal/plugin/scope.go` `BuildReviewScope`：diff 非二进制文件 = `required`，二进制 = `excluded`，需求基线 AC = `required_acs`），delegated 场景 `RunDelegated` 强制 `RequireCoverage=true`（`internal/workflow/requirement/workflow_delegated.go`）。
- 对账 `ReviewScope.VerifyCoverage`：`files_total` 必须等于范围基数；`files_skipped` 必须是范围内且不重复；`files_reviewed + len(files_skipped)` 必须闭合到范围基数；`truncated` 不能作为完成证明。失败归 `coverage_scope`。

### 5.3 完备性裁判

- 检查项词表单源在 `internal/plugin/completeness.go`（`diff_truncated`、`plugins_missing`、`lock_plugin_missing`、`ac_uncovered`、`unverifiable_ratio`、`reviewer_degraded`、`execution_partial`、`coverage_gap`、`coverage_scope`）。
- 判定在 `internal/workflow/requirement/completeness.go` `JudgeCompleteness`：`execution_partial` 看 `Outcome.Status()` ∈ {partial, uncertain}；`coverage_gap` 看 `Result.Coverage.Gap()`；`plugins_missing` 收「无产出」（`SkippedReason` / `Err` / 预算裁剪），不把 partial 混入以免重复失败项。
- 策略词表 `annotate` / `demote`（`plugin.CompletenessPolicy`）；缺省 `demote`（`internal/config/config_load.go`），`demote` 下任一失败项把 `APPROVE` 降为 `COMMENT`（R5.C，`internal/workflow/requirement/workflow_impl_r5.go`）。`annotate` 必须显式配置；delegated 场景应保持缺省 `demote`（V11 设计稿 §7.3）。
- 报告展示：`plugin.DegradationMarker`（`[审查降级]`）由适配器 / envelope `DegradedNote()` 写入 `Result.Notes`，Merger 透出为顶部降级注记；delegated 报告带执行引擎标签（`ExecutionMode` / `Harness`）。

## 6. 变更纪律

- 修改任何词表（`severity` / `evidence_status` / 执行状态七值）、必填字段或判据语义都属于**破坏性变更**，按 [API-COMPAT.md](API-COMPAT.md) §3 走流程。
- 改动单源时同批更新其测试与本文指向；门禁（`make docs-check` / `make lint` / `make arch` / `make test`）必须全绿。
