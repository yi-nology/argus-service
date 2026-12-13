# AGENTS.md — oagentkit/tools

> 外部工具接入与执行——CLI 编码 agent 统一调用/程序式执行（goja VM + 子进程受控执行）/公开资料检索/git 工作副本沙箱/确定性 SAST 扫描/Shell 命令静态裁决与命令级放行裁决
> module：`github.com/oagentkit/tools` · org：[oagentkit = Open Agent Kit](https://github.com/oagentkit)
> 矩阵分层：**tier 2**（集成层，依赖 tier0/tier1 + 重第三方地板）

## 本仓包含

```
`harness/`    ← 新增（tools#226）：外部 CLI agent 进程事实强判据收尾骨架
                 （超时不是完成/取消不是完成/截断不是完整成功 + 解析失败合成），
                 零重依赖（stdlib + oekit/pkg stringx）；判据以 goagent-runtime
                 externalharness 强口径为准合并
`acpx/`
`websearch/`
`workcopy/`
`sast/`
`bgjob/`      ← 远程后台作业 marker 协议原语（tools#106）
`bashguard/`  ← 自 guardx 迁入（v0.10.0）：Shell 命令静态裁决，依赖 mvdan.cc/sh
                 派发器解包（UnwrapDispatch）单源在 guardx/permgate（tools#241），本包是消费方
`cmdpolicy/`  ← 自 goagent-kernel 迁入（v0.16.0）：命令级放行裁决，事实面即同仓 bashguard
                 空规则集是构造期错误（tools#236），逃逸口 = WithAllowNoRules()
`ptc/`        ← 自 goagent-kernel 迁入（tools#250 / kernel#658）：程序式执行后端——
                 进程内 goja VM（保守 JS 子集 + 三重预算）+ 子进程后端（guardx/wire
                 零泄漏取消 + procx 内存兜底单源），档位词表复用 guardx/sandbox.Level；
                 判定语义与用例逐字随迁（kernel 侧 Experimental、三侧外部消费全零）
`cmd/ptcchild/` ← 跨环境验证夹具：re-exec 子进程形态的可交叉编译入口
                 （随 ptc 迁入，测试用 AGENT_HARNESS_PTC_CHILD_BIN 指给）
```

## 硬规则

### 分层与依赖

- 依赖严格自底向上，**禁止反向依赖**。本仓是 tier 2，只允许依赖 tier ≤ 2 的仓。
- 本仓依赖的矩阵内仓：`guardx`、`textx`、`toolname`（ptc 签名净化单源）、`toolgate`（仅 ptc 的端到端集成测试用——外部测试包 import，生产代码互不依赖）。
  ⚠️ guardx 是 tier 0 零依赖底层（`workcopy`/`sast` 用 `guardx/logredact`），
  本仓 tier 2 —— 依赖方向合法。
- 改 module 路径必须同步：全部 import、go.mod、README 安装行。

### 错误处理

- 错误哨兵一律 Err 前缀 + stdlib 同型 errors（oekit/pkg/errors 与 stdlib 在 New/Is/As/Unwrap 上同型透传，`errors.Is` 跨包判定成立）；本 org 是纯库层、无 HTTP 业务面，**不使用 BizError**（那是 oekit 有 HTTP 出口宿主的错误载体）——需要结构化错误分类时用各包既有分类学（guardx/toolfail.Class、mcpkit ErrorKind），宿主侧 HTTP 层自行对接 oekit/pkg/errors BizError。
- 所有 error 禁止 `_` 忽略。

### 并发安全

- 禁止裸 `go func`：用 `github.com/oekit/concurrency/async` 的 GoSafe 系列（panic 被 recover）。
- 共享状态用 mutex / atomic 保护；包级全局可变状态用 `atomic.Pointer[T]`。

### API 设计

- 函数选项模式命名 `XxxOption`（禁止裸 `Option`，多包 co-import 会冲突）。
- 导出符号 PascalCase + godoc 注释；包文档放 `doc.go`。

### 日志

- 日志走 `oekit/logx`，组件 logger 用 `logx.Delegating("oagentkit-tools")`。
- 子进程输出落日志前过 `guardx/logredact` —— 外部 CLI 的输出不可信。

### 发版顺序

本仓的 `CHANGELOG.md` 由 `matrix-tools/scripts/gen_changelogs.py` 从 git 历史生成，
**不要手改**。发版顺序的**单一副本**见 org 规则仓
[CONTRIBUTING §发版](https://github.com/oagentkit/.github/blob/main/CONTRIBUTING.md#发版)：
**预写待发版段 → 提交 CHANGELOG.md → 在那个提交上打 annotated tag**。
tag 必须落在 CHANGELOG 提交**之后** —— 下游 `go get` 拿到的是 tag 快照，
快照里的 CHANGELOG.md 若缺自己那一段，发布说明就是残缺的。

⚠️ 无参重生成 CHANGELOG 会**吞掉待发版段**：生成器只按已存在的 tag 切段，
`--next-version` 是唯一能产出待发版段的开关。**预写之后、打 tag 之前，
不要跑无参重生成。**

打 tag 前自检依赖地板：内部 `require` 要钉在**打 tag 那一刻**各依赖仓的最新 tag
（`matrix-tools/scripts/verify_tag_floor.py`）。本仓已有 1 个 CHANGELOG-at-tag 欠账
（`tools@v0.10.0`）—— **反面例子，不是范例**。

## 仓特有纪律

- **CLI 编码 agent 调用必须隔离环境**（用 `pkg/procx.ChildEnv` 构造最小环境），
  不得继承完整宿主环境 —— 凭据泄漏面。
- `workcopy` 的 git 操作必须限制在沙箱目录内，`EnsureMergeBase` 失败要显式报错，
  不得跳过继续。
- SAST 扫描是**确定性前置扫描**，不执行被扫代码。
- **派发器解包不得第二份实现**（tools#241）：词法面单源在 `guardx/permgate`的
  `UnwrapDispatch`——本仓 `bashguard.UnwrapDispatch` 是**薄转发**。两份实现必然漂，
  漂的那份决定门禁拦什么（前缀派发链与「选项间夹裸 operand」曾只在 bashguard
  侧有 ⇒ permgate 的 deny 看不见 `sudo bash -c 'rm -rf /'` 的内层段，allow 规则
  却按整段前缀命中放行）。依赖方向使单源只能落在 guardx：tools 反向依赖
  guardx（tier 2 → tier 0），guardx 不得 import tools。
- **判据的「没配」不许静默**（tools#236）：`cmdpolicy.New` 对空规则集 fail-fast
  ——零规则时判定面对一切命令放行、样例自检也空转通过 ⇒ 整包静默 no-op 且默认
  fail-open，而规则集多来自 yaml/配置加载（上游解析抖动 ⇒ 「配置不可见地变成
  没配」）。确有「先建空策略后填充」场景的宿主显式传 `WithAllowNoRules()`。

## 明确不属于本仓的

| 能力 | 归属 |
|---|---|
| 文本/差异/会话/报告 | `github.com/oagentkit/textx` |
| 事件总线/流控/子进程/热插拔/钩子 | `github.com/oagentkit/runtime` |
| 脱敏/出口围栏/权限/沙箱解析/审计 | `github.com/oagentkit/guardx` |
| DB 队列与选主 | `github.com/oagentkit/queue` |
| 通用 errors/stringx/encoding/mathx | `github.com/oekit/pkg` |
| goroutine 池/单飞/重试/令牌桶 | `github.com/oekit/concurrency` |
