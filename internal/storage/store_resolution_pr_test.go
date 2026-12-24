// store_resolution_pr_test.go —— #305 单 PR 处置归因计数回归测试。

package storage

import (
	"context"
	"testing"
	"time"

	"github.com/yi-nology/argus/internal/domain"
)

// TestPrintResolutionCountsForPRScoped 单 PR 计数只含该 PR 的处置归因，
// 仓级计数保持跨 PR 原语义。
func TestPrintResolutionCountsForPRScoped(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	at := time.Now()
	f := func(file, comment string, line int) domain.Finding {
		return domain.Finding{File: file, Line: line, Severity: "high", Comment: comment, By: "p"}
	}
	fa, fb, fc, fd := f("a.go", "甲未修复", 1), f("b.go", "乙被忽略", 2), f("c.go", "丙待确认", 3), f("d.go", "丁已修复", 4)
	fpa, fpb, fpc, fpd := stFp(fa), stFp(fb), stFp(fc), stFp(fd)

	if res := s.UpsertPrints(ctx, "github", "acme", "app", "1", "t1", at,
		[]domain.PrintUpsert{{FP: fpa, Finding: fa}, {FP: fpb, Finding: fb}, {FP: fpc, Finding: fc}}); res[0].Err != nil {
		t.Fatalf("PR1 入库失败: %+v", res)
	}
	if res := s.UpsertPrints(ctx, "github", "acme", "app", "2", "t2", at,
		[]domain.PrintUpsert{{FP: fpd, Finding: fd}}); res[0].Err != nil {
		t.Fatalf("PR2 入库失败: %+v", res)
	}
	if err := s.MarkPrintsStale(ctx, "github", "acme", "app", "1", "h1", nil); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkPrintsStale(ctx, "github", "acme", "app", "2", "h1", nil); err != nil {
		t.Fatal(err)
	}
	if n, err := s.MarkPrintsAddressed(ctx, "github", "acme", "app", "1", "h1", []string{"a.go"}); err != nil || n != 1 {
		t.Fatalf("PR1 自动归因: n=%d err=%v", n, err)
	}
	if ok, err := s.MarkPrintIgnored(ctx, "github", "acme", "app", "1", fpb[:8]); err != nil || !ok {
		t.Fatalf("PR1 忽略: ok=%v err=%v", ok, err)
	}
	if n, err := s.MarkPrintsAddressed(ctx, "github", "acme", "app", "2", "h1", []string{"d.go"}); err != nil || n != 1 {
		t.Fatalf("PR2 自动归因: n=%d err=%v", n, err)
	}

	got1, err := s.PrintResolutionCountsForPR(ctx, "github", "acme", "app", "1")
	if err != nil {
		t.Fatal(err)
	}
	if got1.Addressed != 1 || got1.Ignored != 1 || got1.Pending != 1 {
		t.Fatalf("PR1 计数应为 addressed=1 ignored=1 pending=1，得到 %+v", got1)
	}
	got2, err := s.PrintResolutionCountsForPR(ctx, "github", "acme", "app", "2")
	if err != nil {
		t.Fatal(err)
	}
	if got2.Addressed != 1 || got2.Ignored != 0 || got2.Pending != 0 {
		t.Fatalf("PR2 计数应为 addressed=1 ignored=0 pending=0，得到 %+v", got2)
	}
	// 无 PR 号：零值（不渲染全仓数字）。
	if empty, err := s.PrintResolutionCountsForPR(ctx, "github", "acme", "app", " "); err != nil || empty != (ResolutionCounts{}) {
		t.Fatalf("空 PR 号应返回零值：%+v err=%v", empty, err)
	}
	// 仓级跨 PR 计数语义保持不变。
	repo, err := s.PrintResolutionCounts(ctx, "github", "acme", "app")
	if err != nil {
		t.Fatal(err)
	}
	if repo.Addressed != 2 || repo.Ignored != 1 || repo.Pending != 1 {
		t.Fatalf("仓级跨 PR 计数应为 addressed=2 ignored=1 pending=1，得到 %+v", repo)
	}
}
