# 控制台审查问答工作台（/assistant 重构）设计

日期：2026-12-01 · 落地版本：后端 v9.5.0 + 前端 v9.5.0（**适用于 v9.5.0+**；当前主干 v10.0.1） · 状态：已拍板（B 档前后端联动）

> 本文「版本目标」是落地点标记——v10.0.0 后 /assistant 已叠加工作台收口与渲染图
> 对齐（见 CHANGELOG），按本文实现细节对照时以主干代码为准。

## 背景与问题

现有 `/assistant` 页（v8.7.0 形态）易用性差，实测确认四类问题：

1. **选目标过重**：6 个表单控件占顶部两行（含 admin 的「从平台拉取」登记按钮混入问答页）；
   选完目标却看不到该 PR 是否有报告/裁决，只能盲问。
2. **排版失衡**：空态建议卡竖排三条挤左侧，右侧大片空白；聊天区固定 `minHeight:460`
   挤在 `.page` 竖排骨架里，输入框经常溢出首屏。
3. **会话浪费**：后端 `qa_sessions` 底座已支持多轮历史+摘要压实+乐观锁，但 HTTP `/ask`
   是无状态单轮整段返回；页面刷新即丢会话。
4. **等待无信息**：深度追问（ReAct 调工具查 diff/源码，5–25s）只有打点动效。

## 拍板决策（对话确认）

| 决策点 | 结论 |
|---|---|
| 改动范围 | B：前后端联动升级 |
| 心智模型 | A：以「PR 审查上下文」为中心的协作工作台 |
| 会话归属 | A：按「登录用户 × PR」隔离（与 PR 评论区 @argus 会话互不相通） |
| 过程呈现 | A：完整过程流式呈现（SSE：工具取证 + 正文逐字 + 停止生成） |
| 页面形态 | 方案一：三栏工作台（PR 列表 / 对话流 / 审查上下文面板） |

## 页面设计（前端 argus-frontend）

### 骨架

```
/assistant（全高三栏，摆脱 .page 竖排骨架；暗色跟随系统）
┌─────────────┬──────────────────────────────┬───────────────────┐
│ PRListPanel │ ChatPanel                    │ ContextPanel      │
│ (260px)     │ (flex:1，独立滚动)            │ (300px，可折叠)    │
│ 🔍 搜索/粘贴 │ PR 头部条 + 消息流 + 取证折叠  │ 📋 审查结论卡       │
│ PR 行: #+仓库│ [停止生成]（流式中）          │ 🐛 高危意见卡       │
│ +裁决徽章    │ 输入框钉底 + chips            │ 🚦 合并资格门卡     │
│ [手动输坐标] │ [清空会话]                    │ 📄 报告全文弹窗     │
└─────────────┴──────────────────────────────┴───────────────────┘
```

### 左栏 PRListPanel
- 数据源 `GET /tasks`（limit 30，已有），行 = `owner/repo#number + 裁决徽章`；
  顶部搜索框支持文字过滤与**粘贴 `owner/repo#12` 直接定位**。
- 选中 PR = URL 状态（既有深链参数 platform/owner/repo/number 继续生效）。
- 「从平台拉取」从本页移除（登记能力只在任务发起表单/平台账户页）；手动输入坐标
  收成左栏底部小按钮弹 Modal，覆盖「PR 尚未审查过就想问」的边角场景。

### 中栏 ChatPanel
- 全高独立滚动，输入框钉底；流式中输入框变「停止生成」（AbortController → 服务端 ctx 取消）。
- 取证过程 TraceBlock：流式工具事件实时渲染（工具名+耗时+错误），回答完成后自动折叠
  为一行摘要（「3 次取证 · 8.2s」），可展开回看；历史轮只存问答文本，取证过程仅当前会话内存可见。
- 会话恢复：切换 PR 先 `GET /ask/history` 回灌历史；「清空会话」= 确认 + `POST /ask/session/clear`（真删）。
- 空态：未选 PR →「从左侧选择一个 PR 开始」；已选无历史 → 横排 chips（3 个常用问题）。

### 右栏 ContextPanel
三张卡全部来自既有 API，按需加载：
- **审查结论卡** `GET /ask/review`：裁决徽章+完成时间+「报告全文」弹窗（ReportMarkdown）。
- **高危意见卡** `GET /findings`：open 意见按严重级排序，每条带「带入追问」（拼 file:line 进输入框）。
- **合并资格门卡** `GET /merges/eligibility`（仅 decide_review 权限可见）。
- 右栏可折叠成窄条（状态记 localStorage）；`<1200px` 转 Drawer，`<768px` 左栏也转下拉/Drawer。

### 视觉纪律
全部走 `t.*` token + `.panel` 体系（无裸色值/无 opacity），暗色跟随系统；
动效尊重 `prefers-reduced-motion`；继续通过 lint 裸色值门禁 + check-raw-values 门禁。

## 后端设计（argus 主仓）

### 新端点（IDL 独立 service 块，hz 全量生成路由）

既有 service 新方法 hz update 不补路由（实锤先例），故新增 **ConsoleAskService** 独立块：

| 端点 | 语义 | 授权 |
|---|---|---|
| `POST /ask/stream` | 流式问答（SSE 响应） | AuthzGateRepo + 方法内 Authorize（read 档） |
| `GET /ask/history` | 会话历史回灌（turns + summary） | 同上 |
| `POST /ask/session/clear` | 清空当前用户该 PR 的会话 | 同上 |

请求/响应结构进 `idl/ask.thrift`。响应信封：`/ask/stream` 为 raw SSE（同 `/events`），
其余走标准 `{code,data,message}`。

### SSE 帧协议（`data:` JSON）

```
{type:"delta", phase:"reasoning"|"text", iteration, seq, final, text}
{type:"tool",  tool, duration_ms, error}          // 取证过程（全员可见）
{type:"final", answer}                            // 终稿全文（含回退路径整段）
{type:"error", message}                           // 流中失败
```

- reasoning 帧沿用 /events 的既有授权策略（`AuthorizeDeltaPhase`，缺省 admin 档）；
  tool 帧全员可见。keepalive 注释行 + `X-Accel-Buffering:no`（nginx 不缓冲），同 /events。
- 客户端中断（停止生成）→ request ctx 取消 → agentloop 取消；**中断轮不落库**
  （半截答案不入历史，保持会话连贯）；写帧失败（客户端已走）→ 直接退出。
- 降级链：PTC（若开）不流式→ done 整段；ReAct 流式主路径；ReAct 失败→单轮直调（done 整段）。

### 会话键与存储

- 键形：`console:{username}|{platform}:{owner}/{repo}#{number}`（qa_sessions 主键 160 上限内；
  username 为空——静态 token——回退 `local` 桶，仍受租户隔离约束）。
- 复用既有 `qa_sessions` 表：读 `GetQASession`（24h TTL 新话题语义不变）、写 `SaveQASessionCas`
  （乐观锁防并发丢轮）、清空走新增 `DeleteQASession`（租户作用域自动注入，与读路径同源）。
- 滚动摘要/预算压实/24h 过期语义全部原样继承（零表结构迁移）。

### qa 引擎增量

- `Engine` 新增 `ToolEvents func(name string, dur time.Duration, err error)`（nil=静默，
  请求级）；`react()` 的 toolTrace 闭包在既有 `ReportToolCall` 之外补一次回调（1 行）。
- 新文件 `internal/qa/qa_console.go`：
  - `ConsoleSessionKey(user, platform, owner, repo, number) string`
  - `(e *Engine) SessionHistory(ctx, key) ([]storage.QATurn, string)`（读+解码，降级空）
  - `(e *Engine) AnswerConsole(ctx, user, coords…, question) (string, error)`：
    加载会话 → 预算压实（Critical 档同 Answer）→ verbatim 窗口 + 摘要拼装 →
    **报告锚注入（同 AnswerAboutReview 语义）** → react（复用既有流式底座；
    ctx 取消不回退）→ 失败回退 single → 持久化（appendTurn+rollSummary+persistTurn）。
    PTC 不进控制台路径（v1 记录在案）。
- **请求级流式挂接**：service 层浅拷贝 Engine（只读字段，单请求安全），
  设 `DeltaSink`+`ToolEvents` 后调 `AnswerConsole` —— react() 零改动流式。

### service / handler

- `internal/service/service_console_ask.go`：编排 + 浅拷贝挂接 + username 提取
  （`SessionFromContext`，空回退 local）。
- `biz/handler/argus/console_ask_service.go`：hz handler 手写体——
  `AskStream` 用 `hertzsse.NewStream`（同 events_service.go 模板：自动设头/逐帧 flush/
  keepalive/断连退出）；`AskHistory`/`AskSessionClear` 走标准信封。
- 授权表补三行（read 档；e2e 路由↔矩阵对账门禁自动覆盖新路由）。

## 前端实现

- `src/api/client.ts`：`askStream`（fetch-SSE POST 解析，AbortController）、`askHistory`、`askClear`。
- `src/pages/Assistant/` 目录化（Umi `component:'@/pages/Assistant'` 解析 dir/index）：
  `index.tsx`（骨架+状态编排）、`PRListPanel.tsx`、`ChatPanel.tsx`、`TraceBlock.tsx`、
  `ContextPanel.tsx`、`useAskStream.ts`（事件 reducer：delta 追加/tool 入当前 TraceBlock/
  done 终稿/error 气泡）。
- 兼容回退：`/ask/stream` 404/非 SSE 响应 → 回落既有同步 `POST /ask`（后端先于前端
  或后端后于前端发版都安全）。

## 测试与验收

- 后端：qa 包单测（键形/历史读/清空/流式事件序列·打桩模型）、service 单测、
  e2e authz 对账；`make test`（-race）+ `make lint` + `make arch`。
- 前端：vitest（SSE reducer/页面三态渲染）+ 五门禁 + build 冒烟。
- 实弹：43 部署后 GUI 全流程（选 PR→流式→取证折叠→意见带入追问→清空会话→移动断点）。

## 发布与回滚

- 后端先发（端点纯增量）；前端后发（带同步回退，顺序不敏感）。
- 回滚锚：后端 v9.4.1 / 前端 sha-528b942。
