// 循环异常守卫（对标 ZCode model-anomaly.ts）：ReAct 循环无人类兜底，死循环
// （反复以相同参数调用同一工具）是高频真实故障。守卫对每笔工具调用计算稳定
// 签名（工具名 + 规范化参数——键排序 JSON，模型输出键序不稳定是漏检源），
// 连续同签名达到阈值即短路返回提醒文本（不再执行工具，省掉无效开销）；
// 提醒次数有每 run 封顶——封顶后放行执行，防模型被持续拒绝而卡死在别处。

package requirement

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"github.com/cloudwego/eino/components/tool"

	"github.com/yi-nology/argus/internal/obs"
	"github.com/yi-nology/argus/internal/plugin"
)

const (
	// anomalyThreshold 连续同签名调用达到该次数即短路提醒（前 anomalyThreshold-1 次放行）。
	anomalyThreshold = 3
	// anomalyTotalThreshold 非连续累计同签名调用达到该次数即短路（防 A/B 交替重读 +
	// microcompact 清空后反复重读同一大文件死循环，43 MR!23 实测 security 45 次 get_file）。
	anomalyTotalThreshold = 5
	// anomalyFailThreshold 同签名调用累计出错达到该次数后，后续无论是否连续一律短路
	// （防远端 API 报错反复重试空转，43 MR!23 实测 15×281B 错误循环）。
	anomalyFailThreshold = 2
	// anomalyMaxNudges 单 run 重复提醒封顶：防提醒本身成为新的刷屏源（ZCode 同款封顶）。
	anomalyMaxNudges = 3
	// anomalyMaxFailBlocks 单 run 错误短路封顶（独立于重复提醒计数，更高以压制连续报错重试）。
	anomalyMaxFailBlocks = 8
)

// anomalyGuard 单个 ReAct run 一个实例（r3Tools 每次构造工具表时新建）。
type anomalyGuard struct {
	mu         sync.Mutex
	consec     map[string]int // 签名 -> 连续次数（链断即重计）
	total      map[string]int // 签名 -> 本 run 累计调用次数（不因链断清零）
	fails      map[string]int // 签名 -> 本 run 累计出错次数（不因链断清零）
	lastSig    string
	nudges     int
	failBlocks int
}

func newAnomalyGuard() *anomalyGuard {
	return &anomalyGuard{
		consec: map[string]int{},
		total:  map[string]int{},
		fails:  map[string]int{},
	}
}

// check 记录一次调用并判定是否短路；返回的提醒文本已按 system-reminder 纪律包装。
func (g *anomalyGuard) check(ctx context.Context, toolName, rawArgs string) (string, bool) {
	sig := toolName + "|" + canonicalArgs(rawArgs)
	g.mu.Lock()
	defer g.mu.Unlock()

	if g.fails[sig] >= anomalyFailThreshold && g.failBlocks < anomalyMaxFailBlocks {
		g.failBlocks++
		obs.IncrToolAnomaly(ctx, toolName)
		return plugin.ReminderNote("loop-anomaly",
			fmt.Sprintf("工具 %q 在相同参数下已连续/累计失败 %d 次，本次调用被跳过。不要重复尝试会报错的同一路径或参数：改查其他文件、核对路径，或基于已有证据直接推进结论。", toolName, g.fails[sig])), true
	}

	g.total[sig]++
	if sig != g.lastSig {
		g.lastSig = sig
		g.consec[sig] = 1
	} else {
		g.consec[sig]++
	}

	hitConsec := g.consec[sig] >= anomalyThreshold
	hitTotal := g.total[sig] >= anomalyTotalThreshold
	if (!hitConsec && !hitTotal) || g.nudges >= anomalyMaxNudges {
		return "", false
	}
	g.nudges++
	obs.IncrToolAnomaly(ctx, toolName)
	if hitConsec {
		return plugin.ReminderNote("loop-anomaly",
			fmt.Sprintf("你已连续 %d 次以完全相同的参数调用工具 %q，本次调用被跳过。不要重复同一调用：换个查询目标、缩小范围，或基于已获取的信息直接推进结论。", g.consec[sig], toolName)), true
	}
	return plugin.ReminderNote("loop-anomaly",
		fmt.Sprintf("你在本轮已累计 %d 次以相同参数调用工具 %q，本次调用被跳过。不要反复重读同一目标（若旧结果被压缩，请改用 get_detail 或基于已获取的信息直接收尾输出结论）。", g.total[sig], toolName)), true
}

// recordResult 根据工具返回判定是否发生错误，供累计失败短路消费。
func (g *anomalyGuard) recordResult(toolName, rawArgs, out string, err error) {
	if !isToolCallError(out, err) {
		return
	}
	sig := toolName + "|" + canonicalArgs(rawArgs)
	g.mu.Lock()
	g.fails[sig]++
	g.mu.Unlock()
}

// isToolCallError 判断工具调用是否报错：含 Go error 与工具回注的 tool-error 提醒信封。
func isToolCallError(out string, err error) bool {
	if err != nil {
		return true
	}
	return strings.Contains(out, "【"+plugin.NoteToolError+"】")
}

// canonicalArgs 规范化参数 JSON：解析后重序列化（Go map 序列化键排序确定），
// 消除模型输出键序差异造成的漏检；解析失败原样返回（签名退化为原文比对）。
func canonicalArgs(raw string) string {
	var v any
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		return raw
	}
	b, err := json.Marshal(v)
	if err != nil {
		return raw
	}
	return string(b)
}

// guardedTool 异常守卫装饰器：Invoke 前过守卫，短路时提醒文本作为工具结果回喂。
type guardedTool struct {
	tool.InvokableTool
	name  string
	guard *anomalyGuard
}

func (g *guardedTool) InvokableRun(ctx context.Context, argumentsInJSON string, _ ...tool.Option) (string, error) {
	if nudge, blocked := g.guard.check(ctx, g.name, argumentsInJSON); blocked {
		return nudge, nil
	}
	out, err := g.InvokableTool.InvokableRun(ctx, argumentsInJSON)
	g.guard.recordResult(g.name, argumentsInJSON, out, err)
	return out, err
}

// wrapAnomalyGuard 给整表套循环异常守卫（不可调用或无名字的工具原样透传）。
// 守卫在 LimitCalls 之外层：被拦截的调用不消耗外部工具的调用限额。
// ctx 贯穿 Info 元数据调用（包裹发生在请求路径上）。
func wrapAnomalyGuard(ctx context.Context, guard *anomalyGuard, tools []tool.BaseTool) []tool.BaseTool {
	out := make([]tool.BaseTool, 0, len(tools))
	for _, t := range tools {
		it, ok := t.(tool.InvokableTool)
		if !ok {
			out = append(out, t)
			continue
		}
		info, err := t.Info(ctx)
		if err != nil || info == nil || info.Name == "" {
			out = append(out, t)
			continue
		}
		out = append(out, &guardedTool{InvokableTool: it, name: info.Name, guard: guard})
	}
	return out
}
