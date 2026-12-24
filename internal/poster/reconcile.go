// reconcile.go —— 对账用评论查询：按任务身份在 PR 评论里找报告/决策锚点。
//
// 对账的「已生效」证据必须同时满足三条，缺一不可：
//   - 严格锚点（reportHeaderRe / decisionHeaderRe：字段齐全、独占一行，宽
//     Contains 会被正文里引用的 marker 误命中）；
//   - task_id 与 head 精确相等（同任务别的 head 是新旧两轮，不能互证）；
//   - 作者是 bot（配置了 BotUsername 时）——第三方评论可以伪造 marker，若不验
//     作者，攻击者一条评论就能把 unknown 洗成「已生效」。
//
// `argus:start` 是“正在审查”公告 marker，与总结评论是否落库无关，不参与判定。
// 总结评论（argus:report）与决策简报（argus:decision）是两族锚点，查询各自
// 独立（effect 层按副作用 Key 前缀分派）。
package poster

import (
	"context"
	"fmt"
	"time"

	"github.com/yi-nology/go-git-platform/model"
)

// reconcileQueryTimeout 对账查询的时间上限：对账挂死会阻塞 WorkerManager 的
// 周期任务，宁可本轮判「判据不足」下轮再查，也不能无限等平台。
const reconcileQueryTimeout = 30 * time.Second

// FindTaskComment 返回携带指定任务报告头的**最后一条**评论 ID（列表升序，
// 最后一条最新）。found=false 且 err=nil 表示列表查询成功但没有匹配标记
// （显式「未生效」证据）。
func (p *Poster) FindTaskComment(ctx context.Context, platform, owner, repo, number, taskID, headSHA string) (int64, bool, error) {
	if p == nil || p.SDK == nil {
		return 0, false, fmt.Errorf("poster: SDK 未装配，无法查询任务评论")
	}
	if taskID == "" {
		return 0, false, fmt.Errorf("poster: task_id 为空，无法匹配报告评论")
	}
	qctx, cancel := context.WithTimeout(ctx, reconcileQueryTimeout)
	defer cancel()
	comments, err := p.SDK.ListIssueComments(qctx, platform, owner, repo, number)
	if err != nil {
		return 0, false, fmt.Errorf("poster: 查询评论列表失败: %w", err)
	}
	var found int64
	for _, c := range comments {
		if c == nil || !p.reportHeaderOwnedByBot(ctx, c.Author) {
			continue
		}
		m := reportHeaderRe.FindStringSubmatch(c.Body)
		if len(m) != 3 || m[1] != taskID || m[2] != headSHA {
			continue
		}
		found = c.ID // 列表升序：保留最后一个匹配（最新）
	}
	return found, found > 0, nil
}

// FindDecisionComment 返回携带指定任务决策锚点的**最后一条**评论 ID（口径同
// FindTaskComment：列表升序取最新、严格锚点、task/head 精确、作者校验）。
// 锚点由 poster_decision.decisionAnchorHTML 写入：
// `<!-- argus:decision task_id=<id> head=<sha> -->`。决策简报与总结评论是两族
// 锚点，不能互查（否则 report 头会被当成 decision 证据）。
func (p *Poster) FindDecisionComment(ctx context.Context, platform, owner, repo, number, taskID, headSHA string) (int64, bool, error) {
	if p == nil || p.SDK == nil {
		return 0, false, fmt.Errorf("poster: SDK 未装配，无法查询决策评论")
	}
	if taskID == "" {
		return 0, false, fmt.Errorf("poster: task_id 为空，无法匹配决策评论")
	}
	qctx, cancel := context.WithTimeout(ctx, reconcileQueryTimeout)
	defer cancel()
	comments, err := p.SDK.ListIssueComments(qctx, platform, owner, repo, number)
	if err != nil {
		return 0, false, fmt.Errorf("poster: 查询评论列表失败: %w", err)
	}
	var found int64
	for _, c := range comments {
		if c == nil || !p.reportHeaderOwnedByBot(ctx, c.Author) {
			continue
		}
		m := decisionHeaderRe.FindStringSubmatch(c.Body)
		if len(m) != 3 || m[1] != taskID || m[2] != headSHA {
			continue
		}
		found = c.ID // 列表升序：保留最后一个匹配（最新）
	}
	return found, found > 0, nil
}

// reportHeaderOwnedByBot 作者校验：未配置 BotUsername 时不校验（历史部署兼容），
// 配置后缺作者/他人作者一律不认。bot 名按 ctx 租户解析（#312）。
func (p *Poster) reportHeaderOwnedByBot(ctx context.Context, author *model.CRUser) bool {
	bot := p.botUsername(ctx)
	if bot == "" {
		return true
	}
	return author != nil && author.Username == bot
}
