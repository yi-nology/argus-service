package plugin

import (
	"github.com/oagentkit/textx/textutil"
)

// MaxDiffShardRunes 单个补审分片的 diff 文本上限（#221 分片补审）。
const MaxDiffShardRunes = 30000

// DiffShard 单次补审分片：Paths 为该片覆盖的文件（保序），Text 为带归属头的 diff。
type DiffShard struct {
	Paths []string
	Text  string
}

// BuildDiffShards 把预算未纳入审查的文件 diff 按上限贪心分片（保序）：每个文件
// 至少进入一片；单片内文件文本超过上限时对该文件自身截断。
func BuildDiffShards(omitted []DiffChunk, maxRunes int) []DiffShard {
	if maxRunes <= 0 {
		maxRunes = MaxDiffShardRunes
	}
	var shards []DiffShard
	cur := DiffShard{}
	flush := func() {
		if len(cur.Paths) > 0 {
			shards = append(shards, cur)
			cur = DiffShard{}
		}
	}
	for _, c := range omitted {
		txt := c.Text
		if t, tr := textutil.TruncRunes(txt, maxRunes); tr {
			txt = t + "\n…（分片内单文件截断）"
		}
		block := "=== " + c.Path + " ===\n" + txt
		if len(cur.Paths) > 0 && len([]rune(cur.Text))+len([]rune(block)) > maxRunes {
			flush()
		}
		cur.Paths = append(cur.Paths, c.Path)
		if cur.Text != "" {
			cur.Text += "\n"
		}
		cur.Text += block
	}
	flush()
	return shards
}

// CoveredByShards 分片覆盖文件集合（补审后从报告未审清单扣除）。
func CoveredByShards(shards []DiffShard) map[string]bool {
	covered := map[string]bool{}
	for _, sh := range shards {
		for _, p := range sh.Paths {
			covered[p] = true
		}
	}
	return covered
}

// UnreviewedExcept 从未审清单中扣除已补审覆盖的文件。
func UnreviewedExcept(unreviewed []string, covered map[string]bool) []string {
	if len(covered) == 0 {
		return unreviewed
	}
	var out []string
	for _, p := range unreviewed {
		if !covered[p] {
			out = append(out, p)
		}
	}
	return out
}
