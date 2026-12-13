package project

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/events"
)

type eventSink struct {
	mu  sync.Mutex
	evs []events.Event
}

func (s *eventSink) handle(_ context.Context, ev events.Event) {
	s.mu.Lock()
	s.evs = append(s.evs, ev)
	s.mu.Unlock()
}

func (s *eventSink) take(t *testing.T, bus *events.Bus) []events.Event {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := bus.Drain(ctx); err != nil {
		t.Fatalf("drain: %v", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.evs
	s.evs = nil
	return out
}

func ofType(evs []events.Event, typ string) []events.Event {
	var out []events.Event
	for _, ev := range evs {
		if ev.Type == typ {
			out = append(out, ev)
		}
	}
	return out
}

func newEventedService(env *testEnv) (*DomainService, *events.Bus, *eventSink) {
	bus := events.NewBus()
	sink := &eventSink{}
	bus.Subscribe(sink.handle)
	svc := NewService(ServiceDeps{DB: env.bundle, Events: bus, NowFunc: env.svc.nowFunc})
	return svc, bus, sink
}

func TestTaskSharedFieldsCollaboratorsWatchersAndSnapshot(t *testing.T) {
	env := setupProjectTestEnv(t)
	svc := env.svc
	prj, err := svc.CreateProject(env.ctx, env.ownerRC, CreateProjectCmd{
		WorkspaceID: env.wsID, Code: "FND-1", Name: "地基字段项目", AnchorStartDate: "2026-03-02", AnchorStartHalf: "AM", StartImmediately: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	anchor := prj.AnchorStartSlot

	// Invalid inputs are rejected.
	if _, err := svc.CreateTask(env.ctx, env.memberRC, CreateTaskCmd{ProjectID: prj.ID, Title: "x", ItemType: "epic"}); !errs.IsCode(err, CodeInvalidInput) {
		t.Fatalf("expected invalid item type, got %v", err)
	}
	if _, err := svc.CreateTask(env.ctx, env.memberRC, CreateTaskCmd{ProjectID: prj.ID, Title: "x", ActualStartSlot: new(anchor + 4), ActualEndSlot: new(anchor + 2)}); !errs.IsCode(err, CodeInvalidInput) {
		t.Fatalf("expected actual end < start rejection, got %v", err)
	}

	delta, err := svc.CreateTask(env.ctx, env.memberRC, CreateTaskCmd{
		ProjectID: prj.ID, Title: "登录缺陷修复", ItemType: ItemTypeBug, AssigneeID: new(env.user1ID),
		ActualStartSlot: new(anchor + 1), PlannedHoursOverrideTenths: new(125),
	})
	if err != nil {
		t.Fatal(err)
	}
	taskID := delta.CreatedID
	got, err := svc.GetTask(env.ctx, env.memberRC, prj.ID, taskID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ItemType != ItemTypeBug || got.ActualStartSlot == nil || *got.ActualStartSlot != anchor+1 || got.ActualEndSlot != nil ||
		got.PlannedHoursOverrideTenths == nil || *got.PlannedHoursOverrideTenths != 125 {
		t.Fatalf("v10 fields not persisted: %+v", got)
	}

	// Patch semantics: set end, then clear the planned-hours override explicitly.
	if _, err := svc.UpdateTask(env.ctx, env.memberRC, UpdateTaskCmd{ProjectID: prj.ID, TaskID: taskID, ActualEndSlot: new(new(anchor + 6))}); err != nil {
		t.Fatal(err)
	}
	var clear *int
	if _, err := svc.UpdateTask(env.ctx, env.memberRC, UpdateTaskCmd{ProjectID: prj.ID, TaskID: taskID, PlannedHoursOverrideTenths: &clear, ItemType: new(ItemTypeRequirement)}); err != nil {
		t.Fatal(err)
	}
	got, _ = svc.GetTask(env.ctx, env.memberRC, prj.ID, taskID)
	if got.ActualEndSlot == nil || *got.ActualEndSlot != anchor+6 || got.PlannedHoursOverrideTenths != nil || got.ItemType != ItemTypeRequirement || *got.ActualStartSlot != anchor+1 {
		t.Fatalf("patch semantics broken: %+v", got)
	}

	// Collaborators: validation.
	if _, err := svc.SetTaskCollaborator(env.ctx, env.memberRC, prj.ID, taskID, env.user2ID, 0); !errs.IsCode(err, CodeInvalidInput) {
		t.Fatalf("expected allocation range error, got %v", err)
	}
	if _, err := svc.SetTaskCollaborator(env.ctx, env.memberRC, prj.ID, taskID, env.user1ID, 50); !errs.IsCode(err, CodeInvalidInput) {
		t.Fatalf("expected assignee-as-collaborator rejection, got %v", err)
	}
	if _, err := svc.SetTaskCollaborator(env.ctx, env.memberRC, prj.ID, taskID, env.otherRC.ActorID, 50); !errs.IsCode(err, CodeInvalidInput) {
		t.Fatalf("expected non-member rejection, got %v", err)
	}
	if _, err := svc.SetTaskCollaborator(env.ctx, env.viewerRC, prj.ID, taskID, env.user2ID, 50); err == nil {
		t.Fatal("viewer must not edit collaborators")
	}

	before, _ := svc.GetProject(env.ctx, env.ownerRC, prj.ID)
	res, err := svc.SetTaskCollaborator(env.ctx, env.memberRC, prj.ID, taskID, env.user2ID, 40)
	if err != nil {
		t.Fatal(err)
	}
	if res.NewRev != before.Rev+1 || len(res.Collaborators) != 1 || res.Collaborators[0] != (TaskCollaborator{UserID: env.user2ID, AllocationPct: 40}) {
		t.Fatalf("unexpected collaborator result %+v (rev before %d)", res, before.Rev)
	}
	if res, err = svc.SetTaskCollaborator(env.ctx, env.memberRC, prj.ID, taskID, env.user2ID, 60); err != nil || res.Collaborators[0].AllocationPct != 60 {
		t.Fatalf("allocation update failed: %+v %v", res, err)
	}
	got, _ = svc.GetTask(env.ctx, env.memberRC, prj.ID, taskID)
	if len(got.Collaborators) != 1 || got.Collaborators[0].AllocationPct != 60 {
		t.Fatalf("GetTask must include collaborators: %+v", got.Collaborators)
	}

	// Snapshot carries the v10 columns for this task only; the collaborator is interned in the user dict.
	snap, _, err := svc.GetCompactSnapshot(env.ctx, env.viewerRC, prj.ID, SnapshotOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Tasks.Cols) != len(SnapshotTaskColumns) || !slices.Equal(snap.Dicts.ItemTypeEnum, SnapshotItemTypeEnum) {
		t.Fatalf("snapshot header mismatch: cols=%v enum=%v", snap.Tasks.Cols, snap.Dicts.ItemTypeEnum)
	}
	row := snap.Tasks.Rows[0]
	if len(row) != len(SnapshotTaskColumns) {
		t.Fatalf("expected full-width row, got %d cells: %v", len(row), row)
	}
	if row[24] != ItemTypeToCode(ItemTypeRequirement) || row[25] != 1 || row[26] != 6 || row[27] != nil {
		t.Fatalf("unexpected v10 cells %v", row[24:])
	}
	pairs := row[28].([][2]int)
	if len(pairs) != 1 || snap.Dicts.Users[pairs[0][0]].ID != env.user2ID || pairs[0][1] != 60 {
		t.Fatalf("collab cell mismatch: %v users=%v", pairs, snap.Dicts.Users)
	}

	// Default tasks keep the legacy 24-column width.
	d2, err := svc.CreateTask(env.ctx, env.memberRC, CreateTaskCmd{ProjectID: prj.ID, Title: "默认任务"})
	if err != nil {
		t.Fatal(err)
	}
	snap, _, _ = svc.GetCompactSnapshot(env.ctx, env.viewerRC, prj.ID, SnapshotOpts{})
	for _, r := range snap.Tasks.Rows {
		if r[0] == d2.CreatedID && len(r) != snapshotTaskFixedCols {
			t.Fatalf("default task row must be trimmed to %d cells, got %d", snapshotTaskFixedCols, len(r))
		}
	}

	// Promoting the collaborator to assignee drops them from collaborators.
	if _, err := svc.UpdateTask(env.ctx, env.memberRC, UpdateTaskCmd{ProjectID: prj.ID, TaskID: taskID, AssigneeID: new(new(env.user2ID))}); err != nil {
		t.Fatal(err)
	}
	got, _ = svc.GetTask(env.ctx, env.memberRC, prj.ID, taskID)
	if len(got.Collaborators) != 0 {
		t.Fatalf("promoted collaborator must be removed, got %+v", got.Collaborators)
	}

	// Watchers: viewers may watch themselves but not others; watching never bumps the rev.
	revBefore, _ := svc.GetProject(env.ctx, env.ownerRC, prj.ID)
	if _, err := svc.AddTaskWatcher(env.ctx, env.viewerRC, prj.ID, taskID, env.user1ID); err == nil {
		t.Fatal("viewer must not add other watchers")
	}
	ws, err := svc.AddTaskWatcher(env.ctx, env.viewerRC, prj.ID, taskID, env.viewerRC.ActorID)
	if err != nil || !slices.Equal(ws, []string{env.viewerRC.ActorID}) {
		t.Fatalf("self watch failed: %v %v", ws, err)
	}
	if _, err := svc.AddTaskWatcher(env.ctx, env.memberRC, prj.ID, taskID, env.user1ID); err != nil {
		t.Fatal(err)
	}
	ws, _ = svc.ListTaskWatchers(env.ctx, env.viewerRC, prj.ID, taskID)
	want := []string{env.viewerRC.ActorID, env.user1ID}
	slices.Sort(want)
	if slices.Sort(ws); !slices.Equal(ws, want) {
		t.Fatalf("unexpected watchers %v", ws)
	}
	if ws, _ = svc.RemoveTaskWatcher(env.ctx, env.viewerRC, prj.ID, taskID, env.viewerRC.ActorID); !slices.Equal(ws, []string{env.user1ID}) {
		t.Fatalf("unexpected watchers after removal %v", ws)
	}
	revAfter, _ := svc.GetProject(env.ctx, env.ownerRC, prj.ID)
	if revAfter.Rev != revBefore.Rev {
		t.Fatalf("watchers must not bump rev: %d -> %d", revBefore.Rev, revAfter.Rev)
	}

	// Portal projection never exposes collaborator identities.
	if _, err := svc.SetTaskCollaborator(env.ctx, env.memberRC, prj.ID, d2.CreatedID, env.user1ID, 30); err != nil {
		t.Fatal(err)
	}
	portal, err := svc.QueryPortalSanitizedProjection(env.ctx, env.tenantID, prj.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(portal)
	if strings.Contains(string(raw), env.user1ID) || strings.Contains(string(raw), "owner@acme.cn") {
		t.Fatal("portal projection leaked collaborator identity")
	}

	// Deleting the task cascades its member rows.
	if _, err := svc.DeleteTasks(env.ctx, env.memberRC, DeleteTasksCmd{ProjectID: prj.ID, TaskIDs: []string{d2.CreatedID}}); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := env.bundle.QueryRowContext(env.ctx, `SELECT COUNT(1) FROM phg_task_members WHERE task_id = ?`, d2.CreatedID).Scan(&left); err != nil || left != 0 {
		t.Fatalf("task members must cascade on delete, left=%d err=%v", left, err)
	}
}

func TestDomainEventsPublishedAfterCommitOnly(t *testing.T) {
	env := setupProjectTestEnv(t)
	svc, bus, sink := newEventedService(env)

	prj, err := svc.CreateProject(env.ctx, env.ownerRC, CreateProjectCmd{
		WorkspaceID: env.wsID, Code: "EVT-1", Name: "事件项目", AnchorStartDate: "2026-03-02", AnchorStartHalf: "AM", StartImmediately: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if evs := ofType(sink.take(t, bus), events.ProjectCreated); len(evs) != 1 || evs[0].WorkspaceID != env.wsID || evs[0].ActorID != env.ownerRC.ActorID {
		t.Fatalf("expected one project.created, got %+v", evs)
	}

	d1, err := svc.CreateTask(env.ctx, env.memberRC, CreateTaskCmd{ProjectID: prj.ID, Title: "前置任务"})
	if err != nil {
		t.Fatal(err)
	}
	d2, err := svc.CreateTask(env.ctx, env.memberRC, CreateTaskCmd{ProjectID: prj.ID, Title: "后置任务"})
	if err != nil {
		t.Fatal(err)
	}
	if evs := ofType(sink.take(t, bus), events.TaskCreated); len(evs) != 2 {
		t.Fatalf("expected two task.created, got %d", len(evs))
	}

	// Linking moves the successor: the dependency event lists the CPM shift.
	if _, err := svc.LinkDependency(env.ctx, env.memberRC, LinkDependencyCmd{ProjectID: prj.ID, PredTaskID: d1.CreatedID, SuccTaskID: d2.CreatedID}); err != nil {
		t.Fatal(err)
	}
	linked := ofType(sink.take(t, bus), events.DependencyLinked)
	if len(linked) != 1 {
		t.Fatalf("expected dependency.linked, got %v", linked)
	}
	dp := linked[0].Payload.(events.DependencyPayload)
	if dp.PredTaskID != d1.CreatedID || len(dp.ScheduleShifts) != 1 || dp.ScheduleShifts[0].TaskID != d2.CreatedID {
		t.Fatalf("unexpected dependency payload %+v", dp)
	}

	// Assignment emits exactly one task.updated with the assignee change.
	if _, err := svc.UpdateTask(env.ctx, env.memberRC, UpdateTaskCmd{ProjectID: prj.ID, TaskID: d2.CreatedID, AssigneeID: new(new(env.user2ID))}); err != nil {
		t.Fatal(err)
	}
	evs := sink.take(t, bus)
	if len(evs) != 1 || evs[0].Type != events.TaskUpdated || evs[0].TargetID != d2.CreatedID {
		t.Fatalf("expected exactly one task.updated, got %+v", evs)
	}
	if ch := evs[0].Changes[events.TaskFieldAssigneeID]; ch.Before != "" || ch.After != env.user2ID {
		t.Fatalf("unexpected assignee change %+v", evs[0].Changes)
	}

	// A mutation inside a rolled-back outer transaction (e.g. AI proposal apply) publishes nothing.
	sentinel := errors.New("abort outer")
	err = env.bundle.WithTx(env.ctx, func(txCtx context.Context, _ db.Tx) error {
		if _, err := svc.UpdateTask(txCtx, env.memberRC, UpdateTaskCmd{ProjectID: prj.ID, TaskID: d1.CreatedID, Title: new("回滚标题")}); err != nil {
			return err
		}
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatal(err)
	}
	if evs := sink.take(t, bus); len(evs) != 0 {
		t.Fatalf("rolled-back mutation leaked events: %+v", evs)
	}

	// Status change, collaborator and watcher changes, comment, delete.
	if _, err := svc.TransitionTaskStatus(env.ctx, env.memberRC, TransitionTaskCmd{ProjectID: prj.ID, TaskID: d1.CreatedID, TargetStatus: StatusInProgress}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetTaskCollaborator(env.ctx, env.memberRC, prj.ID, d2.CreatedID, env.user1ID, 50); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AddTaskWatcher(env.ctx, env.viewerRC, prj.ID, d2.CreatedID, env.viewerRC.ActorID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AddTaskComment(env.ctx, env.memberRC, prj.ID, d2.CreatedID, "@林蔚 请评审"); err != nil {
		t.Fatal(err)
	}
	evs = sink.take(t, bus)
	if st := ofType(evs, events.TaskStatusChanged); len(st) != 1 || st[0].Changes[events.TaskFieldStatus].After != StatusInProgress {
		t.Fatalf("expected status change event, got %+v", st)
	}
	upd := ofType(evs, events.TaskUpdated)
	if len(upd) != 2 || upd[0].Changes[events.TaskFieldCollaborators].After == nil || upd[1].Changes[events.TaskFieldWatchers].After == nil {
		t.Fatalf("expected collaborator + watcher task.updated events, got %+v", upd)
	}
	if cm := ofType(evs, events.CommentCreated); len(cm) != 1 || cm[0].Payload.(events.CommentPayload).Text != "@林蔚 请评审" {
		t.Fatalf("expected comment.created with text, got %+v", cm)
	}

	if _, err := svc.DeleteTasks(env.ctx, env.memberRC, DeleteTasksCmd{ProjectID: prj.ID, TaskIDs: []string{d2.CreatedID}}); err != nil {
		t.Fatal(err)
	}
	del := ofType(sink.take(t, bus), events.TaskDeleted)
	if len(del) != 1 {
		t.Fatalf("expected task.deleted, got %+v", del)
	}
	dpl := del[0].Payload.(events.TaskPayload)
	if !slices.Equal(dpl.CollaboratorIDs, []string{env.user1ID}) || !slices.Equal(dpl.WatcherIDs, []string{env.viewerRC.ActorID}) || dpl.AssigneeID != env.user2ID {
		t.Fatalf("deleted payload must carry the captured audience: %+v", dpl)
	}
}
