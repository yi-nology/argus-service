// runner_lease_lost_noise_test.go —— #375 回归：运行中被接管（失租）后败方副本
// 退场噪声收敛。
//
//   - 失租取消 cause 标为 ErrExecLeaseLost（不再统一落 kernel ErrSteered
//     「会话被用户新输入接管」误导排查）；
//   - 失租后进度标记回帖、决策简报直接跳过（不白做、不刷 start_marker_failed /
//     decision_brief_degraded 误导文案）；
//   - 进度标记失败日志改名 progress_marker_* 并统一带 cause 字段；
//   - 最后一次 checkpoint（阶段进度）在取消后仍以独立 ctx 落盘，败方副本 0 条
//     ERROR 日志（含 gormx SQL error）。
package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/oekit/logx"
	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"

	"github.com/yi-nology/argus/internal/argusctx"
	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/reportmode"
	"github.com/yi-nology/argus/internal/storage"
)

// captureRunnerLogger 把全局 logx 默认后端与 Runner.Log 指向同一 JSON 捕获器：
// gormx 存储日志（logx.Delegating 解析全局默认）与 runner 自身日志同面可断言。
func captureRunnerLogger(t *testing.T) (logx.Logger, *bytes.Buffer) {
	t.Helper()
	prev := logx.Default()
	var buf bytes.Buffer
	handler := slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})
	logger := logx.NewSlogLogger("runner-375-test", logx.WithHandler(handler))
	logx.SetDefault(logger)
	t.Cleanup(func() { logx.SetDefault(prev) })
	return logger, &buf
}

// jsonLogs 解析捕获的 JSON 行日志。
func jsonLogs(t *testing.T, raw string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(raw), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("日志行非 JSON: %v line=%q", err, line)
		}
		out = append(out, m)
	}
	return out
}

// markerWriteProvider 走真实 NoteManager/DiffManager 路径的注释写入桩：
// ListNotes 空列表 → CreateNote 记一次写并可按需失败。
type markerWriteProvider struct {
	provider.Provider
	writes    atomic.Int32
	createErr error
}

func (p *markerWriteProvider) ListNotes(context.Context, string, string, string) ([]*model.IssueComment, error) {
	return nil, nil
}

func (p *markerWriteProvider) CreateNote(context.Context, string, string, string, string) (string, error) {
	p.writes.Add(1)
	if p.createErr != nil {
		return "", p.createErr
	}
	return "1", nil
}

func (p *markerWriteProvider) UpdateNote(context.Context, string, string, string, string, string) (*model.IssueComment, error) {
	p.writes.Add(1)
	if p.createErr != nil {
		return nil, p.createErr
	}
	return &model.IssueComment{ID: 1}, nil
}

func markerTestTask(id string) *storage.Task {
	return &storage.Task{
		ID: id, Kind: domain.TaskKindCodeReview, Platform: "gitea",
		Owner: "o", Repo: "r", Number: "1",
	}
}

// TestProgressMarkerSkippedAfterLeaseLostAbort 失租触发协作中止（ctx cause =
// ErrExecLeaseLost）后，阶段进度回帖直接跳过：不调用平台写、不产生
// start_marker_failed / progress_marker_failed，并记录带 cause 的跳过日志。
func TestProgressMarkerSkippedAfterLeaseLostAbort(t *testing.T) {
	logger, buf := captureRunnerLogger(t)
	mp := &markerWriteProvider{}
	sdk := argusctx.NewSDKCtxStubbed(logger, nil)
	sdk.RegisterProvider("gitea", mp)
	r := &Runner{SDK: sdk, Log: logger}

	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(ErrExecLeaseLost)

	r.setStartMarker(ctx, markerTestTask("t-375-skip"), startMarkerProgressBody("t-375-skip", plugin.LayerR2))

	if got := mp.writes.Load(); got != 0 {
		t.Fatalf("失租取消后进度标记应跳过平台写，实际写调用=%d", got)
	}
	out := buf.String()
	if strings.Contains(out, "start_marker_failed") || strings.Contains(out, "progress_marker_failed") {
		t.Fatalf("失租取消后不得再报进度标记失败: %s", out)
	}
	if !strings.Contains(out, "argus.runner.progress_marker_skipped") || !strings.Contains(out, `"cause":"exec_lease_lost"`) {
		t.Fatalf("应记录带 cause=exec_lease_lost 的 progress_marker_skipped，实得: %s", out)
	}
}

// TestProgressMarkerFailureLogNameAndCause 进度标记写入真实失败（非取消）：
// 日志名 progress_marker_failed（不再叫 start_marker_*）并带 cause 字段。
func TestProgressMarkerFailureLogNameAndCause(t *testing.T) {
	logger, buf := captureRunnerLogger(t)
	mp := &markerWriteProvider{createErr: errors.New("gitea CreateNote: 502 bad gateway")}
	sdk := argusctx.NewSDKCtxStubbed(logger, nil)
	sdk.RegisterProvider("gitea", mp)
	r := &Runner{SDK: sdk, Log: logger}

	r.setStartMarker(context.Background(), markerTestTask("t-375-fail"), startMarkerProgressBody("t-375-fail", plugin.LayerR2))

	out := buf.String()
	if strings.Contains(out, "start_marker_failed") || strings.Contains(out, "start_marker_update_failed") {
		t.Fatalf("进度标记失败日志仍用名不副实的 start_marker_*: %s", out)
	}
	if !strings.Contains(out, "argus.runner.progress_marker_failed") || !strings.Contains(out, `"cause":"write_failed"`) {
		t.Fatalf("应为带 cause=write_failed 的 progress_marker_failed，实得: %s", out)
	}
}

// TestDecisionBriefSkippedAfterLeaseLostAbort 失租取消后的收尾不再生成决策简报
// （LLM 白做且只会以 decision_brief_degraded 噪声收场）。
func TestDecisionBriefSkippedAfterLeaseLostAbort(t *testing.T) {
	logger, buf := captureRunnerLogger(t)
	r := &Runner{
		Log: logger,
		Cfg: &config.Config{ReportMode: reportmode.Simple},
	}
	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(ErrExecLeaseLost)

	got := r.buildDecisionReport(ctx, storageTaskStub(), prContextStub(), workflowOutStub(),
		taskKnobs{reportMode: reportmode.Simple})
	if got != "" {
		t.Fatalf("失租取消后不应生成决策简报，实得 %q", got)
	}
	if strings.Contains(buf.String(), "decision_brief_degraded") {
		t.Fatalf("失租取消后不得报 decision_brief_degraded: %s", buf.String())
	}
}

// TestTakeoverLoserZeroErrorAndLastCheckpointPersisted 模拟运行中被主动接管后
// 败方副本退场：断言败方副本 0 条 ERROR、最后一次 checkpoint 已落盘。
func TestTakeoverLoserZeroErrorAndLastCheckpointPersisted(t *testing.T) {
	logger, buf := captureRunnerLogger(t)
	dbPath := filepath.Join(t.TempDir(), "takeover-375.db")
	st, err := storage.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	oldTask := claimedForHandoff(t, st) // runner-a / epoch 1
	r := &Runner{Store: st, Log: logger}

	// 旧执行体执行 ctx：与 execute 同款（可取消 + 协作中止 trigger）。
	oldCtx, cancelSteer := context.WithCancelCause(context.Background())
	defer cancelSteer(nil)
	oldCtx = withSteerFire(oldCtx, cancelSteer)

	// 运行中主动接管：任务回 pending、epoch 前进、旧租约作废。
	if _, err := st.TaskHandoff(context.Background(), oldTask.ID, "", "ops"); err != nil {
		t.Fatalf("TaskHandoff: %v", err)
	}
	// 围栏点发现失租：返回 ErrExecLeaseLost 并 fireSteer，取消 cause 标为 exec_lease_lost。
	if err := r.checkCancelled(oldCtx, oldTask); !errors.Is(err, ErrExecLeaseLost) {
		t.Fatalf("接管后 checkCancelled = %v, want ErrExecLeaseLost", err)
	}
	if cause := context.Cause(oldCtx); !errors.Is(cause, ErrExecLeaseLost) {
		t.Fatalf("失租取消 cause = %v, want ErrExecLeaseLost", cause)
	}
	if strings.Contains(context.Cause(oldCtx).Error(), "会话被用户新输入接管") {
		t.Fatalf("失租取消错误串不应带 kernel ErrSteered 文案: %v", context.Cause(oldCtx))
	}
	// 失租后继续走到其它检查点：仍返回 ErrExecLeaseLost，不刷 cancel_check_failed。
	if err := r.checkCancelled(oldCtx, oldTask); !errors.Is(err, ErrExecLeaseLost) {
		t.Fatalf("失租后再次 checkCancelled = %v, want ErrExecLeaseLost", err)
	}

	// 失租后阶段进度回帖跳过（不产生平台写失败噪声）。
	mp := &markerWriteProvider{}
	sdk := argusctx.NewSDKCtxStubbed(logger, nil)
	sdk.RegisterProvider("gitea", mp)
	r.SDK = sdk
	r.setStartMarker(oldCtx, oldTask, startMarkerProgressBody(oldTask.ID, plugin.LayerR4))
	if got := mp.writes.Load(); got != 0 {
		t.Fatalf("失租后不应再写进度标记，实际写调用=%d", got)
	}

	// 最后一次 checkpoint（阶段进度）在取消后仍落盘——供接管方复用。
	checkpointSink(r, oldCtx, oldTask)(map[string]string{plugin.ArtifactStageProgress: plugin.LayerR4})
	got, err := st.GetTask(context.Background(), oldTask.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stages := storage.DecodeJSONMap(got.StageArtifacts); stages[plugin.ArtifactStageProgress] != plugin.LayerR4 {
		t.Fatalf("失租后最后一次 checkpoint 未落盘: stage_artifacts=%q", got.StageArtifacts)
	}

	// 败方副本退场窗口：0 条 ERROR（gormx SQL error 与 runner ERROR 均算）。
	for _, entry := range jsonLogs(t, buf.String()) {
		if entry["level"] == "ERROR" {
			t.Fatalf("败方退场窗口不应产生 ERROR 日志: %s", buf.String())
		}
	}
	out := buf.String()
	for _, forbidden := range []string{
		"cancel_check_failed", "checkpoint_save_failed",
		"start_marker_failed", "progress_marker_failed", "decision_brief_degraded",
	} {
		if strings.Contains(out, forbidden) {
			t.Fatalf("败方退场不应产生 %s: %s", forbidden, out)
		}
	}
	if !strings.Contains(out, "argus.runner.progress_marker_skipped") || !strings.Contains(out, `"cause":"exec_lease_lost"`) {
		t.Fatalf("应记录带 cause=exec_lease_lost 的 progress_marker_skipped，实得: %s", out)
	}
}
