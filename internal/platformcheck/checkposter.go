// Package platformcheck 审查结论的平台 Checks 注解面（G2）：把一轮审查的
// findings 以 check run + annotations 形式钉到 PR 检查面板（annotation 能落到
// file:line 并带 warning/failure 级别）。与 internal/poster 的评论面正交：
// poster 管「说什么」（回帖），本包管「结论挂在哪」（检查面板 + 状态灯）。
//
// # 三级降级链（PostReviewCheck）
//
//  1. Checks API（check run + annotations）——GitHub 有；go-git-platform 未抽象
//     Checks API（只有 CommitStatusManager），故本包自定义窄接口 CheckPoster，
//     GitHub 用裸 HTTP 实现（github_checks.go，与 argusctx 的 check-runs 读侧
//     补位同款姿势）。
//  2. commit status（成功/失败 + TargetURL 指向报告）——平台有
//     provider.CommitStatusManager 时退化到这级：没有 annotations，但结论
//     仍能当合并门信号。
//  3. 仅保留评论回帖——前两级都不可用/失败时的明确 no-op：poster 的评审评论
//     与总结评论仍是完整审查面，本级不报错、只记日志（审查主链路不因检查
//     面板缺席而失败）。
//
// 发 check run 也是外部副作用：创建走 internal/effect 的 at-most-once 闸
// （与 poster 创建评论同纪律，RetrySafetyUnsafe——平台无幂等键）。
package platformcheck

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/oekit/logx"
	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"

	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/effect"
	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/tenant"
)

// CheckName check run / commit status 的 context 名（平台上同名聚合展示）。
const CheckName = "argus/review"

// 评审结论词表（与 plugin.Result.Verdict 对齐；确定结论映射的单源）。
const (
	VerdictApprove        = "approve"
	VerdictComment        = "comment"
	VerdictRequestChanges = "request_changes"
)

// check run conclusion 词表（GitHub Checks API）。
const (
	ConclusionSuccess = "success"
	ConclusionNeutral = "neutral"
	ConclusionFailure = "failure"
)

// annotation level 词表（GitHub Checks API）。
const (
	AnnotationNotice  = "notice"
	AnnotationWarning = "warning"
	AnnotationFailure = "failure"
)

// Delivery 投递落点（降级链最终停在哪一级）。
type Delivery string

const (
	// DeliveryCheckRun 主路径：Checks API（check run + annotations）。
	DeliveryCheckRun Delivery = "check_run"
	// DeliveryCommitStatus 降级一级：commit status（无 annotations）。
	DeliveryCommitStatus Delivery = "commit_status"
	// DeliveryCommentsOnly 降级到底：明确 no-op，只保留 poster 的评论回帖面。
	DeliveryCommentsOnly Delivery = "comments_only"
)

// Annotation 一条钉到 file:line 的意见注解（平台无关；Severity 在边界映射级别）。
type Annotation struct {
	Path     string
	Line     int    // 1-based；<=0 的意见不进注解（进 summary 计数）
	Severity string // domain 严重度词表（critical|high|medium|low）
	Title    string
	Message  string
}

// CheckRun 一次审查结论的 check run 载荷。
type CheckRun struct {
	Name        string // CheckName
	HeadSHA     string
	DetailsURL  string // 报告/任务详情 URL（check run 的 details_url）
	Conclusion  string // Conclusion* 词表
	Title       string
	Summary     string
	Annotations []Annotation
}

// CheckPoster 平台 Checks API 窄接口（check run + annotations）。
// 只有 GitHub 实现（github_checks.go）；其它平台不实现本接口，由降级链接手
// （commit status 或 no-op）——不为「统一抽象」硬造假实现。
type CheckPoster interface {
	// CreateCheckRun 创建 check run（annotations 超一批时内部自行分批 update）。
	// 平台创建无幂等键，至多一次由 effect.Runner 保证（调用方带闸）。
	CreateCheckRun(ctx context.Context, owner, repo string, run CheckRun) (int64, error)
}

// CommitStatusPoster commit status 降级面。provider.CommitStatusManager
// （go-git-platform）天然满足本接口——接线时直接把 provider 断言结果赋进来，
// 不需要适配层。刻意只收窄 Create：本包不读状态。
type CommitStatusPoster interface {
	CreateCommitStatus(ctx context.Context, owner, repo, sha string, opts provider.CommitStatusOptions) error
}

// Poster G2 注解投递器。Checks/Status 为 nil 或调用失败时逐级降级。
type Poster struct {
	// Checks Checks API 面（GitHub）；nil = 平台无 Checks API，直接降级。
	// 只对 GitHub 平台装配（见包 doc）；误装到其它平台会被 API 报错弹回降级链。
	Checks CheckPoster
	// Status commit status 降级面；nil = 再降级到 comments-only。
	Status CommitStatusPoster
	// Effects 副作用闸（check run 创建 = 外部副作用，至多一次）。nil = 直通
	// 不带闸（同 poster 对历史入口的宽松面）——生产接线应注入 effect.Runner。
	Effects *effect.Runner
	Log     logx.Logger
}

// effectRunner 惰性装配副作用闸（与 poster.effectRunner 同姿势）。
func (p *Poster) effectRunner() *effect.Runner {
	if p.Effects != nil {
		return p.Effects
	}
	return effect.NewFromStore(nil, effect.DefaultTTL, p.Log, effect.Enabled())
}

// conclusionFor verdict → check run conclusion：approve→success /
// comment→neutral / request_changes→failure。未知 verdict 落 neutral 并告警——
// 词表外的结论不该一票否决合并（宁可不拦，不可错拦）。
func (p *Poster) conclusionFor(verdict string) string {
	switch verdict {
	case VerdictApprove:
		return ConclusionSuccess
	case VerdictRequestChanges:
		return ConclusionFailure
	case VerdictComment:
		return ConclusionNeutral
	default:
		if p.Log != nil {
			p.Log.Warn("argus.platformcheck.unknown_verdict", "verdict", verdict, "mapped", ConclusionNeutral)
		}
		return ConclusionNeutral
	}
}

// annotationLevelFor severity → annotation level：critical/high→failure
// （阻断级）/ medium→warning / low 与未知→notice。
func annotationLevelFor(severity string) string {
	switch severity {
	case domain.SeverityCritical, domain.SeverityHigh:
		return AnnotationFailure
	case domain.SeverityMedium:
		return AnnotationWarning
	default:
		return AnnotationNotice
	}
}

// verdictText 结论的人读文案（check run summary 用；图标与 reportview 结论段一致）。
func verdictText(verdict string) string {
	switch verdict {
	case VerdictApprove:
		return "✅ 通过"
	case VerdictRequestChanges:
		return "⛔ 请求变更"
	default:
		return "💬 有意见"
	}
}

// buildRun 组装 check run 载荷：结论映射 + severity 注解映射 + summary 汇总。
// 无 file/line 的意见不进注解（GitHub annotation 必须钉到行），只计数进 summary
// ——与 poster 行内评论的取舍一致（详报在总结评论里，这里不重复全文）。
func (p *Poster) buildRun(pr plugin.PRContext, verdict string, findings []domain.Finding, reportURL string) CheckRun {
	run := CheckRun{
		Name:       CheckName,
		HeadSHA:    pr.HeadSHA,
		DetailsURL: reportURL,
		Conclusion: p.conclusionFor(verdict),
		Title:      fmt.Sprintf("Argus 审查（%d 条意见）", len(findings)),
		Summary:    buildSummary(verdict, findings, reportURL),
	}
	for _, f := range findings {
		if f.File == "" || f.Line <= 0 {
			continue
		}
		run.Annotations = append(run.Annotations, Annotation{
			Path:     f.File,
			Line:     f.Line,
			Severity: f.Severity,
			Title:    annotationTitle(f),
			Message:  f.Comment,
		})
	}
	return run
}

// PostReviewCheck 把一轮审查结论发到平台检查面（G2 窄接口）。
// reportURL 由调用方构造（现约定 <PublicURL>/tasks/<taskID>，见 runner）。
// 返回最终投递落点：降级是正常路径（不返回 error），只有闸内创建被判定
// 「结果未知」等硬错误时才上抛——调用方（runner 回帖后）不应因检查面失败
// 把已完成的审查打成 failed。
func (p *Poster) PostReviewCheck(ctx context.Context, pr plugin.PRContext, verdict string,
	findings []domain.Finding, reportURL string) (Delivery, error) {

	run := p.buildRun(pr, verdict, findings, reportURL)

	// ① Checks API（check run + annotations）——平台判据：GitHub 裸 HTTP 面只对
	// github 平台发（GHE 同属 github 平台名）；gitea/gitlab 越过它直接落
	// Status 面/评论面，否则对空主机/错误 API 白打一轮再降级。
	if p.Checks != nil && pr.Platform == "github" {
		id, err := p.createCheckRunWithEffect(ctx, pr, run)
		if err == nil {
			if p.Log != nil {
				p.Log.Info("argus.platformcheck.check_run_posted",
					"pr", pr.Owner+"/"+pr.Repo+"#"+pr.Number, "head", pr.HeadSHA,
					"check_run_id", id, "annotations", len(run.Annotations), "verdict", verdict)
			}
			return DeliveryCheckRun, nil
		}
		if ctx.Err() != nil {
			return DeliveryCommentsOnly, err // 取消/超时：不再降级重试外部调用
		}
		if p.Log != nil {
			p.Log.Warn("argus.platformcheck.check_run_failed_degrade",
				"pr", pr.Owner+"/"+pr.Repo+"#"+pr.Number, "error", err.Error())
		}
	}

	// ② commit status 降级：无 annotations，但结论 + TargetURL 仍可作合并门信号。
	// approve→success、comment→success（有非阻断意见，绿灯 + 描述注明）、
	// request_changes→failure。commit status 词表只有成功/失败两态可表达结论，
	// neutral 在此塌缩为 success（GitHub combined status 亦把 neutral 视作通过）。
	if p.Status != nil {
		state := model.CommitStatusSuccess
		if run.Conclusion == ConclusionFailure {
			state = model.CommitStatusFailure
		}
		err := p.Status.CreateCommitStatus(ctx, pr.Owner, pr.Repo, pr.HeadSHA, provider.CommitStatusOptions{
			State:       string(state),
			Context:     CheckName,
			Description: fmt.Sprintf("Argus：%s（%d 条意见）", verdictText(verdict), len(findings)),
			TargetURL:   reportURL,
		})
		if err == nil {
			if p.Log != nil {
				p.Log.Info("argus.platformcheck.commit_status_posted",
					"pr", pr.Owner+"/"+pr.Repo+"#"+pr.Number, "state", string(state))
			}
			return DeliveryCommitStatus, nil
		}
		if p.Log != nil {
			p.Log.Warn("argus.platformcheck.commit_status_failed_degrade",
				"pr", pr.Owner+"/"+pr.Repo+"#"+pr.Number, "error", err.Error())
		}
	}

	// ③ 明确 no-op：前两级都不可用/失败。poster 的评审评论 + 总结评论仍完整
	// 覆盖审查面（行内意见也在评论里），检查面板缺席只损失「钉在 diff 行上」
	// 的注解体验，不构成审查失败。
	if p.Log != nil {
		p.Log.Info("argus.platformcheck.comments_only",
			"pr", pr.Owner+"/"+pr.Repo+"#"+pr.Number, "reason", "无 Checks API 且 commit status 不可用")
	}
	return DeliveryCommentsOnly, nil
}

// checkEffectAction check run 创建动作：Key=「同一逻辑动作」（同 PR 同 head 的
// 检查面结论只发一次，任务重跑幂等），Payload 只放稳定身份；RetrySafetyUnsafe
// ——平台创建 check run 没有幂等键，重发会出重复 check run。
func checkEffectAction(pr plugin.PRContext, tid string) effect.Action {
	identity := "checkrun:" + pr.Platform + ":" + pr.Owner + "/" + pr.Repo + "#" + pr.Number + "@" + pr.HeadSHA
	return effect.Action{
		Key: effect.Key(identity),
		// Resource：同 PR 的 check run 创建互斥（跨任务也互斥）；与评论创建
		// （pr: 前缀）不同资源，互不争闸。
		Resource:    tenant.Key(tid, "prcheck:"+pr.Platform+":"+pr.Owner+"/"+pr.Repo+"#"+pr.Number),
		Payload:     []byte(identity),
		RetrySafety: effect.RetrySafetyUnsafe,
	}
}

// checkEffectResult 创建结果载荷（Replayed 时取回 check_run_id）。
type checkEffectResult struct {
	CheckRunID int64 `json:"check_run_id"`
}

func encodeCheckRunID(id int64) effect.Result {
	raw, err := json.Marshal(checkEffectResult{CheckRunID: id})
	if err != nil { // int64 不可能失败；空载荷由解码侧报错
		return effect.Result{}
	}
	return effect.Result{Payload: raw}
}

func decodeCheckRunID(res effect.Result) (int64, error) {
	var out checkEffectResult
	if len(res.Payload) == 0 {
		return 0, fmt.Errorf("platformcheck: 副作用结果为空，无法取回 check_run_id")
	}
	if err := json.Unmarshal(res.Payload, &out); err != nil {
		return 0, fmt.Errorf("platformcheck: 副作用结果不是合法 JSON: %w", err)
	}
	if out.CheckRunID <= 0 {
		return 0, fmt.Errorf("platformcheck: 副作用结果缺 check_run_id")
	}
	return out.CheckRunID, nil
}

// createCheckRunWithEffect 创建 check run（至多一次）。Replayed 取回既有
// check_run_id，不重复创建（annotations 也不重发——平台按批**追加**注解，
// 重发会翻倍，故整段创建含注解分批都锁在闸内一次完成）。
func (p *Poster) createCheckRunWithEffect(ctx context.Context, pr plugin.PRContext, run CheckRun) (int64, error) {
	outcome, res, err := p.effectRunner().Do(ctx, checkEffectAction(pr, tenant.FromContext(ctx)),
		func(ctx context.Context, _ effect.Lease) (effect.Result, error) {
			id, err := p.Checks.CreateCheckRun(ctx, pr.Owner, pr.Repo, run)
			if err != nil {
				return effect.Result{}, err
			}
			return encodeCheckRunID(id), nil
		})
	if err != nil {
		return 0, err
	}
	id, err := decodeCheckRunID(res)
	if err != nil {
		return 0, err
	}
	if outcome == effect.OutcomeReplayed && p.Log != nil {
		p.Log.Info("argus.platformcheck.check_effect_replayed",
			"pr", pr.Owner+"/"+pr.Repo+"#"+pr.Number, "check_run_id", id)
	}
	return id, nil
}
