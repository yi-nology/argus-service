// Package reposettings 服务侧按仓配置（v3.187.0）：部署方经 admin API 写入的
// 仓库级覆盖（键 platform/owner/repo，值 JSON 落 repo_settings 表）。与仓库内
// .reviewagents.yaml（半可信、只能收窄）分层：本包是 admin token 写入的可信面，
// 覆盖值可直接上调或下调部署默认（预算/上限类旋钮），不碰供应链红线（SAST/
// OCR/LLM endpoint 永远只来自部署 env）。
package reposettings

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/yi-nology/argus/internal/severity"
)

// maxKnobValue 旋钮防呆上限（int 溢出防线；1e9 token/字符在真实部署下不可能触达）。
const maxKnobValue = 1_000_000_000

// Settings 按仓覆盖集。指针字段区分「未设置」（落全局默认）与显式值；0 与负数
// 在 Parse 拒绝（预算/上限旋钮取 0 无意义，删除覆盖走 DELETE API 而非写 0）。
type Settings struct {
	// MonthlyTokenBudget 覆盖全局 ARGUS_REPO_MONTHLY_TOKEN_BUDGET（仓库月度
	// token 预算闸；runner budgetGate 消费，#32 起含预留账本判定）。
	MonthlyTokenBudget *int `json:"monthly_token_budget,omitempty"`
	// TaskTokenBudget 覆盖 EffectiveTaskTokenBudget()（单任务 token 预算，
	// runner Execute 消费——显式值绕过窗口公式派生）。
	TaskTokenBudget *int `json:"task_token_budget,omitempty"`
	// MaxDiffChars 覆盖 MaxDiffCharsResolved()（diff 总量上限；runner
	// prepareContext 与 service describe 共用）。
	MaxDiffChars *int `json:"max_diff_chars,omitempty"`
	// ReportTemplate 覆盖报告契约模板服务默认（v6.11.0；runner 模板裁决链
	// admin 层：任务级 > 本层 > .reviewagents.yaml > ARGUS_REPORT_TEMPLATE）。
	// 词表校验（standard|analyst|minimal）不在本包——reposettings 刻意零
	// internal 依赖（L0），消费端 runner 用 reporttmpl.IsValid 复核，非法值
	// 告警回退下一层（与 Resolve 防御语义一致）。形状校验在 Parse。
	ReportTemplate *string `json:"report_template,omitempty"`

	// ReportMode 评审报告模式（#137）：simple=仅合入决策简报；detailed=现
	// 行为（逐条意见+总结评论）；both=简报在前深度在后。词表 simple|detailed|
	// both 单源 reportmode 包；形状校验在 Parse（非空字符串），词表合法性归
	// 消费端 reportmode.IsValid 复核（同 ReportTemplate 纪律：reposettings
	// 刻意零 internal 依赖），非法值告警回退下一层。裁决链：任务级（未做，
	// 留扩展点）> 本层 > ARGUS_REPORT_MODE > detailed（reportmode.Resolve）。
	ReportMode *string `json:"report_mode,omitempty"`

	// DecisionCIPolicy 合入决策简报的 CI 状态策略（#215）：
	// display=仅展示流水线状态（默认，不改变现有结论）；
	// degrade=CI failure/error 时结论至少降为「有条件 Go」并在头部标注原因；
	// block=CI 失败直接 No-Go。词表 DecisionCIPolicyVocab 单源，Parse 校验。
	DecisionCIPolicy *string `json:"decision_ci_policy,omitempty"`

	// ---- 回复控制（v8.4.0 仓级「控制回复」） ----
	// CommentThrottleMinutes 回复频次：同一 PR 总结评论最小间隔分钟。窗口内
	// 新报告走「更新既有评论」而非新发（防评论刷屏）；未设置=不节流。
	CommentThrottleMinutes *int `json:"comment_throttle_minutes,omitempty"`
	// FindingsCap 回复数量：单报告 findings 上限（severity 降序取 top N，
	// 溢出以「另 N 条低优略去」计数行呈现）；未设置=不封顶。
	FindingsCap *int `json:"findings_cap,omitempty"`
	// SeverityFloor 回复级别：地板以下 findings 静默（报告只留计数）。
	// 词表 critical|high|medium|low（SeverityFloorVocab 单源）；未设置=全报。
	SeverityFloor *string `json:"severity_floor,omitempty"`
	// OCRDelegateEnabled OCR 按仓开关（AND 部署 ARGUS_OCR_BIN——endpoint
	// 红线不动，本开关只做「用不用」）。false=该仓跳过 OCR delegate。
	OCRDelegateEnabled *bool `json:"ocr_delegate_enabled,omitempty"`

	// Effort 审查深度分档（G7，对标 Copilot Lite/Adaptive、Greptile Auto、
	// BugBot smart）。面向用户的旋钮，映射到预算倍率与采样数——不改裁决规则：
	//   low      = 快速粗筛（预算 ×0.5，不采样）；适合小改动/文档 PR
	//   standard = 默认（预算 ×1.0）
	//   strict   = 高危路径深度（预算 ×2.0 + best-of-N 采样 2 次）
	//   adaptive = 按 PR 体量/风险自选（改动行数 + 路径命中高危即升 strict）
	// 未设置=standard。词表 EffortVocab 单源，形状校验在 Parse。
	Effort *string `json:"effort,omitempty"`

	// ReviewExecution 执行模式（V11 B3）：native=现有 R1→R5；delegated=单
	// Harness 全量审查（envelope 产出 findings/coverage/R1/R3）。未设置=native。
	// 词表 ReviewExecutionVocab 单源，Parse 校验——写错档位等于静默无效。
	ReviewExecution *string `json:"review_execution,omitempty"`
	// ReviewHarness delegated 模式使用的已装配插件名（空 = 未指定；delegated
	// 时 runner fail-closed，不回退 native——静默回退等于偷换执行引擎）。
	ReviewHarness *string `json:"review_harness,omitempty"`
}

// EffortVocab 分档词表单源。消费端用 EffortOf 取生效值。
var EffortVocab = []string{"low", "standard", "strict", "adaptive"}

// EffortDefault 未设置时的默认档。
const EffortDefault = "standard"

// IsValidEffort 词表校验。
func IsValidEffort(v string) bool {
	for _, k := range EffortVocab {
		if k == v {
			return true
		}
	}
	return false
}

// EffortOf 取生效分档（未设置/非法回落 standard）。
func (s *Settings) EffortOf() string {
	if s == nil || s.Effort == nil || !IsValidEffort(*s.Effort) {
		return EffortDefault
	}
	return *s.Effort
}

// EffortBudgetScale 分档 → token 预算倍率。裁决规则不随档变，只是「愿不愿意
// 多花钱看仔细点」；1.0 为基准。
func EffortBudgetScale(effort string) float64 {
	switch effort {
	case "low":
		return 0.5
	case "strict":
		return 2.0
	default: // standard / adaptive（adaptive 的倍率由调用方按风险定，这里给基准）
		return 1.0
	}
}

// DecisionCIPolicyVocab 决策简报 CI 策略词表（#215）单源。
var DecisionCIPolicyVocab = []string{"display", "degrade", "block"}

// DecisionCIPolicy 策略常量与默认档（display 不改变既有结论）。
const (
	DecisionCIPolicyDisplay = "display"
	DecisionCIPolicyDegrade = "degrade"
	DecisionCIPolicyBlock   = "block"
	DecisionCIPolicyDefault = DecisionCIPolicyDisplay
)

// IsValidDecisionCIPolicy 词表校验。
func IsValidDecisionCIPolicy(v string) bool {
	for _, k := range DecisionCIPolicyVocab {
		if k == v {
			return true
		}
	}
	return false
}

// DecisionCIPolicyOf 取生效策略（未设置/非法回落 display）；nil receiver 安全。
func (s *Settings) DecisionCIPolicyOf() string {
	if s == nil || s.DecisionCIPolicy == nil || !IsValidDecisionCIPolicy(*s.DecisionCIPolicy) {
		return DecisionCIPolicyDefault
	}
	return *s.DecisionCIPolicy
}

// 执行模式词表（V11 B3）：native=现有 R1→R5；delegated=单 Harness 全量审查。
var ReviewExecutionVocab = []string{"native", "delegated"}

// ReviewExecutionDefault 未设置时的默认执行模式。
const ReviewExecutionDefault = "native"

// IsValidReviewExecution 词表校验。
func IsValidReviewExecution(v string) bool {
	for _, k := range ReviewExecutionVocab {
		if k == v {
			return true
		}
	}
	return false
}

// ReviewExecutionOf 取生效执行模式（未设置/非法回落 native）。
func (s *Settings) ReviewExecutionOf() string {
	if s == nil || s.ReviewExecution == nil || !IsValidReviewExecution(*s.ReviewExecution) {
		return ReviewExecutionDefault
	}
	return *s.ReviewExecution
}

// EffortReviewN 分档 → best-of-N 同质采样次数（G7 与 v3.10.0 的 reviewN 对齐）。
// 1 = 不采样。采样只影响「复现即升严重度」的置信度，不新增意见。
func EffortReviewN(effort string) int {
	if effort == "strict" {
		return 2
	}
	return 1
}

// Parse 解析并校验按仓配置 JSON。DisallowUnknownFields：拼写错误（如
// maxDiffChars）直接报错而不是静默无效——配置写错了比不生效更危险；
// 尾随内容一并拒绝（防手滑拼接两段 JSON 只生效第一段的误读）。
func Parse(data []byte) (*Settings, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var s Settings
	if err := dec.Decode(&s); err != nil {
		return nil, fmt.Errorf("解析 repo_settings: %w", err)
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, fmt.Errorf("repo_settings 含尾随内容（只允许单个 JSON 对象）")
	}
	for name, v := range map[string]*int{
		"monthly_token_budget":     s.MonthlyTokenBudget,
		"task_token_budget":        s.TaskTokenBudget,
		"max_diff_chars":           s.MaxDiffChars,
		"comment_throttle_minutes": s.CommentThrottleMinutes,
		"findings_cap":             s.FindingsCap,
	} {
		if v == nil {
			continue
		}
		limit := maxKnobValue
		lo := 1
		switch name {
		case "comment_throttle_minutes":
			limit = maxCommentThrottleMin
		case "findings_cap":
			// findings_cap 的 0 是文档化语义值（0=不封顶，FindingsCapOr 契约；
			// 与 rpolicy schema 的 0=不设限对齐）——拒 0 会让 repo 层无法把
			// 上层封顶热修回不设限（P2-3②）。负数仍拒。
			limit = maxFindingsCap
			lo = 0
		}
		if *v < lo || *v > limit {
			if lo == 0 {
				return nil, fmt.Errorf("%s 须为 0~%d 的非负整数，得到 %d", name, limit, *v)
			}
			return nil, fmt.Errorf("%s 须为 1~%d 的正整数，得到 %d", name, limit, *v)
		}
	}
	// severity_floor 词表校验（severity.Parse 单源：写错档位比不生效更危险）。
	if s.SeverityFloor != nil {
		if _, err := severity.Parse(*s.SeverityFloor); err != nil {
			return nil, fmt.Errorf("severity_floor 非法: %w", err)
		}
	}
	// effort 分档词表校验（G7）：档位写错等于配置静默无效，形状层先挡。
	if s.Effort != nil && !IsValidEffort(*s.Effort) {
		return nil, fmt.Errorf("effort 非法（词表 %v）: %q", EffortVocab, *s.Effort)
	}
	// review_execution 词表校验（V11 B3）：写错档位等于静默无效。
	if s.ReviewExecution != nil && !IsValidReviewExecution(*s.ReviewExecution) {
		return nil, fmt.Errorf("review_execution 非法（词表 %v）: %q", ReviewExecutionVocab, *s.ReviewExecution)
	}
	// decision_ci_policy 词表校验（#215）：写错档位等于静默无效。
	if s.DecisionCIPolicy != nil && !IsValidDecisionCIPolicy(*s.DecisionCIPolicy) {
		return nil, fmt.Errorf("decision_ci_policy 非法（词表 %v）: %q", DecisionCIPolicyVocab, *s.DecisionCIPolicy)
	}
	// review_harness 形状校验：非空、≤64、无空白/控制字符；是否存在/启用由
	// runner 装配面判定（delegated 时 fail-closed，不回退 native）。
	if s.ReviewHarness != nil {
		v := *s.ReviewHarness
		if v != strings.TrimSpace(v) || v == "" || len(v) > 64 || strings.ContainsAny(v, "\t\n\r \x00") {
			return nil, fmt.Errorf("review_harness 形状非法（须为非空白 ≤64 字符单 token）: %q", v)
		}
	}
	// report_template 形状校验（词表归消费端 reporttmpl.IsValid）：非空、
	// ≤32 字符、不含空白/控制字符——配置写错比不生效更危险，形状层先挡。
	if s.ReportTemplate != nil {
		v := *s.ReportTemplate
		if v != strings.TrimSpace(v) || v == "" || len(v) > 32 || strings.ContainsAny(v, "\t\n\r \x00") {
			return nil, fmt.Errorf("report_template 形状非法（须为非空白 ≤32 字符单 token）: %q", v)
		}
	}
	// report_mode 形状校验（词表归消费端 reportmode.IsValid）：同 report_template
	// 纪律（#137）——非空、≤16 字符、不含空白/控制字符。
	if s.ReportMode != nil {
		v := *s.ReportMode
		if v != strings.TrimSpace(v) || v == "" || len(v) > 16 || strings.ContainsAny(v, "\t\n\r \x00") {
			return nil, fmt.Errorf("report_mode 形状非法（须为非空白 ≤16 字符单 token）: %q", v)
		}
	}
	return &s, nil
}

// Normalize 规范形态落库（omitempty 收敛后 marshal；读取侧 Parse 单源）。
func (s *Settings) Normalize() ([]byte, error) { return json.Marshal(s) }

// IsZero 全部字段未设置（调用方应拒收——空覆盖无意义，语义等同 DELETE）。
// 字段清单与 Settings 逐一对应——加字段必须同步本函数（Effort 曾漏网：
// {"effort":"strict"} 被判空覆盖，G7 旋钮从 API 根本写不进去）。
func (s *Settings) IsZero() bool {
	return s == nil || (s.MonthlyTokenBudget == nil && s.TaskTokenBudget == nil &&
		s.MaxDiffChars == nil && s.ReportTemplate == nil && s.ReportMode == nil &&
		s.DecisionCIPolicy == nil &&
		s.CommentThrottleMinutes == nil && s.FindingsCap == nil &&
		s.SeverityFloor == nil && s.OCRDelegateEnabled == nil &&
		s.Effort == nil && s.ReviewExecution == nil && s.ReviewHarness == nil)
}

// MonthlyTokenBudgetOr 生效值：未设置落 def（调用方传全局缺省）。nil receiver
// 安全（nil Settings = 全默认）。
func (s *Settings) MonthlyTokenBudgetOr(def int) int {
	if s == nil {
		return def
	}
	return or(s.MonthlyTokenBudget, def)
}

// TaskTokenBudgetOr 生效值：未设置落 def。
func (s *Settings) TaskTokenBudgetOr(def int) int {
	if s == nil {
		return def
	}
	return or(s.TaskTokenBudget, def)
}

// MaxDiffCharsOr 生效值：未设置落 def。
func (s *Settings) MaxDiffCharsOr(def int) int {
	if s == nil {
		return def
	}
	return or(s.MaxDiffChars, def)
}

// ReportTemplateOr 生效值：未设置落 def（空串 = 未设置，调用方再进 reporttmpl
// 裁决链）。nil receiver 安全。
func (s *Settings) ReportTemplateOr(def string) string {
	if s == nil {
		return def
	}
	if s.ReportTemplate == nil {
		return def
	}
	return *s.ReportTemplate
}

// ReportModeOr 生效值：未设置落 def（空串 = 未设置，调用方再进 reportmode
// 裁决链）。nil receiver 安全。
func (s *Settings) ReportModeOr(def string) string {
	if s == nil {
		return def
	}
	if s.ReportMode == nil {
		return def
	}
	return *s.ReportMode
}

// CommentThrottleMinutesOr 生效值：未设置落 def（0 = 不节流）。
func (s *Settings) CommentThrottleMinutesOr(def int) int {
	if s == nil {
		return def
	}
	return or(s.CommentThrottleMinutes, def)
}

// FindingsCapOr 生效值：未设置落 def（0 = 不封顶）。
func (s *Settings) FindingsCapOr(def int) int {
	if s == nil {
		return def
	}
	return or(s.FindingsCap, def)
}

// SeverityFloorOr 生效值：未设置落 def（空串 = 全报）。
func (s *Settings) SeverityFloorOr(def string) string {
	if s == nil || s.SeverityFloor == nil {
		return def
	}
	return *s.SeverityFloor
}

// OCRDelegateEnabledOr 生效值：未设置落 def（true = 跟随部署态）。
func (s *Settings) OCRDelegateEnabledOr(def bool) bool {
	if s == nil || s.OCRDelegateEnabled == nil {
		return def
	}
	return *s.OCRDelegateEnabled
}

func or(p *int, def int) int {
	if p == nil {
		return def
	}
	return *p
}

// ---------- 回复控制（v8.4.0 仓级「控制回复」三旋钮 + OCR 按仓开关） ----------

// 回复控制形状常量（Parse 校验与前端提示同源）。
const (
	// maxCommentThrottleMin 频次节流上限：24h——更长间隔等于「别再回了」，用
	// 删除评论/关 webhook 表达，不作为节流语义。
	maxCommentThrottleMin = 1440
	// maxFindingsCap 单报告 findings 上限上限（防呆；真实审查 50 条/报告已
	// 超出评审人注意力预算）。
	maxFindingsCap = 50
)

// SeverityFloorVocab 导出地板词表（前端 Segmented 选项与校验同源）。
// 降序输出（critical 在前，前端契约不变）；词表与序走 internal/severity
// 单源（#16 后半批次 1：词表/权重/地板判定三消费面同源防漂移）。
func SeverityFloorVocab() []string {
	v := severity.Vocab()
	for i, j := 0, len(v)-1; i < j; i, j = i+1, j-1 {
		v[i], v[j] = v[j], v[i]
	}
	return v
}
