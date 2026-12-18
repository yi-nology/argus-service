package reporttmpl

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// skillChecksum 计算 SKILL.md 的真实内容校验和：剥离自带 checksum 的版本注释行
// （自引用）后取 sha256 前 16 hex。
func skillChecksum(text string) string {
	lines := strings.Split(text, "\n")
	kept := make([]string, 0, len(lines))
	for _, ln := range lines {
		if strings.HasPrefix(strings.TrimSpace(ln), "<!-- review-playbook ") {
			continue
		}
		kept = append(kept, ln)
	}
	sum := sha256.Sum256([]byte(strings.Join(kept, "\n")))
	return hex.EncodeToString(sum[:])[:16]
}

// #218/#223 漂移核对：prompt（R4 注入段 + analyst 综合段）与受控 skill 文件必须
// 共用同一套 12 类坏味词表与关键锚点；任一侧删掉检查项即红。
func TestPlaybookSmellChecklistDrift(t *testing.T) {
	analyst := AnalystSynthesisPrompt(Analyst)
	for _, want := range []string{
		"口径重复", "魔法值", "错误处理", "空值边界", "并发", "资源",
		"查询效率", "可读性", "注释", "测试", "日志", "死代码",
	} {
		if !strings.Contains(analyst, want) {
			t.Errorf("analyst 综合段提示词缺坏味类别 %q", want)
		}
		if !strings.Contains(SmellChecklistSection, want) {
			t.Errorf("R4 注入段缺坏味类别 %q", want)
		}
	}
	if !ContainsSmellCheckpoint(analyst) {
		t.Error("analyst 提示词未覆盖 12 类坏味词表")
	}
	if !ContainsSmellCheckpoint(SmellChecklistSection) {
		t.Error("R4 注入段未覆盖 12 类坏味词表")
	}
}

// #223 方法论锚点与受控 skill 文件一致性：skill 文件须存在、带版本/检查锚点，
// 且 prompt 的关键纪律锚点（防过度设计/内聚检查/已核）不得被改丢。
func TestReviewPlaybookSkillAnchorDrift(t *testing.T) {
	analyst := AnalystSynthesisPrompt(Analyst)
	for _, anchor := range []string{"防过度设计", "内聚检查", "已核"} {
		if !strings.Contains(analyst, anchor) {
			t.Errorf("analyst 提示词缺方法论锚点 %q", anchor)
		}
	}
	raw, err := os.ReadFile(filepath.Join("..", "..", "skills", "review-playbook", "SKILL.md"))
	if err != nil {
		t.Fatalf("受控 skill 文件缺失: %v", err)
	}
	text := string(raw)
	for _, want := range []string{
		ReviewPlaybookVersion, ReviewPlaybookChecksum,
		"防过度设计", "内聚检查", "已核",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("skills/review-playbook/SKILL.md 缺锚点 %q", want)
		}
	}
	if !ContainsSmellCheckpoint(text) {
		t.Error("skills/review-playbook/SKILL.md 未覆盖 12 类坏味词表")
	}
}

// #241 校验和必须是真实内容哈希（而非手写常量互抄）：改 SKILL.md 忘同步
// 版本/校验和即红。
func TestReviewPlaybookChecksumMatchesSkillContent(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "skills", "review-playbook", "SKILL.md"))
	if err != nil {
		t.Fatalf("受控 skill 文件缺失: %v", err)
	}
	text := string(raw)
	got := skillChecksum(text)
	if got != ReviewPlaybookChecksum {
		t.Fatalf("SKILL.md 实际校验和 %s != ReviewPlaybookChecksum %s（须同步版本/校验和）", got, ReviewPlaybookChecksum)
	}
	if !strings.Contains(text, "checksum: "+got) {
		t.Errorf("SKILL.md 头部注释未写实际校验和 %s", got)
	}
	if !strings.Contains(text, "version: "+ReviewPlaybookVersion) {
		t.Errorf("SKILL.md 头部注释未写版本 %s", ReviewPlaybookVersion)
	}
}
