// Package bootstrap 启动装配：plugins.yaml → 三类适配器 → Registry。
// 信任锚点（§3.4/§8）：cli 二进制与 remote endpoint 只能来自本文件处理的 Hub 全局配置，
// 仓库配置（.reviewagents.yaml）永远只能"选"不能"增"。
package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/cloudwego/eino/components/model"

	"github.com/oekit/logx"

	"github.com/oagentkit/llm"
	"github.com/oagentkit/skillkit/skill"
	"github.com/oagentkit/tools/workcopy"

	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/dispatch"
	"github.com/yi-nology/argus/internal/execx"
	"github.com/yi-nology/argus/internal/llmnoop"
	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/plugin/adapter_acpx"
	"github.com/yi-nology/argus/internal/plugin/adapter_builtin"
	"github.com/yi-nology/argus/internal/plugin/adapter_cli"
	"github.com/yi-nology/argus/internal/plugin/adapter_remote"
)

// Deps 构造插件所需的共享依赖。
type Deps struct {
	Cfg    *config.Config
	Log    logx.Logger
	WC     *workcopy.Pool
	Model  model.BaseChatModel // 可 nil（无 LLM 配置时仅 cli 插件可用）
	Skills skill.Provider
	// Plugins 预加载的插件清单（Assemble 统一加载一次后传入，MCP 工具表/编队段共用）；
	// nil = BuildRegistry 自行加载，缺文件回退内置默认（独立调用方保持原语义）。
	Plugins *plugin.PluginsFile
	// WorkflowFactory 由 runner 提供（requirement-compliance 插件延迟注册）。
	// 契约类型在 plugin（v3.5.7 上提；plugin.WorkflowFactory 是其别名）。
	WorkflowFactory plugin.WorkflowFactory
	// ReviewTools 由 runner 提供（builtin Reviewer 的 ReAct 工具表钩子；nil = 单轮模式）。
	ReviewTools plugin.ToolsHook
	// ReviewerLLM / ReviewerName 阶段覆盖的 Reviewer 生成器（P6：ARGUS_REVIEWER_MODEL；
	// nil = Reviewer 用全局 Model 构造）。
	ReviewerLLM  llm.Generator
	ReviewerName string
	// ReactModel ReAct 专用模型（已 Failover 装饰）；nil = 用 Model / ReviewerLLM.RawModel。
	// Resilient.RawModel 只返回主模型，ReAct 旁路靠本字段补齐主备切换。
	ReactModel model.BaseChatModel
	// Models 装配期模型栈（可选）：插件级 model 覆盖复用其全局限速桶，
	// 保证多模型不绕过 ARGUS_LLM_RATE_LIMIT。
	Models *Models
}

// BuildRegistry 读取 plugins.yaml（缺文件时回退内置默认配置；Deps.Plugins 非空时
// 直接使用预加载清单）并注册全部插件。
// 返回 registry 与 requirement-compliance 的 skillRefs（要传给 runner 做 R3 注入）。
func BuildRegistry(d *Deps) (*dispatch.Registry, []string, error) {
	pf := d.Plugins
	if pf == nil {
		var err error
		if pf, err = loadPluginsFile(d.Cfg, d.Log); err != nil {
			return nil, nil, err
		}
	}

	reg := dispatch.NewRegistry()
	var complianceSkillRefs []string

	for i := range pf.Agents {
		decl := &pf.Agents[i]
		if decl.Name == "" || decl.Kind == "" {
			d.Log.Warn("argus.bootstrap.decl_invalid", "index", i)
			continue
		}
		enabled := true
		if decl.Enabled != nil {
			enabled = *decl.Enabled
		}
		timeout, err := decl.ParseTimeout()
		if err != nil {
			return nil, nil, fmt.Errorf("插件 %s timeout 非法: %w", decl.Name, err)
		}
		needs, unknownNeeds := plugin.NeedsFromStrings(decl.Needs)
		if len(unknownNeeds) > 0 {
			d.Log.Warn("argus.bootstrap.unknown_needs", "plugin", decl.Name, "needs", strings.Join(unknownNeeds, ","))
		}
		// best-of-N 采样次数钳制（0/负 = 关闭；上限 MaxReviewN 防配置滥用）。
		// 执行期 Dispatcher.Run 再经 ClampReviewN 归一，manifest 保留语义原值。
		reviewN := decl.ReviewN
		if reviewN > dispatch.MaxReviewN {
			d.Log.Warn("argus.bootstrap.review_n_clamped", "plugin", decl.Name,
				"configured", decl.ReviewN, "effective", dispatch.MaxReviewN)
			reviewN = dispatch.MaxReviewN
		}
		if reviewN < 0 {
			d.Log.Warn("argus.bootstrap.review_n_clamped", "plugin", decl.Name,
				"configured", decl.ReviewN, "effective", 0)
			reviewN = 0
		}
		manifest := plugin.AgentManifest{
			Name:     decl.Name,
			Version:  decl.Version,
			Kind:     plugin.Kind(decl.Kind),
			Protocol: plugin.Protocol(decl.Protocol),
			Skills:   decl.Skills,
			Needs:    needs,
			Triggers: plugin.Trigger{Paths: decl.Triggers.Paths, Labels: decl.Triggers.Labels, Events: decl.Triggers.Events},
			Cost:     decl.Cost,
			Timeout:  timeout,
			ReviewN:  reviewN,
			Mutex:    decl.Mutex,
			Priority: decl.Priority,
		}

		var p plugin.AgentPlugin
		isCompliance := false
		// 配置侧 enabled 是硬门：工厂返回的可用性只做「与」，不得覆盖 enabled:false
		// （remote/cli/acpx 可用时此前被无条件置 true，enabled:false 配置失效）。
		configuredEnabled := enabled
		switch manifest.Kind {
		case plugin.KindBuiltin:
			p, isCompliance, err = newBuiltinAgent(d, decl, manifest)
			if err != nil {
				return nil, nil, err
			}
		case plugin.KindCLI:
			var available bool
			p, available = newCLIAgent(d, decl, manifest)
			enabled = configuredEnabled && available
		case plugin.KindRemote:
			var available bool
			p, available = newRemoteAgent(d, decl, manifest)
			enabled = configuredEnabled && available
		case plugin.KindACPX:
			var available bool
			p, available = newACPXAgent(d, decl, manifest)
			enabled = configuredEnabled && available
		default:
			return nil, nil, fmt.Errorf("插件 %s kind 非法: %s", decl.Name, manifest.Kind)
		}
		if isCompliance {
			complianceSkillRefs = decl.SkillRefs
		}

		// 装配期不可用标记（v9.4.0）：unavailablePlugin 路径的 reason 透传到
		// Registration，开关端点拒绝切换、ListAgents 透传 UI 置灰。
		unavailable, unavailableReason := false, ""
		if up, ok := p.(*unavailablePlugin); ok {
			unavailable, unavailableReason = true, up.reason
			enabled = false // 不可用插件恒停用（builtin model 配置失败同此语义）
		}
		if err := reg.Register(&dispatch.Registration{
			Manifest:          p.Manifest(),
			Plugin:            p,
			LockRepoConfig:    decl.LockRepoConfig,
			SkillRefs:         decl.SkillRefs,
			Enabled:           enabled,
			Unavailable:       unavailable,
			UnavailableReason: unavailableReason,
		}); err != nil {
			return nil, nil, err
		}
		d.Log.Info("argus.bootstrap.plugin_registered", "plugin", decl.Name,
			"kind", string(manifest.Kind), "enabled", enabled)
	}
	return reg, complianceSkillRefs, nil
}

// newBuiltinAgent builtin 工厂：requirement-compliance 外壳（isCompliance=true，主循环
// 收集 skillRefs）或 Reviewer（P6 覆盖链 + ReAct 工具表）。错误 = 启动失败（fail-fast）。
func newBuiltinAgent(d *Deps, decl *plugin.AgentDecl, manifest plugin.AgentManifest) (
	plugin.AgentPlugin, bool, error) {
	if strings.EqualFold(decl.Name, "requirement-compliance") ||
		slices.Contains(decl.Skills, plugin.SkillRequirementCompliance) {
		if strings.TrimSpace(decl.Model) != "" {
			d.Log.Warn("argus.bootstrap.plugin_model_ignored", "plugin", decl.Name,
				"model", decl.Model,
				"hint", "requirement-compliance 整条 workflow 的模型请用 ARGUS_MODEL_* 阶段覆盖（支持模型档案名）")
		}
		if d.WorkflowFactory == nil {
			return nil, false, fmt.Errorf("requirement-compliance 插件缺少 workflow factory")
		}
		p, err := adapter_builtin.NewCompliance(manifest, d.WorkflowFactory)
		if err != nil {
			return nil, false, err
		}
		return p, true, nil
	}
	// 无 LLM 仍注册（TestBuildRegistryDisablesUnavailableVariants 钉住的设计：
	// 运行期不可用由配置层告警）——但客户端必须是占位桩而非 llm.NewClient(nil, …)
	//（Client.Model 为 nil，执行必 panic；实测 correctness/security 双 panic）。
	// 桩返回明确错误，dispatcher 按插件失败兜住（与 runner 侧 noLLM 同根）。
	var client llm.Generator = llmnoop.Generator{}
	var pluginReact model.BaseChatModel
	if ref := strings.TrimSpace(decl.Model); ref != "" {
		// 插件级模型：plugins.yaml agents[].model 引用档案/字面模型名；
		// 失败（端点未授权/配置缺失）按 unavailablePlugin 可观测停用，不拖垮启动。
		pm, perr := d.buildPluginModel(context.Background(), decl.Name, ref)
		if perr != nil {
			d.Log.Warn("argus.bootstrap.plugin_model_unavailable", "plugin", decl.Name,
				"model", ref, "error", perr.Error())
			return &unavailablePlugin{manifest: manifest,
				reason: "模型配置不可用: " + perr.Error()}, false, nil
		}
		client = pm.Generator
		pluginReact = pm.React
	} else if d.Model == nil && d.ReviewerLLM == nil {
		d.Log.Warn("argus.bootstrap.builtin_no_llm", "plugin", decl.Name,
			"reason", "未配置 OPENAI_*，插件运行期将报错")
	} else {
		reviewerName := d.Cfg.LLM.Model
		if d.ReviewerName != "" { // P6 阶段覆盖：R4 Reviewer 专用模型
			reviewerName = d.ReviewerName
		}
		real := llm.NewClient(d.Model, reviewerName, nil)
		if d.ReviewerLLM == nil {
			real.ContextTokens = d.Cfg.LLM.ContextToken
			real.MaxOutputTokens = d.Cfg.MaxTokensResolved()
			// v5.5.2：插件单轮兜底路径（ReAct 失败后落这里）此前恒用库默认
			// 3 试/2s——分钟级 RPM 限流下退避够不着窗口，security 等插件被
			// 429 静默打掉；韧性参数在此同样接线。
			real.MaxRetries = d.Cfg.LLM.LLMResilienceRetries + 1
			real.BaseDelay = d.Cfg.LLM.LLMResilienceBaseDelay
			client = real
		} else {
			client = d.ReviewerLLM
		}
	}
	var opts []adapter_builtin.ReviewerOption
	opts = append(opts, adapter_builtin.WithLogger(d.Log))
	if d.ReviewTools != nil {
		// ReAct 模式（oagentkit agentrun + R3 同源工具表）；单轮路径保留为降级兜底
		opts = append(opts, adapter_builtin.WithToolsHook(d.ReviewTools))
	}
	if pluginReact != nil {
		opts = append(opts, adapter_builtin.WithReactModel(pluginReact))
	} else if d.ReactModel != nil {
		opts = append(opts, adapter_builtin.WithReactModel(d.ReactModel))
	}
	// ReAct 迭代上限（ARGUS_REACT_MAX_ITERATIONS；<=0 = builtin 内缺省 12）
	if d.Cfg.ReactMaxIterations > 0 {
		opts = append(opts, adapter_builtin.WithReactMaxIterations(d.Cfg.ReactMaxIterations))
	}
	p, err := adapter_builtin.NewReviewer(manifest, reviewerFocus(decl.Name, decl.Skills),
		client, decl.SkillRefs, d.Skills, opts...)
	if err != nil {
		return nil, false, err
	}
	return p, false, nil
}

// newCLIAgent cli 工厂。返回 enabled=false 的情形一律装 unavailablePlugin（可观测）：
// 未声明 cmd / delegate 模式（delegate 由 runner 前置实装）/ 可执行文件不存在（§8 供应链
// 白名单：绝不尝试其他解析路径）。
func newCLIAgent(d *Deps, decl *plugin.AgentDecl, manifest plugin.AgentManifest) (plugin.AgentPlugin, bool) {
	if len(decl.Cmd) == 0 {
		return &unavailablePlugin{manifest: manifest, reason: "plugins.yaml 未声明 cmd"}, false
	}
	if strings.EqualFold(decl.Mode, "delegate") {
		// delegate 产物是审查输入而非 findings，装不进插件契约（运行期必报错）——
		// 已实装为 runner 层前置步骤（internal/ocrdeleg，ARGUS_OCR_BIN 启用）。
		// 启动期即停用并注明，不注册成"可用"插件每个 PR 撞一次错、白烧熔断额度。
		return &unavailablePlugin{manifest: manifest,
			reason: "cli 插件无 delegate 模式（delegate 由 runner 前置实装：ARGUS_OCR_BIN）"}, false
	}
	if _, err := execx.LookPath(decl.Cmd[0]); err != nil {
		// 供应链信任（§8）：白名单可执行文件不存在 → 不启用（绝不尝试其他解析路径）
		d.Log.Warn("argus.bootstrap.cli_binary_missing", "plugin", decl.Name, "cmd", decl.Cmd[0])
		return &unavailablePlugin{manifest: manifest, reason: "可执行文件不存在: " + decl.Cmd[0]}, false
	}
	var cliOpts []adapter_cli.Option
	if ref := strings.TrimSpace(decl.Model); ref != "" {
		if !adapter_cli.SupportsModelOverride(decl.Cmd) {
			return &unavailablePlugin{manifest: manifest,
				reason: "cli 插件仅 OCR review 支持 model 覆盖"}, false
		}
		r := config.ResolveModelRef(d.Cfg, ref, 0)
		if strings.TrimSpace(r.Model) == "" || strings.TrimSpace(r.BaseURL) == "" {
			return &unavailablePlugin{manifest: manifest,
				reason: fmt.Sprintf("模型引用 %q 缺少 model/base_url", ref)}, false
		}
		if !allowResolvedEndpoint(d.Cfg, r, d.Log) {
			return &unavailablePlugin{manifest: manifest,
				reason: fmt.Sprintf("模型引用 %q 出站未授权", ref)}, false
		}
		cliOpts = append(cliOpts, adapter_cli.WithModel(adapter_cli.ModelConfig{
			BaseURL: r.BaseURL, APIKey: r.APIKey, Model: r.Model, Protocol: r.Protocol,
		}))
		d.Log.Info("argus.boot.plugin_model_ready", "plugin", decl.Name, "ref", ref,
			"profile", r.Profile, "model", r.Model, "base_url", r.BaseURL)
	}
	return adapter_cli.New(manifest, decl.Cmd, decl.Mode, decl.Env, d.WC, d.Log, cliOpts...), true
}

// newRemoteAgent remote 工厂。protocol 白名单（深挖修复）：拼错的 protocol 此前启动
// 照常注册，运行期每次 Invoke 走 default 分支报错 → 3 个 PR 后熔断。auth_token_env
// 声明了凭证而环境未给时同样启动期停用（与 needs:[working-copy] 缺池同款语义）。
func newRemoteAgent(d *Deps, decl *plugin.AgentDecl, manifest plugin.AgentManifest) (plugin.AgentPlugin, bool) {
	if manifest.Protocol != plugin.ProtocolA2A && manifest.Protocol != plugin.ProtocolMCP {
		d.Log.Warn("argus.bootstrap.remote_bad_protocol", "plugin", decl.Name,
			"protocol", string(manifest.Protocol), "allowed", "a2a|mcp")
		return &unavailablePlugin{manifest: manifest, reason: "protocol 非法: " + string(manifest.Protocol)}, false
	}
	authToken := ""
	if decl.AuthTokenEnv != "" {
		authToken = os.Getenv(decl.AuthTokenEnv)
		if authToken == "" {
			// 与 needs:[working-copy] 缺池同款启动期停用：配置声明了凭证
			// 而环境未给，运行期必被对端 401——不注册成"可用"插件每个 PR 撞一次
			d.Log.Warn("argus.bootstrap.remote_auth_env_missing", "plugin", decl.Name, "env", decl.AuthTokenEnv)
			return &unavailablePlugin{manifest: manifest,
				reason: "auth_token_env 环境变量未设置: " + decl.AuthTokenEnv}, false
		}
	}
	rp, err := adapter_remote.New(manifest, manifest.Protocol, decl.Endpoint, decl.Tool, authToken, d.WC)
	if err != nil {
		// 配置侧显式 enabled:false 的插件缺 endpoint 属预期（如示例模板里的
		// frontend-visual）——降级不告警，避免每次启动刷 WARN 噪声；启用态
		// 才值得告警。
		if decl.Enabled != nil && !*decl.Enabled {
			d.Log.Info("argus.bootstrap.remote_skipped_disabled", "plugin", decl.Name, "error", err.Error())
		} else {
			d.Log.Warn("argus.bootstrap.remote_skipped", "plugin", decl.Name, "error", err.Error())
		}
		return &unavailablePlugin{manifest: manifest, reason: "endpoint 未配置"}, false
	}
	return rp, true
}

// newACPXAgent acpx 工厂。二进制缺失（未装该 CLI）= 正常形态，停用并说明；未知名才值得留 probe。
func newACPXAgent(d *Deps, decl *plugin.AgentDecl, manifest plugin.AgentManifest) (plugin.AgentPlugin, bool) {
	if decl.Agent == "" {
		return &unavailablePlugin{manifest: manifest, reason: "plugins.yaml 未声明 agent"}, false
	}
	ap, err := adapter_acpx.NewWithOptions(manifest, adapter_acpx.Options{
		Agent:   decl.Agent,
		Sandbox: decl.Sandbox,
	}, d.WC, d.Log)
	if err != nil {
		reason := err.Error()
		if errors.Is(err, adapter_acpx.ErrBinaryMissing) {
			d.Log.Warn("argus.bootstrap.acpx_binary_missing", "plugin", decl.Name, "error", reason)
		} else {
			d.Log.Warn("argus.bootstrap.acpx_skipped", "plugin", decl.Name, "error", reason)
		}
		return &unavailablePlugin{manifest: manifest, reason: reason}, false
	}
	return ap, true
}

// loadPluginsFile 插件清单统一加载（缺文件回退内置默认，告警一次）。
// v3.5.9：原 BuildRegistry 与 Assemble 的 MCP 段各加载一次，收敛为单次解析共用。
// 深挖修复：区分「文件不存在」（合理兜底）与「存在但解析失败」（fail-fast）——
// 一个 YAML 缩进错误让全部自定义 agents/squads 静默替换为内置默认，生产上
// 表现为"插件神秘消失"，必须启动期报错而不是降级硬扛。
func loadPluginsFile(cfg *config.Config, log logx.Logger) (*plugin.PluginsFile, error) {
	pf, err := plugin.LoadPluginsFile(cfg.PluginsFile)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			log.Warn("argus.bootstrap.plugins_file_missing", "file", cfg.PluginsFile,
				"error", err.Error(), "fallback", "使用内置默认插件配置")
			return defaultPluginsFile(), nil
		}
		return nil, fmt.Errorf("插件清单解析失败 %s: %w", cfg.PluginsFile, err)
	}
	if len(pf.Agents) == 0 {
		log.Warn("argus.bootstrap.plugins_empty", "file", cfg.PluginsFile)
	}
	return pf, nil
}

// unavailablePlugin 已声明但不可用的插件（可观测：/agents 能看到它以及为何没启用）。
type unavailablePlugin struct {
	manifest plugin.AgentManifest
	reason   string
}

func (u *unavailablePlugin) Manifest() plugin.AgentManifest { return u.manifest }

func (u *unavailablePlugin) Invoke(_ context.Context, _ plugin.Task) (plugin.Result, error) {
	return plugin.Result{}, fmt.Errorf("插件不可用: %s", u.reason)
}
