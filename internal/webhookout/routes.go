// routes.go —— G4 管理面路由（订阅 CRUD + 投递账本/死信重投）。
//
// 挂载：webhookout.RegisterRoutes(h, svc)——不改 main.go，由集成方在
// registerCustom 里接。鉴权两层：svc.BearerMiddleware()（/controlplane/* 前缀
// requiredScope 天然 admin 档）+ 方法内 WebhookManageGate（manage_instance
// 语义：会话须 admin 角色 / 静态 admin token）。

package webhookout

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	mw "github.com/oekit/middleware"

	"github.com/yi-nology/argus/internal/outbound"
	"github.com/yi-nology/argus/internal/service"
	"github.com/yi-nology/argus/internal/storage"
	"github.com/yi-nology/argus/internal/tenant"
)

// RegisterRoutes 挂 G4 管理面（幂等调用多次会路由冲突——调用方只挂一次）。
func RegisterRoutes(h *server.Hertz, svc *service.Service) {
	auth := svc.BearerMiddleware()
	h.GET("/controlplane/webhook/subscriptions", auth, listSubs(svc))
	h.POST("/controlplane/webhook/subscriptions", auth, createSub(svc))
	h.DELETE("/controlplane/webhook/subscriptions/:id", auth, deleteSub(svc))
	h.POST("/controlplane/webhook/subscriptions/:id/enable", auth, setSubStatus(svc, storage.WebhookSubStatusActive))
	h.POST("/controlplane/webhook/subscriptions/:id/disable", auth, setSubStatus(svc, storage.WebhookSubStatusDisabled))
	h.GET("/controlplane/webhook/deliveries", auth, listDeliveries(svc))
	h.POST("/controlplane/webhook/deliveries/:id/replay", auth, replayDelivery(svc))
}

// subView 订阅的对外视图：**不含 Secret**（列表面永不透出签名密钥——一次泄露
// = 该订阅所有历史投递可伪造）。创建响应单独带一次（subCreateResp）。
type subView struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	URL        string `json:"url"`
	EventTypes string `json:"event_types"`
	Status     string `json:"status"`
	CreatedBy  string `json:"created_by,omitempty"`
	CreatedAt  string `json:"created_at"`
}

type subCreateResp struct {
	subView
	// Secret 仅创建响应带一次：调用方拿去配接收端，此后任何读面不再透出。
	Secret string `json:"secret"`
}

type createSubReq struct {
	Name       string   `json:"name"`
	URL        string   `json:"url"`
	Secret     string   `json:"secret"`
	EventTypes []string `json:"event_types"`
}

func toSubView(s storage.WebhookSubscription) subView {
	return subView{
		ID: s.ID, Name: s.Name, URL: s.URL, EventTypes: s.EventTypes,
		Status: s.Status, CreatedBy: s.CreatedBy,
		CreatedAt: s.CreatedAt.Format("2006-01-02T15:04:05Z07:00"),
	}
}

func listSubs(svc *service.Service) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		if !service.WebhookManageGate(ctx) {
			mw.ErrorResp(c, http.StatusForbidden, "需要实例管理权限（manage_instance）")
			return
		}
		rows, err := svc.Store.ListWebhookSubscriptions(ctx)
		if err != nil {
			mw.ErrorResp(c, http.StatusInternalServerError, "列订阅失败")
			return
		}
		out := make([]subView, 0, len(rows))
		for _, r := range rows {
			out = append(out, toSubView(r))
		}
		mw.SuccessRespMsg(c, out, "ok")
	}
}

func createSub(svc *service.Service) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		if !service.WebhookManageGate(ctx) {
			mw.ErrorResp(c, http.StatusForbidden, "需要实例管理权限（manage_instance）")
			return
		}
		var req createSubReq
		// 裸 json.Unmarshal 而不是 validatorh：那是 biz 生成面的工具（ignore_dirs
		// 免 ext 登记），internal 侧引它要动全局 ext_prefixes，不值得。
		if err := json.Unmarshal(c.Request.Body(), &req); err != nil {
			mw.ErrorResp(c, http.StatusBadRequest, "请求体解析失败")
			return
		}
		if req.URL == "" {
			mw.ErrorResp(c, http.StatusBadRequest, "url 必填")
			return
		}
		// 形状校验（与治理模式无关）：不可解析/非 http(s)/无 host 是配置错误，
		// 不是 SSRF 策略问题，任何模式下都拒绝。
		if err := validateSubURL(req.URL); err != nil {
			mw.ErrorResp(c, http.StatusBadRequest, err.Error())
			return
		}
		tid := tenant.FromContext(ctx)
		// SSRF 治理（半可信档，与 internal/outbound 同姿态）：warn 记录放行、
		// enforce 拒绝私网/回环/链路本地/元数据——订阅 URL 属「repo 级配置与
		// 远端返回的地址」信任档，不是运维配置的可信档。
		if err := outbound.CheckSemiTrustedFor(tid, req.URL); err != nil {
			mw.ErrorResp(c, http.StatusBadRequest, "目标 URL 被出站守卫拒绝: "+err.Error())
			return
		}
		secret := req.Secret
		if secret == "" {
			secret = generateSecret() // 无密钥签名等于裸奔；缺省强签，接收端可忽略
		}
		evTypes := normalizeEventTypes(req.EventTypes)
		createdBy, _, _ := service.SessionFromContext(ctx)
		if createdBy == "" {
			createdBy = "static-admin" // 静态 admin token 无会话身份（与邀请面同口径）
		}
		sub := &storage.WebhookSubscription{
			TenantID: tid, Name: req.Name, URL: req.URL, Secret: secret,
			EventTypes: evTypes, Status: storage.WebhookSubStatusActive,
			CreatedBy: createdBy,
		}
		if err := svc.Store.CreateWebhookSubscription(ctx, sub); err != nil {
			mw.ErrorResp(c, http.StatusInternalServerError, "创建订阅失败")
			return
		}
		// Secret 只在创建响应里回显一次（GitHub 同款「复制到接收端」语义）——
		// 列表/查询走 toSubView，永远不含 Secret。凭据只进不出靠这条边界保证。
		mw.SuccessRespMsg(c, subCreateResp{subView: toSubView(*sub), Secret: secret}, "ok")
	}
}

func deleteSub(svc *service.Service) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		if !service.WebhookManageGate(ctx) {
			mw.ErrorResp(c, http.StatusForbidden, "需要实例管理权限（manage_instance）")
			return
		}
		id := string(c.Param("id"))
		existing, err := svc.Store.GetWebhookSubscription(ctx, id)
		if err != nil {
			mw.ErrorResp(c, http.StatusInternalServerError, "查询订阅失败")
			return
		}
		if existing == nil {
			mw.ErrorResp(c, http.StatusNotFound, "订阅不存在")
			return
		}
		if err := svc.Store.DeleteWebhookSubscription(ctx, id); err != nil {
			mw.ErrorResp(c, http.StatusInternalServerError, "删除订阅失败")
			return
		}
		mw.SuccessRespMsg(c, map[string]string{"id": id}, "ok")
	}
}

func setSubStatus(svc *service.Service, status string) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		if !service.WebhookManageGate(ctx) {
			mw.ErrorResp(c, http.StatusForbidden, "需要实例管理权限（manage_instance）")
			return
		}
		id := string(c.Param("id"))
		changed, err := svc.Store.SetWebhookSubscriptionStatus(ctx, id, status)
		if err != nil {
			mw.ErrorResp(c, http.StatusInternalServerError, "更新订阅状态失败")
			return
		}
		if !changed {
			mw.ErrorResp(c, http.StatusNotFound, "订阅不存在")
			return
		}
		mw.SuccessRespMsg(c, map[string]string{"id": id, "status": status}, "ok")
	}
}

type deliveryView struct {
	ID             string `json:"id"`
	SubscriptionID string `json:"subscription_id"`
	EventKey       string `json:"event_key"`
	EventType      string `json:"event_type"`
	Status         string `json:"status"`
	Attempts       int    `json:"attempts"`
	NextAt         string `json:"next_at"`
	LastError      string `json:"last_error,omitempty"`
}

func listDeliveries(svc *service.Service) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		if !service.WebhookManageGate(ctx) {
			mw.ErrorResp(c, http.StatusForbidden, "需要实例管理权限（manage_instance）")
			return
		}
		status := string(c.Query("status"))
		if status != "" && !validDeliveryStatus(status) {
			mw.ErrorResp(c, http.StatusBadRequest, "status 过滤值非法（允许 pending|delivered|failed，留空=全部）")
			return
		}
		subID := string(c.Query("subscription_id"))
		rows, err := svc.Store.ListWebhookDeliveries(ctx, status, subID, 50)
		if err != nil {
			mw.ErrorResp(c, http.StatusInternalServerError, "列投递失败")
			return
		}
		out := make([]deliveryView, 0, len(rows))
		for _, r := range rows {
			out = append(out, deliveryView{
				ID: r.ID, SubscriptionID: r.SubscriptionID, EventKey: r.EventKey,
				EventType: r.EventType, Status: r.Status, Attempts: r.Attempts,
				NextAt: r.NextAt.Format("2006-01-02T15:04:05Z07:00"), LastError: r.LastError,
			})
		}
		mw.SuccessRespMsg(c, out, "ok")
	}
}

// replayDelivery 死信人工重投：failed → pending、attempts 归零（重新给一整轮
// 预算——人工重投是显式决策，不该只剩残余次数）。
func replayDelivery(svc *service.Service) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		if !service.WebhookManageGate(ctx) {
			mw.ErrorResp(c, http.StatusForbidden, "需要实例管理权限（manage_instance）")
			return
		}
		id := string(c.Param("id"))
		requeued, err := svc.Store.RequeueWebhookDelivery(ctx, id, time.Now())
		if err != nil {
			mw.ErrorResp(c, http.StatusInternalServerError, "重投失败")
			return
		}
		if !requeued {
			mw.ErrorResp(c, http.StatusConflict, "投递不存在或不在 failed 态（只有死信可人工重投）")
			return
		}
		mw.SuccessRespMsg(c, map[string]string{"id": id, "status": storage.StatusPending}, "ok")
	}
}

// validateSubURL 订阅 URL 形状校验（配置错误，与 SSRF 治理模式无关）：
// 可解析 + http/https + host 非空。错误不回显原始 URL，避免内嵌 userinfo/query 凭证泄露。
func validateSubURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return errInvalidURL
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return errScheme
	}
	if u.Host == "" {
		return errHost
	}
	return nil
}

type urlErrKind string

func (e urlErrKind) Error() string { return string(e) }

const (
	errInvalidURL urlErrKind = "URL 格式无效"
	errScheme     urlErrKind = "只支持 http/https"
	errHost       urlErrKind = "缺少 host"
)

// generateSecret 订阅签名密钥（32 字节 hex）：无密钥签名等于裸奔，缺省强签，
// 接收端可以忽略签名但不能被默认配成「无签名可伪造」。
func generateSecret() string {
	var b [32]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// normalizeEventTypes 事件类型归一：全空/仅空白项回落 "*"（通配全部）——
// 存成空串会让订阅永不匹配任何事件，调用方还以为是自动订阅成功。
// validDeliveryStatus 投递状态过滤词表（pending/delivered/failed 三态）。
func validDeliveryStatus(s string) bool {
	switch s {
	case storage.StatusPending, storage.WebhookDelivDelivered, storage.StatusFailed:
		return true
	default:
		return false
	}
}

func normalizeEventTypes(items []string) string {
	if joined := joinCSV(items); joined != "" {
		return joined
	}
	return "*"
}

func joinCSV(items []string) string {
	out := make([]string, 0, len(items))
	for _, s := range items {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return strings.Join(out, ",")
}
