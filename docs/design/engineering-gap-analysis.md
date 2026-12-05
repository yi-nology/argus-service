# Argus 工程差距分析与演进路线

> 对标基准：业界主流 AI code review 工程（2026-11）
> 分析对象：[yi-nology/argus-frontend](https://github.com/yi-nology/argus-frontend)（v8.8.x）+ [yi-nology/argus-service](https://github.com/yi-nology/argus-service)（v8.8.6）
> 方法：双仓逐文件源码审计 + 11 款业界工具一手文档核验 + 前端设计语言反向审计
> 日期：2026-11-28

---

## 0. 执行摘要

### 0.1 一句话结论

Argus 的**后端工程纪律已是业界第一梯队**（架构可执行门禁、副作用 at-most-once 对账、eval 质量回归、多租户隔离、7 平台适配），真正的差距不在「代码写得好不好」，而在三处：

1. **协作 UX 缺口**——行内评论无 thread/resolve 生命周期、无 Checks API 注解、无增量重审的一等公民体验、无出站 webhook/IM 闭环，落后 CodeRabbit/Qodo/Greptile 一代；
2. **调试/可观测性缺口**——无 pprof、任务级 trace 断链、错误码无语义分类、webhook 无法重放，运维排障仍靠读日志；
3. **前端是明显的短板**——工程 6.5/10、设计 4/10，约 220 处 inline style、字号/间距全是魔法数字、玻璃拟态 + 光点残留、无 lint/无测试/无错误边界，与后端的成熟度严重不对称。

### 0.2 成熟度评分卡

| 维度 | Argus 现状 | 业界主流基线 | 差距 |
|---|---|---|---|
| 后端架构治理 | **9.5/10**（可执行架构策略 + 文档/测试互镜像 + 覆盖率 ratchet） | 7/10（多数产品只有 lint + CI） | **领先** |
| 后端可靠性工程 | **9/10**（副作用对账账本 + 未知态裁决 + 混沌测试 + 三方言库） | 6.5/10 | **领先** |
| 审查质量工程 | **9/10**（golden eval 48+ 夹具 + 质量门禁 + FP 学习环 + best-of-N） | 7/10（仅 Greptile/BugBot 有对外 eval 协议） | **领先** |
| 多平台覆盖 | **9/10**（GitHub/GitLab/Gitee/Gitea/Forgejo/GitCode/工蜂 7 平台） | 6/10（主流只覆盖 GH/GL/BB/AzDO） | **领先**（Forgejo 独占） |
| 受控写安全 | **10/10**（审批票 + preview→confirm + head 绑定 + 对账键） | 3/10（无厂商有此产品概念） | **独占** |
| 审查协作 UX | **5/10**（单次回帖，无 thread/resolve/Checks 注解） | 8.5/10 | **-3.5** |
| 增量重审体验 | **5/10**（按 SHA 去重但无跨推送的 finding 生命周期） | 8/10 | **-3** |
| 集成/通知闭环 | **4.5/10**（入站 webhook + IM 通知，无出站订阅/ChatOps 双向） | 8/10 | **-3.5** |
| 调试/可观测性 | **6.5/10**（结构化日志/metrics/trace_id 强，pprof/任务 trace/错误码弱） | 7.5/10 | **-1** |
| 前端工程 | **6.5/10**（strict TS + CI 冒烟强，lint/测试/边界全无） | 8/10 | **-1.5** |
| 前端设计语言 | **4/10**（暗色玻璃拟态模板感、信息层级靠 opacity） | 8/10 | **-4** |
| 企业化（SSO/审计查询/RBAC 细粒度） | **5.5/10**（角色分离扎实，无 SSO/审计查询面） | 8/10 | **-2.5** |

### 0.3 三件必须先做的事（本轮结论）

1. **前端整体重构（本轮落地）**——明亮企业风设计系统 + 消灭魔法数字/玻璃拟态 + 补 lint/类型/错误边界。这是唯一「用户一眼可见」的差距，且工程量可控（5.7k 行）。
2. **协作 UX 补齐（P0 功能）**——增量重审的 finding 生命周期、"已修复于 commit X" 自动归档、Checks API 注解化。这是与 CodeRabbit/Qodo 正面竞争的基本盘。
3. **调试面补强（P1）**——pprof、任务级 trace 根、错误码分类、webhook 载荷重放。后端 17 万行的排障效率直接受益。

---

## 1. 评测基准与方法

### 1.1 对标对象

**功能对标**（11 款，均为一手产品文档核验，2026-11 当周）：

| 档位 | 产品 | 对 Argus 的参考价值 |
|---|---|---|
| 平台原生 | GitHub Copilot code review、GitLab Duo Code Review / Code Review Flow、Amazon Q Developer（→Kiro） | 了解 SCM 深度集成形态、ruleset 驱动自动审查 |
| 专业审查代理 | **CodeRabbit**、**Greptile**、**Qodo 2.x**、Bito、Graphite Diamond、Cursor BugBot | 主要竞争面；学习环/eval 协议/incremental 的最新形态 |
| 配置即代码多代理 | **Ellipsis** | 与 Argus 多代理 + 插件心智最接近（reviewer session = YAML） |
| 静态分析 + AI 层 | Sonar（Vortex/Gitar/Hunter/Remediation）、Amazon Inspector | Quality Gate 作合并门禁的成熟范式 |

> 注：Amazon CodeGuru Reviewer 已于 2025-11-07 停止新仓接入，Q Developer for GitHub App 2027-01-30 停止支持（迁移 Kiro）；Sonar 收购 Gitar 做 LLM PR 审查。**不应再对标 AWS 审查栈**。

**工程对标**（前端/工作台）：Linear、Vercel、GitHub、Stripe Dashboard、Datadog 级别的开发者工具 SaaS 工作台。

### 1.2 方法

- **后端**：907 个 Go 文件（170,954 行）逐层审计——架构分层与门禁、API 面、R1-R5 主链路、并发/幂等热点、可观测性、质量门禁、功能清单；
- **前端**：42 个文件（5,400 行）逐文件审计——依赖、设计 token 三重来源、全部硬编码颜色/字号/间距、复制粘贴块、a11y、CI 门禁；
- **业界**：产品一手文档（docs.github.com / docs.coderabbit.ai / docs.qodo.ai / greptile.com/docs / cursor.com/docs/bugbot 等）核验功能存在性，未证实项显式标注 `[unverified]`；
- **评审纪律**：结论均给 file:line 或文档 URL，不给「感觉」。

---

## 2. 双仓工程成熟度基线

### 2.1 argus-service（Go 后端，170,954 行 / 907 文件）

**架构**：模块化单体，分层 L0（config/obs）→ L4（plugin/domain/learning）→ L3（workflow/poster/qa/storage…）→ L2（runner/service/poller/mcpserver/worker）→ L1（bootstrap 组合根）→ main。无 wire/fx，手工构造器 DI 收敛在 `internal/bootstrap`，可执行验证「bootstrap 不被任何人 import」（`test/arch`）。

**治理强度（高于业界常态）**：

| 机制 | 落地位置 | 业界对比 |
|---|---|---|
| 可执行架构策略 | `architecture-policy.yaml`（29KB，per-module requires 白名单）+ `make arch` + 例外基线 ratchet | 多数产品无；少数用 dependency-cruiser |
| 文档/测试互镜像 | `ARCHITECTURE.md` 的 POLICY 表由 `make docs` 生成，CI `docs-check` 断言同步 | 罕见，属加分项 |
| 覆盖率 ratchet | `coverage-baseline.json` 全局 71.2% + per-package 不下降 + 新包 70% 门槛 | 高于常态（业界普遍 60-70% 无 ratchet） |
| 工具链钉版 | staticcheck 钉 `2026.2.2`（防「新检查器=假回归」）、hz 钉 v0.9.8 做 IDL 漂移门禁 | 成熟做法 |
| lint 三件套 | `go vet` + staticcheck + gofmt（刻意不引入 golangci-lint） | 合理，可解释 |
| 供应链 | SBOM + 校验和签名 + gitleaks + `modcheck` replace 白名单 | 达标 |

**可靠性工程（强项）**：

- 副作用 at-most-once 门禁 `internal/effect`：幂等键 + 租约 + fence + **未知态裁决器**（`push_resolver.go:26-36` 用 git 层探测判定 applied/unknown），小时级任务↔副作用对账 ticker。多数商业审查机器人**没有**这层。
- 三方言（SQLite/MySQL/PostgreSQL）正确性：SKIP LOCKED 双认领混沌探测、MariaDB NULL-unique 坑在案（`models.go:58`）。
- 事件分层：可靠状态走 PostgreSQL Outbox + 跨实例 fanout（`service_eventfanout.go`），高频流式走临时通道——不混链路。
- 零裸 `go func`（15 处全在测试），统一 `async.GoSafe` + 注入 panic handler；prod 仅 5 处 panic 全是启动期不变量。
- 失败语义：`fmt.Errorf("%w")` 561 处 / `errors.Is` 126 处，fail-soft 边界均有注释。

**主链路**（R1→R5）：需求解析（AC 清单）→ 变更摘要 → R3 ReAct 逐条判定（无证据强制降级 unverifiable + 双向对齐补漏）→ R3.5 反思闸门 → R4 多专家插件扇出（fingerprint 去重/冲突取高/budget 裁剪/熔断）→ R5 确定性真值表裁决 + 完备性裁判。**编排/路由/合并不走 LLM**——可解释、可复现，这是与「全 LLM 裁决」流派的本质区别。

### 2.2 argus-frontend（React/TS，5,425 行 / 27 文件）

**强项**：strict TS（`noUnusedLocals` 等全开）、typed API 信封 `{code,data,message,trace_id}`、camelCase/snake_case 边界归一（`client.ts:61-65`）、docker 冒烟测试（SPA index + `/api` 反代 502-not-404 + SPA fallback，比多数前端仓都认真）、权限感知导航、SSE 防抖刷新、若干带「为什么」的注释（Sider 折叠 bug 史 `AppLayout.tsx:25-31`、404-vs-403 语义 `RepoSettings.tsx:190-198`）。

**弱项（量化）**：

| 问题 | 量化 | 后果 |
|---|---|---|
| inline style | **220 处** `style={{`，最重 `RepoSettings.tsx` 53 处 | 视觉不可治理，主题无法统一 |
| 硬编码颜色 | **30+ 处**十六进制绕过 palette（含 `#888`、`#5c6f92` 等野值），`rose` 有两个不同值（`#f07178` vs `#fb7185`） | 主题层形同虚设 |
| 字号/间距魔法数字 | `fontSize: 12` 约 **40 处**；`margin` 16/18/20 混用；id 截断 14/16/20 三种 | 无字号/间距标尺，节奏混乱 |
| `any` 泄漏 | **41 处**（25 个 `catch (e: any)`、5 个 `useState<any>`、10 个 `query as any`） | 类型安全在数据层失守 |
| 测试 | **0**（无 vitest/jest/Testing Library/e2e） | 合并 CAS、push head 绑定这类高危流程零回归保护 |
| lint/format | **0**（无 ESLint/Prettier），却有 **16 处** `eslint-disable` 死注释 | hooks 正确性无强制 |
| 错误边界 | **0** | 单个组件抛错 = 整页白屏 |
| 复制粘贴 | 深链加载块 ×5、坐标选择栏 ×5、权限双横幅 ×3、`query()` ×2 | 一处改动要改五处 |
| 文档漂移 | README 仍描述不存在的「深空星点极光/渐变发光/Space Grotesk」，缺 5 个页面 | 第一印象即「生成式产物」 |

---

## 3. 与业界主流 code review 工程差距

### 3.1 功能存在性矩阵

图例：● 一等公民 · ◐ 部分/预览 · ○ 文档未见 · ? 未证实

| 能力 | Copilot | CodeRabbit | Greptile | Qodo | GitLab Duo | BugBot | Diamond | Ellipsis | Bito | **Argus** |
|---|---|---|---|---|---|---|---|---|---|---|
| 行内意见 + 一键应用建议 | ● | ● | ● | ● | ● | ● | ● | ● | ● | ◐（```suggestion``` 围栏，无采纳回流） |
| PR 摘要 / walkthrough | ◐ | ● | ◐ | ● | ● | ● | ○ | ◐ | ● | ●（报告 + TL;DR 先行） |
| 严重级标签 | ○ | ● | ◐ | ● | ○ | ● | ○ | ◐ | ? | ● |
| 分类/类型徽章 | ○ | ● | ● | ● | ○ | ○ | ● | ◐ | ● | ◐（插件维度，无 UI 徽章体系） |
| 详略/噪点控制 | ○ | ● | ● | ● | ○ | ● | ● | ● | ? | ●（floor/cap 回复控制） |
| thread 内追问 | ○ | ● | ◐ | ● | ● | ○ | ○ | ○ | ● | ◐（@argus Q&A，非 thread 形态） |
| 自定义指令/规则 | ● | ● | ● | ● | ● | ● | ● | ● | ● | ●（`.reviewagents.yaml` + `.argus/REVIEW.md` + skills） |
| 路径/分支/作者过滤 | ◐ | ● | ● | ● | ● | ● | ● | ● | ● | ◐（插件 paths/labels 路由，无作者过滤） |
| 需求/工单/AC 合规 | ○ | ◐ | ○ | **●** | ○ | ○ | ○ | ○ | **●** | **●**（R1-R3 需求复核 + scope creep，业界仅 Qodo/Bito 同级） |
| 影响面 / scope creep | ○ | ● | ◐ | ● | ○ | ◐ | ○ | ○ | ● | ●（impactview + scope creep 检测） |
| **增量重审（推送触发）** | ● | ● | ● | ● | ◐ | **● 默认开** | ○ | ● | ● | ◐（按 SHA 新建任务，**finding 不随新推送失效/迁移**） |
| 审查历史/在 PR 内可追溯 | ◐ | ● | ◐ | ● | ◐ | ◐ | ○ | ● | ○ | ◐（report 分轮，无 per-commit 折叠史） |
| 自动批准 / commit 级批准 | ● | ◐ | ● | **●** | ◐ | ◐ | ○ | ● | ◐ | ◐（审批票 + 资格门，无「本次 head 通过」自动贴标） |
| 多代理 / judge / 证据 | ○ | ◐ | ○ | **●** | ◐ | ○ | ○ | **●** | ● | **●**（证据四态 + 完备性裁判 + 交叉编队） |
| 学习/记忆环 | ○ | **●** | **●** | ● | ○（FR 在案） | ● | ◐ | ○ | ● | ◐（FP suppress/regret/pattern，**无透明度+审批的 Learnings 面**） |
| eval / dry-run 协议 | ○ | ○ | **●** | ◐ | ◐ | **●** | ◐ | ◐ | ◐ | **●**（golden 48 夹具 + eval-real + 质量门禁，**但未对客暴露 dryRun API**） |
| MCP | ● | ● | ● | ? | ● | ○ | ○ | ◐ | **●** | ●（24 工具） |
| Linter/SAST 融合 | ○ | **●** 50+ | ◐ | ◐ | ○ | ○ | ○ | ○ | ● | ◐（gitleaks/semgrep 前置扫描） |
| 沙箱验证/E2E | ○ | **●** | **●** | ○ | ○ | ○ | ○ | ◐ | ○ | ◐（`ARGUS_FIX_VERIFY_CMD` 沙箱验证，无浏览器/录制） |
| 自带模型 | ○ | ? | ? | ? | ◐ | ◐ | ○ | **●** | ◐ | **●**（OpenAI 兼容双栈 + 阶段级模型覆盖 + 租户模型栈） |
| 详略/深度分档 | ● | ◐ | ● | ● | ○ | ● | ○ | ● | ○ | ◐（插件 budget 裁剪，无面向用户的 effort tier） |
| 自托管 | ○ | ● | **● 含气隙** | **●** | ● | ○ | ○ | ? | ● | **●**（k3s 在役 + helm/k8s/compose） |
| SOC2 / SSO / 审计 | GH 原生 | ● | ● | ● | GL 原生 | ◐ | ? | ? | ● | ◐（审计日志可转发，**无查询面、无 SSO**） |
| 多租户/多组织 | org/ent | ● | ● | ● | ● | ● | ● | ● | ● | **●**（tenant_id 全索引贯穿 + 租户凭证/模型/知识隔离） |
| Slack/IM ChatOps | ○ | ● | ◐ | ◐? | ◐ | ○ | ○ | ○ | ● | ◐（单向通知，无双向指令） |

### 3.2 Argus 的独占优势（必须守住）

1. **受控写安全模型**——审批票（T3）+ preview→confirm 双阶段（T2 合并 / T4 推送）+ `expected_remote_head` 绑定 + 对账键裁决未知态。**没有任何厂商把「受控变更执行」做成产品概念**；最接近的只有 Qodo 的 commit 级批准标签、Ellipsis 的 on_pass/on_fail、BugBot 的 fail-on-unresolved 检查。这是 Argus 的护城河。
2. **需求合规审查**——PR/issue 改写 AC 清单、逐条判定带 `file:line` 证据、无证据强制降级、双向对齐补漏、scope creep 单列。业界只有 Qodo（Spec Agent 对 Confluence/Notion）和 Bito（Jira/Confluence）同级，且都做不到「证据不足即降级」的代码级强制。
3. **eval 即产品质量回归面**——48+ golden PR 夹具双模式（打桩固化编排语义 / 真实模型测 verdict 命中率）+ 评测指标进 `/metrics` + 质量门禁（F1 下降/误报上升卡口）。业界只有 Greptile 公开客户侧 eval 协议、BugBot 有 dryRun API。Argus 的 harness 更完整，但**没有对外暴露**。
4. **平台覆盖**——Forgejo/Gitea/GitCode/腾讯工蜂是无人区（主流只做 GH/GL/BB/AzDO/Gerrit）。
5. **确定性裁决**——路由/去重/合并/裁决全不走 LLM，可解释可复现；配合 best-of-N 指纹投票。对比 Qodo 的「judge agent」仍是 LLM 裁决，Argus 在「可审计」维度更硬。

### 3.3 差距清单（按优先级）

#### P0 —— 协作 UX 基本盘（正面竞争必需）

| # | 缺口 | 业界参照 | 现状证据 | 建议 |
|---|---|---|---|---|
| G1 | **finding 无跨推送生命周期**：新 head 推送 = 新任务，旧 finding 不失效/不迁移/不标记 addressed | BugBot `review.incremental` 默认开（只看上次审查后的变更）；CodeRabbit「Addressed in commit」自动归档 thread；Qodo per-commit「Previous reviews」折叠史 | `service_impl_webhook.go` 同 SHA 去重；`Task.HeadSHA` 有值但 finding↔head 无失效模型 | 引入 `Finding.anchor_sha` + `staleness`（`open→addressed|stale`），推送触发时按 diff 重锚定；报告输出「上次审查后」增量段 |
| G2 | **无 GitHub Checks API / GitLab 状态注解**：findings 只是评论，不是 check run + annotations | 全部主流工具都输出 status check + 行内 annotation | `poster_inline.go` 走 CreateReview | 增加 check-run 输出（结论=verdict、annotations=findings），合并资格门可消费 |
| G3 | **建议无采纳回流**：```suggestion``` 围栏渲染了，但平台端「一键应用」的接受/拒绝信号没接回学习环 | CodeRabbit/Greptile/Qodo 全有 accept-rate 反馈 | `learning` 只吃 FP suppress/regret | 监听 suggestion 应用事件（或 PR commit 归因），补 finding resolution 状态机 |
| G4 | **无出站 webhook / 订阅 API**：只有 `ARGUS_SINK_URL` 报告落点 + 审计转发 | CodeRabbit/Greptile/Qodo 都有事件订阅 API + Slack/Teams/Jira 双向 | `notify` 仅 IM 单向 | 增加 `task.done / finding.created / approval.pending` 出站订阅（签名 + 重试 + 死信） |

#### P1 —— 信任与效率

| # | 缺口 | 业界参照 | 建议 |
|---|---|---|---|
| G5 | 学习环无「透明度 + 审批」面：FP suppress 存在但用户看不见「系统学到了什么」 | CodeRabbit Learnings（org/路径作用域 + admin 审批 + 仪表盘）、Greptile Suggested Rules（约 10 个 PR 后自动学规则） | 把 `pattern`/`regret` 原料升格为可查询的 Learnings 面 + 管理员批准流 |
| G6 | eval 未对客暴露：无 dryRun API、无 per-finding resolution 统计、无成本/PR·成本/bug 口径 | BugBot `dryRun` + `/analytics/team/bugbot-reviews`；Greptile CLI eval 协议（pinned-SHA + precision/recall）；CodeReviewBench 用 **F2**（recall 加权） | 暴露 `POST /tasks?dry_run=1`（分析不回帖不计副作用）+ findings 解析率统计 + F2/成本口径 |
| G7 | 无面向用户的 effort/严格度分档 | Copilot Lite/Balanced/Max/Adaptive、Greptile Base/Plus/Apex/Auto、BugBot low/default/high/**smart** | repo-settings 增加 `effort: low\|standard\|strict\|adaptive`（adaptive 按 PR 体量/风险选档），映射到插件 budget 与采样数 |
| G8 | 无 commit 级「本次 head 通过」自动贴标 | Qodo「Qodo approved」标签随新 commit 自动撤回；Copilot 自动批准计入合并要求 | 资格门通过时贴 `argus/approved@<sha>` 标签，head 变更自动移除 |
| G9 | 行内无 thread/resolve 生命周期（平台侧） | CodeRabbit/Greptile/Qodo 皆有 | 若平台支持，回复原评论形成 thread 并在修复后 resolve |

#### P2 —— 企业化与生态

| # | 缺口 | 建议 |
|---|---|---|
| G10 | 无 SSO/OIDC/SCIM（CAPABILITY-MATRIX 明确划出范围外） | 若面向企业私有化，SSO 是采购门槛；先做 OIDC，SCIM 后置 |
| G11 | 审计日志无查询面（仅日志行 + 可选转发） | 落库 + `/audit` 查询 API + 前端审计页（read_audit 权限把关） |
| G12 | 无 CODEOWNERS 感知的审查者路由 | 解析 CODEOWNERS，按路径指派人工复核者 |
| G13 | 无 PR 描述/工单双向回写（Jira/Linear 状态联动） | 需求复核结论回写工单 |
| G14 | 插件无市场/版本化（`plugins.yaml` 静态） | 插件清单版本化 + 兼容性声明 |

### 3.4 2026 评测方法共识（Argus 应对齐的口径）

- **golden PR 固定 SHA 夹具**（Argus 已有）；
- **precision / recall / F2**（recall 加权）+ 置信区间；
- **每 PR 成本 / 每 bug 成本**（CodeReviewBench 已按此排名）；
- **per-finding resolution 追踪**（发现→修复→归档的转化率）；
- **模型 A/B 固定 harness**（Argus 的 `eval/EXPERIMENTS.md` 已是此思路）。

---

## 4. 调试 / 可观测性演进差距

### 4.1 现状（强项先说）

| 能力 | 落地 | 评价 |
|---|---|---|
| 结构化日志 | slog + 关键字过滤（token/secret/authorization…）+ hlog 桥接 | 强，有泄密史驱动的纪律 |
| trace_id | 全链路 `X-Trace-Id` + 响应信封必带 + 冒烟测试钉住 | 强 |
| metrics | 60+ Prometheus 指标 + tenant label + Grafana 看板 + 告警规则与指标同源 | 强 |
| tracing | OTel 可选 + gorm span + LLM GenAI span → Langfuse | 中 |
| panic 治理 | 框架恢复 + `async.GoSafe` + 任务级统一 panic→failed | 强 |
| 就绪探针 | `/healthz` + `/readyz`（DB + LLM 可达 30s TTL 缓存） | 强 |
| 断点续审 | StageArtifacts + checkpoint sink + spill-to-disk | 强 |
| eval 回放 | golden 打桩 / eval-real / quality-gate / 混沌矩阵 | **业界领先** |

### 4.2 缺口（P1 演进项）

| # | 缺口 | 影响 | 建议（低风险优先） |
|---|---|---|---|
| D1 | **无 pprof/expvar** | 线上 CPU/堆/goroutine 泄漏只能靠日志猜 | `ARGUS_PPROF_ADDR` 独立端口 + Bearer，`net/http/pprof` 白名单路径；默认关闭 |
| D2 | **任务级 trace 断链**：trace_id 是请求级，一个任务跨多请求/worker 执行无 trace 根 | 无法端到端串一次审查的全阶段 | 任务创建时生成 `task_trace_id`，写入 `Task` 行 + 所有日志字段 + R1-R5 阶段 span 父子关系 |
| D3 | **错误无语义分类**：边界只有 HTTP status + 中文 message | 调用方无法程序化判因；前端只能字符串匹配 | 建立 `ErrorCode` 表（如 `task.conflict` / `merge.head_mismatch` / `approval.required`），信封加 `code`，errors.Is 可判 |
| D4 | **webhook 载荷无重放存储** | 线上 webhook 问题只能等下一次复现 | 落 `webhook_deliveries` 表（payload 摘要 + 签名校验结果 + 处理结果），提供 `POST /controlplane/webhook/:id/replay` |
| D5 | **无慢查询/慢阶段采样** | 性能回归靠 metrics 聚合，缺明细 | stage duration > 阈值时输出结构化慢日志（含 task_id/stage/model/tokens） |
| D6 | **service 0.40 / runner 0.44 覆盖率** | 运行时最大的两个面测试最薄 | 按行为套件补（参照 poller 15.5%→93.0% 的做法），不追行覆盖追分支覆盖 |
| D7 | 无 OpenAPI 产物 | 前端/第三方只能读 thrift + README | 由 IDL 生成 OpenAPI 3（hz 支持），进 CI 漂移门禁 |
| D8 | 前端零可观测 | 白屏/接口失败无上报 | ErrorBoundary + `unhandledrejection` + web-vitals 上报（可先打到自有 `/events` 或 console 采样） |

---

## 5. 前端「AI 味」诊断与目标设计语言

### 5.1 现状诊断（为什么它读起来像生成物）

前一轮已做过「去 AI 味」轻度清理（无 emoji 图标、无渐变文字、主题注释写明「无渐变/光晕装饰」），但残留与结构性问题仍在：

| # | AI 痕迹 | 证据 | 为什么像生成物 |
|---|---|---|---|
| A1 | **文档即幻觉**：README「视觉」段仍写「深空底 #070b14 + 星点层 + 径向极光 + 渐变描边统计卡 + 发光主按钮 + Space Grotesk + JetBrains Mono」 | 当前实现是 `#0b0f16`、系统字体、扁平卡、主题注释「无渐变」；`index.html` 无任何字体链接 | 生成式产物的典型特征：描述与实现漂移，无人回写 |
| A2 | **AI 紫仍在主题里** | `palette.violet #8b7cf6` → `colorInfo`（`theme.ts:14,32`）；`Agents.tsx:15` `Tag color="purple"` | 紫→青渐变是生成式 UI 的默认色味；且与自身注释「单一蓝色强调」矛盾 |
| A3 | **玻璃拟态当结构** | `.glass` `backdrop-filter: blur(10px) saturate(115%)` + 阴影（`global.css:56-73`），全站卡片基座 | 生成式 dashboard 默认容器；企业产品用实心表面 + 1px 边框 |
| A4 | **信息层级靠 opacity** | `opacity: 0.55/0.6/0.65/0.7` 当字级（`Dashboard.tsx:158,165`、`FixPush.tsx:275`、`Me.tsx:82`、`Invites.tsx:261`、`Approvals.tsx:206,209`） | 专业设计用字号/字重/色彩 token 分层，不用透明度压字 |
| A5 | **模板化 dashboard 骨架** | Dashboard = 4 张同款 StatCard + 统计卡 + 列表卡；Quality 又是一排 6 个 Statistic | 「admin 模板」默认形态；无趋势图/无对比/无 sparkline，却写「态势」 |
| A6 | **颜色三重来源** | `theme.ts palette` ↔ `global.css :root` 手工同步 ↔ TSX 30+ 硬编码 hex（`#888`、`#5c6f92` 等野值）；`rose` 两值（`#f07178`/`#fb7185`） | token 层形同虚设，等于没有设计系统 |
| A7 | **字号/间距无标尺** | `fontSize: 12` ×40、`23px` 标题、`11/13/14/15/16/17/18/26` 散落；margin 16/18/20 混用 | 无 type scale / space scale = 无节奏，一眼业余 |
| A8 | **默认 antd 皮肤** | 仅覆盖 11 个组件 token；Table/Form/Modal/Progress 全是 stock 暗色 | 视觉身份全靠 `.glass` 背景 = 「暗色 admin + 毛玻璃」 |
| A9 | **手搓已有组件** | 自制步骤圆点（`FixPush.tsx:264-271`）、自制列表行、自制 Loading splash | 生成式代码倾向手写而不组合 |
| A10 | **状态色无语义徽章体系** | 严重级在 Approvals 被压成 error/warning 二值（`Approvals.tsx:186-187`）；Tag 预设名混用 `green`/`success` | 严重级是审查产品最核心的视觉信号，必须是带文字的 Badge |

### 5.2 目标设计语言（已确认方向：明亮企业风）

> 定位：GitHub / Stripe 级别的**专业开发者工具工作台**——浅色为主基调，专业、干净、可打印；暗色跟随 `prefers-color-scheme`。

**六条设计原则**

1. **数据优先，装饰为零**：界面的目的是读报告、批审批、控推送，不是展示科技感。任何装饰性效果（毛玻璃/光晕/渐变/粒子/呼吸动画）一律删除。
2. **单一中性表面坡度 + 单一强调色 + 语义色**：中性 4-6 级（canvas → subtle → muted → default 边框），强调蓝一个，语义色只用于状态（成功/警告/危险/信息）与严重级。禁止紫青渐变。
3. **Token 是唯一事实源**：颜色/字号/间距/圆角/阴影/动效全部走 token；组件与页面**零裸值**（颜色字面量、fontSize px、magic 间距一律不得出现在 TSX）。lint 强制。
4. **层级靠排版，不靠透明度**：4-6 级字号标尺（12/13/14/16/20/24）+ 字重 400/500/600 + `tabular-nums` 用于指标；禁止用 opacity 压出「次要信息」。
5. **密度与扫描性**：真实表格（粘性表头、列对齐、行 hover），严重级用带文字的 Badge（不是色点），状态用 Badge/Tag + 文字；卡片只用于真正独立的信息块。
6. **可达性是底线**：`:focus-visible` 焦点环、可键盘操作的行/按钮、对比度 ≥4.5:1（正文）/3:1（大字）、`prefers-reduced-motion` 关动画、语义化标题层级。

**Token 骨架（本轮落地）**

```
color:     canvas / surface / surface-subtle / border / border-muted
           text / text-muted / text-subtle
           accent / accent-subtle          (唯一强调色)
           success / attention / danger / info  (含 -subtle 变体)
           severity: critical / high / medium / low / info
type:      12 / 13 / 14 / 16 / 20 / 24 px  +  weights 400/500/600  +  mono 栈
space:     4 / 8 / 12 / 16 / 20 / 24 / 32 / 40 / 48
radius:    4 / 6 / 8 / 12（12 仅 modal）
shadow:    xs / sm / md（仅浮层用，卡片不用阴影分层）
motion:    120 / 180 / 240 ms，ease-out，仅 transform/opacity
```

双主题语义映射：同一 token 名在 light/dark 各有一套取值，组件只写语义名。dark 由 `prefers-color-scheme` 驱动，不引入主题分叉组件。

### 5.3 前端工程门禁（本轮补齐）

| 门禁 | 现状 | 目标 |
|---|---|---|
| 类型 | strict TS ✅ | 保持 + 消灭 `useState<any>` / `catch (e: any)`（改 `unknown` + `ApiError` 收窄） |
| lint/format | 无 | ESLint（typescript + react-hooks + jsx-a11y）+ Prettier，CI 卡口 |
| 魔法数字 | 220 处 inline style | 零裸色值/零裸字号/零裸间距（layout 的 flex/gap 可留 inline 但走 token 变量） |
| 错误边界 | 无 | 路由级 + 组件级 ErrorBoundary + `unhandledrejection` |
| 文档 | README 幻觉 | 重写 README 对齐实现 |
| 测试 | 0 | 本轮先上 vitest + 关键纯函数/词表测试；e2e/视觉回归进路线图 |

---

## 6. 功能扩充演进路线

### 阶段 F1（P0，2-3 周）—— 协作 UX 基本盘

- **F1.1 增量重审与 finding 生命周期**（G1）：`Finding.anchor_sha` + staleness 状态机 + 报告增量段。
- **F1.2 Checks API 注解化**（G2）：check-run 输出（结论 + annotations），合并资格门消费。
- **F1.3 建议采纳回流**（G3）：suggestion accept/reject 归因 → finding resolution 状态机 → 学习环原料。
- **F1.4 出站事件订阅**（G4）：签名 webhook（task/finding/approval 事件）+ 重试 + 死信 + 重放。

验收：一个 PR 推 3 次 commit，报告能回答「这次只看了什么新东西、哪些旧意见已被修复、哪些已过期」；GitHub 上能看到 check run 而不只是评论。

### 阶段 F2（P1，3-4 周）—— 信任与效率

- **F2.1 Learnings 透明面**（G5）：可查询 + 管理员审批 + 作用域（org/路径）。
- **F2.2 dryRun eval API + 质量指标面**（G6）：`dry_run` 任务模式 + findings 解析率 + F2/成本口径进 `/metrics`。
- **F2.3 effort 分档**（G7）：`low|standard|strict|adaptive`，adaptive 按 PR 体量/风险。
- **F2.4 commit 级批准贴标**（G8）：`argus/approved@<sha>`，head 变更自动撤回。

### 阶段 F3（P2，4-6 周）—— 企业化与生态

- OIDC SSO（G10）→ 审计查询面（G11）→ CODEOWNERS 路由（G12）→ 工单双向回写（G13）→ 插件版本化（G14）。

---

## 7. 整体重构路线图

### R0（本轮执行）—— 前端设计系统 + 去 AI 味整体重构

**范围**：argus-frontend 全量（27 文件 / 5.4k 行）。

1. **Token 地基**：`tokens.ts` 单源（色/字/间/圆/影/动）+ light/dark 语义映射 + `theme.ts` antd 双主题 + `global.css` 改为消费 CSS 变量。
2. **去装饰**：删 `.glass` 毛玻璃、删 pulse 呼吸、删 fadeUp 入场、删 `opacity` 层级、删全部裸 hex/violet。
3. **排版与密度**：引入字号/间距标尺；`StatCard` → 专业 KPI 组件（无图标色块、tabular-nums、可选对比值）；严重级 → 带文字 Badge；表格统一 `scroll.x` + 一致 pageSize + 设计过的空态/错误态/骨架。
4. **消重复**：深链加载 ×5、坐标选择栏 ×5、权限双横幅 ×3 → 抽 `useDeepLink` / `ScopePickerBar` / `PermissionGate`。
5. **工程门禁**：ESLint + Prettier + CI 卡口；`any` 清零（stats/usage 补类型）；路由级 ErrorBoundary；README 重写对齐实现。

**验收**：`tsc` 零错误、`eslint` 零警告、`vite build` 通过、TSX 中零裸色值/零裸 fontSize、双主题（浅色主基调 + 系统暗色）在 15 个页面全部可读、README 与实现一致。

### R1（P1）—— 前端测试与协作 UX 落地

- vitest + Testing Library（词表/归一化函数/关键交互）；Playwright e2e（登录→审查→审批→确认合并/推送，含纯键盘通过）；视觉回归（Storybook + 截图对比，light/dark 双主题）。
- F1.1-F1.4 功能落地（见 §6）。

### R2（P1）—— 后端调试面补强

- D1 pprof（独立端口 + Bearer + 默认关）→ D3 错误码表 → D2 任务级 trace 根 → D4 webhook 重放 → D5 慢阶段采样 → D6 service/runner 行为套件 → D7 OpenAPI。

### R3（P2）—— 企业化

- F3 阶段功能（SSO/审计面/CODEOWNERS/工单回写/插件版本化）。

### 附：风险与克制

- **不拆微服务**（roadmap.md 已裁定：模块化单体），本轮不做架构重组，只做前端重构 + 诊断结论落地；
- **不动 thrift 契约**除非实施 F1/F2 功能；IDL 变更需走 hz 漂移门禁；
- **前端双主题不引入主题分叉组件**，只做语义 token 映射；
- **不为假设需求设计**：e2e/视觉回归在 R1 做，本轮不空转测试脚手架。

---

## 附录 A：业界文档来源

- GitHub Copilot code review：[overview](https://docs.github.com/en/copilot/concepts/agent-capabilities/agent-powered-workflows-and-operations/code-review) · [configure](https://docs.github.com/en/copilot/how-tos/copilot-on-github/set-up-copilot/configure-code-review) · [excluded files](https://docs.github.com/en/copilot/reference/review-excluded-files)
- CodeRabbit：[overview](https://docs.coderabbit.ai/guides/code-review-overview) · [configuration](https://docs.coderabbit.ai/configuration) · [learnings](https://docs.coderabbit.ai/knowledge-base/learnings) · [admin](https://docs.coderabbit.ai/management)
- Greptile：[key features](https://www.greptile.com/docs/code-review/key-features) · [custom standards](https://www.greptile.com/docs/code-review/custom-standards) · [nitpickiness](https://www.greptile.com/docs/code-review/controlling-nitpickiness) · [eval CLI](https://www.greptile.com/docs/code-review/evaluate-with-cli) · [memory](https://www.greptile.com/docs/how-greptile-works/memory-and-learning)
- Qodo 2.x：[core capabilities](https://docs.qodo.ai/core-concepts/qodo-platform-core-capabilities) · [code review](https://docs.qodo.ai/code-review) · [finding anatomy](https://docs.qodo.ai/code-review/comment-anatomy) · [requirement gaps](https://docs.qodo.ai/code-review/view-requirement-gaps-in-findings) · [approval workflows](https://docs.qodo.ai/governance/set-up-approval-workflows) · [integrations](https://docs.qodo.ai/integrations) · [on-prem](https://docs.qodo.ai/on-prem)
- GitLab Duo：[code review](https://docs.gitlab.com/user/gitlab_duo/code_review/) · [instructions](https://docs.gitlab.com/user/gitlab_duo/customize_duo/review_instructions/) · [agentic flow](https://docs.gitlab.com/user/duo_agent_platform/flows/foundational_flows/code_review/)
- Cursor BugBot：[docs](https://cursor.com/docs/bugbot)
- Graphite Diamond：[overview](https://graphite.com/docs/ai-reviews) · [comments](https://graphite.com/docs/ai-review-comments) · [customization](https://graphite.com/docs/ai-review-customization)
- Ellipsis：[code review](https://www.ellipsis.dev/docs/code-review)
- Bito：[product](https://bito.ai/product/ai-code-review-agent/) · [key features](https://docs.bito.ai/ai-code-reviews-in-git/key-features)
- Sonar：[AI Code Assurance](https://docs.sonarsource.com/sonarqube-cloud/standards/ai-code-assurance/overview/) · [AI capabilities](https://docs.sonarsource.com/sonarqube-cloud/ai-capabilities)
- AWS：[CodeGuru Reviewer availability change](https://docs.aws.amazon.com/codeguru/latest/reviewer-ug/codeguru-reviewer-availability-change.html) · [Q for GitHub](https://docs.aws.amazon.com/amazonq/latest/qdeveloper-ug/amazon-q-for-github.html)
- 评测口径：[CodeReviewBench](https://www.codereviewbench.com/leaderboard)（F2 口径 / $/PR / $/bug）
- 设计与工程基线：[WCAG 2.2](https://www.w3.org/TR/WCAG22/) · [WAI-ARIA APG](https://www.w3.org/WAI/ARIA/apg/) · [Core Web Vitals](https://web.dev/articles/vitals) · [Design Tokens](https://www.designtokens.org/) · [Playwright](https://playwright.dev/) · [Testing Library](https://testing-library.com/)

## 附录 B：本报告引用的仓内位置（抽样）

- 后端：`architecture-policy.yaml`、`ARCHITECTURE.md`、`coverage-baseline.json`、`internal/effect/{effect.go,push_resolver.go}`、`internal/workflow/requirement/{doc.go,compliance.go,verdict.go}`、`internal/dispatch/`、`internal/poster/poster_inline.go`、`runner_impl_fixpush.go`、`runner_fixpush_confirm.go`、`service_impl_webhook.go`、`main.go`（trace/metrics/recovery 管道）、`docs/design/{roadmap,tech-debt}.md`
- 前端：`src/theme/{theme.ts,global.css}`、`src/api/client.ts`、`src/components/{AppLayout,Widgets}.tsx`、`src/pages/*.tsx`、`README.md`、`.github/workflows/ci.yml`、`vite.config.ts`、`tsconfig.json`

---

## 8. 落地进度（施工回写，2026-11-28）

> 本章随实施回写，与前文的「差距清单」一一对应。状态：✅ 已闭环并验收 / 🚧 进行中 / ⬜ 未开工。

### 8.1 已闭环

| 项 | 原评级 | 现状 | 验收证据 |
|---|---|---|---|
| **前端整体重构**（§5 设计语言 + §7 R0） | 设计 4/10 | ✅ 明亮企业风 token 单源，15 页/5 组件全量转换 | 五道 CI 门禁全绿；双主题 Playwright 逐页实测 |
| **前端 a11y 焦点环**（WCAG 2.4.7） | 缺失 | ✅ antd v6 Select/AutoComplete 补可见焦点环 | `check-focus-ring.js` 14/14 焦点位全绿 |
| **前端错误可见性** | toast-only | ✅ `LoadError` 常驻错误条 + 重试，接到任务/意见/审批 | 500 注入显示红条+重试 |
| **前端会话健壮性** | 429 即登出 | ✅ 仅 401 销毁会话；瞬时故障保留登录态并给重试 | 12 连跳不再掉线 |
| **D1 pprof** | 无 pprof | ✅ 独立监听 + 可选 Bearer + 默认关 | 401/200 双向验证，heap/goroutine 采样可读 |
| **G1 finding 增量重审生命周期** | 5/10 | ✅ `anchor_sha` + `staleness`（open\|stale），每轮确定性对齐 | 3 条生命周期单测全绿；`/findings` 透出 `staleness`/`anchor_sha`/`counts.stale`；前端「本轮未复现」徽章 + 计数卡 |

**G1 的语义边界（刻意保守，写进代码注释）**：只判定「本轮复现/未复现」，**不判定「已修复」**——未复现也可能不在本轮 diff 范围内，标为「待人工确认」。只跟踪 `status=open` 行（suppressed 行不进 seen，跟它会恒为噪音）。当前是 PR 级对齐；「只让 diff 内文件的意见失效」的文件级细化是下一步（需把 diff 文件集传进 Merger）。

**过程中的真缺陷（架构门禁抓到，已修）**：GORM 链式复用污染 builder（`base.Where()` 二次叠加导致 `IN`/`NOT IN` 并存永不命中）；`config_types.go` 超 400 行阈值；词表字面量手抄；裸 `go func()` 违反 `async.GoSafe` 纪律；`obs` 包依赖未在 `architecture-policy.yaml` 登记。

### 8.2 追平业界轮（第二轮施工，全部差距项）

| 项 | 状态 | 交付要点 |
|---|---|---|
| **G2** Checks API 注解化 | ✅ | `internal/platformcheck`：verdict→conclusion / severity→annotation 映射，三级降级链（check run → commit status → 只回帖），effect 至多一次；已接进 runner 回帖后 |
| **G3** 建议采纳回流 | ✅ | `FindingPrint.Resolution`（addressed/ignored）+ 保守归因（旧意见文件被改 + 本轮未复现 → addressed）；已接进 Merger 收尾；`/findings` 透出 + counts |
| **G4** 出站 webhook | ✅ | `internal/webhookout`：订阅 CRUD / HMAC-SHA256 签名 / 1m-5m-30m-2h-6h 退避 / 死信 / 人工重投 / 管理路由 |
| **G5** Learnings 透明面 | ✅ | 读侧过滤 + 审批（approved/rejected）+ 溯源 + 降噪消费过滤投影（rejected 不再参与）；`/learnings` 三路由 |
| **G6** dryRun 评测 | ✅ | `Task.DryRun`：分析照跑/结果照存，零外部副作用（不回帖不更新标记不上报不贴标）；**API 面已接线**：`CreateTaskRequest.dry_run`（建任务原子落列）+ `POST /controlplane/tasks/dry-run`（pending/running 置/清、终态 409）+ `argus_llm_cost_usd_total` 成本指标（钩子拆 prompt/completion + `ARGUS_LLM_COST_*_PER_1K` 单价注入） |
| **G7** effort 分档 | ✅ | `low/standard/strict/adaptive` + 词表校验 + 预算倍率（0.5/1/2）+ 采样数（strict=2） |
| **G8** commit 级批准贴标 | ✅ | `platformlabel.argus/approved` 跟提交走，head 变更即摘；幂等贴/摘 |
| **G11** 审计查询面 | ✅ | `control_plane_audits` 旁路持久化（`s.audit` 收口 chokepoint，10 处直呼点全迁入）+ `GET /audit`（动作/时间过滤，admin 档）+ 行为套件 |
| **G12** CODEOWNERS 路由 | ✅ | `internal/codeowners`（git 语义：最后匹配行胜出、`**` 跨段）+ runner 平台 blob 读取（常规三路径）+ 变更路径归属落任务 artifacts（`codeowners` 键）+ `GetTaskResponse.artifacts` 透出 |
| **G14** 插件版本化 | ✅ | `AgentDecl.version` → `AgentManifest` → `GET /agents` DTO 链路已通；`plugins.example.yaml` 补词表示范（改行为/词表时递增） |
| **D2** 任务级 trace 根 | ✅ | `Task.TraceID` 铸一次跨重试复用 → ctx → 日志/阶段/慢日志；`/tasks/:id/stages` 透出 |
| **D3** 错误码表 | ✅ | `internal/errcode` 名字↔整数双轨（1e4/2e4/3e4/4e4/5e4/6e4/7e4 分段）+ HTTP 映射；鉴权面已接 |
| **D4** 入站载荷重放 | ✅ | 留痕（含签名失败）+ 读侧 + 血缘 + 幂等判定 + **完整重放**（`ReplayInboundPayload` 原样重投处理入口，EventID 幂等拦重复建任务；`POST /controlplane/webhook/payloads/:id/replay`） |
| **D5** 慢阶段采样 | ✅ | `ARGUS_SLOW_STAGE_THRESHOLD`（缺省 60s，负数=关）超阈值结构化留痕，带 trace 根 |
| **D6** 行为套件 | ✅ | 新增 30+ 组测试（错误码契约/贴标生命周期/慢阶段阈值/effort 映射/学习环读写与审批/出站签名与重试与死信与路由处理器/入站存储/trace ctx）；**覆盖率 ratchet 通过**（global 0.714 ≥ 基线 0.712，新包全部 ≥0.70） |
| **D7** OpenAPI 产物 | ✅ | `scripts/openapi-gen`（纯标准库 thrift 子集解析）→ `docs/api/openapi.yaml` + `make openapi-gen` + 漂移门禁脚本；**CI `openapi-drift` job 已挂**（`.github/workflows/test.yml`，与 idl-drift 同形） |
| **D8** 前端错误上报 | ✅ | `POST /telemetry/client`（免鉴权：白屏/登录前故障最有价值；16KB 上限 + 字段脱敏 + `argus_client_errors_total{kind}` 计数 + `argus.client_error` 结构化日志）+ 前端 `src/telemetry.ts`（window.error/unhandledrejection/资源加载 + ErrorBoundary 接入，客户端节流 20 条/分钟，keepalive 送卸载途中的错误） |

**门禁终态**：`make arch` blocking=0 / thresholds=0；`make cover` coverage ok（global=0.714）；`go test ./internal/... ./test/arch/` **71 包全绿零失败**；gofmt / go vet 干净。

**施工中被门禁抓出并修掉的真问题**：GORM 链式复用导致 `IN`/`NOT IN` 并存永不命中；「鉴权未配置=503」被误并进「未认证=401」；`InitSlowStage(-1)` 关不掉已开启的采样；`StartPprof` 对 nil logger 会静默不起监听；`config_types.go` 超行数阈值；词表字面量手抄；裸 `go func()`；两个新包漏登记架构策略。

### 8.3 下一步（按报告优先级）

- **P0 残余**：✅ G2 Checks API 注解化 · ✅ G3 建议采纳回流 · ✅ G4 出站 webhook 签名订阅
- **P1**：✅ G5 Learnings 透明面 · ✅ G6 dryRun eval API + F2/成本口径 · ✅ G7 effort 分档 · ✅ G8 commit 级批准贴标
- **调试面残余**：✅ D2 任务级 trace 根 · ✅ D3 错误码表 · ✅ D4 webhook 载荷重放 · ✅ D5 慢阶段采样 · ◐ D6 service/runner 覆盖率（套件在，两包基线仍垫底）· ✅ D7 OpenAPI + CI 门禁 · ✅ D8 前端错误上报
- **F3 企业化**：✅ G11 审计查询面 + 前端审计页（AuditLog 挂 `/audit` 路由，listAudits/exportAuditsBlob 对 `/console/audits{,/export}`，read_audit 权限把关）· ✅ G12 CODEOWNERS 路由（**通知/指派集成待做**：owners 已落任务 artifacts）· ✅ G14 插件版本化 · ⬜ G10 OIDC SSO · ⬜ G13 工单双向回写
- **架构重构**：转发壳合并（326 个壳 + ctx 非首参）· Runner/Service 上帝结构拆分 · mergeConfirm 等 4 个超大函数 · 前端 vitest/Playwright 测试起步
