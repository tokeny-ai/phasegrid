package db

// v16 portfolio & reports module (D09 §3 / §4.9 / §4.12):
// - phg_portfolios: workspace-scoped project groupings with optional hourly cost rate (cents/h) for CPI
// - phg_portfolio_projects: portfolio <-> project memberships
// - phg_cross_dependencies: cross-project external predecessor links (task|milestone -> task, FS|SS + lag)
// - phg_report_snapshots: daily per-project status & earned-value snapshots for CFD and trend charts
// Every table carries tenant_id and stays in strict parity across SQLite and MySQL 8.0.
func init() {
	registerMigration(MigrationStep{
		Version: 16,
		Name:    "0016_portfolio_and_reports",
		DDL: `
CREATE TABLE IF NOT EXISTS phg_portfolios (
    id                     TEXT    NOT NULL PRIMARY KEY,
    tenant_id              TEXT    NOT NULL,
    workspace_id           TEXT    NOT NULL,
    name                   TEXT    NOT NULL CHECK (length(name) BETWEEN 1 AND 120),
    description            TEXT    NOT NULL DEFAULT '',
    owner_id               TEXT    NOT NULL,
    hourly_cost_rate_cents BIGINT  NOT NULL DEFAULT 0 CHECK (hourly_cost_rate_cents >= 0),
    created_by             TEXT    NOT NULL,
    created_at_ms          BIGINT  NOT NULL,
    updated_at_ms          BIGINT  NOT NULL,
    CONSTRAINT fk_phg_portfolios_workspace
        FOREIGN KEY (workspace_id) REFERENCES phg_workspaces(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_phg_portfolios_tenant_ws
    ON phg_portfolios (tenant_id, workspace_id);

CREATE TABLE IF NOT EXISTS phg_portfolio_projects (
    tenant_id       TEXT    NOT NULL,
    portfolio_id    TEXT    NOT NULL,
    project_id      TEXT    NOT NULL,
    position        INTEGER NOT NULL DEFAULT 0,
    added_at_ms     BIGINT  NOT NULL,
    PRIMARY KEY (portfolio_id, project_id),
    CONSTRAINT fk_phg_portfolio_projects_portfolio
        FOREIGN KEY (portfolio_id) REFERENCES phg_portfolios(id) ON DELETE CASCADE,
    CONSTRAINT fk_phg_portfolio_projects_project
        FOREIGN KEY (project_id) REFERENCES phg_projects(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_phg_portfolio_projects_tenant_prj
    ON phg_portfolio_projects (tenant_id, project_id);

CREATE TABLE IF NOT EXISTS phg_cross_dependencies (
    id               TEXT    NOT NULL PRIMARY KEY,
    tenant_id        TEXT    NOT NULL,
    workspace_id     TEXT    NOT NULL,
    pred_project_id  TEXT    NOT NULL,
    pred_target_type TEXT    NOT NULL CHECK (pred_target_type IN ('task', 'milestone')),
    pred_target_id   TEXT    NOT NULL,
    succ_project_id  TEXT    NOT NULL,
    succ_task_id     TEXT    NOT NULL,
    dep_type         TEXT    NOT NULL DEFAULT 'FS' CHECK (dep_type IN ('FS', 'SS')),
    lag_half_days    INTEGER NOT NULL DEFAULT 0 CHECK (lag_half_days BETWEEN -1460 AND 1460),
    last_synced_slot INTEGER NOT NULL DEFAULT -1,
    created_by       TEXT    NOT NULL,
    created_at_ms    BIGINT  NOT NULL,
    updated_at_ms    BIGINT  NOT NULL,
    CONSTRAINT chk_phg_cross_deps_diff_project
        CHECK (pred_project_id <> succ_project_id),
    CONSTRAINT uq_phg_cross_deps_pair
        UNIQUE (tenant_id, pred_target_type, pred_target_id, succ_task_id),
    CONSTRAINT fk_phg_cross_deps_workspace
        FOREIGN KEY (workspace_id) REFERENCES phg_workspaces(id) ON DELETE CASCADE,
    CONSTRAINT fk_phg_cross_deps_pred_project
        FOREIGN KEY (pred_project_id) REFERENCES phg_projects(id) ON DELETE CASCADE,
    CONSTRAINT fk_phg_cross_deps_succ_project
        FOREIGN KEY (succ_project_id) REFERENCES phg_projects(id) ON DELETE CASCADE,
    CONSTRAINT fk_phg_cross_deps_succ_task
        FOREIGN KEY (succ_task_id) REFERENCES phg_tasks(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_phg_cross_deps_pred
    ON phg_cross_dependencies (tenant_id, pred_project_id, pred_target_id);

CREATE INDEX IF NOT EXISTS idx_phg_cross_deps_succ
    ON phg_cross_dependencies (tenant_id, succ_project_id, succ_task_id);

CREATE TABLE IF NOT EXISTS phg_report_snapshots (
    tenant_id           TEXT    NOT NULL,
    workspace_id        TEXT    NOT NULL,
    project_id          TEXT    NOT NULL,
    snapshot_date       TEXT    NOT NULL,
    backlog_count       INTEGER NOT NULL DEFAULT 0 CHECK (backlog_count >= 0),
    todo_count          INTEGER NOT NULL DEFAULT 0 CHECK (todo_count >= 0),
    in_progress_count   INTEGER NOT NULL DEFAULT 0 CHECK (in_progress_count >= 0),
    blocked_count       INTEGER NOT NULL DEFAULT 0 CHECK (blocked_count >= 0),
    in_review_count     INTEGER NOT NULL DEFAULT 0 CHECK (in_review_count >= 0),
    done_count          INTEGER NOT NULL DEFAULT 0 CHECK (done_count >= 0),
    planned_hours_tenths BIGINT NOT NULL DEFAULT 0 CHECK (planned_hours_tenths >= 0),
    earned_hours_tenths  BIGINT NOT NULL DEFAULT 0 CHECK (earned_hours_tenths >= 0),
    actual_hours_tenths  BIGINT NOT NULL DEFAULT 0 CHECK (actual_hours_tenths >= 0),
    baseline_end_slot   INTEGER NOT NULL DEFAULT 0,
    calc_end_slot       INTEGER NOT NULL DEFAULT 0,
    health_score        INTEGER NOT NULL DEFAULT 100 CHECK (health_score BETWEEN 0 AND 100),
    captured_at_ms      BIGINT  NOT NULL,
    PRIMARY KEY (project_id, snapshot_date),
    CONSTRAINT fk_phg_report_snapshots_workspace
        FOREIGN KEY (workspace_id) REFERENCES phg_workspaces(id) ON DELETE CASCADE,
    CONSTRAINT fk_phg_report_snapshots_project
        FOREIGN KEY (project_id) REFERENCES phg_projects(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_phg_report_snapshots_ws_date
    ON phg_report_snapshots (tenant_id, workspace_id, snapshot_date);
`,
	})
	registerMySQLMigration(MigrationStep{
		Version: 16,
		Name:    "0016_portfolio_and_reports_mysql",
		DDL: `
CREATE TABLE IF NOT EXISTS phg_portfolios (
    id                     VARCHAR(64)   NOT NULL PRIMARY KEY,
    tenant_id              VARCHAR(64)   NOT NULL,
    workspace_id           VARCHAR(64)   NOT NULL,
    name                   VARCHAR(120)  NOT NULL CHECK (CHAR_LENGTH(name) BETWEEN 1 AND 120),
    description            VARCHAR(2000) NOT NULL DEFAULT '',
    owner_id               VARCHAR(64)   NOT NULL,
    hourly_cost_rate_cents BIGINT        NOT NULL DEFAULT 0 CHECK (hourly_cost_rate_cents >= 0),
    created_by             VARCHAR(64)   NOT NULL,
    created_at_ms          BIGINT        NOT NULL,
    updated_at_ms          BIGINT        NOT NULL,
    KEY idx_phg_portfolios_tenant_ws (tenant_id, workspace_id),
    CONSTRAINT fk_phg_portfolios_workspace
        FOREIGN KEY (workspace_id) REFERENCES phg_workspaces(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS phg_portfolio_projects (
    tenant_id       VARCHAR(64) NOT NULL,
    portfolio_id    VARCHAR(64) NOT NULL,
    project_id      VARCHAR(64) NOT NULL,
    position        INT         NOT NULL DEFAULT 0,
    added_at_ms     BIGINT      NOT NULL,
    PRIMARY KEY (portfolio_id, project_id),
    KEY idx_phg_portfolio_projects_tenant_prj (tenant_id, project_id),
    CONSTRAINT fk_phg_portfolio_projects_portfolio
        FOREIGN KEY (portfolio_id) REFERENCES phg_portfolios(id) ON DELETE CASCADE,
    CONSTRAINT fk_phg_portfolio_projects_project
        FOREIGN KEY (project_id) REFERENCES phg_projects(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS phg_cross_dependencies (
    id               VARCHAR(64) NOT NULL PRIMARY KEY,
    tenant_id        VARCHAR(64) NOT NULL,
    workspace_id     VARCHAR(64) NOT NULL,
    pred_project_id  VARCHAR(64) NOT NULL,
    pred_target_type VARCHAR(16) NOT NULL CHECK (pred_target_type IN ('task', 'milestone')),
    pred_target_id   VARCHAR(64) NOT NULL,
    succ_project_id  VARCHAR(64) NOT NULL,
    succ_task_id     VARCHAR(64) NOT NULL,
    dep_type         VARCHAR(8)  NOT NULL DEFAULT 'FS' CHECK (dep_type IN ('FS', 'SS')),
    lag_half_days    INT         NOT NULL DEFAULT 0 CHECK (lag_half_days BETWEEN -1460 AND 1460),
    last_synced_slot INT         NOT NULL DEFAULT -1,
    created_by       VARCHAR(64) NOT NULL,
    created_at_ms    BIGINT      NOT NULL,
    updated_at_ms    BIGINT      NOT NULL,
    UNIQUE KEY uq_phg_cross_deps_pair (tenant_id, pred_target_type, pred_target_id, succ_task_id),
    KEY idx_phg_cross_deps_pred (tenant_id, pred_project_id, pred_target_id),
    KEY idx_phg_cross_deps_succ (tenant_id, succ_project_id, succ_task_id),
    CONSTRAINT chk_phg_cross_deps_diff_project
        CHECK (pred_project_id <> succ_project_id),
    CONSTRAINT fk_phg_cross_deps_workspace
        FOREIGN KEY (workspace_id) REFERENCES phg_workspaces(id) ON DELETE CASCADE,
    CONSTRAINT fk_phg_cross_deps_pred_project
        FOREIGN KEY (pred_project_id) REFERENCES phg_projects(id) ON DELETE CASCADE,
    CONSTRAINT fk_phg_cross_deps_succ_project
        FOREIGN KEY (succ_project_id) REFERENCES phg_projects(id) ON DELETE CASCADE,
    CONSTRAINT fk_phg_cross_deps_succ_task
        FOREIGN KEY (succ_task_id) REFERENCES phg_tasks(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS phg_report_snapshots (
    tenant_id            VARCHAR(64) NOT NULL,
    workspace_id         VARCHAR(64) NOT NULL,
    project_id           VARCHAR(64) NOT NULL,
    snapshot_date        VARCHAR(10) NOT NULL,
    backlog_count        INT         NOT NULL DEFAULT 0 CHECK (backlog_count >= 0),
    todo_count           INT         NOT NULL DEFAULT 0 CHECK (todo_count >= 0),
    in_progress_count    INT         NOT NULL DEFAULT 0 CHECK (in_progress_count >= 0),
    blocked_count        INT         NOT NULL DEFAULT 0 CHECK (blocked_count >= 0),
    in_review_count      INT         NOT NULL DEFAULT 0 CHECK (in_review_count >= 0),
    done_count           INT         NOT NULL DEFAULT 0 CHECK (done_count >= 0),
    planned_hours_tenths BIGINT      NOT NULL DEFAULT 0 CHECK (planned_hours_tenths >= 0),
    earned_hours_tenths  BIGINT      NOT NULL DEFAULT 0 CHECK (earned_hours_tenths >= 0),
    actual_hours_tenths  BIGINT      NOT NULL DEFAULT 0 CHECK (actual_hours_tenths >= 0),
    baseline_end_slot    INT         NOT NULL DEFAULT 0,
    calc_end_slot        INT         NOT NULL DEFAULT 0,
    health_score         INT         NOT NULL DEFAULT 100 CHECK (health_score BETWEEN 0 AND 100),
    captured_at_ms       BIGINT      NOT NULL,
    PRIMARY KEY (project_id, snapshot_date),
    KEY idx_phg_report_snapshots_ws_date (tenant_id, workspace_id, snapshot_date),
    CONSTRAINT fk_phg_report_snapshots_workspace
        FOREIGN KEY (workspace_id) REFERENCES phg_workspaces(id) ON DELETE CASCADE,
    CONSTRAINT fk_phg_report_snapshots_project
        FOREIGN KEY (project_id) REFERENCES phg_projects(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
`,
	})
}
