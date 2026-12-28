// store_open.go —— 打开数据库与迁移装配：方言路由、迁移租约、schema/data 迁移。

package storage

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/oagentkit/queue/pglease"
	"github.com/oekit/gormx"
	"github.com/oekit/gormx/postgresdrv"
	"github.com/yi-nology/argus/internal/sqlitex"
	gormLogger "gorm.io/gorm/logger"
)

// storageDBLogger 主库 GORM 日志适配：走 gormx v0.20 结构化 Logger（logx 桥）
// + 敏感列脱敏 + 忽略 record-not-found 噪声（gormx.NewDefaultLogger 缺省
// IgnoreRecordNotFoundError=true），日志级别保持 Warn（慢查询/错误才出）。
// #375：外层再包 ctxCancelAwareLogger——ctx 取消/超时的查询不记 ERROR（失租
// 退场窗口的派生查询不再污染巡检口径）。
//
// 脱敏列覆盖 Argus 模型里的凭据/密钥/载荷列（platform_accounts.token/
// write_token/secret、webhook_subscriptions.secret、users.password_hash/salt、
// invites/sessions.token_hash、sso_ephemerals.key_hash/payload、
// webhook_out_deliveries.payload 等）——避免慢 SQL/冲突错误日志把绑定值带出。
func storageDBLogger() gormLogger.Interface {
	return &ctxCancelAwareLogger{inner: gormx.NewDefaultLogger(gormx.WithRedactColumns(
		"password_hash", "salt", "token_hash", "token", "write_token", "secret",
		"key_hash", "payload",
	)).LogMode(gormLogger.Warn)}
}

// Open 打开数据库并自动迁移。DSN 路由（v5.4.8 三态）：postgres://|postgresql://
// 前缀 → PostgreSQL；"mysql://" 前缀或含 "@tcp("（go-sql-driver 形态）→ MySQL；
// 否则 SQLite——不做子串 "mysql" 判断：路径含 mysql 的 SQLite 文件会误判。
func Open(dsn string) (*Store, error) {
	s := &Store{secrets: loadSecretBoxFromEnv()}
	if strings.HasPrefix(strings.ToLower(dsn), "postgres://") || strings.HasPrefix(strings.ToLower(dsn), "postgresql://") {
		// gormx v0.18+ postgresdrv：构造期 DSN fail-fast（空 host/非法 port 不拨号）
		// + 有界 Ping 探活与失败回收连接池；池参数显式覆盖为 100/2/1h（保持单库
		// idle 上限 2，避免多测试库并存打满 CI PostgreSQL max_connections）。
		db, err := postgresdrv.Open(dsn,
			gormx.WithLogger(storageDBLogger()),
			gormx.WithConnectionPool(100, 2, time.Hour),
		)
		if err != nil {
			return nil, fmt.Errorf("storage: 打开 postgres 失败: %w", err)
		}
		sqlDB, _ := db.DB()
		s.db, s.dialect = db, DialectPostgres
		// R3 收编：PG 形态租约切 oagentkit/queue/pglease（DB 时钟 + fencing
		// token 单调代际，agentkit_lease 表）；装配期建表失败 fail-fast——
		// 租约面坏了，多副本控制面（迁移锁/选主/ensure 单飞）失去互斥保护。
		pgl := pglease.NewPGLeaseStore(sqlDB)
		if err := migratePGLease(pgl); err != nil {
			return nil, fmt.Errorf("storage: 初始化 pglease 失败: %w", err)
		}
		s.pgLease = pgl
	} else if strings.HasPrefix(strings.ToLower(dsn), "mysql://") || strings.Contains(dsn, "@tcp(") {
		// mysql:// 是便利前缀（go-sql-driver 不认识），大小写不敏感剥离
		if len(dsn) >= 8 && strings.EqualFold(dsn[:8], "mysql://") {
			dsn = dsn[8:]
		}
		// gormx v0.18+ OpenMySQLDSN：构造期 DSN fail-fast（空 host/非法 port 不拨号）
		// + 有界 Ping 探活与失败回收连接池；池参数显式覆盖为 100/2/1h。
		db, err := gormx.OpenMySQLDSN(dsn,
			gormx.WithLogger(storageDBLogger()),
			gormx.WithConnectionPool(100, 2, time.Hour),
		)
		if err != nil {
			return nil, fmt.Errorf("storage: 打开 mysql 失败: %w", err)
		}
		s.db, s.dialect = db, DialectMySQL
	} else {
		// 纯 Go 驱动（modernc.org/sqlite，经 internal/sqlitex dialector）；缺省注入
		// busy_timeout + WAL + synchronous=NORMAL
		// （§5.2 并发注意）。WAL 缺省 synchronous=FULL，每次提交都 fsync——SD 卡
		// 部署上 leader_leases 心跳 UPDATE 实测 200ms~1.1s 尖刺（10s 一次的选主
		// 续租都能踩）。NORMAL 在 WAL 下应用崩溃不丢已提交事务，仅 OS/断电崩溃
		// 可能丢最后一批事务——对租约/任务元数据是正确取舍。
		// DSN 已带 query 时以 & 追加（v3.9.1：此前含 ? 的 DSN 会静默丢失
		// busy_timeout/WAL，并发写行为与默认路径漂移）。
		if strings.Contains(dsn, "?") {
			dsn += "&_pragma=busy_timeout(10000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)"
		} else {
			dsn += "?_pragma=busy_timeout(10000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)"
		}
		// WAL 下读写可并发（单写多读），连接数 1 会让大查询/大 DELETE 队头阻塞
		// 心跳读，错过 stale 判定窗口触发误重置双跑（深挖修复）。写-写竞争由
		// 进程内 writeMu + busy_timeout(10s) 兜底；幂等/去重正确性来自唯一索引
		// 与事务，不依赖连接数=1。池走 gormx.Open 统一配置面（4/4，不设连接
		// 寿命——单文件单连接，文件替换由 OS 语义保证一致性）。
		db, err := gormx.Open(sqlitex.Open(dsn),
			gormx.WithLogger(storageDBLogger()),
			gormx.WithConnectionPool(4, 4, 0),
		)
		if err != nil {
			return nil, fmt.Errorf("storage: 打开 sqlite 失败: %w", err)
		}
		s.db, s.dialect = db, DialectSQLite
	}
	// OTel 追踪插件（可选）：挂在 AutoMigrate 之前——迁移查询也留 span。
	if gormPlugin != nil {
		if uerr := s.db.Use(gormPlugin); uerr != nil {
			return nil, fmt.Errorf("storage: 挂载 gorm 插件失败: %w", uerr)
		}
	}
	// 租户回调（#87）：谓词注入/回填挂在一切查询之前——含迁移期的存储访问。
	if err := registerTenantCallbacks(s.db); err != nil {
		return nil, err
	}
	ctx := context.Background()
	mode, err := MigrateMode()
	if err != nil {
		return nil, err
	}
	if mode == "verify" {
		// #29 只校验不迁移（Migration Job 拆分的副本侧形态）：缺失 fail-closed。
		if err := s.verifySchemaReady(ctx); err != nil {
			return nil, err
		}
		return s, nil
	}
	// ""（缺省）与 "job" 同走启动期迁移（job 的进程退出判定在 main）。
	if err := s.migrateSchema(ctx); err != nil {
		return nil, err
	}
	if err := s.migrateData(ctx); err != nil {
		return nil, err
	}
	return s, nil
}

// migrateSchema schema 迁移（AutoMigrate + MySQL LONGTEXT 升级），pg/MySQL 下
// 纳入迁移租约串行执行（P0-04，#5）：多副本并发首启时各副本并发 DDL（加列/
// 加索引）在 MySQL 可能死锁或索引名冲突。租约时序——
//  1. 先单表 AutoMigrate(LeaderLease)：租约机制的载体表必须先存在；CREATE
//     TABLE IF NOT EXISTS 并发安全（pg 行锁串行 / MySQL 原子 DDL / SQLite 文件锁），
//     相比全表 AutoMigrate 的并发窗口缩小到单语句。
//  2. 抢迁移租约（key=schema_migration:automigrate，holder=实例唯一）：拿不到 =
//     他副本正在迁移，让位轮询等待（2s 间隔，上界 TTL+2min）——多副本首启在此
//     串行化，后续副本 AutoMigrate 无变更零成本。超时 fail-closed 拒绝启动
//     （带并发 DDL 风险的带病启动比启动失败更危险）。
//  3. 持锁执行全表 AutoMigrate + LONGTEXT 升级，完成后释放。
//
// SQLite 单文件单写者无并发首启问题，直接执行（与 EnsureSameSHAGuard 同理）。
func (s *Store) migrateSchema(ctx context.Context) error { return migrateSchema(s, ctx) }

// warnInFlightGuard 在飞唯一防线建立（v6.8.0 P1-03，#8 三方言）+ 告警面：在迁移
// 租约内执行（建索引/加列是 DDL，多副本必须串行）。失败语义沿 v3.9.1 决策——
// 真实执行错误与历史在飞重复均只告警不阻断启动（防线退化为事务内检查，数据
// 收敛后重启自愈）。
//
// v6.12 P1（外部评估实锤）：默认告警降级，但 ARGUS_STRICT_GUARDS=1（生产严格
// 模式）时防线缺失拒绝启动（fail-closed）；InFlightGuardActive 供 /readyz
// 在严格模式下对防线存在性做启动后复核。
func (s *Store) warnInFlightGuard() error { return warnInFlightGuard(s) }

// InFlightGuardActive 防线存在性（v6.12 readyz 探针用；未跑过 EnsureInFlightGuard
// 时为 false——storage.Open 必跑，正常启动后即为真实值）。
func (s *Store) InFlightGuardActive() bool { return inFlightGuardActive(s) }

// ensureLeaseTable 租约载体表引导（P0-04）：GORM AutoMigrate 的 check-then-create
// 在两副本并发首启时撞数据库 catalog（MySQL 1050 table already exists / PG
// pg_type_typname_nsp_index 23505，CI 双方言矩阵实锤）——改 Migrator 判定 +
// 原生 CREATE TABLE IF NOT EXISTS（服务端幂等），DDL 竞态失败再复核一次表存在
// （他副本先建成功 = 本次放行，类型对齐全量 AutoMigrate 兜）。
func (s *Store) ensureLeaseTable() error { return ensureLeaseTable(s) }

// DBCopyModels 全部可迁移表模型（autoMigrateModels + 原生 DDL 副作用闸两表），
// 供 dbcopy 单源复用，避免新增表后迁移工具静默漏表。
func DBCopyModels() []any {
	models := autoMigrateModels()
	out := make([]any, 0, len(models)+2)
	out = append(out, models...)
	out = append(out, &sideEffectRow{}, &sideEffectFenceRow{})
	return out
}

// autoMigrateModels 全表模型清单（autoMigrateAll 建表与 verifySchemaReady
// 只读复核共用单源——新增表登记此处，两面自动同步，防「Job 建了表但 verify
// 不认」的漂移）。
func autoMigrateModels() []any {
	return []any{&Task{}, &FindingPrint{}, &PrintAlias{}, &ReviewTarget{}, &LeaderLease{},
		&QASession{}, &PatternSignal{}, &SchemaMigration{}, &CommentDelivery{}, &RepoSetting{},
		&OutboxEvent{}, &UsageEvent{}, &BudgetReservation{}, &FPCaseBucket{},
		&SideEffectReleaseAudit{}, &TenantRepo{}, &ShareRevocation{}, &MergeOp{}, &FixApprovalTicket{}, &User{}, &Invite{}, &Session{},
		// 追平业界新增面（报告 §3.3 G4 / §4 D4）。
		&WebhookSubscription{}, &WebhookOutDelivery{}, &WebhookInboundPayload{},
		// G11 控制面审计查询面。
		&ControlPlaneAudit{},
		// v8.11.0 平台账户管理面（/platforms CRUD）；v9.7.0 起实例级。
		&PlatformAccount{},
		// v9.7.0 租户平台准入（显式开关 + 启用基线快照）。
		&TenantPlatformOverride{}, &PlatformEnableBaseline{},
		// v9.4.0 /agents 能力开关覆盖层（装配 ∧ 覆盖叠加生效）。
		&PluginOverride{},
		// #143 登录防爆破共享计数态（跨副本/重启一致）。
		&LoginGuard{},
		// v12.0.0 ReviewBot 注册/版本/绑定（V12-a；bot 配置校验在 internal/bot）。
		&ReviewBot{}, &ReviewBotVersion{}, &ReviewBotBinding{},
		// V13-a Review Workflow（工作副本/版本/仓库绑定）。
		&ReviewWorkflow{}, &ReviewWorkflowVersion{}, &ReviewWorkflowBinding{},
		// V13.3 HarnessProfile（执行画像工作副本/版本；消费在 runner）。
		&HarnessProfile{}, &HarnessProfileVersion{},
		// #16 后半 ReviewPolicy（审查策略工作副本/版本快照/仓库绑定；消费在 service/runner）。
		&ReviewPolicy{}, &ReviewPolicyVersion{}, &ReviewPolicyBinding{},
		// V14-a 分布式执行平面：任务执行租约（领取授租 + 心跳续约 + epoch 围栏）。
		&ExecLease{},
		// V14-d 执行事件持久化（断连/换副本/重启补读；#348）。
		&ExecEvent{},
		// 企业 SSO 一次性状态/换票票据（跨副本共享，多副本登录必需）。
		&SSOEphemeral{},
		// V15 误报反馈账本（#350；人工标注入库，供 Bot 评测/风险路由消费）。
		&FindingFeedback{}}
}

// autoMigrateAll 全表 AutoMigrate + MySQL LONGTEXT 升级（迁移租约内执行）。
func (s *Store) autoMigrateAll() error { return autoMigrateAll(s) }

// oneTimeMigration 一次性数据回写条目（migrateData 执行与 verifySchemaReady
// 哨兵复核共用单源——新增回写迁移登记此处，两面自动同步）。
type oneTimeMigration struct {
	version string
	desc    string
	fn      func(ctx context.Context) (int, error)
}

// oneTimeMigrations 全部一次性回写迁移清单。
func (s *Store) oneTimeMigrations() []oneTimeMigration { return oneTimeMigrations(s) }

// migrateData 一次性数据回写迁移（P0-01，#2 fail-closed 化）：关键回写迁移
// 失败默认中止启动——半迁移态库继续服务会让存量行按旧形态被下游混读
// （alias_fp 全局主键 → PR 域复合主键切换期间），根因性失败（方言差异/权限
// 不足）也会陷入「启动重试-失败-告警」循环白烧全表扫描。显式 env 逃生门
// ARGUS_MIGRATION_FAIL_OPEN=1 降级回告警继续（可用性优先的显式选择，留痕告警、
// 下次启动重试）。生产库升级拆独立 Migration Job 执行（#29：ARGUS_MIGRATE_MODE
// =job 形态 + deploy/k8s43/90-migration-job.yaml）。
func (s *Store) migrateData(ctx context.Context) error { return migrateData(s, ctx) }

// runOneTimeMigration 单笔一次性迁移的哨兵执行 + fail-closed 语义收口
// （v3.7.0 起由 SchemaMigration 哨兵门控：成功一次后不再每次启动全表扫）。
func (s *Store) runOneTimeMigration(ctx context.Context, version, desc string, fn func(ctx context.Context) (int, error)) error {
	return runOneTimeMigration(s, ctx, version, desc, fn)
}

// migrationFailOpen 迁移失败逃生门（P0-01）：仅显式 env=1 才降级 warn-only，
// 缺省 fail-closed——生产静默 fail-open 是半迁移态带病服务的根。
func migrationFailOpen() bool {
	return os.Getenv("ARGUS_MIGRATION_FAIL_OPEN") == "1"
}

// longtextColumns MySQL 下需要 LONGTEXT 的大文本列。GORM `type:text` 在 MySQL 生成
// TEXT（64KB 上限）：大报告/调试产物写入失败 → 任务卡 running → 重启重置重跑 →
// 再失败，每次重启白烧一遍 LLM。AutoMigrate 之后幂等升级。
var longtextColumns = map[string][]string{
	"tasks":                    {"report", "result_json", "fail_reason", "artifacts_json", "debug_json"},
	"finding_prints":           {"comment"},
	"review_bot_versions":      {"config_json"},
	"review_workflows":         {"config_json"},
	"review_workflow_versions": {"config_json"},
}

func (s *Store) upgradeMySQLLongText() error { return upgradeMySQLLongText(s) }

// migratePGLease pglease 建表（agentkit_lease）。并发首启（多副本同时 Open）
// 时 PG 的 CREATE TABLE IF NOT EXISTS 仍可能撞 pg_type 唯一键（SQLSTATE
// 23505，PG 已知竞态）——按幂等 DDL 语义重试收敛；非重复键错误立即透传。
func migratePGLease(pgl *pglease.PGLeaseStore) error {
	var err error
	for i := 0; i < 5; i++ {
		if err = pgl.Migrate(context.Background()); err == nil {
			return nil
		}
		if !isRetryableLeaseMigrateErr(err) {
			return err
		}
		time.Sleep(100 * time.Millisecond)
	}
	return err
}

// isRetryableLeaseMigrateErr 判租约表迁移失败是否**可重试**。
//
// 两类可重试：
//   - 唯一键冲突（isDuplicateKeyErr）：数据重复，重试后幂等命中。
//   - **对象已存在**（isDuplicateObjectErr / PG 42710）：并发首启竞态——PG 的
//     CREATE TABLE IF NOT EXISTS 不原子，两个副本同时建表时后者撞在 PG 为表
//     自动创建的复合类型上（ERROR: type "agentkit_lease" already exists）
//     ⇒ 重试一次时表已存在 ⇒ IF NOT EXISTS 跳过 ⇒ 收敛成功。
func isRetryableLeaseMigrateErr(err error) bool {
	return isDuplicateKeyErr(err) || isDuplicateObjectErr(err)
}
