// service_impl_system_info.go —— 系统信息读面（v9.11.0）：前后端版本口径 +
// 运行时占用（工作副本/数据目录）+ 依赖健康。给控制台「系统信息」页与运维
// 排障用；只读、无副作用、不回显凭据。
//
// 格式化纪律：字节走 dustin/go-humanize（间接依赖升直接），时长走
// time.Duration.String()（与 oekit versionh /version 同口径），不再手写
// KMGTPE 查表与 h/m/s 拼接。
package service

import (
	"context"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/dustin/go-humanize"
	oekitversion "github.com/oekit/core/version"

	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/storage"
)

// dirUsage 递归统计目录占用（字节）；失败返回 0 与错误串（如实标注，不吞）。
// WalkDir 单项失败跳过——排障近似值比全有/全无有用。
func dirUsage(root string) (bytes, files int64, note string) {
	if root == "" {
		return 0, 0, "unconfigured"
	}
	info, err := os.Stat(root)
	if err != nil {
		return 0, 0, "unreadable: " + err.Error()
	}
	if !info.IsDir() {
		return info.Size(), 1, ""
	}
	// 条目上限：read 档可反复打本读面，无界 WalkDir 是 CPU/IO DoS 面
	//（workRoot=/data/work 时父目录是整个 /data PVC）。
	const maxEntries = 50_000
	deadline := time.Now().Add(2 * time.Second)
	truncated := false
	walkErr := filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if files >= maxEntries || time.Now().After(deadline) {
			truncated = true
			return fs.SkipAll
		}
		if fi, ierr := d.Info(); ierr == nil {
			bytes += fi.Size()
			files++
		}
		return nil
	})
	if walkErr != nil {
		note = walkErr.Error()
	} else if truncated {
		note = "truncated"
	}
	return bytes, files, note
}

// SystemInfo 控制台系统信息投影（动态 JSON，不走 IDL——运维读面与 /version 同族）。
//
// 方法体已下沉到包级实现 systemInfo：Service 是门面，god object 判据按**实质
// 方法数**计（转发壳不计）——运维读面的实现复杂度不该记在门面的账上。这里只留
// 一行转发壳，改实现的波及面止于本包。
func (s *Service) SystemInfo(ctx context.Context) (map[string]any, int) {
	return systemInfo(ctx, s.Store, s.Cfg)
}

// systemInfo 系统信息读面的实现体（Service.SystemInfo 的转发目标）。
func systemInfo(ctx context.Context, store *storage.Store, cfg *config.Config) (map[string]any, int) {
	dbStatus := "ok"
	if err := store.Ping(ctx); err != nil {
		dbStatus = "fail"
	}
	// LLM 可达性不在本读面探测（避免系统信息页每次点击打上游）；
	// 配置存在性如实标注，深度探活走 /health/deps。
	llmStatus := "disabled"
	if cfg != nil && cfg.LLM.BaseURL != "" {
		llmStatus = "configured"
	}

	workRoot := ""
	if cfg != nil {
		workRoot = cfg.WorkRoot
	}
	workBytes, workFiles, workNote := dirUsage(workRoot)

	// 数据面：工作根的父目录（PVC 挂载点常见形态 /data）；未配置则跳过。
	dataRoot := ""
	if workRoot != "" {
		dataRoot = filepath.Dir(workRoot)
	}
	dataBytes, dataFiles, dataNote := dirUsage(dataRoot)

	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)

	started := oekitversion.StartTime
	// 时长格式与 GET /version 的 versionh.Handler 同源（Duration.String()）。
	uptime := time.Since(started).Truncate(time.Second).String()

	return map[string]any{
		"version":      oekitversion.Version,
		"build_commit": oekitversion.BuildCommit,
		"build_branch": oekitversion.BuildBranch,
		"build_time":   oekitversion.BuildTime,
		"start_time":   started.UTC().Format(time.RFC3339),
		"uptime":       uptime,
		"frontend": map[string]any{
			// 前端版本由控制台构建时自报（bundle hash + package version）。
			"note": "前端版本由控制台自报（bundle hash + package version）",
		},
		"usage": map[string]any{
			"work_root":   workRoot,
			"work_bytes":  workBytes,
			"work_files":  workFiles,
			"work_human":  humanize.IBytes(uint64(max(workBytes, 0))),
			"work_note":   workNote,
			"data_root":   dataRoot,
			"data_bytes":  dataBytes,
			"data_files":  dataFiles,
			"data_human":  humanize.IBytes(uint64(max(dataBytes, 0))),
			"data_note":   dataNote,
			"heap_in_use": int64(ms.HeapInuse),
			"heap_human":  humanize.IBytes(ms.HeapInuse),
			"sys_memory":  int64(ms.Sys),
			"sys_human":   humanize.IBytes(ms.Sys),
			"gc_num":      ms.NumGC,
			"goroutines":  runtime.NumGoroutine(),
		},
		"runtime": map[string]any{
			"go_version": runtime.Version(),
			"os":         runtime.GOOS,
			"arch":       runtime.GOARCH,
			"num_cpu":    runtime.NumCPU(),
		},
		"deps": map[string]any{
			"db":  dbStatus,
			"llm": llmStatus,
		},
	}, http.StatusOK
}
