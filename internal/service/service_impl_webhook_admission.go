// service_impl_webhook_admission.go —— webhookAdmission 的四段准入管线
// （前置拒绝/签名验证/仓库坐标闸/幂等预查；编排在 service_impl_webhook.go）。
package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"

	argus "github.com/yi-nology/argus/biz/model/argus"
	"github.com/yi-nology/argus/internal/obs"
	"github.com/yi-nology/argus/internal/tenant"
)

// webhookPreflight 阶段①：fail-closed（与 🔒 路由同一纪律，v3.0.2 起）——
// 空 secret 时 SDK 跳过签名校验，该平台 webhook 等于无鉴权：任何能访问本
// 端口的设备都能伪造事件烧 LLM 预算/发评论。此前只做启动期告警，请求期照常
// 放行；现直接拒绝直到补配 ARGUS_<P>_SECRET。+ Content-Length 预检（body
// 读取前拒绝超限请求；Hertz WithMaxRequestBodySize 作为第二道防线）。
// 返回 (resp, status)：resp 非 nil = 拒绝。
func webhookPreflight(s *Service, ctx context.Context, c *app.RequestContext,
	platform, secret string) (*argus.WebhookResponse, int) {
	if secret == "" {
		obs.IncrWebhookRejected(ctx, "no_secret")
		s.log().Warn("argus.webhook.rejected_no_secret", "platform", platform,
			"hint", "ARGUS_"+strings.ToUpper(platform)+"_SECRET 未配置，webhook 拒绝服务（fail-closed）")
		// 入站留痕（D4）：拒绝路径同样留痕——「为什么没建任务」要能查。
		s.recordInbound(ctx, platform, "", "", string(c.Request.Body()), false,
			"", "rejected", "no_secret", "")
		return whResp(whError, "平台 webhook secret 未配置，拒绝服务（配置 "+"ARGUS_"+strings.ToUpper(platform)+"_SECRET 后恢复）"), http.StatusServiceUnavailable
	}
	if s.Cfg.WebhookMaxBody > 0 {
		if cl := string(c.GetHeader("Content-Length")); cl != "" {
			if n, err := strconv.Atoi(cl); err == nil && n > s.Cfg.WebhookMaxBody {
				obs.IncrWebhookRejected(ctx, "body_too_large")
				return whResp(whError, fmt.Sprintf("请求体过大: %d > %d bytes", n, s.Cfg.WebhookMaxBody)), http.StatusRequestEntityTooLarge
			}
		}
	}
	return nil, 0
}

// webhookVerify 阶段②：幂等键提取（在 ParseWebhookEvent 之前从原始请求头取
// delivery，§5.2 四轮评审修正）+ 重建 *http.Request（SDK 需要 net/http 语义
// 做签名校验+解析）+ #82 租户签名密钥候选集轮试（签名先于载荷可信，无法先
// 解析再反查租户——候选数=配了该平台密钥的租户数，常数有界；全候选失败 =
// 签名拒绝）+ 解析失败分发 + 入站留痕（D4：签名通过、事件解析成功才落 accepted）。
func webhookVerify(s *Service, ctx context.Context, c *app.RequestContext, platform, globalSecret string) (
	ev *model.NormalizedEvent, delivery string, resp *argus.WebhookResponse, status int, ok bool) {
	delivery = s.SDK.ExtractDeliveryID(func(key string) string {
		return string(c.GetHeader(key))
	})
	rawBody := c.Request.Body()
	if len(rawBody) == 0 {
		return nil, delivery, whResp(whError, "读取 body 失败"), http.StatusBadRequest, false
	}
	httpReq, err := http.NewRequest(string(c.Method()), string(c.URI().Path()), bytes.NewReader(rawBody))
	if err != nil {
		return nil, delivery, whResp(whError, "内部请求构造失败"), http.StatusInternalServerError, false
	}
	c.Request.Header.VisitAll(func(k, v []byte) {
		httpReq.Header.Add(string(k), string(v))
	})

	var evParse *model.NormalizedEvent
	var parseErr error
	for _, secret := range s.webhookSecretCandidates(platform, globalSecret) {
		evParse, parseErr = s.SDK.ParseWebhook(platform, httpReq, secret)
		if parseErr == nil || !errors.Is(parseErr, provider.ErrWebhookValidation) {
			break
		}
		// 签名不匹配：重建 body reader 供下一候选重验（ParseWebhook 消费 body）。
		httpReq, _ = http.NewRequest(string(c.Method()), string(c.URI().Path()), bytes.NewReader(rawBody))
		c.Request.Header.VisitAll(func(k, v []byte) {
			httpReq.Header.Add(string(k), string(v))
		})
	}
	ev, err = evParse, parseErr
	if err != nil {
		if errors.Is(err, provider.ErrWebhookValidation) {
			// §10.2：签名校验失败 → 401 拒绝（不产生 task）
			obs.IncrWebhookRejected(ctx, "signature")
			// 拒绝面上下文（调查向）：delivery 幂等键 + 来源地址——此前只有
			// platform，无法区分「某仓 secret 漂移」与「扫描器打端点」。
			s.log().Warn("argus.webhook.signature_rejected", "platform", platform,
				"delivery", delivery, "remote", c.RemoteAddr().String())
			// 入站留痕（D4）：签名被拒的载荷正是最需要排查的场景，照记。
			s.recordInbound(ctx, platform, delivery, string(c.GetHeader("X-Gitea-Event")),
				string(rawBody), false, "", "rejected", "signature", "")
			return nil, delivery, whResp(whError, "签名校验失败"), http.StatusUnauthorized, false
		}
		obs.IncrWebhookRejected(ctx, "parse")
		return nil, delivery, whResp(whError, "事件解析失败: "+err.Error()), http.StatusBadRequest, false
	}
	// 入站留痕（D4）：签名通过、事件解析成功，载荷落库供后续重放/排查。
	s.recordInbound(ctx, platform, delivery, ev.Type, string(rawBody), true, "", "accepted", "", "")
	return ev, delivery, nil, 0, true
}

// webhookRepoGates 阶段③：仓库坐标闸（#82，顺序在幂等预查之前——未登记坐标
// 连去重回执都不给）：① 全局白名单 ARGUS_REPO_ALLOWLIST（此前 webhook 是该
// 门的豁免面：共享平台上任意仓库 push 即建任务烧全局预算——#82 实锤）；
// ② 租户归属：tenant_repos 映射反查（无映射 = default），注入 ctxOut；
// ③ per-repo 入站限速（此前入站面零限速）。
func webhookRepoGates(s *Service, ctx context.Context, c *app.RequestContext, platform string,
	ev *model.NormalizedEvent, delivery string) (ctxOut context.Context, resp *argus.WebhookResponse, status int, ok bool) {
	ctxOut = ctx
	repoKey := ""
	if ev.Repo != nil {
		repoKey = platform + ":" + ev.Repo.Owner + "/" + ev.Repo.Name
		if len(s.Cfg.RepoAllowlist) > 0 && !s.webhookRepoAllowed(repoKey) {
			obs.IncrWebhookRejected(ctx, "repo_not_allowlisted")
			s.log().Warn("argus.webhook.repo_not_allowlisted", "repo", repoKey)
			return ctxOut, &argus.WebhookResponse{
				Status:  whSkipped,
				Reason:  strPtr("仓库不在服务白名单（ARGUS_REPO_ALLOWLIST）"),
				EventId: strPtr(delivery),
			}, http.StatusOK, false
		}
		ctxOut = tenant.NewContext(ctx, s.webhookTenantOf(ctx, platform, ev.Repo.Owner, ev.Repo.Name))
	}
	if repoKey != "" && !s.webhookRateOK(repoKey) {
		obs.IncrWebhookRejected(ctx, "rate_limited")
		s.log().Warn("argus.webhook.rate_limited", "repo", repoKey,
			"rpm", s.Cfg.WebhookRateRPM)
		return ctxOut, whResp(whError, fmt.Sprintf(
				"该仓库 webhook 频率超限（每仓库 %d 次/分钟，ARGUS_WEBHOOK_RATE_RPM）", s.Cfg.WebhookRateRPM)),
			http.StatusTooManyRequests, false
	}
	return ctxOut, nil, 0, true
}

// webhookIdempotent 阶段④：幂等命中——平台重发 → 返回既有任务（不重复烧
// LLM，§5.2；租户谓词已注入——同 delivery ID 跨租户投递不再被静默吞，#87）。
// 返回 (resp, status, ok)：ok=false 表示已收口（duplicate 或无 delivery 继续）。
// 注意：delivery 为空时直接放行（无幂等键可查）。
func webhookIdempotent(s *Service, ctx context.Context, delivery string) (
	resp *argus.WebhookResponse, status int, ok bool) {
	if delivery == "" {
		return nil, 0, true
	}
	exist, err := s.Store.GetTaskByEventID(ctx, delivery)
	if err != nil || exist == nil {
		return nil, 0, true
	}
	s.log().Info("argus.webhook.duplicate_delivery", "event_id", delivery, "task", exist.ID)
	return &argus.WebhookResponse{
		Status:  "duplicate",
		Reason:  strPtr("重复投递，命中既有任务"),
		EventId: strPtr(delivery),
		TaskId:  strPtr(exist.ID),
	}, http.StatusOK, false
}
