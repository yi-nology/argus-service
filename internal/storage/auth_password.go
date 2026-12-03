// auth_password.go —— 密码哈希（PBKDF2-HMAC-SHA256 210,000 轮）、常数时间校验、
// 历史单轮 SHA-256 兼容与透明升级判定、密码强度校验及高强度随机临时密码生成。
package storage

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"strconv"
	"strings"
	"unicode"
)

const (
	// pbkdf2Prefix 现代密码哈希格式前缀：pbkdf2$sha256$<iter>$<64-hex>（总长 <= 90，适配 size:128 列）。
	pbkdf2Prefix      = "pbkdf2$sha256$"
	defaultPBKDF2Iter = 210000
	pbkdf2KeyLen      = 32
)

var commonWeakPasswords = map[string]struct{}{
	"12345678": {}, "123456789": {}, "1234567890": {}, "87654321": {},
	"password": {}, "password1": {}, "password123": {}, "passw0rd": {},
	"admin123": {}, "admin1234": {}, "administrator": {}, "qwerty123": {},
	"qwertyui": {}, "iloveyou": {}, "welcome1": {}, "letmein1": {},
	"changeme": {}, "changeme1": {}, "default1": {}, "argus123": {},
}

// HashPassword 使用标准库 PBKDF2-HMAC-SHA256（210,000 轮）生成强密码哈希。
func HashPassword(salt, password string) string {
	dk, err := pbkdf2.Key(sha256.New, password, []byte(salt), defaultPBKDF2Iter, pbkdf2KeyLen)
	if err != nil {
		// 参数均为常量，不会失败；极端异常保底走固定派生
		return legacySHA256Password(salt, password)
	}
	return fmt.Sprintf("%s%d$%s", pbkdf2Prefix, defaultPBKDF2Iter, hex.EncodeToString(dk))
}

func legacySHA256Password(salt, password string) string {
	sum := sha256.Sum256([]byte(salt + ":" + password))
	return hex.EncodeToString(sum[:])
}

// IsLegacyPasswordHash 判断库内哈希是否为旧版单轮 SHA-256（供登录成功后透明升级）。
func IsLegacyPasswordHash(stored string) bool {
	return stored != "" && !strings.HasPrefix(stored, pbkdf2Prefix)
}

// VerifyPassword 常数时间校验密码（兼容 PBKDF2 新格式与历史单轮 SHA-256 格式）。
func VerifyPassword(salt, password, storedHash string) bool {
	if storedHash == "" {
		return false
	}
	if strings.HasPrefix(storedHash, pbkdf2Prefix) {
		rest := strings.TrimPrefix(storedHash, pbkdf2Prefix)
		iterStr, expectedHex, ok := strings.Cut(rest, "$")
		if !ok || expectedHex == "" {
			return false
		}
		iter, err := strconv.Atoi(iterStr)
		if err != nil || iter < 10000 || iter > 2000000 {
			return false
		}
		expected, err := hex.DecodeString(expectedHex)
		if err != nil || len(expected) == 0 {
			return false
		}
		dk, err := pbkdf2.Key(sha256.New, password, []byte(salt), iter, len(expected))
		if err != nil {
			return false
		}
		return subtle.ConstantTimeCompare(dk, expected) == 1
	}
	// 兼容旧版 64-hex SHA-256 哈希，同样采用常数时间比较
	legacy := legacySHA256Password(salt, password)
	return subtle.ConstantTimeCompare([]byte(legacy), []byte(storedHash)) == 1
}

// ValidatePasswordStrength 校验企业级口令强度：
//   - 至少 8 个字符；
//   - 禁止常见弱口令；
//   - 8~11 位须同时包含字母与数字；>=12 位的高熵长短语直接放行。
func ValidatePasswordStrength(password string) error {
	if len(password) < 8 {
		return errors.New("auth: 密码长度至少 8 位")
	}
	if _, weak := commonWeakPasswords[strings.ToLower(strings.TrimSpace(password))]; weak {
		return errors.New("auth: 密码过于常见，请设置更复杂的口令")
	}
	if len(password) >= 12 {
		return nil
	}
	var hasLetter, hasDigit bool
	for _, r := range password {
		if unicode.IsLetter(r) {
			hasLetter = true
		} else if unicode.IsDigit(r) {
			hasDigit = true
		}
	}
	if !hasLetter || !hasDigit {
		return errors.New("auth: 8-11 位密码须同时包含字母和数字（或使用 12 位以上长密码）")
	}
	return nil
}

// GenerateStrongPassword 生成 16 位高强度随机临时密码（必含大小写字母、数字与符号）。
func GenerateStrongPassword() (string, error) {
	const (
		upper = "ABCDEFGHJKLMNPQRSTUVWXYZ"
		lower = "abcdefghijkmnopqrstuvwxyz"
		digit = "23456789"
		sym   = "!@#%^&*-_"
		all   = upper + lower + digit + sym
	)
	pick := func(charset string) (byte, error) {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(charset))))
		if err != nil {
			return 0, err
		}
		return charset[n.Int64()], nil
	}
	out := make([]byte, 16)
	sets := []string{upper, lower, digit, sym}
	for i, s := range sets {
		c, err := pick(s)
		if err != nil {
			return "", err
		}
		out[i] = c
	}
	for i := len(sets); i < len(out); i++ {
		c, err := pick(all)
		if err != nil {
			return "", err
		}
		out[i] = c
	}
	// Fisher-Yates 洗牌打散前 4 位固定字符集位置
	for i := len(out) - 1; i > 0; i-- {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(i+1)))
		if err != nil {
			return "", err
		}
		j := int(n.Int64())
		out[i], out[j] = out[j], out[i]
	}
	return string(out), nil
}
