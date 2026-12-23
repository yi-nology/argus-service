// audit_forward.go —— 审计事件外送（v3.137.0，SIEM 对接旁路）：
// ARGUS_AUDIT_WEBHOOK_URL 非空时，audit.event 结构化日志在本地留痕之外再
// POST 一份 JSON 到外送端点（Bearer 可选 ARGUS_AUDIT_WEBHOOK_TOKEN）。
// 旁路语义与 sink 一致：失败只告警、绝不阻断审计主流程；队列满即丢弃并计数
// （宁可丢外送不可拖垮服务）。字段值已由 audit 包统一 logredact 打码——
// 外送载荷天然无明文密钥。
// v3.164.0：POST 收编 pkg/httpjson 单源（与 sink 同一条外送线）——顺修一处
// 实缺陷：旧手写路径不检查响应状态码，SIEM 端 5xx = 审计事件静默丢且无告警；
// 现非 2xx 计入 forward_failed 留痕（重试 1 次吸收瞬态）。

package service

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/oagentkit/textx/textutil"
	"github.com/oekit/concurrency/async"
	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/outbound"
)

// auditForwardQueue 外送队列深度（满即丢弃，防外送端故障积压）。
const auditForwardQueue = 256

// AuditForwarder 审计外送器（进程级生命周期；worker 随进程退出）。
type AuditForwarder struct {
	url    string
	token  string
	ch     chan map[string]any
	client *http.Client
	drops  atomic.Int64
	log    logx.Logger
	// Routes 租户路由表（#97）；nil = 全局单端点形态。
	Routes map[string]TenantRoute
}

// TenantRoute 单租户审计端点覆盖（#97）。
type TenantRoute struct {
	URL   string
	Token string
}

// NewAuditForwarder 构建外送器并启动 worker。
// Routes（#97）：事件 map 的 tenant 字段（s.audit 注入）命中路由时按租户端点外送。
func NewAuditForwarder(url, token string, log logx.Logger) *AuditForwarder {
	f := &AuditForwarder{
		url:   url,
		token: token,
		ch:    make(chan map[string]any, auditForwardQueue),
		// 可信档出站守卫：SIEM 端点来自运维配置（可内网），元数据/链路本地拒绝。
		client: outbound.TrustedClient(&http.Client{Timeout: 5 * time.Second}),
		log:    log,
	}
	async.GoSafeLabeled("argus.audit_forward.run", f.run) // GoSafe：run panic 转留痕不进程死（v5.4.2；stopCh 语义不变）
	return f
}

func (f *AuditForwarder) run() {
	for ev := range f.ch {
		body, err := json.Marshal(ev)
		if err != nil {
			continue
		}
		// 刻意不走 pkg/httpjson（v3.169.0 回退 v3.164.0 的误收编）：审计端点
		// 契约是 fire-and-forget，响应体无关（215 实测 200 空响应体），而
		// DoJSON 无条件 json.Unmarshal——空体必报「响应解析失败」，每条成功
		// 外送都误报 WARN。手写路径保留 v3.164 的核心修复：**检查状态码**，
		// 非 2xx 带状态与响应摘要告警（旧版 5xx 静默丢事件的缺陷不再复发）。
		url, token := f.url, f.token
		if len(f.Routes) > 0 {
			if tid, _ := ev["tenant"].(string); tid != "" {
				if rt, ok := f.Routes[tid]; ok && rt.URL != "" {
					url, token = rt.URL, rt.Token
				}
			}
		}
		if url == "" {
			// 该租户未命中路由且无全局端点：明确告警后丢弃（不再构造空 URL 请求）。
			if f.log != nil {
				f.log.Warn("argus.audit.forward_dropped_no_endpoint", "tenant", ev["tenant"])
			}
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
		if err != nil {
			cancel()
			continue
		}
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := f.client.Do(req)
		if err != nil {
			cancel()
			if f.log != nil {
				f.log.Warn("argus.audit.forward_failed", "error", err.Error())
			}
			continue
		}
		summary, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		resp.Body.Close()
		cancel()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			if f.log != nil {
				note := textutil.TruncWithNote(strings.TrimSpace(string(summary)), 200, "截断")
				f.log.Warn("argus.audit.forward_failed", "status", resp.StatusCode, "body", note)
			}
		}
	}
}

// send 入队一条审计事件（非阻塞；满即丢弃计数）。
func (f *AuditForwarder) send(fields ...any) {
	ev := map[string]any{"time": time.Now().UTC().Format(time.RFC3339Nano)}
	for i := 0; i+1 < len(fields); i += 2 {
		if k, ok := fields[i].(string); ok {
			ev[k] = fields[i+1]
		}
	}
	select {
	case f.ch <- ev:
	default:
		if n := f.drops.Add(1); n%100 == 1 && f.log != nil {
			f.log.Warn("argus.audit.forward_dropped", "total_dropped", n)
		}
	}
}

// Wrap 包一层 logx.Logger：本地日志照常，msg=="audit.event" 的 Info 额外外送。
// WithService 等 builder 方法保持包装（audit.New 会调 WithService）。
func (f *AuditForwarder) Wrap(inner logx.Logger) logx.Logger {
	return &auditForwardLogger{Logger: inner, hook: f.send}
}

// auditForwardLogger logx.Logger 转发包装：接口嵌入继承全量方法，仅覆写
// Info（audit.event 外送）与 WithService（包装穿透）。
type auditForwardLogger struct {
	logx.Logger
	hook func(fields ...any)
}

func (l *auditForwardLogger) Info(msg string, kv ...any) {
	l.Logger.Info(msg, kv...)
	if msg == "audit.event" && l.hook != nil {
		l.hook(kv...)
	}
}

func (l *auditForwardLogger) WithService(name string) logx.Logger {
	return &auditForwardLogger{Logger: l.Logger.WithService(name), hook: l.hook}
}
