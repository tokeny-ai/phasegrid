package httpserver

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tokeny-ai/phasegrid/internal/domain/project"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/ext"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
	"github.com/tokeny-ai/phasegrid/internal/service/portfolio"
)

var (
	portfolioSvcMu sync.RWMutex
	portfolioSvcs  = make(map[*Server]*portfolio.Service)
)

func init() {
	RegisterModule(registerPortfolioModule)
	RegisterBackgroundJob("portfolio.report_snapshot", 6*time.Hour, func(ctx context.Context, s *Server) error {
		svc := getPortfolioService(s)
		if svc == nil {
			return nil
		}
		_, err := svc.CaptureDailyReportSnapshots(ctx)
		return err
	})
}

func registerPortfolioModule(s *Server) {
	if s.deps.DB != nil {
		svc := buildPortfolioService(s)
		portfolioSvcMu.Lock()
		portfolioSvcs[s] = svc
		portfolioSvcMu.Unlock()
		if s.deps.Events != nil {
			s.deps.Events.Subscribe(svc.HandleEvent)
		}
		// Intra-project dependency edits must not close a cycle through cross-project dependencies.
		if setter, ok := s.deps.Project.(interface {
			SetCrossDepCycleChecker(project.CrossDepCycleChecker)
		}); ok {
			setter.SetCrossDepCycleChecker(svc)
		}
	}

	// Portfolios CRUD & project memberships
	s.handle("GET /api/v1/workspaces/{workspaceId}/portfolios", s.requireAuth("project:read", s.handleListPortfolios))
	s.handle("POST /api/v1/workspaces/{workspaceId}/portfolios", s.requireAuth("task:write", s.handleCreatePortfolio))
	s.handle("PATCH /api/v1/workspaces/{workspaceId}/portfolios/{portfolioId}", s.requireAuth("task:write", s.handleUpdatePortfolio))
	s.handle("DELETE /api/v1/workspaces/{workspaceId}/portfolios/{portfolioId}", s.requireAuth("task:write", s.handleDeletePortfolio))
	s.handle("PUT /api/v1/workspaces/{workspaceId}/portfolios/{portfolioId}/projects/{projectId}", s.requireAuth("task:write", s.handleAddPortfolioProject))
	s.handle("DELETE /api/v1/workspaces/{workspaceId}/portfolios/{portfolioId}/projects/{projectId}", s.requireAuth("task:write", s.handleRemovePortfolioProject))

	// Portfolio Overview, Cross-Project Gantt & Cross-Project Resource Workload Heatmap
	s.handle("GET /api/v1/workspaces/{workspaceId}/portfolio/overview", s.requireAuth("project:read", s.handlePortfolioOverview))
	s.handle("GET /api/v1/workspaces/{workspaceId}/portfolio/gantt", s.requireAuth("project:read", s.handlePortfolioGantt))
	s.handle("GET /api/v1/workspaces/{workspaceId}/portfolio/workload", s.requireAuth("project:read", s.handlePortfolioWorkload))

	// Cross-Project Dependencies
	s.handle("GET /api/v1/workspaces/{workspaceId}/cross-dependencies", s.requireAuth("project:read", s.handleListWorkspaceCrossDeps))
	s.handle("POST /api/v1/workspaces/{workspaceId}/cross-dependencies", s.requireAuth("task:write", s.handleCreateCrossDep))
	s.handle("DELETE /api/v1/workspaces/{workspaceId}/cross-dependencies/{depId}", s.requireAuth("task:write", s.handleDeleteCrossDep))
	s.handle("GET /api/v1/projects/{projectId}/cross-dependencies", s.requireAuth("project:read", s.handleListProjectCrossDeps))

	// Reports Center & Exports (Excel / Vector PDF)
	s.handle("GET /api/v1/projects/{projectId}/reports", s.requireAuth("project:read", s.handleProjectReport))
	s.handle("GET /api/v1/projects/{projectId}/reports/export", s.requireAuth("export:read", s.handleProjectReportExport))
	s.handle("GET /api/v1/workspaces/{workspaceId}/reports", s.requireAuth("project:read", s.handleWorkspaceReport))
}

func buildPortfolioService(s *Server) *portfolio.Service {
	var audit ext.AuditLogger
	if s.deps.Governance != nil && s.deps.Governance.Audit != nil {
		audit = s.deps.Governance.Audit
	}
	var authz portfolio.ProjectAuthorizer
	if s.deps.Auth != nil {
		authz = s.deps.Auth
	}
	var collabB portfolio.CollabBroadcaster
	if s.deps.Collab != nil {
		collabB = s.deps.Collab
	}
	return portfolio.NewService(portfolio.Config{
		DB:      s.deps.DB,
		Project: s.deps.Project,
		Authz:   authz,
		Collab:  collabB,
		Events:  s.deps.Events,
		Audit:   audit,
	})
}

func getPortfolioService(s *Server) *portfolio.Service {
	portfolioSvcMu.RLock()
	svc := portfolioSvcs[s]
	portfolioSvcMu.RUnlock()
	if svc != nil {
		return svc
	}
	if s.deps.DB == nil {
		return nil
	}
	portfolioSvcMu.Lock()
	defer portfolioSvcMu.Unlock()
	if svc = portfolioSvcs[s]; svc != nil {
		return svc
	}
	svc = buildPortfolioService(s)
	portfolioSvcs[s] = svc
	return svc
}

func (s *Server) requirePortfolioSvc(w http.ResponseWriter, r *http.Request) *portfolio.Service {
	svc := getPortfolioService(s)
	if svc == nil {
		errs.WriteError(w, r, errs.NewRetryable(portfolio.CodeServiceUnavailable, http.StatusServiceUnavailable, "PORTFOLIO_DB_UNAVAILABLE", "多项目组合与报表服务尚未初始化"))
		return nil
	}
	return svc
}

// ============================================================================
// Portfolios Handlers
// ============================================================================

func (s *Server) handleListPortfolios(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	svc := s.requirePortfolioSvc(w, r)
	if svc == nil {
		return
	}
	list, err := svc.ListPortfolios(r.Context(), rc, r.PathValue("workspaceId"))
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"portfolios": list})
}

func (s *Server) handleCreatePortfolio(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	svc := s.requirePortfolioSvc(w, r)
	if svc == nil {
		return
	}
	var cmd portfolio.CreatePortfolioCmd
	if err := decodeJSON(w, r, &cmd); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	dto, err := svc.CreatePortfolio(r.Context(), rc, r.PathValue("workspaceId"), cmd)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusCreated, map[string]any{"portfolio": dto})
}

func (s *Server) handleUpdatePortfolio(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	svc := s.requirePortfolioSvc(w, r)
	if svc == nil {
		return
	}
	var cmd portfolio.UpdatePortfolioCmd
	if err := decodeJSON(w, r, &cmd); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	dto, err := svc.UpdatePortfolio(r.Context(), rc, r.PathValue("workspaceId"), r.PathValue("portfolioId"), cmd)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"portfolio": dto})
}

func (s *Server) handleDeletePortfolio(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	svc := s.requirePortfolioSvc(w, r)
	if svc == nil {
		return
	}
	if err := svc.DeletePortfolio(r.Context(), rc, r.PathValue("workspaceId"), r.PathValue("portfolioId")); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"deleted": true})
}

func (s *Server) handleAddPortfolioProject(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	svc := s.requirePortfolioSvc(w, r)
	if svc == nil {
		return
	}
	wsID := r.PathValue("workspaceId")
	pid := r.PathValue("projectId")
	if s.deps.Auth != nil {
		if prjWs, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "project:read"); err != nil {
			errs.WriteError(w, r, err)
			return
		} else if prjWs != wsID {
			errs.WriteError(w, r, errs.New("PHG_PRJ_NOT_FOUND", http.StatusNotFound, "PROJECT_WORKSPACE_MISMATCH", "项目不属于当前工作空间"))
			return
		}
	}
	dto, err := svc.AddPortfolioProject(r.Context(), rc, wsID, r.PathValue("portfolioId"), pid)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"portfolio": dto})
}

func (s *Server) handleRemovePortfolioProject(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	svc := s.requirePortfolioSvc(w, r)
	if svc == nil {
		return
	}
	dto, err := svc.RemovePortfolioProject(r.Context(), rc, r.PathValue("workspaceId"), r.PathValue("portfolioId"), r.PathValue("projectId"))
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"portfolio": dto})
}

// ============================================================================
// Overview, Cross-Project Gantt & Resource Workload Handlers
// ============================================================================

func (s *Server) handlePortfolioOverview(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	svc := s.requirePortfolioSvc(w, r)
	if svc == nil {
		return
	}
	q := r.URL.Query()
	dto, err := svc.GetPortfolioOverview(r.Context(), rc, r.PathValue("workspaceId"), portfolio.OverviewQuery{
		PortfolioID: q.Get("portfolioId"),
		FolderID:    q.Get("folderId"),
		OwnerID:     q.Get("ownerId"),
		Status:      q.Get("status"),
	})
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, dto)
}

func (s *Server) handlePortfolioGantt(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	svc := s.requirePortfolioSvc(w, r)
	if svc == nil {
		return
	}
	dto, err := svc.GetCrossProjectGantt(r.Context(), rc, r.PathValue("workspaceId"), r.URL.Query().Get("portfolioId"))
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, dto)
}

func (s *Server) handlePortfolioWorkload(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	svc := s.requirePortfolioSvc(w, r)
	if svc == nil {
		return
	}
	q := r.URL.Query()
	weeks := 8
	if raw := strings.TrimSpace(q.Get("weeks")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			weeks = parsed
		}
	}
	dto, err := svc.GetCrossProjectWorkload(r.Context(), rc, r.PathValue("workspaceId"), weeks, q.Get("startDate"), q.Get("portfolioId"))
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, dto)
}

// ============================================================================
// Cross-Project Dependencies Handlers
// ============================================================================

func (s *Server) handleListWorkspaceCrossDeps(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	svc := s.requirePortfolioSvc(w, r)
	if svc == nil {
		return
	}
	wsID := r.PathValue("workspaceId")
	q := r.URL.Query()
	list, err := svc.ListWorkspaceCrossDeps(r.Context(), rc, wsID, q.Get("projectId"))
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	resp := map[string]any{"dependencies": list}
	if q.Get("includeTargets") == "1" || strings.EqualFold(q.Get("includeTargets"), "true") {
		targets, tErr := svc.ListCrossDepTargetCatalog(r.Context(), rc, wsID)
		if tErr == nil {
			resp["targets"] = targets
		}
	}
	errs.WriteSuccess(w, r, http.StatusOK, resp)
}

func (s *Server) handleCreateCrossDep(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	svc := s.requirePortfolioSvc(w, r)
	if svc == nil {
		return
	}
	var cmd portfolio.CreateCrossDepCmd
	if err := decodeJSON(w, r, &cmd); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	dto, err := svc.CreateCrossDep(r.Context(), rc, r.PathValue("workspaceId"), cmd)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusCreated, map[string]any{"dependency": dto})
}

func (s *Server) handleDeleteCrossDep(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	svc := s.requirePortfolioSvc(w, r)
	if svc == nil {
		return
	}
	releaseConstraint := true
	if raw := strings.TrimSpace(r.URL.Query().Get("releaseConstraint")); raw != "" {
		if strings.EqualFold(raw, "false") || raw == "0" {
			releaseConstraint = false
		}
	}
	released, err := svc.DeleteCrossDep(r.Context(), rc, r.PathValue("workspaceId"), r.PathValue("depId"), releaseConstraint)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{
		"ok":                 true,
		"deleted":            true,
		"releasedConstraint": released,
	})
}

func (s *Server) handleListProjectCrossDeps(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	svc := s.requirePortfolioSvc(w, r)
	if svc == nil {
		return
	}
	pid := r.PathValue("projectId")
	if s.deps.Auth != nil {
		if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "project:read"); err != nil {
			errs.WriteError(w, r, err)
			return
		}
	}
	list, err := svc.ListProjectCrossDeps(r.Context(), rc, pid)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"dependencies": list})
}

// ============================================================================
// Reports Center & Exports Handlers
// ============================================================================

func (s *Server) handleProjectReport(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	svc := s.requirePortfolioSvc(w, r)
	if svc == nil {
		return
	}
	pid := r.PathValue("projectId")
	if s.deps.Auth != nil {
		if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "project:read"); err != nil {
			errs.WriteError(w, r, err)
			return
		}
	}
	rep, err := svc.GetProjectReport(r.Context(), rc, pid, r.URL.Query().Get("portfolioId"))
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, rep)
}

func (s *Server) handleProjectReportExport(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	svc := s.requirePortfolioSvc(w, r)
	if svc == nil {
		return
	}
	pid := r.PathValue("projectId")
	if s.deps.Auth != nil {
		if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "export:read"); err != nil {
			errs.WriteError(w, r, err)
			return
		}
	}
	q := r.URL.Query()
	res, err := svc.ExportProjectReport(r.Context(), rc, pid, q.Get("format"), q.Get("portfolioId"))
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", res.ContentType)
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, res.Filename))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(res.Data)
}

func (s *Server) handleWorkspaceReport(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	svc := s.requirePortfolioSvc(w, r)
	if svc == nil {
		return
	}
	rep, err := svc.GetWorkspaceReport(r.Context(), rc, r.PathValue("workspaceId"), r.URL.Query().Get("portfolioId"))
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, rep)
}
