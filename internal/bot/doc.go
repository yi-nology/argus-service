// Package bot ReviewBot 配置契约（V12-a）：schema v1、词表与纯规则校验。
//
// 边界：本包只做「配置形状/词表/上限」校验，零 internal 依赖（reportmode
// 同款 L0 纪律）。信任锚点（harness 是否已装配/启用/具备能力）住在 service
// 层，因为那需要 dispatch.Registry/harness.Registry 的运行期视图。
//
// 配置 JSON 是外部输入：解析统一走 ParseConfig（DisallowUnknownFields +
// 单对象 + 字节上限），未知字段/尾随内容/越界值一律拒绝，不静默降级。
package bot
