// service_webhook_secrets.go —— Webhook 签名密钥候选集与租户归属校验。
//
// 从 service_impl_webhook.go 拆出（同包，超过 400 行阈值）：签名先于载荷可信，
// 平台全局 secret 与各租户 profile secret 只能候选集轮试；候选随带归属租户，
// 验签通过后与 payload 反查出的租户比对（2026-12-05 审计：跨租户伪造面）。
package service

// webhookSecretCandidate 一条签名密钥候选及其归属租户集合。
// tenants == nil 表示平台全局 secret（实例级主密钥，不限租户）；否则为配置了
// 该 secret 的租户集合（同一 secret 可被多个租户复用，故是集合而非单值）。
type webhookSecretCandidate struct {
	secret  string
	tenants map[string]bool
}

// webhookSecretCandidates 平台签名密钥候选集（#82）：全局 secret 打头 +
// TenantProfiles 各租户该平台 secret（去重并合并归属租户）。签名验证先于
// 载荷可信，租户归属反查在签名之后——候选集轮试是本问题的正解形态；
// 归属信息随候选返回，供验签后的租户一致性校验（2026-12-05 审计）。
func (s *Service) webhookSecretCandidates(platform, global string) []webhookSecretCandidate {
	out := []webhookSecretCandidate{{secret: global}} // tenants=nil：全局主密钥
	idx := map[string]int{global: 0}
	for tid, prof := range s.Cfg.TenantProfiles {
		pc, ok := prof.Platforms[platform]
		if !ok || pc.Secret == "" {
			continue
		}
		if i, seen := idx[pc.Secret]; seen {
			// 与全局或前序租户重复：只并租户集合；全局候选保持 tenants=nil。
			if out[i].tenants != nil {
				out[i].tenants[tid] = true
			}
			continue
		}
		idx[pc.Secret] = len(out)
		out = append(out, webhookSecretCandidate{secret: pc.Secret, tenants: map[string]bool{tid: true}})
	}
	return out
}

// webhookSecretAllowsTenant 验签命中的密钥是否可用于解析出的仓库租户：
// 全局密钥（tenants==nil）是实例级主密钥、不限租户；租户密钥只认其归属集合
// （同一 secret 可被多租户复用，集合匹配）。nil 候选（无候选循环）保守放行——
// 后续仓库坐标/平台准入/签名链仍各自 fail-closed。
func webhookSecretAllowsTenant(c *webhookSecretCandidate, resolved string) bool {
	if c == nil || c.tenants == nil {
		return true
	}
	return c.tenants[resolved]
}
