package service

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/ut"
	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/storage"
)

// TestOIDCSSOFullFlowPKCEAndExchange 验证端到端企业 OIDC SSO 登录闭环：
// Discovery 自动发现 → PKCE(S256) 登录重定向 → 回调换票 + JIT 建号 + 一次性 sso_code
// → POST /auth/sso/exchange 换取正式会话 → 重放 state/sso_code 拒绝 → 非白名单邮箱拦截。
func TestOIDCSSOFullFlowPKCEAndExchange(t *testing.T) {
	var lastChallenge string
	var userEmail = "alice@corp.example"
	var userName = "alice"

	idp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		base := "http://" + r.Host
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			_ = json.NewEncoder(w).Encode(map[string]string{
				"authorization_endpoint": base + "/authorize",
				"token_endpoint":         base + "/token",
				"userinfo_endpoint":      base + "/userinfo",
			})
		case "/token":
			_ = r.ParseForm()
			if pkceS256Challenge(r.FormValue("code_verifier")) != lastChallenge {
				http.Error(w, "pkce mismatch", http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"access_token": "idp-access-tok"})
		case "/userinfo":
			if r.Header.Get("Authorization") != "Bearer idp-access-tok" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]string{
				"preferred_username": userName,
				"email":              userEmail,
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

	// 1. 公开配置不泄密
	wCfg := ut.PerformRequest(h.Engine, "GET", "/auth/sso/config", nil)
	if wCfg.Code != http.StatusOK || !strings.Contains(wCfg.Body.String(), "企业统一认证") ||
		strings.Contains(wCfg.Body.String(), "argus-secret") {
		t.Fatalf("SSO config 异常: code=%d body=%s", wCfg.Code, wCfg.Body.String())
	}

	// 2. 发起登录拿到带 PKCE 的 302
	wLogin := ut.PerformRequest(h.Engine, "GET", "/auth/sso/login?redirect=/tasks", nil)
	if wLogin.Code != http.StatusFound {
		t.Fatalf("SSO login 期望 302，got %d", wLogin.Code)
	}
	loc, err := url.Parse(wLogin.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	state := loc.Query().Get("state")
	lastChallenge = loc.Query().Get("code_challenge")
	if state == "" || lastChallenge == "" || loc.Query().Get("code_challenge_method") != "S256" {
		t.Fatalf("缺少 PKCE 参数: %s", loc.String())
	}

	// 3. 回调换取一次性 sso_code（不把真实 session token 暴露进 URL）
	wCb := ut.PerformRequest(h.Engine, "GET", "/auth/sso/callback?code=auth-code-1&state="+url.QueryEscape(state), nil)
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
	userName = "outsider"
	userEmail = "outsider@evil.org"
	wLogin2 := ut.PerformRequest(h.Engine, "GET", "/auth/sso/login", nil)
	loc2, _ := url.Parse(wLogin2.Header().Get("Location"))
	lastChallenge = loc2.Query().Get("code_challenge")
	wCb2 := ut.PerformRequest(h.Engine, "GET", "/auth/sso/callback?code=auth-code-2&state="+url.QueryEscape(loc2.Query().Get("state")), nil)
	if !strings.Contains(wCb2.Header().Get("Location"), "sso_error=") {
		t.Fatalf("非白名单邮箱域名应被拦截并带 sso_error: %s", wCb2.Header().Get("Location"))
	}

	// 校验用户 alice 确已 JIT 落库且为非禁用态
	if u, err := store.Auths().GetUserByUsername(context.Background(), "alice"); err != nil || u.Role != "operator" {
		t.Fatalf("JIT 建号验证失败: u=%+v err=%v", u, err)
	}
}
