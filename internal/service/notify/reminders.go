package notify

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/tokeny-ai/phasegrid/internal/domain/cpm"
	"github.com/tokeny-ai/phasegrid/internal/platform/db"
)

// reminderInsertChunk bounds rows per multi-row INSERT (12 bind args each) well under both engines' limits.
const reminderInsertChunk = 200

// reminderEventTypes are the preference keys the reminder scan resolves per recipient.
var reminderEventTypes = []string{EventReminderTaskOverdue, EventReminderTaskDueSoon, EventReminderMilestoneAlert}

type reminderProject struct {
	id          string
	tenantID    string
	workspaceID string
	calendarID  string
	name        string
	ownerID     string
}

// reminderCandidate is one (recipient, daily dedup key) reminder the scan wants delivered.
type reminderCandidate struct {
	userID    string
	eventType string
	dedupKey  string
	title     string
	body      string
	linkURL   string
	counter   *int
}

// ScanReminders scans active projects across all tenants using each project's compiled BitsetCalendar:
//   - Active non-done leaf tasks due within 1 working day -> reminder.task_due_soon (once per day)
//   - Active non-done leaf tasks overdue (end_slot <= todaySlot) -> reminder.task_overdue (once per day)
//   - Non-achieved milestones due within 2 working days or overdue/at_risk -> reminder.milestone_alert (once per day)
//
// Per project it issues a fixed number of reads (tasks, collaborators, milestones, recipients, prefs and
// the day's already-delivered keys) and at most one write transaction, so a steady-state scan where
// everything was reminded earlier today never touches the SQLite writer.
func (s *Service) ScanReminders(ctx context.Context) (*ReminderScanStats, error) {
	stats := &ReminderScanStats{}
	if s == nil || s.db == nil {
		return stats, nil
	}

	pRows, err := s.db.QueryContext(ctx, `
		SELECT id, tenant_id, workspace_id, calendar_id, name, owner_id
		FROM phg_projects
		WHERE status IN ('planning', 'active')`)
	if err != nil {
		return stats, err
	}
	var projects []reminderProject
	for pRows.Next() {
		var p reminderProject
		if err := pRows.Scan(&p.id, &p.tenantID, &p.workspaceID, &p.calendarID, &p.name, &p.ownerID); err != nil {
			_ = pRows.Close()
			return stats, err
		}
		projects = append(projects, p)
	}
	if err := pRows.Close(); err != nil {
		return stats, err
	}

	nowMs := s.nowMs()
	s.pruneChannelSends(ctx, nowMs)
	calCache := make(map[string]*cpm.BitsetCalendar)
	fallbackCal := cpm.MustCompileDefaultChinaCalendar()

	for _, prj := range projects {
		if ctx.Err() != nil {
			return stats, ctx.Err()
		}
		stats.ProjectsScanned++

		cal := calCache[prj.calendarID]
		if cal == nil {
			cal = s.loadCompiledCalendar(ctx, prj.tenantID, prj.calendarID, fallbackCal)
			calCache[prj.calendarID] = cal
		}

		loc := s.resolveCalendarLocation(cal.TimezoneIANA)
		localNow := time.UnixMilli(nowMs).In(loc)
		todayDayIdx, err := cpm.CivilToDayIdx(localNow.Year(), int(localNow.Month()), localNow.Day())
		if err != nil {
			continue
		}
		todaySlot := todayDayIdx * 2
		if localNow.Hour() >= 12 {
			todaySlot++
		}
		todayEndSlot := todayDayIdx*2 + 2
		todayISO := cpm.FormatDayIdxISODate(todayDayIdx)
		// Today's dedup keys carry todayISO, so anything delivered for them was written after local midnight.
		dayStartMs := time.Date(localNow.Year(), localNow.Month(), localNow.Day(), 0, 0, 0, 0, loc).UnixMilli()

		var cands []reminderCandidate

		// 1. Scan active non-done leaf tasks.
		tRows, err := s.db.QueryContext(ctx, `
			SELECT id, title, COALESCE(assignee_id, ''), end_slot
			FROM phg_tasks
			WHERE tenant_id = ? AND project_id = ?
			  AND is_summary = 0
			  AND status NOT IN ('done', 'cancelled')`,
			prj.tenantID, prj.id)
		if err != nil {
			return stats, err
		}
		type taskRow struct {
			id, title, assigneeID string
			endSlot               int
		}
		var tasks []taskRow
		for tRows.Next() {
			var tr taskRow
			if err := tRows.Scan(&tr.id, &tr.title, &tr.assigneeID, &tr.endSlot); err == nil {
				tasks = append(tasks, tr)
			}
		}
		_ = tRows.Close()

		var collabs map[string][]string
		if len(tasks) > 0 {
			if collabs, err = s.loadProjectTaskCollaborators(ctx, prj.tenantID, prj.id); err != nil {
				return stats, err
			}
		}

		for _, tk := range tasks {
			var eventType, dedupKey, title, body string
			var counter *int
			dueDateISO, _ := cpm.SlotToISODate(max(0, tk.endSlot-1))
			switch {
			case tk.endSlot <= todaySlot:
				// Overdue check (matches D03 risk.go: right-open end_slot <= todaySlot).
				eventType, counter = EventReminderTaskOverdue, &stats.OverdueSent
				dedupKey = fmt.Sprintf("reminder:overdue:%s:%s", tk.id, todayISO)
				title = fmt.Sprintf("任务已逾期：「%s」", tk.title)
				body = fmt.Sprintf("项目「%s」中的任务计划于 %s 完成，现已逾期，请尽快推进或调整排期。", prj.name, dueDateISO)
			case cal.WorkingSlotsBetween(todayEndSlot, tk.endSlot) <= 2:
				// Due within 1 working day (2 working half-days beyond end of today on the project calendar).
				eventType, counter = EventReminderTaskDueSoon, &stats.DueSoonSent
				dedupKey = fmt.Sprintf("reminder:due:%s:%s", tk.id, todayISO)
				title = fmt.Sprintf("任务即将到期：「%s」", tk.title)
				body = fmt.Sprintf("项目「%s」中的任务将于 %s（1 个工作日内）到期，请及时跟进交付。", prj.name, dueDateISO)
			default:
				continue
			}
			recipients := uniqueNonEmpty(append([]string{tk.assigneeID}, collabs[tk.id]...))
			if len(recipients) == 0 && prj.ownerID != "" {
				recipients = []string{prj.ownerID}
			}
			for _, uid := range recipients {
				cands = append(cands, reminderCandidate{
					userID: uid, eventType: eventType, dedupKey: dedupKey,
					title: title, body: body, linkURL: taskLink(prj.id, tk.id), counter: counter,
				})
			}
		}

		// 2. Scan non-achieved milestones (due within 2 working days, or overdue / at_risk).
		mRows, err := s.db.QueryContext(ctx, `
			SELECT id, name, target_slot, status, COALESCE(owner_id, '')
			FROM phg_milestones
			WHERE tenant_id = ? AND project_id = ? AND status <> 'achieved'`,
			prj.tenantID, prj.id)
		if err != nil {
			return stats, err
		}
		type mlsRow struct {
			id, name, status, ownerID string
			targetSlot                int
		}
		var milestones []mlsRow
		for mRows.Next() {
			var mr mlsRow
			if err := mRows.Scan(&mr.id, &mr.name, &mr.targetSlot, &mr.status, &mr.ownerID); err == nil {
				milestones = append(milestones, mr)
			}
		}
		_ = mRows.Close()

		for _, mls := range milestones {
			isOverdue := mls.status == "overdue" || mls.targetSlot <= todaySlot
			isAtRisk := mls.status == "at_risk"
			isDueSoon := mls.targetSlot > todaySlot && cal.WorkingSlotsBetween(todayEndSlot, mls.targetSlot) <= 4
			if !isOverdue && !isAtRisk && !isDueSoon {
				continue
			}

			targetISO, _ := cpm.SlotToISODate(max(0, mls.targetSlot-1))
			var title, body string
			switch {
			case isOverdue:
				title = fmt.Sprintf("里程碑已逾期：「%s」", mls.name)
				body = fmt.Sprintf("项目「%s」里程碑目标日期为 %s，现已逾期，请尽快确认验收状态。", prj.name, targetISO)
			case isAtRisk:
				title = fmt.Sprintf("里程碑延期预警：「%s」", mls.name)
				body = fmt.Sprintf("项目「%s」里程碑（目标 %s）处于风险状态，请重点关注关键路径任务。", prj.name, targetISO)
			default:
				title = fmt.Sprintf("里程碑临近到期：「%s」", mls.name)
				body = fmt.Sprintf("项目「%s」里程碑将于 %s（2 个工作日内）到期，请提前准备交付物。", prj.name, targetISO)
			}

			dedupKey := fmt.Sprintf("reminder:mls:%s:%s", mls.id, todayISO)
			for _, uid := range uniqueNonEmpty([]string{mls.ownerID, prj.ownerID}) {
				cands = append(cands, reminderCandidate{
					userID: uid, eventType: EventReminderMilestoneAlert, dedupKey: dedupKey,
					title: title, body: body, linkURL: projectLink(prj.id), counter: &stats.MilestoneSent,
				})
			}
		}

		if len(cands) == 0 {
			continue
		}
		if err := s.deliverReminders(ctx, prj, dayStartMs, nowMs, cands); err != nil {
			return stats, err
		}
	}

	return stats, nil
}

// deliverReminders delivers one project's reminder candidates: recipients, preferences and the day's
// already-delivered keys are loaded in bulk, new in-app rows and email claims share one transaction,
// and each candidate's counter is bumped once when any channel delivered it.
func (s *Service) deliverReminders(ctx context.Context, prj reminderProject, dayStartMs, nowMs int64, cands []reminderCandidate) error {
	uids := make([]string, 0, 8)
	seen := make(map[string]struct{})
	for _, c := range cands {
		if _, ok := seen[c.userID]; !ok {
			seen[c.userID] = struct{}{}
			uids = append(uids, c.userID)
		}
	}
	emails, err := s.eligibleRecipients(ctx, prj.tenantID, prj.id, uids)
	if err != nil {
		return err
	}
	if len(emails) == 0 {
		return nil
	}
	eligibleIDs := make([]string, 0, len(emails))
	for _, uid := range uids {
		if _, ok := emails[uid]; ok {
			eligibleIDs = append(eligibleIDs, uid)
		}
	}
	prefs, err := s.loadChannelPrefs(ctx, prj.tenantID, eligibleIDs, reminderEventTypes)
	if err != nil {
		return err
	}

	smtpOn := s.SMTPEnabled()
	anyEmail := false
	for _, uid := range eligibleIDs {
		for _, et := range reminderEventTypes {
			if prefs[uid][et].email && smtpOn && emails[uid] != "" {
				anyEmail = true
			}
		}
	}
	inAppDone, err := s.loadDeliveredKeys(ctx, `
		SELECT user_id, dedup_key FROM phg_notifications
		WHERE tenant_id = ? AND project_id = ? AND category = 'reminder' AND created_at_ms >= ?`,
		prj.tenantID, prj.id, dayStartMs)
	if err != nil {
		return err
	}
	emailDone := map[string]struct{}{}
	if anyEmail {
		if emailDone, err = s.loadDeliveredKeys(ctx, `
			SELECT user_id, dedup_key FROM phg_notification_sends
			WHERE tenant_id = ? AND project_id = ? AND channel = 'email' AND sent_at_ms >= ?`,
			prj.tenantID, prj.id, dayStartMs); err != nil {
			return err
		}
	}

	localNow := time.UnixMilli(nowMs).In(s.loc)
	nowMin := localNow.Hour()*60 + localNow.Minute()
	type pending struct {
		cand  reminderCandidate
		notif *Notification
		email bool
		inDND bool
	}
	var work []*pending
	for _, c := range cands {
		addr, ok := emails[c.userID]
		if !ok {
			continue
		}
		p := prefs[c.userID][c.eventType]
		key := c.userID + "\x00" + c.dedupKey
		inDND := IsInDND(nowMin, p.dndStart, p.dndEnd)
		_, appDone := inAppDone[key]
		_, mailDone := emailDone[key]
		w := &pending{cand: c, inDND: inDND}
		if p.inApp && !appDone {
			w.notif = &Notification{
				ID:          s.idGen.newID("ntf", nowMs),
				TenantID:    prj.tenantID,
				WorkspaceID: prj.workspaceID,
				ProjectID:   prj.id,
				UserID:      c.userID,
				Category:    CategoryReminder,
				EventType:   c.eventType,
				Title:       truncateRunes(c.title, 220),
				Body:        truncateRunes(c.body, 2000),
				LinkURL:     truncateRunes(c.linkURL, 500),
				DedupKey:    truncateRunes(c.dedupKey, 180),
				CreatedAtMs: nowMs,
			}
		}
		w.email = p.email && smtpOn && addr != "" && !inDND && !mailDone
		if w.notif != nil || w.email {
			work = append(work, w)
		}
	}
	if len(work) == 0 {
		return nil
	}

	err = s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		rows := make([]*Notification, 0, len(work))
		for _, w := range work {
			if w.notif != nil {
				rows = append(rows, w.notif)
			}
		}
		if err := insertNotificationRows(txCtx, tx, rows); err != nil {
			return err
		}
		for _, w := range work {
			if !w.email {
				continue
			}
			claimed, err := claimChannelSend(txCtx, tx, prj.tenantID, prj.id, w.cand.userID, channelEmail, w.cand.dedupKey, nowMs, 0)
			if err != nil {
				return err
			}
			w.email = claimed
		}
		return nil
	})
	if err != nil {
		return err
	}

	for _, w := range work {
		if w.notif != nil && !w.inDND {
			s.sse.Publish(*w.notif)
		}
		if w.email {
			s.sendNotificationEmail(emails[w.cand.userID], w.cand.title, w.cand.body, w.cand.linkURL)
		}
		if w.notif != nil || w.email {
			*w.cand.counter++
		}
	}
	return nil
}

// insertNotificationRows writes new in-app rows with multi-row INSERTs.
func insertNotificationRows(ctx context.Context, tx db.Tx, rows []*Notification) error {
	for start := 0; start < len(rows); start += reminderInsertChunk {
		chunk := rows[start:min(start+reminderInsertChunk, len(rows))]
		values := make([]byte, 0, len(chunk)*48)
		args := make([]any, 0, len(chunk)*12)
		for i, n := range chunk {
			if i > 0 {
				values = append(values, ", "...)
			}
			values = append(values, "(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, 0, ?)"...)
			args = append(args, n.ID, n.TenantID, n.WorkspaceID, n.ProjectID, n.UserID,
				n.Category, n.EventType, n.Title, n.Body, n.LinkURL, n.DedupKey, n.CreatedAtMs)
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO phg_notifications (
				id, tenant_id, workspace_id, project_id, user_id,
				category, event_type, title, body, link_url,
				dedup_key, is_read, read_at_ms, created_at_ms
			) VALUES `+string(values), args...); err != nil {
			return err
		}
	}
	return nil
}

// loadDeliveredKeys returns "userID\x00dedupKey" for every row of a (user_id, dedup_key) query.
func (s *Service) loadDeliveredKeys(ctx context.Context, query string, args ...any) (map[string]struct{}, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]struct{})
	for rows.Next() {
		var uid, key string
		if err := rows.Scan(&uid, &key); err != nil {
			return nil, err
		}
		out[uid+"\x00"+key] = struct{}{}
	}
	return out, rows.Err()
}

// loadProjectTaskCollaborators returns every task's collaborator user ids for a project in one query.
func (s *Service) loadProjectTaskCollaborators(ctx context.Context, tenantID, projectID string) (map[string][]string, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT task_id, user_id FROM phg_task_members
		WHERE tenant_id = ? AND project_id = ? AND role = 'collaborator'`,
		tenantID, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string][]string)
	for rows.Next() {
		var taskID, uid string
		if err := rows.Scan(&taskID, &uid); err != nil {
			return nil, err
		}
		out[taskID] = append(out[taskID], uid)
	}
	return out, rows.Err()
}

// uniqueNonEmpty drops blank and repeated ids, preserving first-seen order.
func uniqueNonEmpty(ids []string) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if id == "" || slices.Contains(out, id) {
			continue
		}
		out = append(out, id)
	}
	return out
}

func (s *Service) loadCompiledCalendar(ctx context.Context, tenantID, calendarID string, fallback *cpm.BitsetCalendar) *cpm.BitsetCalendar {
	if calendarID == "" {
		return fallback
	}
	var code, name, tz, overridesJSON string
	var mask int
	var ver int64
	err := s.db.QueryRowContext(ctx, `
		SELECT code, name, timezone_iana, workweek_mask, overrides_json, version
		FROM phg_calendars
		WHERE tenant_id = ? AND id = ?`,
		tenantID, calendarID).Scan(&code, &name, &tz, &mask, &overridesJSON, &ver)
	if err != nil {
		return fallback
	}
	var overrides []cpm.OverrideRule
	_ = json.Unmarshal([]byte(overridesJSON), &overrides)
	compiled, err := cpm.CompileCalendar(cpm.CalendarConfig{
		ID:           calendarID,
		Code:         code,
		Name:         name,
		TimezoneIANA: tz,
		Version:      ver,
		WorkweekMask: uint8(mask),
		Overrides:    overrides,
	})
	if err != nil {
		return fallback
	}
	return compiled
}

func (s *Service) resolveCalendarLocation(tz string) *time.Location {
	if tz == "" {
		return s.loc
	}
	if loaded, err := time.LoadLocation(tz); err == nil {
		return loaded
	}
	if tz == "Asia/Shanghai" {
		return time.FixedZone("Asia/Shanghai", 8*3600)
	}
	return s.loc
}
