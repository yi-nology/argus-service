// runner_deepen.go —— #209 评审工具（git_log/git_blame）的浅克隆按需加深回调：
// 复用 workcopy deepen 机制与池凭证（与 funcdiff/OCR 同纪律），失败只回传给工具
// 作可读降级说明，不阻断审查主链路。

package runner

import (
	"context"
	"fmt"
	"time"

	"github.com/yi-nology/argus/internal/gitdeepen"
	"github.com/yi-nology/argus/internal/plugin"
)

// workcopyDeepenTimeout 单次 deepen 超时（含探测与 fetch 指数加深）。
const workcopyDeepenTimeout = 60 * time.Second

// deepenWorkcopyHistory 确保工作副本 base 分支历史可达（浅克隆 deepen；
// 包级实现，避免给 Runner 增方法撞 max_methods_per_type 阈值）。
func deepenWorkcopyHistory(r *Runner, ctx context.Context, pr *plugin.PRContext, dir string) error {
	if dir == "" {
		return fmt.Errorf("缺少工作副本目录")
	}
	base := ""
	if pr != nil {
		base = pr.BaseBranch
		if base == "" {
			base = pr.DefaultBranch
		}
	}
	if base == "" {
		return fmt.Errorf("缺少 base 分支，无法 deepen")
	}
	opts := r.deepenAuth(ctx, pr).Options()
	insecure := pr != nil && r.Cfg != nil && r.Cfg.PlatformSkipTLS(pr.Platform)
	return gitdeepen.EnsureMergeBaseTLS(ctx, dir, base, workcopyDeepenTimeout, insecure, opts...)
}
