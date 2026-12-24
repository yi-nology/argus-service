# 企业 SSO / 标准 OIDC 对接

Argus 支持标准 OIDC（Authorization Code + PKCE S256）与 GitLab/GitHub OAuth2 单点登录。
OIDC 协议面实现于 `internal/oidc`（纯标准库、零 internal 依赖），由 `internal/service/service_auth_sso*.go` 消费。

## 配置（环境变量）

`ARGUS_SSO_PROVIDER=oidc` 时必须配置 `ARGUS_SSO_ISSUER_URL`（缺失视为未启用，始终走 Discovery，不回退旧式显式端点流程）：

| 变量 | 说明 |
| --- | --- |
| `ARGUS_SSO_PROVIDER` | `oidc` / `gitlab` / `github`（留空关闭 SSO） |
| `ARGUS_SSO_ISSUER_URL` | OIDC issuer（无尾斜杠，必须与 discovery 文档 `issuer` 逐字一致） |
| `ARGUS_SSO_CLIENT_ID` / `ARGUS_SSO_CLIENT_SECRET` | RP 客户端凭据（secret 放 Secret，不入 Git） |
| `ARGUS_SSO_REDIRECT_URL` | 回调地址，与 OP 登记值逐字匹配；前端经 `/api` 反代时为 `http(s)://<入口>/api/auth/sso/callback` |
| `ARGUS_SSO_SCOPES` | 缺省 `openid profile email`，必须含 `openid` |
| `ARGUS_SSO_DISPLAY_NAME` | 登录页按钮文案 |
| `ARGUS_SSO_DEFAULT_ROLE` | JIT 建号默认角色（缺省 `viewer`，禁止 `admin`） |
| `ARGUS_SSO_ALLOWED_DOMAINS` | 可选邮箱域名白名单（逗号分隔） |

`gitlab` / `github` 或显式 `ARGUS_SSO_AUTH_URL`/`ARGUS_SSO_TOKEN_URL`/`ARGUS_SSO_USERINFO_URL` 走传统 OAuth2 流程；
日志、一次性 state 与换票票据同样共享。传统流程同样按稳定身份绑定用户（`sso_issuer` 为合成命名空间
`argus-oauth2:<provider>[:<base>]`，`sso_subject` 取 UserInfo 的 `id`/`sub`）；用户信息缺少稳定标识直接拒绝登录，
同名本地账号或其他 issuer 已绑定账号不会被自动匹配/首绑。

## 协议与安全要点

- **Discovery**：严格校验 `issuer`，要求支持 `code`、`RS256`、PKCE `S256` 与可用的 `client_secret_basic`/`client_secret_post`。
- **ID Token**：仅接受 RS256（拒绝 `none`/HS256 等）；校验 `iss/aud/azp/exp/nbf/iat/nonce/sub`；未知 `kid` 强制刷新 JWKS 一次。
- **授权跳转**：每次登录生成独立 `state` + `nonce` + 43 字符 PKCE verifier；`state` 一次性消费，并与发起登录浏览器的 HttpOnly 绑定 Cookie 比对（防登录 CSRF）。
- **端点约束**：issuer 与 Discovery 返回端点强制 HTTPS（本机回环地址仅测试例外）；回调错误只回显安全错误码/固定文案，不透传 `error_description` 或内部错误细节。
- **换票与身份**：支持 Basic（RFC 6749 §2.3.1 表单编码）与 Post 客户端认证；UserInfo 的 `sub` 必须与 ID Token 一致。
- **账号绑定**：标准 OIDC 按 `(iss, sub)` 绑定用户（`users.sso_issuer` / `users.sso_subject`）。同名本地账号**不会**按用户名自动首绑（防跨系统用户名碰撞冒领本地特权账号），需管理员显式执行 `argus admin bind-sso --user <username> --issuer <issuer> --subject <sub>`；已绑定账号拒绝其他 `sub` 以同名 `preferred_username` 登录，`preferred_username` 变更仍命中原账号。
- **登出撤销**：SSO 会话保存加密的上游 refresh_token；`POST /auth/logout` 会按 RFC 7009 撤销上游授权链（Discovery 声明 `revocation_endpoint` 时），再作废本地会话；上游撤销失败不阻断本地登出。
- **多副本**：登录 `state` 与一次性 `sso_code` 票据存表 `sso_ephemerals`（`kind + key_hash` 复合主键、单次原子消费、过期自动清理），不依赖进程内存或粘性会话。
- **回调错误**：OP 回跳 `error`/`error_description` 时透出脱敏错误并消费 `state`，不回显超长文本。

## 内部 CA / 无外部 DNS 环境（以 43 Zeus 为例）

当 OP 使用私有 CA 且集群内无法解析外部域名时：

1. 将包含系统根与内部 CA 的 CA 包（如 `fuxi-oidc-ca/ca.crt`）复制到 Argus 命名空间 Secret（如 `argus-oidc-ca`）。
2. 通过 Helm values 挂载该 Secret 并设置 `SSL_CERT_FILE`（Go 运行时据此加载额外根证书）：

```yaml
config:
  ARGUS_SSO_PROVIDER: oidc
  ARGUS_SSO_ISSUER_URL: https://zeus.10.60.226.44.nip.io
  ARGUS_SSO_CLIENT_ID: argus
  ARGUS_SSO_REDIRECT_URL: https://argus.example.internal/api/auth/sso/callback  # 生产应使用 HTTPS 回调
  ARGUS_SSO_SCOPES: openid profile email
  ARGUS_SSO_DEFAULT_ROLE: viewer
  SSL_CERT_FILE: /etc/argus-ca/ca.crt
hostAliases:
  - ip: "10.60.226.44"
    hostnames: ["zeus.10.60.226.44.nip.io"]
extraVolumes:
  - name: oidc-ca
    secret:
      secretName: argus-oidc-ca
extraVolumeMounts:
  - name: oidc-ca
    mountPath: /etc/argus-ca
    readOnly: true
```

`ARGUS_SSO_CLIENT_SECRET` 仅写入 `argus-env` Secret。新表/新列由 Helm pre-upgrade Migration Job 的 AutoMigrate 自动补齐。
