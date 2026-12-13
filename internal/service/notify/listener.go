package notify

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/tokeny-ai/phasegrid/internal/platform/events"
)

// HandleEvent is the domain event bus subscriber entry point (registered in httpserver/notify.go).
// It runs asynchronously after transaction commit, writes in-app notifications and records webhook
// deliveries; the deliveries are sent by the worker pool, never on this shared subscriber.
func (s *Service) HandleEvent(ctx context.Context, ev events.Event) {
	if s == nil || s.db == nil || ev.TenantID == "" {
		return
	}

	// Resolve workspaceId from project when a publisher omitted WorkspaceID.
	if ev.WorkspaceID == "" && ev.ProjectID != "" {
		_ = s.db.QueryRowContext(ctx,
			`SELECT workspace_id FROM phg_projects WHERE tenant_id = ? AND id = ?`,
			ev.TenantID, ev.ProjectID).Scan(&ev.WorkspaceID)
	}

	actorName := s.lookupUserName(ctx, ev.TenantID, ev.ActorID)
	summaryTitle, summaryBody, summaryLink := s.processInAppNotifications(ctx, ev, actorName)
	if ev.Type == EventCrossdepDelayed {
		ev = s.redactCrossdepForWorkspace(ctx, ev)
	}
	s.dispatchWebhooks(ctx, ev, summaryTitle, summaryBody, summaryLink)
}

func (s *Service) processInAppNotifications(ctx context.Context, ev events.Event, actorName string) (summaryTitle, summaryBody, summaryLink string) {
	switch ev.Type {
	case events.TaskCreated, events.TaskUpdated, events.TaskStatusChanged, events.TaskMoved:
		return s.handleTaskEvent(ctx, ev, actorName)
	case events.CommentCreated:
		return s.handleCommentCreated(ctx, ev, actorName)
	case events.MilestoneUpdated, events.MilestoneSignedOff:
		return s.handleMilestoneEvent(ctx, ev, actorName)
	case EventApprovalRequested:
		return s.handleApprovalRequested(ctx, ev, actorName)
	case EventApprovalDecided:
		return s.handleApprovalDecided(ctx, ev, actorName)
	case EventTimesheetSubmitted, EventTimesheetApproved, EventTimesheetRejected:
		return s.handleTimesheetEvent(ctx, ev, actorName)
	case EventSprintStarted, EventSprintClosed:
		return s.handleSprintEvent(ctx, ev, actorName)
	case EventCrossdepDelayed:
		return s.handleCrossdepDelayed(ctx, ev)
	case events.ProjectImported:
		return s.handleProjectImported(ctx, ev, actorName)
	case EventProjectMemberAdded:
		return s.handleProjectMemberAdded(ctx, ev, actorName)
	case EventChecklistItemAssigned:
		return s.handleChecklistItemAssigned(ctx, ev, actorName)
	case EventRaidCreated, EventRaidUpdated:
		return s.handleRaidEvent(ctx, ev, actorName)
	case EventAttachmentAdded:
		return s.handleAttachmentAdded(ctx, ev, actorName)
	case EventTaskWatcherAdded:
		return s.handleWatcherAdded(ctx, ev, actorName)
	default:
		return s.defaultEventSummary(ev, actorName)
	}
}

func (s *Service) handleTaskEvent(ctx context.Context, ev events.Event, actorName string) (string, string, string) {
	p := decodeTaskPayload(ev.Payload)
	taskID := p.TaskID
	if taskID == "" {
		taskID = ev.TargetID
	}
	taskTitle := p.Title
	if taskTitle == "" {
		taskTitle = "任务"
	}
	linkURL := taskLink(ev.ProjectID, taskID)

	assignedUsers := make(map[string]struct{})

	// 1. New assignee on creation or reassignment.
	if ev.Type == events.TaskCreated && p.AssigneeID != "" && p.AssigneeID != ev.ActorID {
		assignedUsers[p.AssigneeID] = struct{}{}
		_, _, _ = s.CreateNotification(ctx, CreateNotificationInput{
			TenantID:    ev.TenantID,
			WorkspaceID: ev.WorkspaceID,
			ProjectID:   ev.ProjectID,
			UserID:      p.AssigneeID,
			Category:    CategoryAssign,
			EventType:   EventTaskAssigned,
			Title:       fmt.Sprintf("%s 指派了新任务「%s」给你", actorName, taskTitle),
			Body:        fmt.Sprintf("当前状态：%s", taskStatusCN(p.Status)),
			LinkURL:     linkURL,
			DedupKey:    "assign:" + taskID,
		})
	}
	if ch, ok := ev.Changes[events.TaskFieldAssigneeID]; ok {
		beforeID := anyToString(ch.Before)
		afterID := anyToString(ch.After)
		if afterID != "" && afterID != beforeID && afterID != ev.ActorID {
			assignedUsers[afterID] = struct{}{}
			_, _, _ = s.CreateNotification(ctx, CreateNotificationInput{
				TenantID:    ev.TenantID,
				WorkspaceID: ev.WorkspaceID,
				ProjectID:   ev.ProjectID,
				UserID:      afterID,
				Category:    CategoryAssign,
				EventType:   EventTaskAssigned,
				Title:       fmt.Sprintf("%s 将任务「%s」指派给你负责", actorName, taskTitle),
				Body:        fmt.Sprintf("当前状态：%s", taskStatusCN(p.Status)),
				LinkURL:     linkURL,
				DedupKey:    "assign:" + taskID,
			})
		}
	}

	// 2. Newly added collaborators.
	if ch, ok := ev.Changes[events.TaskFieldCollaborators]; ok {
		beforeSet := extractCollaboratorUserSet(ch.Before)
		afterList := extractCollaboratorUserList(ch.After)
		for _, uid := range afterList {
			if uid == "" || uid == ev.ActorID {
				continue
			}
			if _, existed := beforeSet[uid]; existed {
				continue
			}
			assignedUsers[uid] = struct{}{}
			_, _, _ = s.CreateNotification(ctx, CreateNotificationInput{
				TenantID:    ev.TenantID,
				WorkspaceID: ev.WorkspaceID,
				ProjectID:   ev.ProjectID,
				UserID:      uid,
				Category:    CategoryAssign,
				EventType:   EventTaskAssigned,
				Title:       fmt.Sprintf("%s 将你添加为任务「%s」的协作者", actorName, taskTitle),
				Body:        fmt.Sprintf("当前状态：%s", taskStatusCN(p.Status)),
				LinkURL:     linkURL,
				DedupKey:    "collab:" + taskID,
			})
		}
	}

	// 3. Status transitions (can arrive via task.status_changed, task.updated, or task.moved).
	if ch, ok := ev.Changes[events.TaskFieldStatus]; ok {
		beforeSt := anyToString(ch.Before)
		afterSt := anyToString(ch.After)
		if afterSt != "" && afterSt != beforeSt {
			recipients := s.loadTaskStakeholders(ctx, ev.TenantID, ev.ProjectID, taskID, p.AssigneeID)
			body := fmt.Sprintf("%s 将状态从「%s」变更为「%s」", actorName, taskStatusCN(beforeSt), taskStatusCN(afterSt))
			for _, uid := range recipients {
				if uid == "" || uid == ev.ActorID {
					continue
				}
				if _, already := assignedUsers[uid]; already {
					continue
				}
				_, _, _ = s.CreateNotification(ctx, CreateNotificationInput{
					TenantID:    ev.TenantID,
					WorkspaceID: ev.WorkspaceID,
					ProjectID:   ev.ProjectID,
					UserID:      uid,
					Category:    CategoryWatch,
					EventType:   events.TaskStatusChanged,
					Title:       fmt.Sprintf("关注的任务「%s」状态已更新为%s", taskTitle, taskStatusCN(afterSt)),
					Body:        body,
					LinkURL:     linkURL,
					DedupKey:    "watch_status:" + taskID,
				})
			}

			// 4. Predecessor completed -> notify successor assignees & collaborators that they can start!
			if afterSt == "done" {
				s.notifyReadySuccessors(ctx, ev, taskID, taskTitle, actorName)
			}
			return fmt.Sprintf("任务「%s」状态变更为%s", taskTitle, taskStatusCN(afterSt)), body, linkURL
		}
	}

	if ev.Type == events.TaskCreated {
		return fmt.Sprintf("新建任务「%s」", taskTitle), fmt.Sprintf("操作人：%s", actorName), linkURL
	}
	return fmt.Sprintf("更新任务「%s」", taskTitle), fmt.Sprintf("操作人：%s", actorName), linkURL
}

func (s *Service) notifyReadySuccessors(ctx context.Context, ev events.Event, predTaskID, predTitle, actorName string) {
	if ev.ProjectID == "" || predTaskID == "" {
		return
	}
	// Find successor tasks whose FS dependencies are now all done.
	rows, err := s.db.QueryContext(ctx, `
		SELECT DISTINCT t.id, t.title, COALESCE(t.assignee_id, '')
		FROM phg_dependencies d
		JOIN phg_tasks t ON t.id = d.succ_task_id AND t.tenant_id = d.tenant_id
		WHERE d.tenant_id = ? AND d.project_id = ? AND d.pred_task_id = ? AND d.dep_type = 'FS'
		  AND t.is_summary = 0 AND t.status NOT IN ('done', 'cancelled')
		  AND NOT EXISTS (
		      SELECT 1
		      FROM phg_dependencies d2
		      JOIN phg_tasks tp ON tp.id = d2.pred_task_id AND tp.tenant_id = d2.tenant_id
		      WHERE d2.tenant_id = d.tenant_id AND d2.project_id = d.project_id
		        AND d2.succ_task_id = d.succ_task_id AND d2.dep_type = 'FS'
		        AND tp.status <> 'done'
		  )`,
		ev.TenantID, ev.ProjectID, predTaskID)
	if err != nil {
		return
	}
	type succInfo struct {
		id, title, assigneeID string
	}
	var succs []succInfo
	for rows.Next() {
		var si succInfo
		if err := rows.Scan(&si.id, &si.title, &si.assigneeID); err == nil {
			succs = append(succs, si)
		}
	}
	_ = rows.Close()

	for _, succ := range succs {
		recipients := s.loadTaskAssigneeAndCollabs(ctx, ev.TenantID, ev.ProjectID, succ.id, succ.assigneeID)
		for _, uid := range recipients {
			if uid == "" || uid == ev.ActorID {
				continue
			}
			_, _, _ = s.CreateNotification(ctx, CreateNotificationInput{
				TenantID:    ev.TenantID,
				WorkspaceID: ev.WorkspaceID,
				ProjectID:   ev.ProjectID,
				UserID:      uid,
				Category:    CategoryWatch,
				EventType:   events.TaskStatusChanged,
				Title:       fmt.Sprintf("前置任务已完成，任务「%s」可以开工了", succ.title),
				Body:        fmt.Sprintf("%s 已完成前置任务「%s」，请及时启动后续工作。", actorName, predTitle),
				LinkURL:     taskLink(ev.ProjectID, succ.id),
				DedupKey:    "pred_ready:" + succ.id,
			})
		}
	}
}

func (s *Service) handleCommentCreated(ctx context.Context, ev events.Event, actorName string) (string, string, string) {
	p := decodeCommentPayload(ev.Payload)
	taskID := p.TaskID
	if taskID == "" {
		taskID = ev.TargetID
	}
	taskTitle := p.TaskTitle
	if taskTitle == "" {
		taskTitle = "任务"
	}
	linkURL := taskLink(ev.ProjectID, taskID)
	snippet := truncateRunes(strings.TrimSpace(p.Text), 160)

	// 1. Parse @[显示名](user:id) mentions directly from comment text.
	mentions := ParseCommentMentions(p.Text)
	mentionedSet := make(map[string]struct{}, len(mentions))
	for _, m := range mentions {
		if m.UserID == "" || m.UserID == ev.ActorID {
			continue
		}
		mentionedSet[m.UserID] = struct{}{}
		_, _, _ = s.CreateNotification(ctx, CreateNotificationInput{
			TenantID:    ev.TenantID,
			WorkspaceID: ev.WorkspaceID,
			ProjectID:   ev.ProjectID,
			UserID:      m.UserID,
			Category:    CategoryMention,
			EventType:   events.CommentCreated,
			Title:       fmt.Sprintf("%s 在任务「%s」中 @提到了你", actorName, taskTitle),
			Body:        snippet,
			LinkURL:     linkURL,
			DedupKey:    "mention:" + taskID,
		})
	}

	// 2. Notify task assignee, collaborators, and watchers who were not already @mentioned.
	var assigneeID string
	_ = s.db.QueryRowContext(ctx,
		`SELECT COALESCE(assignee_id, '') FROM phg_tasks WHERE tenant_id = ? AND id = ?`,
		ev.TenantID, taskID).Scan(&assigneeID)
	stakeholders := s.loadTaskStakeholders(ctx, ev.TenantID, ev.ProjectID, taskID, assigneeID)
	for _, uid := range stakeholders {
		if uid == "" || uid == ev.ActorID {
			continue
		}
		if _, wasMentioned := mentionedSet[uid]; wasMentioned {
			continue
		}
		_, _, _ = s.CreateNotification(ctx, CreateNotificationInput{
			TenantID:    ev.TenantID,
			WorkspaceID: ev.WorkspaceID,
			ProjectID:   ev.ProjectID,
			UserID:      uid,
			Category:    CategoryWatch,
			EventType:   events.CommentCreated,
			Title:       fmt.Sprintf("%s 评论了你关注的任务「%s」", actorName, taskTitle),
			Body:        snippet,
			LinkURL:     linkURL,
			DedupKey:    "watch_comment:" + taskID,
		})
	}

	return fmt.Sprintf("%s 在任务「%s」发表了评论", actorName, taskTitle), snippet, linkURL
}

func (s *Service) handleMilestoneEvent(ctx context.Context, ev events.Event, actorName string) (string, string, string) {
	p := decodeMilestonePayload(ev.Payload)
	name := p.Name
	if name == "" {
		name = "里程碑"
	}
	linkURL := projectLink(ev.ProjectID)
	statusCh, hasStatusCh := ev.Changes["status"]
	afterStatus := p.Status
	if hasStatusCh {
		afterStatus = anyToString(statusCh.After)
	}

	recipients := s.milestoneRecipients(ctx, ev.TenantID, ev.ProjectID, p.OwnerID)
	if afterStatus == "at_risk" || afterStatus == "overdue" {
		label := "存在延期风险"
		if afterStatus == "overdue" {
			label = "已逾期"
		}
		title := fmt.Sprintf("里程碑「%s」%s", name, label)
		body := fmt.Sprintf("里程碑状态已更新为「%s」，请及时协调关键路径进度。", milestoneStatusCN(afterStatus))
		for _, uid := range recipients {
			if uid == "" || uid == ev.ActorID {
				continue
			}
			_, _, _ = s.CreateNotification(ctx, CreateNotificationInput{
				TenantID:    ev.TenantID,
				WorkspaceID: ev.WorkspaceID,
				ProjectID:   ev.ProjectID,
				UserID:      uid,
				Category:    CategoryReminder,
				EventType:   EventReminderMilestoneAlert,
				Title:       title,
				Body:        body,
				LinkURL:     linkURL,
				DedupKey:    "mls_alert:" + p.MilestoneID,
			})
		}
		return title, body, linkURL
	}

	if ev.Type == events.MilestoneSignedOff && afterStatus == "achieved" {
		title := fmt.Sprintf("里程碑「%s」已达成验收", name)
		body := fmt.Sprintf("由 %s 完成里程碑验收签收。", actorName)
		for _, uid := range recipients {
			if uid == "" || uid == ev.ActorID {
				continue
			}
			_, _, _ = s.CreateNotification(ctx, CreateNotificationInput{
				TenantID:    ev.TenantID,
				WorkspaceID: ev.WorkspaceID,
				ProjectID:   ev.ProjectID,
				UserID:      uid,
				Category:    CategoryWatch,
				EventType:   events.MilestoneSignedOff,
				Title:       title,
				Body:        body,
				LinkURL:     linkURL,
				DedupKey:    "mls_achieved:" + p.MilestoneID,
			})
		}
		return title, body, linkURL
	}

	return fmt.Sprintf("里程碑「%s」已更新", name), fmt.Sprintf("操作人：%s", actorName), linkURL
}

func (s *Service) handleApprovalRequested(ctx context.Context, ev events.Event, actorName string) (string, string, string) {
	m := payloadToMap(ev.Payload)
	reqID := mapStr(m, "requestId", "RequestID", "id")
	if reqID == "" {
		reqID = ev.TargetID
	}
	action := mapStr(m, "action", "Action")
	approverIDs := mapStrSlice(m, "approverIds", "ApproverIDs")
	comment := mapStr(m, "comment", "Comment", "reason", "Reason")
	linkURL := "/workspace/module:approvals"
	if ev.ProjectID != "" {
		linkURL = projectLink(ev.ProjectID)
	}

	title := fmt.Sprintf("%s 发起了一条审批请求（%s）", actorName, approvalActionCN(action))
	body := comment
	if body == "" {
		body = "请前往审批中心查看详情并处理。"
	}
	for _, uid := range approverIDs {
		if uid == "" || uid == ev.ActorID {
			continue
		}
		_, _, _ = s.CreateNotification(ctx, CreateNotificationInput{
			TenantID:    ev.TenantID,
			WorkspaceID: ev.WorkspaceID,
			ProjectID:   ev.ProjectID,
			UserID:      uid,
			Category:    CategoryApproval,
			EventType:   EventApprovalRequested,
			Title:       title,
			Body:        body,
			LinkURL:     linkURL,
			DedupKey:    "approval_req:" + reqID,
		})
	}
	return title, body, linkURL
}

func (s *Service) handleApprovalDecided(ctx context.Context, ev events.Event, actorName string) (string, string, string) {
	m := payloadToMap(ev.Payload)
	reqID := mapStr(m, "requestId", "RequestID", "id")
	if reqID == "" {
		reqID = ev.TargetID
	}
	action := mapStr(m, "action", "Action")
	requesterID := mapStr(m, "requesterId", "RequesterID")
	decision := mapStr(m, "decision", "Decision")
	comment := mapStr(m, "comment", "Comment")
	linkURL := "/workspace/module:approvals"
	if ev.ProjectID != "" {
		linkURL = projectLink(ev.ProjectID)
	}

	decLabel := approvalDecisionCN(decision)
	title := fmt.Sprintf("你的审批申请（%s）已%s", approvalActionCN(action), decLabel)
	body := fmt.Sprintf("审批人：%s", actorName)
	if comment != "" {
		body += "；意见：" + comment
	}
	if requesterID != "" && requesterID != ev.ActorID {
		_, _, _ = s.CreateNotification(ctx, CreateNotificationInput{
			TenantID:    ev.TenantID,
			WorkspaceID: ev.WorkspaceID,
			ProjectID:   ev.ProjectID,
			UserID:      requesterID,
			Category:    CategoryApproval,
			EventType:   EventApprovalDecided,
			Title:       title,
			Body:        body,
			LinkURL:     linkURL,
			DedupKey:    "approval_dec:" + reqID,
		})
	}
	return title, body, linkURL
}

func (s *Service) handleTimesheetEvent(ctx context.Context, ev events.Event, actorName string) (string, string, string) {
	m := payloadToMap(ev.Payload)
	periodID := mapStr(m, "periodId", "PeriodID", "id")
	if periodID == "" {
		periodID = ev.TargetID
	}
	userID := mapStr(m, "userId", "UserID")
	weekStart := mapStr(m, "weekStart", "WeekStart")
	reason := mapStr(m, "reason", "Reason")
	linkURL := "/workspace/module:timesheet"

	switch ev.Type {
	case EventTimesheetRejected:
		title := fmt.Sprintf("你的周工时（%s）已被驳回", weekStart)
		if weekStart == "" {
			title = "你的工时申报已被驳回"
		}
		body := fmt.Sprintf("审核人：%s", actorName)
		if reason != "" {
			body += "；驳回原因：" + reason
		}
		if userID != "" && userID != ev.ActorID {
			_, _, _ = s.CreateNotification(ctx, CreateNotificationInput{
				TenantID:    ev.TenantID,
				WorkspaceID: ev.WorkspaceID,
				ProjectID:   ev.ProjectID,
				UserID:      userID,
				Category:    CategoryApproval,
				EventType:   EventTimesheetRejected,
				Title:       title,
				Body:        body,
				LinkURL:     linkURL,
				DedupKey:    "ts_rej:" + periodID,
			})
		}
		return title, body, linkURL

	case EventTimesheetApproved:
		title := fmt.Sprintf("你的周工时（%s）已审核通过", weekStart)
		if weekStart == "" {
			title = "你的工时申报已审核通过"
		}
		body := fmt.Sprintf("审核人：%s", actorName)
		if userID != "" && userID != ev.ActorID {
			_, _, _ = s.CreateNotification(ctx, CreateNotificationInput{
				TenantID:    ev.TenantID,
				WorkspaceID: ev.WorkspaceID,
				ProjectID:   ev.ProjectID,
				UserID:      userID,
				Category:    CategorySystem,
				EventType:   EventTimesheetApproved,
				Title:       title,
				Body:        body,
				LinkURL:     linkURL,
				DedupKey:    "ts_app:" + periodID,
			})
		}
		return title, body, linkURL

	default: // timesheet.submitted
		title := fmt.Sprintf("%s 提交了周工时（%s）待审核", actorName, weekStart)
		if weekStart == "" {
			title = fmt.Sprintf("%s 提交了工时待审核", actorName)
		}
		body := "请前往工时管理页面进行审核。"
		admins := s.loadWorkspaceAdmins(ctx, ev.TenantID, ev.WorkspaceID)
		for _, uid := range admins {
			if uid == "" || uid == ev.ActorID {
				continue
			}
			_, _, _ = s.CreateNotification(ctx, CreateNotificationInput{
				TenantID:    ev.TenantID,
				WorkspaceID: ev.WorkspaceID,
				ProjectID:   ev.ProjectID,
				UserID:      uid,
				Category:    CategoryApproval,
				EventType:   EventTimesheetSubmitted,
				Title:       title,
				Body:        body,
				LinkURL:     linkURL,
				DedupKey:    "ts_sub:" + periodID,
			})
		}
		return title, body, linkURL
	}
}

func (s *Service) handleSprintEvent(ctx context.Context, ev events.Event, actorName string) (string, string, string) {
	m := payloadToMap(ev.Payload)
	sprintID := mapStr(m, "sprintId", "SprintID", "id")
	if sprintID == "" {
		sprintID = ev.TargetID
	}
	name := mapStr(m, "name", "Name")
	if name == "" {
		name = "迭代"
	}
	goal := mapStr(m, "goal", "Goal")
	linkURL := projectLink(ev.ProjectID)
	if ev.ProjectID != "" {
		linkURL += "?view=module:sprint"
	}

	verb := "已开始"
	if ev.Type == EventSprintClosed {
		verb = "已结束"
	}
	title := fmt.Sprintf("迭代「%s」%s", name, verb)
	body := fmt.Sprintf("操作人：%s", actorName)
	if goal != "" {
		body += "；迭代目标：" + goal
	}

	recipients := s.loadProjectParticipants(ctx, ev.TenantID, ev.WorkspaceID, ev.ProjectID)
	for _, uid := range recipients {
		if uid == "" || uid == ev.ActorID {
			continue
		}
		_, _, _ = s.CreateNotification(ctx, CreateNotificationInput{
			TenantID:    ev.TenantID,
			WorkspaceID: ev.WorkspaceID,
			ProjectID:   ev.ProjectID,
			UserID:      uid,
			Category:    CategorySystem,
			EventType:   ev.Type,
			Title:       title,
			Body:        body,
			LinkURL:     linkURL,
			DedupKey:    "sprint:" + ev.Type + ":" + sprintID,
		})
	}
	return title, body, linkURL
}

// crossdepGenericPredTitle replaces a predecessor title the audience may not be allowed to see.
const crossdepGenericPredTitle = "外部前置任务"

func (s *Service) handleCrossdepDelayed(ctx context.Context, ev events.Event) (string, string, string) {
	m := payloadToMap(ev.Payload)
	succPrjID := mapStr(m, "successorProjectId", "SuccessorProjectID")
	if succPrjID == "" {
		succPrjID = ev.ProjectID
	}
	succTaskID := mapStr(m, "successorTaskId", "SuccessorTaskID")
	predPrjID := mapStr(m, "predecessorProjectId", "PredecessorProjectID")
	predTitle := mapStr(m, "predecessorTitle", "PredecessorTitle")
	shiftHalfDays := mapInt(m, "shiftHalfDays", "ShiftHalfDays")
	assigneeID := mapStr(m, "successorAssigneeId", "SuccessorAssigneeID")
	if assigneeID == "" && succTaskID != "" {
		_ = s.db.QueryRowContext(ctx,
			`SELECT COALESCE(assignee_id, '') FROM phg_tasks WHERE tenant_id = ? AND id = ?`,
			ev.TenantID, succTaskID).Scan(&assigneeID)
	}

	linkURL := taskLink(succPrjID, succTaskID)
	daysText := fmt.Sprintf("%.1f 个工作日", float64(shiftHalfDays)/2.0)
	titleFor := func(name string) string {
		return fmt.Sprintf("跨项目前置任务「%s」延误，影响你的任务排期", name)
	}
	genericTitle := titleFor(crossdepGenericPredTitle)
	body := fmt.Sprintf("外部前置延期导致后续任务排期顺延约 %s，请及时评估影响。", daysText)

	var recipients []string
	for _, uid := range s.loadTaskAssigneeAndCollabs(ctx, ev.TenantID, succPrjID, succTaskID, assigneeID) {
		if uid != "" && uid != ev.ActorID {
			recipients = append(recipients, uid)
		}
	}
	// The predecessor title is shown only to recipients who can open the predecessor project; an event
	// without the project id cannot be checked and stays generic.
	var predReaders map[string]string
	if predTitle != "" && predPrjID != "" && len(recipients) > 0 {
		predReaders, _ = s.eligibleRecipients(ctx, ev.TenantID, predPrjID, recipients)
	}
	for _, uid := range recipients {
		title := genericTitle
		if _, ok := predReaders[uid]; ok {
			title = titleFor(predTitle)
		}
		_, _, _ = s.CreateNotification(ctx, CreateNotificationInput{
			TenantID:    ev.TenantID,
			WorkspaceID: ev.WorkspaceID,
			ProjectID:   succPrjID,
			UserID:      uid,
			Category:    CategoryReminder,
			EventType:   EventCrossdepDelayed,
			Title:       title,
			Body:        body,
			LinkURL:     linkURL,
			DedupKey:    "crossdep:" + succTaskID,
		})
	}
	if predTitle != "" && s.crossdepPredecessorShareable(ctx, ev.TenantID, ev.WorkspaceID, predPrjID) {
		return titleFor(predTitle), body, linkURL
	}
	return genericTitle, body, linkURL
}

// crossdepPredecessorShareable reports whether the predecessor title may reach the successor's
// integrations: those serve the whole workspace (or a project of it), so the predecessor project must be
// a non-private project of that same workspace.
func (s *Service) crossdepPredecessorShareable(ctx context.Context, tenantID, workspaceID, predPrjID string) bool {
	if predPrjID == "" || workspaceID == "" {
		return false
	}
	var predWorkspaceID, visibility string
	if err := s.db.QueryRowContext(ctx,
		`SELECT workspace_id, COALESCE(visibility, 'workspace') FROM phg_projects WHERE tenant_id = ? AND id = ?`,
		tenantID, predPrjID).Scan(&predWorkspaceID, &visibility); err != nil {
		return false
	}
	return predWorkspaceID == workspaceID && visibility != "private"
}

// redactCrossdepForWorkspace returns ev with the raw payload's predecessor title replaced by the generic
// one when the successor's integrations may not see the predecessor project (generic webhooks forward
// the payload verbatim).
func (s *Service) redactCrossdepForWorkspace(ctx context.Context, ev events.Event) events.Event {
	m := payloadToMap(ev.Payload)
	if mapStr(m, "predecessorTitle", "PredecessorTitle") == "" {
		return ev
	}
	if s.crossdepPredecessorShareable(ctx, ev.TenantID, ev.WorkspaceID, mapStr(m, "predecessorProjectId", "PredecessorProjectID")) {
		return ev
	}
	// payloadToMap may return the publisher's own map; copy so other subscribers keep the original.
	redacted := make(map[string]any, len(m))
	for k, v := range m {
		redacted[k] = v
	}
	delete(redacted, "PredecessorTitle")
	redacted["predecessorTitle"] = crossdepGenericPredTitle
	ev.Payload = redacted
	return ev
}

// importAssignPreviewTitles is how many task titles an import-assignment summary names.
const importAssignPreviewTitles = 3

// importChunk bounds IN-list size per query for large imports.
const importChunk = 500

// handleProjectImported tells every assignee/collaborator of a batch import (template apply, xlsx, MS
// Project, csv) about the tasks they received. Batch writers publish one project.imported instead of
// per-task task.created, so each recipient gets one summary per import rather than one row per task.
func (s *Service) handleProjectImported(ctx context.Context, ev events.Event, actorName string) (string, string, string) {
	summaryTitle, summaryBody, summaryLink := s.defaultEventSummary(ev, actorName)
	m := payloadToMap(ev.Payload)
	taskIDs := mapStrSlice(m, "createdTaskIds", "CreatedTaskIDs")
	if len(taskIDs) == 0 || ev.ProjectID == "" {
		return summaryTitle, summaryBody, summaryLink
	}

	type importedTask struct{ title, assigneeID string }
	tasks := make(map[string]importedTask, len(taskIDs))
	collabs := make(map[string][]string)
	for start := 0; start < len(taskIDs); start += importChunk {
		chunk := taskIDs[start:min(start+importChunk, len(taskIDs))]
		args := make([]any, 0, len(chunk)+2)
		args = append(args, ev.TenantID, ev.ProjectID)
		for _, id := range chunk {
			args = append(args, id)
		}
		rows, err := s.db.QueryContext(ctx, `
			SELECT id, title, COALESCE(assignee_id, '') FROM phg_tasks
			WHERE tenant_id = ? AND project_id = ? AND id IN (`+sqlPlaceholders(len(chunk))+`)`, args...)
		if err != nil {
			return summaryTitle, summaryBody, summaryLink
		}
		for rows.Next() {
			var id string
			var t importedTask
			if rows.Scan(&id, &t.title, &t.assigneeID) == nil {
				tasks[id] = t
			}
		}
		_ = rows.Close()

		cRows, err := s.db.QueryContext(ctx, `
			SELECT task_id, user_id FROM phg_task_members
			WHERE tenant_id = ? AND project_id = ? AND role = 'collaborator' AND task_id IN (`+sqlPlaceholders(len(chunk))+`)`, args...)
		if err != nil {
			return summaryTitle, summaryBody, summaryLink
		}
		for cRows.Next() {
			var taskID, uid string
			if cRows.Scan(&taskID, &uid) == nil {
				collabs[taskID] = append(collabs[taskID], uid)
			}
		}
		_ = cRows.Close()
	}

	// Per recipient, the imported tasks they own or collaborate on, in import order.
	var recipients []string
	titlesByUser := make(map[string][]string)
	for _, id := range taskIDs {
		t, ok := tasks[id]
		if !ok {
			continue
		}
		for _, uid := range uniqueNonEmpty(append([]string{t.assigneeID}, collabs[id]...)) {
			if uid == ev.ActorID {
				continue
			}
			if _, seen := titlesByUser[uid]; !seen {
				recipients = append(recipients, uid)
			}
			titlesByUser[uid] = append(titlesByUser[uid], t.title)
		}
	}

	source := importFormatCN(mapStr(m, "format", "Format"))
	// One row per import: the revision (or event time) keeps a later import from merging into this one.
	importRef := int64(mapInt(m, "newRev", "NewRev"))
	if importRef == 0 {
		importRef = ev.AtMs
	}
	linkURL := projectLink(ev.ProjectID)
	for _, uid := range recipients {
		titles := titlesByUser[uid]
		preview := make([]string, 0, importAssignPreviewTitles)
		for _, t := range titles[:min(len(titles), importAssignPreviewTitles)] {
			preview = append(preview, "「"+t+"」")
		}
		body := "包括" + strings.Join(preview, "、")
		if len(titles) > len(preview) {
			body += fmt.Sprintf(" 等 %d 个任务", len(titles))
		}
		_, _, _ = s.CreateNotification(ctx, CreateNotificationInput{
			TenantID:    ev.TenantID,
			WorkspaceID: ev.WorkspaceID,
			ProjectID:   ev.ProjectID,
			UserID:      uid,
			Category:    CategoryAssign,
			EventType:   EventTaskAssigned,
			Title:       fmt.Sprintf("%s 为你分配了 %d 个任务（来源：%s）", actorName, len(titles), source),
			Body:        body,
			LinkURL:     linkURL,
			DedupKey:    fmt.Sprintf("import_assign:%s:%d", ev.ProjectID, importRef),
		})
	}
	return summaryTitle, summaryBody, summaryLink
}

func importFormatCN(format string) string {
	switch format {
	case "task_template":
		return "任务模板"
	case "xlsx":
		return "Excel 导入"
	case "mspdi":
		return "MS Project 导入"
	case "csv":
		return "CSV 导入"
	default:
		return "批量导入"
	}
}

func (s *Service) handleProjectMemberAdded(ctx context.Context, ev events.Event, actorName string) (string, string, string) {
	m := payloadToMap(ev.Payload)
	userID := mapStr(m, "userId", "UserID")
	role := mapStr(m, "role", "Role")
	prjName := mapStr(m, "projectName", "ProjectName")
	if prjName == "" && ev.ProjectID != "" {
		_ = s.db.QueryRowContext(ctx,
			`SELECT name FROM phg_projects WHERE tenant_id = ? AND id = ?`,
			ev.TenantID, ev.ProjectID).Scan(&prjName)
	}
	if prjName == "" {
		prjName = "项目"
	}
	linkURL := projectLink(ev.ProjectID)
	title := fmt.Sprintf("%s 将你加入了项目「%s」", actorName, prjName)
	body := "点击进入项目查看排期与任务。"
	if role != "" {
		body = fmt.Sprintf("项目角色：%s。点击进入项目查看排期与任务。", projectRoleCN(role))
	}
	if userID != "" && userID != ev.ActorID {
		_, _, _ = s.CreateNotification(ctx, CreateNotificationInput{
			TenantID:    ev.TenantID,
			WorkspaceID: ev.WorkspaceID,
			ProjectID:   ev.ProjectID,
			UserID:      userID,
			Category:    CategorySystem,
			EventType:   EventProjectMemberAdded,
			Title:       title,
			Body:        body,
			LinkURL:     linkURL,
			DedupKey:    "prj_member:" + ev.ProjectID + ":" + userID,
		})
	}
	return title, body, linkURL
}

func (s *Service) handleChecklistItemAssigned(ctx context.Context, ev events.Event, actorName string) (string, string, string) {
	m := payloadToMap(ev.Payload)
	taskID := mapStr(m, "taskId", "TaskID")
	taskTitle := mapStr(m, "taskTitle", "TaskTitle")
	itemTitle := mapStr(m, "title", "Title")
	assigneeID := mapStr(m, "assigneeId", "AssigneeID")
	linkURL := taskLink(ev.ProjectID, taskID)

	title := fmt.Sprintf("%s 指派了检查清单项「%s」给你", actorName, itemTitle)
	if itemTitle == "" {
		title = fmt.Sprintf("%s 指派了新的检查清单项给你", actorName)
	}
	body := ""
	if taskTitle != "" {
		body = fmt.Sprintf("所属任务：「%s」", taskTitle)
	}
	if assigneeID != "" && assigneeID != ev.ActorID {
		_, _, _ = s.CreateNotification(ctx, CreateNotificationInput{
			TenantID:    ev.TenantID,
			WorkspaceID: ev.WorkspaceID,
			ProjectID:   ev.ProjectID,
			UserID:      assigneeID,
			Category:    CategoryAssign,
			EventType:   EventChecklistItemAssigned,
			Title:       title,
			Body:        body,
			LinkURL:     linkURL,
			DedupKey:    "chk_assign:" + taskID + ":" + ev.TargetID,
		})
	}
	return title, body, linkURL
}

func (s *Service) handleRaidEvent(ctx context.Context, ev events.Event, actorName string) (string, string, string) {
	m := payloadToMap(ev.Payload)
	raidID := mapStr(m, "raidId", "RaidID", "id", "ID")
	if raidID == "" {
		raidID = ev.TargetID
	}
	raidTitle := mapStr(m, "title", "Title")
	if raidTitle == "" {
		raidTitle = "风险/问题条目"
	}
	ownerID := mapStr(m, "ownerId", "OwnerID")
	kind := mapStr(m, "kind", "Kind")
	linkURL := projectLink(ev.ProjectID)
	if ev.ProjectID != "" {
		linkURL += "?view=module:raid"
	}

	verb := "登记了新的"
	if ev.Type == EventRaidUpdated {
		verb = "更新了"
	}
	title := fmt.Sprintf("%s %s%s「%s」", actorName, verb, raidKindCN(kind), raidTitle)
	body := "请前往风险与问题清单查看详情并跟进应对措施。"
	if ownerID != "" && ownerID != ev.ActorID {
		_, _, _ = s.CreateNotification(ctx, CreateNotificationInput{
			TenantID:    ev.TenantID,
			WorkspaceID: ev.WorkspaceID,
			ProjectID:   ev.ProjectID,
			UserID:      ownerID,
			Category:    CategorySystem,
			EventType:   ev.Type,
			Title:       title,
			Body:        body,
			LinkURL:     linkURL,
			DedupKey:    "raid:" + raidID,
		})
	}
	return title, body, linkURL
}

func (s *Service) handleAttachmentAdded(ctx context.Context, ev events.Event, actorName string) (string, string, string) {
	m := payloadToMap(ev.Payload)
	ownerType := mapStr(m, "ownerType", "OwnerType")
	ownerID := mapStr(m, "ownerId", "OwnerID")
	fileName := mapStr(m, "fileName", "FileName", "name", "Name")
	if fileName == "" {
		fileName = "新附件"
	}
	linkURL := projectLink(ev.ProjectID)
	if ownerType == "task" && ownerID != "" {
		linkURL = taskLink(ev.ProjectID, ownerID)
		var taskTitle, assigneeID string
		_ = s.db.QueryRowContext(ctx,
			`SELECT title, COALESCE(assignee_id, '') FROM phg_tasks WHERE tenant_id = ? AND id = ?`,
			ev.TenantID, ownerID).Scan(&taskTitle, &assigneeID)
		title := fmt.Sprintf("%s 在任务「%s」上传了附件「%s」", actorName, taskTitle, fileName)
		if taskTitle == "" {
			title = fmt.Sprintf("%s 上传了附件「%s」", actorName, fileName)
		}
		stakeholders := s.loadTaskStakeholders(ctx, ev.TenantID, ev.ProjectID, ownerID, assigneeID)
		for _, uid := range stakeholders {
			if uid == "" || uid == ev.ActorID {
				continue
			}
			_, _, _ = s.CreateNotification(ctx, CreateNotificationInput{
				TenantID:    ev.TenantID,
				WorkspaceID: ev.WorkspaceID,
				ProjectID:   ev.ProjectID,
				UserID:      uid,
				Category:    CategoryWatch,
				EventType:   EventAttachmentAdded,
				Title:       title,
				Body:        "点击查看或下载附件。",
				LinkURL:     linkURL,
				DedupKey:    "att:" + ownerID,
			})
		}
		return title, "已上传新附件", linkURL
	}
	return fmt.Sprintf("%s 上传了附件「%s」", actorName, fileName), "", linkURL
}

func (s *Service) handleWatcherAdded(ctx context.Context, ev events.Event, actorName string) (string, string, string) {
	m := payloadToMap(ev.Payload)
	taskID := mapStr(m, "taskId", "TaskID")
	if taskID == "" {
		taskID = ev.TargetID
	}
	userID := mapStr(m, "watcherId", "WatcherID", "userId", "UserID")
	taskTitle := mapStr(m, "taskTitle", "TaskTitle")
	if taskTitle == "" {
		_ = s.db.QueryRowContext(ctx,
			`SELECT title FROM phg_tasks WHERE tenant_id = ? AND id = ?`,
			ev.TenantID, taskID).Scan(&taskTitle)
	}
	linkURL := taskLink(ev.ProjectID, taskID)
	title := fmt.Sprintf("%s 将你添加为任务「%s」的关注人", actorName, taskTitle)
	if userID != "" && userID != ev.ActorID {
		_, _, _ = s.CreateNotification(ctx, CreateNotificationInput{
			TenantID:    ev.TenantID,
			WorkspaceID: ev.WorkspaceID,
			ProjectID:   ev.ProjectID,
			UserID:      userID,
			Category:    CategoryWatch,
			EventType:   EventTaskWatcherAdded,
			Title:       title,
			Body:        "后续任务评论或状态变更将自动通知你。",
			LinkURL:     linkURL,
			DedupKey:    "watcher_add:" + taskID,
		})
	}
	return title, "", linkURL
}

func (s *Service) defaultEventSummary(ev events.Event, actorName string) (string, string, string) {
	linkURL := projectLink(ev.ProjectID)
	label := eventLabel(ev.Type)
	title := fmt.Sprintf("事件通知：%s", label)
	body := fmt.Sprintf("操作人：%s", actorName)
	if p, ok := ev.Payload.(events.ProjectPayload); ok && p.Name != "" {
		title = fmt.Sprintf("项目「%s」：%s", p.Name, label)
	}
	return title, body, linkURL
}

// ============================================================================
// Recipient & payload extraction helpers
// ============================================================================

func (s *Service) lookupUserName(ctx context.Context, tenantID, userID string) string {
	if userID == "" || userID == "system" {
		return "系统"
	}
	var name string
	if err := s.db.QueryRowContext(ctx,
		`SELECT display_name FROM phg_users WHERE tenant_id = ? AND id = ?`,
		tenantID, userID).Scan(&name); err == nil && strings.TrimSpace(name) != "" {
		return name
	}
	return "团队成员"
}

func (s *Service) loadTaskStakeholders(ctx context.Context, tenantID, projectID, taskID, assigneeID string) []string {
	seen := make(map[string]struct{})
	out := make([]string, 0, 4)
	add := func(uid string) {
		uid = strings.TrimSpace(uid)
		if uid == "" {
			return
		}
		if _, ok := seen[uid]; !ok {
			seen[uid] = struct{}{}
			out = append(out, uid)
		}
	}
	add(assigneeID)
	rows, err := s.db.QueryContext(ctx,
		`SELECT user_id FROM phg_task_members WHERE tenant_id = ? AND task_id = ?`,
		tenantID, taskID)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var uid string
			if rows.Scan(&uid) == nil {
				add(uid)
			}
		}
	}
	return out
}

func (s *Service) loadTaskAssigneeAndCollabs(ctx context.Context, tenantID, projectID, taskID, assigneeID string) []string {
	seen := make(map[string]struct{})
	out := make([]string, 0, 4)
	add := func(uid string) {
		uid = strings.TrimSpace(uid)
		if uid == "" {
			return
		}
		if _, ok := seen[uid]; !ok {
			seen[uid] = struct{}{}
			out = append(out, uid)
		}
	}
	add(assigneeID)
	if taskID != "" {
		rows, err := s.db.QueryContext(ctx,
			`SELECT user_id FROM phg_task_members WHERE tenant_id = ? AND task_id = ? AND role = 'collaborator'`,
			tenantID, taskID)
		if err == nil {
			defer rows.Close()
			for rows.Next() {
				var uid string
				if rows.Scan(&uid) == nil {
					add(uid)
				}
			}
		}
	}
	return out
}

func (s *Service) milestoneRecipients(ctx context.Context, tenantID, projectID, mlsOwnerID string) []string {
	seen := make(map[string]struct{})
	var out []string
	add := func(uid string) {
		uid = strings.TrimSpace(uid)
		if uid == "" {
			return
		}
		if _, ok := seen[uid]; !ok {
			seen[uid] = struct{}{}
			out = append(out, uid)
		}
	}
	add(mlsOwnerID)
	if projectID != "" {
		var prjOwner string
		if s.db.QueryRowContext(ctx,
			`SELECT owner_id FROM phg_projects WHERE tenant_id = ? AND id = ?`,
			tenantID, projectID).Scan(&prjOwner) == nil {
			add(prjOwner)
		}
	}
	return out
}

func (s *Service) loadWorkspaceAdmins(ctx context.Context, tenantID, workspaceID string) []string {
	if workspaceID == "" {
		return nil
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT user_id FROM phg_workspace_members
		WHERE tenant_id = ? AND workspace_id = ? AND role IN ('owner', 'admin')`,
		tenantID, workspaceID)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var uid string
		if rows.Scan(&uid) == nil {
			out = append(out, uid)
		}
	}
	return out
}

func (s *Service) loadProjectParticipants(ctx context.Context, tenantID, workspaceID, projectID string) []string {
	seen := make(map[string]struct{})
	var out []string
	add := func(uid string) {
		uid = strings.TrimSpace(uid)
		if uid == "" {
			return
		}
		if _, ok := seen[uid]; !ok {
			seen[uid] = struct{}{}
			out = append(out, uid)
		}
	}
	isPrivate := false
	if projectID != "" {
		var ownerID, visibility string
		if s.db.QueryRowContext(ctx,
			`SELECT owner_id, COALESCE(visibility, 'workspace') FROM phg_projects WHERE tenant_id = ? AND id = ?`,
			tenantID, projectID).Scan(&ownerID, &visibility) == nil {
			add(ownerID)
			isPrivate = visibility == "private"
		}
		rows, err := s.db.QueryContext(ctx, `
			SELECT DISTINCT assignee_id FROM phg_tasks
			WHERE tenant_id = ? AND project_id = ? AND assignee_id IS NOT NULL AND assignee_id <> ''`,
			tenantID, projectID)
		if err == nil {
			for rows.Next() {
				var uid string
				if rows.Scan(&uid) == nil {
					add(uid)
				}
			}
			_ = rows.Close()
		}
		mRows, err := s.db.QueryContext(ctx, `
			SELECT DISTINCT user_id FROM phg_task_members
			WHERE tenant_id = ? AND project_id = ?`,
			tenantID, projectID)
		if err == nil {
			for mRows.Next() {
				var uid string
				if mRows.Scan(&uid) == nil {
					add(uid)
				}
			}
			_ = mRows.Close()
		}
	}
	if len(out) == 0 && workspaceID != "" && !isPrivate {
		rows, err := s.db.QueryContext(ctx,
			`SELECT user_id FROM phg_workspace_members WHERE tenant_id = ? AND workspace_id = ?`,
			tenantID, workspaceID)
		if err == nil {
			defer rows.Close()
			for rows.Next() {
				var uid string
				if rows.Scan(&uid) == nil {
					add(uid)
				}
			}
		}
	}
	return out
}

func decodeTaskPayload(raw any) events.TaskPayload {
	switch v := raw.(type) {
	case events.TaskPayload:
		return v
	case *events.TaskPayload:
		if v != nil {
			return *v
		}
	}
	var out events.TaskPayload
	if b, err := json.Marshal(raw); err == nil {
		_ = json.Unmarshal(b, &out)
	}
	return out
}

func decodeCommentPayload(raw any) events.CommentPayload {
	switch v := raw.(type) {
	case events.CommentPayload:
		return v
	case *events.CommentPayload:
		if v != nil {
			return *v
		}
	}
	var out events.CommentPayload
	if b, err := json.Marshal(raw); err == nil {
		_ = json.Unmarshal(b, &out)
	}
	return out
}

func decodeMilestonePayload(raw any) events.MilestonePayload {
	switch v := raw.(type) {
	case events.MilestonePayload:
		return v
	case *events.MilestonePayload:
		if v != nil {
			return *v
		}
	}
	var out events.MilestonePayload
	if b, err := json.Marshal(raw); err == nil {
		_ = json.Unmarshal(b, &out)
	}
	return out
}

func payloadToMap(raw any) map[string]any {
	if raw == nil {
		return nil
	}
	if m, ok := raw.(map[string]any); ok {
		return m
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return nil
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return nil
	}
	return m
}

func mapStr(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			if s := anyToString(v); s != "" {
				return s
			}
		}
	}
	return ""
}

func mapInt(m map[string]any, keys ...string) int {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			switch n := v.(type) {
			case int:
				return n
			case int64:
				return int(n)
			case float64:
				return int(n)
			}
		}
	}
	return 0
}

func mapStrSlice(m map[string]any, keys ...string) []string {
	for _, k := range keys {
		raw, ok := m[k]
		if !ok || raw == nil {
			continue
		}
		switch s := raw.(type) {
		case []string:
			return s
		case []any:
			out := make([]string, 0, len(s))
			for _, item := range s {
				if str := anyToString(item); str != "" {
					out = append(out, str)
				}
			}
			return out
		}
	}
	return nil
}

func anyToString(v any) string {
	if v == nil {
		return ""
	}
	switch s := v.(type) {
	case string:
		return strings.TrimSpace(s)
	case *string:
		if s == nil {
			return ""
		}
		return strings.TrimSpace(*s)
	default:
		return strings.TrimSpace(fmt.Sprint(v))
	}
}

func extractCollaboratorUserList(v any) []string {
	if v == nil {
		return nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	var items []struct {
		UserID string `json:"userId"`
	}
	if err := json.Unmarshal(b, &items); err == nil && len(items) > 0 {
		out := make([]string, 0, len(items))
		for _, it := range items {
			if it.UserID != "" {
				out = append(out, it.UserID)
			}
		}
		return out
	}
	var ids []string
	if err := json.Unmarshal(b, &ids); err == nil {
		return ids
	}
	return nil
}

func extractCollaboratorUserSet(v any) map[string]struct{} {
	list := extractCollaboratorUserList(v)
	set := make(map[string]struct{}, len(list))
	for _, id := range list {
		set[id] = struct{}{}
	}
	return set
}

func projectLink(projectID string) string {
	if projectID == "" {
		return "/workspace"
	}
	return "/projects/" + projectID
}

func taskLink(projectID, taskID string) string {
	if projectID == "" {
		return "/workspace"
	}
	if taskID == "" {
		return "/projects/" + projectID
	}
	return "/projects/" + projectID + "?task=" + taskID
}

func taskStatusCN(st string) string {
	switch st {
	case "backlog":
		return "待规划"
	case "todo":
		return "待开始"
	case "in_progress":
		return "进行中"
	case "blocked":
		return "受阻挂起"
	case "in_review":
		return "待验收"
	case "done":
		return "已完成"
	case "cancelled":
		return "已取消"
	default:
		return st
	}
}

func milestoneStatusCN(st string) string {
	switch st {
	case "upcoming":
		return "未到期"
	case "achieved":
		return "已达成"
	case "at_risk":
		return "有风险"
	case "overdue":
		return "已逾期"
	default:
		return st
	}
}

func approvalActionCN(action string) string {
	switch action {
	case "project.complete":
		return "项目结项"
	case "project.delete":
		return "项目删除"
	case "milestone.signoff":
		return "里程碑验收"
	case "baseline.reset":
		return "基线重设"
	case "plan.change":
		return "计划变更"
	case "timesheet.submit":
		return "工时审核"
	default:
		if action == "" {
			return "业务审批"
		}
		return action
	}
}

func approvalDecisionCN(dec string) string {
	switch strings.ToLower(dec) {
	case "approved", "approve":
		return "通过"
	case "rejected", "reject":
		return "驳回"
	case "transferred", "transfer":
		return "转交"
	default:
		return "处理"
	}
}

func projectRoleCN(role string) string {
	switch role {
	case "manager", "owner":
		return "项目负责人"
	case "editor", "member":
		return "编辑成员"
	case "commenter":
		return "评论协作者"
	case "viewer":
		return "只读观察者"
	default:
		return role
	}
}

func raidKindCN(kind string) string {
	switch kind {
	case "risk":
		return "风险"
	case "issue":
		return "问题"
	case "assumption":
		return "假设"
	case "decision":
		return "决策"
	default:
		return "风险/问题"
	}
}
