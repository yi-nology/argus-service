package service

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/ut"
	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/storage"
)

// ssoLoginCookie 从登录 302 响应提取浏览器绑定 Cookie，构造回调请求的 Cookie 头。
func ssoLoginCookie(t *testing.T, w *ut.ResponseRecorder) ut.Header {
	t.Helper()
	for _, raw := range w.Header().PeekAll("Set-Cookie") {
		sc := string(raw)
		name, rest, ok := strings.Cut(sc, "=")
		if !ok || !strings.HasPrefix(name, "argus_sso_") {
			continue
		}
		val, _, _ := strings.Cut(rest, ";")
		return ut.Header{Key: "Cookie", Value: name + "=" + val}
	}
	t.Fatalf("SSO login 响应缺少绑定 Cookie: %q", w.Header().PeekAll("Set-Cookie"))
	return ut.Header{}
}

// signTestJWT 按标准 OIDC RP 期望签发 RS256 ID Token（测试夹具）。
func signTestJWT(t *testing.T, key *rsa.PrivateKey, claims map[string]any) string {
	t.Helper()
	header := map[string]any{"alg": "RS256", "typ": "JWT", "kid": "kid-1"}
	hb, _ := json.Marshal(header)
	pb, _ := json.Marshal(claims)
	input := base64.RawURLEncoding.EncodeToString(hb) + "." + base64.RawURLEncoding.EncodeToString(pb)
	digest := sha256.Sum256([]byte(input))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	return input + "." + base64.RawURLEncoding.EncodeToString(sig)
}

// TestOIDCSSOFullFlowPKCEAndExchange 验证端到端标准 OIDC SSO 登录闭环：
// Discovery（issuer/能力校验）→ PKCE(S256)+nonce 登录重定向 → 回调换票 +
// RS256 ID Token 验签 + UserInfo sub 复核 + JIT 建号 + 一次性 sso_code
// → POST /auth/sso/exchange 换取正式会话 → 重放 state/sso_code 拒绝 → 非白名单邮箱拦截。
func TestOIDCSSOFullFlowPKCEAndExchange(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	var lastChallenge string
	var lastNonce string
	var userEmail = "alice@corp.example"
	var userName = "alice"
	var userSub = "user-1"
	var revokedRaw string
	var revokedHint string
	var mu sync.Mutex

	idp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		base := "http://" + r.Host
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issuer":                                base,
				"authorization_endpoint":                base + "/authorize",
				"token_endpoint":                        base + "/token",
				"userinfo_endpoint":                     base + "/userinfo",
				"jwks_uri":                              base + "/.well-known/jwks.json",
				"response_types_supported":              []string{"code"},
				"id_token_signing_alg_values_supported": []string{"RS256"},
				"code_challenge_methods_supported":      []string{"S256"},
				"token_endpoint_auth_methods_supported": []string{"client_secret_basic", "client_secret_post"},
				"revocation_endpoint":                   base + "/revoke",
			})
		case "/.well-known/jwks.json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"keys": []map[string]any{{
					"kty": "RSA", "use": "sig", "alg": "RS256", "kid": "kid-1",
					"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
					"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
				}},
			})
		case "/token":
			_ = r.ParseForm()
			_, b64, _ := strings.Cut(r.Header.Get("Authorization"), " ")
			rawCred, _ := base64.StdEncoding.DecodeString(strings.TrimSpace(b64))
			credID, credSecret, _ := strings.Cut(string(rawCred), ":")
			credID, _ = url.QueryUnescape(credID)
			credSecret, _ = url.QueryUnescape(credSecret)
			if credID != "argus-client" || credSecret != "argus-secret" {
				http.Error(w, `{"error":"invalid_client"}`, http.StatusUnauthorized)
				return
			}
			mu.Lock()
			challenge, nonce := lastChallenge, lastNonce
			mu.Unlock()
			if r.FormValue("grant_type") != "authorization_code" ||
				r.FormValue("redirect_uri") != "http://argus.local/api/auth/sso/callback" ||
				pkceS256Challenge(r.FormValue("code_verifier")) != challenge {
				http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
				return
			}
			mu.Lock()
			name, email, sub := userName, userEmail, userSub
			mu.Unlock()
			now := time.Now().Unix()
			idToken := signTestJWT(t, key, map[string]any{
				"iss": base, "sub": sub, "aud": "argus-client",
				"exp": now + 300, "iat": now, "nonce": nonce,
				"preferred_username": name, "email": email,
			})
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "idp-access-tok", "token_type": "Bearer",
				"expires_in": 3600, "id_token": idToken, "refresh_token": "refresh-tok",
			})
		case "/revoke":
			_ = r.ParseForm()
			_, b64, _ := strings.Cut(r.Header.Get("Authorization"), " ")
			rawCred, _ := base64.StdEncoding.DecodeString(strings.TrimSpace(b64))
			credID, credSecret, _ := strings.Cut(string(rawCred), ":")
			credID, _ = url.QueryUnescape(credID)
			credSecret, _ = url.QueryUnescape(credSecret)
			if credID != "argus-client" || credSecret != "argus-secret" {
				http.Error(w, `{"error":"invalid_client"}`, http.StatusUnauthorized)
				return
			}
			mu.Lock()
			revokedRaw, revokedHint = r.FormValue("token"), r.FormValue("token_type_hint")
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
		case "/userinfo":
			if r.Header.Get("Authorization") != "Bearer idp-access-tok" {
				http.Error(w, `{"error":"invalid_token"}`, http.StatusUnauthorized)
				return
			}
			mu.Lock()
			name, email, sub := userName, userEmail, userSub
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]string{
				"sub":                sub,
				"preferred_username": name,
				"email":              email,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer idp.Close()

	store, err := storage.Open(filepath.Join(t.TempDir(), "sso.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	svc := &Service{
		Store: store,
		Log:   logx.Nop(),
		Cfg: &config.Config{
			SSO: config.SSOConfig{
				Provider:       "oidc",
				DisplayName:    "企业统一认证",
				IssuerURL:      idp.URL,
				ClientID:       "argus-client",
				ClientSecret:   "argus-secret",
				RedirectURL:    "http://argus.local/api/auth/sso/callback",
				DefaultRole:    "operator",
				AllowedDomains: []string{"corp.example"},
			},
		},
	}

	h := server.New()
	RegisterSSORoutes(h, svc)
	// 第二副本：与 svc 共享同一 Store，用于验证 state / 换票票据跨副本共享
	// （多副本部署下登录、回调、换票可能落到不同 Pod）。
	svc2 := &Service{Store: store, Log: logx.Nop(), Cfg: svc.Cfg}
	h2 := server.New()
	RegisterSSORoutes(h2, svc2)

	// 1. 公开配置不泄密
	wCfg := ut.PerformRequest(h.Engine, "GET", "/auth/sso/config", nil)
	if wCfg.Code != http.StatusOK || !strings.Contains(wCfg.Body.String(), "企业统一认证") ||
		strings.Contains(wCfg.Body.String(), "argus-secret") {
		t.Fatalf("SSO config 异常: code=%d body=%s", wCfg.Code, wCfg.Body.String())
	}

	// 2. 发起登录拿到带 PKCE + nonce 的 302
	wLogin := ut.PerformRequest(h.Engine, "GET", "/auth/sso/login?redirect=/tasks", nil)
	if wLogin.Code != http.StatusFound {
		t.Fatalf("SSO login 期望 302，got %d", wLogin.Code)
	}
	loginCookie := ssoLoginCookie(t, wLogin)
	loc, err := url.Parse(wLogin.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	state := loc.Query().Get("state")
	mu.Lock()
	lastChallenge = loc.Query().Get("code_challenge")
	lastNonce = loc.Query().Get("nonce")
	mu.Unlock()
	if state == "" || lastChallenge == "" || lastNonce == "" ||
		loc.Query().Get("code_challenge_method") != "S256" ||
		loc.Query().Get("response_type") != "code" ||
		!strings.Contains(loc.Query().Get("scope"), "openid") {
		t.Fatalf("缺少 PKCE/nonce/openid 参数: %s", loc.String())
	}

	// 3. 回调换取一次性 sso_code（不把真实 session token 暴露进 URL；走第二副本）
	wCb := ut.PerformRequest(h2.Engine, "GET", "/auth/sso/callback?code=auth-code-1&state="+url.QueryEscape(state), nil, loginCookie)
	if wCb.Code != http.StatusFound {
		t.Fatalf("SSO callback 期望 302，got %d", wCb.Code)
	}
	cbLoc, _ := url.Parse(wCb.Header().Get("Location"))
	ssoCode := cbLoc.Query().Get("sso_code")
	if ssoCode == "" || cbLoc.Query().Get("from") != "/tasks" {
		t.Fatalf("callback 重定向缺 sso_code 或 from: %s", cbLoc.String())
	}

	// 4. 一次性换票拿到正式会话，二次重放必须 401
	exBody, _ := json.Marshal(map[string]string{"code": ssoCode})
	wEx := ut.PerformRequest(h.Engine, "POST", "/auth/sso/exchange",
		&ut.Body{Body: bytes.NewReader(exBody), Len: len(exBody)})
	if wEx.Code != http.StatusOK || !strings.Contains(wEx.Body.String(), `"username":"alice"`) ||
		!strings.Contains(wEx.Body.String(), `"role":"operator"`) {
		t.Fatalf("SSO exchange 失败: code=%d body=%s", wEx.Code, wEx.Body.String())
	}
	wExReplay := ut.PerformRequest(h.Engine, "POST", "/auth/sso/exchange",
		&ut.Body{Body: bytes.NewReader(exBody), Len: len(exBody)})
	if wExReplay.Code != http.StatusUnauthorized {
		t.Fatalf("sso_code 重放必须返回 401，got %d", wExReplay.Code)
	}

	// 5. 邮箱域名不在白名单内必须拒绝
	mu.Lock()
	userName = "outsider"
	userEmail = "outsider@evil.org"
	userSub = "user-out"
	mu.Unlock()
	wLogin2 := ut.PerformRequest(h.Engine, "GET", "/auth/sso/login", nil)
	loginCookie2 := ssoLoginCookie(t, wLogin2)
	loc2, _ := url.Parse(wLogin2.Header().Get("Location"))
	mu.Lock()
	lastChallenge = loc2.Query().Get("code_challenge")
	lastNonce = loc2.Query().Get("nonce")
	mu.Unlock()
	wCb2 := ut.PerformRequest(h2.Engine, "GET", "/auth/sso/callback?code=auth-code-2&state="+url.QueryEscape(loc2.Query().Get("state")), nil, loginCookie2)
	if !strings.Contains(wCb2.Header().Get("Location"), "sso_error=") {
		t.Fatalf("非白名单邮箱域名应被拦截并带 sso_error: %s", wCb2.Header().Get("Location"))
	}

	// 校验用户 alice 确已 JIT 落库且绑定 (iss, sub)
	u, err := store.Auths().GetUserByUsername(context.Background(), "alice")
	if err != nil || u.Role != "operator" || u.SSOIssuer != idp.URL || u.SSOSubject != "user-1" {
		t.Fatalf("JIT 建号/身份绑定验证失败: u=%+v err=%v", u, err)
	}

	// 6. 同用户名但不同 sub 必须拒绝（防同名 preferred_username 账号劫持）
	mu.Lock()
	userName = "alice"
	userEmail = "alice@corp.example"
	userSub = "user-2"
	mu.Unlock()
	wLogin3 := ut.PerformRequest(h.Engine, "GET", "/auth/sso/login", nil)
	loginCookie3 := ssoLoginCookie(t, wLogin3)
	loc3, _ := url.Parse(wLogin3.Header().Get("Location"))
	mu.Lock()
	lastChallenge = loc3.Query().Get("code_challenge")
	lastNonce = loc3.Query().Get("nonce")
	mu.Unlock()
	wCb3 := ut.PerformRequest(h2.Engine, "GET", "/auth/sso/callback?code=auth-code-3&state="+url.QueryEscape(loc3.Query().Get("state")), nil, loginCookie3)
	loc3cb, _ := url.Parse(wCb3.Header().Get("Location"))
	if se := loc3cb.Query().Get("sso_error"); !strings.Contains(se, "已绑定其他 SSO 身份") {
		t.Fatalf("同名不同 sub 应被拒绝，got Location=%s", wCb3.Header().Get("Location"))
	}

	// 7. 同 subject 更换 preferred_username 仍命中原账号（sub 优先于用户名）
	mu.Lock()
	userName = "alice-renamed"
	userSub = "user-1"
	mu.Unlock()
	wLogin4 := ut.PerformRequest(h.Engine, "GET", "/auth/sso/login", nil)
	loginCookie4 := ssoLoginCookie(t, wLogin4)
	loc4, _ := url.Parse(wLogin4.Header().Get("Location"))
	mu.Lock()
	lastChallenge = loc4.Query().Get("code_challenge")
	lastNonce = loc4.Query().Get("nonce")
	mu.Unlock()
	wCb4 := ut.PerformRequest(h2.Engine, "GET", "/auth/sso/callback?code=auth-code-4&state="+url.QueryEscape(loc4.Query().Get("state")), nil, loginCookie4)
	cb4, _ := url.Parse(wCb4.Header().Get("Location"))
	if cb4.Query().Get("sso_code") == "" {
		t.Fatalf("同 sub 换用户名应登录成功: %s", wCb4.Header().Get("Location"))
	}

	// 8. OP 回跳 error 参数：带清晰错误并消费 state 防重放
	wLogin5 := ut.PerformRequest(h.Engine, "GET", "/auth/sso/login", nil)
	loc5, _ := url.Parse(wLogin5.Header().Get("Location"))
	errState := loc5.Query().Get("state")
	wErr := ut.PerformRequest(h2.Engine, "GET",
		"/auth/sso/callback?error=access_denied&error_description=user+denied&state="+url.QueryEscape(errState), nil)
	errLoc, _ := url.Parse(wErr.Header().Get("Location"))
	if se := errLoc.Query().Get("sso_error"); !strings.Contains(se, "access_denied") || strings.Contains(se, "user denied") {
		t.Fatalf("error 回调只应透传安全错误码且不带 error_description: %s", wErr.Header().Get("Location"))
	}
	wReuse := ut.PerformRequest(h2.Engine, "GET",
		"/auth/sso/callback?code=auth-code-5&state="+url.QueryEscape(errState), nil)
	reuseLoc, _ := url.Parse(wReuse.Header().Get("Location"))
	if !strings.Contains(reuseLoc.Query().Get("sso_error"), "登录会话无效") {
		t.Fatalf("error 回调后 state 应已消费: %s", wReuse.Header().Get("Location"))
	}

	// 9. 缺浏览器绑定 Cookie 的回调必须被拒绝（登录 CSRF 防护），state 一并消费。
	wLogin6 := ut.PerformRequest(h.Engine, "GET", "/auth/sso/login", nil)
	loc6, _ := url.Parse(wLogin6.Header().Get("Location"))
	wCb6 := ut.PerformRequest(h2.Engine, "GET",
		"/auth/sso/callback?code=auth-code-6&state="+url.QueryEscape(loc6.Query().Get("state")), nil)
	loc6cb, _ := url.Parse(wCb6.Header().Get("Location"))
	if !strings.Contains(loc6cb.Query().Get("sso_error"), "登录会话无效") {
		t.Fatalf("缺绑定 Cookie 的回调应被拒绝: %s", wCb6.Header().Get("Location"))
	}

	// 10. 同名未绑定本地账号禁止自动首绑（防冒领本地特权账号）。
	if _, err := store.Auths().SeedBootstrapAdmin(context.Background(), "boss", "BossPass2026!"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	userName = "boss"
	userEmail = "boss@corp.example"
	userSub = "user-boss"
	mu.Unlock()
	wLogin7 := ut.PerformRequest(h.Engine, "GET", "/auth/sso/login", nil)
	loginCookie7 := ssoLoginCookie(t, wLogin7)
	loc7, _ := url.Parse(wLogin7.Header().Get("Location"))
	mu.Lock()
	lastChallenge = loc7.Query().Get("code_challenge")
	lastNonce = loc7.Query().Get("nonce")
	mu.Unlock()
	wCb7 := ut.PerformRequest(h2.Engine, "GET",
		"/auth/sso/callback?code=auth-code-7&state="+url.QueryEscape(loc7.Query().Get("state")), nil, loginCookie7)
	loc7cb, _ := url.Parse(wCb7.Header().Get("Location"))
	if !strings.Contains(loc7cb.Query().Get("sso_error"), "已被本地账号占用") {
		t.Fatalf("同名未绑定账号应被拒绝而非自动绑定: %s", wCb7.Header().Get("Location"))
	}
	boss, err := store.Auths().GetUserByUsername(context.Background(), "boss")
	if err != nil || boss.SSOIssuer != "" || boss.SSOSubject != "" {
		t.Fatalf("本地 boss 账号不应被自动绑定: u=%+v err=%v", boss, err)
	}

	// 11. 登出应撤销上游 OIDC 授权链并作废本地会话。
	exResp := wEx.Body.String()
	tokIdx := strings.Index(exResp, `"token":"`)
	if tokIdx < 0 {
		t.Fatalf("exchange 响应缺 token: %s", exResp)
	}
	rest := exResp[tokIdx+len(`"token":"`):]
	sessionTok, _, _ := strings.Cut(rest, `"`)
	if _, code := authLogout(svc, ContextWithTokenRaw(context.Background(), sessionTok)); code != http.StatusOK {
		t.Fatalf("logout 应返回 200，got %d", code)
	}
	mu.Lock()
	gotRevoked, gotHint := revokedRaw, revokedHint
	mu.Unlock()
	if gotRevoked != "refresh-tok" || gotHint != "refresh_token" {
		t.Fatalf("登出未按 RFC 7009 撤销 refresh token: token=%q hint=%q", gotRevoked, gotHint)
	}
}
