package reporttmpl

import (
	"strings"
	"testing"
)

// #208/#209/#210/#211/#212 综合段提示词必须携带的纪律与 schema 锚点
// （体积 ≤3000 runes 由 registry_test 钉住）。
func TestSynthesisPromptExtAnchors(t *testing.T) {
	p := AnalystSynthesisPrompt(Analyst)
	for _, anchor := range []string{
		// #208/#209 输入与讨论纪律
		"已有讨论", "提交标题", "不重复他人已提意见", "checked", "discussions",
		// #210 描述空洞分支与影响面七维/变更总结/风险分级
		"描述空洞", "summary", "impact", "risk_grades", "features", "callers", "observability",
		// #211 防过度设计闸门 + 内聚/耦合检查表 + migration 输出纪律 + 漏项
		"防过度设计", "保留现状", "keep_as_is", "职责分层", "幂等",
		"协议手数", "生产消费数据源不一致", "P0：", "阻塞：", "first_move", "blocking",
		"脏数据", "边界条件",
		// #212 已核四类
		"边界值", "兼容性", "测试覆盖",
	} {
		if !strings.Contains(p, anchor) {
			t.Fatalf("综合段提示词缺锚点 %q", anchor)
		}
	}
}
