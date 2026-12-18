package reporttmpl

// 评审方法论单源（#218/#223）：mr-review playbook 的代码坏味检查表（5.3 十二类）
// 与提示词锚点只在本文件与 skills/review-playbook/SKILL.md 维护；R4 builtin
// 与 analyst 综合段共用同一份词表，漂移由 playbook_drift_test.go 拦截。
const (
	// ReviewPlaybookVersion 与 skills/review-playbook/SKILL.md 头部的版本同步。
	ReviewPlaybookVersion = "mr-review-5.4@2026-12-16"
	// ReviewPlaybookChecksum 为 skills/review-playbook/SKILL.md 剥离自带
	// checksum 注释行后的真实 sha256 前 16 hex（#241；改内容须同步版本与
	// 校验和，漂移核对测试会实测哈希并拦截）。
	ReviewPlaybookChecksum = "c8fae781ed2772c0"
)

// SmellChecklistItems mr-review playbook 5.3 十二类代码坏味（顺序即词表顺序）。
var SmellChecklistItems = []string{
	"口径重复", // 同一规则/常量/校验逻辑多处手抄
	"魔法值",  // 裸数字/字符串无命名无来源
	"错误处理", // 吞错/错误覆盖/失败无留痕
	"空值边界", // 空集合/零值/越界/超长未兜底
	"并发",   // 共享状态无保护/裸 goroutine/竞态
	"资源",   // 未关闭/泄漏/未超时
	"查询效率", // N+1/循环内 IO/无界扫描
	"可读性",  // 过长函数/嵌套过深/命名不清
	"注释",   // 过时/错误/无谓复述
	"测试",   // 关键分支缺测试/断言空
	"日志",   // 刷屏/缺上下文/敏感泄漏
	"死代码",  // 不可达/遗留分支/未用参数
}

// SmellChecklistSection R4 builtin 系统提示词注入段（#218）。严重度纪律：默认
// low/medium，造成实际影响才升 high；输出格式 位置→问题→建议（可直接抄）。
const SmellChecklistSection = `

===【代码坏味检查表（mr-review 5.3 十二类，词表与 analyst 综合段单源）】===
口径重复（同一规则多处手抄）/ 魔法值（裸数值无来源）/ 错误处理（吞错或覆盖）/
空值边界（空集合/零值/越界）/ 并发（共享状态裸 goroutine）/ 资源（未关闭/未超时）/
查询效率（N+1/循环内 IO）/ 可读性（过长函数/命名不清）/ 注释（过时或复述）/
测试（关键分支缺断言）/ 日志（刷屏/缺上下文/泄漏敏感）/ 死代码（不可达/遗留分支）。
严重度纪律：坏味默认 low/medium，只有造成实际影响（故障/数据/安全）才升 high；
输出格式：位置（file:line）→ 问题（对应类别词）→ 建议（给到可直接抄的改法）。
纯命名/排版偏好不单独刷屏。
`

// ContainsSmellCheckpoint 报告该段是否含完整十二类词表（漂移核对用）。
func ContainsSmellCheckpoint(s string) bool {
	for _, it := range SmellChecklistItems {
		if !contains(s, it) {
			return false
		}
	}
	return true
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
