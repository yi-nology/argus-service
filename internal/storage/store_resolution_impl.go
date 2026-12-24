// store_resolution_impl.go —— Store 方法体的包级实现（转发壳见 store_resolution.go）。

package storage

import (
	"context"
	"strings"
	"time"

	"github.com/yi-nology/argus/internal/domain"
	"gorm.io/gorm"
)

// markPrintsAddressed 的包级实现（转发壳见 store_resolution.go）。
//
// 归因 SQL 判据（保守集）：status=open ∧ staleness=stale ∧ file∈files ∧
// resolution=”。命中行只写 resolution=addressed（不动 status/staleness——
// 归因是第三正交维度；后续轮次的复现/未复现照旧由 MarkPrintsStale 管）。
// 语义边界全文见 MarkPrintsAddressed 注释。
func markPrintsAddressed(s *Store, ctx context.Context, platform, owner, repo, number, headSHA string,
	files []string) (int64, error) {

	kept := make([]string, 0, len(files))
	uniq := make(map[string]struct{}, len(files))
	for _, f := range files {
		// 空路径行没法证明「被改过」（file 未知），跳过——宁漏勿错。
		if f == "" {
			continue
		}
		if _, dup := uniq[f]; dup {
			continue
		}
		uniq[f] = struct{}{}
		kept = append(kept, f)
	}
	if len(kept) == 0 {
		return 0, nil
	}
	var affected int64
	err := s.withWrite(func() error {
		res := s.db.WithContext(ctx).Model(&FindingPrint{}).
			Where("platform = ? AND owner = ? AND repo = ? AND number = ? AND status = ? AND staleness = ? AND resolution = ?",
				platform, owner, repo, number, PrintOpen, domain.PrintStaleStale, "").
			Where("file IN ?", kept).
			Updates(map[string]any{
				"resolution": ResolutionAddressed,
				"updated_at": time.Now(),
			})
		affected = res.RowsAffected
		return res.Error
	})
	return affected, err
}

// markPrintResolution 的包级实现（人工显式归因，MarkPrintIgnored /
// MarkPrintAddressedManual 共用）。短码解析纪律原样走 ResolvePrintRecord
// （hex 白名单 / 本 PR 歧义不猜 / 别名二跳），不在此重抄一份。
func markPrintResolution(s *Store, ctx context.Context, platform, owner, repo, number, prefix, resolution string) (bool, error) {
	p, ok := s.ResolvePrintRecord(ctx, platform, owner, repo, number, prefix)
	if !ok {
		return false, nil
	}
	matched := false
	err := s.withWrite(func() error {
		// 人工显式归因覆盖既有 resolution（含自动归因结果）：人比推断权威。
		// 按主键更新而非 Save——不回写其余列，避免覆盖并发轮次的计数/新鲜度。
		res := s.db.WithContext(ctx).Model(&FindingPrint{}).
			Where("id = ?", p.ID).
			Updates(map[string]any{
				"resolution": resolution,
				"updated_at": time.Now(),
			})
		matched = res.RowsAffected > 0
		return res.Error
	})
	return matched, err
}

// reconcileAfterRound 的包级实现（转发壳见 store_resolution.go）。
// changedFiles 为 nil 时的保守退化与局限见 ReconcileAfterRound 注释。
func reconcileAfterRound(s *Store, ctx context.Context, platform, owner, repo, number, prevHeadSHA, currHeadSHA string,
	changedFiles []string) (int64, error) {

	files := changedFiles
	if files == nil {
		// 本轮复现行 = alignStaleness 刚把 anchor_sha 刷到 currHeadSHA 的 open 行。
		// 它们的 file 集合 ≈ 「本轮 findings 出现过的文件」（零意见轮 ⇒ 空集 ⇒ 0 归因）。
		var roundFiles []string
		if err := s.db.WithContext(ctx).Model(&FindingPrint{}).
			Where("platform = ? AND owner = ? AND repo = ? AND number = ? AND anchor_sha = ? AND staleness = ?",
				platform, owner, repo, number, currHeadSHA, domain.PrintStaleOpen).
			Pluck("file", &roundFiles).Error; err != nil {
			return 0, err
		}
		files = roundFiles
	}
	n, err := markPrintsAddressed(s, ctx, platform, owner, repo, number, currHeadSHA, files)
	if n > 0 || err != nil {
		return n, err
	}
	return n, nil
}

// printResolutionCounts 的包级实现（转发壳见 store_resolution.go）。
// 必须 Model + Count，不能 Raw/Scan——Scan 绕过 GORM Query 回调，租户谓词不注入
// （同 printRepoSummary 纪律）。GORM 链式复用会污染 builder（第二次 Where 累加），
// 两个计数各取新 builder。
func printResolutionCounts(s *Store, ctx context.Context, platform, owner, repo string) (ResolutionCounts, error) {
	return resolutionCountsWhere(s, ctx, func() *gorm.DB {
		return s.quietDB().WithContext(ctx).Model(&FindingPrint{}).
			Where("platform = ? AND owner = ? AND repo = ?", platform, owner, repo)
	})
}

// printResolutionCountsForPR 的包级实现（#305）：同 printResolutionCounts，
// 但作用域收窄到单个 PR（FindingPrint.number）。number 为空返回零值——
// 无 PR 坐标的任务宁可不渲染「上次审查后」段，也不展示全仓跨 PR 计数。
func printResolutionCountsForPR(s *Store, ctx context.Context, platform, owner, repo, number string) (ResolutionCounts, error) {
	number = strings.TrimSpace(number)
	if number == "" {
		return ResolutionCounts{}, nil
	}
	return resolutionCountsWhere(s, ctx, func() *gorm.DB {
		return s.quietDB().WithContext(ctx).Model(&FindingPrint{}).
			Where("platform = ? AND owner = ? AND repo = ? AND number = ?", platform, owner, repo, number)
	})
}

// resolutionCountsWhere 共用计数体（base 每次返回全新的查询 builder）。
func resolutionCountsWhere(s *Store, ctx context.Context, base func() *gorm.DB) (ResolutionCounts, error) {
	var out ResolutionCounts
	if err := base().Where("resolution = ?", ResolutionAddressed).Count(&out.Addressed).Error; err != nil {
		return ResolutionCounts{}, err
	}
	if err := base().Where("resolution = ?", ResolutionIgnored).Count(&out.Ignored).Error; err != nil {
		return ResolutionCounts{}, err
	}
	if err := base().Where("staleness = ? AND resolution = ?", StatusStale, "").Count(&out.Pending).Error; err != nil {
		return ResolutionCounts{}, err
	}
	return out, nil
}
