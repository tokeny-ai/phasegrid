package portfolio_test

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tokeny-ai/phasegrid/internal/domain/cpm"
	"github.com/tokeny-ai/phasegrid/internal/domain/project"
	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/events"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
	"github.com/tokeny-ai/phasegrid/internal/service/portfolio"
)

func (f *testFixture) createProjectWithTasks(t *testing.T, code string, titles ...string) (string, []string) {
	t.Helper()
	ctx := context.Background()
	p, err := f.prjSvc.CreateProject(ctx, f.rcOwnerA(), project.CreateProjectCmd{
		WorkspaceID:      f.wsA,
		Code:             code,
		Name:             "项目 " + code,
		AnchorStartDate:  "2026-05-11",
		StartImmediately: true,
	})
	if err != nil {
		t.Fatalf("create project %s: %v", code, err)
	}
	ids := make([]string, 0, len(titles))
	for _, title := range titles {
		mut, err := f.prjSvc.CreateTask(ctx, f.rcOwnerA(), project.CreateTaskCmd{
			ProjectID:        p.ID,
			Title:            title,
			DurationHalfDays: intPtr(2),
		})
		if err != nil {
			t.Fatalf("create task %s: %v", title, err)
		}
		ids = append(ids, mut.CreatedID)
	}
	return p.ID, ids
}

func (f *testFixture) crossDep(t *testing.T, predPrj, predID, succPrj, succID string) {
	t.Helper()
	if _, err := f.ptfSvc.CreateCrossDep(context.Background(), f.rcOwnerA(), f.wsA, portfolio.CreateCrossDepCmd{
		PredProjectID:  predPrj,
		PredTargetType: portfolio.PredTargetTask,
		PredTargetID:   predID,
		SuccProjectID:  succPrj,
		SuccTaskID:     succID,
		DepType:        portfolio.CrossDepFS,
	}); err != nil {
		t.Fatalf("create cross dep: %v", err)
	}
}

// An ordinary dependency inside one project must not close a cycle that runs through other projects.
func TestIntraProjectDependencyClosingCrossProjectCycleIsRejected(t *testing.T) {
	f := newTestFixture(t)
	ctx := context.Background()
	rc := f.rcOwnerA()

	pA, a := f.createProjectWithTasks(t, "CYC-A", "A1", "A2")
	pB, b := f.createProjectWithTasks(t, "CYC-B", "B1", "B2")
	// A1 -> B1 (cross), B1 -> B2 (intra), B2 -> A2 (cross).
	f.crossDep(t, pA, a[0], pB, b[0])
	if _, err := f.prjSvc.LinkDependency(ctx, rc, project.LinkDependencyCmd{ProjectID: pB, PredTaskID: b[0], SuccTaskID: b[1]}); err != nil {
		t.Fatalf("link B1->B2: %v", err)
	}
	f.crossDep(t, pB, b[1], pA, a[1])
	_ = f.bus.Drain(ctx)

	// A2 -> A1 would close A1 -> B1 -> B2 -> A2 -> A1.
	_, err := f.prjSvc.LinkDependency(ctx, rc, project.LinkDependencyCmd{ProjectID: pA, PredTaskID: a[1], SuccTaskID: a[0]})
	if err == nil {
		t.Fatal("expected intra-project dependency closing a cross-project cycle to be rejected")
	}
	if code := errs.FromError(err).Code; code != portfolio.CodeCrossDepCycle {
		t.Fatalf("expected %s, got %v", portfolio.CodeCrossDepCycle, err)
	}
	var cnt int
	if err := f.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM phg_dependencies WHERE tenant_id = ? AND project_id = ?`, f.tenantA, pA).Scan(&cnt); err != nil {
		t.Fatal(err)
	}
	if cnt != 0 {
		t.Fatalf("rejected dependency must be rolled back, found %d rows", cnt)
	}

	// The acyclic direction A1 -> A2 stays allowed.
	if _, err := f.prjSvc.LinkDependency(ctx, rc, project.LinkDependencyCmd{ProjectID: pA, PredTaskID: a[0], SuccTaskID: a[1]}); err != nil {
		t.Fatalf("link A1->A2 should be allowed: %v", err)
	}
}

// A cycle that bypassed the checks (e.g. two concurrent writers) must not reschedule forever.
func TestCrossProjectAlignmentTerminatesOnCycle(t *testing.T) {
	f := newTestFixture(t)
	ctx := context.Background()
	rc := f.rcOwnerA()

	var delayed atomic.Int64
	unsub := f.bus.Subscribe(func(_ context.Context, ev events.Event) {
		if ev.Type == events.CrossDepDelayed {
			delayed.Add(1)
		}
	})
	defer unsub()

	pA, a := f.createProjectWithTasks(t, "LOOP-A", "A1", "A2")
	pB, b := f.createProjectWithTasks(t, "LOOP-B", "B1", "B2")
	f.crossDep(t, pA, a[0], pB, b[0])
	if _, err := f.prjSvc.LinkDependency(ctx, rc, project.LinkDependencyCmd{ProjectID: pB, PredTaskID: b[0], SuccTaskID: b[1]}); err != nil {
		t.Fatalf("link B1->B2: %v", err)
	}
	f.crossDep(t, pB, b[1], pA, a[1])
	// Close the cycle behind the service's back: A2 -> A1.
	if _, err := f.db.ExecContext(ctx, `
		INSERT INTO phg_dependencies (id, tenant_id, project_id, pred_task_id, succ_task_id, dep_type, lag_half_days, created_at_ms, updated_at_ms)
		VALUES ('dep_raw_cycle', ?, ?, ?, ?, 'FS', 0, ?, ?)`, f.tenantA, pA, a[1], a[0], f.nowMs, f.nowMs); err != nil {
		t.Fatalf("insert raw dep: %v", err)
	}
	_ = f.bus.Drain(ctx)
	delayed.Store(0)

	later, _ := cpm.ISODateToSlot("2026-05-18", "AM")
	if _, err := f.prjSvc.RescheduleTask(ctx, rc, project.RescheduleTaskCmd{ProjectID: pA, TaskID: a[1], ConstraintStartSlot: later}); err != nil {
		t.Fatalf("reschedule A2: %v", err)
	}
	drainCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if err := f.bus.Drain(drainCtx); err != nil {
		t.Fatalf("cross-project alignment did not terminate: %v (crossdep.delayed so far: %d)", err, delayed.Load())
	}
	if n := delayed.Load(); n == 0 || n > 64 {
		t.Fatalf("expected a bounded, non-zero number of delay notifications, got %d", n)
	}
}

type countingTx struct {
	db.Tx
	n atomic.Int64
}

func (c *countingTx) ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error) {
	c.n.Add(1)
	return c.Tx.ExecContext(ctx, q, args...)
}

func (c *countingTx) QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	c.n.Add(1)
	return c.Tx.QueryContext(ctx, q, args...)
}

func (c *countingTx) QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row {
	c.n.Add(1)
	return c.Tx.QueryRowContext(ctx, q, args...)
}

type countingAuthz struct {
	mu    sync.Mutex
	calls int
	wsID  string
}

func (a *countingAuthz) AuthorizeProjectAccess(_ context.Context, _ reqctx.RequestContext, _, _ string) (string, string, error) {
	a.mu.Lock()
	a.calls++
	a.mu.Unlock()
	return a.wsID, "owner", nil
}

// Listing cross-project dependencies and the portfolio overview must cost a fixed number of queries and
// no per-project authorization round trips, however many projects and dependencies the workspace has.
func TestPortfolioReadsDoNotScaleQueriesWithProjects(t *testing.T) {
	f := newTestFixture(t)
	ctx := context.Background()
	rc := f.rcOwnerA()
	authz := &countingAuthz{wsID: f.wsA}
	svc := portfolio.NewService(portfolio.Config{DB: f.db, Project: f.prjSvc, Authz: authz, NowFunc: func() int64 { return f.nowMs }})

	mlsPrj, _ := f.createProjectWithTasks(t, "MLS-0", "M-T")
	mls, err := f.prjSvc.CreateMilestone(ctx, rc, project.CreateMilestoneCmd{ProjectID: mlsPrj, Name: "上线评审", TargetSlot: 7000})
	if err != nil {
		t.Fatalf("create milestone: %v", err)
	}

	var prjIDs, taskIDs []string
	addProjects := func(n int) {
		for range n {
			pid, tids := f.createProjectWithTasks(t, fmt.Sprintf("QC-%d", len(prjIDs)), "任务")
			if len(prjIDs) > 0 {
				f.crossDep(t, prjIDs[len(prjIDs)-1], taskIDs[len(taskIDs)-1], pid, tids[0])
			} else if _, err := f.ptfSvc.CreateCrossDep(ctx, rc, f.wsA, portfolio.CreateCrossDepCmd{
				PredProjectID: mlsPrj, PredTargetType: portfolio.PredTargetMilestone, PredTargetID: mls.ID,
				SuccProjectID: pid, SuccTaskID: tids[0], DepType: portfolio.CrossDepFS,
			}); err != nil {
				t.Fatalf("create milestone cross dep: %v", err)
			}
			prjIDs = append(prjIDs, pid)
			taskIDs = append(taskIDs, tids[0])
		}
		_ = f.bus.Drain(ctx)
	}
	measure := func() (int64, []portfolio.CrossDependencyDTO) {
		var n int64
		var list []portfolio.CrossDependencyDTO
		if err := f.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
			ct := &countingTx{Tx: tx}
			var err error
			list, err = svc.ListWorkspaceCrossDeps(db.ContextWithTx(txCtx, ct), rc, f.wsA, "")
			n = ct.n.Load()
			return err
		}); err != nil {
			t.Fatalf("list cross deps: %v", err)
		}
		return n, list
	}

	addProjects(3)
	small, list := measure()
	if len(list) != 3 {
		t.Fatalf("expected 3 cross deps, got %d", len(list))
	}
	addProjects(6)
	large, list := measure()
	if len(list) != 9 {
		t.Fatalf("expected 9 cross deps, got %d", len(list))
	}
	if large != small {
		t.Fatalf("query count grew with dependencies: %d with 3, %d with 9", small, large)
	}
	for _, d := range list {
		switch d.PredTargetType {
		case portfolio.PredTargetMilestone:
			if d.PredTargetTitle != "上线评审" || d.PredStartSlot != mls.TargetSlot {
				t.Fatalf("milestone predecessor not hydrated: %+v", d)
			}
		default:
			if d.PredTargetTitle != "任务" || d.PredEndSlot <= d.PredStartSlot {
				t.Fatalf("task predecessor not hydrated: %+v", d)
			}
		}
	}

	if _, err := svc.GetPortfolioOverview(ctx, rc, f.wsA, portfolio.OverviewQuery{}); err != nil {
		t.Fatalf("overview: %v", err)
	}
	authz.mu.Lock()
	calls := authz.calls
	authz.mu.Unlock()
	if calls != 0 {
		t.Fatalf("expected no per-project authorization calls, got %d", calls)
	}
}
