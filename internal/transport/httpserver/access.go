package httpserver

import (
	"net/http"

	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
)

func init() {
	RegisterModule(func(s *Server) {
		if s.deps.Auth != nil && s.deps.Events != nil {
			s.deps.Auth.SetEventsBus(s.deps.Events)
		}
		s.handle("GET /api/v1/projects/{projectId}/access", s.requireAuth("project:read", s.handleGetProjectAccess))
		s.handle("PUT /api/v1/projects/{projectId}/access/visibility", s.requireAuth("project:write", s.handleSetProjectVisibility))
		s.handle("POST /api/v1/projects/{projectId}/access/members", s.requireAuth("project:write", s.handleUpsertProjectMember))
		s.handle("PATCH /api/v1/projects/{projectId}/access/members/{userId}", s.requireAuth("project:write", s.handleUpdateProjectMemberRole))
		s.handle("DELETE /api/v1/projects/{projectId}/access/members/{userId}", s.requireAuth("project:write", s.handleRemoveProjectMember))
	})
}

func (s *Server) handleGetProjectAccess(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	dto, err := s.deps.Auth.GetProjectAccess(r.Context(), rc, r.PathValue("projectId"))
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, dto)
}

func (s *Server) handleSetProjectVisibility(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	var body struct {
		Visibility     string `json:"visibility"`
		ClearOverrides bool   `json:"clearOverrides"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	dto, err := s.deps.Auth.SetProjectVisibility(r.Context(), rc, r.PathValue("projectId"), body.Visibility, body.ClearOverrides)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, dto)
}

func (s *Server) handleUpsertProjectMember(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	var body struct {
		UserID string `json:"userId"`
		Role   string `json:"role"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	dto, created, err := s.deps.Auth.UpsertProjectMember(r.Context(), rc, r.PathValue("projectId"), body.UserID, body.Role)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	errs.WriteSuccess(w, r, status, dto)
}

func (s *Server) handleUpdateProjectMemberRole(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	var body struct {
		Role string `json:"role"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	dto, err := s.deps.Auth.UpdateProjectMemberRole(r.Context(), rc, r.PathValue("projectId"), r.PathValue("userId"), body.Role)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, dto)
}

func (s *Server) handleRemoveProjectMember(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	dto, err := s.deps.Auth.RemoveProjectMember(r.Context(), rc, r.PathValue("projectId"), r.PathValue("userId"))
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, dto)
}
