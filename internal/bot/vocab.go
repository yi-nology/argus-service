package bot

import "slices"

// status 词表（review_bots.status）。
const (
	StatusDraft     = "draft"
	StatusPublished = "published"
	StatusDisabled  = "disabled"
)

// execution_mode 词表（native = 现有 R1→R5 / R4+R5；delegated = 单 Harness）。
const (
	ExecutionNative    = "native"
	ExecutionDelegated = "delegated"
)

// gate_mode 词表（advisory = 只建议不进否决面；blocking = 进 R5）。
const (
	GateAdvisory = "advisory"
	GateBlocking = "blocking"
)

// sandbox 词表（只能收窄部署默认；write/network 需部署显式允许）。
const (
	SandboxReadonly = "readonly"
	SandboxWrite    = "write"
	SandboxNetwork  = "network"
)

// 执行画像边界。
const (
	MinTimeoutSeconds     = 30
	MaxTimeoutSeconds     = 3600
	DefaultTimeoutSeconds = 900
)

// 审查角色词表（内置模板/UI 选项；custom 由 instructions 定义目标）。
const (
	RoleGeneral       = "general"
	RoleSecurity      = "security"
	RoleArchitecture  = "architecture"
	RoleCorrectness   = "correctness"
	RolePerformance   = "performance"
	RoleRequirement   = "requirement"
	RoleGoConcurrency = "go-concurrency"
	RoleDatabase      = "database"
	RoleKubernetes    = "kubernetes"
	RoleAPIContract   = "api-contract"
	RoleTest          = "test"
	RoleDistributed   = "distributed"
	RoleDependency    = "dependency"
	RoleRelease       = "release"
	RoleCustom        = "custom"
)

// 平台事件词表（与 SDK 归一化的 PRContext.EventType 同源）。
const (
	EventCROpened       = "cr.opened"
	EventCRSynchronize  = "cr.synchronize"
	EventCRSynchronized = "cr.synchronized"
	EventCRReopened     = "cr.reopened"
)

// 触发器组合模式（match）：any（缺省）= 类型间 OR；all = 类型间 AND。
// 同类型内多个值恒为 OR（与 workflow When 一致）。
const (
	MatchAny = "any"
	MatchAll = "all"
)

// StatusKeys 状态词表（有序）。
func StatusKeys() []string { return []string{StatusDraft, StatusPublished, StatusDisabled} }

// ExecutionModeKeys 执行模式词表（有序）。
func ExecutionModeKeys() []string { return []string{ExecutionNative, ExecutionDelegated} }

// GateModeKeys 门禁模式词表（有序）。
func GateModeKeys() []string { return []string{GateAdvisory, GateBlocking} }

// SandboxKeys 沙箱档位词表（有序；收窄方向 readonly < write < network）。
func SandboxKeys() []string { return []string{SandboxReadonly, SandboxWrite, SandboxNetwork} }

// RoleKeys 审查角色词表（有序；UI 选项顺序）。
func RoleKeys() []string {
	return []string{
		RoleGeneral, RoleSecurity, RoleArchitecture, RoleCorrectness,
		RolePerformance, RoleRequirement, RoleGoConcurrency, RoleDatabase,
		RoleKubernetes, RoleAPIContract, RoleTest, RoleDistributed,
		RoleDependency, RoleRelease, RoleCustom,
	}
}

// EventKeys 平台事件词表（有序）。
func EventKeys() []string {
	return []string{EventCROpened, EventCRSynchronize, EventCRSynchronized, EventCRReopened}
}

// IsValidStatus 状态词表校验。
func IsValidStatus(s string) bool { return slices.Contains(StatusKeys(), s) }

// IsValidExecutionMode 执行模式词表校验。
func IsValidExecutionMode(s string) bool { return slices.Contains(ExecutionModeKeys(), s) }

// IsValidGateMode 门禁模式词表校验。
func IsValidGateMode(s string) bool { return slices.Contains(GateModeKeys(), s) }

// IsValidSandbox 沙箱档位词表校验。
func IsValidSandbox(s string) bool { return slices.Contains(SandboxKeys(), s) }

// IsValidRole 审查角色词表校验。
func IsValidRole(s string) bool { return slices.Contains(RoleKeys(), s) }

// IsValidEvent 平台事件词表校验。
func IsValidEvent(s string) bool { return slices.Contains(EventKeys(), s) }

// MatchKeys 触发器组合模式词表（有序）。
func MatchKeys() []string { return []string{MatchAny, MatchAll} }

// IsValidMatch 触发器组合模式校验。
func IsValidMatch(s string) bool { return slices.Contains(MatchKeys(), s) }

// SandboxRank 沙箱宽松度序（大 = 更宽松；service 用 min(部署, Bot) 收窄）。
func SandboxRank(s string) int {
	switch s {
	case SandboxReadonly:
		return 0
	case SandboxWrite:
		return 1
	case SandboxNetwork:
		return 2
	}
	return 0
}

// effort 词表（OCR 专岗引擎参数；与上游 --effort 同语义）。
const (
	EffortLow    = "low"
	EffortMedium = "medium"
	EffortHigh   = "high"
)

// EffortKeys effort 全量词表（校验/UI 选项单源）。
func EffortKeys() []string { return []string{EffortLow, EffortMedium, EffortHigh} }

// IsValidEffort effort 词表判定。
func IsValidEffort(v string) bool {
	return slices.Contains(EffortKeys(), v)
}
