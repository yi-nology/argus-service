// sign.go —— G4 出站签名：HMAC-SHA256 对原始 body，头 X-Argus-Signature: sha256=<hex>。
//
// 为什么签的是原始字节而不是「语义等价的 JSON」：接收端拿原文验签最简单也最
// 不容易错；任何重序列化（字段排序、空白折叠）都会让签名失效——这是故意的，
// 签名保护的正是传输字节。

package webhookout

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"strings"
)

// 投递头词表（接收端契约；三件一起才构成一次可验的投递）。
const (
	// HeaderSignature 签名头：sha256=<hex(HMAC-SHA256(secret, 原始 body))>。
	HeaderSignature = "X-Argus-Signature"
	// HeaderEvent 事件类型（订阅匹配的 wire 词）。
	HeaderEvent = "X-Argus-Event"
	// HeaderDelivery 投递 ID（至少一次语义下的幂等键——重试同一个 ID）。
	HeaderDelivery = "X-Argus-Delivery"
	// HeaderSubscription 订阅 ID（接收端多订阅时区分来源）。
	HeaderSubscription = "X-Argus-Subscription"

	signaturePrefix = "sha256="
)

// Sign 计算签名头的值。secret 空 = 签出来的「签名」等于无密钥 HMAC，
// 任何知道算法的人都能伪造——调用方必须在订阅面拒绝空密钥或明确降级。
func Sign(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return signaturePrefix + hex.EncodeToString(mac.Sum(nil))
}

// VerifySignature 验签（接收端用）：常数时间比较；签名形态接受
// "sha256=<hex>" 与裸 "<hex>"（与平台 webhook 验签的容忍度对齐）。
// secret 空恒 false——「没配密钥」不能被解释成放行。
func VerifySignature(secret string, body []byte, headerValue string) bool {
	if secret == "" || headerValue == "" {
		return false
	}
	got := strings.TrimPrefix(headerValue, signaturePrefix)
	want := strings.TrimPrefix(Sign(secret, body), signaturePrefix)
	gotB, err := hex.DecodeString(got)
	if err != nil || len(gotB) != sha256.Size {
		return false
	}
	wantB, _ := hex.DecodeString(want)
	return subtle.ConstantTimeCompare(gotB, wantB) == 1
}
