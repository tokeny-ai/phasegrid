package taskcollab

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/events"
	"github.com/tokeny-ai/phasegrid/internal/platform/ext"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
	"github.com/tokeny-ai/phasegrid/internal/service/governance"
)

const (
	// MaxAttachmentSizeBytes is the hard 50 MiB cap per attachment (D09 §4.2).
	MaxAttachmentSizeBytes = 50 << 20
	// DefaultSignedURLTTL is the short lifetime for signed attachment downloads.
	DefaultSignedURLTTL = 10 * time.Minute

	OwnerTypeTask      = "task"
	OwnerTypeMilestone = "milestone"
	OwnerTypeComment   = "comment"
	OwnerTypeRAID      = "raid"

	CodeInvalidInput = "PHG_TASKCOLLAB_INVALID_INPUT"
	CodeNotFound     = "PHG_TASKCOLLAB_NOT_FOUND"
	CodeTooLarge     = "PHG_ATT_TOO_LARGE"
	CodeTokenInvalid = "PHG_ATT_SIGNED_URL_INVALID"
	CodeForbidden    = "PHG_AUTH_FORBIDDEN"
)

// Config configures the TaskCore service (attachments, comments, mentions, status auto-fill).
type Config struct {
	DB            *db.DBBundle
	Quota         ext.QuotaPolicyGuard
	Audit         ext.AuditLogger
	Events        *events.Bus
	Store         ObjectStore
	DataDir       string
	MasterKey     []byte
	PublicBaseURL string
	SignedURLTTL  time.Duration
	NowFunc       func() int64
}

// Service implements TaskCore business logic with tenant isolation and dual-engine SQL parity.
type Service struct {
	db            *db.DBBundle
	quota         ext.QuotaPolicyGuard
	audit         ext.AuditLogger
	events        *events.Bus
	store         ObjectStore
	masterKey     []byte
	publicBaseURL string
	signedURLTTL  time.Duration
	nowFunc       func() int64

	idMu     sync.Mutex
	idLastMs uint64
	idRand52 uint64
}

var (
	processFallbackKeyOnce sync.Once
	processFallbackKey     []byte
)

func getProcessFallbackKey() []byte {
	processFallbackKeyOnce.Do(func() {
		b := make([]byte, 32)
		_, _ = rand.Read(b)
		processFallbackKey = b
	})
	return processFallbackKey
}

// NewService creates a TaskCore Service. When Store is nil, it loads localfs or s3 from env/DataDir.
func NewService(cfg Config) (*Service, error) {
	store := cfg.Store
	if store == nil {
		var err error
		store, err = NewStoreFromEnv(cfg.DataDir)
		if err != nil {
			return nil, err
		}
	}
	quota := cfg.Quota
	if quota == nil {
		quota = ext.PermissiveQuotaGuard{}
	}
	audit := cfg.Audit
	if audit == nil {
		audit = ext.NoopAuditLogger{}
	}
	key := cfg.MasterKey
	if len(key) < 16 {
		key = getProcessFallbackKey()
	}
	ttl := cfg.SignedURLTTL
	if ttl <= 0 {
		ttl = DefaultSignedURLTTL
	}
	nf := cfg.NowFunc
	if nf == nil {
		nf = func() int64 { return time.Now().UTC().UnixMilli() }
	}
	return &Service{
		db:            cfg.DB,
		quota:         quota,
		audit:         audit,
		events:        cfg.Events,
		store:         store,
		masterKey:     append([]byte(nil), key...),
		publicBaseURL: strings.TrimRight(strings.TrimSpace(cfg.PublicBaseURL), "/"),
		signedURLTTL:  ttl,
		nowFunc:       nf,
	}, nil
}

// Store returns the active ObjectStore backend.
func (s *Service) Store() ObjectStore { return s.store }

// ============================================================================
// Attachment DTOs & Inputs
// ============================================================================

type UploadAttachmentInput struct {
	ProjectID string
	OwnerType string
	OwnerID   string
	FileName  string
	// Content is read in streaming passes (hash + magic bytes, store, thumbnail) and is never
	// buffered whole; multipart.File satisfies it with its spill-to-disk temp file.
	Content io.ReadSeeker
}

type AttachmentDTO struct {
	ID            string `json:"id"`
	TenantID      string `json:"tenantId"`
	WorkspaceID   string `json:"workspaceId"`
	ProjectID     string `json:"projectId"`
	OwnerType     string `json:"ownerType"`
	OwnerID       string `json:"ownerId"`
	StorageDriver string `json:"storageDriver"`
	FileName      string `json:"fileName"`
	MimeType      string `json:"mimeType"`
	SizeBytes     int64  `json:"sizeBytes"`
	SHA256        string `json:"sha256"`
	HasThumb      bool   `json:"hasThumb"`
	ThumbURL      string `json:"thumbUrl,omitempty"`
	UploadedBy    string `json:"uploadedBy"`
	UploaderName  string `json:"uploaderName,omitempty"`
	UploaderColor string `json:"uploaderColor,omitempty"`
	CreatedAtMs   int64  `json:"createdAtMs"`
}

type SignedDownloadDTO struct {
	AttachmentID string `json:"attachmentId"`
	FileName     string `json:"fileName"`
	MimeType     string `json:"mimeType"`
	SizeBytes    int64  `json:"sizeBytes"`
	URL          string `json:"url"`
	Token        string `json:"token"`
	ExpiresAtMs  int64  `json:"expiresAtMs"`
}

type AttachmentStream struct {
	AttachmentID string
	FileName     string
	MimeType     string
	SizeBytes    int64
	Reader       io.ReadCloser
}

type StorageUsageDTO struct {
	WorkspaceID string  `json:"workspaceId"`
	UsedBytes   int64   `json:"usedBytes"`
	LimitBytes  int64   `json:"limitBytes"`
	FileCount   int64   `json:"fileCount"`
	PlanTier    string  `json:"planTier"`
	UsagePct    float64 `json:"usagePct"`
}

type attachmentRow struct {
	ID            string
	TenantID      string
	WorkspaceID   string
	ProjectID     string
	OwnerType     string
	OwnerID       string
	StorageDriver string
	StorageKey    string
	ThumbKey      string
	FileName      string
	MimeType      string
	SizeBytes     int64
	SHA256        string
	UploadedBy    string
	CreatedAtMs   int64
}

// ============================================================================
// Attachment Operations
// ============================================================================

// UploadAttachment validates size, sniffs MIME via magic bytes, generates image thumbnails, checks
// workspace storage quota atomically inside a DB transaction, persists metadata, and publishes attachment.added.
func (s *Service) UploadAttachment(ctx context.Context, rc reqctx.RequestContext, in UploadAttachmentInput) (*AttachmentDTO, error) {
	if rc.TenantID == "" || rc.ActorID == "" {
		return nil, errs.New("PHG_AUTH_UNAUTHORIZED", http.StatusUnauthorized, "MISSING_CREDENTIALS", "缺少认证上下文")
	}
	ownerType := strings.ToLower(strings.TrimSpace(in.OwnerType))
	if !isValidOwnerType(ownerType) {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_OWNER_TYPE", "附件归属类型仅支持 task/milestone/comment/raid")
	}
	ownerID := strings.TrimSpace(in.OwnerID)
	if ownerID == "" || len(ownerID) > 64 {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_OWNER_ID", "附件归属对象 ID 无效")
	}
	sizeBytes, err := in.Content.Seek(0, io.SeekEnd)
	if err != nil {
		return nil, errs.New(CodeInvalidInput, http.StatusBadRequest, "FILE_READ_FAILED", "读取上传文件失败")
	}
	if sizeBytes <= 0 {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "EMPTY_FILE", "附件内容不能为空")
	}
	if sizeBytes > MaxAttachmentSizeBytes {
		return nil, errs.New(CodeTooLarge, http.StatusRequestEntityTooLarge, "FILE_EXCEEDS_50MIB", "单个附件大小不得超过 50 MiB")
	}

	// One streaming pass hashes the whole file and keeps only the first 512 bytes for MIME sniffing.
	// The hash must be known before the store pass because S3 signs the payload digest up front.
	if _, err := in.Content.Seek(0, io.SeekStart); err != nil {
		return nil, errs.New(CodeInvalidInput, http.StatusBadRequest, "FILE_READ_FAILED", "读取上传文件失败")
	}
	head := make([]byte, 512)
	headLen, err := io.ReadFull(in.Content, head)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, errs.New(CodeInvalidInput, http.StatusBadRequest, "FILE_READ_FAILED", "读取上传文件失败")
	}
	head = head[:headLen]
	hasher := sha256.New()
	hasher.Write(head)
	if _, err := io.Copy(hasher, in.Content); err != nil {
		return nil, errs.New(CodeInvalidInput, http.StatusBadRequest, "FILE_READ_FAILED", "读取上传文件失败")
	}
	shaHex := hex.EncodeToString(hasher.Sum(nil))

	safeName := SanitizeFileName(in.FileName)
	mimeType := DetectAttachmentMIME(head, safeName)

	attID := s.newEntityID("att")
	storageKey := attID
	if extPart := safeStorageExt(safeName); extPart != "" {
		storageKey += extPart
	}

	// Pre-validate project/owner before writing binary bytes to object storage.
	workspaceID, err := s.verifyProjectAndOwner(ctx, s.db, rc.TenantID, in.ProjectID, ownerType, ownerID, true)
	if err != nil {
		return nil, err
	}

	// Upload blobs outside the SQLite write transaction lock, and roll them back if DB commit fails.
	if _, err := in.Content.Seek(0, io.SeekStart); err != nil {
		return nil, errs.New(CodeInvalidInput, http.StatusBadRequest, "FILE_READ_FAILED", "读取上传文件失败")
	}
	if err := s.store.Put(ctx, rc.TenantID, storageKey, mimeType, io.LimitReader(in.Content, sizeBytes), sizeBytes, shaHex); err != nil {
		return nil, errs.NewRetryable("PHG_STORAGE_WRITE_FAILED", http.StatusBadGateway, "OBJECT_STORE_PUT_FAILED", "附件存储写入失败").WithCause(err)
	}
	thumbKey := ""
	if thumbBytes, thumbExt, thumbMime, hasThumb := GenerateThumbnail(ctx, mimeType, in.Content); hasThumb && len(thumbBytes) > 0 {
		thumbSum := sha256.Sum256(thumbBytes)
		thumbKey = "thumbs/" + attID + thumbExt
		if err := s.store.Put(ctx, rc.TenantID, thumbKey, thumbMime, bytes.NewReader(thumbBytes), int64(len(thumbBytes)), hex.EncodeToString(thumbSum[:])); err != nil {
			// Thumbnail failure should not break the primary file upload; fall back cleanly to no thumb.
			thumbKey = ""
		}
	}

	cleanupBlobs := func() {
		cleanCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = s.store.Delete(cleanCtx, rc.TenantID, storageKey)
		if thumbKey != "" {
			_ = s.store.Delete(cleanCtx, rc.TenantID, thumbKey)
		}
	}

	now := s.nowFunc()
	var uploaderName, uploaderColor string
	err = s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		wsID, vErr := s.verifyProjectAndOwner(txCtx, tx, rc.TenantID, in.ProjectID, ownerType, ownerID, true)
		if vErr != nil {
			return vErr
		}
		workspaceID = wsID

		if qErr := s.quota.CheckAllowance(txCtx, tx, ext.CheckReq{
			TenantID:        rc.TenantID,
			WorkspaceID:     workspaceID,
			ProjectID:       in.ProjectID,
			Item:            ext.QuotaStorageBytesPerWS,
			Delta:           int(sizeBytes),
			CurrentOverride: -1,
		}); qErr != nil {
			return qErr
		}

		if _, err := tx.ExecContext(txCtx, `
			INSERT INTO phg_attachments (
				id, tenant_id, workspace_id, project_id, owner_type, owner_id,
				storage_driver, storage_key, thumb_key, file_name, mime_type,
				size_bytes, sha256, uploaded_by, created_at_ms
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			attID, rc.TenantID, workspaceID, in.ProjectID, ownerType, ownerID,
			s.store.Driver(), storageKey, thumbKey, safeName, mimeType,
			sizeBytes, shaHex, rc.ActorID, now,
		); err != nil {
			return err
		}

		_ = tx.QueryRowContext(txCtx,
			`SELECT display_name, avatar_color FROM phg_users WHERE tenant_id = ? AND id = ?`,
			rc.TenantID, rc.ActorID,
		).Scan(&uploaderName, &uploaderColor)

		s.events.Publish(txCtx, events.Event{
			Type:          events.AttachmentAdded,
			TenantID:      rc.TenantID,
			WorkspaceID:   workspaceID,
			ProjectID:     in.ProjectID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			TargetType:    events.TargetAttachment,
			TargetID:      attID,
			Payload: events.AttachmentPayload{
				AttachmentID: attID,
				OwnerType:    ownerType,
				OwnerID:      ownerID,
				FileName:     safeName,
				MimeType:     mimeType,
				SizeBytes:    sizeBytes,
				UploadedBy:   rc.ActorID,
			},
			AtMs: now,
		})
		return nil
	})
	if err != nil {
		cleanupBlobs()
		return nil, err
	}

	return s.toAttachmentDTO(attachmentRow{
		ID:            attID,
		TenantID:      rc.TenantID,
		WorkspaceID:   workspaceID,
		ProjectID:     in.ProjectID,
		OwnerType:     ownerType,
		OwnerID:       ownerID,
		StorageDriver: s.store.Driver(),
		StorageKey:    storageKey,
		ThumbKey:      thumbKey,
		FileName:      safeName,
		MimeType:      mimeType,
		SizeBytes:     sizeBytes,
		SHA256:        shaHex,
		UploadedBy:    rc.ActorID,
		CreatedAtMs:   now,
	}, uploaderName, uploaderColor), nil
}

// ListAttachments returns attachments belonging to (tenant, project) optionally filtered by ownerType and ownerID.
func (s *Service) ListAttachments(ctx context.Context, rc reqctx.RequestContext, projectID, ownerType, ownerID string) ([]AttachmentDTO, error) {
	if rc.TenantID == "" {
		return nil, errs.New("PHG_AUTH_UNAUTHORIZED", http.StatusUnauthorized, "MISSING_CREDENTIALS", "缺少认证上下文")
	}
	if _, err := s.loadProjectWorkspace(ctx, s.db, rc.TenantID, projectID); err != nil {
		return nil, err
	}
	ownerType = strings.ToLower(strings.TrimSpace(ownerType))
	ownerID = strings.TrimSpace(ownerID)
	if ownerType != "" && !isValidOwnerType(ownerType) {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_OWNER_TYPE", "附件归属类型不合法")
	}

	query := `
		SELECT a.id, a.tenant_id, a.workspace_id, a.project_id, a.owner_type, a.owner_id,
		       a.storage_driver, a.storage_key, a.thumb_key, a.file_name, a.mime_type,
		       a.size_bytes, a.sha256, a.uploaded_by, a.created_at_ms,
		       COALESCE(u.display_name, ''), COALESCE(u.avatar_color, '')
		FROM phg_attachments a
		LEFT JOIN phg_users u ON u.tenant_id = a.tenant_id AND u.id = a.uploaded_by
		WHERE a.tenant_id = ? AND a.project_id = ?`
	args := []any{rc.TenantID, projectID}
	if ownerType != "" {
		query += ` AND a.owner_type = ?`
		args = append(args, ownerType)
	}
	if ownerID != "" {
		query += ` AND a.owner_id = ?`
		args = append(args, ownerID)
	}
	query += ` ORDER BY a.created_at_ms DESC, a.id DESC LIMIT 200`

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := make([]AttachmentDTO, 0)
	for rows.Next() {
		var r attachmentRow
		var uName, uColor string
		if err := rows.Scan(
			&r.ID, &r.TenantID, &r.WorkspaceID, &r.ProjectID, &r.OwnerType, &r.OwnerID,
			&r.StorageDriver, &r.StorageKey, &r.ThumbKey, &r.FileName, &r.MimeType,
			&r.SizeBytes, &r.SHA256, &r.UploadedBy, &r.CreatedAtMs,
			&uName, &uColor,
		); err != nil {
			return nil, err
		}
		out = append(out, *s.toAttachmentDTO(r, uName, uColor))
	}
	return out, rows.Err()
}

// CreateSignedDownload mints a short-lived HMAC-SHA256 download token for an attachment.
func (s *Service) CreateSignedDownload(ctx context.Context, rc reqctx.RequestContext, projectID, attachmentID string) (*SignedDownloadDTO, error) {
	att, err := s.loadAttachmentRow(ctx, s.db, rc.TenantID, projectID, attachmentID)
	if err != nil {
		return nil, err
	}
	expMs := s.nowFunc() + s.signedURLTTL.Milliseconds()
	token, err := s.signDownloadToken(att.TenantID, att.ProjectID, att.ID, expMs)
	if err != nil {
		return nil, err
	}
	return &SignedDownloadDTO{
		AttachmentID: att.ID,
		FileName:     att.FileName,
		MimeType:     att.MimeType,
		SizeBytes:    att.SizeBytes,
		URL:          "/api/v1/attachments/signed/" + token,
		Token:        token,
		ExpiresAtMs:  expMs,
	}, nil
}

// OpenAttachmentDirect streams the attachment after tenant/project verification.
func (s *Service) OpenAttachmentDirect(ctx context.Context, rc reqctx.RequestContext, projectID, attachmentID string) (*AttachmentStream, error) {
	att, err := s.loadAttachmentRow(ctx, s.db, rc.TenantID, projectID, attachmentID)
	if err != nil {
		return nil, err
	}
	return s.openAttachmentBlob(ctx, att)
}

// OpenAttachmentBySignedToken validates the HMAC signature and expiry, then streams the attachment.
func (s *Service) OpenAttachmentBySignedToken(ctx context.Context, rawToken string) (*AttachmentStream, error) {
	claims, err := s.verifyDownloadToken(rawToken)
	if err != nil {
		return nil, err
	}
	att, err := s.loadAttachmentRow(ctx, s.db, claims.TenantID, claims.ProjectID, claims.AttachmentID)
	if err != nil {
		return nil, err
	}
	return s.openAttachmentBlob(ctx, att)
}

func (s *Service) openAttachmentBlob(ctx context.Context, att *attachmentRow) (*AttachmentStream, error) {
	rdr, sz, err := s.store.Get(ctx, att.TenantID, att.StorageKey)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, errs.New(CodeNotFound, http.StatusNotFound, "ATTACHMENT_BLOB_MISSING", "附件实体文件不存在")
		}
		return nil, errs.NewRetryable("PHG_STORAGE_READ_FAILED", http.StatusBadGateway, "OBJECT_STORE_GET_FAILED", "读取附件内容失败").WithCause(err)
	}
	if sz <= 0 {
		sz = att.SizeBytes
	}
	return &AttachmentStream{
		AttachmentID: att.ID,
		FileName:     att.FileName,
		MimeType:     att.MimeType,
		SizeBytes:    sz,
		Reader:       rdr,
	}, nil
}

// OpenThumbnail streams a generated raster thumbnail (PNG or JPEG only).
func (s *Service) OpenThumbnail(ctx context.Context, rc reqctx.RequestContext, projectID, attachmentID string) (*AttachmentStream, error) {
	att, err := s.loadAttachmentRow(ctx, s.db, rc.TenantID, projectID, attachmentID)
	if err != nil {
		return nil, err
	}
	if att.ThumbKey == "" {
		return nil, errs.New(CodeNotFound, http.StatusNotFound, "THUMBNAIL_NOT_AVAILABLE", "该附件无可用缩略图")
	}
	rdr, sz, err := s.store.Get(ctx, att.TenantID, att.ThumbKey)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, errs.New(CodeNotFound, http.StatusNotFound, "THUMBNAIL_MISSING", "缩略图文件不存在")
		}
		return nil, errs.NewRetryable("PHG_STORAGE_READ_FAILED", http.StatusBadGateway, "OBJECT_STORE_GET_FAILED", "读取缩略图失败").WithCause(err)
	}
	thumbMime := "image/png"
	if strings.HasSuffix(strings.ToLower(att.ThumbKey), ".jpg") || strings.HasSuffix(strings.ToLower(att.ThumbKey), ".jpeg") {
		thumbMime = "image/jpeg"
	}
	return &AttachmentStream{
		AttachmentID: att.ID,
		FileName:     "thumb-" + att.ID,
		MimeType:     thumbMime,
		SizeBytes:    sz,
		Reader:       rdr,
	}, nil
}

// DeleteAttachment removes metadata, writes an immutable audit log, publishes attachment.deleted inside tx,
// and deletes the underlying blobs after transaction commit.
func (s *Service) DeleteAttachment(ctx context.Context, rc reqctx.RequestContext, projectID, attachmentID string) error {
	if rc.TenantID == "" || rc.ActorID == "" {
		return errs.New("PHG_AUTH_UNAUTHORIZED", http.StatusUnauthorized, "MISSING_CREDENTIALS", "缺少认证上下文")
	}
	var deleted *attachmentRow
	err := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		if _, err := s.verifyProjectWritable(txCtx, tx, rc.TenantID, projectID, "删除附件"); err != nil {
			return err
		}
		att, err := s.loadAttachmentRow(txCtx, tx, rc.TenantID, projectID, attachmentID)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(txCtx,
			`DELETE FROM phg_attachments WHERE tenant_id = ? AND project_id = ? AND id = ?`,
			rc.TenantID, projectID, attachmentID,
		); err != nil {
			return err
		}
		now := s.nowFunc()
		if _, err := s.audit.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			KeyID:         rc.KeyID,
			Action:        "attachment.delete",
			RiskLevel:     "L2",
			TargetType:    events.TargetAttachment,
			TargetID:      att.ID,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
			Payload: map[string]any{
				"projectId": att.ProjectID,
				"ownerType": att.OwnerType,
				"ownerId":   att.OwnerID,
				"fileName":  att.FileName,
				"mimeType":  att.MimeType,
				"sizeBytes": att.SizeBytes,
				"sha256":    att.SHA256,
			},
			CreatedAtMs: now,
		}); err != nil {
			return err
		}

		s.events.Publish(txCtx, events.Event{
			Type:          events.AttachmentDeleted,
			TenantID:      rc.TenantID,
			WorkspaceID:   att.WorkspaceID,
			ProjectID:     att.ProjectID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			TargetType:    events.TargetAttachment,
			TargetID:      att.ID,
			Payload: events.AttachmentPayload{
				AttachmentID: att.ID,
				OwnerType:    att.OwnerType,
				OwnerID:      att.OwnerID,
				FileName:     att.FileName,
				MimeType:     att.MimeType,
				SizeBytes:    att.SizeBytes,
				UploadedBy:   att.UploadedBy,
			},
			AtMs: now,
		})
		deleted = att
		return nil
	})
	if err != nil {
		return err
	}
	if deleted != nil {
		// Best-effort blob cleanup after commit so DB never points to deleted files.
		_ = s.store.Delete(ctx, deleted.TenantID, deleted.StorageKey)
		if deleted.ThumbKey != "" {
			_ = s.store.Delete(ctx, deleted.TenantID, deleted.ThumbKey)
		}
	}
	return nil
}

// GetWorkspaceStorageUsage returns current used storage bytes and plan limit for a workspace.
func (s *Service) GetWorkspaceStorageUsage(ctx context.Context, rc reqctx.RequestContext, workspaceID string) (*StorageUsageDTO, error) {
	if rc.TenantID == "" || rc.ActorID == "" {
		return nil, errs.New("PHG_AUTH_UNAUTHORIZED", http.StatusUnauthorized, "MISSING_CREDENTIALS", "缺少认证上下文")
	}
	workspaceID = strings.TrimSpace(workspaceID)
	if rc.IsKeyOrAgent() && rc.BoundWorkspace != "" && rc.BoundWorkspace != workspaceID {
		return nil, errs.New(CodeForbidden, http.StatusForbidden, "API_KEY_WORKSPACE_MISMATCH", "API 密钥不允许跨工作空间查询存储用量")
	}
	if rc.PrincipalType != reqctx.PrincipalSystem {
		var role string
		if err := s.db.QueryRowContext(ctx,
			`SELECT role FROM phg_workspace_members WHERE tenant_id = ? AND workspace_id = ? AND user_id = ?`,
			rc.TenantID, workspaceID, rc.ActorID,
		).Scan(&role); err != nil {
			return nil, errs.New(CodeForbidden, http.StatusForbidden, "WORKSPACE_MEMBER_REQUIRED", "非当前工作空间成员，无权查询存储用量")
		}
	}

	var usedBytes, fileCount int64
	if err := s.db.QueryRowContext(ctx,
		`SELECT COALESCE(SUM(size_bytes), 0), COUNT(1) FROM phg_attachments WHERE tenant_id = ? AND workspace_id = ?`,
		rc.TenantID, workspaceID,
	).Scan(&usedBytes, &fileCount); err != nil {
		return nil, err
	}

	var tier, orgID string
	var hasBound int
	if err := s.db.QueryRowContext(ctx, `
		SELECT t.plan_tier, t.tokeny_org_id,
		       CASE WHEN EXISTS (SELECT 1 FROM phg_users u WHERE u.tenant_id = t.id AND u.external_sub <> '') THEN 1 ELSE 0 END
		FROM phg_tenants t WHERE t.id = ?`, rc.TenantID,
	).Scan(&tier, &orgID, &hasBound); err != nil {
		tier = "free"
	}
	spec := governance.ResolvePolicySpec(ext.QuotaStorageBytesPerWS, tier, orgID != "" || hasBound == 1)
	limitBytes := int64(spec.Limit)
	usagePct := 0.0
	if limitBytes > 0 {
		usagePct = float64(usedBytes*1000/limitBytes) / 10.0
	}
	return &StorageUsageDTO{
		WorkspaceID: workspaceID,
		UsedBytes:   usedBytes,
		LimitBytes:  limitBytes,
		FileCount:   fileCount,
		PlanTier:    tier,
		UsagePct:    usagePct,
	}, nil
}

// ============================================================================
// Signed URL Tokens & Security Helpers
// ============================================================================

type signedDownloadClaims struct {
	AttachmentID string `json:"aid"`
	TenantID     string `json:"tid"`
	ProjectID    string `json:"pid"`
	ExpMs        int64  `json:"expMs"`
}

func (s *Service) signDownloadToken(tenantID, projectID, attachmentID string, expMs int64) (string, error) {
	raw, err := json.Marshal(signedDownloadClaims{
		AttachmentID: attachmentID,
		TenantID:     tenantID,
		ProjectID:    projectID,
		ExpMs:        expMs,
	})
	if err != nil {
		return "", err
	}
	payloadB64 := base64.RawURLEncoding.EncodeToString(raw)
	mac := hmac.New(sha256.New, s.masterKey)
	mac.Write([]byte("phg_att_dl_v1|"))
	mac.Write([]byte(payloadB64))
	sigB64 := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return payloadB64 + "." + sigB64, nil
}

func (s *Service) verifyDownloadToken(rawToken string) (*signedDownloadClaims, error) {
	parts := strings.Split(strings.TrimSpace(rawToken), ".")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return nil, errs.New(CodeTokenInvalid, http.StatusForbidden, "MALFORMED_SIGNED_TOKEN", "下载签名链接格式无效")
	}
	mac := hmac.New(sha256.New, s.masterKey)
	mac.Write([]byte("phg_att_dl_v1|"))
	mac.Write([]byte(parts[0]))
	expectedSig := mac.Sum(nil)

	gotSig, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || !hmac.Equal(gotSig, expectedSig) {
		return nil, errs.New(CodeTokenInvalid, http.StatusForbidden, "INVALID_SIGNED_TOKEN", "下载链接签名校验失败")
	}
	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, errs.New(CodeTokenInvalid, http.StatusForbidden, "MALFORMED_SIGNED_CLAIMS", "下载链接载荷损坏")
	}
	var claims signedDownloadClaims
	if err := json.Unmarshal(payloadBytes, &claims); err != nil || claims.AttachmentID == "" || claims.TenantID == "" || claims.ProjectID == "" {
		return nil, errs.New(CodeTokenInvalid, http.StatusForbidden, "MALFORMED_SIGNED_CLAIMS", "下载链接载荷解析失败")
	}
	if s.nowFunc() > claims.ExpMs {
		return nil, errs.New(CodeTokenInvalid, http.StatusGone, "SIGNED_TOKEN_EXPIRED", "下载链接已过期，请重新获取")
	}
	return &claims, nil
}

// SanitizeFileName removes path separators, control/bidi characters, and quotes from a user-supplied filename.
func SanitizeFileName(raw string) string {
	s := strings.TrimSpace(raw)
	// Strip both POSIX and Windows directory components.
	if idx := strings.LastIndexAny(s, "/\\"); idx >= 0 {
		s = s[idx+1:]
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r < 0x20 || r == 0x7f || isBidiControl(r) {
			continue
		}
		if r == '"' || r == '\'' || r == ';' || r == '/' || r == '\\' || r == '\x00' {
			b.WriteByte('_')
			continue
		}
		b.WriteRune(r)
	}
	clean := strings.TrimSpace(b.String())
	clean = strings.TrimLeft(clean, ".")
	if clean == "" {
		clean = "attachment"
	}
	if utf8.RuneCountInString(clean) > 180 {
		rs := []rune(clean)
		clean = string(rs[:180])
	}
	return clean
}

// DetectAttachmentMIME sniffs magic bytes via http.DetectContentType and guards against active/XSS spoofing.
func DetectAttachmentMIME(data []byte, safeName string) string {
	head := data
	if len(head) > 512 {
		head = head[:512]
	}
	detected := http.DetectContentType(head)
	if semi := strings.IndexByte(detected, ';'); semi >= 0 {
		detected = strings.TrimSpace(detected[:semi])
	}
	detected = strings.ToLower(detected)
	extLower := strings.ToLower(path.Ext(safeName))

	// Explicitly recognize SVG even when sniffed as text/xml or text/plain so it is never treated as a safe bitmap.
	if extLower == ".svg" || looksLikeSVG(head) {
		return "image/svg+xml"
	}
	if detected == "text/html" || detected == "application/xhtml+xml" {
		return detected
	}
	if extLower == ".js" || extLower == ".mjs" {
		if strings.HasPrefix(detected, "text/") || detected == "application/octet-stream" {
			return "application/javascript"
		}
	}
	if extLower == ".html" || extLower == ".htm" {
		if strings.HasPrefix(detected, "text/") {
			return "text/html"
		}
	}
	if extLower == ".xml" && strings.HasPrefix(detected, "text/") {
		return "application/xml"
	}
	if detected == "application/zip" {
		switch extLower {
		case ".xlsx":
			return "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
		case ".docx":
			return "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
		case ".pptx":
			return "application/vnd.openxmlformats-officedocument.presentationml.presentation"
		}
	}
	if detected == "text/plain" {
		switch extLower {
		case ".csv":
			return "text/csv"
		case ".md":
			return "text/markdown"
		case ".json":
			return "application/json"
		}
	}
	if detected == "" {
		return "application/octet-stream"
	}
	return detected
}

func looksLikeSVG(head []byte) bool {
	trimmed := bytes.TrimSpace(head)
	lower := bytes.ToLower(trimmed)
	return bytes.Contains(lower, []byte("<svg"))
}

// IsDangerousInlineMIME reports whether a MIME type or filename could execute scripts if rendered inline.
func IsDangerousInlineMIME(mimeType, fileName string) bool {
	m := strings.ToLower(strings.TrimSpace(mimeType))
	if semi := strings.IndexByte(m, ';'); semi >= 0 {
		m = strings.TrimSpace(m[:semi])
	}
	switch m {
	case "image/svg+xml", "text/html", "application/xhtml+xml",
		"text/xml", "application/xml",
		"text/javascript", "application/javascript", "application/x-javascript":
		return true
	}
	switch strings.ToLower(path.Ext(fileName)) {
	case ".svg", ".html", ".htm", ".xhtml", ".xml", ".js", ".mjs":
		return true
	}
	return false
}

// ContentDispositionAttachment formats a safe RFC 6266 / RFC 5987 Content-Disposition: attachment header.
func ContentDispositionAttachment(fileName string) string {
	clean := SanitizeFileName(fileName)
	var asciiBuf strings.Builder
	for i := 0; i < len(clean); i++ {
		c := clean[i]
		if c >= 0x20 && c <= 0x7e && c != '"' && c != '\\' && c != ';' {
			asciiBuf.WriteByte(c)
		} else {
			asciiBuf.WriteByte('_')
		}
	}
	ascii := strings.TrimSpace(asciiBuf.String())
	if ascii == "" || strings.Trim(ascii, "_") == "" {
		ascii = "attachment" + safeStorageExt(clean)
	}
	return fmt.Sprintf(`attachment; filename="%s"; filename*=UTF-8''%s`, ascii, url.PathEscape(clean))
}

// ============================================================================
// Internal SQL & ID Helpers
// ============================================================================

func isValidOwnerType(t string) bool {
	switch t {
	case OwnerTypeTask, OwnerTypeMilestone, OwnerTypeComment, OwnerTypeRAID:
		return true
	default:
		return false
	}
}

func safeStorageExt(fileName string) string {
	ext := strings.ToLower(filepath.Ext(fileName))
	if len(ext) < 2 || len(ext) > 12 {
		return ""
	}
	for i := 1; i < len(ext); i++ {
		c := ext[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')) {
			return ""
		}
	}
	return ext
}

func isBidiControl(r rune) bool {
	return (r >= 0x202A && r <= 0x202E) || (r >= 0x2066 && r <= 0x2069) || r == 0x200E || r == 0x200F
}

func (s *Service) toAttachmentDTO(r attachmentRow, uName, uColor string) *AttachmentDTO {
	if uName == "" {
		uName = "协作者"
	}
	if uColor == "" {
		uColor = "#4F46E5"
	}
	dto := &AttachmentDTO{
		ID:            r.ID,
		TenantID:      r.TenantID,
		WorkspaceID:   r.WorkspaceID,
		ProjectID:     r.ProjectID,
		OwnerType:     r.OwnerType,
		OwnerID:       r.OwnerID,
		StorageDriver: r.StorageDriver,
		FileName:      r.FileName,
		MimeType:      r.MimeType,
		SizeBytes:     r.SizeBytes,
		SHA256:        r.SHA256,
		HasThumb:      r.ThumbKey != "",
		UploadedBy:    r.UploadedBy,
		UploaderName:  uName,
		UploaderColor: uColor,
		CreatedAtMs:   r.CreatedAtMs,
	}
	if dto.HasThumb {
		dto.ThumbURL = fmt.Sprintf("/api/v1/projects/%s/attachments/%s/thumb", url.PathEscape(r.ProjectID), url.PathEscape(r.ID))
	}
	return dto
}

func (s *Service) loadProjectWorkspace(ctx context.Context, q db.Tx, tenantID, projectID string) (string, error) {
	var wsID string
	err := q.QueryRowContext(ctx,
		`SELECT workspace_id FROM phg_projects WHERE tenant_id = ? AND id = ?`,
		tenantID, projectID,
	).Scan(&wsID)
	if errors.Is(err, db.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
		return "", errs.New(CodeNotFound, http.StatusNotFound, "PROJECT_NOT_FOUND", "项目不存在")
	}
	return wsID, err
}

func (s *Service) verifyProjectWritable(ctx context.Context, q db.Tx, tenantID, projectID, actionLabel string) (string, error) {
	var wsID, status string
	err := q.QueryRowContext(ctx,
		`SELECT workspace_id, status FROM phg_projects WHERE tenant_id = ? AND id = ?`,
		tenantID, projectID,
	).Scan(&wsID, &status)
	if errors.Is(err, db.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
		return "", errs.New(CodeNotFound, http.StatusNotFound, "PROJECT_NOT_FOUND", "项目不存在")
	}
	if err != nil {
		return "", err
	}
	if status == "archived" || status == "completed" {
		return "", errs.New("PHG_PRJ_READ_ONLY", http.StatusConflict, "PROJECT_READ_ONLY", "项目已归档或结项，无法"+actionLabel)
	}
	return wsID, nil
}

func (s *Service) verifyProjectAndOwner(ctx context.Context, q db.Tx, tenantID, projectID, ownerType, ownerID string, requireWritable bool) (string, error) {
	var wsID string
	var err error
	if requireWritable {
		wsID, err = s.verifyProjectWritable(ctx, q, tenantID, projectID, "上传附件")
	} else {
		wsID, err = s.loadProjectWorkspace(ctx, q, tenantID, projectID)
	}
	if err != nil {
		return "", err
	}

	var cnt int
	switch ownerType {
	case OwnerTypeTask:
		err = q.QueryRowContext(ctx,
			`SELECT COUNT(1) FROM phg_tasks WHERE tenant_id = ? AND project_id = ? AND id = ?`,
			tenantID, projectID, ownerID,
		).Scan(&cnt)
		if err != nil {
			return "", err
		}
		if cnt == 0 {
			return "", errs.New(CodeNotFound, http.StatusNotFound, "TASK_NOT_FOUND", "关联任务不存在")
		}
	case OwnerTypeMilestone:
		err = q.QueryRowContext(ctx,
			`SELECT COUNT(1) FROM phg_milestones WHERE tenant_id = ? AND project_id = ? AND id = ?`,
			tenantID, projectID, ownerID,
		).Scan(&cnt)
		if err != nil {
			return "", err
		}
		if cnt == 0 {
			return "", errs.New(CodeNotFound, http.StatusNotFound, "MILESTONE_NOT_FOUND", "关联里程碑不存在")
		}
	case OwnerTypeComment:
		err = q.QueryRowContext(ctx,
			`SELECT COUNT(1) FROM phg_comments WHERE tenant_id = ? AND project_id = ? AND id = ? AND deleted_at_ms = 0`,
			tenantID, projectID, ownerID,
		).Scan(&cnt)
		if err != nil {
			return "", err
		}
		if cnt == 0 {
			return "", errs.New(CodeNotFound, http.StatusNotFound, "COMMENT_NOT_FOUND", "关联评论不存在")
		}
	case OwnerTypeRAID:
		// Governance (v15) owns phg_raid_items; check it when present and fall back to ownerID presence otherwise.
		if qErr := q.QueryRowContext(ctx,
			`SELECT COUNT(1) FROM phg_raid_items WHERE tenant_id = ? AND project_id = ? AND id = ?`,
			tenantID, projectID, ownerID,
		).Scan(&cnt); qErr == nil && cnt == 0 {
			return "", errs.New(CodeNotFound, http.StatusNotFound, "RAID_ITEM_NOT_FOUND", "关联风险/问题条目不存在")
		}
	}
	return wsID, nil
}

func (s *Service) loadAttachmentRow(ctx context.Context, q db.Tx, tenantID, projectID, attachmentID string) (*attachmentRow, error) {
	var r attachmentRow
	err := q.QueryRowContext(ctx, `
		SELECT id, tenant_id, workspace_id, project_id, owner_type, owner_id,
		       storage_driver, storage_key, thumb_key, file_name, mime_type,
		       size_bytes, sha256, uploaded_by, created_at_ms
		FROM phg_attachments
		WHERE tenant_id = ? AND project_id = ? AND id = ?`,
		tenantID, projectID, attachmentID,
	).Scan(
		&r.ID, &r.TenantID, &r.WorkspaceID, &r.ProjectID, &r.OwnerType, &r.OwnerID,
		&r.StorageDriver, &r.StorageKey, &r.ThumbKey, &r.FileName, &r.MimeType,
		&r.SizeBytes, &r.SHA256, &r.UploadedBy, &r.CreatedAtMs,
	)
	if errors.Is(err, db.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
		return nil, errs.New(CodeNotFound, http.StatusNotFound, "ATTACHMENT_NOT_FOUND", "附件不存在")
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

const crockfordAlphabet = "0123456789abcdefghjkmnpqrstvwxyz"

// newEntityID generates a monotonic 100-bit ID (<prefix>_<20 lowercase Crockford-Base32 chars>)
// matching PhaseGrid's global ID layout without modifying the frozen 14 prefixes in platform/id.
func (s *Service) newEntityID(prefix string) string {
	nowMs := uint64(s.nowFunc())
	s.idMu.Lock()
	if nowMs > s.idLastMs {
		var buf [8]byte
		_, _ = rand.Read(buf[:])
		s.idRand52 = binary.BigEndian.Uint64(buf[:]) & ((1 << 51) - 1)
		s.idLastMs = nowMs
	} else {
		s.idRand52++
		nowMs = s.idLastMs
	}
	ts48 := nowMs & ((1 << 48) - 1)
	r52 := s.idRand52
	s.idMu.Unlock()

	var out [24]byte
	copy(out[0:3], prefix)
	out[3] = '_'
	for i := 0; i < 9; i++ {
		shift := uint(43 - i*5)
		out[4+i] = crockfordAlphabet[(ts48>>shift)&0x1F]
	}
	crossIdx := ((ts48 & 0x07) << 2) | ((r52 >> 50) & 0x03)
	out[13] = crockfordAlphabet[crossIdx&0x1F]
	for i := 0; i < 10; i++ {
		shift := uint(45 - i*5)
		out[14+i] = crockfordAlphabet[(r52>>shift)&0x1F]
	}
	return string(out[:])
}
