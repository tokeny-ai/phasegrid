package db

// v10 foundation (D09 §2.1 / §3): task fields shared by several modules, task members and background-job
// leases. phg_job_leases is the one deliberate exception to the "every table carries tenant_id" rule:
// a lease guards a process-wide background job that scans all tenants.
func init() {
	registerMigration(MigrationStep{
		Version: 10,
		Name:    "0010_foundation_task_fields_members_leases",
		DDL: `
ALTER TABLE phg_tasks ADD COLUMN item_type TEXT NOT NULL DEFAULT 'task'
    CHECK (item_type IN ('requirement', 'task', 'bug', 'subtask'));
ALTER TABLE phg_tasks ADD COLUMN actual_start_slot INTEGER
    CHECK (actual_start_slot IS NULL OR actual_start_slot BETWEEN 0 AND 21915);
ALTER TABLE phg_tasks ADD COLUMN actual_end_slot INTEGER
    CHECK (actual_end_slot IS NULL OR actual_end_slot BETWEEN 0 AND 21915);
ALTER TABLE phg_tasks ADD COLUMN planned_hours_override_tenths INTEGER
    CHECK (planned_hours_override_tenths IS NULL OR planned_hours_override_tenths BETWEEN 0 AND 99999);

CREATE TABLE IF NOT EXISTS phg_task_members (
    tenant_id       TEXT    NOT NULL,
    project_id      TEXT    NOT NULL,
    task_id         TEXT    NOT NULL,
    user_id         TEXT    NOT NULL,
    role            TEXT    NOT NULL CHECK (role IN ('collaborator', 'watcher')),
    allocation_pct  INTEGER NOT NULL DEFAULT 0,
    created_at_ms   BIGINT  NOT NULL,
    PRIMARY KEY (task_id, user_id, role),
    CONSTRAINT chk_phg_task_members_alloc CHECK (
        (role = 'collaborator' AND allocation_pct BETWEEN 1 AND 100) OR
        (role = 'watcher' AND allocation_pct = 0)
    ),
    CONSTRAINT fk_phg_task_members_task
        FOREIGN KEY (task_id) REFERENCES phg_tasks(id) ON DELETE CASCADE,
    CONSTRAINT fk_phg_task_members_project
        FOREIGN KEY (project_id) REFERENCES phg_projects(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_phg_task_members_tenant_user
    ON phg_task_members (tenant_id, user_id, role);

CREATE INDEX IF NOT EXISTS idx_phg_task_members_tenant_project
    ON phg_task_members (tenant_id, project_id, role);

CREATE TABLE IF NOT EXISTS phg_job_leases (
    name            TEXT    NOT NULL PRIMARY KEY,
    holder          TEXT    NOT NULL,
    expires_at_ms   BIGINT  NOT NULL
);
`,
	})
	registerMySQLMigration(MigrationStep{
		Version: 10,
		Name:    "0010_foundation_task_fields_members_leases_mysql",
		DDL: `
ALTER TABLE phg_tasks
    ADD COLUMN item_type VARCHAR(16) NOT NULL DEFAULT 'task',
    ADD COLUMN actual_start_slot INT NULL,
    ADD COLUMN actual_end_slot INT NULL,
    ADD COLUMN planned_hours_override_tenths INT NULL,
    ADD CONSTRAINT chk_phg_tasks_item_type CHECK (item_type IN ('requirement', 'task', 'bug', 'subtask')),
    ADD CONSTRAINT chk_phg_tasks_actual_start CHECK (actual_start_slot IS NULL OR actual_start_slot BETWEEN 0 AND 21915),
    ADD CONSTRAINT chk_phg_tasks_actual_end CHECK (actual_end_slot IS NULL OR actual_end_slot BETWEEN 0 AND 21915),
    ADD CONSTRAINT chk_phg_tasks_planned_hours CHECK (planned_hours_override_tenths IS NULL OR planned_hours_override_tenths BETWEEN 0 AND 99999);

CREATE TABLE IF NOT EXISTS phg_task_members (
    tenant_id       VARCHAR(64)  NOT NULL,
    project_id      VARCHAR(64)  NOT NULL,
    task_id         VARCHAR(64)  NOT NULL,
    user_id         VARCHAR(64)  NOT NULL,
    role            VARCHAR(16)  NOT NULL CHECK (role IN ('collaborator', 'watcher')),
    allocation_pct  INT          NOT NULL DEFAULT 0,
    created_at_ms   BIGINT       NOT NULL,
    PRIMARY KEY (task_id, user_id, role),
    KEY idx_phg_task_members_tenant_user (tenant_id, user_id, role),
    KEY idx_phg_task_members_tenant_project (tenant_id, project_id, role),
    CONSTRAINT chk_phg_task_members_alloc CHECK (
        (role = 'collaborator' AND allocation_pct BETWEEN 1 AND 100) OR
        (role = 'watcher' AND allocation_pct = 0)
    ),
    CONSTRAINT fk_phg_task_members_task
        FOREIGN KEY (task_id) REFERENCES phg_tasks(id) ON DELETE CASCADE,
    CONSTRAINT fk_phg_task_members_project
        FOREIGN KEY (project_id) REFERENCES phg_projects(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS phg_job_leases (
    name            VARCHAR(128) NOT NULL PRIMARY KEY,
    holder          VARCHAR(128) NOT NULL,
    expires_at_ms   BIGINT       NOT NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
`,
	})
}
