package semsearch

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type funcEmbedder struct {
	fn func(ctx context.Context, texts []string) ([][]float32, error)
}

func (f funcEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	return f.fn(ctx, texts)
}
func (f funcEmbedder) Dim() int { return len(stubVocab) }

// TestRefreshLockLightConcurrentSearch 验证慢 Embed 期间并发 Search 不被阻塞。
func TestRefreshLockLightConcurrentSearch(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.go"), []byte("package a\n\nfunc QueryDB() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	base := &stubEmbedder{}
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	var mu sync.Mutex
	blocking := false
	emb := funcEmbedder{fn: func(ctx context.Context, texts []string) ([][]float32, error) {
		mu.Lock()
		shouldBlock := blocking && len(texts) > 0 && texts[0] != "db" // 只阻塞 Refresh 的 chunk Embed，放行 Search 的单条查询
		mu.Unlock()
		if shouldBlock {
			select {
			case started <- struct{}{}:
			default:
			}
			<-release
		}
		return base.Embed(ctx, texts)
	}}

	ix := NewIndex(emb)
	if err := ix.Refresh(context.Background(), dir); err != nil {
		t.Fatal(err)
	}

	// 修改文件并触发会阻塞的增量 Refresh。
	if err := os.WriteFile(filepath.Join(dir, "a.go"), []byte("package a\n\nfunc QueryDBV2() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	blocking = true
	mu.Unlock()

	done := make(chan error, 1)
	go func() { done <- ix.Refresh(context.Background(), dir) }()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("Refresh 未进入阻塞 Embed")
	}

	// Embed 阻塞期间 Search 必须立即返回既有快照，不被 refreshMu/mu 卡住。
	searchDone := make(chan error, 1)
	go func() {
		hits, err := ix.Search(context.Background(), "db", 5, 0)
		if err == nil && len(hits) == 0 {
			err = errors.New("Search 应命中旧快照")
		}
		searchDone <- err
	}()
	select {
	case err := <-searchDone:
		if err != nil {
			t.Fatalf("并发 Search 失败: %v", err)
		}
	case <-time.After(1 * time.Second):
		t.Fatal("Refresh 在 Embed 期间持锁阻塞了并发 Search")
	}

	close(release)
	if err := <-done; err != nil {
		t.Fatalf("Refresh 完成失败: %v", err)
	}
}

// TestRefreshModifiedFileBudget 验证修改已有文件时不会把旧 chunk 重复计入预算，
// 且超出总预算的新增文件仍会被截断并置位 Truncated。
func TestRefreshModifiedFileBudget(t *testing.T) {
	dir := t.TempDir()
	aPath := filepath.Join(dir, "a.go")
	bPath := filepath.Join(dir, "b.go")
	if err := os.WriteFile(aPath, []byte("package a\nfunc A1() {}\nfunc A2() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bPath, []byte("package a\nfunc B1() {}\nfunc B2() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ix := NewIndex(&stubEmbedder{})
	ix.maxTotalChunks = 4
	if err := ix.Refresh(context.Background(), dir); err != nil {
		t.Fatal(err)
	}
	if ix.Size() != 4 || ix.Truncated() {
		t.Fatalf("初次满载: size=%d truncated=%v", ix.Size(), ix.Truncated())
	}

	// 修改 a.go（仍为 2 个 decl）：旧实现会算 4+2>4 而丢弃修改；修复后应先扣除旧 2 段再重算。
	if err := os.WriteFile(aPath, []byte("package a\nfunc A1New() {}\nfunc A2New() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := ix.Refresh(context.Background(), dir); err != nil {
		t.Fatal(err)
	}
	if ix.Size() != 4 || ix.Truncated() {
		t.Fatalf("原地修改不应误触发截断: size=%d truncated=%v", ix.Size(), ix.Truncated())
	}
	hits, err := ix.Search(context.Background(), "a", 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	foundNew := false
	for _, h := range hits {
		if strings.Contains(h.Text, "A1New") {
			foundNew = true
		}
	}
	if !foundNew {
		t.Fatalf("修改文件的新符号应入索引: hits=%+v", hits)
	}

	// 再追加新文件超出预算 → 置位 Truncated，总 chunk 不超过 maxTotalChunks。
	if err := os.WriteFile(filepath.Join(dir, "c.go"), []byte("package a\nfunc C1() {}\nfunc C2() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := ix.Refresh(context.Background(), dir); err != nil {
		t.Fatal(err)
	}
	if !ix.Truncated() || ix.Size() > 4 {
		t.Fatalf("新增超预算文件应截断且不超过上限: size=%d truncated=%v", ix.Size(), ix.Truncated())
	}
}

// TestRefreshEmbedFailureAtomicity 验证 Embed 报错时不破坏既有索引快照与已删文件状态。
func TestRefreshEmbedFailureAtomicity(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.go"), []byte("package a\n\nfunc QueryDB() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	base := &stubEmbedder{}
	failNext := false
	emb := funcEmbedder{fn: func(ctx context.Context, texts []string) ([][]float32, error) {
		if failNext {
			return nil, errors.New("embed unavailable")
		}
		return base.Embed(ctx, texts)
	}}
	ix := NewIndex(emb)
	if err := ix.Refresh(context.Background(), dir); err != nil {
		t.Fatal(err)
	}

	// 删除旧文件 + 新增文件，但 Embed 失败 → 旧索引必须原样保留。
	if err := os.Remove(filepath.Join(dir, "a.go")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "b.go"), []byte("package a\n\nfunc ParseCfg() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	failNext = true
	if err := ix.Refresh(context.Background(), dir); err == nil {
		t.Fatal("Embed 失败时 Refresh 应返回 error")
	}
	paths := strings.Join(pathList(ix), ",")
	if !strings.Contains(paths, "a.go") || strings.Contains(paths, "b.go") {
		t.Fatalf("Embed 失败不应污染既有快照: paths=%q", paths)
	}
}
