package db

// v17 access module (D09 §3 / §4.14): project-level visibility ('workspace' | 'private') and
// per-project member role overrides ('manager' | 'editor' | 'commenter' | 'viewer').
// Both engines stay in strict parity; phg_project_members carries tenant_id and cascades on project/user delete.
func init() {
	registerMigration(MigrationStep{
		Version: 17,
		Name:    "0017_project_access",
		DDL: `
ALTER TABLE phg_projects ADD COLUMN visibility TEXT NOT NULL DEFAULT 'workspace'
    CHECK (visibility IN ('workspace', 'private'));

CREATE TABLE IF NOT EXISTS phg_project_members (
    tenant_id       TEXT    NOT NULL,
    project_id      TEXT    NOT NULL,
    user_id         TEXT    NOT NULL,
    role            TEXT    NOT NULL CHECK (role IN ('manager', 'editor', 'commenter', 'viewer')),
    created_by      TEXT    NOT NULL DEFAULT '',
    created_at_ms   BIGINT  NOT NULL,
    updated_at_ms   BIGINT  NOT NULL,
    PRIMARY KEY (project_id, user_id),
    CONSTRAINT fk_phg_project_members_project
        FOREIGN KEY (project_id) REFERENCES phg_projects(id) ON DELETE CASCADE,
    CONSTRAINT fk_phg_project_members_user
        FOREIGN KEY (user_id) REFERENCES phg_users(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_phg_project_members_tenant_user
    ON phg_project_members (tenant_id, user_id);

CREATE INDEX IF NOT EXISTS idx_phg_project_members_tenant_project_role
    ON phg_project_members (tenant_id, project_id, role);
`,
	})
	registerMySQLMigration(MigrationStep{
		Version: 17,
		Name:    "0017_project_access_mysql",
		DDL: `
ALTER TABLE phg_projects
    ADD COLUMN visibility VARCHAR(16) NOT NULL DEFAULT 'workspace',
    ADD CONSTRAINT chk_phg_projects_visibility CHECK (visibility IN ('workspace', 'private'));

CREATE TABLE IF NOT EXISTS phg_project_members (
    tenant_id       VARCHAR(64) NOT NULL,
    project_id      VARCHAR(64) NOT NULL,
    user_id         VARCHAR(64) NOT NULL,
    role            VARCHAR(16) NOT NULL CHECK (role IN ('manager', 'editor', 'commenter', 'viewer')),
    created_by      VARCHAR(64) NOT NULL DEFAULT '',
    created_at_ms   BIGINT      NOT NULL,
    updated_at_ms   BIGINT      NOT NULL,
    PRIMARY KEY (project_id, user_id),
    KEY idx_phg_project_members_tenant_user (tenant_id, user_id),
    KEY idx_phg_project_members_tenant_project_role (tenant_id, project_id, role),
    CONSTRAINT fk_phg_project_members_project
        FOREIGN KEY (project_id) REFERENCES phg_projects(id) ON DELETE CASCADE,
    CONSTRAINT fk_phg_project_members_user
        FOREIGN KEY (user_id) REFERENCES phg_users(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
`,
	})
}
