package db

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/tokeny-ai/phasegrid/internal/platform/id"
)

func TestSQLiteDualPoolMigrationsCollationAndReentrantWithTx(t *testing.T) {
	ctx := context.Background()
	dbFile := filepath.Join(t.TempDir(), "phasegrid_test.db")

	bundle, err := Open(ctx, Config{
		Driver:      "sqlite",
		FilePath:    dbFile,
		AutoMigrate: true,
	})
	if err != nil {
		t.Fatalf("Open & Migrate: %v", err)
	}
	defer func() { _ = bundle.Close() }()

	// 1. Verify schema version == LatestSchemaVersion() (max registered step) and idempotent re-run.
	ver, err := bundle.CurrentSchemaVersion(ctx)
	if err != nil || ver != LatestSchemaVersion() {
		t.Fatalf("expected schema version %d, got %d (err=%v)", LatestSchemaVersion(), ver, err)
	}
	if ver < 10 {
		t.Fatalf("expected the v10 foundation step to be registered, latest=%d", ver)
	}
	if err := bundle.Migrate(ctx); err != nil {
		t.Fatalf("idempotent Migrate second run failed: %v", err)
	}

	// 2. Physical tables must equal exactly the tables declared by the merged migration steps, and every
	// table except the process-wide lease table must carry tenant_id (D09 §1 red line).
	rows, err := bundle.QueryContext(ctx, `SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' ORDER BY name ASC`)
	if err != nil {
		t.Fatalf("query sqlite_master: %v", err)
	}
	var gotTables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		gotTables = append(gotTables, name)
	}
	_ = rows.Close()

	wantTables := declaredTables(SQLiteMigrations())
	if !slices.Equal(gotTables, wantTables) {
		t.Fatalf("table mismatch:\ngot  (%d): %v\nwant (%d): %v", len(gotTables), gotTables, len(wantTables), wantTables)
	}
	for _, tbl := range gotTables {
		if tbl == "phg_job_leases" {
			continue
		}
		var hasTenant int
		if err := bundle.QueryRowContext(ctx, `SELECT COUNT(1) FROM pragma_table_info(?) WHERE name = 'tenant_id'`, tbl).Scan(&hasTenant); err != nil {
			t.Fatal(err)
		}
		if hasTenant != 1 {
			t.Fatalf("table %s lacks tenant_id", tbl)
		}
	}

	// 3. Verify ReadPool enforces query_only=ON.
	_, readWriteErr := bundle.ReadPool().ExecContext(ctx,
		`INSERT INTO phg_tenants (id, tenant_id, slug, name, created_at_ms, updated_at_ms) VALUES ('tnt_00000000000000000001','tnt_00000000000000000001','readonly-test','RO',1,1)`)
	if readWriteErr == nil {
		t.Fatalf("expected ReadPool write attempt to fail under query_only=1")
	}

	// 4. Verify COLLATE "C" ASCII byte ordering ('0' < '9' < 'A' < 'Z' < 'a' < 'z') per D01 T-01.
	tntID := id.MustNew(id.PrefixTenant)
	usrID := id.MustNew(id.PrefixUser)
	wspID := id.MustNew(id.PrefixWorkspace)
	calID := id.MustNew(id.PrefixCalendar)
	prjID := id.MustNew(id.PrefixProject)
	nowMs := time.Now().UTC().UnixMilli()

	err = bundle.WithTx(ctx, func(txCtx context.Context, tx Tx) error {
		if _, err := tx.ExecContext(txCtx,
			`INSERT INTO phg_tenants (id, tenant_id, slug, name, plan_tier, status, created_at_ms, updated_at_ms) VALUES (?, ?, 'acme-corp', 'Acme', 'ce', 'active', ?, ?)`,
			tntID, tntID, nowMs, nowMs); err != nil {
			return err
		}
		// Nested WithTx level 2 & level 3: must reuse txCtx without deadlocking MaxOpenConns=1!
		return bundle.WithTx(txCtx, func(innerCtx context.Context, innerTx Tx) error {
			if _, err := innerTx.ExecContext(innerCtx,
				`INSERT INTO phg_users (id, tenant_id, email, display_name, created_at_ms, updated_at_ms) VALUES (?, ?, 'admin@acme.cn', 'Admin', ?, ?)`,
				usrID, tntID, nowMs, nowMs); err != nil {
				return err
			}
			return bundle.WithTx(innerCtx, func(deepCtx context.Context, deepTx Tx) error {
				if _, err := deepTx.ExecContext(deepCtx,
					`INSERT INTO phg_workspaces (id, tenant_id, slug, name, is_default, created_by, created_at_ms, updated_at_ms) VALUES (?, ?, 'default', 'Default WS', 1, ?, ?, ?)`,
					wspID, tntID, usrID, nowMs, nowMs); err != nil {
					return err
				}
				if _, err := deepTx.ExecContext(deepCtx,
					`INSERT INTO phg_calendars (id, tenant_id, code, name, workweek_mask, created_at_ms, updated_at_ms) VALUES (?, ?, 'std', 'Standard', 62, ?, ?)`,
					calID, tntID, nowMs, nowMs); err != nil {
					return err
				}
				_, err := deepTx.ExecContext(deepCtx,
					`INSERT INTO phg_projects (id, tenant_id, workspace_id, calendar_id, code, name, anchor_start_slot, calc_start_slot, calc_end_slot, owner_id, created_at_ms, updated_at_ms) VALUES (?, ?, ?, ?, 'PRJ-1', 'Demo', 100, 100, 110, ?, ?, ?)`,
					prjID, tntID, wspID, calID, usrID, nowMs, nowMs)
				return err
			})
		})
	})
	if err != nil {
		t.Fatalf("nested WithTx failed: %v", err)
	}

	// Insert milestones with mixed-case Base62 keys in shuffled order and verify COLLATE "C" order.
	shuffledKeys := []string{"z", "A", "0", "a", "9", "Z"}
	for _, sk := range shuffledKeys {
		mID := id.MustNew(id.PrefixMilestone)
		if _, err := bundle.ExecContext(ctx,
			`INSERT INTO phg_milestones (id, tenant_id, project_id, name, target_slot, predicted_slot, sort_key, created_at_ms, updated_at_ms) VALUES (?, ?, ?, ?, 110, 110, ?, ?, ?)`,
			mID, tntID, prjID, "M-"+sk, sk, nowMs, nowMs); err != nil {
			t.Fatalf("insert milestone %s: %v", sk, err)
		}
	}

	mRows, err := bundle.QueryContext(ctx,
		`SELECT sort_key FROM phg_milestones WHERE tenant_id = ? AND project_id = ? ORDER BY sort_key ASC`,
		tntID, prjID)
	if err != nil {
		t.Fatal(err)
	}
	var ordered []string
	for mRows.Next() {
		var sk string
		if err := mRows.Scan(&sk); err != nil {
			t.Fatal(err)
		}
		ordered = append(ordered, sk)
	}
	_ = mRows.Close()

	wantOrder := []string{"0", "9", "A", "Z", "a", "z"}
	if !slices.Equal(ordered, wantOrder) {
		t.Fatalf("COLLATE \"C\" order mismatch: got %v, want %v", ordered, wantOrder)
	}

	// 5. Verify Unique Conflict normalization.
	dupTntID := id.MustNew(id.PrefixTenant)
	_, dupErr := bundle.ExecContext(ctx,
		`INSERT INTO phg_tenants (id, tenant_id, slug, name, created_at_ms, updated_at_ms) VALUES (?, ?, 'acme-corp', 'Dup', ?, ?)`,
		dupTntID, dupTntID, nowMs, nowMs)
	if !IsUniqueConflict(dupErr) {
		t.Fatalf("expected ErrUniqueConflict, got %v", dupErr)
	}

	// 6. Verify nested rollback atomicity.
	sentinelErr := errors.New("abort inner")
	beforeCnt := countAuditRows(t, ctx, bundle, tntID)
	rbErr := bundle.WithTx(ctx, func(txCtx context.Context, tx Tx) error {
		audID := id.MustNew(id.PrefixAuditLog)
		if _, err := tx.ExecContext(txCtx,
			`INSERT INTO phg_audit_logs (id, tenant_id, seq_no, actor_id, principal_type, action, risk_level, target_type, target_id, request_id, created_at_ms, prev_hash, entry_hash)
			 VALUES (?, ?, 1, ?, 'user_jwt', 'test.op', 'L1', 'project', ?, 'req_1', ?, ?, ?)`,
			audID, tntID, usrID, prjID, nowMs,
			"0000000000000000000000000000000000000000000000000000000000000000",
			"1111111111111111111111111111111111111111111111111111111111111111"); err != nil {
			return err
		}
		return bundle.WithTx(txCtx, func(context.Context, Tx) error {
			return sentinelErr
		})
	})
	if !errors.Is(rbErr, sentinelErr) || countAuditRows(t, ctx, bundle, tntID) != beforeCnt {
		t.Fatalf("expected full outer rollback on inner WithTx failure")
	}

	// 7. Concurrent 20 writers (nested WithTx) + 30 readers => SQLITE_BUSY == 0 (D01 C-02).
	var wg sync.WaitGroup
	for w := 0; w < 20; w++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			for step := 0; step < 5; step++ {
				err := bundle.WithTx(ctx, func(txCtx context.Context, tx Tx) error {
					var maxSeq int64
					_ = tx.QueryRowContext(txCtx, `SELECT COALESCE(MAX(seq_no), 0) FROM phg_audit_logs WHERE tenant_id = ?`, tntID).Scan(&maxSeq)
					return bundle.WithTx(txCtx, func(innerCtx context.Context, innerTx Tx) error {
						audID := id.MustNew(id.PrefixAuditLog)
						_, err := innerTx.ExecContext(innerCtx,
							`INSERT INTO phg_audit_logs (id, tenant_id, seq_no, actor_id, principal_type, action, risk_level, target_type, target_id, request_id, created_at_ms, prev_hash, entry_hash)
							 VALUES (?, ?, ?, ?, 'user_jwt', 'test.concurrent', 'L1', 'project', ?, 'req_c', ?, ?, ?)`,
							audID, tntID, maxSeq+1, usrID, prjID, nowMs,
							"0000000000000000000000000000000000000000000000000000000000000000",
							"2222222222222222222222222222222222222222222222222222222222222222")
						return err
					})
				})
				if err != nil {
					t.Errorf("writer %d step %d failed: %v", idx, step, err)
				}
			}
		}(w)
	}
	for r := 0; r < 30; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for step := 0; step < 10; step++ {
				var cnt int
				if err := bundle.QueryRowContext(ctx, `SELECT COUNT(1) FROM phg_audit_logs WHERE tenant_id = ?`, tntID).Scan(&cnt); err != nil {
					t.Errorf("concurrent read failed: %v", err)
				}
			}
		}()
	}
	wg.Wait()

	if busy := bundle.SQLiteBusyCount(); busy != 0 {
		t.Fatalf("expected SQLITE_BUSY == 0, got %d", busy)
	}
	if got := countAuditRows(t, ctx, bundle, tntID); got != 100 {
		t.Fatalf("expected 100 audit rows, got %d", got)
	}

	// 8. Verify RebindPostgres skips single-quoted literals.
	rebound := RebindPostgres(`SELECT * FROM phg_tasks WHERE tenant_id = ? AND title <> 'what?''ever?' AND status = ?`)
	wantSQL := `SELECT * FROM phg_tasks WHERE tenant_id = $1 AND title <> 'what?''ever?' AND status = $2`
	if rebound != wantSQL {
		t.Fatalf("RebindPostgres mismatch:\ngot:  %s\nwant: %s", rebound, wantSQL)
	}
}

func countAuditRows(t *testing.T, ctx context.Context, b *DBBundle, tntID string) int {
	t.Helper()
	var cnt int
	if err := b.QueryRowContext(ctx, `SELECT COUNT(1) FROM phg_audit_logs WHERE tenant_id = ?`, tntID).Scan(&cnt); err != nil {
		t.Fatal(err)
	}
	return cnt
}

func TestTryAcquireLeaseSubMillisecondTTL(t *testing.T) {
	ctx := context.Background()
	bundle, err := Open(ctx, Config{Driver: "sqlite", FilePath: ":memory:", AutoMigrate: true})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = bundle.Close() }()

	beforeMs := time.Now().UTC().UnixMilli()
	ok, err := bundle.TryAcquireLease(ctx, "job:subms", "holder-a", 500*time.Microsecond)
	if err != nil || !ok {
		t.Fatalf("expected sub-ms lease acquire to succeed, ok=%v err=%v", ok, err)
	}
	var expMs int64
	if err := bundle.QueryRowContext(ctx, `SELECT expires_at_ms FROM phg_job_leases WHERE name = 'job:subms'`).Scan(&expMs); err != nil {
		t.Fatalf("query lease: %v", err)
	}
	if expMs < beforeMs+1 {
		t.Fatalf("expected expires_at_ms >= %d (clamped >= 1ms), got %d", beforeMs+1, expMs)
	}
}
