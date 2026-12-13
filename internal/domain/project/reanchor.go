package project

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/tokeny-ai/phasegrid/internal/domain/cpm"
	"github.com/tokeny-ai/phasegrid/internal/platform/db"
)

// reanchorSlackSlots is how far a plan may end before today and still count as covered by today.
const reanchorSlackSlots = 40

// ReanchorOptions selects what the maintenance pass touches.
//
// The default is deliberately narrow: only projects that are not archived and whose whole plan
// already ended are moved, because shifting a live schedule out from under people is not a
// maintenance job. Explicit targeting (ProjectID) or Force widens it.
type ReanchorOptions struct {
	TenantID     string // "" = every tenant
	ProjectID    string // "" = every project in scope
	TodayISODate string // "YYYY-MM-DD"; "" = today in the project timezone
	Force        bool   // shift even when the plan still reaches today
	DryRun       bool   // compute the shift, then roll back the transaction
}

// ReanchorProjectResult is one project's outcome.
type ReanchorProjectResult struct {
	ProjectID string `json:"projectId"`
	TenantID  string `json:"tenantId"`
	Code      string `json:"code"`
	// Action is one of: shifted, up_to_date, skipped_live, empty.
	Action        string `json:"action"`
	OldAnchorSlot int    `json:"oldAnchorSlot"`
	NewAnchorSlot int    `json:"newAnchorSlot"`
	// ShiftHalfDays is the working half-day displacement applied to the anchor and every fixed date.
	ShiftHalfDays int `json:"shiftHalfDays"`
	OldStartSlot  int `json:"oldStartSlot"`
	OldEndSlot    int `json:"oldEndSlot"`
	NewStartSlot  int `json:"newStartSlot"`
	NewEndSlot    int `json:"newEndSlot"`
	MilestonesShifted int `json:"milestonesShifted"`
	BaselinesShifted  int `json:"baselinesShifted"`
	TasksRescheduled  int `json:"tasksRescheduled"`
}

// ReanchorResult is the whole pass.
type ReanchorResult struct {
	TodayISO  string                 `json:"todayIso"`
	TodaySlot int                    `json:"todaySlot"`
	DryRun    bool                   `json:"dryRun"`
	Projects  []ReanchorProjectResult `json:"projects"`
}

var errReanchorRollback = errors.New("reanchor: dry run rollback")

// ReanchorProjectsToToday moves plans that were anchored before today onto today's date and lets
// the CPM solver re-derive every start, end, float and critical flag against the project calendar.
//
// The shift is counted in *working* half-days (calendar ranks), not raw slots, so a plan that sat
// across Spring Festival keeps its working-day durations instead of silently changing them.
func (s *DomainService) ReanchorProjectsToToday(ctx context.Context, opt ReanchorOptions) (*ReanchorResult, error) {
	todayISO := strings.TrimSpace(opt.TodayISODate)
	if todayISO == "" {
		todayISO = time.Now().In(projectTimezone()).Format("2006-01-02")
	}
	todaySlot, err := cpm.ISODateToSlot(todayISO, "")
	if err != nil {
		return nil, mapCPMErr(err)
	}

	tenantID := strings.TrimSpace(opt.TenantID)
	projectID := strings.TrimSpace(opt.ProjectID)
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, tenant_id FROM phg_projects
		WHERE archived_at_ms IS NULL
		  AND (? = '' OR tenant_id = ?)
		  AND (? = '' OR id = ?)
		ORDER BY created_at_ms, id`, tenantID, tenantID, projectID, projectID)
	if err != nil {
		return nil, err
	}
	type target struct{ id, tenantID string }
	var targets []target
	for rows.Next() {
		var t target
		if err := rows.Scan(&t.id, &t.tenantID); err != nil {
			rows.Close()
			return nil, err
		}
		targets = append(targets, t)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	result := &ReanchorResult{TodayISO: todayISO, TodaySlot: todaySlot, DryRun: opt.DryRun, Projects: []ReanchorProjectResult{}}
	for _, t := range targets {
		res, err := s.reanchorOne(ctx, t.tenantID, t.id, todaySlot, opt)
		if err != nil {
			return nil, fmt.Errorf("reanchor %s: %w", t.id, err)
		}
		result.Projects = append(result.Projects, *res)
	}
	return result, nil
}

func (s *DomainService) reanchorOne(ctx context.Context, tenantID, projectID string, todaySlot int, opt ReanchorOptions) (*ReanchorProjectResult, error) {
	out := &ReanchorProjectResult{ProjectID: projectID, TenantID: tenantID}
	err := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		prj, err := s.loadProjectInTx(txCtx, tx, tenantID, projectID)
		if err != nil {
			return err
		}
		out.Code = prj.Code
		out.OldAnchorSlot = prj.AnchorStartSlot
		out.OldStartSlot = prj.CalcStartSlot
		out.OldEndSlot = prj.CalcEndSlot
		out.NewStartSlot = prj.CalcStartSlot
		out.NewEndSlot = prj.CalcEndSlot

		if prj.CalcEndSlot <= prj.CalcStartSlot {
			out.Action = "empty"
			out.NewAnchorSlot = prj.AnchorStartSlot
			return nil
		}

		cal, _, err := s.loadCompiledCalendarInTx(txCtx, tx, tenantID, prj.CalendarID)
		if err != nil {
			return err
		}
		newAnchor, err := cal.NextWorkingSlot(todaySlot)
		if err != nil {
			return err
		}
		out.NewAnchorSlot = newAnchor
		out.ShiftHalfDays = cal.PrefixWorkRank(newAnchor) - cal.PrefixWorkRank(prj.AnchorStartSlot)

		switch {
		case out.ShiftHalfDays <= 0:
			out.Action = "up_to_date"
			out.NewAnchorSlot = prj.AnchorStartSlot
			out.ShiftHalfDays = 0
			return nil
		case !opt.Force && prj.CalcEndSlot+reanchorSlackSlots >= todaySlot:
			out.Action = "skipped_live"
			return nil
		}

		shifted, err := shiftMilestoneTargetsInTx(txCtx, tx, tenantID, projectID, cal, out.ShiftHalfDays)
		if err != nil {
			return err
		}
		out.MilestonesShifted = shifted

		shiftedBaselines, err := shiftBaselinesInTx(txCtx, tx, tenantID, projectID, cal, out.ShiftHalfDays)
		if err != nil {
			return err
		}
		out.BaselinesShifted = shiftedBaselines

		if _, err := tx.ExecContext(txCtx,
			`UPDATE phg_projects SET anchor_start_slot = ?, updated_at_ms = ? WHERE tenant_id = ? AND id = ?`,
			newAnchor, s.nowMs(), tenantID, projectID); err != nil {
			return err
		}

		delta, err := s.recomputeAndPersistInTx(txCtx, tx, tenantID, projectID, cal, nil)
		if err != nil {
			return err
		}
		out.TasksRescheduled = len(delta.ChangedTasks)
		out.NewStartSlot = delta.ProjectStartSlot
		out.NewEndSlot = delta.ProjectEndSlot
		out.Action = "shifted"

		if opt.DryRun {
			return errReanchorRollback
		}
		return nil
	})
	if err != nil && !errors.Is(err, errReanchorRollback) {
		return nil, err
	}
	return out, nil
}

// shiftMilestoneTargetsInTx moves fixed milestone dates by the same working-rank displacement.
func shiftMilestoneTargetsInTx(ctx context.Context, tx db.Tx, tenantID, projectID string, cal *cpm.BitsetCalendar, deltaHalfDays int) (int, error) {
	rows, err := tx.QueryContext(ctx,
		`SELECT id, target_slot FROM phg_milestones WHERE tenant_id = ? AND project_id = ?`, tenantID, projectID)
	if err != nil {
		return 0, err
	}
	type row struct {
		id   string
		slot int
	}
	var items []row
	for rows.Next() {
		var it row
		if err := rows.Scan(&it.id, &it.slot); err != nil {
			rows.Close()
			return 0, err
		}
		items = append(items, it)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()

	shifted := 0
	for _, it := range items {
		next := shiftSlotByWorkRank(cal, it.slot, deltaHalfDays)
		if next == it.slot {
			continue
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE phg_milestones SET target_slot = ? WHERE tenant_id = ? AND project_id = ? AND id = ?`,
			next, tenantID, projectID, it.id); err != nil {
			return shifted, err
		}
		shifted++
	}
	return shifted, nil
}

// shiftBaselinesInTx moves captured baselines too, so the ghost comparison still lines up with the
// rescheduled bars instead of dangling seven years to the left of them.
func shiftBaselinesInTx(ctx context.Context, tx db.Tx, tenantID, projectID string, cal *cpm.BitsetCalendar, deltaHalfDays int) (int, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT id, snapshot_json, project_start_slot, project_end_slot
		FROM phg_baselines WHERE tenant_id = ? AND project_id = ?`, tenantID, projectID)
	if err != nil {
		return 0, err
	}
	type row struct {
		id        string
		snapshot  string
		startSlot int
		endSlot   int
	}
	var items []row
	for rows.Next() {
		var it row
		if err := rows.Scan(&it.id, &it.snapshot, &it.startSlot, &it.endSlot); err != nil {
			rows.Close()
			return 0, err
		}
		items = append(items, it)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()

	shifted := 0
	for _, it := range items {
		var blob BaselineSnapshotBlob
		if err := json.Unmarshal([]byte(it.snapshot), &blob); err != nil {
			// An unparseable snapshot is left exactly as it was rather than being rewritten blind.
			continue
		}
		for i := range blob.Tasks {
			blob.Tasks[i].StartSlot = shiftSlotByWorkRank(cal, blob.Tasks[i].StartSlot, deltaHalfDays)
			blob.Tasks[i].EndSlot = shiftSlotByWorkRank(cal, blob.Tasks[i].EndSlot, deltaHalfDays)
		}
		for i := range blob.Milestones {
			blob.Milestones[i].TargetSlot = shiftSlotByWorkRank(cal, blob.Milestones[i].TargetSlot, deltaHalfDays)
		}
		encoded, err := json.Marshal(blob)
		if err != nil {
			continue
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE phg_baselines SET snapshot_json = ?, project_start_slot = ?, project_end_slot = ?
			WHERE tenant_id = ? AND project_id = ? AND id = ?`,
			string(encoded),
			shiftSlotByWorkRank(cal, it.startSlot, deltaHalfDays),
			shiftSlotByWorkRank(cal, it.endSlot, deltaHalfDays),
			tenantID, projectID, it.id); err != nil {
			return shifted, err
		}
		shifted++
	}
	return shifted, nil
}

// shiftSlotByWorkRank moves a slot by N working half-days. Working slots map onto working slots, so
// weekends and statutory holidays keep their position in the plan instead of being dragged along.
func shiftSlotByWorkRank(cal *cpm.BitsetCalendar, slot, deltaHalfDays int) int {
	if cal == nil || deltaHalfDays == 0 {
		return slot
	}
	rank := cal.PrefixWorkRank(slot) + deltaHalfDays
	total := cal.TotalWorkingSlots()
	if total <= 0 {
		return slot
	}
	if rank < 0 {
		rank = 0
	}
	if rank >= total {
		rank = total - 1
	}
	mapped, err := cal.SlotAtWorkRank(rank)
	if err != nil {
		return slot
	}
	return mapped
}
