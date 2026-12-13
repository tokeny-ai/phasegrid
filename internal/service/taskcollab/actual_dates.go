package taskcollab

import (
	"context"
	"database/sql"
	"errors"

	"github.com/tokeny-ai/phasegrid/internal/domain/cpm"
	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/events"
)

// AutoFillActualDatesOnStatusChange implements D09 §4.3 via the Phase 0 event bus:
// when a leaf task transitions to in_progress and has no actual_start_slot, it fills today's slot;
// when it transitions to done and has no actual_end_slot, it fills today's slot (clamped >= actual_start_slot).
// Manual values are never overwritten.
func (s *Service) AutoFillActualDatesOnStatusChange(ctx context.Context, ev events.Event) (int64, bool, error) {
	if s == nil || s.db == nil {
		return 0, false, nil
	}
	if ev.TenantID == "" || ev.ProjectID == "" || ev.TargetID == "" || ev.TargetType != events.TargetTask {
		return 0, false, nil
	}
	statusChange, ok := ev.Changes[events.TaskFieldStatus]
	if !ok {
		return 0, false, nil
	}
	afterStatus, ok := statusChange.After.(string)
	if !ok {
		return 0, false, nil
	}
	beforeStatus, _ := statusChange.Before.(string)
	if afterStatus == beforeStatus {
		return 0, false, nil
	}
	isFill := afterStatus == "in_progress" || afterStatus == "done"
	isRollbackFromDone := beforeStatus == "done" && afterStatus != "done"
	isRollbackToOpen := (afterStatus == "todo" || afterStatus == "backlog") && (beforeStatus == "in_progress" || beforeStatus == "done")
	if !isFill && !isRollbackFromDone && !isRollbackToOpen {
		return 0, false, nil
	}
	if tp, ok := ev.Payload.(events.TaskPayload); ok && tp.IsSummary {
		return 0, false, nil
	}

	todaySlot := currentCSTSlot(s.nowFunc())
	now := s.nowFunc()
	var newRev int64
	var mutated bool

	err := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		var isSummary int
		var curStatus string
		var actStart, actEnd sql.NullInt64
		err := tx.QueryRowContext(txCtx, `
			SELECT is_summary, status, actual_start_slot, actual_end_slot
			FROM phg_tasks
			WHERE tenant_id = ? AND project_id = ? AND id = ?`,
			ev.TenantID, ev.ProjectID, ev.TargetID,
		).Scan(&isSummary, &curStatus, &actStart, &actEnd)
		if errors.Is(err, db.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if isSummary == 1 || curStatus != afterStatus {
			return nil
		}

		nextStart := actStart
		nextEnd := actEnd

		if isRollbackFromDone {
			nextEnd = sql.NullInt64{}
		}
		if isRollbackToOpen {
			nextEnd = sql.NullInt64{}
			if nextStart.Valid && nextStart.Int64 == int64(todaySlot) {
				nextStart = sql.NullInt64{}
			}
		}

		switch afterStatus {
		case "in_progress":
			if !nextStart.Valid {
				val := int64(todaySlot)
				if nextEnd.Valid && val > nextEnd.Int64 {
					val = nextEnd.Int64
				}
				nextStart = sql.NullInt64{Int64: val, Valid: true}
			}
		case "done":
			if !nextStart.Valid {
				val := int64(todaySlot)
				if nextEnd.Valid && val > nextEnd.Int64 {
					val = nextEnd.Int64
				}
				nextStart = sql.NullInt64{Int64: val, Valid: true}
			}
			if !nextEnd.Valid {
				val := int64(todaySlot)
				if nextStart.Valid && val < nextStart.Int64 {
					val = nextStart.Int64
				}
				nextEnd = sql.NullInt64{Int64: val, Valid: true}
			}
		}

		// When DomainService already wrote the desired actual_start_slot / actual_end_slot synchronously
		// inside the status transition transaction, this is a no-op with zero rev bump.
		if nextStart == actStart && nextEnd == actEnd {
			return nil
		}

		if _, err := tx.ExecContext(txCtx, `
			UPDATE phg_tasks
			SET actual_start_slot = ?, actual_end_slot = ?, updated_at_ms = ?
			WHERE tenant_id = ? AND project_id = ? AND id = ?`,
			nextStart, nextEnd, now, ev.TenantID, ev.ProjectID, ev.TargetID,
		); err != nil {
			return err
		}
		if _, err := tx.ExecContext(txCtx, `
			UPDATE phg_projects
			SET rev = rev + 1, updated_at_ms = ?
			WHERE tenant_id = ? AND id = ?`,
			now, ev.TenantID, ev.ProjectID,
		); err != nil {
			return err
		}
		if err := tx.QueryRowContext(txCtx,
			`SELECT rev FROM phg_projects WHERE tenant_id = ? AND id = ?`,
			ev.TenantID, ev.ProjectID,
		).Scan(&newRev); err != nil {
			return err
		}
		mutated = true
		return nil
	})
	return newRev, mutated, err
}

// currentCSTSlot converts a UTC millisecond timestamp to the Asia/Shanghai epoch half-day slot,
// matching project.DomainService.currentEvalSlot (R3).
func currentCSTSlot(nowMs int64) int {
	cstSec := nowMs/1000 + 8*3600
	daysSince1970 := int(cstSec / 86400)
	dayIdx := daysSince1970 - 18262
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
