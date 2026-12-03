// secret_box.go —— 平台凭据静态信封加密（AES-256-GCM + 密钥轮换 + 历史明文兼容）。
//
// 环境变量：
//   - ARGUS_SECRETS_MASTER_KEY：当前主加密密钥（64 hex 原始 32B，或任意字符串 SHA-256 派生）；
//   - ARGUS_SECRETS_PREVIOUS_KEYS：逗号分隔历史轮换密钥（读时依次回退解密，写时恒用新主密钥）。
//
// 密文格式：enc:v1:<base64(nonce12 || ciphertext || gcmTag16)>（前缀自标识，适配既有列宽）。
package storage

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"

	"gorm.io/gorm/clause"

	"github.com/yi-nology/argus/internal/tenant"
)

const (
	encPrefixV1          = "enc:v1:"
	envSecretsMasterKey  = "ARGUS_SECRETS_MASTER_KEY"
	envSecretsPrevKeys   = "ARGUS_SECRETS_PREVIOUS_KEYS"
	maxPreviousSecretKey = 8
)

// ErrSecretDecryptFailed 平台凭据密文解密失败（主密钥或历史密钥不匹配）。
var ErrSecretDecryptFailed = errors.New("storage: 平台凭据解密失败，请核对 ARGUS_SECRETS_MASTER_KEY / ARGUS_SECRETS_PREVIOUS_KEYS")

type secretBox struct {
	mu      sync.RWMutex
	current []byte
	prev    [][]byte
}

func deriveAES256Key(raw string) []byte {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	if b, err := hex.DecodeString(raw); err == nil && len(b) == 32 {
		return b
	}
	sum := sha256.Sum256([]byte(raw))
	return sum[:]
}

func loadSecretBoxFromEnv() *secretBox {
	box := &secretBox{}
	if k := deriveAES256Key(os.Getenv(envSecretsMasterKey)); len(k) == 32 {
		box.current = k
	}
	for _, item := range strings.Split(os.Getenv(envSecretsPrevKeys), ",") {
		if len(box.prev) >= maxPreviousSecretKey {
			break
		}
		if k := deriveAES256Key(item); len(k) == 32 {
			box.prev = append(box.prev, k)
		}
	}
	return box
}

func (b *secretBox) enabled() bool {
	if b == nil {
		return false
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	return len(b.current) == 32
}

func (b *secretBox) seal(plain string) (string, error) {
	if plain == "" || strings.HasPrefix(plain, encPrefixV1) || !b.enabled() {
		return plain, nil
	}
	b.mu.RLock()
	key := b.current
	b.mu.RUnlock()

	block, err := aes.NewCipher(key)
	if err != nil {
		return "", fmt.Errorf("storage: init aes cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", fmt.Errorf("storage: init aes-gcm: %w", err)
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", fmt.Errorf("storage: generate nonce: %w", err)
	}
	sealed := gcm.Seal(nonce, nonce, []byte(plain), nil)
	return encPrefixV1 + base64.StdEncoding.EncodeToString(sealed), nil
}

func (b *secretBox) open(val string) (string, error) {
	if val == "" || !strings.HasPrefix(val, encPrefixV1) {
		return val, nil // 历史明文行平滑兼容
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(val, encPrefixV1))
	if err != nil {
		return "", ErrSecretDecryptFailed
	}
	if b == nil {
		return "", ErrSecretDecryptFailed
	}
	b.mu.RLock()
	keys := make([][]byte, 0, 1+len(b.prev))
	if len(b.current) == 32 {
		keys = append(keys, b.current)
	}
	keys = append(keys, b.prev...)
	b.mu.RUnlock()

	for _, key := range keys {
		if plain, ok := openWithKey(key, raw); ok {
			return plain, nil
		}
	}
	return "", ErrSecretDecryptFailed
}

func openWithKey(key, sealed []byte) (string, bool) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", false
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", false
	}
	ns := gcm.NonceSize()
	if len(sealed) < ns+gcm.Overhead() {
		return "", false
	}
	plain, err := gcm.Open(nil, sealed[:ns], sealed[ns:], nil)
	if err != nil {
		return "", false
	}
	return string(plain), true
}

func secretBoxOf(s *Store) *secretBox {
	if s.secrets == nil {
		s.secrets = loadSecretBoxFromEnv()
	}
	return s.secrets
}

func reloadSecretBox(s *Store) {
	s.secrets = loadSecretBoxFromEnv()
}

func encryptPlatformSecrets(s *Store, src *PlatformAccount) (*PlatformAccount, error) {
	cp := *src
	box := secretBoxOf(s)
	var err error
	if cp.Token, err = box.seal(cp.Token); err != nil {
		return nil, err
	}
	if cp.WriteToken, err = box.seal(cp.WriteToken); err != nil {
		return nil, err
	}
	if cp.Secret, err = box.seal(cp.Secret); err != nil {
		return nil, err
	}
	return &cp, nil
}

func decryptPlatformSecrets(s *Store, row *PlatformAccount) error {
	if row == nil {
		return nil
	}
	box := secretBoxOf(s)
	var err error
	if row.Token, err = box.open(row.Token); err != nil {
		return err
	}
	if row.WriteToken, err = box.open(row.WriteToken); err != nil {
		return err
	}
	if row.Secret, err = box.open(row.Secret); err != nil {
		return err
	}
	return nil
}

// rotatePlatformAccountSecrets 用当前主密钥原地重加密全部 platform_accounts 凭据行
// （覆盖历史明文行与旧主密钥密文行）。主密钥未启用时返回 (0, nil)。
func rotatePlatformAccountSecrets(s *Store, ctx context.Context) (int, error) {
	box := secretBoxOf(s)
	if !box.enabled() {
		return 0, nil
	}
	ctx = tenant.WithoutScope(ctx)
	rotated := 0
	err := s.withWrite(func() error {
		var rows []PlatformAccount
		if err := s.db.WithContext(ctx).
			Where("tenant_id = ?", platformAccountDefaultTenant).
			Order(clause.OrderByColumn{Column: clause.Column{Name: "key"}}).
			Find(&rows).Error; err != nil {
			return err
		}
		for i := range rows {
			r := &rows[i]
			if err := decryptPlatformSecrets(s, r); err != nil {
				return fmt.Errorf("storage: 轮换平台 %s 解密失败: %w", r.Key, err)
			}
			enc, err := encryptPlatformSecrets(s, r)
			if err != nil {
				return fmt.Errorf("storage: 轮换平台 %s 加密失败: %w", r.Key, err)
			}
			sets := map[string]any{}
			if enc.Token != "" {
				sets["token"] = enc.Token
			}
			if enc.WriteToken != "" {
				sets["write_token"] = enc.WriteToken
			}
			if enc.Secret != "" {
				sets["secret"] = enc.Secret
			}
			if len(sets) == 0 {
				continue
			}
			if err := s.db.WithContext(ctx).Model(&PlatformAccount{}).
				Where(&PlatformAccount{TenantID: platformAccountDefaultTenant, Key: r.Key}).
				Updates(sets).Error; err != nil {
				return err
			}
			rotated++
		}
		return nil
	})
	return rotated, err
}
