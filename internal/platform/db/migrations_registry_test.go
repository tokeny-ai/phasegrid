package db

import (
	"context"
	"errors"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

var createTableNameRe = regexp.MustCompile(`(?i)CREATE\s+TABLE\s+IF\s+NOT\s+EXISTS\s+(phg_[a-z0-9_]+)`)

// declaredTables returns the sorted, de-duplicated table names created by the given steps.
func declaredTables(steps []MigrationStep) []string {
	var out []string
	for _, st := range steps {
		for _, m := range createTableNameRe.FindAllStringSubmatch(st.DDL, -1) {
			out = append(out, m[1])
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func TestBuildMigrationPlanMergesSortsAndRejectsConflicts(t *testing.T) {
	core := []MigrationStep{{Version: 1, Name: "a", DDL: "x"}, {Version: 2, Name: "b", DDL: "x"}}
	coreMy := []MigrationStep{{Version: 1, Name: "a_m", DDL: "x"}, {Version: 2, Name: "b_m", DDL: "x"}}

	// Module steps registered out of order are merged and sorted; latest is the max version.
	p := buildMigrationPlan(core,
		[]MigrationStep{{Version: 12, Name: "notify", DDL: "x"}, {Version: 11, Name: "collab", DDL: "x"}},
		coreMy,
		[]MigrationStep{{Version: 11, Name: "collab_m", DDL: "x"}, {Version: 12, Name: "notify_m", DDL: "x"}})
	if p.err != nil {
		t.Fatalf("unexpected plan error: %v", p.err)
	}
	var vers []int
	for _, st := range p.sqlite {
		vers = append(vers, st.Version)
	}
	if !slices.Equal(vers, []int{1, 2, 11, 12}) || p.latest != 12 || p.mysql[2].Name != "collab_m" {
		t.Fatalf("unexpected merged plan: versions=%v latest=%d mysql=%v", vers, p.latest, p.mysql)
	}

	// Two modules claiming the same slot are rejected.
	dup := buildMigrationPlan(core, []MigrationStep{{Version: 2, Name: "clash", DDL: "x"}}, coreMy, nil)
	if dup.err == nil || !strings.Contains(dup.err.Error(), "duplicate sqlite migration version 2") {
		t.Fatalf("expected duplicate version error, got %v", dup.err)
	}

	// A step registered for SQLite only is dialect drift.
	drift := buildMigrationPlan(core, []MigrationStep{{Version: 13, Name: "timesheet", DDL: "x"}}, coreMy, nil)
	if drift.err == nil || !strings.Contains(drift.err.Error(), "dialect drift") {
		t.Fatalf("expected dialect drift error, got %v", drift.err)
	}
	drift2 := buildMigrationPlan(core, []MigrationStep{{Version: 13, Name: "t", DDL: "x"}}, coreMy, []MigrationStep{{Version: 14, Name: "t", DDL: "x"}})
	if drift2.err == nil {
		t.Fatal("expected mismatched versions across dialects to be rejected")
	}

	// Empty DDL is rejected.
	empty := buildMigrationPlan(core, []MigrationStep{{Version: 15, Name: "gov"}}, coreMy, []MigrationStep{{Version: 15, Name: "gov", DDL: "x"}})
	if empty.err == nil {
		t.Fatal("expected empty DDL to be rejected")
	}

	// The real registry (core + init()-registered module files) is valid.
	if err := ValidateMigrations(); err != nil {
		t.Fatalf("registered migrations invalid: %v", err)
	}
}

func openTestSQLite(t *testing.T) *DBBundle {
	t.Helper()
	b, err := Open(context.Background(), Config{Driver: "sqlite", FilePath: filepath.Join(t.TempDir(), "t.db"), AutoMigrate: true})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = b.Close() })
	return b
}

func TestJobLeaseExclusivityRenewalAndTakeover(t *testing.T) {
	ctx := context.Background()
	b := openTestSQLite(t)

	ok, err := b.TryAcquireLease(ctx, "reminder.scan", "node-a", time.Hour)
	if err != nil || !ok {
		t.Fatalf("node-a first claim: ok=%v err=%v", ok, err)
	}
	if ok, err := b.TryAcquireLease(ctx, "reminder.scan", "node-b", time.Hour); err != nil || ok {
		t.Fatalf("node-b must not steal a live lease: ok=%v err=%v", ok, err)
	}
	if ok, err := b.TryAcquireLease(ctx, "reminder.scan", "node-a", time.Hour); err != nil || !ok {
		t.Fatalf("holder renewal must succeed: ok=%v err=%v", ok, err)
	}
	// Leases are per name.
	if ok, err := b.TryAcquireLease(ctx, "webhook.deliver", "node-b", time.Hour); err != nil || !ok {
		t.Fatalf("independent lease claim: ok=%v err=%v", ok, err)
	}

	// Release lets another node take over immediately.
	if err := b.ReleaseLease(ctx, "reminder.scan", "node-a"); err != nil {
		t.Fatal(err)
	}
	if ok, err := b.TryAcquireLease(ctx, "reminder.scan", "node-b", time.Hour); err != nil || !ok {
		t.Fatalf("takeover after release: ok=%v err=%v", ok, err)
	}

	// Expiry also allows takeover.
	if ok, err := b.TryAcquireLease(ctx, "short", "node-a", time.Millisecond); err != nil || !ok {
		t.Fatalf("short claim: ok=%v err=%v", ok, err)
	}
	time.Sleep(5 * time.Millisecond)
	if ok, err := b.TryAcquireLease(ctx, "short", "node-b", time.Hour); err != nil || !ok {
		t.Fatalf("takeover after expiry: ok=%v err=%v", ok, err)
	}
}

func TestAfterCommitRunsOnOutermostCommitOnly(t *testing.T) {
	ctx := context.Background()
	b := openTestSQLite(t)

	var ran []string
	err := b.WithTx(ctx, func(txCtx context.Context, _ Tx) error {
		AfterCommit(txCtx, func() { ran = append(ran, "outer") })
		return b.WithTx(txCtx, func(inner context.Context, _ Tx) error {
			AfterCommit(inner, func() { ran = append(ran, "inner") })
			if len(ran) != 0 {
				t.Fatal("callbacks must not run before commit")
			}
			return nil
		})
	})
	if err != nil || !slices.Equal(ran, []string{"outer", "inner"}) {
		t.Fatalf("expected both callbacks after commit in order, got %v (err=%v)", ran, err)
	}

	ran = nil
	sentinel := errors.New("rollback")
	err = b.WithTx(ctx, func(txCtx context.Context, _ Tx) error {
		AfterCommit(txCtx, func() { ran = append(ran, "dropped") })
		return sentinel
	})
	if !errors.Is(err, sentinel) || len(ran) != 0 {
		t.Fatalf("callbacks must be dropped on rollback, got %v", ran)
	}

	AfterCommit(ctx, func() { ran = append(ran, "immediate") })
	if !slices.Equal(ran, []string{"immediate"}) {
		t.Fatalf("callback outside a transaction must run immediately, got %v", ran)
	}
}
