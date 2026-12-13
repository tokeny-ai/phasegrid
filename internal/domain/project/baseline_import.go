package project

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/tokeny-ai/phasegrid/internal/domain/cpm"
	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/events"
	"github.com/tokeny-ai/phasegrid/internal/platform/ext"
	"github.com/tokeny-ai/phasegrid/internal/platform/id"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
)

// ImportedBaselineTask is one task's planned window taken from an external schedule (e.g. an MS Project
// baseline). EndSlot is exclusive, like Task.EndSlot; EndSlot == StartSlot marks a zero-duration task.
type ImportedBaselineTask struct {
	TaskID      string
	StartSlot   int
	EndSlot     int
	DurHalfDays int
}

// CaptureImportedBaselineCmd stores a baseline built from imported windows instead of the current schedule.
type CaptureImportedBaselineCmd struct {
	ProjectID string
	Name      string
	Note      string
	Tasks     []ImportedBaselineTask
}

// CaptureImportedBaseline stores a baseline whose task windows come from imported data. It becomes the active
// baseline only when the project has none: replacing an active baseline is a governed re-baseline, which an
// import must not trigger implicitly. It joins the caller's transaction when ctx carries one.
func (s *DomainService) CaptureImportedBaseline(ctx context.Context, rc reqctx.RequestContext, cmd CaptureImportedBaselineCmd) (*BaselineDTO, error) {
	if _, err := s.requireProjectPerm(ctx, rc, cmd.ProjectID, "baseline:write"); err != nil {
		return nil, err
	}
	name := strings.TrimSpace(cmd.Name)
	if utf8.RuneCountInString(name) < 1 || utf8.RuneCountInString(name) > 80 {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_BASELINE_NAME", "基线名称长度须在 1..80 字符之间")
	}
	if len(cmd.Tasks) == 0 {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "EMPTY_IMPORTED_BASELINE", "导入的基线不包含任何任务")
	}
	windows := make(map[string]ImportedBaselineTask, len(cmd.Tasks))
	for _, it := range cmd.Tasks {
		if it.StartSlot < 0 || it.EndSlot < it.StartSlot || it.EndSlot > cpm.MaxSlots || it.DurHalfDays < 0 {
			return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_FIELD_RANGE", "导入的基线时间窗口越界")
		}
		windows[it.TaskID] = it
	}
	note := strings.TrimSpace(cmd.Note)

	var out *BaselineDTO
	err := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		prj, err := s.loadProjectInTx(txCtx, tx, rc.TenantID, cmd.ProjectID)
		if err != nil {
			return err
		}
		if err := requireProjectWritable(prj, "新增基线"); err != nil {
			return err
		}
		if err := s.quotaGuard.CheckAllowance(txCtx, tx, ext.CheckReq{
			TenantID:        rc.TenantID,
			WorkspaceID:     prj.WorkspaceID,
			ProjectID:       prj.ID,
			Item:            ext.QuotaBaselinesPerProj,
			Delta:           1,
			CurrentOverride: -1,
		}); err != nil {
			return err
		}
		tasks, err := s.loadTasksInTx(txCtx, tx, rc.TenantID, prj.ID)
		if err != nil {
			return err
		}
		milestones, err := s.loadMilestonesInTx(txCtx, tx, rc.TenantID, prj.ID)
		if err != nil {
			return err
		}

		blob := BaselineSnapshotBlob{
			Tasks:      make([]baselineTaskTuple, 0, len(windows)),
			Milestones: make([]baselineMilestoneTuple, len(milestones)),
		}
		startSlot, endSlot := cpm.MaxSlots, 0
		for _, t := range SortTasksPreOrderWBS(tasks) {
			w, ok := windows[t.ID]
			if !ok {
				continue
			}
			mStr := ""
			if t.MilestoneID != nil {
				mStr = *t.MilestoneID
			}
			blob.Tasks = append(blob.Tasks, baselineTaskTuple{
				ID:          t.ID,
				StartSlot:   w.StartSlot,
				EndSlot:     w.EndSlot,
				DurHalfDays: w.DurHalfDays,
				IsCrit:      t.IsCritical,
				MilestoneID: mStr,
				Title:       t.Title,
				StatusCode:  StatusToCode(t.Status),
				IsSummary:   t.IsSummary,
			})
			startSlot = min(startSlot, w.StartSlot)
			endSlot = max(endSlot, w.EndSlot)
		}
		if len(blob.Tasks) != len(windows) {
			return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "IMPORTED_BASELINE_TASK_MISSING", "导入的基线引用了项目中不存在的任务")
		}
		for i, m := range milestones {
			blob.Milestones[i] = baselineMilestoneTuple{ID: m.ID, TargetSlot: m.TargetSlot, Name: m.Name}
		}
		snapBytes, err := json.Marshal(blob)
		if err != nil {
			return err
		}

		bslID, err := s.idGen.New(id.PrefixBaseline)
		if err != nil {
			return err
		}
		now := s.nowMs()
		if _, err := tx.ExecContext(txCtx, `
			INSERT INTO phg_baselines (
				id, tenant_id, project_id, name, note, captured_rev,
				project_start_slot, project_end_slot, task_count, milestone_count,
				snapshot_json, captured_by, created_at_ms, updated_at_ms
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			bslID, rc.TenantID, prj.ID, name, note, prj.Rev,
			startSlot, endSlot, len(blob.Tasks), len(milestones),
			string(snapBytes), rc.ActorID, now, now,
		); err != nil {
			return err
		}
		setActive := prj.ActiveBaselineID == nil || *prj.ActiveBaselineID == ""
		if setActive {
			if _, err := tx.ExecContext(txCtx, `UPDATE phg_projects SET active_baseline_id = ?, updated_at_ms = ? WHERE tenant_id = ? AND id = ?`,
				bslID, now, rc.TenantID, prj.ID); err != nil {
				return err
			}
		}
		if err := s.bumpProjectRevInTx(txCtx, tx, rc.TenantID, prj.ID, prj.Rev, now); err != nil {
			return err
		}
		if _, err := s.auditLogger.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			KeyID:         rc.KeyID,
			Action:        "baseline.capture",
			RiskLevel:     "L1",
			TargetType:    "baseline",
			TargetID:      bslID,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
			Payload: map[string]any{
				"projectId":   prj.ID,
				"baselineId":  bslID,
				"capturedRev": prj.Rev,
				"source":      "import",
			},
			CreatedAtMs: now,
		}); err != nil {
			return err
		}
		out = &BaselineDTO{
			ID:               bslID,
			ProjectID:        prj.ID,
			Name:             name,
			Note:             note,
			CapturedRev:      prj.Rev,
			ProjectStartSlot: startSlot,
			ProjectEndSlot:   endSlot,
			TaskCount:        len(blob.Tasks),
			MilestoneCount:   len(milestones),
			CapturedBy:       rc.ActorID,
			CreatedAtMs:      now,
			UpdatedAtMs:      now,
		}
		s.publish(txCtx, rc, prj.WorkspaceID, prj.ID, events.Event{
			Type: events.BaselineCaptured, TargetType: events.TargetBaseline, TargetID: bslID,
			Payload: events.BaselinePayload{BaselineID: bslID, Name: name, CapturedRev: prj.Rev, SetAsActive: setActive},
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
