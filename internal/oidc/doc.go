// Package oidc 实现标准 OpenID Connect Relying Party（RP）协议面：
// Discovery（issuer 严格匹配 + 能力校验）、JWKS 缓存与 RS256 ID Token 验签
// （iss/aud/azp/exp/nonce/sub）、PKCE S256 授权跳转、授权码换票与 UserInfo
// subject 一致性复核。纯标准库实现；供 service 层 SSO 的 oidc provider 消费。
package oidc
