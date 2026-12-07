// service_impl_merge_basis.go —— 合并人工决策依据读面（v9.11.0）。
//
// 产品语义：审查评论与人工回复（suppress/restore/ignore/QA）是人类辅助决策
// 合并的**重要依据**。本接口把它们聚合成一份「决策依据」投影，供合并资格门
// 页面在预览/确认前展示——人先读依据，再点合并。
//
// 与资格门的关系：
//   - 资格门（evaluateMergeGate）是**机器判定**（fail-closed 七条），决定能否点合并
//   - 决策依据是**人类判断材料**（意见清单 + 人工处置 + 问答），不改变门禁结果
//
// 读面纪律：坐标词法 → 平台装配 → 仓库授权（与 findings 同档，read 即可看）。
package service

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/oekit/pkg/stringx"

	"github.com/yi-nology/argus/internal/storage"
)

// mergeBasisFinding 单条意见的决策投影。
type mergeBasisFinding struct {
	Fingerprint string `json:"fingerprint"`
	File        string `json:"file"`
	Line        int    `json:"line"`
	Severity    string `json:"severity"`
	Comment     string `json:"comment"`
	Status      string `json:"status"`     // open | suppressed
	Staleness   string `json:"staleness"`  // open | stale
	Resolution  string `json:"resolution"` // "" | addressed | ignored
	Plugin      string `json:"plugin"`
	TimesSeen   int    `json:"times_seen"`
	// HumanDisposition 人工处置归一（决策视角）：
	//   pending   = 待处理（status=open 且无 resolution）
	//   suppressed= 人工已标误报（@argus suppress / 治理台）
	//   ignored   = 人工明确忽略
	//   addressed = 已修复（后续提交归因）
	//   stale     = 本轮未复现，待人工确认
	HumanDisposition string `json:"human_disposition"`
	FirstSeenAt      int64  `json:"first_seen_at"`
	LastSeenAt       int64  `json:"last_seen_at"`
}

// mergeBasisCounts 决策视角计数（与资格门 blocking_findings 口径对照）。
type mergeBasisCounts struct {
	Total           int `json:"total"`
	Open            int `json:"open"`
	Suppressed      int `json:"suppressed"`
	Ignored         int `json:"ignored"`
	Addressed       int `json:"addressed"`
	Stale           int `json:"stale"`
	BlockingOpen    int `json:"blocking_open"`     // open+critical/high（=资格门 blocking 口径）
	NonBlockingOpen int `json:"non_blocking_open"` // open+medium/low
}

// mergeBasisTurn 人工问答轮次（评论区 @argus 对话）。
type mergeBasisTurn struct {
	Question string `json:"question"`
	Answer   string `json:"answer"`
	At       int64  `json:"at"`
}

// humanSignal 人工治理动作留痕（suppress/restore 是「评论回复」的正式通道）。
type humanSignal struct {
	Kind        string `json:"kind"` // suppress | restore | ignore | qa
	Fingerprint string `json:"fingerprint,omitempty"`
	Summary     string `json:"summary"`
	At          int64  `json:"at,omitempty"`
}

// MergeDecisionBasis 合并人工决策依据投影（动态 JSON，与 ListFindings 同族）。
type MergeDecisionBasis struct {
	Platform      string              `json:"platform"`
	Owner         string              `json:"owner"`
	Repo          string              `json:"repo"`
	Number        string              `json:"number"`
	ReviewTaskID  string              `json:"review_task_id,omitempty"`
	ReviewVerdict string              `json:"review_verdict,omitempty"`
	Counts        mergeBasisCounts    `json:"counts"`
	Findings      []mergeBasisFinding `json:"findings"`
	HumanSignals  []humanSignal       `json:"human_signals"`
	QATurns       []mergeBasisTurn    `json:"qa_turns"`
	Advice        string              `json:"advice"`
}

// MergeDecisionBasis 合并决策依据（read 档 + 仓库维度；供合并页/副驾消费）。
//
// 方法体已下沉到包级实现 mergeDecisionBasis：Service 是门面，god object 判据
// 按**实质方法数**计（转发壳不计）——读面实现挂在 Service 上等于把实现复杂度
// 记在门面的账上。这里只留一行转发壳，改实现的波及面止于本包。
func (s *Service) MergeDecisionBasis(ctx context.Context, platform, owner, repo, number string) (map[string]any, int) {
	return mergeDecisionBasis(ctx, s, platform, owner, repo, number)
}

// mergeDecisionBasis 合并决策依据的实现体（Service.MergeDecisionBasis 的转发目标）。
func mergeDecisionBasis(ctx context.Context, svc *Service, platform, owner, repo, number string) (map[string]any, int) {
	if platform == "" || owner == "" || repo == "" || number == "" {
		return map[string]any{"error": "需要 platform/owner/repo/number"}, http.StatusBadRequest
	}
	platform, _, ok := svc.requirePlatform(platform)
	if !ok {
		return platformNotConfiguredErr(platform), http.StatusBadRequest
	}
	if err := validateRepoSettingsIdentity(platform, owner, repo); err != nil {
		return map[string]any{"error": err.Error()}, http.StatusBadRequest
	}
	if !svc.Authorize(ctx, platform, owner, repo) {
		authzDeniedMetric(ctx, "/merges/decision-basis")
		return map[string]any{"error": ErrAuthzDenied.Error()}, http.StatusForbidden
	}

	basis := &MergeDecisionBasis{
		Platform:     platform,
		Owner:        owner,
		Repo:         repo,
		Number:       number,
		Findings:     []mergeBasisFinding{},
		HumanSignals: []humanSignal{},
		QATurns:      []mergeBasisTurn{},
	}

	// 1. 意见清单（含人工处置归一）——决策主材料。单趟完成投影 + 计数 + 人工留痕。
	prints, err := svc.Store.ListFindingPrints(ctx, platform, owner, repo, number)
	if err != nil {
		svc.log().Error("argus.merge.basis_prints_failed", "error", err.Error())
		return map[string]any{"error": "查询意见失败"}, http.StatusInternalServerError
	}
	for _, p := range prints {
		bf := toBasisFinding(p)
		basis.Findings = append(basis.Findings, bf)
		tallyFinding(&basis.Counts, &basis.HumanSignals, p)
	}

	// 严重度 + 人工处置优先排序：阻断未处理在前，已处置在后（slices.SortFunc
	// 项目内同源；cmp.Or 省去手写多级比较链）。
	slices.SortStableFunc(basis.Findings, func(a, b mergeBasisFinding) int {
		return cmp.Or(
			dispositionRank(a)-dispositionRank(b),
			severityRank(a.Severity)-severityRank(b.Severity),
		)
	})

	// 2. 人工问答轮次（评论区 @argus 对话 = 「评论回复」的语义主通道）。
	if turns := loadPRQATurns(ctx, svc.Store, platform, owner, repo, number); len(turns) > 0 {
		basis.QATurns = turns
		for _, t := range turns {
			basis.HumanSignals = append(basis.HumanSignals, humanSignal{
				Kind:    "qa",
				Summary: "问：" + stringx.TruncEllipsis(t.Question, 60),
				At:      t.At,
			})
		}
	}

	// 3. 最近审查结论（不要求 head 对齐——决策依据看整条 PR 时间线；
	// 资格门仍严格绑定当前 head）。
	if tasks, terr := svc.Store.ListTasksByPR(ctx, platform, owner, repo, number, 20); terr == nil {
		for _, task := range tasks {
			if task.Verdict == "" {
				continue
			}
			basis.ReviewTaskID = task.ID
			basis.ReviewVerdict = task.Verdict
			break
		}
	}

	basis.Advice = basisAdvice(basis)
	return map[string]any{
		"platform":       basis.Platform,
		"owner":          basis.Owner,
		"repo":           basis.Repo,
		"number":         basis.Number,
		"review_task_id": basis.ReviewTaskID,
		"review_verdict": basis.ReviewVerdict,
		"counts":         basis.Counts,
		"findings":       basis.Findings,
		"human_signals":  basis.HumanSignals,
		"qa_turns":       basis.QATurns,
		"advice":         basis.Advice,
	}, http.StatusOK
}

// classifyDisposition 人工处置归一（决策视角单源）。
func classifyDisposition(p storage.FindingPrint) string {
	if p.Status == storage.PrintSuppressed {
		return "suppressed"
	}
	switch p.Resolution {
	case "ignored":
		return "ignored"
	case "addressed":
		return "addressed"
	}
	if p.Staleness == storage.StatusStale {
		return storage.StatusStale
	}
	return storage.StatusPending
}

// toBasisFinding storage 行 → 决策投影。
func toBasisFinding(p storage.FindingPrint) mergeBasisFinding {
	return mergeBasisFinding{
		Fingerprint:      p.Print,
		File:             p.File,
		Line:             p.Line,
		Severity:         strings.ToLower(p.Severity),
		Comment:          p.Comment,
		Status:           p.Status,
		Staleness:        p.Staleness,
		Resolution:       p.Resolution,
		Plugin:           p.Plugin,
		TimesSeen:        p.TimesSeen,
		HumanDisposition: classifyDisposition(p),
		FirstSeenAt:      unixOrZero(p.FirstSeenAt),
		LastSeenAt:       unixOrZero(p.LastSeenAt),
	}
}

// tallyFinding 单行计数 + 人工治理留痕（suppress/ignore 是「评论回复」正式通道）。
func tallyFinding(c *mergeBasisCounts, signals *[]humanSignal, p storage.FindingPrint) {
	c.Total++
	switch p.Status {
	case storage.PrintSuppressed:
		c.Suppressed++
		*signals = append(*signals, humanSignal{
			Kind:        "suppress",
			Fingerprint: shortFP(p.Print),
			Summary:     "人工标记误报：" + stringx.TruncEllipsis(p.Comment, 80),
			At:          unixOrZero(p.UpdatedAt),
		})
	case storage.PrintOpen:
		c.Open++
		// 人工处置（ignored/addressed）不计 blocking：与 CountBlockingFindings
		// 同口径，否则同一响应里 disposition=已处置、advice 却喊「先处置再合并」。
		if severityRank(p.Severity) <= 1 && p.Resolution != "ignored" && p.Resolution != "addressed" {
			c.BlockingOpen++
		} else {
			c.NonBlockingOpen++
		}
		if p.Staleness == storage.StatusStale {
			c.Stale++
		}
	}
	switch p.Resolution {
	case "ignored":
		c.Ignored++
		*signals = append(*signals, humanSignal{
			Kind:        "ignore",
			Fingerprint: shortFP(p.Print),
			Summary:     "人工明确忽略：" + stringx.TruncEllipsis(p.Comment, 80),
			At:          unixOrZero(p.UpdatedAt),
		})
	case "addressed":
		c.Addressed++
	}
}

func dispositionRank(f mergeBasisFinding) int {
	switch f.HumanDisposition {
	case storage.StatusPending:
		// critical=0 / high=1 / 其余=2（severityRank 复用）。
		return min(severityRank(f.Severity), 2)
	case storage.StatusStale:
		return 3
	case "addressed":
		return 4
	case "ignored":
		return 5
	case "suppressed":
		return 6
	default:
		return 7
	}
}

// severityRank 严重度序（决策排序单源；未知归末位）。
func severityRank(sev string) int {
	switch strings.ToLower(sev) {
	case "critical":
		return 0
	case "high":
		return 1
	case "medium":
		return 2
	case "low":
		return 3
	default:
		return 4
	}
}

// basisAdvice 给人类的一句导读（确定性文案，不调 LLM）。
func basisAdvice(b *MergeDecisionBasis) string {
	switch {
	case b.Counts.BlockingOpen > 0:
		return "存在未处理的 critical/high 意见，合并资格门会阻断；请先处置（修复 / suppress 误报 / 明确忽略）再合并。"
	case b.Counts.Stale > 0:
		return "有意见本轮未复现（stale），可能是已修复或不在本轮范围——合并前建议人工确认。"
	case b.Counts.Suppressed > 0 && b.Counts.Open == 0:
		return "全部意见已由人工处置（含误报抑制），可结合问答记录判断是否合并。"
	case b.Counts.Open == 0:
		return "当前无未处理意见，可结合审查结论与 CI 状态决定是否合并。"
	default:
		return "存在待确认的非阻断建议，请评估后再合并。"
	}
}

// loadPRQATurns 读评论区问答历史（session key = platform:owner/repo#number）。
// ttl 给极大值：决策依据要完整时间线，不按会话过期裁剪。
func loadPRQATurns(ctx context.Context, store *storage.Store, platform, owner, repo, number string) []mergeBasisTurn {
	sess, err := store.GetQASession(ctx, platform+":"+owner+"/"+repo+"#"+number, 100*365*24*time.Hour)
	if err != nil || sess == nil || sess.HistoryJSON == "" {
		return nil
	}
	var raw []storage.QATurn
	if err := json.Unmarshal([]byte(sess.HistoryJSON), &raw); err != nil {
		return nil
	}
	out := make([]mergeBasisTurn, 0, len(raw))
	for _, t := range raw {
		at := int64(0)
		if ts, perr := time.Parse(time.RFC3339, t.At); perr == nil {
			at = ts.Unix()
		}
		out = append(out, mergeBasisTurn{
			Question: t.Question,
			Answer:   stringx.TruncEllipsis(t.Answer, 400),
			At:       at,
		})
	}
	return out
}
