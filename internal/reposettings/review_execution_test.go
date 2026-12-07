package reposettings

import (
	"strings"
	"testing"
)

func TestParseReviewExecution(t *testing.T) {
	for _, v := range ReviewExecutionVocab {
		raw := `{"review_execution":"` + v + `","review_harness":"codex"}`
		s, err := Parse([]byte(raw))
		if err != nil {
			t.Fatalf("%q 应合法：%v", v, err)
		}
		if s.ReviewExecutionOf() != v || s.ReviewHarness == nil || *s.ReviewHarness != "codex" {
			t.Fatalf("解析失真：%+v", s)
		}
	}
}

func TestParseReviewExecutionRejects(t *testing.T) {
	cases := map[string]string{
		"未知模式":        `{"review_execution":"auto"}`,
		"模式带空白":       `{"review_execution":" native"}`,
		"harness 空串":  `{"review_harness":""}`,
		"harness 带空白": `{"review_harness":"co dex"}`,
		"harness 超长":  `{"review_harness":"` + strings.Repeat("x", 65) + `"}`,
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := Parse([]byte(raw)); err == nil {
				t.Fatal("非法配置被放行")
			}
		})
	}
}

func TestReviewExecutionOfDefault(t *testing.T) {
	var nilSettings *Settings
	if got := nilSettings.ReviewExecutionOf(); got != ReviewExecutionDefault {
		t.Fatalf("nil 应回落 native，得到 %q", got)
	}
	if got := (&Settings{}).ReviewExecutionOf(); got != ReviewExecutionDefault {
		t.Fatalf("未设置应回落 native，得到 %q", got)
	}
	bogus := "auto"
	if got := (&Settings{ReviewExecution: &bogus}).ReviewExecutionOf(); got != ReviewExecutionDefault {
		t.Fatalf("非法值应回落 native，得到 %q", got)
	}
}

func TestIsZeroCoversReviewExecution(t *testing.T) {
	v := "delegated"
	if (&Settings{ReviewExecution: &v}).IsZero() {
		t.Fatal("ReviewExecution 设置后 IsZero 必须为 false")
	}
	h := "codex"
	if (&Settings{ReviewHarness: &h}).IsZero() {
		t.Fatal("ReviewHarness 设置后 IsZero 必须为 false")
	}
}
