// limit_policy.go —— 存储层列表 limit 归一口径单源（oekit/pkg/pagination）。
//
// 此前各清单函数手写 if limit<=0 / if limit>max 分支，且默认值/上限/超限语义
//（clamp 与 fallback 两种响应条数不同）散落十余处。统一用 pagination.Policy
// 显式声明，口径一处定义，改上限不再漏改兄弟函数。

package storage

import "github.com/oekit/pkg/pagination"

var (
	// 缺省 50、上限 200、超限回退缺省（hprofile/reviewbot/reviewflow/webhook 族原语义）。
	listPage50Max200Fallback = pagination.Policy{DefaultPageSize: 50, MaxPageSize: 200, OverMax: pagination.OverMaxFallback}
	// 缺省 50、上限 200、超限钳到上限。
	listPage50Max200Clamp = pagination.Policy{DefaultPageSize: 50, MaxPageSize: 200}
	// 缺省 50、不设上限（对账/审计类批量读）。
	listPageDefault50Unbounded = pagination.Policy{DefaultPageSize: 50, MaxPageSize: -1}
	// 缺省 200、不设上限（SSE outbox 游标读）。
	listPageDefault200Unbounded = pagination.Policy{DefaultPageSize: 200, MaxPageSize: -1}
	// 缺省 20、上限 100、超限钳到上限（任务清单）。
	listPage20Max100Clamp = pagination.Policy{DefaultPageSize: 20, MaxPageSize: 100}
	// 缺省 5、上限 50、超限钳到上限（单 PR 任务）。
	listPage5Max50Clamp = pagination.Policy{DefaultPageSize: 5, MaxPageSize: 50}
	// 缺省 10、上限 20、超限回退缺省（head 报告）。
	listPage10Max20Fallback = pagination.Policy{DefaultPageSize: 10, MaxPageSize: 20, OverMax: pagination.OverMaxFallback}
	// 缺省 10、上限 50、超限回退缺省（history 检索）。
	listPage10Max50Fallback = pagination.Policy{DefaultPageSize: 10, MaxPageSize: 50, OverMax: pagination.OverMaxFallback}
	// 缺省 50、上限 199（审计页留 1 条探针位判定 has_more）。
	consoleAuditListLimit = pagination.Policy{DefaultPageSize: 50, MaxPageSize: 199}
	// 缺省 50、上限 200 / 导出 2000（控制面审计清单）。
	auditListLimit       = pagination.Policy{DefaultPageSize: 50, MaxPageSize: 200}
	auditExportListLimit = pagination.Policy{DefaultPageSize: 50, MaxPageSize: 2000}
	// 活跃租约：缺省 50、上限 200；uncertain 清单缺省 50 不设上限。
	activeLeaseListLimit = pagination.Policy{DefaultPageSize: defaultActiveLeaseLimit, MaxPageSize: maxActiveLeaseLimit}
	uncertainListLimit   = pagination.Policy{DefaultPageSize: defaultUncertainListLimit, MaxPageSize: -1}
)
