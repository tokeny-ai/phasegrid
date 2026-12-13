package taskextras_test

import (
	"testing"

	"github.com/tokeny-ai/phasegrid/internal/domain/cpm"
	"github.com/tokeny-ai/phasegrid/internal/domain/project"
	"github.com/tokeny-ai/phasegrid/internal/service/taskextras"
)

func TestD09TaskExtrasDriveProgressRollbackAndRecurrenceGuards(t *testing.T) {
	env := setupEnv(t)

	// Anchor project in the past relative to env.nowMs (2026-03-02) to test calendar_ahead clamping!
	prj, err := env.prjSvc.CreateProject(env.ctx, env.ownerRC, project.CreateProjectCmd{
		WorkspaceID: env.wsID, Code: "D09-TE", Name: "任务增强状态机测试", AnchorStartDate: "2026-01-05", AnchorStartHalf: "AM", StartImmediately: true,
	})
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
	dTask, err := env.prjSvc.CreateTask(env.ctx, env.memberRC, project.CreateTaskCmd{
		ProjectID: prj.ID, Title: "带检查清单的交付任务",
	})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}

	// 1. P0-6: drive_progress sync completes task at 100% and cleanly rolls back done -> in_progress when unchecked or item added!
	if _, err := env.svc.SetChecklistDriveProgress(env.ctx, env.memberRC, prj.ID, dTask.CreatedID, true); err != nil {
		t.Fatalf("enable driveProgress: %v", err)
	}
	c1, err := env.svc.CreateChecklistItem(env.ctx, env.memberRC, taskextras.CreateChecklistItemCmd{
		ProjectID: prj.ID, TaskID: dTask.CreatedID, Title: "项一",
	})
	if err != nil {
		t.Fatalf("create item 1: %v", err)
	}
	c2, err := env.svc.CreateChecklistItem(env.ctx, env.memberRC, taskextras.CreateChecklistItemCmd{
		ProjectID: prj.ID, TaskID: dTask.CreatedID, Title: "项二",
	})
	if err != nil {
		t.Fatalf("create item 2: %v", err)
	}
	doneTrue := true
	doneFalse := false
	res1, err := env.svc.UpdateChecklistItem(env.ctx, env.memberRC, taskextras.UpdateChecklistItemCmd{
		ProjectID: prj.ID, TaskID: dTask.CreatedID, ItemID: c1.Item.ID, Done: &doneTrue,
	})
	if err != nil || res1.ProgressPct != 50 || res1.TaskProgressPct == nil || *res1.TaskProgressPct != 50 {
		t.Fatalf("expected 50%% synced progress, got %+v err=%v", res1, err)
	}
	res2, err := env.svc.UpdateChecklistItem(env.ctx, env.memberRC, taskextras.UpdateChecklistItemCmd{
		ProjectID: prj.ID, TaskID: dTask.CreatedID, ItemID: c2.Item.ID, Done: &doneTrue,
	})
	if err != nil || res2.ProgressPct != 100 || res2.TaskStatus != project.StatusDone || res2.TaskProgressPct == nil || *res2.TaskProgressPct != 100 {
		t.Fatalf("expected task auto-done at 100%%, got %+v err=%v", res2, err)
	}
	// Uncheck item 2 -> task MUST roll back from done -> in_progress with TaskProgressPct=50!
	res3, err := env.svc.UpdateChecklistItem(env.ctx, env.memberRC, taskextras.UpdateChecklistItemCmd{
		ProjectID: prj.ID, TaskID: dTask.CreatedID, ItemID: c2.Item.ID, Done: &doneFalse,
	})
	if err != nil {
		t.Fatalf("uncheck item 2: %v", err)
	}
	if res3.TaskStatus != project.StatusInProgress || res3.TaskProgressPct == nil || *res3.TaskProgressPct != 50 {
		t.Fatalf("expected task rolled back done -> in_progress (50%%), got status=%q pct=%v", res3.TaskStatus, res3.TaskProgressPct)
	}
	liveTask, err := env.prjSvc.GetTask(env.ctx, env.memberRC, prj.ID, dTask.CreatedID)
	if err != nil || liveTask.Status != project.StatusInProgress || liveTask.ProgressPct != 50 {
		t.Fatalf("expected persisted task in_progress 50%%, got %+v err=%v", liveTask, err)
	}
	// Complete again -> add new unchecked item 3 -> rolls back done -> in_progress (67%)!
	if _, err := env.svc.UpdateChecklistItem(env.ctx, env.memberRC, taskextras.UpdateChecklistItemCmd{
		ProjectID: prj.ID, TaskID: dTask.CreatedID, ItemID: c2.Item.ID, Done: &doneTrue,
	}); err != nil {
		t.Fatalf("re-check item 2: %v", err)
	}
	res4, err := env.svc.CreateChecklistItem(env.ctx, env.memberRC, taskextras.CreateChecklistItemCmd{
		ProjectID: prj.ID, TaskID: dTask.CreatedID, Title: "新增项三",
	})
	if err != nil || res4.TaskStatus != project.StatusInProgress || res4.TaskProgressPct == nil || *res4.TaskProgressPct != 67 {
		t.Fatalf("expected adding item on done task to roll back to in_progress 67%%, got %+v err=%v", res4, err)
	}

	// 2. P1-8: calendar_ahead clamps nextRunSlot >= todaySlot on create AND re-enable!
	dOld, err := env.prjSvc.CreateTask(env.ctx, env.memberRC, project.CreateTaskCmd{
		ProjectID: prj.ID, Title: "过去日期任务的提前日历重复",
	})
	if err != nil {
		t.Fatalf("create past task: %v", err)
	}
	todaySlot, err := cpm.ISODateToSlot("2026-03-02", "AM")
	if err != nil {
		t.Fatalf("todaySlot: %v", err)
	}
	recCal, err := env.svc.UpsertRecurrence(env.ctx, env.memberRC, taskextras.UpsertRecurrenceCmd{
		ProjectID:   prj.ID,
		TaskID:      dOld.CreatedID,
		RuleType:    taskextras.RuleWeekly,
		IntervalVal: 1,
		TriggerMode: taskextras.TriggerCalendarAhead,
	})
	if err != nil {
		t.Fatalf("create calendar_ahead recurrence: %v", err)
	}
	if recCal.NextRunSlot < todaySlot {
		t.Fatalf("expected calendar_ahead create nextRunSlot >= todaySlot (%d), got %d", todaySlot, recCal.NextRunSlot)
	}
	// Disable with a backdated nextRunSlot, then re-enable without explicit NextRunSlot -> must clamp >= todaySlot!
	disabled := false
	pastSlot, _ := cpm.ISODateToSlot("2026-01-12", "AM")
	if _, err := env.svc.UpsertRecurrence(env.ctx, env.memberRC, taskextras.UpsertRecurrenceCmd{
		ProjectID:   prj.ID,
		TaskID:      dOld.CreatedID,
		RuleType:    taskextras.RuleWeekly,
		IntervalVal: 1,
		TriggerMode: taskextras.TriggerCalendarAhead,
		NextRunSlot: &pastSlot,
		Enabled:     &disabled,
	}); err != nil {
		t.Fatalf("disable recurrence: %v", err)
	}
	enabled := true
	reEnabled, err := env.svc.UpsertRecurrence(env.ctx, env.memberRC, taskextras.UpsertRecurrenceCmd{
		ProjectID:   prj.ID,
		TaskID:      dOld.CreatedID,
		RuleType:    taskextras.RuleWeekly,
		IntervalVal: 1,
		TriggerMode: taskextras.TriggerCalendarAhead,
		Enabled:     &enabled,
	})
	if err != nil {
		t.Fatalf("re-enable recurrence: %v", err)
	}
	if reEnabled.NextRunSlot < todaySlot {
		t.Fatalf("expected re-enabled calendar_ahead nextRunSlot >= todaySlot (%d), got %d", todaySlot, reEnabled.NextRunSlot)
	}

	// 3. P1-8: Deleting last_generated_task_id resets last_generated_task_id = '' so on_complete chain recovers!
	dSrc, err := env.prjSvc.CreateTask(env.ctx, env.memberRC, project.CreateTaskCmd{
		ProjectID: prj.ID, Title: "完成后生成下期",
	})
	if err != nil {
		t.Fatalf("create on_complete source task: %v", err)
	}
	if _, err := env.svc.UpsertRecurrence(env.ctx, env.memberRC, taskextras.UpsertRecurrenceCmd{
		ProjectID:   prj.ID,
		TaskID:      dSrc.CreatedID,
		RuleType:    taskextras.RuleDaily,
		IntervalVal: 1,
		TriggerMode: taskextras.TriggerOnComplete,
	}); err != nil {
		t.Fatalf("upsert on_complete: %v", err)
	}
	// Complete dSrc -> triggers generation of task #2.
	if _, err := env.prjSvc.TransitionTaskStatus(env.ctx, env.memberRC, project.TransitionTaskCmd{
		ProjectID: prj.ID, TaskID: dSrc.CreatedID, TargetStatus: project.StatusDone,
	}); err != nil {
		t.Fatalf("complete source task: %v", err)
	}
	_ = env.sink.take(t, env.bus)
	recAfterGen, err := env.svc.GetRecurrence(env.ctx, env.memberRC, prj.ID, dSrc.CreatedID)
	if err != nil || recAfterGen == nil || recAfterGen.LastGeneratedTaskID == "" {
		t.Fatalf("expected lastGeneratedTaskId set after completion, got %+v err=%v", recAfterGen, err)
	}
	genID := recAfterGen.LastGeneratedTaskID
	// Delete the generated task -> TaskDeleted event must clear last_generated_task_id!
	if _, err := env.prjSvc.DeleteTasks(env.ctx, env.memberRC, project.DeleteTasksCmd{
		ProjectID: prj.ID, TaskIDs: []string{genID},
	}); err != nil {
		t.Fatalf("delete generated task: %v", err)
	}
	_ = env.sink.take(t, env.bus)
	recAfterDel, err := env.svc.GetRecurrence(env.ctx, env.memberRC, prj.ID, dSrc.CreatedID)
	if err != nil || recAfterDel == nil || recAfterDel.LastGeneratedTaskID != "" {
		t.Fatalf("expected lastGeneratedTaskId cleared after TaskDeleted, got %+v err=%v", recAfterDel, err)
	}
}
