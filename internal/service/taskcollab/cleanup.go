package taskcollab

import (
	"context"
	"encoding/json"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/events"
)

const (
	// orphanPurgeBatch bounds one cleanup transaction so a large purge never holds the writer for long.
	orphanPurgeBatch = 200
	// orphanBlobGrace protects blobs whose upload transaction has not committed yet: UploadAttachment
	// writes the blob before inserting its row.
	orphanBlobGrace   = 6 * time.Hour
	blobDeleteTimeout = 30 * time.Second
)

// orphanAttachmentCond matches attachment rows (alias a) whose owner no longer exists. Comments are
// soft-deleted, so a deleted comment counts as gone.
const orphanAttachmentCond = `(
	(a.owner_type = 'task' AND NOT EXISTS (
		SELECT 1 FROM phg_tasks o WHERE o.tenant_id = a.tenant_id AND o.project_id = a.project_id AND o.id = a.owner_id))
	OR (a.owner_type = 'milestone' AND NOT EXISTS (
		SELECT 1 FROM phg_milestones o WHERE o.tenant_id = a.tenant_id AND o.project_id = a.project_id AND o.id = a.owner_id))
	OR (a.owner_type = 'comment' AND NOT EXISTS (
		SELECT 1 FROM phg_comments o WHERE o.tenant_id = a.tenant_id AND o.project_id = a.project_id AND o.id = a.owner_id AND o.deleted_at_ms = 0))
	OR (a.owner_type = 'raid' AND NOT EXISTS (
		SELECT 1 FROM phg_raid_items o WHERE o.tenant_id = a.tenant_id AND o.project_id = a.project_id AND o.id = a.owner_id))
)`

// HandleDomainEvent removes the attachments of a deleted task (including the comments that cascaded
// away with it) or milestone, so they stop being listed, downloadable and counted against quota.
func (s *Service) HandleDomainEvent(ctx context.Context, ev events.Event) {
	if s.db == nil || ev.TenantID == "" || ev.ProjectID == "" {
		return
	}
	if ev.Type != events.TaskDeleted && ev.Type != events.MilestoneDeleted {
		return
	}
	if _, err := s.purgeOrphanAttachments(ctx, ev.TenantID, ev.ProjectID); err != nil {
		log.Printf("taskcollab: purge attachments after %s %s failed: %v", ev.Type, ev.TargetID, err)
	}
}

// SweepOrphanAttachments is the periodic reconciliation: it deletes attachment rows whose owner is gone
// (covering RAID deletes, which publish no event, and events lost on restart), then deletes stored blobs
// that no attachment row references (left behind by project deletes, which cascade the rows away, and by
// failed best-effort blob deletes). It returns the number of rows and blobs removed.
func (s *Service) SweepOrphanAttachments(ctx context.Context) (rowsRemoved, blobsRemoved int, err error) {
	if s.db == nil {
		return 0, 0, nil
	}
	rowsRemoved, err = s.purgeOrphanAttachments(ctx, "", "")
	if err != nil {
		return rowsRemoved, 0, err
	}

	cutoff := time.UnixMilli(s.nowFunc()).Add(-orphanBlobGrace)
	curTenant := ""
	var known map[string]bool
	err = s.store.List(ctx, func(obj StoredObject) error {
		if !obj.ModTime.Before(cutoff) {
			return nil
		}
		if known == nil || obj.TenantID != curTenant {
			keys, kErr := s.loadTenantStorageKeys(ctx, obj.TenantID)
			if kErr != nil {
				return kErr
			}
			known, curTenant = keys, obj.TenantID
		}
		if known[obj.Key] {
			return nil
		}
		if dErr := s.store.Delete(ctx, obj.TenantID, obj.Key); dErr != nil {
			log.Printf("taskcollab: delete orphan blob %s/%s failed: %v", obj.TenantID, obj.Key, dErr)
			return nil
		}
		blobsRemoved++
		return nil
	})
	return rowsRemoved, blobsRemoved, err
}

// loadTenantStorageKeys returns every blob key (file and thumbnail) referenced by the tenant's attachment rows.
func (s *Service) loadTenantStorageKeys(ctx context.Context, tenantID string) (map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT storage_key, thumb_key FROM phg_attachments WHERE tenant_id = ?`, tenantID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	keys := make(map[string]bool)
	for rows.Next() {
		var storageKey, thumbKey string
		if err := rows.Scan(&storageKey, &thumbKey); err != nil {
			return nil, err
		}
		keys[storageKey] = true
		if thumbKey != "" {
			keys[thumbKey] = true
		}
	}
	return keys, rows.Err()
}

// purgeOrphanAttachments deletes orphaned attachment rows in bounded batches, optionally scoped to one
// tenant project, and removes their blobs after each batch commits.
func (s *Service) purgeOrphanAttachments(ctx context.Context, tenantID, projectID string) (int, error) {
	scope := "1 = 1"
	var args []any
	if tenantID != "" {
		scope = "a.tenant_id = ? AND a.project_id = ?"
		args = []any{tenantID, projectID}
	}
	total := 0
	for {
		var batch []attachmentRow
		err := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
			rows, err := tx.QueryContext(txCtx, `
				SELECT a.id, a.tenant_id, a.project_id, a.storage_key, a.thumb_key
				FROM phg_attachments a
				WHERE `+scope+` AND `+orphanAttachmentCond+`
				LIMIT `+strconv.Itoa(orphanPurgeBatch), args...)
			if err != nil {
				return err
			}
			for rows.Next() {
				var r attachmentRow
				if err := rows.Scan(&r.ID, &r.TenantID, &r.ProjectID, &r.StorageKey, &r.ThumbKey); err != nil {
					_ = rows.Close()
					return err
				}
				batch = append(batch, r)
			}
			if err := rows.Err(); err != nil {
				_ = rows.Close()
				return err
			}
			if err := rows.Close(); err != nil {
				return err
			}
			return deleteAttachmentRowsInTx(txCtx, tx, batch)
		})
		if err != nil {
			return total, err
		}
		s.removeBlobs(batch)
		total += len(batch)
		if len(batch) < orphanPurgeBatch {
			return total, nil
		}
	}
}

func deleteAttachmentRowsInTx(ctx context.Context, tx db.Tx, rows []attachmentRow) error {
	for _, r := range rows {
		if _, err := tx.ExecContext(ctx, `DELETE FROM phg_attachments WHERE tenant_id = ? AND project_id = ? AND id = ?`,
			r.TenantID, r.ProjectID, r.ID); err != nil {
			return err
		}
	}
	return nil
}

// removeBlobs deletes committed-away attachments' files. It is detached from the request context so a
// client disconnect cannot strand files; anything that still fails is caught by SweepOrphanAttachments.
func (s *Service) removeBlobs(rows []attachmentRow) {
	if len(rows) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), blobDeleteTimeout)
	defer cancel()
	for _, r := range rows {
		if err := s.store.Delete(ctx, r.TenantID, r.StorageKey); err != nil {
			log.Printf("taskcollab: delete blob %s/%s failed: %v", r.TenantID, r.StorageKey, err)
		}
		if r.ThumbKey != "" {
			if err := s.store.Delete(ctx, r.TenantID, r.ThumbKey); err != nil {
				log.Printf("taskcollab: delete thumbnail %s/%s failed: %v", r.TenantID, r.ThumbKey, err)
			}
		}
	}
}

// commentAttachmentsInTx returns the attachments that die with a comment: those owned by the comment, and
// the task attachments the comment's author uploaded for it (the comment composer uploads pasted files as
// task attachments) that no other live comment references.
func commentAttachmentsInTx(ctx context.Context, tx db.Tx, tenantID, projectID, taskID, commentID, authorID, attIDsJSON string) ([]attachmentRow, error) {
	var referenced []string
	if strings.TrimSpace(attIDsJSON) != "" {
		_ = json.Unmarshal([]byte(attIDsJSON), &referenced)
	}
	referenced = dedupNonEmpty(referenced)

	args := []any{tenantID, projectID, commentID}
	refCond := ""
	if len(referenced) > 0 {
		ph := strings.Repeat("?,", len(referenced))
		refCond = ` OR (owner_type = 'task' AND owner_id = ? AND uploaded_by = ? AND id IN (` + ph[:len(ph)-1] + `))`
		args = append(args, taskID, authorID)
		for _, aid := range referenced {
			args = append(args, aid)
		}
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT id, tenant_id, project_id, owner_type, storage_key, thumb_key
		FROM phg_attachments
		WHERE tenant_id = ? AND project_id = ? AND ((owner_type = 'comment' AND owner_id = ?)`+refCond+`)`, args...)
	if err != nil {
		return nil, err
	}
	var candidates []attachmentRow
	for rows.Next() {
		var r attachmentRow
		if err := rows.Scan(&r.ID, &r.TenantID, &r.ProjectID, &r.OwnerType, &r.StorageKey, &r.ThumbKey); err != nil {
			_ = rows.Close()
			return nil, err
		}
		candidates = append(candidates, r)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}

	out := candidates[:0]
	for _, r := range candidates {
		if r.OwnerType == OwnerTypeTask {
			// IDs are quoted JSON strings, so one ID cannot match inside another; the LIKE wildcard `_`
			// in IDs can only over-match, which keeps the file.
			var shared int
			if err := tx.QueryRowContext(ctx, `
				SELECT COUNT(1) FROM phg_comments
				WHERE tenant_id = ? AND project_id = ? AND id <> ? AND deleted_at_ms = 0 AND attachment_ids_json LIKE ?`,
				tenantID, projectID, commentID, `%"`+r.ID+`"%`).Scan(&shared); err != nil {
				return nil, err
			}
			if shared > 0 {
				continue
			}
		}
		out = append(out, r)
	}
	return out, nil
}
