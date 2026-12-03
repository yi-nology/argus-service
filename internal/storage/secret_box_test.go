package storage

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

// TestPlatformAccountSecretEncryptionAndRotation 验证：
//  1. 配置 ARGUS_SECRETS_MASTER_KEY 后，platform_accounts 的 Token/WriteToken/Secret 落库为 enc:v1: 密文；
//  2. GetPlatformAccount / ListPlatformAccounts 透明还原明文；
//  3. 轮换主密钥并把旧密钥放入 ARGUS_SECRETS_PREVIOUS_KEYS 后仍可解密历史密文，
//     调用 RotatePlatformAccountSecrets 后全表原地重加密为新主密钥密文；
//  4. 去掉旧密钥后仅靠新主密钥仍可正常解密；若提供错误密钥则明确报错不返回密文。
func TestPlatformAccountSecretEncryptionAndRotation(t *testing.T) {
	t.Setenv("ARGUS_SECRETS_MASTER_KEY", "enterprise-master-key-v1-secret-material")
	t.Setenv("ARGUS_SECRETS_PREVIOUS_KEYS", "")

	dbPath := filepath.Join(t.TempDir(), "secrets.db")
	s, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	ctx := context.Background()

	in := &PlatformAccount{
		Key: "gitlab", Name: "内网 GitLab", Type: "gitlab",
		BaseURL: "https://git.corp.local",
		Token:   "glpat-read-secret-111", WriteToken: "glpat-write-secret-222", Secret: "whsec-333",
	}
	if err := s.UpsertPlatformAccount(ctx, in); err != nil {
		t.Fatalf("UpsertPlatformAccount: %v", err)
	}

	// 裸查数据库：严禁明文落盘
	var rawTok, rawWrite, rawSec string
	row := s.db.Raw("SELECT token, write_token, secret FROM platform_accounts WHERE tenant_id = 'default' AND key = 'gitlab'").Row()
	if err := row.Scan(&rawTok, &rawWrite, &rawSec); err != nil {
		t.Fatalf("raw scan: %v", err)
	}
	for name, val := range map[string]string{"token": rawTok, "write_token": rawWrite, "secret": rawSec} {
		if !strings.HasPrefix(val, "enc:v1:") {
			t.Fatalf("%s 未加密落库: %q", name, val)
		}
		if strings.Contains(val, "secret") || strings.Contains(val, "whsec") {
			t.Fatalf("%s 密文泄漏明文片段: %q", name, val)
		}
	}

	// 透明解密读出
	got, err := s.GetPlatformAccount(ctx, "gitlab")
	if err != nil || got == nil {
		t.Fatalf("GetPlatformAccount: got=%v err=%v", got, err)
	}
	if got.Token != "glpat-read-secret-111" || got.WriteToken != "glpat-write-secret-222" || got.Secret != "whsec-333" {
		t.Fatalf("解密还原不符: %+v", got)
	}
	list, err := s.ListPlatformAccounts(ctx)
	if err != nil || len(list) != 1 || list[0].Token != "glpat-read-secret-111" {
		t.Fatalf("ListPlatformAccounts 未正确解密: list=%+v err=%v", list, err)
	}

	// 模拟轮换到新主密钥 v2，v1 移入 PREVIOUS_KEYS
	t.Setenv("ARGUS_SECRETS_MASTER_KEY", "enterprise-master-key-v2-rotated")
	t.Setenv("ARGUS_SECRETS_PREVIOUS_KEYS", "enterprise-master-key-v1-secret-material")
	s.ReloadSecretBox()

	got2, err := s.GetPlatformAccount(ctx, "gitlab")
	if err != nil || got2.Token != "glpat-read-secret-111" {
		t.Fatalf("轮换过渡期应借旧密钥解密: got=%+v err=%v", got2, err)
	}
	rotated, err := s.RotatePlatformAccountSecrets(ctx)
	if err != nil || rotated != 1 {
		t.Fatalf("RotatePlatformAccountSecrets: rotated=%d err=%v", rotated, err)
	}

	// 下线旧密钥后，纯新主密钥应可无障碍解密
	t.Setenv("ARGUS_SECRETS_PREVIOUS_KEYS", "")
	s.ReloadSecretBox()
	got3, err := s.GetPlatformAccount(ctx, "gitlab")
	if err != nil || got3.Token != "glpat-read-secret-111" {
		t.Fatalf("重加密后应仅靠 v2 解密: got=%+v err=%v", got3, err)
	}

	// 错误密钥：必须明确返回解密错误，绝不把 enc:v1: 原样返回给上层
	t.Setenv("ARGUS_SECRETS_MASTER_KEY", "totally-wrong-key")
	s.ReloadSecretBox()
	if _, err := s.GetPlatformAccount(ctx, "gitlab"); err == nil {
		t.Fatal("错误主密钥必须返回解密错误")
	}
}

// TestPlatformAccountLegacyPlaintextCompatibility 验证存量明文记录在启用加密后可平滑读出并原地升级。
func TestPlatformAccountLegacyPlaintextCompatibility(t *testing.T) {
	t.Setenv("ARGUS_SECRETS_MASTER_KEY", "")
	t.Setenv("ARGUS_SECRETS_PREVIOUS_KEYS", "")

	s, err := Open(filepath.Join(t.TempDir(), "legacy.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	ctx := context.Background()

	if err := s.UpsertPlatformAccount(ctx, &PlatformAccount{
		Key: "github", Name: "GH", Type: "github", Token: "ghp_legacy_plain",
	}); err != nil {
		t.Fatal(err)
	}

	// 后续启用主密钥：历史明文兼容读出，Rotate 后升级为密文
	t.Setenv("ARGUS_SECRETS_MASTER_KEY", "new-key-enabled")
	s.ReloadSecretBox()
	got, err := s.GetPlatformAccount(ctx, "github")
	if err != nil || got.Token != "ghp_legacy_plain" {
		t.Fatalf("历史明文应兼容读出: got=%+v err=%v", got, err)
	}
	if n, err := s.RotatePlatformAccountSecrets(ctx); err != nil || n != 1 {
		t.Fatalf("历史明文 Rotate 应重加密 1 行: n=%d err=%v", n, err)
	}
	var raw string
	_ = s.db.Raw("SELECT token FROM platform_accounts WHERE key = 'github'").Row().Scan(&raw)
	if !strings.HasPrefix(raw, "enc:v1:") {
		t.Fatalf("Rotate 后历史明文应升级为密文，got %q", raw)
	}
}
