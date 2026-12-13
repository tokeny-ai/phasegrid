package agile_test

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/id"
	"github.com/tokeny-ai/phasegrid/internal/service/agile"
)

// probeTx records the first statement a transaction runs, and lets a test hold given statements until the
// others arrive.
type probeTx struct {
	db.Tx
	mu    sync.Mutex
	first string
	hold  func(query string)
}

func (p *probeTx) ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error) {
	p.mu.Lock()
	if p.first == "" {
		p.first = q
	}
	hold := p.hold
	p.mu.Unlock()
	if hold != nil {
		hold(q)
	}
	return p.Tx.ExecContext(ctx, q, args...)
}

func (p *probeTx) QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	p.mu.Lock()
	if p.first == "" {
		p.first = q
	}
	hold := p.hold
	p.mu.Unlock()
	if hold != nil {
		hold(q)
	}
	return p.Tx.QueryContext(ctx, q, args...)
}

func (p *probeTx) QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row {
	p.mu.Lock()
	if p.first == "" {
		p.first = q
	}
	hold := p.hold
	p.mu.Unlock()
	if hold != nil {
		hold(q)
	}
	return p.Tx.QueryRowContext(ctx, q, args...)
}

func (p *probeTx) firstStatement() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.first
}

// startSprintUnderProbe runs StartSprint inside one write transaction wrapped by probeTx.
func startSprintUnderProbe(t *testing.T, f *testFixture, sprintID string, hold func(string)) *probeTx {
	t.Helper()
	var probe *probeTx
	err := f.bundle.WithTx(context.Background(), func(txCtx context.Context, tx db.Tx) error {
		probe = &probeTx{Tx: tx, hold: hold}
		_, err := f.svc.StartSprint(db.ContextWithTx(txCtx, probe), f.rcA(), f.prjA, sprintID)
		return err
	})
	if err != nil {
		t.Fatalf("StartSprint %s: %v", sprintID, err)
	}
	return probe
}

// On MySQL, "at most one active sprint" is a read-then-write under REPEATABLE READ. It is only safe when the
// transaction's first statement locks the project row, so concurrent starts cannot each read "none active"
// from their own snapshot. SQLite write transactions already hold the database lock, so this applies to MySQL.
func TestSprintStartLocksProjectBeforeReading(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("PHG_TEST_MYSQL_DSN"))
	if dsn == "" {
		t.Skip("PHG_TEST_MYSQL_DSN not set; skipping MySQL sprint start lock check")
	}
	f := newFixtureWith(t, db.Config{Driver: "mysql", WriteDSN: dsn, AutoMigrate: true},
		"-"+strings.ToLower(id.MustNew(id.PrefixTenant)[4:14]))
	ctx := context.Background()

	sp, err := f.svc.CreateSprint(ctx, f.rcA(), f.prjA, agile.CreateSprintCmd{Name: "启动加锁", StartDate: "2026-05-04", EndDate: "2026-05-08"})
	if err != nil {
		t.Fatalf("CreateSprint: %v", err)
	}
	probe := startSprintUnderProbe(t, f, sp.ID, nil)
	first := strings.Join(strings.Fields(probe.firstStatement()), " ")
	if !strings.HasPrefix(first, "SELECT id FROM phg_projects") || !strings.HasSuffix(first, "FOR UPDATE") {
		t.Fatalf("StartSprint must lock the project row before its first read, first statement was %q", first)
	}
}

// With the lock in place, starts racing for the same project are serialized: exactly one may succeed.
func TestMySQLConcurrentSprintStartsLeaveOneActive(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("PHG_TEST_MYSQL_DSN"))
	if dsn == "" {
		t.Skip("PHG_TEST_MYSQL_DSN not set; skipping live MySQL sprint start race check")
	}
	f := newFixtureWith(t, db.Config{Driver: "mysql", WriteDSN: dsn, AutoMigrate: true},
		"-"+strings.ToLower(id.MustNew(id.PrefixTenant)[4:14]))
	ctx := context.Background()

	const starters = 6
	sprintIDs := make([]string, starters)
	for i := range sprintIDs {
		sp, err := f.svc.CreateSprint(ctx, f.rcA(), f.prjA, agile.CreateSprintCmd{
			Name: fmt.Sprintf("并发迭代 %d", i), StartDate: "2026-05-04", EndDate: "2026-05-08",
		})
		if err != nil {
			t.Fatalf("CreateSprint: %v", err)
		}
		sprintIDs[i] = sp.ID
	}

	var wg sync.WaitGroup
	var mu sync.Mutex
	okCount := 0
	start := make(chan struct{})
	for _, sid := range sprintIDs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			// Losing starts fail in assorted ways (audit sequence collisions, deadlocks) without the lock, so the
			// invariant under test is how many sprints end up active.
			if _, err := f.svc.StartSprint(ctx, f.rcA(), f.prjA, sid); err == nil {
				mu.Lock()
				okCount++
				mu.Unlock()
			}
		}()
	}
	close(start)
	wg.Wait()

	var active int
	if err := f.bundle.QueryRowContext(ctx, `SELECT COUNT(1) FROM phg_sprints WHERE tenant_id = ? AND project_id = ? AND status = 'active'`,
		f.tntA, f.prjA).Scan(&active); err != nil {
		t.Fatal(err)
	}
	if active != 1 || okCount != 1 {
		t.Fatalf("expected exactly one active sprint, got active=%d started=%d", active, okCount)
	}
}
