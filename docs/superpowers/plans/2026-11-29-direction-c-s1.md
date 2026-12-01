# 方向 C · S1 实施计划：runtime v0.9.0 升级 + 接缝探针 + 废弃代码预扫清偿

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 在独立分支上把 goagent-runtime 升到 v0.9.0（tag）并保持全绿；用单测级探针实证 Session/trace 新面在 argus 接缝上可用；清偿规划期已核证的生产死代码（含 gakloop 循环运行面）。

**Architecture:** 三任务串联：T1 依赖升级（编译接缝预期最小——adjudicate 消费面逐字未变、pipeline.New/agentloop.New 签名未变）→ T2 接缝探针（NewEmbedded + Session + trace 八问，复用 loopadapt 测试假模型）→ T3 废弃代码清偿（deadcode 90 项分类，规则+已核证 verdict 表执行）。

**Tech Stack:** Go 1.27.4；goagent-runtime v0.9.0（tag）；goagent-kernel v0.80.0（不动）；门禁 make verify（内含 go test -race -timeout=300s）。

**Spec:** docs/superpowers/specs/2026-11-29-direction-c-session-runtime-design.md

## Global Constraints

- **版本锚点**：`go get github.com/yi-nology/goagent-runtime@v0.9.0`（tag，禁 @main pseudo）；goagent-kernel 保持 v0.80.0 不动。
- **分支纪律**：全部工作在 `refactor/direction-c-s1` 分支，不直推 main；43 冻结 v8.8.6 本阶段不部署。
- **门禁口径**：每任务收尾 `make verify` 全绿（= vet lint test arch cover eval crossbuild modcheck docs-check；test 已含 -race）；红时用 `make race` 做取证归因。
- **删除纪律**（spec §3 delete-replace + §6 删除纪律）：删除以调用图核实为准；keep-list 不碰：go.mod replace 两条已登记项、ARGUS_GRAPH_PRECISE opt-in、GORM 反射钩子（RTA 不可见误报）、go test 驱动面（evalq/qualityops/chaos——make eval*/quality*/chaos 目标全走 go test）、S2-S4 替换面（KEEP 到对应阶段删）。
- **防重探**：收编面饱和定论、C2 22 探针定论、ActionKeyBuilder/netguard/pii DigestKeyed 弃项不碰。
- **探针红线**：探针测试只允许只读验证 runtime 公开面行为，不改 runtime 源码、不 fork。

## 已核证事实（2026-11-29 规划期采集，执行者可直接引用）

- runtime v0.9.0（模块 cache `~/go/pkg/mod/github.com/yi-nology/goagent-runtime@v0.9.0/`）：
  - `runtime.NewEmbedded(cfg Config, opts ...Option) (*Runtime, error)`（runtime/runtime.go:177，内存存储零外部依赖）；`NewStandalone(cfg, sqlitePath, opts...)`。
  - `runtime.Config{Model chat.Model(必填) / Tools []pipeline.Tool / System string / Budget roundguard.Budget / Observer observe.Sink / ApprovalGate agentloop.ApprovalGateFunc}`。
  - `Runtime.NewSession(_ context.Context, opts SessionOptions) (*Session, error)`；Session 无 Close（资源归 Runtime.Close）。
  - `SessionOptions{ID / System / Budget *roundguard.Budget / Tools []pipeline.Tool / Observer observe.Sink}`（Tools nil=继承全量，空切片=无工具）。
  - `Session.Run(ctx, user string) (*agentloop.Result, error)`；Result 字段 `RunID/Status/Final/Rounds/ToolCalls/Uncertain/EmitFailed/PendingCallID`。
  - trace 包：`trace.NewCollector()` + `Sink()` + `Session(id) (SessionTrace, bool)` + 八问 `RunCount/TurnCount/SlowestToolCall/Failures/PauseReason/TerminalFailure/Usage`。
  - `pipeline.New(st sideeffect.Store, ttl time.Duration, tools []Tool) (*Pipeline, error)`（pipeline/pipeline.go:129）与 `agentloop.New(cfg Config) (*Loop, error)`（agentloop/loop.go:206）——与 argus 现用形态一致，升级零适配依据。
  - adjudicate 包 argus 消费面（NewLoop/WithGrace/WithBatch/WithObserver/Item/Source/Resolver/Observer/Observation/Event* 常量）v0.8.0→v0.9.0 逐字未变。
- argus 消费接缝：7 个非测试文件真 import runtime（loopadapt×3 + builtin_react + qa_react + workflow_impl_r3 + effect/reconcile.go）；agentstream 仅注释提及（实际 import kernel/delta）。
- deadcode 预扫（2026-11-29，`go run golang.org/x/tools/cmd/deadcode@v0.53.0 ./...`）：90 个不可达函数，分类 verdict 见 Task 3。

## Task 1: runtime v0.9.0 依赖升级

**Files:**
- Modify: `go.mod` / `go.sum`
- 可能 Modify: `internal/loopadapt/react.go` 等 7 个消费文件（预期零适配）

**Interfaces:**
- Consumes: 无（首个任务）
- Produces: go.mod 锁定 runtime v0.9.0；全仓编译绿——T2/T3 在此基础上工作

- [ ] **Step 1.1: 建分支**

```bash
git checkout -b refactor/direction-c-s1
```

- [ ] **Step 1.2: 升级依赖并 tidy**

```bash
go get github.com/yi-nology/goagent-runtime@v0.9.0 && go mod tidy
```

- [ ] **Step 1.3: 编译验证——预期零适配**

```bash
go build ./...
```

预期：PASS（adjudicate 消费面逐字未变 + pipeline.New/agentloop.New 确认一致）。
若红：按下方接缝对照表逐处修——每个消费文件的实际符号用法已在规划期核证：

| 文件 | 消费符号 | v0.9.0 形态 |
|---|---|---|
| internal/loopadapt/loopadapt.go L30-167 | chat.Model/ChatRequest/ChatResponse/Message/ToolSpec/ToolCall/Delta/DeltaKindReasoning/DeltaKindText | 未变（chat 包词汇未动） |
| internal/loopadapt/react.go L29-153 | ChatModel 别名、agentloop.Config{Model/Tools/Store/Emitter/Budget/System}、agentloop.New、loop.Run(ctx, sessionID, u)、Result{Rounds/ToolCalls/Uncertain/Status/Final}、pipeline.New(mem.Effects(), DefaultToolTTL, pt)、rtstore.NewMem()、mem.Checkpoints()、contract.StatusSucceeded | 未变 |
| internal/loopadapt/emitter.go L15-59 | agentloop.Emitter/Publish、EventContentDelta/EventToolCall、pipeline.Tool | 未变 |
| internal/plugin/adapter_builtin/builtin_react.go L105-150 | agentloop.Emitter、pipeline.Tool | 未变 |
| internal/qa/qa_react.go L58-103 | agentloop.Emitter、pipeline.Tool（委托 loopadapt.RunReAct） | 未变 |
| internal/workflow/requirement/workflow_impl_r3.go L202-209 | pipeline.Tool | 未变 | 
| internal/effect/reconcile.go L30-31,126-255 | adjudicate.Item/NewLoop/WithGrace/WithBatch/WithObserver/Observer/Observation/Event* | 未变（规划期逐字核对） |
| internal/agentstream/streamer.go | （无 runtime import，仅注释） | — |

- [ ] **Step 1.4: 全量门禁**

```bash
make verify
```

预期全绿。红时 `make race` 取证归因后再修。

- [ ] **Step 1.5: 提交**

```bash
git add -A && git commit -m "chore(deps): runtime v0.8.0→v0.9.0——方向C S1 首步（Session/trace/配置分层三大件待 S2 接线）"
```

## Task 2: 接缝探针——Session/trace 新面单测级实证

**Files:**
- Create: `internal/loopadapt/probe_runtime09_test.go`

**Interfaces:**
- Consumes: T1 的 v0.9.0 依赖；loopadapt 包内既有测试假模型 `fakeModel`（react_test.go:46 形态：`&fakeModel{contents: []string{"answer"}}`，实现 eino Generate/Stream）与 `NewEinoChat`（loopadapt.go:44）
- Produces: `TestProbeRuntime09SessionTrace` / `TestProbeRuntime09SessionToolsOverride` / `TestProbeRuntime09ApprovalGateFailClosed` 三个探针用例，S2 编排重写可放心依赖以下行为：NewEmbedded 零外部依赖装配、NewSession/Run 通路、trace Collector 八问、会话级 Tools 覆盖（nil=继承/空切片=无工具）、ApprovalGate fail-closed

- [ ] **Step 2.1: 写探针测试（先红）**

探针文件放 loopadapt 包内（复用 fakeModel，不跨包搬测试假模型）。

探针一（Session+trace 通路）：

```go
func TestProbeRuntime09SessionTrace(t *testing.T) {
	collector := trace.NewCollector()
	rt9, err := runtime.NewEmbedded(runtime.Config{
		Model:    NewEinoChat(&fakeModel{contents: []string{"answer"}}),
		Observer: collector.Sink(),
	})
	if err != nil {
		t.Fatalf("NewEmbedded: %v", err)
	}
	defer rt9.Close()

	s, err := rt9.NewSession(context.Background(), runtime.SessionOptions{ID: "probe-s1"})
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	res, err := s.Run(context.Background(), "hello")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Status != contract.StatusSucceeded {
		t.Fatalf("status = %q, want succeeded", res.Status)
	}

	tr, ok := collector.Session("probe-s1")
	if !ok {
		t.Fatal("trace: session not found")
	}
	if len(tr.Runs) != 1 {
		t.Fatalf("runs = %d, want 1", len(tr.Runs))
	}
	if got := collector.RunCount("probe-s1"); got != 1 {
		t.Fatalf("RunCount = %d, want 1", got)
	}
	if got := collector.TurnCount("probe-s1", res.RunID); got != 1 {
		t.Fatalf("TurnCount = %d, want 1", got)
	}
}
```

- [ ] **Step 2.2: 跑探针验证通过**

```bash
go test ./internal/loopadapt/ -run TestProbeRuntime09SessionTrace -count=1 -v
```

预期 PASS（探针是实证性用例，失败即说明 v0.9.0 行为与规划期事实不符——就地修复探针认知而非改 runtime）。

- [ ] **Step 2.3: 探针二——会话级 Tools 覆盖语义（nil=继承 vs 空切片=无工具）**

```go
func TestProbeRuntime09SessionToolsOverride(t *testing.T) {
	rt9, err := runtime.NewEmbedded(runtime.Config{
		Model: NewEinoChat(&fakeModel{contents: []string{"answer"}}),
	})
	if err != nil {
		t.Fatalf("NewEmbedded: %v", err)
	}
	defer rt9.Close()

	// 空切片 = 本会话无工具：NewSession 必须接受并生效。
	s, err := rt9.NewSession(context.Background(), runtime.SessionOptions{
		ID:    "probe-tools-empty",
		Tools: []pipeline.Tool{},
	})
	if err != nil {
		t.Fatalf("NewSession(empty tools): %v", err)
	}
	if _, err := s.Run(context.Background(), "hello"); err != nil {
		t.Fatalf("Run(empty tools): %v", err)
	}

	// nil = 继承 Runtime 级全量：与 Runtime 级工具面一致即可跑。
	s2, err := rt9.NewSession(context.Background(), runtime.SessionOptions{ID: "probe-tools-inherit"})
	if err != nil {
		t.Fatalf("NewSession(nil tools): %v", err)
	}
	if _, err := s2.Run(context.Background(), "hello"); err != nil {
		t.Fatalf("Run(nil tools): %v", err)
	}
}
```

- [ ] **Step 2.4: 跑探针二**

```bash
go test ./internal/loopadapt/ -run TestProbeRuntime09SessionToolsOverride -count=1 -v
```

预期 PASS（空切片=无工具可装配可跑；nil=继承全量可装配可跑——S2 的会话级工具面覆盖设计依据）。

- [ ] **Step 2.5: 探针三——ApprovalGate fail-closed（S2 R5 Approve 门禁的设计依据）**

```go
func TestProbeRuntime09ApprovalGateFailClosed(t *testing.T) {
	rt9, err := runtime.NewEmbedded(runtime.Config{
		Model: NewEinoChat(&fakeModel{contents: []string{"answer"}}),
	})
	if err != nil {
		t.Fatalf("NewEmbedded: %v", err)
	}
	defer rt9.Close()

	tool := pipeline.Tool{
		Name:          "probe-risky",
		Handler:       func(ctx context.Context, call pipeline.Call) (string, error) { return "ok", nil },
		NeedsApproval: true,
	}
	_, err = rt9.NewSession(context.Background(), runtime.SessionOptions{
		ID:    "probe-gate",
		Tools: []pipeline.Tool{tool},
	})
	if err == nil {
		t.Fatal("want fail-closed error: NeedsApproval tool without ApprovalGate must reject at NewSession")
	}
}
```

Handler 签名照抄 loopadapt.go L208-216 既有形态（同仓同签名）。

- [ ] **Step 2.6: 跑探针三**

```bash
go test ./internal/loopadapt/ -run TestProbeRuntime09ApprovalGateFailClosed -count=1 -v
```

预期 PASS（NewSession 对 NeedsApproval 工具无闸即报错——S2 的 R5 Approve 门禁 fail-closed 有实证依据）。

- [ ] **Step 2.7: 提交**

```bash
git add internal/loopadapt/probe_runtime09_test.go
git commit -m "test(loopadapt): runtime v0.9.0 接缝探针三用例——NewEmbedded/NewSession/trace 八问/Tools 覆盖/ApprovalGate fail-closed"
```

## Task 3: 废弃代码预扫清偿

**Files:**
- Modify: `internal/gakloop/runtime.go` / `checkpoint.go` / `steer.go`（删循环运行面）
- Modify: `internal/bootstrap/webhook_ensure.go`（删壳）
- Modify: `internal/poster/poster_summary.go`（删壳）
- Modify: `internal/runner/runner_workflow.go`（删方法壳，删空则整文件删）
- Modify: `internal/plugin/adapter_acpx/acpx.go`（删遗留构造）
- Modify: 长尾 rule-5 命中项 + 对应测试迁移

**Interfaces:**
- Consumes: deadcode 预扫名单（规划期实测 90 项）
- Produces: 死代码清偿 manifest（进提交信息）；门禁全绿；T2 探针不受影响

- [ ] **Step 3.1: 重跑 deadcode 复核名单**

```bash
go run golang.org/x/tools/cmd/deadcode@v0.53.0 ./... > /tmp/deadcode-s1.txt && wc -l /tmp/deadcode-s1.txt
```

预期 ≈90 行（升级 v0.9.0 后数量可能微变，不预判具体值）。

- [ ] **Step 3.2: 已核证 DELETE 组执行（规划期核实，执行者照单执行）**

| # | 目标 | 依据 | 删除前核实 |
|---|---|---|---|
| D1 | `internal/bootstrap/webhook_ensure.go:97-98` `ensureWebhooks` 壳 | 生产只走 `ensureWebhooksTenant`（subsys_startup.go:120/126 直调）；注释自认薄委托 | `grep -rn "ensureWebhooks(" --include="*.go" .` 仅测试命中→测试迁移 `ensureWebhooksTenant(ctx, sdk, cfg, log, targets, nil)` 后删壳 |
| D2 | `Poster.postSummary` 壳 poster_summary.go:21-22 | 注释自认"历史测试辅助入口"；生产走 postSummaryFor（poster.go:72） | grep 仅测试命中→测试迁移 postSummaryFor(ctx, "", pr, body) 后删壳 |
| D3 | `(r *Runner).buildWorkflow` 方法壳 runner_workflow.go:39-44 | 包级 buildWorkflow（runner_impl_workflow.go:118）在役（:105/111/217 调用） | grep 方法名带 `(r *Runner)` 调用零命中后删；runner_workflow.go 删空则整文件删 |
| D4 | `adapter_acpx.New` 遗留构造 acpx.go:81 | 在役构造=NewWithOptions（bootstrap.go:263） | grep `adapter_acpx.New(` 零命中后删 |
| D5 | gakloop 循环运行面：runtime.go `New/withDefaults/Runtime.Board/Registry/AddTask/Run/Task/WaitDone`；checkpoint.go `StageGate 全族`；steer.go `BuildSummary/Decide` | runner 在役只用 Classify/Signal（cancel.go:62、execute.go:54）；上述符号全在 deadcode 名单 | 删后 `go build ./...` 红=有隐藏消费面→回滚该项并记录 |
| D6 | 长尾 rule-5 命中项（Step 3.3 规程产出） | 见 Step 3.3 | 见 Step 3.3 |

- [ ] **Step 3.3: KEEP 组（已核证保留，执行者不再复探）**

| 目标 | 保留依据 |
|---|---|
| chaos 全族（chaos.go 12 项 + matrix.go 13 项） | make chaos / chaos-container = go test ./test/chaos 驱动（Makefile:167/175） |
| evalq 全族（dataset/evalq/report/stability 23 项） | make eval / eval-real / eval-baseline / eval-baseline-real = go test ./test/evalq 驱动（Makefile:134-153） |
| qualityops（gate 2 项 + qualityops.go 4 项） | make eval-candidates / quality-report / quality-gate = go test ./test/quality 驱动（Makefile:154-166） |
| gakloop.Classify / Signal / IsSteered | runner 在役消费（cancel.go:62 Classify、execute.go:54 Signal） |
| storage TenantColumn.BeforeCreate | GORM 反射钩子，RTA 不可见=误报 |
| effect/reconcile.go Reconciler.Run | 生产死但属 S4 替换面（cluster CloseGraceful 接管）——KEEP 到 S4 删 |
| adapter_acpx 全包其余面 | 在役构造 NewWithOptions（bootstrap.go:263）；仅删 New |

- [ ] **Step 3.4: 长尾 rule-5 核实规程（对 keep 之外的全部 deadcode 命中项）**

逐符号执行（`<sym>` 替换为实际符号名）：

```bash
grep -rn "<sym>" --include="*.go" . | grep -v "_test.go" | grep -v "func.*<sym>"
```

判定规则（按序适用，先命中先停）：
1. 生产引用非零 = KEEP（deadcode 误报或注册面）。
2. 仅测试引用：test/ 目录驱动面（evalq/chaos/qualityops 族）= KEEP；单包测试引用 = 该用例测的是死代码 → 删函数+删对应用例。
3. GORM 反射钩子（BeforeCreate/BeforeUpdate 族）= KEEP。
4. 属 spec §6 S2-S4 替换面 = KEEP 到对应阶段删（如 Reconciler.Run→S4）。
5. 生产+测试零引用 + 非反射钩子 + 非注册面 = DELETE，删除后 `go build ./...` 红即回滚该项。

- [ ] **Step 3.5: 执行删除与测试迁移，跑门禁**

按 Step 3.2 已核证 DELETE 组 + Step 3.4 裁决结果执行删除/迁移，然后：

```bash
make verify
```

预期全绿。红时 `make race` 取证归因。

- [ ] **Step 3.6: 提交（manifest 进提交信息）**

```bash
git add -A
git commit -m "refactor(deadcode): S1 废弃代码预扫清偿——gakloop 循环运行面/四个遗留壳/rule-5 长尾

- 删除清单（deadcode@v0.53.0 实测 90 项中分类执行）：
  D1 ensureWebhooks 壳（生产走 ensureWebhooksTenant）
  D2 Poster.postSummary 壳（生产走 postSummaryFor）
  D3 Runner.buildWorkflow 方法壳（包级 buildWorkflow 在役）
  D4 adapter_acpx.New 遗留构造（在役 NewWithOptions）
  D5 gakloop 循环运行面 New/Board/Registry/AddTask/Run/Task/WaitDone/StageGate 全族/BuildSummary/Decide（runner 在役只用 Classify/Signal）
  D6 rule-5 长尾（逐符号核实后删，回滚记录随附）
- KEEP：chaos/evalq/qualityops（go test 驱动）、Classify/Signal/IsSteered、GORM 钩子误报、Reconciler.Run（S4 替换面）"
```