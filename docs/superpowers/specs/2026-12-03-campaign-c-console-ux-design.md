# 战役 C：Argus 控制台企业级体验重塑设计规格

- **日期**：2026-12-03
- **状态**：已批准（实施中）
- **涉及仓库**：`argus-frontend`（主战场）+ `argus`（`/auth/me` 补出当前 `tenant`）
- **核心约束**：严守 `argus-frontend` 设计 Token 单源门禁（零裸色值/裸字号 `check:raw-values`）、`tsc --noEmit`、`eslint`、`vitest`、`max build` 全绿，零线上部署操作。

---

## 1. 批次 1：数据与会话底座止血
1. **修 8 小时时区静默偏移**：`src/api/client.ts` 的 `tsText()` 返回完整 ISO-8601 UTC 字符串（保留 `Z`），由 `dayjs` 按用户本地时区统一渲染，消除任务时间与审批/邀请/意见时间相差 8 小时问题。
2. **根治高危治理页串 PR 竞态**：`src/hooks/useApi.ts` 引入请求代次 `genRef`，`exec`/`reset` 递增代数，晚到响应静默丢弃不覆写状态。
3. **全局 401 拦截 + 超时 + `trace_id` + 单路共享 SSE**：
   - `request()` 设 30s 超时、解析信封 `trace_id` 挂到 `ApiError`、`errMsg()` 将 `Failed to fetch` / `502` / `503` / `504` / 超时翻译为可读中文；非登录接口 401 触发 `notifyUnauthorized()`；
   - `subscribeEvents()` 升级为应用级单连接多播复用（引用计数），401 时立即停止退避重连并触发会话失效通知。
4. **消除登录超管闪烁、异常页死锁与深链丢失**：
   - `AuthContext.login()` 同步 `await api.me()` 获取完整权限与租户后再完成登录，监听 `onUnauthorized` 清理会话；
   - `ConsoleLayout` 异常页提供“切换账号 / 重新登录”逃生按钮，跳转 `/login` 保留 `pathname + search`；`Login` 登录后安全回跳原深链。
5. **显式多租户上下文**：后端 `GET /auth/me` 增加 `tenant` 字段（兼容原 JSON 超集），顶栏与个人中心明确显示当前租户标识。

## 2. 批次 2：高危治理闭环、统一 RBAC 与防误操作
1. **告别盲批盲推**：
   - `Approvals.tsx` 联动拉取该 PR 的 `listFindings` 按指纹关联展示**问题描述、文件行号与所属插件**，表格支持展开查看完整详情与跳转任务详情页；批准/拒绝与拒绝弹窗均加 `loading` 防连点锁；
   - `Merges.tsx` 确认合并后不再清空 `op`（仅在切换 PR 时清空），确保 `uncertain` 状态下“读回对账”按钮始终可用；检查项键名与状态词中文化，消除 `review_verdict`/`blocking_findings`/`op_id` 等裸代码词。
2. **防呆确认与防丢草稿**：
   - `RepoSettings.tsx` 切换仓库存在未保存草稿时通过 `modal.confirm` 二次确认（不再静默销毁草稿）；非管理角色进入明确展示只读态并禁用保存/恢复按钮（不再白填表吃 403）；
   - `TenantPlatforms.tsx` 切换租户平台开关或点击恢复默认加 `Popconfirm` 二次确认，防止误点断流；
   - `PlatformAccounts.tsx` 将静态 `Modal.confirm` 改为 `App.useApp().modal.confirm`（修复暗色模式失真）；
   - `RepoPicker.tsx` 将裸 HTML `<input>` 换为 Antd `<Input>`、静态 `message` 换为 `App.useApp().message`，并在跨租户独占登记前显式提示目标租户归属。
3. **统一权限与导航体验**：
   - 侧栏 `+ 新建审查` 与首页按钮按 `request_review` 权限门控；
   - 顶栏 `Argus` 品牌可点击回 `/dashboard`，头像下拉菜单增加「个人权限与安全」直达项，移除侧栏重复的「我的权限」错位归组感或保留统一入口，移动端顶栏保留身份识别；
   - `AppLayout` 在 `<Outlet />` 内层包裹独立 `<ErrorBoundary>`，单页故障不再拖垮全局侧栏与顶栏。

## 3. 批次 3：视觉工艺、语法高亮、主题切换与前端回归测试
1. **恢复真实代码语法高亮 + 暗色对比度修复**：
   - 在 `src/theme/tokens.ts` 定义明暗两套语义语法高亮色板并写入 CSS 变量，在 `src/theme/global.css` 补全 `.hljs-*` 规则，彻底告别代码块“假高亮”；
   - 提升暗色模式 `textMuted`（`#8b949e` → `#9da7b3`）与 `textSubtle`（`#6e7681` → `#848d97`）对比度达 WCAG AA；
   - 修复表格文件路径+行号被 `break-all` 劈成两行的问题，修复 `global.css` 缺失 `--color-sev-*` 初始兜底。
2. **支持用户手动切换主题（跟随系统 / 浅色 / 深色）**：
   - 升级 `useThemeMode` 为 `ThemeContext`（持久化到 `localStorage`，顶栏提供切换按钮），`ReportMarkdown` 的 Mermaid 渲染动态响应当前主题，不再锁死首次加载配色。
3. **去研发黑话与文案打磨**：
   - 清理 `Dashboard.tsx` / `Quality.tsx` 的 `verdict = approve/comment/request_changes` 与 `级别地板` 术语；修复 `Dashboard` 空态按钮直达 `/tasks?new=1`；优化 `Tasks.tsx` 避免与侧栏主蓝 CTA 重复压迫。
4. **补齐核心前端自动化测试**：
   - 新增 `src/api/client.test.ts`（`tsText` 时区回归、401 通知、`errMsg` 中文翻译）、`src/hooks/useApi.test.tsx`（竞态取消防串台）、`src/theme/themePreference.test.ts`（主题偏好读写）。
