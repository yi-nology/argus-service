package plugin

import (
	"strings"
	"testing"
)

func TestBuildReviewScopeFromDiff(t *testing.T) {
	task := Task{
		PR: PRContext{HeadSHA: "deadbeef"},
		Diff: &DiffContext{Files: []DiffFile{
			{Path: "a.go"},
			{Path: "b.go", IsNew: true},
			{Path: "c.bin", IsBinary: true},
			{Path: "d.go", IsDeleted: true},
			{Path: "e.go", IsRenamed: true},
		}},
		Requirement: &RequirementSpec{ACs: []AcceptanceCriterion{{ID: "AC-1"}, {ID: "AC-2"}}},
	}
	scope := BuildReviewScope(task)
	if scope.HeadSHA != "deadbeef" {
		t.Fatalf("HeadSHA 丢失：%+v", scope)
	}
	if got := scope.RequiredPaths(); len(got) != 4 {
		t.Fatalf("二进制文件应排除、其余全保留：%v", got)
	}
	if len(scope.Excluded) != 1 || scope.Excluded[0].Path != "c.bin" || !scope.Excluded[0].Binary {
		t.Fatalf("二进制排除留痕失真：%+v", scope.Excluded)
	}
	wantStatus := map[string]string{"a.go": "modified", "b.go": "added", "d.go": "deleted", "e.go": "renamed"}
	for _, f := range scope.Required {
		if f.Status != wantStatus[f.Path] {
			t.Fatalf("%s 状态失真：%+v", f.Path, f)
		}
	}
	if len(scope.RequiredACs) != 2 || scope.RequiredACs[1] != "AC-2" {
		t.Fatalf("RequiredACs 失真：%+v", scope.RequiredACs)
	}
}

func TestParseReviewScope(t *testing.T) {
	if ParseReviewScope("") != nil || ParseReviewScope("{") != nil {
		t.Fatal("空/非法 JSON 应返回 nil")
	}
	scope := ParseReviewScope(`{"required":[{"path":"a.go"}],"required_acs":["AC-1"]}`)
	if scope == nil || len(scope.Required) != 1 || scope.RequiredACs[0] != "AC-1" {
		t.Fatalf("解析失真：%+v", scope)
	}
}

func TestVerifyCoverage(t *testing.T) {
	scope := &ReviewScope{Required: []FileRef{{Path: "a.go"}, {Path: "b.go"}}}

	ok := &Coverage{FilesTotal: 2, FilesReviewed: 1, FilesSkipped: []string{"b.go"}}
	if err := scope.VerifyCoverage(ok); err != nil {
		t.Fatalf("合法覆盖不应失败：%v", err)
	}
	full := &Coverage{FilesTotal: 2, FilesReviewed: 2}
	if err := scope.VerifyCoverage(full); err != nil {
		t.Fatalf("全覆盖不应失败：%v", err)
	}

	cases := []struct {
		name string
		c    *Coverage
		want string
	}{
		{"nil coverage", nil, "未报告覆盖范围"},
		{"分母缩小", &Coverage{FilesTotal: 1, FilesReviewed: 1}, "不一致"},
		{"截断", &Coverage{FilesTotal: 2, FilesReviewed: 2, Truncated: true}, "截断"},
		{"越界 skipped", &Coverage{FilesTotal: 2, FilesReviewed: 1, FilesSkipped: []string{"x.go"}}, "范围外"},
		{"重复 skipped", &Coverage{FilesTotal: 2, FilesReviewed: 0, FilesSkipped: []string{"a.go", "a.go"}}, "重复"},
		{"缺口未说明", &Coverage{FilesTotal: 2, FilesReviewed: 1}, "未说明"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := scope.VerifyCoverage(tc.c)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("期望错误含 %q，得到 %v", tc.want, err)
			}
		})
	}
}
