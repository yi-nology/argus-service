package ptc

import (
	"context"
	"fmt"

	"github.com/dop251/goja"
)

// Program 预编译的 PTC 程序句柄（kernel#553）：同程序重跑免重复编译。
// 值类型零值即「无效句柄」（RunCompiled 按坏输入收敛返回，不 panic）。
//
// # 为什么需要
//
// `Run(ctx, program string, …)` 每次调用都 `goja.Compile` 一遍——对同程序
// 反复执行的宿主（策略脚本逐次判定）是纯重复劳动：基线剖析里 parse/compile
// 占整次执行分配的 ~15–21%（BENCH-BASELINE PTC 段）。编译一次、执行多次是
// 这类负载的标准形态（对照 Go 的 regexp.Compile 与 *regexp.Regexp）。
//
// # 语义边界
//
//   - 句柄**不可变、并发安全**：编译产物 *goja.Program 是只读的，多个 goroutine
//     可同时用一个句柄执行；每次执行仍建**全新 VM**（隔离不变——池化 VM 会开
//     原型污染跨 run 泄漏面，刻意不做）。
//   - 句柄只免**编译**，不免装配：绑定冲突/形态校验/预算闸/中断驱动/收口
//     逐次执行照旧走全套（与 Run 同一执行面）。
//   - 语法错误在 Compile 即报（SyntaxError 带定位），不再拖到执行期。
type Program struct {
	prog *goja.Program
}

// SyntaxError 编译期语法错误（Compile 的返回形态），带程序内定位。
//
// Error() 文案与 Run 的 syntax kind 结果逐字同形（「程序语法错误(pos): 原文」），
// 消费方按文案展示的路径零感知；结构化定位在 Location。
type SyntaxError struct {
	Location Position
	Err      error
}

func (e *SyntaxError) Error() string {
	return fmt.Sprintf("程序语法错误%s: %v", describePosition(e.Location), e.Err)
}

func (e *SyntaxError) Unwrap() error { return e.Err }

// Compile 编译一段 PTC 程序（program 作 async 函数体，顶层 await/return 可用），
// 产出可反复执行的句柄。值类型返回：句柄壳不进堆，热路径零额外分配。
//
// 语法错误返回 *SyntaxError（errors.As 可取定位）；成功句柄的 prog 永非 nil。
// 与 Run 的语法预检同一判据（同一份包裹源码、同一个 goja.Compile），
// 只是把「每次执行的编译」提到「一次编译」——编译点只此一份，
// execute 的源码入口也经此（不为零分配另抄一遍编译逻辑）。
func Compile(program string) (Program, error) {
	// 包裹源码与诊断折算行号必须用与编译**同一份**字符串（wrapLines 见 diagnostic.go）。
	wrapped := wrapProgram(program)
	prog, cerr := goja.Compile(programSourceName, wrapped, false)
	if cerr != nil {
		return Program{}, &SyntaxError{Location: locationOfSyntax(cerr, wrapLines), Err: cerr}
	}
	return Program{prog: prog}, nil
}

// RunCompiled 以预编译句柄执行（kernel#553）：语义与 Run 逐字相同（含全部装配期
// 预检、三预算闸、中断驱动与收口），只省「每次执行的编译」。句柄语义（并发安全、
// 每次执行仍建全新 VM）见 Program。
//
// ⚠️ 与 Run 同为**裸执行入口**：不经 `sandbox` 登记簿，档位下限/预算可兑现性/
// 审批门三层强制同样被跳过——警示与生产路径指引见 Run 的文档。
func RunCompiled(ctx context.Context, p Program, bindings []Binding, opts Options) (res Result) {
	if p.prog == nil {
		res.Error, res.ErrorKind = "预编译句柄无效（零值/Compile 失败的句柄不可执行）", ErrorKindBadResult
		return res
	}
	return runAny(ctx, &p, "", bindings, opts)
}
