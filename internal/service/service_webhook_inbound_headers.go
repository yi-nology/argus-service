// service_webhook_inbound_headers.go —— 入站 webhook 请求头留痕的编码/脱敏/
// 重放重建（自 service_webhook_inbound.go 拆出，守 400 行结构阈值）。

package service

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/yi-nology/argus/internal/storage"
	"github.com/yi-nology/argus/internal/tenant"
)

// redactedInboundHeaders 留痕头白名单外的凭证类头（剔除后才落库——留痕是
// 排查/重放面，不是凭证库；小写匹配）。
var redactedInboundHeaders = map[string]bool{
	"authorization":       true,
	"proxy-authorization": true,
	"cookie":              true,
	"set-cookie":          true,
	"x-api-key":           true,
	// 静态令牌型平台签名头：值是配置密钥本身（GitLab/Gitee 密码模式/GitCode），
	// 绝不可明文落库或经读接口回显（留痕不是凭证库）。
	"x-gitlab-token":  true,
	"x-gitee-token":   true,
	"x-gitcode-token": true,
}

// encodeInboundHeaders 头 → 留痕 JSON（凭证类头剔除）。重放时签名头
// （X-Hub-Signature-* 等）必须在——body 未变，签名可原样复验。
func encodeInboundHeaders(h http.Header) string {
	if len(h) == 0 {
		return ""
	}
	out := make(map[string][]string, len(h))
	for k, vs := range h {
		if redactedInboundHeaders[strings.ToLower(k)] {
			continue
		}
		out[k] = append([]string(nil), vs...)
	}
	b, err := json.Marshal(out)
	if err != nil {
		return ""
	}
	if len(b) <= inboundHeadersCap {
		return string(b)
	}
	// 超限头集：按 key 排序确定性裁剪（每值截到 inboundHeaderValueCap，
	// 总量不超 inboundHeadersCap）；签名/事件头通常在前保留，重放仍可复验。
	trimmed := make(map[string][]string, len(out))
	for _, k := range slices.Sorted(maps.Keys(out)) {
		vals := make([]string, len(out[k]))
		for i, v := range out[k] {
			vals[i] = truncateBytesUTF8(v, inboundHeaderValueCap)
		}
		trimmed[k] = vals
		probe, perr := json.Marshal(trimmed)
		if perr != nil || len(probe) > inboundHeadersCap {
			// 该 key 放不下就跳过它继续尝试后面的 key（continue 而非 break）：
			// 字典序靠前的大头（如 X-Big）不能连累排在后面的签名/事件头，
			// 否则重放时缺 X-Hub-Signature-256 无法复验。
			delete(trimmed, k)
			continue
		}
	}
	b, err = json.Marshal(trimmed)
	if err != nil || len(b) > inboundHeadersCap {
		return ""
	}
	return string(b)
}

// webhookStaticTokenHeaders 静态令牌型平台签名头名（值是 secret 本身，留痕脱敏；
// 重放时由服务端用当前配置密钥重新注入，见 injectReplayWebhookSecret）。
var webhookStaticTokenHeaders = map[string]string{
	"gitlab":  "X-Gitlab-Token",
	"gitee":   "X-Gitee-Token",
	"gitcode": "X-GitCode-Token",
}

// redactInboundHeadersJSON 读面兜底脱敏：历史行若曾落库凭证头，在 API 投影前
// 重新剔除（存储行本身不改，重放仍走内部读取）。
func redactInboundHeadersJSON(raw string) string {
	if raw == "" {
		return ""
	}
	return encodeInboundHeaders(decodeInboundHeaders(raw))
}

// injectReplayWebhookSecret 重放时按当前配置重新注入静态令牌头（留痕不再存明文
// secret）：优先匹配行租户自己的 profile 密钥，其次全局平台密钥。
func injectReplayWebhookSecret(s *Service, platform, tenantID string, h http.Header) {
	name := webhookStaticTokenHeaders[platform]
	if name == "" || h.Get(name) != "" {
		return
	}
	plat, pcfg, ok := s.requirePlatform(platform)
	if !ok {
		return
	}
	tid := tenant.Normalize(tenantID)
	cands := s.webhookSecretCandidates(plat, pcfg.Secret)
	chosen := ""
	for _, c := range cands {
		if c.secret == "" {
			continue
		}
		if c.tenants == nil && chosen == "" {
			chosen = c.secret
		}
		if c.tenants != nil && c.tenants[tid] {
			chosen = c.secret
			break
		}
	}
	if chosen == "" {
		for _, c := range cands {
			if c.secret != "" {
				chosen = c.secret
				break
			}
		}
	}
	if chosen != "" {
		h.Set(name, chosen)
	}
}

// decodeInboundHeaders 留痕 JSON → http.Header（重放重建面）。
func decodeInboundHeaders(s string) http.Header {
	if s == "" {
		return http.Header{}
	}
	var m map[string][]string
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		return http.Header{}
	}
	h := make(http.Header, len(m))
	for k, vs := range m {
		for _, v := range vs {
			h.Add(k, v)
		}
	}
	return h
}

// listInboundPayloads 入站载荷清单读面（读投影剔除历史遗留凭证头）。
func listInboundPayloads(s *Service, ctx context.Context, platform string, since time.Time, limit int) ([]storage.WebhookInboundPayload, error) {
	rows, err := s.Store.ListWebhookInboundPayloads(ctx, platform, since, limit)
	if err != nil {
		return nil, err
	}
	for i := range rows {
		rows[i].HeadersJSON = redactInboundHeadersJSON(rows[i].HeadersJSON)
	}
	return rows, nil
}

// getInboundPayload 单条载荷读面（同上做读投影脱敏）。
func getInboundPayload(s *Service, ctx context.Context, id string) (*storage.WebhookInboundPayload, error) {
	row, err := s.Store.GetWebhookInboundPayload(ctx, id)
	if err != nil || row == nil {
		return row, err
	}
	row.HeadersJSON = redactInboundHeadersJSON(row.HeadersJSON)
	return row, nil
}
