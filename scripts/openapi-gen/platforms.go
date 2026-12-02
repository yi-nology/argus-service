// platforms.go —— 平台账户管理面（/platforms）手挂路由的 DTO schema。与
// internal/service/service_impl_platforms.go 的 JSON 标签逐字段对齐（生成面
// 手写副本，字段变更需同步两侧——注释即同步提醒）。凭据字段只进不出：
// 读侧视图是 has_* 布尔，写侧入参才含明文（write-only 语义）。

package main

// renderPlatformsSchemas 平台账户管理面 schema（view 读侧 + input 写侧）。
func renderPlatformsSchemas(e *emitter) {
	e.line("PlatformAccountView:")
	e.push()
	e.line("type: object")
	e.line("description: %s", q("平台账户读侧视图（凭据 write-only：只出 has_* 布尔，绝不出明文）"))
	e.line("required: [key, name, type, skip_tls, is_default, has_token, has_write_token, has_secret, source, env_present]")
	e.line("properties:")
	e.push()
	for _, p := range []struct{ name, typ, desc string }{
		{"key", "string", "平台键（SupportedPlatforms 词表）"},
		{"name", "string", "展示名"},
		{"type", "string", "平台类型（=key，SDK 派发判据）"},
		{"base_url", "string", "实例地址（GitHub 公网可空）"},
		{"token_style", "string", "认证头风格覆盖（bearer/private/空=平台默认）"},
		{"skip_tls", "boolean", "跳过 TLS 校验"},
		{"is_default", "boolean", "默认平台（实例账户单一默认；新建审查表单缺省取 deployed_platforms[0]）"},
		{"source", "string", "来源：account=DB 账户行（可编辑/删除）；env=仅 env 装配（只读可测试）"},
		{"env_present", "boolean", "同名 env 装配是否存在（账户卡片显示「继承 env」）"},
		{"has_token", "boolean", "是否已配访问令牌（明文不出）"},
		{"has_write_token", "boolean", "是否已配写凭证（明文不出）"},
		{"has_secret", "boolean", "是否已配 webhook 签名密钥（明文不出）"},
		{"last_test_at", "string", "最近连接测试时刻（RFC3339）"},
		{"last_test_result", "string", "最近测试结果（ok / err:<msg>）"},
		{"updated_at", "string", "更新时刻（RFC3339）"},
	} {
		e.line("%s:", p.name)
		e.push()
		switch p.typ {
		case "boolean":
			e.line("type: boolean")
		default:
			e.line("type: %s", p.typ)
		}
		e.line("description: %s", q(p.desc))
		e.pop()
	}
	e.pop()
	e.pop()

	e.line("PlatformAccountInput:")
	e.push()
	e.line("type: object")
	e.line("description: %s", q("平台账户写侧入参（凭据 write-only：留空=保持原值；新建 token 必填，仅 env 已有凭证时可留空继承）"))
	e.line("required: [name]")
	e.line("properties:")
	e.push()
	for _, p := range []struct{ name, typ, desc string }{
		{"key", "string", "平台键（新建必填；PUT 以路径 :key 为准）"},
		{"name", "string", "展示名（必填）"},
		{"base_url", "string", "实例地址"},
		{"token", "string", "访问令牌（write-only；留空=保持原值）"},
		{"write_token", "string", "写凭证（write-only；留空=回落 token）"},
		{"secret", "string", "webhook 签名密钥（write-only；留空=保持原值）"},
		{"token_style", "string", "bearer|private|空"},
		{"skip_tls", "boolean", "跳过 TLS 校验"},
		{"is_default", "boolean", "默认平台"},
	} {
		e.line("%s:", p.name)
		e.push()
		switch p.typ {
		case "boolean":
			e.line("type: boolean")
		default:
			e.line("type: %s", p.typ)
		}
		e.line("description: %s", q(p.desc))
		e.pop()
	}
	e.pop()
	e.pop()

	e.line("PlatformAccountsData:")
	e.push()
	e.line("type: object")
	e.line("description: %s", q("平台账户清单"))
	e.line("properties:")
	e.push()
	e.line("platforms:")
	e.push()
	e.line("type: array")
	e.line("items:")
	e.push()
	e.line("$ref: %s", q("#/components/schemas/PlatformAccountView"))
	e.pop()
	e.pop()
	e.line("total:")
	e.push()
	e.line("type: integer")
	e.pop()
	e.pop()
	e.pop()

	e.line("PlatformAccountData:")
	e.push()
	e.line("type: object")
	e.line("description: %s", q("写后回执：platform=合并视图；runtime_applied=false 时 warning 说明运行时未生效原因"))
	e.line("properties:")
	e.push()
	e.line("platform:")
	e.push()
	e.line("$ref: %s", q("#/components/schemas/PlatformAccountView"))
	e.pop()
	e.line("runtime_applied:")
	e.push()
	e.line("type: boolean")
	e.line("description: %s", q("运行时是否已热装配成功（false=已落库但 SDK 重建失败）"))
	e.pop()
	e.line("warning:")
	e.push()
	e.line("type: string")
	e.line("description: %s", q("运行时装配失败原因（脱敏；仅在 runtime_applied=false 时出现）"))
	e.pop()
	e.line("notice:")
	e.push()
	e.line("type: string")
	e.line("description: %s", q("新平台默认对租户关闭的提示（请到租户平台页启用）"))
	e.pop()
	e.pop()
	e.pop()

	e.line("PlatformAccountTestData:")
	e.push()
	e.line("type: object")
	e.line("description: %s", q("连接测试结果（能力面实测）"))
	e.line("properties:")
	e.push()
	for _, p := range []struct{ name, typ, desc string }{
		{"connected", "boolean", "连通性"},
		{"message", "string", "结果消息（错误体已脱敏）"},
		{"user_name", "string", "令牌身份"},
		{"can_list_repos", "boolean", "可列仓库"},
		{"can_read_cr", "boolean", "可读 PR/MR"},
		{"can_write_cr", "boolean", "可写评审"},
		{"can_webhook", "boolean", "可管理 webhook"},
	} {
		e.line("%s:", p.name)
		e.push()
		switch p.typ {
		case "boolean":
			e.line("type: boolean")
		default:
			e.line("type: %s", p.typ)
		}
		e.line("description: %s", q(p.desc))
		e.pop()
	}
	e.pop()
	e.pop()

	renderTenantPlatformSchemas(e)
}

// renderPlatformReposSchemas 平台仓库发现面 schema（v9.3.0 关联批；与
// service_platform_repos.go 的 JSON 标签逐字段对齐——生成面手写副本）。
func renderPlatformReposSchemas(e *emitter) {
	e.line("PlatformRepoView:")
	e.push()
	e.line("type: object")
	e.line("description: %s", q("平台侧仓库视图（投影白名单：坐标+元数据位，不透出 clone URL/权限面）"))
	e.line("required: [platform, owner, repo, full_name, private, archived]")
	e.line("properties:")
	e.push()
	for _, p := range []struct{ name, typ, desc string }{
		{"platform", "string", "平台键"},
		{"owner", "string", "owner / 组织"},
		{"repo", "string", "仓库名"},
		{"full_name", "string", "平台侧全名（owner/repo）"},
		{"description", "string", "仓库描述"},
		{"default_branch", "string", "默认分支"},
		{"private", "boolean", "是否私有仓"},
		{"archived", "boolean", "是否归档仓"},
	} {
		e.line("%s:", p.name)
		e.push()
		switch p.typ {
		case "boolean":
			e.line("type: boolean")
		default:
			e.line("type: %s", p.typ)
		}
		e.line("description: %s", q(p.desc))
		e.pop()
	}
	e.pop()
	e.line("PlatformReposRegisterInput:")
	e.push()
	e.line("type: object")
	e.line("description: %s", q("批量登记 tenant_repos 路由表（登记即独占：同坐标换租户=覆盖）"))
	e.line("required: [platform, repos]")
	e.line("properties:")
	e.push()
	e.line("platform:")
	e.push()
	e.line("type: string")
	e.line("description: %s", q("平台键（SupportedPlatforms 词表）"))
	e.pop()
	e.line("repos:")
	e.push()
	e.line("type: array")
	e.line("description: %s", q("坐标条目（≤200）"))
	e.line("items:")
	e.push()
	e.line("type: object")
	e.line("required: [owner, repo]")
	e.line("properties:")
	e.push()
	e.line("owner: {type: string, description: %s}", q("owner / 组织"))
	e.line("repo: {type: string, description: %s}", q("仓库名"))
	e.pop()
	e.pop()
	e.pop()
	e.pop()
	e.pop()
}

// PlatformReposData / PlatformReposRegisterData 信封 data schema（v9.3.0）。
func renderPlatformReposDataSchemas(e *emitter) {
	e.line("PlatformReposData:")
	e.push()
	e.line("type: object")
	e.line("description: %s", q("平台侧可访问仓库清单"))
	e.line("properties:")
	e.push()
	e.line("platform:")
	e.push()
	e.line("type: string")
	e.pop()
	e.line("repos:")
	e.push()
	e.line("type: array")
	e.line("items:")
	e.push()
	e.line("$ref: %s", q("#/components/schemas/PlatformRepoView"))
	e.pop()
	e.pop()
	e.line("total:")
	e.push()
	e.line("type: integer")
	e.pop()
	e.pop()
	e.line("PlatformReposRegisterData:")
	e.push()
	e.line("type: object")
	e.line("description: %s", q("登记结果（registered=成功登记条数，tenant=归属租户）"))
	e.line("properties:")
	e.push()
	e.line("registered:")
	e.push()
	e.line("type: integer")
	e.pop()
	e.line("tenant:")
	e.push()
	e.line("type: string")
	e.pop()
	e.pop()
}
