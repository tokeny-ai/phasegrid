package ai

import (
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/tokeny-ai/phasegrid/internal/domain/cpm"
	"github.com/tokeny-ai/phasegrid/internal/domain/project"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
)

// A project draft is an in-memory copy of a project that AI edits. Every edit is validated against
// the same rules the project service enforces and recorded as a ProposalOp; nothing is written to
// the project. The ops become one proposal, and ConfirmProposal replays them through the project
// service in one transaction once a human confirms (D06: the AI never writes tasks directly).

// Proposal op names.
const (
	OpAddTask    = "add_task"
	OpUpdateTask = "update_task"
	OpSetStatus  = "set_status"
	OpMoveTask   = "move_task"
	OpDeleteTask = "delete_task"
	OpLinkDep    = "link_dep"
	OpUpdateDep  = "update_dep"
	OpUnlinkDep  = "unlink_dep"
)

const (
	// maxDraftOps keeps one proposal reviewable and its payload inside a MySQL TEXT column.
	maxDraftOps    = 400
	tempTaskPrefix = "new_"
	tempDepPrefix  = "newdep_"
	maxWBSDepth    = 5
	maxDurHalfDays = 1460
	maxLagHalfDays = 1460
)

// ProposalOp is one staged change. Task and dependency ids are real ids or temp ids of objects the
// same proposal creates ("new_3", "newdep_2"); ConfirmProposal maps temp ids to the created ids.
type ProposalOp struct {
	Op string `json:"op"`

	TaskID   string `json:"taskId,omitempty"`   // add_task: temp id of the new task; others: target task
	ParentID string `json:"parentId,omitempty"` // add_task / move_task: parent ("" = top level)
	AfterID  string `json:"afterId,omitempty"`  // move_task: place right after this sibling ("" = last)

	Title            *string `json:"title,omitempty"`
	Description      *string `json:"description,omitempty"`
	InternalNote     *string `json:"internalNote,omitempty"`
	DurationHalfDays *int    `json:"durationHalfDays,omitempty"`
	Priority         string  `json:"priority,omitempty"`
	AssigneeID       *string `json:"assigneeId,omitempty"`  // "" clears
	MilestoneID      *string `json:"milestoneId,omitempty"` // "" clears
	Status           string  `json:"status,omitempty"`
	ProgressPct      *int    `json:"progressPct,omitempty"`
	// PinStartSlot anchors a new task's start (set by the server for one-shot plans only; the model
	// never supplies calendar positions).
	PinStartSlot *int `json:"pinStartSlot,omitempty"`
	// DeleteOrder is the deleted subtree, deepest first, so each step deletes a single leaf.
	DeleteOrder []string `json:"deleteOrder,omitempty"`

	DepID       string `json:"depId,omitempty"`
	PredID      string `json:"predId,omitempty"`
	SuccID      string `json:"succId,omitempty"`
	DepType     string `json:"depType,omitempty"`
	LagHalfDays *int   `json:"lagHalfDays,omitempty"`

	// Summary is the human-readable description shown on the proposal card.
	Summary string `json:"summary"`
}

// ProposalChange is one line of a proposal's change list.
type ProposalChange struct {
	Op      string `json:"op"`
	Summary string `json:"summary"`
}

func changesOf(ops []ProposalOp) []ProposalChange {
	out := make([]ProposalChange, len(ops))
	for i, op := range ops {
		out[i] = ProposalChange{Op: op.Op, Summary: op.Summary}
	}
	return out
}

type draftTask struct {
	ID, ParentID               string
	Title, Description, Note   string
	Status, Priority, ItemType string
	AssigneeID, MilestoneID    string
	Dur, ConstraintStartSlot   int
	ProgressPct, Allocation    int
	PrevStartSlot, PrevEndSlot int
	ActualStartSlot            *int
	ActualEndSlot              *int
	CollaboratorCount          int
	New                        bool
}

type draftDep struct {
	ID, Pred, Succ string
	Type           cpm.DepType
	Lag            int
	New            bool
}

type draftMember struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// draftSchedule is the CPM solution of a draft state.
type draftSchedule struct {
	Start, End int
	ByID       map[string]cpm.SolvedTask
	Order      []string          // pre-order task ids
	WBS        map[string]string // WBS codes ("1.2.3")
}

type projectDraft struct {
	project    project.ProjectDTO
	cal        *cpm.BitsetCalendar
	milestones []project.Milestone
	members    []draftMember
	warnPct    int
	evalSlot   int

	tasks    map[string]*draftTask
	children map[string][]string // parent id ("" = top level) -> ordered child ids
	deps     []*draftDep
	ops      []ProposalOp
	touched  map[string]bool // base tasks changed by ops
	seq      int

	base  *draftSchedule // the project as loaded
	sched *draftSchedule // the current draft; nil after a change until solved
}

func newProjectDraft(agg *project.RoomAggregateState, members []draftMember, evalSlot int) (*projectDraft, error) {
	d := &projectDraft{
		project:    agg.Project,
		cal:        agg.Calendar,
		milestones: agg.Milestones,
		members:    members,
		warnPct:    project.ProjectSettingsWhitelist(agg.Project.SettingsJSON).WarnOverloadPct,
		evalSlot:   evalSlot,
		tasks:      make(map[string]*draftTask, len(agg.Tasks)),
		children:   map[string][]string{},
		touched:    map[string]bool{},
	}
	for _, t := range agg.Tasks { // pre-ordered by the project service
		itemType := t.ItemType
		if itemType == "" {
			itemType = project.ItemTypeTask
		}
		dt := &draftTask{
			ID: t.ID, Title: t.Title, Description: t.Description, Note: t.InternalNote,
			Status: t.Status, Priority: t.Priority, ItemType: itemType, Dur: t.DurationHalfDays,
			ConstraintStartSlot: t.ConstraintStartSlot, ProgressPct: t.ProgressPct, Allocation: t.AllocationPct,
			PrevStartSlot: t.StartSlot, PrevEndSlot: t.EndSlot,
			ActualStartSlot: t.ActualStartSlot, ActualEndSlot: t.ActualEndSlot,
			CollaboratorCount: len(t.Collaborators),
		}
		if t.ParentTaskID != nil {
			dt.ParentID = *t.ParentTaskID
		}
		if t.AssigneeID != nil {
			dt.AssigneeID = *t.AssigneeID
		}
		if t.MilestoneID != nil {
			dt.MilestoneID = *t.MilestoneID
		}
		d.tasks[dt.ID] = dt
	}
	for _, t := range agg.Tasks {
		p := d.tasks[t.ID].ParentID
		if _, ok := d.tasks[p]; !ok {
			p = ""
			d.tasks[t.ID].ParentID = ""
		}
		d.children[p] = append(d.children[p], t.ID)
	}
	for _, e := range agg.Deps {
		if d.tasks[e.PredTaskID] == nil || d.tasks[e.SuccTaskID] == nil {
			continue
		}
		d.deps = append(d.deps, &draftDep{ID: e.ID, Pred: e.PredTaskID, Succ: e.SuccTaskID, Type: e.Type, Lag: e.LagHalfDays})
	}
	base, err := d.solve()
	if err != nil {
		return nil, err
	}
	d.base, d.sched = base, base
	return d, nil
}

// stripInternalNotes clears confidential internal notes from every task in the draft so read-only
// viewer/commenter sessions cannot read them via get_task or run_script.
func (d *projectDraft) stripInternalNotes() {
	for _, t := range d.tasks {
		t.Note = ""
	}
}

// clone copies the mutable state so a failed batch can be discarded.
func (d *projectDraft) clone() *projectDraft {
	c := *d
	c.tasks = make(map[string]*draftTask, len(d.tasks))
	for k, v := range d.tasks {
		cp := *v
		c.tasks[k] = &cp
	}
	c.children = make(map[string][]string, len(d.children))
	for k, v := range d.children {
		c.children[k] = slices.Clone(v)
	}
	c.deps = make([]*draftDep, len(d.deps))
	for i, e := range d.deps {
		cp := *e
		c.deps[i] = &cp
	}
	c.ops = slices.Clone(d.ops)
	c.touched = make(map[string]bool, len(d.touched))
	for k, v := range d.touched {
		c.touched[k] = v
	}
	return &c
}

func (d *projectDraft) isSummary(id string) bool { return len(d.children[id]) > 0 }

func (d *projectDraft) depth(id string) int {
	n := 0
	for cur := id; cur != ""; cur = d.tasks[cur].ParentID {
		n++
		if n > maxWBSDepth+1 {
			break
		}
	}
	return n
}

// subtreeHeight is 1 for a leaf.
func (d *projectDraft) subtreeHeight(id string) int {
	h := 0
	for _, c := range d.children[id] {
		h = max(h, d.subtreeHeight(c))
	}
	return h + 1
}

func (d *projectDraft) isAncestor(anc, id string) bool {
	for cur := d.tasks[id].ParentID; cur != ""; cur = d.tasks[cur].ParentID {
		if cur == anc {
			return true
		}
	}
	return false
}

func (d *projectDraft) preorder() []string {
	out := make([]string, 0, len(d.tasks))
	var walk func(p string)
	walk = func(p string) {
		for _, c := range d.children[p] {
			out = append(out, c)
			walk(c)
		}
	}
	walk("")
	return out
}

// solve runs CPM on the draft.
func (d *projectDraft) solve() (*draftSchedule, error) {
	order := d.preorder()
	idx := make(map[string]int, len(order))
	for i, id := range order {
		idx[id] = i
	}
	in := make([]cpm.TaskNodeInput, len(order))
	for i, id := range order {
		t := d.tasks[id]
		p := -1
		if t.ParentID != "" {
			p = idx[t.ParentID]
		}
		in[i] = cpm.TaskNodeInput{
			ID: id, ParentIdx: p, Status: t.Status, DurationHalfDays: t.Dur,
			ConstraintStartSlot: t.ConstraintStartSlot, PrevStartSlot: t.PrevStartSlot, PrevEndSlot: t.PrevEndSlot,
		}
	}
	deps := make([]cpm.DependencyEdgeInput, len(d.deps))
	for i, e := range d.deps {
		deps[i] = cpm.DependencyEdgeInput{ID: e.ID, PredIdx: idx[e.Pred], SuccIdx: idx[e.Succ], Type: e.Type, LagHalfDays: e.Lag}
	}
	res, err := cpm.ValidateAndSolve(cpm.SolverInput{Calendar: d.cal, AnchorStartSlot: d.project.AnchorStartSlot, Tasks: in, Deps: deps})
	if err != nil {
		return nil, err
	}
	s := &draftSchedule{Start: res.ProjectStartSlot, End: res.ProjectEndSlot, ByID: make(map[string]cpm.SolvedTask, len(res.Tasks)), Order: order, WBS: make(map[string]string, len(order))}
	for _, st := range res.Tasks {
		s.ByID[st.ID] = st
	}
	var number func(p, prefix string)
	number = func(p, prefix string) {
		for i, c := range d.children[p] {
			code := prefix + strconv.Itoa(i+1)
			s.WBS[c] = code
			number(c, code+".")
		}
	}
	number("", "")
	return s, nil
}

// schedule returns the solution of the current draft.
func (d *projectDraft) schedule() (*draftSchedule, error) {
	if d.sched != nil {
		return d.sched, nil
	}
	s, err := d.solve()
	if err != nil {
		return nil, err
	}
	d.sched = s
	return s, nil
}

// applyBatch applies ops all-or-nothing: on any error d is unchanged. The draft must still solve
// (no dependency cycles, valid summary links) after the batch.
func (d *projectDraft) applyBatch(ops []ProposalOp) ([]ProposalOp, error) {
	if len(d.ops)+len(ops) > maxDraftOps {
		return nil, fmt.Errorf("one proposal holds at most %d changes; propose what you have or discard_changes first", maxDraftOps)
	}
	c := d.clone()
	applied := make([]ProposalOp, 0, len(ops))
	for i, op := range ops {
		rec, err := c.apply(op)
		if err != nil {
			if len(ops) > 1 {
				return nil, fmt.Errorf("change %d (%s): %w; nothing in this call was applied", i+1, op.Op, err)
			}
			return nil, err
		}
		applied = append(applied, rec)
	}
	c.sched = nil
	if _, err := c.schedule(); err != nil {
		return nil, fmt.Errorf("the schedule would be invalid, nothing in this call was applied: %s", solverMessage(err))
	}
	*d = *c
	return applied, nil
}

func solverMessage(err error) string {
	if se, ok := err.(*cpm.SolverError); ok {
		msg := se.Message
		if len(se.CyclePath) > 0 {
			msg += "（环路：" + strings.Join(se.CyclePath, " → ") + "）"
		}
		return msg
	}
	return err.Error()
}

func (d *projectDraft) nextTempID(prefix string) string {
	for {
		d.seq++
		id := prefix + strconv.Itoa(d.seq)
		if d.tasks[id] == nil && d.depByID(id) == nil {
			return id
		}
	}
}

func (d *projectDraft) depByID(id string) *draftDep {
	for _, e := range d.deps {
		if e.ID == id {
			return e
		}
	}
	return nil
}

func (d *projectDraft) task(id string) (*draftTask, error) {
	if t := d.tasks[strings.TrimSpace(id)]; t != nil {
		return t, nil
	}
	return nil, fmt.Errorf("task %q does not exist in the project (use ids from list_tasks or ids returned by add_tasks)", id)
}

func (d *projectDraft) memberName(id string) string {
	for _, m := range d.members {
		if m.ID == id {
			return m.Name
		}
	}
	return ""
}

// resolveAssignee accepts a member id or a (unique) display name; "" clears.
func (d *projectDraft) resolveAssignee(hint string) (string, error) {
	hint = strings.TrimSpace(hint)
	if hint == "" {
		return "", nil
	}
	var byName []draftMember
	for _, m := range d.members {
		if m.ID == hint {
			return m.ID, nil
		}
		if strings.EqualFold(m.Name, hint) {
			byName = append(byName, m)
		}
	}
	if len(byName) == 1 {
		return byName[0].ID, nil
	}
	names := make([]string, len(d.members))
	for i, m := range d.members {
		names[i] = m.Name
	}
	if len(byName) > 1 {
		return "", fmt.Errorf("assignee %q matches several members; use the member id", hint)
	}
	return "", fmt.Errorf("assignee %q is not a member of this workspace; members: %s", hint, strings.Join(names, ", "))
}

func (d *projectDraft) milestoneName(id string) string {
	for _, m := range d.milestones {
		if m.ID == id {
			return m.Name
		}
	}
	return ""
}

func validText(s string, maxRunes int, multiline bool) error {
	if utf8.RuneCountInString(s) > maxRunes {
		return fmt.Errorf("text longer than %d characters", maxRunes)
	}
	for _, r := range s {
		if (r < 0x20 && !(multiline && (r == '\n' || r == '\r' || r == '\t'))) || r == 0x7F ||
			r == 0x200E || r == 0x200F || r == 0x061C || (r >= 0x202A && r <= 0x202E) || (r >= 0x2066 && r <= 0x2069) {
			return fmt.Errorf("text contains control characters")
		}
	}
	return nil
}

func validTitle(title string) (string, error) {
	t := strings.TrimSpace(title)
	if n := utf8.RuneCountInString(t); n < 1 || n > 200 {
		return "", fmt.Errorf("task title must be 1..200 characters")
	}
	return t, validText(t, 200, false)
}

func validPriority(p string) error {
	if project.PriorityToCode(p) < 0 {
		return fmt.Errorf("priority must be one of low, medium, high, urgent")
	}
	return nil
}

func validDuration(v int) error {
	if v < 0 || v > maxDurHalfDays {
		return fmt.Errorf("durationHalfDays must be 0..%d", maxDurHalfDays)
	}
	return nil
}

// apply validates one op against the draft, applies it and returns it as recorded.
func (d *projectDraft) apply(op ProposalOp) (ProposalOp, error) {
	var err error
	switch op.Op {
	case OpAddTask:
		err = d.addTask(&op)
	case OpUpdateTask:
		err = d.updateTask(&op)
	case OpSetStatus:
		err = d.setStatus(&op)
	case OpMoveTask:
		err = d.moveTask(&op)
	case OpDeleteTask:
		err = d.deleteTask(&op)
	case OpLinkDep:
		err = d.linkDep(&op)
	case OpUpdateDep:
		err = d.updateDep(&op)
	case OpUnlinkDep:
		err = d.unlinkDep(&op)
	default:
		err = fmt.Errorf("unknown change %q", op.Op)
	}
	if err != nil {
		return op, err
	}
	d.ops = append(d.ops, op)
	d.sched = nil
	return op, nil
}

func (d *projectDraft) addTask(op *ProposalOp) error {
	if op.Title == nil {
		return fmt.Errorf("title is required")
	}
	title, err := validTitle(*op.Title)
	if err != nil {
		return err
	}
	op.Title = &title
	parent := strings.TrimSpace(op.ParentID)
	if parent != "" {
		p, err := d.task(parent)
		if err != nil {
			return err
		}
		if d.depth(p.ID) >= maxWBSDepth {
			return fmt.Errorf("the WBS has at most %d levels; 「%s」 is already at level %d", maxWBSDepth, p.Title, maxWBSDepth)
		}
	}
	op.ParentID = parent
	dur := 2
	if op.DurationHalfDays != nil {
		dur = *op.DurationHalfDays
	}
	if err := validDuration(dur); err != nil {
		return err
	}
	op.DurationHalfDays = &dur
	if op.Priority == "" {
		op.Priority = project.PriorityMedium
	}
	if err := validPriority(op.Priority); err != nil {
		return err
	}
	t := &draftTask{Title: title, ParentID: parent, Status: project.StatusTodo, Priority: op.Priority, Dur: dur,
		ConstraintStartSlot: -1, Allocation: 100, New: true}
	if op.AssigneeID != nil {
		a, err := d.resolveAssignee(*op.AssigneeID)
		if err != nil {
			return err
		}
		t.AssigneeID = a
		op.AssigneeID = &a
	}
	if op.MilestoneID != nil {
		if *op.MilestoneID != "" && d.milestoneName(*op.MilestoneID) == "" {
			return fmt.Errorf("milestone %q does not exist", *op.MilestoneID)
		}
		t.MilestoneID = *op.MilestoneID
	}
	if op.Description != nil {
		if err := validText(*op.Description, 4000, true); err != nil {
			return fmt.Errorf("description: %w", err)
		}
		t.Description = strings.TrimSpace(*op.Description)
	}
	if op.InternalNote != nil {
		if err := validText(*op.InternalNote, 2000, true); err != nil {
			return fmt.Errorf("notes: %w", err)
		}
		t.Note = *op.InternalNote
	}
	if op.PinStartSlot != nil {
		t.ConstraintStartSlot = *op.PinStartSlot
	}
	id := strings.TrimSpace(op.TaskID)
	if id == "" || d.tasks[id] != nil {
		id = d.nextTempID(tempTaskPrefix)
	}
	t.ID, op.TaskID = id, id
	d.tasks[id] = t
	d.children[parent] = append(d.children[parent], id)
	where := ""
	if parent != "" {
		where = "，归属「" + d.tasks[parent].Title + "」"
	}
	op.Summary = fmt.Sprintf("新增任务「%s」（%s%s）", title, fmtDays(dur), where)
	return nil
}

func (d *projectDraft) updateTask(op *ProposalOp) error {
	t, err := d.task(op.TaskID)
	if err != nil {
		return err
	}
	op.TaskID = t.ID
	summary := d.isSummary(t.ID)
	var parts []string
	oldTitle := t.Title
	if op.Title != nil {
		title, err := validTitle(*op.Title)
		if err != nil {
			return err
		}
		if title != t.Title {
			parts = append(parts, "标题 → 「"+title+"」")
		}
		t.Title, op.Title = title, &title
	}
	if op.DurationHalfDays != nil {
		if summary {
			return fmt.Errorf("「%s」 is a summary task: its duration is the span of its children; change the children instead", t.Title)
		}
		if err := validDuration(*op.DurationHalfDays); err != nil {
			return err
		}
		if *op.DurationHalfDays != t.Dur {
			parts = append(parts, fmt.Sprintf("工期 %s → %s", fmtDays(t.Dur), fmtDays(*op.DurationHalfDays)))
		}
		t.Dur = *op.DurationHalfDays
	}
	if op.Priority != "" {
		if err := validPriority(op.Priority); err != nil {
			return err
		}
		if op.Priority != t.Priority {
			parts = append(parts, "优先级 → "+priorityLabel(op.Priority))
		}
		t.Priority = op.Priority
	}
	if op.AssigneeID != nil {
		a, err := d.resolveAssignee(*op.AssigneeID)
		if err != nil {
			return err
		}
		if summary && a != "" {
			return fmt.Errorf("「%s」 is a summary task and cannot have an assignee; assign its leaf tasks", t.Title)
		}
		if a != t.AssigneeID {
			if a == "" {
				parts = append(parts, "清除负责人")
			} else {
				parts = append(parts, "负责人 → "+d.memberName(a))
			}
		}
		t.AssigneeID, op.AssigneeID = a, &a
	}
	if op.MilestoneID != nil {
		m := strings.TrimSpace(*op.MilestoneID)
		if m != "" && d.milestoneName(m) == "" {
			return fmt.Errorf("milestone %q does not exist", m)
		}
		if m != t.MilestoneID {
			if m == "" {
				parts = append(parts, "取消关联里程碑")
			} else {
				parts = append(parts, "关联里程碑「"+d.milestoneName(m)+"」")
			}
		}
		t.MilestoneID, op.MilestoneID = m, &m
	}
	if op.Description != nil {
		desc := strings.TrimSpace(*op.Description)
		if err := validText(desc, 4000, true); err != nil {
			return fmt.Errorf("description: %w", err)
		}
		if desc != t.Description {
			parts = append(parts, "更新描述")
		}
		t.Description, op.Description = desc, &desc
	}
	if op.InternalNote != nil {
		if err := validText(*op.InternalNote, 2000, true); err != nil {
			return fmt.Errorf("notes: %w", err)
		}
		if *op.InternalNote != t.Note {
			parts = append(parts, "更新内部备注")
		}
		t.Note = *op.InternalNote
	}
	if len(parts) == 0 {
		return fmt.Errorf("nothing to change on 「%s」", t.Title)
	}
	d.touched[t.ID] = !t.New
	op.Summary = fmt.Sprintf("修改「%s」：%s", oldTitle, strings.Join(parts, "，"))
	return nil
}

// allowedStatusMoves mirrors the symmetric leaf task 7-state machine of the project service.
var allowedStatusMoves = map[string][]string{
	project.StatusBacklog:    {project.StatusTodo, project.StatusInProgress, project.StatusDone, project.StatusCancelled},
	project.StatusTodo:       {project.StatusBacklog, project.StatusInProgress, project.StatusBlocked, project.StatusDone, project.StatusCancelled},
	project.StatusInProgress: {project.StatusBacklog, project.StatusTodo, project.StatusInReview, project.StatusBlocked, project.StatusDone, project.StatusCancelled},
	project.StatusInReview:   {project.StatusTodo, project.StatusInProgress, project.StatusBlocked, project.StatusDone, project.StatusCancelled},
	project.StatusBlocked:    {project.StatusTodo, project.StatusInProgress, project.StatusInReview, project.StatusCancelled},
	project.StatusDone:       {project.StatusBacklog, project.StatusTodo, project.StatusInProgress, project.StatusInReview},
	project.StatusCancelled:  {project.StatusBacklog, project.StatusTodo, project.StatusInProgress, project.StatusInReview, project.StatusBlocked},
}

func (d *projectDraft) setStatus(op *ProposalOp) error {
	t, err := d.task(op.TaskID)
	if err != nil {
		return err
	}
	op.TaskID = t.ID
	if d.isSummary(t.ID) {
		return fmt.Errorf("「%s」 is a summary task: its status follows its children", t.Title)
	}
	target := strings.TrimSpace(op.Status)
	if target == "" {
		target = t.Status
	}
	if project.StatusToCode(target) < 0 {
		return fmt.Errorf("status must be one of %s", strings.Join(project.SnapshotStatusEnum, ", "))
	}
	if op.ProgressPct != nil && (*op.ProgressPct < 0 || *op.ProgressPct > 100) {
		return fmt.Errorf("progressPct must be 0..100")
	}
	from := t.Status
	// Promote progressPct == 100 -> StatusDone BEFORE assigning op.Status, unless explicitly reopening from done.
	if op.ProgressPct != nil && *op.ProgressPct == 100 &&
		!(from == project.StatusDone && target != project.StatusDone) &&
		target != project.StatusCancelled && target != project.StatusBlocked &&
		from != project.StatusCancelled && from != project.StatusBlocked {
		target = project.StatusDone
	} else if from == project.StatusDone && target == project.StatusDone && op.ProgressPct != nil && *op.ProgressPct < 100 {
		target = project.StatusInProgress
	}
	if target != from && !slices.Contains(allowedStatusMoves[from], target) {
		return fmt.Errorf("「%s」 cannot move from %s to %s", t.Title, from, target)
	}
	op.Status = target
	pct := t.ProgressPct
	switch {
	case target == project.StatusDone:
		pct = 100
	case from == project.StatusDone && (target == project.StatusInProgress || target == project.StatusInReview) && (op.ProgressPct == nil || *op.ProgressPct >= 100):
		pct = 90
		pCopy := 90
		op.ProgressPct = &pCopy
	case op.ProgressPct != nil && *op.ProgressPct < 100:
		pct = *op.ProgressPct
	case target == project.StatusTodo || target == project.StatusBacklog:
		pct = 0
	case target == project.StatusInProgress && pct == 0:
		pct = 5
	}
	t.Status, t.ProgressPct = target, pct
	d.touched[t.ID] = !t.New
	if from == target {
		op.Summary = fmt.Sprintf("「%s」进度 → %d%%", t.Title, pct)
	} else {
		op.Summary = fmt.Sprintf("「%s」状态 %s → %s（%d%%）", t.Title, statusLabel(from), statusLabel(target), pct)
	}
	return nil
}

func (d *projectDraft) moveTask(op *ProposalOp) error {
	t, err := d.task(op.TaskID)
	if err != nil {
		return err
	}
	op.TaskID = t.ID
	parent := strings.TrimSpace(op.ParentID)
	newDepth := 1
	if parent != "" {
		p, err := d.task(parent)
		if err != nil {
			return err
		}
		if p.ID == t.ID || d.isAncestor(t.ID, p.ID) {
			return fmt.Errorf("cannot move 「%s」 under itself or its own subtask", t.Title)
		}
		newDepth = d.depth(p.ID) + 1
	}
	if newDepth+d.subtreeHeight(t.ID)-1 > maxWBSDepth {
		return fmt.Errorf("after the move the WBS would be deeper than %d levels", maxWBSDepth)
	}
	after := strings.TrimSpace(op.AfterID)
	if after == t.ID {
		after = ""
	}
	if after != "" {
		a, err := d.task(after)
		if err != nil {
			return err
		}
		if a.ParentID != parent {
			return fmt.Errorf("afterId must be a task under the same new parent")
		}
	}
	op.ParentID, op.AfterID = parent, after
	old := t.ParentID
	d.children[old] = slices.DeleteFunc(d.children[old], func(id string) bool { return id == t.ID })
	sibs := d.children[parent]
	pos := len(sibs)
	if after != "" {
		pos = slices.Index(sibs, after) + 1
	}
	d.children[parent] = slices.Insert(sibs, pos, t.ID)
	t.ParentID = parent
	d.touched[t.ID] = !t.New
	dest := "顶层"
	if parent != "" {
		dest = "「" + d.tasks[parent].Title + "」下"
	}
	op.Summary = fmt.Sprintf("移动「%s」到%s", t.Title, dest)
	if after != "" {
		op.Summary += "，排在「" + d.tasks[after].Title + "」之后"
	}
	return nil
}

func (d *projectDraft) deleteTask(op *ProposalOp) error {
	t, err := d.task(op.TaskID)
	if err != nil {
		return err
	}
	op.TaskID = t.ID
	var sub []string
	var walk func(id string)
	walk = func(id string) { // post-order: children before their parent
		for _, c := range d.children[id] {
			walk(c)
		}
		sub = append(sub, id)
	}
	walk(t.ID)
	gone := make(map[string]bool, len(sub))
	for _, id := range sub {
		gone[id] = true
		delete(d.children, id)
		delete(d.tasks, id)
		delete(d.touched, id)
	}
	d.children[t.ParentID] = slices.DeleteFunc(d.children[t.ParentID], func(id string) bool { return id == t.ID })
	d.deps = slices.DeleteFunc(d.deps, func(e *draftDep) bool { return gone[e.Pred] || gone[e.Succ] })
	op.DeleteOrder = sub
	op.Summary = fmt.Sprintf("删除任务「%s」", t.Title)
	if n := len(sub) - 1; n > 0 {
		op.Summary += fmt.Sprintf("（含 %d 个子任务）", n)
	}
	return nil
}

func (d *projectDraft) linkDep(op *ProposalOp) error {
	pred, err := d.task(op.PredID)
	if err != nil {
		return err
	}
	succ, err := d.task(op.SuccID)
	if err != nil {
		return err
	}
	if pred.ID == succ.ID {
		return fmt.Errorf("a task cannot depend on itself")
	}
	if d.isAncestor(pred.ID, succ.ID) || d.isAncestor(succ.ID, pred.ID) {
		return fmt.Errorf("「%s」 and 「%s」 are parent and child; link leaf tasks or sibling phases instead", pred.Title, succ.Title)
	}
	typ := strings.ToUpper(strings.TrimSpace(op.DepType))
	if typ == "" {
		typ = string(cpm.DepFS)
	}
	if !slices.Contains(project.SnapshotDepTypeEnum, typ) {
		return fmt.Errorf("type must be FS, SS, FF or SF")
	}
	lag := 0
	if op.LagHalfDays != nil {
		lag = *op.LagHalfDays
	}
	if lag < -maxLagHalfDays || lag > maxLagHalfDays {
		return fmt.Errorf("lagHalfDays must be within ±%d", maxLagHalfDays)
	}
	for _, e := range d.deps {
		if (e.Pred == pred.ID && e.Succ == succ.ID) || (e.Pred == succ.ID && e.Succ == pred.ID) {
			return fmt.Errorf("「%s」 and 「%s」 are already linked (%s); use update_dependency", pred.Title, succ.Title, e.ID)
		}
	}
	id := d.nextTempID(tempDepPrefix)
	d.deps = append(d.deps, &draftDep{ID: id, Pred: pred.ID, Succ: succ.ID, Type: cpm.DepType(typ), Lag: lag, New: true})
	op.DepID, op.PredID, op.SuccID, op.DepType, op.LagHalfDays = id, pred.ID, succ.ID, typ, &lag
	op.Summary = fmt.Sprintf("新增依赖「%s」→「%s」（%s）", pred.Title, succ.Title, depLabel(typ, lag))
	return nil
}

// findDep resolves a dependency by id or by its pred/succ pair.
func (d *projectDraft) findDep(op *ProposalOp) (*draftDep, error) {
	if id := strings.TrimSpace(op.DepID); id != "" {
		if e := d.depByID(id); e != nil {
			return e, nil
		}
		return nil, fmt.Errorf("dependency %q does not exist", id)
	}
	for _, e := range d.deps {
		if e.Pred == strings.TrimSpace(op.PredID) && e.Succ == strings.TrimSpace(op.SuccID) {
			return e, nil
		}
	}
	return nil, fmt.Errorf("no dependency from %q to %q", op.PredID, op.SuccID)
}

func (d *projectDraft) updateDep(op *ProposalOp) error {
	e, err := d.findDep(op)
	if err != nil {
		return err
	}
	typ := string(e.Type)
	if t := strings.ToUpper(strings.TrimSpace(op.DepType)); t != "" {
		if !slices.Contains(project.SnapshotDepTypeEnum, t) {
			return fmt.Errorf("type must be FS, SS, FF or SF")
		}
		typ = t
	}
	lag := e.Lag
	if op.LagHalfDays != nil {
		lag = *op.LagHalfDays
	}
	if lag < -maxLagHalfDays || lag > maxLagHalfDays {
		return fmt.Errorf("lagHalfDays must be within ±%d", maxLagHalfDays)
	}
	if typ == string(e.Type) && lag == e.Lag {
		return fmt.Errorf("the dependency already is %s", depLabel(typ, lag))
	}
	before := depLabel(string(e.Type), e.Lag)
	e.Type, e.Lag = cpm.DepType(typ), lag
	// Both values are recorded: the project service updates type and lag together.
	op.DepID, op.PredID, op.SuccID, op.DepType, op.LagHalfDays = e.ID, e.Pred, e.Succ, typ, &lag
	op.Summary = fmt.Sprintf("调整依赖「%s」→「%s」：%s → %s", d.tasks[e.Pred].Title, d.tasks[e.Succ].Title, before, depLabel(typ, lag))
	return nil
}

func (d *projectDraft) unlinkDep(op *ProposalOp) error {
	e, err := d.findDep(op)
	if err != nil {
		return err
	}
	d.deps = slices.DeleteFunc(d.deps, func(x *draftDep) bool { return x == e })
	op.DepID, op.PredID, op.SuccID = e.ID, e.Pred, e.Succ
	op.DepType, op.LagHalfDays = "", nil
	op.Summary = fmt.Sprintf("移除依赖「%s」→「%s」", d.tasks[e.Pred].Title, d.tasks[e.Succ].Title)
	return nil
}

// ---------------------------------------------------------------------------------------------
// Dry-run diff, risk audit and workload of a draft
// ---------------------------------------------------------------------------------------------

func (d *projectDraft) dryRunDiff() (DryRunDiffSnapshot, error) {
	cur, err := d.schedule()
	if err != nil {
		return DryRunDiffSnapshot{}, err
	}
	base := d.base
	diff := DryRunDiffSnapshot{
		BaseProjectRev:         d.project.Rev,
		ProjectStartSlotBefore: base.Start,
		ProjectEndSlotBefore:   base.End,
		ProjectStartSlotAfter:  cur.Start,
		ProjectEndSlotAfter:    cur.End,
		MilestoneImpacts:       []map[string]any{},
		PreviewTasks:           []DryRunPreviewTask{},
		PreviewDeps:            []DryRunPreviewDep{},
	}
	delta := d.workingDelta(base.End, cur.End)
	diff.ProjectEndDeltaHalfDays = delta
	diff.ProjectEndDeltaWorkDaysTxt = fmt.Sprintf("%+.1f 工作日", float64(delta)/2)
	for id, st := range base.ByID {
		now, alive := cur.ByID[id]
		switch {
		case !alive:
			diff.DeletedTaskCount++
			diff.ImpactedTaskCount++
			if st.IsCritical {
				diff.CriticalPathChanged = true
			}
		case now.StartSlot != st.StartSlot || now.EndSlot != st.EndSlot || d.touched[id]:
			diff.ImpactedTaskCount++
		}
		if alive && now.IsCritical != st.IsCritical {
			diff.CriticalPathChanged = true
		}
	}
	for id, changed := range d.touched {
		if changed && d.tasks[id] != nil {
			diff.UpdatedTaskCount++
		}
	}
	for _, id := range cur.Order {
		t := d.tasks[id]
		if !t.New {
			continue
		}
		st := cur.ByID[id]
		diff.AddedTaskCount++
		diff.ImpactedTaskCount++
		if st.IsCritical {
			diff.CriticalPathChanged = true
		}
		diff.PreviewTasks = append(diff.PreviewTasks, DryRunPreviewTask{
			TempID: id, ParentTempID: t.ParentID, Title: t.Title, IsSummary: d.isSummary(id),
			ProjectedStartSlot: st.StartSlot, ProjectedEndSlot: st.EndSlot, DurationHalfDays: st.DurationHalfDays,
			TotalFloatHalfDays: st.TotalFloatHalfDays, IsCritical: st.IsCritical, Priority: t.Priority,
			AssigneeHint: d.memberName(t.AssigneeID),
		})
	}
	for _, e := range d.deps {
		if e.New {
			diff.AddedDepCount++
			diff.PreviewDeps = append(diff.PreviewDeps, DryRunPreviewDep{PredTempID: e.Pred, SuccTempID: e.Succ, DepType: string(e.Type), LagHalfDays: e.Lag})
		}
	}
	for _, m := range d.milestones {
		before, after := -1, -1
		for _, id := range base.Order {
			if t := d.tasks[id]; t != nil && t.MilestoneID == m.ID {
				before = max(before, base.ByID[id].EndSlot)
			}
		}
		for _, id := range cur.Order {
			if d.tasks[id].MilestoneID == m.ID {
				after = max(after, cur.ByID[id].EndSlot)
			}
		}
		if after < 0 || before == after {
			continue
		}
		impact := map[string]any{"milestoneId": m.ID, "name": m.Name, "targetSlot": m.TargetSlot, "predictedSlotAfter": after}
		if before >= 0 {
			impact["predictedSlotBefore"] = before
			impact["deltaHalfDays"] = d.workingDelta(before, after)
		}
		impact["lateHalfDays"] = max(0, d.workingDelta(m.TargetSlot, after))
		diff.MilestoneImpacts = append(diff.MilestoneImpacts, impact)
	}
	return diff, nil
}

// workingDelta is the signed number of working half-days from a to b.
func (d *projectDraft) workingDelta(a, b int) int {
	if a == b {
		return 0
	}
	return d.cal.SignedWorkingSlotsBetween(a, b)
}

func (d *projectDraft) riskAudit(s *draftSchedule) cpm.RiskAuditReport {
	tasks := make([]cpm.RiskTaskInput, 0, len(s.Order))
	for _, id := range s.Order {
		t, st := d.tasks[id], s.ByID[id]
		tasks = append(tasks, cpm.RiskTaskInput{
			ID: id, Title: t.Title, ParentID: t.ParentID, MilestoneID: t.MilestoneID, WBSDepth: d.depth(id),
			IsSummary: d.isSummary(id), Status: t.Status, AssigneeID: t.AssigneeID, AssigneeName: d.memberName(t.AssigneeID),
			AllocationPct: t.Allocation, DurationHalfDays: st.DurationHalfDays, ConstraintStartSlot: t.ConstraintStartSlot,
			StartSlot: st.StartSlot, EndSlot: st.EndSlot, TotalFloatHalfDays: st.TotalFloatHalfDays,
			FreeFloatHalfDays: st.FreeFloatHalfDays, IsCritical: st.IsCritical, ProgressPct: t.ProgressPct,
		})
	}
	deps := make([]cpm.DependencyEdge, len(d.deps))
	for i, e := range d.deps {
		deps[i] = cpm.DependencyEdge{ID: e.ID, PredTaskID: e.Pred, SuccTaskID: e.Succ, Type: e.Type, LagHalfDays: e.Lag}
	}
	mls := make([]cpm.RiskMilestoneInput, len(d.milestones))
	for i, m := range d.milestones {
		mls[i] = cpm.RiskMilestoneInput{ID: m.ID, Name: m.Name, TargetSlot: m.TargetSlot, Status: m.Status}
	}
	return cpm.AuditProjectRisks(cpm.RiskAuditInput{
		ProjectID: d.project.ID, EvaluatedRev: d.project.Rev, EvalSlot: d.evalSlot, WarnThresholdPct: d.warnPct,
		Calendar: d.cal, Tasks: tasks, Deps: deps, Milestones: mls,
	})
}

type memberLoad struct {
	Name               string           `json:"name"`
	MemberID           string           `json:"memberId"`
	OpenTasks          int              `json:"openTasks"`
	WorkDays           float64          `json:"workDays"`
	PeakLoadPct        int              `json:"peakLoadPct"`
	OverloadedHalfDays int              `json:"overloadedHalfDays"`
	OverloadSpans      []map[string]any `json:"overloadSpans,omitempty"`
}

// workload sums the allocation of open leaf tasks per assignee and working half-day.
func (d *projectDraft) workload(s *draftSchedule) []memberLoad {
	type acc struct {
		load  map[int]int
		tasks map[int][]string
		open  int
		work  int
	}
	byMember := map[string]*acc{}
	for _, id := range s.Order {
		t := d.tasks[id]
		if t.AssigneeID == "" || d.isSummary(id) || t.Status == project.StatusDone || t.Status == project.StatusCancelled {
			continue
		}
		a := byMember[t.AssigneeID]
		if a == nil {
			a = &acc{load: map[int]int{}, tasks: map[int][]string{}}
			byMember[t.AssigneeID] = a
		}
		a.open++
		st := s.ByID[id]
		for slot := st.StartSlot; slot < st.EndSlot; slot++ {
			if d.cal.IsWorkingSlot(slot) {
				a.load[slot] += t.Allocation
				a.tasks[slot] = append(a.tasks[slot], t.Title)
				a.work++
			}
		}
	}
	out := make([]memberLoad, 0, len(byMember))
	for mid, a := range byMember {
		ml := memberLoad{Name: d.memberName(mid), MemberID: mid, OpenTasks: a.open, WorkDays: float64(a.work) / 2}
		slots := make([]int, 0, len(a.load))
		for slot, v := range a.load {
			slots = append(slots, slot)
			ml.PeakLoadPct = max(ml.PeakLoadPct, v)
			if v > d.warnPct {
				ml.OverloadedHalfDays++
			}
		}
		sort.Ints(slots)
		// Overload spans: consecutive overloaded working half-days.
		for i := 0; i < len(slots) && len(ml.OverloadSpans) < 3; i++ {
			if a.load[slots[i]] <= d.warnPct {
				continue
			}
			j, peak := i, 0
			titles := map[string]bool{}
			for ; j < len(slots) && a.load[slots[j]] > d.warnPct; j++ {
				peak = max(peak, a.load[slots[j]])
				for _, tt := range a.tasks[slots[j]] {
					titles[tt] = true
				}
			}
			names := make([]string, 0, len(titles))
			for tt := range titles {
				names = append(names, tt)
			}
			sort.Strings(names)
			ml.OverloadSpans = append(ml.OverloadSpans, map[string]any{
				"from": slotDate(slots[i]), "to": slotDate(slots[j-1]), "peakLoadPct": peak, "tasks": names,
			})
			i = j
		}
		out = append(out, ml)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].OverloadedHalfDays != out[j].OverloadedHalfDays {
			return out[i].OverloadedHalfDays > out[j].OverloadedHalfDays
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// ---------------------------------------------------------------------------------------------
// One-shot WBS plans (/ai/plan, MCP phasegrid_propose_wbs_plan, v1 proposal rows) as ops
// ---------------------------------------------------------------------------------------------

// legacyPlanOps expresses a one-shot plan as add/link ops: parents before children, the first
// leaf pinned at anchor, dependencies between the plan's own tasks.
func legacyPlanOps(plan strictPlanPayload, anchor int) []ProposalOp {
	inPlan := make(map[string]bool, len(plan.Tasks))
	for _, t := range plan.Tasks {
		inPlan[t.TempID] = true
	}
	ids := make(map[string]string, len(plan.Tasks))
	var ops []ProposalOp
	pinned := false
	for pass := 0; pass <= maxWBSDepth && len(ids) < len(plan.Tasks); pass++ {
		progressed := false
		for _, t := range plan.Tasks {
			if _, done := ids[t.TempID]; done {
				continue
			}
			parent := strings.TrimSpace(plan.ParentTaskID)
			if t.ParentTempID != "" && inPlan[t.ParentTempID] {
				p, ok := ids[t.ParentTempID]
				if !ok {
					continue
				}
				parent = p
			}
			id := tempTaskPrefix + strconv.Itoa(len(ids)+1)
			ids[t.TempID] = id
			op := ProposalOp{Op: OpAddTask, TaskID: id, ParentID: parent, Title: new(t.Title), DurationHalfDays: new(max(0, t.DurationHalfDays)), Priority: t.Priority}
			if !t.IsSummary && !pinned {
				op.PinStartSlot = new(anchor)
				pinned = true
			}
			ops = append(ops, op)
			progressed = true
		}
		if !progressed {
			break
		}
	}
	seen := map[[2]string]bool{}
	for _, dd := range plan.Deps {
		u, v := ids[dd.PredTempID], ids[dd.SuccTempID]
		if u == "" || v == "" || u == v || seen[[2]string{u, v}] || seen[[2]string{v, u}] {
			continue
		}
		seen[[2]string{u, v}] = true
		lag := dd.LagHalfDays
		ops = append(ops, ProposalOp{Op: OpLinkDep, PredID: u, SuccID: v, DepType: dd.DepType, LagHalfDays: &lag})
	}
	return ops
}

// ---------------------------------------------------------------------------------------------
// Labels
// ---------------------------------------------------------------------------------------------

func fmtDays(halfDays int) string {
	if halfDays%2 == 0 {
		return strconv.Itoa(halfDays/2) + " 天"
	}
	return strconv.FormatFloat(float64(halfDays)/2, 'f', 1, 64) + " 天"
}

func depLabel(typ string, lag int) string {
	if lag == 0 {
		return typ
	}
	sign := "+"
	if lag < 0 {
		sign = "-"
		lag = -lag
	}
	return typ + " " + sign + fmtDays(lag)
}

func statusLabel(s string) string {
	switch s {
	case project.StatusBacklog:
		return "待规划"
	case project.StatusTodo:
		return "待开始"
	case project.StatusInProgress:
		return "进行中"
	case project.StatusBlocked:
		return "受阻"
	case project.StatusInReview:
		return "待验收"
	case project.StatusDone:
		return "已完成"
	case project.StatusCancelled:
		return "已取消"
	}
	return s
}

func priorityLabel(p string) string {
	switch p {
	case project.PriorityLow:
		return "低"
	case project.PriorityMedium:
		return "中"
	case project.PriorityHigh:
		return "高"
	case project.PriorityUrgent:
		return "紧急"
	}
	return p
}

// slotDate is the calendar date of a half-day slot.
func slotDate(slot int) string {
	date, _ := cpm.SlotToISODate(slot)
	return date
}

// finishDate is the last working day of a right-open [start, end) span.
func finishDate(end int) string {
	if end <= 0 {
		return slotDate(0)
	}
	return slotDate(end - 1)
}

// evalSlotAt converts epoch milliseconds to the current half-day slot in Asia/Shanghai, as the
// project service does for risk evaluation.
func evalSlotAt(nowMs int64) int {
	cstSec := nowMs/1000 + 8*3600
	dayIdx := int(cstSec/86400) - 18262
	if dayIdx < 0 {
		return 0
	}
	if dayIdx >= cpm.MaxDays {
		return cpm.MaxSlots - 1
	}
	if cstSec%86400 >= 12*3600 {
		return dayIdx*2 + 1
	}
	return dayIdx * 2
}

func dryRunError(err error) error {
	return errs.New("PHG_AI_DRYRUN_FAILED", http.StatusUnprocessableEntity, "CPM_SIMULATION_FAILED", err.Error())
}
