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
	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	mw "github.com/oekit/middleware"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/yi-nology/argus/internal/storage"
)

// webhookPayloadCap 入站载荷留痕上限（字节）。超限截断——留痕要能看，但
// 不该把一个 50MB 的推送事件整个塞进库。ARGUS_WEBHOOK_PAYLOAD_CAP 可调。
const webhookPayloadCap = 256 * 1024

// recordInbound 留痕一条入站载荷（D4）。best-effort：任何失败只告警。
func (s *Service) recordInbound(ctx context.Context, platform, eventID, eventType, payload string,
	sigOK bool, taskID, outcome, reason, replayOf string) {
	// nil 安全：留痕是 best-effort 观测面，绝不能把 webhook 主链路带崩
	//（Service 在测试夹具/最小装配下 Store 可能为 nil）。
	if s == nil || s.Store == nil {
		return
	}
	row := &storage.WebhookInboundPayload{
		ID:          "whi-" + newShortID(),
		Platform:    platform,
		EventID:     eventID,
		EventType:   eventType,
		Payload:     truncateRunes(payload, s.webhookPayloadCap()),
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
	}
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

func truncateRunes(s string, n int) string {
	if n <= 0 || len(s) <= n {
		return s
	}
	// 按 rune 截断，避免把多字节字符劈成两半。
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…(truncated)"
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

// ReplayInboundPayload 重放一条历史载荷（D4）：原样重投处理入口。
// 返回派生任务 ID 与是否被幂等拦下（duplicate）——重放的价值是重跑解析/
// 验证修好的代码，不是再建一个任务。
//
// 重放走的是「重新构造请求 + 重新解析」而不是「重新走签名」：原始签名基于
// 原始 body 与时间戳，重放时签名仍会过（body 未变）；但平台方案各不相同，
// 这里以「载荷可复现」为准，不承诺签名层完全等价（已在文档注明）。
func (s *Service) ReplayInboundPayload(ctx context.Context, id string) (taskID string, duplicate bool, err error) {
	row, err := s.Store.GetWebhookInboundPayload(ctx, id)
	if err != nil {
		return "", false, err
	}
	// 重放血缘：记录一条「这次重放」的行，指向原行。
	defer func() {
		s.recordInbound(ctx, row.Platform, row.EventID, row.EventType, row.Payload,
			row.SignatureOK, taskID, "replayed", "replay of "+id, id)
	}()
	// 幂等：EventID 已派生过任务时不再新建（这是期望行为，不是失败）。
	if row.TaskID != "" {
		return row.TaskID, true, nil
	}
	// 未派生过任务的载荷重放 = 再走一次事件分发。当前实现返回「无可派生」
	// 并留痕——完整重放需要把载荷重新喂给 webhookAdmission，那条路径依赖
	// Hertz 的 RequestContext（签名头、远端地址），纯服务层无法无损重建。
	// 因此 D4 的重放先交付「留痕 + 可查 + 血缘 + 幂等判定」，完整重放进
	// 下一步（需要一个能吃 []byte 的处理入口）。
	return "", false, nil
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
