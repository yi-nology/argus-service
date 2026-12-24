// service_auth_sso_legacy_test.go —— #295 回归：传统 OAuth2（GitHub/GitLab）
// SSO 必须按 (合成 issuer, 稳定用户 id) 绑定账号：同名本地/其他 issuer 账号
// 不得自动匹配或首绑；缺稳定标识（id/sub）直接拒绝且不建号。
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
	"sync"
	"testing"

	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/ut"
	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/storage"
)

func TestLegacyOAuth2SSOBindsStableIdentityAndRejectsHijack(t *testing.T) {
	var mu sync.Mutex
	userinfo := map[string]any{}
	setUser := func(m map[string]any) {
		mu.Lock()
		userinfo = m
		mu.Unlock()
	}
	idp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/token":
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "tok-legacy"})
		case "/userinfo":
			if r.Header.Get("Authorization") != "Bearer tok-legacy" {
				http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
				return
			}
			mu.Lock()
			body, _ := json.Marshal(userinfo)
			mu.Unlock()
			_, _ = w.Write(body)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(idp.Close)

	store, err := storage.Open(filepath.Join(t.TempDir(), "sso-legacy.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	cfg := &config.Config{SSO: config.SSOConfig{
		Provider:     "github",
		DisplayName:  "GitHub SSO",
		IssuerURL:    idp.URL,
		AuthURL:      idp.URL + "/authorize",
		TokenURL:     idp.URL + "/token",
		UserInfoURL:  idp.URL + "/userinfo",
		ClientID:     "cid-legacy",
		ClientSecret: "csec-legacy",
		RedirectURL:  "http://argus.local/api/auth/sso/callback",
		DefaultRole:  "operator",
	}}
	if !cfg.SSO.Enabled() {
		t.Fatal("legacy SSO 配置应 Enabled")
	}
	svc := &Service{Store: store, Log: logx.Nop(), Cfg: cfg}
	h := server.New()
	RegisterSSORoutes(h, svc)

	loginAndCallback := func(t *testing.T) *url.URL {
		t.Helper()
		wLogin := ut.PerformRequest(h.Engine, "GET", "/auth/sso/login?redirect=/tasks", nil)
		if wLogin.Code != http.StatusFound {
			t.Fatalf("SSO login 期望 302, got %d body=%s", wLogin.Code, wLogin.Body.String())
		}
		cookie := ssoLoginCookie(t, wLogin)
		loc, err := url.Parse(wLogin.Header().Get("Location"))
		if err != nil {
			t.Fatal(err)
		}
		if loc.Query().Get("code_challenge_method") != "S256" {
			t.Fatalf("legacy authorize 缺 PKCE: %s", loc.String())
		}
		state := loc.Query().Get("state")
		wCb := ut.PerformRequest(h.Engine, "GET",
			"/auth/sso/callback?code=legacy-code&state="+url.QueryEscape(state), nil, cookie)
		if wCb.Code != http.StatusFound {
			t.Fatalf("callback 期望 302, got %d body=%s", wCb.Code, wCb.Body.String())
		}
		cbLoc, err := url.Parse(wCb.Header().Get("Location"))
		if err != nil {
			t.Fatal(err)
		}
		return cbLoc
	}
	exchange := func(t *testing.T, ssoCode string) (int, string) {
		t.Helper()
		body, _ := json.Marshal(map[string]string{"code": ssoCode})
		w := ut.PerformRequest(h.Engine, "POST", "/auth/sso/exchange",
			&ut.Body{Body: bytes.NewReader(body), Len: len(body)})
		return w.Code, w.Body.String()
	}
	ctx := context.Background()

	// 1. 同名本地 admin 账号禁止按用户名自动匹配/首绑。
	if _, err := store.Auths().SeedBootstrapAdmin(ctx, "boss", "BossPass2026!"); err != nil {
		t.Fatal(err)
	}
	setUser(map[string]any{"id": 777, "login": "boss", "email": "boss@corp.example"})
	cb := loginAndCallback(t)
	if se := cb.Query().Get("sso_error"); !strings.Contains(se, "已被本地账号占用") {
		t.Fatalf("同名本地 admin 应被拒绝: %s", cb.String())
	}
	if boss, err := store.Auths().GetUserByUsername(ctx, "boss"); err != nil || boss.SSOIssuer != "" || boss.SSOSubject != "" {
		t.Fatalf("本地 admin 不应被自动绑定: u=%+v err=%v", boss, err)
	}

	// 2. 同名但已绑定其他 issuer 的账号拒绝。
	if err := store.Auths().CreateUser(ctx, &storage.User{
		Username: "bound-elsewhere", PasswordHash: "x", Role: storage.RoleViewer,
		SSOIssuer: "https://other-idp.example", SSOSubject: "sub-1",
	}); err != nil {
		t.Fatal(err)
	}
	setUser(map[string]any{"id": 778, "login": "bound-elsewhere", "email": "be@corp.example"})
	cb = loginAndCallback(t)
	if se := cb.Query().Get("sso_error"); !strings.Contains(se, "已绑定其他 SSO 身份") {
		t.Fatalf("已绑定其他 issuer 的同名账号应被拒绝: %s", cb.String())
	}

	// 3. 新用户 JIT 建号绑定 legacy issuer + userinfo id。
	setUser(map[string]any{"id": 4242, "login": "carol", "email": "carol@corp.example"})
	cb = loginAndCallback(t)
	ssoCode := cb.Query().Get("sso_code")
	if ssoCode == "" {
		t.Fatalf("新用户 legacy SSO 应登录成功: %s", cb.String())
	}
	if code, body := exchange(t, ssoCode); code != http.StatusOK ||
		!strings.Contains(body, "\"username\":\"carol\"") || !strings.Contains(body, "\"role\":\"operator\"") {
		t.Fatalf("换票失败: code=%d body=%s", code, body)
	}
	carol, err := store.Auths().GetUserByUsername(ctx, "carol")
	if err != nil {
		t.Fatal(err)
	}
	wantIssuer := legacySSOIssuer(cfg.SSO)
	if carol.SSOIssuer != wantIssuer || carol.SSOSubject != "4242" || carol.Role != storage.RoleOperator {
		t.Fatalf("carol 绑定不符: u=%+v wantIssuer=%q", carol, wantIssuer)
	}

	// 4. userinfo 缺稳定标识（id/sub）必须拒绝且不建号。
	setUser(map[string]any{"login": "dave", "email": "dave@corp.example"})
	cb = loginAndCallback(t)
	if se := cb.Query().Get("sso_error"); !strings.Contains(se, "缺少稳定") {
		t.Fatalf("缺稳定标识应被拒绝: %s", cb.String())
	}
	if u, err := store.Auths().GetUserByUsername(ctx, "dave"); err == nil && u != nil {
		t.Fatalf("缺稳定标识不应建号: %+v", u)
	}

	// 5. 同 subject 改名可复用原账号（稳定身份优先于用户名）。
	setUser(map[string]any{"id": 4242, "login": "carol-renamed", "email": "carol@corp.example"})
	cb = loginAndCallback(t)
	ssoCode = cb.Query().Get("sso_code")
	if ssoCode == "" {
		t.Fatalf("同 subject 改名应登录成功: %s", cb.String())
	}
	if code, body := exchange(t, ssoCode); code != http.StatusOK || !strings.Contains(body, "\"username\":\"carol\"") {
		t.Fatalf("同 subject 应复用 carol: code=%d body=%s", code, body)
	}

	// 6. 同名 carol 但不同 id 必须拒绝。
	setUser(map[string]any{"id": 9999, "login": "carol", "email": "carol@corp.example"})
	cb = loginAndCallback(t)
	if se := cb.Query().Get("sso_error"); !strings.Contains(se, "已绑定其他 SSO 身份") {
		t.Fatalf("同名不同 id 应被拒绝: %s", cb.String())
	}
}
