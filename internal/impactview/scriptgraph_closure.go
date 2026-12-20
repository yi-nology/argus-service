// scriptgraph_closure.go —— 词法图 source/import 反向闭包（多源 BFS + 枢纽截断）。

package impactview

import (
	"path/filepath"
	"time"
)

// 枢纽截断阈值（v2026-12-18，kylin-compute-console MR!898 实弹）：
// 前端 monorepo 的 DI 汇总文件（composition/services.ts 47 个装载方）与
// 包级 barrel（packages/api-client/src/index.ts 330 个装载方）会让 3 跳闭包
// 从 20 个直接受影响文件膨胀到 845 个（全仓 1/3），快照被容量守卫裁碎、
// 风险理由恒为「波及 400」。纪律：枢纽文件自身作为受影响节点入图（直接面
// 保留），但不再从它向深层扩散；重导出 barrel（index.* / __init__.py）阈值
// 更低，因其装载方绝大多数只用了桶里别的导出，不代表本次改动真有波及。
const (
	scriptHubFanout    = 24
	scriptBarrelFanout = 8
)

// scriptImportHub 该文件是否应停止深层闭包扩散。
func scriptImportHub(sg *scriptGraph, rel string) bool {
	n := len(sg.sourcedBy[rel])
	if n >= scriptHubFanout {
		return true
	}
	if n < scriptBarrelFanout {
		return false
	}
	switch filepath.Base(rel) {
	case "index.ts", "index.tsx", "index.js", "index.jsx", "index.mjs", "index.vue", "__init__.py":
		return true
	}
	return false
}

type closureParent struct {
	rel string
	ups []string
	idx int
}

func seedClosureQueue(sg *scriptGraph, changed []string) (map[string]bool, []string) {
	seen := make(map[string]bool, len(changed))
	current := make([]string, 0, len(changed))
	for _, c := range changed {
		if c == "" || seen[c] {
			continue
		}
		seen[c] = true
		if _, ok := sg.byRel[c]; !ok {
			continue
		}
		current = append(current, c)
	}
	return seen, current
}

func attachExistingSourceEdge(k *scriptLayerSink, fromID, toID string) {
	// 已在图内（改动文件或先前已纳入的受影响文件）：补边不重复计数
	if k.nodeSeen[toID] && k.addEdge(Edge{From: fromID, To: toID, Rel: RelSource}) {
		k.edges++
	}
}

func enqueueNewAffectedSource(k *scriptLayerSink, sg *scriptGraph, seen map[string]bool,
	fromID, toID, up string, nextDepth int) (string, bool) {
	if !k.allowAffected(up) {
		return "", false
	}
	seen[up] = true
	k.addNode(Node{
		ID: toID, Kind: KindFile, Label: shortLabel(up), Detail: up,
		Depth: nextDepth,
	})
	k.recordAffected(up)
	if k.addEdge(Edge{From: fromID, To: toID, Rel: RelSource}) {
		k.edges++
	}
	if scriptImportHub(sg, up) {
		k.hubCuts++
		return "", true
	}
	return up, true
}

func stepClosureParent(k *scriptLayerSink, sg *scriptGraph, seen map[string]bool, p *closureParent, nextDepth int) (string, bool) {
	for p.idx < len(p.ups) {
		up := p.ups[p.idx]
		p.idx++
		if up == p.rel {
			continue
		}
		fromID, toID := "file:"+p.rel, "file:"+up
		if seen[up] {
			attachExistingSourceEdge(k, fromID, toID)
			continue
		}
		return enqueueNewAffectedSource(k, sg, seen, fromID, toID, up, nextDepth)
	}
	return "", false
}

func expandClosureLevel(k *scriptLayerSink, sg *scriptGraph, seen map[string]bool, current []string, nextDepth int) []string {
	parents := make([]closureParent, 0, len(current))
	for _, cur := range current {
		parents = append(parents, closureParent{rel: cur, ups: sg.sourcedBy[cur]})
	}
	var nextLevel []string
	// 同层跨改动源轮转分配预算：单个高扇出改动源不能在同一层吃光
	// MaxScriptTargets，导致排在其后的改动源一个直接受影响方都拿不到。
	for progress := true; progress; {
		progress = false
		for pi := range parents {
			if nextUp, advanced := stepClosureParent(k, sg, seen, &parents[pi], nextDepth); advanced {
				if nextUp != "" {
					nextLevel = append(nextLevel, nextUp)
				}
				progress = true
			}
		}
	}
	return nextLevel
}

// applySourceClosure source/import 反向闭包（多源 BFS，v2026-12-18）。
//   - 初始队列=全部改动文件（depth 0），逐层展开装载方；
//   - 受影响文件全局唯一（不再按改动源重复建边/重复计数），预算按唯一文件
//     封顶，depth 1 天然先于 depth 2/3，词典序无法让单个改动源饿死其余；
//   - 边沿真实依赖链逐跳建（t → 装载 t 的 up），而不是把传递闭包拍平成
//     改动文件直连所有传递装载方（旧实现丢失中间枢纽节点、图呈神秘星爆）；
//   - 改动文件之间的 import 关系保留为改动→改动边；已在图内的装载方重复
//     命中只补边不重复计数；
//   - 枢纽（高扇入 barrel / DI 汇总）自身入图但不继续向深层扩散。
func applySourceClosure(k *scriptLayerSink, sg *scriptGraph, changed []string, deadline time.Time) {
	seen, current := seedClosureQueue(sg, changed)
	for depth := 0; depth < MaxImportDepth && len(current) > 0; depth++ {
		if time.Now().After(deadline) {
			k.truncated = true
			break
		}
		current = expandClosureLevel(k, sg, seen, current, depth+1)
	}
}
