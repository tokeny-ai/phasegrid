package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/ext"
	"github.com/tokeny-ai/phasegrid/internal/platform/id"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
)

const (
	CodePersonalWorkspacePrivate = "PHG_PERSONAL_WORKSPACE_PRIVATE"
	CodeInviteLinkNotFound       = "PHG_TEAM_INVITE_NOT_FOUND"
	CodeLastOwnerProtected       = "PHG_AUTH_LAST_OWNER_PROTECTED"
	CodeWorkspaceLastProtected   = "PHG_WS_LAST_PROTECTED"

	maxUserSearchLimit     = 20
	maxFolderNameRunes     = 60
	maxFoldersPerWorkspace = 50
	maxInviteLinksPerWS    = 50
	defaultInviteLinkHours = 168
	maxInviteLinkHours     = 720
	maxInviteLinkUses      = 1000
	inviteLinkTokenBytes   = 32
)

var (
	workspaceSlugRegex = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,46}[a-z0-9]$`)
	workspaceRoleRank  = map[string]int{
		"viewer": 1,
		"member": 2,
		"admin":  3,
		"owner":  4,
	}
)

// WorkspaceWatermarkSettings describes space-level export/portal watermark settings stored in settings_json.
type WorkspaceWatermarkSettings struct {
	Enabled bool   `json:"enabled"`
	Text    string `json:"text"`
	Opacity int    `json:"opacity"`
	Angle   int    `json:"angle"`
}

func defaultWorkspaceWatermark() WorkspaceWatermarkSettings {
	return WorkspaceWatermarkSettings{
		Enabled: false,
		Text:    "Tokeny 序格内部受控",
		Opacity: 14,
		Angle:   -24,
	}
}

func decodeWorkspaceWatermark(settingsMap map[string]any) WorkspaceWatermarkSettings {
	out := defaultWorkspaceWatermark()
	raw, ok := settingsMap["watermark"]
	if !ok || raw == nil {
		return out
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return out
	}
	var parsed WorkspaceWatermarkSettings
	if json.Unmarshal(b, &parsed) == nil {
		out.Enabled = parsed.Enabled
		if strings.TrimSpace(parsed.Text) != "" {
			out.Text = strings.TrimSpace(parsed.Text)
		}
		if parsed.Opacity >= 4 && parsed.Opacity <= 45 {
			out.Opacity = parsed.Opacity
		}
		if parsed.Angle >= -60 && parsed.Angle <= 60 {
			out.Angle = parsed.Angle
		}
	}
	return out
}

// WorkspaceSummaryDTO describes a personal or team workspace with membership and project counts.
type WorkspaceSummaryDTO struct {
	ID           string                     `json:"id"`
	TenantID     string                     `json:"tenantId"`
	Name         string                     `json:"name"`
	Slug         string                     `json:"slug"`
	Description  string                     `json:"description"`
	IsDefault    bool                       `json:"isDefault"`
	IsPersonal   bool                       `json:"isPersonal"`
	Status       string                     `json:"status"`
	Role         string                     `json:"role"`
	MyRole       string                     `json:"myRole"`
	MemberCount  int                        `json:"memberCount"`
	ProjectCount int                        `json:"projectCount"`
	Watermark    WorkspaceWatermarkSettings `json:"watermark"`
	CreatedAtMs  int64                      `json:"createdAtMs"`
	UpdatedAtMs  int64                      `json:"updatedAtMs"`
	Linked       bool                       `json:"linked,omitempty"`
	LinkedHome   bool                       `json:"linkedHome,omitempty"`
}

type CreateWorkspaceInput struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Slug        string `json:"slug"`
}

type UpdateWorkspaceInput struct {
	Name        *string                     `json:"name"`
	Description *string                     `json:"description"`
	Watermark   *WorkspaceWatermarkSettings `json:"watermark"`
}

type UserSearchItem struct {
	ID            string  `json:"id"`
	DisplayName   string  `json:"displayName"`
	Email         string  `json:"email"`
	AvatarColor   string  `json:"avatarColor"`
	AvatarInitial string  `json:"avatarInitial"`
	MemberRole    *string `json:"memberRole,omitempty"`
}

type storedInviteLink struct {
	ID          string `json:"id"`
	TokenHash   string `json:"tokenHash"`
	Role        string `json:"role"`
	CreatedBy   string `json:"createdBy"`
	CreatedAtMs int64  `json:"createdAtMs"`
	ExpiresAtMs int64  `json:"expiresAtMs"`
	MaxUses     int    `json:"maxUses"`
	UseCount    int    `json:"useCount"`
	RevokedAtMs int64  `json:"revokedAtMs,omitempty"`
}

func (l storedInviteLink) usable(nowMs int64) bool {
	if l.RevokedAtMs != 0 {
		return false
	}
	if l.ExpiresAtMs != 0 && l.ExpiresAtMs <= nowMs {
		return false
	}
	return l.MaxUses == 0 || l.UseCount < l.MaxUses
}

type InviteLinkView struct {
	ID          string `json:"id"`
	WorkspaceID string `json:"workspaceId"`
	Role        string `json:"role"`
	ExpiresAtMs int64  `json:"expiresAtMs"`
	MaxUses     int    `json:"maxUses"`
	UseCount    int    `json:"useCount"`
	CreatedAtMs int64  `json:"createdAtMs"`
	CreatedBy   string `json:"createdBy"`
	Revoked     bool   `json:"revoked"`
}

type IssuedInviteLink struct {
	InviteLinkView
	Token string `json:"token"`
	URL   string `json:"url"`
}

type CreateInviteLinkInput struct {
	Role           string `json:"role"`
	ExpiresInHours *int   `json:"expiresInHours"`
	MaxUses        *int   `json:"maxUses"`
}

type InviteLinkPreview struct {
	WorkspaceID   string `json:"workspaceId"`
	WorkspaceName string `json:"workspaceName"`
	Role          string `json:"role"`
	InviterName   string `json:"inviterName"`
	AlreadyMember bool   `json:"alreadyMember"`
	ExpiresAtMs   int64  `json:"expiresAtMs"`
	MemberCount   int    `json:"memberCount"`
	CrossTenant   bool   `json:"crossTenant"`
	TenantID      string `json:"-"`
}

type InviteLinkJoinResult struct {
	WorkspaceID    string          `json:"workspaceId"`
	WorkspaceName  string          `json:"workspaceName"`
	Role           string          `json:"role"`
	Joined         bool            `json:"joined"`
	SwitchedTenant bool            `json:"switchedTenant"`
	Session        *AuthSessionDTO `json:"-"`
}

type storedProjectFolder struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Position    int    `json:"position"`
	CreatedAtMs int64  `json:"createdAtMs"`
	UpdatedAtMs int64  `json:"updatedAtMs"`
}

type ProjectFolderDTO struct {
	ID           string `json:"id"`
	WorkspaceID  string `json:"workspaceId"`
	Name         string `json:"name"`
	Position     int    `json:"position"`
	ProjectCount int    `json:"projectCount"`
	CreatedAtMs  int64  `json:"createdAtMs"`
	UpdatedAtMs  int64  `json:"updatedAtMs"`
}

type UpdateFolderInput struct {
	Name     *string `json:"name"`
	Position *int    `json:"position"`
}

// IsPersonalWorkspace determines whether a workspace is a user's private personal space.
func IsPersonalWorkspace(slug, settingsJSON string) bool {
	if strings.EqualFold(strings.TrimSpace(slug), "personal") {
		return true
	}
	if strings.TrimSpace(settingsJSON) != "" && settingsJSON != "{}" {
		var meta struct {
			SpaceType string `json:"spaceType"`
		}
		if json.Unmarshal([]byte(settingsJSON), &meta) == nil && strings.EqualFold(strings.TrimSpace(meta.SpaceType), "personal") {
			return true
		}
	}
	return false
}

func errPersonalWorkspacePrivate() error {
	return errs.New(CodePersonalWorkspacePrivate, http.StatusForbidden, "PERSONAL_WORKSPACE_PRIVATE", "个人空间仅自己可见，不支持拉人协作，请先新建团队空间")
}

func errInviteLinkNotFound() error {
	return errs.New(CodeInviteLinkNotFound, http.StatusNotFound, "INVITE_LINK_INVALID", "邀请链接无效、已过期、已撤销或使用次数已满")
}

func sha256Hex(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

// baseExternalSub extracts the canonical Tokeny SSO identity from either a home user ("tokeny:10086")
// or a cross-tenant linked user ("tokeny:10086@tnt_...").
func baseExternalSub(extSub string) (base string, isHome bool) {
	extSub = strings.TrimSpace(extSub)
	if extSub == "" {
		return "", false
	}
	if idx := strings.IndexByte(extSub, '@'); idx > 0 {
		return extSub[:idx], false
	}
	return extSub, true
}

func buildLinkedSSOEmail(baseSub, tenantID string) string {
	sum := sha256.Sum256([]byte(baseSub + "@" + tenantID))
	return fmt.Sprintf("sso_link_%x@sso.tokeny.local", sum[:12])
}

func maskEmailAddress(email string) string {
	clean := strings.TrimSpace(email)
	if clean == "" || strings.HasSuffix(strings.ToLower(clean), "@sso.tokeny.local") {
		return ""
	}
	at := strings.LastIndexByte(clean, '@')
	if at <= 0 {
		r, _ := utf8.DecodeRuneInString(clean)
		return string(r) + "***"
	}
	r, _ := utf8.DecodeRuneInString(clean)
	return string(r) + "***" + clean[at:]
}

func avatarInitialFor(displayName, email string) string {
	src := strings.TrimSpace(displayName)
	if src == "" {
		src = strings.TrimSpace(email)
	}
	r, _ := utf8.DecodeRuneInString(src)
	if r == utf8.RuneError || r == 0 {
		return "U"
	}
	return string(unicode.ToUpper(r))
}

func parseWorkspaceSettingsMap(raw string) map[string]any {
	m := make(map[string]any)
	if strings.TrimSpace(raw) != "" && raw != "{}" {
		_ = json.Unmarshal([]byte(raw), &m)
	}
	return m
}

func decodeStoredInviteLinks(settingsMap map[string]any) []storedInviteLink {
	raw, ok := settingsMap["inviteLinks"]
	if !ok || raw == nil {
		return nil
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return nil
	}
	var out []storedInviteLink
	_ = json.Unmarshal(b, &out)
	return out
}

func decodeStoredFolders(settingsMap map[string]any) []storedProjectFolder {
	raw, ok := settingsMap["folders"]
	if !ok || raw == nil {
		return nil
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return nil
	}
	var out []storedProjectFolder
	_ = json.Unmarshal(b, &out)
	return out
}

func (s *Service) checkWorkspacePersonal(ctx context.Context, q db.Tx, tenantID, workspaceID string) (bool, error) {
	var slug, settingsJSON string
	var err error
	if q != nil {
		err = q.QueryRowContext(ctx, `SELECT slug, COALESCE(settings_json, '{}') FROM phg_workspaces WHERE tenant_id = ? AND id = ? AND status = 'active'`,
			tenantID, workspaceID).Scan(&slug, &settingsJSON)
	} else {
		err = s.db.QueryRowContext(ctx, `SELECT slug, COALESCE(settings_json, '{}') FROM phg_workspaces WHERE tenant_id = ? AND id = ? AND status = 'active'`,
			tenantID, workspaceID).Scan(&slug, &settingsJSON)
	}
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, errs.New("PHG_AUTH_NOT_FOUND", http.StatusNotFound, "WORKSPACE_NOT_FOUND", "工作空间不存在或已归档")
		}
		return false, err
	}
	return IsPersonalWorkspace(slug, settingsJSON), nil
}

// =============================================================================
// Workspace / Team Space CRUD & Summaries
// =============================================================================

// ListWorkspaces returns all active workspaces the caller belongs to in the current tenant with counts.
func (s *Service) ListWorkspaces(ctx context.Context, rc reqctx.RequestContext) ([]WorkspaceSummaryDTO, error) {
	if rc.TenantID == "" || rc.ActorID == "" {
		return nil, errs.New("PHG_AUTH_UNAUTHORIZED", http.StatusUnauthorized, "MISSING_SESSION", "未登录或登录态已失效")
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT w.id, w.tenant_id, w.name, w.slug, COALESCE(w.description, ''), w.is_default, w.status,
		       COALESCE(w.settings_json, '{}'), wm.role, w.created_at_ms, w.updated_at_ms
		FROM phg_workspace_members wm
		JOIN phg_workspaces w ON w.id = wm.workspace_id AND w.tenant_id = wm.tenant_id
		WHERE wm.tenant_id = ? AND wm.user_id = ? AND w.status = 'active'
		ORDER BY w.is_default DESC, w.created_at_ms ASC`,
		rc.TenantID, rc.ActorID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	list := make([]WorkspaceSummaryDTO, 0)
	wsIDs := make([]string, 0)
	for rows.Next() {
		var item WorkspaceSummaryDTO
		var isDef int
		var settingsJSON string
		if err := rows.Scan(
			&item.ID, &item.TenantID, &item.Name, &item.Slug, &item.Description,
			&isDef, &item.Status, &settingsJSON, &item.Role, &item.CreatedAtMs, &item.UpdatedAtMs,
		); err != nil {
			return nil, err
		}
		if rc.IsKeyOrAgent() && rc.BoundWorkspace != "" && rc.BoundWorkspace != item.ID {
			continue
		}
		item.IsDefault = isDef == 1
		item.IsPersonal = IsPersonalWorkspace(item.Slug, settingsJSON)
		item.MyRole = item.Role
		item.Watermark = decodeWorkspaceWatermark(parseWorkspaceSettingsMap(settingsJSON))
		list = append(list, item)
		wsIDs = append(wsIDs, item.ID)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(wsIDs) == 0 {
		return list, nil
	}

	memberCounts, err := s.countMembersByWorkspace(ctx, rc.TenantID, wsIDs)
	if err != nil {
		return nil, err
	}
	projectCounts, err := s.countProjectsByWorkspace(ctx, rc.TenantID, wsIDs)
	if err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].IsPersonal {
			list[i].MemberCount = 1
		} else {
			list[i].MemberCount = memberCounts[list[i].ID]
		}
		list[i].ProjectCount = projectCounts[list[i].ID]
	}
	return list, nil
}

func (s *Service) countMembersByWorkspace(ctx context.Context, tenantID string, wsIDs []string) (map[string]int, error) {
	out := make(map[string]int, len(wsIDs))
	if len(wsIDs) == 0 {
		return out, nil
	}
	ph := "?" + strings.Repeat(", ?", len(wsIDs)-1)
	args := make([]any, 0, len(wsIDs)+1)
	args = append(args, tenantID)
	for _, idStr := range wsIDs {
		args = append(args, idStr)
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT wm.workspace_id, COUNT(1)
		FROM phg_workspace_members wm
		JOIN phg_users u ON u.id = wm.user_id AND u.tenant_id = wm.tenant_id AND u.status = 'active'
		WHERE wm.tenant_id = ? AND wm.workspace_id IN (`+ph+`)
		GROUP BY wm.workspace_id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var wsID string
		var cnt int
		if err := rows.Scan(&wsID, &cnt); err == nil {
			out[wsID] = cnt
		}
	}
	return out, rows.Err()
}

func (s *Service) countProjectsByWorkspace(ctx context.Context, tenantID string, wsIDs []string) (map[string]int, error) {
	out := make(map[string]int, len(wsIDs))
	if len(wsIDs) == 0 {
		return out, nil
	}
	ph := "?" + strings.Repeat(", ?", len(wsIDs)-1)
	args := make([]any, 0, len(wsIDs)+1)
	args = append(args, tenantID)
	for _, idStr := range wsIDs {
		args = append(args, idStr)
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT workspace_id, COUNT(1)
		FROM phg_projects
		WHERE tenant_id = ? AND workspace_id IN (`+ph+`)
		GROUP BY workspace_id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var wsID string
		var cnt int
		if err := rows.Scan(&wsID, &cnt); err == nil {
			out[wsID] = cnt
		}
	}
	return out, rows.Err()
}

// CreateWorkspace creates a new collaborative Team Space inside the caller's tenant.
func (s *Service) CreateWorkspace(ctx context.Context, rc reqctx.RequestContext, in CreateWorkspaceInput) (*WorkspaceSummaryDTO, error) {
	if rc.PrincipalType != reqctx.PrincipalUserJWT {
		return nil, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "HUMAN_JWT_REQUIRED", "仅人类登录会话可创建团队空间")
	}
	name := strings.TrimSpace(in.Name)
	if n := utf8.RuneCountInString(name); n < 1 || n > 80 {
		return nil, errs.New("PHG_AUTH_INVALID_INPUT", http.StatusUnprocessableEntity, "INVALID_WORKSPACE_NAME", "团队空间名称长度须在 1..80 字符之间")
	}
	desc := strings.TrimSpace(in.Description)
	if utf8.RuneCountInString(desc) > 500 {
		return nil, errs.New("PHG_AUTH_INVALID_INPUT", http.StatusUnprocessableEntity, "INVALID_WORKSPACE_DESC", "团队简介不能超过 500 字符")
	}

	slug := strings.ToLower(strings.TrimSpace(in.Slug))
	if slug == "" {
		slug = "team-" + strings.ToLower(randomBase62(10))
	}
	if slug == "personal" || !workspaceSlugRegex.MatchString(slug) {
		return nil, errs.New("PHG_AUTH_INVALID_INPUT", http.StatusUnprocessableEntity, "INVALID_WORKSPACE_SLUG", "空间标识格式不合法")
	}

	now := s.nowMs()
	wspID := s.idGen.MustNew(id.PrefixWorkspace)
	settingsJSON := `{"spaceType":"team"}`

	err := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		var activeCnt int
		if err := tx.QueryRowContext(txCtx, `SELECT COUNT(1) FROM phg_workspaces WHERE tenant_id = ? AND status = 'active'`, rc.TenantID).Scan(&activeCnt); err == nil && activeCnt >= 30 {
			return errs.New("PHG_QUOTA_WORKSPACE_LIMIT", http.StatusPaymentRequired, "WORKSPACE_QUOTA_REACHED", "单个组织最多创建 30 个活跃团队空间")
		}
		if _, err := tx.ExecContext(txCtx, `
			INSERT INTO phg_workspaces (id, tenant_id, slug, name, description, is_default, status, settings_json, created_by, created_at_ms, updated_at_ms)
			VALUES (?, ?, ?, ?, ?, 0, 'active', ?, ?, ?, ?)`,
			wspID, rc.TenantID, slug, name, desc, settingsJSON, rc.ActorID, now, now); err != nil {
			if db.IsUniqueConflict(err) {
				return errs.New("PHG_AUTH_CONFLICT", http.StatusConflict, "WORKSPACE_SLUG_EXISTS", "空间标识已存在，请重试")
			}
			return err
		}
		if _, err := tx.ExecContext(txCtx, `
			INSERT INTO phg_workspace_members (workspace_id, user_id, tenant_id, role, invited_by, created_at_ms, updated_at_ms)
			VALUES (?, ?, ?, 'owner', ?, ?, ?)`,
			wspID, rc.ActorID, rc.TenantID, rc.ActorID, now, now); err != nil {
			return err
		}
		_, aErr := s.audit.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			Action:        "workspace.create",
			RiskLevel:     "L1",
			TargetType:    "workspace",
			TargetID:      wspID,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
			Payload:       map[string]any{"name": name, "slug": slug, "spaceType": "team"},
		})
		return aErr
	})
	if err != nil {
		return nil, err
	}

	return &WorkspaceSummaryDTO{
		ID:           wspID,
		TenantID:     rc.TenantID,
		Name:         name,
		Slug:         slug,
		Description:  desc,
		IsDefault:    false,
		IsPersonal:   false,
		Status:       "active",
		Role:         "owner",
		MyRole:       "owner",
		MemberCount:  1,
		ProjectCount: 0,
		CreatedAtMs:  now,
		UpdatedAtMs:  now,
	}, nil
}

// UpdateWorkspace updates a workspace's name and/or description (owner/admin only).
func (s *Service) UpdateWorkspace(ctx context.Context, rc reqctx.RequestContext, workspaceID string, in UpdateWorkspaceInput) (*WorkspaceSummaryDTO, error) {
	if rc.PrincipalType != reqctx.PrincipalUserJWT {
		return nil, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "HUMAN_JWT_REQUIRED", "仅人类登录会话可修改团队空间信息")
	}
	now := s.nowMs()
	err := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		var callerRole string
		if err := tx.QueryRowContext(txCtx, `SELECT role FROM phg_workspace_members WHERE tenant_id = ? AND workspace_id = ? AND user_id = ?`,
			rc.TenantID, workspaceID, rc.ActorID).Scan(&callerRole); err != nil || (callerRole != "owner" && callerRole != "admin") {
			return errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "WORKSPACE_ADMIN_REQUIRED", "需要团队空间管理员权限")
		}
		var curName, curDesc, slug, settingsJSON string
		if err := tx.QueryRowContext(txCtx, `SELECT name, COALESCE(description, ''), slug, COALESCE(settings_json, '{}') FROM phg_workspaces WHERE tenant_id = ? AND id = ? AND status = 'active'`,
			rc.TenantID, workspaceID).Scan(&curName, &curDesc, &slug, &settingsJSON); err != nil {
			return errs.New("PHG_AUTH_NOT_FOUND", http.StatusNotFound, "WORKSPACE_NOT_FOUND", "工作空间不存在")
		}
		isPersonal := IsPersonalWorkspace(slug, settingsJSON)
		if isPersonal && (in.Name != nil || in.Description != nil) {
			return errPersonalWorkspacePrivate()
		}
		nextName := curName
		if in.Name != nil {
			n := strings.TrimSpace(*in.Name)
			if rl := utf8.RuneCountInString(n); rl < 1 || rl > 80 {
				return errs.New("PHG_AUTH_INVALID_INPUT", http.StatusUnprocessableEntity, "INVALID_WORKSPACE_NAME", "团队名称须为 1..80 个字符")
			}
			nextName = n
		}
		nextDesc := curDesc
		if in.Description != nil {
			d := strings.TrimSpace(*in.Description)
			if utf8.RuneCountInString(d) > 500 {
				return errs.New("PHG_AUTH_INVALID_INPUT", http.StatusUnprocessableEntity, "INVALID_WORKSPACE_DESC", "团队简介不能超过 500 字符")
			}
			nextDesc = d
		}
		nextSettingsJSON := settingsJSON
		auditAction := "workspace.update"
		if in.Watermark != nil {
			wm := defaultWorkspaceWatermark()
			wm.Enabled = in.Watermark.Enabled
			if t := strings.TrimSpace(in.Watermark.Text); t != "" {
				if utf8.RuneCountInString(t) > 64 {
					t = string([]rune(t)[:64])
				}
				wm.Text = t
			}
			if in.Watermark.Opacity >= 4 && in.Watermark.Opacity <= 45 {
				wm.Opacity = in.Watermark.Opacity
			}
			if in.Watermark.Angle >= -60 && in.Watermark.Angle <= 60 {
				wm.Angle = in.Watermark.Angle
			}
			sm := parseWorkspaceSettingsMap(settingsJSON)
			sm["watermark"] = wm
			if encoded, mErr := json.Marshal(sm); mErr == nil {
				nextSettingsJSON = string(encoded)
			}
			if in.Name == nil && in.Description == nil {
				auditAction = "workspace.watermark_update"
			}
		}
		if _, err := tx.ExecContext(txCtx, `UPDATE phg_workspaces SET name = ?, description = ?, settings_json = ?, updated_at_ms = ? WHERE tenant_id = ? AND id = ?`,
			nextName, nextDesc, nextSettingsJSON, now, rc.TenantID, workspaceID); err != nil {
			return err
		}
		_, aErr := s.audit.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			Action:        auditAction,
			RiskLevel:     "L1",
			TargetType:    "workspace",
			TargetID:      workspaceID,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
			Payload:       map[string]any{"name": nextName, "description": nextDesc},
		})
		return aErr
	})
	if err != nil {
		return nil, err
	}
	list, err := s.ListWorkspaces(ctx, rc)
	if err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].ID == workspaceID {
			return &list[i], nil
		}
	}
	return nil, errs.New("PHG_AUTH_NOT_FOUND", http.StatusNotFound, "WORKSPACE_NOT_FOUND", "工作空间不存在")
}

// DeleteWorkspace archives a team workspace (owner only, forbids personal space or last remaining space).
func (s *Service) DeleteWorkspace(ctx context.Context, rc reqctx.RequestContext, workspaceID string) error {
	if rc.PrincipalType != reqctx.PrincipalUserJWT {
		return errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "HUMAN_JWT_REQUIRED", "仅人类所有者可归档解散团队空间")
	}
	now := s.nowMs()
	err := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		var callerRole string
		if err := tx.QueryRowContext(txCtx, `SELECT role FROM phg_workspace_members WHERE tenant_id = ? AND workspace_id = ? AND user_id = ?`,
			rc.TenantID, workspaceID, rc.ActorID).Scan(&callerRole); err != nil || callerRole != "owner" {
			return errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "OWNER_ROLE_REQUIRED", "仅团队空间所有者可解散该团队空间")
		}
		isPersonal, err := s.checkWorkspacePersonal(txCtx, tx, rc.TenantID, workspaceID)
		if err != nil {
			return err
		}
		if isPersonal {
			return errPersonalWorkspacePrivate()
		}
		var activeCnt int
		_ = tx.QueryRowContext(txCtx, `
			SELECT COUNT(1)
			FROM phg_workspace_members wm
			JOIN phg_workspaces w ON w.id = wm.workspace_id AND w.tenant_id = wm.tenant_id
			WHERE wm.tenant_id = ? AND wm.user_id = ? AND w.status = 'active'`,
			rc.TenantID, rc.ActorID).Scan(&activeCnt)
		if activeCnt <= 1 {
			return errs.New(CodeWorkspaceLastProtected, http.StatusConflict, "LAST_WORKSPACE_PROTECTED", "至少须保留一个活跃的工作空间")
		}
		if _, err := tx.ExecContext(txCtx, `UPDATE phg_workspaces SET status = 'archived', updated_at_ms = ? WHERE tenant_id = ? AND id = ?`,
			now, rc.TenantID, workspaceID); err != nil {
			return err
		}
		_, aErr := s.audit.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			Action:        "workspace.archive",
			RiskLevel:     "L2",
			TargetType:    "workspace",
			TargetID:      workspaceID,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
		})
		return aErr
	})
	return err
}

// LeaveWorkspace removes the caller from a team workspace (protects personal space and last owner).
func (s *Service) LeaveWorkspace(ctx context.Context, rc reqctx.RequestContext, workspaceID string) error {
	if rc.PrincipalType != reqctx.PrincipalUserJWT {
		return errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "HUMAN_JWT_REQUIRED", "仅人类登录会话可退出团队空间")
	}
	var oldRole string
	err := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		isPersonal, err := s.checkWorkspacePersonal(txCtx, tx, rc.TenantID, workspaceID)
		if err != nil {
			return err
		}
		if isPersonal {
			return errs.New(CodePersonalWorkspacePrivate, http.StatusForbidden, "PERSONAL_WORKSPACE_PRIVATE", "个人空间不支持退出")
		}
		if err := tx.QueryRowContext(txCtx, `SELECT role FROM phg_workspace_members WHERE tenant_id = ? AND workspace_id = ? AND user_id = ?`,
			rc.TenantID, workspaceID, rc.ActorID).Scan(&oldRole); err != nil {
			return errs.New("PHG_AUTH_NOT_FOUND", http.StatusNotFound, "MEMBER_NOT_FOUND", "您不在该团队空间中")
		}
		if oldRole == "owner" {
			var ownerCnt int
			_ = tx.QueryRowContext(txCtx, `
				SELECT COUNT(1)
				FROM phg_workspace_members wm
				JOIN phg_users u ON u.id = wm.user_id AND u.tenant_id = wm.tenant_id
				WHERE wm.tenant_id = ? AND wm.workspace_id = ? AND wm.role = 'owner' AND u.status = 'active'`,
				rc.TenantID, workspaceID).Scan(&ownerCnt)
			if ownerCnt <= 1 {
				return errs.New(CodeLastOwnerProtected, http.StatusConflict, "LAST_OWNER_PROTECTED", "您是该团队空间唯一的所有者，请先将其他成员设为所有者后再退出")
			}
		}
		if _, err := tx.ExecContext(txCtx, `DELETE FROM phg_workspace_members WHERE tenant_id = ? AND workspace_id = ? AND user_id = ?`,
			rc.TenantID, workspaceID, rc.ActorID); err != nil {
			return err
		}
		_, aErr := s.audit.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			Action:        "workspace.member_leave",
			RiskLevel:     "L2",
			TargetType:    "workspace",
			TargetID:      workspaceID,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
			Payload:       map[string]any{"oldRole": oldRole},
		})
		return aErr
	})
	if err != nil {
		return err
	}
	_ = s.revoker.RevokeActor(ctx, rc.TenantID, workspaceID, rc.ActorID, "MEMBER_LEFT")
	return nil
}

// =============================================================================
// User Search & Direct Add to Team Space
// =============================================================================

// SearchUsers searches active users in the caller's tenant by display name or email.
func (s *Service) SearchUsers(ctx context.Context, rc reqctx.RequestContext, query, workspaceID string, limit int) ([]UserSearchItem, error) {
	if rc.PrincipalType != reqctx.PrincipalUserJWT {
		return nil, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "HUMAN_JWT_REQUIRED", "仅人类登录会话可检索组织成员")
	}
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" || utf8.RuneCountInString(q) > 120 {
		return nil, errs.New("PHG_AUTH_INVALID_INPUT", http.StatusUnprocessableEntity, "INVALID_QUERY", "搜索关键词须为 1..120 字符")
	}
	if limit <= 0 || limit > maxUserSearchLimit {
		limit = maxUserSearchLimit
	}

	revealEmail := false
	workspaceID = strings.TrimSpace(workspaceID)
	if workspaceID != "" {
		var callerRole string
		if err := s.db.QueryRowContext(ctx, `SELECT role FROM phg_workspace_members WHERE tenant_id = ? AND workspace_id = ? AND user_id = ?`,
			rc.TenantID, workspaceID, rc.ActorID).Scan(&callerRole); err != nil {
			return nil, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "WORKSPACE_MEMBER_REQUIRED", "非当前空间成员，无权检索")
		}
		revealEmail = callerRole == "owner" || callerRole == "admin"
	}

	// Filter in Go after tenant-scoped scan to guarantee 100% SQLite + MySQL 8.0 compatibility without LIKE ESCAPE edge cases.
	rows, err := s.db.QueryContext(ctx, `
		SELECT u.id, u.display_name, u.email, u.avatar_color, COALESCE(wm.role, '')
		FROM phg_users u
		LEFT JOIN phg_workspace_members wm
		    ON wm.tenant_id = u.tenant_id AND wm.workspace_id = ? AND wm.user_id = u.id
		WHERE u.tenant_id = ? AND u.status = 'active' AND u.id <> ?
		ORDER BY u.display_name ASC, u.id ASC
		LIMIT 500`, workspaceID, rc.TenantID, rc.ActorID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]UserSearchItem, 0, limit)
	for rows.Next() {
		var idStr, name, email, color, role string
		if err := rows.Scan(&idStr, &name, &email, &color, &role); err != nil {
			return nil, err
		}
		isSynthetic := strings.HasSuffix(strings.ToLower(email), "@sso.tokeny.local")
		matchName := strings.Contains(strings.ToLower(name), q)
		matchEmail := !isSynthetic && strings.Contains(strings.ToLower(email), q)
		if !matchName && !matchEmail {
			continue
		}
		shownEmail := ""
		if !isSynthetic {
			if revealEmail {
				shownEmail = email
			} else {
				shownEmail = maskEmailAddress(email)
			}
		}
		item := UserSearchItem{
			ID:            idStr,
			DisplayName:   name,
			Email:         shownEmail,
			AvatarColor:   color,
			AvatarInitial: avatarInitialFor(name, email),
		}
		if workspaceID != "" {
			r := role
			item.MemberRole = &r
		}
		out = append(out, item)
		if len(out) >= limit {
			break
		}
	}
	return out, rows.Err()
}

// AddWorkspaceMember adds an existing active tenant user directly to a team workspace.
func (s *Service) AddWorkspaceMember(ctx context.Context, rc reqctx.RequestContext, workspaceID, targetUserID, role string) (map[string]any, error) {
	if rc.PrincipalType != reqctx.PrincipalUserJWT {
		return nil, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "HUMAN_JWT_REQUIRED", "仅人类管理员可添加团队成员")
	}
	targetUserID = strings.TrimSpace(targetUserID)
	if targetUserID == "" {
		return nil, errs.New("PHG_AUTH_INVALID_INPUT", http.StatusUnprocessableEntity, "MISSING_USER_ID", "目标用户 ID 不能为空")
	}
	role = strings.ToLower(strings.TrimSpace(role))
	if role == "" {
		role = "member"
	}
	if !slices.Contains([]string{"owner", "admin", "member", "viewer"}, role) {
		return nil, errs.New("PHG_AUTH_INVALID_INPUT", http.StatusUnprocessableEntity, "INVALID_ROLE", "非法的成员角色")
	}

	now := s.nowMs()
	var name, email, color string
	err := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		isPersonal, err := s.checkWorkspacePersonal(txCtx, tx, rc.TenantID, workspaceID)
		if err != nil {
			return err
		}
		if isPersonal {
			return errPersonalWorkspacePrivate()
		}
		var callerRole string
		if err := tx.QueryRowContext(txCtx, `SELECT role FROM phg_workspace_members WHERE tenant_id = ? AND workspace_id = ? AND user_id = ?`,
			rc.TenantID, workspaceID, rc.ActorID).Scan(&callerRole); err != nil || (callerRole != "owner" && callerRole != "admin") {
			return errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "WORKSPACE_ADMIN_REQUIRED", "需要团队空间管理员权限")
		}
		if role == "owner" && callerRole != "owner" {
			return errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "OWNER_ROLE_REQUIRED", "仅所有者可授予所有者角色")
		}
		if err := tx.QueryRowContext(txCtx, `SELECT display_name, email, avatar_color FROM phg_users WHERE tenant_id = ? AND id = ? AND status = 'active'`,
			rc.TenantID, targetUserID).Scan(&name, &email, &color); err != nil {
			return errs.New("PHG_AUTH_NOT_FOUND", http.StatusNotFound, "USER_NOT_FOUND", "目标用户不存在或不在同一组织内")
		}
		if err := s.quota.CheckAllowance(txCtx, tx, ext.CheckReq{
			TenantID:        rc.TenantID,
			WorkspaceID:     workspaceID,
			Item:            ext.QuotaMembersPerWS,
			Delta:           1,
			CurrentOverride: -1,
		}); err != nil {
			return err
		}
		if _, err := tx.ExecContext(txCtx, `
			INSERT INTO phg_workspace_members (workspace_id, user_id, tenant_id, role, invited_by, created_at_ms, updated_at_ms)
			VALUES (?, ?, ?, ?, ?, ?, ?)`,
			workspaceID, targetUserID, rc.TenantID, role, rc.ActorID, now, now); err != nil {
			if db.IsUniqueConflict(err) {
				return errs.New("PHG_AUTH_CONFLICT", http.StatusConflict, "ALREADY_MEMBER", "该成员已在当前团队空间中")
			}
			return err
		}
		_, aErr := s.audit.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			Action:        "workspace.member_add",
			RiskLevel:     "L1",
			TargetType:    "workspace_member",
			TargetID:      targetUserID,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
			Payload:       map[string]any{"workspaceId": workspaceID, "role": role},
		})
		return aErr
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"id":          targetUserID,
		"userId":      targetUserID,
		"displayName": name,
		"email":       email,
		"avatarColor": color,
		"role":        role,
		"joinedAtMs":  now,
	}, nil
}

// =============================================================================
// Team Invite Links (stored in phg_workspaces.settings_json)
// =============================================================================

func generateInviteTokenForWorkspace(workspaceID string) (string, error) {
	buf := make([]byte, inviteLinkTokenBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return workspaceID + "." + base64.RawURLEncoding.EncodeToString(buf), nil
}

func parseInviteTokenWorkspaceID(token string) string {
	token = strings.TrimSpace(token)
	if token == "" || len(token) > 160 {
		return ""
	}
	dot := strings.IndexByte(token, '.')
	if dot <= 4 || dot >= len(token)-16 {
		return ""
	}
	wsID := token[:dot]
	if !strings.HasPrefix(wsID, "wsp_") {
		return ""
	}
	return wsID
}

// CreateInviteLink issues a reusable team join link (owner/admin only, blocked on personal space).
func (s *Service) CreateInviteLink(ctx context.Context, rc reqctx.RequestContext, workspaceID string, in CreateInviteLinkInput) (*IssuedInviteLink, error) {
	if rc.PrincipalType != reqctx.PrincipalUserJWT {
		return nil, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "HUMAN_JWT_REQUIRED", "仅人类管理员可生成邀请链接")
	}
	role := strings.ToLower(strings.TrimSpace(in.Role))
	if role == "" {
		role = "member"
	}
	if !slices.Contains([]string{"admin", "member", "viewer"}, role) {
		return nil, errs.New("PHG_AUTH_INVALID_INPUT", http.StatusUnprocessableEntity, "INVALID_ROLE", "邀请链接角色仅支持 admin|member|viewer")
	}
	hours := defaultInviteLinkHours
	if in.ExpiresInHours != nil {
		hours = *in.ExpiresInHours
	}
	if hours < 1 || hours > maxInviteLinkHours {
		return nil, errs.New("PHG_AUTH_INVALID_INPUT", http.StatusUnprocessableEntity, "INVALID_EXPIRY", "链接有效期须在 1..720 小时之间")
	}
	maxUses := 0
	if in.MaxUses != nil {
		maxUses = *in.MaxUses
	}
	if maxUses < 0 || maxUses > maxInviteLinkUses {
		return nil, errs.New("PHG_AUTH_INVALID_INPUT", http.StatusUnprocessableEntity, "INVALID_MAX_USES", "最大使用次数须在 0..1000 之间")
	}

	rawToken, err := generateInviteTokenForWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}
	now := s.nowMs()
	linkID := "wil_" + randomBase62(16)
	expMs := now + int64(hours)*int64(time.Hour/time.Millisecond)
	stored := storedInviteLink{
		ID:          linkID,
		TokenHash:   sha256Hex(rawToken),
		Role:        role,
		CreatedBy:   rc.ActorID,
		CreatedAtMs: now,
		ExpiresAtMs: expMs,
		MaxUses:     maxUses,
		UseCount:    0,
	}

	err = s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		var callerRole string
		if err := tx.QueryRowContext(txCtx, `SELECT role FROM phg_workspace_members WHERE tenant_id = ? AND workspace_id = ? AND user_id = ?`,
			rc.TenantID, workspaceID, rc.ActorID).Scan(&callerRole); err != nil || (callerRole != "owner" && callerRole != "admin") {
			return errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "WORKSPACE_ADMIN_REQUIRED", "需要团队空间管理员权限")
		}
		if role == "admin" && callerRole != "owner" {
			return errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "OWNER_ROLE_REQUIRED", "仅团队所有者可生成管理员邀请链接")
		}
		var slug, rawSettings string
		if err := tx.QueryRowContext(txCtx, `SELECT slug, COALESCE(settings_json, '{}') FROM phg_workspaces WHERE tenant_id = ? AND id = ? AND status = 'active'`,
			rc.TenantID, workspaceID).Scan(&slug, &rawSettings); err != nil {
			return errs.New("PHG_AUTH_NOT_FOUND", http.StatusNotFound, "WORKSPACE_NOT_FOUND", "团队空间不存在或已归档")
		}
		if IsPersonalWorkspace(slug, rawSettings) {
			return errPersonalWorkspacePrivate()
		}
		settingsMap := parseWorkspaceSettingsMap(rawSettings)
		links := decodeStoredInviteLinks(settingsMap)
		// Prepend newest and prune oldest inactive links if exceeding cap.
		links = append([]storedInviteLink{stored}, links...)
		if len(links) > maxInviteLinksPerWS {
			links = links[:maxInviteLinksPerWS]
		}
		settingsMap["inviteLinks"] = links
		nextBytes, err := json.Marshal(settingsMap)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(txCtx, `UPDATE phg_workspaces SET settings_json = ?, updated_at_ms = ? WHERE tenant_id = ? AND id = ?`,
			string(nextBytes), now, rc.TenantID, workspaceID); err != nil {
			return err
		}
		_, aErr := s.audit.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			Action:        "workspace.invite_link_create",
			RiskLevel:     "L2",
			TargetType:    "workspace",
			TargetID:      workspaceID,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
			Payload:       map[string]any{"linkId": linkID, "role": role, "expiresAtMs": expMs, "maxUses": maxUses},
		})
		return aErr
	})
	if err != nil {
		return nil, err
	}

	return &IssuedInviteLink{
		InviteLinkView: InviteLinkView{
			ID:          linkID,
			WorkspaceID: workspaceID,
			Role:        role,
			ExpiresAtMs: expMs,
			MaxUses:     maxUses,
			UseCount:    0,
			CreatedAtMs: now,
			CreatedBy:   rc.ActorID,
			Revoked:     false,
		},
		Token: rawToken,
		URL:   "/join/" + rawToken,
	}, nil
}

// ListInviteLinks lists non-revoked invite links for a team workspace (owner/admin only).
func (s *Service) ListInviteLinks(ctx context.Context, rc reqctx.RequestContext, workspaceID string) ([]InviteLinkView, error) {
	if rc.PrincipalType != reqctx.PrincipalUserJWT {
		return nil, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "HUMAN_JWT_REQUIRED", "仅人类管理员可查看邀请链接")
	}
	var callerRole string
	if err := s.db.QueryRowContext(ctx, `SELECT role FROM phg_workspace_members WHERE tenant_id = ? AND workspace_id = ? AND user_id = ?`,
		rc.TenantID, workspaceID, rc.ActorID).Scan(&callerRole); err != nil || (callerRole != "owner" && callerRole != "admin") {
		return nil, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "WORKSPACE_ADMIN_REQUIRED", "需要团队空间管理员权限")
	}
	var rawSettings string
	if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(settings_json, '{}') FROM phg_workspaces WHERE tenant_id = ? AND id = ? AND status = 'active'`,
		rc.TenantID, workspaceID).Scan(&rawSettings); err != nil {
		return nil, errs.New("PHG_AUTH_NOT_FOUND", http.StatusNotFound, "WORKSPACE_NOT_FOUND", "团队空间不存在")
	}
	links := decodeStoredInviteLinks(parseWorkspaceSettingsMap(rawSettings))
	out := make([]InviteLinkView, 0, len(links))
	for _, l := range links {
		if l.RevokedAtMs != 0 {
			continue
		}
		out = append(out, InviteLinkView{
			ID:          l.ID,
			WorkspaceID: workspaceID,
			Role:        l.Role,
			ExpiresAtMs: l.ExpiresAtMs,
			MaxUses:     l.MaxUses,
			UseCount:    l.UseCount,
			CreatedAtMs: l.CreatedAtMs,
			CreatedBy:   l.CreatedBy,
			Revoked:     false,
		})
	}
	return out, nil
}

// RevokeInviteLink marks an invite link revoked immediately (owner/admin only).
func (s *Service) RevokeInviteLink(ctx context.Context, rc reqctx.RequestContext, workspaceID, linkID string) error {
	if rc.PrincipalType != reqctx.PrincipalUserJWT {
		return errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "HUMAN_JWT_REQUIRED", "仅人类管理员可撤销邀请链接")
	}
	now := s.nowMs()
	return s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		var callerRole string
		if err := tx.QueryRowContext(txCtx, `SELECT role FROM phg_workspace_members WHERE tenant_id = ? AND workspace_id = ? AND user_id = ?`,
			rc.TenantID, workspaceID, rc.ActorID).Scan(&callerRole); err != nil || (callerRole != "owner" && callerRole != "admin") {
			return errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "WORKSPACE_ADMIN_REQUIRED", "需要团队空间管理员权限")
		}
		var rawSettings string
		if err := tx.QueryRowContext(txCtx, `SELECT COALESCE(settings_json, '{}') FROM phg_workspaces WHERE tenant_id = ? AND id = ? AND status = 'active'`,
			rc.TenantID, workspaceID).Scan(&rawSettings); err != nil {
			return errs.New("PHG_AUTH_NOT_FOUND", http.StatusNotFound, "WORKSPACE_NOT_FOUND", "团队空间不存在")
		}
		settingsMap := parseWorkspaceSettingsMap(rawSettings)
		links := decodeStoredInviteLinks(settingsMap)
		found := false
		for i := range links {
			if links[i].ID == linkID && links[i].RevokedAtMs == 0 {
				links[i].RevokedAtMs = now
				found = true
				break
			}
		}
		if !found {
			return errInviteLinkNotFound()
		}
		settingsMap["inviteLinks"] = links
		nextBytes, err := json.Marshal(settingsMap)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(txCtx, `UPDATE phg_workspaces SET settings_json = ?, updated_at_ms = ? WHERE tenant_id = ? AND id = ?`,
			string(nextBytes), now, rc.TenantID, workspaceID); err != nil {
			return err
		}
		_, aErr := s.audit.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			Action:        "workspace.invite_link_revoke",
			RiskLevel:     "L2",
			TargetType:    "workspace",
			TargetID:      workspaceID,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
			Payload:       map[string]any{"linkId": linkID},
		})
		return aErr
	})
}

func (s *Service) resolveCallerIdentity(ctx context.Context, tenantID, userID string) (extSub, displayName, avatarColor string, err error) {
	err = s.db.QueryRowContext(ctx, `
		SELECT COALESCE(external_sub, ''), display_name, avatar_color
		FROM phg_users WHERE tenant_id = ? AND id = ? AND status = 'active'`,
		tenantID, userID).Scan(&extSub, &displayName, &avatarColor)
	return extSub, displayName, avatarColor, err
}

func (s *Service) findLinkedUserInTenant(ctx context.Context, q db.Tx, baseSub, targetTenantID string) (userID, status string, found bool, err error) {
	linkedSub := baseSub + "@" + targetTenantID
	var row *sql.Row
	if q != nil {
		row = q.QueryRowContext(ctx, `
			SELECT id, status FROM phg_users
			WHERE tenant_id = ? AND (external_sub = ? OR external_sub = ?)
			LIMIT 1`, targetTenantID, baseSub, linkedSub)
	} else {
		row = s.db.QueryRowContext(ctx, `
			SELECT id, status FROM phg_users
			WHERE tenant_id = ? AND (external_sub = ? OR external_sub = ?)
			LIMIT 1`, targetTenantID, baseSub, linkedSub)
	}
	err = row.Scan(&userID, &status)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", false, nil
	}
	if err != nil {
		return "", "", false, err
	}
	return userID, status, true, nil
}

// PreviewInviteLink validates an invite link token and returns preview metadata (supports cross-tenant Tokeny SSO identities and unauthenticated public preview).
func (s *Service) PreviewInviteLink(ctx context.Context, rc reqctx.RequestContext, token string) (*InviteLinkPreview, error) {
	isAuthed := rc.ActorID != ""
	if isAuthed && rc.PrincipalType != reqctx.PrincipalUserJWT {
		return nil, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "HUMAN_JWT_REQUIRED", "请使用账号登录后查看邀请")
	}
	wsID := parseInviteTokenWorkspaceID(token)
	if wsID == "" {
		return nil, errInviteLinkNotFound()
	}

	var targetTenantID, slug, wsName, wsStatus, rawSettings string
	if err := s.db.QueryRowContext(ctx, `
		SELECT w.tenant_id, w.slug, w.name, w.status, COALESCE(w.settings_json, '{}')
		FROM phg_workspaces w
		JOIN phg_tenants t ON t.id = w.tenant_id AND t.status = 'active'
		WHERE w.id = ?`, wsID).Scan(&targetTenantID, &slug, &wsName, &wsStatus, &rawSettings); err != nil {
		return nil, errInviteLinkNotFound()
	}
	if wsStatus != "active" || IsPersonalWorkspace(slug, rawSettings) {
		return nil, errInviteLinkNotFound()
	}

	wantHash := sha256Hex(strings.TrimSpace(token))
	links := decodeStoredInviteLinks(parseWorkspaceSettingsMap(rawSettings))
	var matched *storedInviteLink
	for i := range links {
		if subtle.ConstantTimeCompare([]byte(links[i].TokenHash), []byte(wantHash)) == 1 {
			matched = &links[i]
			break
		}
	}
	if matched == nil || !matched.usable(s.nowMs()) {
		return nil, errInviteLinkNotFound()
	}

	crossTenant := isAuthed && targetTenantID != rc.TenantID
	targetUserID := rc.ActorID
	if isAuthed && crossTenant {
		extSub, _, _, err := s.resolveCallerIdentity(ctx, rc.TenantID, rc.ActorID)
		if err != nil {
			return nil, err
		}
		baseSub, _ := baseExternalSub(extSub)
		if baseSub == "" {
			return nil, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "CROSS_TENANT_SSO_REQUIRED", "当前本地账号仅可加入同组织团队空间；跨组织团队协作需使用 Tokeny 统一账号")
		}
		uid, st, found, err := s.findLinkedUserInTenant(ctx, nil, baseSub, targetTenantID)
		if err != nil {
			return nil, err
		}
		if found {
			if st != "active" {
				return nil, errs.New("PHG_AUTH_USER_DISABLED", http.StatusForbidden, "ACCOUNT_DISABLED", "您在该组织内的账号已被停用")
			}
			targetUserID = uid
		} else {
			targetUserID = ""
		}
	}

	alreadyMember := false
	if targetUserID != "" {
		var existingRole string
		if s.db.QueryRowContext(ctx, `SELECT role FROM phg_workspace_members WHERE tenant_id = ? AND workspace_id = ? AND user_id = ?`,
			targetTenantID, wsID, targetUserID).Scan(&existingRole) == nil && existingRole != "" {
			alreadyMember = true
		}
	}

	var inviterName string
	_ = s.db.QueryRowContext(ctx, `SELECT display_name FROM phg_users WHERE tenant_id = ? AND id = ?`, targetTenantID, matched.CreatedBy).Scan(&inviterName)

	var memberCnt int
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM phg_workspace_members WHERE tenant_id = ? AND workspace_id = ?`, targetTenantID, wsID).Scan(&memberCnt)

	return &InviteLinkPreview{
		WorkspaceID:   wsID,
		WorkspaceName: wsName,
		Role:          matched.Role,
		InviterName:   inviterName,
		AlreadyMember: alreadyMember,
		ExpiresAtMs:   matched.ExpiresAtMs,
		MemberCount:   memberCnt,
		CrossTenant:   crossTenant,
		TenantID:      targetTenantID,
	}, nil
}

// JoinViaInviteLink joins a team space via invite link, seamlessly provisioning a cross-tenant linked SSO user when needed.
func (s *Service) JoinViaInviteLink(ctx context.Context, rc reqctx.RequestContext, token string) (*InviteLinkJoinResult, error) {
	if rc.PrincipalType != reqctx.PrincipalUserJWT {
		return nil, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "HUMAN_JWT_REQUIRED", "请使用账号登录后加入团队空间")
	}
	wsID := parseInviteTokenWorkspaceID(token)
	if wsID == "" {
		return nil, errInviteLinkNotFound()
	}

	callerExtSub, callerName, callerColor, err := s.resolveCallerIdentity(ctx, rc.TenantID, rc.ActorID)
	if err != nil {
		return nil, errs.New("PHG_AUTH_UNAUTHORIZED", http.StatusUnauthorized, "USER_NOT_FOUND", "当前用户状态异常")
	}
	baseSub, _ := baseExternalSub(callerExtSub)
	wantHash := sha256Hex(strings.TrimSpace(token))
	now := s.nowMs()

	var (
		targetTenantID string
		wsName         string
		joinUserID     string
		grantedRole    string
		crossTenant    bool
	)

	err = s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		var slug, wsStatus, rawSettings string
		if err := tx.QueryRowContext(txCtx, `
			SELECT w.tenant_id, w.slug, w.name, w.status, COALESCE(w.settings_json, '{}')
			FROM phg_workspaces w
			JOIN phg_tenants t ON t.id = w.tenant_id AND t.status = 'active'
			WHERE w.id = ?`, wsID).Scan(&targetTenantID, &slug, &wsName, &wsStatus, &rawSettings); err != nil {
			return errInviteLinkNotFound()
		}
		if wsStatus != "active" || IsPersonalWorkspace(slug, rawSettings) {
			return errInviteLinkNotFound()
		}

		settingsMap := parseWorkspaceSettingsMap(rawSettings)
		links := decodeStoredInviteLinks(settingsMap)
		matchIdx := -1
		for i := range links {
			if subtle.ConstantTimeCompare([]byte(links[i].TokenHash), []byte(wantHash)) == 1 {
				matchIdx = i
				break
			}
		}
		if matchIdx < 0 || !links[matchIdx].usable(now) {
			return errInviteLinkNotFound()
		}
		link := &links[matchIdx]

		crossTenant = targetTenantID != rc.TenantID
		joinUserID = rc.ActorID

		if crossTenant {
			if baseSub == "" {
				return errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "CROSS_TENANT_SSO_REQUIRED", "当前本地账号仅可加入同组织团队空间；跨组织团队协作需使用 Tokeny 统一账号")
			}
			uid, st, found, err := s.findLinkedUserInTenant(txCtx, tx, baseSub, targetTenantID)
			if err != nil {
				return err
			}
			if found {
				if st != "active" {
					return errs.New("PHG_AUTH_USER_DISABLED", http.StatusForbidden, "ACCOUNT_DISABLED", "您在该组织内的账号已被停用")
				}
				joinUserID = uid
			} else {
				joinUserID = s.idGen.MustNew(id.PrefixUser)
				linkedSub := baseSub + "@" + targetTenantID
				linkedEmail := buildLinkedSSOEmail(baseSub, targetTenantID)
				if callerColor == "" {
					callerColor = pickAvatarColor(baseSub)
				}
				if _, err := tx.ExecContext(txCtx, `
					INSERT INTO phg_users (id, tenant_id, email, display_name, password_hash, auth_provider, external_sub, avatar_color, status, session_ver, last_login_at_ms, created_at_ms, updated_at_ms)
					VALUES (?, ?, ?, ?, '', 'tokeny_oidc', ?, ?, 'active', 1, ?, ?, ?)`,
					joinUserID, targetTenantID, linkedEmail, truncateRunes(callerName, 64), linkedSub, callerColor, now, now, now); err != nil {
					return err
				}
			}
		}

		var oldRole string
		_ = tx.QueryRowContext(txCtx, `SELECT role FROM phg_workspace_members WHERE tenant_id = ? AND workspace_id = ? AND user_id = ?`,
			targetTenantID, wsID, joinUserID).Scan(&oldRole)

		if workspaceRoleRank[oldRole] >= workspaceRoleRank[link.Role] {
			// Idempotent re-join: do not burn an invite use!
			grantedRole = oldRole
			return nil
		}

		if oldRole == "" {
			if err := s.quota.CheckAllowance(txCtx, tx, ext.CheckReq{
				TenantID:        targetTenantID,
				WorkspaceID:     wsID,
				Item:            ext.QuotaMembersPerWS,
				Delta:           1,
				CurrentOverride: -1,
			}); err != nil {
				return err
			}
			if _, err := tx.ExecContext(txCtx, `
				INSERT INTO phg_workspace_members (workspace_id, user_id, tenant_id, role, invited_by, created_at_ms, updated_at_ms)
				VALUES (?, ?, ?, ?, ?, ?, ?)`,
				wsID, joinUserID, targetTenantID, link.Role, link.CreatedBy, now, now); err != nil {
				return err
			}
		} else {
			if _, err := tx.ExecContext(txCtx, `
				UPDATE phg_workspace_members SET role = ?, updated_at_ms = ?
				WHERE tenant_id = ? AND workspace_id = ? AND user_id = ?`,
				link.Role, now, targetTenantID, wsID, joinUserID); err != nil {
				return err
			}
		}

		link.UseCount++
		settingsMap["inviteLinks"] = links
		nextBytes, err := json.Marshal(settingsMap)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(txCtx, `UPDATE phg_workspaces SET settings_json = ?, updated_at_ms = ? WHERE tenant_id = ? AND id = ?`,
			string(nextBytes), now, targetTenantID, wsID); err != nil {
			return err
		}
		grantedRole = link.Role

		_, aErr := s.audit.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      targetTenantID,
			ActorID:       joinUserID,
			PrincipalType: reqctx.PrincipalUserJWT,
			Action:        "workspace.member_joined_via_link",
			RiskLevel:     "L2",
			TargetType:    "workspace",
			TargetID:      wsID,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
			Payload:       map[string]any{"linkId": link.ID, "role": grantedRole, "oldRole": oldRole, "crossTenant": crossTenant},
		})
		return aErr
	})
	if err != nil {
		return nil, err
	}

	res := &InviteLinkJoinResult{
		WorkspaceID:    wsID,
		WorkspaceName:  wsName,
		Role:           grantedRole,
		Joined:         true,
		SwitchedTenant: crossTenant,
	}
	if crossTenant {
		sess, err := s.issueSessionForUser(ctx, targetTenantID, joinUserID)
		if err != nil {
			return nil, err
		}
		res.Session = sess
	}
	return res, nil
}

// =============================================================================
// Cross-Tenant Linked Workspaces & Tenant Switching (Tokeny SSO multi-org)
// =============================================================================

func (s *Service) issueSessionForUser(ctx context.Context, tenantID, userID string) (*AuthSessionDTO, error) {
	var status string
	var sessionVer int64
	if err := s.db.QueryRowContext(ctx, `
		SELECT u.status, u.session_ver
		FROM phg_users u
		JOIN phg_tenants t ON t.id = u.tenant_id AND t.status = 'active'
		WHERE u.tenant_id = ? AND u.id = ?`, tenantID, userID).Scan(&status, &sessionVer); err != nil {
		return nil, errs.New("PHG_AUTH_NOT_FOUND", http.StatusNotFound, "USER_NOT_FOUND", "目标组织账号不存在")
	}
	if status != "active" {
		return nil, errs.New("PHG_AUTH_USER_DISABLED", http.StatusForbidden, "ACCOUNT_DISABLED", "目标组织账号已被停用")
	}
	token := s.signJWT(userID, tenantID, sessionVer, 7*24*time.Hour)
	rc := reqctx.RequestContext{
		TenantID:      tenantID,
		ActorID:       userID,
		PrincipalType: reqctx.PrincipalUserJWT,
	}
	sess, err := s.GetMe(ctx, rc)
	if err != nil {
		return nil, err
	}
	sess.AccessToken = token
	return sess, nil
}

// ListLinkedWorkspaces returns workspaces the caller's Tokeny SSO identity belongs to in OTHER tenants.
func (s *Service) ListLinkedWorkspaces(ctx context.Context, rc reqctx.RequestContext) ([]WorkspaceSummaryDTO, error) {
	out := make([]WorkspaceSummaryDTO, 0)
	if rc.PrincipalType != reqctx.PrincipalUserJWT {
		return out, nil
	}
	extSub, _, _, err := s.resolveCallerIdentity(ctx, rc.TenantID, rc.ActorID)
	if err != nil {
		return out, nil
	}
	baseSub, _ := baseExternalSub(extSub)
	if baseSub == "" {
		return out, nil
	}

	rows, err := s.db.QueryContext(ctx, `
		SELECT w.id, w.tenant_id, w.name, w.slug, COALESCE(w.description, ''), w.is_default, w.status,
		       COALESCE(w.settings_json, '{}'), wm.role, w.created_at_ms, w.updated_at_ms, u.external_sub
		FROM phg_users u
		JOIN phg_tenants t ON t.id = u.tenant_id AND t.status = 'active'
		JOIN phg_workspace_members wm ON wm.tenant_id = u.tenant_id AND wm.user_id = u.id
		JOIN phg_workspaces w ON w.tenant_id = wm.tenant_id AND w.id = wm.workspace_id AND w.status = 'active'
		WHERE u.status = 'active'
		  AND u.tenant_id <> ?
		  AND (u.external_sub = ? OR u.external_sub LIKE ?)
		ORDER BY w.is_default DESC, w.created_at_ms ASC
		LIMIT 200`, rc.TenantID, baseSub, baseSub+"@%")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var item WorkspaceSummaryDTO
		var isDef int
		var settingsJSON, uSub string
		if err := rows.Scan(
			&item.ID, &item.TenantID, &item.Name, &item.Slug, &item.Description,
			&isDef, &item.Status, &settingsJSON, &item.Role, &item.CreatedAtMs, &item.UpdatedAtMs, &uSub,
		); err != nil {
			return nil, err
		}
		_, isHome := baseExternalSub(uSub)
		item.IsDefault = isDef == 1
		item.IsPersonal = IsPersonalWorkspace(item.Slug, settingsJSON)
		if !isHome && item.IsPersonal {
			// Never surface another organization's personal space
			continue
		}
		item.MyRole = item.Role
		item.Linked = true
		item.LinkedHome = isHome
		if item.IsPersonal {
			item.MemberCount = 1
		} else {
			_ = s.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM phg_workspace_members WHERE tenant_id = ? AND workspace_id = ?`,
				item.TenantID, item.ID).Scan(&item.MemberCount)
		}
		_ = s.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM phg_projects WHERE tenant_id = ? AND workspace_id = ?`,
			item.TenantID, item.ID).Scan(&item.ProjectCount)
		out = append(out, item)
	}
	return out, rows.Err()
}

// SwitchTenant issues a fresh session JWT for the caller's linked SSO identity in targetTenantID.
func (s *Service) SwitchTenant(ctx context.Context, rc reqctx.RequestContext, targetTenantID string) (*AuthSessionDTO, error) {
	if rc.PrincipalType != reqctx.PrincipalUserJWT {
		return nil, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "HUMAN_JWT_REQUIRED", "仅人类登录会话可切换组织空间")
	}
	targetTenantID = strings.TrimSpace(targetTenantID)
	if targetTenantID == "" || targetTenantID == rc.TenantID {
		return nil, errs.New("PHG_AUTH_INVALID_INPUT", http.StatusUnprocessableEntity, "INVALID_TENANT_ID", "目标组织标识无效")
	}
	extSub, _, _, err := s.resolveCallerIdentity(ctx, rc.TenantID, rc.ActorID)
	if err != nil {
		return nil, errs.New("PHG_AUTH_UNAUTHORIZED", http.StatusUnauthorized, "USER_NOT_FOUND", "当前用户状态异常")
	}
	baseSub, _ := baseExternalSub(extSub)
	if baseSub == "" {
		return nil, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "SSO_IDENTITY_REQUIRED", "当前账号未关联跨组织身份")
	}
	targetUserID, status, found, err := s.findLinkedUserInTenant(ctx, nil, baseSub, targetTenantID)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, errs.New("PHG_AUTH_NOT_FOUND", http.StatusNotFound, "LINKED_TENANT_NOT_FOUND", "未找到目标组织中的关联成员")
	}
	if status != "active" {
		return nil, errs.New("PHG_AUTH_USER_DISABLED", http.StatusForbidden, "ACCOUNT_DISABLED", "目标组织账号已被停用")
	}
	return s.issueSessionForUser(ctx, targetTenantID, targetUserID)
}

// =============================================================================
// Workspace Project Folders (个人分组 / 团队分组 — stored inside phg_workspaces.settings_json)
// =============================================================================

func (s *Service) ListWorkspaceFolders(ctx context.Context, rc reqctx.RequestContext, workspaceID string) ([]ProjectFolderDTO, error) {
	var callerRole string
	if err := s.db.QueryRowContext(ctx, `SELECT role FROM phg_workspace_members WHERE tenant_id = ? AND workspace_id = ? AND user_id = ?`,
		rc.TenantID, workspaceID, rc.ActorID).Scan(&callerRole); err != nil {
		return nil, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "WORKSPACE_MEMBER_REQUIRED", "非当前空间成员，无权查看分组")
	}
	var rawSettings string
	if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(settings_json, '{}') FROM phg_workspaces WHERE tenant_id = ? AND id = ? AND status = 'active'`,
		rc.TenantID, workspaceID).Scan(&rawSettings); err != nil {
		return nil, errs.New("PHG_AUTH_NOT_FOUND", http.StatusNotFound, "WORKSPACE_NOT_FOUND", "工作空间不存在")
	}
	folders := decodeStoredFolders(parseWorkspaceSettingsMap(rawSettings))
	if len(folders) == 0 {
		return []ProjectFolderDTO{}, nil
	}

	// Count projects per folderId by scanning active workspace projects' settings_json.
	counts := make(map[string]int, len(folders))
	pRows, err := s.db.QueryContext(ctx, `SELECT COALESCE(settings_json, '{}') FROM phg_projects WHERE tenant_id = ? AND workspace_id = ?`,
		rc.TenantID, workspaceID)
	if err == nil {
		defer pRows.Close()
		for pRows.Next() {
			var pSet string
			if pRows.Scan(&pSet) == nil && pSet != "" && pSet != "{}" {
				var meta struct {
					FolderID string `json:"folderId"`
				}
				if json.Unmarshal([]byte(pSet), &meta) == nil && meta.FolderID != "" {
					counts[meta.FolderID]++
				}
			}
		}
	}

	out := make([]ProjectFolderDTO, 0, len(folders))
	for _, f := range folders {
		out = append(out, ProjectFolderDTO{
			ID:           f.ID,
			WorkspaceID:  workspaceID,
			Name:         f.Name,
			Position:     f.Position,
			ProjectCount: counts[f.ID],
			CreatedAtMs:  f.CreatedAtMs,
			UpdatedAtMs:  f.UpdatedAtMs,
		})
	}
	return out, nil
}

func (s *Service) CreateWorkspaceFolder(ctx context.Context, rc reqctx.RequestContext, workspaceID, rawName string) (*ProjectFolderDTO, error) {
	name := strings.TrimSpace(rawName)
	if n := utf8.RuneCountInString(name); n < 1 || n > maxFolderNameRunes {
		return nil, errs.New("PHG_AUTH_INVALID_INPUT", http.StatusUnprocessableEntity, "INVALID_FOLDER_NAME", "分组名称须为 1..60 个字符")
	}
	now := s.nowMs()
	folderID := "fld_" + randomBase62(14)
	var created storedProjectFolder

	err := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		var callerRole string
		if err := tx.QueryRowContext(txCtx, `SELECT role FROM phg_workspace_members WHERE tenant_id = ? AND workspace_id = ? AND user_id = ?`,
			rc.TenantID, workspaceID, rc.ActorID).Scan(&callerRole); err != nil || callerRole == "viewer" {
			return errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "WORKSPACE_WRITE_REQUIRED", "只读访客无法新建项目分组")
		}
		var rawSettings string
		if err := tx.QueryRowContext(txCtx, `SELECT COALESCE(settings_json, '{}') FROM phg_workspaces WHERE tenant_id = ? AND id = ? AND status = 'active'`,
			rc.TenantID, workspaceID).Scan(&rawSettings); err != nil {
			return errs.New("PHG_AUTH_NOT_FOUND", http.StatusNotFound, "WORKSPACE_NOT_FOUND", "工作空间不存在")
		}
		settingsMap := parseWorkspaceSettingsMap(rawSettings)
		folders := decodeStoredFolders(settingsMap)
		if len(folders) >= maxFoldersPerWorkspace {
			return errs.New("PHG_AUTH_CONFLICT", http.StatusConflict, "TOO_MANY_FOLDERS", "单个空间最多创建 50 个项目分组")
		}
		for _, f := range folders {
			if strings.EqualFold(f.Name, name) {
				return errs.New("PHG_AUTH_CONFLICT", http.StatusConflict, "FOLDER_NAME_EXISTS", "已存在同名的项目分组")
			}
		}
		maxPos := 0
		for _, f := range folders {
			if f.Position >= maxPos {
				maxPos = f.Position + 1
			}
		}
		created = storedProjectFolder{
			ID:          folderID,
			Name:        name,
			Position:    maxPos,
			CreatedAtMs: now,
			UpdatedAtMs: now,
		}
		folders = append(folders, created)
		settingsMap["folders"] = folders
		nextBytes, err := json.Marshal(settingsMap)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(txCtx, `UPDATE phg_workspaces SET settings_json = ?, updated_at_ms = ? WHERE tenant_id = ? AND id = ?`,
			string(nextBytes), now, rc.TenantID, workspaceID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &ProjectFolderDTO{
		ID:           created.ID,
		WorkspaceID:  workspaceID,
		Name:         created.Name,
		Position:     created.Position,
		ProjectCount: 0,
		CreatedAtMs:  created.CreatedAtMs,
		UpdatedAtMs:  created.UpdatedAtMs,
	}, nil
}

func (s *Service) UpdateWorkspaceFolder(ctx context.Context, rc reqctx.RequestContext, workspaceID, folderID string, in UpdateFolderInput) (*ProjectFolderDTO, error) {
	now := s.nowMs()
	var updated storedProjectFolder
	err := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		var callerRole string
		if err := tx.QueryRowContext(txCtx, `SELECT role FROM phg_workspace_members WHERE tenant_id = ? AND workspace_id = ? AND user_id = ?`,
			rc.TenantID, workspaceID, rc.ActorID).Scan(&callerRole); err != nil || callerRole == "viewer" {
			return errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "WORKSPACE_WRITE_REQUIRED", "只读访客无法修改项目分组")
		}
		var rawSettings string
		if err := tx.QueryRowContext(txCtx, `SELECT COALESCE(settings_json, '{}') FROM phg_workspaces WHERE tenant_id = ? AND id = ? AND status = 'active'`,
			rc.TenantID, workspaceID).Scan(&rawSettings); err != nil {
			return errs.New("PHG_AUTH_NOT_FOUND", http.StatusNotFound, "WORKSPACE_NOT_FOUND", "工作空间不存在")
		}
		settingsMap := parseWorkspaceSettingsMap(rawSettings)
		folders := decodeStoredFolders(settingsMap)
		idx := -1
		for i := range folders {
			if folders[i].ID == folderID {
				idx = i
				break
			}
		}
		if idx < 0 {
			return errs.New("PHG_AUTH_NOT_FOUND", http.StatusNotFound, "FOLDER_NOT_FOUND", "项目分组不存在")
		}
		if in.Name != nil {
			clean := strings.TrimSpace(*in.Name)
			if n := utf8.RuneCountInString(clean); n < 1 || n > maxFolderNameRunes {
				return errs.New("PHG_AUTH_INVALID_INPUT", http.StatusUnprocessableEntity, "INVALID_FOLDER_NAME", "分组名称须为 1..60 个字符")
			}
			for i, f := range folders {
				if i != idx && strings.EqualFold(f.Name, clean) {
					return errs.New("PHG_AUTH_CONFLICT", http.StatusConflict, "FOLDER_NAME_EXISTS", "已存在同名的项目分组")
				}
			}
			folders[idx].Name = clean
		}
		if in.Position != nil && *in.Position >= 0 {
			folders[idx].Position = *in.Position
		}
		folders[idx].UpdatedAtMs = now
		updated = folders[idx]
		settingsMap["folders"] = folders
		nextBytes, err := json.Marshal(settingsMap)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(txCtx, `UPDATE phg_workspaces SET settings_json = ?, updated_at_ms = ? WHERE tenant_id = ? AND id = ?`,
			string(nextBytes), now, rc.TenantID, workspaceID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &ProjectFolderDTO{
		ID:          updated.ID,
		WorkspaceID: workspaceID,
		Name:        updated.Name,
		Position:    updated.Position,
		CreatedAtMs: updated.CreatedAtMs,
		UpdatedAtMs: updated.UpdatedAtMs,
	}, nil
}

func (s *Service) DeleteWorkspaceFolder(ctx context.Context, rc reqctx.RequestContext, workspaceID, folderID string) error {
	now := s.nowMs()
	return s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		var callerRole string
		if err := tx.QueryRowContext(txCtx, `SELECT role FROM phg_workspace_members WHERE tenant_id = ? AND workspace_id = ? AND user_id = ?`,
			rc.TenantID, workspaceID, rc.ActorID).Scan(&callerRole); err != nil || callerRole == "viewer" {
			return errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "WORKSPACE_WRITE_REQUIRED", "只读访客无法删除项目分组")
		}
		var rawSettings string
		if err := tx.QueryRowContext(txCtx, `SELECT COALESCE(settings_json, '{}') FROM phg_workspaces WHERE tenant_id = ? AND id = ? AND status = 'active'`,
			rc.TenantID, workspaceID).Scan(&rawSettings); err != nil {
			return errs.New("PHG_AUTH_NOT_FOUND", http.StatusNotFound, "WORKSPACE_NOT_FOUND", "工作空间不存在")
		}
		settingsMap := parseWorkspaceSettingsMap(rawSettings)
		folders := decodeStoredFolders(settingsMap)
		nextFolders := make([]storedProjectFolder, 0, len(folders))
		found := false
		for _, f := range folders {
			if f.ID == folderID {
				found = true
				continue
			}
			nextFolders = append(nextFolders, f)
		}
		if !found {
			return errs.New("PHG_AUTH_NOT_FOUND", http.StatusNotFound, "FOLDER_NOT_FOUND", "项目分组不存在")
		}
		settingsMap["folders"] = nextFolders
		nextBytes, err := json.Marshal(settingsMap)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(txCtx, `UPDATE phg_workspaces SET settings_json = ?, updated_at_ms = ? WHERE tenant_id = ? AND id = ?`,
			string(nextBytes), now, rc.TenantID, workspaceID); err != nil {
			return err
		}

		// Ungroup projects that pointed to the deleted folder without deleting the projects themselves.
		rows, err := tx.QueryContext(txCtx, `SELECT id, COALESCE(settings_json, '{}') FROM phg_projects WHERE tenant_id = ? AND workspace_id = ?`,
			rc.TenantID, workspaceID)
		if err != nil {
			return err
		}
		type prjPatch struct {
			id       string
			settings string
		}
		var patches []prjPatch
		for rows.Next() {
			var pid, pSet string
			if rows.Scan(&pid, &pSet) == nil && strings.Contains(pSet, folderID) {
				pm := parseWorkspaceSettingsMap(pSet)
				if fid, _ := pm["folderId"].(string); fid == folderID {
					delete(pm, "folderId")
					if b, mErr := json.Marshal(pm); mErr == nil {
						patches = append(patches, prjPatch{id: pid, settings: string(b)})
					}
				}
			}
		}
		_ = rows.Close()
		for _, pt := range patches {
			if _, err := tx.ExecContext(txCtx, `UPDATE phg_projects SET settings_json = ?, updated_at_ms = ? WHERE tenant_id = ? AND id = ?`,
				pt.settings, now, rc.TenantID, pt.id); err != nil {
				return err
			}
		}
		return nil
	})
}
