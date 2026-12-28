// service_hand_routes.go —— 手挂路由（Register*Routes）授权矩阵单源。
//
// IDL 生成路由的授权门在 routeAuthzMatrix；本清单补 Register*Routes 手挂面。
// 两份清单在 AuthzMatrix() 合并，e2e 探针/矩阵对账与包内注册对账测试
// （service_hand_routes_test.go）共同钉住「新挂路由必须登记、登记必须真挂」。
package service

// HandRouteList 手挂路由授权矩阵行（Method/Path 与各 Register*Routes 逐字对齐）。
//
// Public 行（无 BearerMiddleware）只用于注册对账，探针跳过——协议端点
// 免鉴权是设计背书（SSO 流程 / 客户端遥测），不是漏挂。
func HandRouteList() []RouteAuthzRow {
	return []RouteAuthzRow{
		// —— 系统信息 + 合并人工决策依据（service_system_routes.go）——
		{"GET", "/system/info", AuthzGateExempt, "实例元数据（版本/占用/依赖），无仓库数据维度"},
		{"GET", "/console/merge-decision-basis", AuthzGateRepo, "合并决策依据（方法内 Authorize；与 /console/* 同档）"},
		{"GET", "/merges/decision-basis", AuthzGateRepo, "决策依据兼容别名（同 handler、同授权门）"},

		// —— G3 人工归因（service_findings_attribution.go）——
		{"POST", "/findings/:fp/ignore", AuthzGateRepo, "人工忽略（admin + 仓库 fail-closed，方法内 authorizeAttribution）"},
		{"POST", "/findings/:fp/addressed", AuthzGateRepo, "人工已修复（同 ignore 门）"},

		// —— V15 误报反馈闭环（service_feedback_routes.go）——
		{"POST", "/feedback", AuthzGateRepo, "提交/更新误报标注（admin + 仓库 Authorize + 审计）"},
		{"GET", "/feedback", AuthzGateRowFilter, "反馈清单（仓坐标 Authorize / 行过滤）"},
		{"DELETE", "/feedback/:id", AuthzGateRepo, "删除反馈（admin + 条目仓库 Authorize + 审计）"},

		// —— G5 学习环透明面（service_learns_routes.go）——
		{"GET", "/learnings", AuthzGateRowFilter, "学习条目清单（AuthorizeRowFilter）"},
		{"GET", "/learnings/:key", AuthzGateRepo, "条目溯源（方法内 Authorize）"},
		{"POST", "/learnings/:key/review", AuthzGateRepo, "审阅迁移（canDecide + Authorize）"},

		// —— 控制台规模化面（service_console_scale.go）——
		{"GET", "/console/tasks", AuthzGateRowFilter, "分页任务清单（token 仓约束行过滤 / AuthorizeTask 兜底）"},
		{"POST", "/console/findings/batch-suppress", AuthzGateRepo, "批量抑制（admin 档 + 条目仓库授权）"},
		{"POST", "/console/fix-approvals/batch-decide", AuthzGateExempt, "批量裁决（admin 档；维度在审批票记录）"},

		// —— 平台账户 / 租户准入（service_platforms_routes.go）——
		{"GET", "/platforms", AuthzGateExempt, "平台账户清单（canManage 实例级，无仓库维度）"},
		{"POST", "/platforms", AuthzGateExempt, "创建平台账户（canManage）"},
		{"PUT", "/platforms/:key", AuthzGateExempt, "更新平台账户（canManage；凭据 write-only）"},
		{"DELETE", "/platforms/:key", AuthzGateExempt, "删除平台账户（canManage）"},
		{"POST", "/platforms/:key/test", AuthzGateExempt, "连接测试（canManage）"},
		{"GET", "/console/platform-repos", AuthzGateExempt, "平台仓库发现（canManage）"},
		{"POST", "/console/platform-repos:register", AuthzGateExempt, "仓库登记（canManage）"},
		{"GET", "/console/tenants", AuthzGateExempt, "租户清单（canManage）"},
		{"GET", "/console/tenant-platforms", AuthzGateExempt, "租户平台矩阵（canManage）"},
		{"PUT", "/console/tenant-platforms/:tenant/:platform", AuthzGateExempt, "租户平台准入（canManage）"},
		{"DELETE", "/console/tenant-platforms/:tenant/:platform", AuthzGateExempt, "租户平台复位（canManage）"},

		// —— 审计查询面（service_audit_routes.go）——
		{"GET", "/console/audits", AuthzGateExempt, "审计清单（canReadAudit，无仓库维度）"},
		{"GET", "/console/audits/export", AuthzGateExempt, "审计导出（canReadAudit）"},

		// —— 账号生命周期（service_auth_manage_routes.go）——
		{"POST", "/auth/password", AuthzGateExempt, "改密（会话本人 + 旧密码校验）"},
		{"PUT", "/auth/members/:username/status", AuthzGateExempt, "成员启停（canManage）"},
		{"PUT", "/auth/members/:username/role", AuthzGateExempt, "成员角色（canManage）"},
		{"POST", "/auth/members/:username/reset-password", AuthzGateExempt, "重置密码（canManage）"},
		{"POST", "/auth/members/:username/revoke-sessions", AuthzGateExempt, "强踢会话（canManage）"},
		{"DELETE", "/auth/invites/:id", AuthzGateExempt, "撤销邀请（canManage）"},

		// —— G4 入站载荷读侧（service_webhook_inbound.go）——
		{"GET", "/controlplane/webhook/payloads", AuthzGateExempt, "载荷留痕清单（WebhookManageGate）"},
		{"GET", "/controlplane/webhook/payloads/:id", AuthzGateExempt, "单条载荷（WebhookManageGate）"},
		{"POST", "/controlplane/webhook/payloads/:id/replay", AuthzGateExempt, "载荷重放（WebhookManageGate）"},

		// —— G4 出站订阅面（webhookout.RegisterRoutes；注册对账在 webhookout 包内）——
		{"GET", "/controlplane/webhook/subscriptions", AuthzGateExempt, "订阅清单（WebhookManageGate）"},
		{"POST", "/controlplane/webhook/subscriptions", AuthzGateExempt, "创建订阅（WebhookManageGate；Secret 一次性回显）"},
		{"DELETE", "/controlplane/webhook/subscriptions/:id", AuthzGateExempt, "删除订阅（WebhookManageGate）"},
		{"POST", "/controlplane/webhook/subscriptions/:id/enable", AuthzGateExempt, "启用订阅（WebhookManageGate）"},
		{"POST", "/controlplane/webhook/subscriptions/:id/disable", AuthzGateExempt, "停用订阅（WebhookManageGate）"},
		{"GET", "/controlplane/webhook/deliveries", AuthzGateExempt, "投递账本（WebhookManageGate）"},
		{"POST", "/controlplane/webhook/deliveries/:id/replay", AuthzGateExempt, "死信重投（WebhookManageGate）"},

		// —— 公开面（无 BearerMiddleware；探针跳过）——
		{"POST", "/telemetry/client", AuthzGateExempt, "公开：客户端错误遥测（D8，登录前故障面）"},
		{"GET", "/auth/sso/config", AuthzGateExempt, "公开：SSO 提供方配置"},
		{"GET", "/auth/sso/login", AuthzGateExempt, "公开：SSO 跳转起始"},
		{"GET", "/auth/sso/callback", AuthzGateExempt, "公开：SSO 授权回调"},
		{"POST", "/auth/sso/exchange", AuthzGateExempt, "公开：SSO code 换 token"},
	}
}

// HandPublicPaths 免鉴权手挂面（探针跳过清单；与注册处「不挂 auth」逐字对应）。
func HandPublicPaths() map[string]bool {
	return map[string]bool{
		"POST /telemetry/client":  true,
		"GET /auth/sso/config":    true,
		"GET /auth/sso/login":     true,
		"GET /auth/sso/callback":  true,
		"POST /auth/sso/exchange": true,
	}
}

// HandProtectedPaths 需鉴权手挂面（探针打 401 的清单）。
func HandProtectedPaths() []string {
	out := make([]string, 0, 32)
	for _, r := range HandRouteList() {
		if HandPublicPaths()[r.Method+" "+r.Path] {
			continue
		}
		out = append(out, r.Method+" "+r.Path)
	}
	return out
}
