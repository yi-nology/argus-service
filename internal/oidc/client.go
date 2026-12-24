package oidc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/oekit/pkg/httpjson"
)

const (
	defaultHTTPTimeout = 10 * time.Second
	maxResponseBytes   = 1 << 20
	discoveryTTL       = 30 * time.Minute
	jwksTTL            = 30 * time.Minute
	clockSkew          = 30 * time.Second
	futureSkew         = 5 * time.Minute
	discoveryPath      = "/.well-known/openid-configuration"
)

// Config 标准 OIDC RP 配置。
type Config struct {
	// IssuerURL OIDC issuer（无尾斜杠），Discovery 将从其下加载规范文档。
	IssuerURL    string
	ClientID     string
	ClientSecret string
	RedirectURL  string
	// Scopes 缺省 openid profile email；显式配置必须包含 openid。
	Scopes string
	// HTTPClient 可选（缺省 10s 超时）。
	HTTPClient *http.Client
	// 显式端点覆盖字段已废弃：标准 OIDC 一律以 Discovery 文档为准，New 会拒绝
	// 任何非空的显式端点覆盖（防止旧 env/旧配置把授权/换票导向非 issuer 主机）。
	// 字段保留仅避免调用方编译破坏。
	AuthURL     string
	TokenURL    string
	UserInfoURL string
	JWKSURL     string
}

// Client 是并发安全的标准 OIDC RP 客户端（Discovery / JWKS 进程内缓存）。
type Client struct {
	cfg  Config
	http *http.Client

	discMu sync.Mutex
	disc   *resolvedEndpoints
	discAt time.Time

	jwks *keyCache
}

// New 校验配置并构造客户端。
func New(cfg Config) (*Client, error) {
	cfg.IssuerURL = strings.TrimRight(strings.TrimSpace(cfg.IssuerURL), "/")
	cfg.ClientID = strings.TrimSpace(cfg.ClientID)
	cfg.ClientSecret = strings.TrimSpace(cfg.ClientSecret)
	cfg.RedirectURL = strings.TrimSpace(cfg.RedirectURL)
	cfg.Scopes = strings.TrimSpace(cfg.Scopes)
	if cfg.IssuerURL == "" {
		return nil, errors.New("oidc: issuer 不能为空")
	}
	if err := validateSecureEndpointURL(cfg.IssuerURL); err != nil {
		return nil, fmt.Errorf("oidc: issuer 非法: %w", err)
	}
	if cfg.ClientID == "" {
		return nil, errors.New("oidc: client_id 不能为空")
	}
	if cfg.RedirectURL == "" {
		return nil, errors.New("oidc: redirect_uri 不能为空")
	}
	if err := validateEndpointURL(cfg.RedirectURL); err != nil {
		return nil, fmt.Errorf("oidc: redirect_uri 非法: %w", err)
	}
	if cfg.Scopes == "" {
		cfg.Scopes = "openid profile email"
	}
	if !containsString(strings.Fields(cfg.Scopes), "openid") {
		return nil, errors.New("oidc: scope 必须包含 openid")
	}
	for name, raw := range map[string]string{
		"auth_url": cfg.AuthURL, "token_url": cfg.TokenURL,
		"userinfo_url": cfg.UserInfoURL, "jwks_url": cfg.JWKSURL,
	} {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		// 显式端点覆盖一律拒绝：oidc provider 只能走 issuer 的 Discovery 文档，
		// 不接受任何覆盖（fail-closed，避免残留配置静默改道）。
		return nil, fmt.Errorf("oidc: 不接受显式端点覆盖 %s（oidc 一律走 Discovery）", name)
	}
	cli := cfg.HTTPClient
	if cli == nil {
		cli = &http.Client{Timeout: defaultHTTPTimeout}
	}
	return &Client{cfg: cfg, http: cli, jwks: &keyCache{}}, nil
}

// Issuer 返回规范化后的 issuer。
func (c *Client) Issuer() string { return c.cfg.IssuerURL }

type discoveryDocument struct {
	Issuer                            string   `json:"issuer"`
	AuthorizationEndpoint             string   `json:"authorization_endpoint"`
	TokenEndpoint                     string   `json:"token_endpoint"`
	UserinfoEndpoint                  string   `json:"userinfo_endpoint"`
	JwksURI                           string   `json:"jwks_uri"`
	RevocationEndpoint                string   `json:"revocation_endpoint"`
	ResponseTypesSupported            []string `json:"response_types_supported"`
	IDTokenSigningAlgValuesSupported  []string `json:"id_token_signing_alg_values_supported"`
	CodeChallengeMethodsSupported     []string `json:"code_challenge_methods_supported"`
	TokenEndpointAuthMethodsSupported []string `json:"token_endpoint_auth_methods_supported"`
}

type resolvedEndpoints struct {
	authorizationURL string
	tokenURL         string
	userInfoURL      string
	jwksURL          string
	revocationURL    string
	// tokenAuthMethod：basic | post（按 discovery 声明选择；缺省按规范为 basic）。
	tokenAuthMethod string
}

// endpoints 解析（并缓存）Discovery 且校验 issuer 与协议能力。
func (c *Client) endpoints(ctx context.Context) (resolvedEndpoints, error) {
	c.discMu.Lock()
	if c.disc != nil && time.Since(c.discAt) < discoveryTTL {
		ep := *c.disc
		c.discMu.Unlock()
		return ep, nil
	}
	c.discMu.Unlock()

	doc, err := c.fetchDiscovery(ctx)
	if err != nil {
		return resolvedEndpoints{}, err
	}
	ep, err := c.validateDiscovery(doc)
	if err != nil {
		return resolvedEndpoints{}, err
	}
	c.discMu.Lock()
	c.disc = &ep
	c.discAt = time.Now()
	c.discMu.Unlock()
	return ep, nil
}

func (c *Client) fetchDiscovery(ctx context.Context) (discoveryDocument, error) {
	raw, err := httpjson.DoRaw(ctx, c.http, httpjson.Request{
		Method: http.MethodGet,
		URL:    c.cfg.IssuerURL + discoveryPath,
		Header: func(h http.Header) { h.Set("Accept", "application/json") },
	}, maxResponseBytes)
	if err != nil {
		return discoveryDocument{}, fmt.Errorf("oidc: discovery 请求失败: %w", err)
	}
	if raw.StatusCode != http.StatusOK {
		return discoveryDocument{}, fmt.Errorf("oidc: discovery HTTP %d", raw.StatusCode)
	}
	if raw.Truncated {
		return discoveryDocument{}, fmt.Errorf("oidc: discovery 响应超过 %d 字节上限", maxResponseBytes)
	}
	var doc discoveryDocument
	if err := json.Unmarshal(raw.Body, &doc); err != nil {
		return discoveryDocument{}, fmt.Errorf("oidc: discovery JSON 解析失败: %w", err)
	}
	return doc, nil
}

func (c *Client) validateDiscovery(doc discoveryDocument) (resolvedEndpoints, error) {
	if doc.Issuer != c.cfg.IssuerURL {
		return resolvedEndpoints{}, fmt.Errorf("oidc: discovery issuer 不匹配（期望 %q，实际 %q）", c.cfg.IssuerURL, doc.Issuer)
	}
	// 端点单源 = Discovery 文档（New 已拒绝显式端点覆盖：配置字段不会生效）。
	ep := resolvedEndpoints{
		authorizationURL: strings.TrimSpace(doc.AuthorizationEndpoint),
		tokenURL:         strings.TrimSpace(doc.TokenEndpoint),
		userInfoURL:      strings.TrimSpace(doc.UserinfoEndpoint),
		jwksURL:          strings.TrimSpace(doc.JwksURI),
		revocationURL:    strings.TrimSpace(doc.RevocationEndpoint),
	}
	for name, raw := range map[string]string{
		"authorization_endpoint": ep.authorizationURL,
		"token_endpoint":         ep.tokenURL,
		"userinfo_endpoint":      ep.userInfoURL,
		"jwks_uri":               ep.jwksURL,
	} {
		if raw == "" {
			return resolvedEndpoints{}, fmt.Errorf("oidc: discovery 缺少 %s", name)
		}
		if err := validateSecureEndpointURL(raw); err != nil {
			return resolvedEndpoints{}, fmt.Errorf("oidc: discovery %s 非法: %w", name, err)
		}
	}
	if ep.revocationURL != "" {
		if err := validateSecureEndpointURL(ep.revocationURL); err != nil {
			ep.revocationURL = ""
		}
	}
	if len(doc.ResponseTypesSupported) > 0 && !containsString(doc.ResponseTypesSupported, "code") {
		return resolvedEndpoints{}, errors.New("oidc: OP 不支持 authorization code 流程")
	}
	if len(doc.IDTokenSigningAlgValuesSupported) > 0 && !containsString(doc.IDTokenSigningAlgValuesSupported, "RS256") {
		return resolvedEndpoints{}, errors.New("oidc: OP 未声明支持 RS256 ID Token")
	}
	if !containsString(doc.CodeChallengeMethodsSupported, "S256") {
		return resolvedEndpoints{}, errors.New("oidc: OP 未声明支持 PKCE S256")
	}
	methods := doc.TokenEndpointAuthMethodsSupported
	switch {
	case len(methods) == 0 || containsString(methods, "client_secret_basic"):
		ep.tokenAuthMethod = "basic"
	case containsString(methods, "client_secret_post"):
		ep.tokenAuthMethod = "post"
	default:
		return resolvedEndpoints{}, errors.New("oidc: OP 不支持 client_secret_basic / client_secret_post 客户端认证")
	}
	return ep, nil
}

// validateSecureEndpointURL 约束 issuer 与 IdP 端点必须 HTTPS（本机回环地址仅用于本地测试）。
func validateSecureEndpointURL(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return err
	}
	if u.Host == "" {
		return errors.New("缺少 host")
	}
	if u.User != nil {
		return errors.New("不允许携带用户信息")
	}
	if u.Scheme == "https" {
		return nil
	}
	if u.Scheme == "http" && isLoopbackHost(u.Hostname()) {
		return nil
	}
	return errors.New("仅允许 https（本机回环地址除外）")
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func validateEndpointURL(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return err
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return errors.New("仅允许 http/https")
	}
	if u.Host == "" {
		return errors.New("缺少 host")
	}
	return nil
}

func containsString(list []string, want string) bool { return slices.Contains(list, want) }

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v = strings.TrimSpace(v); v != "" {
			return v
		}
	}
	return ""
}
