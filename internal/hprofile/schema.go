// Package hprofile —— HarnessProfile 配置契约（V13 V13.3）。
//
// 边界：与 internal/bot 同构的纯配置解析/校验包（未知字段拒绝、字节上限、
// 尾随内容拒绝）；harness 是否已装配/启用、发布编排与审计在 service/存储层。
//
// 语义：HarnessProfile 是 **harness 维度的执行画像**（超时/采样/沙箱档位）。
// Bot 通过 `harness_profile`（slug）引用；引用后执行画像以 profile 为准
// （bot.execution 整体忽略）——单一生效来源，不做字段级合并优先级。
// 重试口径由任务级 ReviewPlanSnapshot 冻结（bot 版本 + profile 版本）。
//
// Model 字段是协议前向保留位：格式合法即可解析/存储，**发布与运行期都拒绝
// 非空值**（V13 未接线模型覆盖，与 V12 Bot model 同款 fail-closed 纪律）。
package hprofile

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strings"

	"github.com/yi-nology/argus/internal/bot"
)

// SchemaV1 配置协议版本（导出/导入/版本快照共用）。
const SchemaV1 = "argus.harness_profile/v1"

const (
	// MaxConfigBytes 配置 JSON 上限。
	MaxConfigBytes = 32 << 10
	// MaxNameBytes / MaxDescriptionBytes 展示字段上限。
	MaxNameBytes        = 128
	MaxDescriptionBytes = 512
	// MaxHarnessBytes harness 插件名上限（与 bot 对齐）。
	MaxHarnessBytes = 128
	// MaxSlugLen slug 长度上限。
	MaxSlugLen = 64
)

var slugRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,63}$`)

var modelRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)

// Status 词表（与 bot 状态机同语义：draft/published/disabled）。
const (
	StatusDraft     = bot.StatusDraft
	StatusPublished = bot.StatusPublished
	StatusDisabled  = bot.StatusDisabled
)

// Execution 执行画像（字段与 bot.Execution 同语义；零值 = 部署缺省）。
type Execution struct {
	TimeoutSeconds int    `json:"timeout_seconds,omitempty"`
	Sandbox        string `json:"sandbox,omitempty"`
	MaxReviewN     int    `json:"max_review_n,omitempty"`
	// Effort 审查深度档（OCR 专岗 B3；词表同 bot.EngineParams.Effort）：
	// 画像非空时整体覆盖 bot 侧 effort（「执行画像以 profile 为准」同语义）。
	Effort string `json:"effort,omitempty"`
}

// Config HarnessProfile 配置（schema v1）。
type Config struct {
	SchemaVersion string    `json:"schema_version"`
	Slug          string    `json:"slug"`
	Name          string    `json:"name"`
	Description   string    `json:"description,omitempty"`
	Harness       string    `json:"harness"`
	Execution     Execution `json:"execution,omitempty"`
	// Model 协议前向保留位：当前未接线，非空在 service 拒绝（fail-closed）。
	Model string `json:"model,omitempty"`
}

// ParseConfig 严格解析并校验配置 JSON：单对象、未知字段拒绝、字节上限、
// 尾随内容拒绝。
func ParseConfig(data []byte) (Config, error) {
	var cfg Config
	if len(bytes.TrimSpace(data)) == 0 {
		return cfg, fmt.Errorf("hprofile: 配置为空")
	}
	if len(data) > MaxConfigBytes {
		return cfg, fmt.Errorf("hprofile: 配置超过 %d 字节上限", MaxConfigBytes)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return Config{}, fmt.Errorf("hprofile: 解析配置失败: %w", err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return Config{}, fmt.Errorf("hprofile: 配置只允许单个 JSON 对象（存在尾随内容）")
	}
	if err := cfg.Validate(); err != nil {
		return cfg, err
	}
	return cfg, nil
}

// Normalize 归一化（原地）：trim 字符串字段。
func (c *Config) Normalize() {
	c.SchemaVersion = strings.TrimSpace(c.SchemaVersion)
	c.Slug = strings.TrimSpace(c.Slug)
	c.Name = strings.TrimSpace(c.Name)
	c.Description = strings.TrimSpace(c.Description)
	c.Harness = strings.TrimSpace(c.Harness)
	c.Model = strings.TrimSpace(c.Model)
	c.Execution.Sandbox = strings.TrimSpace(c.Execution.Sandbox)
	c.Execution.Effort = strings.TrimSpace(c.Execution.Effort)
}

// Validate 纯规则校验。model 允许合法格式（保留位），非空由 service 拒绝。
func (c Config) Validate() error {
	if strings.TrimSpace(c.SchemaVersion) != SchemaV1 {
		return fmt.Errorf("hprofile: schema_version 必须为 %q（得到 %q）", SchemaV1, c.SchemaVersion)
	}
	if !slugRe.MatchString(strings.TrimSpace(c.Slug)) {
		return fmt.Errorf("hprofile: slug 非法（需匹配 %s）", slugRe.String())
	}
	name := strings.TrimSpace(c.Name)
	if name == "" {
		return fmt.Errorf("hprofile: name 不能为空")
	}
	if len(name) > MaxNameBytes {
		return fmt.Errorf("hprofile: name 超过 %d 字符", MaxNameBytes)
	}
	if len(c.Description) > MaxDescriptionBytes {
		return fmt.Errorf("hprofile: description 超过 %d 字符", MaxDescriptionBytes)
	}
	harness := strings.TrimSpace(c.Harness)
	if harness == "" {
		return fmt.Errorf("hprofile: harness 不能为空")
	}
	if len(harness) > MaxHarnessBytes {
		return fmt.Errorf("hprofile: harness 超过 %d 字节", MaxHarnessBytes)
	}
	if err := c.Execution.Validate(); err != nil {
		return err
	}
	if model := strings.TrimSpace(c.Model); model != "" {
		if !modelRe.MatchString(model) || strings.Contains(model, "..") {
			return fmt.Errorf("hprofile: model 非法（需匹配 %s 且不含 ..）", modelRe.String())
		}
	}
	return nil
}

// Validate 执行画像校验（零值合法 = 取部署缺省；越界拒绝）。
func (e Execution) Validate() error {
	if e.TimeoutSeconds != 0 && (e.TimeoutSeconds < bot.MinTimeoutSeconds || e.TimeoutSeconds > bot.MaxTimeoutSeconds) {
		return fmt.Errorf("hprofile: execution.timeout_seconds 必须在 [%d,%d]（0=部署缺省）",
			bot.MinTimeoutSeconds, bot.MaxTimeoutSeconds)
	}
	if s := strings.TrimSpace(e.Sandbox); s != "" && !bot.IsValidSandbox(s) {
		return fmt.Errorf("hprofile: execution.sandbox 非法（词表 %v）", bot.SandboxKeys())
	}
	if e.MaxReviewN != 0 && (e.MaxReviewN < 1 || e.MaxReviewN > bot.MaxReviewN) {
		return fmt.Errorf("hprofile: execution.max_review_n 必须在 [1,%d]（0=部署缺省）", bot.MaxReviewN)
	}
	if v := strings.TrimSpace(e.Effort); v != "" && !bot.IsValidEffort(v) {
		return fmt.Errorf("hprofile: execution.effort 非法（词表 %v）", bot.EffortKeys())
	}
	return nil
}

// EffectiveTimeoutSeconds 生效超时（0/越界回落部署缺省；与 bot 同口径）。
func (e Execution) EffectiveTimeoutSeconds() int {
	if e.TimeoutSeconds >= bot.MinTimeoutSeconds && e.TimeoutSeconds <= bot.MaxTimeoutSeconds {
		return e.TimeoutSeconds
	}
	return bot.DefaultTimeoutSeconds
}

// EffectiveSandbox 生效沙箱档位（空/非法回落 readonly）。
func (e Execution) EffectiveSandbox() string {
	if bot.IsValidSandbox(e.Sandbox) {
		return e.Sandbox
	}
	return bot.SandboxReadonly
}

// EffectiveMaxReviewN 生效采样数（0/越界回落 1）。
func (e Execution) EffectiveMaxReviewN() int {
	if e.MaxReviewN >= 1 && e.MaxReviewN <= bot.MaxReviewN {
		return e.MaxReviewN
	}
	return 1
}

// StatusKeys 状态词表。
func StatusKeys() []string { return []string{StatusDraft, StatusPublished, StatusDisabled} }

// IsValidStatus 状态词表校验。
func IsValidStatus(s string) bool {
	for _, k := range StatusKeys() {
		if k == s {
			return true
		}
	}
	return false
}

// IsValidSlug slug 形态校验（bot 引用字段共用）。
func IsValidSlug(s string) bool { return slugRe.MatchString(strings.TrimSpace(s)) }
