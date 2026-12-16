package adapter_cli

// cli_ocr_coverage_test.go —— 补齐 #200 引入路径的覆盖率缺口（OCR 背景降级、
// 上下文文件告警面、纯符号行识别），避免 covergate 棘轮回归。

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/plugin"
)

func TestOCRCoverageHelpers(t *testing.T) {
	if !isPunctOnly("},") || isPunctOnly("abc") {
		t.Fatal("isPunctOnly 判定错误")
	}
	if got := lastMeaningfulLine("{\"a\":1}\n},"); got != "{\"a\":1}" {
		t.Fatalf("纯符号行应跳过: %q", got)
	}

	task := injectTask()
	if args, cleanup := ocrEngineParamArgs([]string{"ocr"}, task); args != nil {
		t.Fatalf("空 engine_params 不应注入: %v", args)
	} else {
		cleanup()
	}
}

func TestPrepareOCRContextFileWarnPaths(t *testing.T) {
	job := injectTask()
	job.Artifacts[plugin.ArtifactExistingDiscussions] = "已有讨论"
	dir := t.TempDir()

	// 同名文件已存在：带 logger 走 warn 分支，不覆盖。
	path := filepath.Join(dir, ocrContextFileName)
	if err := os.WriteFile(path, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	prepareOCRContextFile(dir, job, logx.Nop())()

	// dir 指向普通文件：WriteFile 失败，带 logger 走失败告警分支，返回 no-op。
	notDir := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(notDir, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	prepareOCRContextFile(notDir, job, logx.Nop())()

	// nil logger + 空目录：安全返回 no-op。
	prepareOCRContextFile("", job, nil)()
}
