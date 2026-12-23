// service_webhook_inbound.go —— 入站 webhook 载荷留痕与重放（D4）。
//
// 线上 webhook 出问题时，此前只能等平台下一次自然触发才能复现——而那往往
// 不会再来（一次性事件）。这里把载荷落库，管理员可重放同一份载荷跑一遍
// 处理入口，用来「重跑解析逻辑 / 验证修好的代码」，而不是再造一个任务
//（EventID 幂等会拦住重复建任务，这是对的）。
//
// 留痕是 best-effort：失败只告警，绝不影响 webhook 处理主链路。

package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	mw "github.com/oekit/middleware"
	"github.com/oekit/pkg/ctxscope"
	"github.com/oekit/pkg/stringx"

	"github.com/yi-nology/argus/internal/storage"
)

// webhookPayloadCap 入站载荷留痕上限（字节）。超限截断——留痕要能看，但
// 不该把一个 50MB 的推送事件整个塞进库。ARGUS_WEBHOOK_PAYLOAD_CAP 可调。
const (
	webhookPayloadCap = 256 * 1024
	// 入站请求头留痕总量与单值上限：防异常大/多请求头把 headers_json 撑爆。
	inboundHeadersCap     = 64 * 1024
	inboundHeaderValueCap = 8 * 1024
)

// webhookInbound 入站 webhook 的框架无关输入（D4 完整重放的可复现形态）：
// live 路径从 *app.RequestContext 构造；重放路径从留痕行（载荷 + 头）重建。
// 方法/路径/头/远端地址进解析与审计，Body 是事件原文。
type webhookInbound struct {
	Method  string
	Path    string
	Body    []byte
	Headers http.Header
	Remote  string
}

// webhookInboundFromRequest Hertz 请求 → 框架无关输入（live 路径唯一构造点）。
func webhookInboundFromRequest(c *app.RequestContext) *webhookInbound {
	in := &webhookInbound{
		Method:  string(c.Method()),
		Path:    string(c.URI().Path()),
		Body:    append([]byte(nil), c.Request.Body()...),
		Headers: make(http.Header, 8),
		Remote:  c.RemoteAddr().String(),
	}
	c.Request.Header.VisitAll(func(k, v []byte) {
		in.Headers.Add(string(k), string(v))
	})
	return in
}

// redactedInboundHeaders 留痕头白名单外的凭证类头（剔除后才落库——留痕是
// 排查/重放面，不是凭证库；小写匹配）。
var redactedInboundHeaders = map[string]bool{
	"authorization":       true,
	"proxy-authorization": true,
	"cookie":              true,
	"set-cookie":          true,
	"x-api-key":           true,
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

var inboundRecordKey = ctxscope.NewKey[string]("argus/service.inbound_record_id")

func withInboundRecordID(ctx context.Context, id string) context.Context {
	if id == "" {
		return ctx
	}
	return ctxscope.With(ctx, inboundRecordKey, id)
}

func inboundRecordIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	id, _ := ctxscope.From(ctx, inboundRecordKey)
	return id
}

func attachInboundTaskID(s *Service, ctx context.Context, taskID, outcome string) {
	id := inboundRecordIDFromContext(ctx)
	if s == nil || s.Store == nil || id == "" {
		return
	}
	if err := s.Store.UpdateWebhookInboundPayloadOutcome(ctx, id, taskID, outcome); err != nil {
		if l := s.log(); l != nil {
			l.Warn("argus.webhook.inbound_update_failed", "id", id, "task_id", taskID, "error", err.Error())
		}
	}
}

// webhookRepoAllowed 入站坐标白名单判定（#82：matchRepoPattern 复用——
// 清单条目形态与外部入口同一词表，单源不漂移）。
func (s *Service) webhookRepoAllowed(repoKey string) bool {
	for _, e := range s.Cfg.RepoAllowlist {
		if matchRepoPattern(e, repoKey) {
			return true
		}
	}
	return false
}

// webhookTenantOf 入站坐标 → 租户归属（tenant_repos 映射；无映射 = default）。
func (s *Service) webhookTenantOf(ctx context.Context, platform, owner, repo string) string {
	tid, mapped := s.Store.ResolveTenantRepo(ctx, platform, owner, repo)
	if !mapped {
		s.log().Info("argus.webhook.tenant_implicit_default", "repo", platform+":"+owner+"/"+repo)
	}
	return tid
}

// recordInbound 留痕一条入站载荷（D4）。best-effort：任何失败只告警，返回落库行 ID（失败为空）。
// headersJSON 为凭证类头已剔除的请求头（完整重放的重建面）。
func (s *Service) recordInbound(ctx context.Context, platform, eventID, eventType, payload, headersJSON string,
	sigOK bool, taskID, outcome, reason, replayOf string) string {
	// nil 安全：留痕是 best-effort 观测面，绝不能把 webhook 主链路带崩
	//（Service 在测试夹具/最小装配下 Store 可能为 nil）。
	if s == nil || s.Store == nil {
		return ""
	}
	row := &storage.WebhookInboundPayload{
		ID:          "whi-" + newShortID(),
		Platform:    platform,
		EventID:     eventID,
		EventType:   eventType,
		Payload:     truncateBytesUTF8(payload, s.webhookPayloadCap()),
		HeadersJSON: headersJSON,
		SignatureOK: sigOK,
		TaskID:      taskID,
		Outcome:     outcome,
		Reason:      truncateRunes(reason, 255),
		ReplayOf:    replayOf,
		ReceivedAt:  time.Now(),
	}
	if err := s.Store.InsertWebhookInboundPayload(ctx, row); err != nil {
		if l := s.log(); l != nil {
			l.Warn("argus.webhook.inbound_record_failed",
				"platform", platform, "event_id", eventID, "error", err.Error())
		}
		return ""
	}
	return row.ID
}

func (s *Service) webhookPayloadCap() int {
	if s.Cfg.WebhookMaxBody > 0 && s.Cfg.WebhookMaxBody < webhookPayloadCap {
		return s.Cfg.WebhookMaxBody
	}
	return webhookPayloadCap
}

// newShortID 16 hex 的短 ID（留痕行主键，非安全用途）。
func newShortID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return strings.ReplaceAll(time.Now().Format("20060102150405.000"), ".", "")
	}
	return hex.EncodeToString(b[:])
}

// truncateBytesUTF8 按字节上限做 UTF-8 安全截断（不劈裂多字节字符），
// 截断时附专属后缀且结果不超过 maxBytes。
func truncateBytesUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	const suffix = "…(truncated)"
	if maxBytes <= len(suffix) {
		out, _ := stringx.TruncBytes(s, maxBytes)
		return out
	}
	// 预算让给后缀；stringx.TruncBytes 负责 rune 边界对齐（不腰斩 UTF-8）。
	out, _ := stringx.TruncBytes(s, maxBytes-len(suffix))
	return out + suffix
}

// truncateRunes 展示截断（rune 安全 + 专属后缀；stringx 做切割）。
func truncateRunes(s string, n int) string {
	if n <= 0 {
		return s
	}
	out, truncated := stringx.TruncRunes(s, n)
	if !truncated {
		return out
	}
	return out + "…(truncated)"
}

// ListInboundPayloads 入站载荷清单（D4 读侧）。
func (s *Service) ListInboundPayloads(ctx context.Context, platform string, since time.Time,
	limit int) ([]storage.WebhookInboundPayload, error) {
	return s.Store.ListWebhookInboundPayloads(ctx, platform, since, limit)
}

// GetInboundPayload 单条载荷（D4 读侧）。
func (s *Service) GetInboundPayload(ctx context.Context, id string) (*storage.WebhookInboundPayload, error) {
	return s.Store.GetWebhookInboundPayload(ctx, id)
}

// ReplayInboundPayload 重放一条历史载荷（D4 完整重放）：从留痕行重建框架
// 无关输入（载荷 + 头），原样重投 processWebhook——与 live 同一条处理入口，
// 签名/解析/幂等/限速闸一视同仁（body 未变 ⇒ 存档签名可原样复验）。
// 返回派生任务 ID 与是否被幂等拦下（duplicate）——重放的价值是重跑解析/
// 验证修好的代码，不是再建一个任务。
func (s *Service) ReplayInboundPayload(ctx context.Context, id string) (taskID string, duplicate bool, err error) {
	row, err := s.Store.GetWebhookInboundPayload(ctx, id)
	if err != nil {
		return "", false, err
	}
	// 幂等：EventID 已派生过任务时不再新建（这是期望行为，不是失败）。
	if row.TaskID != "" {
		return row.TaskID, true, nil
	}
	in := &webhookInbound{
		Method:  "POST",
		Path:    "/" + row.Platform + "/webhook",
		Body:    []byte(row.Payload),
		Headers: decodeInboundHeaders(row.HeadersJSON),
		Remote:  "replay:" + id,
	}
	resp, _ := s.processWebhook(ctx, in, row.Platform)
	// 派生任务：created 路径 TaskId 有值；duplicate 走幂等回执同样带既有任务。
	if resp != nil && resp.TaskId != nil && *resp.TaskId != "" {
		taskID = *resp.TaskId
		duplicate = resp.Status == "duplicate"
	}
	// 重放血缘：记录一条「这次重放」的行，指向原行（outcome 记实际响应态）。
	outcome := "replayed"
	if resp != nil && resp.Status != "" {
		outcome = "replayed:" + resp.Status
	}
	s.recordInbound(ctx, row.Platform, row.EventID, row.EventType, row.Payload, row.HeadersJSON,
		row.SignatureOK, taskID, outcome, "replay of "+id, id)
	return taskID, duplicate, nil
}

// RegisterWebhookInboundRoutes 入站载荷读侧路由（D4）：
//
//	GET  /controlplane/webhook/payloads      列表（?platform=&since=&limit=）
//	GET  /controlplane/webhook/payloads/:id  单条
//
// 与出站订阅管理面同档（Bearer + admin）。此前只有写入留痕、没有读侧——
// 留痕看不见等于没留。
func RegisterWebhookInboundRoutes(h *server.Hertz, s *Service) {
	auth := s.BearerMiddleware()
	h.GET("/controlplane/webhook/payloads", auth, func(ctx context.Context, c *app.RequestContext) {
		if !WebhookManageGate(ctx) {
			mw.ErrorResp(c, http.StatusForbidden, "需要实例管理权限（manage_instance）")
			return
		}
		q := c.QueryArgs()
		platform := string(q.Peek("platform"))
		limit := 50
		if n, err := strconv.Atoi(string(q.Peek("limit"))); err == nil && n > 0 && n <= 200 {
			limit = n
		}
		since := time.Now().Add(-30 * 24 * time.Hour)
		if v := string(q.Peek("since")); v != "" {
			if t, err := time.Parse(time.RFC3339, v); err == nil {
				since = t
			}
		}
		rows, err := s.ListInboundPayloads(ctx, platform, since, limit)
		if err != nil {
			mw.ErrorResp(c, http.StatusInternalServerError, "查询入站载荷失败")
			return
		}
		mw.SuccessRespMsg(c, rows, "ok")
	})
	h.GET("/controlplane/webhook/payloads/:id", auth, func(ctx context.Context, c *app.RequestContext) {
		if !WebhookManageGate(ctx) {
			mw.ErrorResp(c, http.StatusForbidden, "需要实例管理权限（manage_instance）")
			return
		}
		row, err := s.GetInboundPayload(ctx, c.Param("id"))
		if err != nil {
			mw.ErrorResp(c, http.StatusNotFound, "载荷不存在")
			return
		}
		mw.SuccessRespMsg(c, row, "ok")
	})
	h.POST("/controlplane/webhook/payloads/:id/replay", auth, func(ctx context.Context, c *app.RequestContext) {
		if !WebhookManageGate(ctx) {
			mw.ErrorResp(c, http.StatusForbidden, "需要实例管理权限（manage_instance）")
			return
		}
		taskID, dup, err := s.ReplayInboundPayload(ctx, c.Param("id"))
		if err != nil {
			mw.ErrorResp(c, http.StatusNotFound, "载荷不存在或重放失败")
			return
		}
		// 重放语义：duplicate=true 表示 EventID 幂等拦下了重复建任务（这是期望
		// 行为）；taskID 空 = 该载荷原本就没派生任务，重放只留痕。
		mw.SuccessRespMsg(c, map[string]any{
			"task_id": taskID, "duplicate": dup,
			"note": "重放跑处理入口；EventID 幂等会拦住重复建任务，重放价值在重跑解析/验证修复",
		}, "ok")
	})
}
