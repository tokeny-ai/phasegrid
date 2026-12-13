package portal

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/argon2"

	"github.com/tokeny-ai/phasegrid/internal/domain/cpm"
	"github.com/tokeny-ai/phasegrid/internal/domain/project"
	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/ext"
	"github.com/tokeny-ai/phasegrid/internal/platform/id"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
	"github.com/tokeny-ai/phasegrid/internal/platform/safenet"
)

const portalBase62 = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

type Config struct {
	DB              *db.DBBundle
	ProjectSvc      project.Service
	IDGen           *id.Generator
	Audit           ext.AuditLogger
	ConfirmVerifier ext.ConfirmTokenVerifier
	Branding        ext.PortalBrandingProvider
	Mode            string
	HMACSecret      []byte
	NowFunc         func() int64
}

type DefaultBrandingProvider struct {
	Mode         string
	ModeResolver func(ctx context.Context, tenantID string) string
}

func (p DefaultBrandingProvider) ResolvePortalBranding(ctx context.Context, tenantID string) (ext.PortalBrandingSpec, error) {
	mode := "ce_oss"
	if p.ModeResolver != nil {
		if m := p.ModeResolver(ctx, tenantID); m != "" {
			mode = m
		}
	} else if p.Mode == "saas" {
		mode = "tokeny_plg"
	}
	switch mode {
	case "enterprise_whitelabel", "ee_whitelabel":
		return ext.PortalBrandingSpec{
			Mode:      "ee_whitelabel",
			HideBadge: true,
		}, nil
	case "team_custom", "team":
		return ext.PortalBrandingSpec{
			Mode:      "team",
			BadgeText: "序格 PhaseGrid · 专业团队交付门户",
			Tagline:   "关键路径排期与里程碑实时追踪",
			CTAURL:    "/?sandbox=1&utm_source=portal_team",
			HideBadge: false,
		}, nil
	case "ce_oss":
		return ext.PortalBrandingSpec{
			Mode:      mode,
			BadgeText: "Powered by 序格 PhaseGrid (开源自托管)",
			Tagline:   "纯 Go 单二进制关键路径项目工作台",
			CTAURL:    "/?sandbox=1&utm_source=portal_ce",
			HideBadge: false,
		}, nil
	default:
		return ext.PortalBrandingSpec{
			Mode:      "tokeny_plg",
			BadgeText: "Powered by Tokeny · 序格 PhaseGrid",
			Tagline:   "免费体验新一代 AI 关键路径项目工作台",
			CTAURL:    "/?sandbox=1&utm_source=portal_footer",
			HideBadge: false,
		}, nil
	}
}

type Service struct {
	db              *db.DBBundle
	prjSvc          project.Service
	idGen           *id.Generator
	audit           ext.AuditLogger
	confirmVerifier ext.ConfirmTokenVerifier
	branding        ext.PortalBrandingProvider
	hmacSecret      []byte
	nowFunc         func() int64
	httpClient      *http.Client

	dummySalt [16]byte
	dummyHash []byte
	semMu     sync.Mutex
	tenantSem map[string]chan struct{}
	unknownCh chan struct{}
}

func NewService(cfg Config) *Service {
	idg := cfg.IDGen
	if idg == nil {
		idg = id.DefaultGenerator
	}
	al := cfg.Audit
	if al == nil {
		al = ext.NoopAuditLogger{}
	}
	bp := cfg.Branding
	if bp == nil {
		bp = DefaultBrandingProvider{Mode: cfg.Mode}
	}
	nf := cfg.NowFunc
	if nf == nil {
		nf = func() int64 { return time.Now().UTC().UnixMilli() }
	}
	sec := cfg.HMACSecret
	if len(sec) < 32 {
		sec = make([]byte, 32)
		_, _ = rand.Read(sec)
	}
	s := &Service{
		db:              cfg.DB,
		prjSvc:          cfg.ProjectSvc,
		idGen:           idg,
		audit:           al,
		confirmVerifier: cfg.ConfirmVerifier,
		branding:        bp,
		hmacSecret:      sec,
		nowFunc:         nf,
		httpClient:      safenet.NewSafeHTTPClient(safenet.ClientOptions{Timeout: 5 * time.Second}),
		tenantSem:       make(map[string]chan struct{}),
		unknownCh:       make(chan struct{}, 1),
	}
	_, _ = rand.Read(s.dummySalt[:])
	s.dummyHash = make([]byte, 32)
	_, _ = rand.Read(s.dummyHash)
	return s
}

func (s *Service) nowMs() int64 { return s.nowFunc() }

type CreateShareLinkInput struct {
	ProjectID        string `json:"projectId"`
	Label            string `json:"label"`
	Passcode         string `json:"passcode"`
	HideAssignees    bool   `json:"hideAssignees"`
	ShowBaselineDiff bool   `json:"showBaselineDiff"`
	ShowTopRisks     bool   `json:"showTopRisks"`
	PinnedBaselineID string `json:"pinnedBaselineId"`
	BannerText       string `json:"bannerText"`
	ExpiresAtMs      int64  `json:"expiresAtMs"`
	ConfirmToken     string `json:"-"`
}

type ShareLinkDTO struct {
	ID               string `json:"id"`
	ProjectID        string `json:"projectId"`
	Label            string `json:"label"`
	TokenPrefix      string `json:"tokenPrefix"`
	ShareToken       string `json:"shareToken,omitempty"`
	SharePath        string `json:"sharePath,omitempty"`
	Status           string `json:"status"`
	HasPasscode      bool   `json:"hasPasscode"`
	HideAssignees    bool   `json:"hideAssignees"`
	ShowBaselineDiff bool   `json:"showBaselineDiff"`
	ShowTopRisks     bool   `json:"showTopRisks"`
	PinnedBaselineID string `json:"pinnedBaselineId"`
	BannerText       string `json:"bannerText"`
	ExpiresAtMs      int64  `json:"expiresAtMs"`
	AccessCount      int64  `json:"accessCount"`
	CreatedAtMs      int64  `json:"createdAtMs"`
}

func (s *Service) CreateShareLink(ctx context.Context, rc reqctx.RequestContext, in CreateShareLinkInput) (*ShareLinkDTO, error) {
	if !rc.IsProjectAllowed(in.ProjectID) {
		return nil, errs.New("PHG_PRJ_NOT_FOUND", http.StatusNotFound, "PROJECT_OUT_OF_KEY_WHITELIST", "项目不存在或不在密钥允许范围内")
	}
	var workspaceID, projectStatus string
	if err := s.db.QueryRowContext(ctx, `
		SELECT p.workspace_id, p.status
		FROM phg_projects p
		JOIN phg_workspace_members wm ON wm.tenant_id = p.tenant_id AND wm.workspace_id = p.workspace_id AND wm.user_id = ?
		JOIN phg_users u ON u.id = wm.user_id AND u.tenant_id = wm.tenant_id AND u.status = 'active'
		LEFT JOIN phg_project_members pm ON pm.tenant_id = p.tenant_id AND pm.project_id = p.id AND pm.user_id = wm.user_id
		WHERE p.tenant_id = ? AND p.id = ? AND (wm.role IN ('owner', 'admin') OR pm.role = 'manager')`,
		rc.ActorID, rc.TenantID, in.ProjectID).Scan(&workspaceID, &projectStatus); err != nil {
		return nil, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "PORTAL_ADMIN_REQUIRED", "仅空间所有者、管理员或项目负责人可签发甲方进度门户")
	}
	if projectStatus == project.ProjectArchived {
		return nil, errs.New("PHG_PRJ_ARCHIVED_READONLY", http.StatusConflict, "PROJECT_IS_ARCHIVED", "归档只读项目不允许新签发对外进度门户")
	}
	if rc.IsKeyOrAgent() && rc.BoundWorkspace != "" && rc.BoundWorkspace != workspaceID {
		return nil, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "API_KEY_WORKSPACE_MISMATCH", "API 密钥不允许跨工作空间签发门户")
	}

	pinnedBsl := strings.TrimSpace(in.PinnedBaselineID)
	if pinnedBsl != "" {
		// Anti-IDOR D05 X-09: strictly verify baseline belongs to (tenant_id, project_id)!
		var bslExists int
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM phg_baselines WHERE tenant_id = ? AND project_id = ? AND id = ?`,
			rc.TenantID, in.ProjectID, pinnedBsl).Scan(&bslExists); err != nil || bslExists == 0 {
			return nil, errs.New("PHG_PRJ_BASELINE_NOT_FOUND", http.StatusNotFound, "BASELINE_NOT_IN_PROJECT", "指定的计划基线不存在或不属于当前项目")
		}
	}

	passcode := strings.TrimSpace(in.Passcode)
	// L3 guard for permanent passwordless public link (D05 §5.1.1)
	if passcode == "" && in.ExpiresAtMs == 0 {
		if strings.TrimSpace(in.ConfirmToken) == "" {
			return nil, errs.NewRetryable("PHG_PTL_CONFIRM_REQUIRED", http.StatusPreconditionRequired, "PERMANENT_PUBLIC_LINK_REQUIRES_CONFIRM", "签发无口令永久公开门户必须携带二次确认令牌")
		}
		if s.confirmVerifier != nil {
			if err := s.confirmVerifier.VerifyAndConsume(ctx, rc, ext.ConfirmVerifyInput{
				Action:   "portal.mint_permanent_public",
				TargetID: in.ProjectID,
				RawToken: in.ConfirmToken,
			}); err != nil {
				return nil, err
			}
		}
	}

	hasPass := 0
	codeHash := ""
	if passcode != "" {
		hasPass = 1
		var salt [16]byte
		_, _ = rand.Read(salt[:])
		dk := argon2.IDKey([]byte(passcode), salt[:], 2, 16*1024, 1, 32)
		codeHash = base64.RawStdEncoding.EncodeToString(salt[:]) + "$" + base64.RawStdEncoding.EncodeToString(dk)
	}

	rawToken := "phg_shr_" + randomPortalBase62(24)
	tokenPrefix := rawToken[:12]
	sum := sha256.Sum256([]byte(rawToken))
	tokenHash := hex.EncodeToString(sum[:])

	label := strings.TrimSpace(in.Label)
	if label == "" {
		label = "甲方高层周会脱敏进度看板"
	}
	hideAss := 0
	if in.HideAssignees {
		hideAss = 1
	}
	showBsl := 0
	if in.ShowBaselineDiff {
		showBsl = 1
	}
	showRisks := 0
	if in.ShowTopRisks {
		showRisks = 1
	}
	now := s.nowMs()
	shrID := s.idGen.MustNew(id.PrefixShareLink)

	err := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		if _, err := tx.ExecContext(txCtx, `
			INSERT INTO phg_share_links (
				id, tenant_id, workspace_id, project_id, label, token_prefix, token_hash, status,
				has_passcode, access_code_hash, hide_assignees, show_baseline_diff, show_top_risks, pinned_baseline_id,
				banner_text, session_epoch, expires_at_ms, created_by, created_at_ms, updated_at_ms
			) VALUES (?, ?, ?, ?, ?, ?, ?, 'active', ?, ?, ?, ?, ?, ?, ?, 1, ?, ?, ?, ?)`,
			shrID, rc.TenantID, workspaceID, in.ProjectID, label, tokenPrefix, tokenHash,
			hasPass, codeHash, hideAss, showBsl, showRisks, pinnedBsl, strings.TrimSpace(in.BannerText),
			in.ExpiresAtMs, rc.ActorID, now, now); err != nil {
			return err
		}
		_, aErr := s.audit.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			Action:        "portal.mint",
			RiskLevel:     "L2",
			TargetType:    "share_link",
			TargetID:      shrID,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
			Payload:       map[string]any{"projectId": in.ProjectID, "hasPasscode": hasPass == 1, "hideAssignees": hideAss == 1, "showTopRisks": showRisks == 1, "expiresAtMs": in.ExpiresAtMs},
		})
		return aErr
	})
	if err != nil {
		return nil, err
	}

	return &ShareLinkDTO{
		ID:               shrID,
		ProjectID:        in.ProjectID,
		Label:            label,
		TokenPrefix:      tokenPrefix,
		ShareToken:       rawToken,
		SharePath:        "/portal/" + rawToken,
		Status:           "active",
		HasPasscode:      hasPass == 1,
		HideAssignees:    hideAss == 1,
		ShowBaselineDiff: showBsl == 1,
		ShowTopRisks:     showRisks == 1,
		PinnedBaselineID: pinnedBsl,
		BannerText:       strings.TrimSpace(in.BannerText),
		ExpiresAtMs:      in.ExpiresAtMs,
		CreatedAtMs:      now,
	}, nil
}

func (s *Service) ListShareLinks(ctx context.Context, rc reqctx.RequestContext, projectID string) ([]ShareLinkDTO, error) {
	if !rc.IsProjectAllowed(projectID) {
		return nil, errs.New("PHG_PRJ_NOT_FOUND", http.StatusNotFound, "PROJECT_OUT_OF_KEY_WHITELIST", "项目不存在或不在密钥允许范围内")
	}
	var wsID string
	if err := s.db.QueryRowContext(ctx, `
		SELECT p.workspace_id FROM phg_projects p
		JOIN phg_workspace_members wm ON wm.tenant_id = p.tenant_id AND wm.workspace_id = p.workspace_id AND wm.user_id = ?
		WHERE p.tenant_id = ? AND p.id = ?`, rc.ActorID, rc.TenantID, projectID).Scan(&wsID); err != nil {
		return nil, errs.New("PHG_PRJ_NOT_FOUND", http.StatusNotFound, "PROJECT_NOT_FOUND", "项目不存在")
	}
	if rc.IsKeyOrAgent() && rc.BoundWorkspace != "" && rc.BoundWorkspace != wsID {
		return nil, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "API_KEY_WORKSPACE_MISMATCH", "API 密钥不允许跨工作空间查询")
	}

	rows, err := s.db.QueryContext(ctx, `
		SELECT id, project_id, label, token_prefix, status, has_passcode, hide_assignees, show_baseline_diff, show_top_risks,
		       pinned_baseline_id, banner_text, expires_at_ms, access_count, created_at_ms
		FROM phg_share_links
		WHERE tenant_id = ? AND project_id = ? AND status = 'active'
		ORDER BY created_at_ms DESC`, rc.TenantID, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ShareLinkDTO, 0)
	for rows.Next() {
		var d ShareLinkDTO
		var hp, ha, sb, sr int
		if err := rows.Scan(&d.ID, &d.ProjectID, &d.Label, &d.TokenPrefix, &d.Status, &hp, &ha, &sb, &sr, &d.PinnedBaselineID, &d.BannerText, &d.ExpiresAtMs, &d.AccessCount, &d.CreatedAtMs); err != nil {
			return nil, err
		}
		d.HasPasscode = hp == 1
		d.HideAssignees = ha == 1
		d.ShowBaselineDiff = sb == 1
		d.ShowTopRisks = sr == 1
		out = append(out, d)
	}
	return out, nil
}

func (s *Service) RevokeShareLink(ctx context.Context, rc reqctx.RequestContext, projectID, shareID string) error {
	if !rc.IsProjectAllowed(projectID) {
		return errs.New("PHG_PRJ_NOT_FOUND", http.StatusNotFound, "PROJECT_OUT_OF_KEY_WHITELIST", "项目不存在或不在密钥允许范围内")
	}
	var wsID string
	if err := s.db.QueryRowContext(ctx, `
		SELECT p.workspace_id
		FROM phg_projects p
		JOIN phg_workspace_members wm ON wm.tenant_id = p.tenant_id AND wm.workspace_id = p.workspace_id AND wm.user_id = ?
		JOIN phg_users u ON u.id = wm.user_id AND u.tenant_id = wm.tenant_id AND u.status = 'active'
		LEFT JOIN phg_project_members pm ON pm.tenant_id = p.tenant_id AND pm.project_id = p.id AND pm.user_id = wm.user_id
		WHERE p.tenant_id = ? AND p.id = ? AND (wm.role IN ('owner', 'admin') OR pm.role = 'manager')`,
		rc.ActorID, rc.TenantID, projectID).Scan(&wsID); err != nil {
		return errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "PORTAL_ADMIN_REQUIRED", "仅空间所有者、管理员或项目负责人可吊销进度门户")
	}
	if rc.IsKeyOrAgent() && rc.BoundWorkspace != "" && rc.BoundWorkspace != wsID {
		return errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "API_KEY_WORKSPACE_MISMATCH", "API 密钥不允许跨工作空间吊销门户")
	}
	now := s.nowMs()
	return s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		res, err := tx.ExecContext(txCtx, `
			UPDATE phg_share_links
			SET status = 'revoked', session_epoch = session_epoch + 1, revoked_by = ?, revoked_at_ms = ?, updated_at_ms = ?
			WHERE tenant_id = ? AND project_id = ? AND id = ? AND status = 'active'`,
			rc.ActorID, now, now, rc.TenantID, projectID, shareID)
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		if n == 0 {
			return errs.New("PHG_PTL_NOT_FOUND", http.StatusNotFound, "SHARE_LINK_NOT_FOUND", "分享凭证不存在或已吊销")
		}
		_, aErr := s.audit.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			Action:        "portal.revoke",
			RiskLevel:     "L2",
			TargetType:    "share_link",
			TargetID:      shareID,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
		})
		return aErr
	})
}

// VerifyPasscode validates a portal passcode with per-tenant concurrency isolation and constant-time Dummy Argon2id.
func (s *Service) VerifyPasscode(ctx context.Context, rawToken, passcode string) (sessionToken string, expiresAtMs int64, err error) {
	sum := sha256.Sum256([]byte(strings.TrimSpace(rawToken)))
	tokenHash := hex.EncodeToString(sum[:])

	var shrID, tenantID, status, codeHash string
	var hasPass, epoch int
	var linkExpMs int64
	qErr := s.db.QueryRowContext(ctx, `
		SELECT sl.id, sl.tenant_id, sl.status, sl.has_passcode, sl.access_code_hash, sl.session_epoch, sl.expires_at_ms
		FROM phg_share_links sl
		JOIN phg_tenants t ON t.id = sl.tenant_id
		WHERE sl.token_hash = ? AND t.status = 'active'`, tokenHash).
		Scan(&shrID, &tenantID, &status, &hasPass, &codeHash, &epoch, &linkExpMs)

	if qErr != nil || status != "active" || (linkExpMs > 0 && s.nowMs() >= linkExpMs) || hasPass == 0 {
		select {
		case s.unknownCh <- struct{}{}:
			dk := argon2.IDKey([]byte(passcode), s.dummySalt[:], 2, 16*1024, 1, 32)
			_ = subtle.ConstantTimeCompare(dk, s.dummyHash)
			<-s.unknownCh
		case <-ctx.Done():
			return "", 0, errs.New("PHG_PTL_TIMEOUT", http.StatusRequestTimeout, "VERIFY_CANCELLED", "校验已取消")
		}
		return "", 0, errs.New("PHG_PTL_INVALID_PASSCODE", http.StatusUnauthorized, "INVALID_TOKEN_OR_PASSCODE", "门户链接已失效或访问口令错误")
	}

	sem := s.getTenantSem(tenantID)
	select {
	case sem <- struct{}{}:
	case <-ctx.Done():
		return "", 0, errs.New("PHG_PTL_TIMEOUT", http.StatusRequestTimeout, "VERIFY_CANCELLED", "校验已取消")
	}
	ok := verifyPortalArgon(passcode, codeHash)
	<-sem
	if !ok {
		return "", 0, errs.New("PHG_PTL_INVALID_PASSCODE", http.StatusUnauthorized, "BAD_PASSCODE", "访问口令错误")
	}

	exp := s.nowMs() + 2*3600*1000
	tok := s.signPortalSession(shrID, epoch, exp)
	return tok, exp, nil
}

// PublicPortalSnapshotDTO strictly isolates public fields — ZERO internalNote, email, user ID, or deliverable URL!
// TopRisks is present only when the share link opted in (show_top_risks).
type PublicPortalSnapshotDTO struct {
	Project      map[string]any         `json:"project"`
	Calendar     map[string]any         `json:"calendar"`
	Milestones   []map[string]any       `json:"milestones"`
	Tasks        []map[string]any       `json:"tasks"`
	Dependencies []cpm.DependencyEdge   `json:"dependencies"`
	TopRisks     []PublicTopRisk        `json:"topRisks,omitempty"`
	Branding     ext.PortalBrandingSpec `json:"branding"`
}

// PublicTopRisk is the external projection of an open RAID risk/issue: no owner, description,
// mitigation or linked IDs, and raw user IDs in the title are masked.
type PublicTopRisk struct {
	ItemType string `json:"itemType"`
	Title    string `json:"title"`
	Level    string `json:"level"`
	Score    int    `json:"score"`
	Status   string `json:"status"`
	DueDate  string `json:"dueDate"`
}

var portalRawUserIDRegex = regexp.MustCompile(`usr_[0-9a-zA-Z]{8,32}`)

// loadPublicTopRisks returns the open Top-5 risks and issues ordered by level, then probability×impact.
// Escalated risks are excluded because their linked issue is listed instead.
func (s *Service) loadPublicTopRisks(ctx context.Context, tenantID, projectID string) ([]PublicTopRisk, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT item_type, title, level, probability * impact, status, due_date
		FROM phg_raid_items
		WHERE tenant_id = ? AND project_id = ?
		  AND item_type IN ('risk', 'issue') AND status IN ('identified', 'mitigating')
		ORDER BY CASE level WHEN 'critical' THEN 4 WHEN 'high' THEN 3 WHEN 'medium' THEN 2 ELSE 1 END DESC,
		         probability * impact DESC, updated_at_ms DESC, id ASC
		LIMIT 5`, tenantID, projectID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]PublicTopRisk, 0, 5)
	for rows.Next() {
		var r PublicTopRisk
		if err := rows.Scan(&r.ItemType, &r.Title, &r.Level, &r.Score, &r.Status, &r.DueDate); err != nil {
			return nil, err
		}
		r.Title = portalRawUserIDRegex.ReplaceAllString(r.Title, "团队成员")
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Service) GetPublicSnapshot(ctx context.Context, rawToken, sessionHeader string) (*PublicPortalSnapshotDTO, error) {
	sum := sha256.Sum256([]byte(strings.TrimSpace(rawToken)))
	tokenHash := hex.EncodeToString(sum[:])

	var shrID, tenantID, projectID, status, bannerText, pinnedBslID string
	var hasPass, hideAssignees, showBslDiff, showTopRisks, epoch int
	var expiresAtMs int64
	err := s.db.QueryRowContext(ctx, `
		SELECT sl.id, sl.tenant_id, sl.project_id, sl.status, sl.has_passcode, sl.hide_assignees, sl.show_baseline_diff,
		       sl.show_top_risks, sl.pinned_baseline_id, sl.banner_text, sl.session_epoch, sl.expires_at_ms
		FROM phg_share_links sl
		JOIN phg_tenants t ON t.id = sl.tenant_id
		WHERE sl.token_hash = ? AND t.status = 'active'`, tokenHash).
		Scan(&shrID, &tenantID, &projectID, &status, &hasPass, &hideAssignees, &showBslDiff, &showTopRisks, &pinnedBslID, &bannerText, &epoch, &expiresAtMs)
	if err != nil {
		return nil, errs.New("PHG_PTL_NOT_FOUND", http.StatusNotFound, "PORTAL_LINK_UNKNOWN", "该进度门户链接不存在")
	}
	if status == "revoked" {
		return nil, errs.New("PHG_PTL_LINK_REVOKED", http.StatusGone, "PORTAL_LINK_REVOKED", "该进度门户链接已被项目管理员吊销")
	}
	if status == "expired" || (expiresAtMs > 0 && s.nowMs() >= expiresAtMs) {
		return nil, errs.New("PHG_PTL_LINK_EXPIRED", http.StatusGone, "PORTAL_LINK_EXPIRED", "该进度门户链接已超过有效期")
	}

	if hasPass == 1 {
		if !s.verifyPortalSession(sessionHeader, shrID, epoch) {
			return nil, errs.New("PHG_PTL_PASSCODE_REQUIRED", http.StatusUnauthorized, "PASSCODE_CHALLENGE_REQUIRED", "该进度看板受访问口令保护，请输入口令解锁").
				WithDetail("requiresPasscode", true)
		}
	}

	rawProj, err := s.prjSvc.QueryPortalSanitizedProjection(ctx, tenantID, projectID, hideAssignees == 1)
	if err != nil {
		return nil, err
	}

	var topRisks []PublicTopRisk
	if showTopRisks == 1 {
		if topRisks, err = s.loadPublicTopRisks(ctx, tenantID, projectID); err != nil {
			return nil, err
		}
	}

	// Best-effort update of access telemetry (access_count + last_accessed_at_ms)
	now := s.nowMs()
	_ = s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		_, _ = tx.ExecContext(txCtx, `UPDATE phg_share_links SET access_count = access_count + 1, last_accessed_at_ms = ? WHERE id = ?`, now, shrID)
		return nil
	})

	// Optional baseline ranges from pinned or active baseline (decodes compact `{"t":[...]}` BaselineSnapshotBlob!)
	bslStart := make(map[string]int)
	bslEnd := make(map[string]int)
	if showBslDiff == 1 {
		var snapJSON string
		q := `SELECT snapshot_json FROM phg_baselines WHERE tenant_id = ? AND project_id = ? ORDER BY created_at_ms DESC LIMIT 1`
		args := []any{tenantID, projectID}
		if pinnedBslID != "" {
			q = `SELECT snapshot_json FROM phg_baselines WHERE tenant_id = ? AND project_id = ? AND id = ?`
			args = []any{tenantID, projectID, pinnedBslID}
		}
		if s.db.QueryRowContext(ctx, q, args...).Scan(&snapJSON) == nil && snapJSON != "" {
			for tid, rng := range project.ParseBaselineTaskRanges(snapJSON) {
				bslStart[tid] = rng[0]
				bslEnd[tid] = rng[1]
			}
		}
	}

	mlsOut := make([]map[string]any, 0, len(rawProj.Milestones))
	for _, m := range rawProj.Milestones {
		mlsOut = append(mlsOut, map[string]any{
			"id":               m.ID,
			"name":             m.Name,
			"targetSlot":       m.TargetSlot,
			"predictedSlot":    m.PredictedSlot,
			"varianceHalfDays": m.PredictedSlot - m.TargetSlot,
			"completionPct":    m.CompletionPct,
			"status":           m.Status,
		})
	}

	tasksOut := make([]map[string]any, 0, len(rawProj.Tasks))
	for _, t := range rawProj.Tasks {
		label := t.AssigneeLabel
		if hideAssignees == 1 && (t.RawAssigneeID != "" || (label != "" && label != "阶段汇总" && label != "未指派")) {
			// HMAC-salted stable pseudonym anchored on RawAssigneeID (invariant across task reorder per D05 §6.2!)
			keySeed := t.RawAssigneeID
			if keySeed == "" {
				keySeed = label
			}
			mac := hmac.New(sha256.New, s.hmacSecret)
			mac.Write([]byte(shrID + ":" + keySeed))
			tag := strings.ToUpper(hex.EncodeToString(mac.Sum(nil))[:4])
			label = "研发工程师-" + tag
		}
		row := map[string]any{
			"id":               t.ID,
			"parentTaskId":     t.ParentTaskID,
			"milestoneId":      t.MilestoneID,
			"wbsCode":          t.WBSCode,
			"title":            t.Title,
			"status":           t.Status,
			"startSlot":        t.StartSlot,
			"endSlot":          t.EndSlot,
			"durationHalfDays": t.DurationHalfDays,
			"progressPct":      t.ProgressPct,
			"isCritical":       t.IsCritical,
			"assigneeLabel":    label,
			"sortKey":          t.SortKey,
		}
		if bs, ok := bslStart[t.ID]; ok {
			row["baselineStartSlot"] = bs
			row["baselineEndSlot"] = bslEnd[t.ID]
		}
		tasksOut = append(tasksOut, row)
	}

	brandSpec, _ := s.branding.ResolvePortalBranding(ctx, tenantID)

	return &PublicPortalSnapshotDTO{
		Project: map[string]any{
			"name":            rawProj.ProjectName,
			"anchorStartDate": rawProj.AnchorStartDate,
			"healthStatus":    rawProj.HealthStatus,
			"rev":             rawProj.Rev,
			"updatedAtMs":     rawProj.UpdatedAtMs,
			"bannerText":      bannerText,
		},
		Calendar: map[string]any{
			"workweekMask": rawProj.WorkweekMask,
			"overrides":    rawProj.Overrides,
		},
		Milestones:   mlsOut,
		Tasks:        tasksOut,
		Dependencies: rawProj.Dependencies,
		TopRisks:     topRisks,
		Branding:     brandSpec,
	}, nil
}

// DispatchWebhook sends an HMAC-SHA256 signed JSON event through the SSRF-hardened safenet HTTP client (D05 §6.4).
func (s *Service) DispatchWebhook(ctx context.Context, targetURL, signingSecret string, eventPayload any) error {
	cleanURL := strings.TrimSpace(targetURL)
	if !strings.HasPrefix(strings.ToLower(cleanURL), "https://") {
		return errs.New("PHG_PTL_WEBHOOK_INVALID_URL", http.StatusUnprocessableEntity, "HTTPS_REQUIRED", "出站 Webhook 目标地址必须采用 https:// 协议")
	}
	rawBody, err := json.Marshal(eventPayload)
	if err != nil {
		return err
	}
	ts := fmt.Sprintf("%d", s.nowMs()/1000)
	mac := hmac.New(sha256.New, []byte(signingSecret))
	mac.Write([]byte(ts + "."))
	mac.Write(rawBody)
	sig := hex.EncodeToString(mac.Sum(nil))

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cleanURL, bytes.NewReader(rawBody))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-PhaseGrid-Timestamp", ts)
	req.Header.Set("X-PhaseGrid-Signature", "sha256="+sig)

	resp, err := s.httpClient.Do(req)
	if err != nil {
		if errors.Is(err, safenet.ErrSSRFBlockedIP) || errors.Is(err, safenet.ErrForbiddenPort) || errors.Is(err, safenet.ErrRedirectForbidden) || errors.Is(err, safenet.ErrForbiddenNetwork) {
			return errs.New("PHG_PTL_WEBHOOK_SSRF_BLOCKED", http.StatusForbidden, "SSRF_TARGET_BLOCKED", "出站 Webhook 目标地址命中内网或保留地址黑名单")
		}
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return errs.NewRetryable("PHG_PTL_WEBHOOK_DELIVERY_FAILED", http.StatusBadGateway, "WEBHOOK_NON_2XX", fmt.Sprintf("出站 Webhook 返回非 2xx 状态码: %d", resp.StatusCode))
	}
	return nil
}

func (s *Service) getTenantSem(tenantID string) chan struct{} {
	s.semMu.Lock()
	defer s.semMu.Unlock()
	ch, ok := s.tenantSem[tenantID]
	if !ok {
		ch = make(chan struct{}, 1)
		s.tenantSem[tenantID] = ch
	}
	return ch
}

func verifyPortalArgon(passcode, encoded string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 2 {
		return false
	}
	salt, err1 := base64.RawStdEncoding.DecodeString(parts[0])
	expected, err2 := base64.RawStdEncoding.DecodeString(parts[1])
	if err1 != nil || err2 != nil {
		return false
	}
	dk := argon2.IDKey([]byte(passcode), salt, 2, 16*1024, 1, uint32(len(expected)))
	return subtle.ConstantTimeCompare(dk, expected) == 1
}

func (s *Service) signPortalSession(shareID string, epoch int, expMs int64) string {
	msg := fmt.Sprintf("ptlsess.%s.%d.%d", shareID, epoch, expMs)
	mac := hmac.New(sha256.New, s.hmacSecret)
	mac.Write([]byte(msg))
	return msg + "." + hex.EncodeToString(mac.Sum(nil))
}

func (s *Service) verifyPortalSession(raw, expectedShareID string, expectedEpoch int) bool {
	parts := strings.Split(strings.TrimSpace(raw), ".")
	if len(parts) != 5 || parts[0] != "ptlsess" || parts[1] != expectedShareID {
		return false
	}
	var ep int
	var expMs int64
	if _, err := fmt.Sscanf(parts[2], "%d", &ep); err != nil || ep != expectedEpoch {
		return false
	}
	if _, err := fmt.Sscanf(parts[3], "%d", &expMs); err != nil || s.nowMs() >= expMs {
		return false
	}
	msg := strings.Join(parts[:4], ".")
	mac := hmac.New(sha256.New, s.hmacSecret)
	mac.Write([]byte(msg))
	gotSig, err := hex.DecodeString(parts[4])
	return err == nil && hmac.Equal(gotSig, mac.Sum(nil))
}

func randomPortalBase62(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	out := make([]byte, n)
	for i := range b {
		out[i] = portalBase62[int(b[i])%len(portalBase62)]
	}
	return string(out)
}
