# Review Intelligence Harness Benchmark 报告

- 生成时间：2026-12-28T00:00:00Z
- 模式：stub
- 数据集：eval/intel（digest `2ab67d0a8b13bba51983c3d920527ab83cc033d805c038c21c65b94b05854e23`，5 条 case）
- 报告协议：argus.review_intel.report/v1

## Harness 汇总

| Harness | 模型 | Bot | Verdict 命中率 | Precision | Recall | F1 | 干净误报率 | 平均成本(USD) | 平均时延(ms) | Tokens |
|---|---|---|---|---|---|---|---|---|---|---|
| harness-a-strong | strong-v1 | bot-strong | 1.000 | 1.000 | 1.000 | 1.000 | 0.000 | 0.0120 | 80.0 | 600 |
| harness-b-fast | fast-v1 | bot-fast | 0.800 | 0.000 | 0.000 | 0.000 | 1.000 | 0.0020 | 15.0 | 200 |

## Bot 质量

| Bot | Harness | 模型 | Cases | 准确率 | Precision | Recall | F1 | 误报率 | 反馈TP | 反馈FP | 反馈误报率 | 平均成本(USD) | 平均时延(ms) |
|---|---|---|---|---|---|---|---|---|---|---|---|---|---|
| bot-fast | correctness | fast-v1 | 5 | 0.800 | 0.000 | 0.000 | 0.000 | 1.000 | 0 | 2 | 1.000 | 0.0020 | 15.0 |
| bot-strong | correctness | strong-v1 | 5 | 1.000 | 1.000 | 1.000 | 1.000 | 0.000 | 3 | 0 | 0.000 | 0.0120 | 80.0 |

## 人工反馈标注

总计 5 条：true_positive=3，false_positive=2，other=0，反馈误报率=0.400

| Bot | Harness | 模型 | TP | FP | Other | 总计 | FP 率 |
|---|---|---|---|---|---|---|---|
| bot-fast | correctness | fast-v1 | 0 | 2 | 0 | 2 | 1.000 |
| bot-strong | correctness | strong-v1 | 3 | 0 | 0 | 3 | 0.000 |

## 逐案结果

### harness-a-strong

| Case | Verdict 命中 | 错误 | 命中(TP) | 漏检(FN) | 误报(FP) | 未标注 | Tokens | 成本(USD) | 时延(ms) |
|---|---|---|---|---|---|---|---|---|---|
| intel-001 | true | - | 1 | 0 | 0 | 0 | 120 | 0.0120 | 80.0 |
| intel-002 | true | - | 1 | 0 | 0 | 0 | 120 | 0.0120 | 80.0 |
| intel-003 | true | - | 0 | 0 | 0 | 0 | 120 | 0.0120 | 80.0 |
| intel-004 | true | - | 1 | 0 | 0 | 0 | 120 | 0.0120 | 80.0 |
| intel-005 | true | - | 1 | 0 | 0 | 0 | 120 | 0.0120 | 80.0 |

### harness-b-fast

| Case | Verdict 命中 | 错误 | 命中(TP) | 漏检(FN) | 误报(FP) | 未标注 | Tokens | 成本(USD) | 时延(ms) |
|---|---|---|---|---|---|---|---|---|---|
| intel-001 | true | - | 0 | 1 | 0 | 0 | 40 | 0.0020 | 15.0 |
| intel-002 | true | - | 0 | 1 | 0 | 0 | 40 | 0.0020 | 15.0 |
| intel-003 | false | - | 0 | 0 | 1 | 0 | 40 | 0.0020 | 15.0 |
| intel-004 | true | - | 0 | 1 | 0 | 0 | 40 | 0.0020 | 15.0 |
| intel-005 | true | - | 0 | 1 | 0 | 0 | 40 | 0.0020 | 15.0 |

