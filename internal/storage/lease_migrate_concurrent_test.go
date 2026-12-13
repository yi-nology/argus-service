package storage

// 并发首启时租约表建型竞态的回归测试（PG 42710 duplicate_object）。
//
// 症状：双实例并发 storage.Open 同一 PG 库时，其中一方报
// ERROR: type "agentkit_lease" already exists (SQLSTATE 42710)
// ⇒ 副本 0 启动失败（CI「Tests (PostgreSQL)」job 红）。
//
// 根因：PG 的 CREATE TABLE IF NOT EXISTS **不原子**——两个会话都能过存在性检查
// 后各自建表，后者撞在 PG 为表自动创建的复合类型上 ⇒ 报的是 duplicate_object
// （42710），**不是**唯一键冲突（23505）⇒ 旧的重试谓词不认 ⇒ 直接失败。

import (
	"database/sql"
	"fmt"
	"os"
	"sync"
	"testing"

	"github.com/oagentkit/queue/pglease"
)

// TestMigratePGLeaseConcurrent 钉住「并发建租约表」必须收敛（PG 矩阵）。
//
// 形态：每个副本一条独立连接，**同时**起跑（start 闸门放开），各跑 8 轮、
// 每轮用独立表名（保证表一定不存在 ⇒ 建表竞态窗口真实存在）。
// 判据：任一副本都不许失败；且租约表最终可用（列齐全）。
func TestMigratePGLeaseConcurrent(t *testing.T) {
	pgDSN := os.Getenv("ARGUS_TEST_PG_DSN")
	if pgDSN == "" {
		t.Skip("未设 ARGUS_TEST_PG_DSN（PG 矩阵用例；sqlite/mysql 路径不走 pglease）")
	}
	dsn := setupTestPG(t, pgDSN)
	const replicas = 4
	const rounds = 8
	for round := 0; round < rounds; round++ {
		table := fmt.Sprintf("lease_race_%d", round)
		start := make(chan struct{})
		errs := make([]error, replicas)
		var wg sync.WaitGroup
		for i := range errs {
			wg.Go(func() {
				db, err := sql.Open("pgx", dsn)
				if err != nil {
					errs[i] = err
					return
				}
				defer db.Close()
				<-start // 起跑闸门：让所有副本在同一瞬间发起建表
				errs[i] = migratePGLease(pglease.NewPGLeaseStore(db).WithTable(table))
			})
		}
		close(start)
		wg.Wait()
		for i, err := range errs {
			if err != nil {
				t.Fatalf("round %d: 并发 migratePGLease 副本 %d 失败: %v", round, i, err)
			}
		}
		// 判据 2：表确实建出来了，且列齐全（generation / fenced 两个后加列也在）
		db, err := sql.Open("pgx", dsn)
		if err != nil {
			t.Fatalf("round %d: 打开校验连接失败: %v", round, err)
		}
		var n int
		// ⚠ 占位符用 $1：pgx 不认 mysql 形态的 ?
		if err := db.QueryRow("SELECT COUNT(*) FROM information_schema.columns WHERE table_name = $1", table).Scan(&n); err != nil {
			db.Close()
			t.Fatalf("round %d: 查列数失败: %v", round, err)
		}
		db.Close()
		if n < 5 {
			t.Fatalf("round %d: 租约表 %s 列数 %d（期望 ≥5：key/holder/expires_at/generation/fenced）", round, table, n)
		}
	}
}
