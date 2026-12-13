package notify_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/service/notify"
)

func TestD09NotifyMaskedURLUnreadRedeliverAndProjectManagerRBAC(t *testing.T) {
	ctx := context.Background()

	var failMode atomic.Bool
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failMode.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":"upstream fail"}`))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true,"errcode":0,"code":0}`))
	}))
	defer ts.Close()

	env := newNotifyTestEnv(t, "team", ts.Client(), false, false)
	adminRC := env.rc(env.tenantID, env.adminID)
	memberRC := env.rc(env.tenantID, env.memberID)

	// 1. P0-7: Reject masked *** URLs on Create & Update (422 MASKED_URL_NOT_ALLOWED),
	// and allow blank TargetURL on Update to preserve existing URL!
	if _, err := env.svc.CreateIntegration(ctx, adminRC, env.wsID, notify.CreateIntegrationCmd{
		Kind:      notify.KindWebhook,
		Name:      "打码地址拦截",
		TargetURL: ts.URL + "/hook/***",
	}); errs.FromError(err).HTTPStatus != http.StatusUnprocessableEntity || errs.FromError(err).Reason != "MASKED_URL_NOT_ALLOWED" {
		t.Fatalf("expected 422 MASKED_URL_NOT_ALLOWED on Create, got %v", err)
	}

	origURL := ts.URL + "/open-apis/bot/v2/hook/real_secret_token_12345"
	integ, err := env.svc.CreateIntegration(ctx, adminRC, env.wsID, notify.CreateIntegrationCmd{
		ProjectID: env.prjID,
		Kind:      notify.KindWebhook,
		Name:      "项目 Webhook",
		TargetURL: origURL,
		Events:    []string{"*"},
	})
	if err != nil {
		t.Fatalf("create integration: %v", err)
	}
	maskedURL := ts.URL + "/open-apis/bot/v2/hook/***"
	if _, err := env.svc.UpdateIntegration(ctx, adminRC, env.wsID, integ.ID, notify.UpdateIntegrationCmd{
		TargetURL: &maskedURL,
	}); errs.FromError(err).HTTPStatus != http.StatusUnprocessableEntity || errs.FromError(err).Reason != "MASKED_URL_NOT_ALLOWED" {
		t.Fatalf("expected 422 MASKED_URL_NOT_ALLOWED on Update, got %v", err)
	}
	blankURL := "   "
	newName := "项目 Webhook v2"
	upd, err := env.svc.UpdateIntegration(ctx, adminRC, env.wsID, integ.ID, notify.UpdateIntegrationCmd{
		Name:      &newName,
		TargetURL: &blankURL,
	})
	if err != nil || upd.TargetURL != origURL || upd.Name != newName {
		t.Fatalf("expected blank TargetURL to preserve original URL, got %+v err=%v", upd, err)
	}

	// 2. P1-11: MarkUnread & MarkUnreadBatch restore is_read=0, read_at_ms=0 and increment unreadCount!
	n1, _, err := env.svc.CreateNotification(ctx, notify.CreateNotificationInput{
		TenantID: env.tenantID, WorkspaceID: env.wsID, ProjectID: env.prjID,
		UserID: env.memberID, Category: notify.CategorySystem, EventType: "task.updated", Title: "通知一",
	})
	if err != nil || n1 == nil {
		t.Fatalf("create notif 1: %v", err)
	}
	n2, _, err := env.svc.CreateNotification(ctx, notify.CreateNotificationInput{
		TenantID: env.tenantID, WorkspaceID: env.wsID, ProjectID: env.prjID,
		UserID: env.memberID, Category: notify.CategorySystem, EventType: "task.updated", Title: "通知二",
	})
	if err != nil || n2 == nil {
		t.Fatalf("create notif 2: %v", err)
	}
	if _, err := env.svc.MarkAllNotificationsRead(ctx, memberRC); err != nil {
		t.Fatalf("mark all read: %v", err)
	}
	unreadAfterSingle, err := env.svc.MarkUnread(ctx, memberRC, n1.ID)
	if err != nil || unreadAfterSingle != 1 {
		t.Fatalf("expected unreadCount=1 after MarkUnread, got %d err=%v", unreadAfterSingle, err)
	}
	updatedBatch, unreadAfterBatch, err := env.svc.MarkUnreadBatch(ctx, memberRC, []string{n1.ID, n2.ID})
	if err != nil || updatedBatch != 1 || unreadAfterBatch != 2 {
		t.Fatalf("expected updated=1 unreadCount=2 after MarkUnreadBatch, got updated=%d unread=%d err=%v", updatedBatch, unreadAfterBatch, err)
	}

	// 3. P1-11: RedeliverWebhook state machine guards!
	// First test delivery succeeds -> redeliver without force returns 409 DELIVERY_ALREADY_SUCCEEDED, with force=true succeeds!
	dlvOk, err := env.svc.TestIntegration(ctx, adminRC, env.wsID, integ.ID)
	if err != nil || dlvOk.Status != notify.DeliverySuccess {
		t.Fatalf("test integration: %+v err=%v", dlvOk, err)
	}
	if _, err := env.svc.RedeliverWebhook(ctx, adminRC, env.wsID, integ.ID, dlvOk.ID); errs.FromError(err).HTTPStatus != http.StatusConflict || errs.FromError(err).Reason != "DELIVERY_ALREADY_SUCCEEDED" {
		t.Fatalf("expected 409 DELIVERY_ALREADY_SUCCEEDED without force, got %v", err)
	}
	if forced, err := env.svc.RedeliverWebhook(ctx, adminRC, env.wsID, integ.ID, dlvOk.ID, true); err != nil || forced.Status != notify.DeliverySuccess {
		t.Fatalf("expected forced redeliver to succeed, got %+v err=%v", forced, err)
	}

	// Pending delivery manual redeliver while upstream still fails MUST preserve status='pending' & nextRetryAtMs > 0!
	failMode.Store(true)
	now := env.clockMs.Load()
	pendingID := "dlv_pending_test_001"
	if _, err := env.bundle.ExecContext(ctx, `
		INSERT INTO phg_webhook_deliveries (
			id, tenant_id, integration_id, event_type, payload_json,
			status, attempt_count, next_retry_at_ms, http_status,
			response_snippet, last_error, created_at_ms, updated_at_ms
		) VALUES (?, ?, ?, 'task.updated', '{"test":1}', 'pending', 1, ?, 500, '', 'HTTP 500', ?, ?)`,
		pendingID, env.tenantID, integ.ID, now+60000, now, now); err != nil {
		t.Fatalf("seed pending delivery: %v", err)
	}
	redlvPending, err := env.svc.RedeliverWebhook(ctx, adminRC, env.wsID, integ.ID, pendingID)
	if err != nil {
		t.Fatalf("redeliver pending delivery: %v", err)
	}
	if redlvPending.Status != notify.DeliveryPending || redlvPending.NextRetryAtMs <= 0 || redlvPending.AttemptCount != 2 {
		t.Fatalf("expected pending delivery to keep exponential backoff schedule, got %+v", redlvPending)
	}
	failMode.Store(false)

	// Disabled integration rejects RedeliverWebhook with 409 INTEGRATION_DISABLED!
	disabled := false
	if _, err := env.svc.UpdateIntegration(ctx, adminRC, env.wsID, integ.ID, notify.UpdateIntegrationCmd{Enabled: &disabled}); err != nil {
		t.Fatalf("disable integration: %v", err)
	}
	if _, err := env.svc.RedeliverWebhook(ctx, adminRC, env.wsID, integ.ID, pendingID); errs.FromError(err).HTTPStatus != http.StatusConflict || errs.FromError(err).Reason != "INTEGRATION_DISABLED" {
		t.Fatalf("expected 409 INTEGRATION_DISABLED, got %v", err)
	}
	enabled := true
	if _, err := env.svc.UpdateIntegration(ctx, adminRC, env.wsID, integ.ID, notify.UpdateIntegrationCmd{Enabled: &enabled}); err != nil {
		t.Fatalf("re-enable integration: %v", err)
	}

	// 4. P1-11: Project-scoped integration RBAC allows effective project manager, still blocks workspace-wide!
	if _, err := env.svc.CreateIntegration(ctx, memberRC, env.wsID, notify.CreateIntegrationCmd{
		ProjectID: env.prjID, Kind: notify.KindWebhook, Name: "普通成员越权", TargetURL: ts.URL + "/unauth",
	}); errs.FromError(err).HTTPStatus != http.StatusForbidden {
		t.Fatalf("expected 403 for plain member creating project integration, got %v", err)
	}
	// Promote memberID to project manager on env.prjID!
	if _, err := env.bundle.ExecContext(ctx, `
		INSERT INTO phg_project_members (tenant_id, project_id, user_id, role, created_by, created_at_ms, updated_at_ms)
		VALUES (?, ?, ?, 'manager', ?, ?, ?)`,
		env.tenantID, env.prjID, env.memberID, env.adminID, now, now); err != nil {
		t.Fatalf("grant project manager: %v", err)
	}
	pmInteg, err := env.svc.CreateIntegration(ctx, memberRC, env.wsID, notify.CreateIntegrationCmd{
		ProjectID: env.prjID, Kind: notify.KindWebhook, Name: "项目负责人 Webhook", TargetURL: ts.URL + "/pm-hook",
	})
	if err != nil {
		t.Fatalf("expected project manager to create project-scoped integration, got %v", err)
	}
	pmName := "项目负责人 Webhook v2"
	if _, err := env.svc.UpdateIntegration(ctx, memberRC, env.wsID, pmInteg.ID, notify.UpdateIntegrationCmd{Name: &pmName}); err != nil {
		t.Fatalf("expected project manager to update project integration: %v", err)
	}
	if _, err := env.svc.TestIntegration(ctx, memberRC, env.wsID, pmInteg.ID); err != nil {
		t.Fatalf("expected project manager to test project integration: %v", err)
	}
	if err := env.svc.DeleteIntegration(ctx, memberRC, env.wsID, pmInteg.ID); err != nil {
		t.Fatalf("expected project manager to delete project integration: %v", err)
	}
	// Project manager still CANNOT create workspace-wide (projectId == "") integration!
	if _, err := env.svc.CreateIntegration(ctx, memberRC, env.wsID, notify.CreateIntegrationCmd{
		Kind: notify.KindWebhook, Name: "空间级越权", TargetURL: ts.URL + "/ws-unauth",
	}); errs.FromError(err).HTTPStatus != http.StatusForbidden {
		t.Fatalf("expected 403 for project manager creating workspace-wide integration, got %v", err)
	}
}
