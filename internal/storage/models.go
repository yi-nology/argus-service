// models.go —— tasks / finding_prints / review_targets 三张核心表的模型定义
// 与状态词表（v6.2.0 自 store.go 拆出：store.go 只留 Store 生命周期与装配面）。
// 操作面按域归位：tasks→store_task.go，finding_prints→prints/printalias.go，
// review_targets→reviewtarget.go。

package storage

import (
	"time"

	"gorm.io/gorm"

	"github.com/yi-nology/argus/internal/tenant"
)

// TenantColumn 租户归属列（#87，多租户地基）：嵌入全部业务表模型。
// 写入侧由 gorm 回调 tenantSetCreate 从 ctx 自动回填；查询/更新/删除侧由
// tenantScope 回调强制拼 tenant_id 谓词——两方向都是机制而非纪律（#94）。
// 全局基础设施表（leader_leases/schema_migrations）不嵌入本列。
type TenantColumn struct {
	// TenantID 租户归属：存量行与未声明主体统一 "default"（tenant.Default）。
	TenantID string `gorm:"column:tenant_id;size:64;not null;default:default;index"`
}

// BeforeCreate 租户回填兜底：回调注册缺失的直连场景（测试手建 Session 等）
// 双保险——正常路径由 tenantSetCreate 回调负责，两者同口径（ctx → Default）。
func (t *TenantColumn) BeforeCreate(tx *gorm.DB) error {
	if t.TenantID == "" {
		t.TenantID = tenant.FromContext(tx.Statement.Context)
	}
	return nil
}

// Task tasks 表记录。Status 词表钉死：pending / running / done / failed / stale（§10.4）。
// idx_budget 复合索引（v5.4.1）：RepoMonthlyTokens/MonthlyTokensByRepo 的
// WHERE platform+owner+repo+status+created_at 全命中——此前靠 idx_pr 前缀回表
// 过滤 status/created_at，仓库任务量随月累积后预算闸每次启动任务都扫全量历史。
// tenant_id 为全部复合索引首列（#87）：同坐标仓库跨租户不再互撞（隔离），
// 且租户谓词命中索引首列不废既有查询计划。
type Task struct {
	ID       string `gorm:"column:id;primaryKey;size:40"`
	Kind     string `gorm:"column:kind;size:32;not null"`
	TenantID string `gorm:"column:tenant_id;size:64;not null;default:default;index:idx_pr,priority:1;index:idx_budget,priority:1;uniqueIndex:idx_tasks_event_id,priority:1"`
	Platform string `gorm:"column:platform;size:16;not null;index:idx_pr,priority:2;index:idx_budget,priority:2"`
	Owner    string `gorm:"column:owner;size:128;not null;index:idx_pr,priority:3;index:idx_budget,priority:3"`
	Repo     string `gorm:"column:repo;size:128;not null;index:idx_pr,priority:4;index:idx_budget,priority:4"`
	Number   string `gorm:"column:number;size:16;not null;index:idx_pr,priority:5"`
	HeadSHA  string `gorm:"column:head_sha;size:64;index"`
	// EventType 触发本任务的平台事件（webhook 填 cr.opened/...；CLI 任务为空）
	EventType string `gorm:"column:event_type;size:32"`
	// EventID = 平台 delivery ID（X-Gitea-Delivery 等），幂等键（per-tenant 唯一，
	// #87：跨实例 delivery ID 空间合并撞键的静默去重根治）。
	// 缺 header 时保持 NULL（唯一索引允许多个 NULL；置空字符串会误判 duplicate）。
	// 注意：MySQL 8.0+ / SQLite 支持 UNIQUE 列多 NULL；MariaDB 10.5- 行为不同，需 COALESCE 兼容。
	EventID *string `gorm:"column:event_id;size:128;uniqueIndex:idx_tasks_event_id,priority:2"`
	Status  string  `gorm:"column:status;size:16;not null;default:pending;index;index:idx_budget,priority:5"`
	// FixStatus 修复链状态机（Phase 3 Fix v2 最小版，spec §4）：
	// ""（未进修复链）→ pushing → pushed（direct）/ pr_created / cr_existed
	//（按 PR 收敛复用）/ pr_failed / push_failed / push_skipped / pr_skipped
	//（副作用闸拒绝/结果未知：不重复施加，终态）/ skipped_stale（取消检查放弃）。
	// 回滚=关闭修复 PR（RemoveSourceBranch=true 分支随合并清理），不在本字段。
	FixStatus  string `gorm:"column:fix_status;size:24;default:''"`
	Verdict    string `gorm:"column:verdict;size:32"`
	Report     string `gorm:"column:report;type:text"`
	ResultJSON string `gorm:"column:result_json;type:text"`
	FailReason string `gorm:"column:fail_reason;type:text"`
	TokensUsed int    `gorm:"column:tokens_used"`
	// SummaryCommentID 最近一次成功回帖的总结评论 ID（任务结束回填，供观测）。
	SummaryCommentID int64 `gorm:"column:summary_comment_id"`
	// DryRun 评测模式（G6）：分析照跑、结果照存，但不回帖、不施加任何外部副作用
	//（评论/推送/合并/贴标全跳过）。供质量评测与「先看结论再决定要不要发」使用。
	DryRun bool `gorm:"column:dry_run;not null;default:false"`
	// TraceID 任务级 trace 根（D2）：一个任务跨多次请求/worker 执行，HTTP 的
	// X-Trace-Id 是请求级、串不起来；这里在任务开跑时生成一次，全程写进日志
	// 字段与阶段 span，回答「这一次审查从头到尾经历了什么」。
	TraceID       string `gorm:"column:trace_id;size:40;index"`
	ArtifactsJSON string `gorm:"column:artifacts_json;type:text"`
	// DeletedAt 软删除（#109a）：prune 第一阶置位（同时清 event_id 释放幂等
	// 唯一键——软删行不占 idx_tasks_event_id，重投递可重建任务）；grace 窗口后
	// 第二阶硬删。常规查询经 storage 谓词回调自动排除本列非空行
	//（tenant.WithDeleted 为显式可见逃生门）。
	DeletedAt *time.Time `gorm:"column:deleted_at;index"`
	// ReviewPosted 完整评审已发成功标记（v3.36.0）：poster 重跑据此短路
	// ListReviews 平台查询（查库代替查平台，大 PR 提速；AutoMigrate 增量加列）。
	ReviewPosted bool `gorm:"column:review_posted;default:false"`
	// ReplyState 回帖结果（v8.5.0 运营可见性）：""=未回帖（未执行/失败）、
	// posted=已回帖、throttled=按仓回复频次节流跳过、stale=结果过期未回帖
	// （同 PR 有更晚创建的非 failed 任务接管，v9.9.1）。配合 Silenced* 供
	// /stats/overview 按仓聚合「旋钮生效证据」。
	ReplyState string `gorm:"column:reply_state;size:16;default:''"`
	// SilencedFloor / SilencedCap 本轮按仓回复控制静默的条数（v8.5.0）：
	// floor=低于级别地板、cap=超出数量上限。零值=无静默。
	SilencedFloor int `gorm:"column:silenced_floor;default:0"`
	SilencedCap   int `gorm:"column:silenced_cap;default:0"`
	// Priority 队列优先级（v3.40.0）：大值先认领。10=人类在等（评论重审/API
	// 手工）、5=webhook push、0=poller 批量（缺省）。AutoMigrate 增量加列。
	Priority int `gorm:"column:priority;default:0"`
	// DebugJSON 调试产物（ARGUS_DEBUG=1 时留存 R1 spec/R2 摘要/R3 原始输出）
	DebugJSON string `gorm:"column:debug_json;type:text"`
	// StageArtifacts 阶段产物 checkpoint（v3.12.0 G2 任务级断点续审）：R1 spec/
	// R2 摘要在成功完成后即时持久化（JSON map）；同任务重试（failed 退避/心跳
	// 过期重置）复用，省掉已成功阶段的重复 LLM 调用。只在任务内有效——新任务
	// 永远全量重跑，跨任务复用会踩需求文本/diff 已变化的 staleness。
	StageArtifacts string `gorm:"column:stage_artifacts;type:text"`

	// RunnerID 领取本任务的实例 ID（心跳归属；多副本共库时滚动发布不误伤他实例在途任务）
	RunnerID string `gorm:"column:runner_id;size:64;index"`
	// HeartbeatAt 最近心跳（worker 池周期刷新 running 任务；超时未续才会被重置回 pending）
	HeartbeatAt *time.Time `gorm:"column:heartbeat_at"`
	// ExecEpoch 本次执行的租约 epoch（V14-a：每次领取单调递增；终态围栏按
	// （runner_id, exec_epoch）钉死，同 Runner 重领的僵尸执行体拿不回写许可）。
	ExecEpoch int64 `gorm:"column:exec_epoch;not null;default:0"`

	// Attempt 已失败重试次数（v3.8.0 failed 退避策略）：FinishTask(failed) 时 +1，
	// ResetFailedForRetry 按 ARGUS_TASK_MAX_RETRIES 上限把到期的 failed 重置 pending。
	Attempt int `gorm:"column:attempt;default:0"`
	// NextRetryAt 下次自动重试时间（指数退避 5m×3^attempt；nil = 不重试）。
	NextRetryAt *time.Time `gorm:"column:next_retry_at"`
	// CancelRequestedAt 操作员终止请求时刻（#48 控制面）：非 nil = 控制面已把
	// 任务置 failed；runner 在各检查点只读该标记协作停机。AutoMigrate 增量加列。
	// 同时承担「终止已受理」的幂等判据（RequestTaskCancel 重复调用返回 cancelled=false）。
	CancelRequestedAt *time.Time `gorm:"column:cancel_requested_at"`

	CreatedAt  time.Time  `gorm:"column:created_at;index;index:idx_budget,priority:5"`
	UpdatedAt  time.Time  `gorm:"column:updated_at"`
	StartedAt  *time.Time `gorm:"column:started_at"`
	FinishedAt *time.Time `gorm:"column:finished_at"`
}

func (Task) TableName() string { return "tasks" }

// 任务状态词表（§10.4）。
const (
	StatusPending = "pending"
	StatusRunning = "running"
	StatusDone    = "done"
	StatusFailed  = "failed"
	StatusStale   = "stale" // 审查完成但判过期：findings 入库、不回帖
)

// 回帖结果词表（v8.5.0）：reply_state 列取值。
// stale 显式化（v9.9.1）：此前 stale 依赖零值 ""，poster 过期路径却误写
// posted，控制台出现「已过期 + 已回帖」自相矛盾（20 环境 t-527b0822 实测）。
const (
	ReplyStatePosted    = "posted"    // 已回帖（含评论更新）
	ReplyStateThrottled = "throttled" // 按仓回复频次节流跳过
	ReplyStateStale     = "stale"     // 结果过期未回帖（同 PR 有更晚任务接管）
	ReplyStateDryRun    = "dry_run"   // 评测模式：只分析不回帖（无外部副作用）
)

// FindingPrint finding_prints 表：repo+number+指纹 唯一（tenant 首列，#87）。
type FindingPrint struct {
	ID uint `gorm:"column:id;primaryKey"`

	TenantID string `gorm:"column:tenant_id;size:64;not null;default:default;uniqueIndex:idx_print,priority:1"`
	Platform string `gorm:"column:platform;size:16;not null;uniqueIndex:idx_print,priority:2"`
	Owner    string `gorm:"column:owner;size:128;not null;uniqueIndex:idx_print,priority:3"`
	Repo     string `gorm:"column:repo;size:128;not null;uniqueIndex:idx_print,priority:4"`
	Number   string `gorm:"column:number;size:16;not null;uniqueIndex:idx_print,priority:5"`
	Print    string `gorm:"column:print;size:80;not null;uniqueIndex:idx_print,priority:6"`

	File     string `gorm:"column:file;size:512"`
	Line     int    `gorm:"column:line"`
	Severity string `gorm:"column:severity;size:16"`
	Comment  string `gorm:"column:comment;type:text"`
	Status   string `gorm:"column:status;size:16;not null;default:open"` // open | suppressed
	// Plugin 产出该意见的插件名（f.By；多插件合并时取首个）。学习环 suppress 信号归属用。
	Plugin string `gorm:"column:plugin;size:64"`

	// AnchorSHA 增量重审（G1）：最近一次复现该意见的审查轮 head SHA。
	// 与 Staleness 配合回答「这条意见是针对哪个提交报的」。
	AnchorSHA string `gorm:"column:anchor_sha;size:64"`
	// Staleness 增量重审（G1）：意见的新鲜度，与 Status（治理：是否还上报）正交。
	//   open  = 最近一轮审查复现了它（新鲜）
	//   stale = 历史报过、本轮未复现——可能已修复，也可能不在本轮 diff 范围内，
	//           语义是「待人工确认」而非「已解决」（确定性判定，不猜修复与否）。
	// 只跟踪 status=open 的行：suppressed 行已被 Merger 剔除、不会再进本轮清单，
	// 跟它会让「每轮都标 stale」变成噪音。
	Staleness string `gorm:"column:staleness;size:16;not null;default:open"`
	// Resolution 建议采纳回流（G3）：该意见的处置归因。
	//   ""         = 未处置
	//   addressed  = 已修复（后续提交里复现消失且改到该文件 → 归因「采纳/修复」）
	//   ignored    = 明确忽略（人工标记）
	// 与 Status（治理）/Staleness（新鲜度）三者正交。
	Resolution string `gorm:"column:resolution;size:16;not null;default:''"`

	FirstTaskID string    `gorm:"column:first_task_id;size:40"`
	LastTaskID  string    `gorm:"column:last_task_id;size:40"`
	TimesSeen   int       `gorm:"column:times_seen"`
	RegretCount int       `gorm:"column:regret_count"` // 被 R3.5 反思剔除的累计次数（误报历史）
	FirstSeenAt time.Time `gorm:"column:first_seen_at"`
	LastSeenAt  time.Time `gorm:"column:last_seen_at"`

	CreatedAt time.Time `gorm:"column:created_at"`
	UpdatedAt time.Time `gorm:"column:updated_at"`
}

func (FindingPrint) TableName() string { return "finding_prints" }

// 指纹反馈状态词表（v3.0 仅表结构预留，反馈通道 v3.1 落地）。
const (
	PrintOpen       = "open"
	PrintSuppressed = "suppressed"
)

// ReviewTarget review_targets 表（tenant 首列，#87）。
type ReviewTarget struct {
	ID uint `gorm:"column:id;primaryKey"`

	TenantID string `gorm:"column:tenant_id;size:64;not null;default:default;uniqueIndex:idx_target,priority:1"`
	Platform string `gorm:"column:platform;size:16;not null;uniqueIndex:idx_target,priority:2"`
	Owner    string `gorm:"column:owner;size:128;not null;uniqueIndex:idx_target,priority:3"`
	Repo     string `gorm:"column:repo;size:128;not null;uniqueIndex:idx_target,priority:4"`
	Number   string `gorm:"column:number;size:16;not null;uniqueIndex:idx_target,priority:5"`

	LastSummaryCommentID int64 `gorm:"column:last_summary_comment_id"`
	// KnownCommentIDs 本 bot 历史报告评论 ID 缓存（JSON [id...]，新追加旧淘汰，
	// 封顶 10）：定位缓存丢失或评论列表 API 故障时可直连更新（收尾批修复）。
	KnownCommentIDs string `gorm:"column:known_comment_ids;size:256"`
	LastHeadSHA     string `gorm:"column:last_head_sha;size:64"`

	CreatedAt time.Time `gorm:"column:created_at"`
	UpdatedAt time.Time `gorm:"column:updated_at"`
}

func (ReviewTarget) TableName() string { return "review_targets" }

// PluginOverride 插件启用/停用覆盖行（v9.4.0 /agents 能力开关）：Hub 全局一层，
// 与装配层（plugins.yaml enabled）叠加生效——effective = 装配 ∧ 覆盖；运行期
// dispatch 与 ListAgents 读同源，双副本一致不引缓存。控制台只能开/关已装配
// 插件（信任锚点 §3.4/§8：不新增 endpoint/cmd）。恒一行状态表（PK=插件名），
// 不是流水；审计走 updated_by/updated_at/note。
type PluginOverride struct {
	PluginName string    `gorm:"column:plugin_name;primaryKey;size:128"`
	Enabled    bool      `gorm:"column:enabled;not null"`
	Note       string    `gorm:"column:note;size:255"`
	UpdatedBy  string    `gorm:"column:updated_by;size:128"`
	UpdatedAt  time.Time `gorm:"column:updated_at"`
}

func (PluginOverride) TableName() string { return "plugin_overrides" }
