// writing_fixpush_gate_test.go —— 推送副作用闸的接线回归：
// 资源按目标分支隔离、并发同 Key 只施加一次、被占时落终态 push_skipped。
package runner

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/oagentkit/tools/workcopy"
	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/effect"
	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/storage"
	"github.com/yi-nology/argus/internal/tenant"
)

func gitExec(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=argus-test", "GIT_AUTHOR_EMAIL=argus@test.local",
		"GIT_COMMITTER_NAME=argus-test", "GIT_COMMITTER_EMAIL=argus@test.local")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v 失败: %v\n%s", args, err, out)
	}
}

// initPushRepo 建一个带一行已提交文件的临时仓库（推送闸只碰 git 元数据）。
func initPushRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	gitExec(t, dir, "init", "-q")
	if err := os.WriteFile(filepath.Join(dir, "a.go"), []byte("line-one\nline-two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitExec(t, dir, "add", "a.go")
	gitExec(t, dir, "commit", "-qm", "init")
	return dir
}

func gateStore(t *testing.T) *storage.Store {
	t.Helper()
	st, err := storage.Open(filepath.Join(t.TempDir(), "gate.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func gateRunner(st *storage.Store) *Runner {
	return &Runner{
		Cfg:         &config.Config{FixPush: true, FixPushMode: "direct"},
		Store:       st,
		Log:         logx.Nop(),
		PushEffects: effect.NewFromStore(st, effect.PushTTL, logx.Nop(), true),
	}
}

func gatePR(number, head string) *plugin.PRContext {
	return &plugin.PRContext{
		Platform: "github", Owner: "acme", Repo: "pay-gateway",
		Number: number, HeadBranch: head,
	}
}

// 资源按目标分支/PR 隔离：同仓不同 PR 的推送与开 PR 不再互相占用。
func TestPushEffectActionPerTargetResource(t *testing.T) {
	pr42, pr43 := gatePR("42", "feature/a"), gatePR("43", "feature/b")
	push42 := pushEffectAction("t1", "sha1", "branch", "argus/fix/42", pr42, tenant.Default)
	push43 := pushEffectAction("t2", "sha2", "branch", "argus/fix/43", pr43, tenant.Default)

	if want := "fix:push:t1:sha1:branch"; string(push42.Key) != want {
		t.Errorf("push key = %q, want %q", push42.Key, want)
	}
	// #83：资源串带租户前缀（default 租户显式形态，同坐标跨租户分闸）。
	if want := "default/branch:github:acme/pay-gateway:argus/fix/42"; push42.Resource != want {
		t.Errorf("push resource = %q, want %q", push42.Resource, want)
	}
	if push42.Resource == push43.Resource {
		t.Error("不同 PR 的修复推送不得共享资源")
	}
	if directA, directB := pushEffectAction("t1", "sha1", "direct", "feature/a", pr42, tenant.Default),
		pushEffectAction("t2", "sha2", "direct", "feature/b", pr43, tenant.Default); directA.Resource == directB.Resource {
		t.Error("不同目标分支的 direct 推送不得共享资源")
	}

	cr42 := crEffectAction("t1", "sha1", "argus/fix/42", pr42, tenant.Default)
	cr43 := crEffectAction("t2", "sha2", "argus/fix/43", pr43, tenant.Default)
	if want := "fix:cr:t1:sha1:branch"; string(cr42.Key) != want {
		t.Errorf("cr key = %q, want %q", cr42.Key, want)
	}
	if want := "default/pr:github:acme/pay-gateway#42"; cr42.Resource != want {
		t.Errorf("cr resource = %q, want %q", cr42.Resource, want)
	}
	if cr42.Resource == cr43.Resource {
		t.Error("不同 PR 的开 PR 动作不得共享资源")
	}
}

// 并发同 Key：runFixGitPush 只执行一次，另一个请求被重放/占用挡住。
func TestPushGateConcurrentSameKeyAppliesOnce(t *testing.T) {
	st := gateStore(t)
	r := gateRunner(st)
	dir := initPushRepo(t)
	task := &storage.Task{ID: "t-gate-once"}
	pr := gatePR("42", "feature/a")
	act := pushEffectAction(task.ID, "sha-once", "direct", pr.HeadBranch, pr, tenant.Default)
	gitSteps := []gitStep{
		{step: "add", argv: []string{"-C", dir, "add", "--", "a.go"}},
		{step: "commit", argv: []string{"-C", dir, "commit", "-qm", "fix"}},
	}

	var applies atomic.Int32
	var wg sync.WaitGroup
	start := make(chan struct{})
	errs := make(chan error, 2)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, _, err := r.pushEffectRunner().Do(context.Background(), act,
				func(ctx context.Context, _ effect.Lease) (effect.Result, error) {
					applies.Add(1)
					if err := runFixGitPush(r, ctx, task, dir, gitSteps, "direct", ""); err != nil {
						return effect.Result{}, err
					}
					return effect.Result{Payload: []byte("ok")}, nil
				})
			errs <- err
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil && !effect.RetryBlocked(err) {
			t.Fatalf("只允许可重试的占用错误: %v", err)
		}
	}
	if applies.Load() != 1 {
		t.Fatalf("同一 Key 并发只允许施加一次: %d", applies.Load())
	}
}

// 资源被占（不同 Key 持同一分支资源）：pushVerifiedFixes 不得留 pushing，
// 必须落终态 push_skipped，且不产生新提交。
func TestPushVerifiedFixesContendedSetsSkipped(t *testing.T) {
	st := gateStore(t)
	r := gateRunner(st)
	dir := initPushRepo(t)
	pr := gatePR("42", "feature/a")
	ctx := context.Background()

	holder := effect.Action{
		Key: "holder-key", Resource: pushEffectResource(pr, pr.HeadBranch, tenant.Default),
		Payload: []byte("holder"), RetrySafety: effect.RetrySafetyUnsafe,
	}
	if outcome, _, _, err := st.SideEffects().Acquire(ctx, holder, time.Minute); err != nil ||
		outcome != effect.OutcomeApplied {
		t.Fatalf("预置资源占用失败: outcome=%v err=%v", outcome, err)
	}

	task := &storage.Task{ID: "t-push-contended"}
	findings := []domain.Finding{
		{File: "a.go", Line: 1, Verified: true, SuggestedFix: "line-one-fixed"},
	}
	r.pushVerifiedFixes(ctx, task, pr, dir, findings, 1)

	if task.FixStatus != "push_skipped" {
		t.Fatalf("被副作用闸挡住应落 push_skipped，实得 %q", task.FixStatus)
	}
	out, err := exec.Command("git", "-C", dir, "rev-list", "--count", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != "1\n" {
		t.Fatalf("被挡住不得产生新提交: rev-list=%q", out)
	}
}

// confirm 两阶段回归（v8.8.5，43 实弹 jianmu#63 首次 confirm 抓获）：
// 操作员放行时任务早已 done（评审环结束），await_confirm 是 confirm 推送的
// 合法前提——stale 守卫不得误杀成 skipped_stale；且 confirm 与 branch 同形：
// 推修复分支 argus/fix/<number>，绝不直推 PR 源分支（验收 T4）。
func TestPushVerifiedFixesConfirmWhenTaskDone(t *testing.T) {
	st := gateStore(t)
	r := &Runner{
		Cfg:         &config.Config{FixPush: true, FixPushMode: "confirm"},
		Store:       st,
		Log:         logx.Nop(),
		PushEffects: effect.NewFromStore(st, effect.PushTTL, logx.Nop(), true),
	}
	dir := initPushRepo(t)
	bare := filepath.Join(t.TempDir(), "origin.git")
	if out, err := exec.Command("git", "init", "-q", "--bare", bare).CombinedOutput(); err != nil {
		t.Fatalf("git init --bare: %v %s", err, out)
	}
	gitExec(t, dir, "remote", "add", "origin", bare)
	// 生产工作副本是 detached HEAD（按 PR SHA checkout）——短目标名 push 在
	// 此形态被 git 拒（v8.8.5 43 实弹），测试必须同形才拦得住。
	gitExec(t, dir, "checkout", "-q", "--detach", "HEAD")

	ctx := context.Background()
	task := &storage.Task{
		ID: "t-confirm-done", Kind: "code_review",
		Platform: "github", Owner: "acme", Repo: "pay-gateway", Number: "42",
		Status: storage.StatusDone, FixStatus: "await_confirm",
		HeadSHA: "sha-confirm", CreatedAt: time.Now(),
	}
	if err := st.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	pr := gatePR("42", "feature/a")
	findings := []domain.Finding{
		{File: "a.go", Line: 1, Verified: true, SuggestedFix: "line-one-fixed"},
	}
	r.pushVerifiedFixes(ctx, task, pr, dir, findings, 1)

	if task.FixStatus == "skipped_stale" {
		t.Fatalf("confirm（done+await_confirm）被 stale 守卫误杀: %q", task.FixStatus)
	}
	// branch 形态：修复分支进了远端。
	rev, err := exec.Command("git", "--git-dir", bare, "rev-parse", "--verify",
		"refs/heads/argus/fix/42").Output()
	if err != nil {
		t.Fatalf("修复分支 argus/fix/42 应已推送: %v（fix_status=%q）", err, task.FixStatus)
	}
	if len(rev) == 0 {
		t.Fatal("修复分支 SHA 为空")
	}
	// 直推防线：PR 源分支不得被 confirm 触碰。
	if _, err := exec.Command("git", "--git-dir", bare, "rev-parse", "--verify",
		"refs/heads/feature/a").Output(); err == nil {
		t.Fatal("confirm 不得直推 PR 源分支 feature/a（应走修复分支+CR 形态）")
	}
}

// stale 守卫本体不回退：direct 异步尾部推送撞上 done（非 await_confirm）仍须
// 判定僵尸写落 skipped_stale——豁免只开给 confirm 的 await_confirm 前提。
func TestPushVerifiedFixesStaleGuardStillBlocksDoneTask(t *testing.T) {
	st := gateStore(t)
	r := gateRunner(st) // mode=direct
	dir := initPushRepo(t)
	ctx := context.Background()
	task := &storage.Task{
		ID: "t-zombie-done", Kind: "code_review",
		Platform: "github", Owner: "acme", Repo: "pay-gateway", Number: "42",
		Status: storage.StatusDone, CreatedAt: time.Now(),
	}
	if err := st.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	pr := gatePR("42", "feature/a")
	findings := []domain.Finding{
		{File: "a.go", Line: 1, Verified: true, SuggestedFix: "line-one-fixed"},
	}
	r.pushVerifiedFixes(ctx, task, pr, dir, findings, 1)
	if task.FixStatus != "skipped_stale" {
		t.Fatalf("direct 模式 done 任务应 skipped_stale，实得 %q", task.FixStatus)
	}
}

// TestEffectResourceEncodersParseBack 编码器↔解析器回环钉（#60 单源对账）：
// runner 侧编码出的 pr:/branch: 资源串必须能被 effect.ParseResourceRepo 还原
// 出仓库三元组——两处格式漂移（编码改形/解析改界定符）在此立即红。
func TestEffectResourceEncodersParseBack(t *testing.T) {
	pr := gatePR("42", "feature/a")
	pushRes := pushEffectResource(pr, "argus/fix/42", tenant.Default)
	p, o, r, ok := effect.ParseResourceRepo(pushRes)
	if !ok || p != pr.Platform || o != pr.Owner || r != pr.Repo {
		t.Fatalf("push 资源 %q 解析回环失败: (%q,%q,%q,%v)", pushRes, p, o, r, ok)
	}
	// push 裁决器（对账面）必须同样吃下编码器的租户前缀形态——43 实弹
	// unknown key type 的回环钉。
	if _, _, _, br, ok := effect.ParseBranchResource(pushRes); !ok || br != "argus/fix/42" {
		t.Fatalf("ParseBranchResource(%q) = branch=%q ok=%v, want argus/fix/42", pushRes, br, ok)
	}
	crRes := crEffectResource(pr, tenant.Default)
	p, o, r, ok = effect.ParseResourceRepo(crRes)
	if !ok || p != pr.Platform || o != pr.Owner || r != pr.Repo {
		t.Fatalf("cr 资源 %q 解析回环失败: (%q,%q,%q,%v)", crRes, p, o, r, ok)
	}
	// #83：非 default 租户前缀形态回环 + 租户段还原。
	taRes := crEffectResource(pr, "tenant-a")
	tid, p, o, r, ok := effect.ParseResourceTenant(taRes)
	if !ok || tid != "tenant-a" || p != pr.Platform || o != pr.Owner || r != pr.Repo {
		t.Fatalf("租户前缀 cr 资源 %q 解析回环失败: (%q,%q,%q,%q,%v)", taRes, tid, p, o, r, ok)
	}
	// legacy 无前缀串 = default 租户（存量 side_effect 行兼容）。
	legacy := "pr:" + pr.Platform + ":" + pr.Owner + "/" + pr.Repo + "#7"
	if tid, _, _, _, ok := effect.ParseResourceTenant(legacy); !ok || tid != tenant.Default {
		t.Fatalf("legacy 资源应归 default 租户: %q → %q", legacy, tid)
	}
}

// G6 契约：DryRun 任务不施加任何外部副作用——verifyFixes 的修复推送环
// （commit/push/开 PR）与 confirm 落票必须整体跳过，本地验证标注照常。
func TestVerifyFixesDryRunSkipsPushRing(t *testing.T) {
	work, bare := initCASFixture(t)
	st := gateStore(t)
	r := casRunner(st)
	r.WC = workcopy.NewPool(t.TempDir(), logx.Nop())
	r.WC.CredentialOf = func(string) (string, string, bool) { return "file://" + bare, "x", true }
	pr := gatePR("42", "feature/a")
	pr.HeadSHA = strings.TrimSpace(mustRevParse(t, work, "HEAD"))
	pr.DefaultBranch = "feature/a"

	// workcopy Ensure 按平台惯例取 refs/pull/<n>/head——夹具仓补上该 ref
	gitExec(t, bare, "update-ref", "refs/pull/42/head", strings.TrimSpace(mustRevParse(t, work, "HEAD")))

	task := &storage.Task{ID: "t-dryrun-1", DryRun: true}
	out := &plugin.WorkflowOutput{Merged: &plugin.MergedFindings{
		Findings: []domain.Finding{{File: "a.go", Line: 1, SuggestedFix: "line-one-fixed\nline-two\nline-three\n"}},
	}}
	// Ensure 会按 key 克隆/取用副本；DryRun 下即便验证通过也绝不推送。
	ctx := context.Background()
	verifyFixes(r, ctx, task, pr, out)

	ref := exec.Command("git", "-C", bare, "rev-parse", "--verify", "-q", "refs/heads/argus/fix/42")
	if out, _ := ref.Output(); strings.TrimSpace(string(out)) != "" {
		t.Fatalf("DryRun 不得建立修复分支: %s", out)
	}
}

func mustRevParse(t *testing.T, dir, ref string) string {
	t.Helper()
	out, err := exec.Command("git", "-C", dir, "rev-parse", ref).Output()
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}
