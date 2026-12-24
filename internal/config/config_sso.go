// config_sso.go —— 企业单点登录（OIDC / GitLab OAuth2 / GitHub OAuth2）配置。
package config

import (
	"os"
	"strings"
)

// SSOConfig 企业 SSO 配置面（缺省 Provider 为空 = 关闭，仅使用本地账号/静态令牌）。
type SSOConfig struct {
	// Provider：oidc | gitlab | github（空 = 未启用）。
	Provider string
	// DisplayName 登录页按钮文案（缺省「企业单点登录」）。
	DisplayName string
	// IssuerURL 标准 OIDC Discovery 根地址（无尾斜杠；issuer 必须与 OP 签发值逐字一致），
	// 或自建 GitLab 实例根地址（如 https://git.corp.local）。oidc provider 必须配置本项，
	// 始终走标准 OIDC（Discovery/JWKS/RS256 ID Token/nonce/PKCE），不回退旧式端点流程。
	IssuerURL string
	// 显式端点覆盖（仅 GitLab/GitHub 等非 OIDC provider 可用；oidc provider 一律走 Discovery）。
	AuthURL     string
	TokenURL    string
	UserInfoURL string
	// OAuth2 客户端凭据与回调地址。
	ClientID     string
	ClientSecret string
	RedirectURL  string
	// Scopes 缺省：oidc="openid profile email"（必须包含 openid）、gitlab="read_user"、github="read:user user:email"。
	Scopes string
	// DefaultRole JIT 首次登录建号赋予的默认角色（缺省 viewer，绝不允许 admin）。
	DefaultRole string
	// AllowedDomains 可选企业邮箱域名白名单（如 corp.com,subsidiary.com；空 = 不限）。
	AllowedDomains []string
}

// Enabled 判断 SSO 是否已配置就绪。
func (s SSOConfig) Enabled() bool {
	p := strings.ToLower(strings.TrimSpace(s.Provider))
	if p != "oidc" && p != "gitlab" && p != "github" {
		return false
	}
	if strings.TrimSpace(s.ClientID) == "" || strings.TrimSpace(s.RedirectURL) == "" {
		return false
	}
	// oidc 必须由 issuer 驱动标准 Discovery；缺 issuer 视为未启用，禁止静默降级旧式 OAuth2。
	if p == "oidc" && strings.TrimSpace(s.IssuerURL) == "" {
		return false
	}
	if p == "gitlab" && strings.TrimSpace(s.IssuerURL) == "" && strings.TrimSpace(s.AuthURL) == "" {
		return false
	}
	return true
}

// EffectiveDisplayName 登录按钮友好名称。
func (s SSOConfig) EffectiveDisplayName() string {
	if v := strings.TrimSpace(s.DisplayName); v != "" {
		return v
	}
	switch strings.ToLower(strings.TrimSpace(s.Provider)) {
	case "gitlab":
		return "GitLab 单点登录"
	case "github":
		return "GitHub 单点登录"
	default:
		return "企业 OIDC 单点登录"
	}
}

// EffectiveScopes 返回生效的 OAuth2 scope 字符串。
func (s SSOConfig) EffectiveScopes() string {
	if v := strings.TrimSpace(s.Scopes); v != "" {
		return v
	}
	switch strings.ToLower(strings.TrimSpace(s.Provider)) {
	case "gitlab":
		return "read_user"
	case "github":
		return "read:user user:email"
	default:
		return "openid profile email"
	}
}

// EffectiveDefaultRole 返回 JIT 建号安全角色（禁止 admin）。
func (s SSOConfig) EffectiveDefaultRole() string {
	r := strings.ToLower(strings.TrimSpace(s.DefaultRole))
	switch r {
	case "viewer", "operator", "maintainer", "auditor":
		return r
	default:
		return "viewer"
	}
}

func loadSSOConfig() SSOConfig {
	var domains []string
	if raw := strings.TrimSpace(os.Getenv("ARGUS_SSO_ALLOWED_DOMAINS")); raw != "" {
		for _, d := range strings.Split(raw, ",") {
			d = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(d, "@")))
			if d != "" {
				domains = append(domains, d)
			}
		}
	}
	provider := strings.ToLower(strings.TrimSpace(os.Getenv("ARGUS_SSO_PROVIDER")))
	authURL := strings.TrimSpace(os.Getenv("ARGUS_SSO_AUTH_URL"))
	tokenURL := strings.TrimSpace(os.Getenv("ARGUS_SSO_TOKEN_URL"))
	userInfoURL := strings.TrimSpace(os.Getenv("ARGUS_SSO_USERINFO_URL"))
	if provider == "oidc" {
		// 显式端点覆盖仅非 OIDC provider 可用；oidc 一律走 Discovery，
		// 残留的旧 env 必须在装载期清空，防止后续代码误读旧主机（#315）。
		authURL, tokenURL, userInfoURL = "", "", ""
	}
	return SSOConfig{
		Provider:       provider,
		DisplayName:    strings.TrimSpace(os.Getenv("ARGUS_SSO_DISPLAY_NAME")),
		IssuerURL:      strings.TrimRight(strings.TrimSpace(os.Getenv("ARGUS_SSO_ISSUER_URL")), "/"),
		AuthURL:        authURL,
		TokenURL:       tokenURL,
		UserInfoURL:    userInfoURL,
		ClientID:       strings.TrimSpace(os.Getenv("ARGUS_SSO_CLIENT_ID")),
		ClientSecret:   strings.TrimSpace(os.Getenv("ARGUS_SSO_CLIENT_SECRET")),
		RedirectURL:    strings.TrimSpace(os.Getenv("ARGUS_SSO_REDIRECT_URL")),
		Scopes:         strings.TrimSpace(os.Getenv("ARGUS_SSO_SCOPES")),
		DefaultRole:    strings.TrimSpace(os.Getenv("ARGUS_SSO_DEFAULT_ROLE")),
		AllowedDomains: domains,
	}
}
