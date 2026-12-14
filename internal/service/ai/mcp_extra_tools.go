package ai

import (
	"context"
	"math"
	"strings"
	"time"

	"github.com/tokeny-ai/phasegrid/internal/domain/cpm"
	"github.com/tokeny-ai/phasegrid/internal/domain/project"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
	"github.com/tokeny-ai/phasegrid/internal/service/agile"
	"github.com/tokeny-ai/phasegrid/internal/service/raid"
	"github.com/tokeny-ai/phasegrid/internal/service/taskextras"
	"github.com/tokeny-ai/phasegrid/internal/service/timesheet"
)

func (s *Service) newTaskExtrasSvc() *taskextras.Service {
	return taskextras.NewService(taskextras.Config{
		DB:          s.db,
		ProjectSvc:  s.prjSvc,
		Events:      s.events,
		Audit:       s.audit,
		Broadcaster: s.roomNotifier,
		IDGen:       s.idGen,
		NowFunc:     s.nowFunc,
	})
}

func (s *Service) newRAIDSvc() *raid.Service {
	return raid.NewService(raid.Config{
		DB:           s.db,
		ProjectSvc:   s.prjSvc,
		RoomNotifier: s.roomNotifier,
		Events:       s.events,
		Audit:        s.audit,
		NowFunc:      s.nowFunc,
	})
}

func (s *Service) newAgileSvc() *agile.Service {
	return agile.NewService(agile.Config{
		DB:      s.db,
		Events:  s.events,
		Audit:   s.audit,
		NowFunc: s.nowFunc,
	})
}

func (s *Service) newTimesheetSvc() *timesheet.Service {
	return timesheet.NewService(timesheet.Config{
		DB:      s.db,
		Events:  s.events,
		Audit:   s.audit,
		NowFunc: s.nowFunc,
	})
}

func (s *Service) resolveMCPWorkspaceID(ctx context.Context, rc reqctx.RequestContext, explicit string) string {
	if ws := strings.TrimSpace(explicit); ws != "" {
		return ws
	}
	if rc.BoundWorkspace != "" {
		return rc.BoundWorkspace
	}
	var wsID string
	_ = s.db.QueryRowContext(ctx, `
		SELECT wm.workspace_id
		FROM phg_workspace_members wm
		JOIN phg_workspaces w ON w.tenant_id = wm.tenant_id AND w.id = wm.workspace_id
		WHERE wm.tenant_id = ? AND wm.user_id = ?
		ORDER BY w.is_default DESC, wm.joined_at_ms ASC LIMIT 1`,
		rc.TenantID, rc.ActorID,
	).Scan(&wsID)
	return wsID
}

func (s *Service) executeExtraMCPTool(ctx context.Context, rc reqctx.RequestContext, toolName string, args map[string]any) (bool, any, int, string, string) {
	strArg := func(k string) string {
		v, _ := args[k].(string)
		return strings.TrimSpace(v)
	}
	intArg := func(k string) (int, bool) {
		if v, ok := args[k].(float64); ok {
			return int(v), true
		}
		return 0, false
	}
	boolArg := func(k string) (bool, bool) {
		if v, ok := args[k].(bool); ok {
			return v, true
		}
		return false, false
	}

	switch toolName {
	case "phasegrid_create_project":
		if !rc.HasScope("project:write") && !rc.HasScope("task:write") {
			return true, nil, 0, "PHG_AUTH_FORBIDDEN", "密钥缺少 project:write 权限"
		}
		if len(rc.AllowedProjects) > 0 {
			return true, nil, 0, "PHG_AUTH_FORBIDDEN", "受限于单项目白名单的密钥不能新建项目"
		}
		name := strArg("name")
		if name == "" {
			return true, nil, 0, "PHG_PRJ_INVALID_INPUT", "name 不能为空"
		}
		wsID := s.resolveMCPWorkspaceID(ctx, rc, strArg("workspaceId"))
		if rc.IsKeyOrAgent() && rc.BoundWorkspace != "" && wsID != rc.BoundWorkspace {
			return true, nil, 0, "PHG_AUTH_FORBIDDEN", "无权在其他工作空间新建项目"
		}
		startDate := strArg("startDate")
		if startDate == "" {
			startDate = time.UnixMilli(s.nowFunc()).UTC().Add(8 * time.Hour).Format("2006-01-02")
		}
		startNow := true
		if b, ok := boolArg("startImmediately"); ok {
			startNow = b
		}
		prj, err := s.prjSvc.CreateProject(ctx, rc, project.CreateProjectCmd{
			WorkspaceID:      wsID,
			Code:             strArg("code"),
			Name:             name,
			Description:      strArg("description"),
			AnchorStartDate:  startDate,
			TemplateID:       strArg("templateId"),
			StartImmediately: startNow,
		})
		if err != nil {
			ae := errs.AsAppError(err)
			return true, nil, 0, ae.Code, ae.Message
		}
		return true, map[string]any{"project": prj}, 0, "", ""

	case "phasegrid_create_task":
		if !rc.HasScope("task:write") {
			return true, nil, 0, "PHG_AUTH_FORBIDDEN", "密钥缺少 task:write 权限"
		}
		pid := strArg("projectId")
		if !rc.IsProjectAllowed(pid) {
			return true, nil, 0, "PHG_PRJ_NOT_FOUND", "项目不在允许范围内"
		}
		title := strArg("title")
		if title == "" {
			return true, nil, 0, "PHG_PRJ_INVALID_INPUT", "title 不能为空"
		}
		cmd := project.CreateTaskCmd{
			ProjectID:   pid,
			Title:       title,
			Description: strArg("description"),
			Priority:    strArg("priority"),
			Status:      strArg("status"),
		}
		if cmd.Priority == "" {
			cmd.Priority = "medium"
		}
		if parentID := strArg("parentId"); parentID != "" {
			cmd.ParentTaskID = &parentID
		}
		if msID := strArg("milestoneId"); msID != "" {
			cmd.MilestoneID = &msID
		}
		if assignee := strArg("assigneeId"); assignee != "" {
			cmd.AssigneeID = &assignee
		}
		if dur, ok := intArg("durationHalfDays"); ok && dur > 0 {
			cmd.DurationHalfDays = &dur
		}
		if ss, ok := intArg("startSlot"); ok && ss >= 0 {
			cmd.ConstraintStartSlot = &ss
		}
		delta, err := s.prjSvc.CreateTask(ctx, rc, cmd)
		if err != nil {
			ae := errs.AsAppError(err)
			return true, nil, 0, ae.Code, ae.Message
		}
		if s.roomNotifier != nil {
			s.roomNotifier.BroadcastExternalMutation(rc.TenantID, pid, "mcp.create_task", delta.NewRev)
		}
		return true, delta, 0, "", ""

	case "phasegrid_reschedule_task":
		if !rc.HasScope("task:write") {
			return true, nil, 0, "PHG_AUTH_FORBIDDEN", "密钥缺少 task:write 权限"
		}
		pid := strArg("projectId")
		tid := strArg("taskId")
		if !rc.IsProjectAllowed(pid) {
			return true, nil, 0, "PHG_PRJ_NOT_FOUND", "项目不在允许范围内"
		}
		if tid == "" {
			return true, nil, 0, "PHG_PRJ_INVALID_INPUT", "taskId 不能为空"
		}

		var lastDelta *project.MutationDelta
		if ss, hasSS := intArg("startSlot"); hasSS {
			rcmd := project.RescheduleTaskCmd{
				ProjectID:           pid,
				TaskID:              tid,
				ConstraintStartSlot: ss,
			}
			if dur, hasDur := intArg("durationHalfDays"); hasDur && dur > 0 {
				rcmd.DurationHalfDays = &dur
			}
			d, err := s.prjSvc.RescheduleTask(ctx, rc, rcmd)
			if err != nil {
				ae := errs.AsAppError(err)
				return true, nil, 0, ae.Code, ae.Message
			}
			lastDelta = d
		}

		upd := project.UpdateTaskCmd{ProjectID: pid, TaskID: tid}
		hasUpd := false
		if t := strArg("title"); t != "" {
			upd.Title = &t
			hasUpd = true
		}
		if desc, ok := args["description"].(string); ok {
			upd.Description = &desc
			hasUpd = true
		}
		if prio := strArg("priority"); prio != "" {
			upd.Priority = &prio
			hasUpd = true
		}
		if _, hasSS := intArg("startSlot"); !hasSS {
			if dur, hasDur := intArg("durationHalfDays"); hasDur && dur > 0 {
				upd.DurationHalfDays = &dur
				hasUpd = true
			}
		}
		if pct, hasPct := intArg("progressPct"); hasPct {
			upd.ProgressPct = &pct
			hasUpd = true
		}
		if assignee, ok := args["assigneeId"].(string); ok {
			trimmed := strings.TrimSpace(assignee)
			if trimmed == "" {
				var nilPtr *string
				upd.AssigneeID = &nilPtr
			} else {
				p := &trimmed
				upd.AssigneeID = &p
			}
			hasUpd = true
		}
		if hasUpd {
			d, err := s.prjSvc.UpdateTask(ctx, rc, upd)
			if err != nil {
				ae := errs.AsAppError(err)
				return true, nil, 0, ae.Code, ae.Message
			}
			lastDelta = d
		}
		if st := strArg("status"); st != "" {
			var pctPtr *int
			if pct, hasPct := intArg("progressPct"); hasPct {
				pctPtr = &pct
			}
			d, err := s.prjSvc.TransitionTaskStatus(ctx, rc, project.TransitionTaskCmd{
				ProjectID:    pid,
				TaskID:       tid,
				TargetStatus: st,
				ProgressPct:  pctPtr,
			})
			if err != nil {
				ae := errs.AsAppError(err)
				return true, nil, 0, ae.Code, ae.Message
			}
			lastDelta = d
		}
		if lastDelta == nil {
			return true, nil, 0, "PHG_PRJ_INVALID_INPUT", "请至少提供一个待更新字段（startSlot/durationHalfDays/title/priority/status/progressPct/assigneeId/description）"
		}
		if s.roomNotifier != nil {
			s.roomNotifier.BroadcastExternalMutation(rc.TenantID, pid, "mcp.reschedule_task", lastDelta.NewRev)
		}
		return true, lastDelta, 0, "", ""

	case "phasegrid_link_dependency":
		if !rc.HasScope("task:write") {
			return true, nil, 0, "PHG_AUTH_FORBIDDEN", "密钥缺少 task:write 权限"
		}
		pid := strArg("projectId")
		if !rc.IsProjectAllowed(pid) {
			return true, nil, 0, "PHG_PRJ_NOT_FOUND", "项目不在允许范围内"
		}
		action := strings.ToLower(strArg("action"))
		if action == "" {
			action = "create"
		}
		switch action {
		case "create":
			predID := strArg("predecessorId")
			succID := strArg("successorId")
			if predID == "" || succID == "" {
				return true, nil, 0, "PHG_PRJ_INVALID_INPUT", "predecessorId 与 successorId 不能为空"
			}
			depType := cpm.DepType(strings.ToUpper(strArg("type")))
			if depType == "" {
				depType = cpm.DepFS
			}
			lag, _ := intArg("lagHalfDays")
			delta, err := s.prjSvc.LinkDependency(ctx, rc, project.LinkDependencyCmd{
				ProjectID:   pid,
				PredTaskID:  predID,
				SuccTaskID:  succID,
				DepType:     depType,
				LagHalfDays: lag,
			})
			if err != nil {
				ae := errs.AsAppError(err)
				return true, nil, 0, ae.Code, ae.Message
			}
			if s.roomNotifier != nil {
				s.roomNotifier.BroadcastExternalMutation(rc.TenantID, pid, "mcp.link_dependency", delta.NewRev)
			}
			return true, delta, 0, "", ""
		case "delete":
			depID := strArg("dependencyId")
			if depID == "" {
				return true, nil, 0, "PHG_PRJ_INVALID_INPUT", "delete 操作需要 dependencyId"
			}
			delta, err := s.prjSvc.UnlinkDependency(ctx, rc, pid, depID, nil)
			if err != nil {
				ae := errs.AsAppError(err)
				return true, nil, 0, ae.Code, ae.Message
			}
			if s.roomNotifier != nil {
				s.roomNotifier.BroadcastExternalMutation(rc.TenantID, pid, "mcp.unlink_dependency", delta.NewRev)
			}
			return true, delta, 0, "", ""
		default:
			return true, nil, 0, "PHG_PRJ_INVALID_INPUT", "action 仅支持 create / delete"
		}

	case "phasegrid_manage_milestone":
		pid := strArg("projectId")
		if !rc.IsProjectAllowed(pid) {
			return true, nil, 0, "PHG_PRJ_NOT_FOUND", "项目不在允许范围内"
		}
		action := strings.ToLower(strArg("action"))
		if action == "" {
			action = "list"
		}
		switch action {
		case "list":
			if !rc.HasScope("project:read") && !rc.HasScope("task:read") {
				return true, nil, 0, "PHG_AUTH_FORBIDDEN", "密钥缺少 project:read 权限"
			}
			snap, _, err := s.prjSvc.GetCompactSnapshot(ctx, rc, pid, project.SnapshotOpts{IncludeBaseline: "none"})
			if err != nil {
				ae := errs.AsAppError(err)
				return true, nil, 0, ae.Code, ae.Message
			}
			return true, map[string]any{"projectId": pid, "milestones": snap.Milestones}, 0, "", ""
		case "create":
			if !rc.HasScope("task:write") && !rc.HasScope("project:write") {
				return true, nil, 0, "PHG_AUTH_FORBIDDEN", "密钥缺少 task:write 权限"
			}
			name := strArg("name")
			if name == "" {
				name = strArg("title")
			}
			if name == "" {
				return true, nil, 0, "PHG_PRJ_INVALID_INPUT", "里程碑 name 不能为空"
			}
			targetSlot, _ := intArg("targetSlot")
			if targetSlot < 0 {
				targetSlot = 0
			}
			ms, err := s.prjSvc.CreateMilestone(ctx, rc, project.CreateMilestoneCmd{
				ProjectID:   pid,
				Name:        name,
				Description: strArg("description"),
				TargetSlot:  targetSlot,
			})
			if err != nil {
				ae := errs.AsAppError(err)
				return true, nil, 0, ae.Code, ae.Message
			}
			return true, map[string]any{"action": "create", "milestone": ms}, 0, "", ""
		case "update":
			if !rc.HasScope("task:write") && !rc.HasScope("project:write") {
				return true, nil, 0, "PHG_AUTH_FORBIDDEN", "密钥缺少 task:write 权限"
			}
			mid := strArg("milestoneId")
			if mid == "" {
				return true, nil, 0, "PHG_PRJ_INVALID_INPUT", "update 操作需要 milestoneId"
			}
			cmd := project.UpdateMilestoneCmd{ProjectID: pid, MilestoneID: mid}
			if n := strArg("name"); n != "" {
				cmd.Name = &n
			} else if t := strArg("title"); t != "" {
				cmd.Name = &t
			}
			if desc, ok := args["description"].(string); ok {
				cmd.Description = &desc
			}
			if ts, ok := intArg("targetSlot"); ok && ts >= 0 {
				cmd.TargetSlot = &ts
			}
			if st := strArg("status"); st != "" {
				cmd.Status = &st
			}
			ms, err := s.prjSvc.UpdateMilestone(ctx, rc, cmd)
			if err != nil {
				ae := errs.AsAppError(err)
				return true, nil, 0, ae.Code, ae.Message
			}
			return true, map[string]any{"action": "update", "milestone": ms}, 0, "", ""
		case "delete":
			if !rc.HasScope("task:write") && !rc.HasScope("project:write") {
				return true, nil, 0, "PHG_AUTH_FORBIDDEN", "密钥缺少 task:write 权限"
			}
			mid := strArg("milestoneId")
			if mid == "" {
				return true, nil, 0, "PHG_PRJ_INVALID_INPUT", "delete 操作需要 milestoneId"
			}
			if err := s.prjSvc.DeleteMilestone(ctx, rc, pid, mid); err != nil {
				ae := errs.AsAppError(err)
				return true, nil, 0, ae.Code, ae.Message
			}
			return true, map[string]any{"action": "delete", "deleted": true, "milestoneId": mid}, 0, "", ""
		default:
			return true, nil, 0, "PHG_PRJ_INVALID_INPUT", "action 仅支持 list / create / update / delete"
		}

	case "phasegrid_manage_checklist":
		pid := strArg("projectId")
		tid := strArg("taskId")
		if !rc.IsProjectAllowed(pid) {
			return true, nil, 0, "PHG_PRJ_NOT_FOUND", "项目不在允许范围内"
		}
		if tid == "" {
			return true, nil, 0, "PHG_PRJ_INVALID_INPUT", "taskId 不能为空"
		}
		action := strings.ToLower(strArg("action"))
		if action == "" {
			action = "list"
		}
		svc := s.newTaskExtrasSvc()
		switch action {
		case "list":
			if !rc.HasScope("project:read") && !rc.HasScope("task:read") {
				return true, nil, 0, "PHG_AUTH_FORBIDDEN", "密钥缺少 task:read 权限"
			}
			view, err := svc.ListChecklist(ctx, rc, pid, tid)
			if err != nil {
				ae := errs.AsAppError(err)
				return true, nil, 0, ae.Code, ae.Message
			}
			return true, view, 0, "", ""
		case "add":
			if !rc.HasScope("task:write") {
				return true, nil, 0, "PHG_AUTH_FORBIDDEN", "密钥缺少 task:write 权限"
			}
			res, err := svc.CreateChecklistItem(ctx, rc, taskextras.CreateChecklistItemCmd{
				ProjectID: pid,
				TaskID:    tid,
				Title:     strArg("title"),
			})
			if err != nil {
				ae := errs.AsAppError(err)
				return true, nil, 0, ae.Code, ae.Message
			}
			return true, res, 0, "", ""
		case "toggle":
			if !rc.HasScope("task:write") {
				return true, nil, 0, "PHG_AUTH_FORBIDDEN", "密钥缺少 task:write 权限"
			}
			iid := strArg("itemId")
			if iid == "" {
				return true, nil, 0, "PHG_PRJ_INVALID_INPUT", "toggle 操作需要 itemId"
			}
			done := true
			if b, ok := boolArg("done"); ok {
				done = b
			} else if b2, ok2 := boolArg("checked"); ok2 {
				done = b2
			}
			res, err := svc.UpdateChecklistItem(ctx, rc, taskextras.UpdateChecklistItemCmd{
				ProjectID: pid,
				TaskID:    tid,
				ItemID:    iid,
				Done:      &done,
			})
			if err != nil {
				ae := errs.AsAppError(err)
				return true, nil, 0, ae.Code, ae.Message
			}
			return true, res, 0, "", ""
		case "delete":
			if !rc.HasScope("task:write") {
				return true, nil, 0, "PHG_AUTH_FORBIDDEN", "密钥缺少 task:write 权限"
			}
			iid := strArg("itemId")
			if iid == "" {
				return true, nil, 0, "PHG_PRJ_INVALID_INPUT", "delete 操作需要 itemId"
			}
			res, err := svc.DeleteChecklistItem(ctx, rc, pid, tid, iid)
			if err != nil {
				ae := errs.AsAppError(err)
				return true, nil, 0, ae.Code, ae.Message
			}
			return true, res, 0, "", ""
		default:
			return true, nil, 0, "PHG_PRJ_INVALID_INPUT", "action 仅支持 list / add / toggle / delete"
		}

	case "phasegrid_add_task_comment":
		pid := strArg("projectId")
		tid := strArg("taskId")
		if !rc.IsProjectAllowed(pid) {
			return true, nil, 0, "PHG_PRJ_NOT_FOUND", "项目不在允许范围内"
		}
		if tid == "" {
			return true, nil, 0, "PHG_PRJ_INVALID_INPUT", "taskId 不能为空"
		}
		action := strings.ToLower(strArg("action"))
		if action == "" {
			action = "add"
		}
		if action == "list" {
			if !rc.HasScope("project:read") && !rc.HasScope("task:read") {
				return true, nil, 0, "PHG_AUTH_FORBIDDEN", "密钥缺少 task:read 权限"
			}
			items, err := s.prjSvc.ListTaskActivity(ctx, rc, pid, tid)
			if err != nil {
				ae := errs.AsAppError(err)
				return true, nil, 0, ae.Code, ae.Message
			}
			return true, map[string]any{"projectId": pid, "taskId": tid, "activities": items}, 0, "", ""
		}
		if !rc.HasScope("task:write") {
			return true, nil, 0, "PHG_AUTH_FORBIDDEN", "密钥缺少 task:write 权限"
		}
		content := strArg("content")
		if content == "" {
			return true, nil, 0, "PHG_PRJ_INVALID_INPUT", "评论内容 content 不能为空"
		}
		act, err := s.prjSvc.AddTaskComment(ctx, rc, pid, tid, content)
		if err != nil {
			ae := errs.AsAppError(err)
			return true, nil, 0, ae.Code, ae.Message
		}
		return true, map[string]any{"comment": act}, 0, "", ""

	case "phasegrid_manage_raid":
		pid := strArg("projectId")
		if !rc.IsProjectAllowed(pid) {
			return true, nil, 0, "PHG_PRJ_NOT_FOUND", "项目不在允许范围内"
		}
		action := strings.ToLower(strArg("action"))
		if action == "" {
			action = "list"
		}
		svc := s.newRAIDSvc()
		normalizeRAIDType := func(raw string) string {
			t := strings.ToLower(strings.TrimSpace(raw))
			switch t {
			case "risk", "issue", "assumption", "decision":
				return t
			case "dependency":
				return raid.TypeRisk
			default:
				return raid.TypeRisk
			}
		}
		switch action {
		case "list":
			if !rc.HasScope("project:read") && !rc.HasScope("task:read") {
				return true, nil, 0, "PHG_AUTH_FORBIDDEN", "密钥缺少 project:read 权限"
			}
			items, err := svc.List(ctx, rc, pid, raid.ListFilter{
				ItemType: strArg("itemType"),
				Status:   strArg("status"),
				Level:    strArg("level"),
				Query:    strArg("query"),
			})
			if err != nil {
				ae := errs.AsAppError(err)
				return true, nil, 0, ae.Code, ae.Message
			}
			matrix, _ := svc.MatrixSummary(ctx, rc, pid, raid.MatrixOpts{TopRiskLimit: 5})
			return true, map[string]any{"projectId": pid, "total": len(items), "items": items, "summary": matrix}, 0, "", ""
		case "create":
			if !rc.HasScope("task:write") && !rc.HasScope("project:write") {
				return true, nil, 0, "PHG_AUTH_FORBIDDEN", "密钥缺少 task:write 权限"
			}
			prob, hasP := intArg("probability")
			imp, hasI := intArg("impact")
			if !hasP || !hasI {
				sp, si := raid.SeverityToProbImpact(strArg("severity"))
				if !hasP {
					prob = sp
				}
				if !hasI {
					imp = si
				}
			}
			item, err := svc.Create(ctx, rc, raid.CreateCmd{
				ProjectID:    pid,
				ItemType:     normalizeRAIDType(strArg("itemType")),
				Title:        strArg("title"),
				Description:  strArg("description"),
				Probability:  prob,
				Impact:       imp,
				Mitigation:   strArg("mitigation"),
				Status:       strArg("status"),
				DueDate:      strArg("dueDate"),
				LinkedTaskID: strArg("linkedTaskId"),
			})
			if err != nil {
				ae := errs.AsAppError(err)
				return true, nil, 0, ae.Code, ae.Message
			}
			return true, map[string]any{"action": "create", "item": item}, 0, "", ""
		case "update":
			if !rc.HasScope("task:write") && !rc.HasScope("project:write") {
				return true, nil, 0, "PHG_AUTH_FORBIDDEN", "密钥缺少 task:write 权限"
			}
			rid := strArg("raidId")
			if rid == "" {
				rid = strArg("itemId")
			}
			if rid == "" {
				return true, nil, 0, "PHG_PRJ_INVALID_INPUT", "update 操作需要 raidId"
			}
			cmd := raid.UpdateCmd{ProjectID: pid, RAIDID: rid}
			if t := strArg("title"); t != "" {
				cmd.Title = &t
			}
			if d, ok := args["description"].(string); ok {
				cmd.Description = &d
			}
			if m, ok := args["mitigation"].(string); ok {
				cmd.Mitigation = &m
			}
			if st := strArg("status"); st != "" {
				cmd.Status = &st
			}
			if p, ok := intArg("probability"); ok && p >= 1 && p <= 5 {
				cmd.Probability = &p
			}
			if i, ok := intArg("impact"); ok && i >= 1 && i <= 5 {
				cmd.Impact = &i
			}
			item, err := svc.Update(ctx, rc, cmd)
			if err != nil {
				ae := errs.AsAppError(err)
				return true, nil, 0, ae.Code, ae.Message
			}
			return true, map[string]any{"action": "update", "item": item}, 0, "", ""
		case "delete":
			if !rc.HasScope("task:write") && !rc.HasScope("project:write") {
				return true, nil, 0, "PHG_AUTH_FORBIDDEN", "密钥缺少 task:write 权限"
			}
			rid := strArg("raidId")
			if rid == "" {
				rid = strArg("itemId")
			}
			if rid == "" {
				return true, nil, 0, "PHG_PRJ_INVALID_INPUT", "delete 操作需要 raidId"
			}
			if err := svc.Delete(ctx, rc, pid, rid); err != nil {
				ae := errs.AsAppError(err)
				return true, nil, 0, ae.Code, ae.Message
			}
			return true, map[string]any{"action": "delete", "deleted": true, "raidId": rid}, 0, "", ""
		default:
			return true, nil, 0, "PHG_PRJ_INVALID_INPUT", "action 仅支持 list / create / update / delete"
		}

	case "phasegrid_get_workload_and_sprints":
		if !rc.HasScope("project:read") && !rc.HasScope("task:read") {
			return true, nil, 0, "PHG_AUTH_FORBIDDEN", "密钥缺少 project:read 权限"
		}
		pid := strArg("projectId")
		if !rc.IsProjectAllowed(pid) {
			return true, nil, 0, "PHG_PRJ_NOT_FOUND", "项目不在允许范围内"
		}
		fromSlot, hasFrom := intArg("fromSlot")
		toSlot, hasTo := intArg("toSlot")
		if !hasFrom || !hasTo || toSlot <= fromSlot {
			if prj, perr := s.prjSvc.GetProject(ctx, rc, pid); perr == nil && prj != nil {
				if !hasFrom {
					fromSlot = prj.CalcStartSlot
				}
				if !hasTo || toSlot <= fromSlot {
					toSlot = prj.CalcEndSlot
				}
			}
			if toSlot <= fromSlot {
				toSlot = fromSlot + 60
			}
			if toSlot-fromSlot > 1460 {
				toSlot = fromSlot + 1460
			}
		}
		workload, err := s.prjSvc.ComputeWorkloadHeatmap(ctx, rc, pid, fromSlot, toSlot)
		if err != nil {
			ae := errs.AsAppError(err)
			return true, nil, 0, ae.Code, ae.Message
		}
		ag := s.newAgileSvc()
		sprints, _ := ag.ListSprints(ctx, rc, pid)
		velocity, _ := ag.GetVelocity(ctx, rc, pid)
		return true, map[string]any{
			"projectId": pid,
			"workload":  workload,
			"sprints":   sprints,
			"velocity":  velocity,
		}, 0, "", ""

	case "phasegrid_log_timesheet":
		action := strings.ToLower(strArg("action"))
		tsSvc := s.newTimesheetSvc()
		pid := strArg("projectId")
		wsID := s.resolveMCPWorkspaceID(ctx, rc, strArg("workspaceId"))
		if pid != "" {
			if !rc.IsProjectAllowed(pid) {
				return true, nil, 0, "PHG_PRJ_NOT_FOUND", "项目不在允许范围内"
			}
			if prj, err := s.prjSvc.GetProject(ctx, rc, pid); err == nil && prj != nil {
				wsID = prj.WorkspaceID
			}
		}
		workDate := strArg("workDate")
		if workDate == "" {
			workDate = timesheet.CurrentDateCST(s.nowFunc())
		}
		if action == "week" {
			if !rc.HasScope("project:read") && !rc.HasScope("task:read") {
				return true, nil, 0, "PHG_AUTH_FORBIDDEN", "密钥缺少 project:read 权限"
			}
			week, err := tsSvc.GetWeek(ctx, rc, wsID, workDate, "")
			if err != nil {
				ae := errs.AsAppError(err)
				return true, nil, 0, ae.Code, ae.Message
			}
			return true, week, 0, "", ""
		}
		if !rc.HasScope("task:write") && !rc.HasScope("timesheet:write") {
			return true, nil, 0, "PHG_AUTH_FORBIDDEN", "密钥缺少 task:write 或 timesheet:write 权限"
		}
		minutes := 0
		if m, ok := intArg("minutes"); ok && m > 0 {
			minutes = m
		} else if h, ok := args["hours"].(float64); ok && h > 0 {
			minutes = int(math.Round(h * 60))
		}
		if minutes <= 0 {
			return true, nil, 0, "PHG_TS_INVALID_INPUT", "请提供正数工时 hours 或 minutes"
		}
		cat := strArg("category")
		if cat == "" {
			cat = timesheet.CategoryProject
		}
		// Ensure timesheet service accepts MCP task:write scope cleanly.
		tsRC := rc
		if tsRC.HasScope("task:write") && !tsRC.HasScope("timesheet:write") {
			tsRC.AllowedScopes = append(append([]string(nil), tsRC.AllowedScopes...), "timesheet:write")
		}
		res, err := tsSvc.CreateOrUpsertEntry(ctx, tsRC, timesheet.CreateEntryCmd{
			WorkspaceID: wsID,
			ProjectID:   pid,
			TaskID:      strArg("taskId"),
			Category:    cat,
			WorkDate:    workDate,
			Minutes:     minutes,
			Note:        strArg("note"),
		})
		if err != nil {
			ae := errs.AsAppError(err)
			return true, nil, 0, ae.Code, ae.Message
		}
		return true, res, 0, "", ""
	}

	return false, nil, 0, "", ""
}

func extraMCPToolDefinitions() []map[string]any {
	return []map[string]any{
		{
			"name":        "phasegrid_create_project",
			"description": "在当前授权工作空间新建排期项目（可选内置模板与起始日期）",
			"inputSchema": map[string]any{
				"type":     "object",
				"required": []string{"name"},
				"properties": map[string]any{
					"name":             map[string]any{"type": "string", "description": "项目名称"},
					"code":             map[string]any{"type": "string", "description": "可选项目编号（2-16 位大写字母数字，如 Q4_LAUNCH）"},
					"description":      map[string]any{"type": "string", "description": "可选项目简介"},
					"startDate":        map[string]any{"type": "string", "description": "项目起始日期 YYYY-MM-DD（默认今日）"},
					"templateId":       map[string]any{"type": "string", "description": "可选内置模板 ID 或 slug"},
					"startImmediately": map[string]any{"type": "boolean", "description": "是否直接置为进行中 active（默认 true）"},
				},
			},
		},
		{
			"name":        "phasegrid_create_task",
			"description": "在指定项目或父 WBS 节点下新增任务并自动重算 CPM 关键路径",
			"inputSchema": map[string]any{
				"type":     "object",
				"required": []string{"projectId", "title"},
				"properties": map[string]any{
					"projectId":        map[string]any{"type": "string", "description": "项目 ID"},
					"title":            map[string]any{"type": "string", "description": "任务标题"},
					"parentId":         map[string]any{"type": "string", "description": "可选父 WBS 阶段任务 ID"},
					"durationHalfDays": map[string]any{"type": "integer", "description": "工期（半天为单位，1 工作日 = 2 半天，默认 2）"},
					"startSlot":        map[string]any{"type": "integer", "description": "可选约束起始槽位（半天索引）"},
					"priority":         map[string]any{"type": "string", "enum": []string{"low", "medium", "high", "urgent"}, "description": "优先级，默认 medium"},
					"milestoneId":      map[string]any{"type": "string", "description": "可选关联里程碑 ID"},
					"assigneeId":       map[string]any{"type": "string", "description": "可选负责人用户 ID"},
					"description":      map[string]any{"type": "string", "description": "可选任务描述"},
				},
			},
		},
		{
			"name":        "phasegrid_reschedule_task",
			"description": "调整任务起止槽位、工期、标题、优先级、状态、进度或负责人，并自动重算 CPM 关键路径",
			"inputSchema": map[string]any{
				"type":     "object",
				"required": []string{"projectId", "taskId"},
				"properties": map[string]any{
					"projectId":        map[string]any{"type": "string", "description": "项目 ID"},
					"taskId":           map[string]any{"type": "string", "description": "任务 ID"},
					"startSlot":        map[string]any{"type": "integer", "description": "新起始槽位（半天索引）"},
					"durationHalfDays": map[string]any{"type": "integer", "description": "新工期（半天为单位）"},
					"title":            map[string]any{"type": "string", "description": "新标题"},
					"priority":         map[string]any{"type": "string", "enum": []string{"low", "medium", "high", "urgent"}},
					"status":           map[string]any{"type": "string", "enum": []string{"todo", "in_progress", "blocked", "done", "cancelled"}},
					"progressPct":      map[string]any{"type": "integer", "description": "完成进度 0-100"},
					"assigneeId":       map[string]any{"type": "string", "description": "负责人 ID（空字符串清除）"},
					"description":      map[string]any{"type": "string", "description": "任务描述"},
				},
			},
		},
		{
			"name":        "phasegrid_link_dependency",
			"description": "建立（create）或移除（delete）任务间 FS/SS/FF/SF 依赖关系，自动环路检测并重算 CPM 关键路径",
			"inputSchema": map[string]any{
				"type":     "object",
				"required": []string{"projectId"},
				"properties": map[string]any{
					"projectId":     map[string]any{"type": "string", "description": "项目 ID"},
					"action":        map[string]any{"type": "string", "enum": []string{"create", "delete"}, "description": "默认 create"},
					"predecessorId": map[string]any{"type": "string", "description": "create 必填的前置任务 ID"},
					"successorId":   map[string]any{"type": "string", "description": "create 必填的后置任务 ID"},
					"type":          map[string]any{"type": "string", "enum": []string{"FS", "SS", "FF", "SF"}, "description": "依赖类型，默认 FS"},
					"lagHalfDays":   map[string]any{"type": "integer", "description": "提前/滞后半天数（可为负，默认 0）"},
					"dependencyId":  map[string]any{"type": "string", "description": "delete 必填的依赖边 ID"},
				},
			},
		},
		{
			"name":        "phasegrid_manage_milestone",
			"description": "查看（list）、新建（create）、更新（update）或删除（delete）项目里程碑节点",
			"inputSchema": map[string]any{
				"type":     "object",
				"required": []string{"projectId"},
				"properties": map[string]any{
					"projectId":   map[string]any{"type": "string", "description": "项目 ID"},
					"action":      map[string]any{"type": "string", "enum": []string{"list", "create", "update", "delete"}, "description": "默认 list"},
					"milestoneId": map[string]any{"type": "string", "description": "update/delete 必填里程碑 ID"},
					"name":        map[string]any{"type": "string", "description": "里程碑名称"},
					"targetSlot":  map[string]any{"type": "integer", "description": "目标槽位（半天索引）"},
					"description": map[string]any{"type": "string", "description": "说明"},
					"status":      map[string]any{"type": "string", "description": "里程碑状态"},
				},
			},
		},
		{
			"name":        "phasegrid_manage_checklist",
			"description": "读写任务检查清单子步骤：查看（list）、新增（add）、勾选/取消（toggle）或删除（delete）",
			"inputSchema": map[string]any{
				"type":     "object",
				"required": []string{"projectId", "taskId"},
				"properties": map[string]any{
					"projectId": map[string]any{"type": "string", "description": "项目 ID"},
					"taskId":    map[string]any{"type": "string", "description": "任务 ID"},
					"action":    map[string]any{"type": "string", "enum": []string{"list", "add", "toggle", "delete"}, "description": "默认 list"},
					"itemId":    map[string]any{"type": "string", "description": "toggle/delete 必填清单项 ID"},
					"title":     map[string]any{"type": "string", "description": "add 必填标题"},
					"done":      map[string]any{"type": "boolean", "description": "toggle 勾选状态"},
				},
			},
		},
		{
			"name":        "phasegrid_add_task_comment",
			"description": "为指定任务发表进展/阻塞评论（action=add）或查看任务动态与评论列表（action=list）",
			"inputSchema": map[string]any{
				"type":     "object",
				"required": []string{"projectId", "taskId"},
				"properties": map[string]any{
					"projectId": map[string]any{"type": "string", "description": "项目 ID"},
					"taskId":    map[string]any{"type": "string", "description": "任务 ID"},
					"action":    map[string]any{"type": "string", "enum": []string{"add", "list"}, "description": "默认 add"},
					"content":   map[string]any{"type": "string", "description": "评论正文（action=add 时必填）"},
				},
			},
		},
		{
			"name":        "phasegrid_manage_raid",
			"description": "管理项目 RAID 风险/问题/假设/决策台账：查看含 5x5 矩阵摘要（list）、登记（create）、更新（update）或删除（delete）",
			"inputSchema": map[string]any{
				"type":     "object",
				"required": []string{"projectId"},
				"properties": map[string]any{
					"projectId":    map[string]any{"type": "string", "description": "项目 ID"},
					"action":       map[string]any{"type": "string", "enum": []string{"list", "create", "update", "delete"}, "description": "默认 list"},
					"raidId":       map[string]any{"type": "string", "description": "update/delete 必填的 RAID 条目 ID"},
					"itemType":     map[string]any{"type": "string", "enum": []string{"risk", "issue", "assumption", "decision"}, "description": "条目类型，默认 risk"},
					"title":        map[string]any{"type": "string", "description": "标题"},
					"description":  map[string]any{"type": "string", "description": "详细说明"},
					"severity":     map[string]any{"type": "string", "enum": []string{"low", "medium", "high", "critical"}, "description": "快速严重级别（自动映射概率与影响）"},
					"probability":  map[string]any{"type": "integer", "description": "发生概率 1-5"},
					"impact":       map[string]any{"type": "integer", "description": "影响程度 1-5"},
					"mitigation":   map[string]any{"type": "string", "description": "缓解/应对方案"},
					"status":       map[string]any{"type": "string", "enum": []string{"identified", "mitigating", "closed"}},
					"dueDate":      map[string]any{"type": "string", "description": "可选截止日期 YYYY-MM-DD"},
					"linkedTaskId": map[string]any{"type": "string", "description": "可选关联任务 ID"},
				},
			},
		},
		{
			"name":        "phasegrid_get_workload_and_sprints",
			"description": "聚合查询项目的团队资源负载水位热力图、敏捷迭代 Sprint 列表与团队交付速率",
			"inputSchema": map[string]any{
				"type":     "object",
				"required": []string{"projectId"},
				"properties": map[string]any{
					"projectId": map[string]any{"type": "string", "description": "项目 ID"},
					"fromSlot":  map[string]any{"type": "integer", "description": "可选负载统计起始槽位"},
					"toSlot":    map[string]any{"type": "integer", "description": "可选负载统计结束槽位"},
				},
			},
		},
		{
			"name":        "phasegrid_log_timesheet",
			"description": "为指定项目/任务快速填报每日工时（默认 action=log），或查询本周工时汇总（action=week）",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"action":    map[string]any{"type": "string", "enum": []string{"log", "week"}, "description": "默认 log"},
					"projectId": map[string]any{"type": "string", "description": "项目 ID"},
					"taskId":    map[string]any{"type": "string", "description": "可选任务 ID"},
					"workDate":  map[string]any{"type": "string", "description": "工时日期 YYYY-MM-DD（默认今日）"},
					"hours":     map[string]any{"type": "number", "description": "工时小时数（如 2.5，与 minutes 二选一）"},
					"minutes":   map[string]any{"type": "integer", "description": "工时分钟数（与 hours 二选一）"},
					"category":  map[string]any{"type": "string", "enum": []string{"project", "meeting", "support", "other"}, "description": "工时分类，默认 project"},
					"note":      map[string]any{"type": "string", "description": "可选工作内容备注"},
				},
			},
		},
	}
}
