// dbcopy 一次性迁移工具（sqlite → postgres，逐表全量拷贝；v5.4.8 argus 切 pg）。
// 表清单与 storage.Open 的 AutoMigrate 同源；目标库须为空库（dbcopy 不做清库，
// 重跑前先清目标）。schema_migrations 一并拷贝：目标库哨兵直接视为已应用，
// 跳过 printalias 重建迁移（防重建表把灌入数据清掉）。
//
// 用法：ARGUS_SRC_DSN=<sqlite 文件路径> ARGUS_DST_DSN=<postgres dsn> dbcopy
package dbcopy

import (
	"context"
	"fmt"
	"os"
	"reflect"

	"github.com/oekit/gormx"

	"github.com/yi-nology/argus/internal/storage"

	"github.com/yi-nology/argus/internal/sqlitex"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// copyAll 迁移全部表（与 storage.DBCopyModels 同源，覆盖全部 45+ 业务表、权限表与副作用闸表，
// 避免硬编码旧 10 张表导致 SQLite → PostgreSQL 迁移静默丢表）。
func copyAll(src, dst *gorm.DB) (int, error) {
	total := 0
	for _, model := range storage.DBCopyModels() {
		stmt := &gorm.Statement{DB: dst}
		if err := stmt.Parse(model); err != nil {
			return total, fmt.Errorf("parse model %T: %w", model, err)
		}
		table := stmt.Schema.Table
		n, err := copyModelSlice(src, dst, model)
		if err != nil {
			return total, fmt.Errorf("%s: %w", table, err)
		}
		fmt.Printf("%-28s %d rows\n", table, n)
		total += int(n)
	}
	return total, nil
}

// copyModelSlice 反射拷贝单表全量行（与 copyTable 语义一致：源 Find 全量 → 目标逐条 Create）。
func copyModelSlice(src, dst *gorm.DB, model any) (int64, error) {
	t := reflect.TypeOf(model)
	for t.Kind() == reflect.Ptr {
		t = t.Elem()
	}
	slicePtr := reflect.New(reflect.SliceOf(t))
	if err := src.Find(slicePtr.Interface()).Error; err != nil {
		return 0, err
	}
	v := slicePtr.Elem()
	for i := 0; i < v.Len(); i++ {
		rowPtr := reflect.New(t)
		rowPtr.Elem().Set(v.Index(i))
		if err := dst.Create(rowPtr.Interface()).Error; err != nil {
			return int64(i), err
		}
	}
	return int64(v.Len()), nil
}

func Run(args []string) int {
	if len(args) > 0 {
		fmt.Fprintln(os.Stderr, "usage: ARGUS_SRC_DSN=<sqlite path> ARGUS_DST_DSN=<postgres dsn> argus dbcopy")
		return 2
	}
	src := os.Getenv("ARGUS_SRC_DSN")
	dst := os.Getenv("ARGUS_DST_DSN")
	if src == "" || dst == "" {
		fmt.Fprintln(os.Stderr, "usage: ARGUS_SRC_DSN=<sqlite path> ARGUS_DST_DSN=<postgres dsn> argus dbcopy")
		return 2
	}
	sdb, err := gorm.Open(sqlitex.Open(src+"?_pragma=busy_timeout(10000)"), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		return fail("打开 sqlite 源失败", err)
	}
	dddb, err := gorm.Open(postgres.Open(dst), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		return fail("打开 postgres 目标失败", err)
	}
	// 目标库建 schema（与 storage.DBCopyModels 同源；不跑哨兵迁移——
	// schema_migrations 由数据拷贝带入，哨兵视为已应用）
	if err := dddb.AutoMigrate(storage.DBCopyModels()...); err != nil {
		return fail("目标库建 schema 失败", err)
	}
	total, err := copyAll(sdb, dddb)
	if err != nil {
		return fail("拷贝失败", err)
	}
	// 序列对齐（production 实锤：显式 ID 灌入后 PG 序列停在低位，新插入永久
	// 23505——finding_prints 曾静默两周）。拷贝完必须把每个序列 setval 到
	// max(id)+1，否则目标库"能读不能写"且失败形态是逐条 23505 而非启动失败。
	// 判据本体已收编上游 gormx v0.15.0（oekit/oekit#226，含事故复刻集成测试）。
	repaired, err := gormx.RepairSequences(context.Background(), dddb)
	if err != nil {
		return fail("序列对齐失败", err)
	}
	fmt.Println("SEQUENCES_REPAIRED", len(repaired))
	fmt.Println("TOTAL", total)
	return 0
}

func fail(msg string, err error) int {
	fmt.Fprintln(os.Stderr, msg+":", err)
	return 1
}
