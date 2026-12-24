package semsearch

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"slices"
)

// Size 索引内 chunk 总数（观测面）。
func (ix *Index) Size() int {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	n := 0
	for _, fi := range ix.files {
		n += len(fi.chunks)
	}
	return n
}

// Truncated 建索引时是否触达文件数/chunk 数上限。
func (ix *Index) Truncated() bool {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	return ix.truncated
}

// Precise 索引是否处于精确边模式（v5.11.0 导出直建 Index 的读面；Manager.Precise
// 是同判的目录入口）：最近一次 Refresh 成功应用 EdgeAugmenter 精确边为 true；
// false=纯词法/augmenter 未配置/失败闩降级。图工具据此注明「词法级边」或
// 「类型解析级边（go/types）」。
func (ix *Index) Precise() bool {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	return ix.precise
}

// Searchable 索引是否可语义检索（v6.1.0）：embedder 非 nil 即 true——纯图模式
// （NewIndex(nil)）图面可用但 Search 在单源拦截报错，消费方（审查管线挂
// search_sem 前的挂载判定）据此避免挂出必然报错的死工具。与 Index.Search 的
// embedder 判断同源（embedder 构造期定型，读锁防御未来可能的运行期注入）。
func (ix *Index) Searchable() bool {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	return ix.embedder != nil
}

// refreshPending Refresh 待落地的单文件抽取结果（收集与落地两段的中转项）。
type refreshPending struct {
	rel    string
	fp     fileFP
	chunks []Chunk
	edges  []symEdge // 与 chunks 同一次解析的调用边（v5.9.0 图面）
}

// Refresh 扫描目录并增量刷新索引：新文件/指纹变更的文件在锁外抽 chunk、批量
// 向量化与拉取精确调用边，仅在短临界区原子提交并单次重建快照与图面。并发读
// （Search/Trace/SymbolContext）不被网络 embedding 或 go/packages 阻塞；Embed
// 失败时不污染既有 files/paths/sym。
func (ix *Index) Refresh(ctx context.Context, dir string) error {
	ix.refreshMu.Lock()
	defer ix.refreshMu.Unlock()

	found, modPath, scanned, err := ix.scanRefresh(dir)
	if err != nil {
		return err
	}
	// 文件数截断事实（#336）：必须参与快路径判断与截断位登记——满额后新增
	// 排在末尾的文件时 found[:maxFiles] 与上次一致（dirty=false），此前直接
	// 走零变更快路径 return nil，既不索引新文件也不置 Truncated，调用方无从得知。
	truncatedByFiles := scanned > ix.maxFiles

	// ① 短临界区快照当前文件指纹、计算精确剩余 chunk 预算（剔除待删除与待重嵌旧文件，避免重复计费）。
	live, deleted, pending, remaining, truncatedByChunks, needAug, augSig := ix.planRefresh(found)
	dirty := len(deleted) > 0 || len(pending) > 0
	if !dirty && !truncatedByChunks && !needAug {
		if truncatedByFiles {
			// 仅文件数截断、无内容变更：登记截断位后返回（不重建，但 Truncated
			// 必须如实为 true，调用方据此知悉索引不全）。
			ix.mu.Lock()
			ix.truncated = true
			ix.mu.Unlock()
		}
		return nil // 零变更快路径：不重建 paths/graph、不触网
	}

	// ② 锁外抽取待重嵌文件（Go AST 解析）并按剩余预算截断
	if len(pending) > 0 {
		var extractTruncated bool
		pending, extractTruncated = ix.extractPending(found, modPath, pending, remaining)
		if extractTruncated {
			truncatedByChunks = true
		}
	}

	// ③ 锁外批量向量化（embedder 非 nil 且有待嵌入段）
	var vecs [][]float32
	var textsCount int
	if ix.embedder != nil && len(pending) > 0 {
		texts := make([]string, 0, len(pending)*4)
		for _, p := range pending {
			for _, c := range p.chunks {
				texts = append(texts, c.Text)
			}
		}
		textsCount = len(texts)
		if textsCount > 0 {
			var eerr error
			vecs, eerr = ix.embedder.Embed(ctx, texts)
			if eerr != nil {
				return fmt.Errorf("chunk 向量化失败（%d 段）: %w", textsCount, eerr)
			}
			if len(vecs) != textsCount {
				return fmt.Errorf("向量化返回数不符: got %d, want %d", len(vecs), textsCount)
			}
		}
	}

	// ④ 锁外执行精确边钩子（仅签名变化且未置失败闩时拉取，失败降级词法不阻断）
	augRan, augEdges, augErr := false, [][2]string(nil), error(nil)
	if needAug {
		augRan = true
		augEdges, augErr = ix.aug.Edges(ctx, dir)
	}

	// ⑤ 短临界区原子提交 + 单次重建 paths 与 symGraph
	ix.mu.Lock()
	defer ix.mu.Unlock()
	if truncatedByFiles || truncatedByChunks {
		ix.truncated = true
	}
	_ = live
	for _, rel := range deleted {
		delete(ix.files, rel)
	}
	if ix.embedder == nil {
		for _, p := range pending {
			ix.files[p.rel] = &fileIndex{fp: p.fp, chunks: p.chunks, edges: p.edges}
		}
	} else {
		pos := 0
		for _, p := range pending {
			fi := &fileIndex{fp: p.fp, edges: p.edges}
			for _, c := range p.chunks {
				fi.chunks = append(fi.chunks, c)
				fi.vecs = append(fi.vecs, vecs[pos])
				pos++
			}
			ix.files[p.rel] = fi
		}
	}
	if augRan {
		if augErr != nil {
			ix.augFailed = true
			ix.precise = false
			ix.augEdges = nil
		} else {
			ix.augSig = augSig
			ix.augEdges = augEdges
			ix.precise = true
		}
	}
	ix.rebuildPathsLocked()
	ix.rebuildGraphLocked()
	return nil
}

// scanRefresh Refresh 前置扫描：目录枚举 + go.mod module 声明（import 限定消歧
// 输入；缺失空串降级）+ 文件数上限截断（truncated 位在提交临界区登记）。
func (ix *Index) scanRefresh(dir string) (found []scannedFile, modPath string, scanned int, err error) {
	found, err = scanDir(dir)
	if err != nil {
		return nil, "", 0, err
	}
	modPath = modulePathOf(dir)
	scanned = len(found)
	if scanned > ix.maxFiles {
		found = found[:ix.maxFiles]
	}
	return found, modPath, scanned, nil
}

// planRefresh 在短临界区计算待删除/待抽取文件、剩余 chunk 预算，并判断是否需拉取精确边。
func (ix *Index) planRefresh(found []scannedFile) (
	live map[string]bool, deleted []string, pending []refreshPending,
	remaining int, truncatedByChunks, needAug bool, augSig uint64,
) {
	ix.mu.Lock()
	defer ix.mu.Unlock()

	live = make(map[string]bool, len(found))
	var candidates []scannedFile
	for _, f := range found {
		live[f.rel] = true
		if old, ok := ix.files[f.rel]; ok && old.fp == f.fp {
			continue
		}
		candidates = append(candidates, f)
	}
	for rel := range ix.files {
		if !live[rel] {
			deleted = append(deleted, rel)
		}
	}
	// 精确计算保留文件（未变更文件）的 chunk 总数：已删除与待重嵌文件不再占预算，避免修改文件重复计费。
	pendingSet := make(map[string]bool, len(candidates))
	for _, f := range candidates {
		pendingSet[f.rel] = true
	}
	keptTotal := 0
	for rel, fi := range ix.files {
		if live[rel] && !pendingSet[rel] {
			keptTotal += len(fi.chunks)
		}
	}

	remaining = ix.maxTotalChunks - keptTotal
	if remaining <= 0 {
		truncatedByChunks = len(candidates) > 0
	} else {
		pending = make([]refreshPending, len(candidates))
		for i, f := range candidates {
			pending[i] = refreshPending{rel: f.rel, fp: f.fp}
		}
	}

	if ix.aug != nil && !ix.augFailed {
		augSig = augSignature(found)
		needAug = augSig != ix.augSig
	}
	return live, deleted, pending, remaining, truncatedByChunks, needAug, augSig
}

// extractPending 锁外抽取待重嵌文件的 chunk 与调用边，并按剩余总预算截断。
func (ix *Index) extractPending(found []scannedFile, modPath string, pending []refreshPending, remaining int) ([]refreshPending, bool) {
	contentByRel := make(map[string][]byte, len(pending))
	for _, f := range found {
		contentByRel[f.rel] = f.content
	}
	kept := make([]refreshPending, 0, len(pending))
	used := 0
	truncated := false
	for _, p := range pending {
		chunks, edges := extractChunks(p.rel, contentByRel[p.rel], modPath)
		if len(chunks) > maxFileChunks {
			chunks = chunks[:maxFileChunks]
		}
		if used >= remaining {
			if len(chunks) > 0 {
				truncated = true
			}
			continue
		}
		if used+len(chunks) > remaining {
			chunks = chunks[:remaining-used]
			truncated = true
		}
		used += len(chunks)
		p.chunks = chunks
		p.edges = edges
		kept = append(kept, p)
	}
	return kept, truncated
}

// rebuildPathsLocked 重建排序路径快照（调用方持锁）。
func (ix *Index) rebuildPathsLocked() {
	ix.paths = ix.paths[:0]
	for rel := range ix.files {
		ix.paths = append(ix.paths, rel)
	}
	slices.Sort(ix.paths)
}

// Search 按 query 向量对全库 chunk 余弦打分，取相似度降序 topK（minScore>0 时
// 过滤低分命中）。纯图模式（embedder nil，v5.11.0）返回「语义检索未启用」
// error——Manager.Search 经本方法到达同一判断，拦截单源在此（Manager 层不重复）。
func (ix *Index) Search(ctx context.Context, query string, topK int, minScore float32) ([]Hit, error) {
	if ix.embedder == nil {
		return nil, fmt.Errorf("语义检索未启用（未配置 embedding）")
	}
	qv, err := ix.embedder.Embed(ctx, []string{query})
	if err != nil {
		return nil, fmt.Errorf("query 向量化失败: %w", err)
	}
	if len(qv) != 1 || len(qv[0]) == 0 {
		return nil, fmt.Errorf("query 向量化返回空")
	}
	ix.mu.Lock()
	defer ix.mu.Unlock()
	type scored struct {
		h Hit
	}
	hits := make([]scored, 0, 64)
	for _, rel := range ix.paths {
		fi := ix.files[rel]
		if fi == nil {
			continue // 快照与文件集的瞬时不一致防御
		}
		for i, c := range fi.chunks {
			s := cosine(qv[0], fi.vecs[i])
			if minScore > 0 && s < minScore {
				continue
			}
			hits = append(hits, scored{h: Hit{
				Path: c.Path, Line: c.Line, Symbol: c.Symbol, Score: s, Text: c.Text,
			}})
		}
	}
	slices.SortFunc(hits, func(a, b scored) int { return cmp.Compare(b.h.Score, a.h.Score) })
	if topK <= 0 {
		topK = 5
	}
	if len(hits) > topK {
		hits = hits[:topK]
	}
	out := make([]Hit, 0, len(hits))
	for _, h := range hits {
		// v5.9.0 图面：Symbol 非空的命中附调用方/被调邻接（sym 为 nil 跳过——
		// 图随 Refresh 重建，Refresh 成功后不会为 nil，防御留底）。
		if h.h.Symbol != "" && ix.sym != nil {
			h.h.Neighbors = ix.sym.neighborsOf(h.h.Symbol)
		}
		out = append(out, h.h)
	}
	return out, nil
}

// cosine 余弦相似度（零向量回 0；f64 中转避免 f32 累加误差）。
func cosine(a, b []float32) float32 {
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	var dot, na, nb float64
	for i := range n {
		dot += float64(a[i]) * float64(b[i])
		na += float64(a[i]) * float64(a[i])
		nb += float64(b[i]) * float64(b[i])
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return float32(dot / (math.Sqrt(na) * math.Sqrt(nb)))
}
