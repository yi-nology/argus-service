// runner_rpolicy.go —— ReviewPolicy 绑定层加载（#16 后半批次 4）：解析链
// 实例默认 < 绑定 policy@version < repo_settings KV（本层产出 policy 值，
// repo 级热修在 loadTaskKnobs 以 Or(policy值) 形式覆盖——repo 未设置时
// policy 生效，设置时 repo 优先，信任分层红线不动）。
//
// 快照冻结：policyAnchor = slug@version 冻结在 taskKnobs（随任务落 artifacts），
// 同 head 重试解析同一发布版本不漂移（ReviewPlanSnapshot 同语义）。
package runner

import (
	"context"
	"strconv"
	"strings"

	"github.com/yi-nology/argus/internal/rpolicy"
	"github.com/yi-nology/argus/internal/storage"
)

// boundPolicyKnobs 绑定策略解析产物（nil = 未绑定/不可用——失败降级默认，
// 不阻断任务：策略层是增强面不是闸门面）。
type boundPolicyKnobs struct {
	SeverityFloor  string
	FindingsCap    int
	ReportMode     string
	ReportTemplate string
	Advisory       bool
	MinImpactRisk  string
	Anchor         string // slug@version
}

// loadBoundPolicyKnobs 查坐标绑定 → 读发布版本 → 严格解析 config。
// 任一环失败（无绑定/未发布/配置损坏）返回 nil 并告警降级——绑定层是
// 增强面，fail-open 到默认（与 repo_settings 读失败同语义）。
func loadBoundPolicyKnobs(r *Runner, ctx context.Context, task *storage.Task) *boundPolicyKnobs {
	if r.Store == nil || task == nil {
		return nil
	}
	b, err := r.Store.GetReviewPolicyBinding(ctx, task.Platform, task.Owner, task.Repo)
	if err != nil || b == nil {
		return nil // 无绑定（或读失败）= 未设置
	}
	p, err := r.Store.GetReviewPolicy(ctx, b.PolicyID)
	if err != nil || p == nil {
		r.Log.Warn("argus.runner.rpolicy_bound_missing", "task", task.ID,
			"policy_id", b.PolicyID, "error", errString(err))
		return nil
	}
	// 信任锚（与 service 绑定面同款 fail-closed 判据）：软删/未发布即降级。
	if p.Status != rpolicy.StatusPublished || p.CurrentVersion < 1 {
		r.Log.Warn("argus.runner.rpolicy_not_published", "task", task.ID,
			"policy_id", p.ID, "status", p.Status)
		return nil
	}
	v, err := r.Store.GetReviewPolicyVersion(ctx, p.ID, 0) // 0 = current
	if err != nil || v == nil {
		r.Log.Warn("argus.runner.rpolicy_version_missing", "task", task.ID,
			"policy_id", p.ID, "error", errString(err))
		return nil
	}
	cfg, perr := rpolicy.ParseConfig([]byte(v.ConfigJSON))
	if perr != nil {
		// 发布面已复校验过（service publish fail-closed），此处损坏=数据面
		// 异常，告警降级默认。
		r.Log.Warn("argus.runner.rpolicy_config_corrupt", "task", task.ID,
			"policy_id", p.ID, "error", perr.Error())
		return nil
	}
	return &boundPolicyKnobs{
		SeverityFloor:  cfg.SeverityFloor,
		FindingsCap:    cfg.FindingsCap,
		ReportMode:     cfg.ReportMode,
		ReportTemplate: cfg.ReportTemplate,
		Advisory:       cfg.Advisory,
		MinImpactRisk:  cfg.MinImpactRisk,
		Anchor:         p.Slug + "@v" + strconv.Itoa(v.Version),
	}
}

// errString nil-safe 错误转串（告警字段用）。
func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// loadAnchoredPolicyKnobs 按冻结锚 slug@version 反查策略版本（重放防漂移）。
// 锚格式由 loadBoundPolicyKnobs 产出（slug@vN）；解析失败/版本不存在返回
// nil（调用方降级当前解析值并告警——锚是增强非闸门）。
func loadAnchoredPolicyKnobs(r *Runner, ctx context.Context, anchor string) *boundPolicyKnobs {
	at := strings.LastIndex(anchor, "@v")
	if at <= 0 || at+2 >= len(anchor) {
		return nil
	}
	slug, verStr := anchor[:at], anchor[at+2:]
	ver, err := strconv.Atoi(verStr)
	if err != nil || ver < 1 {
		return nil
	}
	p, err := r.Store.GetReviewPolicyBySlug(ctx, slug)
	if err != nil || p == nil {
		return nil
	}
	v, err := r.Store.GetReviewPolicyVersion(ctx, p.ID, ver)
	if err != nil || v == nil {
		return nil
	}
	cfg, perr := rpolicy.ParseConfig([]byte(v.ConfigJSON))
	if perr != nil {
		return nil
	}
	return &boundPolicyKnobs{
		SeverityFloor:  cfg.SeverityFloor,
		FindingsCap:    cfg.FindingsCap,
		ReportMode:     cfg.ReportMode,
		ReportTemplate: cfg.ReportTemplate,
		Advisory:       cfg.Advisory,
		MinImpactRisk:  cfg.MinImpactRisk,
		Anchor:         p.Slug + "@v" + strconv.Itoa(v.Version),
	}
}
