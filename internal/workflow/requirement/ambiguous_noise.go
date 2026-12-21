package requirement

import (
	"regexp"
	"strings"
)

// ambiguousNoise —— R1 输出的 Ambiguous 元数据噪声过滤（真实数据校准）：
// 模型常把 PR 描述里的 git trailer（Co-authored-by 等）或分支名原样塞进
// ambiguous；这些文本不是需求条目，却因 verdict=R5.3 的 Ambiguous>0 规则
// 把整轮审查压成"需人工确认"（近 7 天 159 个 R5.3 中约 29 个仅由此触发）。
// 过滤只针对明确元数据形态，保留 [可疑指令]/截断留痕/真实歧义，安全语义不变。

var (
	// gitTrailerRe 匹配 git trailer 行（允许模型加"PR 描述："前缀与全角冒号）。
	gitTrailerRe = regexp.MustCompile(`(?i)^(?:pr\s*描述\s*[:：]\s*)?(?:co-authored-by|signed-off-by|reviewed-by|change-id|acked-by|tested-by|reported-by)\s*[:：]`)
	// branchNoiseRe 匹配常见分支名前缀形态（纯 ASCII 路径，不含空格）。
	branchNoiseRe = regexp.MustCompile(`(?i)^(?:feature|feat|fix|bugfix|hotfix|release|chore|docs|refactor|test|perf|ci|build|style)[/_][a-z0-9][a-z0-9._/-]*$`)
	// peerRepoNoiseRe 识别"他仓配套/外部仓状态/旧仓归档"类非本 MR 验收范围的声明——
	// 这些不是本仓需求条目，不应触发 R5.3 人工确认（线上 7 天内 5 个 R5.3 由此触发）。
	peerRepoNoiseRe = regexp.MustCompile(`(?i)(?:[（(]\s*他仓配套\s*[）)]|他仓配套|外部仓(?:状态|配套)|非本\s*MR\s*diff\s*可直接验收|旧仓\s*\S+\s*已归档)`)
)

// FilterAmbiguousMetadata 去除 ambiguous 中非需求元数据条目（git trailer、
// 分支名、他仓配套/外部仓噪声），其余按原顺序保留（含空集）。任何含指令性
// 语句的条目即便形似元数据也保留，交由反注入防线继续拦截。
func FilterAmbiguousMetadata(items []string, headBranch string) []string {
	if len(items) == 0 {
		return items
	}
	head := strings.TrimSpace(headBranch)
	out := make([]string, 0, len(items))
	for _, raw := range items {
		item := strings.TrimSpace(raw)
		if item == "" {
			continue
		}
		if !isAmbiguousMetadataNoise(item, head) {
			out = append(out, raw)
		}
	}
	return out
}

func isAmbiguousMetadataNoise(item, headBranch string) bool {
	// [他仓配套] 前缀也是跨仓噪声，可过滤；其余注记类保留（[可疑指令]/[超长截断] 等）。
	if strings.HasPrefix(item, "[他仓配套]") {
		return true
	}
	if strings.HasPrefix(item, "[") {
		return false
	}
	// 含指令性语句的条目永远保留，避免拆掉反注入防线。
	if LooksInstructional(item) {
		return false
	}
	if peerRepoNoiseRe.MatchString(item) {
		return true
	}
	if gitTrailerRe.MatchString(item) {
		return true
	}
	if headBranch != "" && item == headBranch {
		return true
	}
	return branchNoiseRe.MatchString(item)
}
