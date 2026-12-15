package ocrshim

// background_test.go —— B1 指令接缝（shim 侧）：payload.background 非空 →
// --background-file（内容含围栏文体）；空回退 --background <title>。端到端走
// adapter_remote 真客户端（组合在适配器侧，shim 只落文件）。

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/yi-nology/argus/internal/plugin"
)

func TestHandlerBackgroundFile(t *testing.T) {
	bin := t.TempDir()
	argvProbe, _ := fakeOCR(t, bin)
	_ = fakeGitOnPath(t)
	workDir := t.TempDir()

	client := shimClient(t, Config{OcrBin: bin + "/ocr", Timeout: 5 * time.Second}, workDir)
	task := plugin.Task{
		PR: plugin.PRContext{Platform: "gitea", Owner: "o", Repo: "r", Number: "1",
			Title: "修复登录超时", BaseBranch: "main", HeadSHA: "abc"},
	}
	task.Artifacts = map[string]string{
		plugin.ArtifactBotInstructions:  "只查认证路径的越权",
		plugin.ArtifactReviewGuidelines: "禁报纯风格",
	}
	if _, err := client.Invoke(context.Background(), task); err != nil {
		t.Fatalf("Invoke: %v", err)
	}
	argv, err := os.ReadFile(argvProbe)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(argv), "只查认证路径的越权") {
		t.Fatalf("专岗指令应内联进 --background: %s", argv)
	}
	// 无专岗内容：回退 --background <title>。
	task2 := plugin.Task{PR: plugin.PRContext{Platform: "gitea", Owner: "o", Repo: "r",
		Number: "1", Title: "纯标题", BaseBranch: "main", HeadSHA: "abc"}}
	task2.Artifacts = map[string]string{}
	if _, err := client.Invoke(context.Background(), task2); err != nil {
		t.Fatalf("Invoke2: %v", err)
	}
	argv2, _ := os.ReadFile(argvProbe)
	lines := strings.Split(strings.TrimSpace(string(argv2)), "\n")
	last := lines[len(lines)-1]
	if !strings.Contains(last, "--background 纯标题") {
		t.Fatalf("缺省应回退 --background <title>: %s", last)
	}
}

// B1 内联注入口径：专岗内容走 --background 文档（不再写临时文件），超长内容
// 在组装侧钳 8000 字符（上游占位符上限）。
func TestHandlerBackgroundInlineTruncates(t *testing.T) {
	bin := t.TempDir()
	argvProbe, _ := fakeOCR(t, bin)
	_ = fakeGitOnPath(t)
	workDir := t.TempDir()
	client := shimClient(t, Config{OcrBin: bin + "/ocr", Timeout: 5 * time.Second}, workDir)
	task := plugin.Task{PR: plugin.PRContext{Platform: "gitea", Owner: "o", Repo: "r",
		Number: "1", Title: "t", BaseBranch: "main", HeadSHA: "abc"}}
	task.Artifacts = map[string]string{plugin.ArtifactBotInstructions: strings.Repeat("字", 20000)}
	if _, err := client.Invoke(context.Background(), task); err != nil {
		t.Fatalf("Invoke: %v", err)
	}
	argv, _ := os.ReadFile(argvProbe)
	if strings.Contains(string(argv), "字字字") && !strings.Contains(string(argv), "已截断") {
		t.Fatalf("超长内容应带截断注记: %.200s", argv)
	}
}
