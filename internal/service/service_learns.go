// service_learns.go —— G5 学习环透明面 HTTP 服务（DTO + 转发壳 + 档位）。
// 实现在 service_learns_impl.go；路由注册在 service_learns_routes.go。
//
// 面向「信任与可观测」：自动学习仍在跑，但学到了什么（pattern_key/text/计数/
// 置信度）、谁批的（review_state/reviewed_by/reviewed_at）可查、可回滚
// （POST review 再裁一次即回滚）。对标 CodeRabbit Learnings 的透明面。
package service

import (
	"context"
	"net/http"

	"github.com/oagentkit/obs/audit"
)

// 审计动作（G5 审批写回留痕；与 service.go 的 audit* 动作同族单源）。
const auditLearningReview audit.Action = "learning.review"

// 清单分页钳制（与 findings 清单同量级；上限防透明面变拖库面）。
const (
	defaultListLearningsLimit = 50
	maxListLearningsLimit     = 200
	// learningNoteMax ReviewNote 列容量（pattern_signals.review_note size:255）。
	learningNoteMax = 255
	// learningProvenanceMax 溯源样本上限（明细页 best-effort 反查的输出钳制）。
	learningProvenanceMax = 10
)

// LearningItem learnings 读侧条目（G5 透明面 JSON 形态）。时间统一 Unix 秒
// （与 FixApprovalTicket 同口径）。
type LearningItem struct {
	Platform    string  `json:"platform"`
	Owner       string  `json:"owner"`
	Repo        string  `json:"repo"`
	Plugin      string  `json:"plugin"`
	PatternKey  string  `json:"pattern_key"`
	PatternText string  `json:"pattern_text"`
	Posted      int     `json:"posted"`
	Regret      int     `json:"regret"`
	Suppress    int     `json:"suppress"`
	Restore     int     `json:"restore"`
	Confidence  float64 `json:"confidence"`
	Samples     int     `json:"samples"`
	ReviewState string  `json:"review_state"`
	ReviewNote  string  `json:"review_note,omitempty"`
	ReviewedBy  string  `json:"reviewed_by,omitempty"`
	ReviewedAt  int64   `json:"reviewed_at,omitempty"` // Unix 秒；0 = 未裁决
	FirstSeenAt int64   `json:"first_seen_at"`
	LastSeenAt  int64   `json:"last_seen_at"`
}

// LearningProvenanceItem 溯源样本（finding_prints 反查；best-effort，局限见
// storage.ListLearningProvenance 注释——prints 无 pattern_key 列，键内存复算）。
type LearningProvenanceItem struct {
	Number      string `json:"number"` // PR/MR 编号
	File        string `json:"file"`
	Line        int    `json:"line"`
	Sample      string `json:"sample"` // 原文样本（prints 入库 comment）
	FirstSeenAt int64  `json:"first_seen_at"`
	LastSeenAt  int64  `json:"last_seen_at"`
}

// LearningsListRequest GET /learnings 查询（handler 从 query 解析后填入）。
type LearningsListRequest struct {
	Platform    string
	Owner       string
	Repo        string
	ReviewState string // 空=全部；pending|approved|rejected
	Limit       int
}

// LearningDetailRequest GET /learnings/:key 明细查询。
// 仓坐标必填的原因：pattern_key 是 plugin+normalize(comment) 的哈希，**不含
// repo 分量**（设计上按 repo 聚合信任历史）——同键跨仓常态共存，不带仓坐标
// 的「单条明细」无从唯一定位。
type LearningDetailRequest struct {
	Key      string
	Platform string
	Owner    string
	Repo     string
	Plugin   string // 可选：pattern_key 含 plugin 分量，仓内同键理论唯一
}

// LearningReviewRequest POST /learnings/:key/review 审批（G5）。
// body {state: approved|rejected, note?}；仓坐标 query 同明细。
type LearningReviewRequest struct {
	Key      string
	Platform string
	Owner    string
	Repo     string
	Plugin   string
	State    string // approved|rejected（pending 不是人工裁决目标，见 learning.ReviewStateValid）
	Note     string
}

// LearningsListData GET /learnings 响应 data。
type LearningsListData struct {
	Items []LearningItem `json:"items"`
	Limit int            `json:"limit"`
}

// LearningDetailData GET /learnings/:key 响应 data（明细 + 溯源样本）。
type LearningDetailData struct {
	Learning   LearningItem             `json:"learning"`
	Provenance []LearningProvenanceItem `json:"provenance,omitempty"`
}

// LearningReviewData POST /learnings/:key/review 响应 data（写回后的最新条目）。
type LearningReviewData struct {
	Learning LearningItem `json:"learning"`
}

// ListLearnings 学习环透明面清单（GET /learnings）。
// (any, int) 双值形态与 ListFindings 同款：成功载荷 *LearningsListData，失败
// 载荷 map{"error":...}（reply 的 errDetail 透出可操作原因）。
func (s *Service) ListLearnings(ctx context.Context, req LearningsListRequest) (any, int) {
	return listLearnings(s, ctx, req)
}

// GetLearning 单条明细（GET /learnings/:key）：*LearningDetailData 或错误载荷。
func (s *Service) GetLearning(ctx context.Context, req LearningDetailRequest) (any, int) {
	return getLearningDetail(s, ctx, req)
}

// ReviewLearning 审批写回（POST /learnings/:key/review）：approved|rejected。
// rejected 的模式不再参与降噪（消费过滤 learning.FilterConsumable）；回滚 =
// 再裁一次相反方向（计数不动，审阅面与记账面正交）。
func (s *Service) ReviewLearning(ctx context.Context, req LearningReviewRequest) (any, int) {
	return reviewLearning(s, ctx, req)
}

// learningsReviewAdmin 审批档位（G5）：admin 档裁定面。
//
// 选型理由（decide_review vs manage_instance）：审阅是对学习环产出做**信任
// 裁定**——approve/reject 一条模式改变后续降噪行为，与审批票/合并确认同族
// ⇒ decide_review 裁定面（canDecide）；manage_instance 是控制面（side-effects/
// 租约/取消）语义不合。档位上 canDecide 先决 scope==admin（= 任务说的 admin
// 档）；会话侧物理分离与 fix-approvals decide 同款：maintainer 可裁定、admin
// 角色刻意不可（防平台管理员越权改信任面），静态 admin token 两面皆可
// （部署超管冷启动）。
//
// 补充（为何不在 requiredScope 收口）：requiredScope（service_auth.go）按
// method+path 兜底 POST→ci，会放行 ci 档 token；该文件非本面归属（改共享
// 档位表影响全站路由），故审批档位在方法内二次判定（fail-closed），
// 与「GET /auth/members admin 角色在方法内判定」同形态。
func learningsReviewAdmin(ctx context.Context) bool { return canDecide(ctx) }

// learningsActor 裁定人身份（reviewed_by 列）：会话用户名（「谁批的」可读），
// 无会话回落 token 指纹（与 FixApprovalTicket.decided_by_fp 同源取证面）。
func learningsActor(ctx context.Context) string {
	if username, _, ok := SessionFromContext(ctx); ok && username != "" {
		return username
	}
	if fp := TokenFPFromContext(ctx); fp != "" {
		return "fp:" + fp
	}
	return "unknown"
}

// learningsDeny 授权拒绝的可观测面（与 fixApprovalDeny 同形态：指标 + 结构化日志）。
func learningsDeny(s *Service, ctx context.Context, action, subject string) {
	authzDeniedMetric(ctx, "learnings."+action)
	s.log().Warn("argus.learnings.denied", "action", action, "subject", subject,
		"token_fp", TokenFPFromContext(ctx))
}

// learningsListPage 列表参数归一：limit 钳制（0/非法 → 缺省；上限防拖库）。
func learningsListPage(limit int) int {
	if limit <= 0 {
		return defaultListLearningsLimit
	}
	if limit > maxListLearningsLimit {
		return maxListLearningsLimit
	}
	return limit
}

// learningsBadRequest 统一 400 载荷（map{"error":...}，reply 的 errDetail 会
// 透出该文案——与 service 层 18 处可操作原因同形态）。
func learningsBadRequest(msg string) (map[string]any, int) {
	return map[string]any{"error": msg}, http.StatusBadRequest
}
