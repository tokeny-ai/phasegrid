package db

// v12 notify module (D09 §3, §4.1, §4.13): in-app notifications, per-user channel/DND preferences,
// workspace/project integrations (outbound webhooks & Feishu/DingTalk/WeCom bots), and delivery logs.
func init() {
	registerMigration(MigrationStep{
		Version: 12,
		Name:    "0012_notify_and_webhooks",
		DDL: `
CREATE TABLE IF NOT EXISTS phg_notifications (
    id              TEXT    NOT NULL PRIMARY KEY,
    tenant_id       TEXT    NOT NULL,
    workspace_id    TEXT    NOT NULL DEFAULT '',
    project_id      TEXT    NOT NULL DEFAULT '',
    user_id         TEXT    NOT NULL,
    category        TEXT    NOT NULL
                            CHECK (category IN ('mention', 'assign', 'watch', 'reminder', 'approval', 'system')),
    event_type      TEXT    NOT NULL,
    title           TEXT    NOT NULL,
    body            TEXT    NOT NULL DEFAULT '',
    link_url        TEXT    NOT NULL DEFAULT '',
    dedup_key       TEXT    NOT NULL DEFAULT '',
    is_read         INTEGER NOT NULL DEFAULT 0 CHECK (is_read IN (0, 1)),
    read_at_ms      BIGINT  NOT NULL DEFAULT 0,
    created_at_ms   BIGINT  NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_phg_notifications_user_read
    ON phg_notifications (tenant_id, user_id, is_read, created_at_ms DESC);

CREATE INDEX IF NOT EXISTS idx_phg_notifications_dedup
    ON phg_notifications (tenant_id, user_id, dedup_key, created_at_ms);

CREATE TABLE IF NOT EXISTS phg_notification_prefs (
    tenant_id       TEXT    NOT NULL,
    user_id         TEXT    NOT NULL,
    event_type      TEXT    NOT NULL,
    in_app          INTEGER NOT NULL DEFAULT 1 CHECK (in_app IN (0, 1)),
    email           INTEGER NOT NULL DEFAULT 0 CHECK (email IN (0, 1)),
    dnd_start_min   INTEGER NOT NULL DEFAULT -1 CHECK (dnd_start_min BETWEEN -1 AND 1439),
    dnd_end_min     INTEGER NOT NULL DEFAULT -1 CHECK (dnd_end_min BETWEEN -1 AND 1439),
    updated_at_ms   BIGINT  NOT NULL,
    PRIMARY KEY (tenant_id, user_id, event_type)
);

CREATE TABLE IF NOT EXISTS phg_integrations (
    id              TEXT    NOT NULL PRIMARY KEY,
    tenant_id       TEXT    NOT NULL,
    workspace_id    TEXT    NOT NULL,
    project_id      TEXT    NOT NULL DEFAULT '',
    kind            TEXT    NOT NULL
                            CHECK (kind IN ('webhook', 'feishu', 'dingtalk', 'wecom')),
    name            TEXT    NOT NULL,
    target_url      TEXT    NOT NULL,
    secret_cipher   TEXT    NOT NULL DEFAULT '',
    events_json     TEXT    NOT NULL DEFAULT '["*"]',
    enabled         INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    created_by      TEXT    NOT NULL,
    created_at_ms   BIGINT  NOT NULL,
    updated_at_ms   BIGINT  NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_phg_integrations_ws_enabled
    ON phg_integrations (tenant_id, workspace_id, enabled);

CREATE INDEX IF NOT EXISTS idx_phg_integrations_prj_enabled
    ON phg_integrations (tenant_id, project_id, enabled);

CREATE TABLE IF NOT EXISTS phg_webhook_deliveries (
    id               TEXT    NOT NULL PRIMARY KEY,
    tenant_id        TEXT    NOT NULL,
    integration_id   TEXT    NOT NULL,
    event_type       TEXT    NOT NULL,
    payload_json     TEXT    NOT NULL,
    status           TEXT    NOT NULL DEFAULT 'pending'
                             CHECK (status IN ('pending', 'success', 'failed')),
    attempt_count    INTEGER NOT NULL DEFAULT 0,
    next_retry_at_ms BIGINT  NOT NULL DEFAULT 0,
    http_status      INTEGER NOT NULL DEFAULT 0,
    response_snippet TEXT    NOT NULL DEFAULT '',
    last_error       TEXT    NOT NULL DEFAULT '',
    created_at_ms    BIGINT  NOT NULL,
    updated_at_ms    BIGINT  NOT NULL,
    CONSTRAINT fk_phg_webhook_deliveries_integration
        FOREIGN KEY (integration_id) REFERENCES phg_integrations(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_phg_webhook_deliveries_retry
    ON phg_webhook_deliveries (status, next_retry_at_ms);

CREATE INDEX IF NOT EXISTS idx_phg_webhook_deliveries_integ_created
    ON phg_webhook_deliveries (tenant_id, integration_id, created_at_ms DESC);
`,
	})
	registerMySQLMigration(MigrationStep{
		Version: 12,
		Name:    "0012_notify_and_webhooks_mysql",
		DDL: `
CREATE TABLE IF NOT EXISTS phg_notifications (
    id              VARCHAR(64)   NOT NULL PRIMARY KEY,
    tenant_id       VARCHAR(64)   NOT NULL,
    workspace_id    VARCHAR(64)   NOT NULL DEFAULT '',
    project_id      VARCHAR(64)   NOT NULL DEFAULT '',
    user_id         VARCHAR(64)   NOT NULL,
    category        VARCHAR(32)   NOT NULL
                                  CHECK (category IN ('mention', 'assign', 'watch', 'reminder', 'approval', 'system')),
    event_type      VARCHAR(64)   NOT NULL,
    title           VARCHAR(255)  NOT NULL,
    body            MEDIUMTEXT    NOT NULL,
    link_url        VARCHAR(512)  NOT NULL DEFAULT '',
    dedup_key       VARCHAR(191)  NOT NULL DEFAULT '',
    is_read         TINYINT       NOT NULL DEFAULT 0 CHECK (is_read IN (0, 1)),
    read_at_ms      BIGINT        NOT NULL DEFAULT 0,
    created_at_ms   BIGINT        NOT NULL,
    KEY idx_phg_notifications_user_read (tenant_id, user_id, is_read, created_at_ms DESC),
    KEY idx_phg_notifications_dedup (tenant_id, user_id, dedup_key, created_at_ms)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS phg_notification_prefs (
    tenant_id       VARCHAR(64) NOT NULL,
    user_id         VARCHAR(64) NOT NULL,
    event_type      VARCHAR(64) NOT NULL,
    in_app          TINYINT     NOT NULL DEFAULT 1 CHECK (in_app IN (0, 1)),
    email           TINYINT     NOT NULL DEFAULT 0 CHECK (email IN (0, 1)),
    dnd_start_min   INT         NOT NULL DEFAULT -1 CHECK (dnd_start_min BETWEEN -1 AND 1439),
    dnd_end_min     INT         NOT NULL DEFAULT -1 CHECK (dnd_end_min BETWEEN -1 AND 1439),
    updated_at_ms   BIGINT      NOT NULL,
    PRIMARY KEY (tenant_id, user_id, event_type)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS phg_integrations (
    id              VARCHAR(64)   NOT NULL PRIMARY KEY,
    tenant_id       VARCHAR(64)   NOT NULL,
    workspace_id    VARCHAR(64)   NOT NULL,
    project_id      VARCHAR(64)   NOT NULL DEFAULT '',
    kind            VARCHAR(32)   NOT NULL
                                  CHECK (kind IN ('webhook', 'feishu', 'dingtalk', 'wecom')),
    name            VARCHAR(128)  NOT NULL,
    target_url      VARCHAR(1024) NOT NULL,
    secret_cipher   TEXT          NOT NULL,
    events_json     MEDIUMTEXT    NOT NULL,
    enabled         TINYINT       NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    created_by      VARCHAR(64)   NOT NULL,
    created_at_ms   BIGINT        NOT NULL,
    updated_at_ms   BIGINT        NOT NULL,
    KEY idx_phg_integrations_ws_enabled (tenant_id, workspace_id, enabled),
    KEY idx_phg_integrations_prj_enabled (tenant_id, project_id, enabled)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS phg_webhook_deliveries (
    id               VARCHAR(64)   NOT NULL PRIMARY KEY,
    tenant_id        VARCHAR(64)   NOT NULL,
    integration_id   VARCHAR(64)   NOT NULL,
    event_type       VARCHAR(64)   NOT NULL,
    payload_json     MEDIUMTEXT    NOT NULL,
    status           VARCHAR(16)   NOT NULL DEFAULT 'pending'
                                   CHECK (status IN ('pending', 'success', 'failed')),
    attempt_count    INT           NOT NULL DEFAULT 0,
    next_retry_at_ms BIGINT        NOT NULL DEFAULT 0,
    http_status      INT           NOT NULL DEFAULT 0,
    response_snippet VARCHAR(1024) NOT NULL DEFAULT '',
    last_error       VARCHAR(1024) NOT NULL DEFAULT '',
    created_at_ms    BIGINT        NOT NULL,
    updated_at_ms    BIGINT        NOT NULL,
    KEY idx_phg_webhook_deliveries_retry (status, next_retry_at_ms),
    KEY idx_phg_webhook_deliveries_integ_created (tenant_id, integration_id, created_at_ms DESC),
    CONSTRAINT fk_phg_webhook_deliveries_integration
        FOREIGN KEY (integration_id) REFERENCES phg_integrations(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
`,
	})
}
