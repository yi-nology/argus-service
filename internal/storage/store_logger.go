// store_logger.go —— 主库 GORM 日志适配的 context 取消降噪包装（#375）。

package storage

import (
	"context"
	"errors"
	"time"

	gormLogger "gorm.io/gorm/logger"
)

// ctxCancelAwareLogger 包装 gormx 默认 Logger：调用方主动取消/超时
// （context.Canceled / context.DeadlineExceeded）的查询不记 ERROR SQL error。
//
// #375：oekit/gormx v0.22 的 Trace 对一切非 ErrRecordNotFound 错误判 ERROR，
// 不做 ctx 取消区分——运行中被接管（失租）的败方执行体在已取消 ctx 上产生的
// 派生查询（checkCancelled / checkpoint 收尾）因此每次接管都留多条 ERROR，
// 污染「ERROR 为空」的巡检/验收口径。取消/超时是调用方放弃等待而非数据库
// 故障：此处把 err 归零再委托内层（仍保留慢 SQL / 真实错误 / Info 级 SQL 的
// 既有语义）；上游 gormx 修复另提。
type ctxCancelAwareLogger struct {
	inner gormLogger.Interface
}

// LogMode 调整内层日志级别后返回同样包装的副本。
func (l *ctxCancelAwareLogger) LogMode(level gormLogger.LogLevel) gormLogger.Interface {
	return &ctxCancelAwareLogger{inner: l.inner.LogMode(level)}
}

// Info 原样委托内层。
func (l *ctxCancelAwareLogger) Info(ctx context.Context, msg string, data ...any) {
	l.inner.Info(ctx, msg, data...)
}

// Warn 原样委托内层。
func (l *ctxCancelAwareLogger) Warn(ctx context.Context, msg string, data ...any) {
	l.inner.Warn(ctx, msg, data...)
}

// Error 原样委托内层。
func (l *ctxCancelAwareLogger) Error(ctx context.Context, msg string, data ...any) {
	l.inner.Error(ctx, msg, data...)
}

// Trace 过滤 ctx 取消/超时错误后委托内层。
func (l *ctxCancelAwareLogger) Trace(ctx context.Context, begin time.Time, fc func() (string, int64), err error) {
	if isContextAbortErr(err) {
		err = nil
	}
	l.inner.Trace(ctx, begin, fc, err)
}

// isContextAbortErr 是否调用方取消/超时（非数据库故障）。
func isContextAbortErr(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}
