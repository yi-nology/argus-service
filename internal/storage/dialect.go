// dialect.go —— SQL 方言单源（v6.2.0 收敛）：Dialect 枚举 + DSN 路由的
// dialector 工厂 + 跨方言错误翻译。此前方言判定三源并存（Store.sqlite/
// Store.mysql 双 bool + isSQLite(tx Dialector.Name())），分支面漂移无从察觉。

package storage

import (
	"errors"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/oekit/gormx"

	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// Dialect SQL 方言。Open 按 DSN 前缀判定后写入 Store，此后一切方言分支
// （写门/行锁/部分唯一索引/迁移 DDL）只看这一个字段。
type Dialect int

const (
	DialectSQLite Dialect = iota // 零值=SQLite：单文件缺省形态
	DialectMySQL
	DialectPostgres
)

// mysqlOpen MySQL dialect（集群部署时把 ARGUS_DB_DSN 换成 MySQL DSN 即切）。
func mysqlOpen(dsn string) gorm.Dialector {
	return mysql.Open(dsn)
}

// postgresOpen PostgreSQL dialect（v5.4.8：ARGUS_DB_DSN 以 postgres:// 或
// postgresql:// 前缀即切；sslmode 由 DSN 参数携带，内网实例配 sslmode=disable）。
func postgresOpen(dsn string) gorm.Dialector {
	return postgres.Open(dsn)
}

// isDuplicateKeyErr 跨方言唯一/主键冲突判定（MySQL errno 1062、PostgreSQL
// SQLSTATE 23505、SQLite "UNIQUE constraint failed"）。
//
// 判定单源收编 gormx.IsUniqueViolation（窄判据在案：类型化字段判定优先、
// 文案只作类型被中间层抹掉时的精确兜底，不加裸子串宽匹配）——上游判定面
// 严格更宽：多 gorm.ErrDuplicatedKey（TranslateError 形态）、mysql
// "Duplicate entry" 文案兜底、pg "(SQLSTATE 23505)" 码邻接形态；其 sqlite
// 分支即以本仓同款 glebarez 纯 Go 驱动实证（gormx 集成测试同驱动）。
//
// 历史注记（v6.2.0）：此前只认 MySQL+SQLite——生产方言 pg（v5.4.8 起）撞
// 唯一键会被当普通错误上抛，MarkCommentDelivery 的幂等命中误报失败、
// CreateTaskForWebhook/CreateTaskDirectIfIdle 的 duplicate 回退分支永不触发。
func isDuplicateKeyErr(err error) bool { return gormx.IsUniqueViolation(err) }

// isDuplicateObjectErr 判「对象已存在」（PostgreSQL SQLSTATE 42710 duplicate_object）。
//
// 与 isDuplicateKeyErr 是两码事：前者是**数据唯一键冲突**（行重复），后者是
// **建对象撞名**（对象已存在）。PG 的 CREATE TABLE IF NOT EXISTS **不原子**——
// 两个会话都能过存在性检查后各自建表，后者撞在 PG 为表自动创建的复合类型上：
// ERROR: type "agentkit_lease" already exists (SQLSTATE 42710)
// ⇒ 并发首启的一方必须把它当「可重试」而不是「启动失败」。
// 字符串兜底覆盖错误类型被中间层抹掉的形态（pg "already exists"）。
func isDuplicateObjectErr(err error) bool {
	if err == nil {
		return false
	}
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.Code == "42710" {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "already exists")
}
