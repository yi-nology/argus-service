// usage_cost_service.go UsageCost handler（#354 成本与配额视图读面；read 档 +
// 仓库行过滤在 service 层）。
package argus

import (
	"context"

	"github.com/cloudwego/hertz/pkg/app"
)

// UsageCost .
// @router /usage/cost [GET]
func UsageCost(ctx context.Context, c *app.RequestContext) {
	if !ensureSvc(c) {
		return
	}
	data, status := Svc.UsageCost(ctx, c.Query("month"))
	reply(c, status, data, "成本与配额查询失败")
}
