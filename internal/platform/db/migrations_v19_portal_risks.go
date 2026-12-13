package db

// v19 portal top risks (D09 §4.8): per-share-link opt-in for publishing the project's open Top-5
// RAID risks/issues on the external portal. Off by default so existing links keep their projection.
func init() {
	registerMigration(MigrationStep{
		Version: 19,
		Name:    "0019_portal_top_risks",
		DDL: `
ALTER TABLE phg_share_links ADD COLUMN show_top_risks INTEGER NOT NULL DEFAULT 0
    CHECK (show_top_risks IN (0, 1));
`,
	})
	registerMySQLMigration(MigrationStep{
		Version: 19,
		Name:    "0019_portal_top_risks_mysql",
		DDL: `
ALTER TABLE phg_share_links
    ADD COLUMN show_top_risks TINYINT NOT NULL DEFAULT 0,
    ADD CONSTRAINT chk_phg_share_links_show_top_risks CHECK (show_top_risks IN (0, 1));
`,
	})
}
