package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/tokeny-ai/phasegrid/internal/reactagent"

	"github.com/tokeny-ai/phasegrid/internal/domain/project"
)

// Agent tools: read the project, edit the draft (each edit returns the recalculated schedule),
// check it with CPM and the risk audit, propose it, report, skills and scripts. Tools report facts;
// deciding what to do with them is up to the agent and its skills.

const (
	listTasksDefaultLimit = 80
	listTasksMaxLimit     = 200
	getTaskMaxIDs         = 20
	riskListLimit         = 20
	criticalPathLimit     = 40
)

// agentOp is one operation shared by the tools and the script API. args are the model's JSON
// arguments; the result is JSON-ready.
type agentOp func(ctx context.Context, callID string, args json.RawMessage) (any, error)

type toolDef struct {
	name, script, description string
	params                    map[string]any
	op                        agentOp
}

var (
	strSchema = map[string]any{"type": "string"}
	intSchema = map[string]any{"type": "integer"}
)

func taskTreeSchema(depth int) map[string]any {
	props := map[string]any{
		"ref":              map[string]any{"type": "string", "description": "Your label for this task, usable in dependencies of the same call"},
		"title":            strSchema,
		"durationHalfDays": map[string]any{"type": "integer", "minimum": 0, "maximum": maxDurHalfDays, "description": "Working half-days (2 = 1 day); ignored for tasks with children"},
		"priority":         enumString(project.SnapshotPriorityEnum...),
		"assignee":         map[string]any{"type": "string", "description": "Member name or id"},
		"notes":            map[string]any{"type": "string", "description": "Internal note (not shown to clients)"},
		"description":      strSchema,
		"milestoneId":      strSchema,
	}
	if depth > 1 {
		props["children"] = map[string]any{"type": "array", "items": taskTreeSchema(depth - 1)}
	}
	return objectSchema(props, "title")
}

func linkSchema() map[string]any {
	return objectSchema(map[string]any{
		"pred":        map[string]any{"type": "string", "description": "Predecessor task id or ref"},
		"succ":        map[string]any{"type": "string", "description": "Successor task id or ref"},
		"type":        enumString(project.SnapshotDepTypeEnum...),
		"lagHalfDays": map[string]any{"type": "integer", "description": "Lag in working half-days; negative = lead"},
	}, "pred", "succ")
}

// ops are the operations exposed as tools (name) and/or script functions (script).
func (r *AgentRun) ops() []toolDef {
	defs := []toolDef{
		{"project_overview", "overview", "Project header, schedule (start/finish/working days), health, counts, milestones, members, the top two WBS levels and the staged draft changes.",
			objectSchema(nil), r.opOverview},
		{"list_tasks", "tasks", "List tasks of the draft in WBS order as compact rows: id, wbs code, title, sum (summary), dur (half-days), start/finish dates, tf (total float, half-days), crit, st (status), pri, who (assignee), pct, draft (new/changed). Filters combine; page with offset/limit.",
			objectSchema(map[string]any{
				"parentId":     map[string]any{"type": "string", "description": "Only this task's subtree"},
				"maxDepth":     map[string]any{"type": "integer", "minimum": 1, "maximum": maxWBSDepth},
				"status":       stringArraySchema("Statuses to keep"),
				"criticalOnly": map[string]any{"type": "boolean"},
				"leavesOnly":   map[string]any{"type": "boolean"},
				"assignee":     map[string]any{"type": "string", "description": "Member name or id; \"none\" = unassigned"},
				"query":        map[string]any{"type": "string", "description": "Substring of the title"},
				"draftOnly":    map[string]any{"type": "boolean", "description": "Only tasks added or changed in the draft"},
				"offset":       intSchema,
				"limit":        map[string]any{"type": "integer", "minimum": 1, "maximum": listTasksMaxLimit},
			}), r.opListTasks},
		{"get_task", "task", "Full details of tasks: description, internal note, milestone, allocation, constraint, schedule and float, predecessors and successors with dependency ids.",
			objectSchema(map[string]any{"taskIds": stringArraySchema("Up to 20 task ids")}, "taskIds"), r.opGetTask},
		{"schedule_check", "check", "Run CPM and the 8-dimension risk audit on the draft: start/finish, working days, finish delta vs the saved project, critical path (leaf tasks in order), near-critical count, health score, risks with rule codes, affected tasks and recommendations.",
			objectSchema(nil), r.opScheduleCheck},
		{"workload", "workload", "Workload of each assignee in the draft: open tasks, working days, peak allocation per half-day and overloaded spans (with the tasks causing them).",
			objectSchema(nil), r.opWorkload},
		{"baseline_diff", "", "Compare the SAVED project (not the draft) with a baseline: finish slip, delayed/ahead/added/removed tasks, milestone variances. Without baselineId the active baseline is used.",
			objectSchema(map[string]any{"baselineId": strSchema}), r.opBaselineDiff},
		{"weekly_report", "", "Generate the weekly status report of the SAVED project as Markdown: audience internal (with internal notes) or client (sanitized, no member ids or internal notes).",
			objectSchema(map[string]any{"audience": enumString("internal", "client")}, "audience"), r.opWeeklyReport},
		// Script only: every dependency of the draft at once.
		{"", "deps", "", nil, r.opDeps},
	}
	defs = append(defs, r.d09ReadTools()...)
	if r.readOnly != "" {
		return defs
	}
	return append(defs,
		toolDef{"add_tasks", "add", "Add tasks to the draft as a tree (children nest up to 5 WBS levels). parentId places the tree under an existing task. dependencies may link refs of this call and existing task ids. Returns the new ids (by ref) and the recalculated schedule.",
			objectSchema(map[string]any{
				"parentId":     strSchema,
				"tasks":        map[string]any{"type": "array", "items": taskTreeSchema(maxWBSDepth)},
				"dependencies": map[string]any{"type": "array", "items": linkSchema()},
			}, "tasks"), r.opAddTasks},
		toolDef{"update_tasks", "update", "Change tasks in the draft. Only the given fields change; assignee \"\" unassigns. status/progressPct follow the task state machine (leaf tasks only).",
			objectSchema(map[string]any{"updates": map[string]any{"type": "array", "items": objectSchema(map[string]any{
				"taskId":           strSchema,
				"title":            strSchema,
				"durationHalfDays": map[string]any{"type": "integer", "minimum": 0, "maximum": maxDurHalfDays},
				"priority":         enumString(project.SnapshotPriorityEnum...),
				"assignee":         strSchema,
				"notes":            strSchema,
				"description":      strSchema,
				"milestoneId":      map[string]any{"type": "string", "description": "\"\" unlinks"},
				"status":           enumString(project.SnapshotStatusEnum...),
				"progressPct":      map[string]any{"type": "integer", "minimum": 0, "maximum": 100},
			}, "taskId")}}, "updates"), r.opUpdateTasks},
		toolDef{"move_task", "move", "Move a task (with its subtree) under another parent (\"\" = top level) and/or after a sibling. Without parentId it stays under its parent and is only reordered.",
			objectSchema(map[string]any{"taskId": strSchema, "parentId": strSchema, "afterId": map[string]any{"type": "string", "description": "Sibling to place it after; omit = last"}}, "taskId"), r.opMoveTask},
		toolDef{"delete_tasks", "remove", "Delete tasks with their subtrees (and their dependencies) from the draft.",
			objectSchema(map[string]any{"taskIds": stringArraySchema("Task ids")}, "taskIds"), r.opDeleteTasks},
		toolDef{"link_dependencies", "link", "Add dependencies: FS (default) finish-to-start, SS, FF, SF; lag in working half-days (negative = lead). Summary tasks: as predecessor only FS/FF, as successor only FS/SS.",
			objectSchema(map[string]any{"links": map[string]any{"type": "array", "items": linkSchema()}}, "links"), r.opLinkDependencies},
		toolDef{"update_dependency", "relink", "Change the type and/or lag of a dependency, given by depId or by pred + succ.",
			objectSchema(map[string]any{"depId": strSchema, "pred": strSchema, "succ": strSchema, "type": enumString(project.SnapshotDepTypeEnum...), "lagHalfDays": intSchema}), r.opUpdateDependency},
		toolDef{"unlink_dependencies", "unlink", "Remove dependencies by id and/or by pred/succ pairs.",
			objectSchema(map[string]any{"depIds": stringArraySchema("Dependency ids"), "pairs": map[string]any{"type": "array", "items": objectSchema(map[string]any{"pred": strSchema, "succ": strSchema}, "pred", "succ")}}), r.opUnlinkDependencies},
		toolDef{"discard_changes", "", "Throw away every staged draft change and start again from the saved project (an earlier proposal stays on the user's screen until replaced).",
			objectSchema(nil), r.opDiscard},
		toolDef{"propose_changes", "", "Submit all staged draft changes as ONE proposal the user reviews and applies (replaces an earlier proposal of this conversation). Call it when the draft is complete.",
			objectSchema(map[string]any{"title": map[string]any{"type": "string", "description": "Short Chinese title of the proposal"}}), r.opPropose},
	)
}

func (r *AgentRun) buildTools() []reactagent.ToolSpec {
	defs := r.ops()
	tools := make([]reactagent.ToolSpec, 0, len(defs)+3)
	for _, def := range defs {
		if def.name == "" {
			continue
		}
		op, name := def.op, def.name
		tools = append(tools, reactagent.ToolSpec{
			Name:          name,
			Description:   def.description,
			Parameters:    def.params,
			ExecutionMode: reactagent.ModeSequential,
			Execute: func(ctx context.Context, call reactagent.ToolCall, _ reactagent.ToolUpdateEmitter) (reactagent.ToolResult, error) {
				out, err := op(ctx, call.ID, call.Arguments)
				return toolResult(out, err), nil
			},
		})
	}
	skillParams := map[string]any{
		"name": map[string]any{"type": "string", "description": "Skill name from <available_skills>"},
		"file": map[string]any{"type": "string", "description": "File relative to the skill directory (references/..., scripts/...); default SKILL.md"},
	}
	tools = append(tools,
		reactagent.ToolSpec{
			Name:          "read_skill",
			Description:   "Load a skill's instructions (SKILL.md, or another file of it). Load the skills that match the task before working on it.",
			Parameters:    objectSchema(skillParams, "name"),
			ExecutionMode: reactagent.ModeSequential,
			Execute:       readSkillTool,
		},
		reactagent.ToolSpec{
			Name:          "read_skill_file",
			Description:   "Load a supporting file of a skill (references/..., scripts/...) that its SKILL.md points to.",
			Parameters:    objectSchema(skillParams, "name", "file"),
			ExecutionMode: reactagent.ModeSequential,
			Execute:       readSkillTool,
		},
	)
	var hostNames []string
	for _, def := range defs {
		if def.script != "" {
			hostNames = append(hostNames, "pg."+def.script+"(args)")
		}
	}
	tools = append(tools, reactagent.ToolSpec{
		Name: "run_script",
		Description: "Run JavaScript against the project draft: a skill script (skill + script) or inline code. Globals: " +
			strings.Join(hostNames, ", ") + " — synchronous, same arguments and results as the tools of the same purpose " +
			"(overview=project_overview, tasks=list_tasks, task=get_task, check=schedule_check, add=add_tasks, update=update_tasks, move=move_task, remove=delete_tasks, link=link_dependencies, relink=update_dependency, unlink=unlink_dependencies; deps() returns every dependency as {id, pred, succ, type, lag}), " +
			"args, console.log. Top-level `return value` hands the value back. No async/await, require, timers, network or files; 5 s and 60 pg calls max.",
		Parameters: objectSchema(map[string]any{
			"skill":  map[string]any{"type": "string", "description": "Skill that ships the script"},
			"script": map[string]any{"type": "string", "description": "Script path inside the skill, e.g. scripts/wbs-skeleton.js"},
			"code":   map[string]any{"type": "string", "description": "Inline JavaScript (instead of skill + script)"},
			"args":   map[string]any{"type": "object", "description": "Value exposed to the script as `args`"},
		}),
		ExecutionMode: reactagent.ModeSequential,
		Execute: func(ctx context.Context, call reactagent.ToolCall, _ reactagent.ToolUpdateEmitter) (reactagent.ToolResult, error) {
			var args struct {
				Skill, Script, Code string
				Args                json.RawMessage
			}
			if err := reactagent.ParseToolArgs(call.Arguments, &args); err != nil {
				return toolError(err), nil
			}
			src := args.Code
			if strings.TrimSpace(args.Script) != "" {
				if !strings.HasPrefix(strings.TrimPrefix(args.Script, "./"), "scripts/") {
					return toolError(errors.New("script must be a file under the skill's scripts/ directory")), nil
				}
				body, _, err := readAgentSkillFile(args.Skill, args.Script)
				if err != nil {
					return toolError(err), nil
				}
				src = body
			}
			if strings.TrimSpace(src) == "" {
				return toolError(errors.New("run_script needs skill + script or code")), nil
			}
			res, err := runAgentScript(ctx, src, args.Args, r.scriptHost(call.ID, defs), scriptRunOptions{})
			if err != nil {
				return toolError(fmt.Errorf("script failed: %w", err)), nil
			}
			return toolResult(res, nil), nil
		},
	})
	return tools
}

func (r *AgentRun) scriptHost(callID string, defs []toolDef) map[string]scriptHostFunc {
	host := make(map[string]scriptHostFunc, len(defs))
	for _, def := range defs {
		if def.script == "" {
			continue
		}
		op := def.op
		host[def.script] = func(hctx context.Context, raw json.RawMessage) (any, error) {
			return op(hctx, callID, raw)
		}
	}
	return host
}

func readSkillTool(_ context.Context, call reactagent.ToolCall, _ reactagent.ToolUpdateEmitter) (reactagent.ToolResult, error) {
	var args struct{ Name, File string }
	if err := reactagent.ParseToolArgs(call.Arguments, &args); err != nil {
		return toolError(err), nil
	}
	body, sk, err := readAgentSkillFile(args.Name, args.File)
	if err != nil {
		return toolError(err), nil
	}
	if len(sk.Files) > 1 && (args.File == "" || args.File == "SKILL.md") {
		body += "\n\n---\nFiles of skill " + sk.Name + ": " + strings.Join(sk.Files, ", ")
	}
	return reactagent.ToolResult{Content: body}, nil
}

// ---------------------------------------------------------------------------------------------
// Reading
// ---------------------------------------------------------------------------------------------

// scheduleBrief is the schedule summary every draft edit returns.
func (r *AgentRun) scheduleBrief(s *draftSchedule) map[string]any {
	d := r.draft
	crit := 0
	for _, id := range s.Order {
		if s.ByID[id].IsCritical && !d.isSummary(id) {
			crit++
		}
	}
	return map[string]any{
		"start":               slotDate(s.Start),
		"finish":              finishDate(s.End),
		"workDays":            float64(d.cal.WorkingSlotsBetween(s.Start, s.End)) / 2,
		"finishDeltaWorkDays": float64(d.workingDelta(d.base.End, s.End)) / 2,
		"criticalTasks":       crit,
		"stagedChanges":       len(d.ops),
		"unproposedChanges":   len(d.ops) - r.proposedOps,
	}
}

type taskRow struct {
	ID     string `json:"id"`
	WBS    string `json:"wbs"`
	Title  string `json:"title"`
	Sum    bool   `json:"sum,omitempty"`
	Dur    int    `json:"dur"`
	Start  string `json:"start"`
	Finish string `json:"finish"`
	TF     int    `json:"tf"`
	Crit   bool   `json:"crit,omitempty"`
	St     string `json:"st"`
	Pri    string `json:"pri"`
	Who    string `json:"who,omitempty"`
	Pct    int    `json:"pct,omitempty"`
	Draft  string `json:"draft,omitempty"`
}

func (r *AgentRun) row(s *draftSchedule, id string) taskRow {
	d := r.draft
	t, st := d.tasks[id], s.ByID[id]
	row := taskRow{
		ID: id, WBS: s.WBS[id], Title: t.Title, Sum: d.isSummary(id), Dur: st.DurationHalfDays,
		Start: slotDate(st.StartSlot), Finish: finishDate(st.EndSlot), TF: st.TotalFloatHalfDays, Crit: st.IsCritical,
		St: t.Status, Pri: t.Priority, Who: d.memberName(t.AssigneeID), Pct: t.ProgressPct,
	}
	switch {
	case t.New:
		row.Draft = "new"
	case d.touched[id]:
		row.Draft = "changed"
	}
	return row
}

func (r *AgentRun) opOverview(_ context.Context, _ string, _ json.RawMessage) (any, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	d := r.draft
	s, err := d.schedule()
	if err != nil {
		return nil, err
	}
	counts := map[string]int{"tasks": len(d.tasks), "dependencies": len(d.deps)}
	for id, t := range d.tasks {
		if d.isSummary(id) {
			counts["summaries"]++
			continue
		}
		counts["leaves"]++
		counts[t.Status]++
		if s.ByID[id].IsCritical {
			counts["critical"]++
		}
	}
	var outline []taskRow
	for _, id := range s.Order {
		if d.depth(id) <= 2 && len(outline) < 60 {
			outline = append(outline, r.row(s, id))
		}
	}
	mls := make([]map[string]any, 0, len(d.milestones))
	for _, m := range d.milestones {
		mls = append(mls, map[string]any{"id": m.ID, "name": m.Name, "target": slotDate(m.TargetSlot), "predicted": slotDate(m.PredictedSlot), "status": m.Status})
	}
	staged := make([]string, 0, len(d.ops))
	for _, op := range d.ops {
		staged = append(staged, op.Summary)
	}
	out := map[string]any{
		"project": map[string]any{
			"name": d.project.Name, "code": d.project.Code, "status": d.project.Status, "rev": d.project.Rev,
			"health": d.project.HealthStatus, "healthScore": d.project.HealthScore, "progressPct": d.project.ProgressPct,
			"description": truncateRunes(d.project.Description, 500),
		},
		"start":         slotDate(s.Start),
		"finish":        finishDate(s.End),
		"workDays":      float64(d.cal.WorkingSlotsBetween(s.Start, s.End)) / 2,
		"today":         slotDate(d.evalSlot),
		"counts":        counts,
		"milestones":    mls,
		"members":       d.members,
		"outline":       outline,
		"stagedChanges": staged,
	}
	if r.proposal != nil {
		out["proposalId"] = r.proposal.ProposalID
	}
	return out, nil
}

func (r *AgentRun) opListTasks(_ context.Context, _ string, raw json.RawMessage) (any, error) {
	var args struct {
		ParentID     string   `json:"parentId"`
		MaxDepth     int      `json:"maxDepth"`
		Status       []string `json:"status"`
		CriticalOnly bool     `json:"criticalOnly"`
		LeavesOnly   bool     `json:"leavesOnly"`
		Assignee     string   `json:"assignee"`
		Query        string   `json:"query"`
		DraftOnly    bool     `json:"draftOnly"`
		Offset       int      `json:"offset"`
		Limit        int      `json:"limit"`
	}
	if err := parseArgs(raw, &args); err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	d := r.draft
	s, err := d.schedule()
	if err != nil {
		return nil, err
	}
	who := ""
	if a := strings.TrimSpace(args.Assignee); a != "" && a != "none" {
		if who, err = d.resolveAssignee(a); err != nil {
			return nil, err
		}
	}
	if args.ParentID != "" {
		if _, err := d.task(args.ParentID); err != nil {
			return nil, err
		}
	}
	query := strings.ToLower(strings.TrimSpace(args.Query))
	var rows []taskRow
	for _, id := range s.Order {
		t := d.tasks[id]
		switch {
		case args.ParentID != "" && !d.isAncestor(args.ParentID, id),
			args.MaxDepth > 0 && d.depth(id) > args.MaxDepth,
			len(args.Status) > 0 && !slices.Contains(args.Status, t.Status),
			args.CriticalOnly && !s.ByID[id].IsCritical,
			args.LeavesOnly && d.isSummary(id),
			args.Assignee == "none" && t.AssigneeID != "",
			who != "" && t.AssigneeID != who,
			query != "" && !strings.Contains(strings.ToLower(t.Title), query),
			args.DraftOnly && !t.New && !d.touched[id]:
			continue
		}
		rows = append(rows, r.row(s, id))
	}
	limit := args.Limit
	if limit <= 0 {
		limit = listTasksDefaultLimit
	}
	limit = min(limit, listTasksMaxLimit)
	total := len(rows)
	off := min(max(args.Offset, 0), total)
	end := min(off+limit, total)
	page := rows[off:end]
	if page == nil {
		page = []taskRow{}
	}
	return map[string]any{"total": total, "offset": off, "hasMore": end < total, "tasks": page}, nil
}

func (r *AgentRun) opGetTask(_ context.Context, _ string, raw json.RawMessage) (any, error) {
	var args struct {
		TaskIDs []string `json:"taskIds"`
	}
	if err := parseArgs(raw, &args); err != nil {
		return nil, err
	}
	if len(args.TaskIDs) == 0 || len(args.TaskIDs) > getTaskMaxIDs {
		return nil, fmt.Errorf("taskIds needs 1..%d ids", getTaskMaxIDs)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	d := r.draft
	s, err := d.schedule()
	if err != nil {
		return nil, err
	}
	var out []map[string]any
	for _, id := range args.TaskIDs {
		t, err := d.task(id)
		if err != nil {
			return nil, err
		}
		st := s.ByID[t.ID]
		var preds, succs []map[string]any
		for _, e := range d.deps {
			if e.Succ == t.ID {
				preds = append(preds, map[string]any{"depId": e.ID, "taskId": e.Pred, "title": d.tasks[e.Pred].Title, "type": e.Type, "lagHalfDays": e.Lag})
			}
			if e.Pred == t.ID {
				succs = append(succs, map[string]any{"depId": e.ID, "taskId": e.Succ, "title": d.tasks[e.Succ].Title, "type": e.Type, "lagHalfDays": e.Lag})
			}
		}
		item := map[string]any{
			"row":               r.row(s, t.ID),
			"itemType":          t.ItemType,
			"parentId":          t.ParentID,
			"children":          len(d.children[t.ID]),
			"description":       t.Description,
			"internalNote":      t.Note,
			"allocationPct":     t.Allocation,
			"collaboratorCount": t.CollaboratorCount,
			"freeFloat":         st.FreeFloatHalfDays,
			"lateStart":         slotDate(st.LSSlot),
			"lateFinish":        finishDate(st.LFSlot),
			"predecessors":      preds,
			"successors":        succs,
		}
		if t.ActualStartSlot != nil {
			item["actualStart"] = slotDate(*t.ActualStartSlot)
		}
		if t.ActualEndSlot != nil {
			item["actualEnd"] = finishDate(*t.ActualEndSlot)
		}
		if t.MilestoneID != "" {
			item["milestone"] = map[string]any{"id": t.MilestoneID, "name": d.milestoneName(t.MilestoneID)}
		}
		if t.ConstraintStartSlot >= 0 {
			item["startNoEarlierThan"] = slotDate(t.ConstraintStartSlot)
		}
		out = append(out, item)
	}
	return map[string]any{"tasks": out}, nil
}

func (r *AgentRun) opDeps(_ context.Context, _ string, _ json.RawMessage) (any, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]map[string]any, len(r.draft.deps))
	for i, e := range r.draft.deps {
		out[i] = map[string]any{"id": e.ID, "pred": e.Pred, "succ": e.Succ, "type": e.Type, "lag": e.Lag}
	}
	return out, nil
}

func (r *AgentRun) opScheduleCheck(_ context.Context, callID string, _ json.RawMessage) (any, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	d := r.draft
	s, err := d.schedule()
	if err != nil {
		return nil, err
	}
	rep := d.riskAudit(s)
	var path []map[string]any
	near := 0
	for _, id := range s.Order {
		if d.isSummary(id) {
			continue
		}
		st := s.ByID[id]
		if st.IsCritical {
			if len(path) < criticalPathLimit {
				path = append(path, map[string]any{"id": id, "wbs": s.WBS[id], "title": d.tasks[id].Title, "dur": st.DurationHalfDays, "start": slotDate(st.StartSlot), "finish": finishDate(st.EndSlot)})
			}
		} else if st.TotalFloatHalfDays <= 4 {
			near++
		}
	}
	sort.SliceStable(path, func(i, j int) bool { return path[i]["start"].(string) < path[j]["start"].(string) })
	risks := make([]map[string]any, 0, min(len(rep.Risks), riskListLimit))
	issues := []string{}
	for _, rf := range rep.Risks {
		if rf.Severity != "low" {
			issues = append(issues, rf.Title)
		}
		if len(risks) >= riskListLimit {
			continue
		}
		var titles []string
		for _, tid := range rf.TargetIDs {
			if t := d.tasks[tid]; t != nil && len(titles) < 6 {
				titles = append(titles, t.Title)
			}
		}
		risks = append(risks, map[string]any{
			"code": rf.RuleCode, "severity": rf.Severity, "title": rf.Title, "recommendation": rf.Recommendation,
			"tasks": titles, "taskIds": rf.TargetIDs[:min(len(rf.TargetIDs), 6)], "metrics": rf.Metrics,
		})
	}
	out := map[string]any{
		"start":               slotDate(s.Start),
		"finish":              finishDate(s.End),
		"workDays":            float64(d.cal.WorkingSlotsBetween(s.Start, s.End)) / 2,
		"finishBefore":        finishDate(d.base.End),
		"finishDeltaWorkDays": float64(d.workingDelta(d.base.End, s.End)) / 2,
		"criticalPath":        path,
		"nearCriticalTasks":   near,
		"health":              map[string]any{"score": rep.HealthScore, "status": rep.HealthStatus},
		"riskCounts":          rep.DimensionCounts,
		"risks":               risks,
		"stagedChanges":       len(d.ops),
	}
	passed := rep.DimensionCounts.Critical == 0 && rep.DimensionCounts.High == 0
	msg := fmt.Sprintf("健康 %d/100 · %d 项风险", rep.HealthScore, len(rep.Risks))
	turn := r.turn.current()
	r.recordStepLocked(AgentStepTrace{ID: callID, Turn: turn, Kind: "verify", Tool: "schedule_check", Title: "排期检查", Message: msg, Details: issues, Score: rep.HealthScore, IsError: !passed})
	if r.emit != nil {
		r.emit("ai.step", map[string]any{
			"stage": "react_verify", "turn": turn, "toolCallId": callID, "tool": "schedule_check",
			"score": rep.HealthScore, "passed": passed, "issues": issues, "finish": finishDate(s.End),
			"message": "排期检查 · " + msg,
		})
	}
	return out, nil
}

func (r *AgentRun) opWorkload(_ context.Context, _ string, _ json.RawMessage) (any, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, err := r.draft.schedule()
	if err != nil {
		return nil, err
	}
	unassigned := 0
	for id, t := range r.draft.tasks {
		if t.AssigneeID == "" && !r.draft.isSummary(id) && t.Status != project.StatusDone && t.Status != project.StatusCancelled {
			unassigned++
		}
	}
	return map[string]any{"warnThresholdPct": r.draft.warnPct, "members": r.draft.workload(s), "unassignedOpenTasks": unassigned}, nil
}

func (r *AgentRun) opBaselineDiff(ctx context.Context, _ string, raw json.RawMessage) (any, error) {
	var args struct {
		BaselineID string `json:"baselineId"`
	}
	if err := parseArgs(raw, &args); err != nil {
		return nil, err
	}
	svc := r.svc.prjSvc
	id := strings.TrimSpace(args.BaselineID)
	if id == "" {
		if r.pristine.project.ActiveBaselineID != nil {
			id = *r.pristine.project.ActiveBaselineID
		} else {
			list, err := svc.ListBaselines(ctx, r.rc, r.projectID)
			if err != nil {
				return nil, err
			}
			if len(list) == 0 {
				return nil, errors.New("the project has no baseline yet")
			}
			id = list[0].ID
		}
	}
	rep, err := svc.ComputeBaselineDiff(ctx, r.rc, r.projectID, id)
	if err != nil {
		return nil, err
	}
	var tasks []map[string]any
	for _, v := range rep.TaskVariances {
		if v.VarianceState == "on_schedule" || len(tasks) >= 20 {
			continue
		}
		tasks = append(tasks, map[string]any{"taskId": v.TaskID, "title": v.Title, "state": v.VarianceState,
			"finishDeltaHalfDays": v.EndDeltaHalfDays, "durationDeltaHalfDays": v.DurationDeltaHalfDays, "critical": v.IsCritical})
	}
	return map[string]any{"baseline": rep.BaselineName, "summary": rep.Summary, "milestones": rep.MilestoneVariances, "tasks": tasks}, nil
}

func (r *AgentRun) opWeeklyReport(ctx context.Context, _ string, raw json.RawMessage) (any, error) {
	var args struct {
		Audience string `json:"audience"`
	}
	if err := parseArgs(raw, &args); err != nil {
		return nil, err
	}
	aud := "client_sanitized"
	if args.Audience == "internal" {
		aud = "internal"
	}
	rep, err := r.svc.GenerateWeeklyReport(ctx, r.rc, r.projectID, aud, "")
	if err != nil {
		return nil, err
	}
	audience := "client"
	if rep["audience"] == "internal" {
		audience = "internal"
	}
	return map[string]any{"audience": audience, "sanitized": rep["sanitized"], "markdown": rep["markdown"]}, nil
}

// ---------------------------------------------------------------------------------------------
// Draft edits
// ---------------------------------------------------------------------------------------------

// edit applies ops all-or-nothing and reports them with the recalculated schedule. Callers hold
// no lock.
func (r *AgentRun) edit(build func(d *projectDraft) ([]ProposalOp, error), extra func(applied []ProposalOp) map[string]any) (any, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	ops, err := build(r.draft)
	if err != nil {
		return nil, err
	}
	if len(ops) == 0 {
		return nil, errors.New("nothing to change")
	}
	applied, err := r.draft.applyBatch(ops)
	if err != nil {
		return nil, err
	}
	s, err := r.draft.schedule()
	if err != nil {
		return nil, err
	}
	summaries := make([]string, len(applied))
	for i, op := range applied {
		summaries[i] = op.Summary
	}
	out := map[string]any{"applied": summaries, "schedule": r.scheduleBrief(s)}
	if extra != nil {
		for k, v := range extra(applied) {
			out[k] = v
		}
	}
	return out, nil
}

type addTaskArg struct {
	Ref              string       `json:"ref"`
	Title            string       `json:"title"`
	DurationHalfDays *int         `json:"durationHalfDays"`
	Priority         string       `json:"priority"`
	Assignee         *string      `json:"assignee"`
	Notes            *string      `json:"notes"`
	Description      *string      `json:"description"`
	MilestoneID      *string      `json:"milestoneId"`
	Children         []addTaskArg `json:"children"`
}

type linkArg struct {
	Pred        string `json:"pred"`
	Succ        string `json:"succ"`
	Type        string `json:"type"`
	LagHalfDays *int   `json:"lagHalfDays"`
}

func (r *AgentRun) opAddTasks(_ context.Context, _ string, raw json.RawMessage) (any, error) {
	var args struct {
		ParentID     string       `json:"parentId"`
		Tasks        []addTaskArg `json:"tasks"`
		Dependencies []linkArg    `json:"dependencies"`
	}
	if err := parseArgs(raw, &args); err != nil {
		return nil, err
	}
	if len(args.Tasks) == 0 {
		return nil, errors.New("tasks is empty")
	}
	// Temp ids are assigned up front so children and dependencies can refer to them.
	refs := map[string]string{}
	return r.edit(func(d *projectDraft) ([]ProposalOp, error) {
		var ops []ProposalOp
		var walk func(parent string, items []addTaskArg) error
		walk = func(parent string, items []addTaskArg) error {
			for _, it := range items {
				id := d.nextTempID(tempTaskPrefix)
				if it.Ref != "" {
					if _, dup := refs[it.Ref]; dup {
						return fmt.Errorf("ref %q is used twice", it.Ref)
					}
					refs[it.Ref] = id
				}
				title := it.Title
				op := ProposalOp{Op: OpAddTask, TaskID: id, ParentID: parent, Title: &title, DurationHalfDays: it.DurationHalfDays,
					Priority: it.Priority, AssigneeID: it.Assignee, InternalNote: it.Notes, Description: it.Description, MilestoneID: it.MilestoneID}
				ops = append(ops, op)
				if err := walk(id, it.Children); err != nil {
					return err
				}
			}
			return nil
		}
		if err := walk(strings.TrimSpace(args.ParentID), args.Tasks); err != nil {
			return nil, err
		}
		for _, l := range args.Dependencies {
			ops = append(ops, linkOp(l, refs))
		}
		return ops, nil
	}, func(applied []ProposalOp) map[string]any {
		created := make([]map[string]string, 0, len(applied))
		for _, op := range applied {
			if op.Op == OpAddTask {
				created = append(created, map[string]string{"id": op.TaskID, "title": *op.Title})
			}
		}
		return map[string]any{"refs": refs, "created": created}
	})
}

func linkOp(l linkArg, refs map[string]string) ProposalOp {
	resolve := func(s string) string {
		s = strings.TrimSpace(s)
		if id, ok := refs[s]; ok {
			return id
		}
		return s
	}
	return ProposalOp{Op: OpLinkDep, PredID: resolve(l.Pred), SuccID: resolve(l.Succ), DepType: l.Type, LagHalfDays: l.LagHalfDays}
}

func (r *AgentRun) opUpdateTasks(_ context.Context, _ string, raw json.RawMessage) (any, error) {
	var args struct {
		Updates []struct {
			TaskID           string  `json:"taskId"`
			Title            *string `json:"title"`
			DurationHalfDays *int    `json:"durationHalfDays"`
			Priority         string  `json:"priority"`
			Assignee         *string `json:"assignee"`
			Notes            *string `json:"notes"`
			Description      *string `json:"description"`
			MilestoneID      *string `json:"milestoneId"`
			Status           string  `json:"status"`
			ProgressPct      *int    `json:"progressPct"`
		} `json:"updates"`
	}
	if err := parseArgs(raw, &args); err != nil {
		return nil, err
	}
	return r.edit(func(*projectDraft) ([]ProposalOp, error) {
		var ops []ProposalOp
		for _, u := range args.Updates {
			if u.Title != nil || u.DurationHalfDays != nil || u.Priority != "" || u.Assignee != nil || u.Notes != nil || u.Description != nil || u.MilestoneID != nil {
				ops = append(ops, ProposalOp{Op: OpUpdateTask, TaskID: u.TaskID, Title: u.Title, DurationHalfDays: u.DurationHalfDays,
					Priority: u.Priority, AssigneeID: u.Assignee, InternalNote: u.Notes, Description: u.Description, MilestoneID: u.MilestoneID})
			}
			if u.Status != "" || u.ProgressPct != nil {
				ops = append(ops, ProposalOp{Op: OpSetStatus, TaskID: u.TaskID, Status: u.Status, ProgressPct: u.ProgressPct})
			}
		}
		return ops, nil
	}, nil)
}

func (r *AgentRun) opMoveTask(_ context.Context, _ string, raw json.RawMessage) (any, error) {
	var args struct {
		TaskID   string  `json:"taskId"`
		ParentID *string `json:"parentId"`
		AfterID  string  `json:"afterId"`
	}
	if err := parseArgs(raw, &args); err != nil {
		return nil, err
	}
	return r.edit(func(d *projectDraft) ([]ProposalOp, error) {
		t, err := d.task(args.TaskID)
		if err != nil {
			return nil, err
		}
		parent := t.ParentID
		if args.ParentID != nil {
			parent = *args.ParentID
		}
		return []ProposalOp{{Op: OpMoveTask, TaskID: t.ID, ParentID: parent, AfterID: args.AfterID}}, nil
	}, nil)
}

func (r *AgentRun) opDeleteTasks(_ context.Context, _ string, raw json.RawMessage) (any, error) {
	var args struct {
		TaskIDs []string `json:"taskIds"`
	}
	if err := parseArgs(raw, &args); err != nil {
		return nil, err
	}
	return r.edit(func(*projectDraft) ([]ProposalOp, error) {
		ops := make([]ProposalOp, len(args.TaskIDs))
		for i, id := range args.TaskIDs {
			ops[i] = ProposalOp{Op: OpDeleteTask, TaskID: id}
		}
		return ops, nil
	}, nil)
}

func (r *AgentRun) opLinkDependencies(_ context.Context, _ string, raw json.RawMessage) (any, error) {
	var args struct {
		Links []linkArg `json:"links"`
	}
	if err := parseArgs(raw, &args); err != nil {
		return nil, err
	}
	return r.edit(func(*projectDraft) ([]ProposalOp, error) {
		ops := make([]ProposalOp, len(args.Links))
		for i, l := range args.Links {
			ops[i] = linkOp(l, nil)
		}
		return ops, nil
	}, func(applied []ProposalOp) map[string]any {
		ids := make([]string, len(applied))
		for i, op := range applied {
			ids[i] = op.DepID
		}
		return map[string]any{"depIds": ids}
	})
}

func (r *AgentRun) opUpdateDependency(_ context.Context, _ string, raw json.RawMessage) (any, error) {
	var args struct {
		DepID       string `json:"depId"`
		Pred        string `json:"pred"`
		Succ        string `json:"succ"`
		Type        string `json:"type"`
		LagHalfDays *int   `json:"lagHalfDays"`
	}
	if err := parseArgs(raw, &args); err != nil {
		return nil, err
	}
	return r.edit(func(*projectDraft) ([]ProposalOp, error) {
		return []ProposalOp{{Op: OpUpdateDep, DepID: args.DepID, PredID: args.Pred, SuccID: args.Succ, DepType: args.Type, LagHalfDays: args.LagHalfDays}}, nil
	}, nil)
}

func (r *AgentRun) opUnlinkDependencies(_ context.Context, _ string, raw json.RawMessage) (any, error) {
	var args struct {
		DepIDs []string `json:"depIds"`
		Pairs  []struct {
			Pred string `json:"pred"`
			Succ string `json:"succ"`
		} `json:"pairs"`
	}
	if err := parseArgs(raw, &args); err != nil {
		return nil, err
	}
	return r.edit(func(*projectDraft) ([]ProposalOp, error) {
		var ops []ProposalOp
		for _, id := range args.DepIDs {
			ops = append(ops, ProposalOp{Op: OpUnlinkDep, DepID: id})
		}
		for _, p := range args.Pairs {
			ops = append(ops, ProposalOp{Op: OpUnlinkDep, PredID: p.Pred, SuccID: p.Succ})
		}
		return ops, nil
	}, nil)
}

func (r *AgentRun) opDiscard(_ context.Context, _ string, _ json.RawMessage) (any, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := len(r.draft.ops)
	r.draft = r.pristine.clone()
	r.proposedOps = 0
	return map[string]any{"discarded": n, "schedule": r.scheduleBrief(r.draft.base)}, nil
}

func (r *AgentRun) opPropose(ctx context.Context, callID string, raw json.RawMessage) (any, error) {
	var args struct {
		Title string `json:"title"`
	}
	if err := parseArgs(raw, &args); err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.draft.ops) == 0 {
		return nil, errors.New("the draft has no changes to propose")
	}
	if r.proposal != nil && r.proposedOps == len(r.draft.ops) {
		return nil, fmt.Errorf("these changes are already proposed (%s); change the draft first", r.proposal.ProposalID)
	}
	dto, err := r.proposeLocked(ctx, callID, args.Title)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"proposalId":          dto.ProposalID,
		"status":              dto.Status,
		"changes":             len(dto.Changes),
		"finishDeltaWorkDays": float64(dto.DryRunDiff.ProjectEndDeltaHalfDays) / 2,
		"expiresInMinutes":    proposalTTLMs / 60000,
		"note":                "The user now sees the proposal card and decides; nothing is applied until they confirm.",
	}, nil
}

// proposeLocked stores the draft's ops as the run's proposal (replacing the previous one) and
// shows it to the user. The confirm token goes only to the web client, never to the model.
func (r *AgentRun) proposeLocked(ctx context.Context, callID, title string) (*ProposalDTO, error) {
	prompt := strings.TrimSpace(title)
	if prompt == "" {
		prompt = r.req.Prompt
	}
	meta := proposalMeta{EngineMode: r.engineMode, Prompt: prompt}
	if r.proposal != nil {
		meta.Supersedes = r.proposal.ProposalID
	}
	dto, err := r.svc.storeProposal(ctx, r.rc, r.draft, meta)
	if err != nil {
		return nil, err
	}
	r.proposal = dto
	r.proposedOps = len(r.draft.ops)
	turn := r.turn.current()
	r.recordStepLocked(AgentStepTrace{ID: callID, Turn: turn, Kind: "proposal", Tool: "propose_changes", Title: "待确认提案",
		Message: fmt.Sprintf("%d 项变更 · 完工 %s", len(dto.Changes), dto.DryRunDiff.ProjectEndDeltaWorkDaysTxt)})
	if r.emit != nil {
		r.emit("ai.proposal", map[string]any{"callId": callID, "proposal": dto})
	}
	return dto, nil
}

// ---------------------------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------------------------

// toolResult turns an op result into the tool observation; errors go back to the model.
func toolResult(v any, err error) reactagent.ToolResult {
	if err != nil {
		return toolError(err)
	}
	out, err := marshalJSON(v)
	if err != nil {
		return toolError(err)
	}
	return reactagent.ToolResult{Content: out}
}

func toolError(err error) reactagent.ToolResult {
	return reactagent.ToolResult{Content: err.Error(), IsError: true}
}

// marshalJSON encodes without HTML escaping, so titles such as "A & B <v2>" reach the model verbatim.
func marshalJSON(v any) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "", err
	}
	return strings.TrimRight(buf.String(), "\n"), nil
}

// parseArgs decodes tool arguments; absent arguments leave dst zero.
func parseArgs(raw json.RawMessage, dst any) error {
	if s := strings.TrimSpace(string(raw)); s == "" || s == "null" {
		return nil
	}
	if err := reactagent.ParseToolArgs(raw, dst); err != nil {
		return fmt.Errorf("invalid arguments: %w", err)
	}
	return nil
}

func objectSchema(props map[string]any, required ...string) map[string]any {
	if props == nil {
		props = map[string]any{}
	}
	s := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

func stringArraySchema(desc string) map[string]any {
	return map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": desc}
}

func enumString(values ...string) map[string]any {
	return map[string]any{"type": "string", "enum": values}
}

// ---------------------------------------------------------------------------------------------
// Tool call streaming previews
// ---------------------------------------------------------------------------------------------

var streamingLabelRe = regexp.MustCompile(`"(?:title|name|script|taskId|pred|succ)"\s*:\s*"([^"\\]{1,48})"`)

// toolStreamTracker turns streamed tool-call arguments into short throttled previews.
type toolStreamTracker struct {
	mu       sync.Mutex
	bufByID  map[string]*strings.Builder
	lastEmit map[string]time.Time
}

func newToolStreamTracker() *toolStreamTracker {
	return &toolStreamTracker{bufByID: map[string]*strings.Builder{}, lastEmit: map[string]time.Time{}}
}

func (tr *toolStreamTracker) appendAndSummarize(callID, delta string) (string, bool) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	key := callID
	if key == "" {
		key = "_default"
	}
	b, ok := tr.bufByID[key]
	if !ok {
		b = &strings.Builder{}
		tr.bufByID[key] = b
	}
	if b.Len() < 32768 {
		b.WriteString(delta)
	}
	now := time.Now()
	if last, exists := tr.lastEmit[key]; exists && now.Sub(last) < 160*time.Millisecond {
		return "", false
	}
	matches := streamingLabelRe.FindAllStringSubmatch(b.String(), -1)
	var seen []string
	dedup := map[string]bool{}
	for i := len(matches) - 1; i >= 0 && len(seen) < 4; i-- {
		val := strings.TrimSpace(matches[i][1])
		if val == "" || dedup[val] {
			continue
		}
		dedup[val] = true
		seen = append([]string{val}, seen...)
	}
	if len(seen) == 0 {
		return "", false
	}
	tr.lastEmit[key] = now
	return strings.Join(seen, " · "), true
}

func (tr *toolStreamTracker) clear(callID string) {
	tr.mu.Lock()
	delete(tr.bufByID, callID)
	delete(tr.lastEmit, callID)
	tr.mu.Unlock()
}
