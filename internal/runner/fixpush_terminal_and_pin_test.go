// fixpush_terminal_and_pin_test.go —— #306/#307 修复推送终态与工作副本定点还原回归。
package runner

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/storage"
)

// #306：confirm 终态映射——pushing 不是成功证据，不得冒报「推送成功」。
func TestConfirmOutcomePushingIsNotSuccess(t *testing.T) {
	cases := []struct {
		fixStatus  string
		wantStatus string
	}{
		{"pushed", "pushed"},
		{"pr_created", "pushed"},
		{"cr_existed", "pushed"},
		{"pushing", fixResultFailed},
		{"push_failed", fixResultFailed},
		{"push_skipped", fixResultFailed},
		{"skipped_stale", fixResultFailed},
		{"", fixResultFailed},
	}
	for _, c := range cases {
		got, msg := confirmOutcome(c.fixStatus)
		if got != c.wantStatus {
			t.Errorf("confirmOutcome(%q) = %q, want %q (msg=%q)", c.fixStatus, got, c.wantStatus, msg)
		}
	}
}

// #306：清场 reset/clean 失败必须落终态 push_failed（此前停在 pushing）。
func TestPushVerifiedFixesCleanFailureSetsTerminal(t *testing.T) {
	st := gateStore(t)
	r := gateRunner(st)
	dir := t.TempDir() // 非 git 仓库：reset --hard 必失败
	task := &storage.Task{ID: "t-clean-fail"}
	pr := gatePR("42", "feature/a")
	findings := []domain.Finding{{File: "a.go", Line: 1, Verified: true, SuggestedFix: "x"}}

	r.pushVerifiedFixes(context.Background(), task, pr, dir, findings, 1)

	if task.FixStatus != "push_failed" {
		t.Fatalf("清场失败应落终态 push_failed，实得 %q", task.FixStatus)
	}
}

// #306：HeadBranch 为空早退必须落 push_skipped（不是 pushing），且 Apply 写入被还原。
func TestPushVerifiedFixesHeadBranchEmptySetsSkipped(t *testing.T) {
	st := gateStore(t)
	r := gateRunner(st)
	dir := initPushRepo(t)
	task := &storage.Task{ID: "t-head-empty"}
	pr := gatePR("42", "") // HeadBranch 空
	findings := []domain.Finding{{File: "a.go", Line: 1, Verified: true, SuggestedFix: "line-one-fixed"}}

	r.pushVerifiedFixes(context.Background(), task, pr, dir, findings, 1)

	if task.FixStatus != "push_skipped" {
		t.Fatalf("HeadBranch 空应落 push_skipped，实得 %q", task.FixStatus)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "a.go"))
	if err != nil || string(raw) != "line-one\nline-two\n" {
		t.Fatalf("早退后工作副本应还原到 PR head: %q err=%v", raw, err)
	}
}

// #306：Apply 行号全部失配写入 0 文件早退必须落 push_skipped（不是 pushing）。
func TestPushVerifiedFixesNoFilesWrittenSetsSkipped(t *testing.T) {
	st := gateStore(t)
	r := gateRunner(st)
	dir := initPushRepo(t)
	task := &storage.Task{ID: "t-no-files"}
	pr := gatePR("42", "feature/a")
	// 行号越界：Apply 匹配不到任何行，写入 0 文件。
	findings := []domain.Finding{{File: "a.go", Line: 99, Verified: true, SuggestedFix: "line-one-fixed"}}

	r.pushVerifiedFixes(context.Background(), task, pr, dir, findings, 1)

	if task.FixStatus != "push_skipped" {
		t.Fatalf("写入 0 文件应落 push_skipped，实得 %q", task.FixStatus)
	}
}

// #307：push 成功后工作副本必须 pin 回 PR head（同 key 复用不得残留修复提交）。
func TestPushVerifiedFixesPinsWorkcopyBackToPRHead(t *testing.T) {
	st := gateStore(t)
	work, bare := initPushRepoWithRemote(t)
	headSHA := bareRef(t, work, "HEAD")
	r := combinedRunner(st, "true") // direct 形态
	pr := gatePR("42", "feature/a")
	pr.HeadSHA = headSHA
	task := &storage.Task{ID: "t-pin-ok"}

	r.pushVerifiedFixes(context.Background(), task, pr, work, combinedFindings(), 2)

	if task.FixStatus != "pushed" {
		t.Fatalf("应推送成功 pushed，实得 %q", task.FixStatus)
	}
	if after := bareRef(t, bare, "feature/a"); after == headSHA {
		t.Fatal("远端 feature/a 应已前进")
	}
	if got := bareRef(t, work, "HEAD"); got != headSHA {
		t.Fatalf("工作副本 HEAD 应 pin 回 PR head: got %s want %s", got, headSHA)
	}
	if out, _ := exec.Command("git", "-C", work, "status", "--porcelain").Output(); strings.TrimSpace(string(out)) != "" {
		t.Fatalf("工作副本应干净: %q", out)
	}
	raw, err := os.ReadFile(filepath.Join(work, "a.go"))
	if err != nil || !strings.HasPrefix(string(raw), "line-one") || strings.Contains(string(raw), "fixed-one") {
		t.Fatalf("工作副本文件应还原为 PR head 内容: %q err=%v", raw, err)
	}
}

// #307：runFixGitPush 失败清场必须 reset 到 PR head（裸 reset --hard 会停在 fix 提交上）。
func TestRunFixGitPushFailurePinsWorkcopyBackToHead(t *testing.T) {
	dir := initPushRepo(t)
	headSHA := bareRef(t, dir, "HEAD")
	if err := os.WriteFile(filepath.Join(dir, "a.go"), []byte("line-one\nfixed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := &Runner{Log: logx.Nop()}
	task := &storage.Task{ID: "t-gitpush-fail"}
	steps := []gitStep{
		{step: "add", argv: []string{"-C", dir, "add", "--", "a.go"}},
		{step: "commit", argv: []string{"-C", dir, "-c", "user.name=argus-bot",
			"-c", "user.email=argus@bot.local", "commit", "-m", "fix"}},
		{step: "push", argv: []string{"-C", dir, "push", "origin", "HEAD:refs/heads/feature/a"}},
	}

	err := runFixGitPush(r, context.Background(), task, dir, steps, "direct", headSHA)
	if err == nil || !strings.Contains(err.Error(), "push_failed") {
		t.Fatalf("push 失败应报 push_failed，实得 %v", err)
	}
	if task.FixStatus != "push_failed" {
		t.Fatalf("FixStatus 应 push_failed，实得 %q", task.FixStatus)
	}
	if got := bareRef(t, dir, "HEAD"); got != headSHA {
		t.Fatalf("失败清场后 HEAD 应回 PR head: got %s want %s", got, headSHA)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "a.go"))
	if err != nil || string(raw) != "line-one\nline-two\n" {
		t.Fatalf("失败清场后工作树应还原: %q err=%v", raw, err)
	}
}
