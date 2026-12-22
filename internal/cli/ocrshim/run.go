// Command ocrshim 把 alibaba/open-code-review（OCR）CLI 包装成 MCP server
// （streamable HTTP），供 argus 以 remote/mcp 插件形态调用。
//
// 部署形态：argus 同主机 sidecar（共享工作副本目录卷）。argus 备好工作副本
// 后经 payload.workcopy_dir 下发目录，shim 在其中执行 OCR 并回 findings JSON；
// OCR 的 LLM 凭证只配在 shim 侧（环境白名单透传），不再进入 argus 进程。
//
// 用法：
//
//	argus ocrshim -listen :8090 -ocr-bin /opt/argus/bin/ocr \
//	  -ocr-env OPENAI_API_KEY,OPENAI_BASE_URL
package ocrshim

import (
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	oekitconfig "github.com/oekit/core/config"

	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/ocrshim"
)

// log 启动期留痕（#42：argus-no-printf-log-callback 统一 logx.Logger）——与
// internal/ocrshim 的包级 logger 同为 Delegating 懒解析（std 后端落 stderr，
// LOG_LEVEL 可调），不再 import stdlib log。
var log = logx.Delegating("ocrshim-cmd")

func Run(args []string) int {
	fs := flag.NewFlagSet("argus ocrshim", flag.ContinueOnError)
	// env 缺省读取收编 oekit/core/config 单源（v3.164.0；与 argus 主进程
	// config_env.go 同一读取面——envOr 手写助手退役）。
	envOr := oekitconfig.GetStringWithDefault
	listen := fs.String("listen", envOr("OCRSHIM_LISTEN", ":8090"), "MCP 监听地址")
	ocrBin := fs.String("ocr-bin", envOr("OCRSHIM_OCR_BIN", "/opt/argus/bin/ocr"),
		"OCR 可执行文件路径（版本 pin + checksum 由 scripts/install-ocr.sh 负责）")
	ocrEnv := fs.String("ocr-env", envOr("OCRSHIM_OCR_ENV", "OPENAI_API_KEY,OPENAI_BASE_URL"),
		"按名透传给 OCR 子进程的环境变量白名单（逗号分隔；其余一律不继承）")
	timeout := fs.Duration("timeout", 10*time.Minute, "单次 OCR 执行硬上限")
	unshallowTimeout := fs.Duration("unshallow-timeout", 5*time.Minute, "浅克隆补全历史（git fetch --unshallow）上限")
	maxStdout := fs.Int("max-stdout", 0, "OCR stdout 采集上限字节（0 = 缺省 8MB）")
	historyDir := fs.String("history-dir", envOr("OCRSHIM_HISTORY_DIR", ""),
		"OCR 原始输出留档目录（空 = 不留档；人工回溯用）")
	authToken := fs.String("auth-token", envOr("OCRSHIM_TOKEN", ""),
		"共享密钥（空 = 不鉴权；设置后 /mcp 要求 Authorization: Bearer <token>，与 argus 侧 auth_token_env 配对）")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	// sidecar 进程同样把全局默认 logger 切到带 FilterKey 脱敏的 structlog：
	// 包级 Delegating（ocrshim-cmd / internal/ocrshim）与依赖库日志统一结构化。
	logx.SetDefault(logx.WithFilter(logx.NewSlogLogger("argus-ocrshim"), logx.FilterKey(
		"token", "secret", "authorization", "api_key", "apikey", "password", "access_token")))

	cfg := ocrshim.Config{
		OcrBin:           *ocrBin,
		OcrEnv:           strings.Split(*ocrEnv, ","),
		Timeout:          *timeout,
		UnshallowTimeout: *unshallowTimeout,
		MaxStdout:        *maxStdout,
		HistoryDir:       *historyDir,
		AuthToken:        *authToken,
	}
	if _, err := os.Stat(cfg.OcrBin); err != nil {
		// 不挡启动：healthz 会持续上报 missing，部署编排可据此告警
		log.Warn("ocrshim.ocr_bin_missing", "path", cfg.OcrBin, "error", err.Error())
	}
	log.Info("ocrshim.listening", "addr", *listen,
		"ocr", cfg.OcrBin, "env", strings.Join(cfg.OcrEnv, ","),
		"auth", map[bool]string{true: "enabled", false: "disabled"}[cfg.AuthToken != ""])
	srv := &http.Server{
		Addr:    *listen,
		Handler: ocrshim.Handler(cfg),
		// 慢连接资源边界：只限头部读取与空闲连接——不设 Read/WriteTimeout，
		// MCP streamable 响应是长连接流（SSE），工具调用时长由请求 ctx 超时约束
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	if err := srv.ListenAndServe(); err != nil {
		fmt.Fprintln(os.Stderr, "ocrshim:", err)
		return 1
	}
	return 0
}
