// Package severity severity 词表与序的单源（ReviewPolicy 批次 1，#16 后半）。
// 此前词表与降序权重散落三处手写（reposettings 词表、runner severityRank、
// evalq 表序）——写错档位等于配置静默无效，单源后三消费面同源防漂移。
// 与 domain.Finding.Severity 词表对齐（harness-word-table 门禁钉住）。
package severity

import (
	"errors"
	"fmt"
)

// vocab severity 升序（index 即权重；critical 最高）。
var vocab = []string{"low", "medium", "high", "critical"}

// Vocab 词表副本（升序：low<medium<high<critical）。前端选项与校验同源。
func Vocab() []string {
	out := make([]string, len(vocab))
	copy(out, vocab)
	return out
}

// Rank 权重（词表内 index；未知档位返回 -1——低于全部已知档位，宁收紧不
// 宁放行：地板判定时未知档位一律不过）。
func Rank(sev string) int {
	for i, v := range vocab {
		if v == sev {
			return i
		}
	}
	return -1
}

// Compare 降序比较（critical>high>medium>low；未知档位低于全部已知档位）。
func Compare(a, b string) int { return Rank(a) - Rank(b) }

// ErrInvalid 非法档位（Parse 返回，errors.Is 可判）。
var ErrInvalid = errors.New("severity: invalid level")

// Parse 词表校验（错误文案携词表；rpolicy/reposettings 校验共用）。
func Parse(s string) (string, error) {
	if Rank(s) >= 0 {
		return s, nil
	}
	return "", fmt.Errorf("%w（词表 %v）: %q", ErrInvalid, Vocab(), s)
}

// FloorPasses 地板判定：sev 达到 floor 档（floor 空 = 不设限全过）。
// 行为与既有 runner_reply_controls.severityRank 逐字兼容：非法地板
// （Rank=-1）→ 全保留（展示层静默宁宽不宁严；非法配置在 Validate 层拦截，
// 运行时防御取宽松）；未知档位（Rank=-1）→ 低于任何已知地板 → 被静默。
func FloorPasses(floor, sev string) bool {
	if floor == "" {
		return true
	}
	return Rank(sev) >= Rank(floor)
}
