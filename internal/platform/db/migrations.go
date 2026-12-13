package db

import (
	"context"
	"fmt"
)

// MigrationStep defines an ordered topological DDL migration unit.
type MigrationStep struct {
	Version int
	Name    string
	DDL     string
}

// TopologicalMigrations holds the core SQLite steps (v1–v9) in strict foreign-key topological order
// (version tracked via SQLite PRAGMA user_version). Feature modules append further steps through the
// registry in migrations_registry.go instead of editing this slice.
var TopologicalMigrations = []MigrationStep{
	{
		Version: 1,
		Name:    "0001_auth_foundation",
		DDL: `
CREATE TABLE IF NOT EXISTS phg_tenants (
    id              TEXT    PRIMARY KEY,
    tenant_id       TEXT    NOT NULL,
    slug            TEXT    NOT NULL,
    name            TEXT    NOT NULL,
    plan_tier       TEXT    NOT NULL DEFAULT 'free'
                            CHECK (plan_tier IN ('ce', 'free', 'team', 'enterprise')),
    status          TEXT    NOT NULL DEFAULT 'active'
                            CHECK (status IN ('active', 'suspended', 'archived')),
    tokeny_org_id   TEXT    NOT NULL DEFAULT '',
    settings_json   TEXT    NOT NULL DEFAULT '{}',
    created_at_ms   BIGINT  NOT NULL,
    updated_at_ms   BIGINT  NOT NULL,
    CONSTRAINT chk_phg_tenants_self_scope CHECK (tenant_id = id),
    CONSTRAINT chk_phg_tenants_slug_len   CHECK (LENGTH(slug) BETWEEN 3 AND 48),
    CONSTRAINT chk_phg_tenants_name_len   CHECK (LENGTH(name) BETWEEN 1 AND 100)
);

CREATE UNIQUE INDEX IF NOT EXISTS ux_phg_tenants_slug
    ON phg_tenants (slug);

CREATE INDEX IF NOT EXISTS idx_phg_tenants_tokeny_org
    ON phg_tenants (tokeny_org_id)
    WHERE tokeny_org_id <> '';

CREATE TABLE IF NOT EXISTS phg_users (
    id                   TEXT    PRIMARY KEY,
    tenant_id            TEXT    NOT NULL REFERENCES phg_tenants(id) ON DELETE RESTRICT,
    email                TEXT    NOT NULL,
    display_name         TEXT    NOT NULL,
    password_hash        TEXT    NOT NULL DEFAULT '',
    auth_provider        TEXT    NOT NULL DEFAULT 'local'
                                 CHECK (auth_provider IN ('local', 'tokeny_oidc', 'hybrid')),
    external_sub         TEXT    NOT NULL DEFAULT '',
    avatar_color         TEXT    NOT NULL DEFAULT '#4F46E5',
    status               TEXT    NOT NULL DEFAULT 'active'
                                 CHECK (status IN ('active', 'disabled')),
    session_ver          BIGINT  NOT NULL DEFAULT 1 CHECK (session_ver >= 1),
    consumed_nonces_json TEXT    NOT NULL DEFAULT '{}',
    last_login_at_ms     BIGINT  NOT NULL DEFAULT 0,
    created_at_ms        BIGINT  NOT NULL,
    updated_at_ms        BIGINT  NOT NULL,
    CONSTRAINT chk_phg_users_email_len  CHECK (LENGTH(email) BETWEEN 3 AND 254),
    CONSTRAINT chk_phg_users_name_len   CHECK (LENGTH(display_name) BETWEEN 1 AND 64),
    CONSTRAINT chk_phg_users_nonces_len CHECK (LENGTH(consumed_nonces_json) <= 8192)
);

CREATE UNIQUE INDEX IF NOT EXISTS ux_phg_users_email
    ON phg_users (email);

CREATE UNIQUE INDEX IF NOT EXISTS ux_phg_users_external_sub
    ON phg_users (external_sub)
    WHERE external_sub <> '';

CREATE INDEX IF NOT EXISTS idx_phg_users_tenant_status
    ON phg_users (tenant_id, status);

CREATE TABLE IF NOT EXISTS phg_workspaces (
    id              TEXT    PRIMARY KEY,
    tenant_id       TEXT    NOT NULL REFERENCES phg_tenants(id) ON DELETE CASCADE,
    slug            TEXT    NOT NULL,
    name            TEXT    NOT NULL,
    description     TEXT    NOT NULL DEFAULT '',
    is_default      INTEGER NOT NULL DEFAULT 0 CHECK (is_default IN (0, 1)),
    status          TEXT    NOT NULL DEFAULT 'active'
                            CHECK (status IN ('active', 'archived')),
    settings_json   TEXT    NOT NULL DEFAULT '{}',
    created_by      TEXT    NOT NULL REFERENCES phg_users(id) ON DELETE RESTRICT,
    created_at_ms   BIGINT  NOT NULL,
    updated_at_ms   BIGINT  NOT NULL,
    CONSTRAINT chk_phg_workspaces_slug_len CHECK (LENGTH(slug) BETWEEN 2 AND 48),
    CONSTRAINT chk_phg_workspaces_name_len CHECK (LENGTH(name) BETWEEN 1 AND 80)
);

CREATE UNIQUE INDEX IF NOT EXISTS ux_phg_workspaces_tenant_slug
    ON phg_workspaces (tenant_id, slug);

CREATE INDEX IF NOT EXISTS idx_phg_workspaces_tenant_status
    ON phg_workspaces (tenant_id, status);

CREATE TABLE IF NOT EXISTS phg_workspace_members (
    workspace_id    TEXT    NOT NULL REFERENCES phg_workspaces(id) ON DELETE CASCADE,
    user_id         TEXT    NOT NULL REFERENCES phg_users(id) ON DELETE CASCADE,
    tenant_id       TEXT    NOT NULL REFERENCES phg_tenants(id) ON DELETE CASCADE,
    role            TEXT    NOT NULL DEFAULT 'member'
                            CHECK (role IN ('owner', 'admin', 'member', 'viewer')),
    invited_by      TEXT    NOT NULL DEFAULT '',
    created_at_ms   BIGINT  NOT NULL,
    updated_at_ms   BIGINT  NOT NULL,
    PRIMARY KEY (workspace_id, user_id)
);

CREATE INDEX IF NOT EXISTS idx_phg_ws_members_tenant_user
    ON phg_workspace_members (tenant_id, user_id);

CREATE INDEX IF NOT EXISTS idx_phg_ws_members_tenant_ws_role
    ON phg_workspace_members (tenant_id, workspace_id, role);

CREATE TABLE IF NOT EXISTS phg_api_keys (
    id                    TEXT    PRIMARY KEY,
    tenant_id             TEXT    NOT NULL REFERENCES phg_tenants(id) ON DELETE CASCADE,
    workspace_id          TEXT    NOT NULL REFERENCES phg_workspaces(id) ON DELETE CASCADE,
    created_by            TEXT    NOT NULL REFERENCES phg_users(id) ON DELETE CASCADE,
    name                  TEXT    NOT NULL,
    key_prefix            TEXT    NOT NULL,
    secret_hash           TEXT    NOT NULL,
    scopes_json           TEXT    NOT NULL DEFAULT '[]',
    allowed_projects_json TEXT    NOT NULL DEFAULT '[]',
    status                TEXT    NOT NULL DEFAULT 'active'
                                  CHECK (status IN ('active', 'revoked')),
    expires_at_ms         BIGINT  NOT NULL DEFAULT 0 CHECK (expires_at_ms >= 0),
    last_used_at_ms       BIGINT  NOT NULL DEFAULT 0,
    revoked_at_ms         BIGINT  NOT NULL DEFAULT 0,
    created_at_ms         BIGINT  NOT NULL,
    updated_at_ms         BIGINT  NOT NULL,
    CONSTRAINT chk_phg_api_keys_prefix_len CHECK (LENGTH(key_prefix) = 12),
    CONSTRAINT chk_phg_api_keys_hash_len   CHECK (LENGTH(secret_hash) = 64),
    CONSTRAINT chk_phg_api_keys_name_len   CHECK (LENGTH(name) BETWEEN 1 AND 64)
);

CREATE UNIQUE INDEX IF NOT EXISTS ux_phg_api_keys_secret_hash
    ON phg_api_keys (secret_hash);

CREATE INDEX IF NOT EXISTS idx_phg_api_keys_tenant_ws_status
    ON phg_api_keys (tenant_id, workspace_id, status);

CREATE INDEX IF NOT EXISTS idx_phg_api_keys_creator
    ON phg_api_keys (tenant_id, created_by);
`,
	},
	{
		Version: 2,
		Name:    "0002_calendars",
		DDL: `
CREATE TABLE IF NOT EXISTS phg_calendars (
    id              TEXT    NOT NULL PRIMARY KEY,
    tenant_id       TEXT    NOT NULL,
    code            TEXT    NOT NULL,
    name            TEXT    NOT NULL CHECK (length(name) BETWEEN 1 AND 80),
    timezone_iana   TEXT    NOT NULL DEFAULT 'Asia/Shanghai',
    workweek_mask   INTEGER NOT NULL DEFAULT 62 CHECK (workweek_mask BETWEEN 0 AND 127),
    overrides_json  TEXT    NOT NULL DEFAULT '[]',
    is_builtin      INTEGER NOT NULL DEFAULT 0 CHECK (is_builtin IN (0, 1)),
    is_default      INTEGER NOT NULL DEFAULT 0 CHECK (is_default IN (0, 1)),
    version         BIGINT  NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms   BIGINT  NOT NULL,
    updated_at_ms   BIGINT  NOT NULL,
    CONSTRAINT uq_phg_calendars_tenant_code UNIQUE (tenant_id, code)
);

CREATE INDEX IF NOT EXISTS idx_phg_calendars_tenant_default
    ON phg_calendars (tenant_id, is_default DESC, created_at_ms ASC);
`,
	},
	{
		Version: 3,
		Name:    "0003_projects_and_wbs",
		DDL: `
CREATE TABLE IF NOT EXISTS phg_projects (
    id                  TEXT    NOT NULL PRIMARY KEY,
    tenant_id           TEXT    NOT NULL,
    workspace_id        TEXT    NOT NULL,
    calendar_id         TEXT    NOT NULL,
    code                TEXT    NOT NULL,
    name                TEXT    NOT NULL,
    description         TEXT    NOT NULL DEFAULT '',
    status              TEXT    NOT NULL DEFAULT 'planning'
                        CHECK (status IN ('planning', 'active', 'on_hold', 'completed', 'archived')),
    health_status       TEXT    NOT NULL DEFAULT 'on_track'
                        CHECK (health_status IN ('on_track', 'at_risk', 'off_track')),
    health_score        INTEGER NOT NULL DEFAULT 100
                        CHECK (health_score BETWEEN 0 AND 100),
    anchor_start_slot   INTEGER NOT NULL CHECK (anchor_start_slot BETWEEN 0 AND 21915),
    calc_start_slot     INTEGER NOT NULL CHECK (calc_start_slot BETWEEN 0 AND 21916),
    calc_end_slot       INTEGER NOT NULL CHECK (calc_end_slot BETWEEN 0 AND 21916 AND calc_end_slot >= calc_start_slot),
    progress_pct        INTEGER NOT NULL DEFAULT 0 CHECK (progress_pct BETWEEN 0 AND 100),
    task_count          INTEGER NOT NULL DEFAULT 0 CHECK (task_count >= 0),
    critical_task_count INTEGER NOT NULL DEFAULT 0 CHECK (critical_task_count >= 0),
    active_baseline_id  TEXT,
    template_slug       TEXT    NOT NULL DEFAULT '',
    settings_json       TEXT    NOT NULL DEFAULT '{}',
    owner_id            TEXT    NOT NULL,
    rev                 BIGINT  NOT NULL DEFAULT 1 CHECK (rev >= 1),
    completed_at_ms     BIGINT  CHECK (completed_at_ms IS NULL OR completed_at_ms >= 0),
    archived_at_ms      BIGINT  CHECK (archived_at_ms IS NULL OR archived_at_ms >= 0),
    created_at_ms       BIGINT  NOT NULL,
    updated_at_ms       BIGINT  NOT NULL,
    CONSTRAINT uq_phg_projects_ws_code UNIQUE (tenant_id, workspace_id, code),
    CONSTRAINT fk_phg_projects_workspace
        FOREIGN KEY (workspace_id) REFERENCES phg_workspaces(id) ON DELETE CASCADE,
    CONSTRAINT fk_phg_projects_calendar
        FOREIGN KEY (calendar_id) REFERENCES phg_calendars(id) ON DELETE RESTRICT
);

CREATE INDEX IF NOT EXISTS idx_phg_projects_tenant_ws_status
    ON phg_projects (tenant_id, workspace_id, status, updated_at_ms DESC);

CREATE INDEX IF NOT EXISTS idx_phg_projects_tenant_cal
    ON phg_projects (tenant_id, calendar_id);

CREATE TABLE IF NOT EXISTS phg_milestones (
    id                    TEXT    NOT NULL PRIMARY KEY,
    tenant_id             TEXT    NOT NULL,
    project_id            TEXT    NOT NULL,
    name                  TEXT    NOT NULL,
    description           TEXT    NOT NULL DEFAULT '',
    target_slot           INTEGER NOT NULL CHECK (target_slot BETWEEN 0 AND 21916),
    predicted_slot        INTEGER NOT NULL CHECK (predicted_slot BETWEEN 0 AND 21916),
    status                TEXT    NOT NULL DEFAULT 'upcoming'
                          CHECK (status IN ('upcoming', 'achieved', 'at_risk', 'overdue')),
    owner_id              TEXT,
    sort_key              TEXT    NOT NULL COLLATE "C" CHECK (length(sort_key) BETWEEN 1 AND 64),
    deliverable_urls_json TEXT    NOT NULL DEFAULT '[]',
    achieved_at_ms        BIGINT  CHECK (achieved_at_ms IS NULL OR achieved_at_ms >= 0),
    created_at_ms         BIGINT  NOT NULL,
    updated_at_ms         BIGINT  NOT NULL,
    CONSTRAINT uq_phg_milestones_prj_sort UNIQUE (tenant_id, project_id, sort_key),
    CONSTRAINT fk_phg_milestones_project
        FOREIGN KEY (project_id) REFERENCES phg_projects(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_phg_milestones_tenant_prj_sort
    ON phg_milestones (tenant_id, project_id, sort_key ASC);

CREATE INDEX IF NOT EXISTS idx_phg_milestones_tenant_prj_slot
    ON phg_milestones (tenant_id, project_id, target_slot ASC);

CREATE TABLE IF NOT EXISTS phg_tasks (
    id                    TEXT    NOT NULL PRIMARY KEY,
    tenant_id             TEXT    NOT NULL,
    project_id            TEXT    NOT NULL,
    parent_task_id        TEXT,
    milestone_id          TEXT,
    wbs_depth             INTEGER NOT NULL DEFAULT 1 CHECK (wbs_depth BETWEEN 1 AND 5),
    sort_key              TEXT    NOT NULL COLLATE "C" CHECK (length(sort_key) BETWEEN 1 AND 64),
    kanban_sort_key       TEXT    NOT NULL COLLATE "C" CHECK (length(kanban_sort_key) BETWEEN 1 AND 64),
    is_summary            INTEGER NOT NULL DEFAULT 0 CHECK (is_summary IN (0, 1)),
    title                 TEXT    NOT NULL CHECK (length(title) BETWEEN 1 AND 200),
    description           TEXT    NOT NULL DEFAULT '',
    internal_note         TEXT    NOT NULL DEFAULT '',
    status                TEXT    NOT NULL DEFAULT 'todo'
                          CHECK (status IN ('backlog', 'todo', 'in_progress', 'blocked', 'in_review', 'done', 'cancelled')),
    priority              TEXT    NOT NULL DEFAULT 'medium'
                          CHECK (priority IN ('low', 'medium', 'high', 'urgent')),
    assignee_id           TEXT,
    allocation_pct        INTEGER NOT NULL DEFAULT 100 CHECK (allocation_pct BETWEEN 10 AND 200),
    duration_half_days    INTEGER NOT NULL DEFAULT 2 CHECK (duration_half_days BETWEEN 0 AND 1460),
    constraint_start_slot INTEGER NOT NULL DEFAULT -1 CHECK (constraint_start_slot BETWEEN -1 AND 21915),
    start_slot            INTEGER NOT NULL CHECK (start_slot BETWEEN 0 AND 21916),
    end_slot              INTEGER NOT NULL CHECK (end_slot BETWEEN 0 AND 21916 AND end_slot >= start_slot),
    ls_slot               INTEGER NOT NULL CHECK (ls_slot BETWEEN 0 AND 21916),
    lf_slot               INTEGER NOT NULL CHECK (lf_slot BETWEEN 0 AND 21916 AND lf_slot >= ls_slot),
    total_float_half_days INTEGER NOT NULL DEFAULT 0,
    free_float_half_days  INTEGER NOT NULL DEFAULT 0 CHECK (free_float_half_days >= 0),
    is_critical           INTEGER NOT NULL DEFAULT 0 CHECK (is_critical IN (0, 1)),
    progress_pct          INTEGER NOT NULL DEFAULT 0 CHECK (progress_pct BETWEEN 0 AND 100),
    blocked_reason        TEXT    NOT NULL DEFAULT '',
    tags_json             TEXT    NOT NULL DEFAULT '[]',
    deliverable_urls_json TEXT    NOT NULL DEFAULT '[]',
    created_by            TEXT    NOT NULL,
    completed_at_ms       BIGINT  CHECK (completed_at_ms IS NULL OR completed_at_ms >= 0),
    created_at_ms         BIGINT  NOT NULL,
    updated_at_ms         BIGINT  NOT NULL,
    CONSTRAINT uq_phg_tasks_sibling_sort
        UNIQUE (tenant_id, project_id, parent_task_id, sort_key),
    CONSTRAINT fk_phg_tasks_project
        FOREIGN KEY (project_id) REFERENCES phg_projects(id) ON DELETE CASCADE,
    CONSTRAINT fk_phg_tasks_parent
        FOREIGN KEY (parent_task_id) REFERENCES phg_tasks(id) ON DELETE CASCADE,
    CONSTRAINT fk_phg_tasks_milestone
        FOREIGN KEY (milestone_id) REFERENCES phg_milestones(id) ON DELETE SET NULL,
    CONSTRAINT chk_phg_tasks_self_parent
        CHECK (parent_task_id IS NULL OR parent_task_id <> id)
);

CREATE UNIQUE INDEX IF NOT EXISTS ux_phg_tasks_root_sort
    ON phg_tasks (tenant_id, project_id, sort_key)
    WHERE parent_task_id IS NULL;

CREATE INDEX IF NOT EXISTS idx_phg_tasks_tenant_prj_parent_sort
    ON phg_tasks (tenant_id, project_id, parent_task_id, sort_key ASC);

CREATE UNIQUE INDEX IF NOT EXISTS ux_phg_tasks_tenant_prj_status_kanban
    ON phg_tasks (tenant_id, project_id, status, kanban_sort_key ASC);

CREATE INDEX IF NOT EXISTS idx_phg_tasks_tenant_prj_assignee_slot
    ON phg_tasks (tenant_id, project_id, assignee_id, start_slot, end_slot);

CREATE INDEX IF NOT EXISTS idx_phg_tasks_tenant_prj_milestone
    ON phg_tasks (tenant_id, project_id, milestone_id);

CREATE TABLE IF NOT EXISTS phg_baselines (
    id                  TEXT    NOT NULL PRIMARY KEY,
    tenant_id           TEXT    NOT NULL,
    project_id          TEXT    NOT NULL,
    name                TEXT    NOT NULL CHECK (length(name) BETWEEN 1 AND 80),
    note                TEXT    NOT NULL DEFAULT '',
    captured_rev        BIGINT  NOT NULL CHECK (captured_rev >= 1),
    project_start_slot  INTEGER NOT NULL CHECK (project_start_slot BETWEEN 0 AND 21916),
    project_end_slot    INTEGER NOT NULL CHECK (project_end_slot BETWEEN 0 AND 21916),
    task_count          INTEGER NOT NULL CHECK (task_count >= 0),
    milestone_count     INTEGER NOT NULL DEFAULT 0 CHECK (milestone_count >= 0),
    snapshot_json       TEXT    NOT NULL,
    captured_by         TEXT    NOT NULL,
    created_at_ms       BIGINT  NOT NULL,
    updated_at_ms       BIGINT  NOT NULL,
    CONSTRAINT fk_phg_baselines_project
        FOREIGN KEY (project_id) REFERENCES phg_projects(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_phg_baselines_tenant_prj_created
    ON phg_baselines (tenant_id, project_id, created_at_ms DESC);
`,
	},
	{
		Version: 4,
		Name:    "0004_dependencies",
		DDL: `
CREATE TABLE IF NOT EXISTS phg_dependencies (
    id              TEXT    NOT NULL PRIMARY KEY,
    tenant_id       TEXT    NOT NULL,
    project_id      TEXT    NOT NULL,
    pred_task_id    TEXT    NOT NULL,
    succ_task_id    TEXT    NOT NULL,
    dep_type        TEXT    NOT NULL DEFAULT 'FS'
                    CHECK (dep_type IN ('FS', 'SS', 'FF', 'SF')),
    lag_half_days   INTEGER NOT NULL DEFAULT 0
                    CHECK (lag_half_days BETWEEN -1460 AND 1460),
    created_at_ms   BIGINT  NOT NULL,
    updated_at_ms   BIGINT  NOT NULL,
    CONSTRAINT fk_phg_deps_project
        FOREIGN KEY (project_id) REFERENCES phg_projects(id) ON DELETE CASCADE,
    CONSTRAINT fk_phg_deps_pred
        FOREIGN KEY (pred_task_id) REFERENCES phg_tasks(id) ON DELETE CASCADE,
    CONSTRAINT fk_phg_deps_succ
        FOREIGN KEY (succ_task_id) REFERENCES phg_tasks(id) ON DELETE CASCADE,
    CONSTRAINT chk_phg_deps_no_self_loop
        CHECK (pred_task_id <> succ_task_id),
    CONSTRAINT uq_phg_deps_proj_pair
        UNIQUE (project_id, pred_task_id, succ_task_id)
);

CREATE INDEX IF NOT EXISTS idx_phg_deps_tenant_project
    ON phg_dependencies (tenant_id, project_id);

CREATE INDEX IF NOT EXISTS idx_phg_deps_succ_lookup
    ON phg_dependencies (tenant_id, project_id, succ_task_id);
`,
	},
	{
		Version: 5,
		Name:    "0005_portal_share_links",
		DDL: `
CREATE TABLE IF NOT EXISTS phg_share_links (
    id                  TEXT    NOT NULL PRIMARY KEY,
    tenant_id           TEXT    NOT NULL REFERENCES phg_tenants(id) ON DELETE CASCADE,
    workspace_id        TEXT    NOT NULL REFERENCES phg_workspaces(id) ON DELETE CASCADE,
    project_id          TEXT    NOT NULL REFERENCES phg_projects(id) ON DELETE CASCADE,
    label               TEXT    NOT NULL DEFAULT '甲方进度看板',
    token_prefix        TEXT    NOT NULL,
    token_hash          TEXT    NOT NULL,
    status              TEXT    NOT NULL DEFAULT 'active'
                        CHECK (status IN ('active', 'expired', 'revoked')),
    has_passcode        INTEGER NOT NULL DEFAULT 0
                        CHECK (has_passcode IN (0, 1)),
    access_code_hash    TEXT    NOT NULL DEFAULT '',
    hide_assignees      INTEGER NOT NULL DEFAULT 1
                        CHECK (hide_assignees IN (0, 1)),
    show_baseline_diff  INTEGER NOT NULL DEFAULT 1
                        CHECK (show_baseline_diff IN (0, 1)),
    pinned_baseline_id  TEXT    NOT NULL DEFAULT '',
    banner_text         TEXT    NOT NULL DEFAULT '',
    session_epoch       INTEGER NOT NULL DEFAULT 1,
    expires_at_ms       BIGINT  NOT NULL DEFAULT 0,
    last_accessed_at_ms BIGINT  NOT NULL DEFAULT 0,
    access_count        BIGINT  NOT NULL DEFAULT 0,
    created_by          TEXT    NOT NULL,
    revoked_by          TEXT    NOT NULL DEFAULT '',
    revoked_at_ms       BIGINT  NOT NULL DEFAULT 0,
    created_at_ms       BIGINT  NOT NULL,
    updated_at_ms       BIGINT  NOT NULL
);

CREATE UNIQUE INDEX IF NOT EXISTS uk_phg_share_links_token_hash
    ON phg_share_links (token_hash);

CREATE INDEX IF NOT EXISTS idx_phg_share_links_tenant_project
    ON phg_share_links (tenant_id, project_id, status, created_at_ms DESC);
`,
	},
	{
		Version: 6,
		Name:    "0006_ai_proposals",
		DDL: `
CREATE TABLE IF NOT EXISTS phg_ai_proposals (
    id                      TEXT    NOT NULL PRIMARY KEY,
    tenant_id               TEXT    NOT NULL,
    workspace_id            TEXT    NOT NULL,
    project_id              TEXT    NOT NULL,
    actor_id                TEXT    NOT NULL,
    key_id                  TEXT    NOT NULL DEFAULT '',
    source_channel          TEXT    NOT NULL CHECK (source_channel IN ('web_copilot', 'mcp_tool')),
    engine_mode             TEXT    NOT NULL CHECK (engine_mode IN ('deterministic', 'tokeny_gateway', 'byok')),
    degraded_fallback       INTEGER NOT NULL DEFAULT 0 CHECK (degraded_fallback IN (0, 1)),
    proposal_type           TEXT    NOT NULL CHECK (proposal_type IN (
                                'wbs_plan_append',
                                'wbs_plan_replace_draft',
                                'batch_reschedule',
                                'batch_delete'
                            )),
    risk_level              TEXT    NOT NULL DEFAULT 'L2' CHECK (risk_level IN ('L2', 'L3')),
    status                  TEXT    NOT NULL DEFAULT 'pending' CHECK (status IN (
                                'pending',
                                'applied',
                                'rejected',
                                'expired',
                                'superseded'
                            )),
    base_project_rev        BIGINT  NOT NULL CHECK (base_project_rev >= 1),
    applied_project_rev     BIGINT  NOT NULL DEFAULT 0 CHECK (applied_project_rev >= 0),
    anchor_slot             INTEGER NOT NULL DEFAULT 0,
    prompt_digest           TEXT    NOT NULL DEFAULT '',
    plan_payload_json       TEXT    NOT NULL DEFAULT '{}',
    dry_run_diff_json       TEXT    NOT NULL DEFAULT '{}',
    payload_hash            TEXT    NOT NULL,
    confirm_token_hash      TEXT    NOT NULL,
    idempotency_key         TEXT    NOT NULL DEFAULT '',
    expires_at_ms           BIGINT  NOT NULL,
    confirmed_at_ms         BIGINT  NOT NULL DEFAULT 0,
    created_at_ms           BIGINT  NOT NULL,
    updated_at_ms           BIGINT  NOT NULL,
    CONSTRAINT fk_ai_proposals_project
        FOREIGN KEY (project_id) REFERENCES phg_projects (id) ON DELETE CASCADE
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_phg_ai_proposals_token_hash
    ON phg_ai_proposals (confirm_token_hash);

CREATE INDEX IF NOT EXISTS idx_phg_ai_proposals_tenant_prj_status
    ON phg_ai_proposals (tenant_id, project_id, status, created_at_ms DESC);

CREATE INDEX IF NOT EXISTS idx_phg_ai_proposals_tenant_actor_pending
    ON phg_ai_proposals (tenant_id, actor_id, status, expires_at_ms);

CREATE INDEX IF NOT EXISTS idx_phg_ai_proposals_status_expires
    ON phg_ai_proposals (status, expires_at_ms);
`,
	},
	{
		Version: 8,
		Name:    "0008_governance_audit_logs",
		DDL: `
CREATE TABLE IF NOT EXISTS phg_audit_logs (
    id              TEXT    PRIMARY KEY,
    tenant_id       TEXT    NOT NULL REFERENCES phg_tenants(id) ON DELETE RESTRICT,
    seq_no          BIGINT  NOT NULL CHECK (seq_no >= 1),
    actor_id        TEXT    NOT NULL,
    principal_type  TEXT    NOT NULL
                            CHECK (principal_type IN ('user_jwt', 'api_key', 'mcp_agent', 'public_portal', 'system')),
    key_id          TEXT    NOT NULL DEFAULT '',
    action          TEXT    NOT NULL,
    risk_level      TEXT    NOT NULL DEFAULT 'L3'
                            CHECK (risk_level IN ('L1', 'L2', 'L3')),
    target_type     TEXT    NOT NULL,
    target_id       TEXT    NOT NULL,
    request_id      TEXT    NOT NULL,
    client_ip       TEXT    NOT NULL DEFAULT '',
    payload_json    TEXT    NOT NULL DEFAULT '{}',
    created_at_ms   BIGINT  NOT NULL,
    prev_hash       TEXT    NOT NULL,
    entry_hash      TEXT    NOT NULL,
    CONSTRAINT chk_phg_audit_id_len        CHECK (LENGTH(id) = 24),
    CONSTRAINT chk_phg_audit_prev_hash_len CHECK (LENGTH(prev_hash) = 64),
    CONSTRAINT chk_phg_audit_hash_len      CHECK (LENGTH(entry_hash) = 64),
    CONSTRAINT chk_phg_audit_payload_size  CHECK (LENGTH(payload_json) <= 16384)
);

CREATE UNIQUE INDEX IF NOT EXISTS ux_phg_audit_logs_tenant_seq
    ON phg_audit_logs (tenant_id, seq_no);

CREATE INDEX IF NOT EXISTS idx_phg_audit_logs_tenant_time
    ON phg_audit_logs (tenant_id, created_at_ms DESC, seq_no DESC);

CREATE INDEX IF NOT EXISTS idx_phg_audit_logs_tenant_action
    ON phg_audit_logs (tenant_id, action, seq_no DESC);
`,
	},
	{
		Version: 9,
		Name:    "0009_activity_and_mytasks_indexes",
		DDL: `
CREATE INDEX IF NOT EXISTS idx_phg_audit_logs_tenant_target
    ON phg_audit_logs (tenant_id, target_type, target_id, seq_no DESC);

CREATE INDEX IF NOT EXISTS idx_phg_tasks_tenant_assignee_open
    ON phg_tasks (tenant_id, assignee_id, is_summary, status);
`,
	},
}

// Migrate applies all pending migration steps (core + registered module steps) idempotently.
func (b *DBBundle) Migrate(ctx context.Context) error {
	if err := ValidateMigrations(); err != nil {
		return err
	}
	if b.driver == "mysql" {
		return b.MigrateMySQL(ctx)
	}
	return b.WithTx(ctx, func(txCtx context.Context, tx Tx) error {
		currVer, err := b.readUserVersionInTx(txCtx, tx)
		if err != nil {
			return err
		}
		appliedVer := currVer
		for _, step := range SQLiteMigrations() {
			if currVer >= step.Version {
				continue
			}
			if _, err := tx.ExecContext(txCtx, step.DDL); err != nil {
				return fmt.Errorf("db: migration %s failed: %w", step.Name, err)
			}
			appliedVer = step.Version
		}
		if b.driver == "sqlite" && appliedVer > currVer {
			if _, err := tx.ExecContext(txCtx, fmt.Sprintf("PRAGMA user_version = %d", appliedVer)); err != nil {
				return fmt.Errorf("db: set user_version %d: %w", appliedVer, err)
			}
		}
		return nil
	})
}

// CurrentSchemaVersion returns the applied schema version (target == LatestSchemaVersion).
func (b *DBBundle) CurrentSchemaVersion(ctx context.Context) (int, error) {
	switch b.driver {
	case "sqlite":
		var ver int
		if err := b.QueryRowContext(ctx, "PRAGMA user_version").Scan(&ver); err != nil {
			return 0, err
		}
		return ver, nil
	case "mysql":
		return b.currentMySQLSchemaVersion(ctx)
	default:
		return LatestSchemaVersion(), nil
	}
}

func (b *DBBundle) readUserVersionInTx(ctx context.Context, tx Tx) (int, error) {
	if b.driver != "sqlite" {
		return 0, nil
	}
	var ver int
	if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&ver); err != nil {
		return 0, err
	}
	return ver, nil
}
