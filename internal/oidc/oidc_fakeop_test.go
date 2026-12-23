package oidc

import (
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
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeOP 是可调标准 OIDC OP（Discovery / JWKS / Token / UserInfo），用于协议回归。
type fakeOP struct {
	srv *httptest.Server

	mu sync.Mutex
	// 身份配置
	issuer       string
	clientID     string
	clientSecret string
	redirectURI  string
	kid          string
	key          *rsa.PrivateKey
	signKey      *rsa.PrivateKey
	keys         map[string]*rsa.PublicKey
	// 状态与观测
	pendingChallenge string
	pendingNonce     string
	lastAuthMethod   string
	lastForm         url.Values
	tokenCalls       int
	jwksCalls        int
	// 可选覆盖（请求前设置）
	authMethods       []string
	discoveryMutate   func(map[string]any)
	tokenClaimMutate  func(map[string]any)
	tokenRespMutate   func(map[string]any)
	userinfoMutate    func(map[string]any)
	tokenStatus       int
	tokenErrBody      string
	revokeCalls       int
	revokeToken       string
	revokeHint        string
	revokeStatus      int
	disableRevocation bool
	headerAlg         string
	headerKid         string
	omitKid           bool
	omitIDToken       bool
}

func newFakeOP(t *testing.T, mutate func(*fakeOP)) *fakeOP {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	op := &fakeOP{
		clientID:     "argus-client",
		clientSecret: "argus-secret",
		redirectURI:  "http://argus.local/api/auth/sso/callback",
		kid:          "kid-1",
		key:          key,
		signKey:      key,
		keys:         map[string]*rsa.PublicKey{"kid-1": &key.PublicKey},
	}
	if mutate != nil {
		mutate(op)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", op.handleDiscovery)
	mux.HandleFunc("/.well-known/jwks.json", op.handleJWKS)
	mux.HandleFunc("/token", op.handleToken)
	mux.HandleFunc("/userinfo", op.handleUserInfo)
	mux.HandleFunc("/revoke", op.handleRevoke)
	op.srv = httptest.NewUnstartedServer(mux)
	op.srv.Start()
	op.mu.Lock()
	op.issuer = op.srv.URL
	op.mu.Unlock()
	t.Cleanup(op.srv.Close)
	return op
}

func (op *fakeOP) client(t *testing.T) *Client {
	t.Helper()
	cli, err := New(Config{
		IssuerURL:    op.issuer,
		ClientID:     op.clientID,
		ClientSecret: op.clientSecret,
		RedirectURL:  op.redirectURI,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return cli
}

func (op *fakeOP) arm(nonce, verifier string) {
	op.mu.Lock()
	op.pendingChallenge = pkceS256Challenge(verifier)
	op.pendingNonce = nonce
	op.mu.Unlock()
}

func (op *fakeOP) rotateTo(kid string) error {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return err
	}
	op.mu.Lock()
	op.kid = kid
	op.signKey = key
	op.keys[kid] = &key.PublicKey
	op.mu.Unlock()
	return nil
}

func (op *fakeOP) handleDiscovery(w http.ResponseWriter, _ *http.Request) {
	op.mu.Lock()
	issuer := op.issuer
	methods := op.authMethods
	disableRevocation := op.disableRevocation
	op.mu.Unlock()
	if methods == nil {
		methods = []string{"client_secret_basic", "client_secret_post"}
	}
	doc := map[string]any{
		"issuer":                                issuer,
		"authorization_endpoint":                issuer + "/authorize",
		"token_endpoint":                        issuer + "/token",
		"userinfo_endpoint":                     issuer + "/userinfo",
		"jwks_uri":                              issuer + "/.well-known/jwks.json",
		"response_types_supported":              []string{"code"},
		"id_token_signing_alg_values_supported": []string{"RS256"},
		"code_challenge_methods_supported":      []string{"S256"},
		"token_endpoint_auth_methods_supported": methods,
	}
	if !disableRevocation {
		doc["revocation_endpoint"] = issuer + "/revoke"
	}
	if op.discoveryMutate != nil {
		op.discoveryMutate(doc)
	}
	_ = json.NewEncoder(w).Encode(doc)
}

func (op *fakeOP) handleRevoke(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	method, id, secret, okCred := op.readClientCred(r)
	op.mu.Lock()
	op.revokeCalls++
	op.lastAuthMethod = method
	op.lastForm = r.PostForm
	op.revokeToken = r.PostForm.Get("token")
	op.revokeHint = r.PostForm.Get("token_type_hint")
	status := op.revokeStatus
	clientID, clientSecret := op.clientID, op.clientSecret
	op.mu.Unlock()
	if !okCred || id != clientID || secret != clientSecret {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"invalid_client"}`))
		return
	}
	if status != 0 {
		w.WriteHeader(status)
		return
	}
	w.WriteHeader(http.StatusOK)
}

func (op *fakeOP) handleJWKS(w http.ResponseWriter, _ *http.Request) {
	op.mu.Lock()
	op.jwksCalls++
	keys := make([]jwk, 0, len(op.keys))
	for kid, pub := range op.keys {
		keys = append(keys, jwk{
			Kty: "RSA", Use: "sig", Alg: "RS256", Kid: kid,
			N: base64.RawURLEncoding.EncodeToString(pub.N.Bytes()),
			E: base64.RawURLEncoding.EncodeToString(big.NewInt(int64(pub.E)).Bytes()),
		})
	}
	op.mu.Unlock()
	_ = json.NewEncoder(w).Encode(jwkSet{Keys: keys})
}

func (op *fakeOP) handleToken(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	method, id, secret, okCred := op.readClientCred(r)
	op.mu.Lock()
	op.tokenCalls++
	op.lastAuthMethod = method
	op.lastForm = r.PostForm
	status := op.tokenStatus
	errBody := op.tokenErrBody
	challenge := op.pendingChallenge
	nonce := op.pendingNonce
	issuer := op.issuer
	clientID := op.clientID
	omit := op.omitIDToken
	op.mu.Unlock()
	if !okCred || id != op.clientID || secret != op.clientSecret {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"invalid_client"}`))
		return
	}
	if status != 0 {
		w.WriteHeader(status)
		if errBody == "" {
			errBody = `{"error":"invalid_grant","error_description":"bad code"}`
		}
		_, _ = w.Write([]byte(errBody))
		return
	}
	form := r.PostForm
	if form.Get("grant_type") != "authorization_code" || form.Get("code") != "code-ok" ||
		form.Get("redirect_uri") != op.redirectURI || form.Get("code_verifier") == "" ||
		pkceS256Challenge(form.Get("code_verifier")) != challenge {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
		return
	}
	now := time.Now().Unix()
	claims := map[string]any{
		"iss":                issuer,
		"sub":                "user-1",
		"aud":                clientID,
		"exp":                now + 300,
		"iat":                now,
		"nonce":              nonce,
		"preferred_username": "alice",
		"email":              "alice@corp.example",
	}
	if op.tokenClaimMutate != nil {
		op.tokenClaimMutate(claims)
	}
	resp := map[string]any{
		"access_token":  "access-1",
		"token_type":    "Bearer",
		"expires_in":    3600,
		"refresh_token": "refresh-1",
		"scope":         "openid profile email",
	}
	if !omit {
		resp["id_token"] = op.signClaims(claims)
	}
	if op.tokenRespMutate != nil {
		op.tokenRespMutate(resp)
	}
	_ = json.NewEncoder(w).Encode(resp)
}

func (op *fakeOP) readClientCred(r *http.Request) (method, id, secret string, ok bool) {
	if h := r.Header.Get("Authorization"); h != "" {
		_, b64, found := strings.Cut(h, " ")
		if !found {
			return "", "", "", false
		}
		raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(b64))
		if err != nil {
			return "", "", "", false
		}
		rawID, rawSecret, found := strings.Cut(string(raw), ":")
		if !found {
			return "", "", "", false
		}
		id, err1 := url.QueryUnescape(rawID)
		secret, err2 := url.QueryUnescape(rawSecret)
		return "basic", id, secret, err1 == nil && err2 == nil
	}
	return "post", r.PostForm.Get("client_id"), r.PostForm.Get("client_secret"), true
}

func (op *fakeOP) signClaims(claims map[string]any) string {
	op.mu.Lock()
	alg := op.headerAlg
	if alg == "" {
		alg = "RS256"
	}
	kid := op.headerKid
	if kid == "" {
		kid = op.kid
	}
	key := op.signKey
	omitKid := op.omitKid
	op.mu.Unlock()
	header := map[string]any{"alg": alg, "typ": "JWT"}
	if !omitKid {
		header["kid"] = kid
	}
	hb, _ := json.Marshal(header)
	pb, _ := json.Marshal(claims)
	signingInput := base64.RawURLEncoding.EncodeToString(hb) + "." + base64.RawURLEncoding.EncodeToString(pb)
	if alg == "none" {
		return signingInput + "."
	}
	if alg != "RS256" {
		return signingInput + ".ZHVtbXk"
	}
	digest := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		return ""
	}
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func (op *fakeOP) handleUserInfo(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer access-1" {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"invalid_token"}`))
		return
	}
	body := map[string]any{
		"sub":                "user-1",
		"preferred_username": "alice",
		"nickname":           "alice",
		"email":              "alice@corp.example",
	}
	if op.userinfoMutate != nil {
		op.userinfoMutate(body)
	}
	_ = json.NewEncoder(w).Encode(body)
}

func testVerifier() string { return strings.Repeat("a", 43) }
