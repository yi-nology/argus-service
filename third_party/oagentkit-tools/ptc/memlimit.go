package ptc

import (
	"context"
	"fmt"

	"github.com/oekit/pkg/errors"
	"github.com/oekit/pkg/procx"
)

// ErrMemoryLimitUnsupported 本环境无法施加内存上限。
//
// 它是**独立**于「执行域异常终止」的一类失败：前者是「这个环境做不到」
// （宿主该换环境或降要求），后者是「执行域中途没了」（可能是兜底生效了）。
// 合成一类的话，宿主只能一律当故障处理。
var ErrMemoryLimitUnsupported = errors.New("ptc: 本环境无法施加内存上限")

// MemoryLimitSupported 报告**当前环境**能否施加内存上限（cgroup v2 的 memory.max）。
//
// 它是**探测**出来的，不是按平台猜的：同一个 Linux 机器，有 cgroup v2 且可写的
// 就能；容器里没委派 memory 控制器就不能；非 Linux 一律不能。
//
// # 宿主为什么需要它
//
// 宿主要做「档位登记」——它得知道**当前环境**这个后端兜不兜得住，
// 否则会在登记簿里选中一个兜不住的后端，然后在运行期收到
// 「选了它却用不了」这种最难排查的失败。
//
// 这与「按平台猜」的写法的差别是实测出来的：同一台 Linux 机器，
// 换个容器跑（有没有委派 memory 控制器）结论就不同。
func MemoryLimitSupported() bool { return memLimitSupported() }

// memCgroup 一次执行专用的内存闸（建 → attach → release 的统一形状）。
//
// 为什么是接口而不是直接用上游结构体：调用方（subprocess.go 的 run 流程）要
// 在「不要求上限」时拿到一个**什么都不做的闸**而不是 nil——形状统一，
// 「某条路径忘了判空 ⇒ 闸被漏回收」的夹缝就不存在。接口同时是测试缝：
// fakeCgroup 替身借它构造「建不出 / attach 失败」这些开发机走不到的分支。
type memCgroup interface {
	// attach 把子进程放进这个闸。必须在子进程开始跑程序之前调用。
	attach(pid int) error
	// release 回收闸（子进程已退出后调用）。
	release()
}

// newMemCgroup 建一个带内存上限的执行环境。
//
// 机制单源在上游 `oekit/pkg/procx.MemGroup`（pkg#359）：cgroup v2
// memory.max + **memory.swap.max=0 封换出**（只限物理内存会被换页规避——
// 兜底变成「限了但不响」，这是本仓旧自建版缺的一条真实安全洞）+
// 页对齐回读核对（写不进/回读不符即拒绝，不留「看起来设置了」的半截兑现）+
// systemd 委托环境下的建组舞蹈 + 递归清理轮询。
//
// 平台差异也归上游处理：非 Linux / cgroup v1 / 无权限 ⇒ 包装
// procx.ErrMemLimitUnsupported；这里桥接回本包哨兵 ErrMemoryLimitUnsupported
// （宿主判的是本包哨兵，上游哨兵的拼写变化不外溢）。
func newMemCgroup(maxMemory int64) (memCgroup, error) {
	if maxMemory <= 0 || maxMemory > 1<<62 {
		return nil, fmt.Errorf("ptc: 内存上限须为正数且不超过 2^62（实得 %d）", maxMemory)
	}
	g, err := procx.NewMemGroup(maxMemory)
	if err != nil {
		// 建组失败对宿主**一律归哨兵**（旧自建实现同口径）：无 cgroup v2、
		// 无写权限（容器里 mkdir 被拒）、委托建组失败……这些对调用方是同一件事
		// ——「本环境无法施加内存上限」，宿主据此 fail-closed 不选这个后端。
		// 上游把「平台不支持」与「权限不足」分成两类哨兵/裸错，那是它的分类学；
		// 跨过模块边界后分类学不外溢，procx 的具体原因保留在消息里供诊断。
		return nil, fmt.Errorf("%w：%v", ErrMemoryLimitUnsupported, err)
	}
	return &procxMemCgroup{g: g}, nil
}

// procxMemCgroup procx.MemGroup 的 memCgroup 适配。
//
// release 不接运行 ctx：回收必须发生（运行 ctx 可能已取消——正是取消路径
// 上才最需要把 cgroup 删干净），故用脱离取消的背景 ctx 交给上游的
// 取消感知轮询。
type procxMemCgroup struct {
	g *procx.MemGroup
}

func (c *procxMemCgroup) attach(pid int) error {
	return c.g.Attach(pid)
}

func (c *procxMemCgroup) release() {
	_ = c.g.Close(context.WithoutCancel(context.Background()))
}

// memLimitSupported 报告当前环境能否施加内存上限。
//
// 上游 MemoryLimitCapable 是实打实的探测：建一个探针组、写一次 memory.max、
// 回读核对、清掉——与本包旧自建探测同口径（探测组规模不同：上游 1GB、
// 本包旧版 1MB，写上限不涉及真实分配，无差别）。
func memLimitSupported() bool {
	return procx.MemoryLimitCapable() == nil
}

// newMemCgroupFn 建一个带内存上限的执行环境的构造入口。
//
// 它是**变量**而非函数，好让测试能替换它（平台相关路径在当前环境常常不可用：
// macOS 没有 cgroup、容器里 cgroup 只读——那些环境里「建不出 cgroup」
// 这条分支根本走不到，不注入就测不到）。
//
// 生产路径**不替换**它——它就是 procx 适配本身。
var newMemCgroupFn = newMemCgroup
