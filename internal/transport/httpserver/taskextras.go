package httpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
	"github.com/tokeny-ai/phasegrid/internal/service/taskextras"
)

func init() {
	RegisterModule(func(s *Server) {
		// Checklists
		s.handle("GET /api/v1/projects/{projectId}/tasks/{taskId}/checklist", s.requireAuth("task:read", s.handleListTaskChecklist))
		s.handle("POST /api/v1/projects/{projectId}/tasks/{taskId}/checklist", s.requireAuth("task:write", s.handleCreateChecklistItem))
		s.handle("PATCH /api/v1/projects/{projectId}/tasks/{taskId}/checklist/reorder", s.requireAuth("task:write", s.handleReorderChecklist))
		s.handle("PATCH /api/v1/projects/{projectId}/tasks/{taskId}/checklists/reorder", s.requireAuth("task:write", s.handleReorderChecklist))
		s.handle("PATCH /api/v1/projects/{projectId}/tasks/{taskId}/checklist/{itemId}", s.requireAuth("task:write", s.handleUpdateChecklistItem))
		s.handle("DELETE /api/v1/projects/{projectId}/tasks/{taskId}/checklist/{itemId}", s.requireAuth("task:write", s.handleDeleteChecklistItem))
		s.handle("PUT /api/v1/projects/{projectId}/tasks/{taskId}/checklist/drive-progress", s.requireAuth("task:write", s.handleSetChecklistDriveProgress))

		// Recurring tasks
		s.handle("GET /api/v1/projects/{projectId}/tasks/{taskId}/recurrence", s.requireAuth("task:read", s.handleGetTaskRecurrence))
		s.handle("PUT /api/v1/projects/{projectId}/tasks/{taskId}/recurrence", s.requireAuth("task:write", s.handleUpsertTaskRecurrence))
		s.handle("DELETE /api/v1/projects/{projectId}/tasks/{taskId}/recurrence", s.requireAuth("task:write", s.handleDeleteTaskRecurrence))

		// Workspace task templates & apply/save-as-template
		s.handle("GET /api/v1/workspaces/{workspaceId}/task-templates", s.requireAuth("project:read", s.handleListTaskTemplates))
		s.handle("POST /api/v1/workspaces/{workspaceId}/task-templates", s.requireAuth("task:write", s.handleCreateTaskTemplate))
		s.handle("PATCH /api/v1/workspaces/{workspaceId}/task-templates/{templateId}", s.requireAuth("task:write", s.handleUpdateTaskTemplate))
		s.handle("DELETE /api/v1/workspaces/{workspaceId}/task-templates/{templateId}", s.requireAuth("task:write", s.handleDeleteTaskTemplate))
		s.handle("POST /api/v1/projects/{projectId}/tasks/{taskId}/save-as-template", s.requireAuth("task:write", s.handleSaveTaskAsTemplate))
		s.handle("POST /api/v1/projects/{projectId}/task-templates/{templateId}/apply", s.requireAuth("task:write", s.handleApplyTaskTemplate))

		// Event subscription for on_complete recurrence generation (only when runtime deps are wired).
		if s.deps.Events != nil && s.deps.DB != nil && s.deps.Project != nil {
			svc := s.taskExtrasService()
			s.deps.Events.Subscribe(svc.HandleDomainEvent)
		}
	})

	RegisterBackgroundJob("taskextras.recurrence_scan", 15*time.Minute, func(ctx context.Context, s *Server) error {
		if s.deps.DB == nil || s.deps.Project == nil {
			return nil
		}
		_, err := s.taskExtrasService().ScanDueCalendarRecurrences(ctx)
		return err
	})
}

func (s *Server) taskExtrasService() *taskextras.Service {
	cfg := taskextras.Config{
		DB:         s.deps.DB,
		ProjectSvc: s.deps.Project,
		Events:     s.deps.Events,
	}
	if s.deps.Governance != nil && s.deps.Governance.Audit != nil {
		cfg.Audit = s.deps.Governance.Audit
	}
	if s.deps.Collab != nil {
		cfg.Broadcaster = s.deps.Collab
	}
	return taskextras.NewService(cfg)
}

func (s *Server) requireTaskExtrasReady(w http.ResponseWriter, r *http.Request) bool {
	if s.deps.DB == nil {
		errs.WriteError(w, r, errs.New("PHG_INTERNAL_ERROR", http.StatusServiceUnavailable, "DB_UNAVAILABLE", "数据库依赖未就绪"))
		return false
	}
	return true
}

// ============================================================================
// Checklist Handlers
// ============================================================================

func (s *Server) handleListTaskChecklist(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	if !s.requireTaskExtrasReady(w, r) {
		return
	}
	pid := r.PathValue("projectId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "task:read"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	view, err := s.taskExtrasService().ListChecklist(r.Context(), rc, pid, r.PathValue("taskId"))
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, view)
}

func (s *Server) handleCreateChecklistItem(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	if !s.requireTaskExtrasReady(w, r) {
		return
	}
	pid := r.PathValue("projectId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "task:write"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	var body struct {
		Title      string  `json:"title"`
		AssigneeID *string `json:"assigneeId"`
		DueSlot    *int    `json:"dueSlot"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	res, err := s.taskExtrasService().CreateChecklistItem(r.Context(), rc, taskextras.CreateChecklistItemCmd{
		ProjectID:  pid,
		TaskID:     r.PathValue("taskId"),
		Title:      body.Title,
		AssigneeID: normalizeEmptyStringPtr(body.AssigneeID),
		DueSlot:    body.DueSlot,
	})
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusCreated, res)
}

func (s *Server) handleUpdateChecklistItem(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	if !s.requireTaskExtrasReady(w, r) {
		return
	}
	pid := r.PathValue("projectId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "task:write"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	var raw map[string]json.RawMessage
	if err := decodeJSON(w, r, &raw); err != nil {
		errs.WriteError(w, r, err)
		return
	}

	cmd := taskextras.UpdateChecklistItemCmd{
		ProjectID: pid,
		TaskID:    r.PathValue("taskId"),
		ItemID:    r.PathValue("itemId"),
	}
	if v, ok := raw["title"]; ok {
		var sVal string
		if err := json.Unmarshal(v, &sVal); err != nil {
			errs.WriteError(w, r, errs.New(taskextras.CodeInvalidInput, http.StatusBadRequest, "INVALID_FIELD_TYPE", "字段 title 须为字符串"))
			return
		}
		cmd.Title = &sVal
	}
	if v, ok := raw["done"]; ok {
		var bVal bool
		if err := json.Unmarshal(v, &bVal); err != nil {
			errs.WriteError(w, r, errs.New(taskextras.CodeInvalidInput, http.StatusBadRequest, "INVALID_FIELD_TYPE", "字段 done 须为布尔值"))
			return
		}
		cmd.Done = &bVal
	}
	if v, ok := raw["assigneeId"]; ok {
		var sVal *string
		if err := json.Unmarshal(v, &sVal); err != nil {
			errs.WriteError(w, r, errs.New(taskextras.CodeInvalidInput, http.StatusBadRequest, "INVALID_FIELD_TYPE", "字段 assigneeId 须为字符串或 null"))
			return
		}
		norm := normalizeEmptyStringPtr(sVal)
		cmd.AssigneeID = &norm
	}
	if v, ok := raw["dueSlot"]; ok {
		var iVal *int
		if err := json.Unmarshal(v, &iVal); err != nil {
			errs.WriteError(w, r, errs.New(taskextras.CodeInvalidInput, http.StatusBadRequest, "INVALID_FIELD_TYPE", "字段 dueSlot 须为整数或 null"))
			return
		}
		cmd.DueSlot = &iVal
	}
	if v, ok := raw["position"]; ok {
		var iVal int
		if err := json.Unmarshal(v, &iVal); err != nil {
			errs.WriteError(w, r, errs.New(taskextras.CodeInvalidInput, http.StatusBadRequest, "INVALID_FIELD_TYPE", "字段 position 须为整数"))
			return
		}
		cmd.Position = &iVal
	}

	res, err := s.taskExtrasService().UpdateChecklistItem(r.Context(), rc, cmd)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, res)
}

func (s *Server) handleDeleteChecklistItem(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	if !s.requireTaskExtrasReady(w, r) {
		return
	}
	pid := r.PathValue("projectId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "task:write"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	res, err := s.taskExtrasService().DeleteChecklistItem(r.Context(), rc, pid, r.PathValue("taskId"), r.PathValue("itemId"))
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, res)
}

func (s *Server) handleReorderChecklist(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	if !s.requireTaskExtrasReady(w, r) {
		return
	}
	pid := r.PathValue("projectId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "task:write"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	var body struct {
		ItemIDs []string `json:"itemIds"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	view, err := s.taskExtrasService().ReorderChecklist(r.Context(), rc, pid, r.PathValue("taskId"), body.ItemIDs)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, view)
}

func (s *Server) handleSetChecklistDriveProgress(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	if !s.requireTaskExtrasReady(w, r) {
		return
	}
	pid := r.PathValue("projectId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "task:write"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	var body struct {
		DriveProgress bool `json:"driveProgress"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	view, err := s.taskExtrasService().SetChecklistDriveProgress(r.Context(), rc, pid, r.PathValue("taskId"), body.DriveProgress)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, view)
}

// ============================================================================
// Recurrence Handlers
// ============================================================================

func (s *Server) handleGetTaskRecurrence(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	if !s.requireTaskExtrasReady(w, r) {
		return
	}
	pid := r.PathValue("projectId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "task:read"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	rec, err := s.taskExtrasService().GetRecurrence(r.Context(), rc, pid, r.PathValue("taskId"))
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"recurrence": rec})
}

func (s *Server) handleUpsertTaskRecurrence(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	if !s.requireTaskExtrasReady(w, r) {
		return
	}
	pid := r.PathValue("projectId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "task:write"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	var body struct {
		RuleType     string `json:"ruleType"`
		IntervalVal  int    `json:"intervalVal"`
		WeekdaysMask int    `json:"weekdaysMask"`
		MonthDay     int    `json:"monthDay"`
		TriggerMode  string `json:"triggerMode"`
		LeadWorkdays int    `json:"leadWorkdays"`
		NextRunSlot  *int   `json:"nextRunSlot"`
		Enabled      *bool  `json:"enabled"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	rec, err := s.taskExtrasService().UpsertRecurrence(r.Context(), rc, taskextras.UpsertRecurrenceCmd{
		ProjectID:    pid,
		TaskID:       r.PathValue("taskId"),
		RuleType:     body.RuleType,
		IntervalVal:  body.IntervalVal,
		WeekdaysMask: body.WeekdaysMask,
		MonthDay:     body.MonthDay,
		TriggerMode:  body.TriggerMode,
		LeadWorkdays: body.LeadWorkdays,
		NextRunSlot:  body.NextRunSlot,
		Enabled:      body.Enabled,
	})
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"recurrence": rec})
}

func (s *Server) handleDeleteTaskRecurrence(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	if !s.requireTaskExtrasReady(w, r) {
		return
	}
	pid := r.PathValue("projectId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "task:write"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	if err := s.taskExtrasService().DeleteRecurrence(r.Context(), rc, pid, r.PathValue("taskId")); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"deleted": true})
}

// ============================================================================
// Task Template Handlers
// ============================================================================

func (s *Server) handleListTaskTemplates(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	if !s.requireTaskExtrasReady(w, r) {
		return
	}
	list, err := s.taskExtrasService().ListTemplates(r.Context(), rc, r.PathValue("workspaceId"), r.URL.Query().Get("category"))
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"templates": list})
}

func (s *Server) handleCreateTaskTemplate(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	if !s.requireTaskExtrasReady(w, r) {
		return
	}
	var body struct {
		Name        string                         `json:"name"`
		Category    string                         `json:"category"`
		Description string                         `json:"description"`
		Payload     taskextras.TaskTemplatePayload `json:"payload"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	tpl, err := s.taskExtrasService().CreateTemplate(r.Context(), rc, taskextras.CreateTaskTemplateCmd{
		WorkspaceID: r.PathValue("workspaceId"),
		Name:        body.Name,
		Category:    body.Category,
		Description: body.Description,
		Payload:     body.Payload,
	})
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusCreated, map[string]any{"template": tpl})
}

func (s *Server) handleUpdateTaskTemplate(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	if !s.requireTaskExtrasReady(w, r) {
		return
	}
	var body struct {
		Name        *string                         `json:"name"`
		Category    *string                         `json:"category"`
		Description *string                         `json:"description"`
		Payload     *taskextras.TaskTemplatePayload `json:"payload"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	tpl, err := s.taskExtrasService().UpdateTemplate(r.Context(), rc, taskextras.UpdateTaskTemplateCmd{
		WorkspaceID: r.PathValue("workspaceId"),
		TemplateID:  r.PathValue("templateId"),
		Name:        body.Name,
		Category:    body.Category,
		Description: body.Description,
		Payload:     body.Payload,
	})
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"template": tpl})
}

func (s *Server) handleDeleteTaskTemplate(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	if !s.requireTaskExtrasReady(w, r) {
		return
	}
	if err := s.taskExtrasService().DeleteTemplate(r.Context(), rc, r.PathValue("workspaceId"), r.PathValue("templateId")); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"deleted": true})
}

func (s *Server) handleSaveTaskAsTemplate(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	if !s.requireTaskExtrasReady(w, r) {
		return
	}
	pid := r.PathValue("projectId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "task:write"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	var body struct {
		Name        string `json:"name"`
		Category    string `json:"category"`
		Description string `json:"description"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	tpl, err := s.taskExtrasService().SaveTaskAsTemplate(r.Context(), rc, taskextras.SaveTaskAsTemplateCmd{
		ProjectID:   pid,
		TaskID:      r.PathValue("taskId"),
		Name:        body.Name,
		Category:    body.Category,
		Description: body.Description,
	})
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusCreated, map[string]any{"template": tpl})
}

func (s *Server) handleApplyTaskTemplate(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	if !s.requireTaskExtrasReady(w, r) {
		return
	}
	pid := r.PathValue("projectId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "task:write"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	var body struct {
		ParentTaskID *string `json:"parentTaskId"`
		MilestoneID  *string `json:"milestoneId"`
		AssigneeID   *string `json:"assigneeId"`
		StartSlot    *int    `json:"startSlot"`
		TitlePrefix  string  `json:"titlePrefix"`
	}
	if r.Body != nil && r.ContentLength != 0 {
		if err := decodeJSON(w, r, &body); err != nil {
			errs.WriteError(w, r, err)
			return
		}
	}
	res, err := s.taskExtrasService().ApplyTemplate(r.Context(), rc, taskextras.ApplyTaskTemplateCmd{
		ProjectID:    pid,
		TemplateID:   r.PathValue("templateId"),
		ParentTaskID: normalizeEmptyStringPtr(body.ParentTaskID),
		MilestoneID:  normalizeEmptyStringPtr(body.MilestoneID),
		AssigneeID:   normalizeEmptyStringPtr(body.AssigneeID),
		StartSlot:    body.StartSlot,
		TitlePrefix:  strings.TrimSpace(body.TitlePrefix),
	})
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusCreated, res)
}
