package oidc

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

// jwksFastRefreshBurst 允许短时突发几次合法密钥轮换立即刷新；超过后退避防未知 kid 洪泛。
const (
	jwksFastRefreshBurst    = 3
	jwksFloodRefreshBackoff = 5 * time.Second
)

// Claims 是已验签 ID Token 的标准声明子集。
type Claims struct {
	Subject           string
	Issuer            string
	Audiences         []string
	ExpiresAt         time.Time
	IssuedAt          time.Time
	NotBefore         time.Time
	Nonce             string
	PreferredUsername string
	Nickname          string
	Email             string
	AuthTime          time.Time
}

type keyCache struct {
	mu             sync.Mutex
	keys           map[string]*rsa.PublicKey
	fetchedAt      time.Time
	forceStreak    int
	forceWindowEnd time.Time
	sf             singleflight.Group
}

type jwkSet struct {
	Keys []jwk `json:"keys"`
}

type jwk struct {
	Kty string `json:"kty"`
	Use string `json:"use"`
	Alg string `json:"alg"`
	Kid string `json:"kid"`
	N   string `json:"n"`
	E   string `json:"e"`
}

type jwtHeader struct {
	Alg string `json:"alg"`
	Kid string `json:"kid"`
	Typ string `json:"typ"`
}

// verifyIDToken 校验 RS256 签名与标准声明（iss/aud/azp/exp/nbf/iat/nonce/sub）。
func (c *Client) verifyIDToken(ctx context.Context, jwksURL, raw, expectedNonce string) (Claims, error) {
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		return Claims{}, errors.New("oidc: ID Token 格式非法")
	}
	headerBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return Claims{}, errors.New("oidc: ID Token header 编码非法")
	}
	var hdr jwtHeader
	if err := json.Unmarshal(headerBytes, &hdr); err != nil {
		return Claims{}, errors.New("oidc: ID Token header JSON 非法")
	}
	if hdr.Alg != "RS256" {
		return Claims{}, fmt.Errorf("oidc: ID Token 签名算法不被接受: %q", hdr.Alg)
	}
	if hdr.Kid == "" {
		return Claims{}, errors.New("oidc: ID Token 缺少 kid")
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return Claims{}, errors.New("oidc: ID Token 签名编码非法")
	}
	pub, err := c.publicKey(ctx, jwksURL, hdr.Kid)
	if err != nil {
		return Claims{}, err
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(pub, crypto.SHA256, digest[:], sig); err != nil {
		return Claims{}, errors.New("oidc: ID Token 签名校验失败")
	}

	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return Claims{}, errors.New("oidc: ID Token payload 编码非法")
	}
	var rc struct {
		Iss               string          `json:"iss"`
		Sub               string          `json:"sub"`
		Aud               json.RawMessage `json:"aud"`
		Exp               int64           `json:"exp"`
		Iat               int64           `json:"iat"`
		Nbf               int64           `json:"nbf"`
		Nonce             string          `json:"nonce"`
		Azp               string          `json:"azp"`
		PreferredUsername string          `json:"preferred_username"`
		Nickname          string          `json:"nickname"`
		Email             string          `json:"email"`
		AuthTime          int64           `json:"auth_time"`
	}
	if err := json.Unmarshal(payloadBytes, &rc); err != nil {
		return Claims{}, errors.New("oidc: ID Token payload JSON 非法")
	}
	if rc.Iss != c.cfg.IssuerURL {
		return Claims{}, fmt.Errorf("oidc: ID Token issuer 不匹配（期望 %q，实际 %q）", c.cfg.IssuerURL, rc.Iss)
	}
	audiences, err := parseAudience(rc.Aud)
	if err != nil {
		return Claims{}, err
	}
	if !containsString(audiences, c.cfg.ClientID) {
		return Claims{}, fmt.Errorf("oidc: ID Token aud 不包含本客户端 %q", c.cfg.ClientID)
	}
	if len(audiences) > 1 {
		if rc.Azp == "" {
			return Claims{}, errors.New("oidc: ID Token 多 aud 时必须提供 azp")
		}
		if rc.Azp != c.cfg.ClientID {
			return Claims{}, errors.New("oidc: ID Token azp 与客户端不匹配")
		}
	} else if rc.Azp != "" && rc.Azp != c.cfg.ClientID {
		return Claims{}, errors.New("oidc: ID Token azp 与客户端不匹配")
	}
	if rc.Sub == "" {
		return Claims{}, errors.New("oidc: ID Token 缺少 sub")
	}
	now := time.Now()
	if rc.Exp == 0 {
		return Claims{}, errors.New("oidc: ID Token 缺少 exp")
	}
	if time.Unix(rc.Exp, 0).Add(clockSkew).Before(now) {
		return Claims{}, errors.New("oidc: ID Token 已过期")
	}
	if rc.Nbf > 0 && time.Unix(rc.Nbf, 0).After(now.Add(clockSkew)) {
		return Claims{}, errors.New("oidc: ID Token 尚未生效")
	}
	if rc.Iat > 0 && time.Unix(rc.Iat, 0).After(now.Add(futureSkew)) {
		return Claims{}, errors.New("oidc: ID Token iat 异常（未来时间）")
	}
	if expectedNonce != "" && rc.Nonce != expectedNonce {
		return Claims{}, errors.New("oidc: ID Token nonce 不匹配")
	}
	claims := Claims{
		Subject:           rc.Sub,
		Issuer:            rc.Iss,
		Audiences:         audiences,
		ExpiresAt:         time.Unix(rc.Exp, 0),
		Nonce:             rc.Nonce,
		PreferredUsername: strings.TrimSpace(rc.PreferredUsername),
		Nickname:          strings.TrimSpace(rc.Nickname),
		Email:             strings.TrimSpace(rc.Email),
	}
	if rc.Iat > 0 {
		claims.IssuedAt = time.Unix(rc.Iat, 0)
	}
	if rc.Nbf > 0 {
		claims.NotBefore = time.Unix(rc.Nbf, 0)
	}
	if rc.AuthTime > 0 {
		claims.AuthTime = time.Unix(rc.AuthTime, 0)
	}
	return claims, nil
}

func parseAudience(raw json.RawMessage) ([]string, error) {
	if len(raw) == 0 {
		return nil, errors.New("oidc: ID Token 缺少 aud")
	}
	var single string
	if err := json.Unmarshal(raw, &single); err == nil {
		if strings.TrimSpace(single) == "" {
			return nil, errors.New("oidc: ID Token aud 为空")
		}
		return []string{single}, nil
	}
	var many []string
	if err := json.Unmarshal(raw, &many); err != nil || len(many) == 0 {
		return nil, errors.New("oidc: ID Token aud 格式非法")
	}
	for _, a := range many {
		if strings.TrimSpace(a) == "" {
			return nil, errors.New("oidc: ID Token aud 包含空条目")
		}
	}
	return many, nil
}

// publicKey 按 kid 取公钥；未知 kid 时在冷却窗口外强制刷新一次 JWKS 缓存（密钥轮换窗口）。
func (c *Client) publicKey(ctx context.Context, jwksURL, kid string) (*rsa.PublicKey, error) {
	keys, err := c.jwksKeys(ctx, jwksURL, false)
	if err == nil {
		if pub, ok := keys[kid]; ok {
			return pub, nil
		}
	}
	keys, err2 := c.jwksKeys(ctx, jwksURL, true)
	if err2 != nil {
		if err != nil {
			return nil, err
		}
		return nil, err2
	}
	pub, ok := keys[kid]
	if !ok {
		return nil, fmt.Errorf("oidc: JWKS 中不存在 kid %q", kid)
	}
	return pub, nil
}

func (c *Client) shouldSkipForceRefreshLocked(now time.Time, force bool) bool {
	if c.jwks.keys == nil {
		return false
	}
	if !force {
		return now.Sub(c.jwks.fetchedAt) < jwksTTL
	}
	if now.Before(c.jwks.forceWindowEnd) && c.jwks.forceStreak >= jwksFastRefreshBurst {
		return now.Sub(c.jwks.fetchedAt) < jwksFloodRefreshBackoff
	}
	return false
}

func (c *Client) jwksKeys(ctx context.Context, jwksURL string, force bool) (map[string]*rsa.PublicKey, error) {
	k := c.jwks
	now := time.Now()
	k.mu.Lock()
	if c.shouldSkipForceRefreshLocked(now, force) {
		keys := k.keys
		k.mu.Unlock()
		return keys, nil
	}
	k.mu.Unlock()

	// singleflight 合并并发拉取，避免并发未知 kid 或缓存过期惊群打爆 IdP。
	val, err, _ := k.sf.Do(jwksURL, func() (any, error) {
		innerNow := time.Now()
		k.mu.Lock()
		if c.shouldSkipForceRefreshLocked(innerNow, force) {
			keys := k.keys
			k.mu.Unlock()
			return keys, nil
		}
		k.mu.Unlock()
		return c.fetchJWKs(ctx, jwksURL, force)
	})
	if err != nil {
		return nil, err
	}
	return val.(map[string]*rsa.PublicKey), nil
}

func (c *Client) fetchJWKs(ctx context.Context, jwksURL string, forced bool) (map[string]*rsa.PublicKey, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, jwksURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	res, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("oidc: JWKS 请求失败: %w", err)
	}
	defer func() { _ = res.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(res.Body, maxResponseBytes))
	if err != nil {
		return nil, fmt.Errorf("oidc: JWKS 响应读取失败: %w", err)
	}
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("oidc: JWKS HTTP %d", res.StatusCode)
	}
	var set jwkSet
	if err := json.Unmarshal(body, &set); err != nil {
		return nil, fmt.Errorf("oidc: JWKS JSON 解析失败: %w", err)
	}
	parsed := map[string]*rsa.PublicKey{}
	var lastErr error
	for _, j := range set.Keys {
		if j.Kty != "RSA" || (j.Use != "" && j.Use != "sig") || (j.Alg != "" && j.Alg != "RS256") {
			continue
		}
		if j.Kid == "" {
			continue
		}
		pub, err := parseRSAJWK(j)
		if err != nil {
			lastErr = err
			continue
		}
		parsed[j.Kid] = pub
	}
	if len(parsed) == 0 {
		if lastErr != nil {
			return nil, fmt.Errorf("oidc: JWKS 无可用 RS256 公钥（最后错误: %w）", lastErr)
		}
		return nil, errors.New("oidc: JWKS 无可用 RS256 公钥")
	}
	now := time.Now()
	c.jwks.mu.Lock()
	c.jwks.keys = parsed
	c.jwks.fetchedAt = now
	if forced {
		if !now.Before(c.jwks.forceWindowEnd) {
			c.jwks.forceWindowEnd = now.Add(jwksFloodRefreshBackoff)
			c.jwks.forceStreak = 1
		} else {
			c.jwks.forceStreak++
		}
	}
	c.jwks.mu.Unlock()
	return parsed, nil
}

func parseRSAJWK(j jwk) (*rsa.PublicKey, error) {
	if j.N == "" || j.E == "" {
		return nil, errors.New("oidc: JWKS RSA 公钥缺少 n/e")
	}
	nBytes, err := base64.RawURLEncoding.DecodeString(j.N)
	if err != nil {
		return nil, errors.New("oidc: JWKS n 编码非法")
	}
	eBytes, err := base64.RawURLEncoding.DecodeString(j.E)
	if err != nil {
		return nil, errors.New("oidc: JWKS e 编码非法")
	}
	n := new(big.Int).SetBytes(nBytes)
	if n.Sign() <= 0 {
		return nil, errors.New("oidc: JWKS n 非法")
	}
	if len(eBytes) == 0 || len(eBytes) > 4 {
		return nil, errors.New("oidc: JWKS e 非法")
	}
	e := 0
	for _, b := range eBytes {
		e = e<<8 | int(b)
	}
	if e < 3 {
		return nil, errors.New("oidc: JWKS e 非法")
	}
	return &rsa.PublicKey{N: n, E: e}, nil
}
