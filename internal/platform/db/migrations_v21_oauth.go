package db

// v21 OAuth 2.1 Authorization Server tables (RFC 9728 / RFC 8414 / RFC 7591 / OAuth 2.1 + PKCE S256).
func init() {
	registerMigration(MigrationStep{
		Version: 21,
		Name:    "0021_oauth21",
		DDL: `
CREATE TABLE IF NOT EXISTS phg_oauth_clients (
    client_id                  VARCHAR(96)  PRIMARY KEY,
    tenant_id                  VARCHAR(96)  NOT NULL DEFAULT '',
    client_secret_hash         VARCHAR(128) NOT NULL DEFAULT '',
    client_name                VARCHAR(255) NOT NULL,
    redirect_uris              TEXT         NOT NULL,
    grant_types                VARCHAR(255) NOT NULL,
    token_endpoint_auth_method VARCHAR(64)  NOT NULL DEFAULT 'none',
    scope                      VARCHAR(512) NOT NULL DEFAULT '',
    created_at_ms              BIGINT       NOT NULL
);

CREATE TABLE IF NOT EXISTS phg_oauth_codes (
    code_hash             VARCHAR(64)   PRIMARY KEY,
    client_id             VARCHAR(96)   NOT NULL,
    tenant_id             VARCHAR(96)   NOT NULL,
    user_id               VARCHAR(96)   NOT NULL,
    workspace_id          VARCHAR(96)   NOT NULL,
    redirect_uri          VARCHAR(1024) NOT NULL,
    scopes                VARCHAR(512)  NOT NULL,
    code_challenge        VARCHAR(255)  NOT NULL,
    code_challenge_method VARCHAR(16)   NOT NULL DEFAULT 'S256',
    resource              VARCHAR(512)  NOT NULL DEFAULT '',
    expires_at_ms         BIGINT        NOT NULL,
    used_at_ms            BIGINT        NULL,
    created_at_ms         BIGINT        NOT NULL
);

CREATE TABLE IF NOT EXISTS phg_oauth_tokens (
    id                    VARCHAR(96)  PRIMARY KEY,
    family_id             VARCHAR(96)  NOT NULL,
    client_id             VARCHAR(96)  NOT NULL,
    tenant_id             VARCHAR(96)  NOT NULL,
    user_id               VARCHAR(96)  NOT NULL,
    workspace_id          VARCHAR(96)  NOT NULL,
    scopes                VARCHAR(512) NOT NULL,
    resource              VARCHAR(512) NOT NULL DEFAULT '',
    access_token_hash     VARCHAR(64)  NOT NULL UNIQUE,
    refresh_token_hash    VARCHAR(64)  NOT NULL UNIQUE,
    access_expires_at_ms  BIGINT       NOT NULL,
    refresh_expires_at_ms BIGINT       NOT NULL,
    revoked_at_ms         BIGINT       NULL,
    created_at_ms         BIGINT       NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_phg_oauth_tokens_family ON phg_oauth_tokens (family_id);
CREATE INDEX IF NOT EXISTS idx_phg_oauth_tokens_user ON phg_oauth_tokens (user_id, revoked_at_ms);
`,
	})
	registerMySQLMigration(MigrationStep{
		Version: 21,
		Name:    "0021_oauth21_mysql",
		DDL: `
CREATE TABLE IF NOT EXISTS phg_oauth_clients (
    client_id                  VARCHAR(96)  NOT NULL PRIMARY KEY,
    tenant_id                  VARCHAR(96)  NOT NULL DEFAULT '',
    client_secret_hash         VARCHAR(128) NOT NULL DEFAULT '',

    client_name                VARCHAR(255) NOT NULL,
    redirect_uris              TEXT         NOT NULL,
    grant_types                VARCHAR(255) NOT NULL,
    token_endpoint_auth_method VARCHAR(64)  NOT NULL DEFAULT 'none',
    scope                      VARCHAR(512) NOT NULL DEFAULT '',
    created_at_ms              BIGINT       NOT NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS phg_oauth_codes (
    code_hash             CHAR(64)      NOT NULL PRIMARY KEY,
    client_id             VARCHAR(96)   NOT NULL,
    tenant_id             VARCHAR(96)   NOT NULL,
    user_id               VARCHAR(96)   NOT NULL,
    workspace_id          VARCHAR(96)   NOT NULL,
    redirect_uri          VARCHAR(1024) NOT NULL,
    scopes                VARCHAR(512)  NOT NULL,
    code_challenge        VARCHAR(255)  NOT NULL,
    code_challenge_method VARCHAR(16)   NOT NULL DEFAULT 'S256',
    resource              VARCHAR(512)  NOT NULL DEFAULT '',
    expires_at_ms         BIGINT        NOT NULL,
    used_at_ms            BIGINT        NULL DEFAULT NULL,
    created_at_ms         BIGINT        NOT NULL,
    KEY idx_phg_oauth_codes_client (client_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS phg_oauth_tokens (
    id                    VARCHAR(96)  NOT NULL PRIMARY KEY,
    family_id             VARCHAR(96)  NOT NULL,
    client_id             VARCHAR(96)  NOT NULL,
    tenant_id             VARCHAR(96)  NOT NULL,
    user_id               VARCHAR(96)  NOT NULL,
    workspace_id          VARCHAR(96)  NOT NULL,
    scopes                VARCHAR(512) NOT NULL,
    resource              VARCHAR(512) NOT NULL DEFAULT '',
    access_token_hash     CHAR(64)     NOT NULL,
    refresh_token_hash    CHAR(64)     NOT NULL,
    access_expires_at_ms  BIGINT       NOT NULL,
    refresh_expires_at_ms BIGINT       NOT NULL,
    revoked_at_ms         BIGINT       NULL DEFAULT NULL,
    created_at_ms         BIGINT       NOT NULL,
    UNIQUE KEY uk_phg_oauth_access (access_token_hash),
    UNIQUE KEY uk_phg_oauth_refresh (refresh_token_hash),
    KEY idx_phg_oauth_tokens_family (family_id),
    KEY idx_phg_oauth_tokens_user (user_id, revoked_at_ms)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
`,
	})
}
