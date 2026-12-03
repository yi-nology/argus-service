# 战役 B：企业安全、身份与合规底座设计规格

- **日期**：2026-12-03
- **状态**：已批准（实施中）
- **涉及仓库**：`argus`（后端安全/身份/审计底座）+ `argus-frontend`（审计日志工作台与成员生命周期管理）
- **核心约束**：零破坏性 DB Schema 迁移、零第三方新依赖（全部使用 Go 1.27 标准库 `crypto/aes`、`crypto/cipher`、`crypto/pbkdf2`、`crypto/subtle`）、严守 `architecture-policy.yaml` 400 行文件阈值与 `covergate` 棘轮、零线上部署操作。

---

## 1. 背景与目标

全景代码审计在企业级安全与合规面暴露了 6 项 P0 红线与 4 项 P1 短板：
1. 平台凭据（`platform_accounts` 的 PAT / WriteToken / Webhook Secret）明文落库，零静态加密与密钥轮换机制；
2. 密码使用无迭代单轮 `SHA-256(salt+":"+password)` 且非常数时间 `!=` 比较；`POST /auth/login` 公开无 IP/账号防暴力破解限流锁定；
3. 非 `default` 租户的 `admin` 可越权修改/删除全实例共享平台账户与跨租户准入矩阵；
4. 账号生命周期严重残缺：无改密、管理员重置密码、停用/启用账号（连带强踢会话）、改角色、撤销待接受邀请接口；且邀请注册未强制校验管理员指定的预定用户名；
5. 安全默认值偏弱：出站 SSRF 防护默认 `ModeWarn` 只记不拦；`auditor` 角色 `ReadAudit` 投影为 `false` 且无权访问审计接口；部分 500 响应直出 `err.Error()`；`authMw()` 在 `SetAuth==nil` 时返回 `nil` 放行；
6. 审计日志未记录自然人操作员/角色/客户端 IP/User-Agent，单次上限 200 无游标翻页、无 CSV/JSON 合规导出；前端完全缺失审计日志页面，且成员页一次性邀请链接被埋在页面最底端。

**战役 B 目标**：将上述安全红线与合规闭环一次性封死，建立平滑向后兼容（历史明文凭据可读写迁移、历史 SHA-256 密码登录无感自动升级 PBKDF2）的企业级安全底座。

---

## 2. 模块设计

### 2.1 平台凭据静态信封加密（AES-256-GCM + 密钥轮换）
- **文件**：新建 `internal/storage/secret_box.go`；修改 `internal/storage/store_impl_platform_account.go`、`internal/storage/store_impl_open.go`
- **密钥来源**：
  - `ARGUS_SECRETS_MASTER_KEY`：主加密密钥（支持 64 hex 字符原始 32 字节密钥，或任意非空字符串经 SHA-256 派生 32 字节 AES-256 密钥）；
  - `ARGUS_SECRETS_PREVIOUS_KEYS`：逗号分隔的旧主密钥列表，用于无停机密钥轮换期间解密历史密文；
  - 若主密钥未配置：启动期记录明确 `WARN argus.security.secrets_master_key_unset` 并保持兼容读写，不阻断既有本地/开发部署。
- **密文格式**：`enc:v1:<base64(nonce12 || ciphertext || gcmTag16)>`（前缀自标识，最大长度适配既有 `varchar(512)`）。
- **透明语义**：
  - 写（`upsertPlatformAccount`）：若主密钥已配置，将非空的 `Token`/`WriteToken`/`Secret` 加密后落库（输入已带 `enc:v1:` 时不二次加密）；
  - 读（`getPlatformAccount` / `listPlatformAccounts`）：若列值以 `enc:v1:` 开头，按“当前主密钥 → 历史密钥列表”依次 AES-GCM 解密；全失败返回明确解密错误，绝不把密文误当 PAT 发往 Git 平台；历史明文行直接兼容返回；
  - 提供 `(*Store).RotatePlatformAccountSecrets(ctx)`：用当前主密钥重加密全表历史明文或旧密钥行。

### 2.2 密码哈希升级 PBKDF2-HMAC-SHA256 + 常数时间比对 + 登录防爆破 + 邀请锁名
- **文件**：新建 `internal/storage/auth_password.go`、`internal/service/service_auth_bruteforce.go`；修改 `internal/storage/auth_user.go`、`internal/service/service_auth_user.go`、`biz/handler/argus/auth_service.go`
- **密码安全**：
  - 新格式：`pbkdf2$sha256$210000$<64-hex>`（OWASP 推荐 210,000 次迭代，使用 Go 标准库 `crypto/pbkdf2.Key`，总长 86 字符，完全兼容既有 `size:128` 列）；
  - 常数时间校验：`VerifyPassword` 对新格式与历史 64-hex 单轮 SHA-256 均采用 `crypto/subtle.ConstantTimeCompare`；
  - **无感透明升级**：`VerifyLogin` 命中旧 SHA-256 哈希登录成功后，立刻同库重算新 PBKDF2 哈希并更新 `users.password_hash`；
  - **密码强度检查**（`ValidatePasswordStrength`）：至少 8 位且须同时包含字母与数字（或 ≥12 位高熵密码），拒绝常见弱口令清单（如 `12345678`、`password`、`admin123`）。
- **登录防暴力破解**：
  - `loginGuard`（并发安全滑动窗口，定期驱逐过期记录防内存泄漏）：按 `tenant:username` 与客户端 IP 双维度计数；15 分钟窗口内连续失败 **5 次**后锁定 **15 分钟**；
  - 命中锁定直接返回 `HTTP 429 Too Many Requests` 并写审计 `auth.login_locked`；登录成功清零对应账号计数；
  - `biz/handler/argus/auth_service.go` 提取 `c.ClientIP()` 与 `User-Agent` 注入 `ctx`（`service.ContextWithClientMeta`），供防爆破与审计日志共用。
- **邀请预定用户名强绑定**：
  - `AcceptInvite` 中若 `inv.Username != ""` 且 `!strings.EqualFold(inv.Username, uname)`，直接返回错误 `"auth: 邀请已绑定指定用户名"`。

### 2.3 封堵子租户跨租户越权 + `auditor` 权限修复 + 安全默认收紧
- **文件**：`internal/service/service_auth_user.go`、`internal/service/service_impl_platforms.go`、`internal/service/service_impl_platforms_view.go`、`internal/service/service_tenant_platforms.go`、`internal/service/service_platform_repos.go`、`internal/service/service_impl_audit.go`、`internal/service/service_auth.go`、`internal/service/service_console_ask.go`、`internal/outbound/outbound.go`、`biz/router/argus/middleware.go`
- **权限矩阵收口**：
  - `canManageInstance(ctx)`：要求 `canManage(ctx) && tenant.FromContext(ctx) == tenant.Default`；
  - 全实例共享资源接口（`/platforms/*` CRUD/Test、`/console/tenants`、`/console/tenant-platforms*`）全部切至 `canManageInstance(ctx)`，封死非 `default` 租户 `admin` 越权；
  - `canReadAudit(ctx)`：允许 `admin`、部署超管（`admin` 档静态 token）以及 `auditor` 角色；
  - `permissionsForScope(ctx, scope, role)`：
    - `RoleAuditor` 显式设 `ReadAudit = true`；
    - 非 `default` 租户的 `RoleAdmin` 设 `ManageInstance = false`（保留本租户 `ManageMembership = true`、`ReadAudit = true`）；
  - `requiredScope` 对 `/audit` 和 `/console/audits*` 放行 `read` 档进入路由，由 handler/service 层的 `canReadAudit(ctx)` 精确放行 `admin`/`auditor`/超管（拒 `viewer`/`operator`/`maintainer`）。
- **安全基线收紧**：
  - `internal/outbound/outbound.go`：未配置 `ARGUS_OUTBOUND_MODE` 时默认升级为 **`ModeEnforce`**（阻断半可信 SSRF 出站；`warn`/`off` 仍可显式回退）；
  - `internal/service/service_console_ask.go:166`：不再把 `err.Error()` 原文返回客户端，仅记录日志并返回 `"清空会话失败，请稍后重试"`；
  - `biz/router/argus/middleware.go:65-70`：`SetAuth == nil` 时返回 fail-closed 503 handler（防止漏装配导致全站匿名裸奔；核验全仓单测兼容性）。

### 2.4 账号全生命周期管理 API
- **文件**：新建 `internal/storage/auth_user_manage.go`、`internal/service/service_auth_manage.go`、`internal/service/service_auth_manage_routes.go`；修改 `internal/service/service_console_members.go`、`main.go`
- **存储层能力（`AuthStore`）**：
  - `UpdateUserPassword(ctx, userID, salt, hash)` + `RevokeUserSessions(ctx, userID, exceptTokenHash)`
  - `SetUserDisabled(ctx, username, disabled)`（禁用时同事务吊销全部活跃会话）
  - `UpdateUserRole(ctx, username, role)`（修改角色时同事务吊销活跃会话以刷新权限）
  - `RevokeInvite(ctx, inviteID)`（仅未使用的 pending 邀请可撤销）
- **HTTP 端点（全部挂 `BearerMiddleware`，方法内精确鉴权 + 全量审计留痕）**：
  - `POST /auth/password`（任意已登录会话用户）：校验旧密码 + 新密码强度 → 更新哈希 + 吊销其他会话 → 审计 `auth.password_changed`；
  - `PUT /auth/members/:username/status`（`canManage`）：启停账号（禁止禁用自己），停用即刻强踢全部会话 → 审计 `auth.member_status`；
  - `PUT /auth/members/:username/role`（`canManage`）：修改角色（禁止改自己、禁止非超管授 `admin`），自动踢出会话 → 审计 `auth.member_role`；
  - `POST /auth/members/:username/reset-password`（`canManage`）：管理员重置密码（留空则服务端自动生成 16 位高强度随机密码并一次性回显），立即踢出全部会话 → 审计 `auth.password_reset`；
  - `POST /auth/members/:username/revoke-sessions`（`canManage`）：强踢成员全部活跃会话 → 审计 `auth.sessions_revoked`；
  - `DELETE /auth/invites/:id`（`canManage`）：撤销待接受邀请 → 审计 `auth.invite_revoked`；
  - `GET /auth/members`：补充返回 `disabled` 与 `updated_at` 字段。

### 2.5 企业级审计日志闭环（后端增强 + 前端工作台落地）
- **后端**（`internal/service/service_audit_tenant.go`、`service_impl_audit.go`、新建 `internal/service/service_audit_routes.go`、`internal/storage/control_plane_audit.go`、`store_impl_control_plane_audit.go`、`internal/service/service_impl_auth.go`）：
  - `bearerMiddleware` 与 `AuthLogin` 均向 `ctx` 注入 `ClientMeta{IP, UserAgent}`；
  - `s.audit(ctx, ...)` 自动将 `operator`（用户名或 `(static-token)`）、`operator_role`、`client_ip`、`user_agent` 注入 `detail` JSON；
  - `ControlPlaneAuditFilter` 新增 `BeforeID int64`（游标分页）与 `Keyword string`（按操作人/明细关键字模糊检索）；
  - 新增 `GET /console/audits`（支持 `action`/`keyword`/`since`/`until`/`before_id`/`limit`，返回 `{entries, next_before_id, has_more}`，每条解析出 `operator`/`client_ip`/`role` 顶层投影字段）与 `GET /console/audits/export?format=csv|json`（合规导出，CSV 单元格防公式注入转义 `= + - @ \t \r`）。
- **前端**（`/Users/zhangyi/my_project/lacus/argus-frontend`）：
  - `src/api/client.ts`：补齐成员管理（改密/启停/改角色/重置密码/踢会话/撤邀请）与审计查询/导出客户端 API；
  - 新建 `src/pages/AuditLog.tsx` + 路由 `/audit` + 侧栏导航项（`perm: 'read_audit'`，归于治理/管理分组）：支持动作筛选、关键词搜索、时间窗切换、游标“加载更多”、详情展开与一键 CSV/JSON 导出；
  - 升级 `src/pages/Invites.tsx`：一次性邀请链接提到表单正下方高亮展示；成员表增加账号状态（正常/已停用）及改角色、启停（带二次确认）、重置密码（一次性密码弹窗复制）、强踢会话操作；邀请历史增加撤销按钮；
  - 升级 `src/pages/Me.tsx`：增加当前登录用户的“修改密码”面板。
