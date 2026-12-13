package storage

import (
	"errors"
	"fmt"
	"testing"

	mysqldriver "github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgconn"
)

// TestIsDuplicateObjectErr 钉「对象已存在」判定（PG 42710 duplicate_object）。
//
// 与唯一键冲突（23505）是两码事：PG 的 CREATE TABLE IF NOT EXISTS 不原子，
// 并发建表时后者撞在 PG 为表自动创建的复合类型上 ⇒ 必须当「可重试」，
// 否则并发首启的一方直接启动失败。
func TestIsDuplicateObjectErr(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"普通错误", errors.New("connection refused"), false},
		{"pg 42710", &pgconn.PgError{Code: "42710", Message: `type "agentkit_lease" already exists`}, true},
		{"pg 非 42710", &pgconn.PgError{Code: "42P01"}, false},
		{"pg 23505（唯一键冲突，不是对象冲突）", &pgconn.PgError{Code: "23505"}, false},
		{"pg 文案兜底（类型被中间层抹掉）", fmt.Errorf("wrapped: %w", errors.New(`ERROR: type "agentkit_lease" already exists`)), true},
		{"包装的 pg 42710", fmt.Errorf("tx: %w", &pgconn.PgError{Code: "42710"}), true},
	}
	for _, c := range cases {
		if got := isDuplicateObjectErr(c.err); got != c.want {
			t.Errorf("isDuplicateObjectErr(%s) = %v, want %v", c.name, got, c.want)
		}
	}
}

// TestIsRetryableLeaseMigrateErr 钉租约表迁移的「可重试」判定：
// 唯一键冲突与对象已存在都要能重试，其余一律 fail-fast。
func TestIsRetryableLeaseMigrateErr(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"pg 42710 对象已存在", &pgconn.PgError{Code: "42710"}, true},
		{"pg 23505 唯一键冲突", &pgconn.PgError{Code: "23505"}, true},
		{"mysql 1062", &mysqldriver.MySQLError{Number: 1062}, true},
		{"pg 其它错误", &pgconn.PgError{Code: "53300"}, false},
		{"普通错误", errors.New("connection refused"), false},
	}
	for _, c := range cases {
		if got := isRetryableLeaseMigrateErr(c.err); got != c.want {
			t.Errorf("isRetryableLeaseMigrateErr(%s) = %v, want %v", c.name, got, c.want)
		}
	}
}

// TestIsDuplicateKeyErr 钉三方言唯一冲突判定（v6.2.0）：pg 23505 此前缺失——
// 生产方言（v5.4.8 起）撞唯一键被当普通错误上抛，幂等命中误报失败。
func TestIsDuplicateKeyErr(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"普通错误", errors.New("connection refused"), false},
		{"mysql 1062", &mysqldriver.MySQLError{Number: 1062, Message: "Duplicate entry"}, true},
		{"mysql 非 1062", &mysqldriver.MySQLError{Number: 1062 + 1}, false},
		{"pg 23505", &pgconn.PgError{Code: "23505", Message: "duplicate key value violates unique constraint"}, true},
		{"pg 非 23505", &pgconn.PgError{Code: "23503"}, false},
		{"sqlite 文案", errors.New(`UNIQUE constraint failed: tasks.event_id`), true},
		{"pg 文案兜底（类型被中间层抹掉）", fmt.Errorf("wrapped: %w", errors.New("ERROR: duplicate key value violates unique constraint \"tasks_event_id_key\"")), true},
		{"包装的 mysql 1062", fmt.Errorf("tx: %w", &mysqldriver.MySQLError{Number: 1062}), true},
	}
	for _, c := range cases {
		if got := isDuplicateKeyErr(c.err); got != c.want {
			t.Errorf("isDuplicateKeyErr(%s) = %v, want %v", c.name, got, c.want)
		}
	}
}
