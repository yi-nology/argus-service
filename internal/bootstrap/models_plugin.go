// models_plugin.go —— 插件级多模型装配：按 plugins.yaml agents[].model 引用
// 模型档案（或字面模型名）构造独立模型栈，与全局主链共享限速桶与降级配置。
package bootstrap

import (
	"context"
	"fmt"
	"strings"

	"github.com/cloudwego/eino-ext/components/model/openai"
	"github.com/cloudwego/eino/components/model"
	"github.com/oagentkit/llm"
	"github.com/oekit/concurrency/ratelimit"
	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/egress"
	"github.com/yi-nology/argus/internal/obs"
)

// pluginModelStack 单插件独立模型栈：Generator（单轮生成/JSON）+ React（ReAct 工具循环）。
type pluginModelStack struct {
	Generator llm.Generator
	React     model.BaseChatModel
	Name      string
	Profile   string
}

// buildPluginModel 按引用构造插件模型栈。共享 d.Models.Limiter（不抬高全局配额），
// 配置全局 OPENAI_FALLBACK_* 时同样享受主备降级；自定义端点先过 T7 出站同意门。
func (d *Deps) buildPluginModel(ctx context.Context, pluginName, ref string) (*pluginModelStack, error) {
	if d == nil || d.Cfg == nil {
		return nil, fmt.Errorf("插件 %s 缺少配置，无法解析模型引用 %q", pluginName, ref)
	}
	log := d.Log
	if log == nil {
		log = logx.Nop()
	}
	r := config.ResolveModelRef(d.Cfg, ref, 0)
	if strings.TrimSpace(r.Model) == "" {
		return nil, fmt.Errorf("模型引用 %q 未解析出模型名", ref)
	}
	if strings.TrimSpace(r.BaseURL) == "" {
		return nil, fmt.Errorf("模型引用 %q 未解析出 BaseURL（配置 OPENAI_BASE_URL 或档案 base_url）", ref)
	}
	if ok, reason := egress.CheckLLMConsent(log, r.BaseURL); !ok {
		return nil, fmt.Errorf("模型引用 %q 出站未授权: %s", ref, reason)
	}
	var limiter ratelimit.Limiter
	if d.Models != nil {
		limiter = d.Models.Limiter
	}

	chatModel, err := openai.NewChatModel(ctx, &openai.ChatModelConfig{
		BaseURL:    r.BaseURL,
		APIKey:     r.APIKey,
		Model:      r.Model,
		Timeout:    r.Timeout,
		HTTPClient: tracedLLMClient(r.Timeout),
		MaxTokens:  ptrNonNeg(config.ResolvedMaxTokensParam(d.Cfg, r)),
	})
	if err != nil {
		return nil, fmt.Errorf("构造插件 %s 的 LLM 客户端失败: %w", pluginName, err)
	}

	fallbackReady := d.Cfg.LLM.FallbackBaseURL != "" && d.Cfg.LLM.FallbackAPIKey != "" && d.Cfg.LLM.FallbackModel != ""
	if fallbackReady {
		if ok, reason := egress.CheckLLMConsent(log, d.Cfg.LLM.FallbackBaseURL); !ok {
			return nil, fmt.Errorf("插件 %s 降级 LLM 出站未授权: %s", pluginName, reason)
		}
	}
	var gen llm.Generator
	var react model.BaseChatModel = chatModel
	if fallbackReady {
		primary, e := llm.NewOpenAIProvider(ctx, llm.OpenAIProviderConfig{
			BaseURL: r.BaseURL, APIKey: r.APIKey, Model: r.Model,
			ContextTokens: r.ContextTokens, MaxOutputTokens: config.ResolvedMaxTokensParam(d.Cfg, r),
			Timeout: r.Timeout, CaptureRetryAfter: true,
			HTTPClient: tracedLLMClient(r.Timeout),
		})
		if e != nil {
			return nil, fmt.Errorf("构造插件 %s 主 Provider 失败: %w", pluginName, e)
		}
		fb, e := llm.NewOpenAIProvider(ctx, llm.OpenAIProviderConfig{
			BaseURL: d.Cfg.LLM.FallbackBaseURL, APIKey: d.Cfg.LLM.FallbackAPIKey, Model: d.Cfg.LLM.FallbackModel,
			ContextTokens:     d.Cfg.LLM.FallbackContextToken,
			CaptureRetryAfter: true,
			HTTPClient:        tracedLLMClient(d.Cfg.LLM.Timeout),
		})
		if e != nil {
			return nil, fmt.Errorf("构造插件 %s 降级 Provider 失败: %w", pluginName, e)
		}
		res, e := llm.NewResilient(llm.NewFallbackChain(primary, fb), llm.ResilientConfig{
			RetriesPerModel: d.Cfg.LLM.LLMResilienceRetries,
			BaseDelay:       d.Cfg.LLM.LLMResilienceBaseDelay,
		})
		if e != nil {
			return nil, fmt.Errorf("构造插件 %s 降级链失败: %w", pluginName, e)
		}
		res.Limiter = limiter
		res.OnFallback = func(from, to, stage, reason string) {
			log.Warn("argus.llm.failover", "from", from, "to", to,
				"stage", pluginName, "reason", reason)
			obs.IncrLLMFailover(context.Background(), pluginName)
		}
		gen = res

		fbBM, e := openai.NewChatModel(ctx, &openai.ChatModelConfig{
			BaseURL: d.Cfg.LLM.FallbackBaseURL, APIKey: d.Cfg.LLM.FallbackAPIKey,
			Model: d.Cfg.LLM.FallbackModel, Timeout: d.Cfg.LLM.Timeout,
			HTTPClient: tracedLLMClient(d.Cfg.LLM.Timeout),
		})
		if e != nil {
			return nil, fmt.Errorf("构造插件 %s 降级模型失败: %w", pluginName, e)
		}
		fm := llm.NewFailoverModel(
			llm.ChainLink{Model: chatModel, Name: r.Model},
			llm.ChainLink{Model: fbBM, Name: d.Cfg.LLM.FallbackModel},
		)
		fm.OnFailover = func(from, to, reason string) {
			log.Warn("argus.llm.failover", "from", from, "to", to,
				"stage", pluginName, "reason", reason)
			obs.IncrLLMFailover(context.Background(), pluginName)
		}
		react = fm
	} else {
		c := llm.NewClient(chatModel, r.Model, nil)
		c.ContextTokens = r.ContextTokens
		if c.ContextTokens <= 0 {
			c.ContextTokens = d.Cfg.LLM.ContextToken
		}
		c.MaxOutputTokens = config.ResolvedMaxOutputTokens(d.Cfg, r)
		c.MaxRetries = d.Cfg.LLM.LLMResilienceRetries + 1
		c.BaseDelay = d.Cfg.LLM.LLMResilienceBaseDelay
		c.Limiter = limiter
		gen = c
	}
	gen = wrapEgressAudit(gen, log)
	react = wrapStageChat(react, pluginName, r.Model, r.ContextTokens,
		config.ResolvedMaxOutputTokens(d.Cfg, r), d.Cfg, limiter, log)
	log.Info("argus.boot.plugin_model_ready", "plugin", pluginName, "ref", ref,
		"profile", r.Profile, "model", r.Model, "base_url", r.BaseURL,
		"context_tokens", r.ContextTokens)
	return &pluginModelStack{Generator: gen, React: react, Name: r.Model, Profile: r.Profile}, nil
}
