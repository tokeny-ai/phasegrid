package ai

import (
	"context"
	"database/sql"
	"encoding/json"
	"math"
	"strings"

	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
)

// D09 read-only Agent tools (D09 §5): allow the project copilot and inline scripts to inspect
// RAID register items, timesheet planned-vs-actual summaries, agile sprints, task checklists,
// cross-project external dependencies, and attachment metadata while keeping strict tenant isolation
// and human-in-the-loop proposal boundaries.

func (r *AgentRun) d09ReadTools() []toolDef {
	return []toolDef{
		{
			name:        "list_raid_items",
			script:      "raid",
			description: "List RAID register items (risk, issue, assumption, decision) of the SAVED project, plus 5x5 high/critical summary counts. Optional filters: itemType, status, level.",
			params: objectSchema(map[string]any{
				"itemType": enumString("risk", "issue", "assumption", "decision"),
				"status":   enumString("identified", "mitigating", "closed", "escalated_to_issue"),
				"level":    enumString("low", "medium", "high", "critical"),
				"limit":    map[string]any{"type": "integer", "minimum": 1, "maximum": 100},
			}),
			op: r.opListRAIDItems,
		},
		{
			name:        "timesheet_summary",
			script:      "timesheet",
			description: "Summarize logged vs planned hours for the SAVED project, including total logged hours, total planned hours, variance, and top overrun tasks.",
			params:      objectSchema(nil),
			op:          r.opTimesheetSummary,
		},
		{
			name:        "list_sprints",
			script:      "sprints",
			description: "List agile sprints of the SAVED project with status, dates, capacity points, committed/completed story points, and task counts.",
			params: objectSchema(map[string]any{
				"status": enumString("planning", "active", "closed"),
			}),
			op: r.opListSprints,
		},
		{
			name:        "list_task_checklists",
			script:      "checklists",
			description: "Inspect checklist items and completion ratios of the SAVED project. Pass optional taskIds (up to 20) to filter specific tasks.",
			params: objectSchema(map[string]any{
				"taskIds": stringArraySchema("Optional task ids to filter (up to 20)"),
			}),
			op: r.opListTaskChecklists,
		},
		{
			name:        "list_cross_dependencies",
			script:      "crossDeps",
			description: "List external cross-project dependencies (upstream predecessors in other projects and downstream successors in other projects) affecting the SAVED project.",
			params:      objectSchema(nil),
			op:          r.opListCrossDependencies,
		},
		{
			name:        "list_task_attachments",
			script:      "attachments",
			description: "List attachment file metadata (fileName, mimeType, sizeBytes, ownerType, ownerId) of the SAVED project. Optional ownerId filters to a single task/milestone/raid item.",
			params: objectSchema(map[string]any{
				"ownerId": strSchema,
				"limit":   map[string]any{"type": "integer", "minimum": 1, "maximum": 100},
			}),
			op: r.opListTaskAttachments,
		},
	}
}

func (r *AgentRun) opListRAIDItems(ctx context.Context, _ string, raw json.RawMessage) (any, error) {
	if r.svc == nil || r.svc.db == nil {
		return map[string]any{"total": 0, "items": []any{}}, nil
	}
	var args struct {
		ItemType string `json:"itemType"`
		Status   string `json:"status"`
		Level    string `json:"level"`
		Limit    int    `json:"limit"`
	}
	if err := parseArgs(raw, &args); err != nil {
		return nil, err
	}
	limit := args.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 100 {
		limit = 100
	}

	var q strings.Builder
	qArgs := []any{r.rc.TenantID, r.projectID}
	q.WriteString(`
		SELECT r.id, r.item_type, r.title, r.probability, r.impact, r.level, r.status,
		       COALESCE(u.display_name, ''), r.due_date, r.linked_task_id, r.mitigation, r.source_rule_code
		FROM phg_raid_items r
		LEFT JOIN phg_users u ON u.id = r.owner_id AND u.tenant_id = r.tenant_id
		WHERE r.tenant_id = ? AND r.project_id = ?`)
	if v := strings.TrimSpace(args.ItemType); v != "" {
		q.WriteString(` AND r.item_type = ?`)
		qArgs = append(qArgs, v)
	}
	if v := strings.TrimSpace(args.Status); v != "" {
		q.WriteString(` AND r.status = ?`)
		qArgs = append(qArgs, v)
	}
	if v := strings.TrimSpace(args.Level); v != "" {
		q.WriteString(` AND r.level = ?`)
		qArgs = append(qArgs, v)
	}
	q.WriteString(` ORDER BY (r.probability * r.impact) DESC, r.updated_at_ms DESC LIMIT ?`)
	qArgs = append(qArgs, limit)

	rows, err := r.svc.db.QueryContext(ctx, q.String(), qArgs...)
	if err != nil {
		return map[string]any{"total": 0, "items": []any{}}, nil
	}
	defer func() { _ = rows.Close() }()

	items := make([]map[string]any, 0)
	highOrCritOpen := 0
	for rows.Next() {
		var id, itemType, title, level, status, ownerName, dueDate, linkedTaskID, mitigation, ruleCode string
		var prob, impact int
		if err := rows.Scan(&id, &itemType, &title, &prob, &impact, &level, &status, &ownerName, &dueDate, &linkedTaskID, &mitigation, &ruleCode); err != nil {
			continue
		}
		if status != "closed" && (level == "high" || level == "critical") {
			highOrCritOpen++
		}
		items = append(items, map[string]any{
			"id":             id,
			"itemType":       itemType,
			"title":          title,
			"probability":    prob,
			"impact":         impact,
			"score":          prob * impact,
			"level":          level,
			"status":         status,
			"owner":          ownerName,
			"dueDate":        dueDate,
			"linkedTaskId":   linkedTaskID,
			"mitigation":     truncateRunes(mitigation, 240),
			"sourceRuleCode": ruleCode,
		})
	}
	return map[string]any{
		"total":              len(items),
		"openHighOrCritical": highOrCritOpen,
		"items":              items,
	}, nil
}

func (r *AgentRun) opTimesheetSummary(ctx context.Context, _ string, _ json.RawMessage) (any, error) {
	if r.svc == nil || r.svc.db == nil {
		return map[string]any{"plannedHours": 0, "loggedHours": 0, "overrunTasks": []any{}}, nil
	}
	// Logged minutes by task for this project
	loggedByTask := make(map[string]int)
	var totalLoggedMin int
	if rows, err := r.svc.db.QueryContext(ctx, `
		SELECT COALESCE(task_id, ''), COALESCE(SUM(minutes), 0)
		FROM phg_timesheet_entries
		WHERE tenant_id = ? AND project_id = ?
		GROUP BY task_id`, r.rc.TenantID, r.projectID); err == nil {
		for rows.Next() {
			var tid string
			var mins int
			if rows.Scan(&tid, &mins) == nil {
				totalLoggedMin += mins
				if tid != "" {
					loggedByTask[tid] = mins
				}
			}
		}
		_ = rows.Close()
	}

	var totalPlannedHours float64
	overrunTasks := make([]map[string]any, 0)
	if rows, err := r.svc.db.QueryContext(ctx, `
		SELECT id, title, duration_half_days, allocation_pct, planned_hours_override_tenths
		FROM phg_tasks
		WHERE tenant_id = ? AND project_id = ? AND is_summary = 0 AND status <> 'cancelled'`,
		r.rc.TenantID, r.projectID); err == nil {
		for rows.Next() {
			var tid, title string
			var durHD, allocPct int
			var ov sql.NullInt64
			if rows.Scan(&tid, &title, &durHD, &allocPct, &ov) != nil {
				continue
			}
			var planned float64
			if ov.Valid {
				planned = float64(ov.Int64) / 10.0
			} else {
				planned = float64(durHD) * 4.0 * float64(allocPct) / 100.0
			}
			totalPlannedHours += planned
			loggedH := float64(loggedByTask[tid]) / 60.0
			if planned > 0 && loggedH > planned && len(overrunTasks) < 15 {
				overrunTasks = append(overrunTasks, map[string]any{
					"taskId":       tid,
					"title":        title,
					"plannedHours": math.Round(planned*10) / 10,
					"loggedHours":  math.Round(loggedH*10) / 10,
					"overrunHours": math.Round((loggedH-planned)*10) / 10,
				})
			}
		}
		_ = rows.Close()
	}

	loggedHours := math.Round((float64(totalLoggedMin)/60.0)*10) / 10
	plannedHours := math.Round(totalPlannedHours*10) / 10
	return map[string]any{
		"plannedHours":  plannedHours,
		"loggedHours":   loggedHours,
		"varianceHours": math.Round((loggedHours-plannedHours)*10) / 10,
		"overrunCount":  len(overrunTasks),
		"overrunTasks":  overrunTasks,
	}, nil
}

func (r *AgentRun) opListSprints(ctx context.Context, _ string, raw json.RawMessage) (any, error) {
	if r.svc == nil || r.svc.db == nil {
		return map[string]any{"total": 0, "sprints": []any{}}, nil
	}
	var args struct {
		Status string `json:"status"`
	}
	if err := parseArgs(raw, &args); err != nil {
		return nil, err
	}
	query := `
		SELECT id, name, goal, start_date, end_date, status, capacity_points
		FROM phg_sprints
		WHERE tenant_id = ? AND project_id = ?`
	qArgs := []any{r.rc.TenantID, r.projectID}
	if v := strings.TrimSpace(args.Status); v != "" {
		query += ` AND status = ?`
		qArgs = append(qArgs, v)
	}
	query += ` ORDER BY start_date DESC, created_at_ms DESC LIMIT 30`

	rows, err := r.svc.db.QueryContext(ctx, query, qArgs...)
	if err != nil {
		return map[string]any{"total": 0, "sprints": []any{}}, nil
	}

	type sprintRow struct {
		id, name, goal, startDate, endDate, status string
		capPts                                     int
	}
	rawSprints := make([]sprintRow, 0)
	for rows.Next() {
		var sr sprintRow
		if rows.Scan(&sr.id, &sr.name, &sr.goal, &sr.startDate, &sr.endDate, &sr.status, &sr.capPts) != nil {
			continue
		}
		rawSprints = append(rawSprints, sr)
	}
	_ = rows.Close()

	sprints := make([]map[string]any, 0, len(rawSprints))
	for _, sr := range rawSprints {
		var totalTasks, doneTasks, totalPts, donePts int
		_ = r.svc.db.QueryRowContext(ctx, `
			SELECT COUNT(1),
			       COALESCE(SUM(CASE WHEN t.status = 'done' THEN 1 ELSE 0 END), 0),
			       COALESCE(SUM(si.story_points), 0),
			       COALESCE(SUM(CASE WHEN t.status = 'done' THEN si.story_points ELSE 0 END), 0)
			FROM phg_sprint_items si
			JOIN phg_tasks t ON t.id = si.task_id AND t.tenant_id = si.tenant_id
			WHERE si.tenant_id = ? AND si.project_id = ? AND si.sprint_id = ? AND si.removed_at_ms = 0`,
			r.rc.TenantID, r.projectID, sr.id,
		).Scan(&totalTasks, &doneTasks, &totalPts, &donePts)

		sprints = append(sprints, map[string]any{
			"id":              sr.id,
			"name":            sr.name,
			"goal":            truncateRunes(sr.goal, 200),
			"startDate":       sr.startDate,
			"endDate":         sr.endDate,
			"status":          sr.status,
			"capacityPoints":  sr.capPts,
			"totalTasks":      totalTasks,
			"completedTasks":  doneTasks,
			"totalPoints":     totalPts,
			"completedPoints": donePts,
		})
	}
	return map[string]any{"total": len(sprints), "sprints": sprints}, nil
}

func (r *AgentRun) opListTaskChecklists(ctx context.Context, _ string, raw json.RawMessage) (any, error) {
	if r.svc == nil || r.svc.db == nil {
		return map[string]any{"tasks": []any{}}, nil
	}
	var args struct {
		TaskIDs []string `json:"taskIds"`
	}
	if err := parseArgs(raw, &args); err != nil {
		return nil, err
	}

	qArgs := []any{r.rc.TenantID, r.projectID}
	query := `
		SELECT ci.task_id, t.title, ci.title, ci.done
		FROM phg_task_checklist_items ci
		JOIN phg_tasks t ON t.id = ci.task_id AND t.tenant_id = ci.tenant_id
		WHERE ci.tenant_id = ? AND ci.project_id = ?`
	if len(args.TaskIDs) > 0 {
		limit := min(len(args.TaskIDs), 20)
		ph := make([]string, limit)
		for i := 0; i < limit; i++ {
			ph[i] = "?"
			qArgs = append(qArgs, args.TaskIDs[i])
		}
		query += ` AND ci.task_id IN (` + strings.Join(ph, ",") + `)`
	}
	query += ` ORDER BY ci.task_id ASC, ci.position ASC LIMIT 200`

	rows, err := r.svc.db.QueryContext(ctx, query, qArgs...)
	if err != nil {
		return map[string]any{"tasks": []any{}}, nil
	}
	defer func() { _ = rows.Close() }()

	type taskChk struct {
		TaskID    string           `json:"taskId"`
		TaskTitle string           `json:"taskTitle"`
		Total     int              `json:"total"`
		Done      int              `json:"done"`
		Items     []map[string]any `json:"items"`
	}
	byTask := make(map[string]*taskChk)
	order := make([]string, 0)
	for rows.Next() {
		var tid, tTitle, itemTitle string
		var done int
		if rows.Scan(&tid, &tTitle, &itemTitle, &done) != nil {
			continue
		}
		entry, ok := byTask[tid]
		if !ok {
			entry = &taskChk{TaskID: tid, TaskTitle: tTitle, Items: make([]map[string]any, 0)}
			byTask[tid] = entry
			order = append(order, tid)
		}
		entry.Total++
		if done == 1 {
			entry.Done++
		}
		entry.Items = append(entry.Items, map[string]any{
			"title": itemTitle,
			"done":  done == 1,
		})
	}
	out := make([]*taskChk, 0, len(order))
	for _, tid := range order {
		out = append(out, byTask[tid])
	}
	return map[string]any{"tasks": out}, nil
}

func (r *AgentRun) opListCrossDependencies(ctx context.Context, _ string, _ json.RawMessage) (any, error) {
	if r.svc == nil || r.svc.db == nil {
		return map[string]any{"upstream": []any{}, "downstream": []any{}}, nil
	}
	rows, err := r.svc.db.QueryContext(ctx, `
		SELECT cd.id, cd.pred_project_id, COALESCE(pp.name, ''), COALESCE(pp.workspace_id, ''),
		       COALESCE(pp.visibility, 'workspace'), COALESCE(pwm.role, ''), COALESCE(ppm.role, ''),
		       cd.pred_target_type, cd.pred_target_id,
		       cd.succ_project_id, COALESCE(sp.name, ''), COALESCE(sp.workspace_id, ''),
		       COALESCE(sp.visibility, 'workspace'), COALESCE(swm.role, ''), COALESCE(spm.role, ''),
		       cd.succ_task_id, COALESCE(st.title, ''),
		       cd.dep_type, cd.lag_half_days
		FROM phg_cross_dependencies cd
		LEFT JOIN phg_projects pp ON pp.id = cd.pred_project_id AND pp.tenant_id = cd.tenant_id
		LEFT JOIN phg_projects sp ON sp.id = cd.succ_project_id AND sp.tenant_id = cd.tenant_id
		LEFT JOIN phg_tasks st ON st.id = cd.succ_task_id AND st.tenant_id = cd.tenant_id
		LEFT JOIN phg_workspace_members pwm ON pwm.tenant_id = pp.tenant_id AND pwm.workspace_id = pp.workspace_id AND pwm.user_id = ?
		LEFT JOIN phg_project_members ppm ON ppm.tenant_id = pp.tenant_id AND ppm.project_id = pp.id AND ppm.user_id = ?
		LEFT JOIN phg_workspace_members swm ON swm.tenant_id = sp.tenant_id AND swm.workspace_id = sp.workspace_id AND swm.user_id = ?
		LEFT JOIN phg_project_members spm ON spm.tenant_id = sp.tenant_id AND spm.project_id = sp.id AND spm.user_id = ?
		WHERE cd.tenant_id = ? AND (cd.pred_project_id = ? OR cd.succ_project_id = ?)
		ORDER BY cd.created_at_ms DESC LIMIT 100`,
		r.rc.ActorID, r.rc.ActorID, r.rc.ActorID, r.rc.ActorID,
		r.rc.TenantID, r.projectID, r.projectID)
	if err != nil {
		return map[string]any{"upstream": []any{}, "downstream": []any{}}, nil
	}
	defer func() { _ = rows.Close() }()

	canAccessProject := func(prjID, wsID, visibility, wsRole, prjRole string) bool {
		if !r.rc.IsProjectAllowed(prjID) {
			return false
		}
		if r.rc.PrincipalType == reqctx.PrincipalSystem {
			return true
		}
		if r.rc.IsKeyOrAgent() && r.rc.BoundWorkspace != "" && wsID != r.rc.BoundWorkspace {
			return false
		}
		if wsRole == "" {
			return false
		}
		if wsRole == "owner" || wsRole == "admin" {
			return true
		}
		if visibility == "private" {
			return prjRole != ""
		}
		return true
	}

	upstream := make([]map[string]any, 0)
	downstream := make([]map[string]any, 0)
	for rows.Next() {
		var id, predPrjID, predPrjName, predWsID, predVis, predWsRole, predPrjRole, predType, predTargetID string
		var succPrjID, succPrjName, succWsID, succVis, succWsRole, succPrjRole, succTaskID, succTaskTitle, depType string
		var lag int
		if rows.Scan(
			&id, &predPrjID, &predPrjName, &predWsID, &predVis, &predWsRole, &predPrjRole,
			&predType, &predTargetID,
			&succPrjID, &succPrjName, &succWsID, &succVis, &succWsRole, &succPrjRole,
			&succTaskID, &succTaskTitle, &depType, &lag,
		) != nil {
			continue
		}
		if !canAccessProject(predPrjID, predWsID, predVis, predWsRole, predPrjRole) ||
			!canAccessProject(succPrjID, succWsID, succVis, succWsRole, succPrjRole) {
			continue
		}
		rec := map[string]any{
			"id":              id,
			"predProjectId":   predPrjID,
			"predProjectName": predPrjName,
			"predTargetType":  predType,
			"predTargetId":    predTargetID,
			"succProjectId":   succPrjID,
			"succProjectName": succPrjName,
			"succTaskId":      succTaskID,
			"succTaskTitle":   succTaskTitle,
			"depType":         depType,
			"lagHalfDays":     lag,
		}
		if succPrjID == r.projectID {
			upstream = append(upstream, rec)
		} else {
			downstream = append(downstream, rec)
		}
	}
	return map[string]any{
		"upstreamCount":   len(upstream),
		"downstreamCount": len(downstream),
		"upstream":        upstream,
		"downstream":      downstream,
	}, nil
}

func (r *AgentRun) opListTaskAttachments(ctx context.Context, _ string, raw json.RawMessage) (any, error) {
	if r.svc == nil || r.svc.db == nil {
		return map[string]any{"total": 0, "attachments": []any{}}, nil
	}
	var args struct {
		OwnerID string `json:"ownerId"`
		Limit   int    `json:"limit"`
	}
	if err := parseArgs(raw, &args); err != nil {
		return nil, err
	}
	limit := args.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 100 {
		limit = 100
	}
	query := `
		SELECT a.id, a.owner_type, a.owner_id, a.file_name, a.mime_type, a.size_bytes,
		       COALESCE(u.display_name, ''), a.created_at_ms
		FROM phg_attachments a
		LEFT JOIN phg_users u ON u.id = a.uploaded_by AND u.tenant_id = a.tenant_id
		WHERE a.tenant_id = ? AND a.project_id = ?`
	qArgs := []any{r.rc.TenantID, r.projectID}
	if v := strings.TrimSpace(args.OwnerID); v != "" {
		query += ` AND a.owner_id = ?`
		qArgs = append(qArgs, v)
	}
	query += ` ORDER BY a.created_at_ms DESC LIMIT ?`
	qArgs = append(qArgs, limit)

	rows, err := r.svc.db.QueryContext(ctx, query, qArgs...)
	if err != nil {
		return map[string]any{"total": 0, "attachments": []any{}}, nil
	}
	defer func() { _ = rows.Close() }()

	atts := make([]map[string]any, 0)
	for rows.Next() {
		var id, ownerType, ownerID, fileName, mimeType, uploader string
		var sizeBytes, createdAt int64
		if rows.Scan(&id, &ownerType, &ownerID, &fileName, &mimeType, &sizeBytes, &uploader, &createdAt) != nil {
			continue
		}
		atts = append(atts, map[string]any{
			"id":          id,
			"ownerType":   ownerType,
			"ownerId":     ownerID,
			"fileName":    fileName,
			"mimeType":    mimeType,
			"sizeBytes":   sizeBytes,
			"uploadedBy":  uploader,
			"createdAtMs": createdAt,
		})
	}
	return map[string]any{"total": len(atts), "attachments": atts}, nil
}
