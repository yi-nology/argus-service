package plugin

import (
	"strings"
	"testing"
)

// #221 分片补审不变量：每个未审文件至少被一片覆盖，且分片文本带归属头。
func TestBuildDiffShardsCoversAllFiles(t *testing.T) {
	var omitted []DiffChunk
	for _, n := range []string{"a.yaml", "b.yaml", "c.yaml", "d.yaml", "e.yaml"} {
		omitted = append(omitted, DiffChunk{Path: n, Text: strings.Repeat("x", 80)})
	}
	shards := BuildDiffShards(omitted, 200)
	if len(shards) < 2 {
		t.Fatalf("应拆成多片，实得 %d 片", len(shards))
	}
	covered := CoveredByShards(shards)
	for _, c := range omitted {
		if !covered[c.Path] {
			t.Errorf("文件未被任何分片覆盖: %s", c.Path)
		}
	}
	for _, sh := range shards {
		for _, p := range sh.Paths {
			if !strings.Contains(sh.Text, "=== "+p+" ===") {
				t.Errorf("分片文本缺归属头 %s", p)
			}
		}
	}
	left := UnreviewedExcept([]string{"a.yaml", "b.yaml"}, covered)
	if len(left) != 0 {
		t.Fatalf("补审后未审清单应为空，实得 %v", left)
	}
}
