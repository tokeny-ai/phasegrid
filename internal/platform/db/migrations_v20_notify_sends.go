package db

// v20 notify channel dedup: one row per (user, channel, dedup key) records that a non-in-app channel
// (email) was delivered, so reminder/coalescing dedup no longer depends on the in-app row existing.
// project_id + sent_at_ms let the reminder scanner pre-filter a project's already-emailed reminders in
// one query; the phg_notifications project index serves the same pre-filter for the in-app channel.
func init() {
	registerMigration(MigrationStep{
		Version: 20,
		Name:    "0020_notify_channel_sends",
		DDL: `
CREATE TABLE IF NOT EXISTS phg_notification_sends (
    tenant_id       TEXT    NOT NULL,
    user_id         TEXT    NOT NULL,
    channel         TEXT    NOT NULL CHECK (channel IN ('email')),
    dedup_key       TEXT    NOT NULL,
    project_id      TEXT    NOT NULL DEFAULT '',
    sent_at_ms      BIGINT  NOT NULL,
    PRIMARY KEY (tenant_id, user_id, channel, dedup_key)
);

CREATE INDEX IF NOT EXISTS idx_phg_notification_sends_project
    ON phg_notification_sends (tenant_id, project_id, sent_at_ms);

CREATE INDEX IF NOT EXISTS idx_phg_notification_sends_sent
    ON phg_notification_sends (sent_at_ms);

CREATE INDEX IF NOT EXISTS idx_phg_notifications_project_time
    ON phg_notifications (tenant_id, project_id, created_at_ms);
`,
	})
	registerMySQLMigration(MigrationStep{
		Version: 20,
		Name:    "0020_notify_channel_sends_mysql",
		DDL: `
CREATE TABLE IF NOT EXISTS phg_notification_sends (
    tenant_id       VARCHAR(64)   NOT NULL,
    user_id         VARCHAR(64)   NOT NULL,
    channel         VARCHAR(16)   NOT NULL CHECK (channel IN ('email')),
    dedup_key       VARCHAR(191)  NOT NULL,
    project_id      VARCHAR(64)   NOT NULL DEFAULT '',
    sent_at_ms      BIGINT        NOT NULL,
    PRIMARY KEY (tenant_id, user_id, channel, dedup_key),
    KEY idx_phg_notification_sends_project (tenant_id, project_id, sent_at_ms),
    KEY idx_phg_notification_sends_sent (sent_at_ms)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

ALTER TABLE phg_notifications
    ADD KEY idx_phg_notifications_project_time (tenant_id, project_id, created_at_ms);
`,
	})
}
