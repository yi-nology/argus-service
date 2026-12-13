// Package rpolicy —— ReviewPolicy 审查策略版本化（评审账本 #16 后半 / V13.4）。
//
// 边界：纯配置解析/校验包（未知字段拒绝、字节上限、尾随内容拒绝），与
// internal/bot、internal/hprofile 同构；策略是否可发布/绑定编排与审计在
// service/存储层。
//
// 语义：ReviewPolicy 是 **任务级审查策略集**（severity 地板/数量封顶/风险
// 下限/advisory 降级/报告形态）。层级（低→高）：实例默认 < 绑定
// ReviewPolicy@version < repo_settings KV 覆盖（repo 级热修语义保留，
// 信任分层红线不动）。
package rpolicy

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strings"

	"github.com/yi-nology/argus/internal/severity"
)

// SchemaV1 配置协议版本。
const SchemaV1 = "argus.review_policy/v1"

const (
	// MaxConfigBytes 配置 JSON 上限。
	MaxConfigBytes = 64 << 10
	// MaxNameBytes / MaxDescriptionBytes 展示字段上限。
	MaxNameBytes        = 128
	MaxDescriptionBytes = 200
	// MaxSlugLen slug 长度上限。
	MaxSlugLen = 64
	// MinFindingsCap / MaxFindingsCap findings_cap 合法区间（50 已超评审人
	// 注意力预算——与 reposettings.maxFindingsCap 防呆上限对齐）。
	MinFindingsCap = 1
	MaxFindingsCap = 50
)

var slugRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,63}$`)

// ReportModeVocab 报告形态词表（与 reportmode.Resolve 词表同域）。
var ReportModeVocab = []string{"simple", "detailed", "both"}

// RiskVocab 影响风险词表（升序；与 workflow when.min_impact_risk 同域词表）。
var RiskVocab = []string{"low", "medium", "high"}

// Status 词表（bot 状态机同语义）。
const (
	StatusDraft     = "draft"
	StatusPublished = "published"
	StatusDisabled  = "disabled"
)

// Config ReviewPolicy 配置（schema v1）。全部可选（指针/零值=该维度不设限，
// 与 repo_settings 同名旋钮语义逐字一致）。
type Config struct {
	SchemaVersion string `json:"schema_version"`
	Slug          string `json:"slug"`
	Name          string `json:"name"`
	Description   string `json:"description,omitempty"`
	// SeverityFloor 意见准入地板（词表 severity.Vocab；空=全报）。
	SeverityFloor string `json:"severity_floor,omitempty"`
	// FindingsCap 单报告意见上限（1..50；0=不设限）。
	FindingsCap int `json:"findings_cap,omitempty"`
	// MinImpactRisk 任务级影响风险下限（low<medium<high；空=不限；
	// 与 workflow when.min_impact_risk 分工：when 是步骤路由、本字段是
	// 任务级裁决面输入，见设计稿 §五）。
	MinImpactRisk string `json:"min_impact_risk,omitempty"`
	// Advisory true=整任务降级 advisory（findings 不阻断裁决）。
	Advisory bool `json:"advisory,omitempty"`
	// ReportMode 报告形态词表 simple|detailed|both（空=跟随全局）。
	ReportMode string `json:"report_mode,omitempty"`
	// ReportTemplate 模板词表 standard|analyst|minimal——与 reporttmpl 注册表
	// 单源对齐（L0 零依赖红线：窄接口/等值测试钉住，不 import）。
	ReportTemplate string `json:"report_template,omitempty"`
}

// ParseConfig 严格解析：单对象、未知字段拒绝、字节上限、尾随内容拒绝。
func ParseConfig(data []byte) (Config, error) {
	var cfg Config
	if len(bytes.TrimSpace(data)) == 0 {
		return cfg, fmt.Errorf("rpolicy: 配置为空")
	}
	if len(data) > MaxConfigBytes {
		return cfg, fmt.Errorf("rpolicy: 配置超过 %d 字节上限", MaxConfigBytes)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return Config{}, fmt.Errorf("rpolicy: 解析配置失败: %w", err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return Config{}, fmt.Errorf("rpolicy: 配置只允许单个 JSON 对象（存在尾随内容）")
	}
	cfg.Normalize()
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
	c.SeverityFloor = strings.TrimSpace(c.SeverityFloor)
	c.MinImpactRisk = strings.TrimSpace(c.MinImpactRisk)
	c.ReportMode = strings.TrimSpace(c.ReportMode)
	c.ReportTemplate = strings.TrimSpace(c.ReportTemplate)
}

// Validate 纯规则校验（词表全部单源：severity.Parse / 本包词表 / reporttmpl
// 形状契约）。
func (c Config) Validate() error {
	if strings.TrimSpace(c.SchemaVersion) != SchemaV1 {
		return fmt.Errorf("rpolicy: schema_version 必须为 %q（得到 %q）", SchemaV1, c.SchemaVersion)
	}
	if !slugRe.MatchString(strings.TrimSpace(c.Slug)) {
		return fmt.Errorf("rpolicy: slug 非法（需匹配 %s）", slugRe.String())
	}
	name := strings.TrimSpace(c.Name)
	if name == "" {
		return fmt.Errorf("rpolicy: name 不能为空")
	}
	if len(name) > MaxNameBytes {
		return fmt.Errorf("rpolicy: name 超过 %d 字符", MaxNameBytes)
	}
	if len(c.Description) > MaxDescriptionBytes {
		return fmt.Errorf("rpolicy: 审查策略 description 超过 %d 字符", MaxDescriptionBytes)
	}
	if c.SeverityFloor != "" {
		if _, err := severity.Parse(c.SeverityFloor); err != nil {
			return fmt.Errorf("rpolicy: severity_floor 非法: %w", err)
		}
	}
	if c.FindingsCap < 0 || c.FindingsCap > MaxFindingsCap {
		return fmt.Errorf("rpolicy: findings_cap 需在 %d..%d（0=不设限）", MinFindingsCap, MaxFindingsCap)
	}
	if c.MinImpactRisk != "" {
		ok := false
		for _, w := range RiskVocab {
			if c.MinImpactRisk == w {
				ok = true
				break
			}
		}
		if !ok {
			return fmt.Errorf("rpolicy: min_impact_risk 非法（词表 %v）: %q", RiskVocab, c.MinImpactRisk)
		}
	}
	if c.ReportMode != "" {
		ok := false
		for _, w := range ReportModeVocab {
			if c.ReportMode == w {
				ok = true
				break
			}
		}
		if !ok {
			return fmt.Errorf("rpolicy: report_mode 非法（词表 %v）: %q", ReportModeVocab, c.ReportMode)
		}
	}
	if c.ReportTemplate != "" {
		// 形状校验委托 reporttmpl.IsValid 同款契约（不 import——包级契约
		// 一致由测试钉住；service 层二次校验走 reporttmpl.IsValid 真源）。
		switch c.ReportTemplate {
		case "standard", "analyst", "minimal":
		default:
			return fmt.Errorf("rpolicy: report_template 非法（词表 standard|analyst|minimal）: %q", c.ReportTemplate)
		}
	}
	return nil
}

// ToJSON 序列化（版本快照存储形态）。
func (c Config) ToJSON() ([]byte, error) {
	return json.Marshal(c)
}
