// qa_console.go —— 控制台问答工作台路径（v9.5.0）：用户×PR 隔离会话 + 报告锚
// 注入 + 流式挂接。DeltaSink/ToolEvents 由 service 层浅拷贝 Engine 请求级设置
//（Engine 字段装配后只读，单请求拷贝安全）；本文件只定义语义，不关心传输面。

package qa

import (
	"context"

	"github.com/oagentkit/textx/budget"
	"github.com/oagentkit/textx/conversation"

	"github.com/yi-nology/argus/internal/storage"
)

// ConsoleSessionKeyPrefix 控制台会话键前缀——与 PR 评论区 @argus 会话
// （无前缀键）互不相通，同一 PR 两面各自成会话。
const ConsoleSessionKeyPrefix = "console:"

// ConsoleSessionKey 控制台会话键：console:{user}|{platform}:{owner}/{repo}#{number}。
// user 为空（静态 token 无身份投影）回退 local 桶；租户隔离不依赖用户名——
// qa_sessions 主键的 tenant_id 由 ctx 注入，跨租户天然隔离。
func ConsoleSessionKey(user, platform, owner, repo, number string) string {
	if user == "" {
		user = "local"
	}
	return ConsoleSessionKeyPrefix + user + "|" + platform + ":" + owner + "/" + repo + "#" + number
}

// SessionHistory 控制台会话历史回灌面：读 + 解码（读失败/坏 JSON 降级为空，
// 与 loadQASession 同语义；24h TTL 过期视为无历史）。
func (e *Engine) SessionHistory(ctx context.Context, sessionKey string) ([]storage.QATurn, string) {
	h := e.loadQASession(ctx, sessionKey, sessionKey)
	return h.turns, h.summary
}

// ClearSession 清空控制台会话（真删 qa_sessions 行；行不存在也是成功语义——
// 「清空」幂等）。
func (e *Engine) ClearSession(ctx context.Context, sessionKey string) error {
	return e.Store.DeleteQASession(ctx, sessionKey)
}

// AnswerConsole 控制台问答主流程：会话历史（用户×PR 隔离键）→ 预算压实 →
// verbatim 窗口+摘要拼装 → 报告锚注入 → react（流式经浅拷贝 Engine 的
// DeltaSink/ToolEvents 生效）→ 失败回退 single → 持久化。
//
// 与 Answer（评论面）的差异（docs/design/console-ask-workbench-design.md）：
//  1. 会话键 console:{user}|{pr}——控制台与评论追问互不相通；
//  2. 以最近审查报告为锚（同 AnswerAboutReview 语义）；
//  3. PTC 不进控制台路径（ptcAsk 无流式面；v1 记录在案，后续可补）；
//  4. ctx 取消（前端「停止生成」）不回退、不落库——半截答案不入历史，
//     下次提问重新完整作答。
func (e *Engine) AnswerConsole(ctx context.Context, user, platform, owner, repo, number, question string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	sessionKey := ConsoleSessionKey(user, platform, owner, repo, number)
	prRef := platform + ":" + owner + "/" + repo + "#" + number
	sess := e.loadQASession(ctx, sessionKey, prRef)
	history, summary := sess.turns, sess.summary

	// 预算压力门（同 Answer v3.152.0 语义）：Critical 档先压实再拼窗口。
	if _, _, total := historyItems(history, summary); budget.Classify(total, e.historyBudget()) == budget.PressureCritical {
		if ns, tail, ok := e.compactHistory(ctx, prRef, history, summary); ok {
			summary, history = ns, tail
		}
	}
	recent, _ := conversation.Split(toConversationTurns(history), maxTurns)
	historyText := conversation.Combine(summary, recent)

	// 报告锚（同 AnswerAboutReview）：以最近报告为锚作答，报告没有的信息
	// 允许用工具补充（react 内部负责锚注入与记忆索引）。
	rep := ""
	if lr, ok := e.LatestReview(ctx, platform, owner, repo, number); ok {
		rep, _ = lr["report"].(string)
	}

	answer, err := e.react(ctx, platform, owner, repo, number, question, historyText, rep)
	if err != nil {
		if ctx.Err() != nil {
			return "", err // 停止生成：不回退、不落库
		}
		e.log().Warn("argus.qa.console_react_degraded", "pr", prRef, "error", err.Error())
		if answer, err = e.single(ctx, platform, owner, repo, number, question, historyText); err != nil {
			return "", err
		}
	}
	if err := ctx.Err(); err != nil {
		return "", err // 返回刹那取消：同样不落库
	}

	// 持久化（同 Answer）：滚动摘要承接淘汰轮次 + 乐观锁落库（防并发丢轮）。
	newTurns := appendTurn(history, question, answer)
	sum := summary
	if _, evicted := conversation.Split(toConversationTurns(newTurns), maxTurns); len(evicted) > 0 {
		sum = e.rollSummary(ctx, prRef, summary, evicted)
	}
	e.persistTurn(ctx, sessionKey, prRef, sess, question, answer, newTurns, sum)
	return answer, nil
}
