# 方向 C：argus 重定向为 kernel+runtime 之上的审查运行时——设计稿

日期：2026-11-29
状态：用户已认可设计（六节全过；节奏问题跳过，按推荐默认执行：大爆炸+门禁切换，43 冻结在役 v8.8.6）

## 0. 背景与决策

用户指令（2026-11-29）：拉最新依赖，深度使用 goagent-kernel、goagent-runtime 做深度重构，尽可能多用这两个组件，产品形态可以改变，按我认为合理的方向去弄。

三个候选方向（A=保守收编 / B=中度接入 / C=产品重定向）中，用户拍板方向 C，并接受升级到最新 tag 依赖、吃掉全部改进红利。

核心判断：runtime v0.9.0 的 trace 读模型 Session→Run→Turn→ToolCall 与审查管线 R1-R5 一一对应：Session=一次 PR 审查，Run=R 阶段，Turn/ToolCall=ReAct 轮次与工具调用。产品面以会话/轨迹为中心由此成为读模型直接投影，这是方向 C 收益最大的数学根据。

## 1. 产品身份总形态

argus = 跑在 kernel v0.80.0 + runtime v0.9.0 之上的审查运行时。一次 PR 审查 = 1 Session：

- Run R1：计划/阶段生成链
- Run R2：上下文构建
- Run R3：ReAct 审查主循环（agentloop，多 Turn×ToolCall）
- Run R3.5：反思（可选，轮数 0=关闭）
- Run R4：Reviewer 聚合（ReAct 化重用 R3 工具面）
- Run R5：裁决+报告渲染（纯函数）

R3/R4 的 ReAct loop 走 runtime agentloop，多轮 Turn×ToolCall 自动进 trace。产品行为变化（实质，非美化）：审查从「全自动一次出报告」变为「可暂停-可审批-可恢复」——R5 发帖设为 Session Approve 门禁（fail-closed）。

## 2. 依赖锚点

- goagent-runtime：v0.8.0 → v0.9.0（tag）。三大件全吃：Session 一等对象、统一 Trace、会话级配置分层；另收 cluster CloseGraceful 排空 + SideEffectTTL。
- goagent-kernel：v0.80.0 不动（已是最新 tag）。
- @main pseudo 不上：仅多一天且无 tag 稳定性；「吃掉所有红利」落在 v0.9.0 tag 稳定线上。

## 3. R1-R5 → Session 编排（核心重构）

- 编排活体迁移：internal/runner 的自管编排改为 NewSession + session.Run 逐 Run 驱动；loopadapt 的 emitter/react 桥接层收编为 Run 边界适配（R3/R4 ReAct loop 走 runtime agentloop）。
- R5 发帖 gatecheck 化：裁决→报告发布设为 Session Approve 门禁（fail-closed）。
- 会话级配置分层接走：ARGUS_MODEL_* 阶段覆盖与 repo_settings 收编为 SessionOptions 覆盖（nil=继承，非 nil=本会话）；R1/R2/R3/R35/R4 五条阶段模型链成为分层标准消费点。
- StageRouter 保留：阶段内模型路由继续在 Run 定义内部工作，SessionOptions 只管会话级覆盖，不重排阶段内路由。
- 替换即删除（delete-replace 纪律，用户 2026-11-29 明确要求「深度优化+删除废弃代码」）：被 Session 编排取代的旧路径（runner 自管状态机、effect/reconcile 旧裁决路径、loopadapt 旧桥接面）在同一变更内删除，不留双轨残留；删除以调用图核实为准，防重探清单里的刻意保留项（go.mod replace、PRECISE 缺省关等）不在删除面。

## 4. 三套被推翻体系的重推导（不是删除，是换血）

- 多副本：runner 自管任务分派 → Session 持久化（pgstore）+ 任意副本可恢复 Run；cluster CloseGraceful 排空。
- 对账：effect/reconcile.go 自管裁决 → Session checkpoint 快照 + kernel sideeffect 幂等键，对账裁决器消费 checkpoint 投影。
- 权限：散点检查 → Session 边界 fail-closed（NewSession 校验审批需求）；多租户身份/token/成员不变式保留。

多租户（v8.0.0 刚完成 30 子票）是产品不变式，保留；被推翻的只是编排层实现。

## 5. 产品面重定向

- API-first：GET /v1/runs/{id}/trace（八问投影面）+ 会话列表/详情，读模型 Session→Run→Turn→ToolCall 直接投影。
- 八问面板：RunCount/TurnCount/SlowestToolCall/Failures/PauseReason/TerminalFailure/Usage 聚合直接投影。
- 控制台跟后：argus-frontend 以会话/轨迹为中心重构（Runs 列表 → Session 详情 → trace 视图）；API 落地后跟，不阻塞后端门禁。
- 入口形态对齐：webhook/comment → NewSession → session.Run。

## 6. 分解与节奏（大爆炸+门禁切换）

- 43 冻结在役 v8.8.6；重定向在独立分支开发。
- 顺序：S1 依赖升级+接缝理顺+废弃代码预扫清偿（保持全绿，缩小迁移面）→ S2 编排重写 → S4 三体系重推导 → S3 产品面（API→控制台）→ S5 门禁+一次切换（e2e 实弹 + trace 八问可答）。
- 删除纪律贯穿 S1-S5：每阶段收尾核对净删除面（被替换路径必须同变更删除），防重探清单里的刻意保留项不删。
- S4 先于 S3 是刻意的：产品面投影的是重推导后的读模型；若 API 面暴露旧状态机投影必返工。

## 6.1 测试与门禁

- 分支开发期间不开双轨对拍——LLM 审查非确定性，产出级对拍判不了严格相等，绞杀式逐段对拍是弱门禁，不建。
- 切换门禁：e2e 实弹（真 PR→Session→trace 八问可答）+ 全量+arch+lint+race 全绿。
- 常规门禁不变：全量 go test + archcheck + lint + -race。

## 7. 明确不做

- containerbackend 真后端（deferred 须人拍板，本设计不夹带）
- strangler 双轨对拍（弱门禁，不建）
- @main pseudo 依赖（留作后续常规升级）
- 重探收编面饱和定论、C2 22 探针定论、ActionKeyBuilder/netguard/pii DigestKeyed 弃项

## 8. 风险登记

- 推翻多副本/对账/权限实现层：三体系重推导保留不变式（多租户/幂等键/审批面），仅换编排实现。
- runtime v0.9 接缝未知：S1 先做接缝探针（编译级+单测级），红则就地修复。
- main 前进：常规 rebase 纪律；S5 门禁含双远端推前 rebase。
- 43 切换失败：回滚锚 = v8.8.6 镜像，一次性切回。
- 并行会话占树：发版前核对分支与树态；worktree 隔离惯例。

## 9. 成功判据

- e2e 实弹：真 PR → Session 落库 → GET /v1/runs/{id}/trace 八问全部可答。
- 43 切换后：审查链路全绿，八问面板可用。
- 全量+arch+lint+race 全绿。
- 控制台链路：Runs 列表 → Session 详情 → trace 视图可用。