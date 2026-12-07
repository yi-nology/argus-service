package bot

import "strings"

// Template 内置 Bot 模板（V12-a：静态清单，不落库）。模板不含 harness——
// harness 是部署相关的信任锚点，由用户在克隆时选择；模板只给角色/指令/
// 触发器/门禁的建议值。
type Template struct {
	Key          string
	Name         string
	Description  string
	Role         string
	GateMode     string
	Instructions string
	SkillRefs    []string
	Triggers     Triggers
}

// Templates 返回内置模板（切片副本；元素按值复制，调用方修改不影响单源）。
func Templates() []Template {
	out := make([]Template, len(templates))
	copy(out, templates)
	return out
}

// FindTemplate 按 key 取模板。
func FindTemplate(key string) (Template, bool) {
	key = strings.TrimSpace(key)
	for _, t := range templates {
		if t.Key == key {
			return t, true
		}
	}
	return Template{}, false
}

// ToConfig 从模板生成一份可校验的配置（克隆入口）。harness 由调用方给
// （必须是已装配插件，信任锚点校验在 service 层）。
func (t Template) ToConfig(slug, harness string) (Config, error) {
	cfg := Config{
		SchemaVersion: SchemaV1,
		Slug:          slug,
		Name:          t.Name,
		Description:   t.Description,
		Role:          t.Role,
		Harness:       harness,
		GateMode:      t.GateMode,
		Instructions:  t.Instructions,
		SkillRefs:     append([]string(nil), t.SkillRefs...),
		Triggers: Triggers{
			Paths:  append([]string(nil), t.Triggers.Paths...),
			Labels: append([]string(nil), t.Triggers.Labels...),
			Events: append([]string(nil), t.Triggers.Events...),
		},
	}
	cfg.Normalize()
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// templates 内置模板单源（顺序 = UI 展示顺序）。
var templates = []Template{
	{
		Key:         "general-reviewer",
		Name:        "通用审查",
		Description: "通用代码缺陷：正确性、边界条件、错误处理与可维护性。",
		Role:        RoleGeneral,
		GateMode:    GateAdvisory,
		Instructions: "审查本次变更的正确性与健壮性：边界条件、错误处理、空值、资源释放、" +
			"并发安全与可维护性。只报告有代码证据的问题，给出触发条件与修复建议。",
		SkillRefs: []string{"general-review"},
	},
	{
		Key:         "security-auditor",
		Name:        "安全审计",
		Description: "注入、越权、认证绕过、密钥泄漏与不安全反序列化。",
		Role:        RoleSecurity,
		GateMode:    GateBlocking,
		Instructions: "审查本次变更的安全风险：注入（SQL/命令/模板）、越权与认证绕过、" +
			"密钥/凭证泄漏、不安全反序列化、路径穿越与 SSRF。每个问题必须给出代码证据、" +
			"触发条件与可利用性判断；无法证实的不要报为高危。",
		SkillRefs: []string{"security-review"},
		Triggers: Triggers{
			Paths: []string{"**/auth/**", "**/iam/**", "**/permission/**", "**/security/**"},
		},
	},
	{
		Key:         "architecture-reviewer",
		Name:        "架构审查",
		Description: "分层边界、循环依赖、接口契约与模块耦合。",
		Role:        RoleArchitecture,
		GateMode:    GateAdvisory,
		Instructions: "审查本次变更是否违反架构边界：分层依赖方向、循环依赖、接口契约、" +
			"模块耦合与职责漂移。给出跨文件证据链（改动侧 file:line 与消费侧 file:line）。",
		SkillRefs: []string{"architecture-review"},
	},
	{
		Key:         "requirement-reviewer",
		Name:        "需求验收",
		Description: "PRD/Issue/验收标准（AC）的完成度与范围蔓延。",
		Role:        RoleRequirement,
		GateMode:    GateBlocking,
		Instructions: "按需求/Issue 的验收标准逐条判定实现完成度（implemented/partial/" +
			"missing/unverifiable），标出范围蔓延。每条判定必须有代码证据（file:line）；" +
			"无法验证的标 unverifiable，不得猜测。",
		SkillRefs: []string{"requirement-compliance"},
	},
	{
		Key:         "go-expert",
		Name:        "Go 并发专家",
		Description: "Goroutine 泄漏、Context 取消、Channel 阻塞与竞态。",
		Role:        RoleGoConcurrency,
		GateMode:    GateBlocking,
		Instructions: "审查 Go 并发正确性：goroutine 泄漏、context 取消与超时传播、" +
			"channel 阻塞/关闭、共享状态竞态、锁顺序与资源释放。每个问题给出触发条件、" +
			"代码证据与修复建议；能给出竞态复现路径的优先。",
		SkillRefs: []string{"go-concurrency"},
		Triggers: Triggers{
			Paths: []string{"**/*.go"},
		},
	},
	{
		Key:         "database-reviewer",
		Name:        "数据库审查",
		Description: "SQL、事务、索引、迁移与数据一致性。",
		Role:        RoleDatabase,
		GateMode:    GateAdvisory,
		Instructions: "审查数据库变更：SQL 正确性与注入面、事务边界、索引命中、迁移的" +
			"可重放/可回滚与数据一致性。DDL 变更必须指出锁表风险与在线变更方案。",
		SkillRefs: []string{"database-review"},
		Triggers: Triggers{
			Paths: []string{"**/migrations/**", "**/*.sql", "**/schema/**"},
		},
	},
	{
		Key:         "kubernetes-reviewer",
		Name:        "Kubernetes 审查",
		Description: "K8s/Helm/RBAC/资源配置与安全上下文。",
		Role:        RoleKubernetes,
		GateMode:    GateAdvisory,
		Instructions: "审查 Kubernetes/Helm 变更：资源 requests/limits、探针、RBAC 最小" +
			"权限、securityContext、网络策略、滚动更新与回滚。配置错误必须给出具体字段证据。",
		SkillRefs: []string{"kubernetes-review"},
		Triggers: Triggers{
			Paths: []string{"**/*.yaml", "**/*.yml", "**/charts/**", "**/helm/**"},
		},
	},
	{
		Key:         "api-contract-reviewer",
		Name:        "API 契约审查",
		Description: "IDL/OpenAPI 兼容性与破坏性变更。",
		Role:        RoleAPIContract,
		GateMode:    GateBlocking,
		Instructions: "审查 API 契约变更：IDL/OpenAPI 的向后兼容性、字段增删改的破坏面、" +
			"默认值与必填语义、错误码稳定性。破坏性变更必须标出受影响调用方与迁移方案。",
		SkillRefs: []string{"api-contract-review"},
		Triggers: Triggers{
			Paths: []string{"**/*.thrift", "**/openapi*.yaml", "**/openapi*.yml", "**/*.proto"},
		},
	},
	{
		Key:         "test-reviewer",
		Name:        "测试审查",
		Description: "测试充分性、边界条件与断言有效性。",
		Role:        RoleTest,
		GateMode:    GateAdvisory,
		Instructions: "审查测试变更：是否覆盖新增分支与边界条件、断言是否有效（非只断言" +
			"不报错）、是否存在脆弱测试与共享状态。指出缺失的关键用例并给出建议。",
		SkillRefs: []string{"test-review"},
		Triggers: Triggers{
			Paths: []string{"**/*_test.go", "**/test/**", "**/tests/**"},
		},
	},
	{
		Key:         "distributed-reviewer",
		Name:        "分布式系统审查",
		Description: "幂等、重试、锁、事务与故障恢复。",
		Role:        RoleDistributed,
		GateMode:    GateAdvisory,
		Instructions: "审查分布式正确性：幂等键、重试与退避、至少一次/恰好一次语义、" +
			"锁与租约、事务边界、故障恢复与对账。指出重复执行/部分失败下的错误路径。",
		SkillRefs: []string{"distributed-review"},
		Triggers: Triggers{
			Paths: []string{"**/scheduler/**", "**/worker/**", "**/queue/**", "**/lease/**"},
		},
	},
	{
		Key:         "dependency-auditor",
		Name:        "依赖审计",
		Description: "依赖漏洞、许可证与供应链风险。",
		Role:        RoleDependency,
		GateMode:    GateAdvisory,
		Instructions: "审查依赖变更：新增/升级依赖的漏洞面、许可证兼容性、维护状态与" +
			"供应链风险。指出需要人工确认的许可证与不可信源。",
		SkillRefs: []string{"dependency-audit"},
		Triggers: Triggers{
			Paths: []string{"**/go.mod", "**/go.sum", "**/package-lock.json", "**/pnpm-lock.yaml"},
		},
	},
	{
		Key:         "release-auditor",
		Name:        "发布审计",
		Description: "版本发布、迁移顺序与回滚风险。",
		Role:        RoleRelease,
		GateMode:    GateBlocking,
		Instructions: "审查发布相关变更：版本号一致性、迁移与代码的部署顺序、回滚路径、" +
			"配置/密钥变更的兼容性。任何不可回滚变更必须显式标注并要求人工确认。",
		SkillRefs: []string{"release-audit"},
		Triggers: Triggers{
			Labels: []string{"release", "hotfix"},
		},
	},
}
