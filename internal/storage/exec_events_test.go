// exec_events_test.go —— V14-d 执行事件持久化与补读（#348）存储契约：
// 任务级 seq 单调不跳号、断连/换副本/重启补读、保留口径 4096 裁剪最旧并暴露
// droppedBefore、租户隔离、非法参数拒绝。
package storage

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/yi-nology/argus/internal/tenant"
)

// seq 单调递增不跳号；游标 after 只返回其后事件（语义与 harness Watch 一致）。
func TestExecEventsAppendMonotonicNoGaps(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	base := time.Now().UTC().Truncate(time.Millisecond)
	types := []string{"started", "output", "tool", "finished"}
	for i, typ := range types {
		seq, err := s.AppendExecEvent(ctx, "ee-1", typ, []byte("p"+typ), base.Add(time.Duration(i)*time.Millisecond))
		if err != nil {
			t.Fatalf("append %s: %v", typ, err)
		}
		if seq != int64(i+1) {
			t.Fatalf("seq = %d, want %d（不跳号）", seq, i+1)
		}
	}
	rows, dropped, err := s.ExecEventsAfter(ctx, "ee-1", 0, 0)
	if err != nil || dropped != 0 {
		t.Fatalf("after=0: dropped=%d err=%v", dropped, err)
	}
	if len(rows) != 4 {
		t.Fatalf("事件数 = %d, want 4", len(rows))
	}
	for i, r := range rows {
		if r.Seq != int64(i+1) || r.Type != types[i] || string(r.Payload) != "p"+types[i] {
			t.Fatalf("第 %d 行失真: %+v", i, r)
		}
		if r.CreatedAt.IsZero() {
			t.Fatalf("created_at 缺失: %+v", r)
		}
	}
	// 游标 after=2 → 只返回 3,4。
	rows, _, err = s.ExecEventsAfter(ctx, "ee-1", 2, 0)
	if err != nil || len(rows) != 2 || rows[0].Seq != 3 || rows[1].Seq != 4 {
		t.Fatalf("after=2 = %+v err=%v", rows, err)
	}
	// 游标追平 → 空集。
	rows, _, err = s.ExecEventsAfter(ctx, "ee-1", 4, 0)
	if err != nil || len(rows) != 0 {
		t.Fatalf("after=4 = %+v err=%v", rows, err)
	}
	// 非法参数拒绝。
	if _, err := s.AppendExecEvent(ctx, "", "started", nil, time.Now()); err == nil {
		t.Fatal("空 task_id 应报错")
	}
	if _, err := s.AppendExecEvent(ctx, "ee-1", "", nil, time.Now()); err == nil {
		t.Fatal("空 type 应报错")
	}
}

// 保留口径 4096（与 harness 环一致）：超出后裁掉最旧行，droppedBefore 显式暴露
// 被裁区间（不静默丢）。
func TestExecEventsRetentionTrimsOldest(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	base := time.Now().UTC()
	// 预置 4096 行（seq 1..4096）再追加一条触发裁剪（裸 SQL 单事务，绕开
	// 租户 Create 回调对切片批插的形态限制）。
	if err := s.db.Transaction(func(tx *gorm.DB) error {
		for i := 1; i <= DefaultExecEventsRetention; i++ {
			if err := tx.Exec("INSERT INTO exec_events (task_id, seq, tenant_id, type, payload, created_at) VALUES (?, ?, ?, ?, ?, ?)",
				"ee-ret", i, tenant.Default, "output", []byte("x"), base).Error; err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("批量预置失败: %v", err)
	}
	seq, err := s.AppendExecEvent(ctx, "ee-ret", "finished", nil, base.Add(time.Second))
	if err != nil || seq != int64(DefaultExecEventsRetention)+1 {
		t.Fatalf("append: seq=%d err=%v", seq, err)
	}
	got, dropped, err := s.ExecEventsAfter(ctx, "ee-ret", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if dropped != 1 {
		t.Fatalf("droppedBefore = %d, want 1（seq1 被裁）", dropped)
	}
	if len(got) != DefaultExecEventsRetention {
		t.Fatalf("保留条数 = %d, want %d", len(got), DefaultExecEventsRetention)
	}
	if got[0].Seq != 2 || got[len(got)-1].Seq != int64(DefaultExecEventsRetention)+1 {
		t.Fatalf("保留区间 = [%d..%d]", got[0].Seq, got[len(got)-1].Seq)
	}
	// 过旧游标（after=0 < droppedBefore=1）可据 droppedBefore 发哨兵；追平后无哨兵。
	got, dropped, err = s.ExecEventsAfter(ctx, "ee-ret", 1, 0)
	if err != nil || dropped != 1 || len(got) != DefaultExecEventsRetention {
		t.Fatalf("after=1: n=%d dropped=%d err=%v", len(got), dropped, err)
	}
}

// 断连/换副本/重启补读：新 Store 实例（重开同库）读到全量历史且 seq 继续不跳号。
func TestExecEventsReplayAcrossRestartAndReplica(t *testing.T) {
	path := filepath.Join(t.TempDir(), "exec-events.db")
	ctx := context.Background()
	s1, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, typ := range []string{"started", "output", "finished"} {
		if _, err := s1.AppendExecEvent(ctx, "ee-restart", typ, []byte(typ), time.Now()); err != nil {
			t.Fatalf("append %s: %v", typ, err)
		}
	}
	// 第二个副本实例（同库不同连接）在写入方仍在时即可读（换副本补读）。
	s2, err := Open(path)
	if err != nil {
		_ = s1.Close()
		t.Fatal(err)
	}
	rows, dropped, err := s2.ExecEventsAfter(ctx, "ee-restart", 0, 0)
	if err != nil || dropped != 0 || len(rows) != 3 {
		_ = s2.Close()
		_ = s1.Close()
		t.Fatalf("副本补读: n=%d dropped=%d err=%v", len(rows), dropped, err)
	}
	if err := s2.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s1.Close(); err != nil {
		t.Fatal(err)
	}
	// 重启（重开库）：历史仍可补读，追加继续 seq=4 不跳号。
	s3, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s3.Close() }()
	seq, err := s3.AppendExecEvent(ctx, "ee-restart", "output", []byte("after-restart"), time.Now())
	if err != nil || seq != 4 {
		t.Fatalf("重启后追加: seq=%d err=%v", seq, err)
	}
	rows, _, err = s3.ExecEventsAfter(ctx, "ee-restart", 2, 0)
	if err != nil || len(rows) != 2 || rows[0].Seq != 3 || rows[1].Seq != 4 {
		t.Fatalf("重启后游标补读 = %+v err=%v", rows, err)
	}
}

// 租户隔离：写入按 ctx 租户归属，读取只看到本租户事件（存储谓词自动注入）。
func TestExecEventsTenantIsolation(t *testing.T) {
	s := openTestStore(t)
	t1 := tenant.NewContext(context.Background(), "tenant-a")
	t2 := tenant.NewContext(context.Background(), "tenant-b")
	if _, err := s.AppendExecEvent(t1, "ee-shared", "started", nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AppendExecEvent(t2, "ee-shared", "started", nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	rowsA, _, err := s.ExecEventsAfter(t1, "ee-shared", 0, 0)
	if err != nil || len(rowsA) != 1 || rowsA[0].TenantID != "tenant-a" {
		t.Fatalf("tenant-a 读 = %+v err=%v", rowsA, err)
	}
	rowsB, _, err := s.ExecEventsAfter(t2, "ee-shared", 0, 0)
	if err != nil || len(rowsB) != 1 || rowsB[0].TenantID != "tenant-b" {
		t.Fatalf("tenant-b 读 = %+v err=%v", rowsB, err)
	}
	// 默认租户读不到任何行（同 task_id 不同租户互不可见）。
	rowsDef, _, err := s.ExecEventsAfter(context.Background(), "ee-shared", 0, 0)
	if err != nil || len(rowsDef) != 0 {
		t.Fatalf("default 租户不应看到他人事件: %+v err=%v", rowsDef, err)
	}
}
