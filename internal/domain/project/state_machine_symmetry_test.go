package project

import (
	"context"
	"testing"
	"time"

	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/events"
	"github.com/tokeny-ai/phasegrid/internal/platform/ext"
)

type spyAuditLogger struct {
	entries []ext.AuditEntry
}

func (l *spyAuditLogger) AppendInTx(_ context.Context, _ db.Tx, entry ext.AuditEntry) (*ext.AuditRecord, error) {
	l.entries = append(l.entries, entry)
	return &ext.AuditRecord{SeqNo: int64(len(l.entries))}, nil
}

func TestSymmetricTask7StateMachineAndSideEffects(t *testing.T) {
	env := setupProjectTestEnv(t)
	nowMs := time.Date(2026, 9, 28, 2, 0, 0, 0, time.UTC).UnixMilli() // 10:00 CST (AM)
	todaySlot := evalSlotAtMs(nowMs)
	svc := NewService(ServiceDeps{
		DB:      env.bundle,
		NowFunc: func() int64 { return nowMs },
	})

	prj, err := svc.CreateProject(env.ctx, env.ownerRC, CreateProjectCmd{
		WorkspaceID:      env.wsID,
		Code:             "SYM-TASK",
		Name:             "对称七态任务测试",
		AnchorStartDate:  "2026-09-28",
		AnchorStartHalf:  "AM",
		StartImmediately: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Verify exact symmetric matrix for every (from, to) pair.
	expectedAllowed := map[string]map[string]bool{
		StatusBacklog:    {StatusTodo: true, StatusInProgress: true, StatusDone: true, StatusCancelled: true},
		StatusTodo:       {StatusBacklog: true, StatusInProgress: true, StatusBlocked: true, StatusDone: true, StatusCancelled: true},
		StatusInProgress: {StatusBacklog: true, StatusTodo: true, StatusInReview: true, StatusBlocked: true, StatusDone: true, StatusCancelled: true},
		StatusInReview:   {StatusTodo: true, StatusInProgress: true, StatusBlocked: true, StatusDone: true, StatusCancelled: true},
		StatusBlocked:    {StatusTodo: true, StatusInProgress: true, StatusInReview: true, StatusCancelled: true},
		StatusDone:       {StatusBacklog: true, StatusTodo: true, StatusInProgress: true, StatusInReview: true},
		StatusCancelled:  {StatusBacklog: true, StatusTodo: true, StatusInProgress: true, StatusInReview: true, StatusBlocked: true},
	}

	for _, from := range SnapshotStatusEnum {
		for _, to := range SnapshotStatusEnum {
			if from == to {
				continue
			}
			task := &Task{Status: from, ProgressPct: 50}
			if from == StatusDone {
				task.ProgressPct = 100
				ts := nowMs
				task.CompletedAtMs = &ts
				s := todaySlot
				e := todaySlot
				task.ActualStartSlot = &s
				task.ActualEndSlot = &e
			}
			if from == StatusBlocked {
				task.BlockedReason = "依赖接口未交付"
			}
			err := applyLeafTaskStatusTransition(task, to, nil, "阻塞原因测试", nowMs)
			wantOK := expectedAllowed[from][to]
			if wantOK && err != nil {
				t.Errorf("transition %s -> %s expected ALLOWED, got error: %v", from, to, err)
			}
			if !wantOK && err == nil {
				t.Errorf("transition %s -> %s expected REJECTED, got nil", from, to)
			}
			if wantOK {
				// Leaving blocked (including blocked -> cancelled) MUST clear blocked_reason.
				if from == StatusBlocked && task.BlockedReason != "" {
					t.Errorf("transition %s -> %s failed to clear blocked_reason: %q", from, to, task.BlockedReason)
				}
				// Moving to todo/backlog with nil ProgressPct sets progress_pct = 0.
				if (to == StatusTodo || to == StatusBacklog) && task.ProgressPct != 0 {
					t.Errorf("transition %s -> %s expected progressPct=0, got %d", from, to, task.ProgressPct)
				}
				// Rolling back done -> in_progress / in_review with nil ProgressPct sets 90 and clears completed_at_ms & actual_end_slot.
				if from == StatusDone && (to == StatusInProgress || to == StatusInReview) {
					if task.ProgressPct != 90 || task.CompletedAtMs != nil || task.ActualEndSlot != nil {
						t.Errorf("transition %s -> %s violated rollback invariants: pct=%d comp=%v end=%v",
							from, to, task.ProgressPct, task.CompletedAtMs, task.ActualEndSlot)
					}
				}
			}
		}
	}

	// End-to-end DB check: synchronous actual_start_slot & actual_end_slot lifecycle and rollback.
	d, err := svc.CreateTask(env.ctx, env.memberRC, CreateTaskCmd{ProjectID: prj.ID, Title: "实际日期同步任务"})
	if err != nil {
		t.Fatal(err)
	}
	tid := d.CreatedID

	// todo -> in_progress sets actual_start_slot = todaySlot, actual_end_slot = nil.
	if _, err := svc.TransitionTaskStatus(env.ctx, env.memberRC, TransitionTaskCmd{
		ProjectID: prj.ID, TaskID: tid, TargetStatus: StatusInProgress,
	}); err != nil {
		t.Fatal(err)
	}
	tk, _ := svc.GetTask(env.ctx, env.memberRC, prj.ID, tid)
	if tk.ActualStartSlot == nil || *tk.ActualStartSlot != todaySlot || tk.ActualEndSlot != nil {
		t.Fatalf("expected actualStart=%d actualEnd=nil after in_progress, got start=%v end=%v", todaySlot, tk.ActualStartSlot, tk.ActualEndSlot)
	}

	// in_progress -> todo on the SAME day clears actual_start_slot back to nil!
	if _, err := svc.TransitionTaskStatus(env.ctx, env.memberRC, TransitionTaskCmd{
		ProjectID: prj.ID, TaskID: tid, TargetStatus: StatusTodo,
	}); err != nil {
		t.Fatal(err)
	}
	tk, _ = svc.GetTask(env.ctx, env.memberRC, prj.ID, tid)
	if tk.ActualStartSlot != nil || tk.ActualEndSlot != nil || tk.ProgressPct != 0 {
		t.Fatalf("expected same-day rollback in_progress->todo to clear actualStart & actualEnd & pct, got %+v", tk)
	}

	// todo -> done fills BOTH actual_start_slot & actual_end_slot = todaySlot.
	if _, err := svc.TransitionTaskStatus(env.ctx, env.memberRC, TransitionTaskCmd{
		ProjectID: prj.ID, TaskID: tid, TargetStatus: StatusDone,
	}); err != nil {
		t.Fatal(err)
	}
	tk, _ = svc.GetTask(env.ctx, env.memberRC, prj.ID, tid)
	if tk.ActualStartSlot == nil || *tk.ActualStartSlot != todaySlot || tk.ActualEndSlot == nil || *tk.ActualEndSlot != todaySlot || tk.CompletedAtMs == nil {
		t.Fatalf("expected todo->done to fill start=%d end=%d completedAt, got %+v", todaySlot, todaySlot, tk)
	}

	// done -> in_review clears actual_end_slot & completed_at_ms and caps pct=90 (unless explicit < 100 passed).
	if _, err := svc.TransitionTaskStatus(env.ctx, env.memberRC, TransitionTaskCmd{
		ProjectID: prj.ID, TaskID: tid, TargetStatus: StatusInReview,
	}); err != nil {
		t.Fatal(err)
	}
	tk, _ = svc.GetTask(env.ctx, env.memberRC, prj.ID, tid)
	if tk.Status != StatusInReview || tk.ProgressPct != 90 || tk.CompletedAtMs != nil || tk.ActualEndSlot != nil || tk.ActualStartSlot == nil {
		t.Fatalf("expected done->in_review rollback invariants, got %+v", tk)
	}

	// Re-complete, then lower progressPct 100 -> 50 via UpdateTask: MUST revert status to in_progress & clear completed_at_ms & actual_end_slot!
	if _, err := svc.TransitionTaskStatus(env.ctx, env.memberRC, TransitionTaskCmd{
		ProjectID: prj.ID, TaskID: tid, TargetStatus: StatusDone,
	}); err != nil {
		t.Fatal(err)
	}
	pct50 := 50
	if _, err := svc.UpdateTask(env.ctx, env.memberRC, UpdateTaskCmd{
		ProjectID: prj.ID, TaskID: tid, ProgressPct: &pct50,
	}); err != nil {
		t.Fatalf("UpdateTask progressPct=50 on done task: %v", err)
	}
	tk, _ = svc.GetTask(env.ctx, env.memberRC, prj.ID, tid)
	if tk.Status != StatusInProgress || tk.ProgressPct != 50 || tk.CompletedAtMs != nil || tk.ActualEndSlot != nil {
		t.Fatalf("UpdateTask(progressPct=50) on done task must revert to in_progress & clear completedAt/actualEnd, got %+v", tk)
	}

	// Explicit ActualStartSlotOverride & ActualEndSlotOverride tri-state restore.
	var clearStart *int
	var clearEnd *int
	pct75 := 75
	if _, err := svc.TransitionTaskStatus(env.ctx, env.memberRC, TransitionTaskCmd{
		ProjectID:               prj.ID,
		TaskID:                  tid,
		TargetStatus:            StatusInReview,
		ProgressPct:             &pct75,
		ActualStartSlotOverride: &clearStart,
		ActualEndSlotOverride:   &clearEnd,
	}); err != nil {
		t.Fatal(err)
	}
	tk, _ = svc.GetTask(env.ctx, env.memberRC, prj.ID, tid)
	if tk.Status != StatusInReview || tk.ProgressPct != 75 || tk.ActualStartSlot != nil || tk.ActualEndSlot != nil {
		t.Fatalf("expected tri-state override restore to clear actual slots, got %+v", tk)
	}
}

func TestProject5StateSymmetryAndMilestoneReopenAudit(t *testing.T) {
	env := setupProjectTestEnv(t)
	audit := &spyAuditLogger{}
	bus := events.NewBus()
	sink := &eventSink{}
	bus.Subscribe(sink.handle)

	svc := NewService(ServiceDeps{
		DB:          env.bundle,
		AuditLogger: audit,
		Events:      bus,
		NowFunc:     env.svc.nowFunc,
	})

	prj, err := svc.CreateProject(env.ctx, env.ownerRC, CreateProjectCmd{
		WorkspaceID:     env.wsID,
		Code:            "SYM-PRJ",
		Name:            "五态项目对称性测试",
		AnchorStartDate: "2026-09-28",
		AnchorStartHalf: "AM",
	})
	if err != nil {
		t.Fatal(err)
	}
	// Starts in planning.
	if prj.Status != ProjectPlanning {
		t.Fatalf("expected planning, got %s", prj.Status)
	}

	// planning -> completed is disallowed.
	if _, err := svc.TransitionProjectStatus(env.ctx, env.ownerRC, TransitionProjectCmd{
		ProjectID: prj.ID, TargetStatus: ProjectCompleted, ForceCompleteUnfinished: true,
	}); !errs.IsCode(err, CodeInvalidStatusTransition) {
		t.Fatalf("expected planning->completed rejected, got %v", err)
	}

	// planning -> on_hold -> planning -> active -> planning -> archived -> planning -> archived -> on_hold -> active -> completed -> archived -> active.
	path := []string{
		ProjectOnHold, ProjectPlanning, ProjectActive, ProjectPlanning,
		ProjectArchived, ProjectPlanning, ProjectArchived, ProjectOnHold,
		ProjectActive, ProjectCompleted, ProjectArchived, ProjectActive,
	}
	for _, next := range path {
		p, err := svc.TransitionProjectStatus(env.ctx, env.ownerRC, TransitionProjectCmd{
			ProjectID: prj.ID, TargetStatus: next, ForceCompleteUnfinished: true,
		})
		if err != nil {
			t.Fatalf("transition -> %s failed: %v", next, err)
		}
		if p.Status != next {
			t.Fatalf("expected status %s, got %s", next, p.Status)
		}
		if next == ProjectPlanning || next == ProjectOnHold || next == ProjectActive {
			if p.ArchivedAtMs != nil || p.CompletedAtMs != nil {
				t.Fatalf("reopening to %s must clear archived_at_ms & completed_at_ms, got arch=%v comp=%v", next, p.ArchivedAtMs, p.CompletedAtMs)
			}
		}
	}

	// Milestone signoff vs reopen audit & events.
	mls, err := svc.CreateMilestone(env.ctx, env.ownerRC, CreateMilestoneCmd{
		ProjectID:  prj.ID,
		Name:       "M1 核心验收",
		TargetSlot: prj.AnchorStartSlot + 20,
	})
	if err != nil {
		t.Fatal(err)
	}
	sink.take(t, bus)
	audit.entries = nil

	achieved := MilestoneAchieved
	if _, err := svc.UpdateMilestone(env.ctx, env.ownerRC, UpdateMilestoneCmd{
		ProjectID: prj.ID, MilestoneID: mls.ID, Status: &achieved,
	}); err != nil {
		t.Fatal(err)
	}
	evs := sink.take(t, bus)
	if len(ofType(evs, events.MilestoneSignedOff)) != 1 {
		t.Fatalf("expected MilestoneSignedOff on achieve, got %+v", evs)
	}
	if len(audit.entries) != 1 || audit.entries[0].Action != "milestone.signoff" {
		t.Fatalf("expected audit action milestone.signoff, got %+v", audit.entries)
	}

	audit.entries = nil
	upcoming := MilestoneUpcoming
	if _, err := svc.UpdateMilestone(env.ctx, env.ownerRC, UpdateMilestoneCmd{
		ProjectID: prj.ID, MilestoneID: mls.ID, Status: &upcoming,
	}); err != nil {
		t.Fatal(err)
	}
	evs = sink.take(t, bus)
	if len(ofType(evs, events.MilestoneSignedOff)) != 0 || len(ofType(evs, events.MilestoneUpdated)) != 1 {
		t.Fatalf("expected MilestoneUpdated (NOT MilestoneSignedOff) on reopen, got %+v", evs)
	}
	if len(audit.entries) != 1 || audit.entries[0].Action != "milestone.reopen" {
		t.Fatalf("expected audit action milestone.reopen, got %+v", audit.entries)
	}
}
