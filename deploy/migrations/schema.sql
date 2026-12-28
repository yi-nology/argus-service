-- Canonical MySQL 8.0 schema for Argus.
-- Generated from GORM AutoMigrate models in internal/storage/store.go.
-- Column sizes, types, and indexes mirror the gorm struct tags exactly.
--
-- LONGTEXT columns: GORM generates TEXT (64 KB) on MySQL for `type:text`.
-- This schema uses LONGTEXT directly for columns that the application
-- upgrades via upgradeMySQLLongText(), avoiding the ALTER TABLE on every startup.
--
-- Usage:
--   mysql -u root -p argus < schema.sql
--   (tables are created with IF NOT EXISTS for idempotency)
--
-- NOTE: schema.sql 仅作初始化参考；应用启动时 GORM AutoMigrate 会自动补齐
-- 缺失列/表，两机制可共存。

-- ============================================================
-- tasks — async review tasks (webhook / CLI / TaskAPI)
-- ============================================================
CREATE TABLE IF NOT EXISTS `tasks` (
    `tenant_id`  VARCHAR(64)  NOT NULL DEFAULT 'default',
    `id`                 VARCHAR(40)   NOT NULL,
    `kind`               VARCHAR(32)   NOT NULL,
    `platform`           VARCHAR(16)   NOT NULL,
    `owner`              VARCHAR(128)  NOT NULL,
    `repo`               VARCHAR(128)  NOT NULL,
    `number`             VARCHAR(16)   NOT NULL,
    `head_sha`           VARCHAR(64)   DEFAULT NULL,
    `event_type`         VARCHAR(32)   DEFAULT NULL,
    `event_id`           VARCHAR(128)  DEFAULT NULL,
    `status`             VARCHAR(16)   NOT NULL DEFAULT 'pending',
    `verdict`            VARCHAR(32)   DEFAULT NULL,
    `report`             LONGTEXT,
    `result_json`        LONGTEXT,
    `fail_reason`        LONGTEXT,
    `tokens_used`        INT           NOT NULL DEFAULT 0,
    `reply_state`        VARCHAR(16)   NOT NULL DEFAULT '',
    `silenced_floor`     INT           NOT NULL DEFAULT 0,
    `silenced_cap`       INT           NOT NULL DEFAULT 0,
    `summary_comment_id` BIGINT        NOT NULL DEFAULT 0,
    `artifacts_json`     LONGTEXT,
    `debug_json`         LONGTEXT,
    `runner_id`          VARCHAR(64)   DEFAULT NULL,
    `heartbeat_at`       DATETIME(3)   DEFAULT NULL,
    `exec_epoch`         BIGINT        NOT NULL DEFAULT 0,
    `attempt`            INT           NOT NULL DEFAULT 0,
    `next_retry_at`      DATETIME(3)   DEFAULT NULL,
    `created_at`         DATETIME(3)   DEFAULT NULL,
    `updated_at`         DATETIME(3)   DEFAULT NULL,
    `started_at`         DATETIME(3)   DEFAULT NULL,
    `finished_at`        DATETIME(3)   DEFAULT NULL,
    PRIMARY KEY (`id`),
    UNIQUE INDEX `idx_tasks_event_id` (`tenant_id`, `event_id`),
    INDEX `idx_tasks_status` (`status`),
    INDEX `idx_tasks_runner_id` (`runner_id`),
    INDEX `idx_tasks_head_sha` (`head_sha`),
    INDEX `idx_tasks_created_at` (`created_at`),
    INDEX `idx_tasks_platform_owner_repo_number` (`platform`, `owner`, `repo`, `number`),
    INDEX `idx_tasks_budget` (`platform`, `owner`, `repo`, `status`, `created_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- ============================================================
-- finding_prints — cross-round finding fingerprints
-- ============================================================
CREATE TABLE IF NOT EXISTS `finding_prints` (
    `tenant_id`  VARCHAR(64)  NOT NULL DEFAULT 'default',
    `id`            BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `platform`      VARCHAR(16)     NOT NULL,
    `owner`         VARCHAR(128)    NOT NULL,
    `repo`          VARCHAR(128)    NOT NULL,
    `number`        VARCHAR(16)     NOT NULL,
    `print`         VARCHAR(80)     NOT NULL,
    `file`          VARCHAR(512)    DEFAULT NULL,
    `line`          INT             NOT NULL DEFAULT 0,
    `severity`      VARCHAR(16)     DEFAULT NULL,
    `comment`       LONGTEXT,
    `status`        VARCHAR(16)     NOT NULL DEFAULT 'open',
    `plugin`        VARCHAR(64)     DEFAULT NULL,
    `first_task_id` VARCHAR(40)     DEFAULT NULL,
    `last_task_id`  VARCHAR(40)     DEFAULT NULL,
    `times_seen`    INT             NOT NULL DEFAULT 0,
    `regret_count`  INT             NOT NULL DEFAULT 0,
    `first_seen_at` DATETIME(3)     DEFAULT NULL,
    `last_seen_at`  DATETIME(3)     DEFAULT NULL,
    `created_at`    DATETIME(3)     DEFAULT NULL,
    `updated_at`    DATETIME(3)     DEFAULT NULL,
    PRIMARY KEY (`id`),
    UNIQUE INDEX `idx_print` (`tenant_id`, `platform`, `owner`, `repo`, `number`, `print`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- ============================================================
-- pattern_signals — repo-level review pattern trust history
-- (regret learning loop; see docs/design/review-closed-loop-design.md)
-- ============================================================
CREATE TABLE IF NOT EXISTS `pattern_signals` (
    `tenant_id`  VARCHAR(64)  NOT NULL DEFAULT 'default',
    `id`            BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `platform`      VARCHAR(16)     NOT NULL,
    `owner`         VARCHAR(128)    NOT NULL,
    `repo`          VARCHAR(128)    NOT NULL,
    `plugin`        VARCHAR(64)     NOT NULL,
    `pattern_key`   VARCHAR(32)     NOT NULL,
    `pattern_text`  VARCHAR(255)    DEFAULT NULL,
    `posted`        INT             NOT NULL DEFAULT 0,
    `regret`        INT             NOT NULL DEFAULT 0,
    `suppress`      INT             NOT NULL DEFAULT 0,
    `restore`       INT             NOT NULL DEFAULT 0,
    `first_seen_at` DATETIME(3)     DEFAULT NULL,
    `last_seen_at`  DATETIME(3)     DEFAULT NULL,
    `created_at`    DATETIME(3)     DEFAULT NULL,
    `updated_at`    DATETIME(3)     DEFAULT NULL,
    PRIMARY KEY (`id`),
    UNIQUE INDEX `idx_pattern` (`tenant_id`, `platform`, `owner`, `repo`, `plugin`, `pattern_key`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- ============================================================
-- review_targets — per-PR summary comment + last head SHA tracking
-- ============================================================
CREATE TABLE IF NOT EXISTS `review_targets` (
    `tenant_id`  VARCHAR(64)  NOT NULL DEFAULT 'default',
    `id`                     BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `platform`               VARCHAR(16)     NOT NULL,
    `owner`                  VARCHAR(128)    NOT NULL,
    `repo`                   VARCHAR(128)    NOT NULL,
    `number`                 VARCHAR(16)     NOT NULL,
    `last_summary_comment_id` BIGINT         NOT NULL DEFAULT 0,
    `known_comment_ids`      VARCHAR(256)    DEFAULT NULL,
    `last_head_sha`          VARCHAR(64)     DEFAULT NULL,
    `created_at`             DATETIME(3)     DEFAULT NULL,
    `updated_at`             DATETIME(3)     DEFAULT NULL,
    PRIMARY KEY (`id`),
    UNIQUE INDEX `idx_target` (`tenant_id`, `platform`, `owner`, `repo`, `number`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- ============================================================
-- print_aliases — fingerprint short-code / wording-drift aliases
-- (alias_fp of a new wording → print_fp of the canonical entry;
-- near-duplicate merge layer, see internal/storage/printalias.go)
-- ============================================================
CREATE TABLE IF NOT EXISTS `print_aliases` (
    `tenant_id`  VARCHAR(64)  NOT NULL DEFAULT 'default',
    `platform`   VARCHAR(16)  NOT NULL,
    `owner`      VARCHAR(128) NOT NULL,
    `repo`       VARCHAR(128) NOT NULL,
    `number`     VARCHAR(16)  NOT NULL,
    `alias_fp`   VARCHAR(64)  NOT NULL,
    `print_fp`   VARCHAR(64)  DEFAULT NULL,
    `updated_at` DATETIME(3)  DEFAULT NULL,
    PRIMARY KEY (`tenant_id`, `platform`, `owner`, `repo`, `number`, `alias_fp`),
    INDEX `idx_print_aliases_print_fp` (`print_fp`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- ============================================================
-- leader_leases — singleton leader election leases (multi-replica)
-- ============================================================
CREATE TABLE IF NOT EXISTS `leader_leases` (
    `lease_key`  VARCHAR(128) NOT NULL,
    `holder`     VARCHAR(128) DEFAULT NULL,
    `expires_at` DATETIME(3)  DEFAULT NULL,
    `updated_at` DATETIME(3)  DEFAULT NULL,
    PRIMARY KEY (`lease_key`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- ============================================================
-- qa_sessions — persisted Q&A conversation history per session key
-- (history_json is a LONGTEXT big-text column)
-- ============================================================
CREATE TABLE IF NOT EXISTS `qa_sessions` (
    `tenant_id`    VARCHAR(64)  NOT NULL DEFAULT 'default',
    `session_key`  VARCHAR(160) NOT NULL,
    `history_json` LONGTEXT,
    `summary`      LONGTEXT,
    `updated_at`   DATETIME(3)  DEFAULT NULL,
    PRIMARY KEY (`tenant_id`, `session_key`),
    INDEX `idx_qa_sessions_updated_at` (`updated_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- ============================================================
-- schema_migrations — applied data-migration sentinels
-- (e.g. fingerprint_v2; gates one-shot migrations on startup)
-- ============================================================
CREATE TABLE IF NOT EXISTS `schema_migrations` (
    `version`    VARCHAR(64) NOT NULL,
    `applied_at` DATETIME(3) DEFAULT NULL,
    PRIMARY KEY (`version`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- ============================================================
-- comment_deliveries — platform delivery idempotency for the
-- comment pipeline (dedupe re-delivered webhook events)
-- ============================================================
CREATE TABLE IF NOT EXISTS `comment_deliveries` (
    `tenant_id`  VARCHAR(64)  NOT NULL DEFAULT 'default',
    `delivery_id` VARCHAR(128) NOT NULL,
    `seen_at`     DATETIME(3)  DEFAULT NULL,
    PRIMARY KEY (`tenant_id`, `delivery_id`),
    INDEX `idx_comment_deliveries_seen_at` (`seen_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- ============================================================
-- repo_settings —— 服务侧按仓配置（v3.187.0，Phase1⑤ 补齐）
-- ============================================================
CREATE TABLE IF NOT EXISTS `repo_settings` (
    `tenant_id`  VARCHAR(64)  NOT NULL DEFAULT 'default',
    `platform`      VARCHAR(16)   NOT NULL,
    `owner`         VARCHAR(128)  NOT NULL,
    `repo`          VARCHAR(128)  NOT NULL,
    `settings_json` TEXT          NOT NULL,
    `updated_by`    VARCHAR(64)   DEFAULT NULL,
    `updated_at`    DATETIME(3)   DEFAULT NULL,
    PRIMARY KEY (`tenant_id`, `platform`, `owner`, `repo`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- ============================================================
-- event_outbox —— 进度事件 outbox（at-most-once 投递，Phase1⑤ 补齐）
-- ============================================================
CREATE TABLE IF NOT EXISTS `event_outbox` (
    `tenant_id`  VARCHAR(64)  NOT NULL DEFAULT 'default',
    `id`         BIGINT       NOT NULL AUTO_INCREMENT,
    `event_id`   VARCHAR(64)  DEFAULT NULL,
    `body`       TEXT,
    `platform`   VARCHAR(16)  DEFAULT NULL,
    `owner`      VARCHAR(128) DEFAULT NULL,
    `repo`       VARCHAR(128) DEFAULT NULL,
    `type`       VARCHAR(32)  DEFAULT NULL,
    `instance_id` VARCHAR(64) DEFAULT NULL,
    `created_at` DATETIME(3)  DEFAULT NULL,
    PRIMARY KEY (`id`),
    INDEX `idx_event_outbox_event_id` (`event_id`),
    INDEX `idx_event_outbox_instance_id` (`instance_id`),
    INDEX `idx_event_outbox_created_at` (`created_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- ============================================================
-- usage_events —— 逐调用实销账本（#32，Phase1⑤ 补齐）
-- ============================================================
CREATE TABLE IF NOT EXISTS `usage_events` (
    `tenant_id`  VARCHAR(64)  NOT NULL DEFAULT 'default',
    `id`             BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `task_id`        VARCHAR(40)  NOT NULL,
    `attempt_id`     VARCHAR(32)  DEFAULT NULL,
    `invocation_id`  VARCHAR(80)  NOT NULL,
    `platform`       VARCHAR(16)  NOT NULL,
    `owner`          VARCHAR(128) NOT NULL,
    `repo`           VARCHAR(128) NOT NULL,
    `provider`       VARCHAR(64)  DEFAULT NULL,
    `model`          VARCHAR(128) DEFAULT NULL,
    `input_tokens`   INT          NOT NULL DEFAULT 0,
    `output_tokens`  INT          NOT NULL DEFAULT 0,
    `cached_tokens`  INT          NOT NULL DEFAULT 0,
    `estimated_cost` DOUBLE       NOT NULL DEFAULT 0,
    `status`         VARCHAR(16)  NOT NULL DEFAULT 'settled',
    `occurred_at`    DATETIME(3)  NOT NULL,
    `created_at`     DATETIME(3)  DEFAULT NULL,
    `updated_at`     DATETIME(3)  DEFAULT NULL,
    PRIMARY KEY (`id`),
    UNIQUE INDEX `idx_ue_inv` (`tenant_id`, `invocation_id`),
    INDEX `idx_ue_task` (`task_id`),
    INDEX `idx_ue_budget` (`platform`, `owner`, `repo`, `status`, `occurred_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- ============================================================
-- budget_reservations —— 执行前预算预留（#32，Phase1⑤ 补齐）
-- ============================================================
CREATE TABLE IF NOT EXISTS `budget_reservations` (
    `tenant_id`  VARCHAR(64)  NOT NULL DEFAULT 'default',
    `id`         BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `task_id`    VARCHAR(40)  NOT NULL,
    `attempt_id` VARCHAR(32)  DEFAULT NULL,
    `platform`   VARCHAR(16)  NOT NULL,
    `owner`      VARCHAR(128) NOT NULL,
    `repo`       VARCHAR(128) NOT NULL,
    `tokens`     INT          NOT NULL DEFAULT 0,
    `status`     VARCHAR(16)  NOT NULL DEFAULT 'reserved',
    `expires_at` DATETIME(3)  DEFAULT NULL,
    `created_at` DATETIME(3)  DEFAULT NULL,
    `updated_at` DATETIME(3)  DEFAULT NULL,
    PRIMARY KEY (`id`),
    UNIQUE INDEX `idx_bres_task` (`tenant_id`, `task_id`),
    INDEX `idx_bres_repo` (`platform`, `owner`, `repo`),
    INDEX `idx_budget_reservations_status` (`status`),
    INDEX `idx_budget_reservations_expires_at` (`expires_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- ============================================================
-- fp_case_buckets —— 组织级误报判例桶（批 E，仓无关 Pattern 投影）
-- ============================================================
CREATE TABLE IF NOT EXISTS `fp_case_buckets` (
    `tenant_id`  VARCHAR(64)  NOT NULL DEFAULT 'default',
    `id`           BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `pattern`      VARCHAR(64)  NOT NULL,
    `kind`         VARCHAR(64)  DEFAULT NULL,
    `org`          VARCHAR(128) DEFAULT NULL,
    `sample_repo`  VARCHAR(256) DEFAULT NULL,
    `sample_print` VARCHAR(80)  DEFAULT NULL,
    `comment`      TEXT,
    `hit_count`    INT          NOT NULL DEFAULT 0,
    `status`       VARCHAR(16)  NOT NULL DEFAULT 'candidate',
    `created_at`   DATETIME(3)  DEFAULT NULL,
    `updated_at`   DATETIME(3)  DEFAULT NULL,
    PRIMARY KEY (`id`),
    UNIQUE INDEX `idx_fp_case_buckets_pattern` (`tenant_id`, `pattern`),
    INDEX `idx_fp_case_buckets_org` (`org`),
    INDEX `idx_fp_case_buckets_status` (`status`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- ============================================================
-- side_effect_release_audits —— 强制释放租约的持久化审计（#64，Phase1⑤ 补齐）
-- 审计行与释放同事务落库（释放发生则审计必在）；dry-run 不落行。
-- ============================================================
CREATE TABLE IF NOT EXISTS `side_effect_release_audits` (
    `tenant_id`  VARCHAR(64)  NOT NULL DEFAULT 'default',
    `id`               BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `resource`         VARCHAR(255) NOT NULL,
    `holder`           VARCHAR(64)  DEFAULT NULL,
    `fence`            BIGINT       NOT NULL DEFAULT 0,
    `cleared_actions`  BIGINT       NOT NULL DEFAULT 0,
    `marked_uncertain` BIGINT       NOT NULL DEFAULT 0,
    `operator_fp`      VARCHAR(16)  DEFAULT NULL,
    `reason`           TEXT,
    `created_at`       DATETIME(3)  DEFAULT NULL,
    PRIMARY KEY (`id`),
    INDEX `idx_side_effect_release_audits_created` (`created_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- ============================================================
-- control_plane_audits —— G11 控制面审计持久化（全动作旁路面）
-- 结构化日志之外的可检索审计行（best-effort 写入，不阻断业务）；
-- 查询面 GET /audit。与 side_effect_release_audits 的分工见 storage 注释。
-- ============================================================
CREATE TABLE IF NOT EXISTS `control_plane_audits` (
    `tenant_id`   VARCHAR(64)  NOT NULL DEFAULT 'default',
    `id`          BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `action`      VARCHAR(64)  NOT NULL,
    `detail`      TEXT,
    `operator_fp` VARCHAR(16)  DEFAULT NULL,
    `created_at`  DATETIME(3)  DEFAULT NULL,
    PRIMARY KEY (`id`),
    INDEX `idx_control_plane_audits_tenant` (`tenant_id`),
    INDEX `idx_control_plane_audits_action` (`action`),
    INDEX `idx_control_plane_audits_created` (`created_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- ============================================================
-- tenant_repos —— 仓库坐标 → 租户归属映射（#82/#103，多租户地基）
-- webhook 入站无 Bearer，租户归属从坐标反查；无映射 = default 租户。
-- 映射行由控制面 admin API 维护；一仓一租户（PK=坐标，登记即独占）。
-- ============================================================
CREATE TABLE IF NOT EXISTS `tenant_repos` (
    `tenant_id`  VARCHAR(64)  NOT NULL DEFAULT 'default',
    `platform`   VARCHAR(16)  NOT NULL,
    `owner`      VARCHAR(128) NOT NULL,
    `repo`       VARCHAR(128) NOT NULL,
    `created_at` DATETIME(3)  DEFAULT NULL,
    `updated_at` DATETIME(3)  DEFAULT NULL,
    PRIMARY KEY (`platform`, `owner`, `repo`),
    INDEX `idx_tenant_repos_tenant` (`tenant_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- ============================================================
-- share_revocations —— share 令牌撤销清单（#91）
-- 令牌无状态长存活（MR 评论设计约束），撤销走服务端拒绝清单——校验侧
-- 一次索引查命中即拒。subject = 任务 ID 或 "platform:owner/repo"。
-- ============================================================
CREATE TABLE IF NOT EXISTS `share_revocations` (
    `subject`    VARCHAR(255) NOT NULL,
    `reason`     VARCHAR(512) DEFAULT NULL,
    `revoked_by` VARCHAR(64)  DEFAULT NULL,
    `created_at` DATETIME(3)  DEFAULT NULL,
    PRIMARY KEY (`subject`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- ============================================================
-- merge_operations —— 受控合并候选/执行记录（T2 合并资格门）
-- preview 建 pending 绑定 expected_remote_head；confirm 经副作用闸
-- at-most-once 执行 MergeCR；uncertain 由读回对账定案。
-- ============================================================
CREATE TABLE IF NOT EXISTS `merge_operations` (
    `tenant_id`            VARCHAR(64)  NOT NULL DEFAULT 'default',
    `id`                   VARCHAR(40)  NOT NULL,
    `platform`             VARCHAR(16)  NOT NULL,
    `owner`                VARCHAR(128) NOT NULL,
    `repo`                 VARCHAR(128) NOT NULL,
    `number`               VARCHAR(16)  NOT NULL,
    `expected_remote_head` VARCHAR(64)  NOT NULL,
    `status`               VARCHAR(16)  NOT NULL DEFAULT 'pending',
    `gate_json`            LONGTEXT,
    `effect_key`           VARCHAR(255) NOT NULL,
    `result_json`          LONGTEXT,
    `reason`               TEXT,
    `confirmed_by_fp`      VARCHAR(32)  DEFAULT NULL,
    `created_at`           DATETIME(3)  DEFAULT NULL,
    `updated_at`           DATETIME(3)  DEFAULT NULL,
    `confirmed_at`         DATETIME(3)  DEFAULT NULL,
    `finished_at`          DATETIME(3)  DEFAULT NULL,
    PRIMARY KEY (`id`),
    UNIQUE INDEX `idx_merge_operations_effect_key` (`effect_key`),
    INDEX `idx_merge_operations_pr` (`platform`, `owner`, `repo`, `number`),
    INDEX `idx_merge_operations_status` (`status`),
    INDEX `idx_merge_operations_created_at` (`created_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- ============================================================
-- fix_approval_tickets —— 高危修复审批票（T3）
-- critical/high 意见按 (PR, fp, head) 建票；approved 才放行修复。
-- 新 head 重建票，旧 pending → stale。
-- ============================================================
CREATE TABLE IF NOT EXISTS `fix_approval_tickets` (
    `tenant_id`      VARCHAR(64)  NOT NULL DEFAULT 'default',
    `id`             VARCHAR(40)  NOT NULL,
    `platform`       VARCHAR(16)  NOT NULL,
    `owner`          VARCHAR(128) NOT NULL,
    `repo`           VARCHAR(128) NOT NULL,
    `number`         VARCHAR(16)  NOT NULL,
    `task_id`        VARCHAR(40)  DEFAULT NULL,
    `head_sha`       VARCHAR(64)  NOT NULL,
    `print`          VARCHAR(80)  NOT NULL,
    `file`           VARCHAR(512) DEFAULT NULL,
    `severity`       VARCHAR(16)  DEFAULT NULL,
    `comment`        TEXT,
    `status`         VARCHAR(16)  NOT NULL DEFAULT 'pending',
    `decided_by_fp`  VARCHAR(32)  DEFAULT NULL,
    `reason`         TEXT,
    `round`          VARCHAR(40)  DEFAULT NULL,
    `created_at`     DATETIME(3)  DEFAULT NULL,
    `updated_at`     DATETIME(3)  DEFAULT NULL,
    `decided_at`     DATETIME(3)  DEFAULT NULL,
    PRIMARY KEY (`id`),
    UNIQUE INDEX `idx_fix_approval_tickets_fp` (`tenant_id`,`platform`,`owner`,`repo`,`number`,`head_sha`,`print`),
    INDEX `idx_fix_approval_tickets_pr` (`platform`,`owner`,`repo`,`number`),
    INDEX `idx_fix_approval_tickets_head` (`head_sha`,`status`),
    INDEX `idx_fix_approval_tickets_status` (`status`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- ============================================================
-- users / invites / sessions —— 多用户最小集（T5）
-- 角色→scope：viewer=read operator=ci maintainer/admin=admin auditor=read
-- 邀请永不授予 admin（与 MergePilot 同纪律）；会话 token 只存哈希。
-- ============================================================
CREATE TABLE IF NOT EXISTS `users` (
    `tenant_id`     VARCHAR(64)  NOT NULL DEFAULT 'default',
    `id`            VARCHAR(40)  NOT NULL,
    `username`      VARCHAR(64)  NOT NULL,
    `role`          VARCHAR(16)  NOT NULL,
    `password_hash` VARCHAR(128) NOT NULL,
    `salt`          VARCHAR(32)  NOT NULL,
    `disabled`      TINYINT(1)   NOT NULL DEFAULT 0,
    `sso_issuer`    VARCHAR(255) NOT NULL DEFAULT '',
    `sso_subject`   VARCHAR(255) NOT NULL DEFAULT '',
    `created_at`    DATETIME(3)  DEFAULT NULL,
    `updated_at`    DATETIME(3)  DEFAULT NULL,
    PRIMARY KEY (`id`),
    UNIQUE INDEX `idx_users_name` (`tenant_id`,`username`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `invites` (
    `tenant_id`   VARCHAR(64)  NOT NULL DEFAULT 'default',
    `id`          VARCHAR(40)  NOT NULL,
    `role`        VARCHAR(16)  NOT NULL,
    `token_hash`  VARCHAR(64)  NOT NULL,
    `username`    VARCHAR(64)  DEFAULT NULL,
    `created_by`  VARCHAR(40)  DEFAULT NULL,
    `expires_at`  DATETIME(3)  DEFAULT NULL,
    `used_at`     DATETIME(3)  DEFAULT NULL,
    `used_by`     VARCHAR(40)  DEFAULT NULL,
    `created_at`  DATETIME(3)  DEFAULT NULL,
    PRIMARY KEY (`id`),
    UNIQUE INDEX `idx_invites_token` (`token_hash`),
    INDEX `idx_invites_expires` (`expires_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `sessions` (
    `tenant_id`   VARCHAR(64)  NOT NULL DEFAULT 'default',
    `id`          VARCHAR(40)  NOT NULL,
    `user_id`     VARCHAR(40)  NOT NULL,
    `token_hash`  VARCHAR(64)  NOT NULL,
    `role`        VARCHAR(16)  NOT NULL,
    `sso_refresh` LONGTEXT     DEFAULT NULL,
    `expires_at`  DATETIME(3)  DEFAULT NULL,
    `created_at`  DATETIME(3)  DEFAULT NULL,
    `revoked_at`  DATETIME(3)  DEFAULT NULL,
    PRIMARY KEY (`id`),
    UNIQUE INDEX `idx_sessions_token` (`token_hash`),
    INDEX `idx_sessions_user` (`user_id`),
    INDEX `idx_sessions_expires` (`expires_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- 追平业界新增面（报告 §3.3 G4 / §4 D4）：出站订阅、出站投递账本、入站载荷留痕。
CREATE TABLE IF NOT EXISTS `webhook_subscriptions` (
    `tenant_id`   VARCHAR(64)  NOT NULL DEFAULT 'default',
    `id`          VARCHAR(40)  NOT NULL,
    `name`        VARCHAR(128) DEFAULT NULL,
    `url`         VARCHAR(512) NOT NULL,
    `secret`      VARCHAR(128) DEFAULT NULL,
    `event_types` VARCHAR(255) NOT NULL DEFAULT '*',
    `status`      VARCHAR(16)  NOT NULL DEFAULT 'active',
    `created_by`  VARCHAR(64)  DEFAULT NULL,
    `created_at`  DATETIME(3)  DEFAULT NULL,
    `updated_at`  DATETIME(3)  DEFAULT NULL,
    PRIMARY KEY (`id`),
    INDEX `idx_webhook_subs_tenant` (`tenant_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `webhook_out_deliveries` (
    `tenant_id`       VARCHAR(64)  NOT NULL DEFAULT 'default',
    `id`              VARCHAR(40)  NOT NULL,
    `subscription_id` VARCHAR(40)  DEFAULT NULL,
    `event_key`       VARCHAR(128) NOT NULL,
    `event_type`      VARCHAR(48)  DEFAULT NULL,
    `payload`         TEXT         DEFAULT NULL,
    `status`          VARCHAR(16)  NOT NULL DEFAULT 'pending',
    `attempts`        INT          NOT NULL DEFAULT 0,
    `next_at`         DATETIME(3)  DEFAULT NULL,
    `last_error`      VARCHAR(512) DEFAULT NULL,
    `created_at`      DATETIME(3)  DEFAULT NULL,
    `updated_at`      DATETIME(3)  DEFAULT NULL,
    PRIMARY KEY (`id`),
    UNIQUE INDEX `idx_out_delivery` (`event_key`),
    INDEX `idx_webhook_out_sub` (`subscription_id`),
    INDEX `idx_webhook_out_next` (`next_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `webhook_inbound_payloads` (
    `tenant_id`    VARCHAR(64)  NOT NULL DEFAULT 'default',
    `id`           VARCHAR(40)  NOT NULL,
    `platform`     VARCHAR(16)  DEFAULT NULL,
    `event_id`     VARCHAR(128) DEFAULT NULL,
    `event_type`   VARCHAR(48)  DEFAULT NULL,
    `payload`      TEXT         DEFAULT NULL,
    `signature_ok` TINYINT(1)   NOT NULL DEFAULT 0,
    `task_id`      VARCHAR(40)  DEFAULT NULL,
    `outcome`      VARCHAR(32)  DEFAULT NULL,
    `reason`       VARCHAR(255) DEFAULT NULL,
    `replay_of`    VARCHAR(40)  DEFAULT NULL,
    `received_at`  DATETIME(3)  DEFAULT NULL,
    PRIMARY KEY (`id`),
    INDEX `idx_webhook_in_tenant` (`tenant_id`),
    INDEX `idx_webhook_in_platform` (`platform`),
    INDEX `idx_webhook_in_event` (`event_id`),
    INDEX `idx_webhook_in_task` (`task_id`),
    INDEX `idx_webhook_in_recv` (`received_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- ============================================================
-- platform_accounts —— 平台账户（v8.11.0 管理面；v9.7.0 起实例级）：
-- git 托管平台的实例地址与凭据配置。凭据 write-only（读接口只回 has_* 布尔）。
-- tenant_id 列保留为历史命名空间：canonical 行恒为 'default'，其它租户行
-- 不生效（回滚兼容）；存储层显式 WHERE tenant_id='default'。
-- ============================================================
CREATE TABLE IF NOT EXISTS `platform_accounts` (
    `tenant_id`         VARCHAR(64)   NOT NULL DEFAULT 'default',
    `key`               VARCHAR(32)   NOT NULL,
    `name`              VARCHAR(128)  NOT NULL,
    `type`              VARCHAR(32)   NOT NULL,
    `base_url`          VARCHAR(255)  DEFAULT NULL,
    `token`             VARCHAR(512)  DEFAULT NULL,
    `write_token`       VARCHAR(512)  DEFAULT NULL,
    `secret`            VARCHAR(255)  DEFAULT NULL,
    `token_style`       VARCHAR(16)   DEFAULT NULL,
    `skip_tls`          TINYINT(1)    NOT NULL DEFAULT 0,
    `is_default`        TINYINT(1)    NOT NULL DEFAULT 0,
    `last_test_at`      DATETIME(3)   DEFAULT NULL,
    `last_test_result`  VARCHAR(255)  DEFAULT NULL,
    `updated_by`        VARCHAR(64)   DEFAULT NULL,
    `updated_at`        DATETIME(3)   DEFAULT NULL,
    PRIMARY KEY (`tenant_id`, `key`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- ============================================================
-- tenant_platform_overrides —— 租户平台准入开关（v9.7.0）：缺行 = 走启用
-- 基线默认；profile 配了凭据的平台强制启用（不受本表约束）。
-- ============================================================
CREATE TABLE IF NOT EXISTS `tenant_platform_overrides` (
    `tenant_id`    VARCHAR(64) NOT NULL DEFAULT 'default',
    `platform_key` VARCHAR(32) NOT NULL,
    `enabled`      TINYINT(1)  NOT NULL DEFAULT 0,
    `updated_by`   VARCHAR(64) DEFAULT NULL,
    `updated_at`   DATETIME(3) DEFAULT NULL,
    PRIMARY KEY (`tenant_id`, `platform_key`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- ============================================================
-- platform_enable_baseline —— 平台启用基线快照（v9.7.0，实例级单行）：
-- 升级/首启时刻"已装配"平台集合——已装配默认开、之后新增平台默认关。
-- ============================================================
CREATE TABLE IF NOT EXISTS `platform_enable_baseline` (
    `id`             INT          NOT NULL,
    `platforms_json` TEXT         NOT NULL,
    `captured_at`    DATETIME(3)  DEFAULT NULL,
    PRIMARY KEY (`id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- ============================================================
-- plugin_overrides — /agents 能力开关覆盖层（装配 ∧ 覆盖叠加生效）
-- ============================================================
CREATE TABLE IF NOT EXISTS `plugin_overrides` (
    `plugin_name` VARCHAR(128) NOT NULL,
    `enabled`     TINYINT(1)   NOT NULL,
    `note`        VARCHAR(255) DEFAULT NULL,
    `updated_by`  VARCHAR(128) DEFAULT NULL,
    `updated_at`  DATETIME     DEFAULT NULL,
    PRIMARY KEY (`plugin_name`)
);

-- ============================================================
-- login_guards —— 登录防爆破共享计数态（#143）：跨副本/重启一致的
-- 失败计数与锁态（key = u:tenant:username 或 ip:addr）。
-- ============================================================
CREATE TABLE IF NOT EXISTS `login_guards` (
    `key`          VARCHAR(255) NOT NULL,
    `failures`     INT          NOT NULL DEFAULT 0,
    `first_at`     DATETIME     DEFAULT NULL,
    `locked_until` DATETIME     DEFAULT NULL,
    `updated_at`   DATETIME     DEFAULT NULL,
    PRIMARY KEY (`key`)
);

-- ============================================================
-- review_bots —— ReviewBot 工作副本（V12-a；可编辑，发布时快照）。
-- ============================================================
CREATE TABLE IF NOT EXISTS `review_bots` (
    `tenant_id`       VARCHAR(64)  NOT NULL DEFAULT 'default',
    `id`              VARCHAR(40)  NOT NULL,
    `slug`            VARCHAR(64)  NOT NULL,
    `name`            VARCHAR(128) NOT NULL,
    `description`     VARCHAR(512) DEFAULT NULL,
    `status`          VARCHAR(16)  NOT NULL DEFAULT 'draft',
    `role`            VARCHAR(32)  NOT NULL,
    `harness`         VARCHAR(128) NOT NULL,
    `execution_mode`  VARCHAR(16)  NOT NULL DEFAULT 'native',
    `gate_mode`       VARCHAR(16)  NOT NULL DEFAULT 'advisory',
    `instructions`    TEXT,
    `skill_refs_json` TEXT,
    `triggers_json`   TEXT,
    `execution_json`  TEXT,
    `model`           VARCHAR(128) DEFAULT NULL,
    `schema_version`  VARCHAR(32)  NOT NULL,
    `current_version` INT          NOT NULL DEFAULT 0,
    `dirty`           TINYINT(1)   NOT NULL DEFAULT 0,
    `created_by`      VARCHAR(128) DEFAULT NULL,
    `updated_by`      VARCHAR(128) DEFAULT NULL,
    `created_at`      DATETIME     DEFAULT NULL,
    `updated_at`      DATETIME     DEFAULT NULL,
    `deleted_at`      DATETIME     DEFAULT NULL,
    PRIMARY KEY (`id`),
    UNIQUE KEY `idx_reviewbot_slug` (`tenant_id`, `slug`),
    KEY `idx_reviewbot_status` (`tenant_id`, `status`),
    KEY `idx_review_bots_deleted_at` (`deleted_at`)
);

-- ============================================================
-- review_bot_versions —— 不可变发布快照（version 从 1 递增）。
-- ============================================================
CREATE TABLE IF NOT EXISTS `review_bot_versions` (
    `tenant_id`   VARCHAR(64) NOT NULL DEFAULT 'default',
    `id`          VARCHAR(40) NOT NULL,
    `bot_id`      VARCHAR(40) NOT NULL,
    `version`     INT         NOT NULL,
    `config_json` LONGTEXT    NOT NULL,
    `note`        VARCHAR(255) DEFAULT NULL,
    `created_by`  VARCHAR(128) DEFAULT NULL,
    `created_at`  DATETIME     DEFAULT NULL,
    PRIMARY KEY (`id`),
    UNIQUE KEY `idx_reviewbot_version` (`bot_id`, `version`),
    KEY `idx_review_bot_versions_tenant_id` (`tenant_id`)
);

-- ============================================================
-- review_bot_bindings —— Bot 与仓库绑定（V12-b 消费；V12-a 建表）。
-- ============================================================
CREATE TABLE IF NOT EXISTS `review_bot_bindings` (
    `tenant_id`  VARCHAR(64)  NOT NULL DEFAULT 'default',
    `id`         VARCHAR(40)  NOT NULL,
    `bot_id`     VARCHAR(40)  NOT NULL,
    `platform`   VARCHAR(16)  NOT NULL,
    `owner`      VARCHAR(128) NOT NULL,
    `repo`       VARCHAR(128) NOT NULL,
    `enabled`    TINYINT(1)   NOT NULL DEFAULT 1,
    `priority`   INT          NOT NULL DEFAULT 0,
    `created_by` VARCHAR(128) DEFAULT NULL,
    `created_at` DATETIME     DEFAULT NULL,
    PRIMARY KEY (`id`),
    UNIQUE KEY `idx_reviewbot_binding` (`tenant_id`, `platform`, `owner`, `repo`, `bot_id`),
    KEY `idx_reviewbot_binding_bot` (`bot_id`)
);

-- ============================================================
-- review_workflows —— Review Workflow 工作副本（V13-a；可编辑，发布时快照）。
-- ============================================================
CREATE TABLE IF NOT EXISTS `review_workflows` (
    `tenant_id`       VARCHAR(64)  NOT NULL DEFAULT 'default',
    `id`              VARCHAR(40)  NOT NULL,
    `slug`            VARCHAR(64)  NOT NULL,
    `name`            VARCHAR(128) NOT NULL,
    `description`     VARCHAR(512) DEFAULT NULL,
    `status`          VARCHAR(16)  NOT NULL DEFAULT 'draft',
    `schema_version`  VARCHAR(32)  NOT NULL,
    `config_json`     LONGTEXT,
    `current_version` INT          NOT NULL DEFAULT 0,
    `dirty`           TINYINT(1)   NOT NULL DEFAULT 0,
    `created_by`      VARCHAR(128) DEFAULT NULL,
    `updated_by`      VARCHAR(128) DEFAULT NULL,
    `created_at`      DATETIME     DEFAULT NULL,
    `updated_at`      DATETIME     DEFAULT NULL,
    `deleted_at`      DATETIME     DEFAULT NULL,
    PRIMARY KEY (`id`),
    UNIQUE KEY `idx_reviewflow_slug` (`tenant_id`, `slug`),
    KEY `idx_reviewflow_status` (`tenant_id`, `status`),
    KEY `idx_review_workflows_deleted_at` (`deleted_at`)
);

-- ============================================================
-- review_workflow_versions —— 不可变发布快照（version 从 1 递增）。
-- ============================================================
CREATE TABLE IF NOT EXISTS `review_workflow_versions` (
    `tenant_id`   VARCHAR(64) NOT NULL DEFAULT 'default',
    `id`          VARCHAR(40) NOT NULL,
    `workflow_id` VARCHAR(40) NOT NULL,
    `version`     INT         NOT NULL,
    `config_json` LONGTEXT    NOT NULL,
    `note`        VARCHAR(255) DEFAULT NULL,
    `created_by`  VARCHAR(128) DEFAULT NULL,
    `created_at`  DATETIME     DEFAULT NULL,
    PRIMARY KEY (`id`),
    UNIQUE KEY `idx_reviewflow_version` (`workflow_id`, `version`),
    KEY `idx_review_workflow_versions_tenant_id` (`tenant_id`)
);

-- ============================================================
-- review_workflow_bindings —— Workflow 与仓库绑定（与 Bot 绑定互斥）。
-- ============================================================
CREATE TABLE IF NOT EXISTS `review_workflow_bindings` (
    `tenant_id`   VARCHAR(64)  NOT NULL DEFAULT 'default',
    `id`          VARCHAR(40)  NOT NULL,
    `workflow_id` VARCHAR(40)  NOT NULL,
    `platform`    VARCHAR(16)  NOT NULL,
    `owner`       VARCHAR(128) NOT NULL,
    `repo`        VARCHAR(128) NOT NULL,
    `enabled`     TINYINT(1)   NOT NULL DEFAULT 1,
    `priority`    INT          NOT NULL DEFAULT 0,
    `created_by`  VARCHAR(128) DEFAULT NULL,
    `created_at`  DATETIME     DEFAULT NULL,
    PRIMARY KEY (`id`),
    UNIQUE KEY `idx_reviewflow_binding` (`tenant_id`, `platform`, `owner`, `repo`, `workflow_id`),
    KEY `idx_reviewflow_binding_wf` (`workflow_id`)
);

-- ============================================================
-- harness_profiles —— HarnessProfile 执行画像工作副本（V13.3；发布时快照）。
-- ============================================================
CREATE TABLE IF NOT EXISTS `harness_profiles` (
    `tenant_id`       VARCHAR(64)  NOT NULL DEFAULT 'default',
    `id`              VARCHAR(40)  NOT NULL,
    `slug`            VARCHAR(64)  NOT NULL,
    `name`            VARCHAR(128) NOT NULL,
    `description`     VARCHAR(512) DEFAULT NULL,
    `status`          VARCHAR(16)  NOT NULL DEFAULT 'draft',
    `harness`         VARCHAR(128) NOT NULL,
    `execution_json`  TEXT,
    `model`           VARCHAR(128) DEFAULT NULL,
    `schema_version`  VARCHAR(32)  NOT NULL,
    `current_version` INT          NOT NULL DEFAULT 0,
    `dirty`           TINYINT(1)   NOT NULL DEFAULT 0,
    `created_by`      VARCHAR(128) DEFAULT NULL,
    `updated_by`      VARCHAR(128) DEFAULT NULL,
    `created_at`      DATETIME     DEFAULT NULL,
    `updated_at`      DATETIME     DEFAULT NULL,
    `deleted_at`      DATETIME     DEFAULT NULL,
    PRIMARY KEY (`id`),
    UNIQUE KEY `idx_hprofile_slug` (`tenant_id`, `slug`),
    KEY `idx_hprofile_status` (`tenant_id`, `status`),
    KEY `idx_hprofile_harness` (`harness`),
    KEY `idx_harness_profiles_deleted_at` (`deleted_at`)
);

-- ============================================================
-- harness_profile_versions —— 不可变发布快照（version 从 1 递增）。
-- ============================================================
CREATE TABLE IF NOT EXISTS `harness_profile_versions` (
    `tenant_id`   VARCHAR(64) NOT NULL DEFAULT 'default',
    `id`          VARCHAR(40) NOT NULL,
    `profile_id`  VARCHAR(40) NOT NULL,
    `version`     INT         NOT NULL,
    `config_json` LONGTEXT    NOT NULL,
    `note`        VARCHAR(255) DEFAULT NULL,
    `created_by`  VARCHAR(128) DEFAULT NULL,
    `created_at`  DATETIME     DEFAULT NULL,
    PRIMARY KEY (`id`),
    UNIQUE KEY `idx_hprofile_version` (`profile_id`, `version`),
    KEY `idx_harness_profile_versions_tenant_id` (`tenant_id`)
);


-- ============================================================
-- review_policies —— ReviewPolicy 审查策略工作副本（#16 后半 / V13.4；
-- 版本化策略集：severity 地板/数量封顶/风险下限/advisory/报告形态）。
-- 层级：实例默认 < 绑定 policy@version < repo_settings KV 覆盖。
-- ============================================================
CREATE TABLE IF NOT EXISTS `review_policies` (
    `tenant_id`       VARCHAR(64)  NOT NULL DEFAULT 'default',
    `id`              VARCHAR(40)  NOT NULL,
    `slug`            VARCHAR(64)  NOT NULL,
    `name`            VARCHAR(128) NOT NULL,
    `description`     VARCHAR(200) DEFAULT NULL,
    `status`          VARCHAR(16)  NOT NULL DEFAULT 'draft',
    `schema_version`  VARCHAR(32)  NOT NULL,
    `config_json`     LONGTEXT,
    `current_version` INT          NOT NULL DEFAULT 0,
    `dirty`           TINYINT(1)   NOT NULL DEFAULT 0,
    `created_by`      VARCHAR(128) DEFAULT NULL,
    `updated_by`      VARCHAR(128) DEFAULT NULL,
    `created_at`      DATETIME     DEFAULT NULL,
    `updated_at`      DATETIME     DEFAULT NULL,
    `deleted_at`      DATETIME     DEFAULT NULL,
    PRIMARY KEY (`id`),
    UNIQUE KEY `idx_rpolicy_slug` (`tenant_id`, `slug`),
    KEY `idx_rpolicy_status` (`tenant_id`, `status`),
    KEY `idx_rpolicy_deleted_at` (`deleted_at`)
);

-- ============================================================
-- review_policy_versions —— 不可变发布快照（version 从 1 递增）。
-- ============================================================
CREATE TABLE IF NOT EXISTS `review_policy_versions` (
    `tenant_id`   VARCHAR(64)  NOT NULL DEFAULT 'default',
    `id`          VARCHAR(40)  NOT NULL,
    `policy_id`   VARCHAR(40)  NOT NULL,
    `version`     INT          NOT NULL,
    `config_json` LONGTEXT     NOT NULL,
    `note`        VARCHAR(255) DEFAULT NULL,
    `created_by`  VARCHAR(128) DEFAULT NULL,
    `created_at`  DATETIME     DEFAULT NULL,
    PRIMARY KEY (`id`),
    UNIQUE KEY `idx_rpolicy_version` (`policy_id`, `version`),
    KEY `idx_rpolicy_versions_tenant_id` (`tenant_id`)
);

-- ============================================================
-- review_policy_bindings —— ReviewPolicy 与仓库绑定（坐标同租户唯一）。
-- ============================================================
CREATE TABLE IF NOT EXISTS `review_policy_bindings` (
    `tenant_id`  VARCHAR(64)  NOT NULL DEFAULT 'default',
    `id`         VARCHAR(40)  NOT NULL,
    `policy_id`  VARCHAR(40)  NOT NULL,
    `platform`   VARCHAR(32)  NOT NULL,
    `owner`      VARCHAR(128) NOT NULL,
    `repo`       VARCHAR(128) NOT NULL,
    `created_by` VARCHAR(128) DEFAULT NULL,
    `created_at` DATETIME     DEFAULT NULL,
    PRIMARY KEY (`id`),
    UNIQUE KEY `idx_rpolicy_binding_coord` (`tenant_id`, `platform`, `owner`, `repo`),
    KEY `idx_rpolicy_binding_policy` (`policy_id`)
);

-- ============================================================
-- exec_leases —— 任务执行租约（V14-a：领取授租 + 心跳续约 + epoch 围栏）。
-- ============================================================
CREATE TABLE IF NOT EXISTS `exec_leases` (
    `task_id`    VARCHAR(40)  NOT NULL,
    `tenant_id`  VARCHAR(64)  NOT NULL DEFAULT 'default',
    `holder`       VARCHAR(64)  NOT NULL,
    `epoch`        BIGINT       NOT NULL DEFAULT 1,
    `handoff_from` VARCHAR(64)  DEFAULT NULL,
    `handoff_at`   DATETIME(3)  DEFAULT NULL,
    `expires_at`   DATETIME(3)  NOT NULL,
    `created_at`   DATETIME(3)  DEFAULT NULL,
    `updated_at`   DATETIME(3)  DEFAULT NULL,
    PRIMARY KEY (`task_id`),
    INDEX `idx_exec_leases_tenant_id` (`tenant_id`),
    INDEX `idx_exec_leases_expires_at` (`expires_at`)
);

-- ============================================================
-- exec_events —— 持久化执行事件（V14-d #348：断连/换副本/重启补读；
-- 任务级 seq 不跳号，保留口径与 harness 进程内环一致 4096）。
-- ============================================================
CREATE TABLE IF NOT EXISTS `exec_events` (
    `task_id`    VARCHAR(40)  NOT NULL,
    `seq`        BIGINT       NOT NULL,
    `tenant_id`  VARCHAR(64)  NOT NULL DEFAULT 'default',
    `type`       VARCHAR(32)  NOT NULL,
    `payload`    LONGBLOB,
    `created_at` DATETIME(3)  DEFAULT NULL,
    PRIMARY KEY (`task_id`, `seq`),
    INDEX `idx_exec_events_tenant_id` (`tenant_id`),
    INDEX `idx_exec_events_created_at` (`created_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- ============================================================
-- sso_ephemerals —— 企业 SSO 一次性状态/换票票据（跨副本共享；多副本必需）。
-- ============================================================
CREATE TABLE IF NOT EXISTS `sso_ephemerals` (
    `kind`       VARCHAR(16)  NOT NULL,
    `key_hash`   VARCHAR(64)  NOT NULL,
    `payload`    LONGTEXT     NOT NULL,
    `expires_at` DATETIME(3)  DEFAULT NULL,
    `created_at` DATETIME(3)  DEFAULT NULL,
    PRIMARY KEY (`kind`, `key_hash`),
    KEY `idx_sso_ephemerals_expires_at` (`expires_at`)
);

-- ============================================================
-- finding_feedbacks —— V15 误报反馈账本（#350）：人工误报/采纳标注入库；
-- 唯一键 (tenant_id, platform, owner, repo, finding_fp)：同意见再标 = 更新。
-- ============================================================
CREATE TABLE IF NOT EXISTS `finding_feedbacks` (
    `tenant_id`  VARCHAR(64)  NOT NULL DEFAULT 'default',
    `id`         VARCHAR(40)  NOT NULL,
    `platform`   VARCHAR(32)  NOT NULL,
    `owner`      VARCHAR(128) NOT NULL,
    `repo`       VARCHAR(128) NOT NULL,
    `number`     VARCHAR(32)  DEFAULT NULL,
    `task_id`    VARCHAR(40)  DEFAULT NULL,
    `finding_fp` VARCHAR(80)  NOT NULL,
    `bot`        VARCHAR(64)  DEFAULT NULL,
    `harness`    VARCHAR(128) DEFAULT NULL,
    `label`      VARCHAR(24)  NOT NULL,
    `note`       VARCHAR(1000) DEFAULT NULL,
    `annotator`  VARCHAR(128) DEFAULT NULL,
    `created_at` DATETIME     DEFAULT NULL,
    `updated_at` DATETIME     DEFAULT NULL,
    PRIMARY KEY (`id`),
    UNIQUE KEY `idx_finding_feedback_fp` (`tenant_id`, `platform`, `owner`, `repo`, `finding_fp`),
    KEY `idx_finding_feedback_repo` (`tenant_id`, `platform`, `owner`, `repo`),
    KEY `idx_finding_feedbacks_label` (`label`),
    KEY `idx_finding_feedbacks_bot` (`bot`),
    KEY `idx_finding_feedbacks_task_id` (`task_id`)
);
