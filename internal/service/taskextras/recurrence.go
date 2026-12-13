package taskextras

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"net/http"
	"strings"
	"sync"

	"github.com/tokeny-ai/phasegrid/internal/domain/cpm"
	"github.com/tokeny-ai/phasegrid/internal/domain/project"
	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/events"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
)

func isLeapYear(y int) bool {
	return (y%4 == 0 && y%100 != 0) || (y%400 == 0)
}

func daysInMonth(y, m int) int {
	switch m {
	case 1, 3, 5, 7, 8, 10, 12:
		return 31
	case 4, 6, 9, 11:
		return 30
	case 2:
		if isLeapYear(y) {
			return 29
		}
		return 28
	default:
		return 30
	}
}

func isValidRuleType(rt string) bool {
	switch rt {
	case RuleDaily, RuleWorkdays, RuleWeekly, RuleMonthly, RuleEveryNDays:
		return true
	default:
		return false
	}
}

// ComputeNextRecurrenceSlot computes the next working AM/PM half-day slot strictly after fromSlot
// according to spec, snapping non-working days and statutory holidays forward using cal.
func ComputeNextRecurrenceSlot(cal *cpm.BitsetCalendar, fromSlot int, spec RecurrenceSpec) (int, error) {
	if !isValidRuleType(spec.RuleType) {
		return 0, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_RECURRENCE_RULE", "不支持的重复周期类型")
	}
	if cal == nil {
		cal = cpm.MustCompileDefaultChinaCalendar()
	}
	if fromSlot < 0 {
		fromSlot = 0
	}
	if fromSlot >= cpm.MaxSlots {
		return 0, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "SLOT_OUT_OF_HORIZON", "排期槽位超出 2049-12-31 上限")
	}
	interval := spec.IntervalVal
	if interval < 1 {
		interval = 1
	}
	if interval > 365 {
		return 0, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_INTERVAL", "重复间隔须在 1..365 之间")
	}

	fromDay := fromSlot >> 1

	var candidateSlot int
	switch spec.RuleType {
	case RuleDaily, RuleEveryNDays:
		targetDay := fromDay + interval
		if targetDay >= cpm.MaxDays {
			return 0, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "SLOT_OUT_OF_HORIZON", "下一次重复日期超出 2049-12-31 上限")
		}
		candidateSlot = targetDay * 2

	case RuleWorkdays:
		// Count `interval` working days (days having at least one working half-day slot) strictly after fromDay.
		found := 0
		targetDay := fromDay
		for d := fromDay + 1; d < cpm.MaxDays; d++ {
			if cal.IsWorkingSlot(d*2) || cal.IsWorkingSlot(d*2+1) {
				found++
				if found == interval {
					targetDay = d
					break
				}
			}
		}
		if found < interval {
			return 0, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "SLOT_OUT_OF_HORIZON", "下一次重复工作日超出 2049-12-31 上限")
		}
		candidateSlot = targetDay * 2

	case RuleWeekly:
		mask := spec.WeekdaysMask & 0x7F
		if mask == 0 {
			mask = 1 << uint(cpm.WeekdayOfDayIdx(fromDay))
		}
		// ISO week anchor (Monday = 0 .. Sunday = 6) so multi-weekday intervals stay aligned to calendar weeks.
		wd := cpm.WeekdayOfDayIdx(fromDay)
		isoOffset := (wd + 6) % 7
		weekStart := fromDay - isoOffset

		targetDay := -1
		for d := fromDay + 1; d < weekStart+7; d++ {
			if (mask & (1 << uint(cpm.WeekdayOfDayIdx(d)))) != 0 {
				targetDay = d
				break
			}
		}
		if targetDay < 0 {
			nextWeekStart := weekStart + interval*7
			for d := nextWeekStart; d < nextWeekStart+7; d++ {
				if (mask & (1 << uint(cpm.WeekdayOfDayIdx(d)))) != 0 {
					targetDay = d
					break
				}
			}
		}
		if targetDay < 0 || targetDay >= cpm.MaxDays {
			return 0, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "SLOT_OUT_OF_HORIZON", "下一次每周重复日期超出 2049-12-31 上限")
		}
		candidateSlot = targetDay * 2

	case RuleMonthly:
		y, m, d := cpm.DayIdxToCivil(fromDay)
		targetMD := spec.MonthDay
		if targetMD <= 0 {
			targetMD = d
		}
		if targetMD > 31 {
			targetMD = 31
		}

		var ny, nm, nd int
		// If interval == 1 and the target day has not yet arrived in the current month (or the prior
		// occurrence snapped across a month boundary into early next month), land on this month's day.
		clampedCur := min(targetMD, daysInMonth(y, m))
		if interval == 1 && clampedCur > d {
			ny, nm, nd = y, m, clampedCur
		} else {
			totalMonths := (y*12 + (m - 1)) + interval
			ny = totalMonths / 12
			nm = (totalMonths % 12) + 1
			nd = min(targetMD, daysInMonth(ny, nm))
		}
		dayIdx, err := cpm.CivilToDayIdx(ny, nm, nd)
		if err != nil {
			return 0, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "SLOT_OUT_OF_HORIZON", err.Error())
		}
		candidateSlot = dayIdx * 2
	}

	nextWork, err := cal.NextWorkingSlot(candidateSlot)
	if err != nil {
		return 0, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "SLOT_OUT_OF_HORIZON", err.Error())
	}
	return nextWork, nil
}

// IsCalendarRecurrenceDue reports whether a calendar_ahead recurrence rule scheduled for nextRunSlot
// should generate its next task at todaySlot given leadWorkdays working days of advance notice.
func IsCalendarRecurrenceDue(cal *cpm.BitsetCalendar, todaySlot, nextRunSlot, leadWorkdays int) bool {
	if leadWorkdays <= 0 {
		return todaySlot >= nextRunSlot
	}
	if cal == nil {
		cal = cpm.MustCompileDefaultChinaCalendar()
	}
	triggerSlot, err := cal.AddWorkingHalfDays(nextRunSlot, -leadWorkdays*2)
	if err != nil {
		// Underflow before epoch means trigger point is already in the past -> due now.
		return true
	}
	return todaySlot >= triggerSlot
}

type recurrenceRow struct {
	TaskRecurrence
	TenantID string
}

func scanRecurrenceRow(scanner interface{ Scan(dest ...any) error }) (recurrenceRow, error) {
	var r recurrenceRow
	var enabledInt int
	err := scanner.Scan(
		&r.ID, &r.TenantID, &r.WorkspaceID, &r.ProjectID, &r.SourceTaskID,
		&r.RuleType, &r.IntervalVal, &r.WeekdaysMask, &r.MonthDay,
		&r.TriggerMode, &r.LeadWorkdays, &r.NextRunSlot, &r.LastGeneratedTaskID,
		&enabledInt, &r.CreatedBy, &r.CreatedAtMs, &r.UpdatedAtMs,
	)
	r.Enabled = enabledInt == 1
	return r, err
}

func (s *Service) findRecurrenceForTask(ctx context.Context, tenantID, projectID, taskID string) (*recurrenceRow, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, tenant_id, workspace_id, project_id, source_task_id,
		       rule_type, interval_val, weekdays_mask, month_day,
		       trigger_mode, lead_workdays, next_run_slot, last_generated_task_id,
		       enabled, created_by, created_at_ms, updated_at_ms
		FROM phg_task_recurrences
		WHERE tenant_id = ? AND project_id = ? AND source_task_id = ?
		LIMIT 1`, tenantID, projectID, taskID)
	rec, err := scanRecurrenceRow(row)
	if err == nil {
		return &rec, nil
	}
	if !errors.Is(err, db.ErrNoRows) {
		return nil, err
	}
	// Follow the chain when inspecting a task that was generated by a recurrence rule.
	row2 := s.db.QueryRowContext(ctx, `
		SELECT id, tenant_id, workspace_id, project_id, source_task_id,
		       rule_type, interval_val, weekdays_mask, month_day,
		       trigger_mode, lead_workdays, next_run_slot, last_generated_task_id,
		       enabled, created_by, created_at_ms, updated_at_ms
		FROM phg_task_recurrences
		WHERE tenant_id = ? AND project_id = ? AND last_generated_task_id = ?
		LIMIT 1`, tenantID, projectID, taskID)
	rec2, err2 := scanRecurrenceRow(row2)
	if err2 == nil {
		return &rec2, nil
	}
	if errors.Is(err2, db.ErrNoRows) {
		return nil, nil
	}
	return nil, err2
}

// GetRecurrence returns the recurrence rule attached to a task (or nil when none is configured).
func (s *Service) GetRecurrence(ctx context.Context, rc reqctx.RequestContext, projectID, taskID string) (*TaskRecurrence, error) {
	if _, _, err := s.requireProjectAccess(ctx, rc, projectID, "task:read"); err != nil {
		return nil, err
	}
	if _, err := s.loadTaskMeta(ctx, rc.TenantID, projectID, taskID); err != nil {
		return nil, err
	}
	rec, err := s.findRecurrenceForTask(ctx, rc.TenantID, projectID, taskID)
	if err != nil {
		return nil, err
	}
	if rec == nil {
		return nil, nil
	}
	out := rec.TaskRecurrence
	return &out, nil
}

// UpsertRecurrence creates or updates the recurrence rule bound to a leaf task.
func (s *Service) UpsertRecurrence(ctx context.Context, rc reqctx.RequestContext, cmd UpsertRecurrenceCmd) (*TaskRecurrence, error) {
	pm, _, err := s.requireProjectAccess(ctx, rc, cmd.ProjectID, "task:write")
	if err != nil {
		return nil, err
	}
	if err := requireProjectWritable(pm, "配置重复任务规则"); err != nil {
		return nil, err
	}
	ruleType := strings.ToLower(strings.TrimSpace(cmd.RuleType))
	if !isValidRuleType(ruleType) {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_RECURRENCE_RULE", "重复规则类型仅支持 daily / workdays / weekly / monthly / every_n_days")
	}
	interval := cmd.IntervalVal
	if interval == 0 {
		interval = 1
	}
	if interval < 1 || interval > 365 {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_INTERVAL", "重复间隔须在 1..365 之间")
	}
	if cmd.WeekdaysMask < 0 || cmd.WeekdaysMask > 127 {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_WEEKDAYS_MASK", "星期掩码须在 0..127 之间")
	}
	if cmd.MonthDay < 0 || cmd.MonthDay > 31 {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_MONTH_DAY", "每月重复日期须在 0..31 之间")
	}
	triggerMode := strings.ToLower(strings.TrimSpace(cmd.TriggerMode))
	if triggerMode == "" {
		triggerMode = TriggerOnComplete
	}
	if triggerMode != TriggerOnComplete && triggerMode != TriggerCalendarAhead {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_TRIGGER_MODE", "触发方式仅支持 on_complete 或 calendar_ahead")
	}
	leadWorkdays := cmd.LeadWorkdays
	if triggerMode == TriggerOnComplete {
		leadWorkdays = 0
	}
	if leadWorkdays < 0 || leadWorkdays > 60 {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_LEAD_WORKDAYS", "提前生成工作日数须在 0..60 之间")
	}
	enabled := true
	if cmd.Enabled != nil {
		enabled = *cmd.Enabled
	}

	var saved TaskRecurrence
	err = s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		tm, err := s.loadTaskMeta(txCtx, rc.TenantID, pm.ID, cmd.TaskID)
		if err != nil {
			return err
		}
		if tm.IsSummary == 1 {
			return errs.New(project.CodeSummaryImmutableField, http.StatusUnprocessableEntity, "SUMMARY_RECURRENCE_UNSUPPORTED", "汇总父任务不支持配置重复规则，请在具体叶任务上设置")
		}
		cal, err := s.loadCompiledCalendar(txCtx, rc.TenantID, pm.CalendarID)
		if err != nil {
			return err
		}

		baseSlot := tm.StartSlot
		if baseSlot < 0 {
			baseSlot = s.currentEvalSlot()
		}
		baseDay := baseSlot >> 1

		weekdaysMask := cmd.WeekdaysMask
		if ruleType == RuleWeekly && weekdaysMask == 0 {
			weekdaysMask = 1 << uint(cpm.WeekdayOfDayIdx(baseDay))
		}
		monthDay := cmd.MonthDay
		if ruleType == RuleMonthly && monthDay == 0 {
			_, _, d := cpm.DayIdxToCivil(baseDay)
			monthDay = d
		}

		existing, err := s.findRecurrenceForTask(txCtx, rc.TenantID, pm.ID, tm.ID)
		if err != nil {
			return err
		}

		spec := RecurrenceSpec{
			RuleType:     ruleType,
			IntervalVal:  interval,
			WeekdaysMask: weekdaysMask,
			MonthDay:     monthDay,
		}
		var nextRunSlot int
		if cmd.NextRunSlot != nil {
			if *cmd.NextRunSlot < 0 || *cmd.NextRunSlot >= cpm.MaxSlots {
				return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_NEXT_RUN_SLOT", "下次生成槽位越界")
			}
			snapped, cErr := cal.NextWorkingSlot(*cmd.NextRunSlot)
			if cErr != nil {
				return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "SLOT_OUT_OF_HORIZON", cErr.Error())
			}
			nextRunSlot = snapped
		} else {
			nextRunSlot, err = ComputeNextRecurrenceSlot(cal, baseSlot, spec)
			if err != nil {
				return err
			}
			// When creating or re-enabling a calendar_ahead recurrence, clamp computed nextRunSlot >= todaySlot
			// so a rule on a past-dated task never backdates its first upcoming run into the past.
			if triggerMode == TriggerCalendarAhead && (existing == nil || (!existing.Enabled && enabled)) {
				todaySlot := s.currentEvalSlot()
				if nextRunSlot < todaySlot {
					recomputed, rErr := ComputeNextRecurrenceSlot(cal, todaySlot, spec)
					if rErr != nil {
						return rErr
					}
					if recomputed < todaySlot {
						recomputed, rErr = cal.NextWorkingSlot(todaySlot)
						if rErr != nil {
							return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "SLOT_OUT_OF_HORIZON", rErr.Error())
						}
					}
					nextRunSlot = recomputed
				}
			}
		}

		now := s.nowMs()
		enabledInt := 0
		if enabled {
			enabledInt = 1
		}

		if existing != nil {
			if _, err := tx.ExecContext(txCtx, `
				UPDATE phg_task_recurrences
				SET rule_type = ?, interval_val = ?, weekdays_mask = ?, month_day = ?,
				    trigger_mode = ?, lead_workdays = ?, next_run_slot = ?, enabled = ?, updated_at_ms = ?
				WHERE id = ? AND tenant_id = ?`,
				ruleType, interval, weekdaysMask, monthDay,
				triggerMode, leadWorkdays, nextRunSlot, enabledInt, now,
				existing.ID, rc.TenantID,
			); err != nil {
				return err
			}
			saved = existing.TaskRecurrence
			saved.RuleType = ruleType
			saved.IntervalVal = interval
			saved.WeekdaysMask = weekdaysMask
			saved.MonthDay = monthDay
			saved.TriggerMode = triggerMode
			saved.LeadWorkdays = leadWorkdays
			saved.NextRunSlot = nextRunSlot
			saved.Enabled = enabled
			saved.UpdatedAtMs = now
			return nil
		}

		recID := newPrefixedID("rec")
		if _, err := tx.ExecContext(txCtx, `
			INSERT INTO phg_task_recurrences (
				id, tenant_id, workspace_id, project_id, source_task_id,
				rule_type, interval_val, weekdays_mask, month_day,
				trigger_mode, lead_workdays, next_run_slot, last_generated_task_id,
				enabled, created_by, created_at_ms, updated_at_ms
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', ?, ?, ?, ?)`,
			recID, rc.TenantID, pm.WorkspaceID, pm.ID, tm.ID,
			ruleType, interval, weekdaysMask, monthDay,
			triggerMode, leadWorkdays, nextRunSlot,
			enabledInt, rc.ActorID, now, now,
		); err != nil {
			return err
		}
		saved = TaskRecurrence{
			ID:           recID,
			WorkspaceID:  pm.WorkspaceID,
			ProjectID:    pm.ID,
			SourceTaskID: tm.ID,
			RuleType:     ruleType,
			IntervalVal:  interval,
			WeekdaysMask: weekdaysMask,
			MonthDay:     monthDay,
			TriggerMode:  triggerMode,
			LeadWorkdays: leadWorkdays,
			NextRunSlot:  nextRunSlot,
			Enabled:      enabled,
			CreatedBy:    rc.ActorID,
			CreatedAtMs:  now,
			UpdatedAtMs:  now,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &saved, nil
}

// DeleteRecurrence removes the recurrence rule associated with a task.
func (s *Service) DeleteRecurrence(ctx context.Context, rc reqctx.RequestContext, projectID, taskID string) error {
	pm, _, err := s.requireProjectAccess(ctx, rc, projectID, "task:write")
	if err != nil {
		return err
	}
	if err := requireProjectWritable(pm, "删除重复任务规则"); err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `
		DELETE FROM phg_task_recurrences
		WHERE tenant_id = ? AND project_id = ? AND (source_task_id = ? OR last_generated_task_id = ?)`,
		rc.TenantID, pm.ID, taskID, taskID)
	return err
}

// HandleDomainEvent subscribes to the shared events.Bus and generates the next occurrence
// immediately whenever a task with an enabled on_complete recurrence transitions into "done".
func (s *Service) HandleDomainEvent(ctx context.Context, ev events.Event) {
	if s.db == nil || s.prjSvc == nil {
		return
	}
	if ev.TargetType != events.TargetTask || ev.TenantID == "" || ev.ProjectID == "" || ev.TargetID == "" {
		return
	}
	if ev.Type == events.TaskDeleted {
		_, _ = s.db.ExecContext(ctx, `
			UPDATE phg_task_recurrences
			SET last_generated_task_id = '', updated_at_ms = ?
			WHERE tenant_id = ? AND project_id = ? AND last_generated_task_id = ?`,
			s.nowMs(), ev.TenantID, ev.ProjectID, ev.TargetID)
		return
	}
	statusChange, ok := ev.Changes[events.TaskFieldStatus]
	if !ok {
		return
	}
	afterStatus, _ := statusChange.After.(string)
	beforeStatus, _ := statusChange.Before.(string)
	if afterStatus != project.StatusDone || beforeStatus == project.StatusDone {
		return
	}

	row := s.db.QueryRowContext(ctx, `
		SELECT id, tenant_id, workspace_id, project_id, source_task_id,
		       rule_type, interval_val, weekdays_mask, month_day,
		       trigger_mode, lead_workdays, next_run_slot, last_generated_task_id,
		       enabled, created_by, created_at_ms, updated_at_ms
		FROM phg_task_recurrences
		WHERE tenant_id = ? AND project_id = ? AND enabled = 1 AND trigger_mode = 'on_complete'
		  AND ((source_task_id = ? AND last_generated_task_id = '') OR last_generated_task_id = ?)
		LIMIT 1`,
		ev.TenantID, ev.ProjectID, ev.TargetID, ev.TargetID)
	rec, err := scanRecurrenceRow(row)
	if err != nil {
		return
	}
	if _, _, err := s.triggerRecurrence(ctx, rec, ev.TargetID, ev.ActorID, false); err != nil {
		log.Printf("taskextras: on_complete recurrence %s failed: %v", rec.ID, err)
	}
}

const (
	// recurrenceScanPage bounds one keyset page of the calendar_ahead scan.
	recurrenceScanPage = 200
	// recurrenceRetryBaseMs is the first backoff after a failed generation (one scan interval).
	recurrenceRetryBaseMs = int64(15 * 60 * 1000)
	// recurrenceRetryMaxMs caps the exponential backoff.
	recurrenceRetryMaxMs = int64(24 * 60 * 60 * 1000)
	// recurrenceMaxFailures consecutive failures of the same occurrence (about 1.5 days of retries)
	// disable the rule, so a permanently broken rule stops costing work on every scan.
	recurrenceMaxFailures = 8
)

type recurrenceFailure struct {
	slot      int
	count     int
	retryAtMs int64
}

// recurrenceFailureTracker remembers consecutive generation failures per rule. It is process-wide because
// the scan job builds a fresh Service on every run; the job lease keeps the scan on one instance, and losing
// the state on restart only means a failing rule is retried once more.
type recurrenceFailureTracker struct {
	mu sync.Mutex
	m  map[string]recurrenceFailure
}

var recurrenceFailures = &recurrenceFailureTracker{m: make(map[string]recurrenceFailure)}

// blocked reports whether rule recID is still backing off for the occurrence at slot.
func (t *recurrenceFailureTracker) blocked(recID string, slot int, nowMs int64) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	f, ok := t.m[recID]
	if !ok {
		return false
	}
	if f.slot != slot {
		// The rule advanced or was edited since it failed: start over.
		delete(t.m, recID)
		return false
	}
	return nowMs < f.retryAtMs
}

// fail records a failure and returns the consecutive failure count for the occurrence at slot.
func (t *recurrenceFailureTracker) fail(recID string, slot int, nowMs int64) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	f := t.m[recID]
	if f.slot != slot {
		f = recurrenceFailure{slot: slot}
	}
	f.count++
	backoff := recurrenceRetryBaseMs << min(f.count-1, 20)
	f.retryAtMs = nowMs + min(backoff, recurrenceRetryMaxMs)
	t.m[recID] = f
	return f.count
}

func (t *recurrenceFailureTracker) clear(recID string) {
	t.mu.Lock()
	delete(t.m, recID)
	t.mu.Unlock()
}

// ScanDueCalendarRecurrences executes the lease-protected calendar_ahead background sweep,
// generating due occurrences across all tenants and returning the number of created tasks.
//
// Candidates are paged by (next_run_slot, id) until exhausted, so rules that are not due yet or keep
// failing can never hide due rules behind a fixed LIMIT; rules of archived/completed projects are
// excluded in SQL. Failing rules back off exponentially and are disabled after recurrenceMaxFailures.
func (s *Service) ScanDueCalendarRecurrences(ctx context.Context) (int, error) {
	if s.db == nil || s.prjSvc == nil {
		return 0, nil
	}
	todaySlot := s.currentEvalSlot()
	// Upper bound: max lead_workdays is 60 working days (~100 calendar days = 200 slots, pad generously to 300 slots).
	maxScanSlot := min(cpm.MaxSlots, todaySlot+300)

	type calKey struct{ tenantID, calendarID string }
	calendars := make(map[calKey]*cpm.BitsetCalendar)
	generated := 0
	afterSlot, afterID := -1, ""
	for {
		rows, err := s.db.QueryContext(ctx, `
			SELECT r.id, r.tenant_id, r.workspace_id, r.project_id, r.source_task_id,
			       r.rule_type, r.interval_val, r.weekdays_mask, r.month_day,
			       r.trigger_mode, r.lead_workdays, r.next_run_slot, r.last_generated_task_id,
			       r.enabled, r.created_by, r.created_at_ms, r.updated_at_ms, p.calendar_id
			FROM phg_task_recurrences r
			JOIN phg_projects p ON p.tenant_id = r.tenant_id AND p.id = r.project_id
			WHERE r.enabled = 1 AND r.trigger_mode = 'calendar_ahead' AND r.next_run_slot <= ?
			  AND (r.next_run_slot > ? OR (r.next_run_slot = ? AND r.id > ?))
			  AND p.status NOT IN (?, ?)
			ORDER BY r.next_run_slot ASC, r.id ASC
			LIMIT ?`,
			maxScanSlot, afterSlot, afterSlot, afterID,
			project.ProjectArchived, project.ProjectCompleted, recurrenceScanPage)
		if err != nil {
			return generated, err
		}
		type candidate struct {
			rec   recurrenceRow
			calID string
		}
		var page []candidate
		for rows.Next() {
			var c candidate
			rec, sErr := scanRecurrenceRow(scanAppend{rows, []any{&c.calID}})
			if sErr != nil {
				_ = rows.Close()
				return generated, sErr
			}
			c.rec = rec
			page = append(page, c)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return generated, err
		}
		if err := rows.Close(); err != nil {
			return generated, err
		}

		for _, c := range page {
			if ctx.Err() != nil {
				return generated, ctx.Err()
			}
			rec := c.rec
			key := calKey{rec.TenantID, c.calID}
			cal, ok := calendars[key]
			if !ok {
				if cal, err = s.loadCompiledCalendar(ctx, rec.TenantID, c.calID); err != nil {
					log.Printf("taskextras: calendar %s for recurrence %s unavailable: %v", c.calID, rec.ID, err)
				}
				calendars[key] = cal
			}
			if cal == nil || !IsCalendarRecurrenceDue(cal, todaySlot, rec.NextRunSlot, rec.LeadWorkdays) {
				continue
			}
			if recurrenceFailures.blocked(rec.ID, rec.NextRunSlot, s.nowMs()) {
				continue
			}
			createdID, _, err := s.triggerRecurrence(ctx, rec, rec.SourceTaskID, rec.CreatedBy, true)
			if err != nil {
				s.recordRecurrenceFailure(ctx, rec, err)
				continue
			}
			recurrenceFailures.clear(rec.ID)
			if createdID != "" {
				generated++
			}
		}
		if len(page) < recurrenceScanPage {
			return generated, nil
		}
		last := page[len(page)-1].rec
		afterSlot, afterID = last.NextRunSlot, last.ID
	}
}

// recordRecurrenceFailure backs the rule off and disables it once the same occurrence has failed
// recurrenceMaxFailures times in a row.
func (s *Service) recordRecurrenceFailure(ctx context.Context, rec recurrenceRow, cause error) {
	n := recurrenceFailures.fail(rec.ID, rec.NextRunSlot, s.nowMs())
	if n < recurrenceMaxFailures {
		log.Printf("taskextras: calendar_ahead recurrence %s failed (%d/%d): %v", rec.ID, n, recurrenceMaxFailures, cause)
		return
	}
	// Guarded on next_run_slot so a rule the user edited meanwhile is left alone.
	if _, err := s.db.ExecContext(ctx, `
		UPDATE phg_task_recurrences SET enabled = 0, updated_at_ms = ?
		WHERE id = ? AND tenant_id = ? AND enabled = 1 AND next_run_slot = ?`,
		s.nowMs(), rec.ID, rec.TenantID, rec.NextRunSlot); err != nil {
		log.Printf("taskextras: disable failing recurrence %s: %v", rec.ID, err)
		return
	}
	recurrenceFailures.clear(rec.ID)
	log.Printf("taskextras: calendar_ahead recurrence %s disabled after %d consecutive failures: %v", rec.ID, n, cause)
}

// scanAppend scans a row whose trailing columns follow the ones the wrapped scanner function expects.
type scanAppend struct {
	rows  *sql.Rows
	extra []any
}

func (s scanAppend) Scan(dest ...any) error {
	return s.rows.Scan(append(dest, s.extra...)...)
}

func (s *Service) triggerRecurrence(
	ctx context.Context,
	expected recurrenceRow,
	templateTaskID string,
	actorID string,
	isCalendarAhead bool,
) (createdTaskID string, newRev int64, err error) {
	if strings.TrimSpace(actorID) == "" {
		actorID = expected.CreatedBy
	}
	if strings.TrimSpace(actorID) == "" {
		actorID = "system"
	}
	sysRC := reqctx.RequestContext{
		RequestID:      "req_recur_" + expected.ID,
		TenantID:       expected.TenantID,
		ActorID:        actorID,
		BoundWorkspace: expected.WorkspaceID,
		PrincipalType:  reqctx.PrincipalSystem,
	}

	err = s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		// Re-verify recurrence state inside tx to prevent duplicate task creation under concurrent triggers.
		curRow := tx.QueryRowContext(txCtx, `
			SELECT id, tenant_id, workspace_id, project_id, source_task_id,
			       rule_type, interval_val, weekdays_mask, month_day,
			       trigger_mode, lead_workdays, next_run_slot, last_generated_task_id,
			       enabled, created_by, created_at_ms, updated_at_ms
			FROM phg_task_recurrences
			WHERE id = ? AND tenant_id = ?`, expected.ID, expected.TenantID)
		cur, rErr := scanRecurrenceRow(curRow)
		if rErr != nil {
			if errors.Is(rErr, db.ErrNoRows) {
				return nil
			}
			return rErr
		}
		if !cur.Enabled || cur.NextRunSlot != expected.NextRunSlot || cur.LastGeneratedTaskID != expected.LastGeneratedTaskID {
			return nil
		}

		var pm projectMeta
		if err := tx.QueryRowContext(txCtx, `
			SELECT id, workspace_id, calendar_id, status, anchor_start_slot
			FROM phg_projects WHERE tenant_id = ? AND id = ?`,
			cur.TenantID, cur.ProjectID).Scan(&pm.ID, &pm.WorkspaceID, &pm.CalendarID, &pm.Status, &pm.AnchorStartSlot); err != nil {
			return nil
		}
		if pm.Status == project.ProjectArchived || pm.Status == project.ProjectCompleted {
			return nil
		}

		// Load template task (prefer triggering occurrence for on_complete so user edits carry forward).
		srcMeta, tErr := s.loadTaskMeta(txCtx, cur.TenantID, cur.ProjectID, templateTaskID)
		if tErr != nil && templateTaskID != cur.SourceTaskID {
			srcMeta, tErr = s.loadTaskMeta(txCtx, cur.TenantID, cur.ProjectID, cur.SourceTaskID)
		}
		if tErr != nil {
			return tErr
		}

		cal, err := s.loadCompiledCalendar(txCtx, cur.TenantID, pm.CalendarID)
		if err != nil {
			return err
		}
		targetSlot, cErr := cal.NextWorkingSlot(cur.NextRunSlot)
		if cErr != nil {
			return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "SLOT_OUT_OF_HORIZON", cErr.Error())
		}

		// Sanitize optional references (assignee / parent / milestone) in case they were removed since rule creation.
		var assigneePtr *string
		if srcMeta.AssigneeID != nil && *srcMeta.AssigneeID != "" {
			if ok, _ := s.isActiveWorkspaceMember(txCtx, cur.TenantID, pm.WorkspaceID, *srcMeta.AssigneeID); ok {
				cp := *srcMeta.AssigneeID
				assigneePtr = &cp
			}
		}
		var parentPtr *string
		if srcMeta.ParentTaskID != nil && *srcMeta.ParentTaskID != "" {
			var pDepth int
			if tx.QueryRowContext(txCtx, `SELECT wbs_depth FROM phg_tasks WHERE tenant_id = ? AND project_id = ? AND id = ?`,
				cur.TenantID, cur.ProjectID, *srcMeta.ParentTaskID).Scan(&pDepth) == nil && pDepth < 5 {
				cp := *srcMeta.ParentTaskID
				parentPtr = &cp
			}
		}
		var milestonePtr *string
		if srcMeta.MilestoneID != nil && *srcMeta.MilestoneID != "" {
			var mCnt int
			if tx.QueryRowContext(txCtx, `SELECT COUNT(1) FROM phg_milestones WHERE tenant_id = ? AND project_id = ? AND id = ?`,
				cur.TenantID, cur.ProjectID, *srcMeta.MilestoneID).Scan(&mCnt) == nil && mCnt > 0 {
				cp := *srcMeta.MilestoneID
				milestonePtr = &cp
			}
		}

		dur := srcMeta.DurationHalfDays
		alloc := srcMeta.AllocationPct
		if alloc < 10 || alloc > 200 {
			alloc = 100
		}
		zeroPct := 0
		delta, err := s.prjSvc.CreateTask(txCtx, sysRC, project.CreateTaskCmd{
			ProjectID:           cur.ProjectID,
			ParentTaskID:        parentPtr,
			MilestoneID:         milestonePtr,
			Title:               srcMeta.Title,
			Description:         srcMeta.Description,
			Status:              project.StatusTodo,
			Priority:            srcMeta.Priority,
			AssigneeID:          assigneePtr,
			AllocationPct:       alloc,
			DurationHalfDays:    &dur,
			ConstraintStartSlot: &targetSlot,
			ProgressPct:         &zeroPct,
			ItemType:            srcMeta.ItemType,
		})
		if err != nil {
			return err
		}

		// Copy checklist items (reset to undone) and drive_progress setting to the newly generated task.
		srcChecklist, err := s.loadChecklistItems(txCtx, cur.TenantID, cur.ProjectID, srcMeta.ID)
		if err != nil {
			return err
		}
		if len(srcChecklist) == 0 && srcMeta.ID != cur.SourceTaskID {
			srcChecklist, err = s.loadChecklistItems(txCtx, cur.TenantID, cur.ProjectID, cur.SourceTaskID)
			if err != nil {
				return err
			}
		}
		now := s.nowMs()
		slotShift := targetSlot - srcMeta.StartSlot
		for idx, it := range srcChecklist {
			var itemAssignee any
			if it.AssigneeID != nil && *it.AssigneeID != "" {
				if ok, _ := s.isActiveWorkspaceMember(txCtx, cur.TenantID, pm.WorkspaceID, *it.AssigneeID); ok {
					itemAssignee = *it.AssigneeID
				}
			}
			var itemDue any
			if it.DueSlot != nil {
				shifted := *it.DueSlot + slotShift
				if shifted >= 0 && shifted <= cpm.MaxSlots {
					itemDue = shifted
				}
			}
			if _, err := tx.ExecContext(txCtx, `
				INSERT INTO phg_task_checklist_items (
					id, tenant_id, project_id, task_id, title, done, assignee_id, due_slot, position, created_at_ms, updated_at_ms
				) VALUES (?, ?, ?, ?, ?, 0, ?, ?, ?, ?, ?)`,
				newPrefixedID("chk"), cur.TenantID, cur.ProjectID, delta.CreatedID,
				it.Title, itemAssignee, itemDue, idx, now, now,
			); err != nil {
				return err
			}
		}
		if drive, dErr := s.loadDriveProgress(txCtx, cur.TenantID, cur.ProjectID, srcMeta.ID); dErr == nil && drive {
			if err := s.upsertDriveProgressInTx(txCtx, tx, cur.TenantID, cur.ProjectID, delta.CreatedID, true, now); err != nil {
				return err
			}
		}

		// Advance next_run_slot for the subsequent occurrence.
		advanceFrom := targetSlot
		if isCalendarAhead {
			if today := s.currentEvalSlot(); today > advanceFrom {
				advanceFrom = today
			}
		}
		nextSlot, err := ComputeNextRecurrenceSlot(cal, advanceFrom, RecurrenceSpec{
			RuleType:     cur.RuleType,
			IntervalVal:  cur.IntervalVal,
			WeekdaysMask: cur.WeekdaysMask,
			MonthDay:     cur.MonthDay,
		})
		if err != nil {
			// If we hit the 2049 horizon, disable the rule cleanly instead of failing task generation.
			nextSlot = targetSlot
			if _, uErr := tx.ExecContext(txCtx, `
				UPDATE phg_task_recurrences
				SET last_generated_task_id = ?, enabled = 0, updated_at_ms = ?
				WHERE id = ? AND tenant_id = ?`,
				delta.CreatedID, now, cur.ID, cur.TenantID); uErr != nil {
				return uErr
			}
		} else {
			if _, uErr := tx.ExecContext(txCtx, `
				UPDATE phg_task_recurrences
				SET last_generated_task_id = ?, next_run_slot = ?, updated_at_ms = ?
				WHERE id = ? AND tenant_id = ?`,
				delta.CreatedID, nextSlot, now, cur.ID, cur.TenantID); uErr != nil {
				return uErr
			}
		}

		createdTaskID = delta.CreatedID
		newRev = delta.NewRev
		assigneeStr := ""
		if assigneePtr != nil {
			assigneeStr = *assigneePtr
		}
		s.publishEvent(txCtx, sysRC, cur.WorkspaceID, cur.ProjectID, events.Event{
			Type:       events.TaskRecurrenceGenerated,
			TargetType: events.TargetTask,
			TargetID:   createdTaskID,
			Payload: events.TaskRecurrenceGeneratedPayload{
				RecurrenceID:    cur.ID,
				SourceTaskID:    cur.SourceTaskID,
				GeneratedTaskID: createdTaskID,
				Title:           srcMeta.Title,
				RuleType:        cur.RuleType,
				TriggerMode:     cur.TriggerMode,
				StartSlot:       targetSlot,
				NextRunSlot:     nextSlot,
				AssigneeID:      assigneeStr,
				NewRev:          newRev,
			},
		})
		return nil
	})
	if err != nil {
		return "", 0, err
	}
	s.broadcastRev(expected.TenantID, expected.ProjectID, "task.recurrence_generated", newRev)
	return createdTaskID, newRev, nil
}
