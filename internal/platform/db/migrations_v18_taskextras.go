package db

// v18 taskextras (D09 §4.11): task checklists (+ task-level progress sync preference),
// recurring task rules, and workspace-scoped reusable task templates.
func init() {
	registerMigration(MigrationStep{
		Version: 18,
		Name:    "0018_taskextras",
		DDL: `
CREATE TABLE IF NOT EXISTS phg_task_checklist_items (
    id              TEXT    NOT NULL PRIMARY KEY,
    tenant_id       TEXT    NOT NULL,
    project_id      TEXT    NOT NULL,
    task_id         TEXT    NOT NULL,
    title           TEXT    NOT NULL CHECK (length(title) BETWEEN 1 AND 200),
    done            INTEGER NOT NULL DEFAULT 0 CHECK (done IN (0, 1)),
    assignee_id     TEXT,
    due_slot        INTEGER CHECK (due_slot IS NULL OR due_slot BETWEEN 0 AND 21916),
    position        INTEGER NOT NULL DEFAULT 0 CHECK (position >= 0),
    created_at_ms   BIGINT  NOT NULL,
    updated_at_ms   BIGINT  NOT NULL,
    CONSTRAINT fk_phg_checklist_items_task
        FOREIGN KEY (task_id) REFERENCES phg_tasks(id) ON DELETE CASCADE,
    CONSTRAINT fk_phg_checklist_items_project
        FOREIGN KEY (project_id) REFERENCES phg_projects(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_phg_checklist_items_task
    ON phg_task_checklist_items (tenant_id, project_id, task_id, position ASC);

CREATE TABLE IF NOT EXISTS phg_task_checklist_settings (
    task_id         TEXT    NOT NULL PRIMARY KEY,
    tenant_id       TEXT    NOT NULL,
    project_id      TEXT    NOT NULL,
    drive_progress  INTEGER NOT NULL DEFAULT 0 CHECK (drive_progress IN (0, 1)),
    updated_at_ms   BIGINT  NOT NULL,
    CONSTRAINT fk_phg_checklist_settings_task
        FOREIGN KEY (task_id) REFERENCES phg_tasks(id) ON DELETE CASCADE,
    CONSTRAINT fk_phg_checklist_settings_project
        FOREIGN KEY (project_id) REFERENCES phg_projects(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_phg_checklist_settings_project
    ON phg_task_checklist_settings (tenant_id, project_id);

CREATE TABLE IF NOT EXISTS phg_task_recurrences (
    id                     TEXT    NOT NULL PRIMARY KEY,
    tenant_id              TEXT    NOT NULL,
    workspace_id           TEXT    NOT NULL,
    project_id             TEXT    NOT NULL,
    source_task_id         TEXT    NOT NULL,
    rule_type              TEXT    NOT NULL
                           CHECK (rule_type IN ('daily', 'workdays', 'weekly', 'monthly', 'every_n_days')),
    interval_val           INTEGER NOT NULL DEFAULT 1 CHECK (interval_val BETWEEN 1 AND 365),
    weekdays_mask          INTEGER NOT NULL DEFAULT 0 CHECK (weekdays_mask BETWEEN 0 AND 127),
    month_day              INTEGER NOT NULL DEFAULT 0 CHECK (month_day BETWEEN 0 AND 31),
    trigger_mode           TEXT    NOT NULL DEFAULT 'on_complete'
                           CHECK (trigger_mode IN ('on_complete', 'calendar_ahead')),
    lead_workdays          INTEGER NOT NULL DEFAULT 0 CHECK (lead_workdays BETWEEN 0 AND 60),
    next_run_slot          INTEGER NOT NULL CHECK (next_run_slot BETWEEN 0 AND 21916),
    last_generated_task_id TEXT    NOT NULL DEFAULT '',
    enabled                INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    created_by             TEXT    NOT NULL,
    created_at_ms          BIGINT  NOT NULL,
    updated_at_ms          BIGINT  NOT NULL,
    CONSTRAINT uq_phg_task_recurrences_source
        UNIQUE (tenant_id, project_id, source_task_id),
    CONSTRAINT fk_phg_task_recurrences_task
        FOREIGN KEY (source_task_id) REFERENCES phg_tasks(id) ON DELETE CASCADE,
    CONSTRAINT fk_phg_task_recurrences_project
        FOREIGN KEY (project_id) REFERENCES phg_projects(id) ON DELETE CASCADE,
    CONSTRAINT fk_phg_task_recurrences_workspace
        FOREIGN KEY (workspace_id) REFERENCES phg_workspaces(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_phg_task_recurrences_due
    ON phg_task_recurrences (enabled, trigger_mode, next_run_slot ASC);

CREATE INDEX IF NOT EXISTS idx_phg_task_recurrences_last_gen
    ON phg_task_recurrences (tenant_id, project_id, last_generated_task_id);

CREATE TABLE IF NOT EXISTS phg_task_templates (
    id              TEXT    NOT NULL PRIMARY KEY,
    tenant_id       TEXT    NOT NULL,
    workspace_id    TEXT    NOT NULL,
    name            TEXT    NOT NULL CHECK (length(name) BETWEEN 1 AND 120),
    category        TEXT    NOT NULL DEFAULT '',
    description     TEXT    NOT NULL DEFAULT '',
    payload_json    TEXT    NOT NULL,
    created_by      TEXT    NOT NULL,
    created_at_ms   BIGINT  NOT NULL,
    updated_at_ms   BIGINT  NOT NULL,
    CONSTRAINT fk_phg_task_templates_workspace
        FOREIGN KEY (workspace_id) REFERENCES phg_workspaces(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_phg_task_templates_workspace
    ON phg_task_templates (tenant_id, workspace_id, updated_at_ms DESC);
`,
	})

	registerMySQLMigration(MigrationStep{
		Version: 18,
		Name:    "0018_taskextras_mysql",
		DDL: `
CREATE TABLE IF NOT EXISTS phg_task_checklist_items (
    id              VARCHAR(64)  NOT NULL PRIMARY KEY,
    tenant_id       VARCHAR(64)  NOT NULL,
    project_id      VARCHAR(64)  NOT NULL,
    task_id         VARCHAR(64)  NOT NULL,
    title           VARCHAR(255) NOT NULL CHECK (CHAR_LENGTH(title) BETWEEN 1 AND 200),
    done            TINYINT      NOT NULL DEFAULT 0 CHECK (done IN (0, 1)),
    assignee_id     VARCHAR(64)  NULL,
    due_slot        INT          NULL CHECK (due_slot IS NULL OR due_slot BETWEEN 0 AND 21916),
    position        INT          NOT NULL DEFAULT 0 CHECK (position >= 0),
    created_at_ms   BIGINT       NOT NULL,
    updated_at_ms   BIGINT       NOT NULL,
    KEY idx_phg_checklist_items_task (tenant_id, project_id, task_id, position),
    CONSTRAINT fk_phg_checklist_items_task
        FOREIGN KEY (task_id) REFERENCES phg_tasks(id) ON DELETE CASCADE,
    CONSTRAINT fk_phg_checklist_items_project
        FOREIGN KEY (project_id) REFERENCES phg_projects(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS phg_task_checklist_settings (
    task_id         VARCHAR(64)  NOT NULL PRIMARY KEY,
    tenant_id       VARCHAR(64)  NOT NULL,
    project_id      VARCHAR(64)  NOT NULL,
    drive_progress  TINYINT      NOT NULL DEFAULT 0 CHECK (drive_progress IN (0, 1)),
    updated_at_ms   BIGINT       NOT NULL,
    KEY idx_phg_checklist_settings_project (tenant_id, project_id),
    CONSTRAINT fk_phg_checklist_settings_task
        FOREIGN KEY (task_id) REFERENCES phg_tasks(id) ON DELETE CASCADE,
    CONSTRAINT fk_phg_checklist_settings_project
        FOREIGN KEY (project_id) REFERENCES phg_projects(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS phg_task_recurrences (
    id                     VARCHAR(64) NOT NULL PRIMARY KEY,
    tenant_id              VARCHAR(64) NOT NULL,
    workspace_id           VARCHAR(64) NOT NULL,
    project_id             VARCHAR(64) NOT NULL,
    source_task_id         VARCHAR(64) NOT NULL,
    rule_type              VARCHAR(24) NOT NULL
                           CHECK (rule_type IN ('daily', 'workdays', 'weekly', 'monthly', 'every_n_days')),
    interval_val           INT         NOT NULL DEFAULT 1 CHECK (interval_val BETWEEN 1 AND 365),
    weekdays_mask          INT         NOT NULL DEFAULT 0 CHECK (weekdays_mask BETWEEN 0 AND 127),
    month_day              INT         NOT NULL DEFAULT 0 CHECK (month_day BETWEEN 0 AND 31),
    trigger_mode           VARCHAR(24) NOT NULL DEFAULT 'on_complete'
                           CHECK (trigger_mode IN ('on_complete', 'calendar_ahead')),
    lead_workdays          INT         NOT NULL DEFAULT 0 CHECK (lead_workdays BETWEEN 0 AND 60),
    next_run_slot          INT         NOT NULL CHECK (next_run_slot BETWEEN 0 AND 21916),
    last_generated_task_id VARCHAR(64) NOT NULL DEFAULT '',
    enabled                TINYINT     NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    created_by             VARCHAR(64) NOT NULL,
    created_at_ms          BIGINT      NOT NULL,
    updated_at_ms          BIGINT      NOT NULL,
    UNIQUE KEY uq_phg_task_recurrences_source (tenant_id, project_id, source_task_id),
    KEY idx_phg_task_recurrences_due (enabled, trigger_mode, next_run_slot),
    KEY idx_phg_task_recurrences_last_gen (tenant_id, project_id, last_generated_task_id),
    CONSTRAINT fk_phg_task_recurrences_task
        FOREIGN KEY (source_task_id) REFERENCES phg_tasks(id) ON DELETE CASCADE,
    CONSTRAINT fk_phg_task_recurrences_project
        FOREIGN KEY (project_id) REFERENCES phg_projects(id) ON DELETE CASCADE,
    CONSTRAINT fk_phg_task_recurrences_workspace
        FOREIGN KEY (workspace_id) REFERENCES phg_workspaces(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS phg_task_templates (
    id              VARCHAR(64)   NOT NULL PRIMARY KEY,
    tenant_id       VARCHAR(64)   NOT NULL,
    workspace_id    VARCHAR(64)   NOT NULL,
    name            VARCHAR(191)  NOT NULL CHECK (CHAR_LENGTH(name) BETWEEN 1 AND 120),
    category        VARCHAR(64)   NOT NULL DEFAULT '',
    description     VARCHAR(1024) NOT NULL DEFAULT '',
    payload_json    MEDIUMTEXT    NOT NULL,
    created_by      VARCHAR(64)   NOT NULL,
    created_at_ms   BIGINT        NOT NULL,
    updated_at_ms   BIGINT        NOT NULL,
    KEY idx_phg_task_templates_workspace (tenant_id, workspace_id, updated_at_ms),
    CONSTRAINT fk_phg_task_templates_workspace
        FOREIGN KEY (workspace_id) REFERENCES phg_workspaces(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
`,
	})
}
