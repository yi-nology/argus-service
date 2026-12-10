// 租约存储（多副本选主）：实现 oagentkit/queue/worker.LeaseStore，供 worker.LeaderElector
// 收敛"只能跑一份"的控制面组件（出站轮询、定时清理）。SQL 条件更新保证原子性——
// `WHERE lease_key=? AND (holder=? OR expires_at<?)` 单语句完成"判-占-续"。
// 时间统一 UTC：跨实例时钟偏移（同 LAN 毫秒级）远小于 ttl 量级，可容忍。

package storage

import (
	"context"
	"time"

	agentkitworker "github.com/oagentkit/queue/worker"
)

// LeaderLease leader_leases 表：一行一个租约 key。列名 lease_key（避开 MySQL
// 保留字 key）。
type LeaderLease struct {
	LeaseKey  string    `gorm:"column:lease_key;primaryKey;size:128"`
	Holder    string    `gorm:"column:holder;size:128"`
	ExpiresAt time.Time `gorm:"column:expires_at"`
	UpdatedAt time.Time `gorm:"column:updated_at"`
}

func (LeaderLease) TableName() string { return "leader_leases" }

var _ agentkitworker.LeaseStore = (*Store)(nil)

// TryAcquire 原子获取或续约租约（oagentkit/queue/worker.LeaseStore 实现）。
// 方言分流（R3 收编）见包级 tryAcquireStore：PG 委托 pglease，SQLite/MySQL
// 走手写条件更新（本文件顶部注释的判-占-续语义）。
func (s *Store) TryAcquire(ctx context.Context, key, holder string, ttl time.Duration) (bool, error) {
	return tryAcquireStore(s, ctx, key, holder, ttl)
}

// Release 释放租约（仅持有者本人生效；oagentkit/queue/worker.LeaseStore 实现）。
// 方言分流见包级 releaseStore（PG 委托 pglease 的 fenced 墓碑语义）。
func (s *Store) Release(ctx context.Context, key, holder string) error {
	return releaseStore(s, ctx, key, holder)
}

// tryAcquireStore 租约获取的方言分流（导出方法保持一行转发壳——god-object
// 实质方法阈值纪律）：PG 形态委托 oagentkit/queue/pglease（DB 时钟 + fencing
// token 单调代际，agentkit_lease 表）；SQLite/MySQL 手写条件更新（两条路径：
// ① 他人持有未过期 → 条件 UPDATE 仅在 holder=我 或已过期时生效；② 无行 →
// 首次 INSERT（唯一键冲突 = 他实例抢先，回退再试一次条件更新收敛））。
func tryAcquireStore(s *Store, ctx context.Context, key, holder string, ttl time.Duration) (bool, error) {
	if s.pgLease != nil {
		return s.pgLease.TryAcquire(ctx, key, holder, ttl)
	}
	return tryAcquire(s, ctx, key, holder, ttl)
}

// releaseStore 租约释放的方言分流：PG 委托 pglease（fenced 行置墓碑保 token
// 单调性）；其余方言手写删行。
func releaseStore(s *Store, ctx context.Context, key, holder string) error {
	if s.pgLease != nil {
		return s.pgLease.Release(ctx, key, holder)
	}
	return release(s, ctx, key, holder)
}
