// Package reviewintel —— V15 Review Intelligence 纯计算与协议层：Harness Benchmark
// 数据集装载/编排/报告（基于 internal/evalq 指标单源）、人工误报标注统计、风险路由
// 选择策略。
//
// 边界：本包不读写数据库、不直连 LLM、不 import service/storage/runner；真实 Harness
// 调用由 Executor 接口注入（离线 stub / 线上适配），存储/API/runner 接线在各自层。
package reviewintel
