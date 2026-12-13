// Package events is the in-process domain event bus (D09 §2.1-2).
//
// Core services publish one Event per committed mutation; feature modules (notify, webhooks, recurring
// tasks, cross-project dependencies, report snapshots) subscribe instead of editing core services.
// Publishing inside a DBBundle.WithTx transaction defers delivery until the outermost transaction
// commits and drops the event on rollback, so subscribers never observe uncommitted state.
package events

import (
	"context"
	"log"
	"runtime/debug"
	"sync"
	"time"

	"github.com/tokeny-ai/phasegrid/internal/platform/db"
)

// Event type catalog. Every published Event.Type is one of these constants; AllTypes lists them for
// webhook subscription UIs. Rule: one event per committed command — consumers that care about a field
// (e.g. status or assigneeId) must inspect Changes rather than rely on the event type alone, because a
// status can also change through task.updated (progress 100%) or task.moved (kanban column).
const (
	TaskCreated       = "task.created"        // Payload TaskPayload
	TaskUpdated       = "task.updated"        // Payload TaskPayload; Changes keyed by TaskField* (incl. collaborators/watchers/customFields)
	TaskStatusChanged = "task.status_changed" // Payload TaskPayload; Changes status/progressPct/blockedReason(+schedule)
	TaskMoved         = "task.moved"          // Payload TaskPayload; Changes parentTaskId/wbsDepth/status (kanban moves)
	TaskRescheduled   = "task.rescheduled"    // Payload TaskPayload; Changes constraintStartSlot/durationHalfDays/startSlot/endSlot
	TaskDeleted       = "task.deleted"        // Payload TaskPayload incl. CollaboratorIDs/WatcherIDs captured before deletion

	CommentCreated = "comment.created" // Payload CommentPayload

	DependencyLinked   = "dependency.linked"   // Payload DependencyPayload
	DependencyUpdated  = "dependency.updated"  // Payload DependencyPayload; Changes depType/lagHalfDays
	DependencyUnlinked = "dependency.unlinked" // Payload DependencyPayload (values before deletion)

	MilestoneCreated   = "milestone.created"    // Payload MilestonePayload
	MilestoneUpdated   = "milestone.updated"    // Payload MilestonePayload; Changes name/description/targetSlot/ownerId/status/deliverableUrls
	MilestoneSignedOff = "milestone.signed_off" // status moved to or away from "achieved"; Payload MilestonePayload; Changes incl. status
	MilestoneDeleted   = "milestone.deleted"    // Payload MilestonePayload

	ProjectCreated       = "project.created"        // Payload ProjectPayload
	ProjectUpdated       = "project.updated"        // Payload ProjectPayload; Changes code/name/description/calendarId/folderId/defaultView/warnOverloadPct/wbsTableConfig
	ProjectStatusChanged = "project.status_changed" // Payload ProjectPayload; Changes status
	ProjectDeleted       = "project.deleted"        // Payload ProjectPayload
	ProjectMoved         = "project.moved"          // Payload ProjectPayload; Changes workspaceId/code
	ProjectDuplicated    = "project.duplicated"     // Payload ProjectPayload (SourceProjectID set); WorkspaceID/ProjectID are the copy
	ProjectImported      = "project.imported"       // CSV import committed; Payload ImportPayload

	BaselineCaptured = "baseline.captured" // Payload BaselinePayload
	BaselineDeleted  = "baseline.deleted"  // Payload BaselinePayload

	AIProposalApplied = "ai.proposal_applied" // Payload AIProposalPayload (the replayed task/dependency events are published too)
)

// AllTypes is the public event catalog in a stable order.
var AllTypes = []string{
	TaskCreated, TaskUpdated, TaskStatusChanged, TaskMoved, TaskRescheduled, TaskDeleted,
	CommentCreated,
	DependencyLinked, DependencyUpdated, DependencyUnlinked,
	MilestoneCreated, MilestoneUpdated, MilestoneSignedOff, MilestoneDeleted,
	ProjectCreated, ProjectUpdated, ProjectStatusChanged, ProjectDeleted, ProjectMoved, ProjectDuplicated, ProjectImported,
	BaselineCaptured, BaselineDeleted,
	AIProposalApplied,
}

// Target types used in Event.TargetType.
const (
	TargetTask       = "task"
	TargetComment    = "comment"
	TargetDependency = "dependency"
	TargetMilestone  = "milestone"
	TargetProject    = "project"
	TargetBaseline   = "baseline"
	TargetAIProposal = "ai_proposal"
)

// Task field keys used in task event Changes. Slots are absolute half-day slots (R3); nullable fields
// use nil for "unset". internalNote is deliberately never included (it may leak to webhooks/group bots).
const (
	TaskFieldTitle                = "title"
	TaskFieldDescription          = "description"
	TaskFieldStatus               = "status"
	TaskFieldPriority             = "priority"
	TaskFieldAssigneeID           = "assigneeId" // string, "" = unassigned
	TaskFieldAllocationPct        = "allocationPct"
	TaskFieldMilestoneID          = "milestoneId" // string, "" = none
	TaskFieldParentTaskID         = "parentTaskId"
	TaskFieldWBSDepth             = "wbsDepth"
	TaskFieldDurationHalfDays     = "durationHalfDays"
	TaskFieldConstraintStartSlot  = "constraintStartSlot"
	TaskFieldStartSlot            = "startSlot"
	TaskFieldEndSlot              = "endSlot"
	TaskFieldProgressPct          = "progressPct"
	TaskFieldBlockedReason        = "blockedReason"
	TaskFieldDeliverableURLs      = "deliverableUrls"
	TaskFieldItemType             = "itemType"
	TaskFieldActualStartSlot      = "actualStartSlot"            // *int semantics: nil or int
	TaskFieldActualEndSlot        = "actualEndSlot"              // nil or int
	TaskFieldPlannedHoursOverride = "plannedHoursOverrideTenths" // nil or int (tenths of an hour)
	TaskFieldCollaborators        = "collaborators"              // []project.TaskCollaborator
	TaskFieldWatchers             = "watchers"                   // []string user IDs
	TaskFieldCustomFields         = "customFields"               // map[string]string row of WBS custom cells
)

// Change records a field's value before and after a mutation.
type Change struct {
	Before any `json:"before"`
	After  any `json:"after"`
}

// Event is one committed domain mutation.
type Event struct {
	Type          string            `json:"type"`
	TenantID      string            `json:"tenantId"`
	WorkspaceID   string            `json:"workspaceId,omitempty"`
	ProjectID     string            `json:"projectId,omitempty"`
	ActorID       string            `json:"actorId"`
	PrincipalType string            `json:"principalType"` // reqctx.PrincipalType value (user_jwt, api_key, mcp_agent, system ...)
	TargetType    string            `json:"targetType"`
	TargetID      string            `json:"targetId"`
	Changes       map[string]Change `json:"changes,omitempty"`
	Payload       any               `json:"payload,omitempty"`
	AtMs          int64             `json:"atMs"`
}

// ScheduleShift is a task whose computed window moved as a side effect of a mutation (CPM cascade).
type ScheduleShift struct {
	TaskID      string `json:"taskId"`
	StartBefore int    `json:"startBefore"`
	StartAfter  int    `json:"startAfter"`
	EndBefore   int    `json:"endBefore"`
	EndAfter    int    `json:"endAfter"`
}

// TaskPayload describes the task after the mutation (before it, for task.deleted).
type TaskPayload struct {
	TaskID          string          `json:"taskId"`
	Title           string          `json:"title"`
	ItemType        string          `json:"itemType"`
	Status          string          `json:"status"`
	AssigneeID      string          `json:"assigneeId,omitempty"`
	ParentTaskID    string          `json:"parentTaskId,omitempty"`
	MilestoneID     string          `json:"milestoneId,omitempty"`
	IsSummary       bool            `json:"isSummary"`
	StartSlot       int             `json:"startSlot"`
	EndSlot         int             `json:"endSlot"`
	NewRev          int64           `json:"newRev"`
	ScheduleShifts  []ScheduleShift `json:"scheduleShifts,omitempty"`  // other tasks moved by CPM recompute
	CollaboratorIDs []string        `json:"collaboratorIds,omitempty"` // task.deleted only (rows are gone after commit)
	WatcherIDs      []string        `json:"watcherIds,omitempty"`      // task.deleted only
	CascadeOf       string          `json:"cascadeOf,omitempty"`       // task.deleted: requested root whose subtree contained this task
}

// CommentPayload carries the full comment text so @mentions can be parsed by subscribers.
type CommentPayload struct {
	CommentID string `json:"commentId"`
	TaskID    string `json:"taskId"`
	TaskTitle string `json:"taskTitle"`
	Text      string `json:"text"`
}

// DependencyPayload describes a dependency edge (values before deletion for unlink).
type DependencyPayload struct {
	DepID          string          `json:"depId"`
	PredTaskID     string          `json:"predTaskId"`
	SuccTaskID     string          `json:"succTaskId"`
	DepType        string          `json:"depType"`
	LagHalfDays    int             `json:"lagHalfDays"`
	NewRev         int64           `json:"newRev"`
	ScheduleShifts []ScheduleShift `json:"scheduleShifts,omitempty"`
}

// MilestonePayload describes the milestone after the mutation (before it, for delete).
type MilestonePayload struct {
	MilestoneID   string `json:"milestoneId"`
	Name          string `json:"name"`
	Status        string `json:"status"`
	TargetSlot    int    `json:"targetSlot"`
	PredictedSlot int    `json:"predictedSlot"`
	OwnerID       string `json:"ownerId,omitempty"`
}

// ProjectPayload describes the project after the mutation (before it, for delete).
type ProjectPayload struct {
	Code            string `json:"code"`
	Name            string `json:"name"`
	Status          string `json:"status"`
	OwnerID         string `json:"ownerId,omitempty"`
	TemplateSlug    string `json:"templateSlug,omitempty"`
	TaskCount       int    `json:"taskCount"`
	NewRev          int64  `json:"newRev"`
	SourceProjectID string `json:"sourceProjectId,omitempty"` // project.duplicated
}

// ImportPayload summarizes a committed CSV import.
type ImportPayload struct {
	Format          string   `json:"format"` // "csv"
	CreatedTaskIDs  []string `json:"createdTaskIds"`
	CreatedMlsIDs   []string `json:"createdMilestoneIds,omitempty"`
	CreatedDepCount int      `json:"createdDependencyCount"`
	NewRev          int64    `json:"newRev"`
}

// BaselinePayload describes a captured or deleted baseline.
type BaselinePayload struct {
	BaselineID  string `json:"baselineId"`
	Name        string `json:"name,omitempty"`
	CapturedRev int64  `json:"capturedRev,omitempty"`
	SetAsActive bool   `json:"setAsActive,omitempty"`
}

// AIProposalPayload summarizes an applied AI proposal.
type AIProposalPayload struct {
	ProposalID       string `json:"proposalId"`
	AppliedOps       int    `json:"appliedOps"`
	CreatedTaskCount int    `json:"createdTaskCount"`
	NewRev           int64  `json:"newRev"`
}

// Handler consumes one event. It runs on a detached background context, never inside the publisher's
// transaction, so it may open its own transactions and call core services.
type Handler func(ctx context.Context, ev Event)

// Bus delivers events asynchronously. Each subscriber has its own FIFO queue drained by at most one
// goroutine, so a subscriber sees events in commit order and a slow subscriber never delays others.
type Bus struct {
	nowFunc func() int64

	mu      sync.Mutex
	nextID  uint64
	subs    map[uint64]*subscriber
	pending int
	idleCh  chan struct{}
}

type subscriber struct {
	bus     *Bus
	handler Handler

	mu      sync.Mutex
	queue   []Event
	running bool
}

// NewBus constructs an empty bus.
func NewBus() *Bus {
	idle := make(chan struct{})
	close(idle)
	return &Bus{
		nowFunc: func() int64 { return time.Now().UTC().UnixMilli() },
		subs:    make(map[uint64]*subscriber),
		idleCh:  idle,
	}
}

// Subscribe registers h for every published event and returns a function that unsubscribes it
// (events already queued for h are still delivered).
func (b *Bus) Subscribe(h Handler) (unsubscribe func()) {
	b.mu.Lock()
	b.nextID++
	subID := b.nextID
	b.subs[subID] = &subscriber{bus: b, handler: h}
	b.mu.Unlock()
	return func() {
		b.mu.Lock()
		delete(b.subs, subID)
		b.mu.Unlock()
	}
}

// Publish delivers ev to all subscribers after the transaction carried by ctx commits (immediately when
// ctx carries none) and drops it on rollback. A nil Bus ignores events so services work without one.
func (b *Bus) Publish(ctx context.Context, ev Event) {
	if b == nil {
		return
	}
	if ev.AtMs == 0 {
		ev.AtMs = b.nowFunc()
	}
	db.AfterCommit(ctx, func() { b.dispatch(ev) })
}

func (b *Bus) dispatch(ev Event) {
	b.mu.Lock()
	targets := make([]*subscriber, 0, len(b.subs))
	for _, s := range b.subs {
		targets = append(targets, s)
	}
	if len(targets) > 0 {
		if b.pending == 0 {
			b.idleCh = make(chan struct{})
		}
		b.pending += len(targets)
	}
	b.mu.Unlock()
	for _, s := range targets {
		s.enqueue(ev)
	}
}

func (b *Bus) markDelivered() {
	b.mu.Lock()
	b.pending--
	if b.pending == 0 {
		close(b.idleCh)
	}
	b.mu.Unlock()
}

// Drain blocks until every dispatched event has been handled or ctx ends. Use it in tests and on
// graceful shutdown.
func (b *Bus) Drain(ctx context.Context) error {
	b.mu.Lock()
	ch := b.idleCh
	b.mu.Unlock()
	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *subscriber) enqueue(ev Event) {
	s.mu.Lock()
	s.queue = append(s.queue, ev)
	if s.running {
		s.mu.Unlock()
		return
	}
	s.running = true
	s.mu.Unlock()
	go s.drain()
}

func (s *subscriber) drain() {
	for {
		s.mu.Lock()
		if len(s.queue) == 0 {
			s.running = false
			s.queue = nil
			s.mu.Unlock()
			return
		}
		ev := s.queue[0]
		s.queue = s.queue[1:]
		s.mu.Unlock()
		s.deliver(ev)
	}
}

func (s *subscriber) deliver(ev Event) {
	defer s.bus.markDelivered()
	defer func() {
		if p := recover(); p != nil {
			log.Printf("events: subscriber panic on %s %s: %v\n%s", ev.Type, ev.TargetID, p, debug.Stack())
		}
	}()
	s.handler(context.Background(), ev)
}
