# 双真实 Harness 实弹记录（2026-12-28）

- Issue：yi-nology/argus-service#351（总纲 #149 §8.1）
- 基线：origin/main `32e57a60`（v10.4.1），分支 `feat/argus-351`
- 实弹时间：2026-12-28 19:05–19:16 CST
- 新增/扩展用例：`test/adaptercompat/live_dual_harness_test.go`（默认 `ARGUS_COMPAT_LIVE` 未设置时全部 Skip，不影响 CI）

## 1. 实弹环境

| 项 | 值 |
| --- | --- |
| 操作系统 | macOS（darwin arm64） |
| Claude Code | `2.1.201`（`/opt/homebrew/bin/claude`） |
| Codex CLI | `codex-cli 0.159.3`（`/opt/homebrew/bin/codex`，作为第二可用 CLI Harness） |
| 模型端点 | 局域网 vLLM `http://10.10.30.20:8000`（同时兼容 Anthropic `/v1/messages` 与 OpenAI `/v1`） |
| 模型名 | `/home/zhangyi/models/Qwen4-35B-A3B-FP8`（原样透传） |
| 鉴权 | 局域网 vLLM 不校验，使用 dummy token `local`（**无真实密钥**） |

配置注入方式（都作用于临时目录，不触碰用户 `~/.claude` / `~/.codex`）：

- **Claude Code**：`CLAUDE_CONFIG_DIR` 指向 `t.TempDir()`，目录内 `settings.json` 写入：
  ```json
  {
    "env": {
      "ANTHROPIC_BASE_URL": "http://10.10.30.20:8000",
      "ANTHROPIC_AUTH_TOKEN": "local",
      "ANTHROPIC_API_KEY": "local",
      "ANTHROPIC_MODEL": "/home/zhangyi/models/Qwen4-35B-A3B-FP8",
      "ANTHROPIC_SMALL_FAST_MODEL": "/home/zhangyi/models/Qwen4-35B-A3B-FP8",
      "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC": "1"
    }
  }
  ```
  `CLAUDE_CONFIG_DIR` 在 acpx `run.go` 的 envExtras 白名单内，可透传到子进程。
- **Codex**：`HOME` 指向 `t.TempDir()`，写入 `.codex/config.toml` 与 `.codex/model-catalog.json`：
  ```toml
  model = "/home/zhangyi/models/Qwen4-35B-A3B-FP8"
  model_provider = "lan"
  model_reasoning_effort = "low"
  model_catalog_json = "<临时 HOME>/.codex/model-catalog.json"
  web_search = "disabled"

  [model_providers.lan]
  name = "lan-vllm"
  base_url = "http://10.10.30.20:8000/v1"
  experimental_bearer_token = "local"
  wire_api = "responses"
  ```
  - `HOME` 在 procx 基础白名单内，`CODEX_HOME` / `LAN_API_KEY` 不在（acpx envExtras 未含），因此用临时 HOME 隔离，并把 provider 令牌以 `experimental_bearer_token` 内联在配置里。
  - `model_catalog_json` 是 codex 0.159 自定义模型必需项：缺模型元数据时 codex 会在事件流中输出 `item.type=error` 的 "Model metadata not found" 告警，被 acpx 判为运行错误；目录中 `tool_mode = "direct_model_only"`、`use_responses_lite = false` 用于避免 vLLM Responses 解析器不支持的 `custom` 类型工具。

## 2. 实弹命令

```bash
cd /Volumes/zy/oekit/.oekit-cron-state/wt/argus-351
ARGUS_COMPAT_LIVE=1 GOWORK=off go test ./test/adaptercompat/ \
  -run '^TestLiveAcpx(ClaudeFindings|ClaudeEnvelope|DualHarnessComparable)$' \
  -v -count=1 -timeout 20m
```

用例清单：

- `TestLiveAcpxClaudeFindings`：Claude Code 只读审查 → legacy findings JSON（`InvokeStream`，验证事件透传与 CLI 用量回报）；
- `TestLiveAcpxClaudeEnvelope`：Claude Code delegated 模式 → `argus.harness.review/v1` envelope 严格解析；
- `TestLiveAcpxDualHarnessComparable`：**同一任务/同一 diff**（`liveDualTask("code_review")`，diff 含 `internal/pricing/calc.go` 两处越界缺陷）分别交给 Claude Code 与 Codex，产出 envelope 后按结构字段对照并落日志。

## 3. 原始实弹输出（2026-12-28 最终一轮）

### 3.1 Claude Code findings 模式（legacy JSON）

```
claude findings: status=completed duration=11.271s findings=2 events=2 usage=&{Reported:true InputTokens:21040 OutputTokens:650 ToolCalls:0}
--- PASS: TestLiveAcpxClaudeFindings (11.27s)
```

### 3.2 Claude Code envelope 模式（`argus.harness.review/v1`）

```
claude: status=completed duration=15.005s attempts=1 findings=2 evidence=E1=2 coverage=1/1 truncated=false skipped=0 usage=reported=false in=0 out=0 tools=0 notes="internal/pricing/calc.go 的两处改动均引入越界缺陷：Total 循环条件多走一位必然 panic，First 取错下标且对空切片无保护。"
--- PASS: TestLiveAcpxClaudeEnvelope (15.01s)
```

### 3.3 同一 MR 双 Harness 可比较实弹

```
同一 MR 输入: pr=acme/demo#1 diff_files=1 diff_sha256=da96b20b1b2e0ef2d4d0e04a8849523709685178215ed2d8109d348c0c064983
对比表（同一 diff）:
  claude: status=completed duration=22.211s attempts=1 findings=2 evidence=E1=2 coverage=1/1 truncated=false skipped=0 usage=reported=false in=0 out=0 tools=0 notes="新增的 Total 循环边界与 First 索引均存在越界缺陷，会在任意非空/空切片上触发 panic 或返回错误元素。\n仅审查 diff 中出现的 internal/pricing/calc.go 一个文件；工作区中该路径不存在（diff 与本地工作树不同步），因此证据基于 diff 内容本身推导，未做编译或运行验证。"
  codex: status=completed duration=16.025s attempts=1 findings=2 evidence=E1=2 coverage=1/1 truncated=false skipped=0 usage=reported=false in=0 out=0 tools=0 notes="internal/pricing/calc.go 存在两处越界缺陷：Total 循环条件 off-by-one 会对任意输入 panic，First 索引错误且对空/单元素切片 panic。\n仅基于所给 diff 审查；工作区内不存在 internal/pricing/calc.go（当前目录为测试 harness），无法核对完整文件上下文，但 diff 片段已完整覆盖该文件全部变更行。"
可比性结论: 两种真实 Harness 在同一 diff 上均产出合法 argus.harness.review/v1；status/coverage/evidence/findings/usage/duration 结构字段可直接对照
--- PASS: TestLiveAcpxDualHarnessComparable (38.25s)
```

## 4. 报告结构对比表（同一 MR / 同一 diff）

| 维度 | Claude Code 2.1.201 | Codex 0.159.3 |
| --- | --- | --- |
| 调用路径 | `adapter_acpx(agent=claude, readonly)` → delegated envelope | `adapter_acpx(agent=codex, readonly)` → delegated envelope |
| 输入 | `pr=acme/demo#1`，1 个文件，diff sha256 `da96b20b…4983` | 同左（同一任务对象/同一 diff） |
| 耗时 | 22.211s（同日多次实测 15.0s–41.6s，随模型负载波动） | 16.025s（同日多次实测 15.0s–16.0s） |
| 尝试次数 | 1 | 1 |
| 终态 status | completed | completed |
| findings 数 | 2 | 2 |
| 证据等级（`plugin.EvidenceLevel`） | E1=2 | E1=2 |
| coverage | 1/1，truncated=false，skipped=0 | 1/1，truncated=false，skipped=0 |
| usage（envelope 自报） | reported=false，in/out/tools=0 | reported=false，in/out/tools=0 |
| 结论一致性 | 均识别 `Total` 循环越界与 `First` 下标越界两处缺陷 | 同左 |

说明：

- 证据等级由 `plugin.EvidenceLevel` 派生：实弹链路未跑 verifier，finding 携带 `evidence` 文本而 `EvidenceStatus` 未写定即落 **E1**（引用未证实），无 evidence 落 E0；E1=2 表示两条 finding 都带证据文本但未经内容对账。
- envelope 的 `usage` 字段来自模型自报；模型不知道真实 token 用量时按契约填 `reported=false` 且计数为 0（与 CLI 侧真实 token 用量分开，后者只在 findings 模式经 `legacyUsage` 回报：InputTokens=21040、OutputTokens=650）。
- 模型输出有方差：调测期间曾出现 `usage.reported=false` 却填非零计数、未知字段 `line_note`、`confidence` 写成字符串，均被 `plugin.ParseHarnessOutput` fail-closed 拒绝。处置是在测试任务的 `ArtifactBotInstructions` 中重申字段白名单与 usage 规则，并把 envelope 最多尝试次数设为 3；**未放宽解析器**，重试只重新调用模型。上述最终一轮均为 attempts=1 通过。

## 5. 同一 MR 可比性结论

- 两种真实 CLI Harness 均经同一 `adapter_acpx` → `argus.harness.review/v1` 严格解析链，产出字段同构的 `plugin.Result`：`Status`、`Findings`、`Coverage`、`Usage`、`Notes` 与耗时可直接横向对照。
- 同一 diff 上两者终态均为 `completed`、覆盖 1/1、各报 2 条 E1 findings，且识别出相同的两处越界缺陷，满足「同一 MR 上至少两种真实 Harness 完成委派审查并产出可比较报告」。
- envelope 模式用量为模型自报（本模型均 reported=false）；如需 token 级成本对比，应以 findings 模式 CLI 侧用量或后续 Harness 自报真实用量为准。

## 6. OpenCode 未实弹说明

- 本机存在 `/Users/zhangyi/.opencode/bin/opencode` **1.18.3**，但该版本 CLI 已改为 `--format json`（`opencode run --help` 仅提供 `--format default|json`，无 `--json`），执行 `opencode run x --json` 退出码 1。
- 当前依赖 `github.com/oagentkit/tools v0.22.1` 的 `acpx/opencode.go` 固定参数为 `opencode run <prompt> --json`，与本机 1.18.3 协议不兼容；该修复属于 acpx 上游/另一仓范围，本单未改动。
- 因此 **OpenCode 本期未实弹**，不作为通过项；依 issue 交付 2「OpenCode 或另一可用 CLI Harness」，第二 Harness 使用 **Codex 0.159.3**。

## 7. 复现步骤

1. 准备局域网 vLLM（Anthropic+OpenAI 兼容端点），确认模型名与端点（默认 `http://10.10.30.20:8000`、`/home/zhangyi/models/Qwen4-35B-A3B-FP8`）；如不同可用环境变量覆盖：
   ```bash
   export ARGUS_LIVE_BASE_URL=http://10.10.30.20:8000
   export ARGUS_LIVE_MODEL=/home/zhangyi/models/Qwen4-35B-A3B-FP8
   ```
2. 确认本机存在 `claude`（2.1.201）与 `codex`（0.159.3）二进制；缺失时用例自动 Skip。
3. 运行：
   ```bash
   ARGUS_COMPAT_LIVE=1 GOWORK=off go test ./test/adaptercompat/ \
     -run '^TestLiveAcpx(ClaudeFindings|ClaudeEnvelope|DualHarnessComparable)$' \
     -v -count=1 -timeout 20m
   ```
4. 默认（未设置 `ARGUS_COMPAT_LIVE`）运行同一命令时全部 Skip，不调用外部 CLI/模型。
