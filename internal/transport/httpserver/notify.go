package httpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/ext"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
	"github.com/tokeny-ai/phasegrid/internal/service/notify"
)

var (
	notifySvcMu sync.RWMutex
	notifySvcs  = make(map[*Server]*notify.Service)

	// notifySSEHeartbeatInterval is a var so tests can verify SSE heartbeat keepalives quickly.
	notifySSEHeartbeatInterval = 25 * time.Second
)

func init() {
	RegisterModule(registerNotifyModule)
	RegisterBackgroundJob("notify.reminder_scan", 15*time.Minute, func(ctx context.Context, s *Server) error {
		svc := getNotifyService(s)
		if svc == nil {
			return nil
		}
		_, err := svc.ScanReminders(ctx)
		return err
	})
	RegisterBackgroundJob("notify.webhook_retry", 1*time.Minute, func(ctx context.Context, s *Server) error {
		svc := getNotifyService(s)
		if svc == nil {
			return nil
		}
		_, err := svc.ProcessDueRetries(ctx)
		return err
	})
}

func registerNotifyModule(s *Server) {
	if s.deps.DB != nil {
		svc := buildNotifyService(s)
		notifySvcMu.Lock()
		notifySvcs[s] = svc
		notifySvcMu.Unlock()
		if s.deps.Events != nil {
			s.deps.Events.Subscribe(svc.HandleEvent)
		}
	}

	// In-app notifications & SSE stream
	s.handle("GET /api/v1/notifications/stream", s.requireAuth("", s.handleNotifyStream))
	s.handle("GET /api/v1/notifications", s.requireAuth("", s.handleNotifyList))
	s.handle("POST /api/v1/notifications/{notificationId}/read", s.requireAuth("", s.handleNotifyMarkRead))
	s.handle("POST /api/v1/notifications/{notificationId}/unread", s.requireAuth("", s.handleNotifyMarkUnread))
	s.handle("POST /api/v1/notifications/unread-batch", s.requireAuth("", s.handleNotifyMarkUnreadBatch))
	s.handle("POST /api/v1/notifications/read-all", s.requireAuth("", s.handleNotifyMarkAllRead))
	s.handle("GET /api/v1/notification-prefs", s.requireAuth("", s.handleNotifyGetPrefs))
	s.handle("PUT /api/v1/notification-prefs", s.requireAuth("", s.handleNotifyPutPrefs))

	// Public authenticated event catalog & workspace/project integrations (webhooks + IM bots)
	s.handle("GET /api/v1/events/catalog", s.requireAuth("", s.handleNotifyEventCatalog))
	s.handle("GET /api/v1/workspaces/{workspaceId}/integrations", s.requireAuth("project:read", s.handleNotifyListIntegrations))
	s.handle("POST /api/v1/workspaces/{workspaceId}/integrations", s.requireAuth("", s.handleNotifyCreateIntegration))
	s.handle("PATCH /api/v1/workspaces/{workspaceId}/integrations/{integrationId}", s.requireAuth("", s.handleNotifyUpdateIntegration))
	s.handle("DELETE /api/v1/workspaces/{workspaceId}/integrations/{integrationId}", s.requireAuth("", s.handleNotifyDeleteIntegration))
	s.handle("POST /api/v1/workspaces/{workspaceId}/integrations/{integrationId}/test", s.requireAuth("", s.handleNotifyTestIntegration))
	s.handle("GET /api/v1/workspaces/{workspaceId}/integrations/{integrationId}/deliveries", s.requireAuth("project:read", s.handleNotifyListDeliveries))
	s.handle("POST /api/v1/workspaces/{workspaceId}/integrations/{integrationId}/deliveries/{deliveryId}/redeliver", s.requireAuth("", s.handleNotifyRedeliver))
}

func buildNotifyService(s *Server) *notify.Service {
	var quota ext.QuotaPolicyGuard
	var audit ext.AuditLogger
	if s.deps.Governance != nil {
		if s.deps.Governance.Quota != nil {
			quota = s.deps.Governance.Quota
		}
		if s.deps.Governance.Audit != nil {
			audit = s.deps.Governance.Audit
		}
	}
	var authz notify.ProjectAuthorizer
	if s.deps.Auth != nil {
		authz = s.deps.Auth
	}
	return notify.NewService(notify.Config{
		DB:            s.deps.DB,
		Auth:          authz,
		Quota:         quota,
		Audit:         audit,
		MasterKey:     s.deps.MasterKey,
		PublicBaseURL: s.deps.PublicBaseURL,
		SMTP:          notify.LoadSMTPConfigFromEnv(),
	})
}

func getNotifyService(s *Server) *notify.Service {
	notifySvcMu.RLock()
	svc := notifySvcs[s]
	notifySvcMu.RUnlock()
	if svc != nil {
		return svc
	}
	if s.deps.DB == nil {
		return nil
	}
	notifySvcMu.Lock()
	defer notifySvcMu.Unlock()
	if svc = notifySvcs[s]; svc != nil {
		return svc
	}
	svc = buildNotifyService(s)
	notifySvcs[s] = svc
	return svc
}

func (s *Server) requireNotifySvc(w http.ResponseWriter, r *http.Request) *notify.Service {
	svc := getNotifyService(s)
	if svc == nil {
		errs.WriteError(w, r, errs.NewRetryable("PHG_NOTIFY_UNAVAILABLE", http.StatusServiceUnavailable, "NOTIFY_SERVICE_NOT_READY", "通知服务尚未初始化"))
		return nil
	}
	return svc
}

func rejectKeyOrAgentForNotifications(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) bool {
	if rc.IsKeyOrAgent() {
		errs.WriteError(w, r, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "HUMAN_SESSION_REQUIRED", "站内通知与偏好设置仅允许人类登录会话访问"))
		return true
	}
	return false
}

func (s *Server) handleNotifyStream(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	if rejectKeyOrAgentForNotifications(w, r, rc) {
		return
	}
	svc := s.requireNotifySvc(w, r)
	if svc == nil {
		return
	}

	ch, unsub := svc.SubscribeSSE(rc.TenantID, rc.ActorID)
	defer unsub()

	unread, _ := svc.UnreadCount(r.Context(), rc.TenantID, rc.ActorID)

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	flusher, _ := w.(http.Flusher)

	// Send initial handshake frame immediately so headers flush without waiting for the first event.
	initJSON, _ := json.Marshal(map[string]any{"unreadCount": unread})
	_, _ = fmt.Fprintf(w, "event: connected\ndata: %s\n\n", initJSON)
	if flusher != nil {
		flusher.Flush()
	}

	heartbeat := time.NewTicker(notifySSEHeartbeatInterval)
	defer heartbeat.Stop()

	ctx := r.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case <-heartbeat.C:
			_, _ = fmt.Fprint(w, ": keepalive\n\n")
			if flusher != nil {
				flusher.Flush()
			}
		case n, ok := <-ch:
			if !ok {
				return
			}
			b, err := json.Marshal(n)
			if err != nil {
				continue
			}
			_, _ = fmt.Fprintf(w, "event: notification\ndata: %s\n\n", b)
			if flusher != nil {
				flusher.Flush()
			}
		}
	}
}

func (s *Server) handleNotifyList(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	if rejectKeyOrAgentForNotifications(w, r, rc) {
		return
	}
	svc := s.requireNotifySvc(w, r)
	if svc == nil {
		return
	}
	tab := r.URL.Query().Get("tab")
	limit := parseLimitQuery(r, 50)
	res, err := svc.ListNotifications(r.Context(), rc, tab, limit)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, res)
}

func (s *Server) handleNotifyMarkRead(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	if rejectKeyOrAgentForNotifications(w, r, rc) {
		return
	}
	svc := s.requireNotifySvc(w, r)
	if svc == nil {
		return
	}
	nid := r.PathValue("notificationId")
	unread, err := svc.MarkNotificationRead(r.Context(), rc, nid)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{
		"id":          nid,
		"isRead":      true,
		"unreadCount": unread,
	})
}

func (s *Server) handleNotifyMarkAllRead(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	if rejectKeyOrAgentForNotifications(w, r, rc) {
		return
	}
	svc := s.requireNotifySvc(w, r)
	if svc == nil {
		return
	}
	cnt, err := svc.MarkAllNotificationsRead(r.Context(), rc)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{
		"markedCount": cnt,
		"unreadCount": 0,
	})
}

func (s *Server) handleNotifyMarkUnread(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	if rejectKeyOrAgentForNotifications(w, r, rc) {
		return
	}
	svc := s.requireNotifySvc(w, r)
	if svc == nil {
		return
	}
	var body struct{}
	if err := decodeOptionalJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	nid := r.PathValue("notificationId")
	unread, err := svc.MarkUnread(r.Context(), rc, nid)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{
		"ok":          true,
		"id":          nid,
		"isRead":      false,
		"unreadCount": unread,
	})
}

func (s *Server) handleNotifyMarkUnreadBatch(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	if rejectKeyOrAgentForNotifications(w, r, rc) {
		return
	}
	svc := s.requireNotifySvc(w, r)
	if svc == nil {
		return
	}
	var body struct {
		IDs []string `json:"ids"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	updated, unread, err := svc.MarkUnreadBatch(r.Context(), rc, body.IDs)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{
		"ok":          true,
		"updated":     updated,
		"unreadCount": unread,
	})
}

func (s *Server) handleNotifyGetPrefs(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	if rejectKeyOrAgentForNotifications(w, r, rc) {
		return
	}
	svc := s.requireNotifySvc(w, r)
	if svc == nil {
		return
	}
	prefs, err := svc.GetNotificationPrefs(r.Context(), rc)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, prefs)
}

func (s *Server) handleNotifyPutPrefs(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	if rejectKeyOrAgentForNotifications(w, r, rc) {
		return
	}
	svc := s.requireNotifySvc(w, r)
	if svc == nil {
		return
	}
	var cmd notify.UpdateNotificationPrefsCmd
	if err := decodeJSON(w, r, &cmd); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	prefs, err := svc.UpdateNotificationPrefs(r.Context(), rc, cmd)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, prefs)
}

func (s *Server) handleNotifyEventCatalog(w http.ResponseWriter, r *http.Request, _ reqctx.RequestContext) {
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{
		"events": notify.EventCatalog(),
	})
}

func (s *Server) handleNotifyListIntegrations(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	svc := s.requireNotifySvc(w, r)
	if svc == nil {
		return
	}
	wsID := r.PathValue("workspaceId")
	projectID := strings.TrimSpace(r.URL.Query().Get("projectId"))
	if projectID != "" && s.deps.Auth != nil {
		prjWs, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, projectID, "project:write")
		if err != nil {
			errs.WriteError(w, r, err)
			return
		}
		if prjWs != wsID {
			errs.WriteError(w, r, errs.New("PHG_PRJ_NOT_FOUND", http.StatusNotFound, "PROJECT_WORKSPACE_MISMATCH", "项目不属于当前工作空间"))
			return
		}
	}
	list, err := svc.ListIntegrations(r.Context(), rc, wsID, projectID)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"integrations": list})
}

func (s *Server) handleNotifyCreateIntegration(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	svc := s.requireNotifySvc(w, r)
	if svc == nil {
		return
	}
	wsID := r.PathValue("workspaceId")
	var cmd notify.CreateIntegrationCmd
	if err := decodeJSON(w, r, &cmd); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	if pid := strings.TrimSpace(cmd.ProjectID); pid != "" && s.deps.Auth != nil {
		prjWs, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "project:write")
		if err != nil {
			errs.WriteError(w, r, err)
			return
		}
		if prjWs != wsID {
			errs.WriteError(w, r, errs.New("PHG_PRJ_NOT_FOUND", http.StatusNotFound, "PROJECT_WORKSPACE_MISMATCH", "项目不属于当前工作空间"))
			return
		}
	}
	integ, err := svc.CreateIntegration(r.Context(), rc, wsID, cmd)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusCreated, map[string]any{"integration": integ})
}

func (s *Server) handleNotifyUpdateIntegration(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	svc := s.requireNotifySvc(w, r)
	if svc == nil {
		return
	}
	wsID := r.PathValue("workspaceId")
	integID := r.PathValue("integrationId")
	var cmd notify.UpdateIntegrationCmd
	if err := decodeJSON(w, r, &cmd); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	integ, err := svc.UpdateIntegration(r.Context(), rc, wsID, integID, cmd)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"integration": integ})
}

func (s *Server) handleNotifyDeleteIntegration(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	svc := s.requireNotifySvc(w, r)
	if svc == nil {
		return
	}
	wsID := r.PathValue("workspaceId")
	integID := r.PathValue("integrationId")
	if err := svc.DeleteIntegration(r.Context(), rc, wsID, integID); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"deleted": true, "id": integID})
}

func (s *Server) handleNotifyTestIntegration(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	svc := s.requireNotifySvc(w, r)
	if svc == nil {
		return
	}
	wsID := r.PathValue("workspaceId")
	integID := r.PathValue("integrationId")
	dlv, err := svc.TestIntegration(r.Context(), rc, wsID, integID)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"delivery": dlv})
}

func (s *Server) handleNotifyListDeliveries(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	svc := s.requireNotifySvc(w, r)
	if svc == nil {
		return
	}
	wsID := r.PathValue("workspaceId")
	integID := r.PathValue("integrationId")
	limit := parseLimitQuery(r, 50)
	list, err := svc.ListDeliveries(r.Context(), rc, wsID, integID, limit)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"deliveries": list})
}

func (s *Server) handleNotifyRedeliver(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	svc := s.requireNotifySvc(w, r)
	if svc == nil {
		return
	}
	wsID := r.PathValue("workspaceId")
	integID := r.PathValue("integrationId")
	dlvID := r.PathValue("deliveryId")
	var body struct {
		Force bool `json:"force"`
	}
	if err := decodeOptionalJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	dlv, err := svc.RedeliverWebhook(r.Context(), rc, wsID, integID, dlvID, body.Force)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"delivery": dlv})
}

func parseLimitQuery(r *http.Request, fallback int) int {
	raw := strings.TrimSpace(r.URL.Query().Get("limit"))
	if raw == "" {
		return fallback
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v <= 0 {
		return fallback
	}
	if v > 200 {
		return 200
	}
	return v
}
