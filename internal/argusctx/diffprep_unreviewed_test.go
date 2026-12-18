package argusctx

import (
	"context"
	"strings"
	"testing"

	"github.com/yi-nology/go-git-platform/model"
)

// #221 超预算被排除的文件进 Unreviewed 清单，并保留 Omitted diff 原文供补审。
func TestPrepareRecordsUnreviewedAndOmitted(t *testing.T) {
	md := &model.MergeDiff{Files: []*model.ChangedFile{
		diffFile("first.go", "line1\nline2\nline3\n", 1),
		diffFile("second.go", "second diff text", 1),
	}}
	dc := Prepare(context.Background(), md, 20)
	if !dc.Truncated {
		t.Fatal("应标记 Truncated")
	}
	if len(dc.Unreviewed) != 1 || dc.Unreviewed[0] != "second.go" {
		t.Fatalf("Unreviewed = %v, want [second.go]", dc.Unreviewed)
	}
	if len(dc.Omitted) != 1 || dc.Omitted[0].Path != "second.go" || dc.Omitted[0].Text == "" {
		t.Fatalf("Omitted = %+v, want second.go 带原文", dc.Omitted)
	}
	if !dc.PartialTruncated {
		t.Fatal("首个文件被总量预算腰斩应标记 PartialTruncated")
	}
}

// #239 纯整文件预算跳过（无文件内容腰斩）不应置 PartialTruncated——分片补审可
// 完整覆盖此类截断。
func TestPrepareWholeFileOmissionNotPartial(t *testing.T) {
	first := diffFile("a.go", "abc", 1)
	limit := headerLen(entryOf(first)) + len([]rune("abc"))
	md := &model.MergeDiff{Files: []*model.ChangedFile{
		first,
		diffFile("b.go", "zzz", 1),
	}}
	dc := Prepare(context.Background(), md, limit)
	if !dc.Truncated {
		t.Fatal("应标记 Truncated")
	}
	if dc.PartialTruncated {
		t.Fatalf("纯整文件跳过不应置 PartialTruncated: %+v", dc)
	}
	if len(dc.Unreviewed) != 1 || dc.Unreviewed[0] != "b.go" {
		t.Fatalf("Unreviewed = %v, want [b.go]", dc.Unreviewed)
	}
	if !strings.Contains(dc.Text, "abc") {
		t.Fatalf("首文件应完整保留: %q", dc.Text)
	}
}
