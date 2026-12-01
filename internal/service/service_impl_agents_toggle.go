// service_impl_agents_toggle.go —— 插件能力开关写路径的包级实现（转发壳见 service_agents.go）。
package service

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	argus "github.com/yi-nology/argus/biz/model/argus"

	"github.com/yi-nology/argus/internal/dispatch"
)

// effectiveAgentEnabled 插件生效值（v9.4.0 覆盖层，与 dispatch Select 门同源同
// 语义）：unavailable 恒 false；可用插件覆盖行接管（含开「yaml 停用但可用」），
// 无覆盖行回装配值。
func effectiveAgentEnabled(reg *dispatch.Registration, overrides map[string]bool) bool {
	if reg.Unavailable {
		return false
	}
	if v, ok := overrides[reg.Manifest.Name]; ok {
		return v
	}
	return reg.Enabled
}

// setAgentEnabled 插件能力开关写路径（v9.4.0）：校验链 → 写覆盖行 → 审计。
// 返回 (resp, httpStatus)；错误面用 map{"error"}（v8.7.2 可读原因透传先例）。
// 校验链（fail-closed）：
//  1. scope ≠ admin → 403（方法级二次判定：requiredScope 是路由档位，这里再收一道防 middleware 漏挂）
//  2. name 空 → 400
//  3. registry 无名 → 404「未装配」（控制台只能开/关已装配插件，信任锚点 §3.4/§8）
//  4. reg.Unavailable → 409 带装配期原因（运行期必报错，不允许控制台救活）
func setAgentEnabled(s *Service, ctx context.Context, name string, enabled bool, note string) (any, int) {
	if ScopeFromContext(ctx) != "admin" {
		return map[string]any{"error": "仅 admin 档可操作插件开关"}, http.StatusForbidden
	}
	if name == "" {
		return map[string]any{"error": "name 必填"}, http.StatusBadRequest
	}
	reg, ok := s.Registry.Get(name)
	if !ok {
		return map[string]any{"error": fmt.Sprintf("插件 %s 未装配（控制台只可开关已装配插件）", name)}, http.StatusNotFound
	}
	if reg.Unavailable {
		return map[string]any{"error": fmt.Sprintf("插件不可用，不允许开关: %s", reg.UnavailableReason)}, http.StatusConflict
	}
	if len(note) > 255 {
		note = note[:255]
	}
	// operator 取 token 指纹（v3.137.0 取证面）；note 去空白后落审计三件套
	operator := TokenFPFromContext(ctx)
	if err := s.Store.UpsertPluginOverride(ctx, name, enabled, operator, strings.TrimSpace(note)); err != nil {
		s.log().Error("argus.agents.toggle_write_failed", "plugin", name, "error", err.Error())
		return map[string]any{"error": "覆盖行写入失败"}, http.StatusInternalServerError
	}
	// 审计：操作/目标/生效值/操作者指纹落审计日志（Hub 管控面写操作）
	s.log().Info("argus.agents.toggle", "plugin", name, "enabled", enabled,
		"operator_fp", operator, "note", note)
	return &argus.SetAgentEnabledResponse{Name: name, Enabled: enabled}, http.StatusOK
}
