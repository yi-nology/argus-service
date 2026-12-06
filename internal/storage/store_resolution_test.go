// store_resolution_test.go —— 建议采纳回流（G3）处置归因的行为单测：
// 保守自动归因、人工短码归因、轮次收尾对齐（含保守退化）。
package storage

import (
	"context"
	"testing"
	"time"

	"github.com/yi-nology/argus/internal/domain"
)

// resOf 读回某指纹的 resolution（未命中记 Fatal）。
func resOf(t *testing.T, s *Store, number, fp string) string {
	t.Helper()
	rows, err := s.ListFindingPrints(context.Background(), "github", "acme", "app", number)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r.Print == fp {
			return r.Resolution
		}
	}
	t.Fatalf("指纹 %s 不在库；库里实况: %+v", fp, rows)
	return ""
}

// TestMarkPrintsAddressed_Conservative 批量自动归因的保守边界：
// 只归因「open ∧ stale ∧ 文件命中 ∧ 未人工处置」四条件齐的行。
func TestMarkPrintsAddressed_Conservative(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	at := time.Now()

	fStale := domain.Finding{File: "a.go", Line: 1, Severity: "high", Comment: "历史意见甲", By: "p"}
	fLive := domain.Finding{File: "a.go", Line: 9, Severity: "low", Comment: "本轮复现乙", By: "p"}
	fB := domain.Finding{File: "b.go", Line: 2, Severity: "low", Comment: "别处丙", By: "p"}
	fIgnored := domain.Finding{File: "a.go", Line: 5, Severity: "low", Comment: "人工忽略丁", By: "p"}
	fpStale, fpLive, fpB, fpIgnored := stFp(fStale), stFp(fLive), stFp(fB), stFp(fIgnored)

	if res := s.UpsertPrints(ctx, "github", "acme", "app", "7", "t1", at,
		[]domain.PrintUpsert{
			{FP: fpStale, Finding: fStale}, {FP: fpLive, Finding: fLive},
			{FP: fpB, Finding: fB}, {FP: fpIgnored, Finding: fIgnored},
		}); res[0].Err != nil || res[1].Err != nil || res[2].Err != nil || res[3].Err != nil {
		t.Fatalf("入库失败: %+v", res)
	}
	// 第 1 轮全报（都 open）；第 2 轮只复现 fpLive → 其余三条转 stale。
	if err := s.MarkPrintsStale(ctx, "github", "acme", "app", "7", "head-1",
		[]string{fpStale, fpLive, fpB, fpIgnored}); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkPrintsStale(ctx, "github", "acme", "app", "7", "head-2", []string{fpLive}); err != nil {
		t.Fatal(err)
	}
	// 丁先被人工归因 ignored——自动归因不得覆盖。
	if ok, err := s.MarkPrintIgnored(ctx, "github", "acme", "app", "7", fpIgnored[:8]); err != nil || !ok {
		t.Fatalf("人工忽略失败: ok=%v err=%v", ok, err)
	}

	n, err := s.MarkPrintsAddressed(ctx, "github", "acme", "app", "7", "head-2", []string{"a.go"})
	if err != nil {
		t.Fatal(err)
	}
	// 命中应只有甲（a.go+stale+未处置）；乙 open、丙 文件不在、丁已人工处置。
	if n != 1 {
		t.Fatalf("归因行数 = %d, want 1", n)
	}
	if got := resOf(t, s, "7", fpStale); got != ResolutionAddressed {
		t.Fatalf("甲 resolution = %q, want addressed", got)
	}
	if got := resOf(t, s, "7", fpLive); got != "" {
		t.Fatalf("乙（本轮复现）不应被归因, got %q", got)
	}
	if got := resOf(t, s, "7", fpB); got != "" {
		t.Fatalf("丙（文件未改）不应被归因, got %q", got)
	}
	if got := resOf(t, s, "7", fpIgnored); got != ResolutionIgnored {
		t.Fatalf("丁（人工 ignored）不得被自动归因覆盖, got %q", got)
	}

	// 幂等：重复归因不再命中（resolution 已非空）。
	if n2, err := s.MarkPrintsAddressed(ctx, "github", "acme", "app", "7", "head-2", []string{"a.go"}); err != nil || n2 != 0 {
		t.Fatalf("重复归因应命中 0 行: n=%d err=%v", n2, err)
	}
	// 空文件集：短路 0 行。
	if n3, err := s.MarkPrintsAddressed(ctx, "github", "acme", "app", "7", "head-2", nil); err != nil || n3 != 0 {
		t.Fatalf("空文件集应命中 0 行: n=%d err=%v", n3, err)
	}
}

// TestMarkPrintIgnored_ShortCode 人工忽略的短码解析纪律：
// 唯一命中才归因；无匹配/前缀歧义不猜（matched=false）。
func TestMarkPrintIgnored_ShortCode(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	at := time.Now()

	fA := domain.Finding{File: "a.go", Line: 1, Severity: "low", Comment: "甲", By: "p"}
	fB := domain.Finding{File: "b.go", Line: 2, Severity: "low", Comment: "乙", By: "p"}
	fpA, fpB := stFp(fA), stFp(fB)
	if res := s.UpsertPrints(ctx, "github", "acme", "app", "9", "t1", at,
		[]domain.PrintUpsert{{FP: fpA, Finding: fA}, {FP: fpB, Finding: fB}}); res[0].Err != nil || res[1].Err != nil {
		t.Fatalf("入库失败: %+v", res)
	}

	// 唯一短码命中 → ignored。
	if ok, err := s.MarkPrintIgnored(ctx, "github", "acme", "app", "9", fpA[:8]); err != nil || !ok {
		t.Fatalf("唯一短码应命中: ok=%v err=%v", ok, err)
	}
	if got := resOf(t, s, "9", fpA); got != ResolutionIgnored {
		t.Fatalf("resolution = %q, want ignored", got)
	}

	// 无匹配短码 → 不猜。
	if ok, err := s.MarkPrintIgnored(ctx, "github", "acme", "app", "9", "ffffffff"); err != nil || ok {
		t.Fatalf("无匹配应 matched=false: ok=%v err=%v", ok, err)
	}
	// 非法短码（含非 hex / 过短）→ 不猜。
	if ok, err := s.MarkPrintIgnored(ctx, "github", "acme", "app", "9", "zz"); err != nil || ok {
		t.Fatalf("非法短码应 matched=false: ok=%v err=%v", ok, err)
	}
	// 跨 PR 不串门：别的 number 上的同指纹短码不命中。
	if ok, _ := s.MarkPrintIgnored(ctx, "github", "acme", "app", "10", fpA[:8]); ok {
		t.Fatal("跨 PR 短码不应命中")
	}
	_ = fpB
}

// TestMarkPrintAddressedManual 人工归因 addressed 覆盖既有 ignored
// （人工结论可翻转；区别于自动归因的「不覆盖人工」）。
func TestMarkPrintAddressedManual(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	at := time.Now()

	fA := domain.Finding{File: "a.go", Line: 3, Severity: "medium", Comment: "甲", By: "p"}
	fpA := stFp(fA)
	if res := s.UpsertPrints(ctx, "github", "acme", "app", "11", "t1", at,
		[]domain.PrintUpsert{{FP: fpA, Finding: fA}}); res[0].Err != nil {
		t.Fatal(res[0].Err)
	}
	if ok, err := s.MarkPrintIgnored(ctx, "github", "acme", "app", "11", fpA[:8]); err != nil || !ok {
		t.Fatalf("先忽略失败: ok=%v err=%v", ok, err)
	}
	if ok, err := s.MarkPrintAddressedManual(ctx, "github", "acme", "app", "11", fpA[:8]); err != nil || !ok {
		t.Fatalf("人工 addressed 失败: ok=%v err=%v", ok, err)
	}
	if got := resOf(t, s, "11", fpA); got != ResolutionAddressed {
		t.Fatalf("人工翻转后 resolution = %q, want addressed", got)
	}
	// 读侧计数。
	rc, err := s.PrintResolutionCounts(ctx, "github", "acme", "app")
	if err != nil {
		t.Fatal(err)
	}
	if rc.Addressed != 1 || rc.Ignored != 0 {
		t.Fatalf("counts = %+v, want {Addressed:1 Ignored:0}", rc)
	}
}

// TestReconcileAfterRound 轮次收尾触发点：
// ① changedFiles=nil 保守退化（按本轮 findings 文件集归因）；
// ② 显式 changedFiles 按真实改动集归因。
func TestReconcileAfterRound(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	at := time.Now()

	fOld := domain.Finding{File: "a.go", Line: 1, Severity: "high", Comment: "旧意见甲", By: "p"}
	fNew := domain.Finding{File: "a.go", Line: 8, Severity: "low", Comment: "本轮新意见乙", By: "p"}
	fB := domain.Finding{File: "b.go", Line: 2, Severity: "low", Comment: "b 上的丙", By: "p"}
	fpOld, fpNew, fpB := stFp(fOld), stFp(fNew), stFp(fB)

	// 第 1 轮（head-1）：甲、丙。
	if res := s.UpsertPrints(ctx, "github", "acme", "app", "13", "t1", at,
		[]domain.PrintUpsert{{FP: fpOld, Finding: fOld}, {FP: fpB, Finding: fB}}); res[0].Err != nil || res[1].Err != nil {
		t.Fatalf("第 1 轮入库失败: %+v", res)
	}
	if err := s.MarkPrintsStale(ctx, "github", "acme", "app", "13", "head-1", []string{fpOld, fpB}); err != nil {
		t.Fatal(err)
	}
	// 第 2 轮（head-2）：只报乙（a.go）→ 甲、丙转 stale。
	if res := s.UpsertPrints(ctx, "github", "acme", "app", "13", "t2", at,
		[]domain.PrintUpsert{{FP: fpNew, Finding: fNew}}); res[0].Err != nil {
		t.Fatal(res[0].Err)
	}
	if err := s.MarkPrintsStale(ctx, "github", "acme", "app", "13", "head-2", []string{fpNew}); err != nil {
		t.Fatal(err)
	}

	// ① 保守退化：改动集未知 → 只按本轮 findings 文件（a.go）归因。
	n, err := s.ReconcileAfterRound(ctx, "github", "acme", "app", "13", "head-1", "head-2", nil)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("退化版归因行数 = %d, want 1（只有甲：a.go 且 stale）", n)
	}
	if got := resOf(t, s, "13", fpOld); got != ResolutionAddressed {
		t.Fatalf("甲 = %q, want addressed", got)
	}
	if got := resOf(t, s, "13", fpB); got != "" {
		t.Fatalf("丙（b.go 零意见）保守版不应归因, got %q", got)
	}

	// ② 显式改动集：真实 diff 改了 b.go（哪怕本轮零意见）→ 丙归因。
	n2, err := s.ReconcileAfterRound(ctx, "github", "acme", "app", "13", "head-1", "head-2", []string{"b.go"})
	if err != nil {
		t.Fatal(err)
	}
	if n2 != 1 {
		t.Fatalf("显式版归因行数 = %d, want 1（丙）", n2)
	}
	if got := resOf(t, s, "13", fpB); got != ResolutionAddressed {
		t.Fatalf("丙 = %q, want addressed", got)
	}
	if got := resOf(t, s, "13", fpNew); got != "" {
		t.Fatalf("乙（本轮复现）不应被归因, got %q", got)
	}
}

func TestPrintResolutionCounts_Pending(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	at := time.Now()
	fA := domain.Finding{File: "a.go", Line: 1, Severity: "low", Comment: "A", By: "p"}
	fB := domain.Finding{File: "b.go", Line: 2, Severity: "low", Comment: "B", By: "p"}
	fpA, fpB := stFp(fA), stFp(fB)
	if res := s.UpsertPrints(ctx, "github", "acme", "app", "11", "t1", at,
		[]domain.PrintUpsert{{FP: fpA, Finding: fA}, {FP: fpB, Finding: fB}}); res[0].Err != nil {
		t.Fatal(res[0].Err)
	}
	// 第二轮只出 fpA → 轮次收尾 MarkPrintsStale 对齐新鲜度后 fpB 转 stale
	// （UpsertPrints 只写复现行，staleness 由 MarkPrintsStale 统一收口——见 G1 纪律）
	if res := s.UpsertPrints(ctx, "github", "acme", "app", "11", "t2", at,
		[]domain.PrintUpsert{{FP: fpA, Finding: fA}}); res[0].Err != nil {
		t.Fatal(res[0].Err)
	}
	if err := s.MarkPrintsStale(ctx, "github", "acme", "app", "11", "head-2", []string{fpA}); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.MarkPrintAddressedManual(ctx, "github", "acme", "app", "11", fpA[:8]); err != nil || !ok {
		t.Fatalf("人工 addressed 失败: ok=%v err=%v", ok, err)
	}
	rc, err := s.PrintResolutionCounts(ctx, "github", "acme", "app")
	if err != nil {
		t.Fatal(err)
	}
	if rc.Addressed != 1 || rc.Pending != 1 || rc.Ignored != 0 {
		t.Fatalf("计数不符: %+v", rc)
	}
	// 负控：ignored 不进 Pending
	if ok, err := s.MarkPrintIgnored(ctx, "github", "acme", "app", "11", fpB[:8]); err != nil || !ok {
		t.Fatalf("忽略失败: ok=%v err=%v", ok, err)
	}
	rc, err = s.PrintResolutionCounts(ctx, "github", "acme", "app")
	if err != nil {
		t.Fatal(err)
	}
	if rc.Ignored != 1 || rc.Pending != 0 || rc.Addressed != 1 {
		t.Fatalf("负控后计数不符: %+v", rc)
	}
}
