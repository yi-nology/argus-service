package bot

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// SchemaV1 ReviewBot 配置协议版本（导出/导入/版本快照共用）。
const SchemaV1 = "argus.bot/v1"

const (
	// MaxConfigBytes 单份配置 JSON 上限（导入/导出/版本快照共用）。
	MaxConfigBytes = 64 << 10
	// MaxInstructionsBytes Bot 审查指令上限（注入提示词的正文预算）。
	MaxInstructionsBytes = 32 << 10
	// MaxSkillRefs 方法论引用条数上限。
	MaxSkillRefs = 16
	// MaxTriggerPaths / MaxTriggerLabels / MaxTriggerEvents 触发器各维上限。
	MaxTriggerPaths  = 64
	MaxTriggerLabels = 32
	MaxTriggerEvents = 16
	// MaxTriggerValueBytes 单个触发器值上限（路径/标签/事件名）。
	MaxTriggerValueBytes = 512
	// MaxNameBytes / MaxDescriptionBytes 展示字段上限。
	MaxNameBytes        = 128
	MaxDescriptionBytes = 512
	// MaxHarnessBytes harness 插件名上限（与 plugins.yaml name 对齐）。
	MaxHarnessBytes = 128
	// MaxModelBytes 模型覆盖名上限。
	MaxModelBytes = 128
	// MaxReviewN best-of-N 上限（与 dispatch.MaxReviewN 同语义；本包不 import
	// dispatch，drift 由 service 测试对照）。
	MaxReviewN = 5
	// 专岗引擎参数上限（B2）：effort 词表外拒；规则集按条目/单值/总量三面钳制。
	MaxEngineRules       = 64
	MaxEngineGlobs       = 64
	MaxEnginePatternByte = 512
	MaxEngineRuleByte    = 4000
	MaxEngineParamsByte  = 32 << 10
)

// Config ReviewBot 配置（schema v1）。可选字段留空 = 取默认值，默认值由
// Normalize/Effective* 统一给出，存储层不重复解释零值。
type Config struct {
	SchemaVersion string    `json:"schema_version"`
	Slug          string    `json:"slug"`
	Name          string    `json:"name"`
	Description   string    `json:"description,omitempty"`
	Role          string    `json:"role"`
	Harness       string    `json:"harness"`
	ExecutionMode string    `json:"execution_mode,omitempty"`
	GateMode      string    `json:"gate_mode,omitempty"`
	Instructions  string    `json:"instructions,omitempty"`
	SkillRefs     []string  `json:"skill_refs,omitempty"`
	Triggers      Triggers  `json:"triggers,omitempty"`
	Execution     Execution `json:"execution,omitempty"`
	Model         string    `json:"model,omitempty"`
	// HarnessProfile 引用 HarnessProfile slug（V13.3）：非空时执行画像以
	// profile 为准（本 Bot execution 整体忽略）；缺失/未发布/harness 不匹配
	// 在 runner fail-closed。
	HarnessProfile string `json:"harness_profile,omitempty"`
	// EngineParams 专职引擎参数（OCR 专岗：effort/rules 白名单）。
	EngineParams *EngineParams `json:"engine_params,omitempty"`
}

// Triggers 条件触发：同类型内值 OR；类型间由 Match 控制——
// match=any（缺省）任一类型命中即参与；match=all 每个已配置类型都必须命中。
type Triggers struct {
	Paths  []string `json:"paths,omitempty"`
	Labels []string `json:"labels,omitempty"`
	Events []string `json:"events,omitempty"`
	// Match 组合模式（all|any；空 = any，保持存量语义）。
	Match string `json:"match,omitempty"`
}

// EffectiveMatch 生效组合模式（空/非法回落 any；非法值已被 Validate 拒绝）。
func (t Triggers) EffectiveMatch() string {
	if IsValidMatch(t.Match) {
		return t.Match
	}
	return MatchAny
}

// Execution 执行画像（Bot 级覆盖；只能收窄部署默认，放宽由 service 裁决）。
type Execution struct {
	TimeoutSeconds int    `json:"timeout_seconds,omitempty"`
	Sandbox        string `json:"sandbox,omitempty"`
	MaxReviewN     int    `json:"max_review_n,omitempty"`
}

// EngineParams 专职引擎参数（OCR 专岗对接，白名单两项起步）：effort 审查深度
// 档、rules 专岗规则集（内联 rule.json 语义，随 bot 版本走策略版本化）。
// 形状校验在本包（零 internal 依赖）；消费在适配器侧（adapter_cli 按 OCR
// argv 注入）——harness 非 OCR 时字段闲置无害。禁止自由 argv/env（判据外
// 字段不进执行面，acpxsandbox 同纪律）。
type EngineParams struct {
	Effort string   `json:"effort,omitempty"`
	Rules  *RuleSet `json:"rules,omitempty"`
}

// RuleSet 专岗规则集（对齐 OCR rule.json 格式：include/exclude 文件筛选 +
// rules 按 path 定向的规则条目；merge_system_rule 与内置语言规则叠加）。
type RuleSet struct {
	Include []string    `json:"include,omitempty"`
	Exclude []string    `json:"exclude,omitempty"`
	Rules   []RuleEntry `json:"rules,omitempty"`
}

// RuleEntry 单条规则：path glob 首个命中者决定该文件的规则文本。
type RuleEntry struct {
	Path string `json:"path"`
	Rule string `json:"rule"`
	// MergeSystemRule true = 与内置语言规则叠加；false/缺省 = 取代。
	MergeSystemRule bool `json:"merge_system_rule,omitempty"`
}

// ParseConfig 严格解析并校验配置 JSON：单对象、未知字段拒绝、字节上限、
// 尾随内容拒绝。解析成功后调用方仍应按需 Normalize 再落库。
func ParseConfig(data []byte) (Config, error) {
	var cfg Config
	if len(bytes.TrimSpace(data)) == 0 {
		return cfg, fmt.Errorf("bot: 配置为空")
	}
	if len(data) > MaxConfigBytes {
		return cfg, fmt.Errorf("bot: 配置超过 %d 字节上限", MaxConfigBytes)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return Config{}, fmt.Errorf("bot: 解析配置失败: %w", err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return Config{}, fmt.Errorf("bot: 配置只允许单个 JSON 对象（存在尾随内容）")
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// Normalize 填充默认值（原地）。调用方在存储/比较前统一调用，避免零值
// 在多层被重复解释。
func (c *Config) Normalize() {
	c.SchemaVersion = strings.TrimSpace(c.SchemaVersion)
	c.Slug = strings.TrimSpace(c.Slug)
	c.Name = strings.TrimSpace(c.Name)
	c.Description = strings.TrimSpace(c.Description)
	c.Role = strings.TrimSpace(c.Role)
	c.Harness = strings.TrimSpace(c.Harness)
	c.Model = strings.TrimSpace(c.Model)
	c.HarnessProfile = strings.TrimSpace(c.HarnessProfile)
	// 触发器组合模式显式化（空 = any，导出/快照里不再留歧义）。
	c.Triggers.Match = c.Triggers.EffectiveMatch()
	if c.ExecutionMode == "" {
		c.ExecutionMode = ExecutionNative
	}
	if c.GateMode == "" {
		c.GateMode = GateAdvisory
	}
	c.Execution.Normalize()
}

// Normalize 填充执行画像默认值（原地）。
func (e *Execution) Normalize() {
	if e.TimeoutSeconds == 0 {
		e.TimeoutSeconds = DefaultTimeoutSeconds
	}
	if e.Sandbox == "" {
		e.Sandbox = SandboxReadonly
	}
	if e.MaxReviewN == 0 {
		e.MaxReviewN = 1
	}
}

// EffectiveExecutionMode 生效执行模式（空/非法回落 native；非法值已被
// Validate 拒绝，这里只做防御）。
func (c Config) EffectiveExecutionMode() string {
	if IsValidExecutionMode(c.ExecutionMode) {
		return c.ExecutionMode
	}
	return ExecutionNative
}

// EffectiveGateMode 生效门禁模式（空/非法回落 advisory）。
func (c Config) EffectiveGateMode() string {
	if IsValidGateMode(c.GateMode) {
		return c.GateMode
	}
	return GateAdvisory
}

// EffectiveTimeoutSeconds 生效超时（0/越界回落默认；越界已被 Validate 拒绝）。
func (e Execution) EffectiveTimeoutSeconds() int {
	if e.TimeoutSeconds >= MinTimeoutSeconds && e.TimeoutSeconds <= MaxTimeoutSeconds {
		return e.TimeoutSeconds
	}
	return DefaultTimeoutSeconds
}

// EffectiveSandbox 生效沙箱档位（空/非法回落 readonly）。
func (e Execution) EffectiveSandbox() string {
	if IsValidSandbox(e.Sandbox) {
		return e.Sandbox
	}
	return SandboxReadonly
}

// EffectiveMaxReviewN 生效采样数（0/越界回落 1）。
func (e Execution) EffectiveMaxReviewN() int {
	if e.MaxReviewN >= 1 && e.MaxReviewN <= MaxReviewN {
		return e.MaxReviewN
	}
	return 1
}
