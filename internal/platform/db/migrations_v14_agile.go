package db

// v14 agile module (D09 §3 / §4.7): sprints, sprint items (including story points and bug metadata),
// and daily sprint burndown snapshots. All tables carry tenant_id and stay in strict SQLite / MySQL 8.0 parity.
// Note: phg_sprint_items intentionally has no FK on sprint_id so sprint_id = '' can persist task-level
// story points and bug fields before a task is assigned to a sprint; DeleteSprint cleans up sprint rows in tx.
func init() {
	registerMigration(MigrationStep{
		Version: 14,
		Name:    "0014_agile",
		DDL: `
CREATE TABLE IF NOT EXISTS phg_sprints (
    id              TEXT    NOT NULL PRIMARY KEY,
    tenant_id       TEXT    NOT NULL,
    workspace_id    TEXT    NOT NULL,
    project_id      TEXT    NOT NULL,
    name            TEXT    NOT NULL CHECK (length(name) BETWEEN 1 AND 120),
    goal            TEXT    NOT NULL DEFAULT '',
    start_date      TEXT    NOT NULL,
    end_date        TEXT    NOT NULL,
    status          TEXT    NOT NULL DEFAULT 'planning'
                            CHECK (status IN ('planning', 'active', 'closed')),
    capacity_points INTEGER NOT NULL DEFAULT 0 CHECK (capacity_points >= 0),
    started_at_ms   BIGINT  NOT NULL DEFAULT 0,
    closed_at_ms    BIGINT  NOT NULL DEFAULT 0,
    created_by      TEXT    NOT NULL DEFAULT '',
    created_at_ms   BIGINT  NOT NULL,
    updated_at_ms   BIGINT  NOT NULL,
    CONSTRAINT fk_phg_sprints_workspace
        FOREIGN KEY (workspace_id) REFERENCES phg_workspaces(id) ON DELETE CASCADE,
    CONSTRAINT fk_phg_sprints_project
        FOREIGN KEY (project_id) REFERENCES phg_projects(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_phg_sprints_tenant_prj_status
    ON phg_sprints (tenant_id, project_id, status, start_date);

CREATE TABLE IF NOT EXISTS phg_sprint_items (
    tenant_id         TEXT    NOT NULL,
    project_id        TEXT    NOT NULL,
    sprint_id         TEXT    NOT NULL,
    task_id           TEXT    NOT NULL,
    story_points      INTEGER NOT NULL DEFAULT 0 CHECK (story_points BETWEEN 0 AND 200),
    bug_severity      TEXT    NOT NULL DEFAULT ''
                              CHECK (bug_severity IN ('', 'blocker', 'critical', 'major', 'minor')),
    bug_repro_steps   TEXT    NOT NULL DEFAULT '',
    bug_found_version TEXT    NOT NULL DEFAULT '',
    added_at_ms       BIGINT  NOT NULL,
    removed_at_ms     BIGINT  NOT NULL DEFAULT 0,
    PRIMARY KEY (sprint_id, task_id),
    CONSTRAINT fk_phg_sprint_items_project
        FOREIGN KEY (project_id) REFERENCES phg_projects(id) ON DELETE CASCADE,
    CONSTRAINT fk_phg_sprint_items_task
        FOREIGN KEY (task_id) REFERENCES phg_tasks(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_phg_sprint_items_tenant_prj_sprint
    ON phg_sprint_items (tenant_id, project_id, sprint_id);

CREATE INDEX IF NOT EXISTS idx_phg_sprint_items_tenant_task
    ON phg_sprint_items (tenant_id, task_id);

CREATE TABLE IF NOT EXISTS phg_sprint_snapshots (
    tenant_id        TEXT    NOT NULL,
    project_id       TEXT    NOT NULL,
    sprint_id        TEXT    NOT NULL,
    snapshot_date    TEXT    NOT NULL,
    total_points     INTEGER NOT NULL DEFAULT 0 CHECK (total_points >= 0),
    completed_points INTEGER NOT NULL DEFAULT 0 CHECK (completed_points >= 0),
    remaining_points INTEGER NOT NULL DEFAULT 0 CHECK (remaining_points >= 0),
    total_tasks      INTEGER NOT NULL DEFAULT 0 CHECK (total_tasks >= 0),
    completed_tasks  INTEGER NOT NULL DEFAULT 0 CHECK (completed_tasks >= 0),
    remaining_tasks  INTEGER NOT NULL DEFAULT 0 CHECK (remaining_tasks >= 0),
    captured_at_ms   BIGINT  NOT NULL,
    PRIMARY KEY (sprint_id, snapshot_date),
    CONSTRAINT fk_phg_sprint_snapshots_project
        FOREIGN KEY (project_id) REFERENCES phg_projects(id) ON DELETE CASCADE,
    CONSTRAINT fk_phg_sprint_snapshots_sprint
        FOREIGN KEY (sprint_id) REFERENCES phg_sprints(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_phg_sprint_snapshots_tenant_prj_sprint
    ON phg_sprint_snapshots (tenant_id, project_id, sprint_id);
`,
	})
	registerMySQLMigration(MigrationStep{
		Version: 14,
		Name:    "0014_agile_mysql",
		DDL: `
CREATE TABLE IF NOT EXISTS phg_sprints (
    id              VARCHAR(64)  NOT NULL PRIMARY KEY,
    tenant_id       VARCHAR(64)  NOT NULL,
    workspace_id    VARCHAR(64)  NOT NULL,
    project_id      VARCHAR(64)  NOT NULL,
    name            VARCHAR(120) NOT NULL CHECK (CHAR_LENGTH(name) BETWEEN 1 AND 120),
    goal            TEXT         NOT NULL DEFAULT (''),
    start_date      VARCHAR(10)  NOT NULL,
    end_date        VARCHAR(10)  NOT NULL,
    status          VARCHAR(16)  NOT NULL DEFAULT 'planning'
                                 CHECK (status IN ('planning', 'active', 'closed')),
    capacity_points INT          NOT NULL DEFAULT 0 CHECK (capacity_points >= 0),
    started_at_ms   BIGINT       NOT NULL DEFAULT 0,
    closed_at_ms    BIGINT       NOT NULL DEFAULT 0,
    created_by      VARCHAR(64)  NOT NULL DEFAULT '',
    created_at_ms   BIGINT       NOT NULL,
    updated_at_ms   BIGINT       NOT NULL,
    KEY idx_phg_sprints_tenant_prj_status (tenant_id, project_id, status, start_date),
    CONSTRAINT fk_phg_sprints_workspace
        FOREIGN KEY (workspace_id) REFERENCES phg_workspaces(id) ON DELETE CASCADE,
    CONSTRAINT fk_phg_sprints_project
        FOREIGN KEY (project_id) REFERENCES phg_projects(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS phg_sprint_items (
    tenant_id         VARCHAR(64) NOT NULL,
    project_id        VARCHAR(64) NOT NULL,
    sprint_id         VARCHAR(64) NOT NULL,
    task_id           VARCHAR(64) NOT NULL,
    story_points      INT         NOT NULL DEFAULT 0 CHECK (story_points BETWEEN 0 AND 200),
    bug_severity      VARCHAR(16) NOT NULL DEFAULT ''
                                  CHECK (bug_severity IN ('', 'blocker', 'critical', 'major', 'minor')),
    bug_repro_steps   TEXT        NOT NULL DEFAULT (''),
    bug_found_version VARCHAR(64) NOT NULL DEFAULT '',
    added_at_ms       BIGINT      NOT NULL,
    removed_at_ms     BIGINT      NOT NULL DEFAULT 0,
    PRIMARY KEY (sprint_id, task_id),
    KEY idx_phg_sprint_items_tenant_prj_sprint (tenant_id, project_id, sprint_id),
    KEY idx_phg_sprint_items_tenant_task (tenant_id, task_id),
    CONSTRAINT fk_phg_sprint_items_project
        FOREIGN KEY (project_id) REFERENCES phg_projects(id) ON DELETE CASCADE,
    CONSTRAINT fk_phg_sprint_items_task
        FOREIGN KEY (task_id) REFERENCES phg_tasks(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS phg_sprint_snapshots (
    tenant_id        VARCHAR(64) NOT NULL,
    project_id       VARCHAR(64) NOT NULL,
    sprint_id        VARCHAR(64) NOT NULL,
    snapshot_date    VARCHAR(10) NOT NULL,
    total_points     INT         NOT NULL DEFAULT 0 CHECK (total_points >= 0),
    completed_points INT         NOT NULL DEFAULT 0 CHECK (completed_points >= 0),
    remaining_points INT         NOT NULL DEFAULT 0 CHECK (remaining_points >= 0),
    total_tasks      INT         NOT NULL DEFAULT 0 CHECK (total_tasks >= 0),
    completed_tasks  INT         NOT NULL DEFAULT 0 CHECK (completed_tasks >= 0),
    remaining_tasks  INT         NOT NULL DEFAULT 0 CHECK (remaining_tasks >= 0),
    captured_at_ms   BIGINT      NOT NULL,
    PRIMARY KEY (sprint_id, snapshot_date),
    KEY idx_phg_sprint_snapshots_tenant_prj_sprint (tenant_id, project_id, sprint_id),
    CONSTRAINT fk_phg_sprint_snapshots_project
        FOREIGN KEY (project_id) REFERENCES phg_projects(id) ON DELETE CASCADE,
    CONSTRAINT fk_phg_sprint_snapshots_sprint
        FOREIGN KEY (sprint_id) REFERENCES phg_sprints(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
`,
	})
}
