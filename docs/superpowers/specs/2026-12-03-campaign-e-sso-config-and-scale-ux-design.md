# 战役 E：企业级 SSO、配置治理、稳定错误码与规模化控制台设计规格

- **日期**：2026-12-03
- **状态**：已批准（实施中）
- **涉及仓库**：`argus` + `argus-frontend`
- **核心约束**：零第三方新增 Go/JS 依赖（SSO 全部采用 Go 标准库 `net/http` + `crypto/sha256` + `encoding/base64`）、零 DB Schema 破坏、严守 `archcheck`（400 行/25 实质方法/依赖白名单）与 `covergate` 与前端 5 门禁，零线上部署。

---

## 1. 支柱 E1：企业级 OIDC / GitLab OAuth2 SSO（纯标准库）
- **配置面**（`internal/config/config_sso.go`）：
  - `SSOConfig` 挂载至 `Config.SSO`：
    - `Provider`（`ARGUS_SSO_PROVIDER`：`oidc` | `gitlab` | `github` | 空=关闭）
    - `DisplayName`（`ARGUS_SSO_DISPLAY_NAME`，缺省“企业单点登录”）
    - `IssuerURL`（`ARGUS_SSO_ISSUER_URL`，OIDC 自动发现根地址或 GitLab 实例地址）
    - `AuthURL` / `TokenURL` / `UserInfoURL`（显式端点覆盖；GitLab 缺省派生 `<IssuerURL>/oauth/{authorize,token}` 与 `/api/v4/user`；GitHub 缺省派生 `github.com/login/oauth/{authorize,access_token}` 与 `api.github.com/user`；OIDC 从 `<IssuerURL>/.well-known/openid-configuration` 懒加载并缓存）
    - `ClientID` / `ClientSecret` / `RedirectURL` / `Scopes`
    - `DefaultRole`（`ARGUS_SSO_DEFAULT_ROLE`，默认 `viewer`，严禁设为 `admin`）
    - `AllowedDomains`（`ARGUS_SSO_ALLOWED_DOMAINS`，可选逗号分隔企业邮箱域名白名单）
- **安全流转**（`internal/service/service_auth_sso.go` + `service_auth_sso_routes.go`，注册到 `main.go`）：
  1. `GET /auth/sso/config`（公开）：仅输出 `{enabled, provider, display_name}`，零 secret 外泄；
  2. `GET /auth/sso/login?redirect=...`（公开）：生成 32B 随机 `state` + PKCE `code_verifier`（S256 `code_challenge`），校验站内相对 `redirect` 防开放重定向，存 10 分钟一次性表，302 跳转 IdP；
  3. `GET /auth/sso/callback?code=...&state=...`（公开）：校验并销毁一次性 `state` → 换取 IdP `access_token` → 调 `UserInfoURL` 取身份 → 校验邮箱域名白名单 → 本地库按用户名查找或 JIT 自动建号（随机高强密码 + `DefaultRole`；已停用账号 `Disabled` 照常拒绝）→ 签发 Argus Session → 生成 **60 秒一次性 `sso_code`** → 302 回前端 `/login?sso_code=...&from=...`（真实会话 token 绝不进 URL / 代理日志 / 浏览器历史！）；
  4. `POST /auth/sso/exchange`（公开，单次消费）：前端以 `sso_code` 换取正式 `{token, username, role, scope, expires_at}`，写入审计 `auth.sso_login`。
- **前端**（`src/api/client.ts`、`src/pages/Login.tsx`）：自动探测 `/auth/sso/config`，启用时呈现“使用 {display_name} 登录”按钮；URL 携带 `sso_code` 时自动完成换票、清理地址栏并跳转原深链。

## 2. 支柱 E2：配置真校验 + 仓级配置补漏与全视图 + 评论 `/argus` 命令
- `internal/config/config_validate.go`：
  - `Validate()` 拦截显式非法枚举（非空且非法的 `ReportMode`、`ReportTemplate`、`FixPush`、`CommentGate`、`SSO.DefaultRole == admin`）；
  - `WarnOnly()` 补充安全/互锁提示（`ARGUS_SECRETS_MASTER_KEY` 未设、`CORSAllowOrigins` 为空、`DreamInterval > 0 && !RegretLearning`）。
- `internal/service/service_impl_repo.go`：
  - `upsertRepoSettings` 补齐 `report_template` 合法性校验（非法返回 400）；
  - `repoSettingsView` 在返回体补充完整生效旋钮（`report_template`、`severity_floor`、`findings_cap`、`comment_throttle_minutes`）。
- `internal/commentcmd/mention.go` & `catalog.go`：
  - `ExtractQuestion` 同时支持 `/argus <指令>` 斜杠形式与 `@<bot> <指令>`（仍跳过引用行 `> ...`）；
  - `ExtractSuppressFP` / `ExtractRestoreFP` 改为大小写不敏感且词边界严格校验；
  - `catalog.go` 帮助手册补 `review --template <standard|analyst|minimal>`。
- `internal/impactview/render.go`：将 PR 评论里给研发看的 `GET /tasks/:id/impact` 与 `MCP get_impact` 替换为面向研发的自然表述（“Argus 控制台任务影响面交互视图”）。

## 3. 支柱 E3：激活 `errcode` 稳定错误码与消除 `CreateTask` 吞错
- `biz/handler/argus/task_service.go`：`CreateTask` 在非 200 时不再把所有非 403 吞成同一句笼统提示，改用标准 `errcode` 区分 400（`TaskCoordsInvalid`）、403（`Forbidden`）、409（`TaskConflict`），并透出真实可读业务原因；`GetTask` 404 走 `errcode.TaskNotFound`。
- 核查 `service_impl_taskapi.go` 返回具体业务错误信息而非空响应。

## 4. 支柱 E4：控制台真分页、URL 状态同步、排序、批量治理与骨架屏
- **后端**（`internal/storage/store_task_query.go`、`store_impl_task_query.go`、`store_task_scoped.go`、`internal/service/service_console_batch.go`、`main.go`）：
  - `TaskListFilter` 支持 `Offset int`，新增 `ListTasksPaged`（返回 `tasks` + 真实 `total`）与路由 `GET /console/tasks`（含 `status/platform/owner/repo/kind/q/limit/offset`，返回 `{tasks, total, limit, offset}`，受租户与 `TokenRepos` 严格行过滤！）；
  - 新增 `POST /console/findings/batch-suppress`（单批 ≤ 100 条，复用 `canManage` + 仓库 `Authorize` 权限，落一条汇总审计 `finding.batch_suppress`）；
  - 新增 `POST /console/fix-approvals/batch-decide`（单批 ≤ 50 张，复用 `canDecide` + 仓库 `Authorize`，逐票裁决并落汇总审计 `fixapproval.batch_decide`）。
- **前端**（`argus-frontend`）：
  - `Tasks.tsx`：切换至 `api.listTasksPaged` 真服务端分页（真实 `total`），`status`/`repo`/`kind`/`q`/`page` 同步入 URL `searchParams`（进详情再返回状态不丢），标题改 `<Link>` 支持新标签打开，补创建时间/状态列排序，去除研发行话（“同 head 自动去重、状态经 SSE 实时刷新”）；
  - `Findings.tsx`：修复 `?number=xxx` 深链过滤（同时支持 PR 过滤），新增多选 + 批量抑制工具条（Popconfirm 确认 + loading 锁）与严重度/频次排序；
  - `Approvals.tsx`：新增多选待裁决审批单 + 一键批量批准 / 批量拒绝（Popconfirm 二次确认）；
  - `Quality.tsx`：支持切换统计时间窗口（7 / 14 / 30 / 90 天）、清理 `verdict = ...` 与 `级别地板` 研发黑话、为顶部 KPI 卡片补上 `<Skeleton>` 骨架屏加载态。
