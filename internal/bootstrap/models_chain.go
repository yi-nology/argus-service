package bootstrap

import (
	"context"
	"fmt"

	"github.com/cloudwego/eino-ext/components/model/openai"
	"github.com/cloudwego/eino/components/model"
	"github.com/oagentkit/llm"
	"github.com/oekit/concurrency/ratelimit"
	"github.com/oekit/logx"
	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/egress"
	"github.com/yi-nology/argus/internal/obs"
	"github.com/yi-nology/argus/internal/plugin"
)

// fallbackLLMConfigured 全局降级模型是否完整配置。
func fallbackLLMConfigured(cfg *config.Config) bool {
	return cfg.LLM.FallbackBaseURL != "" && cfg.LLM.FallbackAPIKey != "" && cfg.LLM.FallbackModel != ""
}

// buildFallbackStack 统一装配主备 Provider 链（Resilient + 降级 BaseChatModel）：
// 主链与插件链共用出站同意门、Retry-After 捕获、降级观测与限速桶，消除双份装配。
func buildFallbackStack(ctx context.Context, cfg *config.Config, log logx.Logger, label string,
	primaryCfg llm.OpenAIProviderConfig, limiter ratelimit.Limiter) (fbProvider llm.Provider, resilient *llm.Resilient, fallbackChat model.BaseChatModel, err error) {
	if ok, reason := egress.CheckLLMConsent(log, cfg.LLM.FallbackBaseURL); !ok {
		return nil, nil, nil, fmt.Errorf("%s 降级 LLM 出站未授权: %s", label, reason)
	}
	primaryCfg.CaptureRetryAfter = true
	primaryCfg.HTTPClient = tracedLLMClient(primaryCfg.Timeout)
	primary, e := llm.NewOpenAIProvider(ctx, primaryCfg)
	if e != nil {
		return nil, nil, nil, fmt.Errorf("构造 %s 主 Provider 失败: %w", label, e)
	}
	fb, e := llm.NewOpenAIProvider(ctx, llm.OpenAIProviderConfig{
		BaseURL: cfg.LLM.FallbackBaseURL, APIKey: cfg.LLM.FallbackAPIKey, Model: cfg.LLM.FallbackModel,
		ContextTokens: cfg.LLM.FallbackContextToken,
		Timeout:       cfg.LLM.Timeout, CaptureRetryAfter: true,
		HTTPClient: tracedLLMClient(cfg.LLM.Timeout),
	})
	if e != nil {
		return nil, nil, nil, fmt.Errorf("构造 %s 降级 Provider 失败: %w", label, e)
	}
	res, e := llm.NewResilient(llm.NewFallbackChain(primary, fb), llm.ResilientConfig{
		RetriesPerModel: cfg.LLM.LLMResilienceRetries,
		BaseDelay:       cfg.LLM.LLMResilienceBaseDelay,
	})
	if e != nil {
		return nil, nil, nil, fmt.Errorf("构造 %s Resilient 失败: %w", label, e)
	}
	res.Limiter = limiter
	res.OnFallback = func(from, to, stage, reason string) {
		event := "argus.llm.fallback"
		if label != "主链" {
			event = "argus.llm.failover"
		}
		log.Warn(event, "from", from, "to", to, "stage", stage, "reason", reason)
		obs.IncrLLMFailover(context.Background(), stage)
	}
	fbBM, e := openai.NewChatModel(ctx, &openai.ChatModelConfig{
		BaseURL:    cfg.LLM.FallbackBaseURL,
		APIKey:     cfg.LLM.FallbackAPIKey,
		Model:      cfg.LLM.FallbackModel,
		Timeout:    cfg.LLM.Timeout,
		HTTPClient: tracedLLMClient(cfg.LLM.Timeout),
	})
	if e != nil {
		return nil, nil, nil, fmt.Errorf("构造 %s 降级 BaseChatModel 失败: %w", label, e)
	}
	return fb, res, fbBM, nil
}

// buildGenerateChain 主生成链：无降级配置 → 单模型 Client；配置 OPENAI_FALLBACK_*
// → Resilient 主备链 + 降级 BaseChatModel（ReAct 旁路 Failover 用）。返回的
// fallbackProvider 供阶段覆盖构建各自降级链复用（nil = 无降级）。
func (m *Models) buildGenerateChain(ctx context.Context, cfg *config.Config, log logx.Logger,
	chatModel model.BaseChatModel) (llm.Provider, error) {
	if !fallbackLLMConfigured(cfg) {
		c := llm.NewClient(chatModel, cfg.LLM.Model, nil)
		c.ContextTokens = cfg.LLM.ContextToken
		c.MaxOutputTokens = cfg.MaxTokensResolved()
		// v5.5.2：无降级分支同样落 RETRIES/BASE_DELAY——此前该 env 只在 Resilient
		// 链生效，单模型 Client 恒用库默认（3 试/2s 基），429 退避够不着分钟级限流
		// 窗口（demoos 网关 per-model RPM 实测 10）。Client.MaxRetries 含首次，
		// env 语义「不含首次」，+1 对齐。
		c.MaxRetries = cfg.LLM.LLMResilienceRetries + 1
		c.BaseDelay = cfg.LLM.LLMResilienceBaseDelay
		c.Limiter = m.Limiter
		m.Generate = c
		return nil, nil
	}
	fb, resilient, fallbackBM, err := buildFallbackStack(ctx, cfg, log, "主链", llm.OpenAIProviderConfig{
		BaseURL: cfg.LLM.BaseURL, APIKey: cfg.LLM.APIKey, Model: cfg.LLM.Model,
		ContextTokens: cfg.LLM.ContextToken, MaxOutputTokens: cfg.MaxTokensParam(),
		Timeout: cfg.LLM.Timeout,
	}, m.Limiter)
	if err != nil {
		return nil, err
	}
	m.Generate = resilient
	m.Fallback = fallbackBM
	m.FallbackName = cfg.LLM.FallbackModel

	log.Info("argus.boot.llm_resilient", "chain", resilient.String(),
		"primary_ctx", cfg.LLM.ContextToken, "fallback_ctx", cfg.LLM.FallbackContextToken)
	log.Info("argus.boot.llm_failover", "react", "enabled", "fallback_model", cfg.LLM.FallbackModel)
	return fb, nil
}

// buildStageLLMs P6 阶段覆盖：R1/R2 走生成链（StageRouter 注册），R3/R35/Router/QA
// 直调模型，Reviewer 覆盖链。引用可为模型档案名（完整 endpoint/key/window/timeout）
// 或字面模型名（继承全局 BaseURL/APIKey）；未授权出站的自定义端点跳过该覆盖并告警。
func (m *Models) buildStageLLMs(ctx context.Context, cfg *config.Config, log logx.Logger,
	fallbackProvider llm.Provider) error {
	resolve := func(stage string, so *config.StageOverride) (config.ResolvedModel, bool) {
		if so == nil {
			return config.ResolvedModel{}, false
		}
		r := config.ResolveModelRef(cfg, so.Model, so.ContextTokens)
		if !allowResolvedEndpoint(cfg, r, log) {
			log.Warn("argus.boot.stage_model_skipped", "stage", stage, "ref", r.Ref,
				"profile", r.Profile, "reason", "模型档案出站端点未授权")
			return config.ResolvedModel{}, false
		}
		// v3.33.0 ctxfit：直调阶段窗口拟合生效（此前 CONTEXT_TOKENS 对直调路径
		// 静默无效——v3.8.0 的「配置误导」告警随之解除）
		if r.ContextTokens > 0 && r.ContextTokens != cfg.LLM.ContextToken {
			log.Info("argus.boot.stage_window", "model", r.Model, "profile", r.Profile,
				"configured_ctx", r.ContextTokens, "main_ctx", cfg.LLM.ContextToken,
				"hint", "直调阶段窗口拟合已生效（ctxfit 两级拟合，超限才动作）")
		}
		return r, true
	}
	buildStageModel := func(r config.ResolvedModel) (model.BaseChatModel, error) {
		return openai.NewChatModel(ctx, &openai.ChatModelConfig{
			BaseURL: r.BaseURL, APIKey: r.APIKey, Model: r.Model,
			MaxTokens: ptrNonNeg(config.ResolvedMaxTokensParam(cfg, r)), Timeout: r.Timeout,
			HTTPClient: tracedLLMClient(r.Timeout),
		})
	}
	buildStageGen := func(r config.ResolvedModel) (llm.Generator, error) {
		p, err := llm.NewOpenAIProvider(ctx, llm.OpenAIProviderConfig{
			BaseURL: r.BaseURL, APIKey: r.APIKey, Model: r.Model,
			ContextTokens: r.ContextTokens, MaxOutputTokens: config.ResolvedMaxTokensParam(cfg, r),
			Timeout:           r.Timeout,
			CaptureRetryAfter: true,
			HTTPClient:        tracedLLMClient(r.Timeout),
		})
		if err != nil {
			return nil, err
		}
		return stageGenerator(p, fallbackProvider, r, cfg, m.Limiter)
	}
	stageLog := func(stage string, r config.ResolvedModel) {
		log.Info("argus.boot.stage_model", "stage", stage, "model", r.Model,
			"profile", r.Profile, "base_url", r.BaseURL)
	}
	for stage, so := range map[string]*config.StageOverride{
		plugin.LayerR1: cfg.StageModelR1, plugin.LayerR2: cfg.StageModelR2,
	} {
		r, ok := resolve(stage, so)
		if !ok {
			continue
		}
		g, err := buildStageGen(r)
		if err != nil {
			return fmt.Errorf("构造 %s 阶段模型失败: %w", stage, err)
		}
		if m.StageLLMs == nil {
			m.StageLLMs = map[string]llm.Generator{}
		}
		m.StageLLMs[stage] = g
		stageLog(stage, r)
	}
	for _, s := range []struct {
		stage string
		label string
		so    *config.StageOverride
		dst   *model.BaseChatModel
	}{
		{"R3(ReAct)", "R3", cfg.StageModelR3, &m.R3},
		{"R35(reflection)", "R3.5", cfg.StageModelR35, &m.Reflect},
		{"router", "Router", cfg.StageModelRouter, &m.Router},
		{"qa", "QA", cfg.StageModelQA, &m.QA},
	} {
		r, ok := resolve(s.stage, s.so)
		if !ok {
			continue
		}
		mm, err := buildStageModel(r)
		if err != nil {
			return fmt.Errorf("构造 %s 模型失败: %w", s.label, err)
		}
		*s.dst = mm
		stageLog(s.stage, r)
	}
	if r, ok := resolve("reviewer", cfg.StageModelReviewer); ok {
		g, err := buildStageGen(r)
		if err != nil {
			return fmt.Errorf("构造 Reviewer 模型失败: %w", err)
		}
		m.ReviewerGen = g
		m.ReviewerName = r.Model
		stageLog("reviewer", r)
	}
	return nil
}
