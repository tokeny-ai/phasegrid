package db

import (
	"context"
	"database/sql"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	mysqlDriver "github.com/go-sql-driver/mysql"
	"github.com/tokeny-ai/phasegrid/internal/platform/id"
)

func TestNormalizeMySQLDSN(t *testing.T) {
	t.Run("standard tcp dsn injects utf8mb4, parseTime, multiStatements, UTC and timeouts", func(t *testing.T) {
		got, err := NormalizeMySQLDSN("phasegrid_app:Str0ngP@ss@tcp(rm-bp1xyz.mysql.rds.aliyuncs.com:3306)/tokeny_phasegrid")
		if err != nil {
			t.Fatalf("NormalizeMySQLDSN failed: %v", err)
		}
		parsed, err := mysqlDriver.ParseDSN(got)
		if err != nil {
			t.Fatalf("ParseDSN(got) failed: %v", err)
		}
		if parsed.User != "phasegrid_app" || parsed.DBName != "tokeny_phasegrid" {
			t.Fatalf("unexpected user/db: %+v", parsed)
		}
		if !parsed.ParseTime || !parsed.MultiStatements || !parsed.ClientFoundRows || parsed.Loc != time.UTC {
			t.Fatalf("expected ParseTime=true, MultiStatements=true, ClientFoundRows=true, Loc=UTC, got %+v", parsed)
		}
		if !strings.Contains(got, "clientFoundRows=true") {
			t.Fatalf("expected clientFoundRows=true in formatted DSN, got %q", got)
		}
		if parsed.Collation != "utf8mb4_unicode_ci" {
			t.Fatalf("expected utf8mb4_unicode_ci collation, got %q", parsed.Collation)
		}
		if !strings.Contains(got, "charset=utf8mb4") {
			t.Fatalf("expected charset=utf8mb4 in formatted DSN, got %q", got)
		}
		if parsed.Timeout != 10*time.Second || parsed.ReadTimeout != 30*time.Second || parsed.WriteTimeout != 30*time.Second {
			t.Fatalf("unexpected default timeouts: %+v", parsed)
		}
	})

	t.Run("mysql:// URL syntax normalizes port, TLS, custom timeout and defaults", func(t *testing.T) {
		got, err := NormalizeMySQLDSN("mysql://phasegrid_app:secret123@rds.vpc.local/tokeny_phasegrid?tls=preferred&timeout=5s")
		if err != nil {
			t.Fatalf("NormalizeMySQLDSN URL failed: %v", err)
		}
		parsed, err := mysqlDriver.ParseDSN(got)
		if err != nil {
			t.Fatalf("ParseDSN(got) failed: %v", err)
		}
		if parsed.Addr != "rds.vpc.local:3306" || parsed.Net != "tcp" {
			t.Fatalf("expected Addr=rds.vpc.local:3306 tcp, got %s %s", parsed.Net, parsed.Addr)
		}
		if parsed.TLSConfig != "preferred" || parsed.Timeout != 5*time.Second {
			t.Fatalf("expected tls=preferred and timeout=5s, got tls=%q timeout=%v", parsed.TLSConfig, parsed.Timeout)
		}
		if !parsed.ParseTime || !parsed.MultiStatements || !parsed.ClientFoundRows || !strings.Contains(got, "clientFoundRows=true") || !strings.Contains(got, "charset=utf8mb4") {
			t.Fatalf("missing enforced defaults in %q: %+v", got, parsed)
		}
	})

	t.Run("enforces clientFoundRows=true even when caller passes false", func(t *testing.T) {
		for _, raw := range []string{
			"phasegrid_app:pass@tcp(127.0.0.1:3306)/tokeny_phasegrid?clientFoundRows=false",
			"mysql://phasegrid_app:pass@127.0.0.1:3306/tokeny_phasegrid?clientFoundRows=false",
		} {
			got, err := NormalizeMySQLDSN(raw)
			if err != nil {
				t.Fatalf("NormalizeMySQLDSN(%q) failed: %v", raw, err)
			}
			parsed, err := mysqlDriver.ParseDSN(got)
			if err != nil {
				t.Fatalf("ParseDSN(%q) failed: %v", got, err)
			}
			if !parsed.ClientFoundRows || !strings.Contains(got, "clientFoundRows=true") {
				t.Fatalf("expected clientFoundRows=true in normalized DSN %q (parsed=%+v)", got, parsed)
			}
		}
	})

	t.Run("rejects empty or database-less DSNs fail-closed", func(t *testing.T) {
		badCases := []string{
			"",
			"   ",
			"phasegrid_app:pass@tcp(127.0.0.1:3306)/",
			"mysql://phasegrid_app:pass@127.0.0.1:3306/",
			"mysql://phasegrid_app:pass@127.0.0.1:3306",
		}
		for _, tc := range badCases {
			if _, err := NormalizeMySQLDSN(tc); err == nil {
				t.Fatalf("expected error for invalid DSN %q, got nil", tc)
			}
		}

		if _, err := Open(context.Background(), Config{Driver: "mysql", WriteDSN: ""}); err == nil {
			t.Fatalf("expected Open(mysql, empty WriteDSN) to fail closed")
		}
	})
}

func TestRebindMySQLCollation(t *testing.T) {
	b := &DBBundle{driver: "mysql"}
	in := `SELECT id, sort_key FROM phg_tasks WHERE title <> 'keep COLLATE "C" inside ''quotes''' ORDER BY sort_key COLLATE "C" ASC, kanban_sort_key collate "c" ASC`
	got := b.rebind(in)
	want := `SELECT id, sort_key FROM phg_tasks WHERE title <> 'keep COLLATE "C" inside ''quotes''' ORDER BY sort_key COLLATE utf8mb4_bin ASC, kanban_sort_key COLLATE utf8mb4_bin ASC`
	if got != want {
		t.Fatalf("RebindMySQL mismatch:\ngot:  %s\nwant: %s", got, want)
	}

	// SQLite driver must leave COLLATE "C" untouched.
	sqBundle := &DBBundle{driver: "sqlite"}
	if sqBundle.rebind(in) != in {
		t.Fatalf("expected sqlite rebind to preserve query verbatim")
	}
}

func TestMySQLErrorNormalization(t *testing.T) {
	b := &DBBundle{driver: "mysql"}

	dup := b.normalizeErr(&mysqlDriver.MySQLError{Number: 1062, Message: "Duplicate entry 'x' for key 'ux'"})
	if !IsUniqueConflict(dup) || IsForeignKeyConflict(dup) {
		t.Fatalf("expected 1062 -> ErrUniqueConflict, got %v", dup)
	}

	fkParent := b.normalizeErr(&mysqlDriver.MySQLError{Number: 1451, Message: "Cannot delete or update a parent row"})
	if !IsForeignKeyConflict(fkParent) || IsUniqueConflict(fkParent) {
		t.Fatalf("expected 1451 -> ErrForeignKeyConflict, got %v", fkParent)
	}

	fkChild := b.normalizeErr(&mysqlDriver.MySQLError{Number: 1452, Message: "Cannot add or update a child row"})
	if !IsForeignKeyConflict(fkChild) || IsUniqueConflict(fkChild) {
		t.Fatalf("expected 1452 -> ErrForeignKeyConflict, got %v", fkChild)
	}

	otherRaw := &mysqlDriver.MySQLError{Number: 1213, Message: "Deadlock found"}
	other := b.normalizeErr(otherRaw)
	if IsUniqueConflict(other) || IsForeignKeyConflict(other) {
		t.Fatalf("unexpected conflict mapping for 1213: %v", other)
	}
}

func TestMySQLTopologicalMigrationsContract(t *testing.T) {
	steps := MySQLMigrations()
	if len(steps) == 0 {
		t.Fatal("merged MySQL migrations must not be empty")
	}

	prevVer := 0
	var allDDL strings.Builder
	createTableRe := regexp.MustCompile(`(?i)CREATE\s+TABLE\s+IF\s+NOT\s+EXISTS\s+(phg_[a-z0-9_]+)`)

	for _, step := range steps {
		if step.Version <= prevVer {
			t.Fatalf("non-increasing migration version %d after %d", step.Version, prevVer)
		}
		prevVer = step.Version
		allDDL.WriteString(step.DDL)
		allDDL.WriteByte('\n')

		// Every table statement must specify InnoDB + utf8mb4_unicode_ci.
		tableCountInStep := len(createTableRe.FindAllString(step.DDL, -1))
		engineCountInStep := strings.Count(step.DDL, "ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci")
		if tableCountInStep != engineCountInStep {
			t.Fatalf("step %s has %d CREATE TABLE blocks but %d InnoDB utf8mb4 clauses", step.Name, tableCountInStep, engineCountInStep)
		}
	}

	if prevVer != LatestSchemaVersion() {
		t.Fatalf("expected final MySQL migration version %d, got %d", LatestSchemaVersion(), prevVer)
	}

	// Dual-engine parity: MySQL must declare exactly the same tables as SQLite.
	gotSorted := declaredTables(steps)
	wantSorted := declaredTables(SQLiteMigrations())
	if !slices.Equal(gotSorted, wantSorted) {
		t.Fatalf("MySQL/SQLite table parity mismatch:\nmysql  (%d): %v\nsqlite (%d): %v", len(gotSorted), gotSorted, len(wantSorted), wantSorted)
	}

	combined := allDDL.String()

	// Guard against SQLite-only syntax leaking into MySQL migrations.
	forbiddenSubstrings := []string{
		`COLLATE "C"`,
		"PRAGMA ",
		"AUTOINCREMENT",
		"CREATE INDEX IF NOT EXISTS",
		"CREATE UNIQUE INDEX IF NOT EXISTS",
		"MEDIUMTEXT   NOT NULL DEFAULT '{",
		"MEDIUMTEXT    NOT NULL DEFAULT '[",
	}
	for _, bad := range forbiddenSubstrings {
		if strings.Contains(combined, bad) {
			t.Fatalf("forbidden SQLite/invalid MySQL syntax %q found in MySQLTopologicalMigrations", bad)
		}
	}

	// Verify inline column REFERENCES were converted to explicit FOREIGN KEY constraints.
	inlineRefRe := regexp.MustCompile(`(?im)^\s+[a-z0-9_]+\s+VARCHAR\([0-9]+\)[^\n]*\bREFERENCES\b`)
	if loc := inlineRefRe.FindString(combined); loc != "" {
		t.Fatalf("found inline column REFERENCES instead of explicit FOREIGN KEY constraint: %s", loc)
	}

	// Verify binary collation on sort_key & kanban_sort_key and functional partial unique indexes.
	requiredFragments := []string{
		"sort_key              VARCHAR(64)   CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL",
		"kanban_sort_key       VARCHAR(64)  CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL",
		"UNIQUE KEY ux_phg_users_external_sub ((CASE WHEN external_sub <> '' THEN external_sub ELSE NULL END))",
		"UNIQUE KEY ux_phg_tasks_root_sort (tenant_id, project_id, (CASE WHEN parent_task_id IS NULL THEN sort_key COLLATE utf8mb4_bin ELSE NULL END))",
		"name                   VARCHAR(120)  NOT NULL CHECK (CHAR_LENGTH(name) BETWEEN 1 AND 120),",
	}
	for _, req := range requiredFragments {
		if !strings.Contains(combined, req) {
			t.Fatalf("missing required MySQL 8.0 schema clause: %s", req)
		}
	}
}

func TestMySQLLiveIntegrationIfConfigured(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("PHG_TEST_MYSQL_DSN"))
	if dsn == "" {
		t.Skip("PHG_TEST_MYSQL_DSN not set; skipping live MySQL 8.0 integration check")
	}

	ctx := context.Background()
	bundle, err := Open(ctx, Config{
		Driver:      "mysql",
		WriteDSN:    dsn,
		AutoMigrate: true,
	})
	if err != nil {
		t.Fatalf("Open & Migrate MySQL: %v", err)
	}
	defer func() { _ = bundle.Close() }()

	ver, err := bundle.CurrentSchemaVersion(ctx)
	if err != nil || ver != LatestSchemaVersion() {
		t.Fatalf("expected MySQL schema version %d, got %d (err=%v)", LatestSchemaVersion(), ver, err)
	}
	if err := bundle.Migrate(ctx); err != nil {
		t.Fatalf("second idempotent MigrateMySQL failed: %v", err)
	}

	tntID := id.MustNew(id.PrefixTenant)
	nowMs := time.Now().UTC().UnixMilli()
	slug := "my-" + strings.ToLower(tntID[4:12])
	if _, err := bundle.ExecContext(ctx,
		`INSERT INTO phg_tenants (id, tenant_id, slug, name, plan_tier, status, tokeny_org_id, settings_json, created_at_ms, updated_at_ms) VALUES (?, ?, ?, 'MySQL Test', 'free', 'active', '', '{}', ?, ?)`,
		tntID, tntID, slug, nowMs, nowMs,
	); err != nil {
		t.Fatalf("insert tenant on MySQL failed: %v", err)
	}
}

func TestMySQLPartialDDLRetryIdempotency(t *testing.T) {
	v17DDL := `
ALTER TABLE phg_projects
    ADD COLUMN visibility VARCHAR(16) NOT NULL DEFAULT 'workspace',
    ADD CONSTRAINT chk_phg_projects_visibility CHECK (visibility IN ('workspace', 'private'));

CREATE TABLE IF NOT EXISTS phg_project_members (
    id VARCHAR(64) NOT NULL PRIMARY KEY
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
`
	for _, errNum := range []uint16{1060, 1061, 3822} {
		var executed []string
		err := execMySQLMigrationStep(context.Background(), func(_ context.Context, q string, _ ...any) (sql.Result, error) {
			executed = append(executed, q)
			if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(q)), "ALTER TABLE") {
				return nil, &mysqlDriver.MySQLError{Number: errNum, Message: "duplicate on partial retry"}
			}
			return nil, nil
		}, v17DDL)
		if err != nil {
			t.Fatalf("expected MySQL error %d on ALTER TABLE ADD to be tolerated on retry, got %v", errNum, err)
		}
		if len(executed) != 2 {
			t.Fatalf("expected both ALTER and CREATE TABLE statements to run for error %d, ran %d", errNum, len(executed))
		}
	}

	// Non-duplicate errors on ALTER TABLE must still fail.
	err := execMySQLMigrationStep(context.Background(), func(_ context.Context, _ string, _ ...any) (sql.Result, error) {
		return nil, &mysqlDriver.MySQLError{Number: 1064, Message: "syntax error"}
	}, v17DDL)
	if err == nil {
		t.Fatal("expected syntax error 1064 on ALTER TABLE to fail")
	}

	// Duplicate errors on non-ALTER statements must NOT be swallowed.
	err = execMySQLMigrationStep(context.Background(), func(_ context.Context, _ string, _ ...any) (sql.Result, error) {
		return nil, &mysqlDriver.MySQLError{Number: 1060, Message: "unexpected dup column"}
	}, `CREATE TABLE phg_foo (id VARCHAR(64));`)
	if err == nil {
		t.Fatal("expected error 1060 on non-ALTER statement not to be swallowed")
	}

	// Verify every registered MySQL migration step splits cleanly into non-empty statements.
	for _, st := range MySQLMigrations() {
		parts := splitMySQLStatements(st.DDL)
		if len(parts) == 0 {
			t.Fatalf("step %s produced 0 SQL statements", st.Name)
		}
	}
}
