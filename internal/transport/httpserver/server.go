package httpserver

import (
	"bytes"
	"compress/gzip"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tokeny-ai/phasegrid/internal/domain/cpm"
	"github.com/tokeny-ai/phasegrid/internal/domain/project"
	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/events"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
	"github.com/tokeny-ai/phasegrid/internal/service/ai"
	"github.com/tokeny-ai/phasegrid/internal/service/auth"
	"github.com/tokeny-ai/phasegrid/internal/service/collab"
	"github.com/tokeny-ai/phasegrid/internal/service/export"
	"github.com/tokeny-ai/phasegrid/internal/service/governance"
	"github.com/tokeny-ai/phasegrid/internal/service/portal"
)

type Deps struct {
	Auth          *auth.Service
	Project       project.Service
	Collab        *collab.Coordinator
	Export        *export.Exporter
	Portal        *portal.Service
	AI            *ai.Service
	Governance    *governance.Service
	WebFS         fs.FS
	SSOHTTPClient *http.Client
	// DB and Events are the shared foundation handed to feature modules (modules.go).
	DB            *db.DBBundle
	Events        *events.Bus
	DataDir       string
	MasterKey     []byte
	PublicBaseURL string
}

type Server struct {
	deps   Deps
	mux    *http.ServeMux
	bgOnce sync.Once
}

func New(deps Deps) *Server {
	s := &Server{
		deps: deps,
		mux:  http.NewServeMux(),
	}
	if deps.AI != nil && deps.Collab != nil {
		wireAIProposalUndoRecorder(deps.AI, deps.Collab)
	}
	s.registerRoutes()
	for _, register := range moduleRegistry {
		register(s)
	}
	return s
}

func wireAIProposalUndoRecorder(aiSvc *ai.Service, hub *collab.Coordinator) {
	aiSvc.SetUndoRecorder(func(tenantID, projectID, actorID string, rec ai.UndoRecord) {
		if len(rec.SubSteps) == 0 {
			return
		}
		subs := make([]collab.ExternalUndoStep, 0, len(rec.SubSteps))
		for _, st := range rec.SubSteps {
			sub := collab.ExternalUndoStep{
				Kind:              st.Kind,
				TaskID:            st.TaskID,
				EntityIDs:         st.EntityIDs,
				AppliedAtRev:      rec.AppliedAtRev,
				PrevStatus:        st.PrevStatus,
				PrevProgress:      st.PrevProgress,
				PrevBlockedReason: st.PrevBlockedReason,
				PrevActualStart:   st.PrevActualStart,
				PrevActualEnd:     st.PrevActualEnd,
				MoveMode:          "wbs",
				PrevParentID:      st.PrevParentID,
				PrevAfterID:       st.PrevAfterID,
				PrevBeforeID:      st.PrevBeforeID,
				DepID:             st.DepID,
				PredTaskID:        st.PredTaskID,
				SuccTaskID:        st.SuccTaskID,
				DepType:           st.DepType,
				LagHalfDays:       st.LagHalfDays,
			}
			if st.Kind == "task.update" {
				sub.UpdatePatch = &collab.TaskUpdateUndoPatch{
					Title:            st.PrevTitle,
					Description:      st.PrevDescription,
					InternalNote:     st.PrevInternalNote,
					Priority:         st.PrevPriority,
					DurationHalfDays: st.PrevDurationHalfDays,
					AssigneeID:       st.PrevAssigneeID,
					MilestoneID:      st.PrevMilestoneID,
				}
			}
			if st.Kind == "task.create" && st.DeletedTask != nil {
				dt := st.DeletedTask
				var pPtr *string
				if st.PrevParentID != "" {
					p := st.PrevParentID
					pPtr = &p
				}
				sub.TaskSnapshot = &collab.TaskCreateSnapshot{
					OrigTaskID:          dt.ID,
					ParentTaskID:        pPtr,
					MilestoneID:         dt.MilestoneID,
					AfterTaskID:         st.PrevAfterID,
					BeforeTaskID:        st.PrevBeforeID,
					Title:               dt.Title,
					Description:         dt.Description,
					InternalNote:        dt.InternalNote,
					Status:              dt.Status,
					Priority:            dt.Priority,
					AssigneeID:          dt.AssigneeID,
					AllocationPct:       dt.AllocationPct,
					DurationHalfDays:    dt.DurationHalfDays,
					ConstraintStartSlot: dt.ConstraintStartSlot,
					ProgressPct:         dt.ProgressPct,
					ItemType:            dt.ItemType,
					ActualStartSlot:     dt.ActualStartSlot,
					ActualEndSlot:       dt.ActualEndSlot,
					PlannedHoursTenths:  dt.PlannedHoursOverrideTenths,
				}
			}
			subs = append(subs, sub)
		}
		hub.RecordExternalUndo(tenantID, projectID, actorID, collab.ExternalUndoStep{
			Kind:         "compound",
			EntityIDs:    rec.EntityIDs,
			AppliedAtRev: rec.AppliedAtRev,
			CauseOp:      "ai.proposal_confirm",
			SkipNotify:   true,
			SubSteps:     subs,
		})
	})
}

func (s *Server) Handler() http.Handler {
	return s.withRequestTraceAndGzip(s.mux)
}

func (s *Server) registerRoutes() {
	// 1. Probes & Metrics
	s.mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		errs.WriteSuccess(w, r, http.StatusOK, s.deps.Governance.HealthStatus())
	})
	s.mux.HandleFunc("GET /api/v1/health", func(w http.ResponseWriter, r *http.Request) {
		errs.WriteSuccess(w, r, http.StatusOK, s.deps.Governance.HealthStatus())
	})
	s.mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		st, err := s.deps.Governance.ReadyStatus(r.Context())
		if err != nil {
			errs.WriteError(w, r, err)
			return
		}
		errs.WriteSuccess(w, r, http.StatusOK, st)
	})
	s.mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, r *http.Request) {
		if s.deps.Auth.Mode() == "saas" && !isMetricsAuthorized(r) {
			errs.WriteError(w, r, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "METRICS_ACCESS_DENIED", "SaaS 模式下仅限内网或持监控令牌访问 /metrics"))
			return
		}
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		_, _ = w.Write(s.deps.Governance.Metrics.RenderPrometheusText(s.deps.Governance.DBSQLiteBusyCount()))
	})
	// 2. Auth, Workspace & API Keys
	s.mux.HandleFunc("GET /api/v1/auth/config", s.handleAuthConfig)
	s.mux.HandleFunc("POST /api/v1/auth/register", s.handleRegister)
	s.mux.HandleFunc("POST /api/v1/auth/login", s.handleLogin)
	s.mux.HandleFunc("POST /api/v1/auth/logout", s.handleLogout)
	s.mux.HandleFunc("GET /api/v1/auth/me", s.requireAuth("", s.handleGetMe))
	s.mux.HandleFunc("GET /api/v1/auth/linked-workspaces", s.requireAuth("", s.handleListLinkedWorkspaces))
	s.mux.HandleFunc("POST /api/v1/auth/switch-tenant", s.requireAuth("", s.handleSwitchTenant))
	s.mux.HandleFunc("POST /api/v1/auth/tokeny/bind", s.requireAuth("", s.handleBindTokeny))
	s.mux.HandleFunc("POST /api/v1/auth/confirm-token", s.requireAuth("", s.handleMintConfirmToken))

	s.mux.HandleFunc("GET /api/v1/workspaces", s.requireAuth("", s.handleListWorkspaces))
	s.mux.HandleFunc("POST /api/v1/workspaces", s.requireAuth("", s.handleCreateWorkspace))
	s.mux.HandleFunc("PATCH /api/v1/workspaces/{workspaceId}", s.requireAuth("workspace:admin", s.handleUpdateWorkspace))
	s.mux.HandleFunc("DELETE /api/v1/workspaces/{workspaceId}", s.requireAuth("workspace:admin", s.handleDeleteWorkspace))
	s.mux.HandleFunc("POST /api/v1/workspaces/{workspaceId}/leave", s.requireAuth("", s.handleLeaveWorkspace))

	s.mux.HandleFunc("GET /api/v1/users/search", s.requireAuth("", s.handleSearchUsers))

	s.mux.HandleFunc("GET /api/v1/workspaces/{workspaceId}/members", s.requireAuth("project:read", s.handleListWorkspaceMembers))
	s.mux.HandleFunc("POST /api/v1/workspaces/{workspaceId}/members", s.requireAuth("workspace:admin", s.handleUpdateWorkspaceMember))
	s.mux.HandleFunc("POST /api/v1/workspaces/{workspaceId}/members/add", s.requireAuth("workspace:admin", s.handleAddWorkspaceMember))
	s.mux.HandleFunc("PATCH /api/v1/workspaces/{workspaceId}/members/{userId}", s.requireAuth("workspace:admin", s.handlePatchWorkspaceMemberByID))
	s.mux.HandleFunc("DELETE /api/v1/workspaces/{workspaceId}/members/{userId}", s.requireAuth("workspace:admin", s.handleRemoveWorkspaceMemberByID))
	s.mux.HandleFunc("POST /api/v1/workspaces/{workspaceId}/members/invite", s.requireAuth("workspace:admin", s.handleInviteWorkspaceMember))

	s.mux.HandleFunc("GET /api/v1/workspaces/{workspaceId}/invite-links", s.requireAuth("workspace:admin", s.handleListInviteLinks))
	s.mux.HandleFunc("POST /api/v1/workspaces/{workspaceId}/invite-links", s.requireAuth("workspace:admin", s.handleCreateInviteLink))
	s.mux.HandleFunc("DELETE /api/v1/workspaces/{workspaceId}/invite-links/{linkId}", s.requireAuth("workspace:admin", s.handleRevokeInviteLink))
	s.mux.HandleFunc("GET /api/v1/invite-links/{token}", s.handlePreviewInviteLinkPublic)
	s.mux.HandleFunc("POST /api/v1/invite-links/{token}/join", s.requireAuth("", s.handleJoinInviteLink))

	s.mux.HandleFunc("GET /api/v1/workspaces/{workspaceId}/folders", s.requireAuth("project:read", s.handleListWorkspaceFolders))
	s.mux.HandleFunc("POST /api/v1/workspaces/{workspaceId}/folders", s.requireAuth("task:write", s.handleCreateWorkspaceFolder))
	s.mux.HandleFunc("PATCH /api/v1/workspaces/{workspaceId}/folders/{folderId}", s.requireAuth("task:write", s.handleUpdateWorkspaceFolder))
	s.mux.HandleFunc("DELETE /api/v1/workspaces/{workspaceId}/folders/{folderId}", s.requireAuth("task:write", s.handleDeleteWorkspaceFolder))
	s.mux.HandleFunc("POST /api/v1/workspaces/{workspaceId}/ai/mcp-config", s.requireAuth("project:read", s.handleWorkspaceMCPConfig))
	s.mux.HandleFunc("GET /api/v1/workspaces/{workspaceId}/ai/provider-settings", s.requireAuth("project:read", s.handleGetBYOKSettings))
	s.mux.HandleFunc("PUT /api/v1/workspaces/{workspaceId}/ai/provider-settings", s.requireAuth("workspace:admin", s.handleSaveBYOKSettings))

	s.mux.HandleFunc("GET /api/v1/api-keys", s.requireAuth("project:read", s.handleListAPIKeys))
	s.mux.HandleFunc("POST /api/v1/api-keys", s.requireAuth("project:read", s.handleCreateAPIKey))
	s.mux.HandleFunc("DELETE /api/v1/api-keys/{keyId}", s.requireAuth("project:read", s.handleRevokeAPIKey))

	// 3. Templates, Calendars & Projects
	s.mux.HandleFunc("GET /api/v1/templates", func(w http.ResponseWriter, r *http.Request) {
		list, err := s.deps.Project.ListTemplates(r.Context(), r.URL.Query().Get("category"))
		if err != nil {
			errs.WriteError(w, r, err)
			return
		}
		errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"templates": list})
	})
	s.mux.HandleFunc("GET /api/v1/calendars", s.requireAuth("project:read", func(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
		cals, err := s.deps.Project.ListCalendars(r.Context(), rc)
		if err != nil {
			errs.WriteError(w, r, err)
			return
		}
		errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"calendars": cals})
	}))

	s.mux.HandleFunc("GET /api/v1/workspaces/{workspaceId}/projects", s.requireAuth("project:read", s.handleListProjects))
	s.mux.HandleFunc("POST /api/v1/workspaces/{workspaceId}/projects", s.requireAuth("project:write", s.handleCreateProject))
	s.mux.HandleFunc("GET /api/v1/workspaces/{workspaceId}/my-tasks", s.requireAuth("project:read", s.handleListMyTasks))

	s.mux.HandleFunc("GET /api/v1/projects/{projectId}", s.requireAuth("project:read", s.handleGetProject))
	s.mux.HandleFunc("PATCH /api/v1/projects/{projectId}", s.requireAuth("project:write", s.handleUpdateProject))
	s.mux.HandleFunc("DELETE /api/v1/projects/{projectId}", s.requireAuth("project:write", s.handleDeleteProject))
	s.mux.HandleFunc("POST /api/v1/projects/{projectId}/move-workspace", s.requireAuth("project:write", s.handleMoveProjectWorkspace))
	s.mux.HandleFunc("POST /api/v1/projects/{projectId}/duplicate", s.requireAuth("project:read", s.handleDuplicateProject))
	s.mux.HandleFunc("GET /api/v1/projects/{projectId}/snapshot", s.requireAuth("project:read", s.handleGetSnapshot))
	s.mux.HandleFunc("PUT /api/v1/projects/{projectId}/wbs-table-config", s.requireAuth("task:write", s.handleUpdateWBSTableConfig))
	s.mux.HandleFunc("PATCH /api/v1/projects/{projectId}/tasks/{taskId}/custom-fields", s.requireAuth("task:write", s.handleUpdateTaskCustomFields))

	// 4. Milestones, Tasks, Dependencies & Baselines
	s.mux.HandleFunc("POST /api/v1/projects/{projectId}/milestones", s.requireAuth("task:write", s.handleCreateMilestone))
	s.mux.HandleFunc("PATCH /api/v1/projects/{projectId}/milestones/{milestoneId}", s.requireAuth("task:write", s.handleUpdateMilestone))
	s.mux.HandleFunc("DELETE /api/v1/projects/{projectId}/milestones/{milestoneId}", s.requireAuth("task:write", s.handleDeleteMilestone))

	s.mux.HandleFunc("POST /api/v1/projects/{projectId}/tasks", s.requireAuth("task:write", s.handleCreateTask))
	s.mux.HandleFunc("GET /api/v1/projects/{projectId}/tasks/{taskId}", s.requireAuth("task:read", s.handleGetTask))
	s.mux.HandleFunc("PATCH /api/v1/projects/{projectId}/tasks/{taskId}", s.requireAuth("task:write", s.handleUpdateTask))
	s.mux.HandleFunc("DELETE /api/v1/projects/{projectId}/tasks/{taskId}", s.requireAuth("task:write", s.handleDeleteTask))
	s.mux.HandleFunc("GET /api/v1/projects/{projectId}/tasks/{taskId}/activity", s.requireAuth("task:read", s.handleListTaskActivity))
	s.mux.HandleFunc("POST /api/v1/projects/{projectId}/tasks/{taskId}/comments", s.requireAuth("comment:write", s.handleAddTaskComment))
	s.mux.HandleFunc("POST /api/v1/projects/{projectId}/tasks/{taskId}/reschedule", s.requireAuth("task:write", s.handleRescheduleTask))
	s.mux.HandleFunc("POST /api/v1/projects/{projectId}/tasks/{taskId}/move", s.requireAuth("task:write", s.handleMoveTask))

	s.mux.HandleFunc("POST /api/v1/projects/{projectId}/dependencies", s.requireAuth("task:write", s.handleLinkDependency))
	s.mux.HandleFunc("PATCH /api/v1/projects/{projectId}/dependencies/{depId}", s.requireAuth("task:write", s.handleUpdateDependency))
	s.mux.HandleFunc("DELETE /api/v1/projects/{projectId}/dependencies/{depId}", s.requireAuth("task:write", s.handleUnlinkDependency))

	s.mux.HandleFunc("GET /api/v1/projects/{projectId}/risks", s.requireAuth("project:read", s.handleProjectRisks))
	s.mux.HandleFunc("GET /api/v1/projects/{projectId}/workload", s.requireAuth("project:read", s.handleProjectWorkload))

	s.mux.HandleFunc("GET /api/v1/projects/{projectId}/baselines", s.requireAuth("project:read", s.handleListBaselines))
	s.mux.HandleFunc("POST /api/v1/projects/{projectId}/baselines", s.requireAuth("baseline:write", s.handleCaptureBaseline))
	s.mux.HandleFunc("GET /api/v1/projects/{projectId}/baselines/{baselineId}/diff", s.requireAuth("project:read", s.handleBaselineDiff))

	// 5. CSV & Zero-Chrome Vector PDF Export
	s.mux.HandleFunc("POST /api/v1/projects/{projectId}/import/csv", s.requireAuth("task:write", s.handleImportCSV))
	s.mux.HandleFunc("GET /api/v1/projects/{projectId}/export/csv", s.requireAuth("export:read", s.handleExportCSV))
	s.mux.HandleFunc("GET /api/v1/projects/{projectId}/export/pdf", s.requireAuth("export:read", s.handleExportPDF))

	// 6. Sanitized Client Read-Only Portal
	s.mux.HandleFunc("GET /api/v1/projects/{projectId}/share-links", s.requireAuth("project:read", s.handleListShareLinks))
	s.mux.HandleFunc("POST /api/v1/projects/{projectId}/share-links", s.requireAuth("portal:write", s.handleCreateShareLink))
	s.mux.HandleFunc("DELETE /api/v1/projects/{projectId}/share-links/{shareId}", s.requireAuth("portal:write", s.handleRevokeShareLink))
	s.mux.HandleFunc("GET /api/v1/public/portal/{token}", s.handleGetPublicPortal)
	s.mux.HandleFunc("POST /api/v1/public/portal/{token}/verify", s.handleVerifyPublicPortal)

	// 7. Tokeny AI Copilot & Streamable HTTP /mcp
	s.mux.HandleFunc("GET /api/v1/ai/quota", s.requireAuth("", s.handleAIQuota))
	s.mux.HandleFunc("POST /api/v1/projects/{projectId}/mcp-quick-key", s.requireAuth("project:read", s.handleProjectMCPQuickKey))
	s.mux.HandleFunc("POST /api/v1/projects/{projectId}/ai/agent", s.requireAuth("ai:invoke", s.handleAIAgent))
	s.mux.HandleFunc("POST /api/v1/projects/{projectId}/ai/plan", s.requireAuth("ai:invoke", s.handleAIPlan))
	s.mux.HandleFunc("POST /api/v1/projects/{projectId}/ai/audit-explain", s.requireAuth("project:read", s.handleAIAuditExplain))
	s.mux.HandleFunc("POST /api/v1/projects/{projectId}/ai/weekly-report", s.requireAuth("project:read", s.handleAIWeeklyReport))
	s.mux.HandleFunc("POST /api/v1/projects/{projectId}/ai/proposals/{proposalId}/claim-human-token", s.requireAuth("task:write", s.handleClaimProposalToken))
	s.mux.HandleFunc("POST /api/v1/projects/{projectId}/ai/proposals/{proposalId}/confirm", s.requireAuth("task:write", s.handleConfirmProposal))
	s.mux.HandleFunc("POST /api/v1/projects/{projectId}/ai/proposals/{proposalId}/reject", s.requireAuth("task:write", s.handleRejectProposal))

	s.mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			w.Header().Set("Allow", "POST")
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return
		}
		rc, err := s.deps.Auth.AuthenticateHTTP(r, true)
		if err != nil {
			errs.WriteError(w, r, err)
			return
		}
		s.deps.AI.ServeMCPHTTP(w, r, rc)
	})

	// 8. Governance, Quota, Audit Chain & Hot Backup
	s.mux.HandleFunc("GET /api/v1/governance/quota", s.requireAuth("", s.handleGetQuota))
	s.mux.HandleFunc("GET /api/v1/governance/audit-logs", s.requireAuth("", s.handleListAuditLogs))
	s.mux.HandleFunc("GET /api/v1/governance/audit-logs/export.csv", s.requireAuth("", s.handleExportAuditLogsCSV))
	s.mux.HandleFunc("POST /api/v1/governance/audit-logs/verify", s.requireAuth("", s.handleVerifyAuditChain))
	s.mux.HandleFunc("POST /api/v1/governance/backup", s.requireAuth("", s.handleCreateBackup))

	// 9. Realtime Collaborative WebSocket
	s.mux.HandleFunc("GET /ws/v1/projects/{projectId}", s.handleProjectWS)

	// 10. Embedded SPA Frontend with History Fallback
	s.mux.HandleFunc("/", s.handleSPA)
}

type authedHandler func(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext)

func (s *Server) requireAuth(scope string, next authedHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rc, err := s.deps.Auth.AuthenticateHTTP(r, false)
		if err != nil {
			errs.WriteError(w, r, err)
			return
		}
		if scope != "" && rc.IsKeyOrAgent() && !keySatisfiesRouteScope(rc, scope) {
			errs.WriteError(w, r, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "MISSING_KEY_SCOPE", "API 密钥缺少所需权限: "+scope))
			return
		}
		r = r.WithContext(reqctx.WithContext(r.Context(), rc))
		next(w, r, rc)
	}
}

func keySatisfiesRouteScope(rc reqctx.RequestContext, scope string) bool {
	if rc.HasScope(scope) {
		return true
	}
	if scope == "comment:write" || scope == "timesheet:write" {
		return rc.HasScope("task:write")
	}
	return false
}

func (s *Server) setSessionCookies(w http.ResponseWriter, r *http.Request, token string) {
	auth.SetHostCookie(w, r, auth.SessionCookieName, token, 7*86400)
	auth.SetHostCookie(w, r, auth.LoggedOutCookieName, "", -1)
}

func (s *Server) handleRegister(w http.ResponseWriter, r *http.Request) {
	clientIP := extractClientIP(r.RemoteAddr)
	if ok, retrySec := s.deps.Governance.Limiter.AllowTokenBucket("auth_register:"+clientIP, 10.0, 10.0, 1.0); !ok {
		s.deps.Governance.Metrics.IncRateLimited("auth_register")
		w.Header().Set("Retry-After", strconv.Itoa(retrySec))
		errs.WriteError(w, r, errs.NewRetryable("PHG_GOV_RATE_LIMITED", http.StatusTooManyRequests, "REGISTER_RATE_LIMITED", "注册请求过于频繁，请稍后重试"))
		return
	}
	var body struct {
		Email         string `json:"email"`
		Password      string `json:"password"`
		DisplayName   string `json:"displayName"`
		WorkspaceName string `json:"workspaceName"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	sess, err := s.deps.Auth.Register(r.Context(), body.Email, body.Password, body.DisplayName, body.WorkspaceName, clientIP, r.Header.Get("X-Request-Id"))
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	_, _ = s.deps.Project.EnsureTenantCalendars(r.Context(), sess.TenantID)
	if sess.AccessToken != "" {
		s.setSessionCookies(w, r, sess.AccessToken)
	}
	errs.WriteSuccess(w, r, http.StatusCreated, sess)
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	clientIP := extractClientIP(r.RemoteAddr)
	cleanEmail := strings.ToLower(strings.TrimSpace(body.Email))
	ipKey := "login_ip:" + clientIP
	emailKey := "login_email:" + cleanEmail
	if locked, retrySec := s.deps.Governance.Limiter.CheckLocked(ipKey); locked {
		s.deps.Governance.Metrics.IncRateLimited("auth_login")
		w.Header().Set("Retry-After", strconv.Itoa(retrySec))
		errs.WriteError(w, r, errs.NewRetryable("PHG_GOV_RATE_LIMITED", http.StatusTooManyRequests, "LOGIN_LOCKED", "登录失败次数过多，请稍后重试"))
		return
	}
	if cleanEmail != "" {
		if locked, retrySec := s.deps.Governance.Limiter.CheckLocked(emailKey); locked {
			s.deps.Governance.Metrics.IncRateLimited("auth_login")
			w.Header().Set("Retry-After", strconv.Itoa(retrySec))
			errs.WriteError(w, r, errs.NewRetryable("PHG_GOV_RATE_LIMITED", http.StatusTooManyRequests, "LOGIN_LOCKED", "该账号登录失败次数过多，请稍后重试"))
			return
		}
	}
	sess, err := s.deps.Auth.Login(r.Context(), body.Email, body.Password)
	if err != nil {
		s.deps.Governance.Limiter.RecordAuthOutcome(ipKey, false, 30)
		if cleanEmail != "" {
			s.deps.Governance.Limiter.RecordAuthOutcome(emailKey, false, 30)
		}
		errs.WriteError(w, r, err)
		return
	}
	s.deps.Governance.Limiter.RecordAuthOutcome(ipKey, true, 30)
	if cleanEmail != "" {
		s.deps.Governance.Limiter.RecordAuthOutcome(emailKey, true, 30)
	}
	if sess.AccessToken != "" {
		s.setSessionCookies(w, r, sess.AccessToken)
	}
	errs.WriteSuccess(w, r, http.StatusOK, sess)
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	auth.SetHostCookie(w, r, auth.SessionCookieName, "", -1)
	auth.SetHostCookie(w, r, auth.LoggedOutCookieName, "1", 86400)
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"loggedOut": true})
}

func (s *Server) handleBindTokeny(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	var body struct {
		ExternalSub string `json:"externalSub"`
		TokenyOrgID string `json:"tokenyOrgId"`
	}
	_ = decodeJSON(w, r, &body)
	sess, err := s.deps.Auth.BindTokenyAccount(r.Context(), rc, body.ExternalSub, body.TokenyOrgID)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, sess)
}

func (s *Server) handleGetMe(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	sess, err := s.deps.Auth.GetMe(r.Context(), rc)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, sess)
}

func (s *Server) handleMintConfirmToken(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	var body struct {
		Action     string `json:"action"`
		TargetID   string `json:"targetId"`
		ParamsHash string `json:"paramsHash"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	tok, exp, err := s.deps.Auth.MintConfirmToken(r.Context(), rc, body.Action, body.TargetID, body.ParamsHash)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"confirmToken": tok, "expiresAtMs": exp})
}

func (s *Server) handleListWorkspaceMembers(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	members, err := s.deps.Auth.ListWorkspaceMembersForRC(r.Context(), rc, r.PathValue("workspaceId"))
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"members": members})
}

func (s *Server) handleUpdateWorkspaceMember(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	var body struct {
		UserID string `json:"userId"`
		Role   string `json:"role"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	if err := s.deps.Auth.UpdateWorkspaceMemberRole(r.Context(), rc, r.PathValue("workspaceId"), body.UserID, body.Role); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"updated": true})
}

func (s *Server) handleInviteWorkspaceMember(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	if ok, retrySec := s.deps.Governance.Limiter.AllowTokenBucket("ws_invite:"+rc.TenantID+":"+rc.ActorID, 15.0, 5.0, 1.0); !ok {
		s.deps.Governance.Metrics.IncRateLimited("workspace_invite")
		w.Header().Set("Retry-After", strconv.Itoa(retrySec))
		errs.WriteError(w, r, errs.NewRetryable("PHG_GOV_RATE_LIMITED", http.StatusTooManyRequests, "INVITE_RATE_LIMITED", "成员邀请过于频繁，请稍后重试"))
		return
	}
	var body struct {
		Email       string `json:"email"`
		DisplayName string `json:"displayName"`
		Role        string `json:"role"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	member, err := s.deps.Auth.InviteWorkspaceMember(r.Context(), rc, r.PathValue("workspaceId"), body.Email, body.DisplayName, body.Role)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusCreated, member)
}

func (s *Server) handleGetBYOKSettings(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	dto, err := s.deps.AI.GetWorkspaceBYOKSettings(r.Context(), rc, r.PathValue("workspaceId"))
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, dto)
}

func (s *Server) handleSaveBYOKSettings(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	var body struct {
		Provider string `json:"provider"`
		BaseURL  string `json:"baseUrl"`
		Model    string `json:"model"`
		APIKey   string `json:"apiKey"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	dto, err := s.deps.AI.SaveWorkspaceBYOKSettings(r.Context(), rc, r.PathValue("workspaceId"), body.Provider, body.BaseURL, body.Model, body.APIKey)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, dto)
}

func (s *Server) handleWorkspaceMCPConfig(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	var body struct {
		ProjectID     string `json:"projectId"`
		ExpiresInDays int    `json:"expiresInDays"`
	}
	_ = decodeJSON(w, r, &body)
	dto, err := s.deps.Auth.MintProjectMCPQuickKey(r.Context(), rc, body.ProjectID, body.ExpiresInDays)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusCreated, dto)
}

func (s *Server) handleProjectMCPQuickKey(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	var body struct {
		ExpiresInDays int `json:"expiresInDays"`
	}
	_ = decodeJSON(w, r, &body)
	dto, err := s.deps.Auth.MintProjectMCPQuickKey(r.Context(), rc, r.PathValue("projectId"), body.ExpiresInDays)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusCreated, dto)
}

func (s *Server) handleListAPIKeys(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	keys, err := s.deps.Auth.ListAPIKeys(r.Context(), rc, r.URL.Query().Get("workspaceId"))
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"apiKeys": keys})
}

func (s *Server) handleCreateAPIKey(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	var body struct {
		WorkspaceID     string   `json:"workspaceId"`
		Name            string   `json:"name"`
		Scopes          []string `json:"scopes"`
		AllowedProjects []string `json:"allowedProjects"`
		ExpiresInDays   int      `json:"expiresInDays"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	wsID := body.WorkspaceID
	if wsID == "" {
		wsID = rc.BoundWorkspace
	}
	dto, err := s.deps.Auth.CreateAPIKey(r.Context(), rc, wsID, body.Name, body.Scopes, body.AllowedProjects, body.ExpiresInDays)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusCreated, dto)
}

func (s *Server) handleRevokeAPIKey(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	if err := s.deps.Auth.RevokeAPIKey(r.Context(), rc, r.PathValue("keyId")); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"revoked": true})
}

func (s *Server) handleListProjects(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	list, err := s.deps.Project.ListProjects(r.Context(), rc, r.PathValue("workspaceId"), r.URL.Query().Get("status"))
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	filtered := make([]project.ProjectDTO, 0, len(list))
	for _, p := range list {
		if rc.IsProjectAllowed(p.ID) {
			filtered = append(filtered, p)
		}
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"projects": filtered})
}

func (s *Server) handleCreateProject(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	var body struct {
		Code                   string `json:"code"`
		Name                   string `json:"name"`
		Description            string `json:"description"`
		CalendarID             string `json:"calendarId"`
		AnchorStartDate        string `json:"anchorStartDate"`
		AnchorStartHalf        string `json:"anchorStartHalf"`
		TemplateID             string `json:"templateId"`
		FolderID               string `json:"folderId"`
		StartImmediately       bool   `json:"startImmediately"`
		CaptureInitialBaseline bool   `json:"captureInitialBaseline"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	dto, err := s.deps.Project.CreateProject(r.Context(), rc, project.CreateProjectCmd{
		WorkspaceID:            r.PathValue("workspaceId"),
		Code:                   body.Code,
		Name:                   body.Name,
		Description:            body.Description,
		CalendarID:             body.CalendarID,
		AnchorStartDate:        body.AnchorStartDate,
		AnchorStartHalf:        body.AnchorStartHalf,
		TemplateID:             body.TemplateID,
		FolderID:               body.FolderID,
		StartImmediately:       body.StartImmediately,
		CaptureInitialBaseline: body.CaptureInitialBaseline,
		IdempotencyKey:         r.Header.Get("X-PhaseGrid-Idempotency-Key"),
	})
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusCreated, map[string]any{"project": dto})
}

func (s *Server) handleGetProject(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "project:read"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	dto, err := s.deps.Project.GetProject(r.Context(), rc, pid)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, dto)
}

func (s *Server) handleUpdateProject(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "project:write"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	var body struct {
		BaseRev                 *int64  `json:"baseRev"`
		Code                    *string `json:"code"`
		Name                    *string `json:"name"`
		Description             *string `json:"description"`
		CalendarID              *string `json:"calendarId"`
		DefaultView             *string `json:"defaultView"`
		WarnOverloadPct         *int    `json:"warnOverloadPct"`
		FolderID                *string `json:"folderId"`
		Status                  *string `json:"status"`
		ForceCompleteUnfinished bool    `json:"forceCompleteUnfinished"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	var dto *project.ProjectDTO
	var err error
	hasMetaPatch := body.Code != nil || body.Name != nil || body.Description != nil || body.CalendarID != nil || body.DefaultView != nil || body.WarnOverloadPct != nil || body.FolderID != nil
	baseRev := body.BaseRev

	// If status is explicitly reopening to active/planning/on_hold alongside metadata edits, transition status FIRST so archived/completed unlock cleanly (P1-9).
	statusChanged := false
	statusFirst := body.Status != nil && (*body.Status == project.ProjectActive || *body.Status == project.ProjectPlanning || *body.Status == project.ProjectOnHold)
	if statusFirst {
		dto, err = s.deps.Project.TransitionProjectStatus(r.Context(), rc, project.TransitionProjectCmd{
			ProjectID:               pid,
			BaseRev:                 baseRev,
			TargetStatus:            *body.Status,
			ForceCompleteUnfinished: body.ForceCompleteUnfinished,
		})
		if err != nil {
			errs.WriteError(w, r, err)
			return
		}
		statusChanged = true
		if baseRev != nil {
			nextRev := dto.Rev
			baseRev = &nextRev
		}
	}
	if hasMetaPatch {
		uDto, uErr := s.deps.Project.UpdateProject(r.Context(), rc, project.UpdateProjectCmd{
			ProjectID:       pid,
			BaseRev:         baseRev,
			Code:            body.Code,
			Name:            body.Name,
			Description:     body.Description,
			CalendarID:      body.CalendarID,
			DefaultView:     body.DefaultView,
			WarnOverloadPct: body.WarnOverloadPct,
			FolderID:        body.FolderID,
		})
		if uErr != nil {
			if statusChanged && dto != nil && s.deps.Collab != nil {
				writable := dto.Status != project.ProjectArchived && dto.Status != project.ProjectCompleted
				s.deps.Collab.UpdateProjectWritable(rc.TenantID, pid, writable, dto.Status)
			}
			errs.WriteError(w, r, uErr)
			return
		}
		dto = uDto
		if baseRev != nil {
			nextRev := dto.Rev
			baseRev = &nextRev
		}
	}
	if body.Status != nil && !statusFirst {
		dto, err = s.deps.Project.TransitionProjectStatus(r.Context(), rc, project.TransitionProjectCmd{
			ProjectID:               pid,
			BaseRev:                 baseRev,
			TargetStatus:            *body.Status,
			ForceCompleteUnfinished: body.ForceCompleteUnfinished,
		})
		if err != nil {
			writeGatedError(w, r, err)
			return
		}
		statusChanged = true
	}
	if dto == nil {
		dto, err = s.deps.Project.GetProject(r.Context(), rc, pid)
		if err != nil {
			errs.WriteError(w, r, err)
			return
		}
	} else if s.deps.Collab != nil {
		if statusChanged {
			writable := dto.Status != project.ProjectArchived && dto.Status != project.ProjectCompleted
			s.deps.Collab.UpdateProjectWritable(rc.TenantID, pid, writable, dto.Status)
		}
		cause := "project.update"
		if body.CalendarID != nil {
			cause = "calendar.updated"
		}
		s.deps.Collab.BroadcastExternalMutation(rc.TenantID, pid, cause, dto.Rev)
	}
	errs.WriteSuccess(w, r, http.StatusOK, dto)
}

func (s *Server) handleDeleteProject(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "project:write"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	if err := s.deps.Project.DeleteProject(r.Context(), rc, pid, r.Header.Get("X-PhaseGrid-Confirm-Token")); err != nil {
		writeGatedError(w, r, err)
		return
	}
	s.deps.Collab.EvictProjectRoom(rc.TenantID, pid)
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"deleted": true})
}

func (s *Server) handleGetSnapshot(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	_, role, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "project:read")
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	includeBaseline := r.URL.Query().Get("includeBaseline")
	snap, notModified, err := s.deps.Project.GetCompactSnapshot(r.Context(), rc, pid, project.SnapshotOpts{
		IncludeBaseline: includeBaseline,
		IfNoneMatch:     r.Header.Get("If-None-Match"),
	})
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	if notModified {
		if inm := strings.TrimSpace(r.Header.Get("If-None-Match")); inm != "" {
			w.Header().Set("ETag", inm)
		}
		if role != "" {
			w.Header().Set("X-PhaseGrid-Project-Role", role)
		}
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("ETag", snap.ETagForBaseline(includeBaseline))
	if role != "" {
		w.Header().Set("X-PhaseGrid-Project-Role", role)
	}
	errs.WriteSuccess(w, r, http.StatusOK, struct {
		*project.CompactSnapshot
		MyRole string `json:"myRole,omitempty"`
	}{
		CompactSnapshot: snap,
		MyRole:          role,
	})
}

func (s *Server) handleUpdateWBSTableConfig(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "task:write"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	var body project.WBSTableConfig
	if err := decodeJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	updated, newRev, err := s.deps.Project.UpdateWBSTableConfig(r.Context(), rc, pid, body)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	if s.deps.Collab != nil {
		s.deps.Collab.BroadcastExternalMutation(rc.TenantID, pid, "wbs.table_config.updated", newRev)
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{
		"wbsTable": updated,
		"rev":      newRev,
	})
}

func (s *Server) handleUpdateTaskCustomFields(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	tid := r.PathValue("taskId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "task:write"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	var body struct {
		Values map[string]string `json:"values"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	row, newRev, err := s.deps.Project.UpdateTaskCustomFields(r.Context(), rc, pid, tid, body.Values)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	if s.deps.Collab != nil {
		s.deps.Collab.BroadcastExternalMutationWithScope(rc.TenantID, pid, "task.custom_fields.updated", newRev, []string{tid}, false)
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{
		"taskId": tid,
		"values": row,
		"rev":    newRev,
	})
}

func (s *Server) handleCreateMilestone(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "task:write"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	var body struct {
		Name            string                    `json:"name"`
		Description     string                    `json:"description"`
		TargetSlot      int                       `json:"targetSlot"`
		OwnerID         *string                   `json:"ownerId"`
		DeliverableURLs []project.DeliverableLink `json:"deliverableUrls"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	mls, err := s.deps.Project.CreateMilestone(r.Context(), rc, project.CreateMilestoneCmd{
		ProjectID:       pid,
		Name:            body.Name,
		Description:     body.Description,
		TargetSlot:      body.TargetSlot,
		OwnerID:         body.OwnerID,
		DeliverableURLs: body.DeliverableURLs,
	})
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	if prj, gErr := s.deps.Project.GetProject(r.Context(), rc, pid); gErr == nil {
		s.deps.Collab.BroadcastExternalMutation(rc.TenantID, pid, "milestone.create", prj.Rev)
	}
	errs.WriteSuccess(w, r, http.StatusCreated, mls)
}

func (s *Server) handleUpdateMilestone(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "task:write"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	var body struct {
		Name            *string                    `json:"name"`
		Description     *string                    `json:"description"`
		TargetSlot      *int                       `json:"targetSlot"`
		Status          *string                    `json:"status"`
		OwnerID         *string                    `json:"ownerId"`
		DeliverableURLs *[]project.DeliverableLink `json:"deliverableUrls"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	mls, err := s.deps.Project.UpdateMilestone(r.Context(), rc, project.UpdateMilestoneCmd{
		ProjectID:       pid,
		MilestoneID:     r.PathValue("milestoneId"),
		Name:            body.Name,
		Description:     body.Description,
		TargetSlot:      body.TargetSlot,
		Status:          body.Status,
		OwnerID:         body.OwnerID,
		DeliverableURLs: body.DeliverableURLs,
	})
	if err != nil {
		writeGatedError(w, r, err)
		return
	}
	if prj, gErr := s.deps.Project.GetProject(r.Context(), rc, pid); gErr == nil {
		s.deps.Collab.BroadcastExternalMutation(rc.TenantID, pid, "milestone.update", prj.Rev)
	}
	errs.WriteSuccess(w, r, http.StatusOK, mls)
}

func (s *Server) handleDeleteMilestone(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "task:write"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	if err := s.deps.Project.DeleteMilestone(r.Context(), rc, pid, r.PathValue("milestoneId")); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	if prj, gErr := s.deps.Project.GetProject(r.Context(), rc, pid); gErr == nil {
		s.deps.Collab.BroadcastExternalMutation(rc.TenantID, pid, "milestone.delete", prj.Rev)
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"deleted": true})
}

func (s *Server) handleCreateTask(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "task:write"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	var body struct {
		ParentTaskID        *string                   `json:"parentTaskId"`
		MilestoneID         *string                   `json:"milestoneId"`
		AfterTaskID         string                    `json:"afterTaskId"`
		BeforeTaskID        string                    `json:"beforeTaskId"`
		Title               string                    `json:"title"`
		Description         string                    `json:"description"`
		InternalNote        string                    `json:"internalNote"`
		Status              string                    `json:"status"`
		Priority            string                    `json:"priority"`
		AssigneeID          *string                   `json:"assigneeId"`
		AllocationPct       int                       `json:"allocationPct"`
		DurationHalfDays    *int                      `json:"durationHalfDays"`
		ConstraintStartSlot *int                      `json:"constraintStartSlot"`
		ProgressPct         *int                      `json:"progressPct"`
		DeliverableURLs     []project.DeliverableLink `json:"deliverableUrls"`
		ItemType            string                    `json:"itemType"`
		ActualStartSlot     *int                      `json:"actualStartSlot"`
		ActualEndSlot       *int                      `json:"actualEndSlot"`
		PlannedHoursTenths  *int                      `json:"plannedHoursOverrideTenths"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	delta, err := s.deps.Project.CreateTask(r.Context(), rc, project.CreateTaskCmd{
		ProjectID:           pid,
		ParentTaskID:        normalizeEmptyStringPtr(body.ParentTaskID),
		MilestoneID:         normalizeEmptyStringPtr(body.MilestoneID),
		AfterTaskID:         body.AfterTaskID,
		BeforeTaskID:        body.BeforeTaskID,
		Title:               body.Title,
		Description:         body.Description,
		InternalNote:        body.InternalNote,
		Status:              body.Status,
		Priority:            body.Priority,
		AssigneeID:          normalizeEmptyStringPtr(body.AssigneeID),
		AllocationPct:       body.AllocationPct,
		DurationHalfDays:    body.DurationHalfDays,
		ConstraintStartSlot: body.ConstraintStartSlot,
		ProgressPct:         body.ProgressPct,
		DeliverableURLs:     body.DeliverableURLs,
		IdempotencyKey:      r.Header.Get("X-PhaseGrid-Idempotency-Key"),
		ItemType:            body.ItemType,
		ActualStartSlot:     body.ActualStartSlot,
		ActualEndSlot:       body.ActualEndSlot,
		// JSON field name kept explicit: values are tenths of an hour (125 = 12.5 h).
		PlannedHoursOverrideTenths: body.PlannedHoursTenths,
	})
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	s.deps.Collab.BroadcastExternalMutation(rc.TenantID, pid, "task.create", delta.NewRev)
	errs.WriteSuccess(w, r, http.StatusCreated, delta)
}

func (s *Server) handleGetTask(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	tid := r.PathValue("taskId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "task:read"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	task, err := s.deps.Project.GetTask(r.Context(), rc, pid, tid)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, task)
}

func (s *Server) handleListMyTasks(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	wsID := r.PathValue("workspaceId")
	scope := r.URL.Query().Get("scope")
	tasks, err := s.deps.Project.ListWorkspaceMyTasks(r.Context(), rc, wsID, scope)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"tasks": tasks})
}

func (s *Server) handleListTaskActivity(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	tid := r.PathValue("taskId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "task:read"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	items, err := s.deps.Project.ListTaskActivity(r.Context(), rc, pid, tid)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleAddTaskComment(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	tid := r.PathValue("taskId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "comment:write"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	if ok, retrySec := s.deps.Governance.Limiter.AllowTokenBucket("task_comment:"+rc.TenantID+":"+rc.ActorID, 30.0, 10.0, 1.0); !ok {
		s.deps.Governance.Metrics.IncRateLimited("task_comment")
		w.Header().Set("Retry-After", strconv.Itoa(retrySec))
		errs.WriteError(w, r, errs.NewRetryable("PHG_GOV_RATE_LIMITED", http.StatusTooManyRequests, "COMMENT_RATE_LIMITED", "发布进展动态过于频繁，请稍后重试"))
		return
	}
	var body struct {
		Text string `json:"text"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	item, err := s.deps.Project.AddTaskComment(r.Context(), rc, pid, tid, body.Text)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusCreated, item)
}

func (s *Server) handleUpdateTask(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	tid := r.PathValue("taskId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "task:write"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	var raw map[string]json.RawMessage
	if err := decodeJSON(w, r, &raw); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	var baseRev *int64
	if v, ok := raw["baseRev"]; ok {
		var rev int64
		if json.Unmarshal(v, &rev) == nil && rev > 0 {
			baseRev = &rev
		}
	}
	// Snapshot prior task fields before mutation so REST edits participate in the unified Ctrl+Z undo stack.
	beforeTask, beforeErr := s.deps.Project.GetTask(r.Context(), rc, pid, tid)

	// Handle optional status transition first if present
	var latestDelta *project.MutationDelta
	statusTransitioned := false
	transitionedToStatus := ""
	if stRaw, hasSt := raw["status"]; hasSt {
		var targetSt string
		_ = json.Unmarshal(stRaw, &targetSt)
		var pctPtr *int
		if pRaw, hasP := raw["progressPct"]; hasP {
			var p int
			if json.Unmarshal(pRaw, &p) == nil {
				pctPtr = &p
			}
		}
		var blockedReason string
		if bRaw, hasB := raw["blockedReason"]; hasB {
			_ = json.Unmarshal(bRaw, &blockedReason)
		}
		if beforeErr != nil {
			errs.WriteError(w, r, beforeErr)
			return
		}
		cur := beforeTask
		if targetSt != "" && targetSt != cur.Status {
			d, tErr := s.deps.Project.TransitionTaskStatus(r.Context(), rc, project.TransitionTaskCmd{
				ProjectID:     pid,
				TaskID:        tid,
				BaseRev:       baseRev,
				TargetStatus:  targetSt,
				ProgressPct:   pctPtr,
				BlockedReason: blockedReason,
			})
			if tErr != nil {
				errs.WriteError(w, r, tErr)
				return
			}
			latestDelta = d
			statusTransitioned = true
			transitionedToStatus = targetSt
			// If baseRev was supplied, advance it for the subsequent field patch in the same request.
			if baseRev != nil {
				nextRev := d.NewRev
				baseRev = &nextRev
			}
		}
	}

	var cmd project.UpdateTaskCmd
	cmd.ProjectID = pid
	cmd.TaskID = tid
	cmd.BaseRev = baseRev
	hasFieldPatch := false

	if v, ok := raw["title"]; ok {
		var sVal string
		if json.Unmarshal(v, &sVal) == nil {
			cmd.Title = &sVal
			hasFieldPatch = true
		}
	}
	if v, ok := raw["description"]; ok {
		var sVal string
		if json.Unmarshal(v, &sVal) == nil {
			cmd.Description = &sVal
			hasFieldPatch = true
		}
	}
	if v, ok := raw["internalNote"]; ok {
		var sVal string
		if json.Unmarshal(v, &sVal) == nil {
			cmd.InternalNote = &sVal
			hasFieldPatch = true
		}
	}
	// Do NOT re-write blockedReason in Tx2 when status transition already handled it (or left blocked)!
	if v, ok := raw["blockedReason"]; ok && !statusTransitioned {
		var sVal string
		if json.Unmarshal(v, &sVal) == nil {
			cmd.BlockedReason = &sVal
			hasFieldPatch = true
		}
	} else if statusTransitioned && transitionedToStatus == "" {
		// unreachable guard
	}
	if v, ok := raw["priority"]; ok {
		var sVal string
		if json.Unmarshal(v, &sVal) == nil {
			cmd.Priority = &sVal
			hasFieldPatch = true
		}
	}
	if v, ok := raw["allocationPct"]; ok {
		var iVal int
		if json.Unmarshal(v, &iVal) == nil {
			cmd.AllocationPct = &iVal
			hasFieldPatch = true
		}
	}
	if v, ok := raw["durationHalfDays"]; ok {
		var iVal int
		if json.Unmarshal(v, &iVal) == nil {
			cmd.DurationHalfDays = &iVal
			hasFieldPatch = true
		}
	}
	if v, ok := raw["constraintStartSlot"]; ok {
		var iVal int
		if json.Unmarshal(v, &iVal) == nil {
			cmd.ConstraintStartSlot = &iVal
			hasFieldPatch = true
		}
	}
	if v, ok := raw["progressPct"]; ok && latestDelta == nil {
		var iVal int
		if json.Unmarshal(v, &iVal) == nil {
			cmd.ProgressPct = &iVal
			hasFieldPatch = true
		}
	}
	if v, ok := raw["assigneeId"]; ok {
		var sVal string
		_ = json.Unmarshal(v, &sVal)
		p := normalizeEmptyStringPtr(&sVal)
		cmd.AssigneeID = &p
		hasFieldPatch = true
	}
	if v, ok := raw["milestoneId"]; ok {
		var sVal string
		_ = json.Unmarshal(v, &sVal)
		p := normalizeEmptyStringPtr(&sVal)
		cmd.MilestoneID = &p
		hasFieldPatch = true
	}
	if v, ok := raw["deliverableUrls"]; ok {
		var links []project.DeliverableLink
		if err := json.Unmarshal(v, &links); err != nil {
			errs.WriteError(w, r, errs.New("PHG_PRJ_INVALID_INPUT", http.StatusBadRequest, "INVALID_DELIVERABLE_URLS", "交付物链接格式错误"))
			return
		}
		cmd.DeliverableURLs = &links
		hasFieldPatch = true
	}
	if v, ok := raw["itemType"]; ok {
		var sVal string
		if json.Unmarshal(v, &sVal) == nil {
			cmd.ItemType = &sVal
			hasFieldPatch = true
		}
	}
	// Nullable ints: JSON null clears the value, a number sets it.
	for key, dst := range map[string]***int{
		"actualStartSlot":            &cmd.ActualStartSlot,
		"actualEndSlot":              &cmd.ActualEndSlot,
		"plannedHoursOverrideTenths": &cmd.PlannedHoursOverrideTenths,
	} {
		v, ok := raw[key]
		if !ok {
			continue
		}
		var iVal *int
		if err := json.Unmarshal(v, &iVal); err != nil {
			errs.WriteError(w, r, errs.New("PHG_PRJ_INVALID_INPUT", http.StatusBadRequest, "INVALID_FIELD_TYPE", "字段 "+key+" 须为整数或 null"))
			return
		}
		*dst = &iVal
		hasFieldPatch = true
	}
	if v, ok := raw["collaborators"]; ok {
		var list []project.TaskCollaborator
		if err := json.Unmarshal(v, &list); err != nil {
			errs.WriteError(w, r, errs.New("PHG_PRJ_INVALID_INPUT", http.StatusBadRequest, "INVALID_COLLABORATORS", "协作者列表格式错误"))
			return
		}
		cmd.Collaborators = &list
		hasFieldPatch = true
	}

	if hasFieldPatch {
		d, err := s.deps.Project.UpdateTask(r.Context(), rc, cmd)
		if err != nil {
			errs.WriteError(w, r, err)
			return
		}
		latestDelta = d
	}
	if latestDelta == nil {
		errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"unchanged": true})
		return
	}
	if s.deps.Collab != nil {
		if beforeTask != nil {
			var afterTask *project.Task
			if cmd.ProgressPct != nil && !statusTransitioned {
				afterTask, _ = s.deps.Project.GetTask(r.Context(), rc, pid, tid)
			}
			if undoStep := buildRESTTaskUndoStep(beforeTask, afterTask, statusTransitioned, hasFieldPatch, cmd, latestDelta.NewRev); undoStep != nil {
				s.deps.Collab.RecordExternalUndo(rc.TenantID, pid, rc.ActorID, *undoStep)
			}
		}
		s.deps.Collab.BroadcastExternalMutationForActor(rc.TenantID, pid, "task.update", latestDelta.NewRev, rc.ActorID, []string{tid}, false)
	}
	errs.WriteSuccess(w, r, http.StatusOK, latestDelta)
}

func buildRESTTaskUndoStep(
	before *project.Task,
	after *project.Task,
	statusTransitioned bool,
	hasFieldPatch bool,
	cmd project.UpdateTaskCmd,
	newRev int64,
) *collab.ExternalUndoStep {
	if before == nil {
		return nil
	}
	tid := before.ID
	var steps []collab.ExternalUndoStep
	if statusTransitioned {
		steps = append(steps, collab.ExternalUndoStep{
			Kind:              "status",
			TaskID:            tid,
			EntityIDs:         []string{tid},
			AppliedAtRev:      newRev,
			PrevStatus:        before.Status,
			PrevProgress:      before.ProgressPct,
			PrevBlockedReason: before.BlockedReason,
			PrevActualStart:   before.ActualStartSlot,
			PrevActualEnd:     before.ActualEndSlot,
		})
	}
	if hasFieldPatch {
		patch := &collab.TaskUpdateUndoPatch{}
		anyField := false
		if cmd.Title != nil {
			v := before.Title
			patch.Title = &v
			anyField = true
		}
		if cmd.Description != nil {
			v := before.Description
			patch.Description = &v
			anyField = true
		}
		if cmd.InternalNote != nil {
			v := before.InternalNote
			patch.InternalNote = &v
			anyField = true
		}
		if cmd.BlockedReason != nil {
			v := before.BlockedReason
			patch.BlockedReason = &v
			anyField = true
		}
		if cmd.Priority != nil {
			v := before.Priority
			patch.Priority = &v
			anyField = true
		}
		if cmd.AssigneeID != nil {
			var v *string
			if before.AssigneeID != nil {
				cp := *before.AssigneeID
				v = &cp
			}
			patch.AssigneeID = &v
			anyField = true
		}
		if cmd.MilestoneID != nil {
			var v *string
			if before.MilestoneID != nil {
				cp := *before.MilestoneID
				v = &cp
			}
			patch.MilestoneID = &v
			anyField = true
		}
		if cmd.AllocationPct != nil {
			v := before.AllocationPct
			patch.AllocationPct = &v
			anyField = true
		}
		if cmd.DurationHalfDays != nil {
			v := before.DurationHalfDays
			patch.DurationHalfDays = &v
			anyField = true
		}
		if cmd.ConstraintStartSlot != nil {
			v := before.ConstraintStartSlot
			patch.ConstraintStartSlot = &v
			anyField = true
		}
		if cmd.ProgressPct != nil {
			v := before.ProgressPct
			patch.ProgressPct = &v
			if after != nil && after.Status != before.Status {
				patch.PrevStatus = before.Status
				var as, ae *int
				if before.ActualStartSlot != nil {
					cp := *before.ActualStartSlot
					as = &cp
				}
				if before.ActualEndSlot != nil {
					cp := *before.ActualEndSlot
					ae = &cp
				}
				patch.ActualStartSlot = &as
				patch.ActualEndSlot = &ae
			}
			anyField = true
		}
		if cmd.ItemType != nil {
			v := before.ItemType
			patch.ItemType = &v
			anyField = true
		}
		if cmd.ActualStartSlot != nil {
			var v *int
			if before.ActualStartSlot != nil {
				cp := *before.ActualStartSlot
				v = &cp
			}
			patch.ActualStartSlot = &v
			anyField = true
		}
		if cmd.ActualEndSlot != nil {
			var v *int
			if before.ActualEndSlot != nil {
				cp := *before.ActualEndSlot
				v = &cp
			}
			patch.ActualEndSlot = &v
			anyField = true
		}
		if cmd.PlannedHoursOverrideTenths != nil {
			var v *int
			if before.PlannedHoursOverrideTenths != nil {
				cp := *before.PlannedHoursOverrideTenths
				v = &cp
			}
			patch.PlannedHoursTenths = &v
			anyField = true
		}
		if anyField {
			steps = append(steps, collab.ExternalUndoStep{
				Kind:         "task.update",
				TaskID:       tid,
				EntityIDs:    []string{tid},
				AppliedAtRev: newRev,
				UpdatePatch:  patch,
			})
		}
	}
	if len(steps) == 0 {
		return nil
	}
	if len(steps) == 1 {
		steps[0].CauseOp = "task.update"
		steps[0].SkipNotify = true
		return &steps[0]
	}
	return &collab.ExternalUndoStep{
		Kind:         "compound",
		TaskID:       tid,
		EntityIDs:    []string{tid},
		AppliedAtRev: newRev,
		CauseOp:      "task.update",
		SkipNotify:   true,
		SubSteps:     steps,
	}
}

func (s *Server) handleDeleteTask(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "task:write"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	delta, err := s.deps.Project.DeleteTasks(r.Context(), rc, project.DeleteTasksCmd{
		ProjectID:    pid,
		TaskIDs:      []string{r.PathValue("taskId")},
		ConfirmToken: r.Header.Get("X-PhaseGrid-Confirm-Token"),
	})
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	if s.deps.Collab != nil {
		s.deps.Collab.BroadcastExternalMutationWithScope(rc.TenantID, pid, "task.delete", delta.NewRev, delta.DeletedTaskIDs, false)
	}
	errs.WriteSuccess(w, r, http.StatusOK, delta)
}

func (s *Server) handleRescheduleTask(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "task:write"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	var body struct {
		BaseRev             *int64 `json:"baseRev"`
		ConstraintStartSlot int    `json:"constraintStartSlot"`
		DurationHalfDays    *int   `json:"durationHalfDays"`
		DryRun              bool   `json:"dryRun"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	tid := r.PathValue("taskId")
	delta, err := s.deps.Project.RescheduleTask(r.Context(), rc, project.RescheduleTaskCmd{
		ProjectID:           pid,
		TaskID:              tid,
		BaseRev:             body.BaseRev,
		ConstraintStartSlot: body.ConstraintStartSlot,
		DurationHalfDays:    body.DurationHalfDays,
		DryRun:              body.DryRun,
	})
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	if !body.DryRun && s.deps.Collab != nil {
		s.deps.Collab.BroadcastExternalMutationWithScope(rc.TenantID, pid, "task.reschedule", delta.NewRev, []string{tid}, false)
	}
	errs.WriteSuccess(w, r, http.StatusOK, delta)
}

func (s *Server) handleMoveTask(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "task:write"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	var body struct {
		BaseRev         *int64  `json:"baseRev"`
		Mode            string  `json:"mode"`
		NewParentTaskID *string `json:"newParentTaskId"`
		TargetParentID  *string `json:"targetParentId"`
		TargetStatus    string  `json:"targetStatus"`
		AfterTaskID     string  `json:"afterTaskId"`
		BeforeTaskID    string  `json:"beforeTaskId"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	parentPtr := body.NewParentTaskID
	if parentPtr == nil && body.TargetParentID != nil {
		parentPtr = body.TargetParentID
	}
	tid := r.PathValue("taskId")
	delta, err := s.deps.Project.MoveTask(r.Context(), rc, project.MoveTaskCmd{
		ProjectID:       pid,
		TaskID:          tid,
		BaseRev:         body.BaseRev,
		Mode:            body.Mode,
		NewParentTaskID: normalizeEmptyStringPtr(parentPtr),
		TargetStatus:    body.TargetStatus,
		AfterTaskID:     body.AfterTaskID,
		BeforeTaskID:    body.BeforeTaskID,
	})
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	if s.deps.Collab != nil {
		s.deps.Collab.BroadcastExternalMutationWithScope(rc.TenantID, pid, "task.move", delta.NewRev, []string{tid}, false)
	}
	errs.WriteSuccess(w, r, http.StatusOK, delta)
}

func (s *Server) handleLinkDependency(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "task:write"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	var body struct {
		BaseRev     *int64 `json:"baseRev"`
		PredTaskID  string `json:"predTaskId"`
		SuccTaskID  string `json:"succTaskId"`
		DepType     string `json:"depType"`
		LagHalfDays int    `json:"lagHalfDays"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	delta, err := s.deps.Project.LinkDependency(r.Context(), rc, project.LinkDependencyCmd{
		ProjectID:   pid,
		BaseRev:     body.BaseRev,
		PredTaskID:  body.PredTaskID,
		SuccTaskID:  body.SuccTaskID,
		DepType:     cpm.DepType(body.DepType),
		LagHalfDays: body.LagHalfDays,
	})
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	if s.deps.Collab != nil {
		s.deps.Collab.BroadcastExternalMutationWithScope(rc.TenantID, pid, "dependency.link", delta.NewRev, []string{body.PredTaskID, body.SuccTaskID}, false)
	}
	errs.WriteSuccess(w, r, http.StatusCreated, delta)
}

func (s *Server) handleUpdateDependency(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "task:write"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	var body struct {
		BaseRev     *int64 `json:"baseRev"`
		DepType     string `json:"depType"`
		LagHalfDays int    `json:"lagHalfDays"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	depID := r.PathValue("depId")
	delta, err := s.deps.Project.UpdateDependency(r.Context(), rc, project.UpdateDependencyCmd{
		ProjectID:   pid,
		DepID:       depID,
		BaseRev:     body.BaseRev,
		DepType:     cpm.DepType(body.DepType),
		LagHalfDays: body.LagHalfDays,
	})
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	if s.deps.Collab != nil {
		s.deps.Collab.BroadcastExternalMutationWithScope(rc.TenantID, pid, "dependency.update", delta.NewRev, []string{depID}, false)
	}
	errs.WriteSuccess(w, r, http.StatusOK, delta)
}

func (s *Server) handleUnlinkDependency(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "task:write"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	depID := r.PathValue("depId")
	delta, err := s.deps.Project.UnlinkDependency(r.Context(), rc, pid, depID, nil)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	if s.deps.Collab != nil {
		s.deps.Collab.BroadcastExternalMutationWithScope(rc.TenantID, pid, "dependency.unlink", delta.NewRev, []string{depID}, false)
	}
	errs.WriteSuccess(w, r, http.StatusOK, delta)
}

func (s *Server) handleProjectRisks(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "project:read"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	rep, err := s.deps.Project.AuditProjectRisks(r.Context(), rc, pid, 0)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, rep)
}

func (s *Server) handleProjectWorkload(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "project:read"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	fromSlot, _ := strconv.Atoi(r.URL.Query().Get("fromSlot"))
	toSlot, _ := strconv.Atoi(r.URL.Query().Get("toSlot"))
	rep, err := s.deps.Project.ComputeWorkloadHeatmap(r.Context(), rc, pid, fromSlot, toSlot)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, rep)
}

func (s *Server) handleListBaselines(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "project:read"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	list, err := s.deps.Project.ListBaselines(r.Context(), rc, pid)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"baselines": list})
}

func (s *Server) handleCaptureBaseline(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "baseline:write"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	var body struct {
		Name        string `json:"name"`
		Note        string `json:"note"`
		SetAsActive bool   `json:"setAsActive"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	dto, err := s.deps.Project.CaptureBaseline(r.Context(), rc, project.CaptureBaselineCmd{
		ProjectID:      pid,
		Name:           body.Name,
		Note:           body.Note,
		SetAsActive:    body.SetAsActive,
		IdempotencyKey: r.Header.Get("X-PhaseGrid-Idempotency-Key"),
	})
	if err != nil {
		writeGatedError(w, r, err)
		return
	}
	if prj, gErr := s.deps.Project.GetProject(r.Context(), rc, pid); gErr == nil {
		s.deps.Collab.BroadcastExternalMutation(rc.TenantID, pid, "baseline.capture", prj.Rev)
	}
	errs.WriteSuccess(w, r, http.StatusCreated, dto)
}

func (s *Server) handleBaselineDiff(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "project:read"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	diff, err := s.deps.Project.ComputeBaselineDiff(r.Context(), rc, pid, r.PathValue("baselineId"))
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, diff)
}

func (s *Server) handleImportCSV(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "task:write"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	dryRun := r.URL.Query().Get("dryRun") == "true"
	res, err := s.deps.Project.ImportCSVStream(r.Context(), rc, pid, http.MaxBytesReader(w, r.Body, 4<<20+1024), dryRun, r.Header.Get("X-PhaseGrid-Confirm-Token"))
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	if !dryRun && res.NewRev > 0 {
		s.deps.Collab.BroadcastExternalMutation(rc.TenantID, pid, "csv.import", res.NewRev)
	}
	errs.WriteSuccess(w, r, http.StatusOK, res)
}

func (s *Server) handleExportCSV(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "export:read"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	var buf bytes.Buffer
	if err := s.deps.Project.ExportCSVStream(r.Context(), rc, pid, r.URL.Query().Get("includeInternalNote") == "true", &buf); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="phasegrid-schedule.csv"`)
	_, _ = w.Write(buf.Bytes())
}

func (s *Server) handleExportPDF(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "export:read"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	rate, burst, _ := s.deps.Governance.Quota.ExportRatePerMin(r.Context(), rc.TenantID)
	if ok, retrySec := s.deps.Governance.Limiter.AllowTokenBucket("pdf_export:"+rc.TenantID, float64(rate), float64(burst), 1.0); !ok {
		s.deps.Governance.Metrics.IncRateLimited("pdf_export")
		w.Header().Set("Retry-After", strconv.Itoa(retrySec))
		errs.WriteError(w, r, errs.NewRetryable("PHG_GOV_RATE_LIMITED", http.StatusTooManyRequests, "PDF_EXPORT_RATE_LIMITED", "PDF 导出请求过于频繁，请稍后重试"))
		return
	}
	started := time.Now()
	layout := r.URL.Query().Get("layout")
	paper := r.URL.Query().Get("paper")
	pdfBytes, _, err := s.deps.Export.RenderProjectPDF(r.Context(), rc, pid, export.PDFOptions{
		Layout:     layout,
		Paper:      paper,
		BaselineID: r.URL.Query().Get("baselineId"),
	})
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	s.deps.Governance.Metrics.PDFExportMs.Observe(time.Since(started).Milliseconds())
	safeID := pid
	if len(safeID) > 12 {
		safeID = safeID[:12]
	}
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", `attachment; filename="phasegrid-`+safeID+`.pdf"`)
	_, _ = w.Write(pdfBytes)
}

func (s *Server) handleListShareLinks(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "project:read"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	links, err := s.deps.Portal.ListShareLinks(r.Context(), rc, pid)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"shareLinks": links})
}

func (s *Server) handleCreateShareLink(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "portal:write"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	var in portal.CreateShareLinkInput
	if err := decodeJSON(w, r, &in); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	in.ProjectID = pid
	in.ConfirmToken = r.Header.Get("X-PhaseGrid-Confirm-Token")
	dto, err := s.deps.Portal.CreateShareLink(r.Context(), rc, in)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusCreated, dto)
}

func (s *Server) handleRevokeShareLink(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "portal:write"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	if err := s.deps.Portal.RevokeShareLink(r.Context(), rc, pid, r.PathValue("shareId")); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"revoked": true})
}

func setPublicPortalSecurityHeaders(w http.ResponseWriter) {
	w.Header().Set("X-Robots-Tag", "noindex, nofollow, noarchive")
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'")
}

func (s *Server) handleGetPublicPortal(w http.ResponseWriter, r *http.Request) {
	setPublicPortalSecurityHeaders(w)
	clientIP := extractClientIP(r.RemoteAddr)
	if ok, retrySec := s.deps.Governance.Limiter.AllowTokenBucket("portal_read:"+clientIP, 60.0, 60.0, 1.0); !ok {
		s.deps.Governance.Metrics.IncRateLimited("portal_read")
		w.Header().Set("Retry-After", strconv.Itoa(retrySec))
		errs.WriteError(w, r, errs.NewRetryable("PHG_GOV_RATE_LIMITED", http.StatusTooManyRequests, "PORTAL_RATE_LIMITED", "门户访问过于频繁"))
		return
	}
	sessHdr := r.Header.Get("X-PhaseGrid-Portal-Session")
	if sessHdr == "" {
		if c, err := r.Cookie("phg_portal_session"); err == nil {
			sessHdr = c.Value
		}
	}
	dto, err := s.deps.Portal.GetPublicSnapshot(r.Context(), r.PathValue("token"), sessHdr)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, dto)
}

func (s *Server) handleVerifyPublicPortal(w http.ResponseWriter, r *http.Request) {
	setPublicPortalSecurityHeaders(w)
	tok := r.PathValue("token")
	clientIP := extractClientIP(r.RemoteAddr)
	lockKey := "portal_verify:" + clientIP + ":" + sha256Short(tok)
	if locked, retrySec := s.deps.Governance.Limiter.CheckLocked(lockKey); locked {
		s.deps.Governance.Metrics.IncRateLimited("portal_verify")
		w.Header().Set("Retry-After", strconv.Itoa(retrySec))
		errs.WriteError(w, r, errs.NewRetryable("PHG_GOV_RATE_LIMITED", http.StatusTooManyRequests, "PORTAL_PASSCODE_LOCKED", "口令校验失败次数过多，请稍后重试"))
		return
	}
	var body struct {
		Passcode string `json:"passcode"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	sessTok, expMs, err := s.deps.Portal.VerifyPasscode(r.Context(), tok, body.Passcode)
	if err != nil {
		s.deps.Governance.Limiter.RecordAuthOutcome(lockKey, false, 30)
		errs.WriteError(w, r, err)
		return
	}
	s.deps.Governance.Limiter.RecordAuthOutcome(lockKey, true, 30)
	secure := r.TLS != nil || s.deps.Auth.Mode() == "saas"
	http.SetCookie(w, &http.Cookie{
		Name:     "phg_portal_session",
		Value:    sessTok,
		Path:     "/api/v1/public/portal/" + tok,
		MaxAge:   7200,
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteStrictMode,
	})
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{
		"portalSessionToken": sessTok,
		"expiresAtMs":        expMs,
	})
}

func (s *Server) handleAIPlan(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	wsID, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "task:write")
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	var in ai.PlanInput
	if err := decodeJSON(w, r, &in); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	in.ProjectID = pid
	in.WorkspaceID = wsID
	dto, err := s.deps.AI.ProposePlan(r.Context(), rc, in)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, dto)
}

func (s *Server) handleAIAuditExplain(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "project:read"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	rep, err := s.deps.Project.AuditProjectRisks(r.Context(), rc, pid, 0)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, rep)
}

func (s *Server) handleAIWeeklyReport(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "project:read"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	var body struct {
		Audience   string `json:"audience"`
		BaselineID string `json:"baselineId"`
		Model      string `json:"model"`
	}
	_ = decodeJSON(w, r, &body)
	res, err := s.deps.AI.GenerateWeeklyReport(r.Context(), rc, pid, body.Audience, body.BaselineID, body.Model)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, res)
}

func (s *Server) handleClaimProposalToken(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "task:write"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	dto, err := s.deps.AI.ClaimHumanToken(r.Context(), rc, pid, r.PathValue("proposalId"))
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, dto)
}

func (s *Server) handleConfirmProposal(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "task:write"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	var body struct {
		ExpectedPayloadHash string `json:"expectedPayloadHash"`
	}
	_ = decodeJSON(w, r, &body)
	res, err := s.deps.AI.ConfirmProposal(r.Context(), rc, pid, r.PathValue("proposalId"), r.Header.Get("X-PhaseGrid-Confirm-Token"), body.ExpectedPayloadHash)
	if err != nil {
		writeGatedError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, res)
}

func (s *Server) handleRejectProposal(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "task:write"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	if err := s.deps.AI.RejectProposal(r.Context(), rc, pid, r.PathValue("proposalId")); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"rejected": true})
}

func (s *Server) handleGetQuota(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	q, err := s.deps.Governance.GetQuotaSummary(r.Context(), rc, r.URL.Query().Get("workspaceId"), r.URL.Query().Get("projectId"))
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, q)
}

func (s *Server) handleListAuditLogs(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	if err := s.deps.Governance.RequireTenantAdminOrOwner(r.Context(), rc); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	lookback, _ := s.deps.Governance.Quota.AuditLookbackDays(r.Context(), rc.TenantID)
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	beforeSeqNo, _ := strconv.ParseInt(q.Get("beforeSeqNo"), 10, 64)
	fromMs, _ := strconv.ParseInt(q.Get("fromMs"), 10, 64)
	toMs, _ := strconv.ParseInt(q.Get("toMs"), 10, 64)
	res, err := s.deps.Governance.Audit.QueryAuditLogs(r.Context(), rc.TenantID, lookback, governance.AuditQueryParams{
		BeforeSeqNo: beforeSeqNo,
		Limit:       limit,
		Action:      q.Get("action"),
		ActorID:     q.Get("actorId"),
		FromMs:      fromMs,
		ToMs:        toMs,
	})
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, res)
}

func sanitizeAuditCSVCell(raw string) string {
	s := strings.ReplaceAll(strings.ReplaceAll(raw, "\r", " "), "\n", " ")
	if s != "" {
		switch s[0] {
		case '=', '+', '-', '@', '\t', '\r':
			s = "'" + s
		}
	}
	if strings.ContainsAny(s, `,"`) {
		s = `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
	}
	return s
}

func (s *Server) handleExportAuditLogsCSV(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	if err := s.deps.Governance.RequireTenantAdminOrOwner(r.Context(), rc); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	lookback, _ := s.deps.Governance.Quota.AuditLookbackDays(r.Context(), rc.TenantID)
	q := r.URL.Query()
	res, err := s.deps.Governance.Audit.QueryAuditLogs(r.Context(), rc.TenantID, lookback, governance.AuditQueryParams{
		Limit:   100,
		Action:  q.Get("action"),
		ActorID: q.Get("actorId"),
	})
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	var buf strings.Builder
	buf.WriteString("\xEF\xBB\xBF")
	buf.WriteString("序号,时间,事件,风险等级,操作者,主体类型,目标类型,目标ID,链哈希\n")
	for _, item := range res.Items {
		ts := time.UnixMilli(item.CreatedAtMs).UTC().Format(time.RFC3339)
		buf.WriteString(strings.Join([]string{
			strconv.FormatInt(item.SeqNo, 10),
			sanitizeAuditCSVCell(ts),
			sanitizeAuditCSVCell(item.Action),
			sanitizeAuditCSVCell(item.RiskLevel),
			sanitizeAuditCSVCell(item.ActorID),
			sanitizeAuditCSVCell(item.PrincipalType),
			sanitizeAuditCSVCell(item.TargetType),
			sanitizeAuditCSVCell(item.TargetID),
			sanitizeAuditCSVCell(item.EntryHash),
		}, ","))
		buf.WriteByte('\n')
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="phasegrid-audit-logs.csv"`)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(buf.String()))
}

func (s *Server) handleVerifyAuditChain(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	if err := s.deps.Governance.RequireTenantAdminOrOwner(r.Context(), rc); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	rep, err := s.deps.Governance.Audit.VerifyTenantChain(r.Context(), rc.TenantID)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, rep)
}

func (s *Server) handleCreateBackup(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	var body struct {
		Label string `json:"label"`
	}
	_ = decodeJSON(w, r, &body)
	meta, err := s.deps.Governance.CreateVerifiedBackup(r.Context(), rc, body.Label, r.Header.Get("X-PhaseGrid-Confirm-Token"))
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusCreated, meta)
}

func (s *Server) handleProjectWS(w http.ResponseWriter, r *http.Request) {
	rc, err := s.deps.Auth.AuthenticateHTTP(r, false)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	pid := r.PathValue("projectId")
	wsID, role, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "project:read")
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	me, _ := s.deps.Auth.GetMe(r.Context(), rc)
	dispName := "协作者"
	if me != nil && me.User.DisplayName != "" {
		dispName = me.User.DisplayName
	}
	expMs := s.deps.Auth.TokenExpMs(r)
	s.deps.Collab.ServeWS(w, r, rc, wsID, role, dispName, expMs, pid)
}

func (s *Server) handleSPA(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		errs.WriteError(w, r, errs.New("PHG_HTTP_NOT_FOUND", http.StatusNotFound, "API_ROUTE_NOT_FOUND", "API 路由不存在"))
		return
	}
	if s.deps.WebFS == nil {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("PhaseGrid API Server Running"))
		return
	}

	cleanPath := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
	if cleanPath == "" || cleanPath == "." {
		cleanPath = "index.html"
	}

	if strings.HasPrefix(cleanPath, "portal/") {
		w.Header().Set("X-Robots-Tag", "noindex, nofollow, noarchive")
		w.Header().Set("Referrer-Policy", "no-referrer")
	}

	f, err := s.deps.WebFS.Open(cleanPath)
	if err == nil {
		if st, stErr := f.Stat(); stErr == nil && st.IsDir() {
			_ = f.Close()
			err = fs.ErrNotExist
		}
	}
	if err != nil {
		// SPA history fallback for /playground, /portal/:token, etc.
		f, err = s.deps.WebFS.Open("index.html")
		if err != nil {
			http.NotFound(w, r)
			return
		}
		cleanPath = "index.html"
	}
	defer f.Close()

	if strings.HasPrefix(cleanPath, "assets/") {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "no-cache")
	}
	if stat, stErr := f.Stat(); stErr == nil {
		if rs, ok := f.(io.ReadSeeker); ok {
			http.ServeContent(w, r, cleanPath, stat.ModTime(), rs)
			return
		}
	}
	raw, _ := io.ReadAll(f)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}

type lazyGzipResponseWriter struct {
	http.ResponseWriter
	gz            *gzip.Writer
	allowGzip     bool
	headerPending bool
	wroteHeader   bool
	statusCode    int
}

func (g *lazyGzipResponseWriter) WriteHeader(code int) {
	if g.wroteHeader || g.headerPending {
		return
	}
	g.statusCode = code
	if !g.allowGzip || code == http.StatusNoContent || code == http.StatusNotModified || code < 200 {
		g.allowGzip = false
		g.wroteHeader = true
		g.ResponseWriter.Header().Del("Content-Encoding")
		g.ResponseWriter.WriteHeader(code)
		return
	}
	g.headerPending = true
}

func (g *lazyGzipResponseWriter) Write(b []byte) (int, error) {
	if !g.wroteHeader {
		if !g.headerPending {
			g.statusCode = http.StatusOK
		}
		g.headerPending = false
		if g.allowGzip && len(b) > 0 && g.ResponseWriter.Header().Get("Content-Encoding") == "" {
			g.ResponseWriter.Header().Del("Content-Length")
			g.ResponseWriter.Header().Set("Content-Encoding", "gzip")
			g.ResponseWriter.Header().Add("Vary", "Accept-Encoding")
			g.gz = gzip.NewWriter(g.ResponseWriter)
		}
		g.wroteHeader = true
		g.ResponseWriter.WriteHeader(g.statusCode)
	}
	if g.gz != nil {
		return g.gz.Write(b)
	}
	return g.ResponseWriter.Write(b)
}

func (g *lazyGzipResponseWriter) Close() {
	if g.headerPending && !g.wroteHeader {
		g.headerPending = false
		g.wroteHeader = true
		g.ResponseWriter.Header().Del("Content-Encoding")
		g.ResponseWriter.WriteHeader(g.statusCode)
	}
	if g.gz != nil {
		_ = g.gz.Close()
		g.gz = nil
	}
}

func (g *lazyGzipResponseWriter) Unwrap() http.ResponseWriter {
	return g.ResponseWriter
}

func (g *lazyGzipResponseWriter) Flush() {
	if g.gz != nil {
		_ = g.gz.Flush()
	}
	if fl, ok := g.ResponseWriter.(http.Flusher); ok {
		fl.Flush()
	}
}

func (s *Server) withRequestTraceAndGzip(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqID := strings.TrimSpace(r.Header.Get("X-Request-Id"))
		if reqID == "" {
			reqID = randomReqID()
			r.Header.Set("X-Request-Id", reqID)
		}
		w.Header().Set("X-Request-Id", reqID)
		w.Header().Set("X-Content-Type-Options", "nosniff")

		// Never wrap WebSocket upgrades, SSE streams, or pre-compressed binary downloads in Gzip
		if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") ||
			strings.HasSuffix(r.URL.Path, "/export/pdf") ||
			strings.HasSuffix(r.URL.Path, "/export/xlsx") ||
			strings.HasSuffix(r.URL.Path, "/reports/export") ||
			strings.HasSuffix(r.URL.Path, "/notifications/stream") ||
			strings.HasSuffix(r.URL.Path, "/ai/agent") ||
			strings.HasSuffix(r.URL.Path, "/download") ||
			strings.HasSuffix(r.URL.Path, "/thumb") ||
			strings.HasPrefix(r.URL.Path, "/api/v1/attachments/signed/") {
			next.ServeHTTP(w, r)
			return
		}
		allowGzip := r.Method != http.MethodHead && strings.Contains(r.Header.Get("Accept-Encoding"), "gzip")
		lw := &lazyGzipResponseWriter{
			ResponseWriter: w,
			allowGzip:      allowGzip,
			statusCode:     http.StatusOK,
		}
		defer func() {
			lw.Close()
			if s.deps.Governance != nil && s.deps.Governance.Metrics != nil {
				cls := strconv.Itoa(lw.statusCode/100) + "xx"
				s.deps.Governance.Metrics.IncHTTPRequest(routeGroupForPath(r.URL.Path), cls)
			}
		}()
		next.ServeHTTP(lw, r)
	})
}

func extractClientIP(remoteAddr string) string {
	host, _, err := net.SplitHostPort(strings.TrimSpace(remoteAddr))
	if err != nil {
		return strings.TrimSpace(remoteAddr)
	}
	return host
}

func isMetricsAuthorized(r *http.Request) bool {
	if tok := strings.TrimSpace(os.Getenv("PHG_METRICS_TOKEN")); tok != "" {
		hdr := strings.TrimSpace(r.Header.Get("Authorization"))
		if strings.HasPrefix(hdr, "Bearer ") {
			got := strings.TrimSpace(strings.TrimPrefix(hdr, "Bearer "))
			if subtle.ConstantTimeCompare([]byte(got), []byte(tok)) == 1 {
				return true
			}
		}
	}
	if r.Header.Get("X-Forwarded-For") != "" || r.Header.Get("Forwarded") != "" || r.Header.Get("X-Real-IP") != "" {
		return false
	}
	ip := net.ParseIP(extractClientIP(r.RemoteAddr))
	return ip != nil && ip.IsLoopback()
}

func sha256Short(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:8])
}

func randomReqID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "req_" + hex.EncodeToString(b[:])
}

func routeGroupForPath(p string) string {
	switch {
	case strings.HasPrefix(p, "/api/v1/auth"):
		return "auth"
	case strings.HasPrefix(p, "/api/v1/public/portal"):
		return "portal"
	case strings.HasPrefix(p, "/api/v1/projects"):
		return "projects"
	case strings.HasPrefix(p, "/api/v1/governance"):
		return "governance"
	case strings.HasPrefix(p, "/mcp"):
		return "mcp"
	case p == "/healthz" || p == "/readyz" || p == "/metrics":
		return "ops"
	default:
		return "spa"
	}
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	defer r.Body.Close()
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(dst); err != nil {
		return errs.New("PHG_PRJ_INVALID_INPUT", http.StatusBadRequest, "INVALID_JSON_BODY", "请求 JSON 格式不合法")
	}
	return nil
}

func normalizeEmptyStringPtr(p *string) *string {
	if p == nil {
		return nil
	}
	trimmed := strings.TrimSpace(*p)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}
