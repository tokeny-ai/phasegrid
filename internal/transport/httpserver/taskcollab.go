package httpserver

import (
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/events"
	"github.com/tokeny-ai/phasegrid/internal/platform/ext"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
	"github.com/tokeny-ai/phasegrid/internal/service/taskcollab"
)

func init() {
	RegisterModule(func(s *Server) {
		m := &taskCollabModule{srv: s}
		m.registerRoutes()
		if s.deps.Events != nil {
			s.deps.Events.Subscribe(m.onDomainEvent)
		}
	})

	// Orphaned attachment rows and blobs (deleted owners, project deletes, failed blob deletes) are
	// reconciled hourly under the job lease.
	RegisterBackgroundJob("taskcollab.attachment_sweep", time.Hour, func(ctx context.Context, s *Server) error {
		if s.deps.DB == nil {
			return nil
		}
		svc, err := (&taskCollabModule{srv: s}).service()
		if err != nil {
			return err
		}
		_, _, err = svc.SweepOrphanAttachments(ctx)
		return err
	})
}

type taskCollabModule struct {
	srv *Server
	mu  sync.Mutex
	svc *taskcollab.Service
}

func (m *taskCollabModule) registerRoutes() {
	s := m.srv

	// Attachments & workspace storage quota usage (D09 §4.2)
	s.handle("GET /api/v1/projects/{projectId}/attachments", s.requireAuth("task:read", m.handleListAttachments))
	s.handle("POST /api/v1/projects/{projectId}/attachments", s.requireAuth("task:write", m.handleUploadAttachment))
	s.handle("GET /api/v1/projects/{projectId}/attachments/{attachmentId}/download", s.requireAuth("task:read", m.handleDownloadAttachment))
	s.handle("GET /api/v1/attachments/signed/{token}", m.handleSignedDownload)
	s.handle("GET /api/v1/projects/{projectId}/attachments/{attachmentId}/thumb", s.requireAuth("task:read", m.handleAttachmentThumb))
	s.handle("DELETE /api/v1/projects/{projectId}/attachments/{attachmentId}", s.requireAuth("task:write", m.handleDeleteAttachment))
	s.handle("GET /api/v1/workspaces/{workspaceId}/storage-usage", s.requireAuth("project:read", m.handleWorkspaceStorageUsage))

	// Task collaborators & watchers (D09 §4.4)
	s.handle("PUT /api/v1/projects/{projectId}/tasks/{taskId}/collaborators/{userId}", s.requireAuth("task:write", m.handleSetTaskCollaborator))
	s.handle("DELETE /api/v1/projects/{projectId}/tasks/{taskId}/collaborators/{userId}", s.requireAuth("task:write", m.handleRemoveTaskCollaborator))
	s.handle("GET /api/v1/projects/{projectId}/tasks/{taskId}/watchers", s.requireAuth("task:read", m.handleListTaskWatchers))
	s.handle("PUT /api/v1/projects/{projectId}/tasks/{taskId}/watchers/{userId}", s.requireAuth("task:read", m.handleAddTaskWatcher))
	s.handle("DELETE /api/v1/projects/{projectId}/tasks/{taskId}/watchers/{userId}", s.requireAuth("task:read", m.handleRemoveTaskWatcher))

	// Rich comments with @mentions & inline attachments (D09 §4.2 / §4.4)
	s.handle("GET /api/v1/projects/{projectId}/tasks/{taskId}/v2-comments", s.requireAuth("task:read", m.handleListCommentsV2))
	s.handle("POST /api/v1/projects/{projectId}/tasks/{taskId}/v2-comments", s.requireAuth("comment:write", m.handleCreateCommentV2))
	s.handle("DELETE /api/v1/projects/{projectId}/tasks/{taskId}/v2-comments/{commentId}", s.requireAuth("comment:write", m.handleDeleteCommentV2))
}

func (m *taskCollabModule) service() (*taskcollab.Service, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.svc != nil {
		return m.svc, nil
	}
	if m.srv.deps.DB == nil {
		return nil, errs.New("PHG_INTERNAL_ERROR", http.StatusServiceUnavailable, "DB_NOT_CONFIGURED", "数据库服务未就绪")
	}
	var quota ext.QuotaPolicyGuard
	var audit ext.AuditLogger
	if m.srv.deps.Governance != nil {
		if m.srv.deps.Governance.Quota != nil {
			quota = m.srv.deps.Governance.Quota
		}
		if m.srv.deps.Governance.Audit != nil {
			audit = m.srv.deps.Governance.Audit
		}
	}
	svc, err := taskcollab.NewService(taskcollab.Config{
		DB:            m.srv.deps.DB,
		Quota:         quota,
		Audit:         audit,
		Events:        m.srv.deps.Events,
		DataDir:       m.srv.deps.DataDir,
		MasterKey:     m.srv.deps.MasterKey,
		PublicBaseURL: m.srv.deps.PublicBaseURL,
	})
	if err != nil {
		return nil, err
	}
	m.svc = svc
	return m.svc, nil
}

// onDomainEvent auto-fills actual_start_slot / actual_end_slot on task status transitions (D09 §4.3) and
// removes the attachments of deleted tasks and milestones.
func (m *taskCollabModule) onDomainEvent(ctx context.Context, ev events.Event) {
	if m.srv.deps.DB == nil {
		return
	}
	svc, err := m.service()
	if err != nil {
		return
	}
	svc.HandleDomainEvent(ctx, ev)
	newRev, changed, err := svc.AutoFillActualDatesOnStatusChange(ctx, ev)
	if err != nil {
		log.Printf("phasegrid: taskcollab auto-fill actual dates failed for %s: %v", ev.TargetID, err)
		return
	}
	if changed && m.srv.deps.Collab != nil {
		m.srv.deps.Collab.BroadcastExternalMutationWithScope(ev.TenantID, ev.ProjectID, "task.actual_dates.autofill", newRev, []string{ev.TargetID}, false)
	}
}

// ============================================================================
// Attachment Handlers
// ============================================================================

func (m *taskCollabModule) handleListAttachments(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	if _, _, err := m.srv.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "task:read"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	svc, err := m.service()
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	list, err := svc.ListAttachments(r.Context(), rc, pid, r.URL.Query().Get("ownerType"), r.URL.Query().Get("ownerId"))
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"attachments": list})
}

func (m *taskCollabModule) handleUploadAttachment(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	if _, _, err := m.srv.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "task:write"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	if m.srv.deps.Governance != nil && m.srv.deps.Governance.Limiter != nil {
		// Checked before the body is read so throttled requests cost no parsing or disk I/O.
		if ok, retrySec := m.srv.deps.Governance.Limiter.AllowTokenBucket("attachment_upload:"+rc.TenantID+":"+rc.ActorID, 20.0, 10.0, 1.0); !ok {
			if m.srv.deps.Governance.Metrics != nil {
				m.srv.deps.Governance.Metrics.IncRateLimited("attachment_upload")
			}
			w.Header().Set("Retry-After", strconv.Itoa(retrySec))
			errs.WriteError(w, r, errs.NewRetryable("PHG_GOV_RATE_LIMITED", http.StatusTooManyRequests, "UPLOAD_RATE_LIMITED", "上传附件过于频繁，请稍后重试"))
			return
		}
	}
	svc, err := m.service()
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}

	// Cap total multipart payload to 50 MiB + 2 MiB framing overhead. File parts above 1 MiB spill
	// to a temp file, so request memory stays bounded; the service streams from that file.
	r.Body = http.MaxBytesReader(w, r.Body, taskcollab.MaxAttachmentSizeBytes+(2<<20))
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			errs.WriteError(w, r, errs.New(taskcollab.CodeTooLarge, http.StatusRequestEntityTooLarge, "FILE_EXCEEDS_50MIB", "单个附件大小不得超过 50 MiB"))
			return
		}
		errs.WriteError(w, r, errs.New(taskcollab.CodeInvalidInput, http.StatusBadRequest, "INVALID_MULTIPART_BODY", "请使用 multipart/form-data 上传附件"))
		return
	}
	if r.MultipartForm != nil {
		defer func() { _ = r.MultipartForm.RemoveAll() }()
	}

	file, hdr, err := r.FormFile("file")
	if err != nil {
		errs.WriteError(w, r, errs.New(taskcollab.CodeInvalidInput, http.StatusBadRequest, "MISSING_FILE_PART", "缺少上传文件字段 file"))
		return
	}
	defer func() { _ = file.Close() }()

	ownerType := strings.TrimSpace(r.FormValue("ownerType"))
	ownerID := strings.TrimSpace(r.FormValue("ownerId"))
	dto, err := svc.UploadAttachment(r.Context(), rc, taskcollab.UploadAttachmentInput{
		ProjectID: pid,
		OwnerType: ownerType,
		OwnerID:   ownerID,
		FileName:  hdr.Filename,
		Content:   file,
	})
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusCreated, dto)
}

func (m *taskCollabModule) handleDownloadAttachment(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	aid := r.PathValue("attachmentId")
	if _, _, err := m.srv.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "task:read"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	svc, err := m.service()
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}

	if r.URL.Query().Get("direct") == "1" {
		stream, err := svc.OpenAttachmentDirect(r.Context(), rc, pid, aid)
		if err != nil {
			errs.WriteError(w, r, err)
			return
		}
		writeAttachmentDownloadStream(w, stream)
		return
	}

	signed, err := svc.CreateSignedDownload(r.Context(), rc, pid, aid)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, signed)
}

func (m *taskCollabModule) handleSignedDownload(w http.ResponseWriter, r *http.Request) {
	svc, err := m.service()
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	stream, err := svc.OpenAttachmentBySignedToken(r.Context(), r.PathValue("token"))
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	writeAttachmentDownloadStream(w, stream)
}

func writeAttachmentDownloadStream(w http.ResponseWriter, stream *taskcollab.AttachmentStream) {
	defer func() { _ = stream.Reader.Close() }()
	mimeType := stream.MimeType
	if mimeType == "" || taskcollab.IsDangerousInlineMIME(mimeType, stream.FileName) {
		// Force binary download MIME alongside attachment disposition and sandbox CSP so browsers never execute SVG/HTML/XML/JS.
		mimeType = "application/octet-stream"
	}
	w.Header().Set("Content-Type", mimeType)
	w.Header().Set("Content-Disposition", taskcollab.ContentDispositionAttachment(stream.FileName))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.Header().Set("Cache-Control", "private, no-store")
	if stream.SizeBytes > 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(stream.SizeBytes, 10))
	}
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, stream.Reader)
}

func (m *taskCollabModule) handleAttachmentThumb(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	aid := r.PathValue("attachmentId")
	if _, _, err := m.srv.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "task:read"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	svc, err := m.service()
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	stream, err := svc.OpenThumbnail(r.Context(), rc, pid, aid)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	defer func() { _ = stream.Reader.Close() }()
	w.Header().Set("Content-Type", stream.MimeType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	if stream.SizeBytes > 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(stream.SizeBytes, 10))
	}
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, stream.Reader)
}

func (m *taskCollabModule) handleDeleteAttachment(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	aid := r.PathValue("attachmentId")
	if _, _, err := m.srv.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "task:write"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	svc, err := m.service()
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	if err := svc.DeleteAttachment(r.Context(), rc, pid, aid); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"deleted": true})
}

func (m *taskCollabModule) handleWorkspaceStorageUsage(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	wsID := r.PathValue("workspaceId")
	svc, err := m.service()
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	usage, err := svc.GetWorkspaceStorageUsage(r.Context(), rc, wsID)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, usage)
}

// ============================================================================
// Collaborators & Watchers Handlers (wired to Phase 0 project.Service)
// ============================================================================

func (m *taskCollabModule) handleSetTaskCollaborator(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	tid := r.PathValue("taskId")
	uid := r.PathValue("userId")
	if _, _, err := m.srv.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "task:write"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	var body struct {
		AllocationPct int `json:"allocationPct"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	res, err := m.srv.deps.Project.SetTaskCollaborator(r.Context(), rc, pid, tid, uid, body.AllocationPct)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	if m.srv.deps.Collab != nil {
		m.srv.deps.Collab.BroadcastExternalMutation(rc.TenantID, pid, "task.collaborator.set", res.NewRev)
	}
	errs.WriteSuccess(w, r, http.StatusOK, res)
}

func (m *taskCollabModule) handleRemoveTaskCollaborator(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	tid := r.PathValue("taskId")
	uid := r.PathValue("userId")
	if _, _, err := m.srv.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "task:write"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	res, err := m.srv.deps.Project.RemoveTaskCollaborator(r.Context(), rc, pid, tid, uid)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	if m.srv.deps.Collab != nil {
		m.srv.deps.Collab.BroadcastExternalMutation(rc.TenantID, pid, "task.collaborator.remove", res.NewRev)
	}
	errs.WriteSuccess(w, r, http.StatusOK, res)
}

func (m *taskCollabModule) handleListTaskWatchers(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	tid := r.PathValue("taskId")
	if _, _, err := m.srv.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "task:read"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	ids, err := m.srv.deps.Project.ListTaskWatchers(r.Context(), rc, pid, tid)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	users := m.hydrateWatchers(r.Context(), rc.TenantID, ids)
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{
		"taskId":     tid,
		"watcherIds": ids,
		"watchers":   users,
	})
}

func (m *taskCollabModule) handleAddTaskWatcher(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	tid := r.PathValue("taskId")
	uid := strings.TrimSpace(r.PathValue("userId"))
	reqScope := "task:write"
	if uid == rc.ActorID {
		reqScope = "task:read"
	}
	wsID, _, err := m.srv.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, reqScope)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	before, _ := m.srv.deps.Project.ListTaskWatchers(r.Context(), rc, pid, tid)
	after, err := m.srv.deps.Project.AddTaskWatcher(r.Context(), rc, pid, tid, uid)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	if !slices.Contains(before, uid) && slices.Contains(after, uid) && m.srv.deps.Events != nil {
		taskTitle := ""
		if svc, sErr := m.service(); sErr == nil {
			taskTitle = svc.LookupTaskTitle(r.Context(), rc.TenantID, pid, tid)
		}
		m.srv.deps.Events.Publish(r.Context(), events.Event{
			Type:          events.TaskWatcherAdded,
			TenantID:      rc.TenantID,
			WorkspaceID:   wsID,
			ProjectID:     pid,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			TargetType:    events.TargetTask,
			TargetID:      tid,
			Payload: events.TaskWatcherPayload{
				TaskID:    tid,
				TaskTitle: taskTitle,
				WatcherID: uid,
			},
		})
	}
	users := m.hydrateWatchers(r.Context(), rc.TenantID, after)
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{
		"taskId":     tid,
		"watcherIds": after,
		"watchers":   users,
	})
}

func (m *taskCollabModule) handleRemoveTaskWatcher(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	tid := r.PathValue("taskId")
	uid := strings.TrimSpace(r.PathValue("userId"))
	reqScope := "task:write"
	if uid == rc.ActorID {
		reqScope = "task:read"
	}
	if _, _, err := m.srv.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, reqScope); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	after, err := m.srv.deps.Project.RemoveTaskWatcher(r.Context(), rc, pid, tid, uid)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	users := m.hydrateWatchers(r.Context(), rc.TenantID, after)
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{
		"taskId":     tid,
		"watcherIds": after,
		"watchers":   users,
	})
}

func (m *taskCollabModule) hydrateWatchers(ctx context.Context, tenantID string, ids []string) []taskcollab.UserSummaryDTO {
	if len(ids) == 0 {
		return []taskcollab.UserSummaryDTO{}
	}
	if svc, err := m.service(); err == nil {
		if users, lErr := svc.LookupUsersByIDs(ctx, tenantID, ids); lErr == nil {
			return users
		}
	}
	out := make([]taskcollab.UserSummaryDTO, 0, len(ids))
	for _, uid := range ids {
		out = append(out, taskcollab.UserSummaryDTO{UserID: uid, DisplayName: "协作者", AvatarColor: "#64748B"})
	}
	return out
}

// ============================================================================
// Rich Comments V2 Handlers
// ============================================================================

func (m *taskCollabModule) handleListCommentsV2(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	tid := r.PathValue("taskId")
	if _, _, err := m.srv.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "task:read"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	svc, err := m.service()
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	comments, err := svc.ListComments(r.Context(), rc, pid, tid)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"comments": comments})
}

func (m *taskCollabModule) handleCreateCommentV2(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	tid := r.PathValue("taskId")
	if _, _, err := m.srv.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "comment:write"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	if m.srv.deps.Governance != nil && m.srv.deps.Governance.Limiter != nil {
		if ok, retrySec := m.srv.deps.Governance.Limiter.AllowTokenBucket("task_comment_v2:"+rc.TenantID+":"+rc.ActorID, 30.0, 10.0, 1.0); !ok {
			if m.srv.deps.Governance.Metrics != nil {
				m.srv.deps.Governance.Metrics.IncRateLimited("task_comment_v2")
			}
			w.Header().Set("Retry-After", strconv.Itoa(retrySec))
			errs.WriteError(w, r, errs.NewRetryable("PHG_GOV_RATE_LIMITED", http.StatusTooManyRequests, "COMMENT_RATE_LIMITED", "发布评论过于频繁，请稍后重试"))
			return
		}
	}
	svc, err := m.service()
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	var body struct {
		Body          string   `json:"body"`
		AttachmentIDs []string `json:"attachmentIds"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	dto, err := svc.CreateComment(r.Context(), rc, taskcollab.CreateCommentInput{
		ProjectID:     pid,
		TaskID:        tid,
		Body:          body.Body,
		AttachmentIDs: body.AttachmentIDs,
	})
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusCreated, dto)
}

func (m *taskCollabModule) handleDeleteCommentV2(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	tid := r.PathValue("taskId")
	cid := r.PathValue("commentId")
	_, role, err := m.srv.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "comment:write")
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	svc, err := m.service()
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	if err := svc.DeleteComment(r.Context(), rc, pid, tid, cid, role); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"deleted": true})
}
