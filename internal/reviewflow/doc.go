// Package reviewflow 是 V13 Review Workflow 的配置域：argus.workflow/v1
// 严格解析、DAG 校验/分层、内置模板。
//
// 设计约束：工作流只组合已发布的 ReviewBot（单 Harness），不引入新的执行体
// 或凭证面；条件全部是确定性谓词（paths/labels/events/impact risk）。
package reviewflow
