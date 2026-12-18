// diffprep_baseline.go —— 增量审查基线解析（#249）。
//
// 基线来源是上轮任务落库的 DiffContext.Text，它由 diffprep.addText 生成，
// 形态为「=== path（性质） ===」文件归属头 + 平台原始 per-file hunk（无
// `diff --git` 头）。PrepareIncremental 必须按同一形态切分基线；旧实现用
// diffx.SplitUnifiedDiff（只认 `diff --git`/`+++` 头）恒得空 map，导致前序
// 文件永不命中 AlreadyReviewed。保留 legacy unified diff 解析作为兼容回退。

package argusctx

import (
	"regexp"
	"strings"
)

var preparedDiffHeaderRe = regexp.MustCompile(`^=== (.*)（(?:新增|删除|重命名|修改)） ===$`)

// splitPreparedDiff 把 diffprep 渲染文本按「=== path（性质） ===」归属头切成
// path → per-file hunk 文本（去除 addText 在文件块之间插入的一个分隔换行）。
func splitPreparedDiff(text string) map[string]string {
	out := map[string]string{}
	if text == "" {
		return out
	}
	lines := strings.Split(text, "\n")
	var cur string
	var body []string
	flush := func() {
		if cur == "" {
			return
		}
		out[cur] = strings.Join(body, "\n")
	}
	for _, line := range lines {
		if m := preparedDiffHeaderRe.FindStringSubmatch(line); m != nil {
			flush()
			cur = m[1]
			body = body[:0]
			continue
		}
		if cur != "" {
			body = append(body, line)
		}
	}
	flush()
	return out
}

// diffBodiesEqual 比较当前 per-file hunk 与基线块（忽略首尾换行差异；截断注记
// 等尾部追加内容仍会造成不等 → 按有变化重审，安全侧）。
func diffBodiesEqual(cur, base string) bool {
	return strings.TrimRight(cur, "\n") == strings.TrimRight(base, "\n")
}
