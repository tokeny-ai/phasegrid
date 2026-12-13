package httpserver

import (
	"net/http"
	"strings"

	"github.com/tokeny-ai/phasegrid/internal/domain/cpm"
	"github.com/tokeny-ai/phasegrid/internal/domain/project"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
)

// Working calendar editing: the workspace calendar catalogue plus project-scoped switch / clone / day-override
// actions. Every change that alters a project's working time recomputes its schedule in the service and is
// broadcast to the project's collaboration room here.
func init() {
	RegisterModule(func(s *Server) {
		s.handle("GET /api/v1/workspaces/{workspaceId}/calendars", s.requireAuth("project:read", s.handleListWorkspaceCalendars))
		s.handle("POST /api/v1/workspaces/{workspaceId}/calendars", s.requireAuth("project:write", s.handleCreateCalendar))
		s.handle("PATCH /api/v1/workspaces/{workspaceId}/calendars/{calendarId}", s.requireAuth("project:write", s.handleUpdateCalendar))
		s.handle("DELETE /api/v1/workspaces/{workspaceId}/calendars/{calendarId}", s.requireAuth("project:write", s.handleDeleteCalendar))

		s.handle("POST /api/v1/projects/{projectId}/calendar", s.requireAuth("project:write", s.handleSetProjectCalendar))
		s.handle("POST /api/v1/projects/{projectId}/calendar/clone", s.requireAuth("project:write", s.handleCloneProjectCalendar))
		s.handle("POST /api/v1/projects/{projectId}/calendar/overrides", s.requireAuth("project:write", s.handleUpsertProjectCalendarOverride))
		s.handle("DELETE /api/v1/projects/{projectId}/calendar/overrides", s.requireAuth("project:write", s.handleRemoveProjectCalendarOverride))
	})
}

// workweekMaskFromBody converts the JSON mask before narrowing to uint8 so out-of-range values cannot wrap.
// A nil mask stays 0, which CreateCalendar reads as "inherit from the base calendar".
func workweekMaskFromBody(v *int) (uint8, error) {
	if v == nil {
		return 0, nil
	}
	if *v == 0 {
		return 0, errs.New(project.CodeInvalidInput, http.StatusUnprocessableEntity, "NO_WORKING_DAYS", "每周至少需要保留一个工作日")
	}
	if *v < 0 || *v > 127 {
		return 0, errs.New(project.CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_WORKWEEK_MASK", "星期掩码须在 1..127 之间")
	}
	return uint8(*v), nil
}

func (s *Server) broadcastCalendarChange(tenantID, projectID string, rev int64) {
	if s.deps.Collab != nil {
		s.deps.Collab.BroadcastExternalMutation(tenantID, projectID, "calendar.change", rev)
	}
}

func (s *Server) handleListWorkspaceCalendars(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	cals, err := s.deps.Project.ListWorkspaceCalendars(r.Context(), rc, r.PathValue("workspaceId"))
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"calendars": cals})
}

func (s *Server) handleCreateCalendar(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	var body struct {
		Code           string             `json:"code"`
		Name           string             `json:"name"`
		WorkweekMask   *int               `json:"workweekMask"`
		Overrides      []cpm.OverrideRule `json:"overrides"`
		BaseCalendarID string             `json:"baseCalendarId"`
		SetAsDefault   bool               `json:"setAsDefault"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	mask, err := workweekMaskFromBody(body.WorkweekMask)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	cal, err := s.deps.Project.CreateCalendar(r.Context(), rc, r.PathValue("workspaceId"), project.CreateCalendarCmd{
		Code:           body.Code,
		Name:           body.Name,
		BaseCalendarID: body.BaseCalendarID,
		WorkweekMask:   mask,
		ExtraOverrides: body.Overrides,
		SetAsDefault:   body.SetAsDefault,
	})
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusCreated, cal)
}

func (s *Server) handleUpdateCalendar(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	var body struct {
		Name         *string             `json:"name"`
		WorkweekMask *int                `json:"workweekMask"`
		Overrides    *[]cpm.OverrideRule `json:"overrides"`
		SetAsDefault *bool               `json:"setAsDefault"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	cmd := project.UpdateCalendarCmd{
		CalendarID:   r.PathValue("calendarId"),
		Name:         body.Name,
		Overrides:    body.Overrides,
		SetAsDefault: body.SetAsDefault,
	}
	if body.WorkweekMask != nil {
		mask, err := workweekMaskFromBody(body.WorkweekMask)
		if err != nil {
			errs.WriteError(w, r, err)
			return
		}
		cmd.WorkweekMask = &mask
	}
	res, err := s.deps.Project.UpdateCalendar(r.Context(), rc, r.PathValue("workspaceId"), cmd)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	for _, p := range res.AffectedProjects {
		s.broadcastCalendarChange(rc.TenantID, p.ProjectID, p.Rev)
	}
	errs.WriteSuccess(w, r, http.StatusOK, res.Calendar)
}

func (s *Server) handleDeleteCalendar(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	if err := s.deps.Project.DeleteCalendar(r.Context(), rc, r.PathValue("workspaceId"), r.PathValue("calendarId")); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"deleted": true})
}

// authorizeCalendarProject applies the same project access gate as the core project routes before delegating.
func (s *Server) authorizeCalendarProject(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) (string, bool) {
	pid := r.PathValue("projectId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "project:write"); err != nil {
		errs.WriteError(w, r, err)
		return "", false
	}
	return pid, true
}

func (s *Server) writeProjectCalendarResult(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext, res *project.ProjectCalendarResult, payload any) {
	if res.Changed {
		s.broadcastCalendarChange(rc.TenantID, res.Project.ID, res.Project.Rev)
	}
	errs.WriteSuccess(w, r, http.StatusOK, payload)
}

func (s *Server) handleSetProjectCalendar(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid, ok := s.authorizeCalendarProject(w, r, rc)
	if !ok {
		return
	}
	var body struct {
		CalendarID string `json:"calendarId"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	res, err := s.deps.Project.SetProjectCalendar(r.Context(), rc, pid, body.CalendarID)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	s.writeProjectCalendarResult(w, r, rc, res, map[string]any{"project": res.Project, "calendar": res.Calendar})
}

func (s *Server) handleCloneProjectCalendar(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid, ok := s.authorizeCalendarProject(w, r, rc)
	if !ok {
		return
	}
	res, err := s.deps.Project.CloneProjectCalendar(r.Context(), rc, pid)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	s.writeProjectCalendarResult(w, r, rc, res, res.Calendar)
}

func overrideResultPayload(res *project.ProjectCalendarResult) map[string]any {
	return map[string]any{"calendar": res.Calendar, "cloned": res.Cloned, "rev": res.Project.Rev}
}

func (s *Server) handleUpsertProjectCalendarOverride(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid, ok := s.authorizeCalendarProject(w, r, rc)
	if !ok {
		return
	}
	var body cpm.OverrideRule
	if err := decodeJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	res, err := s.deps.Project.UpsertProjectCalendarOverride(r.Context(), rc, pid, body)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	s.writeProjectCalendarResult(w, r, rc, res, overrideResultPayload(res))
}

func (s *Server) handleRemoveProjectCalendarOverride(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid, ok := s.authorizeCalendarProject(w, r, rc)
	if !ok {
		return
	}
	// The date may come as ?date= (clients that cannot send DELETE bodies) or as a JSON body {date}.
	date := strings.TrimSpace(r.URL.Query().Get("date"))
	if date == "" {
		var body struct {
			Date string `json:"date"`
		}
		if err := decodeJSON(w, r, &body); err != nil {
			errs.WriteError(w, r, err)
			return
		}
		date = body.Date
	}
	res, err := s.deps.Project.RemoveProjectCalendarOverride(r.Context(), rc, pid, date)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	s.writeProjectCalendarResult(w, r, rc, res, overrideResultPayload(res))
}
