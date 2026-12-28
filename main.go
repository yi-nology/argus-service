// Argus —— 可插拔多 Agent 审查平台（docs/design/design.md v3.0）。
// main 只做进程生命周期：配置 → oekit/bootstrap（信号/停机）→ storage 打开 →
// bootstrap.Assemble 装配对象图 → bootstrap.StartSubsystems 启动后台子系统 →
// HTTP 接线 → 资源逆序关闭。全部对象构造与子系统组装在 internal/bootstrap
// （v3.63.0 组合根单点闭环）。
package main

import (
	"context"
	"errors"
	"fmt"
	"github.com/yi-nology/argus/internal/webhookout"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/hlog"

	oekitbootstrap "github.com/oekit/bootstrap"
	"github.com/oekit/concurrency/async"
	oekitversion "github.com/oekit/core/version"
	ekcache "github.com/oekit/data/cache"
	ekithertz "github.com/oekit/hertz"
	health "github.com/oekit/hertz/health"
	hertzmetrics "github.com/oekit/hertz/metrics"
	versionh "github.com/oekit/hertz/versionh"
	"github.com/oekit/logx"
	ekitmetrics "github.com/oekit/metrics"
	mw "github.com/oekit/middleware"
	"github.com/oekit/middleware/hmw"
	pkgerrors "github.com/oekit/pkg/errors"
	"github.com/oekit/pkg/stringx"
	oekittracing "github.com/oekit/tracing"
	gormotel "github.com/oekit/tracing/gormotel"
	"github.com/oekit/tracing/traceid"

	hapi "github.com/yi-nology/argus/biz/handler/argus"
	rapi "github.com/yi-nology/argus/biz/router/argus"
	"github.com/yi-nology/argus/internal/bootstrap"
	"github.com/yi-nology/argus/internal/channel/mcpserver"
	"github.com/yi-nology/argus/internal/cli"
	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/obs"
	"github.com/yi-nology/argus/internal/service"
	"github.com/yi-nology/argus/internal/storage"
)

// version 由构建时 -ldflags 注入；开发期回退 dev。
var version = "dev"

func main() {
	os.Exit(runWith(os.Args[1:], os.Args[0], os.Stdout, os.Stderr))
}

// runWith 是可测试的分发层：argv0 兼容旧 ocrshim sidecar 入口；无参/serve 走服务。
func runWith(args []string, argv0 string, stdout, stderr io.Writer) int {
	if filepath.Base(argv0) == "ocrshim" {
		if fn, ok := cli.Lookup("ocrshim"); ok {
			return fn(args)
		}
	}
	name, rest := resolve(args)
	switch name {
	case "serve":
		return runServe()
	case "help", "-h", "--help":
		cli.Usage(stdout)
		return 0
	case "version":
		fmt.Fprintln(stdout, version)
		return 0
	}
	fn, ok := cli.Lookup(name)
	if !ok {
		fmt.Fprintf(stderr, "argus: 未知命令 %q\n\n", name)
		cli.Usage(stderr)
		return 2
	}
	return fn(rest)
}

func resolve(args []string) (string, []string) {
	if len(args) == 0 {
		return "serve", nil
	}
	return args[0], args[1:]
}

// runServe 是服务进程主体（原 main 体）：配置 → bootstrap → 装配 → HTTP → 资源逆序关闭。
func runServe() int {
	config.LoadDotEnv()
	cfg := config.Load()

	// 日志装配（v5.4.0 接 logx.WithFilter 防御纵深）：本仓有凭证泄漏前科
	//（v3.9.0 P0），logredact 只护 error 字符串路径——结构化 kv 侧由 FilterKey
	// 在装配口统一兜底（含派生 logger），命中键值替换为 ***。
	log := logx.WithFilter(logx.NewSlogLogger("argus"), logx.FilterKey(
		"token", "secret", "authorization", "api_key", "apikey", "password", "access_token"))
	// 全局默认 logger 与主进程装配同一实例：所有 logx.Delegating 消费方
	// （gormx SQL 日志、httpjson/平台 SDK 组件日志、ocrshim 等）统一走带
	// FilterKey 脱敏的 structlog/JSON 出口，不再落回 stdlib 默认后端。
	logx.SetDefault(log)
	obs.Init()
	// 版本元数据单源：/version 端点（oekit core/version）与报告头/AgentCard
	// 共用同一 ldflags 注入值（BuildCommit/BuildTime/BuildBranch 由 Makefile
	// 直接注入 core/version 包变量）。
	oekitversion.Version = version
	// oekit/concurrency async 的 panic 恢复日志注入 logx（服务面裸 goroutine 已全部收编为 async.GoSafe*；copilot CLI 信号转发 1 处按进程形态豁免）
	// v5.7.2：PanicHandler 签名扩为 (ctx, r, stack)——panic 值原样进日志，ctx 供上层串联。
	// pkg v0.86 / concurrency v0.53 起 PanicError 全矩阵单一载体（ValueType/Task/栈）：
	// 统一经该载体渲染，GoSafeLabeled 的任务标签从 ctx 取（TaskFromContext），
	// 日志字段 panic_type/task 与 error 文本同源，不再各自 fmt.Sprint。
	async.SetPanicHandler(func(ctx context.Context, r any, stack []byte) {
		perr := &pkgerrors.PanicError{Value: r, Stack: stack, Task: async.TaskFromContext(ctx)}
		log.Error("argus.goroutine_panic", "error", perr.Error(), "panic_type", perr.ValueType(),
			"task", perr.Task, "stack", string(stack))
	})

	if err := cfg.Validate(); err != nil {
		log.Error("argus.boot.config_invalid", "error", err.Error())
		panic(err)
	}
	cfg.WarnOnly(log) // 部分配置交叉校验告警（Milvus 半配 / fallback 三缺一）
	if cfg.APIToken == "" {
		log.Warn("argus.boot.no_apitoken",
			"hint", "ARGUS_APITOKEN 未配置：🔒 路由（/tasks /agents）将拒绝服务，webhook 不受影响；配置后立即恢复")
	}

	// ---- 生命周期（oekit bootstrap）：SIGINT/SIGTERM → ctx 取消 →
	// 资源逆序关闭（http → 评论排水 → worker 两阶段 → 选主让位 → 关库）。
	// ShutdownTimeout 覆盖 close 阶段共享预算（http 排水等无独立预算的 closer）；
	// worker/评论/选主/关库/otel-flush 走 AddResourceTimeout 独立预算（bootstrap
	// v0.7.15 红利：不与 close 阶段共享、不被此值封顶，单资源挂死不吞兄弟资源
	// 的关停窗口），总时长上界 = 各资源预算之和。
	boot, bootErr := oekitbootstrap.New(
		oekitbootstrap.WithServiceName("argus"),
		oekitbootstrap.WithShutdownTimeout(90*time.Second),
	)
	if bootErr != nil {
		panic(bootErr)
	}
	if err := boot.Run(func(app *oekitbootstrap.App) error {
		return runApp(app, cfg, log)
	}); err != nil {
		panic(err)
	}
	return 0
}

// runApp 存储与生命周期接线，子系统对象构造全部在 bootstrap.Assemble。
// 资源按 [store, poll-leader, worker, http] 注册 → 逆序关闭：
// HTTP 先停（新任务入口关闭）→ worker 两阶段排水 60s（在途自然完成，超时硬取消
// 保持 running 待下次启动重置）→ 选主让位 → 最后关库。
func runApp(app *oekitbootstrap.App, cfg *config.Config, log logx.Logger) error {
	ctx := app.Context()

	if err := initOTel(app, cfg, log); err != nil {
		return err
	}
	store, err := openStore(app, cfg)
	if err != nil {
		return err
	}
	// Migration Job 形态（#29 P3-04）：ARGUS_MIGRATE_MODE=job 时 storage.Open
	// 已完成 schema+数据回写迁移，此处干净退出（exit 0）——k8s Job 先行迁移，
	// 副本以 verify 模式只校验不迁移。装配/HTTP/子系统全部跳过。
	if migrateJobDone(log) {
		return nil
	}
	instanceID := resolveInstanceID(store, log)
	// 平台账户装载（v8.11.0 管理面）：platform_accounts 行覆盖 env 同名平台，
	// 必须在 Assemble（NewSDKCtx 一次性构造客户端）之前生效。
	bootstrap.LoadPlatformAccounts(store, cfg, log)
	// v9.7.0 租户平台准入基线：首次启动捕获"已装配平台"快照（幂等）——
	// 已装配默认开、之后新增平台默认关。必须在 LoadPlatformAccounts 之后。
	bootstrap.EnsurePlatformBaseline(store, cfg, log)
	// 在飞唯一防线已随 storage.Open 的迁移租约建立（v6.8.0 P1-03：三方言，DDL
	// 在租约内串行；告警走 gorm logger）——main 侧不再重复执行。
	// ---- 子系统装配（模型栈/知识库/插件/工具/编排，internal/bootstrap）----
	sys, err := bootstrap.Assemble(ctx, cfg, log, store, version, instanceID)
	if err != nil {
		return err
	}
	resetRunningOnBoot(ctx, store, cfg, log)
	if err := initPprof(app, cfg, log); err != nil {
		return err
	}
	// 慢阶段采样（D5）：超阈值留痕（带任务 trace 根），指标仍走
	// argus_stage_duration_seconds，两者不重复记账。
	obs.InitSlowStage(log, 0)
	// 出站 webhook（G4）：注册默认发布口 + 起投递重试环（至少一次 + 退避 + 死信）。
	webhookout.SetDefault(webhookout.NewBus(store, log))
	webhookout.StartRetryLoop(ctx, store, log)
	// ---- 后台子系统组装与启动（v3.63.0 收口进 bootstrap：选主/worker 池/
	// 运维 ticker/dream/health/poller 全部构造收敛于 bootstrap.StartSubsystems，
	// 组合根单点闭环——main 只剩进程生命周期）----
	bootstrap.StartSubsystems(app, cfg, log, store, sys, instanceID)
	startHTTP(app, cfg, log, store, sys)
	// bootstrap 语义：userFn 返回 = 主动关机。此处阻塞直到停机第一阶段取消 ctx，
	// 否则进程装配完成即退出（SIGTERM 由 bootstrap 的 signal 监听承接）。
	<-ctx.Done()
	return nil
}

// initPprof 按需性能剖析（D1）：ARGUS_PPROF_ADDR 非空时起**独立监听**的
// /debug/pprof 端口——业务卡死时主 HTTP 面往往已经不响应，诊断面必须能独活。
// 默认关闭；ARGUS_PPROF_TOKEN 非空时挂 Bearer（与 /metrics 的加严姿态一致）。
func initPprof(app *oekitbootstrap.App, cfg *config.Config, log logx.Logger) error {
	shutdown, err := obs.StartPprof(log, obs.PprofConfig{Addr: cfg.PprofAddr, Token: cfg.PprofToken})
	if err != nil {
		return fmt.Errorf("pprof 启动失败: %w", err)
	}
	app.AddResourceTimeout("pprof", 5*time.Second, shutdown)
	return nil
}

// initOTel OTel 链路导出（v3.163.0，oekit/tracing；ARGUS_OTEL_ENDPOINT opt-in）。
// 全局 TracerProvider + W3C/B3 传播器 + gormotel 挂主库（DB 查询成 span）。
// Endpoint 空 = 完全不 Init（零开销）；flush 资源先于 store 注册（逆序关闭
// 时最后 flush——关库之后的残余 span 也能带出去）。
func initOTel(app *oekitbootstrap.App, cfg *config.Config, log logx.Logger) error {
	if cfg.OTelEndpoint == "" {
		return nil
	}
	prov, terr := oekittracing.Init(oekittracing.Config{
		ServiceName: "argus",
		Endpoint:    cfg.OTelEndpoint,
		Insecure:    cfg.OTelInsecure,
		SampleRate:  cfg.OTelSampleRate,
		Protocol:    cfg.OTelProtocol,
		Headers:     cfg.OTelHeaders, // Langfuse OTLP Basic auth 透传（ARGUS_OTEL_HEADERS）
	})
	if terr != nil {
		return fmt.Errorf("otel 初始化失败: %w", terr)
	}
	storage.SetGormPlugin(gormotel.NewPlugin(gormotel.WithDBName("argus")))
	// 遥测 flush best-effort（issue #115 实锤）：teardown 错误会上抛为非零退出
	// （oekit/bootstrap #80 关停质量口径），但 collector 不可达是基础设施故障，
	// 不应把已完成的主任务（如迁移 Job）一票否决成失败——Langfuse 停机期间
	// 迁移假失败阻断部署链即此形态。失败 loud 留痕可告警；数据面资源（store）
	// 关闭错误仍如实上抛，不受影响。
	app.AddResourceTimeout("otel-flush", 5*time.Second, func(ctx context.Context) error {
		if serr := prov.Shutdown(ctx); serr != nil {
			log.Error("argus.boot.otel_flush_failed", "error", serr.Error())
		}
		return nil
	})
	log.Info("argus.boot.otel_enabled", "endpoint", cfg.OTelEndpoint, "protocol", cfg.OTelProtocol)
	return nil
}

// openStore 存储打开（§5.2：三张表 + 幂等/去重/抢占/staleness）并注册关闭资源。
func openStore(app *oekitbootstrap.App, cfg *config.Config) (*storage.Store, error) {
	store, err := storage.Open(cfg.DBDSN)
	if err != nil {
		return nil, err
	}
	app.AddResourceTimeout("store", 5*time.Second, func(context.Context) error { return store.Close() })
	return store, nil
}

// migrateJobDone Migration Job 形态判定（ARGUS_MIGRATE_MODE=job）。
func migrateJobDone(log logx.Logger) bool {
	mode, merr := storage.MigrateMode()
	if merr != nil || mode != "job" {
		return false
	}
	log.Info("argus.boot.migrate_job_done", "hint", "迁移完成，进程退出（ARGUS_MIGRATE_MODE=job）")
	return true
}

// resolveInstanceID claim 归属 + 心跳 + 选主身份（多副本滚动发布安全）。
// uuid 失败退化为 hostname:pid——RunnerID 为空会让心跳续期 no-op，本实例任务
// 90s 后被 reaper 反复重置重跑。
func resolveInstanceID(store *storage.Store, log logx.Logger) string {
	var instanceID string
	if id, err := stringx.UUIDv4Err(); err == nil {
		instanceID = id[:16]
	} else {
		host, _ := os.Hostname()
		instanceID = fmt.Sprintf("%s:%d", host, os.Getpid())
	}
	store.RunnerID = instanceID
	log.Info("argus.boot.instance", "id", instanceID)
	return instanceID
}

// bootStaleTaskAfter 启动复位失联阈值：对齐 oagentkit/queue 心跳 15s × 5 安全线，
// 防止多副本滚动发布时将健康副本短暂抖动中的任务误判失联导致双跑。
const bootStaleTaskAfter = 90 * time.Second

// resetRunningOnBoot 启动即复位（租约感知 + 毒任务死信隔离）：上一进程被打断的
// running 任务按 attempt 上限重排 pending 或转 failed 死信，阻断 OOM 毒任务无限重启循环。
func resetRunningOnBoot(ctx context.Context, store *storage.Store, cfg *config.Config, log logx.Logger) {
	maxAttempts := storage.DefaultMaxReclaims
	if cfg != nil && cfg.TaskMaxRetries > 0 {
		maxAttempts = cfg.TaskMaxRetries
	}
	requeued, dead, err := store.ResetRunningToPendingWithLimit(ctx, bootStaleTaskAfter, maxAttempts)
	if err != nil {
		log.Warn("argus.boot.running_reset_failed", "error", err.Error())
		return
	}
	if requeued > 0 {
		log.Info("argus.boot.running_reset", "requeued", requeued,
			"stale_after", bootStaleTaskAfter.String(),
			"hint", "上次进程中断的在途任务已重新发起（租约感知：存活副本在途任务不受影响）")
	}
	if dead > 0 {
		log.Warn("argus.boot.running_dead_lettered", "dead_lettered", dead, "max_attempts", maxAttempts,
			"hint", "多次异常中断任务已停止自动重试，请排查 PR 规模或日志后手动重审")
	}
}

// startHTTP service + biz 接线与 HTTP 面启动（ARGUS_ADDR 默认 :8899）。
// service 构造已收敛进 bootstrap.Assemble（v3.48.0，System 即完整对象图）；
// main 只剩 HTTP 面接线与停机排水。
func startHTTP(app *oekitbootstrap.App, cfg *config.Config, log logx.Logger,
	store *storage.Store, sys *bootstrap.System) {
	svc := sys.Service
	// 评论链路停机排水（v3.8.0）：HTTP 已停（不再进新事件）后等在途 Q&A 收尾，
	// 此前进程退出直接杀在途 ReAct——用户永无回复。放 worker 停机之前。
	app.AddResourceTimeout("comments", 30*time.Second, func(context.Context) error {
		svc.DrainComments(30 * time.Second)
		return nil
	})
	hapi.SetService(svc)
	rapi.SetAuth = svc.BearerMiddleware()
	// v5.6.1 影响面 share 链接：任务绑定 HMAC 令牌免登可看图谱页（密钥=API
	// master token；为空=鉴权关闭，本机制整体不启用）。泄露面=单任务图谱，
	// 其数据在 MR 评论中本已全量公开。
	rapi.SetImpactShare = svc.ImpactShareVerifier()
	// v5.6.4 仓库地图 share（repo-map 域令牌；v5.6.2 起鉴权 mw 曾被 hz 重生成
	// 吞掉致匿名开放，此热修一并补上 share 面）
	rapi.SetRepoMapShare = svc.RepoMapShareVerifier()

	// oekit/logx hlog 桥接：Hertz 框架内部日志（连接异常、路由警告等）统一走 logx。
	// ⚠️ 必须传 slog 实例（NewSlogLogger），不能传 logx.WithService(...)——后者走
	// logx 默认 hlog 后端，装回 hlog 后形成 adapter↔logx 无限递归（实测主 goroutine
	// 卡死 + 100% CPU + SIGTERM 无响应，oekit AGENTS.md 的示例即此雷）。
	hlog.SetLogger(ekithertz.NewLogger(logx.WithFilter(logx.NewSlogLogger("argus-http"),
		logx.FilterKey("token", "secret", "authorization", "api_key", "apikey", "password", "access_token"))))
	h := server.Default(
		server.WithHostPorts(cfg.Addr),
		server.WithMaxRequestBodySize(cfg.WebhookMaxBody),
		// 显式超时（深挖修复）：无读超时面向办公网/公网时慢连接可耗尽 fd。
		// 不设 WriteTimeout——SSE（/events）与 MCP 流式响应是长写，写超时会掐断；
		// IdleTimeout 需大于 SSE keepalive（15s）与代理空闲阈值。
		server.WithReadTimeout(30*time.Second),
		server.WithIdleTimeout(120*time.Second),
	)
	// oekit/middleware/hmw traceid：生成/透传 X-Trace-Id + 注入 RequestContext 与标准 context；
	// mw 响应壳与 logx.Ctx* 日志的 trace_id 皆源于此。
	// WithTraceIDSource（middleware v0.27.1 红利）：OTel span 在场时 span trace-id
	// 优先覆盖客户端头与自生成——日志 trace_id 与 APM trace 双轨就此闭合；
	// 未开 OTel/无 span 的请求走自生成缺省，历史行为不变。
	h.Use(hmw.MiddlewareWith(hmw.WithTraceIDSource(traceid.SpanTraceFromContext))...)
	// 请求级指标（v3.9.2）：状态码/路由模板计数 + 时延分布（5xx 率可告警）
	// 请求级指标（v5.0.0 收编 oekit/middleware.PrometheusMetrics，取代 v3.9.2 手写
	// httpmw）：argus_http_requests_total{method,path,status_code} + 时延直方图，
	// Registry 缺省即 oekit metrics.Registry（obs.Init 同源）。指标标签 status →
	// status_code 为唯一迁移差异（CHANGELOG 声明）；增量能力=InFlight gauge 与
	// 请求/响应体大小直方图。
	h.Use(mw.NewPrometheusMetrics(mw.PrometheusConfig{
		Namespace: "argus_http",
	}).Middleware())
	// panic 恢复（v3.146.0，oekit mw）：hertz 引擎兜底仅在 PanicHandler 非空时挂
	//（默认 nil）、netpoll 事件循环显式不 recover——此前任一 handler panic 直接
	// 打死进程。挂在 obs 内层：恢复出的 500 仍进指标；堆栈走 logx 结构化日志，
	// 响应走 mw.ErrorResp 信封（与业务错误同形状）。
	h.Use(mw.RecoveryMiddleware())
	// Origin 校验（#104，ARGUS_CORS_ALLOW_ORIGINS）：非空时带 Origin 头的请求
	// 须命中清单——/mcp JSON-RPC 与 share 链接的跨站面在此收口；清单空=不校验
	//（兼容形态，部署方显式开启）。
	h.Use(svc.CORSMiddleware())
	// 统一响应壳（v3.147.0，oekit mw）：裸 JSON 自动包
	// {code,data,message,trace_id} 信封；已带 code 的响应（mw.SuccessResp/ErrorResp、
	// health/version 端点自写信封）不重复包裹。协议端点豁免清单收在栈装配处
	//（v3.148.0 升 middleware v0.5.0 的声明式 WithSkipPaths/Prefixes）：
	// /.well-known/（A2A agent card）与 /mcp（MCP JSON-RPC）按规范解析顶层字段，
	// 禁止信封包裹；MCP 桥内部另带 SkipResponseWrap 组件级标记（挂到别的路径也安全）。
	h.Use(mw.ResponseMiddleware(
		mw.WithSkipPrefixes("/.well-known/"),
		mw.WithSkipPaths("/mcp"),
	))
	registerCustom(h, store, cfg, svc)
	// h.Run() 进 bootstrap 后台（关闭阶段先 h.Shutdown 排水，h.Run 退出由 wait 阶段收割）
	ekithertz.RunServer(app, "http", h)
	log.Info("argus.boot.http_ready", "addr", cfg.Addr, "version", version)
}

// skipResponseEnvelope 包装自写统一信封的 handler，显式声明跳过 ResponseMiddleware 包壳
// （oekit middleware v0.34 起仅认显式标记，不再嗅探响应体是否含 code 字段）。
func skipResponseEnvelope(next app.HandlerFunc) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		mw.SkipResponseWrap(c)
		next(ctx, c)
	}
}

// register 自定义路由：健康检查 / 指标 / MCP+A2A 占位（§5 路由表 v3.0 部分 + §9.2 方向 B 占位）。
func registerCustom(h *server.Hertz, store *storage.Store, cfg *config.Config, svc *service.Service) {
	register(h) // hz 生成路由（idl/argus.thrift 声明的全部业务面，v3.188.0 起含收编路由）

	// 存活（v3.147.0：oekit hertz/health PingHandler，统一信封；进程级存活，零依赖检查）
	// oekit middleware v0.34 起取消「含 code 字段即不包装」的嗅探，健康端点自写信封
	// 需显式声明跳过包装（否则被 ResponseMiddleware 二次包壳）。
	h.GET("/healthz", skipResponseEnvelope(health.PingHandler))

	// 就绪（/readyz）：仅校验本进程核心硬依赖（db 连通性 + 严格模式下在飞唯一防线）。
	// 外部 LLM 端点可达性已解耦到 /health/deps 与 argus_llm_reachable Gauge，
	// 避免上游 LLM 短暂抖动触发 K8s 摘除所有 Pod 导致控制台与 Webhook 全站 503。
	h.GET("/readyz", skipResponseEnvelope(health.NewHealthHandler(
		health.WithCheckers(
			health.NamedChecker("db", func(ctx context.Context) error { return store.Ping(ctx) }),
			// v6.12 P1：严格模式下复核在飞唯一防线存在性（评估「约束缺失不应
			// Ready」）；非严格模式不检查（兼容告警降级语义，缺省即不阻断）。
			health.NamedChecker("in_flight_guard", func(ctx context.Context) error {
				if os.Getenv("ARGUS_STRICT_GUARDS") != "1" {
					return nil
				}
				if store.InFlightGuardActive() {
					return nil
				}
				return errors.New("in-flight unique guard not established")
			}),
		),
		health.WithCheckTimeout(5*time.Second),
	)))

	// 依赖诊断面（只读，不阻断 Pod Readiness，不回显 URL/凭据）。
	h.GET("/health/deps", func(ctx context.Context, c *app.RequestContext) {
		pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		dbStatus := "ok"
		if err := store.Ping(pctx); err != nil {
			dbStatus = "fail"
		}
		llmStatus := "disabled"
		if cfg.LLM.BaseURL != "" {
			if llmReachableCached(pctx, cfg.LLM.BaseURL) {
				llmStatus = "ok"
				obs.SetLLMReachable(true)
			} else {
				llmStatus = "degraded"
				obs.SetLLMReachable(false)
			}
		}
		c.JSON(http.StatusOK, map[string]string{
			"db":  dbStatus,
			"llm": llmStatus,
		})
	})

	// 版本端点（v3.147.0，oekit versionh）：core/version 的 ldflags 注入值 + 运行时
	// uptime；自带 code/trace_id 信封，不会被 ResponseMiddleware 重复包裹。
	h.GET("/version", skipResponseEnvelope(versionh.Handler))

	// Prometheus（ekit：挂 metrics.Registry——obs.Init 已补齐 go/process 收集器；
	// MetricsHandlerFor 内部完成 RequestContext→http.ResponseWriter 适配）。
	// #106 起 ARGUS_METRICS_AUTH 缺省开（多租户指标含租户负载信息）：Prometheus
	// 无 token 抓取会 401；集群里显式设 ARGUS_METRICS_AUTH=0 或配 Bearer 抓取。
	metricsHandlers := []app.HandlerFunc{hertzmetrics.MetricsHandlerFor(ekitmetrics.Registry)}
	if cfg.MetricsAuth {
		metricsHandlers = []app.HandlerFunc{svc.BearerMiddleware(), hertzmetrics.MetricsHandlerFor(ekitmetrics.Registry)}
	}
	h.GET("/metrics", metricsHandlers...)

	// MCP Server（v3.1 方向 B 实装）：streamable http + Bearer 鉴权
	mcpBridge := mcpserver.HertzBridge(mcpserver.New(svc, version))
	mcpHandlers := []app.HandlerFunc{svc.BearerMiddleware(), mcpBridge}
	h.GET("/mcp", mcpHandlers...)
	h.POST("/mcp", mcpHandlers...)
	h.DELETE("/mcp", mcpHandlers...)
	// /reports/health（v3.13.0 健康报告）与 /findings/restore（v3.131.0 恢复抑制）
	// 已收编进 idl/argus.thrift 生成路由（2026-10-27 收敛），不再在此手挂。
	h.GET("/.well-known/agent.json", func(ctx context.Context, c *app.RequestContext) {
		// A2A 协议端点：豁免声明在栈级 WithSkipPrefixes("/.well-known/")
		c.JSON(http.StatusOK, mcpserver.AgentCardPlaceholder("argus", version))
	})
	// 追平业界新增的手挂面（G4/D4/G5/G3）：出站订阅管理、入站载荷重放、学习环透明面、人工归因。
	webhookout.RegisterRoutes(h, svc)
	service.RegisterLearningsRoutes(h, svc)
	// #14 Run/Attempt/Session 统一观测读面（/tasks/:taskId/run）。
	service.RegisterTaskRunRoutes(h, svc)
	service.RegisterWebhookInboundRoutes(h, svc)
	service.RegisterFindingsAttributionRoutes(h, svc)
	// V15 误报反馈闭环（#350）：标注提交/查询/删除。
	service.RegisterFeedbackRoutes(h, svc)
	service.RegisterTelemetryRoutes(h, svc)
	// v8.11.0 平台账户管理面（/platforms CRUD + 连接测试）。
	service.RegisterPlatformsRoutes(h, svc)
	// 企业级账号生命周期管理面（改密/启停/改角色/重置密码/强踢会话/撤邀请）。
	service.RegisterAuthManageRoutes(h, svc)
	// 企业级审计日志查询与合规导出面（/console/audits + /console/audits/export）。
	service.RegisterAuditRoutes(h, svc)
	// 企业级 OIDC / GitLab / GitHub OAuth2 单点登录面（/auth/sso/*）。
	service.RegisterSSORoutes(h, svc)
	// 控制台规模化能力面（真分页任务列表 + 批量抑制 + 批量审批）。
	service.RegisterConsoleScaleRoutes(h, svc)
	// 系统信息（版本/占用）+ 合并人工决策依据（评论/回复/意见处置聚合）。
	// 注意：decision-basis 不能挂在 /merges/* 下（会与 IDL 的 /merges/:opId 冲突）。
	service.RegisterSystemRoutes(h, svc)
	// register(h)（IDL 生成路由）与 customizedRegister（/events）勿在此重复注册
	//（http_ready 日志在 runApp 的 RunServer 之后统一打）
}

// llmReachableClient readyz 探针复用的 HTTP 客户端（避免每次 new transport 泄漏）。
var llmReachableClient = &http.Client{Timeout: 3 * time.Second}

// llmProbeCache LLM 端点连通性缓存（readyz 用；30s TTL + single-flight 合并，
// 避免每 10s 真实请求 LLM 浪费配额）。v3.82.0 引入 ekit data/cache——手写
// mutex+read-check-write 状态机（探针期间全串行阻塞）由库接管：并发探针
// GetOrLoad 合并为一次回源。
var llmProbeCache = ekcache.NewLocalCache(ekcache.LocalConfig[bool]{
	TTL: 30 * time.Second,
	Source: func(ctx context.Context, key string) (*bool, error) {
		ok := llmReachable(ctx, key)
		return &ok, nil
	},
})

// llmReachableCached LLM 端点连通性（30s TTL，任意 HTTP 响应均视为可达）。
// v5.3.2 起 ctx 贯穿：checker 的取消/超时（外层 5s 上界）传导到探针请求，
// 此前丢成 Background ⇒ 停机取消传不到、trace 断链。
func llmReachableCached(ctx context.Context, baseURL string) bool {
	v, _ := llmProbeCache.GetOrLoad(ctx, baseURL)
	return v != nil && *v
}

// llmReachable LLM 端点连通性（任意 HTTP 响应均视为可达）。
func llmReachable(ctx context.Context, baseURL string) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL, nil)
	if err != nil {
		return false
	}
	resp, err := llmReachableClient.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return true
}
