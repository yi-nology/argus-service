// 派发器解包（tools#183）——**消费方**（guardx#241）。
//
// # 单源位置（#241）
//
// 本文件此前是「解包语义单源」的**声明方**（自述「段级消费方统一改用本函数」），
// 但那份声明与依赖方向矛盾：tools 反向依赖 guardx（tier 2 → tier 0），
// guardx **不可能** import tools ⇒ guardx/permgate 侧自持了另一套实现。
//
// 两套实现随后漂成了两个覆盖面：前缀派发链（env / sudo / nohup / setsid）与
// 「选项间夹裸 operand」（bash --rcfile x -c 'cmd'）**只在 bashguard 侧有**。
// 后果是同一条 sudo bash -c 'rm -rf /'：bashguard 能解到内层、permgate 不解
// ⇒ deny 规则 rm-rf 前缀不命中，而 allow 规则 sudo 前缀命中放行——**漂的那份
// 决定了门禁拦什么**。
//
// #241 起单源落在 guardx/permgate（tier 0 基础层，依赖方向唯一可行处），
// 本包改为**消费方**：UnwrapDispatch 是薄转发，实现不再自持一份。
// 迁移前后本包的判定行为逐字不变——由 dispatch_test.go 的历史形态对拍钉住。
package bashguard

import "github.com/oagentkit/guardx/permgate"

// MaxDispatchDepth 派发器递归解包深度上限（tools#183）：防 eval eval eval …
// 病态嵌套的递归失控。**3 层**沿用既有上限——远超真实命令形态。
// 到限后剩余段保持原样返回、不再下钻：deny/ask 侧整段命中语义不依赖解包，
// allow 侧恒失配兜底——两个方向都停在保守侧。
//
// 单源在 guardx/permgate（#241）；本常量是转发，供既有调用方沿用。
const MaxDispatchDepth = permgate.MaxDispatchDepth

// UnwrapDispatch 统一派发器解包（tools#183）：把命令按 shell 复合操作符拆段，
// 并对每段递归解包派发器，返回**全部段**——原段原样保留，派发器脚本体剥对称
// 引号后作为独立段并入。
//
// # 单源位置（#241）
//
// 实现单源在 guardx/permgate（tier 0 基础层）：本函数是**薄转发**，不再自持
// 一份实现。guardx/permgate 与本包共用同一份 ⇒ 两处段面对同一批命令给出
// 同一批段（此前两份漂成了不同覆盖面，漂的那份决定了门禁拦什么）。
//
// # 覆盖形态
//
//   - eval 派发器：eval 'cmd …'——eval 的操作数整体是运行期真实执行的命令
//     行（POSIX 把全部参数空格拼接后求值）；
//   - shell 派发器：[path/]sh|bash|zsh|dash|ksh + 选项簇 + 含 c 的选项
//     （-c / -lc / -ec 等）——**选项间夹裸 operand 不卡壳**
//     （bash --rcfile x -c 'cmd' 的 rcfile 路径是 bash 的 operand，
//     选项簇照常扫到含 c 的旗标、其后 token 即脚本体）；
//   - 前缀派发器链：env / sudo / nohup / setsid（env FOO=1 bash -c …、
//     sudo -u nobody bash -c …）——前缀自身不执行内核、只修饰执行环境，
//     剥到内核派发器再解；
//   - 前导环境赋值：FOO=1 bash -c 'cmd'。
//
// # 返回形态与消费纪律
//
// 复合操作符（; &（含 && 的两个 & 各自触发）| || 换行）拆段：引号内
// （'…' / "…"，反斜杠转义）不拆、引号外未转义 \x 按字面保留。段集消费的两个
// 方向都取保守侧：deny/ask「任一段命中即拦/即问」（多段只多拦）；allow「每段
// 命中才放行」（多段只更严）。解包只可能**多并段**（原段恒保留），两个方向
// 都不会因解包放松。
//
// # 深度上限
//
// 递归解包上限 MaxDispatchDepth=3：eval eval eval eval 'x' 在第 3 层解包后
// 剩余段保持原样（返回值含各层原段与解包层，最内层不再下钻）。
//
// # 词法边界
//
// 本函数是**词法面**单源，不做完整 shell 解析——命令替换 $(…)、未引号 heredoc
// 体、$'…' 等 AST 形态归 Analyze 的判定面（其只读/不可逆两档对派发器载荷另有
// 内核兜底）。引号成组的 token 不会被误认派发器头；解不开的形态一律原样保留。
func UnwrapDispatch(cmd string) []string {
	return permgate.UnwrapDispatch(cmd)
}
