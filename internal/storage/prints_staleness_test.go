// prints_staleness_test.go —— 增量重审（G1）意见新鲜度对齐的行为单测。

package storage

import (
	"context"
	"testing"
	"time"

	"github.com/yi-nology/argus/internal/domain"
)

// stFp 指纹构造快捷方式。
func stFp(f domain.Finding) string { return domain.Fingerprint(f.File, f.Comment, f.Line) }

// stState 读回某指纹的新鲜度与锚点。
func stState(t *testing.T, s *Store, number, fp string) (staleness, anchor string) {
	t.Helper()
	rows, err := s.ListFindingPrints(context.Background(), "github", "acme", "app", number)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r.Print == fp {
			return r.Staleness, r.AnchorSHA
		}
	}
	t.Fatalf("指纹 %s 不在库；库里实况: %+v", fp, rows)
	return "", ""
}

// TestMarkPrintsStale_Lifecycle 跨三轮审查的新鲜度迁移：
// 第一轮报 A/B → 都 open；第二轮只报 A → B 转 stale；第三轮复现 B → B 回到 open。
func TestMarkPrintsStale_Lifecycle(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	at := time.Now()

	fA := domain.Finding{File: "a.go", Line: 10, Severity: "high", Comment: "未处理错误 A", By: "correctness"}
	fB := domain.Finding{File: "b.go", Line: 20, Severity: "low", Comment: "命名不一致 B", By: "correctness"}
	fpA, fpB := stFp(fA), stFp(fB)

	// —— 第 1 轮（head-1）：报 A、B
	if res := s.UpsertPrints(ctx, "github", "acme", "app", "7", "t1", at,
		[]domain.PrintUpsert{{FP: fpA, Finding: fA}, {FP: fpB, Finding: fB}}); res[0].Err != nil || res[1].Err != nil {
		t.Fatalf("第 1 轮入库失败: %+v", res)
	}
	if err := s.MarkPrintsStale(ctx, "github", "acme", "app", "7", "head-1", []string{fpA, fpB}); err != nil {
		t.Fatal(err)
	}
	for _, fp := range []string{fpA, fpB} {
		if st, an := stState(t, s, "7", fp); st != domain.PrintStaleOpen || an != "head-1" {
			t.Fatalf("第 1 轮后 %s: staleness=%s anchor=%s，期望 open/head-1", fp, st, an)
		}
	}

	// —— 第 2 轮（head-2）：只报 A → B 应转 stale，A 刷新锚点
	if res := s.UpsertPrints(ctx, "github", "acme", "app", "7", "t2", at,
		[]domain.PrintUpsert{{FP: fpA, Finding: fA}}); res[0].Err != nil {
		t.Fatal(res[0].Err)
	}
	if err := s.MarkPrintsStale(ctx, "github", "acme", "app", "7", "head-2", []string{fpA}); err != nil {
		t.Fatal(err)
	}
	if st, an := stState(t, s, "7", fpA); st != domain.PrintStaleOpen || an != "head-2" {
		t.Fatalf("A 第 2 轮后: staleness=%s anchor=%s，期望 open/head-2", st, an)
	}
	if st, an := stState(t, s, "7", fpB); st != domain.PrintStaleStale || an != "head-1" {
		t.Fatalf("B 第 2 轮后: staleness=%s anchor=%s，期望 stale/head-1（锚点保留报出时的提交）", st, an)
	}

	// —— 第 3 轮（head-3）：复现 B → B 回到 open 并刷新锚点
	if res := s.UpsertPrints(ctx, "github", "acme", "app", "7", "t3", at,
		[]domain.PrintUpsert{{FP: fpB, Finding: fB}}); res[0].Err != nil {
		t.Fatal(res[0].Err)
	}
	if err := s.MarkPrintsStale(ctx, "github", "acme", "app", "7", "head-3", []string{fpB}); err != nil {
		t.Fatal(err)
	}
	if st, an := stState(t, s, "7", fpB); st != domain.PrintStaleOpen || an != "head-3" {
		t.Fatalf("B 第 3 轮后: staleness=%s anchor=%s，期望 open/head-3", st, an)
	}
	// A 本轮未复现 → 转 stale
	if st, _ := stState(t, s, "7", fpA); st != domain.PrintStaleStale {
		t.Fatalf("A 第 3 轮后: staleness=%s，期望 stale", st)
	}
}

// TestMarkPrintsStale_SuppressedUntouched 被抑制的行不参与新鲜度跟踪：
// 它不进 seen（Merger 已剔除），若参与对齐会每轮都被标 stale 变成噪音。
func TestMarkPrintsStale_SuppressedUntouched(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	at := time.Now()

	f := domain.Finding{File: "c.go", Line: 5, Severity: "medium", Comment: "风格问题", By: "correctness"}
	fp := stFp(f)
	if res := s.UpsertPrints(ctx, "github", "acme", "app", "8", "t1", at,
		[]domain.PrintUpsert{{FP: fp, Finding: f}}); res[0].Err != nil {
		t.Fatal(res[0].Err)
	}
	if err := s.MarkPrintsStale(ctx, "github", "acme", "app", "8", "h1", []string{fp}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SuppressPrint(ctx, "github", "acme", "app", "8", fp, f, at); err != nil {
		t.Fatal(err)
	}
	// 下一轮一条都没报（suppressed 行不在 seen 里）
	if err := s.MarkPrintsStale(ctx, "github", "acme", "app", "8", "h2", nil); err != nil {
		t.Fatal(err)
	}
	rows, err := s.ListFindingPrints(ctx, "github", "acme", "app", "8")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r.Print != fp {
			continue
		}
		if r.Status != "suppressed" {
			t.Fatalf("status=%s，期望 suppressed", r.Status)
		}
		if r.Staleness != domain.PrintStaleOpen {
			t.Fatalf("suppressed 行 staleness=%s，应保持 open 不被清零", r.Staleness)
		}
		return
	}
	t.Fatal("指纹不在库")
}

// TestMarkPrintsStale_ZeroFindings 零意见轮：历史 open 行全部转 stale
// （"这轮看了但一条没报"是真实信号）。
func TestMarkPrintsStale_ZeroFindings(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	at := time.Now()

	f := domain.Finding{File: "d.go", Line: 1, Severity: "critical", Comment: "命令注入", By: "security"}
	fp := stFp(f)
	if res := s.UpsertPrints(ctx, "github", "acme", "app", "9", "t1", at,
		[]domain.PrintUpsert{{FP: fp, Finding: f}}); res[0].Err != nil {
		t.Fatal(res[0].Err)
	}
	if err := s.MarkPrintsStale(ctx, "github", "acme", "app", "9", "h1", []string{fp}); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkPrintsStale(ctx, "github", "acme", "app", "9", "h2", nil); err != nil {
		t.Fatal(err)
	}
	if st, an := stState(t, s, "9", fp); st != domain.PrintStaleStale || an != "h1" {
		t.Fatalf("零意见轮后: staleness=%s anchor=%s，期望 stale/h1", st, an)
	}
}

// TestMarkPrintsStale_ReproductionClearsAutoAddressed 复现=「已修复」归因被推翻：
// resolution=addressed 的行在下一轮复现时必须清掉归因（决策依据不能继续显示
// 「已修复」而意见实际又出现了）；人工 ignored 保守保留。
func TestMarkPrintsStale_ReproductionClearsAutoAddressed(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	f := domain.Finding{File: "a.go", Line: 1, Severity: "high", Comment: "空指针", By: "correctness"}
	fp := stFp(f)
	if _, err := s.UpsertPrint(ctx, "github", "acme", "app", "9", fp, f, "t1", time.Now()); err != nil {
		t.Fatal(err)
	}
	// 人工处置两条：一条 ignored、一条 addressed（人工 addressed 同样会被复现推翻——
	// 复现证明「已修复」不成立，无论归因是自动还是人工）。
	if _, err := s.MarkPrintIgnored(ctx, "github", "acme", "app", "9", fp[:8]); err != nil {
		t.Fatal(err)
	}
	f2 := domain.Finding{File: "b.go", Line: 2, Severity: "high", Comment: "越界", By: "correctness"}
	fp2 := stFp(f2)
	if _, err := s.UpsertPrint(ctx, "github", "acme", "app", "9", fp2, f2, "t1", time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.MarkPrintAddressedManual(ctx, "github", "acme", "app", "9", fp2[:8]); err != nil {
		t.Fatal(err)
	}

	// 两条都复现（seen）——addressed 应被清空，ignored 保留。
	if err := s.MarkPrintsStale(ctx, "github", "acme", "app", "9", "head-2", []string{fp, fp2}); err != nil {
		t.Fatal(err)
	}
	rows, err := s.ListFindingPrints(ctx, "github", "acme", "app", "9")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		switch r.Print {
		case fp:
			if r.Resolution != "ignored" {
				t.Fatalf("人工 ignored 应保守保留: resolution=%q", r.Resolution)
			}
		case fp2:
			if r.Resolution != "" {
				t.Fatalf("复现应推翻 addressed 归因: resolution=%q", r.Resolution)
			}
		}
	}
}
