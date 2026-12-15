# OCR 专岗 Bot 对接设计（open-code-review × V12 Bot Studio）

- 日期：2026-12-15
- 状态：B1–B4 已落地（2026-12-15/16，PR #200）。批次与验收见 §5
- 上游：alibaba/open-code-review（下称 OCR）——README / Architecture / Review Rules
  三份文档核对（2026-12-15）；Argus 侧现状按源码核对
- 关联：北极星 `2026-12-15-review-platform-north-star.md`（治理轴）、
  V12 设计稿（Bot 模型）、V13 设计稿（Workflow 编排）

## 1. 问题定义

V12 Bot 模型已有专岗骨架（14 个 role 词表、12 个角色模板、instructions/gate_mode/
triggers），但 **OCR 通道吃不到这些指令**：`adapter_cli`（kind: cli）只拼
`--background <PR 标题>`，`ArtifactBotInstructions` / `ArtifactReviewGuidelines`
被无视（builtin/acpx 会注入 prompt，cli 不会）；ocrshim payload 同样没有指令字段。
目标：让专职引擎（OCR）真正承载专岗 Bot——**专 bot 专岗**。

## 2. OCR 运行时注入面（上游核对结论）

| 通道 | 机制 | 专岗用途 |
|---|---|---|
| **规则（主通道）** | `--rule <file>` 四层规则链之首；条目 `{path glob, rule, merge_system_rule}` 按文件解析进 `{{system_rule}}`；`merge_system_rule: true` 把用户规则**叠加**在内置语言规则之上（不替换） | 专岗检查清单（安全/并发/DB 迁移…）+ 岗位级 path 定向 |
| **背景（辅通道）** | `--background`（内联）/`--background-file`（同入 `{{requirement_background}}`，≤8000 字符） | 业务上下文、PR 意图、仓库指引、证据纪律围栏 |
| **画像** | `--effort low/medium/high`（审查轮数 1/2/3）、`--max-tokens-budget`、`--concurrency`、`--exclude` | HarnessProfile 档位（ocr-fast / ocr-deep） |

**边界（上游硬约束）**：六 prompt 模板（GROUPING/PLAN/MAIN/MEMORY_COMPRESSION/
REVIEW_FILTER/RE_LOCATION）编译期固化，不可运行时替换——专岗不走模板覆盖，
只走规则 + 背景。这与「确定性工程 × Agent」哲学一致：**该硬约束的（审什么）走
规则匹配，该灵活的（为什么改）走背景**。

**上游自带的专岗先例**：Review Rules 文档的 Per-PR override 配方原文即
「when a single PR needs a totally different review checklist (e.g.,
security-only review)」——`--rule` 按次注入就是官方推荐的专岗用法。

## 3. 三层专岗对接

### 3.1 规则层（专岗 rule.json 资产）

- **资产形态**：命名规则集（如 `security.rule.json` / `go-concurrency.rule.json` /
  `db-migration.rule.json`），仓级或实例级资产（同 skills 管理口径），Bot 配置引用；
- **注入**：adapter_cli 按 Bot 声明传 `--rule <资产路径>`（`bot.engine_params.rules`
  白名单字段，B2 批次引入；拒绝自由 argv，同 acpxsandbox「判据外字段不进执行面」
  纪律）；
- **叠加语义**：专岗规则集内 `merge_system_rule: true`——安全岗规则叠在 java.md/
  go.md 等语言规则之上，单条 `**/*` 入口即可全域生效（上游已内建「系统半按文件
  解析」语义，无需逐扩展名枚举）；
- **岗位定向**：规则条目自带 `path` glob（如安全岗只出 `**/auth/**` 的专项条目），
  与 Bot triggers（调度层）双层裁剪互补——triggers 决定「岗是否上岗」，rules 决定
  「上岗后逐文件看什么」；
- **可验证**：`ocr rules check <file> --rule <资产>` 确定性断言解析结果（单测面）；
  `ocr review --preview` 零 token 验证 include/exclude 筛选；
- **样例**（`internal/bot/validate_test.go` 的 `TestSpecialistRuleSetExample` 钉住，
  round-trip 不漂移）：安全岗叠加规则——

  ```json
  {
    "schema_version": "argus.bot/v1",
    "slug": "ocr-security",
    "name": "安全审计岗（OCR）",
    "role": "security",
    "harness": "ocr",
    "gate_mode": "blocking",
    "instructions": "审查注入/越权/密钥泄漏/SSRF；每个问题给出代码证据与可利用性判断。",
    "engine_params": {
      "effort": "high",
      "rules": {
        "rules": [
          {"path": "**/*", "rule": "安全审查：硬编码密钥、未校验重定向、缺失鉴权检查。", "merge_system_rule": true},
          {"path": "**/auth/**", "rule": "会话固定、令牌生命周期与权限提升专项。"}
        ]
      }
    }
  }
  ```

### 3.2 指令层（--background-file 组装）

按 builtin `guidelinesPrompt` 同款「数据区围栏」文体组装 Markdown：

1. **Bot 专岗指令**（`ArtifactBotInstructions`，模板 instructions 原文；截断优先级最高）；
2. **仓库审查指引**（`ArtifactReviewGuidelines`）；
3. PR 上下文（标题；正文攻击者可控不进背景）。

无内容时保持现状（`--background <title>`）。注入走 **`--background` 内联**
（argv 数组直传无引号面；与 `--background-file` 同入 `{{requirement_background}}`，
组装侧钳 8000 字符对齐上游清理上限——不写临时文件，零错误分支）。ocrshim
payload 增 `background` 字段（适配器侧组装后下发，三通道语义一致）。

### 3.3 画像层（HarnessProfile）

- `--effort` 进 HarnessProfile（`ocr-fast`=low、`ocr-deep`=high + reviewN），
  timeout/预算/max_review_n 沿用既有字段；
- 画像随 ReviewPlanSnapshot 冻结（重试不漂移）。

## 4. 与既有面的关系

| 既有面 | 关系 |
|---|---|
| ocrdeleg 委托前置 | `ocr delegate rule` 同样吃四层规则链——**专岗 rule.json 一资产两用**：native OCR 审查与 builtin 岗的委托前置都可按岗解析（delegate 出的规则组已含岗位规则） |
| mutex A/B（ocr vs builtin） | 不变；专岗化后按岗对比（By 归因 bot:slug），评「OCR 安全岗 vs builtin 安全岗」 |
| V13 Workflow | 专岗 Bot 进 steps（`{bot: ocr-security}`），步骤预算 + wf_step 成本分解治理 N 岗 × OCR 成本 |
| `ocr scan` | 后续可选：存量敏感目录的整文件审计岗（不只 diff 审查） |

## 5. 批次与验收

| 批次 | 内容 | 验收 |
|---|---|---|
| **B1 指令接缝** ✅ | adapter_cli/ocrshim/remote 组装 `--background` 围栏文档（指令+指引+标题，内联注入零临时文件）；payload 增 background 字段 | 单测断言文档内容与围栏；缺省路径回归（纯标题仍走 `--background`） |
| **B2 规则专岗** ✅ | `engine_params` 白名单（effort+rules）→ `--effort`/`--rule` 注入（内联规则集 JSON 落临时文件）；`ocr rules check` 断言留 B4 夹具 | 校验矩阵（词表/形状/上限/未知字段拒）；注入面单测（显式 flag 不覆盖/坏 JSON 早退） |
| **B3 模板+画像** ✅ | HarnessProfile effort 档（覆盖 bot effort，「画像以 profile 为准」同语义）+ reviewflow `specialist-matrix` 编队模板 | effort 词表校验 + 合并语义单测；四模板全过 Validate() |
| **B4 评测** ✅ | golden 夹具 `70-mutex-ab-compare`（mutexMode=ab 编排语义首次入册：A/B 对比行 + 独有/共识计数）+ 规则集样例 round-trip 断言；真实 OCR 对比留 `make eval-real` 通道（本机无 ocr 二进制） | `make eval` 70 例全绿（含新夹具） |

成本治理：多岗 = N 次 OCR 调用——paths triggers 裁剪 + 步骤预算（max_tokens_per_step）
+ 风险路由（低风险 PR 只跑主岗）+ 步骤成本分解（wf_step 归因，已落地）。

## 6. 明确不做

- 不改 OCR 六 prompt 模板（上游编译期固化；规则 + 背景是官方运行时通道）；
- 不开放任意 argv/env 覆盖（engine_params 白名单：effort/rules 两项起步）；
- 不把专岗规则写进背景 prose 冒充规则（确定性匹配是 OCR 的强项，prose 是辅通道）。
