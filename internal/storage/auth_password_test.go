package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"strings"
	"testing"
)

func TestPasswordPBKDF2AndLegacyTransparentUpgrade(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "pwd.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	ctx := context.Background()

	// 1. 新哈希必须采用 PBKDF2-HMAC-SHA256 格式
	salt, err := RandomSalt()
	if err != nil {
		t.Fatal(err)
	}
	h := HashPassword(salt, "StrongPass2026!")
	if !strings.HasPrefix(h, "pbkdf2$sha256$") {
		t.Fatalf("新密码哈希必须是 pbkdf2$sha256$ 前缀，got %q", h)
	}
	if !VerifyPassword(salt, "StrongPass2026!", h) {
		t.Fatal("正确密码应通过校验")
	}
	if VerifyPassword(salt, "WrongPass2026!", h) {
		t.Fatal("错误密码不得通过校验")
	}

	// 2. 模拟历史单轮 SHA-256 用户，首次登录通过后自动透明升级为 PBKDF2
	oldSum := sha256.Sum256([]byte(salt + ":LegacyPass123"))
	oldHash := hex.EncodeToString(oldSum[:])
	if err := s.Auths().CreateUser(ctx, &User{
		ID: "u-legacy", Username: "legacy-user", Role: RoleViewer,
		PasswordHash: oldHash, Salt: salt,
	}); err != nil {
		t.Fatal(err)
	}
	u, err := s.Auths().VerifyLogin(ctx, "legacy-user", "LegacyPass123")
	if err != nil || u == nil {
		t.Fatalf("历史 SHA-256 用户首次登录应兼容通过: u=%v err=%v", u, err)
	}
	reloaded, err := s.Auths().GetUserByUsername(ctx, "legacy-user")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(reloaded.PasswordHash, "pbkdf2$sha256$") {
		t.Fatalf("历史密码登录成功后应自动升级为 PBKDF2，got %q", reloaded.PasswordHash)
	}
	// 升级后二次登录依然正常
	if _, err := s.Auths().VerifyLogin(ctx, "legacy-user", "LegacyPass123"); err != nil {
		t.Fatalf("升级后二次登录失败: %v", err)
	}
}

func TestValidatePasswordStrength(t *testing.T) {
	bad := []string{"short1", "12345678", "password", "admin123", "abcdefgh"}
	for _, p := range bad {
		if err := ValidatePasswordStrength(p); err == nil {
			t.Errorf("弱口令 %q 应被拒绝", p)
		}
	}
	good := []string{"Argus2026!", "myPass123", "correcthorsebatterystaple"}
	for _, p := range good {
		if err := ValidatePasswordStrength(p); err != nil {
			t.Errorf("合规口令 %q 不应被拒绝: %v", p, err)
		}
	}
}
