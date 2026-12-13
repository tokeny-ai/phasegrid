package project

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/tokeny-ai/phasegrid/internal/domain/cpm"
	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/ext"
	"github.com/tokeny-ai/phasegrid/internal/platform/id"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
)

// ImportBatchCmd applies a previewed spreadsheet / MS Project import plan as one mutation: every task,
// milestone, dependency, collaborator and custom-field change is written in a single pass and the CPM
// schedule is recomputed and persisted once, so cost grows linearly with the row count.
//
// The batch publishes no domain events; the caller emits a single project.imported event after commit.
type ImportBatchCmd struct {
	ProjectID string
	// BaseRev is the project rev the plan was diffed against; any other rev aborts with PHG_PRJ_REV_CONFLICT.
	BaseRev       int64
	NewMilestones []ImportMilestoneSpec
	// Tasks are applied in order; a created task's parent must appear earlier in the slice.
	Tasks []ImportTaskSpec
	Deps  []ImportDepSpec
}

// ImportMilestoneSpec describes a milestone created by the batch.
type ImportMilestoneSpec struct {
	Name       string
	TargetSlot int
}

// ImportTaskSpec creates a task (ExistingTaskID == "") or patches an existing one.
type ImportTaskSpec struct {
	ExistingTaskID string
	// ParentIndex points at an earlier entry of ImportBatchCmd.Tasks that becomes the parent of a created
	// task; -1 falls back to Create.ParentTaskID.
	ParentIndex int
	// NewMilestoneIndex links the task to ImportBatchCmd.NewMilestones[i]; -1 keeps Create/Update.MilestoneID.
	NewMilestoneIndex int
	// Create holds the new task's fields. ProjectID, BaseRev, ParentTaskID (when ParentIndex >= 0),
	// AfterTaskID, BeforeTaskID and IdempotencyKey are not used: created tasks are appended to their siblings.
	Create CreateTaskCmd
	// Collaborators sets the collaborator list of a created task (existing tasks use Update.Collaborators).
	Collaborators []TaskCollaborator
	// Update patches an existing task with UpdateTask semantics; ProjectID, TaskID and BaseRev are not used.
	Update UpdateTaskCmd
	// TargetStatus moves an existing leaf task through legal state-machine hops; "" keeps its status.
	// Leaving done happens before Update (so a reopened task's progress is not reset afterwards); every
	// other move happens after Update, with TargetProgressPct applied on the final hop.
	TargetStatus      string
	TargetProgressPct *int
	// CustomFields sets WBS custom column cells (UpdateTaskCustomFields semantics; "" clears a cell).
	CustomFields map[string]string
}

// ImportDepSpec links two tasks, or updates type/lag when the pair is already linked.
type ImportDepSpec struct {
	// PredIndex points into ImportBatchCmd.Tasks; -1 uses PredTaskID (an existing task outside the plan).
	PredIndex   int
	PredTaskID  string
	SuccIndex   int
	DepType     cpm.DepType
	LagHalfDays int
}

// ImportBatchResult reports the committed batch.
type ImportBatchResult struct {
	NewRev            int64
	ProjectStartSlot  int
	ProjectEndSlot    int
	CriticalTaskCount int
	// TaskIDs holds the resolved task id of every ImportBatchCmd.Tasks entry.
	TaskIDs             []string
	CreatedTaskIDs      []string
	CreatedMilestoneIDs []string
	// AppliedDepCount counts linked plus re-typed dependencies.
	AppliedDepCount int
}

// ImportTaskIndexDetail is the error detail key carrying the failing ImportBatchCmd.Tasks index.
const ImportTaskIndexDetail = "importTaskIndex"

// ValidateWBSCustomValue checks one non-empty WBS custom cell value against its column type.
func ValidateWBSCustomValue(col WBSCustomColumnDef, val string) error {
	if utf8.RuneCountInString(val) > 200 || containsControlOrBidi(val) {
		return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_CUSTOM_FIELD_VALUE", "单元格内容须不超过 200 字符且不含非法字符")
	}
	switch col.Type {
	case "number":
		if _, err := strconv.ParseFloat(val, 64); err != nil {
			return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_NUMBER_VALUE", "数字列仅接受合法数值")
		}
	case "date":
		if !isoDateSimpleRegex.MatchString(val) {
			return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_DATE_VALUE", "日期列仅接受 YYYY-MM-DD 格式")
		}
	case "url":
		if err := ValidateSafeHTTPURL(val); err != nil {
			return err
		}
	}
	return nil
}

// importStatusPath returns the shortest legal leaf-status hop sequence from -> to (nil when equal).
func importStatusPath(from, to string) []string {
	if from == to {
		return nil
	}
	allowed := map[string][]string{
		StatusBacklog:    {StatusTodo, StatusInProgress, StatusDone, StatusCancelled},
		StatusTodo:       {StatusBacklog, StatusInProgress, StatusBlocked, StatusDone, StatusCancelled},
		StatusInProgress: {StatusTodo, StatusBlocked, StatusInReview, StatusDone, StatusCancelled},
		StatusBlocked:    {StatusTodo, StatusInProgress, StatusCancelled},
		StatusInReview:   {StatusInProgress, StatusBlocked, StatusDone, StatusCancelled},
		StatusDone:       {StatusInProgress, StatusTodo},
		StatusCancelled:  {StatusBacklog, StatusTodo},
	}
	if slices.Contains(allowed[from], to) {
		return []string{to}
	}
	type node struct {
		st   string
		path []string
	}
	queue := []node{{st: from}}
	visited := map[string]bool{from: true}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, nxt := range allowed[cur.st] {
			if visited[nxt] {
				continue
			}
			nextPath := append(slices.Clone(cur.path), nxt)
			if nxt == to {
				return nextPath
			}
			visited[nxt] = true
			queue = append(queue, node{st: nxt, path: nextPath})
		}
	}
	return []string{to}
}

func atImportTask(idx int, err error) error {
	var appErr *errs.AppError
	if errors.As(err, &appErr) {
		return appErr.WithDetail(ImportTaskIndexDetail, idx)
	}
	return err
}

type importCollabWrite struct {
	taskID        string
	before, after []TaskCollaborator
}

type importCustomWrite struct {
	idx    int
	taskID string
	values map[string]string
}

// importBatchState holds the in-memory project image the batch mutates before a single flush.
type importBatchState struct {
	s   *DomainService
	rc  reqctx.RequestContext
	tx  db.Tx
	prj ProjectDTO
	now int64

	tasks    []*Task
	byID     map[string]*Task
	isNew    map[string]bool
	origKey  map[string][2]string // existing task id -> {status, kanban key} as loaded
	moveSeq  map[string]int       // tasks appended to a kanban column, in operation order
	seq      int
	newTasks []*Task
	dirty    map[string]bool // existing tasks whose editable columns must be rewritten

	memberOK      map[string]bool
	milestoneIDs  map[string]bool
	collabs       map[string][]TaskCollaborator // current collaborator set per task
	collabWrites  []importCollabWrite
	customWrites  []importCustomWrite
	newMilestones []*Milestone
}

func (b *importBatchState) isMember(ctx context.Context, userID string) (bool, error) {
	if ok, cached := b.memberOK[userID]; cached {
		return ok, nil
	}
	ok, err := b.s.existsWorkspaceMemberInTx(ctx, b.tx, b.rc.TenantID, b.prj.WorkspaceID, userID)
	if err != nil {
		return false, err
	}
	b.memberOK[userID] = ok
	return ok, nil
}

func (b *importBatchState) markMoved(t *Task) {
	b.moveSeq[t.ID] = b.seq
	b.seq++
}

func (b *importBatchState) setCollaborators(ctx context.Context, t *Task, next []TaskCollaborator) error {
	cur := b.collabs[t.ID]
	if cur == nil {
		cur = []TaskCollaborator{}
	}
	if collaboratorsEqual(cur, next) {
		return nil
	}
	if err := b.s.validateCollaboratorSetInTx(ctx, b.tx, b.rc.TenantID, b.prj.WorkspaceID, t, next); err != nil {
		return err
	}
	b.collabWrites = append(b.collabWrites, importCollabWrite{taskID: t.ID, before: cur, after: next})
	b.collabs[t.ID] = next
	return nil
}

// createTask mirrors CreateTask's validation and defaults for one batch row.
func (b *importBatchState) createTask(ctx context.Context, sp ImportTaskSpec, parentID, milestoneID *string) (*Task, error) {
	cmd := sp.Create
	title := strings.TrimSpace(cmd.Title)
	if utf8.RuneCountInString(title) < 1 || utf8.RuneCountInString(title) > 200 {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_TASK_TITLE", "任务标题长度须在 1..200 字符之间")
	}
	status := cmd.Status
	if status == "" {
		status = StatusTodo
	}
	if StatusToCode(status) < 0 {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_STATUS", "任务状态不合法")
	}
	prio := cmd.Priority
	if prio == "" {
		prio = PriorityMedium
	}
	if PriorityToCode(prio) < 0 {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_PRIORITY", "任务优先级不合法")
	}
	alloc := cmd.AllocationPct
	if alloc == 0 {
		alloc = 100
	}
	if alloc < 10 || alloc > 200 {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_FIELD_RANGE", "负载占比须在 10..200% 之间")
	}
	dur := 2
	if cmd.DurationHalfDays != nil {
		dur = *cmd.DurationHalfDays
	}
	if dur < 0 || dur > 1460 {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_FIELD_RANGE", "任务工期须在 0..1460 工作半天之间")
	}
	cStart := -1
	if cmd.ConstraintStartSlot != nil {
		cStart = *cmd.ConstraintStartSlot
	}
	if cStart < -1 || cStart >= cpm.MaxSlots {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_FIELD_RANGE", "约束起始槽位越界")
	}
	pct := 0
	if cmd.ProgressPct != nil {
		pct = *cmd.ProgressPct
	}
	if pct < 0 || pct > 100 {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_FIELD_RANGE", "完成度百分比须在 0..100 之间")
	}
	if err := ValidateDeliverableLinks(cmd.DeliverableURLs); err != nil {
		return nil, err
	}
	desc := strings.TrimSpace(cmd.Description)
	if utf8.RuneCountInString(desc) > 4000 || containsUnsafeMultilineChars(desc) {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_FIELD_RANGE", "任务描述最长 4000 字符且不含非法控制字符")
	}
	if utf8.RuneCountInString(cmd.InternalNote) > 2000 || containsUnsafeMultilineChars(cmd.InternalNote) {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_FIELD_RANGE", "内部备注最长 2000 字符且不含非法控制字符")
	}
	itemType := cmd.ItemType
	if itemType == "" {
		itemType = ItemTypeTask
	}
	if err := validateItemType(itemType); err != nil {
		return nil, err
	}
	if err := validateActualSlots(cmd.ActualStartSlot, cmd.ActualEndSlot); err != nil {
		return nil, err
	}
	if err := validatePlannedHoursTenths(cmd.PlannedHoursOverrideTenths); err != nil {
		return nil, err
	}
	if cmd.AssigneeID != nil && strings.TrimSpace(*cmd.AssigneeID) != "" {
		if ok, err := b.isMember(ctx, strings.TrimSpace(*cmd.AssigneeID)); err != nil || !ok {
			return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_ASSIGNEE", "指定的任务负责人不是当前工作空间活跃成员")
		}
	}

	wbsDepth := 1
	if parentID != nil && *parentID != "" {
		parent, ok := b.byID[*parentID]
		if !ok {
			return nil, errs.New(CodeCrossProjectReference, http.StatusUnprocessableEntity, "FOREIGN_ENTITY_PROJECT_MISMATCH", "指定的父任务不属于当前项目")
		}
		if parent.WBSDepth >= 5 {
			return nil, errs.New(CodeWBSDepthExceeded, http.StatusUnprocessableEntity, "MAX_WBS_DEPTH_5_EXCEEDED", "WBS 树最大支持 5 层嵌套")
		}
		wbsDepth = parent.WBSDepth + 1
		pid := *parentID
		parentID = &pid
	} else {
		parentID = nil
	}
	if milestoneID != nil && *milestoneID == "" {
		milestoneID = nil
	}
	if milestoneID != nil && !b.milestoneIDs[*milestoneID] {
		return nil, errs.New(CodeCrossProjectReference, http.StatusUnprocessableEntity, "FOREIGN_ENTITY_PROJECT_MISMATCH", "指定的里程碑不属于当前项目")
	}

	var compAt *int64
	if status == StatusDone {
		pct = 100
		compAt = &b.now
	} else if pct == 100 && status != StatusCancelled {
		status = StatusDone
		compAt = &b.now
	}
	tid, err := b.s.idGen.New(id.PrefixTask)
	if err != nil {
		return nil, err
	}
	anchor := b.prj.AnchorStartSlot
	t := &Task{
		ID:                         tid,
		TenantID:                   b.rc.TenantID,
		ProjectID:                  b.prj.ID,
		ParentTaskID:               parentID,
		MilestoneID:                milestoneID,
		WBSDepth:                   wbsDepth,
		Title:                      title,
		Description:                desc,
		InternalNote:               cmd.InternalNote,
		Status:                     status,
		Priority:                   prio,
		AssigneeID:                 cmd.AssigneeID,
		AllocationPct:              alloc,
		DurationHalfDays:           dur,
		ConstraintStartSlot:        cStart,
		StartSlot:                  anchor,
		EndSlot:                    anchor,
		LSSlot:                     anchor,
		LFSlot:                     anchor,
		ProgressPct:                pct,
		DeliverableURLs:            cmd.DeliverableURLs,
		CreatedBy:                  b.rc.ActorID,
		CompletedAtMs:              compAt,
		CreatedAtMs:                b.now,
		UpdatedAtMs:                b.now,
		ItemType:                   itemType,
		ActualStartSlot:            cmd.ActualStartSlot,
		ActualEndSlot:              cmd.ActualEndSlot,
		PlannedHoursOverrideTenths: cmd.PlannedHoursOverrideTenths,
	}
	b.tasks = append(b.tasks, t)
	b.byID[tid] = t
	b.isNew[tid] = true
	b.newTasks = append(b.newTasks, t)
	b.markMoved(t)

	if len(sp.Collaborators) > 0 {
		next := make([]TaskCollaborator, 0, len(sp.Collaborators))
		for _, c := range sp.Collaborators {
			next = append(next, TaskCollaborator{UserID: strings.TrimSpace(c.UserID), AllocationPct: c.AllocationPct})
		}
		if err := b.setCollaborators(ctx, t, next); err != nil {
			return nil, err
		}
	}
	return t, nil
}

// applyStatusHops mirrors TransitionTaskStatus for each hop.
func (b *importBatchState) applyStatusHops(t *Task, hops []string, lastPct *int) error {
	for i, hop := range hops {
		if t.IsSummary == 1 {
			return errs.New(CodeSummaryImmutableField, http.StatusUnprocessableEntity, "SUMMARY_STATUS_AUTO_DERIVED", "汇总父任务状态由子任务自动推导，禁止直接变更")
		}
		var pct *int
		if i == len(hops)-1 {
			pct = lastPct
		}
		before := t.Status
		prevStart := t.ActualStartSlot
		prevEnd := t.ActualEndSlot
		if err := applyLeafTaskStatusTransitionWithOverrides(t, hop, pct, "", b.now, &prevStart, &prevEnd); err != nil {
			return err
		}
		if t.Status != before {
			b.markMoved(t)
		}
		b.dirty[t.ID] = true
	}
	return nil
}

// patchTask mirrors UpdateTask's in-memory field patch.
func (b *importBatchState) patchTask(ctx context.Context, t *Task, cmd UpdateTaskCmd, newMilestoneID *string) error {
	if cmd.DeliverableURLs != nil {
		if err := ValidateDeliverableLinks(*cmd.DeliverableURLs); err != nil {
			return err
		}
	}
	if t.IsSummary == 1 {
		if (cmd.DurationHalfDays != nil && *cmd.DurationHalfDays != t.DurationHalfDays) ||
			(cmd.ConstraintStartSlot != nil && *cmd.ConstraintStartSlot != t.ConstraintStartSlot) {
			return errs.New(CodeSummaryImmutableField, http.StatusUnprocessableEntity, "SUMMARY_DURATION_READONLY", "汇总父任务的工期与起止槽由子任务自动包络计算，不可直接修改")
		}
		if cmd.ProgressPct != nil && *cmd.ProgressPct != t.ProgressPct {
			return errs.New(CodeSummaryImmutableField, http.StatusUnprocessableEntity, "SUMMARY_PROGRESS_READONLY", "汇总父任务的进度由子任务自动加权聚合，不可直接修改")
		}
		if cmd.AssigneeID != nil && *cmd.AssigneeID != nil && **cmd.AssigneeID != "" {
			return errs.New(CodeSummaryImmutableField, http.StatusUnprocessableEntity, "SUMMARY_ASSIGNEE_FORBIDDEN", "汇总父任务禁止指派个人执行人")
		}
	}
	touched := false
	if cmd.Title != nil {
		tl := strings.TrimSpace(*cmd.Title)
		if utf8.RuneCountInString(tl) < 1 || utf8.RuneCountInString(tl) > 200 {
			return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_TASK_TITLE", "任务标题长度须在 1..200 之间")
		}
		t.Title = tl
		touched = true
	}
	if cmd.Description != nil {
		desc := strings.TrimSpace(*cmd.Description)
		if utf8.RuneCountInString(desc) > 4000 || containsUnsafeMultilineChars(desc) {
			return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_FIELD_RANGE", "任务描述最长 4000 字符且不含非法控制字符")
		}
		t.Description = desc
		touched = true
	}
	if cmd.InternalNote != nil {
		if utf8.RuneCountInString(*cmd.InternalNote) > 2000 || containsUnsafeMultilineChars(*cmd.InternalNote) {
			return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_FIELD_RANGE", "内部备注最长 2000 字符且不含非法控制字符")
		}
		t.InternalNote = *cmd.InternalNote
		touched = true
	}
	if cmd.BlockedReason != nil {
		cleanReason := strings.TrimSpace(*cmd.BlockedReason)
		if utf8.RuneCountInString(cleanReason) > 300 || containsUnsafeMultilineChars(cleanReason) {
			return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_FIELD_RANGE", "阻塞原因最长 300 字符且不含非法控制字符")
		}
		if t.IsSummary == 0 && t.Status == StatusBlocked {
			t.BlockedReason = cleanReason
		} else if cleanReason == "" {
			t.BlockedReason = ""
		}
		touched = true
	}
	if cmd.Priority != nil {
		if PriorityToCode(*cmd.Priority) < 0 {
			return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_PRIORITY", "非法优先级")
		}
		t.Priority = *cmd.Priority
		touched = true
	}
	if cmd.AllocationPct != nil {
		if *cmd.AllocationPct < 10 || *cmd.AllocationPct > 200 {
			return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_FIELD_RANGE", "负载占比须在 10..200% 之间")
		}
		t.AllocationPct = *cmd.AllocationPct
		touched = true
	}
	if cmd.AssigneeID != nil {
		if *cmd.AssigneeID == nil || strings.TrimSpace(**cmd.AssigneeID) == "" {
			t.AssigneeID = nil
		} else {
			cp := strings.TrimSpace(**cmd.AssigneeID)
			if ok, err := b.isMember(ctx, cp); err != nil || !ok {
				return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_ASSIGNEE", "指定的任务负责人不是当前工作空间活跃成员")
			}
			t.AssigneeID = &cp
		}
		touched = true
	}
	switch {
	case newMilestoneID != nil:
		mid := *newMilestoneID
		t.MilestoneID = &mid
		touched = true
	case cmd.MilestoneID != nil:
		if *cmd.MilestoneID == nil || **cmd.MilestoneID == "" {
			t.MilestoneID = nil
		} else {
			mid := **cmd.MilestoneID
			if !b.milestoneIDs[mid] {
				return errs.New(CodeCrossProjectReference, http.StatusUnprocessableEntity, "FOREIGN_ENTITY_PROJECT_MISMATCH", "关联里程碑不属于当前项目")
			}
			t.MilestoneID = &mid
		}
		touched = true
	}
	if cmd.DeliverableURLs != nil {
		t.DeliverableURLs = *cmd.DeliverableURLs
		touched = true
	}
	if cmd.DurationHalfDays != nil {
		if *cmd.DurationHalfDays < 0 || *cmd.DurationHalfDays > 1460 {
			return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_FIELD_RANGE", "工期越界")
		}
		t.DurationHalfDays = *cmd.DurationHalfDays
		touched = true
	}
	if cmd.ConstraintStartSlot != nil {
		if *cmd.ConstraintStartSlot < -1 || *cmd.ConstraintStartSlot >= cpm.MaxSlots {
			return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_FIELD_RANGE", "约束起始槽越界")
		}
		t.ConstraintStartSlot = *cmd.ConstraintStartSlot
		touched = true
	}
	if cmd.ItemType != nil {
		if err := validateItemType(*cmd.ItemType); err != nil {
			return err
		}
		t.ItemType = *cmd.ItemType
		touched = true
	}
	if cmd.ActualStartSlot != nil || cmd.ActualEndSlot != nil {
		if cmd.ActualStartSlot != nil {
			t.ActualStartSlot = *cmd.ActualStartSlot
		}
		if cmd.ActualEndSlot != nil {
			t.ActualEndSlot = *cmd.ActualEndSlot
		}
		if err := validateActualSlots(t.ActualStartSlot, t.ActualEndSlot); err != nil {
			return err
		}
		touched = true
	}
	if cmd.PlannedHoursOverrideTenths != nil {
		if err := validatePlannedHoursTenths(*cmd.PlannedHoursOverrideTenths); err != nil {
			return err
		}
		t.PlannedHoursOverrideTenths = *cmd.PlannedHoursOverrideTenths
		touched = true
	}

	// Collaborators: explicit replacement, or implicit removal of a collaborator promoted to assignee.
	if cmd.Collaborators != nil || (cmd.AssigneeID != nil && t.AssigneeID != nil) {
		var next []TaskCollaborator
		if cmd.Collaborators != nil {
			next = make([]TaskCollaborator, 0, len(*cmd.Collaborators))
			for _, c := range *cmd.Collaborators {
				next = append(next, TaskCollaborator{UserID: strings.TrimSpace(c.UserID), AllocationPct: c.AllocationPct})
			}
		} else {
			next = slices.DeleteFunc(slices.Clone(b.collabs[t.ID]), func(c TaskCollaborator) bool { return c.UserID == *t.AssigneeID })
			if next == nil {
				next = []TaskCollaborator{}
			}
		}
		if err := b.setCollaborators(ctx, t, next); err != nil {
			return err
		}
	}

	if cmd.ProgressPct != nil {
		p := *cmd.ProgressPct
		if p < 0 || p > 100 {
			return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_FIELD_RANGE", "进度须在 0..100 之间")
		}
		t.ProgressPct = p
		// Auto-advance leaf task to done when progress_pct == 100 (D02 §3.4).
		if p == 100 && t.Status != StatusDone && t.Status != StatusCancelled && t.Status != StatusBlocked {
			t.Status = StatusDone
			t.CompletedAtMs = &b.now
			t.BlockedReason = ""
			b.markMoved(t)
		}
		touched = true
	}
	if touched {
		b.dirty[t.ID] = true
	}
	return nil
}

// updateTask applies status hops and the field patch to an existing task in UpdateTask/TransitionTaskStatus order.
func (b *importBatchState) updateTask(ctx context.Context, sp ImportTaskSpec, newMilestoneID *string) (*Task, error) {
	t, ok := b.byID[sp.ExistingTaskID]
	if !ok || b.isNew[sp.ExistingTaskID] {
		return nil, errs.New(CodeProjectNotFound, http.StatusNotFound, "TASK_NOT_FOUND", "任务不存在")
	}
	origStatus := t.Status
	target := strings.TrimSpace(sp.TargetStatus)
	pendingHops := target != "" && target != origStatus
	if pendingHops && origStatus == StatusDone {
		if err := b.applyStatusHops(t, importStatusPath(origStatus, target), nil); err != nil {
			return nil, err
		}
		pendingHops = false
	}
	if err := b.patchTask(ctx, t, sp.Update, newMilestoneID); err != nil {
		return nil, err
	}
	if pendingHops {
		if err := b.applyStatusHops(t, importStatusPath(origStatus, target), sp.TargetProgressPct); err != nil {
			return nil, err
		}
	}
	return t, nil
}

// appendKeys gives `appended` keys after the last of `members` (both in final order) by linear tail stepping,
// exactly like one-by-one appends. When a key would exceed MaxSortKeySoftLimit the whole group is rebalanced
// to uniform keys, and the members whose key changed are returned.
func appendKeys(members, appended []*Task, key func(*Task) *string) ([]*Task, error) {
	if len(appended) == 0 {
		return nil, nil
	}
	curr := ""
	if len(members) > 0 {
		curr = *key(members[len(members)-1])
	}
	next := make([]string, len(appended))
	overflow := false
	for i := range appended {
		k, err := GenerateKeyBetween(curr, "")
		if err != nil {
			return nil, err
		}
		curr = k
		next[i] = k
		overflow = overflow || len(k) > MaxSortKeySoftLimit
	}
	if !overflow {
		for i, t := range appended {
			*key(t) = next[i]
		}
		return nil, nil
	}
	all := make([]*Task, 0, len(members)+len(appended))
	all = append(all, members...)
	all = append(all, appended...)
	uniform := GenerateBulkUniformKeys(len(all))
	var patched []*Task
	for i, t := range all {
		if *key(t) == uniform[i] {
			continue
		}
		*key(t) = uniform[i]
		if i < len(members) {
			patched = append(patched, t)
		}
	}
	return patched, nil
}

func byKeyThenID(key func(*Task) *string) func(a, b *Task) int {
	return func(a, b *Task) int {
		if c := strings.Compare(*key(a), *key(b)); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	}
}

// assignKeys sets sibling keys for created tasks and kanban keys for every task appended to a column.
func (b *importBatchState) assignKeys() ([]SiblingKeyPatch, error) {
	sortKey := func(t *Task) *string { return &t.SortKey }
	kanbanKey := func(t *Task) *string { return &t.KanbanSortKey }

	parentOf := func(t *Task) string {
		if t.ParentTaskID == nil {
			return ""
		}
		return *t.ParentTaskID
	}
	newByParent := make(map[string][]*Task)
	var parentOrder []string
	for _, t := range b.newTasks {
		p := parentOf(t)
		if _, seen := newByParent[p]; !seen {
			parentOrder = append(parentOrder, p)
		}
		newByParent[p] = append(newByParent[p], t)
	}
	existingByParent := make(map[string][]*Task)
	for _, t := range b.tasks {
		if b.isNew[t.ID] {
			continue
		}
		if _, wanted := newByParent[parentOf(t)]; wanted {
			existingByParent[parentOf(t)] = append(existingByParent[parentOf(t)], t)
		}
	}
	var sibPatches []SiblingKeyPatch
	for _, p := range parentOrder {
		members := existingByParent[p]
		slices.SortFunc(members, byKeyThenID(sortKey))
		patched, err := appendKeys(members, newByParent[p], sortKey)
		if err != nil {
			return nil, err
		}
		for _, t := range patched {
			sibPatches = append(sibPatches, SiblingKeyPatch{TaskID: t.ID, NewSortKey: t.SortKey})
		}
	}

	movedByStatus := make(map[string][]*Task)
	membersByStatus := make(map[string][]*Task)
	for _, t := range b.tasks {
		if _, moved := b.moveSeq[t.ID]; moved {
			movedByStatus[t.Status] = append(movedByStatus[t.Status], t)
		}
	}
	for _, t := range b.tasks {
		if _, moved := b.moveSeq[t.ID]; !moved {
			if _, wanted := movedByStatus[t.Status]; wanted {
				membersByStatus[t.Status] = append(membersByStatus[t.Status], t)
			}
		}
	}
	statuses := make([]string, 0, len(movedByStatus))
	for st := range movedByStatus {
		statuses = append(statuses, st)
	}
	slices.Sort(statuses)
	for _, st := range statuses {
		appended := movedByStatus[st]
		slices.SortFunc(appended, func(x, y *Task) int { return b.moveSeq[x.ID] - b.moveSeq[y.ID] })
		members := membersByStatus[st]
		slices.SortFunc(members, byKeyThenID(kanbanKey))
		patched, err := appendKeys(members, appended, kanbanKey)
		if err != nil {
			return nil, err
		}
		for _, t := range patched {
			b.dirty[t.ID] = true
		}
	}
	return sibPatches, nil
}

// ApplyImportBatch commits an import plan with one task load, one CPM recompute and one rev bump.
// It joins the caller's transaction when ctx carries one (the interop service verifies the confirm token
// and appends the audit entry in that same transaction).
func (s *DomainService) ApplyImportBatch(ctx context.Context, rc reqctx.RequestContext, cmd ImportBatchCmd) (*ImportBatchResult, error) {
	if _, err := s.requireProjectPerm(ctx, rc, cmd.ProjectID, "task:write"); err != nil {
		return nil, err
	}
	for _, m := range cmd.NewMilestones {
		name := strings.TrimSpace(m.Name)
		if utf8.RuneCountInString(name) < 1 || utf8.RuneCountInString(name) > 120 || containsControlOrBidi(name) {
			return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_MILESTONE_NAME", "里程碑名称长度须在 1..120 之间且不含非法控制字符")
		}
		if m.TargetSlot < 0 || m.TargetSlot > cpm.MaxSlots {
			return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_FIELD_RANGE", "目标槽位越界")
		}
	}

	var out *ImportBatchResult
	err := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		prj, err := s.loadProjectInTx(txCtx, tx, rc.TenantID, cmd.ProjectID)
		if err != nil {
			return err
		}
		if err := requireProjectWritable(prj, "导入任务"); err != nil {
			return err
		}
		if prj.Rev != cmd.BaseRev {
			return errs.NewRetryable(CodeRevConflict, http.StatusConflict, "IMPORT_BASE_REV_STALE", "项目在导入预览之后已被修改，请重新预览后再导入").
				WithDetail("currentRev", prj.Rev)
		}
		createCount := 0
		for _, sp := range cmd.Tasks {
			if sp.ExistingTaskID == "" {
				createCount++
			}
		}
		if createCount > 0 {
			if err := s.quotaGuard.CheckAllowance(txCtx, tx, ext.CheckReq{
				TenantID:        rc.TenantID,
				WorkspaceID:     prj.WorkspaceID,
				ProjectID:       prj.ID,
				Item:            ext.QuotaTasksPerProject,
				Delta:           createCount,
				CurrentOverride: -1,
			}); err != nil {
				return err
			}
		}

		tasks, err := s.loadTasksInTx(txCtx, tx, rc.TenantID, prj.ID)
		if err != nil {
			return err
		}
		deps, err := s.loadDepsInTx(txCtx, tx, rc.TenantID, prj.ID)
		if err != nil {
			return err
		}
		milestones, err := s.loadMilestonesInTx(txCtx, tx, rc.TenantID, prj.ID)
		if err != nil {
			return err
		}
		collabs, err := loadProjectCollaborators(txCtx, tx, rc.TenantID, prj.ID)
		if err != nil {
			return err
		}
		b := &importBatchState{
			s: s, rc: rc, tx: tx, prj: prj, now: s.nowMs(),
			tasks:        tasks,
			byID:         indexTasksByID(tasks),
			isNew:        make(map[string]bool, len(cmd.Tasks)),
			origKey:      make(map[string][2]string, len(tasks)),
			moveSeq:      make(map[string]int, len(cmd.Tasks)),
			dirty:        make(map[string]bool),
			memberOK:     make(map[string]bool),
			milestoneIDs: make(map[string]bool, len(milestones)+len(cmd.NewMilestones)),
			collabs:      collabs,
		}
		for _, t := range tasks {
			b.origKey[t.ID] = [2]string{t.Status, t.KanbanSortKey}
		}
		maxMlsKey := ""
		for _, m := range milestones {
			b.milestoneIDs[m.ID] = true
			maxMlsKey = max(maxMlsKey, m.SortKey)
		}

		// 1. Milestones first: tasks reference them through a foreign key.
		evalSlot := s.currentEvalSlot()
		for _, spec := range cmd.NewMilestones {
			sortKey, err := GenerateKeyBetween(maxMlsKey, "")
			if err != nil {
				return err
			}
			maxMlsKey = sortKey
			mid, err := s.idGen.New(id.PrefixMilestone)
			if err != nil {
				return err
			}
			m := &Milestone{
				ID:            mid,
				TenantID:      rc.TenantID,
				ProjectID:     prj.ID,
				Name:          strings.TrimSpace(spec.Name),
				TargetSlot:    spec.TargetSlot,
				PredictedSlot: spec.TargetSlot,
				Status:        MilestoneUpcoming,
				SortKey:       sortKey,
				CreatedAtMs:   b.now,
				UpdatedAtMs:   b.now,
			}
			RecomputeMilestones([]*Milestone{m}, nil, evalSlot)
			if err := insertMilestoneRowInTx(txCtx, tx, m); err != nil {
				return err
			}
			b.milestoneIDs[mid] = true
			b.newMilestones = append(b.newMilestones, m)
		}

		// 2. Apply every task row to the in-memory image.
		taskIDs := make([]string, len(cmd.Tasks))
		for i, sp := range cmd.Tasks {
			var newMlsID *string
			if sp.NewMilestoneIndex >= 0 {
				if sp.NewMilestoneIndex >= len(b.newMilestones) {
					return atImportTask(i, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_IMPORT_MILESTONE_REF", "导入行引用了不存在的新里程碑"))
				}
				newMlsID = &b.newMilestones[sp.NewMilestoneIndex].ID
			}
			var t *Task
			if sp.ExistingTaskID == "" {
				parentID := sp.Create.ParentTaskID
				if sp.ParentIndex >= 0 {
					if sp.ParentIndex >= i {
						return atImportTask(i, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_IMPORT_PARENT_REF", "导入行的父任务必须出现在该行之前"))
					}
					parentID = &taskIDs[sp.ParentIndex]
				}
				milestoneID := sp.Create.MilestoneID
				if newMlsID != nil {
					milestoneID = newMlsID
				}
				t, err = b.createTask(txCtx, sp, parentID, milestoneID)
			} else {
				t, err = b.updateTask(txCtx, sp, newMlsID)
			}
			if err != nil {
				return atImportTask(i, err)
			}
			taskIDs[i] = t.ID
			if len(sp.CustomFields) > 0 {
				b.customWrites = append(b.customWrites, importCustomWrite{idx: i, taskID: t.ID, values: sp.CustomFields})
			}
		}

		// 3. Dependencies: re-type existing pairs, link new ones.
		depByPair := make(map[[2]string]*cpm.DependencyEdge, len(deps)+len(cmd.Deps))
		for i := range deps {
			depByPair[[2]string{deps[i].PredTaskID, deps[i].SuccTaskID}] = &deps[i]
		}
		var depUpdates, depInserts []*cpm.DependencyEdge
		queued := make(map[*cpm.DependencyEdge]bool)
		for _, d := range cmd.Deps {
			predID := d.PredTaskID
			if d.PredIndex >= 0 {
				predID = taskIDs[d.PredIndex]
			}
			succID := taskIDs[d.SuccIndex]
			if predID == succID {
				return errs.New(cpm.CodeSelfDependency, http.StatusUnprocessableEntity, "TASK_CANNOT_DEPEND_ON_SELF", "任务不能依赖自身")
			}
			if d.LagHalfDays < -1460 || d.LagHalfDays > 1460 {
				return errs.New(cpm.CodeInvalidLagRange, http.StatusUnprocessableEntity, "LAG_OUT_OF_BOUNDS_1460", "依赖延隔超出 [-1460, 1460] 范围")
			}
			if b.byID[predID] == nil || b.byID[succID] == nil {
				return errs.New(cpm.CodeCrossProjectDependency, http.StatusUnprocessableEntity, "DEPENDENCY_ENDPOINTS_PROJECT_MISMATCH", "依赖边两端任务必须同属当前项目")
			}
			depType := d.DepType
			if depType == "" {
				depType = cpm.DepFS
			}
			pair := [2]string{predID, succID}
			if ex, ok := depByPair[pair]; ok {
				if ex.Type != depType || ex.LagHalfDays != d.LagHalfDays {
					ex.Type, ex.LagHalfDays = depType, d.LagHalfDays
					if !queued[ex] {
						queued[ex] = true
						depUpdates = append(depUpdates, ex)
					}
				}
				continue
			}
			depID, err := s.idGen.New(id.PrefixDep)
			if err != nil {
				return err
			}
			edge := &cpm.DependencyEdge{ID: depID, PredTaskID: predID, SuccTaskID: succID, Type: depType, LagHalfDays: d.LagHalfDays}
			depByPair[pair] = edge
			queued[edge] = true
			depInserts = append(depInserts, edge)
		}

		// 4. Custom fields are validated in full before anything is flushed.
		var settingsJSON string
		if len(b.customWrites) > 0 {
			if settingsJSON, err = buildImportedCustomValues(prj.SettingsJSON, b.customWrites); err != nil {
				return err
			}
		}

		// 5. Flush: keys, existing rows, new rows, members, dependencies, settings, then one recompute.
		sibPatches, err := b.assignKeys()
		if err != nil {
			return err
		}
		var rewrite []*Task
		for _, t := range b.tasks {
			if b.dirty[t.ID] && !b.isNew[t.ID] {
				rewrite = append(rewrite, t)
			}
		}
		// Park every re-keyed row on a unique temporary key so the final writes cannot collide on
		// (project, status, kanban_sort_key).
		for _, t := range rewrite {
			if b.origKey[t.ID] != [2]string{t.Status, t.KanbanSortKey} {
				if _, err := tx.ExecContext(txCtx, `UPDATE phg_tasks SET kanban_sort_key = ? WHERE tenant_id = ? AND project_id = ? AND id = ?`,
					"~"+t.ID, rc.TenantID, prj.ID, t.ID); err != nil {
					return err
				}
			}
		}
		if err := applySiblingRebalanceInTx(txCtx, tx, rc.TenantID, prj.ID, sibPatches, b.now); err != nil {
			return err
		}
		for _, t := range rewrite {
			t.UpdatedAtMs = b.now
			if err := updateTaskEditableColsInTx(txCtx, tx, t); err != nil {
				return err
			}
		}
		for _, t := range b.newTasks {
			if err := insertTaskRowInTx(txCtx, tx, t); err != nil {
				return err
			}
		}
		for _, w := range b.collabWrites {
			if err := writeTaskCollaboratorsInTx(txCtx, tx, rc.TenantID, prj.ID, w.taskID, w.before, w.after, b.now); err != nil {
				return err
			}
		}
		for _, d := range depUpdates {
			if _, err := tx.ExecContext(txCtx,
				`UPDATE phg_dependencies SET dep_type = ?, lag_half_days = ?, updated_at_ms = ? WHERE tenant_id = ? AND project_id = ? AND id = ?`,
				string(d.Type), d.LagHalfDays, b.now, rc.TenantID, prj.ID, d.ID); err != nil {
				return err
			}
		}
		for _, d := range depInserts {
			if err := insertDepRowInTx(txCtx, tx, rc.TenantID, prj.ID, *d, b.now); err != nil {
				return err
			}
		}
		if settingsJSON != "" {
			if _, err := tx.ExecContext(txCtx, `UPDATE phg_projects SET settings_json = ?, updated_at_ms = ? WHERE tenant_id = ? AND id = ?`,
				settingsJSON, b.now, rc.TenantID, prj.ID); err != nil {
				return err
			}
		}
		cal, _, err := s.loadCompiledCalendarInTx(txCtx, tx, rc.TenantID, prj.CalendarID)
		if err != nil {
			return err
		}
		mut, err := s.recomputeAndPersistInTx(txCtx, tx, rc.TenantID, prj.ID, cal, nil)
		if err != nil {
			return err
		}
		if s.crossDepChecker != nil && len(depInserts) > 0 {
			inserted := make([]cpm.DependencyEdge, len(depInserts))
			for i, d := range depInserts {
				inserted[i] = *d
			}
			if err := s.checkCrossDepCyclesInTx(txCtx, tx, rc.TenantID, prj, inserted); err != nil {
				return err
			}
		}

		res := &ImportBatchResult{
			NewRev:            mut.NewRev,
			ProjectStartSlot:  mut.ProjectStartSlot,
			ProjectEndSlot:    mut.ProjectEndSlot,
			CriticalTaskCount: len(mut.CriticalTaskIDs),
			TaskIDs:           taskIDs,
			AppliedDepCount:   len(depUpdates) + len(depInserts),
		}
		for _, t := range b.newTasks {
			res.CreatedTaskIDs = append(res.CreatedTaskIDs, t.ID)
		}
		for _, m := range b.newMilestones {
			res.CreatedMilestoneIDs = append(res.CreatedMilestoneIDs, m.ID)
		}
		out = res
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// buildImportedCustomValues merges the batch's custom cells into settings_json with UpdateTaskCustomFields rules.
func buildImportedCustomValues(settingsJSON string, writes []importCustomWrite) (string, error) {
	wl := ProjectSettingsWhitelist(settingsJSON)
	colTypes := make(map[string]WBSCustomColumnDef)
	if wl.WBSTable != nil {
		for _, col := range wl.WBSTable.CustomColumns {
			colTypes[col.ID] = col
		}
	}
	var rawMap map[string]any
	_ = json.Unmarshal([]byte(settingsJSON), &rawMap)
	if rawMap == nil {
		rawMap = make(map[string]any)
	}
	allVals := make(map[string]map[string]string, len(wl.WBSCustomValues)+len(writes))
	for tid, m := range wl.WBSCustomValues {
		cp := make(map[string]string, len(m))
		for k, v := range m {
			cp[k] = v
		}
		allVals[tid] = cp
	}
	for _, w := range writes {
		if len(w.values) > 20 {
			return "", atImportTask(w.idx, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_CUSTOM_FIELD_BATCH", "单次须更新 1..20 个自定义字段"))
		}
		row := allVals[w.taskID]
		if row == nil {
			row = make(map[string]string)
		}
		for cid, rawVal := range w.values {
			colDef, ok := colTypes[cid]
			if !ok {
				return "", atImportTask(w.idx, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "UNKNOWN_CUSTOM_COLUMN", "自定义列不存在: "+cid))
			}
			val := strings.TrimSpace(rawVal)
			if val == "" {
				delete(row, cid)
				continue
			}
			if err := ValidateWBSCustomValue(colDef, val); err != nil {
				return "", atImportTask(w.idx, err)
			}
			row[cid] = val
		}
		if len(row) == 0 {
			delete(allVals, w.taskID)
		} else {
			allVals[w.taskID] = row
		}
	}
	if len(allVals) == 0 {
		delete(rawMap, "wbsCustomValues")
	} else {
		rawMap["wbsCustomValues"] = allVals
	}
	raw, err := json.Marshal(rawMap)
	if err != nil {
		return "", err
	}
	if len(raw) > 256*1024 {
		return "", errs.New(CodeInvalidInput, http.StatusRequestEntityTooLarge, "WBS_SETTINGS_TOO_LARGE", "项目 WBS 自定义字段数据超过安全容量上限")
	}
	return string(raw), nil
}
