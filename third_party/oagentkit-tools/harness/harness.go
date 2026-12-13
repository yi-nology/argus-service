// Package harness —— 外部 CLI agent 执行的**进程事实强判据**收尾骨架
// （tools#226 下沉件）。
//
// 任何宿主托管外部 CLI agent 都要面对同一组不可协商的收尾判据：
//
//	超时不是完成；取消不是完成；截断不是完整成功。
//
// 解析层（协议解析、结果抽取）归各家适配器；本包只承载「解析草稿 +
// 进程事实 → 最终收尾」的判定内核——超时/取消一律打回 partial（超时前
// 可能已产出部分结果，完整性独立于生命周期）、截断把 full 降级 partial、
// 解析失败按进程事实合成最小结果（「解析不了」与「执行失败」是两件事，
// 而两者都不能写成完整成功）。
//
// 判据以 goagent-runtime externalharness 的强口径为准合并（该口径在
// 外部执行矩阵中验证最久）；acpx 流式面的收尾（transcript 对账守门 +
// 流错误如实上抛）是**另一个消费表面**——流式宿主在自己的 finalize
// 出口消费本包的 Facts/合成件，不共用「整段草稿覆盖」入口。
//
// 词表是骨架自有词（Lifecycle/Completeness 常量），宿主一行映射到自家
// 契约词——骨架不背宿主的词表冻结承诺。
//
// 生命周期: Experimental（新立包，消费方打磨后随家族纪律定级）。
package harness

import (
	"strings"

	"github.com/oekit/pkg/stringx"
)

// Lifecycle 结果生命周期（骨架词表）。
const (
	LifecycleCompleted = "completed"
	LifecycleFailed    = "failed"
	LifecycleTimeout   = "timeout"
	LifecycleCancelled = "cancelled"
)

// Completeness 完整性（与生命周期正交：超时前的部分产出 = 超时 + partial）。
const (
	CompletenessFull    = "full"
	CompletenessPartial = "partial"
)

// Facts 进程事实（采集面：宿主从进程托管层取，本包不解释来源）。
type Facts struct {
	// TimedOut / Cancelled 进程被超时收刀 / 被取消。
	TimedOut  bool
	Cancelled bool
	// ExitCode 退出码；<0 = 产不出退出码（进程启动/托管失败）。
	ExitCode int
	// StdoutTruncated / StderrTruncated 输出流被采集上限截断。
	StdoutTruncated bool
	StderrTruncated bool
	// Stderr 标准错误尾部取样来源（码点对齐截断在本包内做）。
	Stderr string
}

// Truncated 任一输出流被截断。
func (f Facts) Truncated() bool {
	return f.StdoutTruncated || f.StderrTruncated
}

// StartupFailed 启动/托管失败判据：产不出退出码，且不是超时/取消收的刀
// ——这是宿主侧基础设施故障，宿主应按 error 上抛，不伪造 failed 结果。
func (f Facts) StartupFailed() bool {
	return f.ExitCode < 0 && !f.TimedOut && !f.Cancelled
}

// Draft 适配器解析出的结果草稿中**受本包判据管辖的字段视图**。宿主的
// 结果结构里不受管辖的字段（外部会话标识、用量、产物……）自行持有，
// 判据覆盖后把草稿四字段回写即可。
type Draft struct {
	Lifecycle    string
	Completeness string
	Reason       string
	Missing      []string
}

// ApplyProcessFacts 用进程事实覆盖解析草稿——三条不可协商：
// 超时不是完成、取消不是完成、截断不是完整成功。
//
// 超时/取消前可能已产出部分结果 ⇒ 一律 partial + 缺失面，不能把「没跑完」
// 写成 full；解析出的摘要类内容在非完成态保留，生命周期与完整性以进程
// 事实为准（草稿的 Reason 在截断非完成态追加说明）。
func ApplyProcessFacts(f Facts, d Draft) Draft {
	switch {
	case f.TimedOut:
		reason := JoinReason("执行超时", Tail(f.Stderr, 512))
		out := Draft{
			Lifecycle:    LifecycleTimeout,
			Completeness: CompletenessPartial,
			Reason:       reason,
			Missing:      appendIfAbsent(d.Missing, "执行超时：请求范围内的工作未完成"),
		}
		return out
	case f.Cancelled:
		reason := JoinReason("执行被取消", Tail(f.Stderr, 512))
		out := Draft{
			Lifecycle:    LifecycleCancelled,
			Completeness: CompletenessPartial,
			Reason:       reason,
			Missing:      appendIfAbsent(d.Missing, "执行被取消：请求范围内的工作未完成"),
		}
		return out
	}
	if !f.Truncated() {
		return d
	}
	if d.Lifecycle == LifecycleCompleted {
		d.Completeness = CompletenessPartial
		d.Missing = appendIfAbsent(d.Missing, "stdout/stderr 截断（采集上限）")
		return d
	}
	d.Reason = JoinReason(d.Reason, "输出被截断")
	return d
}

// Synthesize 在输出不可解析时按进程事实合成一份最小结果。
//
// 协议解析失败 ⇒ 产出内容不可知 ⇒ 一律 partial + 显式缺失面，不报 full
// （「不知道产出是否完整」更不能写成完整成功）。失败原因拼接解析错误与
// stderr 尾部取样；都没有时落「外部执行失败（无输出）」。
func Synthesize(f Facts, parseErrReason string) Draft {
	reason := JoinReason(parseErrReason, Tail(f.Stderr, 512))
	if strings.TrimSpace(reason) == "" {
		reason = "外部执行失败（无输出）"
	}
	out := Draft{
		Lifecycle:    LifecycleFailed,
		Completeness: CompletenessPartial,
		Reason:       reason,
		Missing:      []string{"输出协议无法解析：无法确认执行产出是否完整"},
	}
	switch {
	case f.TimedOut:
		out.Lifecycle = LifecycleTimeout
		out.Missing = appendIfAbsent(out.Missing, "执行超时：请求范围内的工作未完成")
	case f.Cancelled:
		out.Lifecycle = LifecycleCancelled
		out.Missing = appendIfAbsent(out.Missing, "执行被取消：请求范围内的工作未完成")
	}
	return out
}

// JoinReason 拼接原因段（跳过空段，"；" 连接）。
func JoinReason(parts ...string) string {
	kept := make([]string, 0, len(parts))
	for _, part := range parts {
		if s := strings.TrimSpace(part); s != "" {
			kept = append(kept, s)
		}
	}
	return strings.Join(kept, "；")
}

// Tail 取 stderr 尾部做人读原因（限长，码点对齐——外部执行体的原始字节
// 流按字节切会腰斩中文，非法 UTF-8 进 Reason 后下游序列化出替换符，样本
// 不可读、不可 grep）。判据单源 stringx.TruncTailBytes。
func Tail(s string, limit int) string {
	s = strings.TrimSpace(s)
	if len(s) <= limit {
		return s
	}
	out, _ := stringx.TruncTailBytes(s, limit)
	return "…" + out
}

func appendIfAbsent(items []string, item string) []string {
	for _, existing := range items {
		if existing == item {
			return items
		}
	}
	return append(items, item)
}
