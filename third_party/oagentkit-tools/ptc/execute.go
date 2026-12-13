package ptc

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/dop251/goja"
	"github.com/oagentkit/guardx/invoke"
	"github.com/oekit/concurrency/async"
	"github.com/oekit/pkg/errors"
)

// execute 执行一段程序源码的**共同执行面**：语法预检 → 建 VM → 挂绑定 → 跑 → 收口。
//
// # 为什么抽出来（两种执行形态必须共用同一份）
//
// 进程内（本地绑定）与子进程（远程绑定）的差别**只有一处**：绑定调用怎么落到
// 宿主工具上。其余（语法预检、三预算闸、中断驱动、调用形态包装、Promise 收口、
// 错误分类）**逐字相同**。
//
// 若不抽，子进程形态就得把这段复制一遍——那正是「同一机制两份实现 ⇒ 必然漂移」，
// 而漂移出来的往往是**安全语义**（比如子进程版漏了墙钟闸，就成了「看起来更安全
// 的路径反而更不安全」）。
//
// callIt 是唯一的差异点：进程内传 localCaller，子进程传 remoteCaller（远程请求）。
//
// 源码入口（每次编译）与句柄入口（kernel#553，编译一次）共用 executeProgram——
// 差异只在编译这一步落在谁身上。
func execute(
	ctx context.Context,
	program string,
	bindings []Binding,
	timeout time.Duration,
	maxCalls, maxBytes int,
	discover Discoverer,
	stages []invoke.Stage,
	callIt bindingCaller,
	res *Result,
) Result {
	// 语法预检（批三百零七）：先编译后建 VM——语法错误带 goja 行号在 syntax kind 里
	// 如实回包，不烧预算不进 VM（运行期 RunString 的同类错误混在 runtime kind 里
	// 面目不清）。编译产物直接 RunProgram，不二次编译。编译点单源在 Compile
	// （句柄壳值类型，热路径零额外分配），错误文案经 SyntaxError 同形。
	p, cerr := Compile(program)
	if cerr != nil {
		se := new(SyntaxError)
		if !errors.As(cerr, &se) {
			se = &SyntaxError{Err: cerr}
		}
		res.Location = se.Location
		res.Error, res.ErrorKind = se.Error(), ErrorKindSyntax
		return *res
	}
	return executeProgram(ctx, p.prog, bindings, timeout, maxCalls, maxBytes,
		discover, stages, callIt, res)
}

// executeProgram 以**已编译产物**执行的共同执行面（kernel#553）：建 VM →
// 挂绑定 → 跑 → 收口。语法预检已在编译步完成，这里不重复。
func executeProgram(
	ctx context.Context,
	prog *goja.Program,
	bindings []Binding,
	timeout time.Duration,
	maxCalls, maxBytes int,
	discover Discoverer,
	stages []invoke.Stage,
	callIt bindingCaller,
	res *Result,
) Result {
	vm := goja.New()

	// 运行期 ctx：deadline/ctx 取消先断阻塞中的绑定调用（见头注），再 Interrupt 收口。
	runCtx, cancelRun := context.WithCancelCause(ctx)
	defer cancelRun(nil)

	// 中断驱动（goroutine 只管 Interrupt 与 runCtx，不触碰 VM 状态）：deadline/ctx
	// 取消到点即打断运行中的代码；Run 返回即收工。
	//
	// 走 async.GoSafe 而非裸 `go func`：本 goroutine 调 vm.Interrupt，一旦 goja 内部
	// panic，裸 goroutine 的 panic **无法被外层 recover 捕获**，会直接杀掉整个进程
	// （Run 主体自己的 defer 都救不回来）。GoSafe 在 goroutine 内 recover 并交给
	// 全局 PanicHandler 留痕，让「一次坏程序」降级成「一次坏运行」。
	done := make(chan struct{})
	defer close(done)
	async.GoSafeLabeled("ptc.execute.interrupt", func() {
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		select {
		case <-timer.C:
			cancelRun(errDeadline)
			vm.Interrupt(errDeadline)
		case <-ctx.Done():
			werr := errors.Wrap(ctx.Err(), "ptc aborted")
			cancelRun(werr)
			vm.Interrupt(werr)
		case <-done:
		}
	})

	// 绑定面与程序内发现入口的挂载（实现见 binding.go）。
	if mres := mountBindings(vm, bindings, runCtx, res, maxCalls, maxBytes, discover, stages, callIt); mres != nil {
		return *mres
	}

	// async IIFE：同步绑定的 await 全部在 RunProgram 的 job queue 自排内落定；
	// return 值即程序结果（undefined→null）。语法已预检，此处只跑编译产物。
	v, err := vm.RunProgram(prog)
	if err != nil {
		return failFrom(*res, err)
	}
	p, ok := v.Export().(*goja.Promise)
	if !ok {
		// 理论不可达（IIFE 恒返回 Promise）；防御性按坏返回处理。
		res.Error, res.ErrorKind = "程序返回值不是 Promise（IIFE 包装失效）", ErrorKindBadResult
		return *res
	}
	switch p.State() {
	case goja.PromiseStateFulfilled:
		var buf strings.Builder
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false) // 工具输出常含 <>——\u003c 转义是噪音，值面给人看
		if merr := enc.Encode(normalizeValue(p.Result())); merr != nil {
			res.Error, res.ErrorKind = fmt.Sprintf("return 值不可 JSON 序列化: %v", merr), ErrorKindBadResult
			return *res
		}
		res.OK = true
		res.Value = strings.TrimSpace(buf.String())
	case goja.PromiseStateRejected:
		// 归因按**载体身份锚定**（kernel#44/#45/#57 的演进，#67 定形，见
		// rejection.go）：被拒值与最近抛出的载体是**同一个对象**（指针相等）
		// ⇒ 这次拒绝就是那次抛出，分类采信（stage 两类带判定环前缀；toolfail
		// 分类原样透传）；失配 ⇒ 程序捕获后改写/重包过的错误，一律 runtime。
		// 身份比较不进 VM（#67 的根因修复）——旧文本锚定要渲染两侧，而
		// *goja.Object 的 String() 会跑用户 JS：敌意 toString 死循环 ⇒ 收口
		// 无界挂起；墙钟/取消恰在渲染窗口 Interrupt ⇒ panic 被 Run 的 recover
		// 误收成 host_panic，真实分类丢失。
		tr := res.lastThrown
		if tr == nil || tr.kind == "" || !rejectionIsCarrier(p.Result(), tr) {
			// 锚定失配（程序捕获后自己抛的）或无分类（普通绑定失败）⇒ runtime。
			// 文本渲染仍要进 JS（Error 对象的可读文案在 toString 里，Export 折
			// map 会丢），但收在保护下（renderRejection，#67）。
			text, intKind := renderRejection(p.Result())
			if intKind != "" {
				// 渲染被打断：墙钟/取消赢了，结果的主语义是「没跑完」——
				// 归因 deadline/中断，拒绝分类此刻让位。
				res.Error, res.ErrorKind = text, intKind
				return *res
			}
			res.Error, res.ErrorKind = "程序拒绝: "+text, ErrorKindRuntime
		} else if _, prefix := stageOutcome(tr.err); prefix != "" {
			// 判定环的拒绝/故障：前缀只认 *invoke.DenyError（kernel#59）。
			res.Error, res.ErrorKind = fmt.Sprintf("%s: %v", prefix, tr.err), tr.kind
		} else {
			// 已分类但与判定环无关（toolfail 规范失败、自定义 Kind() 拒绝）：
			// 分类照采，前缀不加——归因到判定环会把排障方向引向守卫（kernel#59）。
			res.Error, res.ErrorKind = fmt.Sprintf("%v", tr.err), tr.kind
		}
	default:
		res.Error, res.ErrorKind = "await 永不落定的 Promise（VM 无定时器，绑定均为同步调用）", ErrorKindPending
	}
	return *res
}

// failFrom 执行期错误分类：中断哨兵→预算/超时 kind；ctx 取消→runtime（带原文）；
// 其余 JS 异常→runtime，并尽力带上程序内位置。
func failFrom(res Result, err error) Result {
	switch {
	case errors.Is(err, errDeadline):
		res.Error, res.ErrorKind = errDeadline.Error(), ErrorKindDeadline
	case errors.Is(err, errBudgetCall):
		res.Error, res.ErrorKind = errBudgetCall.Error(), ErrorKindBudgetCalls
	case errors.Is(err, errBudgetByte):
		res.Error, res.ErrorKind = errBudgetByte.Error(), ErrorKindBudgetBytes
	default:
		var intErr *goja.InterruptedError
		if errors.As(err, &intErr) {
			res.Error, res.ErrorKind = fmt.Sprintf("执行被中断: %v", intErr.Value()), ErrorKindRuntime
			return res
		}
		if loc := locationOfException(err, wrapLines); loc.Valid() {
			res.Location = loc
			res.Error = fmt.Sprintf("程序异常%s: %v", describePosition(loc), err)
		} else {
			res.Error = err.Error()
		}
		res.ErrorKind = ErrorKindRuntime
	}
	return res
}
