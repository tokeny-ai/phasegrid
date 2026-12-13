package ai

import (
	"context"
	"testing"

	"github.com/tokeny-ai/phasegrid/internal/domain/project"
)

func TestDraftSymmetricStatusTransitionsAndProgressPromotion(t *testing.T) {
	st := newAIStack(t, "")
	ctx := context.Background()

	// Seed a task in todo.
	cr, err := st.prj.CreateTask(ctx, st.rc, project.CreateTaskCmd{
		ProjectID: st.projectID, Title: "草案状态机验证任务",
	})
	if err != nil {
		t.Fatal(err)
	}
	tid := cr.CreatedID

	d, err := st.svc.newDraft(ctx, st.rc, st.aggregate(t))
	if err != nil {
		t.Fatal(err)
	}

	// 1. progressPct == 100 MUST promote op.Status to StatusDone BEFORE assigning op.Status!
	pct100 := 100
	applied, err := d.applyBatch([]ProposalOp{
		{Op: OpSetStatus, TaskID: tid, Status: project.StatusInProgress, ProgressPct: &pct100},
	})
	if err != nil {
		t.Fatalf("progressPct=100 promote failed: %v", err)
	}
	if applied[0].Status != project.StatusDone || d.tasks[tid].Status != project.StatusDone || d.tasks[tid].ProgressPct != 100 {
		t.Fatalf("expected op.Status=done and pct=100, got op=%+v task=%+v", applied[0], d.tasks[tid])
	}

	// 2. done -> in_review with nil progressPct sets 90; done -> in_progress with pct=100 also caps to 90.
	applied, err = d.applyBatch([]ProposalOp{
		{Op: OpSetStatus, TaskID: tid, Status: project.StatusInReview},
	})
	if err != nil {
		t.Fatalf("done -> in_review failed: %v", err)
	}
	if d.tasks[tid].Status != project.StatusInReview || d.tasks[tid].ProgressPct != 90 || applied[0].ProgressPct == nil || *applied[0].ProgressPct != 90 {
		t.Fatalf("expected done -> in_review pct=90, got op=%+v task=%+v", applied[0], d.tasks[tid])
	}

	// 3. Symmetric reverse hops: in_review -> todo -> blocked -> cancelled -> blocked -> in_review -> in_progress -> backlog.
	hops := []string{
		project.StatusTodo,
		project.StatusBlocked,
		project.StatusCancelled,
		project.StatusBlocked,
		project.StatusInReview,
		project.StatusInProgress,
		project.StatusBacklog,
		project.StatusDone,
		project.StatusBacklog,
	}
	for _, h := range hops {
		if _, err := d.applyBatch([]ProposalOp{{Op: OpSetStatus, TaskID: tid, Status: h}}); err != nil {
			t.Fatalf("symmetric hop -> %s failed: %v", h, err)
		}
	}

	// 4. done -> in_progress with explicit progressPct=100 must cap to 90 (not stay done).
	if _, err := d.applyBatch([]ProposalOp{{Op: OpSetStatus, TaskID: tid, Status: project.StatusDone}}); err != nil {
		t.Fatal(err)
	}
	applied, err = d.applyBatch([]ProposalOp{{Op: OpSetStatus, TaskID: tid, Status: project.StatusInProgress, ProgressPct: &pct100}})
	if err != nil {
		t.Fatalf("done -> in_progress with pct=100 failed: %v", err)
	}
	if applied[0].Status != project.StatusInProgress || d.tasks[tid].Status != project.StatusInProgress || d.tasks[tid].ProgressPct != 90 {
		t.Fatalf("expected done -> in_progress cap to 90, got op=%+v task=%+v", applied[0], d.tasks[tid])
	}

	// 5. done -> cancelled must still be rejected.
	if _, err := d.applyBatch([]ProposalOp{{Op: OpSetStatus, TaskID: tid, Status: project.StatusDone}}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.applyBatch([]ProposalOp{{Op: OpSetStatus, TaskID: tid, Status: project.StatusCancelled}}); err == nil {
		t.Fatal("expected done -> cancelled to be rejected")
	}
}

func TestConfirmProposalRecordsRealCompoundUndo(t *testing.T) {
	st := newAIStack(t, "")
	ctx := context.Background()

	// Seed existing tasks before proposal.
	dA, err := st.prj.CreateTask(ctx, st.rc, project.CreateTaskCmd{ProjectID: st.projectID, Title: "原有任务 A", DurationHalfDays: new(4)})
	if err != nil {
		t.Fatal(err)
	}
	dB, err := st.prj.CreateTask(ctx, st.rc, project.CreateTaskCmd{ProjectID: st.projectID, Title: "待删任务 B", DurationHalfDays: new(2)})
	if err != nil {
		t.Fatal(err)
	}
	idA, idB := dA.CreatedID, dB.CreatedID

	var captured *UndoRecord
	st.svc.SetUndoRecorder(func(_, _, _ string, rec UndoRecord) {
		cp := rec
		captured = &cp
	})

	dto := st.propose(t,
		ProposalOp{Op: OpUpdateTask, TaskID: idA, Title: new("AI 改名任务 A"), DurationHalfDays: new(8)},
		ProposalOp{Op: OpSetStatus, TaskID: idA, Status: project.StatusInProgress, ProgressPct: new(40)},
		ProposalOp{Op: OpAddTask, TaskID: "new_p", Title: new("AI 阶段")},
		ProposalOp{Op: OpAddTask, TaskID: "new_c", ParentID: "new_p", Title: new("AI 子任务"), DurationHalfDays: new(6)},
		ProposalOp{Op: OpLinkDep, PredID: idA, SuccID: "new_c", DepType: "FS"},
		ProposalOp{Op: OpDeleteTask, TaskID: idB},
	)
	st.confirm(t, dto)

	if captured == nil || len(captured.SubSteps) != 6 {
		t.Fatalf("expected 6 undo sub-steps captured on ConfirmProposal, got %+v", captured)
	}

	aggBeforeUndo := st.aggregate(t)
	if taskIDByTitle(aggBeforeUndo, "AI 阶段") == "" || taskIDByTitle(aggBeforeUndo, "AI 子任务") == "" || taskIDByTitle(aggBeforeUndo, "待删任务 B") != "" {
		t.Fatalf("proposal not applied as expected: %+v", aggBeforeUndo.Tasks)
	}

	if len(captured.SubSteps) != 6 ||
		captured.SubSteps[0].Kind != "task.update" ||
		captured.SubSteps[1].Kind != "status" ||
		captured.SubSteps[2].Kind != "task.delete" ||
		captured.SubSteps[3].Kind != "task.delete" ||
		captured.SubSteps[4].Kind != "dep_unlink" ||
		captured.SubSteps[5].Kind != "task.create" ||
		captured.SubSteps[5].DeletedTask == nil ||
		captured.SubSteps[5].DeletedTask.Title != "待删任务 B" {
		t.Fatalf("unexpected captured sub-steps: %+v", captured.SubSteps)
	}
}
