package portfolio_test

import (
	"context"
	"testing"

	"github.com/tokeny-ai/phasegrid/internal/domain/project"
	"github.com/tokeny-ai/phasegrid/internal/service/portfolio"
)

func TestD09PortfolioCrossDepDeleteReleasesAutoPinnedConstraint(t *testing.T) {
	f := newTestFixture(t)
	ctx := context.Background()
	rcOwner := f.rcOwnerA()

	// Create 3 projects anchored on the same day so CPM natural start for B is anchorSlot.
	pA1, err := f.prjSvc.CreateProject(ctx, rcOwner, project.CreateProjectCmd{
		WorkspaceID: f.wsA, Code: "CD-A1", Name: "上游项目1", AnchorStartDate: "2026-05-11", AnchorStartHalf: "AM", StartImmediately: true,
	})
	if err != nil {
		t.Fatalf("create pA1: %v", err)
	}
	pA2, err := f.prjSvc.CreateProject(ctx, rcOwner, project.CreateProjectCmd{
		WorkspaceID: f.wsA, Code: "CD-A2", Name: "上游项目2", AnchorStartDate: "2026-05-11", AnchorStartHalf: "AM", StartImmediately: true,
	})
	if err != nil {
		t.Fatalf("create pA2: %v", err)
	}
	pB, err := f.prjSvc.CreateProject(ctx, rcOwner, project.CreateProjectCmd{
		WorkspaceID: f.wsA, Code: "CD-B", Name: "下游项目B", AnchorStartDate: "2026-05-11", AnchorStartHalf: "AM", StartImmediately: true,
	})
	if err != nil {
		t.Fatalf("create pB: %v", err)
	}

	dur4, dur10, dur2 := 4, 10, 2
	tA1, err := f.prjSvc.CreateTask(ctx, rcOwner, project.CreateTaskCmd{ProjectID: pA1.ID, Title: "上游短任务", DurationHalfDays: &dur4})
	if err != nil {
		t.Fatalf("create tA1: %v", err)
	}
	tA2, err := f.prjSvc.CreateTask(ctx, rcOwner, project.CreateTaskCmd{ProjectID: pA2.ID, Title: "上游长任务", DurationHalfDays: &dur10})
	if err != nil {
		t.Fatalf("create tA2: %v", err)
	}
	tB, err := f.prjSvc.CreateTask(ctx, rcOwner, project.CreateTaskCmd{ProjectID: pB.ID, Title: "下游受依赖任务", DurationHalfDays: &dur2})
	if err != nil {
		t.Fatalf("create tB: %v", err)
	}
	_ = f.bus.Drain(ctx)

	bInitial, err := f.prjSvc.GetTask(ctx, rcOwner, pB.ID, tB.CreatedID)
	if err != nil {
		t.Fatalf("get initial tB: %v", err)
	}
	initialStart := bInitial.StartSlot

	// 1. Link tA1 (4hd) -> tB and tA2 (10hd) -> tB. tB gets auto-pinned to tA2's end slot!
	cd1, err := f.ptfSvc.CreateCrossDep(ctx, rcOwner, f.wsA, portfolio.CreateCrossDepCmd{
		PredProjectID: pA1.ID, PredTargetType: portfolio.PredTargetTask, PredTargetID: tA1.CreatedID,
		SuccProjectID: pB.ID, SuccTaskID: tB.CreatedID, DepType: portfolio.CrossDepFS,
	})
	if err != nil {
		t.Fatalf("create cd1: %v", err)
	}
	cd2, err := f.ptfSvc.CreateCrossDep(ctx, rcOwner, f.wsA, portfolio.CreateCrossDepCmd{
		PredProjectID: pA2.ID, PredTargetType: portfolio.PredTargetTask, PredTargetID: tA2.CreatedID,
		SuccProjectID: pB.ID, SuccTaskID: tB.CreatedID, DepType: portfolio.CrossDepFS,
	})
	if err != nil {
		t.Fatalf("create cd2: %v", err)
	}
	_ = f.bus.Drain(ctx)

	bAfterBoth, err := f.prjSvc.GetTask(ctx, rcOwner, pB.ID, tB.CreatedID)
	if err != nil {
		t.Fatalf("get tB after both deps: %v", err)
	}
	if bAfterBoth.ConstraintStartSlot != cd2.LastSyncedSlot || bAfterBoth.StartSlot <= initialStart {
		t.Fatalf("expected tB pinned at cd2.LastSyncedSlot=%d, got constraint=%d start=%d", cd2.LastSyncedSlot, bAfterBoth.ConstraintStartSlot, bAfterBoth.StartSlot)
	}

	// 2. Delete the binding cd2 with releaseConstraint=true -> tB's constraint must lower to cd1's required slot (NOT clear completely)!
	released1, err := f.ptfSvc.DeleteCrossDep(ctx, rcOwner, f.wsA, cd2.ID, true)
	if err != nil || !released1 {
		t.Fatalf("expected cd2 delete to adjust constraint (released=true), got released=%v err=%v", released1, err)
	}
	_ = f.bus.Drain(ctx)
	bAfterDel2, err := f.prjSvc.GetTask(ctx, rcOwner, pB.ID, tB.CreatedID)
	if err != nil {
		t.Fatalf("get tB after cd2 delete: %v", err)
	}
	if bAfterDel2.ConstraintStartSlot != cd1.LastSyncedSlot {
		t.Fatalf("expected tB constraint lowered to cd1.LastSyncedSlot=%d, got %d", cd1.LastSyncedSlot, bAfterDel2.ConstraintStartSlot)
	}

	// 3. Delete the last cross-dep cd1 with releaseConstraint=true -> tB's constraint is cleared (-1) and CPM pulls tB back to initialStart!
	released2, err := f.ptfSvc.DeleteCrossDep(ctx, rcOwner, f.wsA, cd1.ID, true)
	if err != nil || !released2 {
		t.Fatalf("expected cd1 delete to release constraint (released=true), got released=%v err=%v", released2, err)
	}
	_ = f.bus.Drain(ctx)
	bAfterDel1, err := f.prjSvc.GetTask(ctx, rcOwner, pB.ID, tB.CreatedID)
	if err != nil {
		t.Fatalf("get tB after cd1 delete: %v", err)
	}
	if bAfterDel1.ConstraintStartSlot != -1 || bAfterDel1.StartSlot != initialStart {
		t.Fatalf("expected tB constraint cleared (-1) and pulled back to %d, got constraint=%d start=%d", initialStart, bAfterDel1.ConstraintStartSlot, bAfterDel1.StartSlot)
	}

	// 4. Delete with releaseConstraint=false keeps constraint pinned!
	cdKeep, err := f.ptfSvc.CreateCrossDep(ctx, rcOwner, f.wsA, portfolio.CreateCrossDepCmd{
		PredProjectID: pA1.ID, PredTargetType: portfolio.PredTargetTask, PredTargetID: tA1.CreatedID,
		SuccProjectID: pB.ID, SuccTaskID: tB.CreatedID, DepType: portfolio.CrossDepFS,
	})
	if err != nil {
		t.Fatalf("create cdKeep: %v", err)
	}
	_ = f.bus.Drain(ctx)
	releasedFalse, err := f.ptfSvc.DeleteCrossDep(ctx, rcOwner, f.wsA, cdKeep.ID, false)
	if err != nil || releasedFalse {
		t.Fatalf("expected releaseConstraint=false -> released=false, got released=%v err=%v", releasedFalse, err)
	}
	bStillPinned, _ := f.prjSvc.GetTask(ctx, rcOwner, pB.ID, tB.CreatedID)
	if bStillPinned.ConstraintStartSlot != cdKeep.LastSyncedSlot {
		t.Fatalf("expected tB constraint preserved at %d when releaseConstraint=false, got %d", cdKeep.LastSyncedSlot, bStillPinned.ConstraintStartSlot)
	}

	// Clear constraint, recreate link, manually edit tB constraint -> delete must NOT overwrite manual pin!
	clearSlot := -1
	if _, err := f.prjSvc.UpdateTask(ctx, rcOwner, project.UpdateTaskCmd{ProjectID: pB.ID, TaskID: tB.CreatedID, ConstraintStartSlot: &clearSlot}); err != nil {
		t.Fatalf("clear constraint: %v", err)
	}
	cdManual, err := f.ptfSvc.CreateCrossDep(ctx, rcOwner, f.wsA, portfolio.CreateCrossDepCmd{
		PredProjectID: pA1.ID, PredTargetType: portfolio.PredTargetTask, PredTargetID: tA1.CreatedID,
		SuccProjectID: pB.ID, SuccTaskID: tB.CreatedID, DepType: portfolio.CrossDepFS,
	})
	if err != nil {
		t.Fatalf("create cdManual: %v", err)
	}
	manualSlot := cdManual.LastSyncedSlot + 20
	if _, err := f.prjSvc.UpdateTask(ctx, rcOwner, project.UpdateTaskCmd{ProjectID: pB.ID, TaskID: tB.CreatedID, ConstraintStartSlot: &manualSlot}); err != nil {
		t.Fatalf("set manual constraint: %v", err)
	}
	releasedManual, err := f.ptfSvc.DeleteCrossDep(ctx, rcOwner, f.wsA, cdManual.ID, true)
	if err != nil || releasedManual {
		t.Fatalf("expected manually modified constraint untouched (released=false), got released=%v err=%v", releasedManual, err)
	}
	bManual, _ := f.prjSvc.GetTask(ctx, rcOwner, pB.ID, tB.CreatedID)
	if bManual.ConstraintStartSlot != manualSlot {
		t.Fatalf("expected manual constraint %d preserved, got %d", manualSlot, bManual.ConstraintStartSlot)
	}

	// 5. Deleting upstream predecessor task (events.TaskDeleted) automatically releases tB's auto-pinned constraint!
	if _, err := f.prjSvc.UpdateTask(ctx, rcOwner, project.UpdateTaskCmd{ProjectID: pB.ID, TaskID: tB.CreatedID, ConstraintStartSlot: &clearSlot}); err != nil {
		t.Fatalf("clear constraint 2: %v", err)
	}
	if _, err := f.ptfSvc.CreateCrossDep(ctx, rcOwner, f.wsA, portfolio.CreateCrossDepCmd{
		PredProjectID: pA2.ID, PredTargetType: portfolio.PredTargetTask, PredTargetID: tA2.CreatedID,
		SuccProjectID: pB.ID, SuccTaskID: tB.CreatedID, DepType: portfolio.CrossDepFS,
	}); err != nil {
		t.Fatalf("create cd for task deletion: %v", err)
	}
	_ = f.bus.Drain(ctx)
	if _, err := f.prjSvc.DeleteTasks(ctx, rcOwner, project.DeleteTasksCmd{ProjectID: pA2.ID, TaskIDs: []string{tA2.CreatedID}}); err != nil {
		t.Fatalf("delete upstream task tA2: %v", err)
	}
	_ = f.bus.Drain(ctx)
	bAfterPredDel, _ := f.prjSvc.GetTask(ctx, rcOwner, pB.ID, tB.CreatedID)
	if bAfterPredDel.ConstraintStartSlot != -1 || bAfterPredDel.StartSlot != initialStart {
		t.Fatalf("expected upstream TaskDeleted to release downstream constraint (-1) and pull back to %d, got constraint=%d start=%d", initialStart, bAfterPredDel.ConstraintStartSlot, bAfterPredDel.StartSlot)
	}
}
