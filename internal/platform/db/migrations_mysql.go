package db

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	mysqlDriver "github.com/go-sql-driver/mysql"
)

// MySQLTopologicalMigrations holds the core MySQL 8.0+ steps (InnoDB / utf8mb4_unicode_ci, v1–v9)
// in strict foreign-key topological order, preserving exact parity with SQLite `TopologicalMigrations`
// (module steps are added through registerMySQLMigration, see migrations_registry.go):
//   - Base62 fractional indexing keys (`sort_key`, `kanban_sort_key`) use `utf8mb4_bin` byte collation;
//   - Partial unique constraints use MySQL 8.0 functional unique indexes;
//   - All secondary & unique indexes and explicit `FOREIGN KEY` constraints are declared inline inside `CREATE TABLE IF NOT EXISTS`.
var MySQLTopologicalMigrations = []MigrationStep{
	{
		Version: 1,
		Name:    "0001_auth_foundation_mysql",
		DDL: `
CREATE TABLE IF NOT EXISTS phg_tenants (
    id              VARCHAR(64)  NOT NULL PRIMARY KEY,
    tenant_id       VARCHAR(64)  NOT NULL,
    slug            VARCHAR(64)  NOT NULL,
    name            VARCHAR(191) NOT NULL,
    plan_tier       VARCHAR(32)  NOT NULL DEFAULT 'free'
                                 CHECK (plan_tier IN ('ce', 'free', 'team', 'enterprise')),
    status          VARCHAR(32)  NOT NULL DEFAULT 'active'
                                 CHECK (status IN ('active', 'suspended', 'archived')),
    tokeny_org_id   VARCHAR(128) NOT NULL DEFAULT '',
    settings_json   MEDIUMTEXT   NOT NULL DEFAULT ('{}'),
    created_at_ms   BIGINT       NOT NULL,
    updated_at_ms   BIGINT       NOT NULL,
    CONSTRAINT chk_phg_tenants_self_scope CHECK (tenant_id = id),
    CONSTRAINT chk_phg_tenants_slug_len   CHECK (CHAR_LENGTH(slug) BETWEEN 3 AND 48),
    CONSTRAINT chk_phg_tenants_name_len   CHECK (CHAR_LENGTH(name) BETWEEN 1 AND 100),
    UNIQUE KEY ux_phg_tenants_slug (slug),
    KEY idx_phg_tenants_tokeny_org (tokeny_org_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS phg_users (
    id                   VARCHAR(64)  NOT NULL PRIMARY KEY,
    tenant_id            VARCHAR(64)  NOT NULL,
    email                VARCHAR(254) NOT NULL,
    display_name         VARCHAR(128) NOT NULL,
    password_hash        VARCHAR(512) NOT NULL DEFAULT '',
    auth_provider        VARCHAR(32)  NOT NULL DEFAULT 'local'
                                      CHECK (auth_provider IN ('local', 'tokeny_oidc', 'hybrid')),
    external_sub         VARCHAR(191) NOT NULL DEFAULT '',
    avatar_color         VARCHAR(16)  NOT NULL DEFAULT '#4F46E5',
    status               VARCHAR(32)  NOT NULL DEFAULT 'active'
                                      CHECK (status IN ('active', 'disabled')),
    session_ver          BIGINT       NOT NULL DEFAULT 1 CHECK (session_ver >= 1),
    consumed_nonces_json MEDIUMTEXT   NOT NULL DEFAULT ('{}'),
    last_login_at_ms     BIGINT       NOT NULL DEFAULT 0,
    created_at_ms        BIGINT       NOT NULL,
    updated_at_ms        BIGINT       NOT NULL,
    CONSTRAINT chk_phg_users_email_len  CHECK (CHAR_LENGTH(email) BETWEEN 3 AND 254),
    CONSTRAINT chk_phg_users_name_len   CHECK (CHAR_LENGTH(display_name) BETWEEN 1 AND 64),
    CONSTRAINT chk_phg_users_nonces_len CHECK (LENGTH(consumed_nonces_json) <= 8192),
    UNIQUE KEY ux_phg_users_email (email),
    UNIQUE KEY ux_phg_users_external_sub ((CASE WHEN external_sub <> '' THEN external_sub ELSE NULL END)),
    KEY idx_phg_users_tenant_status (tenant_id, status),
    CONSTRAINT fk_phg_users_tenant
        FOREIGN KEY (tenant_id) REFERENCES phg_tenants(id) ON DELETE RESTRICT
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS phg_workspaces (
    id              VARCHAR(64)   NOT NULL PRIMARY KEY,
    tenant_id       VARCHAR(64)   NOT NULL,
    slug            VARCHAR(64)   NOT NULL,
    name            VARCHAR(191)  NOT NULL,
    description     VARCHAR(1024) NOT NULL DEFAULT '',
    is_default      TINYINT       NOT NULL DEFAULT 0 CHECK (is_default IN (0, 1)),
    status          VARCHAR(32)   NOT NULL DEFAULT 'active'
                                  CHECK (status IN ('active', 'archived')),
    settings_json   MEDIUMTEXT    NOT NULL DEFAULT ('{}'),
    created_by      VARCHAR(64)   NOT NULL,
    created_at_ms   BIGINT        NOT NULL,
    updated_at_ms   BIGINT        NOT NULL,
    CONSTRAINT chk_phg_workspaces_slug_len CHECK (CHAR_LENGTH(slug) BETWEEN 2 AND 48),
    CONSTRAINT chk_phg_workspaces_name_len CHECK (CHAR_LENGTH(name) BETWEEN 1 AND 80),
    UNIQUE KEY ux_phg_workspaces_tenant_slug (tenant_id, slug),
    KEY idx_phg_workspaces_tenant_status (tenant_id, status),
    CONSTRAINT fk_phg_workspaces_tenant
        FOREIGN KEY (tenant_id) REFERENCES phg_tenants(id) ON DELETE CASCADE,
    CONSTRAINT fk_phg_workspaces_creator
        FOREIGN KEY (created_by) REFERENCES phg_users(id) ON DELETE RESTRICT
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS phg_workspace_members (
    workspace_id    VARCHAR(64) NOT NULL,
    user_id         VARCHAR(64) NOT NULL,
    tenant_id       VARCHAR(64) NOT NULL,
    role            VARCHAR(32) NOT NULL DEFAULT 'member'
                                CHECK (role IN ('owner', 'admin', 'member', 'viewer')),
    invited_by      VARCHAR(64) NOT NULL DEFAULT '',
    created_at_ms   BIGINT      NOT NULL,
    updated_at_ms   BIGINT      NOT NULL,
    PRIMARY KEY (workspace_id, user_id),
    KEY idx_phg_ws_members_tenant_user (tenant_id, user_id),
    KEY idx_phg_ws_members_tenant_ws_role (tenant_id, workspace_id, role),
    CONSTRAINT fk_phg_ws_members_workspace
        FOREIGN KEY (workspace_id) REFERENCES phg_workspaces(id) ON DELETE CASCADE,
    CONSTRAINT fk_phg_ws_members_user
        FOREIGN KEY (user_id) REFERENCES phg_users(id) ON DELETE CASCADE,
    CONSTRAINT fk_phg_ws_members_tenant
        FOREIGN KEY (tenant_id) REFERENCES phg_tenants(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS phg_api_keys (
    id                    VARCHAR(64)  NOT NULL PRIMARY KEY,
    tenant_id             VARCHAR(64)  NOT NULL,
    workspace_id          VARCHAR(64)  NOT NULL,
    created_by            VARCHAR(64)  NOT NULL,
    name                  VARCHAR(128) NOT NULL,
    key_prefix            VARCHAR(32)  NOT NULL,
    secret_hash           VARCHAR(64)  NOT NULL,
    scopes_json           MEDIUMTEXT   NOT NULL DEFAULT ('[]'),
    allowed_projects_json MEDIUMTEXT   NOT NULL DEFAULT ('[]'),
    status                VARCHAR(32)  NOT NULL DEFAULT 'active'
                                       CHECK (status IN ('active', 'revoked')),
    expires_at_ms         BIGINT       NOT NULL DEFAULT 0 CHECK (expires_at_ms >= 0),
    last_used_at_ms       BIGINT       NOT NULL DEFAULT 0,
    revoked_at_ms         BIGINT       NOT NULL DEFAULT 0,
    created_at_ms         BIGINT       NOT NULL,
    updated_at_ms         BIGINT       NOT NULL,
    CONSTRAINT chk_phg_api_keys_prefix_len CHECK (CHAR_LENGTH(key_prefix) = 12),
    CONSTRAINT chk_phg_api_keys_hash_len   CHECK (CHAR_LENGTH(secret_hash) = 64),
    CONSTRAINT chk_phg_api_keys_name_len   CHECK (CHAR_LENGTH(name) BETWEEN 1 AND 64),
    UNIQUE KEY ux_phg_api_keys_secret_hash (secret_hash),
    KEY idx_phg_api_keys_tenant_ws_status (tenant_id, workspace_id, status),
    KEY idx_phg_api_keys_creator (tenant_id, created_by),
    CONSTRAINT fk_phg_api_keys_tenant
        FOREIGN KEY (tenant_id) REFERENCES phg_tenants(id) ON DELETE CASCADE,
    CONSTRAINT fk_phg_api_keys_workspace
        FOREIGN KEY (workspace_id) REFERENCES phg_workspaces(id) ON DELETE CASCADE,
    CONSTRAINT fk_phg_api_keys_creator
        FOREIGN KEY (created_by) REFERENCES phg_users(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
`,
	},
	{
		Version: 2,
		Name:    "0002_calendars_mysql",
		DDL: `
CREATE TABLE IF NOT EXISTS phg_calendars (
    id              VARCHAR(64)  NOT NULL PRIMARY KEY,
    tenant_id       VARCHAR(64)  NOT NULL,
    code            VARCHAR(64)  NOT NULL,
    name            VARCHAR(191) NOT NULL,
    timezone_iana   VARCHAR(64)  NOT NULL DEFAULT 'Asia/Shanghai',
    workweek_mask   INT          NOT NULL DEFAULT 62 CHECK (workweek_mask BETWEEN 0 AND 127),
    overrides_json  MEDIUMTEXT   NOT NULL DEFAULT ('[]'),
    is_builtin      TINYINT      NOT NULL DEFAULT 0 CHECK (is_builtin IN (0, 1)),
    is_default      TINYINT      NOT NULL DEFAULT 0 CHECK (is_default IN (0, 1)),
    version         BIGINT       NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms   BIGINT       NOT NULL,
    updated_at_ms   BIGINT       NOT NULL,
    CONSTRAINT chk_phg_calendars_name_len CHECK (CHAR_LENGTH(name) BETWEEN 1 AND 80),
    CONSTRAINT uq_phg_calendars_tenant_code UNIQUE KEY (tenant_id, code),
    KEY idx_phg_calendars_tenant_default (tenant_id, is_default DESC, created_at_ms ASC)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
`,
	},
	{
		Version: 3,
		Name:    "0003_projects_and_wbs_mysql",
		DDL: `
CREATE TABLE IF NOT EXISTS phg_projects (
    id                  VARCHAR(64)   NOT NULL PRIMARY KEY,
    tenant_id           VARCHAR(64)   NOT NULL,
    workspace_id        VARCHAR(64)   NOT NULL,
    calendar_id         VARCHAR(64)   NOT NULL,
    code                VARCHAR(32)   NOT NULL,
    name                VARCHAR(191)  NOT NULL,
    description         VARCHAR(2000) NOT NULL DEFAULT '',
    status              VARCHAR(32)   NOT NULL DEFAULT 'planning'
                                      CHECK (status IN ('planning', 'active', 'on_hold', 'completed', 'archived')),
    health_status       VARCHAR(32)   NOT NULL DEFAULT 'on_track'
                                      CHECK (health_status IN ('on_track', 'at_risk', 'off_track')),
    health_score        INT           NOT NULL DEFAULT 100
                                      CHECK (health_score BETWEEN 0 AND 100),
    anchor_start_slot   INT           NOT NULL CHECK (anchor_start_slot BETWEEN 0 AND 21915),
    calc_start_slot     INT           NOT NULL CHECK (calc_start_slot BETWEEN 0 AND 21916),
    calc_end_slot       INT           NOT NULL,
    progress_pct        INT           NOT NULL DEFAULT 0 CHECK (progress_pct BETWEEN 0 AND 100),
    task_count          INT           NOT NULL DEFAULT 0 CHECK (task_count >= 0),
    critical_task_count INT           NOT NULL DEFAULT 0 CHECK (critical_task_count >= 0),
    active_baseline_id  VARCHAR(64)   DEFAULT NULL,
    template_slug       VARCHAR(100)  NOT NULL DEFAULT '',
    settings_json       MEDIUMTEXT    NOT NULL DEFAULT ('{}'),
    owner_id            VARCHAR(64)   NOT NULL,
    rev                 BIGINT        NOT NULL DEFAULT 1 CHECK (rev >= 1),
    completed_at_ms     BIGINT        DEFAULT NULL CHECK (completed_at_ms IS NULL OR completed_at_ms >= 0),
    archived_at_ms      BIGINT        DEFAULT NULL CHECK (archived_at_ms IS NULL OR archived_at_ms >= 0),
    created_at_ms       BIGINT        NOT NULL,
    updated_at_ms       BIGINT        NOT NULL,
    CONSTRAINT chk_phg_projects_calc_range
        CHECK (calc_end_slot BETWEEN 0 AND 21916 AND calc_end_slot >= calc_start_slot),
    CONSTRAINT uq_phg_projects_ws_code UNIQUE KEY (tenant_id, workspace_id, code),
    KEY idx_phg_projects_tenant_ws_status (tenant_id, workspace_id, status, updated_at_ms DESC),
    KEY idx_phg_projects_tenant_cal (tenant_id, calendar_id),
    CONSTRAINT fk_phg_projects_workspace
        FOREIGN KEY (workspace_id) REFERENCES phg_workspaces(id) ON DELETE CASCADE,
    CONSTRAINT fk_phg_projects_calendar
        FOREIGN KEY (calendar_id) REFERENCES phg_calendars(id) ON DELETE RESTRICT
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS phg_milestones (
    id                    VARCHAR(64)   NOT NULL PRIMARY KEY,
    tenant_id             VARCHAR(64)   NOT NULL,
    project_id            VARCHAR(64)   NOT NULL,
    name                  VARCHAR(191)  NOT NULL,
    description           VARCHAR(2000) NOT NULL DEFAULT '',
    target_slot           INT           NOT NULL CHECK (target_slot BETWEEN 0 AND 21916),
    predicted_slot        INT           NOT NULL CHECK (predicted_slot BETWEEN 0 AND 21916),
    status                VARCHAR(32)   NOT NULL DEFAULT 'upcoming'
                                        CHECK (status IN ('upcoming', 'achieved', 'at_risk', 'overdue')),
    owner_id              VARCHAR(64)   DEFAULT NULL,
    sort_key              VARCHAR(64)   CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL,
    deliverable_urls_json MEDIUMTEXT    NOT NULL DEFAULT ('[]'),
    achieved_at_ms        BIGINT        DEFAULT NULL CHECK (achieved_at_ms IS NULL OR achieved_at_ms >= 0),
    created_at_ms         BIGINT        NOT NULL,
    updated_at_ms         BIGINT        NOT NULL,
    CONSTRAINT chk_phg_milestones_sort_len CHECK (CHAR_LENGTH(sort_key) BETWEEN 1 AND 64),
    CONSTRAINT uq_phg_milestones_prj_sort UNIQUE KEY (tenant_id, project_id, sort_key),
    KEY idx_phg_milestones_tenant_prj_sort (tenant_id, project_id, sort_key ASC),
    KEY idx_phg_milestones_tenant_prj_slot (tenant_id, project_id, target_slot ASC),
    CONSTRAINT fk_phg_milestones_project
        FOREIGN KEY (project_id) REFERENCES phg_projects(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS phg_tasks (
    id                    VARCHAR(64)  NOT NULL PRIMARY KEY,
    tenant_id             VARCHAR(64)  NOT NULL,
    project_id            VARCHAR(64)  NOT NULL,
    parent_task_id        VARCHAR(64)  DEFAULT NULL,
    milestone_id          VARCHAR(64)  DEFAULT NULL,
    wbs_depth             INT          NOT NULL DEFAULT 1 CHECK (wbs_depth BETWEEN 1 AND 5),
    sort_key              VARCHAR(64)  CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL,
    kanban_sort_key       VARCHAR(64)  CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL,
    is_summary            TINYINT      NOT NULL DEFAULT 0 CHECK (is_summary IN (0, 1)),
    title                 VARCHAR(255) NOT NULL,
    description           MEDIUMTEXT   NOT NULL DEFAULT (''),
    internal_note         MEDIUMTEXT   NOT NULL DEFAULT (''),
    status                VARCHAR(32)  NOT NULL DEFAULT 'todo'
                                       CHECK (status IN ('backlog', 'todo', 'in_progress', 'blocked', 'in_review', 'done', 'cancelled')),
    priority              VARCHAR(32)  NOT NULL DEFAULT 'medium'
                                       CHECK (priority IN ('low', 'medium', 'high', 'urgent')),
    assignee_id           VARCHAR(64)  DEFAULT NULL,
    allocation_pct        INT          NOT NULL DEFAULT 100 CHECK (allocation_pct BETWEEN 10 AND 200),
    duration_half_days    INT          NOT NULL DEFAULT 2 CHECK (duration_half_days BETWEEN 0 AND 1460),
    constraint_start_slot INT          NOT NULL DEFAULT -1 CHECK (constraint_start_slot BETWEEN -1 AND 21915),
    start_slot            INT          NOT NULL CHECK (start_slot BETWEEN 0 AND 21916),
    end_slot              INT          NOT NULL,
    ls_slot               INT          NOT NULL CHECK (ls_slot BETWEEN 0 AND 21916),
    lf_slot               INT          NOT NULL,
    total_float_half_days INT          NOT NULL DEFAULT 0,
    free_float_half_days  INT          NOT NULL DEFAULT 0 CHECK (free_float_half_days >= 0),
    is_critical           TINYINT      NOT NULL DEFAULT 0 CHECK (is_critical IN (0, 1)),
    progress_pct          INT          NOT NULL DEFAULT 0 CHECK (progress_pct BETWEEN 0 AND 100),
    blocked_reason        VARCHAR(512) NOT NULL DEFAULT '',
    tags_json             MEDIUMTEXT   NOT NULL DEFAULT ('[]'),
    deliverable_urls_json MEDIUMTEXT   NOT NULL DEFAULT ('[]'),
    created_by            VARCHAR(64)  NOT NULL,
    completed_at_ms       BIGINT       DEFAULT NULL CHECK (completed_at_ms IS NULL OR completed_at_ms >= 0),
    created_at_ms         BIGINT       NOT NULL,
    updated_at_ms         BIGINT       NOT NULL,
    CONSTRAINT chk_phg_tasks_title_len   CHECK (CHAR_LENGTH(title) BETWEEN 1 AND 200),
    CONSTRAINT chk_phg_tasks_sort_len    CHECK (CHAR_LENGTH(sort_key) BETWEEN 1 AND 64),
    CONSTRAINT chk_phg_tasks_kanban_len  CHECK (CHAR_LENGTH(kanban_sort_key) BETWEEN 1 AND 64),
    CONSTRAINT chk_phg_tasks_slot_range  CHECK (end_slot BETWEEN 0 AND 21916 AND end_slot >= start_slot),
    CONSTRAINT chk_phg_tasks_late_range  CHECK (lf_slot BETWEEN 0 AND 21916 AND lf_slot >= ls_slot),
    CONSTRAINT uq_phg_tasks_sibling_sort UNIQUE KEY (tenant_id, project_id, parent_task_id, sort_key),
    UNIQUE KEY ux_phg_tasks_root_sort (tenant_id, project_id, (CASE WHEN parent_task_id IS NULL THEN sort_key COLLATE utf8mb4_bin ELSE NULL END)),
    KEY idx_phg_tasks_tenant_prj_parent_sort (tenant_id, project_id, parent_task_id, sort_key ASC),
    UNIQUE KEY ux_phg_tasks_tenant_prj_status_kanban (tenant_id, project_id, status, kanban_sort_key ASC),
    KEY idx_phg_tasks_tenant_prj_assignee_slot (tenant_id, project_id, assignee_id, start_slot, end_slot),
    KEY idx_phg_tasks_tenant_prj_milestone (tenant_id, project_id, milestone_id),
    KEY idx_phg_tasks_tenant_assignee_open (tenant_id, assignee_id, is_summary, status),
    CONSTRAINT fk_phg_tasks_project
        FOREIGN KEY (project_id) REFERENCES phg_projects(id) ON DELETE CASCADE,
    CONSTRAINT fk_phg_tasks_parent
        FOREIGN KEY (parent_task_id) REFERENCES phg_tasks(id) ON DELETE CASCADE,
    CONSTRAINT fk_phg_tasks_milestone
        FOREIGN KEY (milestone_id) REFERENCES phg_milestones(id) ON DELETE SET NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS phg_baselines (
    id                  VARCHAR(64)   NOT NULL PRIMARY KEY,
    tenant_id           VARCHAR(64)   NOT NULL,
    project_id          VARCHAR(64)   NOT NULL,
    name                VARCHAR(191)  NOT NULL,
    note                VARCHAR(2000) NOT NULL DEFAULT '',
    captured_rev        BIGINT        NOT NULL CHECK (captured_rev >= 1),
    project_start_slot  INT           NOT NULL CHECK (project_start_slot BETWEEN 0 AND 21916),
    project_end_slot    INT           NOT NULL CHECK (project_end_slot BETWEEN 0 AND 21916),
    task_count          INT           NOT NULL CHECK (task_count >= 0),
    milestone_count     INT           NOT NULL DEFAULT 0 CHECK (milestone_count >= 0),
    snapshot_json       MEDIUMTEXT    NOT NULL,
    captured_by         VARCHAR(64)   NOT NULL,
    created_at_ms       BIGINT        NOT NULL,
    updated_at_ms       BIGINT        NOT NULL,
    CONSTRAINT chk_phg_baselines_name_len CHECK (CHAR_LENGTH(name) BETWEEN 1 AND 80),
    KEY idx_phg_baselines_tenant_prj_created (tenant_id, project_id, created_at_ms DESC),
    CONSTRAINT fk_phg_baselines_project
        FOREIGN KEY (project_id) REFERENCES phg_projects(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
`,
	},
	{
		Version: 4,
		Name:    "0004_dependencies_mysql",
		DDL: `
CREATE TABLE IF NOT EXISTS phg_dependencies (
    id              VARCHAR(64) NOT NULL PRIMARY KEY,
    tenant_id       VARCHAR(64) NOT NULL,
    project_id      VARCHAR(64) NOT NULL,
    pred_task_id    VARCHAR(64) NOT NULL,
    succ_task_id    VARCHAR(64) NOT NULL,
    dep_type        VARCHAR(8)  NOT NULL DEFAULT 'FS'
                                CHECK (dep_type IN ('FS', 'SS', 'FF', 'SF')),
    lag_half_days   INT         NOT NULL DEFAULT 0
                                CHECK (lag_half_days BETWEEN -1460 AND 1460),
    created_at_ms   BIGINT      NOT NULL,
    updated_at_ms   BIGINT      NOT NULL,
    CONSTRAINT uq_phg_deps_proj_pair UNIQUE KEY (project_id, pred_task_id, succ_task_id),
    KEY idx_phg_deps_tenant_project (tenant_id, project_id),
    KEY idx_phg_deps_succ_lookup (tenant_id, project_id, succ_task_id),
    CONSTRAINT fk_phg_deps_project
        FOREIGN KEY (project_id) REFERENCES phg_projects(id) ON DELETE CASCADE,
    CONSTRAINT fk_phg_deps_pred
        FOREIGN KEY (pred_task_id) REFERENCES phg_tasks(id) ON DELETE CASCADE,
    CONSTRAINT fk_phg_deps_succ
        FOREIGN KEY (succ_task_id) REFERENCES phg_tasks(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
`,
	},
	{
		Version: 5,
		Name:    "0005_portal_share_links_mysql",
		DDL: `
CREATE TABLE IF NOT EXISTS phg_share_links (
    id                  VARCHAR(64)  NOT NULL PRIMARY KEY,
    tenant_id           VARCHAR(64)  NOT NULL,
    workspace_id        VARCHAR(64)  NOT NULL,
    project_id          VARCHAR(64)  NOT NULL,
    label               VARCHAR(191) NOT NULL DEFAULT '甲方进度看板',
    token_prefix        VARCHAR(32)  NOT NULL,
    token_hash          VARCHAR(64)  NOT NULL,
    status              VARCHAR(32)  NOT NULL DEFAULT 'active'
                                     CHECK (status IN ('active', 'expired', 'revoked')),
    has_passcode        TINYINT      NOT NULL DEFAULT 0
                                     CHECK (has_passcode IN (0, 1)),
    access_code_hash    VARCHAR(255) NOT NULL DEFAULT '',
    hide_assignees      TINYINT      NOT NULL DEFAULT 1
                                     CHECK (hide_assignees IN (0, 1)),
    show_baseline_diff  TINYINT      NOT NULL DEFAULT 1
                                     CHECK (show_baseline_diff IN (0, 1)),
    pinned_baseline_id  VARCHAR(64)  NOT NULL DEFAULT '',
    banner_text         VARCHAR(512) NOT NULL DEFAULT '',
    session_epoch       INT          NOT NULL DEFAULT 1,
    expires_at_ms       BIGINT       NOT NULL DEFAULT 0,
    last_accessed_at_ms BIGINT       NOT NULL DEFAULT 0,
    access_count        BIGINT       NOT NULL DEFAULT 0,
    created_by          VARCHAR(64)  NOT NULL,
    revoked_by          VARCHAR(64)  NOT NULL DEFAULT '',
    revoked_at_ms       BIGINT       NOT NULL DEFAULT 0,
    created_at_ms       BIGINT       NOT NULL,
    updated_at_ms       BIGINT       NOT NULL,
    UNIQUE KEY uk_phg_share_links_token_hash (token_hash),
    KEY idx_phg_share_links_tenant_project (tenant_id, project_id, status, created_at_ms DESC),
    CONSTRAINT fk_phg_share_links_tenant
        FOREIGN KEY (tenant_id) REFERENCES phg_tenants(id) ON DELETE CASCADE,
    CONSTRAINT fk_phg_share_links_workspace
        FOREIGN KEY (workspace_id) REFERENCES phg_workspaces(id) ON DELETE CASCADE,
    CONSTRAINT fk_phg_share_links_project
        FOREIGN KEY (project_id) REFERENCES phg_projects(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
`,
	},
	{
		Version: 6,
		Name:    "0006_ai_proposals_mysql",
		DDL: `
CREATE TABLE IF NOT EXISTS phg_ai_proposals (
    id                      VARCHAR(64)  NOT NULL PRIMARY KEY,
    tenant_id               VARCHAR(64)  NOT NULL,
    workspace_id            VARCHAR(64)  NOT NULL,
    project_id              VARCHAR(64)  NOT NULL,
    actor_id                VARCHAR(64)  NOT NULL,
    key_id                  VARCHAR(64)  NOT NULL DEFAULT '',
    source_channel          VARCHAR(32)  NOT NULL CHECK (source_channel IN ('web_copilot', 'mcp_tool')),
    engine_mode             VARCHAR(32)  NOT NULL CHECK (engine_mode IN ('deterministic', 'tokeny_gateway', 'byok')),
    degraded_fallback       TINYINT      NOT NULL DEFAULT 0 CHECK (degraded_fallback IN (0, 1)),
    proposal_type           VARCHAR(64)  NOT NULL CHECK (proposal_type IN (
                                'wbs_plan_append',
                                'wbs_plan_replace_draft',
                                'batch_reschedule',
                                'batch_delete'
                            )),
    risk_level              VARCHAR(16)  NOT NULL DEFAULT 'L2' CHECK (risk_level IN ('L2', 'L3')),
    status                  VARCHAR(32)  NOT NULL DEFAULT 'pending' CHECK (status IN (
                                'pending',
                                'applied',
                                'rejected',
                                'expired',
                                'superseded'
                            )),
    base_project_rev        BIGINT       NOT NULL CHECK (base_project_rev >= 1),
    applied_project_rev     BIGINT       NOT NULL DEFAULT 0 CHECK (applied_project_rev >= 0),
    anchor_slot             INT          NOT NULL DEFAULT 0,
    prompt_digest           VARCHAR(512) NOT NULL DEFAULT '',
    plan_payload_json       MEDIUMTEXT   NOT NULL DEFAULT ('{}'),
    dry_run_diff_json       MEDIUMTEXT   NOT NULL DEFAULT ('{}'),
    payload_hash            VARCHAR(64)  NOT NULL,
    confirm_token_hash      VARCHAR(64)  NOT NULL,
    idempotency_key         VARCHAR(128) NOT NULL DEFAULT '',
    expires_at_ms           BIGINT       NOT NULL,
    confirmed_at_ms         BIGINT       NOT NULL DEFAULT 0,
    created_at_ms           BIGINT       NOT NULL,
    updated_at_ms           BIGINT       NOT NULL,
    UNIQUE KEY uq_phg_ai_proposals_token_hash (confirm_token_hash),
    KEY idx_phg_ai_proposals_tenant_prj_status (tenant_id, project_id, status, created_at_ms DESC),
    KEY idx_phg_ai_proposals_tenant_actor_pending (tenant_id, actor_id, status, expires_at_ms),
    KEY idx_phg_ai_proposals_status_expires (status, expires_at_ms),
    CONSTRAINT fk_ai_proposals_project
        FOREIGN KEY (project_id) REFERENCES phg_projects(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
`,
	},
	{
		Version: 8,
		Name:    "0008_governance_audit_logs_mysql",
		DDL: `
CREATE TABLE IF NOT EXISTS phg_audit_logs (
    id              VARCHAR(64)  NOT NULL PRIMARY KEY,
    tenant_id       VARCHAR(64)  NOT NULL,
    seq_no          BIGINT       NOT NULL CHECK (seq_no >= 1),
    actor_id        VARCHAR(64)  NOT NULL,
    principal_type  VARCHAR(32)  NOT NULL
                                 CHECK (principal_type IN ('user_jwt', 'api_key', 'mcp_agent', 'public_portal', 'system')),
    key_id          VARCHAR(64)  NOT NULL DEFAULT '',
    action          VARCHAR(128) NOT NULL,
    risk_level      VARCHAR(16)  NOT NULL DEFAULT 'L3'
                                 CHECK (risk_level IN ('L1', 'L2', 'L3')),
    target_type     VARCHAR(64)  NOT NULL,
    target_id       VARCHAR(128) NOT NULL,
    request_id      VARCHAR(128) NOT NULL,
    client_ip       VARCHAR(128) NOT NULL DEFAULT '',
    payload_json    MEDIUMTEXT   NOT NULL DEFAULT ('{}'),
    created_at_ms   BIGINT       NOT NULL,
    prev_hash       VARCHAR(64)  NOT NULL,
    entry_hash      VARCHAR(64)  NOT NULL,
    CONSTRAINT chk_phg_audit_id_len        CHECK (CHAR_LENGTH(id) = 24),
    CONSTRAINT chk_phg_audit_prev_hash_len CHECK (CHAR_LENGTH(prev_hash) = 64),
    CONSTRAINT chk_phg_audit_hash_len      CHECK (CHAR_LENGTH(entry_hash) = 64),
    CONSTRAINT chk_phg_audit_payload_size  CHECK (LENGTH(payload_json) <= 16384),
    UNIQUE KEY ux_phg_audit_logs_tenant_seq (tenant_id, seq_no),
    KEY idx_phg_audit_logs_tenant_time (tenant_id, created_at_ms DESC, seq_no DESC),
    KEY idx_phg_audit_logs_tenant_action (tenant_id, action, seq_no DESC),
    KEY idx_phg_audit_logs_tenant_target (tenant_id, target_type, target_id, seq_no DESC),
    CONSTRAINT fk_phg_audit_logs_tenant
        FOREIGN KEY (tenant_id) REFERENCES phg_tenants(id) ON DELETE RESTRICT
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
`,
	},
	{
		Version: 9,
		Name:    "0009_activity_and_mytasks_indexes_mysql",
		// Activity & cross-project task indexes are already declared inline on phg_audit_logs & phg_tasks above.
		DDL: `SELECT 1;`,
	},
}

func computeStepChecksum(ddl string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(ddl)))
	return hex.EncodeToString(sum[:])
}

// MigrateMySQL bootstraps `phg_schema_migrations`, verifies SHA-256 checksums and downgrade guards,
// and applies all pending MySQL 8.0 migration steps (core + registered module steps) idempotently.
func (b *DBBundle) MigrateMySQL(ctx context.Context) error {
	if _, err := b.writePool.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS phg_schema_migrations (
    version         INT          PRIMARY KEY,
    name            VARCHAR(191) NOT NULL,
    checksum_sha256 VARCHAR(64)  NOT NULL,
    applied_at_ms   BIGINT       NOT NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`); err != nil {
		return fmt.Errorf("db: bootstrap mysql phg_schema_migrations: %w", err)
	}

	steps := MySQLMigrations()
	latest := LatestSchemaVersion()
	applied := make(map[int]string, len(steps))
	dbMaxVer := 0
	rows, err := b.writePool.QueryContext(ctx, `SELECT version, checksum_sha256 FROM phg_schema_migrations ORDER BY version ASC`)
	if err != nil {
		return fmt.Errorf("db: query mysql phg_schema_migrations: %w", err)
	}
	for rows.Next() {
		var ver int
		var sum string
		if sErr := rows.Scan(&ver, &sum); sErr != nil {
			_ = rows.Close()
			return sErr
		}
		applied[ver] = sum
		if ver > dbMaxVer {
			dbMaxVer = ver
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()

	if dbMaxVer > latest {
		return fmt.Errorf("db: mysql schema version %d is newer than binary max version %d", dbMaxVer, latest)
	}

	stepByVer := make(map[int]MigrationStep, len(steps))
	for _, st := range steps {
		stepByVer[st.Version] = st
	}
	for ver, storedSum := range applied {
		st, ok := stepByVer[ver]
		expectedSum := computeStepChecksum(st.DDL)
		if !ok || storedSum != expectedSum {
			return fmt.Errorf("db: mysql migration version %d checksum mismatch (stored=%s, expected=%s)", ver, storedSum, expectedSum)
		}
	}

	for _, st := range steps {
		if _, done := applied[st.Version]; done {
			continue
		}
		if err := execMySQLMigrationStep(ctx, b.writePool.ExecContext, st.DDL); err != nil {
			return fmt.Errorf("db: apply mysql migration %s: %w", st.Name, err)
		}
		checksum := computeStepChecksum(st.DDL)
		nowMs := time.Now().UTC().UnixMilli()
		if _, err := b.writePool.ExecContext(
			ctx,
			`INSERT INTO phg_schema_migrations (version, name, checksum_sha256, applied_at_ms) VALUES (?, ?, ?, ?)`,
			st.Version, st.Name, checksum, nowMs,
		); err != nil {
			return fmt.Errorf("db: record mysql migration %s: %w", st.Name, err)
		}
	}
	return nil
}

// execMySQLMigrationStep runs each semicolon-delimited DDL statement in order and tolerates
// idempotent duplicate-column (1060) and duplicate-key/constraint (1061, 3822) errors on
// ALTER TABLE ... ADD statements when replaying an unrecorded partial-DDL migration step.
func execMySQLMigrationStep(
	ctx context.Context,
	execFn func(ctx context.Context, query string, args ...any) (sql.Result, error),
	ddl string,
) error {
	for _, stmt := range splitMySQLStatements(ddl) {
		if _, err := execFn(ctx, stmt); err != nil {
			if isIdempotentMySQLAlterRetryErr(stmt, err) {
				continue
			}
			return err
		}
	}
	return nil
}

func isIdempotentMySQLAlterRetryErr(stmt string, err error) bool {
	if !isAlterTableAddStmt(stmt) {
		return false
	}
	var myErr *mysqlDriver.MySQLError
	if !errors.As(err, &myErr) || myErr == nil {
		return false
	}
	switch myErr.Number {
	case 1060, // ER_DUP_FIELDNAME: Duplicate column name
		1061, // ER_DUP_KEYNAME: Duplicate key name
		3822: // ER_CHECK_CONSTRAINT_DUP_NAME: Duplicate check constraint name
		return true
	default:
		return false
	}
}

func isAlterTableAddStmt(stmt string) bool {
	fields := strings.Fields(strings.ToUpper(stripLeadingSQLComments(stmt)))
	if len(fields) < 4 || fields[0] != "ALTER" || fields[1] != "TABLE" {
		return false
	}
	for i := 3; i < len(fields)-1; i++ {
		if fields[i] == "ADD" {
			switch fields[i+1] {
			case "COLUMN", "CONSTRAINT", "INDEX", "KEY", "UNIQUE":
				return true
			}
		}
	}
	return false
}

func stripLeadingSQLComments(s string) string {
	for {
		s = strings.TrimSpace(s)
		if strings.HasPrefix(s, "--") {
			if idx := strings.IndexByte(s, '\n'); idx >= 0 {
				s = s[idx+1:]
				continue
			}
			return ""
		}
		if strings.HasPrefix(s, "/*") {
			if idx := strings.Index(s[2:], "*/"); idx >= 0 {
				s = s[idx+4:]
				continue
			}
			return ""
		}
		return s
	}
}

// splitMySQLStatements splits a multi-statement MySQL DDL script on top-level semicolons,
// ignoring semicolons inside single/double/backtick quotes and SQL comments.
func splitMySQLStatements(ddl string) []string {
	var stmts []string
	var cur strings.Builder
	inSingle := false
	inDouble := false
	inBacktick := false
	inLineComment := false
	inBlockComment := false

	for i := 0; i < len(ddl); i++ {
		ch := ddl[i]
		next := byte(0)
		if i+1 < len(ddl) {
			next = ddl[i+1]
		}
		if inLineComment {
			cur.WriteByte(ch)
			if ch == '\n' {
				inLineComment = false
			}
			continue
		}
		if inBlockComment {
			cur.WriteByte(ch)
			if ch == '*' && next == '/' {
				cur.WriteByte(next)
				i++
				inBlockComment = false
			}
			continue
		}
		if inSingle {
			cur.WriteByte(ch)
			if ch == '\\' && i+1 < len(ddl) {
				cur.WriteByte(next)
				i++
				continue
			}
			if ch == '\'' {
				if next == '\'' {
					cur.WriteByte(next)
					i++
					continue
				}
				inSingle = false
			}
			continue
		}
		if inDouble {
			cur.WriteByte(ch)
			if ch == '\\' && i+1 < len(ddl) {
				cur.WriteByte(next)
				i++
				continue
			}
			if ch == '"' {
				if next == '"' {
					cur.WriteByte(next)
					i++
					continue
				}
				inDouble = false
			}
			continue
		}
		if inBacktick {
			cur.WriteByte(ch)
			if ch == '`' {
				if next == '`' {
					cur.WriteByte(next)
					i++
					continue
				}
				inBacktick = false
			}
			continue
		}

		if ch == '-' && next == '-' {
			cur.WriteByte(ch)
			cur.WriteByte(next)
			i++
			inLineComment = true
			continue
		}
		if ch == '/' && next == '*' {
			cur.WriteByte(ch)
			cur.WriteByte(next)
			i++
			inBlockComment = true
			continue
		}
		if ch == '\'' {
			inSingle = true
			cur.WriteByte(ch)
			continue
		}
		if ch == '"' {
			inDouble = true
			cur.WriteByte(ch)
			continue
		}
		if ch == '`' {
			inBacktick = true
			cur.WriteByte(ch)
			continue
		}
		if ch == ';' {
			if trimmed := strings.TrimSpace(cur.String()); trimmed != "" && stripLeadingSQLComments(trimmed) != "" {
				stmts = append(stmts, trimmed)
			}
			cur.Reset()
			continue
		}
		cur.WriteByte(ch)
	}
	if trimmed := strings.TrimSpace(cur.String()); trimmed != "" && stripLeadingSQLComments(trimmed) != "" {
		stmts = append(stmts, trimmed)
	}
	return stmts
}

func (b *DBBundle) currentMySQLSchemaVersion(ctx context.Context) (int, error) {
	var ver int
	if err := b.readPool.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM phg_schema_migrations`).Scan(&ver); err != nil {
		return 0, err
	}
	return ver, nil
}
