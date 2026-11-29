// effort_test.go —— effort 分档词表、校验与映射（G7）。

package reposettings

import (
	"strings"
	"testing"
)

func effortStrp(s string) *string { return &s }

// TestEffortVocabAndResolver 词表校验 + 生效值回落。
func TestEffortVocabAndResolver(t *testing.T) {
	for _, v := range EffortVocab {
		if !IsValidEffort(v) {
			t.Fatalf("%q 应在词表内", v)
		}
	}
	if IsValidEffort("turbo") {
		t.Fatal("turbo 不在词表，应拒绝")
	}

	// 未设置 / 非法 / nil 接收者 → standard
	cases := []*Settings{
		{},
		{Effort: effortStrp("bogus")},
		nil,
	}
	for i, s := range cases {
		if got := s.EffortOf(); got != EffortDefault {
			t.Fatalf("case %d: EffortOf = %q，期望 %q", i, got, EffortDefault)
		}
	}
	if got := (&Settings{Effort: effortStrp("strict")}).EffortOf(); got != "strict" {
		t.Fatalf("EffortOf = %q，期望 strict", got)
	}
}

// TestEffortScaleAndReviewN 分档 → 预算倍率 / 采样数。
func TestEffortScaleAndReviewN(t *testing.T) {
	if got := EffortBudgetScale("low"); got != 0.5 {
		t.Fatalf("low 倍率 = %v，期望 0.5", got)
	}
	if got := EffortBudgetScale("standard"); got != 1.0 {
		t.Fatalf("standard 倍率 = %v，期望 1.0", got)
	}
	if got := EffortBudgetScale("strict"); got != 2.0 {
		t.Fatalf("strict 倍率 = %v，期望 2.0", got)
	}
	// adaptive 给基准（调用方按风险再定）
	if got := EffortBudgetScale("adaptive"); got != 1.0 {
		t.Fatalf("adaptive 倍率 = %v，期望 1.0", got)
	}
	if got := EffortReviewN("strict"); got != 2 {
		t.Fatalf("strict 采样 = %d，期望 2", got)
	}
	for _, v := range []string{"low", "standard", "adaptive", ""} {
		if got := EffortReviewN(v); got != 1 {
			t.Fatalf("%q 采样 = %d，期望 1（不采样）", v, got)
		}
	}
}

// TestParseEffort Parse 词表校验：非法 effort 整份拒绝（配置写错比不生效更危险）。
func TestParseEffort(t *testing.T) {
	if _, err := Parse([]byte(`{"effort":"strict"}`)); err != nil {
		t.Fatalf("合法 effort 应通过，got %v", err)
	}
	_, err := Parse([]byte(`{"effort":"turbo"}`))
	if err == nil {
		t.Fatal("非法 effort 应拒绝")
	}
	if !strings.Contains(err.Error(), "effort") {
		t.Fatalf("错误信息应点名 effort，got %v", err)
	}
}

// TestIsZeroCoversEffort 回归钉（实测 bug）：IsZero 曾漏 Effort——
// {"effort":"strict"} 被 upsert 判「空覆盖无意义」拒收，G7 旋钮从 API
// 根本写不进去。IsZero 字段清单与 Settings 逐一对应，加字段必须同步。
func TestIsZeroCoversEffort(t *testing.T) {
	if (&Settings{Effort: effortStrp("strict")}).IsZero() {
		t.Fatal("仅设置 effort 不应判零覆盖（曾漏网致 G7 旋钮不可写）")
	}
	for _, s := range []*Settings{
		nil,
		{},
		{Effort: effortStrp("")}, // 指针在场（值空）——Parse 会拦非法词表，这里只钉 IsZero 语义
	} {
		// 注意：{Effort: &""} 指针非 nil，IsZero 应判非零（未设置语义只看指针）。
		if s != nil && s.Effort != nil {
			continue
		}
		if !s.IsZero() {
			t.Fatalf("%+v 应判零覆盖", s)
		}
	}
}
