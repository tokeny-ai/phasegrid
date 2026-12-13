package project

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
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

func clampRunes(s string, maxRunes int) string {
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	rs := []rune(s)
	return string(rs[:maxRunes])
}

func buildCandidateProjectCode(base, suffix string) string {
	clean := strings.ToUpper(strings.TrimSpace(base))
	if clean == "" {
		clean = "PRJ"
	}
	maxBase := 16 - len(suffix)
	if maxBase < 2 {
		maxBase = 2
	}
	if len(clean) > maxBase {
		clean = strings.TrimRight(clean[:maxBase], "_-")
		if len(clean) < 1 {
			clean = "P"
		}
	}
	cand := clean + suffix
	if !projectCodeRegex.MatchString(cand) {
		cand = "PRJ" + suffix
	}
	return cand
}

func (s *DomainService) pickUniqueProjectCodeInTx(ctx context.Context, tx db.Tx, tenantID, workspaceID, preferredBase string, preferExact bool) (string, error) {
	candidates := make([]string, 0, 26)
	if preferExact && projectCodeRegex.MatchString(preferredBase) {
		candidates = append(candidates, preferredBase)
	}
	candidates = append(candidates, buildCandidateProjectCode(preferredBase, "-CP"))
	for i := 2; i <= 20; i++ {
		candidates = append(candidates, buildCandidateProjectCode(preferredBase, fmt.Sprintf("-%d", i)))
	}
	for _, cand := range candidates {
		var cnt int
		if err := tx.QueryRowContext(ctx,
			`SELECT COUNT(1) FROM phg_projects WHERE tenant_id = ? AND workspace_id = ? AND code = ?`,
			tenantID, workspaceID, cand).Scan(&cnt); err != nil {
			return "", err
		}
		if cnt == 0 {
			return cand, nil
		}
	}
	// Fallback using short unique suffix from id generator.
	randID, err := s.idGen.New(id.PrefixProject)
	if err != nil {
		return "", err
	}
	tail := strings.ToUpper(randID[len(randID)-6:])
	return buildCandidateProjectCode(preferredBase, "-"+tail), nil
}

func (s *DomainService) verifyActiveWorkspaceInTx(ctx context.Context, tx db.Tx, tenantID, workspaceID string) error {
	var status string
	err := tx.QueryRowContext(ctx,
		`SELECT status FROM phg_workspaces WHERE tenant_id = ? AND id = ?`,
		tenantID, workspaceID).Scan(&status)
	if errors.Is(err, db.ErrNoRows) || status != "active" {
		return errs.New("PHG_AUTH_NOT_FOUND", http.StatusNotFound, "WORKSPACE_NOT_FOUND", "目标工作空间不存在或已归档")
	}
	return err
}

// MoveProjectWorkspace transfers a project from its current workspace to another active workspace in the same tenant.
func (s *DomainService) MoveProjectWorkspace(ctx context.Context, rc reqctx.RequestContext, projectID, targetWorkspaceID string) (*ProjectDTO, error) {
	targetWorkspaceID = strings.TrimSpace(targetWorkspaceID)
	if targetWorkspaceID == "" {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "MISSING_TARGET_WORKSPACE", "目标工作空间不能为空")
	}
	src, err := s.requireProjectPerm(ctx, rc, projectID, "project:write")
	if err != nil {
		return nil, err
	}
	if src.WorkspaceID == targetWorkspaceID {
		return &src, nil
	}
	if _, err := s.authorizeWorkspace(ctx, rc, targetWorkspaceID, "project:write", ""); err != nil {
		return nil, err
	}

	var moved ProjectDTO
	now := s.nowMs()
	err = s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		if err := s.verifyActiveWorkspaceInTx(txCtx, tx, rc.TenantID, targetWorkspaceID); err != nil {
			return err
		}
		cur, err := s.loadProjectInTx(txCtx, tx, rc.TenantID, projectID)
		if err != nil {
			return err
		}
		if cur.WorkspaceID == targetWorkspaceID {
			moved = cur
			return nil
		}
		if err := s.quotaGuard.CheckAllowance(txCtx, tx, ext.CheckReq{
			TenantID:        rc.TenantID,
			WorkspaceID:     targetWorkspaceID,
			Item:            ext.QuotaActiveProjects,
			Delta:           1,
			CurrentOverride: -1,
		}); err != nil {
			return err
		}

		nextCode, err := s.pickUniqueProjectCodeInTx(txCtx, tx, rc.TenantID, targetWorkspaceID, cur.Code, true)
		if err != nil {
			return err
		}

		// Clear workspace-scoped folderId when moving across spaces.
		var rawSettings map[string]any
		_ = json.Unmarshal([]byte(cur.SettingsJSON), &rawSettings)
		if rawSettings == nil {
			rawSettings = make(map[string]any)
		}
		delete(rawSettings, "folderId")
		nextSettingsBytes, _ := json.Marshal(rawSettings)

		if _, err := tx.ExecContext(txCtx, `
			UPDATE phg_projects
			SET workspace_id = ?, code = ?, settings_json = ?, rev = rev + 1, updated_at_ms = ?
			WHERE tenant_id = ? AND id = ?`,
			targetWorkspaceID, nextCode, string(nextSettingsBytes), now, rc.TenantID, projectID); err != nil {
			if db.IsUniqueConflict(err) {
				return errs.New(CodeDuplicateCode, http.StatusConflict, "WORKSPACE_PROJECT_CODE_EXISTS", "目标空间已存在相同项目代号")
			}
			return err
		}
		if _, err := tx.ExecContext(txCtx, `
			UPDATE phg_share_links SET workspace_id = ?, updated_at_ms = ?
			WHERE tenant_id = ? AND project_id = ?`,
			targetWorkspaceID, now, rc.TenantID, projectID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(txCtx, `
			UPDATE phg_ai_proposals SET workspace_id = ?, updated_at_ms = ?
			WHERE tenant_id = ? AND project_id = ?`,
			targetWorkspaceID, now, rc.TenantID, projectID); err != nil {
			return err
		}

		moved, err = s.loadProjectInTx(txCtx, tx, rc.TenantID, projectID)
		if err != nil {
			return err
		}
		_, err = s.auditLogger.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			KeyID:         rc.KeyID,
			Action:        "project.move_workspace",
			RiskLevel:     "L2",
			TargetType:    "project",
			TargetID:      projectID,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
			Payload: map[string]any{
				"fromWorkspaceId": cur.WorkspaceID,
				"toWorkspaceId":   targetWorkspaceID,
				"code":            moved.Code,
			},
			CreatedAtMs: now,
		})
		if err != nil {
			return err
		}
		s.publish(txCtx, rc, moved.WorkspaceID, moved.ID, events.Event{
			Type: events.ProjectMoved, TargetType: events.TargetProject, TargetID: moved.ID, Payload: projectPayload(moved),
			Changes: map[string]events.Change{
				"workspaceId": {Before: cur.WorkspaceID, After: moved.WorkspaceID},
				"code":        {Before: cur.Code, After: moved.Code},
			},
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &moved, nil
}

// DuplicateProject creates a deep copy of a project (including milestones, WBS tasks, dependencies, and custom column values).
func (s *DomainService) DuplicateProject(ctx context.Context, rc reqctx.RequestContext, projectID, newName, targetWorkspaceID string) (*ProjectDTO, error) {
	src, err := s.requireProjectPerm(ctx, rc, projectID, "project:read")
	if err != nil {
		return nil, err
	}
	targetWorkspaceID = strings.TrimSpace(targetWorkspaceID)
	if targetWorkspaceID == "" {
		targetWorkspaceID = src.WorkspaceID
	}
	if _, err := s.authorizeWorkspace(ctx, rc, targetWorkspaceID, "project:write", ""); err != nil {
		return nil, err
	}

	dupName := strings.TrimSpace(newName)
	if dupName == "" {
		dupName = clampRunes(src.Name, 114) + " (副本)"
	}
	if n := utf8.RuneCountInString(dupName); n < 1 || n > 120 || containsControlOrBidi(dupName) {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_PROJECT_NAME", "副本项目名称长度须在 1..120 字符之间且不含非法控制字符")
	}

	now := s.nowMs()
	var created ProjectDTO
	err = s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		if err := s.verifyActiveWorkspaceInTx(txCtx, tx, rc.TenantID, targetWorkspaceID); err != nil {
			return err
		}
		cur, err := s.loadProjectInTx(txCtx, tx, rc.TenantID, projectID)
		if err != nil {
			return err
		}
		if err := s.quotaGuard.CheckAllowance(txCtx, tx, ext.CheckReq{
			TenantID:        rc.TenantID,
			WorkspaceID:     targetWorkspaceID,
			Item:            ext.QuotaActiveProjects,
			Delta:           1,
			CurrentOverride: -1,
		}); err != nil {
			return err
		}

		srcMilestones, err := s.loadMilestonesInTx(txCtx, tx, rc.TenantID, projectID)
		if err != nil {
			return err
		}
		srcTasks, err := s.loadTasksInTx(txCtx, tx, rc.TenantID, projectID)
		if err != nil {
			return err
		}
		srcDeps, err := s.loadDepsInTx(txCtx, tx, rc.TenantID, projectID)
		if err != nil {
			return err
		}
		srcCollabs, err := loadProjectCollaborators(txCtx, tx, rc.TenantID, projectID)
		if err != nil {
			return err
		}

		newPrjID, err := s.idGen.New(id.PrefixProject)
		if err != nil {
			return err
		}
		if len(srcTasks) > 0 {
			if err := s.quotaGuard.CheckAllowance(txCtx, tx, ext.CheckReq{
				TenantID:        rc.TenantID,
				WorkspaceID:     targetWorkspaceID,
				ProjectID:       newPrjID,
				Item:            ext.QuotaTasksPerProject,
				Delta:           len(srcTasks),
				CurrentOverride: 0,
			}); err != nil {
				return err
			}
		}

		cal, _, err := s.loadCompiledCalendarInTx(txCtx, tx, rc.TenantID, cur.CalendarID)
		if err != nil {
			return err
		}
		nextCode, err := s.pickUniqueProjectCodeInTx(txCtx, tx, rc.TenantID, targetWorkspaceID, cur.Code, false)
		if err != nil {
			return err
		}

		// Build ID remapping tables for milestones and tasks.
		mlsMap := make(map[string]string, len(srcMilestones))
		for _, m := range srcMilestones {
			nid, err := s.idGen.New(id.PrefixMilestone)
			if err != nil {
				return err
			}
			mlsMap[m.ID] = nid
		}
		taskMap := make(map[string]string, len(srcTasks))
		for _, t := range srcTasks {
			nid, err := s.idGen.New(id.PrefixTask)
			if err != nil {
				return err
			}
			taskMap[t.ID] = nid
		}

		// Clone settings_json, stripping folderId across workspaces and remapping custom cell task IDs.
		var settingsMap map[string]any
		_ = json.Unmarshal([]byte(cur.SettingsJSON), &settingsMap)
		if settingsMap == nil {
			settingsMap = make(map[string]any)
		}
		if targetWorkspaceID != cur.WorkspaceID {
			delete(settingsMap, "folderId")
		}
		if rawCV, ok := settingsMap["wbsCustomValues"].(map[string]any); ok && len(rawCV) > 0 {
			remappedCV := make(map[string]any, len(rawCV))
			for oldTID, vals := range rawCV {
				if newTID, exists := taskMap[oldTID]; exists {
					remappedCV[newTID] = vals
				}
			}
			settingsMap["wbsCustomValues"] = remappedCV
		}
		settingsBytes, _ := json.Marshal(settingsMap)

		// Collect valid member IDs in targetWorkspaceID so copied assignees remain valid.
		validMembers := make(map[string]bool)
		mRows, mErr := tx.QueryContext(txCtx, `
			SELECT wm.user_id
			FROM phg_workspace_members wm
			JOIN phg_users u ON u.id = wm.user_id AND u.tenant_id = wm.tenant_id
			WHERE wm.tenant_id = ? AND wm.workspace_id = ? AND u.status = 'active'`,
			rc.TenantID, targetWorkspaceID)
		if mErr == nil {
			for mRows.Next() {
				var uid string
				if mRows.Scan(&uid) == nil {
					validMembers[uid] = true
				}
			}
			_ = mRows.Close()
		}

		initStatus := ProjectActive
		if cur.Status == ProjectPlanning {
			initStatus = ProjectPlanning
		}
		if _, err := tx.ExecContext(txCtx, `
			INSERT INTO phg_projects (
				id, tenant_id, workspace_id, calendar_id, code, name, description,
				status, health_status, health_score, anchor_start_slot, calc_start_slot, calc_end_slot,
				progress_pct, task_count, critical_task_count, template_slug, settings_json,
				owner_id, rev, created_at_ms, updated_at_ms
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1, ?, ?)`,
			newPrjID, rc.TenantID, targetWorkspaceID, cur.CalendarID, nextCode, dupName, cur.Description,
			initStatus, cur.HealthStatus, cur.HealthScore, cur.AnchorStartSlot, cur.CalcStartSlot, cur.CalcEndSlot,
			cur.ProgressPct, len(srcTasks), cur.CriticalTaskCount, cur.TemplateSlug, string(settingsBytes),
			rc.ActorID, now, now); err != nil {
			return err
		}

		for _, m := range srcMilestones {
			cp := *m
			cp.ID = mlsMap[m.ID]
			cp.TenantID = rc.TenantID
			cp.ProjectID = newPrjID
			if cp.OwnerID != nil && !validMembers[*cp.OwnerID] {
				cp.OwnerID = nil
			}
			cp.CreatedAtMs = now
			cp.UpdatedAtMs = now
			if err := insertMilestoneRowInTx(txCtx, tx, &cp); err != nil {
				return err
			}
		}

		sortedTasks := slices.Clone(srcTasks)
		slices.SortFunc(sortedTasks, func(a, b *Task) int {
			if a.WBSDepth != b.WBSDepth {
				return a.WBSDepth - b.WBSDepth
			}
			return strings.Compare(a.SortKey, b.SortKey)
		})
		for _, t := range sortedTasks {
			cp := *t
			cp.ID = taskMap[t.ID]
			cp.TenantID = rc.TenantID
			cp.ProjectID = newPrjID
			if t.ParentTaskID != nil {
				if np, ok := taskMap[*t.ParentTaskID]; ok {
					cp.ParentTaskID = &np
				} else {
					cp.ParentTaskID = nil
				}
			}
			if t.MilestoneID != nil {
				if nm, ok := mlsMap[*t.MilestoneID]; ok {
					cp.MilestoneID = &nm
				} else {
					cp.MilestoneID = nil
				}
			}
			if t.AssigneeID != nil && !validMembers[*t.AssigneeID] {
				cp.AssigneeID = nil
			}
			cp.CreatedBy = rc.ActorID
			cp.CreatedAtMs = now
			cp.UpdatedAtMs = now
			// A copy is a fresh plan: actual progress dates do not carry over.
			cp.ActualStartSlot = nil
			cp.ActualEndSlot = nil
			if err := insertTaskRowInTx(txCtx, tx, &cp); err != nil {
				return err
			}
			var keep []TaskCollaborator
			for _, c := range srcCollabs[t.ID] {
				if validMembers[c.UserID] && (cp.AssigneeID == nil || *cp.AssigneeID != c.UserID) {
					keep = append(keep, c)
				}
			}
			if err := writeTaskCollaboratorsInTx(txCtx, tx, rc.TenantID, newPrjID, cp.ID, nil, keep, now); err != nil {
				return err
			}
		}

		for _, d := range srcDeps {
			predNew, ok1 := taskMap[d.PredTaskID]
			succNew, ok2 := taskMap[d.SuccTaskID]
			if !ok1 || !ok2 {
				continue
			}
			did, err := s.idGen.New(id.PrefixDep)
			if err != nil {
				return err
			}
			if err := insertDepRowInTx(txCtx, tx, rc.TenantID, newPrjID, cpm.DependencyEdge{
				ID:          did,
				PredTaskID:  predNew,
				SuccTaskID:  succNew,
				Type:        d.Type,
				LagHalfDays: d.LagHalfDays,
			}, now); err != nil {
				return err
			}
		}

		if len(srcTasks) > 0 {
			if _, err := s.recomputeAndPersistInTx(txCtx, tx, rc.TenantID, newPrjID, cal, nil); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(txCtx, `UPDATE phg_projects SET rev = 1 WHERE tenant_id = ? AND id = ?`, rc.TenantID, newPrjID); err != nil {
			return err
		}

		created, err = s.loadProjectInTx(txCtx, tx, rc.TenantID, newPrjID)
		if err != nil {
			return err
		}
		_, err = s.auditLogger.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			KeyID:         rc.KeyID,
			Action:        "project.duplicate",
			RiskLevel:     "L1",
			TargetType:    "project",
			TargetID:      newPrjID,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
			Payload: map[string]any{
				"sourceProjectId":   projectID,
				"targetWorkspaceId": targetWorkspaceID,
				"taskCount":         created.TaskCount,
			},
			CreatedAtMs: now,
		})
		if err != nil {
			return err
		}
		dupPayload := projectPayload(created)
		dupPayload.SourceProjectID = projectID
		s.publish(txCtx, rc, created.WorkspaceID, created.ID, events.Event{
			Type: events.ProjectDuplicated, TargetType: events.TargetProject, TargetID: created.ID, Payload: dupPayload,
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &created, nil
}
