# Review Intelligence V15 设计稿（Harness Benchmark / Bot 质量评测 / 误报反馈 / 风险路由）

- 日期：2026-12-28
- 状态：定稿，批次 1（Benchmark + 指标出口）与批次 2（误报反馈 + 风险路由）实施中
- 关联：总纲 [#148](https://github.com/yi-nology/argus-service/issues/148)、本票 [#350](https://github.com/yi-nology/argus-service/issues/350)
- 上游：北极星 `docs/superpowers/specs/2026-12-15-review-platform-north-star.md`（质量飞轮）、
  V13 `docs/superpowers/specs/2026-12-08-review-workflow-v13-design.md`（风险路由/步骤预算）、
  V13.4 `docs/superpowers/specs/2026-12-11-review-policy-versioning-design.md`、
  `eval/EXPERIMENTS.md`、`internal/evalq` 指标单源、`internal/obs/evalmetrics.go` 出口

## 1. 问题与定位

北极星轴心 3（质量飞轮）要求控制台能回答「审查质量变好了吗、成本花在哪」。
当前已有：
- golden verdict 命中率（`eval/golden` → `make eval-real`）与 `argus_eval_*` 指标；
- 基准集评测（`eval/baseline` + `internal/evalq`：Precision/Recall/F1/干净样例误报率/Unlabeled）；
- V13 风险路由（`when.min_impact_risk`）与步骤 token 预算（`limits.max_tokens_per_step`）；
- 误报抑制（`/findings/suppress`）与知识库回流，但**没有结构化的真实人工标注账本**，
  也无法把「哪个 Harness/模型/Bot 更准、更便宜、更少误报」变成可复现对比与选择策略。

V15 交付一条最小可信闭环：
**固定数据集 → 多 Harness 可复现对比（质量/成本/时延）→ 指标出口 → 人工误报/采纳标注入库 →
标注进入 Bot 质量统计与风险路由 → 带解释地选择候选 Bot / 性能参数，无历史时回落默认行为。**

不做（见 §9）：不押注厂商 benchmark、不改 R5 真值表、不做 LLM 自主路由、不让指纹/标注跨租户可见。

## 2. 数据集口径

数据集三个来源，统一归一为 `evalq.Case`（指标计算与已有基准集单源）：

| 来源 | 形态 | 入库位置 | 说明 |
|---|---|---|---|
| 历史缺陷 | 结构化 case（`must_find` 带 `file/kind/severity`） | `eval/intel/cases.yaml` | 每条形如一条已裁决 MR/缺陷场景，`source` 标注出处与改写关系（不得把合成夹具冒充现网 MR） |
| 人工标注 | `feedback_annotations.json`（`case_id/finding/bot/harness/model/label/annotator/note`） | `eval/intel/feedback_annotations.json` | 真实人工反馈的离线导出/归档；与线上反馈表同词表 |
| golden 场景 | `eval/golden/*.yaml` | 复用现有目录，不复制 | 通过 `LoadGoldenCases` 读取 `name/pr/expect.verdict/changed_files`；golden 的 `must_find/must_not_find` 是报告文案断言而非真实 `Finding.Kind` 金标准，不进入 finding 级评分（派生 case 标 `VerdictOnly`，只参与 verdict 指标）；`skip_real: true` 的夹具不计入 |

装载与可复现约定：
- **幂等排序**：cases 按 `id` 升序、annotations 按 `(case_id, bot, harness, model, file, kind, label)` 升序，
  Harness 配置按 `name` 升序；case id 重复、label/verdict 词表外、缺 diff 一律报错（fail-closed）。
- **数据摘要**：`Dataset.Digest = sha256(canonical JSON(cases+annotations))` 写入报告；
  只有 digest 相同的两次对比才可直接比较（防止「换夹具当提升」）。
- **人工标注词表**：`false_positive` / `true_positive` / `by_design` / `unclear`；
  误报率计算只把 `false_positive` 计 FP、`true_positive` 计 TP，其余计 Other 并在报告中显式计数。

## 3. 指标定义

所有质量指标复用 `internal/evalq` 的 `ScoreResult` / `Score`（单源，不另造口径）：

| 维度 | 指标 | 定义 |
|---|---|---|
| 质量 | Verdict 命中率 `verdict_accuracy` | 实际 verdict 与金标准一致 / 总 case 数 |
| 质量 | Precision（受限标注口径） | TP/(TP+FP)；非 clean 未匹配且非禁报的多报计入 Unlabeled 而非 FP |
| 质量 | Recall | TP/(TP+FN) |
| 质量 | F1 | 2PR/(P+R) |
| 质量 | 漏检率 `miss_rate` | FN/(TP+FN) |
| 误报 | 干净样例误报率 `clean_case_fp_rate` | 有 FP 的干净样例数 / 干净样例数（样例单位） |
| 误报 | 反馈误报率 `feedback_fp_rate` | 人工标注 FP /（标注 TP+FP）；来自 `feedback_annotations.json` / 线上反馈表 |
| 成本 | `total_tokens` / `total_cost_usd` / `avg_cost_usd` | 单 case 执行 outcome 汇总，平均成本 = 总成本 / case 数（含出错 case，出错计 0 成本但计入分母） |
| 时延 | `avg_latency_ms` | 单 case 执行时延均值（ms），同样含出错 case |
| 证据等级 | E0–E3 不降级 | Benchmark 只消费 findings 的 `file/kind/severity` 与 verdict；真实链路适配器必须保留
  findings 既有证据字段（见 `internal/domain` 证据等级契约），**无证据锚点的 finding 不因命中 kind 而获额外奖励心理**；
  证据等级分布由既有报告/运行链路输出，不在 benchmark 另造等级词表。 |

Bot 维度：报告 `bots[]` 按 `(bot, harness, model)` 聚合，字段含
`cases / verdict_accuracy / precision / recall / f1 / fp_rate(clean_case_fp_rate) /
false_positives / unlabeled_count / avg_cost_usd / avg_latency_ms /
feedback_true_positive / feedback_false_positive / feedback_fp_rate`。
若 Harness 配置未显式填 `bot`，回退为该配置 `name`（保证 Bot 维度恒有行，不混桶）。

指标出口（`internal/obs/evalmetrics.go`，全部注册进 `metrics.Registry`，`/metrics` 同面可见）：
- 既有 `argus_eval_*`（golden verdict/clean/fp，标签 `model,route`）保持不变；
- 新增 `argus_eval_bot_*`（标签 `bot,harness,model`）：`cases_total / verdict_accuracy / precision /
  recall / f1 / fp_rate / avg_cost_usd / avg_latency_ms / feedback_fp_rate`；
- 新增 `argus_eval_intel_report_timestamp_seconds`（报告生成时间，抓取侧判停跑）；
- 由 `RefreshIntelReport(path)` 从 benchmark 报告 JSON 刷新（每次整体 Reset，旧 Bot 序列不残留），
  `ARGUS_INTEL_REPORT_PATH` 默认 `eval/results/intel-latest.json`；文件缺失/未跑评测属常态，静默跳过。

## 4. 实验设计（≥2 Harness/模型可复现对比）

1. **固定变量**：同一 `Dataset.Digest`、同一 case 顺序、同一时钟（报告 `generated_at` 可注入用于测试）、
   串行执行（与 eval-real 一致，避免限流/并发噪声）；对比矩阵至少 2 个 `HarnessConfig`
   （`name/harness/model/bot/params`），参数快照写入报告。
2. **执行器注入**：`reviewintel.Executor` 为唯一真实调用接入点：
   - 离线/CI：确定性 stub executor（测试与 fixture）；
   - 实时：适配器将现有 plugin/harness/eval 入口包装成 `Executor`（复用 `evalq.Reviewer` 形态，
     `ExecutorFromReviewer` 提供函数式适配），不在包内直连任何 LLM 客户端（保持 `evalq` 同款 L0 纪律，
     评测变异不影响在线链路）。
3. **报告产物**：JSON（机器可读：`schema_version/generated_at/dataset/dataset_digest/cases/mode/
   harnesses[]/bots[]/feedback`，`harnesses[].cases[]` 逐案结果与 `error`）+ Markdown 摘要
   （总表 + Bot 表 + 人工反馈表 + 逐案明细），示例入库 `eval/intel/example-report.{json,md}`。
4. **执行入口**：`make eval-intel`（= `go test ./test/reviewintel/ -count=1 -v`）；测试对固定场景断言
   「同数据集 + 两种 Harness 两次运行 JSON 字节一致」「指标可断言」「输入顺序变化不改报告」。
5. **复现与拍板纪律**（沿用 EXPERIMENTS.md）：
   - 同一配置至少两轮跑批，结果必须带 digest 才可横向比较；
   - 仅当候选在固定 digest 上质量显著提升（≥ 1 个 case 等级或同一指标跨两轮复现）且
     干净误报率不上升，才允许调整默认选择；
   - 注入类场景 verdict 误升 approve 为一票否决（与既有 golden 红线一致）；
   - 任何默认策略变更以 PR 附 `eval/intel/example-report.json` 同口径前后对比。

## 5. 误报反馈闭环

存储表 `finding_feedbacks`（tenant_id 第一列并进唯一索引首列，走既有租户回调）：
`id, tenant_id, platform, owner, repo, number, task_id, finding_fp, bot, harness, label, note,
annotator, created_at, updated_at`；唯一键 `(tenant_id, platform, owner, repo, finding_fp)`
（同一意见再次标注 = 更新，保留一行账本）。三面同步：AutoMigrate + `deploy/migrations/schema.sql` +
`purgeTargets`（租户退订物理清理）。

HTTP API（手挂路由，与 G3/G5 手挂面同档，授权门登记 `HandRouteList`）：
- `POST /feedback`：upsert 标注，body `{platform, owner, repo, number?, task_id?, fingerprint/finding_fp,
  bot?, harness?, label, note?}`；admin 档 + 仓库维度 `Authorize`，非法 label/坐标 400，越权 403；
- `GET /feedback`：按 `platform/owner/repo`（必填）+ `label/bot/harness/limit` 查询，返回
  `items + summary`（按 bot/harness/label 聚合）；read 档 + 仓库维度 `Authorize`；
- `DELETE /feedback/:id`：按记录解析仓库坐标后 admin 档 + `Authorize`，不存在 404。
审计：写/删落 `feedback.submitted` / `feedback.deleted`（含 platform/owner/repo/fp/label/token_fp）。
scope 由 `requiredRegistrationScope`（`/feedback` 读=read、写=admin）收口，矩阵行登记 `AuthzGateRepo`。

消费面：
1. 报告/指标：离线标注文件进入 benchmark `feedback` 段与 `bots[].feedback_*`，经 obs gauge 暴露；
   线上反馈经 store 聚合（`SummarizeFindingFeedback`）供风险路由合并统计；
2. 风险路由：`reviewintel.Stats` 支持 `FeedbackTP/FeedbackFP`，候选评分可按 `FeedbackWeight`
   把人工标注误报率混入 FP 分量。

## 6. 风险路由与成本-准确率优化

复用 V13 风险路由与预算面（不另造一套）：
- `when.min_impact_risk` 仍是步骤是否参与的硬门（未知风险 fail-open）；
- `limits.max_tokens_per_step` / 任务级 token 预算仍是成本硬约束；
- V15 在其上增加**候选 Bot 选择策略**（`Step.candidates` + `Step.route_policy`，缺省不配置时
  行为与原 `Step.bot` 完全一致，向后兼容）。

策略输入：
- 历史统计 = benchmark 报告 `bots[]`（`ARGUS_INTEL_REPORT_PATH`，可选）+ 线上反馈表聚合
  （按 bot/harness 合并 TP/FP）；
- 影响面风险等级 `low|medium|high`（V13-c 已有 `impactRiskFromArtifacts`）。

评分（确定性、可解释）：
1. 统计匹配：候选 `bot` 匹配 `stats.bot`（可选 harness 细化）；多条统计按 `cases` 加权聚合；
   `cases < min_cases`（默认 1）视为无历史。
2. 硬过滤（可配置）：`max_cost_usd > 0` 时排除 `avg_cost_usd > max_cost_usd`；
   `min_accuracy > 0` 时排除 `verdict_accuracy < min_accuracy`。
3. 分量：`accuracy=verdict_accuracy`；`fp = (1-fw)*clean_case_fp_rate + fw*feedback_fp_rate`（有反馈标注时）；
   `cost = minPositiveCost/avg_cost_usd`（0 成本记 1）；`latency = minPositiveLatency/avg_latency_ms`。
4. 权重：基础权重 `weight_accuracy/weight_false_positive/weight_cost/weight_latency`（缺省
   0.55/0.30/0.10/0.05）；风险档覆盖：`high` 提升准确率/误报权重、`low` 提升成本/时延权重
   （`RouteConfig.RiskWeights`，生效权重写回 `Decision` 供解释）。总分按权重和归一。
5. 排序与回退：总分高者胜，同分保持候选顺序（`bot` 在首位 = 默认候选）；全部候选被过滤、
   或无任何可用历史时，回落默认候选并标 `fallback=true` + 原因。
6. 解释：`Decision{Selected, Fallback, Reason, Score, Ranked[]}` 含逐候选分量、排除原因；
   runner 将选中 Bot 写入步骤计划摘要与 artifact，任务报告/日志可追溯。

调参口径：只在固定 digest 上调整权重/阈值；以「高风险场景不漏检、低风险场景控成本」为目标，
不针对单个 case 调参；默认权重与风险矩阵的变更必须附带 `eval/intel` 前后报告与跨两轮复现结果。

## 7. 权限、租户与审计边界

- **租户**：所有新表/查询走 tenant callback；benchmark digest/文件不跨租户共享写入；租户退订由
  `purgeTargets` 物理清理；API 写入的租户由 ctx（token 声明）决定，不信任 body。
- **仓库维度**：feedback API 读/写/删全部 `Authorize`（token 仓库约束 + allowlist），越权 403；
  benchmark/风险统计只读离线文件与同租户存储，不返回跨租户行；报告 API（如后续暴露）必须承接
  `AuthorizeRowFilter`。
- **鉴权档位**：feedback 读=read、写/删=admin；路由矩阵 + `requiredScope` 双登记，
  匿名探针（`TestAuthzProbeHandRoutes`）与注册对账（`TestHandRoutesRegisteredExactly`）覆盖新路由。
- **审计**：feedback 写/删落 `s.Audit.Log`；不新增破坏性公共 API，全部为新增兼容面。

## 8. 批次与验收映射

| 验收项（#350） | 批次 | 代码/产物 | 测试 |
|---|---|---|---|
| V15 设计稿 | 1 | 本文件 | 评审 |
| 可复现对比 ≥2 Harness | 1 | `internal/reviewintel`（dataset/benchmark/report）、`eval/intel`、`make eval-intel` | `internal/reviewintel/*_test.go`、`test/reviewintel` |
| Bot 质量评测 + 指标出口 | 1 | `internal/obs/evalmetrics.go` 扩展、`RefreshIntelReport`、bootstrap ticker、`ARGUS_INTEL_REPORT_PATH` | `internal/obs/evalmetrics*_test.go` |
| 误报反馈闭环 | 2 | `internal/storage/finding_feedback` + schema.sql + purgeTargets、`internal/service/service_feedback*`、手挂路由 + 鉴权矩阵 | storage/service 单测 + e2e HTTP 契约/越权测试 |
| 风险路由与成本-准确率优化 | 2 | `internal/reviewintel/routing.go`、`reviewflow.Step.candidates/route_policy`、runner 计划期选择 | `internal/reviewintel/routing_test.go` + runner 计划测试 |
| 权限与租户边界 | 2 | 授权矩阵/scope/Authorize/审计 + 租户隔离 | e2e 跨仓/跨租户 + 匿名探针 |

## 9. 风险与不做项

- **不做**：LLM 自主选路、prompt/preset 军备赛、跨租户共享反馈样本、以意见数量论成效、
  修改 R5 真值表/证据等级语义、引入第三方依赖。
- **风险**：benchmark 夹具过拟合 → 固定 digest + 两轮复现 + 新旧报告并附；标注稀疏/偏差 →
  `min_cases` 门限与回落默认、反馈权重可配置且默认保守；成本统计失准 → 报告记录 tokens/cost
  来源（executor 回填），测试用固定值断言，线上成本仍以既有 cost 账为准。
- **兼容**：未配置 `candidates` 的工作流、未部署反馈表/报告文件的环境行为与原版一致
  （无历史 = 回落默认候选/原选择面，报告缺失 = 静默跳过指标刷新）。
