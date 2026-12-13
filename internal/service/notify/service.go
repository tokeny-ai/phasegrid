package notify

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/ext"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
	"github.com/tokeny-ai/phasegrid/internal/platform/safenet"
)

// Service owns in-app notifications, user preferences/DND, SSE live streaming, reminder scanning,
// SMTP email delivery, IM group bots, and outbound signed webhooks.
type Service struct {
	db               *db.DBBundle
	authz            ProjectAuthorizer
	quota            ext.QuotaPolicyGuard
	audit            ext.AuditLogger
	encKey           [32]byte
	publicBaseURL    string
	smtpCfg          SMTPConfig
	smtpSem          chan struct{}
	httpClient       *http.Client
	allowHTTPForTest bool
	sendMailFunc     func(to, subject, body string) error
	nowFunc          func() int64
	loc              *time.Location
	idGen            localIDGen
	sse              *SSEHub
	dispatcher       *deliveryDispatcher
}

// NewService constructs a ready-to-use notify Service with safe defaults.
func NewService(cfg Config) *Service {
	qg := cfg.Quota
	if qg == nil {
		qg = ext.PermissiveQuotaGuard{}
	}
	al := cfg.Audit
	if al == nil {
		al = ext.NoopAuditLogger{}
	}
	nf := cfg.NowFunc
	if nf == nil {
		nf = func() int64 { return time.Now().UTC().UnixMilli() }
	}
	pub := strings.TrimRight(strings.TrimSpace(cfg.PublicBaseURL), "/")
	keySeed := cfg.MasterKey
	if len(keySeed) == 0 {
		keySeed = make([]byte, 32)
		_, _ = rand.Read(keySeed)
	}
	encKey := sha256.Sum256(keySeed)

	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = safenet.NewSafeHTTPClient(safenet.ClientOptions{
			Timeout:          8 * time.Second,
			DisableKeepAlive: true,
		})
	}
	loc := cfg.Location
	if loc == nil {
		loaded, err := time.LoadLocation("Asia/Shanghai")
		if err != nil {
			loaded = time.FixedZone("Asia/Shanghai", 8*3600)
		}
		loc = loaded
	}

	s := &Service{
		db:               cfg.DB,
		authz:            cfg.Auth,
		quota:            qg,
		audit:            al,
		encKey:           encKey,
		publicBaseURL:    pub,
		smtpCfg:          cfg.SMTP,
		smtpSem:          make(chan struct{}, 8),
		httpClient:       httpClient,
		allowHTTPForTest: cfg.AllowHTTPForTest,
		sendMailFunc:     cfg.SendMailFunc,
		nowFunc:          nf,
		loc:              loc,
		sse:              NewSSEHub(),
	}
	s.dispatcher = newDeliveryDispatcher(s.runDeliveryJob)
	return s
}

func requireHumanSession(rc reqctx.RequestContext) error {
	if rc.TenantID == "" || rc.ActorID == "" {
		return errs.New("PHG_AUTH_UNAUTHORIZED", http.StatusUnauthorized, "MISSING_CREDENTIALS", "未认证请求")
	}
	if rc.IsKeyOrAgent() {
		return errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "HUMAN_SESSION_REQUIRED", "站内通知与偏好设置仅允许人类登录会话访问")
	}
	return nil
}

func (s *Service) nowMs() int64 { return s.nowFunc() }

// SMTPEnabled reports whether SMTP email notifications are configured on this server.
func (s *Service) SMTPEnabled() bool {
	return s.smtpCfg.Enabled() || s.sendMailFunc != nil
}

// SubscribeSSE subscribes a user's live notification stream.
func (s *Service) SubscribeSSE(tenantID, userID string) (<-chan Notification, func()) {
	return s.sse.Subscribe(tenantID, userID)
}

// SSEHub exposes the underlying live hub for diagnostics and unit tests.
func (s *Service) SSEHub() *SSEHub { return s.sse }

// CreateNotification persists an in-app notification (honoring user preferences, DND, 5-minute unread
// coalescing, and daily reminder deduplication) and pushes live SSE / SMTP email when permitted.
// Email keeps its own dedup record, so it never depends on whether the in-app channel is enabled.
func (s *Service) CreateNotification(ctx context.Context, in CreateNotificationInput) (*Notification, bool, error) {
	if s.db == nil || in.TenantID == "" || in.UserID == "" || strings.TrimSpace(in.Title) == "" {
		return nil, false, nil
	}
	category := in.Category
	switch category {
	case CategoryMention, CategoryAssign, CategoryWatch, CategoryReminder, CategoryApproval, CategorySystem:
	default:
		category = CategorySystem
	}

	// Recipient must be active in the tenant and, for project-scoped notifications, an eligible
	// workspace/project member (P1-2).
	eligible, err := s.eligibleRecipients(ctx, in.TenantID, in.ProjectID, []string{in.UserID})
	if err != nil {
		return nil, false, nil
	}
	userEmail, ok := eligible[in.UserID]
	if !ok {
		return nil, false, nil
	}

	prefs := s.resolveUserChannelPrefs(ctx, in.TenantID, in.UserID, in.EventType)
	nowMs := s.nowMs()
	localNow := time.UnixMilli(nowMs).In(s.loc)
	inDND := IsInDND(localNow.Hour()*60+localNow.Minute(), prefs.dndStart, prefs.dndEnd)

	title := truncateRunes(strings.TrimSpace(in.Title), 220)
	body := truncateRunes(strings.TrimSpace(in.Body), 2000)
	linkURL := truncateRunes(strings.TrimSpace(in.LinkURL), 500)
	dedupKey := truncateRunes(strings.TrimSpace(in.DedupKey), 180)

	var persisted *Notification
	var createdOrUpdated, inserted bool

	if prefs.inApp {
		txErr := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
			// Daily reminder deduplication: never notify twice for the same dedupKey on the same day,
			// even if the user already marked the earlier reminder as read.
			if in.DeduplicateDaily && dedupKey != "" {
				var cnt int
				if err := tx.QueryRowContext(txCtx,
					`SELECT COUNT(1) FROM phg_notifications WHERE tenant_id = ? AND user_id = ? AND dedup_key = ?`,
					in.TenantID, in.UserID, dedupKey).Scan(&cnt); err != nil {
					return err
				}
				if cnt > 0 {
					return nil
				}
			}

			notif := Notification{
				TenantID:    in.TenantID,
				WorkspaceID: in.WorkspaceID,
				ProjectID:   in.ProjectID,
				UserID:      in.UserID,
				Category:    category,
				EventType:   in.EventType,
				Title:       title,
				Body:        body,
				LinkURL:     linkURL,
				DedupKey:    dedupKey,
				CreatedAtMs: nowMs,
			}

			// 5-minute coalescing for unread notifications sharing (tenant_id, user_id, dedup_key).
			if !in.DeduplicateDaily && dedupKey != "" {
				cutoff := nowMs - CoalesceWindowMs
				var existingID string
				qErr := tx.QueryRowContext(txCtx, `
					SELECT id FROM phg_notifications
					WHERE tenant_id = ? AND user_id = ? AND dedup_key = ? AND is_read = 0 AND created_at_ms >= ?
					ORDER BY created_at_ms DESC LIMIT 1`,
					in.TenantID, in.UserID, dedupKey, cutoff).Scan(&existingID)
				if qErr == nil && existingID != "" {
					if _, err := tx.ExecContext(txCtx, `
						UPDATE phg_notifications
						SET title = ?, body = ?, link_url = ?, created_at_ms = ?
						WHERE tenant_id = ? AND id = ?`,
						title, body, linkURL, nowMs, in.TenantID, existingID); err != nil {
						return err
					}
					notif.ID = existingID
					persisted = &notif
					createdOrUpdated = true
					return nil
				}
			}

			notif.ID = s.idGen.newID("ntf", nowMs)
			if _, err := tx.ExecContext(txCtx, `
				INSERT INTO phg_notifications (
					id, tenant_id, workspace_id, project_id, user_id,
					category, event_type, title, body, link_url,
					dedup_key, is_read, read_at_ms, created_at_ms
				) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, 0, ?)`,
				notif.ID, in.TenantID, in.WorkspaceID, in.ProjectID, in.UserID,
				category, in.EventType, title, body, linkURL,
				dedupKey, nowMs); err != nil {
				return err
			}
			persisted = &notif
			createdOrUpdated = true
			inserted = true
			return nil
		})
		if txErr != nil {
			return nil, false, txErr
		}
		if createdOrUpdated && persisted != nil && !inDND {
			s.sse.Publish(*persisted)
		}
	}

	// Optional SMTP email channel, skipped during DND (a later reminder scan retries it).
	shouldEmail := prefs.email && s.SMTPEnabled() && !inDND && userEmail != ""
	if shouldEmail {
		switch {
		case in.DeduplicateDaily && dedupKey != "":
			// The key carries the day: email at most once per key, whatever the in-app preference.
			shouldEmail, err = claimChannelSend(ctx, s.db, in.TenantID, in.ProjectID, in.UserID, channelEmail, dedupKey, nowMs, 0)
		case prefs.inApp:
			// A 5-minute merge only refreshes the unread row; the email went out when it was created.
			shouldEmail = inserted
		case dedupKey != "":
			// No in-app row to merge into: coalesce email on its own send record instead.
			shouldEmail, err = claimChannelSend(ctx, s.db, in.TenantID, in.ProjectID, in.UserID, channelEmail, dedupKey, nowMs, CoalesceWindowMs)
		}
		if err != nil {
			log.Printf("notify: email dedup claim failed for %s: %v", in.UserID, err)
			shouldEmail = false
		}
	}
	if shouldEmail {
		s.sendNotificationEmail(userEmail, title, body, linkURL)
	}

	return persisted, createdOrUpdated, nil
}

// ListNotifications lists a user's notifications filtered by tab (all|unread|mention|approval) along with total unreadCount.
func (s *Service) ListNotifications(ctx context.Context, rc reqctx.RequestContext, tab string, limit int) (*NotificationListResult, error) {
	if err := requireHumanSession(rc); err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}

	where := `WHERE tenant_id = ? AND user_id = ?`
	args := []any{rc.TenantID, rc.ActorID}
	switch strings.ToLower(strings.TrimSpace(tab)) {
	case "", "all":
	case "unread":
		where += ` AND is_read = 0`
	case "mention":
		where += ` AND category = 'mention'`
	case "approval":
		where += ` AND category = 'approval'`
	default:
		return nil, errs.New("PHG_NOTIFY_INVALID_INPUT", http.StatusUnprocessableEntity, "INVALID_TAB", "tab 仅支持 all|unread|mention|approval")
	}

	query := fmt.Sprintf(`
		SELECT id, tenant_id, workspace_id, project_id, user_id,
		       category, event_type, title, body, link_url,
		       dedup_key, is_read, read_at_ms, created_at_ms
		FROM phg_notifications
		%s
		ORDER BY created_at_ms DESC, id DESC
		LIMIT ?`, where)
	args = append(args, limit)

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	list := make([]Notification, 0)
	for rows.Next() {
		var n Notification
		var isRead int
		if err := rows.Scan(
			&n.ID, &n.TenantID, &n.WorkspaceID, &n.ProjectID, &n.UserID,
			&n.Category, &n.EventType, &n.Title, &n.Body, &n.LinkURL,
			&n.DedupKey, &isRead, &n.ReadAtMs, &n.CreatedAtMs,
		); err != nil {
			return nil, err
		}
		n.IsRead = isRead == 1
		list = append(list, n)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	unread, err := s.UnreadCount(ctx, rc.TenantID, rc.ActorID)
	if err != nil {
		return nil, err
	}
	return &NotificationListResult{
		Notifications: list,
		UnreadCount:   unread,
	}, nil
}

// UnreadCount returns the count of unread notifications for a user within their tenant.
func (s *Service) UnreadCount(ctx context.Context, tenantID, userID string) (int, error) {
	var cnt int
	err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(1) FROM phg_notifications WHERE tenant_id = ? AND user_id = ? AND is_read = 0`,
		tenantID, userID).Scan(&cnt)
	return cnt, err
}

// MarkNotificationRead marks one notification belonging to (rc.TenantID, rc.ActorID) as read.
func (s *Service) MarkNotificationRead(ctx context.Context, rc reqctx.RequestContext, notificationID string) (int, error) {
	if err := requireHumanSession(rc); err != nil {
		return 0, err
	}
	cleanID := strings.TrimSpace(notificationID)
	if cleanID == "" {
		return 0, errs.New("PHG_NOTIFY_NOT_FOUND", http.StatusNotFound, "NOTIFICATION_NOT_FOUND", "通知不存在")
	}
	nowMs := s.nowMs()
	var existed int
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(1) FROM phg_notifications WHERE tenant_id = ? AND user_id = ? AND id = ?`,
		rc.TenantID, rc.ActorID, cleanID).Scan(&existed); err != nil {
		return 0, err
	}
	if existed == 0 {
		return 0, errs.New("PHG_NOTIFY_NOT_FOUND", http.StatusNotFound, "NOTIFICATION_NOT_FOUND", "通知不存在或无权操作")
	}
	if _, err := s.db.ExecContext(ctx, `
		UPDATE phg_notifications
		SET is_read = 1, read_at_ms = CASE WHEN read_at_ms = 0 THEN ? ELSE read_at_ms END
		WHERE tenant_id = ? AND user_id = ? AND id = ?`,
		nowMs, rc.TenantID, rc.ActorID, cleanID); err != nil {
		return 0, err
	}
	return s.UnreadCount(ctx, rc.TenantID, rc.ActorID)
}

// MarkAllNotificationsRead marks every unread notification for (rc.TenantID, rc.ActorID) as read.
func (s *Service) MarkAllNotificationsRead(ctx context.Context, rc reqctx.RequestContext) (int64, error) {
	if err := requireHumanSession(rc); err != nil {
		return 0, err
	}
	nowMs := s.nowMs()
	res, err := s.db.ExecContext(ctx, `
		UPDATE phg_notifications
		SET is_read = 1, read_at_ms = ?
		WHERE tenant_id = ? AND user_id = ? AND is_read = 0`,
		nowMs, rc.TenantID, rc.ActorID)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// MarkUnread marks one notification belonging to (rc.TenantID, rc.ActorID) back to unread.
func (s *Service) MarkUnread(ctx context.Context, rc reqctx.RequestContext, notificationID string) (int, error) {
	if err := requireHumanSession(rc); err != nil {
		return 0, err
	}
	cleanID := strings.TrimSpace(notificationID)
	if cleanID == "" {
		return 0, errs.New("PHG_NOTIFY_NOT_FOUND", http.StatusNotFound, "NOTIFICATION_NOT_FOUND", "通知不存在")
	}
	var existed int
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(1) FROM phg_notifications WHERE tenant_id = ? AND user_id = ? AND id = ?`,
		rc.TenantID, rc.ActorID, cleanID).Scan(&existed); err != nil {
		return 0, err
	}
	if existed == 0 {
		return 0, errs.New("PHG_NOTIFY_NOT_FOUND", http.StatusNotFound, "NOTIFICATION_NOT_FOUND", "通知不存在或无权操作")
	}
	if _, err := s.db.ExecContext(ctx, `
		UPDATE phg_notifications
		SET is_read = 0, read_at_ms = 0
		WHERE tenant_id = ? AND user_id = ? AND id = ?`,
		rc.TenantID, rc.ActorID, cleanID); err != nil {
		return 0, err
	}
	return s.UnreadCount(ctx, rc.TenantID, rc.ActorID)
}

// MarkUnreadBatch marks a batch of notifications belonging to (rc.TenantID, rc.ActorID) back to unread.
func (s *Service) MarkUnreadBatch(ctx context.Context, rc reqctx.RequestContext, ids []string) (int64, int, error) {
	if err := requireHumanSession(rc); err != nil {
		return 0, 0, err
	}
	seen := make(map[string]struct{}, len(ids))
	clean := make([]string, 0, len(ids))
	for _, raw := range ids {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		clean = append(clean, id)
	}
	if len(clean) > 200 {
		return 0, 0, errs.New("PHG_NOTIFY_INVALID_INPUT", http.StatusUnprocessableEntity, "TOO_MANY_IDS", "单次最多批量标为未读 200 条通知")
	}
	if len(clean) == 0 {
		unread, err := s.UnreadCount(ctx, rc.TenantID, rc.ActorID)
		return 0, unread, err
	}
	placeholders := make([]string, len(clean))
	args := make([]any, 0, 2+len(clean))
	args = append(args, rc.TenantID, rc.ActorID)
	for i, id := range clean {
		placeholders[i] = "?"
		args = append(args, id)
	}
	res, err := s.db.ExecContext(ctx, `
		UPDATE phg_notifications
		SET is_read = 0, read_at_ms = 0
		WHERE tenant_id = ? AND user_id = ? AND is_read = 1
		  AND id IN (`+strings.Join(placeholders, ",")+`)`,
		args...)
	if err != nil {
		return 0, 0, err
	}
	updated, _ := res.RowsAffected()
	unread, err := s.UnreadCount(ctx, rc.TenantID, rc.ActorID)
	if err != nil {
		return updated, 0, err
	}
	return updated, unread, nil
}

// GetNotificationPrefs returns the user's notification channel preferences, DND window, and smtpEnabled flag.
func (s *Service) GetNotificationPrefs(ctx context.Context, rc reqctx.RequestContext) (*NotificationPrefsDTO, error) {
	if err := requireHumanSession(rc); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT event_type, in_app, email, dnd_start_min, dnd_end_min
		FROM phg_notification_prefs
		WHERE tenant_id = ? AND user_id = ?`,
		rc.TenantID, rc.ActorID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	type storedRow struct {
		inApp bool
		email bool
	}
	byType := make(map[string]storedRow)
	dndStart, dndEnd := -1, -1
	for rows.Next() {
		var evType string
		var inApp, email, ds, de int
		if err := rows.Scan(&evType, &inApp, &email, &ds, &de); err != nil {
			return nil, err
		}
		if evType == dndPrefSentinelKey {
			dndStart, dndEnd = ds, de
			continue
		}
		if dndStart == -1 && ds >= 0 && de >= 0 {
			dndStart, dndEnd = ds, de
		}
		byType[evType] = storedRow{inApp: inApp == 1, email: email == 1}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	rules := make([]NotificationPrefRule, 0, len(defaultPrefCatalog))
	for _, item := range defaultPrefCatalog {
		rule := NotificationPrefRule{
			EventType: item.Type,
			Label:     item.Label,
			Category:  item.Category,
			InApp:     true,
			Email:     false,
		}
		if st, ok := byType[item.Type]; ok {
			rule.InApp = st.inApp
			rule.Email = st.email
		}
		rules = append(rules, rule)
	}

	return &NotificationPrefsDTO{
		SMTPEnabled: s.SMTPEnabled(),
		DNDStartMin: dndStart,
		DNDEndMin:   dndEnd,
		Rules:       rules,
	}, nil
}

// UpdateNotificationPrefs persists per-event channel toggles and quiet-hours DND window.
func (s *Service) UpdateNotificationPrefs(ctx context.Context, rc reqctx.RequestContext, cmd UpdateNotificationPrefsCmd) (*NotificationPrefsDTO, error) {
	if err := requireHumanSession(rc); err != nil {
		return nil, err
	}

	// Read current DND values so partial updates without DND fields keep them intact.
	cur, err := s.GetNotificationPrefs(ctx, rc)
	if err != nil {
		return nil, err
	}
	dndStart := cur.DNDStartMin
	dndEnd := cur.DNDEndMin
	if cmd.DNDStartMin != nil {
		dndStart = *cmd.DNDStartMin
	}
	if cmd.DNDEndMin != nil {
		dndEnd = *cmd.DNDEndMin
	}
	if (dndStart < -1 || dndStart > 1439) || (dndEnd < -1 || dndEnd > 1439) {
		return nil, errs.New("PHG_NOTIFY_INVALID_INPUT", http.StatusUnprocessableEntity, "INVALID_DND_WINDOW", "免打扰时段须为 -1（关闭）或 0..1439 分钟")
	}
	if (dndStart == -1) != (dndEnd == -1) {
		return nil, errs.New("PHG_NOTIFY_INVALID_INPUT", http.StatusUnprocessableEntity, "INCOMPLETE_DND_WINDOW", "免打扰开始与结束时间必须同时设置或同时关闭")
	}

	allowedPrefTypes := make(map[string]struct{}, len(defaultPrefCatalog))
	for _, it := range defaultPrefCatalog {
		allowedPrefTypes[it.Type] = struct{}{}
	}
	for _, r := range cmd.Rules {
		if _, ok := allowedPrefTypes[r.EventType]; !ok {
			return nil, errs.New("PHG_NOTIFY_INVALID_INPUT", http.StatusUnprocessableEntity, "UNKNOWN_PREF_EVENT_TYPE", "不支持的通知事件类型："+r.EventType)
		}
	}

	nowMs := s.nowMs()
	err = s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		// Standard cross-dialect upsert (UPDATE then INSERT) so SQLite & MySQL behave identically.
		if err := upsertPrefRow(txCtx, tx, rc.TenantID, rc.ActorID, dndPrefSentinelKey, 1, 0, dndStart, dndEnd, nowMs); err != nil {
			return err
		}
		// Keep DND columns synchronized across existing rule rows.
		if _, err := tx.ExecContext(txCtx, `
			UPDATE phg_notification_prefs
			SET dnd_start_min = ?, dnd_end_min = ?, updated_at_ms = ?
			WHERE tenant_id = ? AND user_id = ?`,
			dndStart, dndEnd, nowMs, rc.TenantID, rc.ActorID); err != nil {
			return err
		}
		for _, r := range cmd.Rules {
			if err := upsertPrefRow(txCtx, tx, rc.TenantID, rc.ActorID, r.EventType, boolToInt(r.InApp), boolToInt(r.Email), dndStart, dndEnd, nowMs); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.GetNotificationPrefs(ctx, rc)
}

func upsertPrefRow(ctx context.Context, tx db.Tx, tenantID, userID, eventType string, inApp, email, dndStart, dndEnd int, nowMs int64) error {
	var cnt int
	if err := tx.QueryRowContext(ctx, `
		SELECT COUNT(1) FROM phg_notification_prefs
		WHERE tenant_id = ? AND user_id = ? AND event_type = ?`,
		tenantID, userID, eventType).Scan(&cnt); err != nil {
		return err
	}
	if cnt > 0 {
		_, err := tx.ExecContext(ctx, `
			UPDATE phg_notification_prefs
			SET in_app = ?, email = ?, dnd_start_min = ?, dnd_end_min = ?, updated_at_ms = ?
			WHERE tenant_id = ? AND user_id = ? AND event_type = ?`,
			inApp, email, dndStart, dndEnd, nowMs, tenantID, userID, eventType)
		return err
	}
	_, err := tx.ExecContext(ctx, `
		INSERT INTO phg_notification_prefs (
			tenant_id, user_id, event_type, in_app, email, dnd_start_min, dnd_end_min, updated_at_ms
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		tenantID, userID, eventType, inApp, email, dndStart, dndEnd, nowMs)
	return err
}

func (s *Service) resolveUserChannelPrefs(ctx context.Context, tenantID, userID, eventType string) channelPrefs {
	byUser, err := s.loadChannelPrefs(ctx, tenantID, []string{userID}, []string{eventType})
	if err != nil {
		return defaultChannelPrefs
	}
	return byUser[userID][eventType]
}

func canonicalPrefKey(eventType string) string {
	switch eventType {
	case EventRaidUpdated:
		return EventRaidCreated
	case EventTaskWatcherAdded, EventAttachmentAdded:
		return "task.status_changed"
	case "milestone.signed_off", "milestone.updated":
		return EventReminderMilestoneAlert
	default:
		return eventType
	}
}
