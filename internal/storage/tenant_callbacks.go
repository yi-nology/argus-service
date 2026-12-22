// tenant_callbacks.go —— 租户谓词/回填的 GORM 回调注册（收编：判据本体已下沉
// 上游 gormx v0.15.0 子包 tenant，oekit/oekit#225；本文件只剩装配一行 +
// 语义注释单源）。
//
// 机制（上游实现）：Query/Update/Delete 在表模型带 tenant_id 列时无条件
// 注入谓词；表带 deleted_at 列且 ctx 未 WithDeleted → 同注入 deleted_at
// IS NULL；Create 在 tenant_id 零值时从 ctx 回填（显式写入优先）。
//
// gormx v0.20.0 起上游对未声明租户的 ctx fail-closed（ErrNoTenant）。
// Argus 历史上以 Default 桶作为未声明租户的隐式回落（内部运维/回填/大量
// 存量调用点依赖此语义），升级时在存储边界用 argus:tenant:default 回调
// 把缺失声明显式补成 tenant.NewContext(ctx, tenant.Default)——对上游是
// 显式 Default 声明，对 Argus 存量调用语义零变化；WithoutScope 逃生门
// 保持原样（不补声明、回调仍跳过）。
//
// 逃生门 WithoutScope/WithDeleted；裸 SQL（Raw/Exec 不经过回调）两路绕过
// 都必须在注释里写明理由——裸 SQL 站点的租户条件须手工拼。注册 fail-loud
// （重名/重复注册即报错）。

package storage

import (
	"context"
	"fmt"

	"gorm.io/gorm"

	gtenant "github.com/oekit/gormx/tenant"
	"github.com/yi-nology/argus/internal/tenant"
)

// registerTenantCallbacks 在 Open 时注册到本 Store 的 *gorm.DB（每库一次）。
// 注册失败向上报错——回调缺失 = 租户隔离静默失效，必须 fail-loud。
func registerTenantCallbacks(db *gorm.DB) error {
	if err := gtenant.Register(db, gtenant.WithCallbackPrefix("argus:tenant")); err != nil {
		return fmt.Errorf("storage: 注册租户回调失败: %w", err)
	}
	injectDefault := func(tx *gorm.DB) {
		if tx == nil || tx.Statement == nil {
			return
		}
		ctx := tx.Statement.Context
		if ctx == nil {
			ctx = context.Background()
		}
		if tenant.ScopeSkipped(ctx) {
			return
		}
		if _, ok := gtenant.FromContext(ctx); ok {
			return
		}
		tx.Statement.Context = tenant.NewContext(ctx, tenant.Default)
	}
	if err := db.Callback().Query().Before("argus:tenant:scope").Register("argus:tenant:default", injectDefault); err != nil {
		return fmt.Errorf("storage: 注册缺省租户 Query 回调失败: %w", err)
	}
	if err := db.Callback().Update().Before("argus:tenant:scope").Register("argus:tenant:default", injectDefault); err != nil {
		return fmt.Errorf("storage: 注册缺省租户 Update 回调失败: %w", err)
	}
	if err := db.Callback().Delete().Before("argus:tenant:scope").Register("argus:tenant:default", injectDefault); err != nil {
		return fmt.Errorf("storage: 注册缺省租户 Delete 回调失败: %w", err)
	}
	if err := db.Callback().Create().Before("argus:tenant:set").Register("argus:tenant:default", injectDefault); err != nil {
		return fmt.Errorf("storage: 注册缺省租户 Create 回调失败: %w", err)
	}
	return nil
}
