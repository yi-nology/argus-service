package requirement

import (
	"regexp"
	"strings"

	"github.com/yi-nology/argus/internal/plugin"
)

// scopeNoise —— R3 scope_creep 良性注记过滤（真实数据校准）。
// 线上近 7 天 69 个 R5.3 任务带 scope_creep，其中不少注记本身在解释
// "是实现 AC 所必需的数据形状改动/仓库要求的文档同步/仅注释无行为变化"，
// 并非需要作者处理的越界改动，却把全绿验收压成 R5.3 人工确认。
// 过滤只认明确声明无害的措辞，并保留所有含风险/不确定/无关/注入信号的条目。

var (
	benignScopeCreepRe = []*regexp.Regexp{
		regexp.MustCompile(`必要(的)?(改动|修改|调整|变更|配套|实现)`),
		regexp.MustCompile(`无(额外)?(功能|行为)(变更|改动|影响)`),
		regexp.MustCompile(`属(于)?(仓库|项目|规范|团队)(要求|约定)?的?(文档|同步|更新)`),
		regexp.MustCompile(`(文档|注释|命名|格式化|排版|空白|换行)(口径)?(同步|调整|更新|变更)`),
		regexp.MustCompile(`为(了)?(满足|实现|完成).{0,20}(AC|验收|需求)`),
		regexp.MustCompile(`与(本次)?需求(范围)?(一致|相符|相关|同因)`),
		regexp.MustCompile(`正常(的)?(文档|格式|命名|同步|更新|调整)`),
		regexp.MustCompile(`必要(的)?[^，。；]{0,8}(处理|改动|修改|调整|变更|配套|实现)`),
	}
	scopeCreepRiskRe = regexp.MustCompile(`(?i)(但|不过|无法|未能|缺失|缺少|错误|失败|问题|风险|漏洞|泄漏|违规|超出|越界|无关|建议|需确认|待确认|应(移除|拆分|修改|删除|加入)|禁止|硬编码|注意|TODO)`)
	// safeNegationRe 剥离明确否定“无关/额外/超出”的断言短语（真实注记常写
	// “未发现与 MR 标题……无关的文件或逻辑”“非额外功能改动”），避免风险词
	// 正则命中否定句里的“无关/超出”把良性注记误留成 R5.3 触发项。
	safeNegationRe = []*regexp.Regexp{
		regexp.MustCompile(`未(?:发现|见|引入|包含|涉及).{0,30}?(?:无关|超出|越界).{0,12}?(?:文件|逻辑|改动|变更|功能|范围)?`),
		regexp.MustCompile(`非(?:额外|独立|新增)?(?:功能|行为)?(?:改动|变更|需求)`),
		// “防泄漏”是防御措施不是风险信号（“必要防泄漏处理”曾被 泄漏 误伤）。
		regexp.MustCompile(`防(?:止|范)?泄漏`),
	}
)

// FilterBenignScopeCreep 返回保留项与被过滤的良性注记数。
func FilterBenignScopeCreep(items []plugin.ScopeCreepItem) ([]plugin.ScopeCreepItem, int) {
	if len(items) == 0 {
		return items, 0
	}
	kept := make([]plugin.ScopeCreepItem, 0, len(items))
	dropped := 0
	for _, it := range items {
		if isBenignScopeCreep(it.Note) {
			dropped++
			continue
		}
		kept = append(kept, it)
	}
	return kept, dropped
}

func isBenignScopeCreep(note string) bool {
	n := strings.TrimSpace(note)
	// 空注记保守保留；含指令性语句的条目保留，维持反注入可见性。
	if n == "" || LooksInstructional(n) {
		return false
	}
	cleaned := n
	for _, re := range safeNegationRe {
		cleaned = re.ReplaceAllString(cleaned, " ")
	}
	if scopeCreepRiskRe.MatchString(cleaned) {
		return false
	}
	for _, re := range benignScopeCreepRe {
		if re.MatchString(cleaned) {
			return true
		}
	}
	return false
}
