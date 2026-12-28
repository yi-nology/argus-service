// service_auth.go —— API 鉴权面：ARGUS_API_TOKENS 多 token 三档 scope + Bearer 中间件（fail-closed）。

package service

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	mw "github.com/oekit/middleware"
	"github.com/oekit/pkg/ctxscope"
	"github.com/oekit/pkg/encoding"
)

// BearerMiddleware 🔒 路由的 Bearer 静态 token 校验（§5；webhook 不挂，靠平台签名）。
// scopeRank scope→覆盖等级闭集（read < ci < admin）。与 config.apiTokenScopeRank
// 同值——service 侧自持避免依赖方向变化，两表一致性由 rbac_test 钉住。
var scopeRank = map[string]int{"read": 1, "ci": 2, "admin": 3}

// authToken 中间件视图里的一条 token（旧单 token 等价 admin 条目）。
type authToken struct {
	token   string
	scope   string
	repos   string    // 可选仓库约束（v3.135.0）；空 = 不限
	expires time.Time // 过期时间（v3.136.0）；零值 = 永不过期
	tenant  string    // 租户声明（#103）；空 = default 租户
}

// authTokens 生效 token 表：ARGUS_APITOKEN（admin）+ ARGUS_API_TOKENS 条目。
func (s *Service) authTokens() []authToken { return authTokens(s) }

func readOrAdminByMethod(method string) string {
	if method == http.MethodGet {
		return "read"
	}
	return "admin"
}

func hasAnyPrefix(s string, prefixes ...string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

// requiredStaticScope 命中固定路径或高危写面时返回对应档位（ok=true）。
func requiredStaticScope(method, path string) (string, bool) {
	switch {
	case strings.HasPrefix(path, "/controlplane/"):
		// 控制面没有「只读」档：列 unknown/租约本身就是处置现场信息，GET 也要 admin。
		return "admin", true
	case strings.HasPrefix(path, "/merges"):
		// 受控合并写面（preview/confirm/reconcile）：最高危远端写面，一律 admin。
		// 资格门读面与决策依据别名放 read（v10.0.0 契约：mergeEligibility 改 read 档可看，
		// 决策依据与 /console/merge-decision-basis 同档）——只读展示不放行任何远端写。
		if method == http.MethodGet && (path == "/merges/eligibility" || path == "/merges/decision-basis") {
			return "read", true
		}
		return "admin", true
	case hasAnyPrefix(path, "/fix-approvals", "/fix-push"):
		// 高危修复审批票与推送 preview/confirm：放行即改远端分支，读写一律 admin。
		return "admin", true
	case path == "/auth/login" || path == "/auth/accept-invite":
		// 公开端点不挂 authMw；此分支仅防误挂时的兜底。
		return "read", true
	case path == "/auth/invites":
		return "admin", true // 邀请是成员管理面
	case path == "/auth/logout" || path == "/auth/me" || path == "/auth/password":
		return "read", true // 已登录即可（会话身份与旧密码在方法内校验）
	case path == "/audit" || strings.HasPrefix(path, "/console/audits"):
		return "read", true // 审计读面：由 canReadAudit(ctx) 精确放行 admin / auditor / 超管
	case path == "/console/findings/batch-suppress" || path == "/console/fix-approvals/batch-decide":
		return "admin", true // 批量抑制 / 批量裁决高危写面
	case method != http.MethodGet && hasAnyPrefix(path, "/auth/members", "/auth/invites"):
		return "admin", true // 成员与邀请写面（GET 由服务层 canManage 返回可读业务 403）
	case path == "/ask" || strings.HasPrefix(path, "/ask/"):
		return "read", true // 审查问答只读（含 v9.5.0 流式/历史/清空个人会话；不涉及仓库写面）
	case method == http.MethodPost && strings.HasPrefix(path, "/findings/"):
		return "admin", true
	case strings.HasPrefix(path, "/repo-settings") &&
		(method == http.MethodPut || method == http.MethodDelete):
		return "admin", true
	case method == http.MethodPost && strings.HasPrefix(path, "/tasks/") && strings.HasSuffix(path, "/handoff"):
		// V14-b 主动接管（#346）：接管是业务裁定面（canDecide = admin 档 +
		// 维护者/部署超管），POST 兜底 ci 档不放行；仓库维度在方法内 taskVisible。
		return "admin", true
	case path == "/agents/set-enabled":
		// v9.4.0 插件能力开关：Hub 管控面写入（POST 语义不落 ci 兜底——
		// fail-closed 纪律：新增写路由显式收口 admin）。
		return "admin", true
	case method == http.MethodGet && strings.HasPrefix(path, "/bots/") && strings.HasSuffix(path, "/export"):
		// V12-a Bot 导出：含 instructions 正文，按写面处理（admin 档）。
		return "admin", true
	default:
		return "", false
	}
}

// requiredRegistrationScope 命中配置/策略注册面时返回读=read、写=admin。
func requiredRegistrationScope(method, path string) (string, bool) {
	if hasAnyPrefix(path,
		"/bots", "/bot-templates",
		"/workflows", "/workflow-templates",
		"/harness-profiles",
		"/review-policies", "/repo-policy",
		"/feedback", // V15 误报反馈：读=read、写（提交/删除）=admin
	) {
		return readOrAdminByMethod(method), true
	}
	return "", false
}

// requiredScope 方法+路径 → 所需权限档：/controlplane/*（控制面人工介入，读写
// 一律全局 admin）、POST /findings/*（误报抑制写库）与 PUT|DELETE
// /repo-settings*（按仓配置是信任面写入）= admin；其余 POST/DELETE（建任务、
// MCP 会话）= ci；PUT 兜底 admin——写语义缺省最严档，新增写路由漏配 scope 时
// fail-closed 而非裸放 read；读面 = read。
func requiredScope(method, path string) string {
	if scope, ok := requiredStaticScope(method, path); ok {
		return scope
	}
	if scope, ok := requiredRegistrationScope(method, path); ok {
		return scope
	}
	switch method {
	case http.MethodPost, http.MethodDelete:
		return "ci"
	case http.MethodPut:
		return "admin"
	default:
		return "read"
	}
}

// scopeKey 请求鉴权 scope 的 ctx 键（BearerMiddleware 写入，工具级二次判定读取）。
var scopeKey = ctxscope.NewKey[string]("argus/service.scope")

// ContextWithScope 把鉴权授予的 scope 写入 ctx（v3.128.0 scope 透传）。
func ContextWithScope(ctx context.Context, scope string) context.Context {
	return ctxscope.With(ctx, scopeKey, scope)
}

// ScopeFromContext 取请求的鉴权 scope；未鉴权路径返回空串（fail-closed 判据）。
func ScopeFromContext(ctx context.Context) string {
	s, _ := ctxscope.From(ctx, scopeKey)
	return s
}

// tokenFPKey 请求 token 指纹的 ctx 键（v3.137.0 取证面）。
var tokenFPKey = ctxscope.NewKey[string]("argus/service.token_fp")

// ContextWithTokenFP 写入请求 token 指纹（sha256 前 8 字节 hex，非原 token）。
func ContextWithTokenFP(ctx context.Context, fp string) context.Context {
	return ctxscope.With(ctx, tokenFPKey, fp)
}

// TokenFPFromContext 取请求 token 指纹（内部路径无 token = 空串）。
func TokenFPFromContext(ctx context.Context) string {
	s, _ := ctxscope.From(ctx, tokenFPKey)
	return s
}

// fail-closed（v3.0.1 修订——原实现在 APIToken 未配置时直接放行，等于鉴权裸奔）：
// token 表全空（ARGUS_APITOKEN 与 ARGUS_API_TOKENS 均未配置）时 🔒 路由一律拒绝
// 服务（webhook/健康检查不受影响）。v3.87.0 起带 scope 分级：命中 token 后按
// 方法+路径所需档位校验（admin ⊇ ci ⊇ read），不足 403。
func (s *Service) BearerMiddleware() app.HandlerFunc { return bearerMiddleware(s) }

// tokenRateOK 每 token 速率闸（v3.135.0；v3.147.0 换 oekit ratelimit.KeyedLimiter）：
// 每 token 独立令牌桶（rpm/60 速率、burst=max(10,rpm/6) 与此前 x/time/rate 参数
// 等价），闲置 1h 的 key 由库清理协程驱逐（token 集合有界，驱逐仅重置闲置桶）。
// APIRateRPM<=0 = 关闭；sync.Once 懒建，不开限速的实例不起清理协程。
func (s *Service) tokenRateOK(ctx context.Context, rawToken string) bool {
	return tokenRateOK(s, ctx, rawToken)
}

// tokenHash 限速键指纹（不把原始 token 放 map 键）。
func tokenHash(tok string) string {
	return encoding.Sha256(tok)[:16] // 前 8 字节 hex = 16 字符
}

// ---------- TaskAPI ----------

// corsAllowedOrigin 判定请求 Origin 是否命中 CORS 白名单（#104）。清单空 =
// 不校验（兼容形态）；无 Origin 头（非浏览器跨站形态）恒放行。
func (s *Service) corsAllowedOrigin(origin string) bool {
	if origin == "" || len(s.Cfg.CORSAllowOrigins) == 0 {
		return true
	}
	for _, o := range s.Cfg.CORSAllowOrigins {
		if strings.EqualFold(strings.TrimSpace(o), origin) {
			return true
		}
	}
	return false
}

// CORSMiddleware Origin 校验（#104）：配置 ARGUS_CORS_ALLOW_ORIGINS 后，带
// Origin 头的请求须命中清单，否则 403——/mcp JSON-RPC 与 share 链接的跨站
// 面在此收口（此前零校验）。
func (s *Service) CORSMiddleware() app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		if !s.corsAllowedOrigin(string(c.GetHeader("Origin"))) {
			s.log().Warn("argus.cors.origin_denied", "origin", string(c.GetHeader("Origin")))
			mw.ErrorResp(c, http.StatusForbidden, "Origin 不在允许清单（ARGUS_CORS_ALLOW_ORIGINS）")
			return
		}
		c.Next(ctx)
	}
}
