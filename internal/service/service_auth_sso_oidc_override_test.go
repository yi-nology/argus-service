package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/oidc"
)

// TestStandardOIDCIgnoresResidualExplicitEndpoints 残留的显式端点配置不得影响
// oidc provider（#315）：授权跳转必须指向 issuer Discovery 文档声明的端点。
func TestStandardOIDCIgnoresResidualExplicitEndpoints(t *testing.T) {
	var base string
	idp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/.well-known/openid-configuration" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                           base,
			"authorization_endpoint":           base + "/discovered/authorize",
			"token_endpoint":                   base + "/discovered/token",
			"userinfo_endpoint":                base + "/discovered/userinfo",
			"jwks_uri":                         base + "/discovered/jwks",
			"code_challenge_methods_supported": []string{"S256"},
		})
	}))
	defer idp.Close()
	base = idp.URL

	mgr := newSSOManager()
	cfg := config.SSOConfig{
		Provider:     "oidc",
		IssuerURL:    base,
		ClientID:     "argus-client",
		ClientSecret: "argus-secret",
		RedirectURL:  "https://argus.local/api/auth/sso/callback",
		// 旧式显式端点残留（可能来自 env）：oidc 必须忽略它们。
		AuthURL:     "https://old.example/authorize",
		TokenURL:    "https://old.example/token",
		UserInfoURL: "https://old.example/userinfo",
	}
	cli, err := mgr.standardOIDC(cfg)
	if err != nil {
		t.Fatalf("oidc 配置应忽略残留显式端点并成功构造: %v", err)
	}
	target, err := cli.AuthorizeURL(context.Background(), oidc.AuthRequest{
		State: "s1", Nonce: "n1", CodeVerifier: strings.Repeat("v", 64),
	})
	if err != nil {
		t.Fatalf("AuthorizeURL: %v", err)
	}
	u, err := url.Parse(target)
	if err != nil {
		t.Fatal(err)
	}
	if u.Host != idpURLHost(base) || u.Path != "/discovered/authorize" {
		t.Fatalf("授权端点必须来自 Discovery，实际 %s", target)
	}
}

func idpURLHost(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Host
}
