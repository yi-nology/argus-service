package argusctx

import (
	"context"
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
}
