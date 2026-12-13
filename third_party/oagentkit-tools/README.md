# tools

外部工具接入——CLI 编码 agent 统一调用/公开资料检索/git 工作副本沙箱/确定性 SAST 扫描/Shell 命令静态裁决 —— oagentkit 模块矩阵 **tier 2**（集成层，依赖 tier0/tier1 + 重第三方地板）。

```
go get github.com/oagentkit/tools
```

| 包 | 职责 |
|---|---|
| `acpx` | CLI 编码 agent 统一调用（claude / codex / gemini / kimi / mcode 等） |
| `websearch` | 公开资料检索抽象，接口可插拔（缺省 SearXNG 自建实例） |
| `workcopy` | Git 工作副本沙箱：隔离环境 + merge-base 校验 |
| `sast` | 确定性 SAST 前置扫描（不执行被扫代码） |
| `bashguard` | Shell 命令静态风险裁决（自 `guardx/bashguard` 迁入 v0.10.0）：经真 shell AST 判定只读性，**不执行命令**。派发器解包（`UnwrapDispatch`）的词法面单源已归位 `guardx/permgate`（#241）——本包是**消费方**，不再自持实现 |
| `cmdpolicy` | 命令级放行裁决：把判定面从「工具调用」向下延伸到工具**内部实际执行的那条命令**——**前缀 token 规则**（先分词再比 token，不随引号/转义/空白漂移）+ **三态裁决**（allow / prompt / forbidden）+ **规则自带样例**（加载期用真实判定路径自检，不一致即报错——「从没见过它触发的规则等于没有规则」的机器化）。冲突口径确定：前缀更长者胜 → 同长度取更严 → 同档取名字字典序最小。事实面走同仓 `bashguard`（真 shell AST：全调用集与全重定向集的结构化输出），本仓不维护第二份 shell 解析；分词面走 `oekit/pkg/shellx`（口径归上游一处）。**空规则集是构造期错误**（#236）：零规则时判定面对一切命令放行、样例自检也空转通过 ⇒ 整包静默 no-op 且默认 fail-open；确有「先建空策略后填充」场景的宿主显式传 `cmdpolicy.WithAllowNoRules()` 逃逸口（**BREAKING**：既有调用方若传空规则集，从「静默全 allow」变成「构造报错」） |
| `bgjob` | 远程后台作业 marker 协议原语：经宿主既有 SSH 会话起脱离会话的长任务，退出码 marker 探测（running/finished+退出码）与就地收尾（RUNNING 拒清、REMOVED 自证） |
| `ptc` | 程序式执行后端（自 goagent-kernel 迁入，tools#250 / kernel#658）：进程内 goja VM（保守 JS 子集、能力只来自 bindings、三重预算替代 OS 沙盘）+ 子进程后端（`guardx/wire` 帧协议零泄漏取消、`guardx/sandbox` 档位词表、`oekit/pkg/procx` 内存兜底单源）；渐进披露的调用形态经 `toolname` 净化单源派生（`SignatureOf`），两类失败二分（在目录未取回=可恢复 / 不在目录=不可恢复）在绑定层判；判定语义与用例逐字随迁（kernel#658 目的地修正案：guardx 零第三方门禁否决 goja，bashguard 先例归本仓） |

**bashguard 作为命令黑名单判定底座**（oagentkit/tools#38）：下游自持正则黑名单
（`rm -rf` / `mkfs` / `shutdown` 一族的整串锚点）会把**引号内的字面量**误杀
（实弹：`grep -iE 'sleep|shutdown'` 被整串锚点判定为含 shutdown，两轮全量评测
连环失败）；AST 判定不会把引号内字面量当命令名，新增危险命令是**表驱动数据
变更**而非正则修炼（`Table.Destructive` 三判据：恒不可逆命令 / 危险 flag / 危险
参数前缀，「多报不漏报」哲学）。迁移建议：`bashguard.Analyze` 的
`Decision.Destructive` 作底座，下游补充规则以追加策略表/复核 `AllCalls`
（全 AST 调用集）的方式叠加，正则族逐步退役。

## 派发器解包词法面单源（#241）

「shell 复合命令拆段 + 派发器解包」这段词法语义此前在**两个仓各有一份实现**：
本仓 `bashguard` 一套（词素）、`guardx/permgate` 一套（正则）——两份漂成了两个
覆盖面：前缀派发链（`env`/`sudo`/`nohup`/`setsid`）与「选项间夹裸 operand」
（`bash --rcfile x -c 'cmd'`）**只在 bashguard 侧有**。

后果是同一条 `sudo bash -c 'rm -rf /'`：内层 `rm` 段在 permgate 的段面不可见 ⇒
deny 规则 `rm-rf` 前缀落空，而 allow 规则 `sudo` 前缀按整段前缀命中放行——**漂的
那份决定了门禁拦什么**。

单源落在 `guardx/permgate`（tier 0 基础层）：依赖方向唯一可行处——tools 反向
依赖 guardx（tier 2 → tier 0），guardx **不可能** import tools ⇒ 「单源在
tools/bashguard」不成立。本仓 `bashguard.UnwrapDispatch` 改为**薄转发**，
迁移前后本仓判定行为逐字不变（由 `bashguard/dispatch_test.go` 的历史形态对拍
钉住），两处段面对同一批命令给出同一批段。

## 定位

**tier 2** — 集成层，依赖 tier0/tier1 + 重第三方地板。

- 本仓依赖的矩阵内仓：`guardx`、`textx`、`toolname`、`toolgate`（仅 ptc 集成测试）。

## 外部依赖地板

- `github.com/cloudwego/eino`
- `mvdan.cc/sh/v3`

## 与 oekit 的关系

本矩阵（oagentkit，Agent/LLM 编排工具链）**依赖** oekit（Open Easy Kit，Go 微服务工具链）：
`oekit/pkg` / `oekit/concurrency` / `oekit/logx` 等。oekit 是另一套独立矩阵，不是子品牌。

## 开发

```bash
go test ./... -race
go vet ./...
gofmt -l .
```

规范见 [AGENTS.md](AGENTS.md)。

## License

MIT
- **CLI 编码 agent 调用必须隔离环境**（用 `pkg/procx.ChildEnv` 构造最小环境），
  不得继承完整宿主环境 —— 凭据泄漏面。
- `workcopy` 的 git 操作必须限制在沙箱目录内，`EnsureMergeBase` 失败要显式报错，
  不得跳过继续。
- SAST 扫描是**确定性前置扫描**，不执行被扫代码。