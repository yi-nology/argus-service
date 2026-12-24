// retry.go —— G4 投递重试环：指数退避（1m/5m/30m/2h/6h，最多 5 次）+ 死信。
//
// 至少一次的收敛面在这里：认领（CAS）→ 发送 → 三态回写（delivered / 退避 /
// 死信）。进程中途死掉 = 租约到期后行重新可见，同一投递可能发两次——接收端
// 按 X-Argus-Delivery 幂等是合同的一部分，不是可选项。

package webhookout

import (
	"context"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/oekit/concurrency/async"
	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/storage"
	"github.com/yi-nology/argus/internal/tenant"
)

// maxDeliveryAttempts 单条投递的总尝试上限（含首投）。计数口径与任务面
// ResetFailedForRetry 的 attempt<max 一致：上限即总尝试数。
const maxDeliveryAttempts = 5

// deliveryBackoff 第 k 次失败后的等待（k 从 1 起）：1m/5m/30m/2h/6h。
// 退避曲线 5 档是契约；maxDeliveryAttempts=5 时走到第 4 档（2h）后下一败
// 即死信，第 5 档（6h）在调大 attempts 上限时生效。
var deliveryBackoff = []time.Duration{
	time.Minute, 5 * time.Minute, 30 * time.Minute, 2 * time.Hour, 6 * time.Hour,
}

// backoffAfter 第 failures 次失败后的等待；超出表长封顶末档。
func backoffAfter(failures int) time.Duration {
	if failures < 1 {
		failures = 1
	}
	if failures > len(deliveryBackoff) {
		return deliveryBackoff[len(deliveryBackoff)-1]
	}
	return deliveryBackoff[failures-1]
}

const (
	// retrySweepInterval 重试环扫描周期（退避最小档 1m 的余量粒度；不是退避
	// 本身——到期判定在 SQL 谓词，ticker 只是唤醒）。
	retrySweepInterval = 30 * time.Second
	// claimBatch 单轮认领上限（有界：一条卡死的订阅方不能拖垮整轮）。
	claimBatch = 20
	// claimLease 认领租约：发送窗口（10s 超时）之上的余量；进程死掉后
	// 行在租约到期时重新可见（至少一次的重复窗口）。
	claimLease = 2 * time.Minute
)

// StartRetryLoop 装配出站投递环（G4 的 bootstrap 单入口）：
//  1. 注册进程级默认发布口（NotifyTaskDone 等帮助函数的消费面）；
//  2. 起重试 ticker（async.GoSafe：裸 go 被架构门禁钉死，panic 由 GoSafe 吸收）。
//
// ctx 取消即退出，无额外停机动作（在途发送随 ctx 取消中断，行留在 pending，
// 下一实例/下一轮接手——至少一次语义下这是预期形态）。
func StartRetryLoop(ctx context.Context, store *storage.Store, log logx.Logger) {
	if log == nil {
		log = logx.Nop()
	}
	SetDefault(NewBus(store, log))
	async.GoSafeLabeled("argus.webhookout.retry", func() {
		runOnceAt(ctx, store, log, time.Now())
		t := time.NewTicker(retrySweepInterval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-t.C:
				runOnceAt(ctx, store, log, now)
			}
		}
	})
}

// RunOnce 跑一轮认领+投递（测试与手动触发面；生产由 StartRetryLoop 驱动）。
func RunOnce(ctx context.Context, store *storage.Store, log logx.Logger) {
	if log == nil {
		log = logx.Nop()
	}
	runOnceAt(ctx, store, log, time.Now())
}

func runOnceAt(ctx context.Context, store *storage.Store, log logx.Logger, now time.Time) {
	// #310：重试环是跨租户批处理（事件账本按行 TenantID 落租户），认领/查订阅/
	// 状态回写统一走 WithoutScope——否则进程启动 ctx 无租户被回调补成 default，
	// 非 default 租户的投递永远不可见、永久停在 pending。
	sctx := tenant.WithoutScope(ctx)
	rows, err := store.ClaimDueWebhookDeliveries(sctx, now, claimBatch, claimLease)
	if err != nil {
		log.Warn("argus.webhookout.claim_failed", "error", err.Error())
		return
	}
	for i := range rows {
		deliverOne(ctx, store, log, &rows[i])
	}
}

// deliverOne 单条投递的状态机（认领已在存储层完成，attempts 已 +1）。
func deliverOne(ctx context.Context, store *storage.Store, log logx.Logger, row *storage.WebhookOutDelivery) {
	// #310：订阅查询与状态回写按行账本跨租户进行（row.TenantID 才是归属真相）。
	ctx = tenant.WithoutScope(ctx)
	sub, err := store.GetWebhookSubscription(ctx, row.SubscriptionID)
	if err != nil {
		log.Warn("argus.webhookout.sub_lookup_failed", "delivery", row.ID, "error", err.Error())
		return // 查询失败不烧尝试预算：行还在租约上，到期后重见
	}
	if sub == nil {
		// 订阅已删：无法再投。死信留账（人工可判「补订阅重放还是作废」），
		// 不静默丢——投递账本是审计事实。
		if err := store.FailWebhookDelivery(ctx, row.ID, "订阅不存在或已删除"); err != nil {
			log.Warn("argus.webhookout.mark_failed_failed", "delivery", row.ID, "error", err.Error())
		}
		return
	}
	sendCtx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	if err := attemptDelivery(sendCtx, sub, row); err != nil {
		log.Info("argus.webhookout.attempt_failed", "delivery", row.ID,
			"subscription", sub.ID, "attempt", row.Attempts, "error", err.Error())
		rescheduleOrFail(ctx, store, log, row, time.Now(), err.Error())
		return
	}
	if err := store.MarkWebhookDeliveryDelivered(ctx, row.ID); err != nil {
		log.Warn("argus.webhookout.mark_delivered_failed", "delivery", row.ID, "error", err.Error())
	}
}

// rescheduleOrFail 失败分流：尝试耗尽 → 死信；否则退避后重试。
func rescheduleOrFail(ctx context.Context, store *storage.Store, log logx.Logger,
	row *storage.WebhookOutDelivery, now time.Time, lastErr string) {
	if row.Attempts >= maxDeliveryAttempts {
		reason := "重试耗尽（" + strconv.Itoa(row.Attempts) + "/" +
			strconv.Itoa(maxDeliveryAttempts) + " 次尝试）: " + lastErr
		if err := store.FailWebhookDelivery(ctx, row.ID, reason); err != nil {
			log.Warn("argus.webhookout.mark_failed_failed", "delivery", row.ID, "error", err.Error())
		}
		return
	}
	nextAt := now.Add(backoffAfter(row.Attempts))
	if err := store.RescheduleWebhookDelivery(ctx, row.ID, nextAt, lastErr); err != nil {
		log.Warn("argus.webhookout.reschedule_failed", "delivery", row.ID, "error", err.Error())
	}
}

// defaultPublisher 进程级发布口（StartRetryLoop 装配；测试可 SetDefault 注入）。
var defaultPublisher atomic.Pointer[Bus]

// SetDefault 注册进程级默认发布口（无条件覆盖；Notify 帮助函数的消费面）。
func SetDefault(b *Bus) {
	if b != nil {
		defaultPublisher.Store(b)
	}
}

// defaultBus 取当前默认发布口（nil = 未装配，Notify 帮助函数 no-op）。
func defaultBus() *Bus { return defaultPublisher.Load() }
