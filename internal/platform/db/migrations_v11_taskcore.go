package db

// v11 TaskCore (D09 §3 & §4.2): attachments, rich task comments, and normalized @mention index.
// Every table carries tenant_id and stays in strict SQLite / MySQL 8.0 parity.
func init() {
	registerMigration(MigrationStep{
		Version: 11,
		Name:    "0011_taskcore_attachments_comments_mentions",
		DDL: `
CREATE TABLE IF NOT EXISTS phg_attachments (
    id              TEXT    NOT NULL PRIMARY KEY,
    tenant_id       TEXT    NOT NULL,
    workspace_id    TEXT    NOT NULL,
    project_id      TEXT    NOT NULL,
    owner_type      TEXT    NOT NULL CHECK (owner_type IN ('task', 'milestone', 'comment', 'raid')),
    owner_id        TEXT    NOT NULL,
    storage_driver  TEXT    NOT NULL CHECK (storage_driver IN ('localfs', 's3')),
    storage_key     TEXT    NOT NULL,
    thumb_key       TEXT    NOT NULL DEFAULT '',
    file_name       TEXT    NOT NULL,
    mime_type       TEXT    NOT NULL,
    size_bytes      BIGINT  NOT NULL CHECK (size_bytes >= 0),
    sha256          TEXT    NOT NULL,
    uploaded_by     TEXT    NOT NULL,
    created_at_ms   BIGINT  NOT NULL,
    CONSTRAINT fk_phg_attachments_project
        FOREIGN KEY (project_id) REFERENCES phg_projects(id) ON DELETE CASCADE,
    CONSTRAINT fk_phg_attachments_workspace
        FOREIGN KEY (workspace_id) REFERENCES phg_workspaces(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_phg_attachments_owner
    ON phg_attachments (tenant_id, project_id, owner_type, owner_id);

CREATE INDEX IF NOT EXISTS idx_phg_attachments_ws
    ON phg_attachments (tenant_id, workspace_id);

CREATE TABLE IF NOT EXISTS phg_comments (
    id                  TEXT    NOT NULL PRIMARY KEY,
    tenant_id           TEXT    NOT NULL,
    workspace_id        TEXT    NOT NULL,
    project_id          TEXT    NOT NULL,
    task_id             TEXT    NOT NULL,
    author_id           TEXT    NOT NULL,
    body                TEXT    NOT NULL,
    attachment_ids_json TEXT    NOT NULL DEFAULT '[]',
    created_at_ms       BIGINT  NOT NULL,
    updated_at_ms       BIGINT  NOT NULL,
    deleted_at_ms       BIGINT  NOT NULL DEFAULT 0,
    CONSTRAINT fk_phg_comments_task
        FOREIGN KEY (task_id) REFERENCES phg_tasks(id) ON DELETE CASCADE,
    CONSTRAINT fk_phg_comments_project
        FOREIGN KEY (project_id) REFERENCES phg_projects(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_phg_comments_task
    ON phg_comments (tenant_id, project_id, task_id, created_at_ms);

CREATE TABLE IF NOT EXISTS phg_comment_mentions (
    tenant_id       TEXT    NOT NULL,
    project_id      TEXT    NOT NULL,
    task_id         TEXT    NOT NULL,
    comment_id      TEXT    NOT NULL,
    user_id         TEXT    NOT NULL,
    created_at_ms   BIGINT  NOT NULL,
    PRIMARY KEY (comment_id, user_id),
    CONSTRAINT fk_phg_comment_mentions_comment
        FOREIGN KEY (comment_id) REFERENCES phg_comments(id) ON DELETE CASCADE,
    CONSTRAINT fk_phg_comment_mentions_task
        FOREIGN KEY (task_id) REFERENCES phg_tasks(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_phg_comment_mentions_user
    ON phg_comment_mentions (tenant_id, user_id, created_at_ms);
`,
	})
	registerMySQLMigration(MigrationStep{
		Version: 11,
		Name:    "0011_taskcore_attachments_comments_mentions_mysql",
		DDL: `
CREATE TABLE IF NOT EXISTS phg_attachments (
    id              VARCHAR(64)  NOT NULL PRIMARY KEY,
    tenant_id       VARCHAR(64)  NOT NULL,
    workspace_id    VARCHAR(64)  NOT NULL,
    project_id      VARCHAR(64)  NOT NULL,
    owner_type      VARCHAR(16)  NOT NULL CHECK (owner_type IN ('task', 'milestone', 'comment', 'raid')),
    owner_id        VARCHAR(64)  NOT NULL,
    storage_driver  VARCHAR(16)  NOT NULL CHECK (storage_driver IN ('localfs', 's3')),
    storage_key     VARCHAR(512) NOT NULL,
    thumb_key       VARCHAR(512) NOT NULL DEFAULT '',
    file_name       VARCHAR(255) NOT NULL,
    mime_type       VARCHAR(128) NOT NULL,
    size_bytes      BIGINT       NOT NULL CHECK (size_bytes >= 0),
    sha256          VARCHAR(64)  NOT NULL,
    uploaded_by     VARCHAR(64)  NOT NULL,
    created_at_ms   BIGINT       NOT NULL,
    KEY idx_phg_attachments_owner (tenant_id, project_id, owner_type, owner_id),
    KEY idx_phg_attachments_ws (tenant_id, workspace_id),
    CONSTRAINT fk_phg_attachments_project
        FOREIGN KEY (project_id) REFERENCES phg_projects(id) ON DELETE CASCADE,
    CONSTRAINT fk_phg_attachments_workspace
        FOREIGN KEY (workspace_id) REFERENCES phg_workspaces(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS phg_comments (
    id                  VARCHAR(64) NOT NULL PRIMARY KEY,
    tenant_id           VARCHAR(64) NOT NULL,
    workspace_id        VARCHAR(64) NOT NULL,
    project_id          VARCHAR(64) NOT NULL,
    task_id             VARCHAR(64) NOT NULL,
    author_id           VARCHAR(64) NOT NULL,
    body                MEDIUMTEXT  NOT NULL,
    attachment_ids_json MEDIUMTEXT  NOT NULL DEFAULT ('[]'),
    created_at_ms       BIGINT      NOT NULL,
    updated_at_ms       BIGINT      NOT NULL,
    deleted_at_ms       BIGINT      NOT NULL DEFAULT 0,
    KEY idx_phg_comments_task (tenant_id, project_id, task_id, created_at_ms),
    CONSTRAINT fk_phg_comments_task
        FOREIGN KEY (task_id) REFERENCES phg_tasks(id) ON DELETE CASCADE,
    CONSTRAINT fk_phg_comments_project
        FOREIGN KEY (project_id) REFERENCES phg_projects(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS phg_comment_mentions (
    tenant_id       VARCHAR(64) NOT NULL,
    project_id      VARCHAR(64) NOT NULL,
    task_id         VARCHAR(64) NOT NULL,
    comment_id      VARCHAR(64) NOT NULL,
    user_id         VARCHAR(64) NOT NULL,
    created_at_ms   BIGINT      NOT NULL,
    PRIMARY KEY (comment_id, user_id),
    KEY idx_phg_comment_mentions_user (tenant_id, user_id, created_at_ms),
    CONSTRAINT fk_phg_comment_mentions_comment
        FOREIGN KEY (comment_id) REFERENCES phg_comments(id) ON DELETE CASCADE,
    CONSTRAINT fk_phg_comment_mentions_task
        FOREIGN KEY (task_id) REFERENCES phg_tasks(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
`,
	})
}
