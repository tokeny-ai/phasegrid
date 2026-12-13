package httpserver

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
	"github.com/tokeny-ai/phasegrid/internal/service/auth"
)

func (s *Server) handleListWorkspaces(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	list, err := s.deps.Auth.ListWorkspaces(r.Context(), rc)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"workspaces": list})
}

func (s *Server) handleCreateWorkspace(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	if ok, retrySec := s.deps.Governance.Limiter.AllowTokenBucket("ws_create:"+rc.TenantID+":"+rc.ActorID, 10.0, 5.0, 1.0); !ok {
		s.deps.Governance.Metrics.IncRateLimited("workspace_create")
		w.Header().Set("Retry-After", strconv.Itoa(retrySec))
		errs.WriteError(w, r, errs.NewRetryable("PHG_GOV_RATE_LIMITED", http.StatusTooManyRequests, "CREATE_WS_RATE_LIMITED", "创建团队空间过于频繁，请稍后重试"))
		return
	}
	var body auth.CreateWorkspaceInput
	if err := decodeJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	ws, err := s.deps.Auth.CreateWorkspace(r.Context(), rc, body)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	_, _ = s.deps.Project.EnsureTenantCalendars(r.Context(), rc.TenantID)
	errs.WriteSuccess(w, r, http.StatusCreated, map[string]any{"workspace": ws})
}

func (s *Server) handleUpdateWorkspace(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	var body auth.UpdateWorkspaceInput
	if err := decodeJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	ws, err := s.deps.Auth.UpdateWorkspace(r.Context(), rc, r.PathValue("workspaceId"), body)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"workspace": ws})
}

func (s *Server) handleDeleteWorkspace(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	if err := s.deps.Auth.DeleteWorkspace(r.Context(), rc, r.PathValue("workspaceId")); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"deleted": true})
}

func (s *Server) handleLeaveWorkspace(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	if err := s.deps.Auth.LeaveWorkspace(r.Context(), rc, r.PathValue("workspaceId")); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"left": true})
}

func (s *Server) handleSearchUsers(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	if ok, retrySec := s.deps.Governance.Limiter.AllowTokenBucket("user_search:"+rc.TenantID+":"+rc.ActorID, 30.0, 15.0, 1.0); !ok {
		s.deps.Governance.Metrics.IncRateLimited("user_search")
		w.Header().Set("Retry-After", strconv.Itoa(retrySec))
		errs.WriteError(w, r, errs.NewRetryable("PHG_GOV_RATE_LIMITED", http.StatusTooManyRequests, "SEARCH_RATE_LIMITED", "检索请求过于频繁，请稍后重试"))
		return
	}
	q := r.URL.Query().Get("q")
	wsID := r.URL.Query().Get("workspaceId")
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	users, err := s.deps.Auth.SearchUsers(r.Context(), rc, q, wsID, limit)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"users": users})
}

func (s *Server) handleAddWorkspaceMember(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	if ok, retrySec := s.deps.Governance.Limiter.AllowTokenBucket("ws_add_member:"+rc.TenantID+":"+rc.ActorID, 15.0, 5.0, 1.0); !ok {
		s.deps.Governance.Metrics.IncRateLimited("workspace_add_member")
		w.Header().Set("Retry-After", strconv.Itoa(retrySec))
		errs.WriteError(w, r, errs.NewRetryable("PHG_GOV_RATE_LIMITED", http.StatusTooManyRequests, "ADD_MEMBER_RATE_LIMITED", "添加成员过于频繁，请稍后重试"))
		return
	}
	var body struct {
		UserID string `json:"userId"`
		Role   string `json:"role"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	member, err := s.deps.Auth.AddWorkspaceMember(r.Context(), rc, r.PathValue("workspaceId"), body.UserID, body.Role)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusCreated, member)
}

func (s *Server) handlePatchWorkspaceMemberByID(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	var body struct {
		Role string `json:"role"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	if err := s.deps.Auth.UpdateWorkspaceMemberRole(r.Context(), rc, r.PathValue("workspaceId"), r.PathValue("userId"), body.Role); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"updated": true})
}

func (s *Server) handleRemoveWorkspaceMemberByID(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	if err := s.deps.Auth.UpdateWorkspaceMemberRole(r.Context(), rc, r.PathValue("workspaceId"), r.PathValue("userId"), "removed"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"removed": true})
}

func (s *Server) handleListInviteLinks(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	links, err := s.deps.Auth.ListInviteLinks(r.Context(), rc, r.PathValue("workspaceId"))
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"links": links})
}

func (s *Server) handleCreateInviteLink(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	if ok, retrySec := s.deps.Governance.Limiter.AllowTokenBucket("ws_invite_link:"+rc.TenantID+":"+rc.ActorID, 15.0, 5.0, 1.0); !ok {
		s.deps.Governance.Metrics.IncRateLimited("workspace_invite_link")
		w.Header().Set("Retry-After", strconv.Itoa(retrySec))
		errs.WriteError(w, r, errs.NewRetryable("PHG_GOV_RATE_LIMITED", http.StatusTooManyRequests, "INVITE_LINK_RATE_LIMITED", "生成邀请链接过于频繁，请稍后重试"))
		return
	}
	var body auth.CreateInviteLinkInput
	if err := decodeJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	issued, err := s.deps.Auth.CreateInviteLink(r.Context(), rc, r.PathValue("workspaceId"), body)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusCreated, map[string]any{"link": issued})
}

func (s *Server) handleRevokeInviteLink(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	if err := s.deps.Auth.RevokeInviteLink(r.Context(), rc, r.PathValue("workspaceId"), r.PathValue("linkId")); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"revoked": true})
}

func (s *Server) handlePreviewInviteLinkPublic(w http.ResponseWriter, r *http.Request) {
	var rc reqctx.RequestContext
	if authed, err := s.deps.Auth.AuthenticateHTTP(r, false); err == nil {
		rc = authed
	}
	preview, err := s.deps.Auth.PreviewInviteLink(r.Context(), rc, r.PathValue("token"))
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, preview)
}

func (s *Server) handleJoinInviteLink(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	if ok, retrySec := s.deps.Governance.Limiter.AllowTokenBucket("ws_join_link:"+rc.ActorID, 10.0, 5.0, 1.0); !ok {
		s.deps.Governance.Metrics.IncRateLimited("workspace_join_link")
		w.Header().Set("Retry-After", strconv.Itoa(retrySec))
		errs.WriteError(w, r, errs.NewRetryable("PHG_GOV_RATE_LIMITED", http.StatusTooManyRequests, "JOIN_LINK_RATE_LIMITED", "加入团队操作过于频繁，请稍后重试"))
		return
	}
	res, err := s.deps.Auth.JoinViaInviteLink(r.Context(), rc, r.PathValue("token"))
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	if res.Session != nil && res.Session.AccessToken != "" {
		s.setSessionCookies(w, r, res.Session.AccessToken)
	}
	errs.WriteSuccess(w, r, http.StatusOK, res)
}

func (s *Server) handleListLinkedWorkspaces(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	list, err := s.deps.Auth.ListLinkedWorkspaces(r.Context(), rc)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"workspaces": list})
}

func (s *Server) handleSwitchTenant(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	var body struct {
		TenantID string `json:"tenantId"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	sess, err := s.deps.Auth.SwitchTenant(r.Context(), rc, body.TenantID)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	if sess.AccessToken != "" {
		s.setSessionCookies(w, r, sess.AccessToken)
	}
	errs.WriteSuccess(w, r, http.StatusOK, sess)
}

func (s *Server) handleListWorkspaceFolders(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	folders, err := s.deps.Auth.ListWorkspaceFolders(r.Context(), rc, r.PathValue("workspaceId"))
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"folders": folders})
}

func (s *Server) handleCreateWorkspaceFolder(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	var body struct {
		Name string `json:"name"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	folder, err := s.deps.Auth.CreateWorkspaceFolder(r.Context(), rc, r.PathValue("workspaceId"), body.Name)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusCreated, map[string]any{"folder": folder})
}

func (s *Server) handleUpdateWorkspaceFolder(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	var body auth.UpdateFolderInput
	if err := decodeJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	folder, err := s.deps.Auth.UpdateWorkspaceFolder(r.Context(), rc, r.PathValue("workspaceId"), r.PathValue("folderId"), body)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"folder": folder})
}

func (s *Server) handleDeleteWorkspaceFolder(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	if err := s.deps.Auth.DeleteWorkspaceFolder(r.Context(), rc, r.PathValue("workspaceId"), r.PathValue("folderId")); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"deleted": true})
}

func (s *Server) handleMoveProjectWorkspace(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "project:write"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	var body struct {
		WorkspaceID string `json:"workspaceId"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	dto, err := s.deps.Project.MoveProjectWorkspace(r.Context(), rc, pid, strings.TrimSpace(body.WorkspaceID))
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	if s.deps.Collab != nil {
		s.deps.Collab.EvictProjectRoom(rc.TenantID, pid)
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"project": dto})
}

func (s *Server) handleDuplicateProject(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "project:read"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	var body struct {
		Name        string `json:"name"`
		WorkspaceID string `json:"workspaceId"`
	}
	_ = decodeJSON(w, r, &body)
	dto, err := s.deps.Project.DuplicateProject(r.Context(), rc, pid, body.Name, strings.TrimSpace(body.WorkspaceID))
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusCreated, map[string]any{"project": dto})
}
