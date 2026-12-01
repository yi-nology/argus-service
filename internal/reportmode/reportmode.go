// Package reportmode 评审报告模式词表与裁决（#137）。
// L0 纯底座：零 internal 依赖（reporttmpl 同款纪律）。词表
// （simple|detailed|both）是「决策简报要不要发、发什么」的唯一出处；
// reposettings（形状校验）、config（服务级默认解析）、runner（消费分流）
// 运行时消费本包词表——多方钉死由构造保证，防词表漂移（platformVocab/
// reporttmpl 同款先例）。
package reportmode

// 模式词表（白名单唯一出处）。
const (
	// Simple 仅合入决策简报：结论（Go/有条件 Go/No-Go 词表）+ 声称↔实际
	// 对照 + 风险摘要 + 必做清单——给合入决策者的「表面」层。
	Simple = "simple"
	// Detailed 现行为（缺省）：逐条意见行内 + 总结评论——给作者的「深层」层。
	Detailed = "detailed"
	// Both 简报在前、深度报告在后（决策简报独立成评论，不并入总结）。
	Both = "both"
)

// Default 未配置时的缺省：detailed（升级零行为漂移——存量仓/存量部署
// 在升级后收到的评论面与升级前完全一致）。
const Default = Detailed

// IsValid 值是否在词表内。
func IsValid(s string) bool {
	switch s {
	case Simple, Detailed, Both:
		return true
	}
	return false
}

// Keys 有序词表（simple detailed both；文档枚举顺序）。
func Keys() []string {
	return []string{Simple, Detailed, Both}
}

// Resolve 模式裁决：repo（repo_settings 覆盖）> service（env 默认）> Default。
// 任一层给非法/空值都向下一层回退（loadTaskKnobs 的词表复核已把非法值挡成
// 空串，这里再做防御——配置故障不阻断审查，与 reporttmpl.Resolve 同纪律）。
func Resolve(repoLevel, serviceLevel string) string {
	for _, c := range []string{repoLevel, serviceLevel} {
		if IsValid(c) {
			return c
		}
	}
	return Default
}
