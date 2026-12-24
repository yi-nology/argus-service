package plugin

import (
	"github.com/oagentkit/textx/textutil"
)

// MaxDiffShardRunes 单个补审分片的 diff 文本上限（#221 分片补审）。
const MaxDiffShardRunes = 30000

// DiffShard 单次补审分片：Paths 为该片覆盖的文件（保序），Text 为带归属头的 diff。
type DiffShard struct {
	Paths []string
	// TruncatedPaths 本片内因单文件超上限被截断的文件（#322：分片补审只看到
	// 前 maxRunes，不得计为已覆盖，须留在未审清单触发完备性门）。
	TruncatedPaths []string
	Text           string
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
		truncated := false
		if t, tr := textutil.TruncRunes(txt, maxRunes); tr {
			txt = t + "\n…（分片内单文件截断）"
			truncated = true
		}
		block := "=== " + c.Path + " ===\n" + txt
		if len(cur.Paths) > 0 && len([]rune(cur.Text))+len([]rune(block)) > maxRunes {
			flush()
		}
		cur.Paths = append(cur.Paths, c.Path)
		if truncated {
			cur.TruncatedPaths = append(cur.TruncatedPaths, c.Path)
		}
		if cur.Text != "" {
			cur.Text += "\n"
		}
		cur.Text += block
	}
	flush()
	return shards
}

// CoveredByShards 分片覆盖文件集合（补审后从报告未审清单扣除）。#322：分片内
// 被截断的文件只审到前 maxRunes，不计为已覆盖。
func CoveredByShards(shards []DiffShard) map[string]bool {
	covered := map[string]bool{}
	for _, sh := range shards {
		truncated := make(map[string]bool, len(sh.TruncatedPaths))
		for _, p := range sh.TruncatedPaths {
			truncated[p] = true
		}
		for _, p := range sh.Paths {
			if truncated[p] {
				continue
			}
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
