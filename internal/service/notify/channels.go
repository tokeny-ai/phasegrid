package notify

import (
	"context"
	"log"
	"strings"

	"github.com/tokeny-ai/phasegrid/internal/platform/db"
)

// channelEmail is the phg_notification_sends channel for SMTP email.
const channelEmail = "email"

// channelSendRetentionMs bounds phg_notification_sends: daily reminder keys carry their date and the
// coalescing window is minutes, so two days of history covers every dedup decision.
const channelSendRetentionMs int64 = 48 * 3600 * 1000

// channelPrefs is one recipient's resolved delivery preferences for one event type.
type channelPrefs struct {
	inApp    bool
	email    bool
	dndStart int
	dndEnd   int
}

var defaultChannelPrefs = channelPrefs{inApp: true, dndStart: -1, dndEnd: -1}

// sqlPlaceholders returns "?, ?, ..." with n markers for IN lists and multi-row VALUES.
func sqlPlaceholders(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.Repeat("?, ", n-1) + "?"
}

// eligibleRecipients returns the email address of every given user who is active in tenantID and, when
// projectID is set, may see that project: a member of its workspace and, for private projects, a workspace
// owner/admin or holder of a project role. Users that fail any check are absent from the map.
func (s *Service) eligibleRecipients(ctx context.Context, tenantID, projectID string, userIDs []string) (map[string]string, error) {
	out := make(map[string]string, len(userIDs))
	if len(userIDs) == 0 {
		return out, nil
	}
	args := make([]any, 0, len(userIDs)+2)
	args = append(args, tenantID)
	var query string
	if pid := strings.TrimSpace(projectID); pid == "" {
		query = `SELECT id, email FROM phg_users
			WHERE tenant_id = ? AND status = 'active' AND id IN (` + sqlPlaceholders(len(userIDs)) + `)`
	} else {
		args = append(args, pid)
		query = `
			SELECT u.id, u.email
			FROM phg_projects p
			JOIN phg_workspace_members wm
			  ON wm.tenant_id = p.tenant_id AND wm.workspace_id = p.workspace_id
			JOIN phg_users u
			  ON u.tenant_id = p.tenant_id AND u.id = wm.user_id AND u.status = 'active'
			LEFT JOIN phg_project_members pm
			  ON pm.tenant_id = p.tenant_id AND pm.project_id = p.id AND pm.user_id = wm.user_id
			WHERE p.tenant_id = ? AND p.id = ? AND wm.user_id IN (` + sqlPlaceholders(len(userIDs)) + `)
			  AND (COALESCE(p.visibility, 'workspace') <> 'private'
			       OR wm.role IN ('owner', 'admin') OR pm.user_id IS NOT NULL)`
	}
	for _, uid := range userIDs {
		args = append(args, uid)
	}
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var uid, email string
		if err := rows.Scan(&uid, &email); err != nil {
			return nil, err
		}
		out[uid] = email
	}
	return out, rows.Err()
}

// loadChannelPrefs resolves preferences for every (user, event type) pair with one query. The DND window
// comes from the user's sentinel row and falls back to the event row's window; users without rows get
// the defaults (in-app on, email off, no DND).
func (s *Service) loadChannelPrefs(ctx context.Context, tenantID string, userIDs, eventTypes []string) (map[string]map[string]channelPrefs, error) {
	type prefRow struct{ inApp, email, dndStart, dndEnd int }
	keys := []string{dndPrefSentinelKey}
	seenKey := map[string]struct{}{dndPrefSentinelKey: {}}
	for _, et := range eventTypes {
		k := canonicalPrefKey(et)
		if _, ok := seenKey[k]; !ok {
			seenKey[k] = struct{}{}
			keys = append(keys, k)
		}
	}
	stored := make(map[string]map[string]prefRow, len(userIDs))
	if len(userIDs) > 0 {
		args := make([]any, 0, 1+len(userIDs)+len(keys))
		args = append(args, tenantID)
		for _, uid := range userIDs {
			args = append(args, uid)
		}
		for _, k := range keys {
			args = append(args, k)
		}
		rows, err := s.db.QueryContext(ctx, `
			SELECT user_id, event_type, in_app, email, dnd_start_min, dnd_end_min
			FROM phg_notification_prefs
			WHERE tenant_id = ? AND user_id IN (`+sqlPlaceholders(len(userIDs))+`)
			  AND event_type IN (`+sqlPlaceholders(len(keys))+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var uid, et string
			var r prefRow
			if err := rows.Scan(&uid, &et, &r.inApp, &r.email, &r.dndStart, &r.dndEnd); err != nil {
				_ = rows.Close()
				return nil, err
			}
			if stored[uid] == nil {
				stored[uid] = make(map[string]prefRow, len(keys))
			}
			stored[uid][et] = r
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
	}

	out := make(map[string]map[string]channelPrefs, len(userIDs))
	for _, uid := range userIDs {
		byEvent := make(map[string]channelPrefs, len(eventTypes))
		userRows := stored[uid]
		for _, et := range eventTypes {
			p := defaultChannelPrefs
			if r, ok := userRows[dndPrefSentinelKey]; ok {
				p.dndStart, p.dndEnd = r.dndStart, r.dndEnd
			}
			if r, ok := userRows[canonicalPrefKey(et)]; ok {
				p.inApp = r.inApp == 1
				p.email = r.email == 1
				if p.dndStart == -1 && r.dndStart >= 0 && r.dndEnd >= 0 {
					p.dndStart, p.dndEnd = r.dndStart, r.dndEnd
				}
			}
			byEvent[et] = p
		}
		out[uid] = byEvent
	}
	return out, nil
}

// claimChannelSend atomically records that channel delivery of dedupKey to userID is about to happen and
// reports whether this caller won it. reclaimAfterMs == 0 means once per key; otherwise a record older
// than the window can be reclaimed. The primary key makes the claim safe across instances on both engines.
func claimChannelSend(ctx context.Context, q db.Tx, tenantID, projectID, userID, channel, dedupKey string, nowMs, reclaimAfterMs int64) (bool, error) {
	if reclaimAfterMs > 0 {
		res, err := q.ExecContext(ctx, `
			UPDATE phg_notification_sends SET sent_at_ms = ?, project_id = ?
			WHERE tenant_id = ? AND user_id = ? AND channel = ? AND dedup_key = ? AND sent_at_ms < ?`,
			nowMs, projectID, tenantID, userID, channel, dedupKey, nowMs-reclaimAfterMs)
		if err != nil {
			return false, err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			return true, nil
		}
	}
	_, err := q.ExecContext(ctx, `
		INSERT INTO phg_notification_sends (tenant_id, user_id, channel, dedup_key, project_id, sent_at_ms)
		VALUES (?, ?, ?, ?, ?, ?)`,
		tenantID, userID, channel, dedupKey, projectID, nowMs)
	if db.IsUniqueConflict(err) {
		return false, nil
	}
	return err == nil, err
}

// pruneChannelSends drops send records past retention. It probes on the read pool first so a scan with
// nothing to prune never takes the SQLite writer.
func (s *Service) pruneChannelSends(ctx context.Context, nowMs int64) {
	cutoff := nowMs - channelSendRetentionMs
	var one int
	if err := s.db.QueryRowContext(ctx,
		`SELECT 1 FROM phg_notification_sends WHERE sent_at_ms < ? LIMIT 1`, cutoff).Scan(&one); err != nil {
		return
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM phg_notification_sends WHERE sent_at_ms < ?`, cutoff); err != nil {
		log.Printf("notify: prune channel sends failed: %v", err)
	}
}

// sendNotificationEmail delivers one notification email through the injected sender or SMTP.
func (s *Service) sendNotificationEmail(to, title, body, linkURL string) {
	emailBody := body
	if linkURL != "" {
		fullLink := linkURL
		if strings.HasPrefix(fullLink, "/") && s.publicBaseURL != "" {
			fullLink = s.publicBaseURL + fullLink
		}
		if emailBody != "" {
			emailBody += "\n\n查看详情：" + fullLink
		} else {
			emailBody = "查看详情：" + fullLink
		}
	}
	subject := "[序格 PhaseGrid] " + title
	if s.sendMailFunc != nil {
		if mErr := s.sendMailFunc(to, subject, emailBody); mErr != nil {
			log.Printf("notify: custom mail sender failed for %s: %v", to, mErr)
		}
		return
	}
	cfgCopy := s.smtpCfg
	sem := s.smtpSem
	go func(toAddr, subj, content string) {
		if sem != nil {
			sem <- struct{}{}
			defer func() { <-sem }()
		}
		if mErr := sendEmailSMTP(cfgCopy, toAddr, subj, content); mErr != nil {
			log.Printf("notify: smtp send to %s failed: %v", toAddr, mErr)
		}
	}(to, subject, emailBody)
}
