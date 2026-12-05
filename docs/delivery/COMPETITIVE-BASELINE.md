# Argus 量化竞争力基准（交付口径）

> 本文回答「拿什么数字证明 Argus 有竞争力」：每个数字的出处、复核命令和证据状态。
> 功能对标矩阵见 [工程差距分析](../design/engineering-gap-analysis.md)（不重复），能力现状见
> [能力矩阵](CAPABILITY-MATRIX.md)。数字只写盘上可复核的；没测的一律标「未测」，不造数。

## 1. 差异化主线

**带证据报告 + 受控写 + 审批票治理链 = 可审计的 AI 代码变更治理。**

竞品三大类的边界：读-only 评论类（CodeRabbit 等）产出建议、不落写、无审批；
测试生成类（Qodo Cover）只管测试缺口；深度审查类（Greptile）读面深但仍止步评论。
Argus 的主张是把「发现 → 证据 → 预览 → 确认 → 审批 → 合并」做成一条有留痕的治理链：

| 主线 | 机制 | 与其他类别的分界 |
|---|---|---|
| 带证据报告 | AC 逐条 `file:line` 证据，无证据降级 unverifiable（R1–R5）；Evidence 标注 verified/存疑/未验证 | 评论类给出建议但不要求逐条证据 |
| 受控写 | patch-plan → preview → confirm，fail-closed 七条合并门（auto-merge-gate） | 评论类只读不写；写侧产品缺预览/确认两段 |
| 审批票 | external-approval 审批票持久化（external_approval_tickets），无票闸门保持关闭 | 审批是产品面能力而非 CI 脚本约定 |

## 2. 量化基准表

| # | 指标 | 当前值 | 出处（可复核） | 证据状态 |
|---|---|---|---|---|
| 1 | golden 评测夹具 | 68 条（含 10 条 `skip_real`，真实模式分母 58） | `ls eval/golden/*.yaml`；`grep -l skip_real eval/golden/*.yaml` | 已测可复核 |
| 2 | baseline 多语言场景 | 4 语言 × 11 案例 = 44（go/java/jsts/python） | `eval/baseline/*.yaml` 逐文件计数 | 已测可复核 |
| 3 | golden harness 子测试 | 70 子测试全过（证明评测链正确，不等于审查质量） | CHANGELOG（`make eval-real`/`make eval-stub` 门禁记录） | 已测可复核 |
| 4 | 深度评测 findings 精确率 | PR#123 13 条 findings 对真值逐条裁决：无假阳性，~100%（3 MEDIUM 已修正） | CHANGELOG「深度评测评审准确性」条目 | 在案单点（单 PR，非统计口径） |
| 5 | 真实模型 verdict 命中率 | **未测** | 缺 `lacus/.env` 的 `OPENAI_*` 凭证，`make eval-real` 跑不了 | 未测（核心缺口） |
| 6 | 现网试点结果 | 无结果数据在案 | `docs/ops/pilot.md` 是试点验收操作手册，不含结果 | 未测 |
| 7 | MCP 能力面 | 38 tools / 25 resources / 13 prompts | [工程差距分析](../design/engineering-gap-analysis.md) 快照 | 快照（随版本漂移） |
| 8 | 平台接入面 | 七平台 webhook 签名校验 + poller 兜底 | [能力矩阵](CAPABILITY-MATRIX.md) 主链 #1/#2 | 已测可复核 |
| 9 | 裁决确定性 | 零 LLM 确定性裁决真值表（仅依赖 DB） | [能力矩阵](CAPABILITY-MATRIX.md) 主链 #6 | 已测可复核 |

## 3. 证据状态分级

- **已测可复核**：盘上有夹具/测试/门禁，任何人可按出处命令重跑核对。
- **在案单点**：CHANGELOG 记录过一次真实评测，样本为单 PR，只能作案例不能作统计承诺。
- **未测**：没有数据。对外不宣称对应数字；补齐路径见下节。

## 4. 补齐核心缺口的最小路径

verdict 命中率是竞争力叙事的中心数字，目前唯一阻塞是模型凭证：

1. 在 `lacus/.env` 配置 `OPENAI_*`（评测走固定 harness，见 `eval/EXPERIMENTS.md`）；
2. 跑 `make eval-real`：68 条夹具（真实分母 58）各跑完整 runner→R1→R5 链路；
3. 产出按场景标签（injection/partial/scope-creep/unverifiable/multilingual/merge/evidence-gate/guard）
   拆分的 verdict 命中率，回填本表第 5 行并把证据状态升为「已测可复核」。

在拿到这轮数字之前，市场材料只主张**机制差异**（治理链三段），不主张**准确率数值**。
夹具条数不写死在文档里，按 `eval/EXPERIMENTS.md` 的计数命令现场核对。

## 5. 与竞品的量化对照原则

不引用竞品官网的宣传数值作对比——各家评测口径不可比（不同 PR 集、不同判分定义）。
可比的只有**机制有无**（对照矩阵见工程差距分析）与**自己的可复核数字**（本表）。
后续若做公开对比，用同一夹具集跑对方产品，把对方数字也纳入「出处+复核命令」格式。
