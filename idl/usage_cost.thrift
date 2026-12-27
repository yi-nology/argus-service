// usage_cost.thrift —— 成本与配额视图读面（#354，V12 余项）：GET /usage/cost。
// 响应为动态聚合（month/quota_budget/real_budget/quota_total/real_total/
// reserved_total/cost_usd/calls/repos[]/bots[]/workflow_steps[]，snake_case
// JSON key 以 service.UsageCost 实现为准）——同 UsageMonthlyResponse，不落死
// 字段防漂移，IDL 只承载路由契约。
namespace go argus

// UsageCostResponse 成本与配额视图响应（动态 JSON 锚点）。
struct UsageCostResponse {}
