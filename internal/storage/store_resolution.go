// store_resolution.go —— 建议采纳回流（G3）处置归因写面：自动归因、人工归因、
// 轮次收尾对齐与读侧计数。转发壳在本文件，包级实现见 store_resolution_impl.go。
//
// 三者正交（FindingPrint 列）：Status（治理：是否还上报）、Staleness（新鲜度：
// 本轮复现与否）、Resolution（处置归因：谁把它当「解决了/忽略了」）。本文件只写
// Resolution，不动前两者。
package storage

import "context"

// Resolution 词表（G3 处置归因；FindingPrint.Resolution 列取值）。
// ""（未处置）是零值，不设常量（与 ReplyState 纪律一致）。
const (
	// ResolutionAddressed 已修复/被采纳。自动归因是保守推断（文件被改过 +
	// 本轮未复现），不是「已修复」的证明——语义边界见 markPrintsAddressed。
	ResolutionAddressed = "addressed"
	// ResolutionIgnored 明确忽略（人工显式标记）。
	ResolutionIgnored = "ignored"
)

// ResolutionCounts 仓内处置归因计数（/findings 读面 counts 用）。
type ResolutionCounts struct {
	Addressed int64 `json:"addressed"`
	Ignored   int64 `json:"ignored"`
	// Pending 跨推送生命周期（G1）增量段：staleness=stale 且尚未处置
	// （resolution 为空）的历史意见数——代码已变动、既没归因修复也没忽略。
	Pending int64 `json:"pending"`
}

// MarkPrintsAddressed 建议采纳回流（G3）批量自动归因：把
// status=open AND staleness=stale AND file IN files 且尚未人工处置（resolution=""
// 的行归因 resolution=addressed，返回命中行数。
//
// 语义（刻意保守——「未复现」不等于「已修复」）：files 是**本轮相对上次改动过
// 的文件集**；旧意见所在文件被改过、且该意见本轮未复现 ⇒ 大概率意见被采纳/
// 修复。这是确定性归因（不走 LLM），漏归因可接受、误归因不可接受：
//   - 只动 resolution 为空的行——人工显式归因（ignored/addressed）优先；
//   - 不动 suppressed（治理结论）与 staleness=open（本轮还复现着）的行；
//   - 复现 + 曾 addressed 的行保留归因（复发信号留给人工解读，不自动回滚）。
//
// headSHA 是归因轮次的 head（签名保留供调用方对账/未来审计落痕；当前判据
// 不依赖它——staleness=stale 已隐含「本轮未复现」）。
func (s *Store) MarkPrintsAddressed(ctx context.Context, platform, owner, repo, number, headSHA string,
	files []string) (int64, error) {
	return markPrintsAddressed(s, ctx, platform, owner, repo, number, headSHA, files)
}

// MarkPrintIgnored 人工显式归因「忽略」：指纹短码前缀解析后置 resolution=ignored。
// 短码解析走 ResolvePrintRecord 的纪律（hex 白名单 / 本 PR 内歧义不猜 / 别名二跳
// 回规范行）——错误归因比不归因难回滚，宁可返回 matched=false 由调用方提示。
// 显式人工归因覆盖既有 resolution（人工优先于自动归因）。
func (s *Store) MarkPrintIgnored(ctx context.Context, platform, owner, repo, number, prefix string) (bool, error) {
	return markPrintResolution(s, ctx, platform, owner, repo, number, prefix, ResolutionIgnored)
}

// MarkPrintAddressedManual 人工显式归因「已修复/采纳」：同 MarkPrintIgnored 的
// 短码解析纪律，置 resolution=addressed（区别于自动归因：人工结论无保守推断）。
func (s *Store) MarkPrintAddressedManual(ctx context.Context, platform, owner, repo, number, prefix string) (bool, error) {
	return markPrintResolution(s, ctx, platform, owner, repo, number, prefix, ResolutionAddressed)
}

// ReconcileAfterRound 一轮审查收尾的处置归因触发点（G3，Merger alignStaleness
// 之后调用）：对「本轮未复现（stale）」的历史意见，按本轮改动过的文件集归因
// addressed。
//
// changedFiles 语义：
//   - != nil：调用方拿到了真实改动集（provider.CompareCommits(prevHeadSHA,
//     currHeadSHA) 的 Files 或 diffprep），按它归因（空切片 = 确知没改，归因 0 条）；
//   - == nil：拿不到真实 diff 文件集的**保守退化**——只把「本轮 findings 出现过
//     的文件」当改动集（anchor_sha=currHeadSHA 且 staleness=open 的行的 file 集，
//     即 alignStaleness 刚刷的本轮复现行）。局限：改了但本轮零意见的文件不在
//     集合里，其上的 stale 行不会被归因——漏归因可接受，误归因不可接受。
//
// prevHeadSHA 不进判据（真实改动集由 changedFiles 承载，退化版不猜区间），
// 签名保留供调用方对账；currHeadSHA 是归因轮锚点，退化版用它定位本轮复现行。
func (s *Store) ReconcileAfterRound(ctx context.Context, platform, owner, repo, number, prevHeadSHA, currHeadSHA string,
	changedFiles []string) (int64, error) {
	return reconcileAfterRound(s, ctx, platform, owner, repo, number, prevHeadSHA, currHeadSHA, changedFiles)
}

// PrintResolutionCounts 仓内 addressed/ignored 计数（跨 PR，与 PrintRepoSummary
// 同作用域；/findings 的 counts 透出用）。
func (s *Store) PrintResolutionCounts(ctx context.Context, platform, owner, repo string) (ResolutionCounts, error) {
	return printResolutionCounts(s, ctx, platform, owner, repo)
}

// PrintResolutionCountsForPR 单 PR 的 addressed/ignored/pending 计数（#305）：
// 报告「上次审查后」增量段按当前 PR 统计，避免全仓跨 PR 累计与文案矛盾。
// number 为空返回零值（无 PR 坐标的任务不渲染该段）。
func (s *Store) PrintResolutionCountsForPR(ctx context.Context, platform, owner, repo, number string) (ResolutionCounts, error) {
	return printResolutionCountsForPR(s, ctx, platform, owner, repo, number)
}
