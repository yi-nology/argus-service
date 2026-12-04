// workcopyx —— 工作副本池的外科补丁面（#OCR 适配）。
//
// 上游 oagentkit/tools workcopy.Pool.EnsureMergeBase 写死走非 TLS 变体
// （不读 Pool.InsecureTLSOf）——自签/过期证书平台（如内网 Gitea）上
// `git fetch --deepen` 必死，OCR range 审查确定性丢失且降级难察。
// 库内其实有 EnsureMergeBaseTLS（第八轮审计 C 级修复）只是 Pool 没接。
// 本包按池的 CredentialOf/InsecureTLSOf 复刻凭证注入并走 TLS 感知路径；
// 上游修复接入后可整体退役（调用点已收敛）。
package workcopyx

import (
	"context"
	"time"

	"github.com/oagentkit/tools/workcopy"
)

// EnsureMergeBase 浅克隆 merge-base 补全（TLS 感知 + 池凭证注入）。
// 与 workcopy.Pool.EnsureMergeBase 同语义，仅多了 InsecureTLSOf 透传。
func EnsureMergeBase(ctx context.Context, pool *workcopy.Pool, dir string,
	key workcopy.WorktreeKey, baseBranch string, timeout time.Duration) error {
	if pool == nil {
		return workcopy.EnsureMergeBase(ctx, dir, baseBranch, timeout)
	}
	var opts []workcopy.DeepenOption
	if pool.CredentialOf != nil {
		if b, tok, ok := pool.CredentialOf(key.Platform); ok {
			opts = append(opts, workcopy.WithToken(tok))
			if b != "" {
				opts = append(opts, workcopy.WithCloneSource(b, key.Owner, key.Repo))
			}
		}
	}
	insecure := pool.InsecureTLSOf != nil && pool.InsecureTLSOf(key.Platform)
	return workcopy.EnsureMergeBaseTLS(ctx, dir, baseBranch, timeout, insecure, opts...)
}
