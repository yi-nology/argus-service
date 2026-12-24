// poster_decision.go —— 决策简报锚点更新/轮换与评论长度 60K 守卫。
package poster

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/yi-nology/go-git-platform/provider"

	"github.com/yi-nology/argus/internal/effect"
	"github.com/yi-nology/argus/internal/plugin"
)

// maxCommentRunes 代码托管平台单条评论安全上限（GitHub/Gitea/Forgejo 上限 65,536，
// 留足 5K 余量承载锚点与截断尾注，避免大 PR 审完最后一步因超长 422 标 failed）。
const maxCommentRunes = 60000

const commentTruncatedNotice = "\n\n> ⚠️ 本报告内容超过代码托管平台单条评论长度上限，已自动精简尾部明细；完整报告请在 Argus 控制台查看。"

// decisionHeaderRe 决策简报机器锚点（放在简报末尾，兼顾前缀可读性与精准定位更新）。
var decisionHeaderRe = regexp.MustCompile(`(?m)^<!-- argus:decision task_id=(\S+) head=(\S*) -->[ \t]*$`)

func decisionAnchorHTML(taskID, headSHA string) string {
	return fmt.Sprintf("<!-- argus:decision task_id=%s head=%s -->", taskID, headSHA)
}

func appendDecisionAnchor(body, taskID, headSHA string) string {
	trimmed := strings.TrimRight(body, "\n")
	if decisionHeaderRe.MatchString(trimmed) {
		return trimmed + "\n"
	}
	return trimmed + "\n\n" + decisionAnchorHTML(taskID, headSHA) + "\n"
}

// clampCommentBody 将评论正文裁剪至平台安全上限内：
//   - 保留尾部机器锚点行（如 <!-- argus:decision ... -->）
//   - 闭合截断造成的未配对 ``` 代码围栏与 <details> 折叠块
//   - 附加清晰尾注引导去控制台看全文
func clampCommentBody(body string, maxRunes int) (string, bool) {
	if maxRunes <= 0 {
		maxRunes = maxCommentRunes
	}
	runes := []rune(body)
	if len(runes) <= maxRunes {
		return body, false
	}

	// 提取并保留尾部决策锚点（若存在）
	var tailAnchor string
	if loc := decisionHeaderRe.FindStringIndex(body); loc != nil && loc[0] > len(body)/2 {
		tailAnchor = strings.TrimSpace(body[loc[0]:loc[1]])
	}

	prefix := string(runes[:maxRunes])
	// 优先回退到最后一个换行边界，避免把 Markdown 链接或 HTML 标签劈成两半
	if idx := strings.LastIndex(prefix, "\n"); idx > len(prefix)-2000 && idx > 0 {
		prefix = prefix[:idx]
	}

	var b strings.Builder
	b.WriteString(strings.TrimRight(prefix, "\n"))
	// 闭合未配对的代码围栏
	if strings.Count(prefix, "```")%2 != 0 {
		b.WriteString("\n```")
	}
	// 闭合未配对的 <details> 折叠块
	openDetails := strings.Count(strings.ToLower(prefix), "<details")
	closeDetails := strings.Count(strings.ToLower(prefix), "</details>")
	for i := closeDetails; i < openDetails; i++ {
		b.WriteString("\n</details>")
	}
	b.WriteString(commentTruncatedNotice)
	if tailAnchor != "" && !strings.Contains(b.String(), tailAnchor) {
		b.WriteString("\n\n")
		b.WriteString(tailAnchor)
	}
	b.WriteString("\n")
	return b.String(), true
}

// postDecisionFor 投递合入决策简报：扫描同 PR 既有简报锚点，同 head 原地更新、
// 新 head 尝试删旧建新（失败降级原地更新），未命中则经副作用闸新建——消除多轮 push 刷屏。
func (p *Poster) postDecisionFor(ctx context.Context, taskID string,
	pr plugin.PRContext, decisionBody string) (int64, error) {
	body := appendDecisionAnchor(decisionBody, taskID, pr.HeadSHA)
	body, clamped := clampCommentBody(body, maxCommentRunes)
	if clamped {
		p.Log.Warn("argus.poster.decision_clamped", "task", taskID, "limit", maxCommentRunes)
	}

	scanCtx, cancel := context.WithTimeout(ctx, summaryScanTimeout)
	comments, scanErr := p.SDK.ListIssueComments(scanCtx, pr.Platform, pr.Owner, pr.Repo, pr.Number)
	cancel()
	if scanErr == nil {
		bot := p.botUsername(ctx)
		var foundID int64
		var foundHead string
		for _, c := range comments {
			if c == nil {
				continue
			}
			m := decisionHeaderRe.FindStringSubmatch(c.Body)
			if len(m) < 3 {
				continue
			}
			if bot != "" && (c.Author == nil || c.Author.Username != bot) {
				continue
			}
			foundID = c.ID
			foundHead = m[2]
		}
		if foundID > 0 {
			// 新一轮 head 尝试删旧建新浮顶；删除失败降级原地更新
			if pr.HeadSHA != "" && foundHead != "" && pr.HeadSHA != foundHead {
				if derr := p.SDK.DeleteIssueComment(ctx, pr.Platform, pr.Owner, pr.Repo, pr.Number, foundID); derr == nil || provider.IsNotFound(derr) {
					id, cerr := p.createCommentWithEffect(ctx, taskID,
						fmt.Sprintf("comment:decision:rotate:%s:%s:%d", taskID, pr.HeadSHA, foundID), pr, body)
					if cerr == nil {
						return id, nil
					}
					if effect.RetryBlocked(cerr) {
						return 0, cerr
					}
				}
			}
			if updated, uerr := p.SDK.UpdateIssueComment(ctx, pr.Platform, pr.Owner, pr.Repo, pr.Number, foundID, body); uerr == nil {
				if updated != nil && updated.ID > 0 {
					return updated.ID, nil
				}
				return foundID, nil
			}
		}
	}

	return p.createCommentWithEffect(ctx, taskID,
		"comment:decision:"+taskID+":"+pr.HeadSHA, pr, body)
}
