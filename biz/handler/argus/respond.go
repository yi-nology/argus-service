// respond.go —— handler 响应壳单源（v6.3.0 收敛）：
// 此前每 handler 重复 status!=200 → ErrorResp → SuccessRespMsg 三段式，
// 收敛为 bind/reply/replyMsg；文件名不在 hz 的 *_service.go 命名空间，
// hz update 不会触碰本文件。
package argus

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/common/hlog"
	"github.com/cloudwego/hertz/pkg/protocol/consts"
	"github.com/oekit/hertz/validatorh"
	mw "github.com/oekit/middleware"
)

// bind 请求绑定单源：失败 → mw.Fail（400 族），返回是否可继续。
func bind(ctx context.Context, c *app.RequestContext, req any) bool {
	if err := validatorh.BindAndValidate(c, req); err != nil {
		mw.Fail(ctx, c, err)
		return false
	}
	return true
}

// reply 统一响应壳：200 → SuccessRespMsg(ok)；否则 ErrorResp(可读原因)。
// (data, status) 双值服务返回形态的单点收敛。
func reply(c *app.RequestContext, status int, resp any, failMsg string) {
	replyMsg(c, status, resp, "ok", failMsg)
}

// replyMsg 同 reply，ok 文案可定制（repo-settings put / webhook 用）。
// v8.7.2：非 200 时优先透出服务层 data 里的 error 文案（"platform 未装配"
// "仓库不在 token 约束范围" 等 18 处可操作原因），不再被泛化 failMsg 吞掉；
// 无 error 字段时回落 failMsg。
func replyMsg(c *app.RequestContext, status int, resp any, okMsg, failMsg string) {
	if status != consts.StatusOK {
		mw.ErrorResp(c, status, errDetail(resp, failMsg))
		return
	}
	mw.SuccessRespMsg(c, resp, okMsg)
}

// errDetail 从服务层错误载荷提取可读原因：支持 map{"error": string} 与 error。
func errDetail(resp any, fallback string) string {
	switch v := resp.(type) {
	case map[string]any:
		if s, ok := v["error"].(string); ok && s != "" {
			return s
		}
	case error:
		if v != nil && v.Error() != "" {
			return v.Error()
		}
	}
	return fallback
}

// warnUnknownBodyKeys 对 JSON 请求体里不在 known 集合内的键打 WARN 留痕。
// 绑定器静默丢弃未知字段——携带安全语义字段（dry_run 之类）的客户端打到不支持
// 的服务端会被无声吞掉，评测任务落成真实外部副作用（深测 P1 实测）。只告警不
// 拒绝：不阻断新客户端 + 旧服务端的前向兼容，但现场可从日志追责。
func warnUnknownBodyKeys(ctx context.Context, c *app.RequestContext, known ...string) {
	body := c.Request.Body()
	if len(body) == 0 {
		return
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(body, &m); err != nil {
		return
	}
	set := make(map[string]struct{}, len(known))
	for _, k := range known {
		set[k] = struct{}{}
	}
	unknown := make([]string, 0)
	for k := range m {
		if _, ok := set[k]; !ok {
			unknown = append(unknown, k)
		}
	}
	if len(unknown) == 0 {
		return
	}
	sort.Strings(unknown)
	hlog.CtxWarnf(ctx, "argus.api.unknown_body_keys path=%s keys=%v hint=字段被静默忽略，服务端版本可能落后",
		c.Path(), unknown)
}

// normalizeFpAlias 把 fingerprint（suppress 族规范名）回填为 fp（restore 历史名）。
// 双名都收：旧客户端发 fp 不动，新客户端可统一发 fingerprint（深测 P4 契约统一）。
func normalizeFpAlias(c *app.RequestContext) {
	if v := c.Query("fingerprint"); v != "" && c.Query("fp") == "" {
		c.QueryArgs().Set("fp", v)
	}
	body := c.Request.Body()
	if len(body) == 0 {
		return
	}
	var m map[string]any
	if json.Unmarshal(body, &m) != nil {
		return
	}
	if _, ok := m["fp"]; ok {
		return
	}
	if v, ok := m["fingerprint"].(string); ok && v != "" {
		m["fp"] = v
		if nb, err := json.Marshal(m); err == nil {
			c.Request.SetBody(nb)
		}
	}
}

// queryInt 可选整型 query：缺省 = 0；非法返回错误（调用方给 400）。
func queryInt(c *app.RequestContext, key string) (int, error) {
	raw := strings.TrimSpace(c.Query(key))
	if raw == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("%s 必须是整数", key)
	}
	return n, nil
}

// queryRequiredInt 必填整型 query：缺省/非法均返回错误。
func queryRequiredInt(c *app.RequestContext, key string) (int, error) {
	if strings.TrimSpace(c.Query(key)) == "" {
		return 0, fmt.Errorf("缺少 %s 参数", key)
	}
	return queryInt(c, key)
}
