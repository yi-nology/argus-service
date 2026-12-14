// bootstrap_defaults.go —— 内置默认插件清单与专业人设（v2026-12-14 从
// bootstrap.go 拆出：撞 400 行架构阈值；同包零 API 变化）。

package bootstrap

import (
	"slices"
	"strings"

	"github.com/yi-nology/argus/internal/plugin"
)

// reviewerFocus 不同 builtin 审查插件的人设差异（correctness / security /
// schema-consistency——专业的事交给专业的：schema agent 只做跨文件定义对账，
// 不越界报通用逻辑问题）。
func reviewerFocus(name string, skills []string) string {
	switch {
	case slices.Contains(skills, "security") || strings.Contains(strings.ToLower(name), "security"):
		return "聚焦安全审查：注入（SQL/命令/XSS）、越权、敏感信息泄漏、不安全反序列化、路径穿越、弱随机、错误处理中的信息泄露。"
	case strings.Contains(strings.ToLower(name), "schema"):
		return "聚焦数据 schema 一致性：核对 diff 中新增/修改的 SQL 语句、表名、列名、字段引用与仓库内 schema 定义源的一致性。" +
			"必须先用工具读取仓内定义源（DDL/建表语句、数据摄入与建模定义、ORM 模型、结构体 tag）逐一核对：" +
			"列/表是否存在、列名是否与真实列一致（如投影用了自造别名 ip_0 而表实际列为 ip4_0/ip6_0）、" +
			"类型与语义是否匹配。发现不存在或改名的列/表时给出 high 级 finding 并给出修正写法；" +
			"仓内找不到定义源时省略该条并在 notes 说明，不得臆断。引用 schema 定义源作证据时写完整相对路径" +
			"（经工具实际读过的仓内文件服务端可核验）。"
	default:
		return "聚焦正确性审查：逻辑错误、边界条件、并发与竞态、资源泄漏、错误被吞、空指针/越界；" +
			"涉及公共库/参数解析迁移时须对照库实现核查边界语义回归（空串参数、未初始化环境变量污染、-- 等特殊标志）；" +
			"涉及版本号/退出码/契约变更时须核查文档与测试断言中是否残留旧字面量漏改。"
	}
}

// defaultPluginsFile 内置默认插件配置（plugins.yaml 缺失时的兜底，等价 design §12 示例）。
func defaultPluginsFile() *plugin.PluginsFile {
	yes := true
	enabledFalse := false
	return &plugin.PluginsFile{Agents: []plugin.AgentDecl{
		{
			Name: "requirement-compliance", Kind: "builtin",
			Skills: []string{plugin.SkillRequirementCompliance},
			Needs:  []string{"diff", "repo-file-read", "requirement-spec"},
			Cost:   plugin.CostHeavy, Timeout: "600s", LockRepoConfig: true,
			SkillRefs: []string{"ocr-grading"}, Enabled: &yes,
		},
		{
			Name: "correctness", Kind: "builtin",
			Skills: []string{plugin.SkillCodeReview},
			Needs:  []string{"diff", "repo-file-read"},
			// 600s（v5.2.1）：300s 在推理型模型（mimo-v2.6-pro 实测）下频繁
			// context deadline exceeded——单次审查链含工具核实，推理耗时不可控。
			Cost: plugin.CostStandard, Timeout: "600s", Enabled: &yes,
		},
		{
			Name: "security", Kind: "builtin",
			Skills: []string{plugin.SkillCodeReview},
			Needs:  []string{"diff", "repo-file-read"},
			// 600s（v5.2.1）：原 120s 对推理模型过紧（同上实测），锁定插件
			// 超时失败还会打完备性告警。
			Cost: plugin.CostHeavy, Timeout: "600s", LockRepoConfig: true, Enabled: &yes,
		},
		{
			// schema-consistency 数据 schema 一致性专业选手（2026-12-14，
			// MR!370 实弹教训：diff-only 通用插件抓不到「SQL 引用了不存在的
			// 列 ip_0（真列 ip4_0/ip6_0）」这类跨文件定义失配——需要专门
			// 读仓内 schema 定义源对账的 agent 当班）。
			Name: "schema-consistency", Kind: "builtin",
			Skills: []string{plugin.SkillCodeReview},
			Needs:  []string{"diff", "repo-file-read"},
			Cost:   plugin.CostStandard, Timeout: "900s", Enabled: &yes,
		},
		{
			Name: "ocr", Kind: "cli",
			Skills: []string{plugin.SkillCodeReview},
			Needs:  []string{"working-copy"},
			// 按 PATH 解析（LookPath 失败 → 插件停用且可观测），不硬编码个人机器路径
			Cmd:  []string{"ocr", "review", "--format", "json"},
			Mode: "full", Cost: plugin.CostHeavy, Timeout: "300s", Enabled: &yes,
		},
		{
			Name: "review-service", Kind: "remote", Protocol: "mcp",
			Skills: []string{plugin.SkillCodeReview},
			Cost:   plugin.CostStandard, Timeout: "180s", Enabled: &yes,
		},
		{
			Name: "frontend-visual", Kind: "remote", Protocol: "a2a",
			Skills:  []string{plugin.SkillVisualCheck},
			Needs:   []string{"preview-url"},
			Enabled: &enabledFalse,
		},
	}}
}
