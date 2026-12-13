package auth

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/events"
	"github.com/tokeny-ai/phasegrid/internal/platform/ext"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
)

// Project visibility modes and per-project override roles (D09 §4.14).
const (
	ProjectVisibilityWorkspace = "workspace"
	ProjectVisibilityPrivate   = "private"

	ProjectRoleManager   = "manager"
	ProjectRoleEditor    = "editor"
	ProjectRoleCommenter = "commenter"
	ProjectRoleViewer    = "viewer"
)

// ProjectMemberDTO represents an explicit project-level member role override.
type ProjectMemberDTO struct {
	UserID        string `json:"userId"`
	DisplayName   string `json:"displayName"`
	Email         string `json:"email,omitempty"`
	AvatarColor   string `json:"avatarColor"`
	WorkspaceRole string `json:"workspaceRole"`
	ProjectRole   string `json:"projectRole"`
	CreatedAtMs   int64  `json:"createdAtMs"`
}

// ProjectAccessDTO summarizes a project's visibility, caller permissions, and explicit member overrides.
type ProjectAccessDTO struct {
	ProjectID     string             `json:"projectId"`
	WorkspaceID   string             `json:"workspaceId"`
	Visibility    string             `json:"visibility"`
	CanManage     bool               `json:"canManage"`
	EffectiveRole string             `json:"effectiveRole"`
	OverrideCount int                `json:"overrideCount"`
	ManagerCount  int                `json:"managerCount"`
	Members       []ProjectMemberDTO `json:"members"`
}

func isValidProjectVisibility(v string) bool {
	return v == ProjectVisibilityWorkspace || v == ProjectVisibilityPrivate
}

func isValidProjectRole(r string) bool {
	switch r {
	case ProjectRoleManager, ProjectRoleEditor, ProjectRoleCommenter, ProjectRoleViewer:
		return true
	default:
		return false
	}
}

// resolveEffectiveProjectRole applies D09 §4.14 precedence:
//  1. Workspace owner/admin ALWAYS retain full management access regardless of visibility or overrides.
//  2. Non-admin members with an explicit phg_project_members row use that project role (may elevate or demote).
//  3. Non-admin members without a row are denied (404) on private projects and fall back to workspace role on workspace projects.
func resolveEffectiveProjectRole(wsRole, visibility, prjRole string) (string, bool) {
	if wsRole == "owner" || wsRole == "admin" {
		return wsRole, true
	}
	if prjRole != "" {
		return prjRole, true
	}
	if visibility == ProjectVisibilityPrivate {
		return "", false
	}
	return wsRole, true
}

func (s *Service) publishAccessEvent(ctx context.Context, ev events.Event) {
	if bus := s.eventsBus.Load(); bus != nil {
		bus.Publish(ctx, ev)
	}
}

// applyLiveProjectRole pushes a user's recomputed effective role in one project to that project's live WS sessions:
// losing access closes only this project's sessions, otherwise the new role (upgrade or downgrade) is applied in place.
// wsRole is empty when the user is no longer a workspace member.
func (s *Service) applyLiveProjectRole(ctx context.Context, tenantID, projectID, userID, wsRole, visibility, prjRole, reason string) {
	role, ok := resolveEffectiveProjectRole(wsRole, visibility, prjRole)
	if wsRole == "" || !ok {
		_ = s.revoker.RevokeActorInProject(ctx, tenantID, projectID, userID, reason)
		return
	}
	_ = s.revoker.UpdateUserProjectPermission(ctx, tenantID, projectID, userID, role)
}

// applyLiveWorkspaceRole re-resolves a user's effective role in every project of the workspace after their workspace
// role changed, so project overrides keep precedence over the new workspace role and upgrades reach live sessions too.
func (s *Service) applyLiveWorkspaceRole(ctx context.Context, tenantID, workspaceID, userID, wsRole string) error {
	rows, err := s.db.QueryContext(ctx, `
		SELECT p.id, COALESCE(p.visibility, 'workspace'), COALESCE(pm.role, '')
		FROM phg_projects p
		LEFT JOIN phg_project_members pm
		  ON pm.tenant_id = p.tenant_id AND pm.project_id = p.id AND pm.user_id = ?
		WHERE p.tenant_id = ? AND p.workspace_id = ?`,
		userID, tenantID, workspaceID)
	if err != nil {
		return err
	}
	type projectAccess struct{ projectID, visibility, prjRole string }
	var list []projectAccess
	for rows.Next() {
		var a projectAccess
		if err := rows.Scan(&a.projectID, &a.visibility, &a.prjRole); err != nil {
			_ = rows.Close()
			return err
		}
		list = append(list, a)
	}
	// Close before pushing to the hub: it reads project status through the same (possibly single-connection) pool.
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, a := range list {
		s.applyLiveProjectRole(ctx, tenantID, a.projectID, userID, wsRole, a.visibility, a.prjRole, "WORKSPACE_ROLE_CHANGED")
	}
	return nil
}

// GetProjectAccess returns the project's visibility, caller's effective role and management capability,
// and all active workspace members with explicit project role overrides.
func (s *Service) GetProjectAccess(ctx context.Context, rc reqctx.RequestContext, projectID string) (*ProjectAccessDTO, error) {
	projectID = strings.TrimSpace(projectID)
	wsID, effectiveRole, err := s.AuthorizeProjectAccess(ctx, rc, projectID, "project:read")
	if err != nil {
		return nil, err
	}

	var visibility string
	if err := s.db.QueryRowContext(ctx, `
		SELECT COALESCE(visibility, 'workspace')
		FROM phg_projects
		WHERE tenant_id = ? AND id = ?`,
		rc.TenantID, projectID).Scan(&visibility); err != nil {
		return nil, errs.New("PHG_PRJ_NOT_FOUND", http.StatusNotFound, "PROJECT_NOT_FOUND", "项目不存在或无访问权限")
	}

	canManage := roleAllows(effectiveRole, "project:write") && keyAllowsScope(rc, "project:write")
	includeEmail := rc.PrincipalType == reqctx.PrincipalUserJWT && canManage

	rows, err := s.db.QueryContext(ctx, `
		SELECT pm.user_id, u.display_name, u.email, u.avatar_color, wm.role, pm.role, pm.created_at_ms
		FROM phg_project_members pm
		JOIN phg_users u
		  ON u.id = pm.user_id AND u.tenant_id = pm.tenant_id AND u.status = 'active'
		JOIN phg_workspace_members wm
		  ON wm.tenant_id = pm.tenant_id AND wm.workspace_id = ? AND wm.user_id = pm.user_id
		WHERE pm.tenant_id = ? AND pm.project_id = ?
		ORDER BY pm.created_at_ms ASC, pm.user_id ASC`,
		wsID, rc.TenantID, projectID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	members := make([]ProjectMemberDTO, 0)
	managerCount := 0
	for rows.Next() {
		var m ProjectMemberDTO
		var email string
		if err := rows.Scan(&m.UserID, &m.DisplayName, &email, &m.AvatarColor, &m.WorkspaceRole, &m.ProjectRole, &m.CreatedAtMs); err != nil {
			return nil, err
		}
		if includeEmail {
			m.Email = email
		}
		if m.ProjectRole == ProjectRoleManager {
			managerCount++
		}
		members = append(members, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	return &ProjectAccessDTO{
		ProjectID:     projectID,
		WorkspaceID:   wsID,
		Visibility:    visibility,
		CanManage:     canManage,
		EffectiveRole: effectiveRole,
		OverrideCount: len(members),
		ManagerCount:  managerCount,
		Members:       members,
	}, nil
}

// SetProjectVisibility toggles a project between 'workspace' (default) and 'private'.
// Switching to 'private' ensures a non-admin caller is recorded as project 'manager' so they cannot lock themselves out,
// revokes live WS sessions in this project for non-admin workspace members who are not explicit project members, appends an audit entry,
// and publishes project.visibility_changed.
// When switching to 'workspace' with clearOverrides=true, all explicit phg_project_members overrides for the project are deleted atomically.
func (s *Service) SetProjectVisibility(ctx context.Context, rc reqctx.RequestContext, projectID, visibility string, clearOverrides ...bool) (*ProjectAccessDTO, error) {
	projectID = strings.TrimSpace(projectID)
	visibility = strings.ToLower(strings.TrimSpace(visibility))
	if !isValidProjectVisibility(visibility) {
		return nil, errs.New("PHG_AUTH_INVALID_INPUT", http.StatusUnprocessableEntity, "INVALID_PROJECT_VISIBILITY", "项目可见性仅支持 workspace 或 private")
	}
	shouldClearOverrides := len(clearOverrides) > 0 && clearOverrides[0]

	wsID, _, err := s.AuthorizeProjectAccess(ctx, rc, projectID, "project:write")
	if err != nil {
		return nil, err
	}

	now := s.nowMs()
	var revokedUserIDs []string
	type clearedOverrideUser struct {
		userID string
		wsRole string
	}
	var clearedUsers []clearedOverrideUser

	err = s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		var prevVisibility, projectName string
		if err := tx.QueryRowContext(txCtx, `
			SELECT COALESCE(visibility, 'workspace'), name
			FROM phg_projects
			WHERE tenant_id = ? AND id = ?`,
			rc.TenantID, projectID).Scan(&prevVisibility, &projectName); err != nil {
			if errors.Is(err, db.ErrNoRows) {
				return errs.New("PHG_PRJ_NOT_FOUND", http.StatusNotFound, "PROJECT_NOT_FOUND", "项目不存在或无访问权限")
			}
			return err
		}

		// Ensure non-admin callers switching a project to private retain explicit manager access.
		autoAddedManager := false
		if visibility == ProjectVisibilityPrivate && rc.PrincipalType != reqctx.PrincipalSystem {
			var callerWSRole string
			_ = tx.QueryRowContext(txCtx, `
				SELECT role FROM phg_workspace_members
				WHERE tenant_id = ? AND workspace_id = ? AND user_id = ?`,
				rc.TenantID, wsID, rc.ActorID).Scan(&callerWSRole)
			if callerWSRole != "owner" && callerWSRole != "admin" {
				var existingRole string
				rErr := tx.QueryRowContext(txCtx, `
					SELECT role FROM phg_project_members
					WHERE tenant_id = ? AND project_id = ? AND user_id = ?`,
					rc.TenantID, projectID, rc.ActorID).Scan(&existingRole)
				if errors.Is(rErr, db.ErrNoRows) {
					if _, err := tx.ExecContext(txCtx, `
						INSERT INTO phg_project_members (tenant_id, project_id, user_id, role, created_by, created_at_ms, updated_at_ms)
						VALUES (?, ?, ?, ?, ?, ?, ?)`,
						rc.TenantID, projectID, rc.ActorID, ProjectRoleManager, rc.ActorID, now, now); err != nil {
						return err
					}
					autoAddedManager = true
				} else if rErr != nil {
					return rErr
				} else if existingRole != ProjectRoleManager {
					if _, err := tx.ExecContext(txCtx, `
						UPDATE phg_project_members SET role = ?, updated_at_ms = ?
						WHERE tenant_id = ? AND project_id = ? AND user_id = ?`,
						ProjectRoleManager, now, rc.TenantID, projectID, rc.ActorID); err != nil {
						return err
					}
				}
			}
		}

		// Optionally clear all stale project-level role overrides when moving to workspace visibility.
		clearedCount := 0
		if visibility == ProjectVisibilityWorkspace && shouldClearOverrides {
			cRows, cErr := tx.QueryContext(txCtx, `
				SELECT pm.user_id, COALESCE(wm.role, '')
				FROM phg_project_members pm
				LEFT JOIN phg_workspace_members wm
				  ON wm.tenant_id = pm.tenant_id AND wm.workspace_id = ? AND wm.user_id = pm.user_id
				WHERE pm.tenant_id = ? AND pm.project_id = ?`,
				wsID, rc.TenantID, projectID)
			if cErr != nil {
				return cErr
			}
			for cRows.Next() {
				var cu clearedOverrideUser
				if err := cRows.Scan(&cu.userID, &cu.wsRole); err != nil {
					_ = cRows.Close()
					return err
				}
				clearedUsers = append(clearedUsers, cu)
			}
			if err := cRows.Err(); err != nil {
				_ = cRows.Close()
				return err
			}
			_ = cRows.Close()
			if len(clearedUsers) > 0 {
				if _, err := tx.ExecContext(txCtx, `
					DELETE FROM phg_project_members
					WHERE tenant_id = ? AND project_id = ?`,
					rc.TenantID, projectID); err != nil {
					return err
				}
				clearedCount = len(clearedUsers)
			}
		}

		if prevVisibility == visibility && !autoAddedManager && clearedCount == 0 {
			return nil
		}

		if prevVisibility != visibility || clearedCount > 0 {
			if prevVisibility != visibility {
				if _, err := tx.ExecContext(txCtx, `
					UPDATE phg_projects SET visibility = ?, updated_at_ms = ?
					WHERE tenant_id = ? AND id = ?`,
					visibility, now, rc.TenantID, projectID); err != nil {
					return err
				}

				if visibility == ProjectVisibilityPrivate {
					// Identify non-admin workspace members excluded from the now-private project so their WS sessions are revoked after commit.
					rows, qErr := tx.QueryContext(txCtx, `
						SELECT wm.user_id
						FROM phg_workspace_members wm
						WHERE wm.tenant_id = ? AND wm.workspace_id = ?
						  AND wm.role NOT IN ('owner', 'admin')
						  AND NOT EXISTS (
						      SELECT 1 FROM phg_project_members pm
						      WHERE pm.tenant_id = wm.tenant_id AND pm.project_id = ? AND pm.user_id = wm.user_id
						  )`,
						rc.TenantID, wsID, projectID)
					if qErr != nil {
						return qErr
					}
					for rows.Next() {
						var uid string
						if err := rows.Scan(&uid); err != nil {
							_ = rows.Close()
							return err
						}
						revokedUserIDs = append(revokedUserIDs, uid)
					}
					if err := rows.Err(); err != nil {
						_ = rows.Close()
						return err
					}
					_ = rows.Close()
				}
			}

			auditPayload := map[string]any{
				"workspaceId":    wsID,
				"projectId":      projectID,
				"fromVisibility": prevVisibility,
				"toVisibility":   visibility,
			}
			if autoAddedManager {
				auditPayload["autoAddedManagerId"] = rc.ActorID
			}
			if clearedCount > 0 {
				auditPayload["clearOverrides"] = true
				auditPayload["clearedOverridesCount"] = clearedCount
			}
			if _, err := s.audit.AppendInTx(txCtx, tx, ext.AuditEntry{
				TenantID:      rc.TenantID,
				ActorID:       rc.ActorID,
				PrincipalType: rc.PrincipalType,
				KeyID:         rc.KeyID,
				Action:        "project.visibility_change",
				RiskLevel:     "L2",
				TargetType:    events.TargetProject,
				TargetID:      projectID,
				RequestID:     rc.RequestID,
				ClientIP:      rc.ClientIP,
				Payload:       auditPayload,
				CreatedAtMs:   now,
			}); err != nil {
				return err
			}

			if prevVisibility != visibility {
				s.publishAccessEvent(txCtx, events.Event{
					Type:          events.ProjectVisibilityChanged,
					TenantID:      rc.TenantID,
					WorkspaceID:   wsID,
					ProjectID:     projectID,
					ActorID:       rc.ActorID,
					PrincipalType: rc.PrincipalType,
					TargetType:    events.TargetProject,
					TargetID:      projectID,
					Changes: map[string]events.Change{
						"visibility": {Before: prevVisibility, After: visibility},
					},
					Payload: events.ProjectVisibilityPayload{
						ProjectID:          projectID,
						ProjectName:        projectName,
						PreviousVisibility: prevVisibility,
						Visibility:         visibility,
					},
					AtMs: now,
				})
			}
		}

		return nil
	})
	if err != nil {
		return nil, err
	}

	for _, uid := range revokedUserIDs {
		_ = s.revoker.RevokeActorInProject(ctx, rc.TenantID, projectID, uid, "PROJECT_VISIBILITY_PRIVATE")
	}
	for _, cu := range clearedUsers {
		s.applyLiveProjectRole(ctx, rc.TenantID, projectID, cu.userID, cu.wsRole, visibility, "", "PROJECT_OVERRIDES_CLEARED")
	}

	return s.GetProjectAccess(ctx, rc, projectID)
}

func (s *Service) checkLastManagerGuardInTx(ctx context.Context, tx db.Tx, rc reqctx.RequestContext, wsID, projectID, visibility, targetUserID string) error {
	var remaining int
	if err := tx.QueryRowContext(ctx, `
		SELECT COUNT(1)
		FROM phg_project_members pm
		JOIN phg_users u
		  ON u.id = pm.user_id AND u.tenant_id = pm.tenant_id AND u.status = 'active'
		JOIN phg_workspace_members wm
		  ON wm.tenant_id = pm.tenant_id AND wm.workspace_id = ? AND wm.user_id = pm.user_id
		WHERE pm.tenant_id = ? AND pm.project_id = ? AND pm.role = ? AND pm.user_id <> ?`,
		wsID, rc.TenantID, projectID, ProjectRoleManager, targetUserID).Scan(&remaining); err != nil {
		return err
	}
	if remaining > 0 {
		return nil
	}
	var callerWSRole string
	if rc.PrincipalType != reqctx.PrincipalSystem {
		_ = tx.QueryRowContext(ctx, `
			SELECT role FROM phg_workspace_members
			WHERE tenant_id = ? AND workspace_id = ? AND user_id = ?`,
			rc.TenantID, wsID, rc.ActorID).Scan(&callerWSRole)
	}
	isSelfNonAdmin := targetUserID == rc.ActorID && callerWSRole != "owner" && callerWSRole != "admin" && rc.PrincipalType != reqctx.PrincipalSystem
	if visibility == ProjectVisibilityPrivate || isSelfNonAdmin {
		return errs.New("PHG_AUTH_CONFLICT", http.StatusConflict, "LAST_PROJECT_MANAGER_REQUIRED", "至少需要保留一位项目负责人，请先指定其他负责人后再操作")
	}
	return nil
}

// UpsertProjectMember adds or updates a project member role override after verifying targetUserID is an active workspace member.
// Returns the updated ProjectAccessDTO and whether a new override row was created.
func (s *Service) UpsertProjectMember(ctx context.Context, rc reqctx.RequestContext, projectID, targetUserID, role string) (*ProjectAccessDTO, bool, error) {
	return s.setProjectMemberRole(ctx, rc, projectID, targetUserID, role, false)
}

// UpdateProjectMemberRole updates an existing project member role override (returns 404 if the user is not in phg_project_members).
func (s *Service) UpdateProjectMemberRole(ctx context.Context, rc reqctx.RequestContext, projectID, targetUserID, role string) (*ProjectAccessDTO, error) {
	dto, _, err := s.setProjectMemberRole(ctx, rc, projectID, targetUserID, role, true)
	return dto, err
}

func (s *Service) setProjectMemberRole(ctx context.Context, rc reqctx.RequestContext, projectID, targetUserID, role string, requireExisting bool) (*ProjectAccessDTO, bool, error) {
	projectID = strings.TrimSpace(projectID)
	targetUserID = strings.TrimSpace(targetUserID)
	role = strings.ToLower(strings.TrimSpace(role))

	if targetUserID == "" {
		return nil, false, errs.New("PHG_AUTH_INVALID_INPUT", http.StatusUnprocessableEntity, "MISSING_USER_ID", "必须指定目标成员 ID")
	}
	if !isValidProjectRole(role) {
		return nil, false, errs.New("PHG_AUTH_INVALID_INPUT", http.StatusUnprocessableEntity, "INVALID_PROJECT_ROLE", "项目角色仅支持 manager|editor|commenter|viewer")
	}

	wsID, _, err := s.AuthorizeProjectAccess(ctx, rc, projectID, "project:write")
	if err != nil {
		return nil, false, err
	}

	now := s.nowMs()
	var created, changed bool
	var targetWSRole, visibility string

	err = s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		var projectName string
		if err := tx.QueryRowContext(txCtx, `
			SELECT name, COALESCE(visibility, 'workspace') FROM phg_projects WHERE tenant_id = ? AND id = ?`,
			rc.TenantID, projectID).Scan(&projectName, &visibility); err != nil {
			if errors.Is(err, db.ErrNoRows) {
				return errs.New("PHG_PRJ_NOT_FOUND", http.StatusNotFound, "PROJECT_NOT_FOUND", "项目不存在或无访问权限")
			}
			return err
		}

		// Target user must be an active member of the project's workspace (and tenant).
		if err := tx.QueryRowContext(txCtx, `
			SELECT wm.role
			FROM phg_workspace_members wm
			JOIN phg_users u ON u.id = wm.user_id AND u.tenant_id = wm.tenant_id
			WHERE wm.tenant_id = ? AND wm.workspace_id = ? AND wm.user_id = ? AND u.status = 'active'`,
			rc.TenantID, wsID, targetUserID).Scan(&targetWSRole); err != nil {
			if errors.Is(err, db.ErrNoRows) {
				return errs.New("PHG_AUTH_NOT_FOUND", http.StatusNotFound, "TARGET_NOT_WORKSPACE_MEMBER", "目标用户不是当前工作空间的活跃成员")
			}
			return err
		}

		var prevRole string
		existed := true
		if err := tx.QueryRowContext(txCtx, `
			SELECT role FROM phg_project_members
			WHERE tenant_id = ? AND project_id = ? AND user_id = ?`,
			rc.TenantID, projectID, targetUserID).Scan(&prevRole); err != nil {
			if errors.Is(err, db.ErrNoRows) {
				existed = false
			} else {
				return err
			}
		}

		if requireExisting && !existed {
			return errs.New("PHG_AUTH_NOT_FOUND", http.StatusNotFound, "PROJECT_MEMBER_NOT_FOUND", "该成员不在项目成员列表中")
		}

		if existed {
			if prevRole == role {
				return nil
			}
			if prevRole == ProjectRoleManager && role != ProjectRoleManager {
				if err := s.checkLastManagerGuardInTx(txCtx, tx, rc, wsID, projectID, visibility, targetUserID); err != nil {
					return err
				}
			}
			if _, err := tx.ExecContext(txCtx, `
				UPDATE phg_project_members SET role = ?, updated_at_ms = ?
				WHERE tenant_id = ? AND project_id = ? AND user_id = ?`,
				role, now, rc.TenantID, projectID, targetUserID); err != nil {
				return err
			}
		} else {
			if _, err := tx.ExecContext(txCtx, `
				INSERT INTO phg_project_members (tenant_id, project_id, user_id, role, created_by, created_at_ms, updated_at_ms)
				VALUES (?, ?, ?, ?, ?, ?, ?)`,
				rc.TenantID, projectID, targetUserID, role, rc.ActorID, now, now); err != nil {
				return err
			}
			created = true
		}
		changed = true

		if _, err := s.audit.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			KeyID:         rc.KeyID,
			Action:        "project.member_upsert",
			RiskLevel:     "L2",
			TargetType:    events.TargetProjectMember,
			TargetID:      targetUserID,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
			Payload: map[string]any{
				"workspaceId": wsID,
				"projectId":   projectID,
				"userId":      targetUserID,
				"fromRole":    prevRole,
				"toRole":      role,
				"created":     created,
			},
			CreatedAtMs: now,
		}); err != nil {
			return err
		}

		s.publishAccessEvent(txCtx, events.Event{
			Type:          events.ProjectMemberAdded,
			TenantID:      rc.TenantID,
			WorkspaceID:   wsID,
			ProjectID:     projectID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			TargetType:    events.TargetProjectMember,
			TargetID:      targetUserID,
			Changes: map[string]events.Change{
				"role": {Before: prevRole, After: role},
			},
			Payload: events.ProjectMemberPayload{
				ProjectID:    projectID,
				ProjectName:  projectName,
				UserID:       targetUserID,
				Role:         role,
				PreviousRole: prevRole,
			},
			AtMs: now,
		})
		return nil
	})
	if err != nil {
		return nil, false, err
	}

	if changed {
		s.applyLiveProjectRole(ctx, rc.TenantID, projectID, targetUserID, targetWSRole, visibility, role, "PROJECT_ROLE_CHANGED")
	}

	dto, err := s.GetProjectAccess(ctx, rc, projectID)
	return dto, created, err
}

// RemoveProjectMember deletes a user's project role override (restoring workspace fallback on workspace-visible projects,
// or revoking access entirely on private projects).
func (s *Service) RemoveProjectMember(ctx context.Context, rc reqctx.RequestContext, projectID, targetUserID string) (*ProjectAccessDTO, error) {
	projectID = strings.TrimSpace(projectID)
	targetUserID = strings.TrimSpace(targetUserID)
	if targetUserID == "" {
		return nil, errs.New("PHG_AUTH_INVALID_INPUT", http.StatusUnprocessableEntity, "MISSING_USER_ID", "必须指定目标成员 ID")
	}

	wsID, _, err := s.AuthorizeProjectAccess(ctx, rc, projectID, "project:write")
	if err != nil {
		return nil, err
	}

	now := s.nowMs()
	var visibility, targetWSRole, callerWSRole, prevRole string

	err = s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		var projectName string
		if err := tx.QueryRowContext(txCtx, `
			SELECT name, COALESCE(visibility, 'workspace')
			FROM phg_projects
			WHERE tenant_id = ? AND id = ?`,
			rc.TenantID, projectID).Scan(&projectName, &visibility); err != nil {
			if errors.Is(err, db.ErrNoRows) {
				return errs.New("PHG_PRJ_NOT_FOUND", http.StatusNotFound, "PROJECT_NOT_FOUND", "项目不存在或无访问权限")
			}
			return err
		}

		if err := tx.QueryRowContext(txCtx, `
			SELECT role FROM phg_project_members
			WHERE tenant_id = ? AND project_id = ? AND user_id = ?`,
			rc.TenantID, projectID, targetUserID).Scan(&prevRole); err != nil {
			if errors.Is(err, db.ErrNoRows) {
				return errs.New("PHG_AUTH_NOT_FOUND", http.StatusNotFound, "PROJECT_MEMBER_NOT_FOUND", "该成员不在项目成员列表中")
			}
			return err
		}

		if prevRole == ProjectRoleManager {
			if err := s.checkLastManagerGuardInTx(txCtx, tx, rc, wsID, projectID, visibility, targetUserID); err != nil {
				return err
			}
		}

		_ = tx.QueryRowContext(txCtx, `
			SELECT role FROM phg_workspace_members
			WHERE tenant_id = ? AND workspace_id = ? AND user_id = ?`,
			rc.TenantID, wsID, targetUserID).Scan(&targetWSRole)
		_ = tx.QueryRowContext(txCtx, `
			SELECT role FROM phg_workspace_members
			WHERE tenant_id = ? AND workspace_id = ? AND user_id = ?`,
			rc.TenantID, wsID, rc.ActorID).Scan(&callerWSRole)

		res, err := tx.ExecContext(txCtx, `
			DELETE FROM phg_project_members
			WHERE tenant_id = ? AND project_id = ? AND user_id = ?`,
			rc.TenantID, projectID, targetUserID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return errs.New("PHG_AUTH_NOT_FOUND", http.StatusNotFound, "PROJECT_MEMBER_NOT_FOUND", "该成员不在项目成员列表中")
		}

		if _, err := s.audit.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			KeyID:         rc.KeyID,
			Action:        "project.member_remove",
			RiskLevel:     "L2",
			TargetType:    events.TargetProjectMember,
			TargetID:      targetUserID,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
			Payload: map[string]any{
				"workspaceId": wsID,
				"projectId":   projectID,
				"userId":      targetUserID,
				"removedRole": prevRole,
				"visibility":  visibility,
			},
			CreatedAtMs: now,
		}); err != nil {
			return err
		}

		s.publishAccessEvent(txCtx, events.Event{
			Type:          events.ProjectMemberRemoved,
			TenantID:      rc.TenantID,
			WorkspaceID:   wsID,
			ProjectID:     projectID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			TargetType:    events.TargetProjectMember,
			TargetID:      targetUserID,
			Changes: map[string]events.Change{
				"role": {Before: prevRole, After: ""},
			},
			Payload: events.ProjectMemberPayload{
				ProjectID:    projectID,
				ProjectName:  projectName,
				UserID:       targetUserID,
				Role:         prevRole,
				PreviousRole: prevRole,
			},
			AtMs: now,
		})
		return nil
	})
	if err != nil {
		return nil, err
	}

	// Real-time WS update scoped to this project: revoke if access is gone, otherwise apply the workspace fallback role
	// (which may be higher or lower than the removed override).
	s.applyLiveProjectRole(ctx, rc.TenantID, projectID, targetUserID, targetWSRole, visibility, "", "PROJECT_MEMBER_REMOVED")

	// If a non-admin project manager removed themselves from a private project, they no longer have read access.
	if targetUserID == rc.ActorID && visibility == ProjectVisibilityPrivate && callerWSRole != "owner" && callerWSRole != "admin" && rc.PrincipalType != reqctx.PrincipalSystem {
		return &ProjectAccessDTO{
			ProjectID:     projectID,
			WorkspaceID:   wsID,
			Visibility:    visibility,
			CanManage:     false,
			EffectiveRole: "",
			Members:       []ProjectMemberDTO{},
		}, nil
	}

	return s.GetProjectAccess(ctx, rc, projectID)
}
