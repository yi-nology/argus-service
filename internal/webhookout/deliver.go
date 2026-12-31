// deliver.go —— 单次投递的 HTTP 面：签名头装配 + SSRF 半可信客户端 + 2xx 判定。
//
// 发送失败一律走错误返回（调用方按退避调度）：网络错/5xx/4xx 全算失败——
// 4xx（404/410）意味着订阅方不要了，但机器分不清「永久拒收」与「临时配错」，
// 交给死信 + 人工重放处置，不做猜测式终结。

package webhookout

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/oekit/pkg/httpjson"

	"github.com/yi-nology/argus/internal/outbound"
	"github.com/yi-nology/argus/internal/storage"
	"github.com/yi-nology/argus/internal/tenant"
)

// sendTimeout 单次投递的 HTTP 上界（订阅方是外部服务，慢就是故障）。
const sendTimeout = 10 * time.Second

// webhookMaxResponseBytes 接收方应答读取上限（判定只看状态码，64 KiB 足够）。
const webhookMaxResponseBytes = 64 << 10

// attemptDelivery 发一次（body=账本里的载荷原文，签名对同一串字节）。
// err == nil 即目标回 2xx。
func attemptDelivery(ctx context.Context, sub *storage.WebhookSubscription, row *storage.WebhookOutDelivery) error {
	// SSRF 双层之①：目标校验（半可信档；warn 记录放行、enforce 拒绝——与
	// internal/outbound 同姿态，不在这里另立判据）。发送时再校一次：订阅
	// 创建后治理模式可能已收紧，TOCTOU 由本步 + 拨号守卫闭合。
	if err := outbound.CheckSemiTrustedFor(sub.TenantID, sub.URL); err != nil {
		return fmt.Errorf("目标 URL 被出站守卫拒绝: %w", err)
	}
	body := []byte(row.Payload)
	sig := Sign(sub.Secret, body)
	// 租户写入请求 ctx：半可信拨号/逐跳重定向守卫据此识别租户附加白名单（#96）。
	reqCtx := ctx
	if sub.TenantID != "" {
		reqCtx = tenant.NewContext(ctx, sub.TenantID)
	}

	// SSRF 双层之②：半可信客户端（enforce 挂拨号层守卫闭 DNS rebinding；
	// 每跳重定向复验同一判据）。每投递新建客户端：治理设置是原子快照，
	// 复用旧客户端会粘住旧模式。
	client := outbound.SemiTrustedClient(&http.Client{Timeout: sendTimeout})
	defer client.CloseIdleConnections()
	resp, err := httpjson.DoRaw(reqCtx, client, httpjson.Request{
		Method: http.MethodPost,
		URL:    sub.URL,
		Body:   body,
		Header: func(h http.Header) {
			h.Set("Content-Type", "application/json")
			h.Set("User-Agent", "argus-webhook/1.0")
			h.Set(HeaderEvent, row.EventType)
			h.Set(HeaderDelivery, row.ID)
			h.Set(HeaderSubscription, row.SubscriptionID)
			// 签名对原始 body；空 secret 照签（Sign 的文档已说明后果）——订阅面
			// 创建时允许空 secret（接收端不验签的内网场景），这里不越权替订阅方决定。
			h.Set(HeaderSignature, sig)
		},
	}, webhookMaxResponseBytes)
	if err != nil {
		return fmt.Errorf("请求失败: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("目标返回 %d", resp.StatusCode)
	}
	return nil
}
