package storage

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/oekit/logx"
	gormLogger "gorm.io/gorm/logger"
)

// TestStorageDBLoggerRedactsSecretsAndIgnoresRecordNotFound 钉住主库日志的
// 两条安全/可观测契约：
//  1. 慢 SQL 中 token/write_token/secret 等列绑定值被 gormx 列级脱敏；
//  2. ErrRecordNotFound 被忽略（迁移期哨兵查询不再刷红日志）。
func TestStorageDBLoggerRedactsSecretsAndIgnoresRecordNotFound(t *testing.T) {
	prev := logx.Default()
	t.Cleanup(func() { logx.SetDefault(prev) })
	var buf bytes.Buffer
	handler := slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})
	logx.SetDefault(logx.NewSlogLogger("logger-test", logx.WithHandler(handler)))

	l := storageDBLogger()
	sql := "INSERT INTO `platform_accounts` (`token`,`write_token`,`secret`) VALUES ('s3cr3t','w-tok','hmac-key')"
	l.Trace(context.Background(), time.Now().Add(-time.Second), func() (string, int64) {
		return sql, 1
	}, nil)
	out := buf.String()
	for _, secret := range []string{"s3cr3t", "w-tok", "hmac-key"} {
		if strings.Contains(out, secret) {
			t.Fatalf("慢 SQL 日志泄漏敏感值 %q: %s", secret, out)
		}
	}
	if strings.Count(out, "***") < 3 {
		t.Fatalf("敏感列应被脱敏为 ***: %s", out)
	}

	buf.Reset()
	l.Trace(context.Background(), time.Now(), func() (string, int64) {
		return "SELECT * FROM `schema_migrations` LIMIT 1", 0
	}, gormLogger.ErrRecordNotFound)
	if buf.Len() != 0 {
		t.Fatalf("record not found 应被忽略，实得日志: %s", buf.String())
	}
}
