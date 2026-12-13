package httpserver

import (
	"fmt"
	"net/http"
	"strconv"

	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/ext"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
	"github.com/tokeny-ai/phasegrid/internal/service/timesheet"
)

func init() {
	RegisterModule(func(s *Server) {
		s.handle("GET /api/v1/workspaces/{workspaceId}/timesheets/week", s.requireAuth("project:read", s.handleTimesheetWeek))
		s.handle("GET /api/v1/workspaces/{workspaceId}/timesheets/tasks", s.requireAuth("project:read", s.handleTimesheetSearchTasks))
		s.handle("POST /api/v1/workspaces/{workspaceId}/timesheets/entries", s.requireAuth("timesheet:write", s.handleTimesheetCreateEntry))
		s.handle("PATCH /api/v1/workspaces/{workspaceId}/timesheets/entries/{entryId}", s.requireAuth("timesheet:write", s.handleTimesheetUpdateEntry))
		s.handle("DELETE /api/v1/workspaces/{workspaceId}/timesheets/entries/{entryId}", s.requireAuth("timesheet:write", s.handleTimesheetDeleteEntry))
		s.handle("GET /api/v1/workspaces/{workspaceId}/timesheets/periods", s.requireAuth("project:read", s.handleTimesheetListPeriods))
		s.handle("POST /api/v1/workspaces/{workspaceId}/timesheets/periods/submit", s.requireAuth("timesheet:write", s.handleTimesheetSubmitPeriod))
		s.handle("POST /api/v1/workspaces/{workspaceId}/timesheets/periods/{periodId}/withdraw", s.requireAuth("timesheet:write", s.handleTimesheetWithdrawPeriod))
		s.handle("POST /api/v1/workspaces/{workspaceId}/timesheets/periods/{periodId}/review", s.requireAuth("task:write", s.handleTimesheetReviewPeriod))
		s.handle("POST /api/v1/workspaces/{workspaceId}/timesheets/periods/{periodId}/reopen", s.requireAuth("task:write", s.handleTimesheetReopenPeriod))
		s.handle("GET /api/v1/workspaces/{workspaceId}/timesheets/summary", s.requireAuth("project:read", s.handleTimesheetSummary))
		s.handle("GET /api/v1/workspaces/{workspaceId}/timesheets/export", s.requireAuth("export:read", s.handleTimesheetExport))
		s.handle("GET /api/v1/projects/{projectId}/tasks/{taskId}/timesheet", s.requireAuth("task:read", s.handleTaskTimesheet))
	})
}

func (s *Server) timesheetSvc() (*timesheet.Service, error) {
	if s.deps.DB == nil {
		return nil, errs.New("PHG_SERVICE_UNAVAILABLE", http.StatusServiceUnavailable, "TIMESHEET_DB_UNAVAILABLE", "工时服务未初始化数据库连接")
	}
	return s.newTimesheetSvc(s.newApprovalSvc()), nil
}

// handleTimesheetSearchTasks finds tasks to add to the week grid beyond the defaults the week view returns.
func (s *Server) handleTimesheetSearchTasks(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	svc, err := s.timesheetSvc()
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	q := r.URL.Query()
	limit := 0
	if raw := q.Get("limit"); raw != "" {
		if limit, err = strconv.Atoi(raw); err != nil {
			errs.WriteError(w, r, errs.New(timesheet.CodeInvalidInput, http.StatusBadRequest, "INVALID_LIMIT", "limit 参数须为整数"))
			return
		}
	}
	tasks, err := svc.SearchAssignableTasks(r.Context(), rc, r.PathValue("workspaceId"), q.Get("q"), limit)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"tasks": tasks})
}

// newTimesheetSvc builds the timesheet service with the approval workflow as its submission gate.
func (s *Server) newTimesheetSvc(gate ext.ApprovalGate) *timesheet.Service {
	var audit ext.AuditLogger
	if s.deps.Governance != nil && s.deps.Governance.Audit != nil {
		audit = s.deps.Governance.Audit
	}
	return timesheet.NewService(timesheet.Config{
		DB:           s.deps.DB,
		Events:       s.deps.Events,
		Audit:        audit,
		ApprovalGate: gate,
	})
}

func (s *Server) handleTimesheetWeek(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	svc, err := s.timesheetSvc()
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	q := r.URL.Query()
	dto, err := svc.GetWeek(r.Context(), rc, r.PathValue("workspaceId"), q.Get("weekStart"), q.Get("userId"))
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, dto)
}

func (s *Server) handleTimesheetCreateEntry(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	svc, err := s.timesheetSvc()
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	var body struct {
		ProjectID string `json:"projectId"`
		TaskID    string `json:"taskId"`
		Category  string `json:"category"`
		WorkDate  string `json:"workDate"`
		Minutes   int    `json:"minutes"`
		Note      string `json:"note"`
		Upsert    bool   `json:"upsert"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	res, err := svc.CreateOrUpsertEntry(r.Context(), rc, timesheet.CreateEntryCmd{
		WorkspaceID: r.PathValue("workspaceId"),
		ProjectID:   body.ProjectID,
		TaskID:      body.TaskID,
		Category:    body.Category,
		WorkDate:    body.WorkDate,
		Minutes:     body.Minutes,
		Note:        body.Note,
		Upsert:      body.Upsert,
	})
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	status := http.StatusCreated
	if !res.Created {
		status = http.StatusOK
	}
	errs.WriteSuccess(w, r, status, res)
}

func (s *Server) handleTimesheetUpdateEntry(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	svc, err := s.timesheetSvc()
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	var body struct {
		ProjectID *string `json:"projectId"`
		TaskID    *string `json:"taskId"`
		Category  *string `json:"category"`
		WorkDate  *string `json:"workDate"`
		Minutes   *int    `json:"minutes"`
		Note      *string `json:"note"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	dto, err := svc.UpdateEntry(r.Context(), rc, timesheet.UpdateEntryCmd{
		WorkspaceID: r.PathValue("workspaceId"),
		EntryID:     r.PathValue("entryId"),
		ProjectID:   body.ProjectID,
		TaskID:      body.TaskID,
		Category:    body.Category,
		WorkDate:    body.WorkDate,
		Minutes:     body.Minutes,
		Note:        body.Note,
	})
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"entry": dto})
}

func (s *Server) handleTimesheetDeleteEntry(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	svc, err := s.timesheetSvc()
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	if err := svc.DeleteEntry(r.Context(), rc, r.PathValue("workspaceId"), r.PathValue("entryId")); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"deleted": true})
}

func (s *Server) handleTimesheetListPeriods(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	svc, err := s.timesheetSvc()
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	q := r.URL.Query()
	list, err := svc.ListPeriods(r.Context(), rc, r.PathValue("workspaceId"), q.Get("status"), q.Get("scope"))
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"periods": list})
}

func (s *Server) handleTimesheetSubmitPeriod(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	svc, err := s.timesheetSvc()
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	var body struct {
		WeekStart string `json:"weekStart"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	period, err := svc.SubmitPeriod(r.Context(), rc, r.PathValue("workspaceId"), body.WeekStart)
	if err != nil {
		writeGatedError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"period": period})
}

func (s *Server) handleTimesheetReviewPeriod(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	svc, err := s.timesheetSvc()
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	var body struct {
		Decision string `json:"decision"`
		Reason   string `json:"reason"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	period, err := svc.ReviewPeriod(r.Context(), rc, timesheet.ReviewPeriodCmd{
		WorkspaceID: r.PathValue("workspaceId"),
		PeriodID:    r.PathValue("periodId"),
		Decision:    body.Decision,
		Reason:      body.Reason,
	})
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"period": period})
}

func (s *Server) handleTimesheetWithdrawPeriod(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	svc, err := s.timesheetSvc()
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	var body struct{}
	if err := decodeOptionalJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	period, err := svc.WithdrawPeriod(r.Context(), rc, r.PathValue("workspaceId"), r.PathValue("periodId"))
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"period": period})
}

func (s *Server) handleTimesheetReopenPeriod(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	svc, err := s.timesheetSvc()
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	var body struct {
		Reason       string `json:"reason"`
		TargetStatus string `json:"targetStatus"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	period, err := svc.ReopenPeriod(r.Context(), rc, timesheet.ReopenPeriodCmd{
		WorkspaceID:  r.PathValue("workspaceId"),
		PeriodID:     r.PathValue("periodId"),
		Reason:       body.Reason,
		TargetStatus: body.TargetStatus,
	})
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"period": period})
}

func (s *Server) handleTimesheetSummary(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	svc, err := s.timesheetSvc()
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	q := r.URL.Query()
	rep, err := svc.GetSummary(r.Context(), rc, timesheet.SummaryQuery{
		WorkspaceID: r.PathValue("workspaceId"),
		From:        q.Get("from"),
		To:          q.Get("to"),
		ProjectID:   q.Get("projectId"),
		GroupBy:     q.Get("groupBy"),
	})
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, rep)
}

func (s *Server) handleTimesheetExport(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	svc, err := s.timesheetSvc()
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	q := r.URL.Query()
	res, err := svc.Export(r.Context(), rc, timesheet.SummaryQuery{
		WorkspaceID: r.PathValue("workspaceId"),
		From:        q.Get("from"),
		To:          q.Get("to"),
		ProjectID:   q.Get("projectId"),
	}, q.Get("format"))
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", res.ContentType)
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, res.Filename))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(res.Data)
}

func (s *Server) handleTaskTimesheet(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	tid := r.PathValue("taskId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "task:read"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	svc, err := s.timesheetSvc()
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	dto, err := svc.GetTaskTimesheet(r.Context(), rc, pid, tid)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, dto)
}
