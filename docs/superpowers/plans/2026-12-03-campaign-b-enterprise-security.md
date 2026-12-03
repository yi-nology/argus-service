# 战役 B：企业安全、身份与合规底座——实施计划

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan batch-by-batch with TDD verification.

**Goal:** 封堵 `argus` 与 `argus-frontend` 全部 P0/P1 企业安全与合规红线：平台凭据静态 AES-256-GCM 加密、PBKDF2-SHA256 密码透明升级与登录防爆破、子租户越权封堵与 `auditor` 权限修复、账号全生命周期管理 API、安全基线默认收紧（SSRF enforce / fail-closed authMw / 去 500 泄漏）、完整企业审计日志前后端闭环与 CSV/JSON 合规导出。

**Spec:** `docs/superpowers/specs/2026-12-03-campaign-b-enterprise-security-design.md`

## Global Constraints

- 零第三方新依赖（Go 1.27 stdlib `crypto/aes`、`crypto/cipher`、`crypto/pbkdf2`、`crypto/subtle`）。
- 零破坏性 Schema 变更（所有密文、PBKDF2 哈希、审计富上下文均向后兼容既有列长度与表结构）。
- 严格遵守 `architecture-policy.yaml` 400 行文件上限、单行转发壳、依赖白名单与 `covergate` 覆盖率棘轮。
- 不执行任何生产部署或远端推送操作。

---

## 批次 1：凭据静态信封加密 + 子租户越权封堵 + 邀请锁名 + 安全默认收紧

### Task B1: 平台凭据静态 AES-256-GCM 加密与密钥轮换
- **Files**: Create `internal/storage/secret_box.go`, `internal/storage/secret_box_test.go`; Modify `internal/storage/store_impl_platform_account.go`, `internal/storage/platform_account.go`, `internal/storage/store_impl_open.go`
- **TDD**:
  1. 测试有主密钥写入 `platform_accounts` 后，底层 SQL 裸查为 `enc:v1:...` 密文，经 `GetPlatformAccount`/`ListPlatformAccounts` 读出还原明文；
  2. 测试密钥轮换：旧密钥进 `ARGUS_SECRETS_PREVIOUS_KEYS`、换新主密钥仍可解密旧行，调 `RotatePlatformAccountSecrets` 后全表重加密为新主密钥密文；
  3. 测试历史明文行兼容读出，且解密密钥错误时返回明确错误（绝不把密文原样返回）。

### Task B2: 封堵子租户越权 + `auditor` 权限修复 + 邀请锁名 + 安全默认收紧
- **Files**: Modify `internal/service/service_auth_user.go`, `internal/service/service_impl_platforms.go`, `internal/service/service_impl_platforms_view.go`, `internal/service/service_tenant_platforms.go`, `internal/service/service_platform_repos.go`, `internal/service/service_impl_audit.go`, `internal/service/service_auth.go`, `internal/service/service_console_ask.go`, `internal/storage/auth_user.go`, `internal/outbound/outbound.go`, `biz/router/argus/middleware.go`
- **Test**: Create `internal/service/service_security_hardening_test.go`; Update `internal/outbound/outbound_test.go`
- **TDD**:
  1. 非 `default` 租户的 `admin` 调用平台账户 CRUD/List/Test、租户平台准入矩阵一律返回 403，且 `AuthMe` 返回 `ManageInstance=false`；
  2. `auditor` 角色 `AuthMe` 返回 `ReadAudit=true` 且可调用 `GET /audit`（仅看本租户），`viewer`/`maintainer` 调 `GET /audit` 返回 403；
  3. 管理员指定预定用户名 `alice` 的邀请，被 `bob` 接受时必拒；
  4. `outbound` 缺省模式为 `ModeEnforce`（半可信内网/元数据默认阻断）；`SetAuth == nil` 时 `authMw()` 返回 503；`ConsoleAskSessionClear` 失败不透出内部错误原文。

---

## 批次 2：PBKDF2 密码透明升级 + 登录防爆破 + 账号全生命周期管理 API

### Task B3: PBKDF2-HMAC-SHA256 密码哈希 + 常数时间比对 + 透明升级 + 密码强度
- **Files**: Create `internal/storage/auth_password.go`, `internal/storage/auth_password_test.go`; Modify `internal/storage/auth_user.go`
- **TDD**:
  1. 新建用户/接受邀请生成 `pbkdf2$sha256$210000$...` 哈希并通过校验；
  2. 历史 64-hex SHA-256 用户首次登录成功，且库内 `password_hash` 被自动升级为 `pbkdf2$sha256$...`；
  3. 弱口令（如 `12345678`、`password`、纯字母 8 位）被拒绝，合规口令放行。

### Task B4: 登录防暴力破解限流锁定 + 客户端 IP/UA 上下文注入
- **Files**: Create `internal/service/service_auth_bruteforce.go`, `internal/service/service_auth_bruteforce_test.go`; Modify `internal/service/service_auth_user.go`, `internal/service/service_impl_auth.go`, `biz/handler/argus/auth_service.go`
- **TDD**:
  1. 同一账号/IP 连续 5 次错误密码登录 → 第 6 次即使密码正确也返回 `HTTP 429` 并写审计 `auth.login_locked`；
  2. 冷却到期后恢复允许登录；成功登录后清零失败计数。

### Task B5: 账号全生命周期管理 API（改密 / 停启用 / 改角色 / 重置密码 / 强踢会话 / 撤邀请）
- **Files**: Create `internal/storage/auth_user_manage.go`, `internal/storage/auth_user_manage_test.go`, `internal/service/service_auth_manage.go`, `internal/service/service_auth_manage_routes.go`, `internal/service/service_auth_manage_test.go`; Modify `internal/service/service_console_members.go`, `main.go`
- **TDD**:
  1. 改密校验旧密码与新密码强度，改密后其他活跃会话立即失效；
  2. 停用成员立即可见 `disabled=true` 且该成员全部活跃会话立即 401；管理员禁止停用自己或改自己角色；
  3. 修改角色后旧会话失效强制重登；管理员重置密码生成随机高强密码并踢出会话；撤销待接受邀请后原邀请 token 失效。

---

## 批次 3：企业级审计日志闭环（后端富上下文/分页/导出 + 前端工作台）

### Task B6: 审计日志富上下文、游标分页与 CSV/JSON 合规导出
- **Files**: Modify `internal/storage/control_plane_audit.go`, `internal/storage/store_impl_control_plane_audit.go`, `internal/service/service_audit_tenant.go`, `internal/service/service_impl_audit.go`, `main.go`; Create `internal/service/service_audit_routes.go`, `internal/service/service_audit_routes_test.go`
- **TDD**:
  1. `s.audit` 自动注入 `operator`、`operator_role`、`client_ip`、`user_agent`；
  2. `GET /console/audits` 支持 `before_id` 游标翻页与 `keyword` 搜索，并按租户严格隔离，允许 `admin` 与 `auditor` 访问；
  3. `GET /console/audits/export?format=csv` 对含 `=CMD(...)` 的字段执行防 CSV 公式注入转义，`format=json` 输出合法 JSON 数组。

### Task B7: 前端审计日志页 + 成员生命周期管理升级 + 个人改密
- **Files**（`/Users/zhangyi/my_project/lacus/argus-frontend`）:
  - Modify `src/api/client.ts`, `.umirc.ts`, `src/components/AppLayout.tsx`, `src/pages/Invites.tsx`, `src/pages/Me.tsx`
  - Create `src/pages/AuditLog.tsx`, `src/pages/AuditLog.test.tsx` (or utility unit test)
- **Verify**: `npm run typecheck`, `npm run lint`, `npm run check:raw-values`, `npm test`, `npm run build` 全绿。

---

## 最终验收门禁
- `argus`：`gofmt -l .`、`go test -race -timeout 300s ./...`、`make cover`、`go run . archcheck`、`go run . modcheck`、`make docs-check` 全绿。
- `argus-frontend`：`npm run typecheck`、`npm run lint`、`npm run check:raw-values`、`npm test`、`npm run build` 全绿。
