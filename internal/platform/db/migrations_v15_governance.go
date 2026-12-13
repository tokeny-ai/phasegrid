package db

// v15 governance module (D09 §3 / §4.8 / §4.10): RAID register items (risks, issues, assumptions,
// decisions) and configurable workspace approval workflows (policies, requests, sequential steps).
// Every table carries tenant_id and stays in strict parity across SQLite and MySQL 8.0.
func init() {
	registerMigration(MigrationStep{
		Version: 15,
		Name:    "0015_governance_raid_and_approvals",
		DDL: `
CREATE TABLE IF NOT EXISTS phg_raid_items (
    id                  TEXT    NOT NULL PRIMARY KEY,
    tenant_id           TEXT    NOT NULL,
    workspace_id        TEXT    NOT NULL,
    project_id          TEXT    NOT NULL,
    item_type           TEXT    NOT NULL
                                CHECK (item_type IN ('risk', 'issue', 'assumption', 'decision')),
    title               TEXT    NOT NULL,
    description         TEXT    NOT NULL DEFAULT '',
    probability         INTEGER NOT NULL DEFAULT 3 CHECK (probability BETWEEN 1 AND 5),
    impact              INTEGER NOT NULL DEFAULT 3 CHECK (impact BETWEEN 1 AND 5),
    level               TEXT    NOT NULL DEFAULT 'medium'
                                CHECK (level IN ('low', 'medium', 'high', 'critical')),
    owner_id            TEXT    NOT NULL DEFAULT '',
    mitigation          TEXT    NOT NULL DEFAULT '',
    trigger_condition   TEXT    NOT NULL DEFAULT '',
    status              TEXT    NOT NULL DEFAULT 'identified'
                                CHECK (status IN ('identified', 'mitigating', 'closed', 'escalated_to_issue')),
    due_date            TEXT    NOT NULL DEFAULT '',
    linked_task_id      TEXT    NOT NULL DEFAULT '',
    linked_milestone_id TEXT    NOT NULL DEFAULT '',
    source_rule_code    TEXT    NOT NULL DEFAULT '',
    created_by          TEXT    NOT NULL,
    created_at_ms       BIGINT  NOT NULL,
    updated_at_ms       BIGINT  NOT NULL,
    CONSTRAINT fk_phg_raid_items_project
        FOREIGN KEY (project_id) REFERENCES phg_projects(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_phg_raid_items_prj_type_status
    ON phg_raid_items (tenant_id, project_id, item_type, status);

CREATE TABLE IF NOT EXISTS phg_approval_policies (
    id              TEXT    NOT NULL PRIMARY KEY,
    tenant_id       TEXT    NOT NULL,
    workspace_id    TEXT    NOT NULL,
    action          TEXT    NOT NULL
                            CHECK (action IN (
                                'project.complete', 'project.delete', 'milestone.signoff',
                                'baseline.reset', 'plan.change', 'timesheet.submit'
                            )),
    enabled         INTEGER NOT NULL DEFAULT 0 CHECK (enabled IN (0, 1)),
    approver_rule   TEXT    NOT NULL DEFAULT 'workspace_admins'
                            CHECK (approver_rule IN ('specific_users', 'workspace_admins', 'project_owner')),
    steps_json      TEXT    NOT NULL DEFAULT '[]',
    updated_by      TEXT    NOT NULL,
    created_at_ms   BIGINT  NOT NULL,
    updated_at_ms   BIGINT  NOT NULL,
    CONSTRAINT uq_phg_approval_policies_ws_action
        UNIQUE (tenant_id, workspace_id, action),
    CONSTRAINT fk_phg_approval_policies_workspace
        FOREIGN KEY (workspace_id) REFERENCES phg_workspaces(id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS phg_approval_requests (
    id              TEXT    NOT NULL PRIMARY KEY,
    tenant_id       TEXT    NOT NULL,
    workspace_id    TEXT    NOT NULL,
    project_id      TEXT    NOT NULL DEFAULT '',
    action          TEXT    NOT NULL
                            CHECK (action IN (
                                'project.complete', 'project.delete', 'milestone.signoff',
                                'baseline.reset', 'plan.change', 'timesheet.submit'
                            )),
    target_type     TEXT    NOT NULL DEFAULT '',
    target_id       TEXT    NOT NULL DEFAULT '',
    title           TEXT    NOT NULL,
    summary         TEXT    NOT NULL DEFAULT '',
    payload_json    TEXT    NOT NULL DEFAULT '{}',
    requester_id    TEXT    NOT NULL,
    status          TEXT    NOT NULL DEFAULT 'pending'
                            CHECK (status IN ('pending', 'approved', 'rejected', 'cancelled')),
    current_step    INTEGER NOT NULL DEFAULT 1 CHECK (current_step >= 1),
    total_steps     INTEGER NOT NULL DEFAULT 1 CHECK (total_steps >= 1),
    executed        INTEGER NOT NULL DEFAULT 0 CHECK (executed IN (0, 1)),
    execution_note  TEXT    NOT NULL DEFAULT '',
    created_at_ms   BIGINT  NOT NULL,
    updated_at_ms   BIGINT  NOT NULL,
    decided_at_ms   BIGINT  NOT NULL DEFAULT 0,
    CONSTRAINT fk_phg_approval_requests_workspace
        FOREIGN KEY (workspace_id) REFERENCES phg_workspaces(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_phg_approval_requests_ws_status
    ON phg_approval_requests (tenant_id, workspace_id, status, created_at_ms DESC);

CREATE INDEX IF NOT EXISTS idx_phg_approval_requests_requester_status
    ON phg_approval_requests (tenant_id, requester_id, status);

CREATE TABLE IF NOT EXISTS phg_approval_steps (
    id                TEXT    NOT NULL PRIMARY KEY,
    tenant_id         TEXT    NOT NULL,
    request_id        TEXT    NOT NULL,
    step_order        INTEGER NOT NULL CHECK (step_order >= 1),
    name              TEXT    NOT NULL DEFAULT '',
    approver_ids_json TEXT    NOT NULL DEFAULT '[]',
    status            TEXT    NOT NULL DEFAULT 'waiting'
                              CHECK (status IN ('waiting', 'pending', 'approved', 'rejected')),
    decided_by        TEXT    NOT NULL DEFAULT '',
    comment           TEXT    NOT NULL DEFAULT '',
    decided_at_ms     BIGINT  NOT NULL DEFAULT 0,
    CONSTRAINT fk_phg_approval_steps_request
        FOREIGN KEY (request_id) REFERENCES phg_approval_requests(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_phg_approval_steps_req_order
    ON phg_approval_steps (tenant_id, request_id, step_order);
`,
	})
	registerMySQLMigration(MigrationStep{
		Version: 15,
		Name:    "0015_governance_raid_and_approvals_mysql",
		DDL: `
CREATE TABLE IF NOT EXISTS phg_raid_items (
    id                  VARCHAR(64)  NOT NULL PRIMARY KEY,
    tenant_id           VARCHAR(64)  NOT NULL,
    workspace_id        VARCHAR(64)  NOT NULL,
    project_id          VARCHAR(64)  NOT NULL,
    item_type           VARCHAR(16)  NOT NULL
                                     CHECK (item_type IN ('risk', 'issue', 'assumption', 'decision')),
    title               VARCHAR(255) NOT NULL,
    description         MEDIUMTEXT   NOT NULL,
    probability         INT          NOT NULL DEFAULT 3 CHECK (probability BETWEEN 1 AND 5),
    impact              INT          NOT NULL DEFAULT 3 CHECK (impact BETWEEN 1 AND 5),
    level               VARCHAR(16)  NOT NULL DEFAULT 'medium'
                                     CHECK (level IN ('low', 'medium', 'high', 'critical')),
    owner_id            VARCHAR(64)  NOT NULL DEFAULT '',
    mitigation          MEDIUMTEXT   NOT NULL,
    trigger_condition   MEDIUMTEXT   NOT NULL,
    status              VARCHAR(32)  NOT NULL DEFAULT 'identified'
                                     CHECK (status IN ('identified', 'mitigating', 'closed', 'escalated_to_issue')),
    due_date            VARCHAR(10)  NOT NULL DEFAULT '',
    linked_task_id      VARCHAR(64)  NOT NULL DEFAULT '',
    linked_milestone_id VARCHAR(64)  NOT NULL DEFAULT '',
    source_rule_code    VARCHAR(64)  NOT NULL DEFAULT '',
    created_by          VARCHAR(64)  NOT NULL,
    created_at_ms       BIGINT       NOT NULL,
    updated_at_ms       BIGINT       NOT NULL,
    KEY idx_phg_raid_items_prj_type_status (tenant_id, project_id, item_type, status),
    CONSTRAINT fk_phg_raid_items_project
        FOREIGN KEY (project_id) REFERENCES phg_projects(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS phg_approval_policies (
    id              VARCHAR(64)  NOT NULL PRIMARY KEY,
    tenant_id       VARCHAR(64)  NOT NULL,
    workspace_id    VARCHAR(64)  NOT NULL,
    action          VARCHAR(32)  NOT NULL
                                 CHECK (action IN (
                                     'project.complete', 'project.delete', 'milestone.signoff',
                                     'baseline.reset', 'plan.change', 'timesheet.submit'
                                 )),
    enabled         TINYINT      NOT NULL DEFAULT 0 CHECK (enabled IN (0, 1)),
    approver_rule   VARCHAR(32)  NOT NULL DEFAULT 'workspace_admins'
                                 CHECK (approver_rule IN ('specific_users', 'workspace_admins', 'project_owner')),
    steps_json      MEDIUMTEXT   NOT NULL,
    updated_by      VARCHAR(64)  NOT NULL,
    created_at_ms   BIGINT       NOT NULL,
    updated_at_ms   BIGINT       NOT NULL,
    UNIQUE KEY uq_phg_approval_policies_ws_action (tenant_id, workspace_id, action),
    CONSTRAINT fk_phg_approval_policies_workspace
        FOREIGN KEY (workspace_id) REFERENCES phg_workspaces(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS phg_approval_requests (
    id              VARCHAR(64)  NOT NULL PRIMARY KEY,
    tenant_id       VARCHAR(64)  NOT NULL,
    workspace_id    VARCHAR(64)  NOT NULL,
    project_id      VARCHAR(64)  NOT NULL DEFAULT '',
    action          VARCHAR(32)  NOT NULL
                                 CHECK (action IN (
                                     'project.complete', 'project.delete', 'milestone.signoff',
                                     'baseline.reset', 'plan.change', 'timesheet.submit'
                                 )),
    target_type     VARCHAR(32)  NOT NULL DEFAULT '',
    target_id       VARCHAR(64)  NOT NULL DEFAULT '',
    title           VARCHAR(255) NOT NULL,
    summary         MEDIUMTEXT   NOT NULL,
    payload_json    MEDIUMTEXT   NOT NULL,
    requester_id    VARCHAR(64)  NOT NULL,
    status          VARCHAR(16)  NOT NULL DEFAULT 'pending'
                                 CHECK (status IN ('pending', 'approved', 'rejected', 'cancelled')),
    current_step    INT          NOT NULL DEFAULT 1 CHECK (current_step >= 1),
    total_steps     INT          NOT NULL DEFAULT 1 CHECK (total_steps >= 1),
    executed        TINYINT      NOT NULL DEFAULT 0 CHECK (executed IN (0, 1)),
    execution_note  MEDIUMTEXT   NOT NULL,
    created_at_ms   BIGINT       NOT NULL,
    updated_at_ms   BIGINT       NOT NULL,
    decided_at_ms   BIGINT       NOT NULL DEFAULT 0,
    KEY idx_phg_approval_requests_ws_status (tenant_id, workspace_id, status, created_at_ms DESC),
    KEY idx_phg_approval_requests_requester_status (tenant_id, requester_id, status),
    CONSTRAINT fk_phg_approval_requests_workspace
        FOREIGN KEY (workspace_id) REFERENCES phg_workspaces(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS phg_approval_steps (
    id                VARCHAR(64)  NOT NULL PRIMARY KEY,
    tenant_id         VARCHAR(64)  NOT NULL,
    request_id        VARCHAR(64)  NOT NULL,
    step_order        INT          NOT NULL CHECK (step_order >= 1),
    name              VARCHAR(128) NOT NULL DEFAULT '',
    approver_ids_json MEDIUMTEXT   NOT NULL,
    status            VARCHAR(16)  NOT NULL DEFAULT 'waiting'
                                   CHECK (status IN ('waiting', 'pending', 'approved', 'rejected')),
    decided_by        VARCHAR(64)  NOT NULL DEFAULT '',
    comment           MEDIUMTEXT   NOT NULL,
    decided_at_ms     BIGINT       NOT NULL DEFAULT 0,
    KEY idx_phg_approval_steps_req_order (tenant_id, request_id, step_order),
    CONSTRAINT fk_phg_approval_steps_request
        FOREIGN KEY (request_id) REFERENCES phg_approval_requests(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
`,
	})
}
