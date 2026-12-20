package ocrshim

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"

	"github.com/yi-nology/argus/internal/domain"
)

// writeHistory：OCR 原始 stdout（合法 JSON 原样嵌入）+ 归一化 findings 落盘，
// 文件名带 PR 且不含路径分隔符。
func TestWriteHistory(t *testing.T) {
	hdir := t.TempDir()
	p := shimPayload{Platform: "gitea", Owner: "o", Repo: "r", Number: "7",
		HeadSHA: "abc", BaseBranch: "main"}
	raw := `{"comments":[{"path":"a.go","content":"竞态","start_line":7,"severity":"critical"}]}`
	findings := []domain.Finding{{File: "a.go", Line: 7, Severity: "high", Comment: "竞态"}}

	writeHistory(hdir, p, raw, findings)

	es, err := os.ReadDir(hdir)
	if err != nil || len(es) != 1 {
		t.Fatalf("应恰好 1 个留档文件: %v %v", es, err)
	}
	if !strings.HasSuffix(es[0].Name(), "-o-r-PR7.json") {
		t.Fatalf("文件名应带 PR 标识: %s", es[0].Name())
	}
	b, err := os.ReadFile(filepath.Join(hdir, es[0].Name()))
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		PR       string           `json:"pr"`
		OcrRaw   json.RawMessage  `json:"ocr_raw"`
		Findings []domain.Finding `json:"findings"`
	}
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatalf("留档应为合法 JSON: %v\n%s", err, b)
	}
	if got.PR != "gitea/o/r#7@abc" || len(got.Findings) != 1 || got.Findings[0].Severity != "high" {
		t.Fatalf("留档内容不符: pr=%q findings=%+v", got.PR, got.Findings)
	}
	var rawBack map[string]any
	if err := json.Unmarshal(got.OcrRaw, &rawBack); err != nil {
		t.Fatalf("ocr_raw 应为原样嵌入的 JSON 对象: %v", err)
	}
	if _, ok := rawBack["comments"]; !ok {
		t.Fatalf("ocr_raw 应保留原始结构: %s", got.OcrRaw)
	}
}

// 非 JSON stdout：降级为字符串字段，仍留档。
func TestWriteHistoryNonJSONRaw(t *testing.T) {
	hdir := t.TempDir()
	writeHistory(hdir, shimPayload{Platform: "gitea", Owner: "o", Repo: "r", Number: "7"},
		"不是 JSON 的输出", nil)
	es, _ := os.ReadDir(hdir)
	if len(es) != 1 {
		t.Fatalf("非 JSON 原文也应留档: %v", es)
	}
	b, _ := os.ReadFile(filepath.Join(hdir, es[0].Name()))
	if !strings.Contains(string(b), "不是 JSON 的输出") {
		t.Fatalf("原文应降级为字符串保留:\n%s", b)
	}
}

func TestWriteHistoryBadDirNoPanic(t *testing.T) {
	file := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	writeHistory(file, shimPayload{Owner: "o", Repo: "r", Number: "1"}, "{}", nil)
}

func TestTailTruncation(t *testing.T) {
	if got := tail("short", 10); got != "short" {
		t.Fatalf("short=%q", got)
	}
	if got := tail("0123456789", 4); got != "…6789" {
		t.Fatalf("tail=%q", got)
	}
}

func TestHandleReviewValidationBranches(t *testing.T) {
	fn := handleReview(Config{OcrBin: "/bin/true"})
	ctx := context.Background()

	call := func(args map[string]any) *mcp.CallToolResult {
		req := mcp.CallToolRequest{}
		req.Params.Arguments = args
		res, err := fn(ctx, req)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		return res
	}
	if res := call(map[string]any{"payload": "{bad"}); !res.IsError {
		t.Fatal("非法 JSON payload 应返回 IsError")
	}
	if res := call(map[string]any{"payload": `{"base_branch":"main"}`}); !res.IsError {
		t.Fatal("缺 workcopy_dir 应返回 IsError")
	}
	if res := call(map[string]any{"payload": `{"workcopy_dir":"/tmp"}`}); !res.IsError {
		t.Fatal("缺 base_branch 应返回 IsError")
	}
	if res := call(map[string]any{"payload": `{"workcopy_dir":"/nonexistent-dir-xyz","base_branch":"main"}`}); !res.IsError {
		t.Fatal("不存在目录应返回 IsError")
	}
}

func TestRunOCRTruncatedOutputRejected(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "fake-ocr")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nprintf '%01000d' 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := runOCR(context.Background(), Config{OcrBin: bin, MaxStdout: 16}, dir,
		shimPayload{BaseBranch: "main", Title: "ctx"})
	if err == nil || !strings.Contains(err.Error(), "截断") {
		t.Fatalf("stdout 截断必须报错: %v", err)
	}
}
