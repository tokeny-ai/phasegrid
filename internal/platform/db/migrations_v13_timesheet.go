package db

// v13 timesheet module (D09 §3 / §4.6): daily time entries and weekly approval periods.
// Both tables carry tenant_id and stay in strict parity across SQLite and MySQL 8.0.
func init() {
	registerMigration(MigrationStep{
		Version: 13,
		Name:    "0013_timesheet",
		DDL: `
CREATE TABLE IF NOT EXISTS phg_timesheet_entries (
    id              TEXT    NOT NULL PRIMARY KEY,
    tenant_id       TEXT    NOT NULL,
    workspace_id    TEXT    NOT NULL,
    project_id      TEXT,
    task_id         TEXT,
    user_id         TEXT    NOT NULL,
    category        TEXT    NOT NULL DEFAULT 'project'
                            CHECK (category IN ('project', 'meeting', 'support', 'other')),
    work_date       TEXT    NOT NULL,
    minutes         INTEGER NOT NULL CHECK (minutes BETWEEN 1 AND 1440),
    note            TEXT    NOT NULL DEFAULT '',
    status          TEXT    NOT NULL DEFAULT 'draft'
                            CHECK (status IN ('draft', 'submitted', 'approved', 'rejected')),
    created_at_ms   BIGINT  NOT NULL,
    updated_at_ms   BIGINT  NOT NULL,
    CONSTRAINT fk_phg_ts_entries_workspace
        FOREIGN KEY (workspace_id) REFERENCES phg_workspaces(id) ON DELETE CASCADE,
    CONSTRAINT fk_phg_ts_entries_project
        FOREIGN KEY (project_id) REFERENCES phg_projects(id) ON DELETE SET NULL,
    CONSTRAINT fk_phg_ts_entries_task
        FOREIGN KEY (task_id) REFERENCES phg_tasks(id) ON DELETE SET NULL
);

CREATE INDEX IF NOT EXISTS idx_phg_ts_entries_ws_user_date
    ON phg_timesheet_entries (tenant_id, workspace_id, user_id, work_date);

CREATE INDEX IF NOT EXISTS idx_phg_ts_entries_prj_task
    ON phg_timesheet_entries (tenant_id, project_id, task_id);

CREATE INDEX IF NOT EXISTS idx_phg_ts_entries_user_status
    ON phg_timesheet_entries (tenant_id, user_id, status);

CREATE TABLE IF NOT EXISTS phg_timesheet_periods (
    id              TEXT    NOT NULL PRIMARY KEY,
    tenant_id       TEXT    NOT NULL,
    workspace_id    TEXT    NOT NULL,
    user_id         TEXT    NOT NULL,
    week_start      TEXT    NOT NULL,
    total_minutes   INTEGER NOT NULL DEFAULT 0 CHECK (total_minutes >= 0),
    status          TEXT    NOT NULL DEFAULT 'draft'
                            CHECK (status IN ('draft', 'submitted', 'approved', 'rejected')),
    reviewer_id     TEXT,
    review_comment  TEXT    NOT NULL DEFAULT '',
    submitted_at_ms BIGINT  NOT NULL DEFAULT 0,
    reviewed_at_ms  BIGINT  NOT NULL DEFAULT 0,
    created_at_ms   BIGINT  NOT NULL,
    updated_at_ms   BIGINT  NOT NULL,
    CONSTRAINT uq_phg_ts_periods_ws_user_week
        UNIQUE (tenant_id, workspace_id, user_id, week_start),
    CONSTRAINT fk_phg_ts_periods_workspace
        FOREIGN KEY (workspace_id) REFERENCES phg_workspaces(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_phg_ts_periods_ws_status
    ON phg_timesheet_periods (tenant_id, workspace_id, status, week_start);
`,
	})
	registerMySQLMigration(MigrationStep{
		Version: 13,
		Name:    "0013_timesheet_mysql",
		DDL: `
CREATE TABLE IF NOT EXISTS phg_timesheet_entries (
    id              VARCHAR(64)   NOT NULL PRIMARY KEY,
    tenant_id       VARCHAR(64)   NOT NULL,
    workspace_id    VARCHAR(64)   NOT NULL,
    project_id      VARCHAR(64)   DEFAULT NULL,
    task_id         VARCHAR(64)   DEFAULT NULL,
    user_id         VARCHAR(64)   NOT NULL,
    category        VARCHAR(16)   NOT NULL DEFAULT 'project'
                                  CHECK (category IN ('project', 'meeting', 'support', 'other')),
    work_date       VARCHAR(10)   NOT NULL,
    minutes         INT           NOT NULL CHECK (minutes BETWEEN 1 AND 1440),
    note            VARCHAR(2000) NOT NULL DEFAULT '',
    status          VARCHAR(16)   NOT NULL DEFAULT 'draft'
                                  CHECK (status IN ('draft', 'submitted', 'approved', 'rejected')),
    created_at_ms   BIGINT        NOT NULL,
    updated_at_ms   BIGINT        NOT NULL,
    KEY idx_phg_ts_entries_ws_user_date (tenant_id, workspace_id, user_id, work_date),
    KEY idx_phg_ts_entries_prj_task (tenant_id, project_id, task_id),
    KEY idx_phg_ts_entries_user_status (tenant_id, user_id, status),
    CONSTRAINT fk_phg_ts_entries_workspace
        FOREIGN KEY (workspace_id) REFERENCES phg_workspaces(id) ON DELETE CASCADE,
    CONSTRAINT fk_phg_ts_entries_project
        FOREIGN KEY (project_id) REFERENCES phg_projects(id) ON DELETE SET NULL,
    CONSTRAINT fk_phg_ts_entries_task
        FOREIGN KEY (task_id) REFERENCES phg_tasks(id) ON DELETE SET NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS phg_timesheet_periods (
    id              VARCHAR(64)   NOT NULL PRIMARY KEY,
    tenant_id       VARCHAR(64)   NOT NULL,
    workspace_id    VARCHAR(64)   NOT NULL,
    user_id         VARCHAR(64)   NOT NULL,
    week_start      VARCHAR(10)   NOT NULL,
    total_minutes   INT           NOT NULL DEFAULT 0 CHECK (total_minutes >= 0),
    status          VARCHAR(16)   NOT NULL DEFAULT 'draft'
                                  CHECK (status IN ('draft', 'submitted', 'approved', 'rejected')),
    reviewer_id     VARCHAR(64)   DEFAULT NULL,
    review_comment  VARCHAR(2000) NOT NULL DEFAULT '',
    submitted_at_ms BIGINT        NOT NULL DEFAULT 0,
    reviewed_at_ms  BIGINT        NOT NULL DEFAULT 0,
    created_at_ms   BIGINT        NOT NULL,
    updated_at_ms   BIGINT        NOT NULL,
    UNIQUE KEY uq_phg_ts_periods_ws_user_week (tenant_id, workspace_id, user_id, week_start),
    KEY idx_phg_ts_periods_ws_status (tenant_id, workspace_id, status, week_start),
    CONSTRAINT fk_phg_ts_periods_workspace
        FOREIGN KEY (workspace_id) REFERENCES phg_workspaces(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
`,
	})
}
