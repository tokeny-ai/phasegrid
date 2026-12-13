package project

import (
	"context"
	"slices"

	"github.com/tokeny-ai/phasegrid/internal/domain/cpm"
	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/events"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
)

// publish stamps actor/tenant metadata and hands ev to the bus. Called inside the mutation's WithTx
// closure, so delivery happens only after the outermost transaction commits (see events.Bus.Publish).
func (s *DomainService) publish(ctx context.Context, rc reqctx.RequestContext, workspaceID, projectID string, ev events.Event) {
	if s.events == nil {
		return
	}
	ev.TenantID = rc.TenantID
	ev.WorkspaceID = workspaceID
	ev.ProjectID = projectID
	ev.ActorID = rc.ActorID
	ev.PrincipalType = rc.PrincipalType
	if ev.AtMs == 0 {
		ev.AtMs = s.nowMs()
	}
	s.events.Publish(ctx, ev)
}

// withScheduleFrom overlays the CPM-computed fields of the task's delta entry so "after" reflects the
// committed schedule rather than the pre-recompute struct.
func withScheduleFrom(t Task, mut *MutationDelta) Task {
	if mut == nil {
		return t
	}
	for _, ct := range mut.ChangedTasks {
		if ct.ID != t.ID {
			continue
		}
		t.Status = ct.Status
		t.ProgressPct = ct.ProgressPct
		t.ConstraintStartSlot = ct.ConstraintStartSlot
		t.StartSlot = ct.StartSlot
		t.EndSlot = ct.EndSlot
		t.DurationHalfDays = ct.DurationHalfDays
		t.WBSDepth = ct.WBSDepth
		t.IsSummary = ct.IsSummary
		break
	}
	return t
}

func strOrEmpty(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func intPtrValue(p *int) any {
	if p == nil {
		return nil
	}
	return *p
}

func intPtrEqual(a, b *int) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// diffTaskFields returns the user-visible task fields that differ (internal notes are never included).
func diffTaskFields(before, after Task) map[string]events.Change {
	ch := make(map[string]events.Change)
	addStr := func(key, a, b string) {
		if a != b {
			ch[key] = events.Change{Before: a, After: b}
		}
	}
	addInt := func(key string, a, b int) {
		if a != b {
			ch[key] = events.Change{Before: a, After: b}
		}
	}
	addStr(events.TaskFieldTitle, before.Title, after.Title)
	addStr(events.TaskFieldDescription, before.Description, after.Description)
	addStr(events.TaskFieldStatus, before.Status, after.Status)
	addStr(events.TaskFieldPriority, before.Priority, after.Priority)
	addStr(events.TaskFieldAssigneeID, strOrEmpty(before.AssigneeID), strOrEmpty(after.AssigneeID))
	addInt(events.TaskFieldAllocationPct, before.AllocationPct, after.AllocationPct)
	addStr(events.TaskFieldMilestoneID, strOrEmpty(before.MilestoneID), strOrEmpty(after.MilestoneID))
	addStr(events.TaskFieldParentTaskID, strOrEmpty(before.ParentTaskID), strOrEmpty(after.ParentTaskID))
	addInt(events.TaskFieldWBSDepth, before.WBSDepth, after.WBSDepth)
	addInt(events.TaskFieldDurationHalfDays, before.DurationHalfDays, after.DurationHalfDays)
	addInt(events.TaskFieldConstraintStartSlot, before.ConstraintStartSlot, after.ConstraintStartSlot)
	addInt(events.TaskFieldStartSlot, before.StartSlot, after.StartSlot)
	addInt(events.TaskFieldEndSlot, before.EndSlot, after.EndSlot)
	addInt(events.TaskFieldProgressPct, before.ProgressPct, after.ProgressPct)
	addStr(events.TaskFieldBlockedReason, before.BlockedReason, after.BlockedReason)
	addStr(events.TaskFieldItemType, itemTypeOrDefault(before.ItemType), itemTypeOrDefault(after.ItemType))
	if !slices.Equal(before.DeliverableURLs, after.DeliverableURLs) {
		ch[events.TaskFieldDeliverableURLs] = events.Change{Before: before.DeliverableURLs, After: after.DeliverableURLs}
	}
	if !intPtrEqual(before.ActualStartSlot, after.ActualStartSlot) {
		ch[events.TaskFieldActualStartSlot] = events.Change{Before: intPtrValue(before.ActualStartSlot), After: intPtrValue(after.ActualStartSlot)}
	}
	if !intPtrEqual(before.ActualEndSlot, after.ActualEndSlot) {
		ch[events.TaskFieldActualEndSlot] = events.Change{Before: intPtrValue(before.ActualEndSlot), After: intPtrValue(after.ActualEndSlot)}
	}
	if !intPtrEqual(before.PlannedHoursOverrideTenths, after.PlannedHoursOverrideTenths) {
		ch[events.TaskFieldPlannedHoursOverride] = events.Change{Before: intPtrValue(before.PlannedHoursOverrideTenths), After: intPtrValue(after.PlannedHoursOverrideTenths)}
	}
	return ch
}

func taskPayload(t Task, mut *MutationDelta) events.TaskPayload {
	p := events.TaskPayload{
		TaskID:       t.ID,
		Title:        t.Title,
		ItemType:     itemTypeOrDefault(t.ItemType),
		Status:       t.Status,
		AssigneeID:   strOrEmpty(t.AssigneeID),
		ParentTaskID: strOrEmpty(t.ParentTaskID),
		MilestoneID:  strOrEmpty(t.MilestoneID),
		IsSummary:    t.IsSummary == 1,
		StartSlot:    t.StartSlot,
		EndSlot:      t.EndSlot,
	}
	if mut != nil {
		p.NewRev = mut.NewRev
		for _, sh := range mut.scheduleShifts {
			if sh.TaskID != t.ID {
				p.ScheduleShifts = append(p.ScheduleShifts, sh)
			}
		}
	}
	return p
}

// emitTaskEvent publishes a task event. before is nil for task.created; extra changes (collaborators,
// watchers, customFields) are merged in. task.updated with no effective change is not published.
func (s *DomainService) emitTaskEvent(ctx context.Context, rc reqctx.RequestContext, prj ProjectDTO, typ string, before *Task, after Task, mut *MutationDelta, extra map[string]events.Change) {
	if s.events == nil {
		return
	}
	after = withScheduleFrom(after, mut)
	var changes map[string]events.Change
	if before != nil {
		changes = diffTaskFields(*before, after)
	}
	for k, v := range extra {
		if changes == nil {
			changes = make(map[string]events.Change, len(extra))
		}
		changes[k] = v
	}
	if typ == events.TaskUpdated && len(changes) == 0 {
		return
	}
	if len(changes) == 0 {
		changes = nil
	}
	s.publish(ctx, rc, prj.WorkspaceID, prj.ID, events.Event{
		Type:       typ,
		TargetType: events.TargetTask,
		TargetID:   after.ID,
		Changes:    changes,
		Payload:    taskPayload(after, mut),
	})
}

func depPayload(depID, pred, succ, depType string, lag int, mut *MutationDelta) events.DependencyPayload {
	p := events.DependencyPayload{DepID: depID, PredTaskID: pred, SuccTaskID: succ, DepType: depType, LagHalfDays: lag}
	if mut != nil {
		p.NewRev = mut.NewRev
		p.ScheduleShifts = mut.scheduleShifts
	}
	return p
}

func milestonePayload(m Milestone) events.MilestonePayload {
	return events.MilestonePayload{
		MilestoneID:   m.ID,
		Name:          m.Name,
		Status:        m.Status,
		TargetSlot:    m.TargetSlot,
		PredictedSlot: m.PredictedSlot,
		OwnerID:       strOrEmpty(m.OwnerID),
	}
}

func diffMilestoneFields(before, after Milestone) map[string]events.Change {
	ch := make(map[string]events.Change)
	if before.Name != after.Name {
		ch["name"] = events.Change{Before: before.Name, After: after.Name}
	}
	if before.Description != after.Description {
		ch["description"] = events.Change{Before: before.Description, After: after.Description}
	}
	if before.TargetSlot != after.TargetSlot {
		ch["targetSlot"] = events.Change{Before: before.TargetSlot, After: after.TargetSlot}
	}
	if before.PredictedSlot != after.PredictedSlot {
		ch["predictedSlot"] = events.Change{Before: before.PredictedSlot, After: after.PredictedSlot}
	}
	if before.Status != after.Status {
		ch["status"] = events.Change{Before: before.Status, After: after.Status}
	}
	if strOrEmpty(before.OwnerID) != strOrEmpty(after.OwnerID) {
		ch["ownerId"] = events.Change{Before: strOrEmpty(before.OwnerID), After: strOrEmpty(after.OwnerID)}
	}
	if !slices.Equal(before.DeliverableURLs, after.DeliverableURLs) {
		ch["deliverableUrls"] = events.Change{Before: before.DeliverableURLs, After: after.DeliverableURLs}
	}
	if len(ch) == 0 {
		return nil
	}
	return ch
}

func projectPayload(p ProjectDTO) events.ProjectPayload {
	return events.ProjectPayload{
		Code:         p.Code,
		Name:         p.Name,
		Status:       p.Status,
		OwnerID:      p.OwnerID,
		TemplateSlug: p.TemplateSlug,
		TaskCount:    p.TaskCount,
		NewRev:       p.Rev,
	}
}

func diffProjectFields(before, after ProjectDTO) map[string]events.Change {
	ch := make(map[string]events.Change)
	add := func(key string, a, b any) {
		if a != b {
			ch[key] = events.Change{Before: a, After: b}
		}
	}
	add("code", before.Code, after.Code)
	add("name", before.Name, after.Name)
	add("description", before.Description, after.Description)
	add("calendarId", before.CalendarID, after.CalendarID)
	add("folderId", before.FolderID, after.FolderID)
	add("workspaceId", before.WorkspaceID, after.WorkspaceID)
	add("status", before.Status, after.Status)
	bs, as := ProjectSettingsWhitelist(before.SettingsJSON), ProjectSettingsWhitelist(after.SettingsJSON)
	add("defaultView", bs.DefaultView, as.DefaultView)
	add("warnOverloadPct", bs.WarnOverloadPct, as.WarnOverloadPct)
	if len(ch) == 0 {
		return nil
	}
	return ch
}

// taskMemberSnapshot holds per-task member ids captured before rows cascade away.
type taskMemberSnapshot struct {
	collaborators map[string][]string
	watchers      map[string][]string
}

// captureTaskMembersForEvents reads member ids of the project's tasks; it is skipped (nil) when no bus
// is configured so deletes without subscribers stay as cheap as before.
func (s *DomainService) captureTaskMembersForEvents(ctx context.Context, tx db.Tx, tenantID, projectID string) (*taskMemberSnapshot, error) {
	if s.events == nil {
		return nil, nil
	}
	collabs, err := loadProjectMemberIDsByTask(ctx, tx, tenantID, projectID, TaskMemberCollaborator)
	if err != nil {
		return nil, err
	}
	watchers, err := loadProjectMemberIDsByTask(ctx, tx, tenantID, projectID, TaskMemberWatcher)
	if err != nil {
		return nil, err
	}
	return &taskMemberSnapshot{collaborators: collabs, watchers: watchers}, nil
}

// emitTaskDeletedEvents publishes one task.deleted per removed task (cascaded descendants included),
// carrying the audience captured before deletion and the requested root it was deleted with.
func (s *DomainService) emitTaskDeletedEvents(ctx context.Context, rc reqctx.RequestContext, prj ProjectDTO, taskByID map[string]*Task, rootIDs []string, deleted []*Task, members *taskMemberSnapshot, mut *MutationDelta) {
	if s.events == nil || members == nil {
		return
	}
	roots := make(map[string]bool, len(rootIDs))
	for _, r := range rootIDs {
		roots[r] = true
	}
	for _, t := range deleted {
		p := taskPayload(*t, mut)
		p.CollaboratorIDs = members.collaborators[t.ID]
		p.WatcherIDs = members.watchers[t.ID]
		if !roots[t.ID] {
			for anc := t.ParentTaskID; anc != nil; {
				if roots[*anc] {
					p.CascadeOf = *anc
					break
				}
				parent := taskByID[*anc]
				if parent == nil {
					break
				}
				anc = parent.ParentTaskID
			}
		}
		s.publish(ctx, rc, prj.WorkspaceID, prj.ID, events.Event{
			Type:       events.TaskDeleted,
			TargetType: events.TargetTask,
			TargetID:   t.ID,
			Payload:    p,
		})
	}
}

// roomBatchPreImage is the persisted state a write-behind batch is diffed against.
type roomBatchPreImage struct {
	prj        ProjectDTO
	tasks      map[string]Task
	deps       map[string]cpm.DependencyEdge
	milestones map[string]Milestone
	members    *taskMemberSnapshot
}

func (s *DomainService) loadRoomBatchPreImage(ctx context.Context, tx db.Tx, tenantID, projectID string) (*roomBatchPreImage, error) {
	prj, err := s.loadProjectInTx(ctx, tx, tenantID, projectID)
	if err != nil {
		return nil, err
	}
	tasks, err := s.loadTasksInTx(ctx, tx, tenantID, projectID)
	if err != nil {
		return nil, err
	}
	deps, err := s.loadDepsInTx(ctx, tx, tenantID, projectID)
	if err != nil {
		return nil, err
	}
	mls, err := s.loadMilestonesInTx(ctx, tx, tenantID, projectID)
	if err != nil {
		return nil, err
	}
	members, err := s.captureTaskMembersForEvents(ctx, tx, tenantID, projectID)
	if err != nil {
		return nil, err
	}
	pre := &roomBatchPreImage{
		prj:        prj,
		tasks:      cloneTasksValueMap(tasks),
		deps:       make(map[string]cpm.DependencyEdge, len(deps)),
		milestones: make(map[string]Milestone, len(mls)),
		members:    members,
	}
	for _, d := range deps {
		pre.deps[d.ID] = d
	}
	for _, m := range mls {
		pre.milestones[m.ID] = *m
	}
	return pre, nil
}

// emitRoomBatchEvents publishes the same event types as the equivalent service commands, derived by
// diffing the batch against its pre-image, so write-behind flushes are indistinguishable to subscribers.
func (s *DomainService) emitRoomBatchEvents(ctx context.Context, batch RoomPersistenceBatch, pre *roomBatchPreImage,
	mls []Milestone, delDepIDs []string, upTasks []Task, upDeps []cpm.DependencyEdge, delTasks []DeletedTaskMeta) {
	rc := reqctx.RequestContext{TenantID: batch.TenantID, ActorID: batch.ActorID, PrincipalType: batch.PrincipalType}
	if rc.PrincipalType == "" {
		rc.PrincipalType = reqctx.PrincipalSystem
	}
	mut := &MutationDelta{NewRev: batch.ToRev}
	prj := pre.prj

	for _, m := range mls {
		old, existed := pre.milestones[m.ID]
		if !existed {
			s.publish(ctx, rc, prj.WorkspaceID, prj.ID, events.Event{Type: events.MilestoneCreated, TargetType: events.TargetMilestone, TargetID: m.ID, Payload: milestonePayload(m)})
			continue
		}
		if changes := diffMilestoneFields(old, m); changes != nil {
			evType := events.MilestoneUpdated
			if old.Status != m.Status && m.Status == MilestoneAchieved {
				evType = events.MilestoneSignedOff
			}
			s.publish(ctx, rc, prj.WorkspaceID, prj.ID, events.Event{Type: evType, TargetType: events.TargetMilestone, TargetID: m.ID, Changes: changes, Payload: milestonePayload(m)})
		}
	}
	for _, did := range delDepIDs {
		if old, ok := pre.deps[did]; ok {
			s.publish(ctx, rc, prj.WorkspaceID, prj.ID, events.Event{Type: events.DependencyUnlinked, TargetType: events.TargetDependency, TargetID: did,
				Payload: depPayload(did, old.PredTaskID, old.SuccTaskID, string(old.Type), old.LagHalfDays, mut)})
		}
	}
	for _, t := range upTasks {
		if old, existed := pre.tasks[t.ID]; existed {
			s.emitTaskEvent(ctx, rc, prj, events.TaskUpdated, &old, t, mut, nil)
		} else {
			s.emitTaskEvent(ctx, rc, prj, events.TaskCreated, nil, t, mut, nil)
		}
	}
	for _, d := range upDeps {
		old, existed := pre.deps[d.ID]
		payload := depPayload(d.ID, d.PredTaskID, d.SuccTaskID, string(d.Type), d.LagHalfDays, mut)
		if !existed {
			s.publish(ctx, rc, prj.WorkspaceID, prj.ID, events.Event{Type: events.DependencyLinked, TargetType: events.TargetDependency, TargetID: d.ID, Payload: payload})
			continue
		}
		changes := map[string]events.Change{}
		if old.Type != d.Type {
			changes["depType"] = events.Change{Before: string(old.Type), After: string(d.Type)}
		}
		if old.LagHalfDays != d.LagHalfDays {
			changes["lagHalfDays"] = events.Change{Before: old.LagHalfDays, After: d.LagHalfDays}
		}
		if len(changes) > 0 {
			s.publish(ctx, rc, prj.WorkspaceID, prj.ID, events.Event{Type: events.DependencyUpdated, TargetType: events.TargetDependency, TargetID: d.ID, Changes: changes, Payload: payload})
		}
	}
	if len(delTasks) > 0 {
		byID := make(map[string]*Task, len(pre.tasks))
		for id, t := range pre.tasks {
			byID[id] = &t
		}
		deleted := make([]*Task, 0, len(delTasks))
		roots := make([]string, 0, len(delTasks))
		for _, dt := range delTasks {
			if t, ok := byID[dt.ID]; ok {
				deleted = append(deleted, t)
				roots = append(roots, dt.ID)
			}
		}
		s.emitTaskDeletedEvents(ctx, rc, prj, byID, roots, deleted, pre.members, mut)
	}
}
