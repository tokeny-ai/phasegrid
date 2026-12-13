package taskcollab

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/events"
	"github.com/tokeny-ai/phasegrid/internal/platform/ext"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
)

const (
	maxCommentRunes       = 4000
	maxCommentAttachments = 10
	maxCommentsPerTask    = 500
)

// mentionTokenRe matches the cross-module mention format `@[显示名](user:<userId>)` (D09-module-rules.md).
var mentionTokenRe = regexp.MustCompile(`@\[[^\[\]\r\n]{1,64}\]\(user:([a-zA-Z0-9_-]{4,64})\)`)

type CommentMentionDTO struct {
	UserID      string `json:"userId"`
	DisplayName string `json:"displayName"`
	AvatarColor string `json:"avatarColor,omitempty"`
}

type UserSummaryDTO struct {
	UserID      string `json:"userId"`
	DisplayName string `json:"displayName"`
	AvatarColor string `json:"avatarColor"`
}

type CommentDTO struct {
	ID            string              `json:"id"`
	ProjectID     string              `json:"projectId"`
	TaskID        string              `json:"taskId"`
	AuthorID      string              `json:"authorId"`
	AuthorName    string              `json:"authorName"`
	AuthorColor   string              `json:"authorColor"`
	Body          string              `json:"body"`
	AttachmentIDs []string            `json:"attachmentIds"`
	Attachments   []AttachmentDTO     `json:"attachments"`
	Mentions      []CommentMentionDTO `json:"mentions"`
	CreatedAtMs   int64               `json:"createdAtMs"`
	UpdatedAtMs   int64               `json:"updatedAtMs"`
}

type CreateCommentInput struct {
	ProjectID     string
	TaskID        string
	Body          string
	AttachmentIDs []string
}

// ExtractMentionUserIDs parses unique user IDs from `@[displayName](user:<userId>)` tokens in order.
func ExtractMentionUserIDs(body string) []string {
	matches := mentionTokenRe.FindAllStringSubmatch(body, -1)
	if len(matches) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(matches))
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		if len(m) < 2 {
			continue
		}
		uid := m[1]
		if !seen[uid] {
			seen[uid] = true
			out = append(out, uid)
		}
	}
	return out
}

func containsUnsafeCommentChars(s string) bool {
	for _, r := range s {
		if isBidiControl(r) {
			return true
		}
		if (r < 0x20 && r != '\n' && r != '\r' && r != '\t') || r == 0x7f {
			return true
		}
	}
	return false
}

// CreateComment persists a rich comment in phg_comments, inserts valid tenant mentions into
// phg_comment_mentions in the SAME transaction, appends an audit trail, and publishes events.CommentCreated.
func (s *Service) CreateComment(ctx context.Context, rc reqctx.RequestContext, in CreateCommentInput) (*CommentDTO, error) {
	if rc.TenantID == "" || rc.ActorID == "" {
		return nil, errs.New("PHG_AUTH_UNAUTHORIZED", http.StatusUnauthorized, "MISSING_CREDENTIALS", "缺少认证上下文")
	}
	cleanBody := strings.TrimSpace(in.Body)
	dedupAtts := dedupNonEmpty(in.AttachmentIDs)
	if len(dedupAtts) > maxCommentAttachments {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "TOO_MANY_COMMENT_ATTACHMENTS", "单条评论最多关联 10 个附件")
	}
	if cleanBody == "" && len(dedupAtts) == 0 {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "EMPTY_COMMENT", "评论内容与附件不能同时为空")
	}
	if utf8.RuneCountInString(cleanBody) > maxCommentRunes {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "COMMENT_TOO_LONG", "评论内容不得超过 4000 字符")
	}
	if containsUnsafeCommentChars(cleanBody) {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "UNSAFE_CONTROL_OR_BIDI_CHAR", "评论包含非法控制字符或双向覆盖字符")
	}

	attIDsJSONBytes, err := json.Marshal(dedupAtts)
	if err != nil {
		return nil, err
	}
	candidateMentionIDs := ExtractMentionUserIDs(cleanBody)
	now := s.nowFunc()
	commentID := s.newEntityID("cmt")

	var out *CommentDTO
	err = s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		wsID, err := s.verifyProjectWritable(txCtx, tx, rc.TenantID, in.ProjectID, "发布协作评论")
		if err != nil {
			return err
		}
		var taskTitle string
		if err := tx.QueryRowContext(txCtx,
			`SELECT title FROM phg_tasks WHERE tenant_id = ? AND project_id = ? AND id = ?`,
			rc.TenantID, in.ProjectID, in.TaskID,
		).Scan(&taskTitle); err != nil {
			if errors.Is(err, db.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
				return errs.New(CodeNotFound, http.StatusNotFound, "TASK_NOT_FOUND", "任务不存在")
			}
			return err
		}

		var existingCnt int
		if err := tx.QueryRowContext(txCtx,
			`SELECT COUNT(1) FROM phg_comments WHERE tenant_id = ? AND project_id = ? AND task_id = ? AND deleted_at_ms = 0`,
			rc.TenantID, in.ProjectID, in.TaskID,
		).Scan(&existingCnt); err == nil && existingCnt >= maxCommentsPerTask {
			return errs.New(CodeInvalidInput, http.StatusConflict, "TASK_COMMENT_CAP_REACHED", "单个任务最多保留 500 条协作评论")
		}

		// Verify all referenced attachments belong to the same tenant and project.
		hydratedAtts := make([]AttachmentDTO, 0, len(dedupAtts))
		for _, aid := range dedupAtts {
			attRow, aErr := s.loadAttachmentRow(txCtx, tx, rc.TenantID, in.ProjectID, aid)
			if aErr != nil {
				return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_COMMENT_ATTACHMENT", "引用的附件不存在或不属于当前项目")
			}
			var uName, uColor string
			_ = tx.QueryRowContext(txCtx, `SELECT display_name, avatar_color FROM phg_users WHERE tenant_id = ? AND id = ?`,
				rc.TenantID, attRow.UploadedBy).Scan(&uName, &uColor)
			hydratedAtts = append(hydratedAtts, *s.toAttachmentDTO(*attRow, uName, uColor))
		}

		// Resolve valid active workspace members (and private project members) mentioned in the body.
		var visibility string
		_ = tx.QueryRowContext(txCtx,
			`SELECT visibility FROM phg_projects WHERE tenant_id = ? AND id = ?`,
			rc.TenantID, in.ProjectID,
		).Scan(&visibility)

		validMentions := make([]CommentMentionDTO, 0, len(candidateMentionIDs))
		mentionUserIDs := make([]string, 0, len(candidateMentionIDs))
		for _, uid := range candidateMentionIDs {
			var dName, dColor, wmRole string
			if mErr := tx.QueryRowContext(txCtx, `
				SELECT u.display_name, u.avatar_color, wm.role
				FROM phg_users u
				JOIN phg_workspace_members wm ON wm.tenant_id = u.tenant_id AND wm.workspace_id = ? AND wm.user_id = u.id
				WHERE u.tenant_id = ? AND u.id = ? AND u.status = 'active'`,
				wsID, rc.TenantID, uid,
			).Scan(&dName, &dColor, &wmRole); mErr == nil {
				if visibility == "private" && wmRole != "owner" && wmRole != "admin" {
					var prjMemberCnt int
					if pErr := tx.QueryRowContext(txCtx, `
						SELECT COUNT(1) FROM phg_project_members
						WHERE tenant_id = ? AND project_id = ? AND user_id = ?`,
						rc.TenantID, in.ProjectID, uid,
					).Scan(&prjMemberCnt); pErr != nil || prjMemberCnt == 0 {
						continue
					}
				}
				if dColor == "" {
					dColor = "#4F46E5"
				}
				validMentions = append(validMentions, CommentMentionDTO{
					UserID:      uid,
					DisplayName: dName,
					AvatarColor: dColor,
				})
				mentionUserIDs = append(mentionUserIDs, uid)
			}
		}

		if _, err := tx.ExecContext(txCtx, `
			INSERT INTO phg_comments (
				id, tenant_id, workspace_id, project_id, task_id, author_id,
				body, attachment_ids_json, created_at_ms, updated_at_ms, deleted_at_ms
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0)`,
			commentID, rc.TenantID, wsID, in.ProjectID, in.TaskID, rc.ActorID,
			cleanBody, string(attIDsJSONBytes), now, now,
		); err != nil {
			return err
		}

		for _, m := range validMentions {
			if _, err := tx.ExecContext(txCtx, `
				INSERT INTO phg_comment_mentions (
					tenant_id, project_id, task_id, comment_id, user_id, created_at_ms
				) VALUES (?, ?, ?, ?, ?, ?)`,
				rc.TenantID, in.ProjectID, in.TaskID, commentID, m.UserID, now,
			); err != nil {
				return err
			}
		}

		if _, err := s.audit.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			KeyID:         rc.KeyID,
			Action:        "task.comment_v2",
			RiskLevel:     "L1",
			TargetType:    events.TargetTask,
			TargetID:      in.TaskID,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
			Payload: map[string]any{
				"projectId":      in.ProjectID,
				"commentId":      commentID,
				"text":           cleanBody,
				"mentionUserIds": mentionUserIDs,
				"attachmentIds":  dedupAtts,
			},
			CreatedAtMs: now,
		}); err != nil {
			return err
		}

		s.events.Publish(txCtx, events.Event{
			Type:          events.CommentCreated,
			TenantID:      rc.TenantID,
			WorkspaceID:   wsID,
			ProjectID:     in.ProjectID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			TargetType:    events.TargetComment,
			TargetID:      commentID,
			Payload: events.CommentPayload{
				CommentID: commentID,
				TaskID:    in.TaskID,
				TaskTitle: taskTitle,
				Text:      cleanBody,
			},
			AtMs: now,
		})

		var authorName, authorColor string
		_ = tx.QueryRowContext(txCtx,
			`SELECT display_name, avatar_color FROM phg_users WHERE tenant_id = ? AND id = ?`,
			rc.TenantID, rc.ActorID,
		).Scan(&authorName, &authorColor)
		if authorName == "" {
			authorName = "协作者"
		}
		if authorColor == "" {
			authorColor = "#4F46E5"
		}

		out = &CommentDTO{
			ID:            commentID,
			ProjectID:     in.ProjectID,
			TaskID:        in.TaskID,
			AuthorID:      rc.ActorID,
			AuthorName:    authorName,
			AuthorColor:   authorColor,
			Body:          cleanBody,
			AttachmentIDs: dedupAtts,
			Attachments:   hydratedAtts,
			Mentions:      validMentions,
			CreatedAtMs:   now,
			UpdatedAtMs:   now,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ListComments loads active v2 comments for a task along with hydrated author metadata, attachments, and mentions.
func (s *Service) ListComments(ctx context.Context, rc reqctx.RequestContext, projectID, taskID string) ([]CommentDTO, error) {
	if rc.TenantID == "" {
		return nil, errs.New("PHG_AUTH_UNAUTHORIZED", http.StatusUnauthorized, "MISSING_CREDENTIALS", "缺少认证上下文")
	}
	var taskExists int
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(1) FROM phg_tasks WHERE tenant_id = ? AND project_id = ? AND id = ?`,
		rc.TenantID, projectID, taskID,
	).Scan(&taskExists); err != nil {
		return nil, err
	}
	if taskExists == 0 {
		return nil, errs.New(CodeNotFound, http.StatusNotFound, "TASK_NOT_FOUND", "任务不存在")
	}

	rows, err := s.db.QueryContext(ctx, `
		SELECT c.id, c.project_id, c.task_id, c.author_id,
		       COALESCE(u.display_name, '协作者'), COALESCE(u.avatar_color, '#4F46E5'),
		       c.body, c.attachment_ids_json, c.created_at_ms, c.updated_at_ms
		FROM phg_comments c
		LEFT JOIN phg_users u ON u.tenant_id = c.tenant_id AND u.id = c.author_id
		WHERE c.tenant_id = ? AND c.project_id = ? AND c.task_id = ? AND c.deleted_at_ms = 0
		ORDER BY c.created_at_ms DESC, c.id DESC
		LIMIT 200`, rc.TenantID, projectID, taskID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	comments := make([]CommentDTO, 0)
	commentIDs := make([]string, 0)
	allAttIDSet := make(map[string]bool)
	for rows.Next() {
		var item CommentDTO
		var attJSON string
		if err := rows.Scan(
			&item.ID, &item.ProjectID, &item.TaskID, &item.AuthorID,
			&item.AuthorName, &item.AuthorColor,
			&item.Body, &attJSON, &item.CreatedAtMs, &item.UpdatedAtMs,
		); err != nil {
			return nil, err
		}
		var attIDs []string
		_ = json.Unmarshal([]byte(attJSON), &attIDs)
		if attIDs == nil {
			attIDs = make([]string, 0)
		}
		item.AttachmentIDs = attIDs
		item.Attachments = make([]AttachmentDTO, 0)
		item.Mentions = make([]CommentMentionDTO, 0)
		for _, aid := range attIDs {
			allAttIDSet[aid] = true
		}
		commentIDs = append(commentIDs, item.ID)
		comments = append(comments, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	_ = rows.Close()
	if len(comments) == 0 {
		return comments, nil
	}

	// Batch-load mentions for the returned comments.
	mentionsByComment, err := s.loadMentionsByComments(ctx, rc.TenantID, commentIDs)
	if err != nil {
		return nil, err
	}

	// Batch-load referenced attachments (and any attachments directly owned by these comments).
	attByID, attByCommentOwner, err := s.loadCommentAttachments(ctx, rc.TenantID, projectID, allAttIDSet, commentIDs)
	if err != nil {
		return nil, err
	}

	for i := range comments {
		cid := comments[i].ID
		if mList, ok := mentionsByComment[cid]; ok {
			comments[i].Mentions = mList
		}
		seenAtt := make(map[string]bool)
		for _, aid := range comments[i].AttachmentIDs {
			if dto, ok := attByID[aid]; ok && !seenAtt[aid] {
				seenAtt[aid] = true
				comments[i].Attachments = append(comments[i].Attachments, dto)
			}
		}
		for _, owned := range attByCommentOwner[cid] {
			if !seenAtt[owned.ID] {
				seenAtt[owned.ID] = true
				comments[i].Attachments = append(comments[i].Attachments, owned)
			}
		}
	}
	return comments, nil
}

// DeleteComment soft-deletes a comment and removes the attachments that belong to it. Only the comment
// author or an effective moderator (owner/admin/manager) may delete.
func (s *Service) DeleteComment(ctx context.Context, rc reqctx.RequestContext, projectID, taskID, commentID, callerWorkspaceRole string) error {
	if rc.TenantID == "" || rc.ActorID == "" {
		return errs.New("PHG_AUTH_UNAUTHORIZED", http.StatusUnauthorized, "MISSING_CREDENTIALS", "缺少认证上下文")
	}
	var removed []attachmentRow
	err := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		wsID, err := s.verifyProjectWritable(txCtx, tx, rc.TenantID, projectID, "删除评论")
		if err != nil {
			return err
		}

		var authorID, attIDsJSON string
		var deletedAtMs int64
		if err := tx.QueryRowContext(txCtx, `
			SELECT author_id, attachment_ids_json, deleted_at_ms
			FROM phg_comments
			WHERE tenant_id = ? AND project_id = ? AND task_id = ? AND id = ?`,
			rc.TenantID, projectID, taskID, commentID,
		).Scan(&authorID, &attIDsJSON, &deletedAtMs); err != nil {
			if errors.Is(err, db.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
				return errs.New(CodeNotFound, http.StatusNotFound, "COMMENT_NOT_FOUND", "评论不存在")
			}
			return err
		}
		if deletedAtMs > 0 {
			return errs.New(CodeNotFound, http.StatusNotFound, "COMMENT_NOT_FOUND", "评论已删除")
		}

		isAuthor := authorID == rc.ActorID
		if !isAuthor {
			role := strings.TrimSpace(callerWorkspaceRole)
			if role == "" {
				var wsRole string
				_ = tx.QueryRowContext(txCtx,
					`SELECT role FROM phg_workspace_members WHERE tenant_id = ? AND workspace_id = ? AND user_id = ?`,
					rc.TenantID, wsID, rc.ActorID,
				).Scan(&wsRole)
				role = wsRole
				if wsRole != "owner" && wsRole != "admin" {
					var prjRole string
					if pErr := tx.QueryRowContext(txCtx,
						`SELECT role FROM phg_project_members WHERE tenant_id = ? AND project_id = ? AND user_id = ?`,
						rc.TenantID, projectID, rc.ActorID,
					).Scan(&prjRole); pErr == nil && prjRole != "" {
						role = prjRole
					}
				}
			}

			isAdmin := role == "owner" || role == "admin" || role == "manager"
			if !isAdmin {
				return errs.New(CodeForbidden, http.StatusForbidden, "COMMENT_DELETE_FORBIDDEN", "仅评论作者或项目管理员可删除该评论")
			}
		}

		now := s.nowFunc()
		if _, err := tx.ExecContext(txCtx, `
			UPDATE phg_comments
			SET deleted_at_ms = ?, updated_at_ms = ?
			WHERE tenant_id = ? AND project_id = ? AND task_id = ? AND id = ? AND deleted_at_ms = 0`,
			now, now, rc.TenantID, projectID, taskID, commentID,
		); err != nil {
			return err
		}
		if _, err := tx.ExecContext(txCtx,
			`DELETE FROM phg_comment_mentions WHERE tenant_id = ? AND comment_id = ?`,
			rc.TenantID, commentID,
		); err != nil {
			return err
		}
		removed, err = commentAttachmentsInTx(txCtx, tx, rc.TenantID, projectID, taskID, commentID, authorID, attIDsJSON)
		if err != nil {
			return err
		}
		if err := deleteAttachmentRowsInTx(txCtx, tx, removed); err != nil {
			return err
		}
		removedIDs := make([]string, len(removed))
		for i, r := range removed {
			removedIDs[i] = r.ID
		}

		_, err = s.audit.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			KeyID:         rc.KeyID,
			Action:        "task.comment_delete",
			RiskLevel:     "L1",
			TargetType:    events.TargetComment,
			TargetID:      commentID,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
			Payload: map[string]any{
				"projectId":            projectID,
				"taskId":               taskID,
				"authorId":             authorID,
				"removedAttachmentIds": removedIDs,
			},
			CreatedAtMs: now,
		})
		return err
	})
	if err != nil {
		return err
	}
	s.removeBlobs(removed)
	return nil
}

// LookupUsersByIDs hydrates a slice of user IDs within tenantID into display metadata preserving order.
func (s *Service) LookupUsersByIDs(ctx context.Context, tenantID string, userIDs []string) ([]UserSummaryDTO, error) {
	if len(userIDs) == 0 {
		return []UserSummaryDTO{}, nil
	}
	placeholders, args := buildInClause(tenantID, userIDs)
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, display_name, avatar_color
		FROM phg_users
		WHERE tenant_id = ? AND id IN (`+placeholders+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	byID := make(map[string]UserSummaryDTO, len(userIDs))
	for rows.Next() {
		var u UserSummaryDTO
		if err := rows.Scan(&u.UserID, &u.DisplayName, &u.AvatarColor); err != nil {
			return nil, err
		}
		if u.DisplayName == "" {
			u.DisplayName = "协作者"
		}
		if u.AvatarColor == "" {
			u.AvatarColor = "#4F46E5"
		}
		byID[u.UserID] = u
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]UserSummaryDTO, 0, len(userIDs))
	for _, uid := range userIDs {
		if u, ok := byID[uid]; ok {
			out = append(out, u)
		} else {
			out = append(out, UserSummaryDTO{UserID: uid, DisplayName: "协作者", AvatarColor: "#64748B"})
		}
	}
	return out, nil
}

// LookupTaskTitle returns a task's title within (tenantID, projectID) for enriching event payloads.
func (s *Service) LookupTaskTitle(ctx context.Context, tenantID, projectID, taskID string) string {
	var title string
	_ = s.db.QueryRowContext(ctx,
		`SELECT title FROM phg_tasks WHERE tenant_id = ? AND project_id = ? AND id = ?`,
		tenantID, projectID, taskID,
	).Scan(&title)
	return title
}

func (s *Service) loadMentionsByComments(ctx context.Context, tenantID string, commentIDs []string) (map[string][]CommentMentionDTO, error) {
	out := make(map[string][]CommentMentionDTO)
	if len(commentIDs) == 0 {
		return out, nil
	}
	placeholders, args := buildInClause(tenantID, commentIDs)
	rows, err := s.db.QueryContext(ctx, `
		SELECT m.comment_id, m.user_id, COALESCE(u.display_name, '协作者'), COALESCE(u.avatar_color, '#4F46E5')
		FROM phg_comment_mentions m
		LEFT JOIN phg_users u ON u.tenant_id = m.tenant_id AND u.id = m.user_id
		WHERE m.tenant_id = ? AND m.comment_id IN (`+placeholders+`)
		ORDER BY m.created_at_ms ASC, m.user_id ASC`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var cid string
		var m CommentMentionDTO
		if err := rows.Scan(&cid, &m.UserID, &m.DisplayName, &m.AvatarColor); err != nil {
			return nil, err
		}
		out[cid] = append(out[cid], m)
	}
	return out, rows.Err()
}

func (s *Service) loadCommentAttachments(ctx context.Context, tenantID, projectID string, attIDSet map[string]bool, commentIDs []string) (map[string]AttachmentDTO, map[string][]AttachmentDTO, error) {
	byID := make(map[string]AttachmentDTO)
	byOwner := make(map[string][]AttachmentDTO)

	attIDs := make([]string, 0, len(attIDSet))
	for aid := range attIDSet {
		attIDs = append(attIDs, aid)
	}
	if len(attIDs) > 0 {
		ph := strings.Repeat("?,", len(attIDs))
		ph = ph[:len(ph)-1]
		args := make([]any, 0, 2+len(attIDs))
		args = append(args, tenantID, projectID)
		for _, id := range attIDs {
			args = append(args, id)
		}
		rows, err := s.db.QueryContext(ctx, `
			SELECT a.id, a.tenant_id, a.workspace_id, a.project_id, a.owner_type, a.owner_id,
			       a.storage_driver, a.storage_key, a.thumb_key, a.file_name, a.mime_type,
			       a.size_bytes, a.sha256, a.uploaded_by, a.created_at_ms,
			       COALESCE(u.display_name, ''), COALESCE(u.avatar_color, '')
			FROM phg_attachments a
			LEFT JOIN phg_users u ON u.tenant_id = a.tenant_id AND u.id = a.uploaded_by
			WHERE a.tenant_id = ? AND a.project_id = ? AND a.id IN (`+ph+`)`, args...)
		if err != nil {
			return nil, nil, err
		}
		for rows.Next() {
			var r attachmentRow
			var uName, uColor string
			if err := rows.Scan(
				&r.ID, &r.TenantID, &r.WorkspaceID, &r.ProjectID, &r.OwnerType, &r.OwnerID,
				&r.StorageDriver, &r.StorageKey, &r.ThumbKey, &r.FileName, &r.MimeType,
				&r.SizeBytes, &r.SHA256, &r.UploadedBy, &r.CreatedAtMs,
				&uName, &uColor,
			); err != nil {
				_ = rows.Close()
				return nil, nil, err
			}
			byID[r.ID] = *s.toAttachmentDTO(r, uName, uColor)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, nil, err
		}
		_ = rows.Close()
	}

	if len(commentIDs) > 0 {
		ph := strings.Repeat("?,", len(commentIDs))
		ph = ph[:len(ph)-1]
		args := make([]any, 0, 2+len(commentIDs))
		args = append(args, tenantID, projectID)
		for _, id := range commentIDs {
			args = append(args, id)
		}
		rows, err := s.db.QueryContext(ctx, `
			SELECT a.id, a.tenant_id, a.workspace_id, a.project_id, a.owner_type, a.owner_id,
			       a.storage_driver, a.storage_key, a.thumb_key, a.file_name, a.mime_type,
			       a.size_bytes, a.sha256, a.uploaded_by, a.created_at_ms,
			       COALESCE(u.display_name, ''), COALESCE(u.avatar_color, '')
			FROM phg_attachments a
			LEFT JOIN phg_users u ON u.tenant_id = a.tenant_id AND u.id = a.uploaded_by
			WHERE a.tenant_id = ? AND a.project_id = ? AND a.owner_type = 'comment' AND a.owner_id IN (`+ph+`)
			ORDER BY a.created_at_ms ASC`, args...)
		if err != nil {
			return nil, nil, err
		}
		for rows.Next() {
			var r attachmentRow
			var uName, uColor string
			if err := rows.Scan(
				&r.ID, &r.TenantID, &r.WorkspaceID, &r.ProjectID, &r.OwnerType, &r.OwnerID,
				&r.StorageDriver, &r.StorageKey, &r.ThumbKey, &r.FileName, &r.MimeType,
				&r.SizeBytes, &r.SHA256, &r.UploadedBy, &r.CreatedAtMs,
				&uName, &uColor,
			); err != nil {
				_ = rows.Close()
				return nil, nil, err
			}
			byOwner[r.OwnerID] = append(byOwner[r.OwnerID], *s.toAttachmentDTO(r, uName, uColor))
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, nil, err
		}
		_ = rows.Close()
	}

	return byID, byOwner, nil
}

func dedupNonEmpty(list []string) []string {
	out := make([]string, 0, len(list))
	seen := make(map[string]bool, len(list))
	for _, raw := range list {
		v := strings.TrimSpace(raw)
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}

func buildInClause(firstArg string, items []string) (string, []any) {
	ph := strings.Repeat("?,", len(items))
	ph = ph[:len(ph)-1]
	args := make([]any, 0, 1+len(items))
	args = append(args, firstArg)
	for _, it := range items {
		args = append(args, it)
	}
	return ph, args
}
