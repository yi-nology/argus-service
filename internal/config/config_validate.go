// config_validate.go —— 启动期校验面：Validate 规整 + WarnOnly 告警 + embedding 缺配探测。
package config

import (
	"fmt"
	"strings"

	"github.com/yi-nology/argus/internal/reportmode"
	"github.com/yi-nology/argus/internal/reporttmpl"
)

// Validate 启动期校验：规整并发/突发下界并对显式非法枚举 fail-closed 拒启。
func (c *Config) Validate() error {
	if c.PluginMaxConcurrent <= 0 {
		c.PluginMaxConcurrent = 1
	}
	if c.MaxConcurrentTasks <= 0 {
		c.MaxConcurrentTasks = 1
	}
	if c.LLMRateBurst <= 0 {
		c.LLMRateBurst = c.MaxConcurrentTasks
	}
	if c.WebhookMaxBody <= 0 {
		c.WebhookMaxBody = 1 << 20 // 1MB
	}
	if c.ReportMode != "" && !reportmode.IsValid(c.ReportMode) {
		return fmt.Errorf("config: ARGUS_REPORT_MODE 非法（词表 simple|detailed|both）: %q", c.ReportMode)
	}
	if c.ReportTemplate != "" && !reporttmpl.IsValid(c.ReportTemplate) {
		return fmt.Errorf("config: ARGUS_REPORT_TEMPLATE 非法（词表 standard|analyst|minimal）: %q", c.ReportTemplate)
	}
	if c.FixPushMode != "" && c.FixPushMode != "branch" && c.FixPushMode != "direct" && c.FixPushMode != "confirm" {
		return fmt.Errorf("config: ARGUS_FIX_PUSH 非法（词表 branch|direct|confirm）: %q", c.FixPushMode)
	}
	if c.CommentGate != "" && !strings.EqualFold(c.CommentGate, "open") && !strings.EqualFold(c.CommentGate, "collaborator") {
		return fmt.Errorf("config: ARGUS_COMMENT_GATE 非法（词表 open|collaborator）: %q", c.CommentGate)
	}
	if strings.EqualFold(strings.TrimSpace(c.SSO.DefaultRole), "admin") {
		return fmt.Errorf("config: ARGUS_SSO_DEFAULT_ROLE 禁止设为 admin（管理员须由部署方显式授予）")
	}
	return nil
}

// WarnOnly 深挖修复：交叉校验的「部分配置」告警——静默降级会让配置漂移无从
// 排查（与 warnBadEnv 同哲学）。不阻断启动：降级路径本身合法。
func (c *Config) WarnOnly(log WarnLogger) {
	// 零平台装配告警（v8.11.0）：审查面不可用但管理面（/platforms）可热添加，
	// 零 env 冷启动合法——静默启动会让「忘了配凭证」无从排查。
	enabled := 0
	for _, p := range c.Platforms {
		if p.Token != "" || p.GitHubAppEnabled() {
			enabled++
		}
	}
	if enabled == 0 {
		tokenVars := make([]string, 0, len(SupportedPlatforms))
		for _, p := range SupportedPlatforms {
			tokenVars = append(tokenVars, "ARGUS_"+strings.ToUpper(p)+"_TOKEN")
		}
		log.Warn("argus.config.platforms_empty",
			"hint", "env 与平台账户表均无凭证：审查/轮询面不可用，可在管理面 /platforms 添加账户热生效",
			"env_vars", strings.Join(tokenVars, "/"))
	}
	// Milvus 半配：配了地址但 embedding 三件套不全 → 知识飞轮静默关闭
	if c.MilvusAddr != "" {
		if missing := c.embeddingMissing(); len(missing) > 0 {
			log.Warn("argus.config.milvus_partial",
				"missing", strings.Join(missing, ","),
				"effect", "Milvus 知识库不启用，回退本地词元检索（知识飞轮关闭）")
		}
	}
	// fallback 三缺一：只配 FallbackModel 时降级链静默不存在
	if c.LLM.FallbackModel != "" &&
		(c.LLM.FallbackBaseURL == "" || c.LLM.FallbackAPIKey == "") {
		log.Warn("argus.config.fallback_partial",
			"effect", "LLM 降级链未启用（需 FALLBACK_BASE_URL/API_KEY/MODEL 三项全配）",
			"has_base_url", c.LLM.FallbackBaseURL != "", "has_api_key", c.LLM.FallbackAPIKey != "")
	}
	if c.DreamInterval > 0 && !c.RegretLearning {
		log.Warn("argus.config.dream_without_learning",
			"hint", "ARGUS_DREAM_INTERVAL>0 但 ARGUS_REGRET_LEARNING 未开启，离线反刍无误报样本可消费")
	}
}

// embeddingMissing 返回缺失的 embedding 配置项名。
func (c *Config) embeddingMissing() []string {
	var missing []string
	if c.EmbeddingBaseURL == "" {
		missing = append(missing, "ARGUS_EMBEDDING_BASE_URL")
	}
	if c.EmbeddingAPIKey == "" {
		missing = append(missing, "ARGUS_EMBEDDING_API_KEY")
	}
	if c.EmbeddingModel == "" {
		missing = append(missing, "ARGUS_EMBEDDING_MODEL")
	}
	return missing
}
