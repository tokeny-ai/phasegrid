package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/ext"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
	"github.com/tokeny-ai/phasegrid/internal/service/agile"
)

func init() {
	RegisterModule(func(s *Server) {
		// Sprint lifecycle & board (D09 §4.7)
		s.handle("GET /api/v1/projects/{projectId}/sprints", s.requireAuth("project:read", s.handleAgileListSprints))
		s.handle("POST /api/v1/projects/{projectId}/sprints", s.requireAuth("task:write", s.handleAgileCreateSprint))
		s.handle("GET /api/v1/projects/{projectId}/sprints/board", s.requireAuth("project:read", s.handleAgileSprintBoard))
		s.handle("GET /api/v1/projects/{projectId}/sprints/velocity", s.requireAuth("project:read", s.handleAgileVelocity))
		s.handle("PATCH /api/v1/projects/{projectId}/sprints/{sprintId}", s.requireAuth("task:write", s.handleAgileUpdateSprint))
		s.handle("DELETE /api/v1/projects/{projectId}/sprints/{sprintId}", s.requireAuth("task:write", s.handleAgileDeleteSprint))
		s.handle("POST /api/v1/projects/{projectId}/sprints/{sprintId}/start", s.requireAuth("task:write", s.handleAgileStartSprint))
		s.handle("POST /api/v1/projects/{projectId}/sprints/{sprintId}/revert", s.requireAuth("task:write", s.handleAgileRevertSprint))
		s.handle("POST /api/v1/projects/{projectId}/sprints/{sprintId}/close", s.requireAuth("task:write", s.handleAgileCloseSprint))
		s.handle("POST /api/v1/projects/{projectId}/sprints/{sprintId}/reopen", s.requireAuth("task:write", s.handleAgileReopenSprint))
		s.handle("PUT /api/v1/projects/{projectId}/sprints/{sprintId}/items/{taskId}", s.requireAuth("task:write", s.handleAgilePutSprintItem))
		s.handle("DELETE /api/v1/projects/{projectId}/sprints/{sprintId}/items/{taskId}", s.requireAuth("task:write", s.handleAgileDeleteSprintItem))
		s.handle("GET /api/v1/projects/{projectId}/sprints/{sprintId}/burndown", s.requireAuth("project:read", s.handleAgileBurndown))

		// Task-level sprint & bug metadata
		s.handle("GET /api/v1/projects/{projectId}/tasks/{taskId}/agile-meta", s.requireAuth("task:read", s.handleAgileGetTaskMeta))
		s.handle("PUT /api/v1/projects/{projectId}/tasks/{taskId}/agile-meta", s.requireAuth("task:write", s.handleAgilePutTaskMeta))
	})

	RegisterBackgroundJob("agile.sprint_snapshot", 1*time.Hour, func(ctx context.Context, s *Server) error {
		if s.deps.DB == nil {
			return nil
		}
		svc, err := s.agileSvc()
		if err != nil {
			return nil
		}
		_, err = svc.CaptureDailySnapshots(ctx)
		return err
	})
}

func (s *Server) agileSvc() (*agile.Service, error) {
	if s.deps.DB == nil {
		return nil, errs.New("PHG_SERVICE_UNAVAILABLE", http.StatusServiceUnavailable, "AGILE_DB_UNAVAILABLE", "迭代服务未初始化数据库连接")
	}
	var audit ext.AuditLogger
	if s.deps.Governance != nil && s.deps.Governance.Audit != nil {
		audit = s.deps.Governance.Audit
	}
	return agile.NewService(agile.Config{
		DB:     s.deps.DB,
		Events: s.deps.Events,
		Audit:  audit,
	}), nil
}

// decodeOptionalJSON decodes a JSON request body when present, allowing an empty body (EOF) while
// still rejecting malformed JSON payloads.
func decodeOptionalJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	defer r.Body.Close()
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(dst)
	if errors.Is(err, io.EOF) {
		return nil
	}
	if err != nil {
		return errs.New("PHG_PRJ_INVALID_INPUT", http.StatusBadRequest, "INVALID_JSON_BODY", "请求 JSON 格式不合法")
	}
	return nil
}

func (s *Server) handleAgileListSprints(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "project:read"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	svc, err := s.agileSvc()
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	list, err := svc.ListSprints(r.Context(), rc, pid)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"sprints": list})
}

func (s *Server) handleAgileCreateSprint(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "task:write"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	svc, err := s.agileSvc()
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	var cmd agile.CreateSprintCmd
	if err := decodeJSON(w, r, &cmd); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	dto, err := svc.CreateSprint(r.Context(), rc, pid, cmd)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusCreated, map[string]any{"sprint": dto})
}

func (s *Server) handleAgileUpdateSprint(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	sid := r.PathValue("sprintId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "task:write"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	svc, err := s.agileSvc()
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	var cmd agile.UpdateSprintCmd
	if err := decodeJSON(w, r, &cmd); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	dto, err := svc.UpdateSprint(r.Context(), rc, pid, sid, cmd)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"sprint": dto})
}

func (s *Server) handleAgileDeleteSprint(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	sid := r.PathValue("sprintId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "task:write"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	svc, err := s.agileSvc()
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	if err := svc.DeleteSprint(r.Context(), rc, pid, sid); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"deleted": true})
}

func (s *Server) handleAgileStartSprint(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	sid := r.PathValue("sprintId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "task:write"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	svc, err := s.agileSvc()
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	dto, err := svc.StartSprint(r.Context(), rc, pid, sid)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"sprint": dto})
}

func (s *Server) handleAgileCloseSprint(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	sid := r.PathValue("sprintId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "task:write"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	svc, err := s.agileSvc()
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	var cmd agile.CloseSprintCmd
	if err := decodeOptionalJSON(w, r, &cmd); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	res, err := svc.CloseSprint(r.Context(), rc, pid, sid, cmd)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, res)
}

func (s *Server) handleAgileRevertSprint(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	sid := r.PathValue("sprintId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "task:write"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	svc, err := s.agileSvc()
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	var body struct{}
	if err := decodeOptionalJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	dto, err := svc.RevertSprintToPlanning(r.Context(), rc, pid, sid)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"sprint": dto})
}

func (s *Server) handleAgileReopenSprint(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	sid := r.PathValue("sprintId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "task:write"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	svc, err := s.agileSvc()
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	var cmd agile.ReopenSprintCmd
	if err := decodeOptionalJSON(w, r, &cmd); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	res, err := svc.ReopenSprint(r.Context(), rc, pid, sid, cmd)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{
		"sprint":        res.Sprint,
		"restoredCount": res.RestoredCount,
	})
}

func (s *Server) handleAgileSprintBoard(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "project:read"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	svc, err := s.agileSvc()
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	dto, err := svc.GetSprintBoard(r.Context(), rc, pid, r.URL.Query().Get("sprintId"))
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, dto)
}

func (s *Server) handleAgilePutSprintItem(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	sid := r.PathValue("sprintId")
	tid := r.PathValue("taskId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "task:write"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	svc, err := s.agileSvc()
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	var cmd agile.UpsertSprintItemCmd
	if err := decodeOptionalJSON(w, r, &cmd); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	dto, err := svc.AddSprintItem(r.Context(), rc, pid, sid, tid, cmd)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"item": dto})
}

func (s *Server) handleAgileDeleteSprintItem(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	sid := r.PathValue("sprintId")
	tid := r.PathValue("taskId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "task:write"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	svc, err := s.agileSvc()
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	if err := svc.RemoveSprintItem(r.Context(), rc, pid, sid, tid); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"removed": true})
}

func (s *Server) handleAgileBurndown(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	sid := r.PathValue("sprintId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "project:read"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	svc, err := s.agileSvc()
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	dto, err := svc.GetBurndown(r.Context(), rc, pid, sid)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, dto)
}

func (s *Server) handleAgileVelocity(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "project:read"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	svc, err := s.agileSvc()
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	dto, err := svc.GetVelocity(r.Context(), rc, pid)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, dto)
}

func (s *Server) handleAgileGetTaskMeta(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	tid := r.PathValue("taskId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "task:read"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	svc, err := s.agileSvc()
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	dto, err := svc.GetTaskAgileMeta(r.Context(), rc, pid, tid)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, dto)
}

func (s *Server) handleAgilePutTaskMeta(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	tid := r.PathValue("taskId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "task:write"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	svc, err := s.agileSvc()
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	var cmd agile.UpdateTaskAgileMetaCmd
	if err := decodeJSON(w, r, &cmd); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	dto, err := svc.UpdateTaskAgileMeta(r.Context(), rc, pid, tid, cmd)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, dto)
}
