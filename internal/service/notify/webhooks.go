package notify

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/events"
	"github.com/tokeny-ai/phasegrid/internal/platform/ext"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
)

type storedIntegration struct {
	Integration
	SecretCipher string
}

// ListIntegrations lists integrations in a workspace (optionally filtered to a specific projectId).
// Listing workspace-wide integrations requires workspace:admin; listing a specific project's
// integrations requires project:write access to that project. Secret tokens in targetUrl are masked.
func (s *Service) ListIntegrations(ctx context.Context, rc reqctx.RequestContext, workspaceID, projectID string) ([]Integration, error) {
	cleanPrj := strings.TrimSpace(projectID)
	if cleanPrj == "" {
		if err := s.requireWorkspaceMember(ctx, rc, workspaceID, true); err != nil {
			return nil, err
		}
		if rc.IsKeyOrAgent() && len(rc.AllowedProjects) > 0 {
			return nil, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "PROJECT_SCOPED_KEY_FORBIDDEN", "项目受限 API 密钥不允许查看空间级集成配置")
		}
	} else {
		if err := s.authorizeProjectWrite(ctx, rc, workspaceID, cleanPrj); err != nil {
			return nil, err
		}
	}
	query := `
		SELECT id, tenant_id, workspace_id, project_id, kind, name, target_url,
		       secret_cipher, events_json, enabled, created_by, created_at_ms, updated_at_ms
		FROM phg_integrations
		WHERE tenant_id = ? AND workspace_id = ?`
	args := []any{rc.TenantID, workspaceID}
	if cleanPrj != "" {
		query += ` AND project_id = ?`
		args = append(args, cleanPrj)
	}
	query += ` ORDER BY created_at_ms DESC, id DESC`

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]Integration, 0)
	for rows.Next() {
		si, err := scanIntegrationRow(rows)
		if err != nil {
			return nil, err
		}
		if si.ProjectID != "" && !rc.IsProjectAllowed(si.ProjectID) {
			continue
		}
		dto := si.Integration
		dto.TargetURL = maskTargetURL(dto.TargetURL)
		out = append(out, dto)
	}
	return out, rows.Err()
}

// CreateIntegration creates a workspace-wide or project-level webhook/bot integration.
// Workspace-wide integrations require workspace:admin; project-scoped integrations allow workspace owner/admin
// or effective project manager (project:write). Enforces HTTPS URL validation, QuotaWebhooksPerProj,
// AES-256-GCM secret encryption, and immutable audit logging.
func (s *Service) CreateIntegration(ctx context.Context, rc reqctx.RequestContext, workspaceID string, cmd CreateIntegrationCmd) (*Integration, error) {
	projectID := strings.TrimSpace(cmd.ProjectID)
	if err := s.authorizeIntegrationManage(ctx, rc, workspaceID, projectID); err != nil {
		return nil, err
	}
	kind := strings.ToLower(strings.TrimSpace(cmd.Kind))
	if !isValidIntegrationKind(kind) {
		return nil, errs.New("PHG_NOTIFY_INVALID_INPUT", http.StatusUnprocessableEntity, "INVALID_INTEGRATION_KIND", "集成类型仅支持 webhook | feishu | dingtalk | wecom")
	}
	name := strings.TrimSpace(cmd.Name)
	if nLen := utf8.RuneCountInString(name); nLen < 1 || nLen > 80 {
		return nil, errs.New("PHG_NOTIFY_INVALID_INPUT", http.StatusUnprocessableEntity, "INVALID_INTEGRATION_NAME", "集成名称长度须在 1..80 个字符之间")
	}
	targetURL, err := s.validateTargetURL(cmd.TargetURL)
	if err != nil {
		return nil, err
	}
	evList, err := normalizeSubscribedEvents(cmd.Events)
	if err != nil {
		return nil, err
	}
	enabled := true
	if cmd.Enabled != nil {
		enabled = *cmd.Enabled
	}

	secretPlain := strings.TrimSpace(cmd.Secret)
	if len(secretPlain) > 512 {
		return nil, errs.New("PHG_NOTIFY_INVALID_INPUT", http.StatusUnprocessableEntity, "SECRET_TOO_LONG", "签名密钥长度不能超过 512 字符")
	}
	secretCipher, err := s.encryptSecret(secretPlain)
	if err != nil {
		return nil, errs.New("PHG_INTERNAL_ERROR", http.StatusInternalServerError, "SECRET_ENCRYPT_FAILED", "密钥加密失败")
	}

	eventsBytes, _ := json.Marshal(evList)
	nowMs := s.nowMs()
	integID := s.idGen.newID("int", nowMs)

	txErr := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		if projectID != "" {
			var prjWs string
			if qErr := tx.QueryRowContext(txCtx,
				`SELECT workspace_id FROM phg_projects WHERE tenant_id = ? AND id = ?`,
				rc.TenantID, projectID).Scan(&prjWs); qErr != nil || prjWs != workspaceID {
				return errs.New("PHG_PRJ_NOT_FOUND", http.StatusNotFound, "PROJECT_NOT_FOUND", "项目不存在或不属于当前工作空间")
			}
			if enabled {
				if qErr := s.quota.CheckAllowance(txCtx, tx, ext.CheckReq{
					TenantID:        rc.TenantID,
					WorkspaceID:     workspaceID,
					ProjectID:       projectID,
					Item:            ext.QuotaWebhooksPerProj,
					Delta:           1,
					CurrentOverride: -1,
				}); qErr != nil {
					return qErr
				}
			}
		}

		if _, err := tx.ExecContext(txCtx, `
			INSERT INTO phg_integrations (
				id, tenant_id, workspace_id, project_id, kind, name, target_url,
				secret_cipher, events_json, enabled, created_by, created_at_ms, updated_at_ms
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			integID, rc.TenantID, workspaceID, projectID, kind, name, targetURL,
			secretCipher, string(eventsBytes), boolToInt(enabled), rc.ActorID, nowMs, nowMs); err != nil {
			return err
		}

		_, aErr := s.audit.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			KeyID:         rc.KeyID,
			Action:        "notify.integration_create",
			RiskLevel:     "L2",
			TargetType:    "integration",
			TargetID:      integID,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
			Payload: map[string]any{
				"workspaceId":       workspaceID,
				"projectId":         projectID,
				"kind":              kind,
				"name":              name,
				"enabled":           enabled,
				"events":            evList,
				"signingConfigured": secretCipher != "",
			},
		})
		return aErr
	})
	if txErr != nil {
		return nil, txErr
	}

	return &Integration{
		ID:          integID,
		TenantID:    rc.TenantID,
		WorkspaceID: workspaceID,
		ProjectID:   projectID,
		Kind:        kind,
		Name:        name,
		TargetURL:   targetURL,
		HasSecret:   secretCipher != "",
		Events:      evList,
		Enabled:     enabled,
		CreatedBy:   rc.ActorID,
		CreatedAtMs: nowMs,
		UpdatedAtMs: nowMs,
	}, nil
}

// UpdateIntegration updates an integration's metadata, secret, event subscriptions, or enabled state.
func (s *Service) UpdateIntegration(ctx context.Context, rc reqctx.RequestContext, workspaceID, integrationID string, cmd UpdateIntegrationCmd) (*Integration, error) {
	if err := s.requireWorkspaceMember(ctx, rc, workspaceID, false); err != nil {
		return nil, err
	}
	existing, err := s.loadIntegration(ctx, rc.TenantID, workspaceID, integrationID)
	if err != nil {
		return nil, err
	}
	if err := s.authorizeIntegrationManage(ctx, rc, workspaceID, existing.ProjectID); err != nil {
		return nil, err
	}
	nowMs := s.nowMs()
	var updated *Integration

	txErr := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		cur, err := loadIntegrationInTx(txCtx, tx, rc.TenantID, workspaceID, integrationID)
		if err != nil {
			return err
		}

		name := cur.Name
		if cmd.Name != nil {
			name = strings.TrimSpace(*cmd.Name)
			if nLen := utf8.RuneCountInString(name); nLen < 1 || nLen > 80 {
				return errs.New("PHG_NOTIFY_INVALID_INPUT", http.StatusUnprocessableEntity, "INVALID_INTEGRATION_NAME", "集成名称长度须在 1..80 个字符之间")
			}
		}

		targetURL := cur.TargetURL
		if cmd.TargetURL != nil && strings.TrimSpace(*cmd.TargetURL) != "" {
			u, uErr := s.validateTargetURL(*cmd.TargetURL)
			if uErr != nil {
				return uErr
			}
			targetURL = u
		}

		evList := cur.Events
		if cmd.Events != nil {
			norm, eErr := normalizeSubscribedEvents(*cmd.Events)
			if eErr != nil {
				return eErr
			}
			evList = norm
		}

		secretCipher := cur.SecretCipher
		if cmd.Secret != nil {
			plain := strings.TrimSpace(*cmd.Secret)
			if len(plain) > 512 {
				return errs.New("PHG_NOTIFY_INVALID_INPUT", http.StatusUnprocessableEntity, "SECRET_TOO_LONG", "签名密钥长度不能超过 512 字符")
			}
			enc, encErr := s.encryptSecret(plain)
			if encErr != nil {
				return errs.New("PHG_INTERNAL_ERROR", http.StatusInternalServerError, "SECRET_ENCRYPT_FAILED", "密钥加密失败")
			}
			secretCipher = enc
		}

		enabled := cur.Enabled
		if cmd.Enabled != nil {
			enabled = *cmd.Enabled
		}
		// Enforce quota when re-enabling a previously disabled project-level integration.
		if !cur.Enabled && enabled && cur.ProjectID != "" {
			if qErr := s.quota.CheckAllowance(txCtx, tx, ext.CheckReq{
				TenantID:        rc.TenantID,
				WorkspaceID:     workspaceID,
				ProjectID:       cur.ProjectID,
				Item:            ext.QuotaWebhooksPerProj,
				Delta:           1,
				CurrentOverride: -1,
			}); qErr != nil {
				return qErr
			}
		}

		eventsBytes, _ := json.Marshal(evList)
		if _, err := tx.ExecContext(txCtx, `
			UPDATE phg_integrations
			SET name = ?, target_url = ?, secret_cipher = ?, events_json = ?, enabled = ?, updated_at_ms = ?
			WHERE tenant_id = ? AND workspace_id = ? AND id = ?`,
			name, targetURL, secretCipher, string(eventsBytes), boolToInt(enabled), nowMs,
			rc.TenantID, workspaceID, integrationID); err != nil {
			return err
		}

		_, aErr := s.audit.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			KeyID:         rc.KeyID,
			Action:        "notify.integration_update",
			RiskLevel:     "L2",
			TargetType:    "integration",
			TargetID:      integrationID,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
			Payload: map[string]any{
				"workspaceId":       workspaceID,
				"projectId":         cur.ProjectID,
				"kind":              cur.Kind,
				"name":              name,
				"enabled":           enabled,
				"events":            evList,
				"signingConfigured": secretCipher != "",
			},
		})
		if aErr != nil {
			return aErr
		}

		updated = &Integration{
			ID:          cur.ID,
			TenantID:    cur.TenantID,
			WorkspaceID: cur.WorkspaceID,
			ProjectID:   cur.ProjectID,
			Kind:        cur.Kind,
			Name:        name,
			TargetURL:   targetURL,
			HasSecret:   secretCipher != "",
			Events:      evList,
			Enabled:     enabled,
			CreatedBy:   cur.CreatedBy,
			CreatedAtMs: cur.CreatedAtMs,
			UpdatedAtMs: nowMs,
		}
		return nil
	})
	if txErr != nil {
		return nil, txErr
	}
	return updated, nil
}

// DeleteIntegration removes an integration (cascading its delivery logs) and appends an audit record.
func (s *Service) DeleteIntegration(ctx context.Context, rc reqctx.RequestContext, workspaceID, integrationID string) error {
	if err := s.requireWorkspaceMember(ctx, rc, workspaceID, false); err != nil {
		return err
	}
	existing, err := s.loadIntegration(ctx, rc.TenantID, workspaceID, integrationID)
	if err != nil {
		return err
	}
	if err := s.authorizeIntegrationManage(ctx, rc, workspaceID, existing.ProjectID); err != nil {
		return err
	}
	return s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		cur, err := loadIntegrationInTx(txCtx, tx, rc.TenantID, workspaceID, integrationID)
		if err != nil {
			return err
		}
		res, err := tx.ExecContext(txCtx,
			`DELETE FROM phg_integrations WHERE tenant_id = ? AND workspace_id = ? AND id = ?`,
			rc.TenantID, workspaceID, integrationID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return errs.New("PHG_NOTIFY_NOT_FOUND", http.StatusNotFound, "INTEGRATION_NOT_FOUND", "集成配置不存在")
		}
		_, aErr := s.audit.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			KeyID:         rc.KeyID,
			Action:        "notify.integration_delete",
			RiskLevel:     "L2",
			TargetType:    "integration",
			TargetID:      integrationID,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
			Payload: map[string]any{
				"workspaceId": workspaceID,
				"projectId":   cur.ProjectID,
				"kind":        cur.Kind,
				"name":        cur.Name,
			},
		})
		return aErr
	})
}

// TestIntegration sends a live test ping through the integration and persists the delivery result.
func (s *Service) TestIntegration(ctx context.Context, rc reqctx.RequestContext, workspaceID, integrationID string) (*WebhookDelivery, error) {
	if err := s.requireWorkspaceMember(ctx, rc, workspaceID, false); err != nil {
		return nil, err
	}
	si, err := s.loadIntegration(ctx, rc.TenantID, workspaceID, integrationID)
	if err != nil {
		return nil, err
	}
	if err := s.authorizeIntegrationManage(ctx, rc, workspaceID, si.ProjectID); err != nil {
		return nil, err
	}

	nowMs := s.nowMs()
	deliveryID := s.idGen.newID("dlv", nowMs)
	ev := events.Event{
		Type:        EventSystemPing,
		TenantID:    rc.TenantID,
		WorkspaceID: workspaceID,
		ProjectID:   si.ProjectID,
		ActorID:     rc.ActorID,
		TargetType:  "integration",
		TargetID:    si.ID,
		Payload: map[string]any{
			"message":         "PhaseGrid 连接测试推送成功",
			"integrationId":   si.ID,
			"integrationName": si.Name,
		},
		AtMs: nowMs,
	}
	payloadJSON := s.buildIntegrationBody(si.Kind, deliveryID, ev,
		fmt.Sprintf("连接测试：%s", si.Name),
		"这是一条来自序格 PhaseGrid 的测试推送，用于验证机器人或 Webhook 地址与签名配置是否正常工作。",
		projectLink(si.ProjectID),
	)

	if _, err := s.db.ExecContext(ctx, `
		INSERT INTO phg_webhook_deliveries (
			id, tenant_id, integration_id, event_type, payload_json,
			status, attempt_count, next_retry_at_ms, http_status,
			response_snippet, last_error, created_at_ms, updated_at_ms
		) VALUES (?, ?, ?, ?, ?, 'pending', 0, 0, 0, '', '', ?, ?)`,
		deliveryID, rc.TenantID, si.ID, EventSystemPing, payloadJSON, nowMs, nowMs); err != nil {
		return nil, err
	}

	// Test pings do not auto-retry on failure so admins get immediate clean diagnostics.
	dlv := s.executeDelivery(ctx, si, deliveryID, EventSystemPing, payloadJSON, 1, false)
	return &dlv, nil
}

// ListDeliveries returns recent webhook delivery logs for an integration.
// Workspace-wide integrations require workspace:admin; project-bound integrations require project:write.
func (s *Service) ListDeliveries(ctx context.Context, rc reqctx.RequestContext, workspaceID, integrationID string, limit int) ([]WebhookDelivery, error) {
	if err := s.requireWorkspaceMember(ctx, rc, workspaceID, false); err != nil {
		return nil, err
	}
	si, err := s.loadIntegration(ctx, rc.TenantID, workspaceID, integrationID)
	if err != nil {
		return nil, err
	}
	if si.ProjectID == "" {
		if err := s.requireWorkspaceMember(ctx, rc, workspaceID, true); err != nil {
			return nil, err
		}
		if rc.IsKeyOrAgent() && len(rc.AllowedProjects) > 0 {
			return nil, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "PROJECT_SCOPED_KEY_FORBIDDEN", "项目受限 API 密钥不允许查看空间级投递日志")
		}
	} else {
		if err := s.authorizeProjectWrite(ctx, rc, workspaceID, si.ProjectID); err != nil {
			return nil, err
		}
	}
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, tenant_id, integration_id, event_type, payload_json,
		       status, attempt_count, next_retry_at_ms, http_status,
		       response_snippet, last_error, created_at_ms, updated_at_ms
		FROM phg_webhook_deliveries
		WHERE tenant_id = ? AND integration_id = ?
		ORDER BY created_at_ms DESC, id DESC
		LIMIT ?`,
		rc.TenantID, integrationID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]WebhookDelivery, 0)
	for rows.Next() {
		d, err := scanDeliveryRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// RedeliverWebhook manually re-executes a past webhook delivery immediately.
// Rejects disabled integrations (409 INTEGRATION_DISABLED) and already-succeeded deliveries unless force is true
// (409 DELIVERY_ALREADY_SUCCEEDED). Preserves remaining exponential backoff retries for pending deliveries.
func (s *Service) RedeliverWebhook(ctx context.Context, rc reqctx.RequestContext, workspaceID, integrationID, deliveryID string, force ...bool) (*WebhookDelivery, error) {
	if err := s.requireWorkspaceMember(ctx, rc, workspaceID, false); err != nil {
		return nil, err
	}
	si, err := s.loadIntegration(ctx, rc.TenantID, workspaceID, integrationID)
	if err != nil {
		return nil, err
	}
	if err := s.authorizeIntegrationManage(ctx, rc, workspaceID, si.ProjectID); err != nil {
		return nil, err
	}
	if !si.Enabled {
		return nil, errs.New("PHG_NOTIFY_CONFLICT", http.StatusConflict, "INTEGRATION_DISABLED", "请先启用该集成渠道后再重发")
	}
	var eventType, payloadJSON, status string
	var attemptCount int
	err = s.db.QueryRowContext(ctx, `
		SELECT event_type, payload_json, status, attempt_count
		FROM phg_webhook_deliveries
		WHERE tenant_id = ? AND integration_id = ? AND id = ?`,
		rc.TenantID, integrationID, deliveryID).Scan(&eventType, &payloadJSON, &status, &attemptCount)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errs.New("PHG_NOTIFY_NOT_FOUND", http.StatusNotFound, "DELIVERY_NOT_FOUND", "投递记录不存在")
	}
	if err != nil {
		return nil, err
	}
	isForce := len(force) > 0 && force[0]
	if status == DeliverySuccess && !isForce {
		return nil, errs.New("PHG_NOTIFY_CONFLICT", http.StatusConflict, "DELIVERY_ALREADY_SUCCEEDED", "该投递记录已成功送达，如需重复发送请确认强制重发")
	}

	nextAttempt := attemptCount + 1
	// Keep remaining backoff retries alive if a manual redelivery is triggered while still pending.
	scheduleRetry := status == DeliveryPending && attemptCount < MaxDeliveryAttempts
	dlv := s.executeDelivery(ctx, si, deliveryID, eventType, payloadJSON, nextAttempt, scheduleRetry)
	return &dlv, nil
}

// dispatchWebhooks matches enabled workspace/project integrations and delivers attempt 1.
func (s *Service) dispatchWebhooks(ctx context.Context, ev events.Event, summaryTitle, summaryBody, summaryLink string) {
	if ev.TenantID == "" || ev.WorkspaceID == "" {
		return
	}
	isPrivateProject := false
	if strings.TrimSpace(ev.ProjectID) != "" {
		var visibility string
		if err := s.db.QueryRowContext(ctx,
			`SELECT COALESCE(visibility, 'workspace') FROM phg_projects WHERE tenant_id = ? AND id = ?`,
			ev.TenantID, ev.ProjectID).Scan(&visibility); err == nil && visibility == "private" {
			isPrivateProject = true
		}
	}

	var (
		rows *sql.Rows
		err  error
	)
	if isPrivateProject {
		// NEVER dispatch events from visibility='private' projects to workspace-wide (project_id = '') integrations!
		rows, err = s.db.QueryContext(ctx, `
			SELECT id, tenant_id, workspace_id, project_id, kind, name, target_url,
			       secret_cipher, events_json, enabled, created_by, created_at_ms, updated_at_ms
			FROM phg_integrations
			WHERE tenant_id = ? AND workspace_id = ? AND enabled = 1
			  AND project_id = ?`,
			ev.TenantID, ev.WorkspaceID, ev.ProjectID)
	} else {
		rows, err = s.db.QueryContext(ctx, `
			SELECT id, tenant_id, workspace_id, project_id, kind, name, target_url,
			       secret_cipher, events_json, enabled, created_by, created_at_ms, updated_at_ms
			FROM phg_integrations
			WHERE tenant_id = ? AND workspace_id = ? AND enabled = 1
			  AND (project_id = '' OR project_id = ?)`,
			ev.TenantID, ev.WorkspaceID, ev.ProjectID)
	}
	if err != nil {
		return
	}
	var matched []storedIntegration
	for rows.Next() {
		si, err := scanIntegrationRow(rows)
		if err != nil {
			continue
		}
		if integrationMatchesEvent(si.Events, ev) {
			matched = append(matched, si)
		}
	}
	_ = rows.Close()

	if len(matched) == 0 {
		return
	}

	for _, si := range matched {
		nowMs := s.nowMs()
		deliveryID := s.idGen.newID("dlv", nowMs)
		payloadJSON := s.buildIntegrationBody(si.Kind, deliveryID, ev, summaryTitle, summaryBody, summaryLink)
		// The row is born leased: if this process dies or the in-memory pool drops the job, the
		// retry job picks the row up once the lease expires instead of leaving it pending forever.
		leaseUntil := nowMs + deliveryLeaseMs
		if _, err := s.db.ExecContext(ctx, `
			INSERT INTO phg_webhook_deliveries (
				id, tenant_id, integration_id, event_type, payload_json,
				status, attempt_count, next_retry_at_ms, http_status,
				response_snippet, last_error, created_at_ms, updated_at_ms
			) VALUES (?, ?, ?, ?, ?, 'pending', 0, ?, 0, '', '', ?, ?)`,
			deliveryID, ev.TenantID, si.ID, ev.Type, payloadJSON, leaseUntil, nowMs, nowMs); err != nil {
			continue
		}
		// Never wait on network I/O here: this runs on the shared event-bus subscriber.
		s.dispatcher.submit(ev.TenantID, deliveryID, leaseUntil)
	}
}

// ProcessDueRetries sends pending webhook deliveries whose next_retry_at_ms <= now (scheduled retries
// and rows whose send lease expired) through the shared worker pool, and waits for them.
// Called every 1 minute by the lease-protected background job "notify.webhook_retry".
func (s *Service) ProcessDueRetries(ctx context.Context) (int, error) {
	if s == nil || s.db == nil {
		return 0, nil
	}
	nowMs := s.nowMs()
	rows, err := s.db.QueryContext(ctx, `
		SELECT d.id, d.tenant_id, d.next_retry_at_ms
		FROM phg_webhook_deliveries d
		JOIN phg_integrations i ON i.id = d.integration_id AND i.tenant_id = d.tenant_id
		WHERE d.status = 'pending' AND d.next_retry_at_ms > 0 AND d.next_retry_at_ms <= ?
		ORDER BY d.next_retry_at_ms ASC
		LIMIT 50`, nowMs)
	if err != nil {
		return 0, err
	}
	var jobs []*deliveryJob
	for rows.Next() {
		var dlvID, tenantID string
		var nextRetryAtMs int64
		if err := rows.Scan(&dlvID, &tenantID, &nextRetryAtMs); err != nil {
			_ = rows.Close()
			return 0, err
		}
		jobs = append(jobs, s.dispatcher.submit(tenantID, dlvID, nextRetryAtMs))
	}
	rErr := rows.Err()
	_ = rows.Close()
	if rErr != nil {
		return 0, rErr
	}

	processed := 0
	for _, j := range jobs {
		select {
		case <-j.done:
		case <-ctx.Done():
			return processed, ctx.Err()
		}
		if j.executed {
			processed++
		}
	}
	return processed, nil
}

// runDeliveryJob is the worker-pool body: it claims the delivery row and performs one attempt.
// It reports whether an attempt was actually sent.
func (s *Service) runDeliveryJob(job *deliveryJob) bool {
	ctx := context.Background()
	var (
		si            storedIntegration
		eventType     string
		payloadJSON   string
		status        string
		attemptCount  int
		nextRetryAtMs int64
		evJSON        string
		enabled       int
	)
	err := s.db.QueryRowContext(ctx, `
		SELECT d.event_type, d.payload_json, d.status, d.attempt_count, d.next_retry_at_ms,
		       i.id, i.tenant_id, i.workspace_id, i.project_id, i.kind, i.name, i.target_url,
		       i.secret_cipher, i.events_json, i.enabled, i.created_by, i.created_at_ms, i.updated_at_ms
		FROM phg_webhook_deliveries d
		JOIN phg_integrations i ON i.id = d.integration_id AND i.tenant_id = d.tenant_id
		WHERE d.tenant_id = ? AND d.id = ?`,
		job.tenantID, job.deliveryID).Scan(
		&eventType, &payloadJSON, &status, &attemptCount, &nextRetryAtMs,
		&si.ID, &si.TenantID, &si.WorkspaceID, &si.ProjectID, &si.Kind, &si.Name, &si.TargetURL,
		&si.SecretCipher, &evJSON, &enabled, &si.CreatedBy, &si.CreatedAtMs, &si.UpdatedAtMs,
	)
	if err != nil || status != DeliveryPending || nextRetryAtMs != job.expectedNextRetryMs {
		return false
	}
	si.Enabled = enabled == 1
	si.HasSecret = si.SecretCipher != ""
	_ = json.Unmarshal([]byte(evJSON), &si.Events)

	nowMs := s.nowMs()
	if !si.Enabled {
		_, _ = s.db.ExecContext(ctx, `
			UPDATE phg_webhook_deliveries
			SET status = 'failed', next_retry_at_ms = 0, last_error = '集成已停用，停止重试', updated_at_ms = ?
			WHERE tenant_id = ? AND id = ? AND status = 'pending' AND next_retry_at_ms = ?`,
			nowMs, job.tenantID, job.deliveryID, job.expectedNextRetryMs)
		return false
	}
	// Compare-and-set on the lease value: whoever moves it first owns this attempt. Bumping
	// attempt_count guarantees the row changes, so RowsAffected is reliable on MySQL too.
	claimRes, err := s.db.ExecContext(ctx, `
		UPDATE phg_webhook_deliveries
		SET next_retry_at_ms = ?, attempt_count = attempt_count + 1, updated_at_ms = ?
		WHERE tenant_id = ? AND id = ? AND status = 'pending' AND next_retry_at_ms = ?`,
		nowMs+deliveryLeaseMs, nowMs, job.tenantID, job.deliveryID, job.expectedNextRetryMs)
	if err != nil {
		return false
	}
	if n, _ := claimRes.RowsAffected(); n != 1 {
		return false
	}
	_ = s.executeDelivery(ctx, si, job.deliveryID, eventType, payloadJSON, attemptCount+1, true)
	return true
}

func (s *Service) executeDelivery(
	ctx context.Context,
	si storedIntegration,
	deliveryID, eventType, payloadJSON string,
	attemptNum int,
	scheduleRetry bool,
) WebhookDelivery {
	nowMs := s.nowMs()
	tsSec := strconv.FormatInt(nowMs/1000, 10)
	tsMs := strconv.FormatInt(nowMs, 10)

	secret, decErr := s.decryptSecret(si.SecretCipher)
	if decErr != nil {
		return s.finalizeDelivery(ctx, si.TenantID, si.ID, deliveryID, eventType, payloadJSON, attemptNum, 0, "", "签名密钥解密失败: "+decErr.Error(), false, scheduleRetry)
	}

	reqURL := si.TargetURL
	wireBody := payloadJSON
	headers := map[string]string{
		"Content-Type": "application/json; charset=utf-8",
		"User-Agent":   "PhaseGrid-Webhook/1.0",
	}

	switch si.Kind {
	case KindWebhook:
		headers["X-PhaseGrid-Event"] = eventType
		headers["X-PhaseGrid-Timestamp"] = tsSec
		headers["X-PhaseGrid-Delivery"] = deliveryID
		if secret != "" {
			headers["X-PhaseGrid-Signature"] = SignPhaseGridWebhook(secret, tsSec, wireBody)
		}
	case KindFeishu:
		if secret != "" {
			// Inject timestamp + sign into Feishu JSON payload using fresh timestamp per attempt.
			var obj map[string]any
			if json.Unmarshal([]byte(wireBody), &obj) == nil {
				obj["timestamp"] = tsSec
				obj["sign"] = SignFeishuBot(secret, tsSec)
				if b, err := json.Marshal(obj); err == nil {
					wireBody = string(b)
				}
			}
		}
	case KindDingTalk:
		if secret != "" {
			sign := SignDingTalkBot(secret, tsMs)
			sep := "?"
			if strings.Contains(reqURL, "?") {
				sep = "&"
			}
			reqURL = reqURL + sep + "timestamp=" + tsMs + "&sign=" + url.QueryEscape(sign)
		}
	case KindWeCom:
		// WeCom uses key embedded in the webhook URL and plain markdown JSON body.
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, reqURL, bytes.NewBufferString(wireBody))
	if err != nil {
		return s.finalizeDelivery(ctx, si.TenantID, si.ID, deliveryID, eventType, payloadJSON, attemptNum, 0, "", err.Error(), false, scheduleRetry)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return s.finalizeDelivery(ctx, si.TenantID, si.ID, deliveryID, eventType, payloadJSON, attemptNum, 0, "", err.Error(), false, scheduleRetry)
	}
	defer resp.Body.Close()

	rawResp, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	snippet := truncateRunes(strings.TrimSpace(string(rawResp)), 500)

	succeeded := resp.StatusCode >= 200 && resp.StatusCode < 300
	lastErr := ""
	if !succeeded {
		lastErr = fmt.Sprintf("HTTP %d", resp.StatusCode)
	} else if si.Kind != KindWebhook && len(rawResp) > 0 {
		// IM bot APIs return HTTP 200 with a JSON errcode/code != 0 on application errors.
		var botResp struct {
			ErrCode int    `json:"errcode"`
			ErrMsg  string `json:"errmsg"`
			Code    int    `json:"code"`
			Msg     string `json:"msg"`
		}
		if json.Unmarshal(rawResp, &botResp) == nil {
			if botResp.ErrCode != 0 {
				succeeded = false
				lastErr = fmt.Sprintf("bot errcode=%d: %s", botResp.ErrCode, botResp.ErrMsg)
			} else if botResp.Code != 0 {
				succeeded = false
				lastErr = fmt.Sprintf("bot code=%d: %s", botResp.Code, botResp.Msg)
			}
		}
	}

	return s.finalizeDelivery(ctx, si.TenantID, si.ID, deliveryID, eventType, payloadJSON, attemptNum, resp.StatusCode, snippet, lastErr, succeeded, scheduleRetry)
}

func (s *Service) finalizeDelivery(
	ctx context.Context,
	tenantID, integrationID, deliveryID, eventType, payloadJSON string,
	attemptNum, httpStatus int,
	snippet, lastErr string,
	succeeded, scheduleRetry bool,
) WebhookDelivery {
	nowMs := s.nowMs()
	status := DeliverySuccess
	var nextRetryAtMs int64
	if !succeeded {
		if scheduleRetry && attemptNum < MaxDeliveryAttempts {
			status = DeliveryPending
			delayIdx := attemptNum - 1
			if delayIdx < 0 {
				delayIdx = 0
			}
			if delayIdx >= len(RetryBackoffSchedule) {
				delayIdx = len(RetryBackoffSchedule) - 1
			}
			nextRetryAtMs = nowMs + RetryBackoffSchedule[delayIdx].Milliseconds()
		} else {
			status = DeliveryFailed
			nextRetryAtMs = 0
		}
	}

	// Transport errors (*url.Error) embed the full request URL, which carries the bot token for
	// DingTalk/WeCom/Feishu. Mask before persisting: delivery logs are visible to project managers.
	lastErr = truncateRunes(strings.TrimSpace(redactURLs(lastErr)), 500)
	snippet = truncateRunes(strings.TrimSpace(snippet), 500)

	_, _ = s.db.ExecContext(ctx, `
		UPDATE phg_webhook_deliveries
		SET status = ?, attempt_count = ?, next_retry_at_ms = ?, http_status = ?,
		    response_snippet = ?, last_error = ?, updated_at_ms = ?
		WHERE tenant_id = ? AND id = ?`,
		status, attemptNum, nextRetryAtMs, httpStatus, snippet, lastErr, nowMs, tenantID, deliveryID)

	var createdAtMs int64
	_ = s.db.QueryRowContext(ctx,
		`SELECT created_at_ms FROM phg_webhook_deliveries WHERE tenant_id = ? AND id = ?`,
		tenantID, deliveryID).Scan(&createdAtMs)
	if createdAtMs == 0 {
		createdAtMs = nowMs
	}

	return WebhookDelivery{
		ID:              deliveryID,
		TenantID:        tenantID,
		IntegrationID:   integrationID,
		EventType:       eventType,
		PayloadJSON:     payloadJSON,
		Status:          status,
		AttemptCount:    attemptNum,
		NextRetryAtMs:   nextRetryAtMs,
		HTTPStatus:      httpStatus,
		ResponseSnippet: snippet,
		LastError:       lastErr,
		CreatedAtMs:     createdAtMs,
		UpdatedAtMs:     nowMs,
	}
}

func (s *Service) buildIntegrationBody(kind, deliveryID string, ev events.Event, title, body, linkURL string) string {
	fullLink := linkURL
	if strings.HasPrefix(fullLink, "/") && s.publicBaseURL != "" {
		fullLink = s.publicBaseURL + fullLink
	}
	if title == "" {
		title = fmt.Sprintf("序格 PhaseGrid：%s", eventLabel(ev.Type))
	}

	switch kind {
	case KindFeishu:
		md := fmt.Sprintf("**事件类型**：%s (`%s`)", eventLabel(ev.Type), ev.Type)
		if body != "" {
			md += "\n" + body
		}
		if fullLink != "" {
			md += fmt.Sprintf("\n[查看详情](%s)", fullLink)
		}
		payload := map[string]any{
			"msg_type": "interactive",
			"card": map[string]any{
				"config": map[string]any{"wide_screen_mode": true},
				"header": map[string]any{
					"title":    map[string]any{"tag": "plain_text", "content": title},
					"template": "indigo",
				},
				"elements": []any{
					map[string]any{
						"tag": "div",
						"text": map[string]any{
							"tag":     "lark_md",
							"content": md,
						},
					},
				},
			},
		}
		b, _ := json.Marshal(payload)
		return string(b)

	case KindDingTalk:
		md := fmt.Sprintf("### %s\n\n- 事件：%s (`%s`)", title, eventLabel(ev.Type), ev.Type)
		if body != "" {
			md += "\n- 详情：" + body
		}
		if fullLink != "" {
			md += fmt.Sprintf("\n\n[点击前往序格查看](%s)", fullLink)
		}
		payload := map[string]any{
			"msgtype": "markdown",
			"markdown": map[string]any{
				"title": title,
				"text":  md,
			},
		}
		b, _ := json.Marshal(payload)
		return string(b)

	case KindWeCom:
		md := fmt.Sprintf("### %s\n> 事件：%s (`%s`)", title, eventLabel(ev.Type), ev.Type)
		if body != "" {
			md += "\n> 详情：" + body
		}
		if fullLink != "" {
			md += fmt.Sprintf("\n[点击前往序格查看](%s)", fullLink)
		}
		payload := map[string]any{
			"msgtype": "markdown",
			"markdown": map[string]any{
				"content": md,
			},
		}
		b, _ := json.Marshal(payload)
		return string(b)

	default: // KindWebhook
		envelope := map[string]any{
			"deliveryId":  deliveryID,
			"event":       ev.Type,
			"tenantId":    ev.TenantID,
			"workspaceId": ev.WorkspaceID,
			"projectId":   ev.ProjectID,
			"actorId":     ev.ActorID,
			"targetType":  ev.TargetType,
			"targetId":    ev.TargetID,
			"changes":     ev.Changes,
			"payload":     ev.Payload,
			"atMs":        ev.AtMs,
		}
		b, _ := json.Marshal(envelope)
		return string(b)
	}
}

// ============================================================================
// Validation, matching, and DB helpers
// ============================================================================

func (s *Service) requireWorkspaceMember(ctx context.Context, rc reqctx.RequestContext, workspaceID string, requireAdmin bool) error {
	if rc.TenantID == "" || rc.ActorID == "" {
		return errs.New("PHG_AUTH_UNAUTHORIZED", http.StatusUnauthorized, "MISSING_CREDENTIALS", "未认证请求")
	}
	if strings.TrimSpace(workspaceID) == "" {
		return errs.New("PHG_NOTIFY_INVALID_INPUT", http.StatusBadRequest, "MISSING_WORKSPACE_ID", "缺少工作空间 ID")
	}
	if rc.IsKeyOrAgent() {
		if rc.BoundWorkspace != "" && rc.BoundWorkspace != workspaceID {
			return errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "API_KEY_WORKSPACE_MISMATCH", "API 密钥不允许跨工作空间访问")
		}
		if requireAdmin && !rc.HasScope("workspace:admin") {
			return errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "WORKSPACE_ADMIN_REQUIRED", "API 密钥缺少 workspace:admin 权限")
		}
	}
	if rc.PrincipalType == reqctx.PrincipalSystem {
		return nil
	}
	var role string
	if err := s.db.QueryRowContext(ctx,
		`SELECT role FROM phg_workspace_members WHERE tenant_id = ? AND workspace_id = ? AND user_id = ?`,
		rc.TenantID, workspaceID, rc.ActorID).Scan(&role); err != nil {
		return errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "WORKSPACE_MEMBER_REQUIRED", "非当前工作空间成员")
	}
	if requireAdmin && role != "owner" && role != "admin" {
		return errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "WORKSPACE_ADMIN_REQUIRED", "仅工作空间所有者或管理员可执行此操作")
	}
	return nil
}

func (s *Service) authorizeIntegrationManage(ctx context.Context, rc reqctx.RequestContext, workspaceID, projectID string) error {
	cleanPrj := strings.TrimSpace(projectID)
	if cleanPrj == "" {
		if err := s.requireWorkspaceMember(ctx, rc, workspaceID, true); err != nil {
			return err
		}
		if rc.IsKeyOrAgent() && len(rc.AllowedProjects) > 0 {
			return errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "PROJECT_SCOPED_KEY_FORBIDDEN", "项目受限 API 密钥不允许操作空间级集成配置")
		}
		return nil
	}
	if !rc.IsProjectAllowed(cleanPrj) {
		return errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "PROJECT_NOT_IN_KEY_WHITELIST", "目标项目不在 API 密钥允许范围内")
	}
	// Workspace owner/admin (or workspace:admin API key allowed on this project) always has manage rights.
	if err := s.requireWorkspaceMember(ctx, rc, workspaceID, true); err == nil {
		var prjWs string
		if qErr := s.db.QueryRowContext(ctx,
			`SELECT workspace_id FROM phg_projects WHERE tenant_id = ? AND id = ?`,
			rc.TenantID, cleanPrj).Scan(&prjWs); qErr != nil || prjWs != workspaceID {
			return errs.New("PHG_PRJ_NOT_FOUND", http.StatusNotFound, "PROJECT_NOT_FOUND", "项目不存在或不属于当前工作空间")
		}
		return nil
	}
	return s.authorizeProjectWrite(ctx, rc, workspaceID, cleanPrj)
}

func (s *Service) authorizeProjectWrite(ctx context.Context, rc reqctx.RequestContext, workspaceID, projectID string) error {
	if rc.TenantID == "" || (rc.ActorID == "" && rc.PrincipalType != reqctx.PrincipalSystem) {
		return errs.New("PHG_AUTH_UNAUTHORIZED", http.StatusUnauthorized, "MISSING_CREDENTIALS", "未认证请求")
	}
	pid := strings.TrimSpace(projectID)
	if !rc.IsProjectAllowed(pid) {
		return errs.New("PHG_PRJ_NOT_FOUND", http.StatusNotFound, "PROJECT_OUT_OF_KEY_WHITELIST", "项目不存在或不在密钥允许范围内")
	}
	if s.authz != nil {
		prjWs, _, err := s.authz.AuthorizeProjectAccess(ctx, rc, pid, "project:write")
		if err != nil {
			return err
		}
		if prjWs != workspaceID {
			return errs.New("PHG_PRJ_NOT_FOUND", http.StatusNotFound, "PROJECT_WORKSPACE_MISMATCH", "项目不属于当前工作空间")
		}
		return nil
	}
	if rc.PrincipalType == reqctx.PrincipalSystem {
		var prjWs string
		if err := s.db.QueryRowContext(ctx,
			`SELECT workspace_id FROM phg_projects WHERE tenant_id = ? AND id = ?`,
			rc.TenantID, pid).Scan(&prjWs); err != nil || prjWs != workspaceID {
			return errs.New("PHG_PRJ_NOT_FOUND", http.StatusNotFound, "PROJECT_NOT_FOUND", "项目不存在或不属于当前工作空间")
		}
		return nil
	}
	var prjWs, visibility, wsRole, prjRole string
	if err := s.db.QueryRowContext(ctx, `
		SELECT p.workspace_id, COALESCE(p.visibility, 'workspace'), wm.role, COALESCE(pm.role, '')
		FROM phg_projects p
		JOIN phg_workspace_members wm
		  ON wm.tenant_id = p.tenant_id AND wm.workspace_id = p.workspace_id AND wm.user_id = ?
		LEFT JOIN phg_project_members pm
		  ON pm.tenant_id = p.tenant_id AND pm.project_id = p.id AND pm.user_id = ?
		WHERE p.tenant_id = ? AND p.id = ?`,
		rc.ActorID, rc.ActorID, rc.TenantID, pid).Scan(&prjWs, &visibility, &wsRole, &prjRole); err != nil || prjWs != workspaceID {
		return errs.New("PHG_PRJ_NOT_FOUND", http.StatusNotFound, "PROJECT_NOT_FOUND", "项目不存在或无访问权限")
	}
	if rc.IsKeyOrAgent() && rc.BoundWorkspace != "" && rc.BoundWorkspace != prjWs {
		return errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "API_KEY_WORKSPACE_MISMATCH", "API 密钥不允许跨工作空间访问")
	}
	effectiveRole := wsRole
	if wsRole != "owner" && wsRole != "admin" {
		if prjRole != "" {
			effectiveRole = prjRole
		} else if visibility == "private" {
			return errs.New("PHG_PRJ_NOT_FOUND", http.StatusNotFound, "PROJECT_NOT_FOUND", "项目不存在或无访问权限")
		}
	}
	if effectiveRole != "owner" && effectiveRole != "admin" && effectiveRole != "manager" {
		return errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "PROJECT_WRITE_REQUIRED", "仅项目管理员或空间管理员可查看项目集成配置")
	}
	if rc.IsKeyOrAgent() && !rc.HasScope("project:write") {
		return errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "API_KEY_SCOPE_NOT_GRANTED", "API 密钥缺少所需权限: project:write")
	}
	return nil
}

// maskTargetURL redacts secret token segments from webhook/IM bot URLs returned on list responses
// while preserving scheme, host, and non-secret path prefix.
func maskTargetURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "***"
	}
	maskedQuery := ""
	if u.RawQuery != "" {
		parts := strings.Split(u.RawQuery, "&")
		for i, p := range parts {
			if k, _, ok := strings.Cut(p, "="); ok {
				parts[i] = k + "=***"
			} else {
				parts[i] = "***"
			}
		}
		maskedQuery = "?" + strings.Join(parts, "&")
	}
	path := u.Path
	if path != "" && path != "/" {
		segs := strings.Split(path, "/")
		nonEmptyIdx := make([]int, 0, len(segs))
		for i, seg := range segs {
			if seg != "" {
				nonEmptyIdx = append(nonEmptyIdx, i)
			}
		}
		if len(nonEmptyIdx) >= 2 {
			lastIdx := nonEmptyIdx[len(nonEmptyIdx)-1]
			for _, idx := range nonEmptyIdx {
				if idx == lastIdx || len(segs[idx]) >= 16 {
					segs[idx] = "***"
				}
			}
			path = strings.Join(segs, "/")
		} else if len(nonEmptyIdx) == 1 {
			idx := nonEmptyIdx[0]
			if len(segs[idx]) >= 8 {
				segs[idx] = "***"
				path = strings.Join(segs, "/")
			}
		}
	}
	return u.Scheme + "://" + u.Host + path + maskedQuery
}

func (s *Service) validateTargetURL(raw string) (string, error) {
	clean := strings.TrimSpace(raw)
	if clean == "" || len(clean) > 1024 {
		return "", errs.New("PHG_NOTIFY_INVALID_INPUT", http.StatusUnprocessableEntity, "INVALID_TARGET_URL", "Webhook 目标地址不能为空且不能超过 1024 字符")
	}
	if strings.Contains(clean, "***") {
		return "", errs.New("PHG_NOTIFY_INVALID_INPUT", http.StatusUnprocessableEntity, "MASKED_URL_NOT_ALLOWED", "请填写完整的目标地址，或留空以保持原地址不变")
	}
	u, err := url.Parse(clean)
	if err != nil || u.Host == "" {
		return "", errs.New("PHG_NOTIFY_INVALID_INPUT", http.StatusUnprocessableEntity, "INVALID_TARGET_URL", "Webhook 目标地址格式不合法")
	}
	if u.User != nil {
		return "", errs.New("PHG_NOTIFY_INVALID_INPUT", http.StatusUnprocessableEntity, "URL_CREDENTIALS_FORBIDDEN", "Webhook 目标地址不允许包含内嵌用户名或密码")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" && !(s.allowHTTPForTest && scheme == "http") {
		return "", errs.New("PHG_NOTIFY_INVALID_INPUT", http.StatusUnprocessableEntity, "HTTPS_REQUIRED", "Webhook 与群机器人地址仅允许使用 https:// 协议")
	}
	return clean, nil
}

func isValidIntegrationKind(k string) bool {
	return k == KindWebhook || k == KindFeishu || k == KindDingTalk || k == KindWeCom
}

func normalizeSubscribedEvents(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return []string{EventAll}, nil
	}
	validSet := make(map[string]struct{}, len(fullEventCatalog))
	for _, it := range fullEventCatalog {
		validSet[it.Type] = struct{}{}
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		ev := strings.TrimSpace(item)
		if ev == "" {
			continue
		}
		// Allow exact catalog entries, "*", or category prefix wildcards like "milestone.*".
		_, ok := validSet[ev]
		if !ok && strings.HasSuffix(ev, ".*") && len(ev) > 2 {
			prefix := strings.TrimSuffix(ev, "*")
			for k := range validSet {
				if strings.HasPrefix(k, prefix) {
					ok = true
					break
				}
			}
		}
		if !ok {
			return nil, errs.New("PHG_NOTIFY_INVALID_INPUT", http.StatusUnprocessableEntity, "UNKNOWN_EVENT_TYPE", "不支持订阅该事件类型："+ev)
		}
		if !slices.Contains(out, ev) {
			out = append(out, ev)
		}
	}
	if len(out) == 0 {
		return []string{EventAll}, nil
	}
	if slices.Contains(out, EventAll) {
		return []string{EventAll}, nil
	}
	return out, nil
}

func integrationMatchesEvent(subscribed []string, ev events.Event) bool {
	if len(subscribed) == 0 {
		return false
	}
	for _, sub := range subscribed {
		if sub == EventAll || sub == ev.Type {
			return true
		}
		if strings.HasSuffix(sub, ".*") {
			prefix := strings.TrimSuffix(sub, "*")
			if strings.HasPrefix(ev.Type, prefix) {
				return true
			}
		}
		// Synthetic "task.assigned" subscription matches task creation with assignee or assignee/collaborator updates.
		if sub == EventTaskAssigned && isTaskAssignmentEvent(ev) {
			return true
		}
	}
	return false
}

func isTaskAssignmentEvent(ev events.Event) bool {
	if ev.Type == events.TaskCreated {
		p := decodeTaskPayload(ev.Payload)
		return p.AssigneeID != ""
	}
	if ev.Type == events.TaskUpdated {
		if _, ok := ev.Changes[events.TaskFieldAssigneeID]; ok {
			return true
		}
		if _, ok := ev.Changes[events.TaskFieldCollaborators]; ok {
			return true
		}
	}
	return false
}

func (s *Service) loadIntegration(ctx context.Context, tenantID, workspaceID, integrationID string) (storedIntegration, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, tenant_id, workspace_id, project_id, kind, name, target_url,
		       secret_cipher, events_json, enabled, created_by, created_at_ms, updated_at_ms
		FROM phg_integrations
		WHERE tenant_id = ? AND workspace_id = ? AND id = ?`,
		tenantID, workspaceID, integrationID)
	si, err := scanIntegrationRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		return storedIntegration{}, errs.New("PHG_NOTIFY_NOT_FOUND", http.StatusNotFound, "INTEGRATION_NOT_FOUND", "集成配置不存在")
	}
	return si, err
}

func loadIntegrationInTx(ctx context.Context, tx db.Tx, tenantID, workspaceID, integrationID string) (storedIntegration, error) {
	row := tx.QueryRowContext(ctx, `
		SELECT id, tenant_id, workspace_id, project_id, kind, name, target_url,
		       secret_cipher, events_json, enabled, created_by, created_at_ms, updated_at_ms
		FROM phg_integrations
		WHERE tenant_id = ? AND workspace_id = ? AND id = ?`,
		tenantID, workspaceID, integrationID)
	si, err := scanIntegrationRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		return storedIntegration{}, errs.New("PHG_NOTIFY_NOT_FOUND", http.StatusNotFound, "INTEGRATION_NOT_FOUND", "集成配置不存在")
	}
	return si, err
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanIntegrationRow(r rowScanner) (storedIntegration, error) {
	var si storedIntegration
	var eventsJSON string
	var enabled int
	if err := r.Scan(
		&si.ID, &si.TenantID, &si.WorkspaceID, &si.ProjectID, &si.Kind, &si.Name, &si.TargetURL,
		&si.SecretCipher, &eventsJSON, &enabled, &si.CreatedBy, &si.CreatedAtMs, &si.UpdatedAtMs,
	); err != nil {
		return storedIntegration{}, err
	}
	si.Enabled = enabled == 1
	si.HasSecret = si.SecretCipher != ""
	if err := json.Unmarshal([]byte(eventsJSON), &si.Events); err != nil || len(si.Events) == 0 {
		si.Events = []string{EventAll}
	}
	return si, nil
}

func scanDeliveryRow(r rowScanner) (WebhookDelivery, error) {
	var d WebhookDelivery
	if err := r.Scan(
		&d.ID, &d.TenantID, &d.IntegrationID, &d.EventType, &d.PayloadJSON,
		&d.Status, &d.AttemptCount, &d.NextRetryAtMs, &d.HTTPStatus,
		&d.ResponseSnippet, &d.LastError, &d.CreatedAtMs, &d.UpdatedAtMs,
	); err != nil {
		return d, err
	}
	// Rows written before last_error was masked may still hold raw request URLs.
	d.LastError = redactURLs(d.LastError)
	return d, nil
}

var embeddedURLPattern = regexp.MustCompile(`https?://[^\s"'<>]+`)

// redactURLs replaces every http(s) URL inside free text with its maskTargetURL form.
func redactURLs(text string) string {
	if !strings.Contains(text, "://") {
		return text
	}
	return embeddedURLPattern.ReplaceAllStringFunc(text, maskTargetURL)
}
