package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"

	"github.com/tokeny-ai/phasegrid/internal/domain/project"
	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/events"
	"github.com/tokeny-ai/phasegrid/internal/platform/ext"
	"github.com/tokeny-ai/phasegrid/internal/platform/id"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
)

const (
	argonTime    uint32 = 2
	argonMemory  uint32 = 19 * 1024 // OWASP 19 MiB bounded per slot
	argonThreads uint8  = 1
	argonKeyLen  uint32 = 32
	base62Chars         = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
)

var emailRegex = regexp.MustCompile(`^[a-zA-Z0-9._%+\-]+@[a-zA-Z0-9.\-]+\.[a-zA-Z]{2,}$`)

var roleDefaultScopes = map[string][]string{
	"owner":     {"project:read", "project:write", "task:read", "task:write", "comment:write", "timesheet:write", "baseline:write", "portal:write", "portal:manage", "export:read", "ai:invoke", "mcp:invoke", "workspace:admin"},
	"admin":     {"project:read", "project:write", "task:read", "task:write", "comment:write", "timesheet:write", "baseline:write", "portal:write", "portal:manage", "export:read", "ai:invoke", "mcp:invoke", "workspace:admin"},
	"member":    {"project:read", "task:read", "task:write", "comment:write", "timesheet:write", "baseline:write", "export:read", "ai:invoke", "mcp:invoke"},
	"viewer":    {"project:read", "task:read", "export:read"},
	"manager":   {"project:read", "project:write", "task:read", "task:write", "comment:write", "timesheet:write", "baseline:write", "portal:write", "portal:manage", "export:read", "ai:invoke", "mcp:invoke"},
	"editor":    {"project:read", "task:read", "task:write", "comment:write", "timesheet:write", "baseline:write", "export:read", "ai:invoke", "mcp:invoke"},
	"commenter": {"project:read", "task:read", "export:read", "comment:write", "timesheet:write"},
}

// roleAllows checks whether a workspace role (owner|admin|member|viewer) or project override role
// (manager|editor|commenter|viewer) grants requiredScope.
func roleAllows(role, requiredScope string) bool {
	if requiredScope == "" {
		return role != ""
	}
	return slices.Contains(roleDefaultScopes[role], requiredScope)
}

// keyAllowsScope checks API key / MCP scopes while preserving backward compatibility for keys
// minted with task:write when performing finer-grained comment:write or timesheet:write operations.
func keyAllowsScope(rc reqctx.RequestContext, requiredScope string) bool {
	if requiredScope == "" || !rc.IsKeyOrAgent() {
		return true
	}
	if rc.HasScope(requiredScope) {
		return true
	}
	if (requiredScope == "comment:write" || requiredScope == "timesheet:write") && rc.HasScope("task:write") {
		return true
	}
	return false
}

type Config struct {
	DB              *db.DBBundle
	IDGen           *id.Generator
	Quota           ext.QuotaPolicyGuard
	Audit           ext.AuditLogger
	Mode            string // "local" | "saas"
	Demo            bool
	AutoLoginUnsafe bool
	JWTSecret       []byte
	PublicBaseURL   string
	SSO             SSOConfig
	NowFunc         func() int64
}

type Service struct {
	db              *db.DBBundle
	idGen           *id.Generator
	quota           ext.QuotaPolicyGuard
	audit           ext.AuditLogger
	revoker         ext.CollabSessionRevoker
	mode            string
	demo            bool
	autoLoginUnsafe bool
	jwtSecret       []byte
	publicBaseURL   string
	sso             SSOConfig
	nowFunc         func() int64
	argonSem        chan struct{}
	dummySalt       [16]byte
	dummyHash       []byte

	localDefaultUserID      string
	localDefaultTenantID    string
	localDefaultWorkspaceID string
	onTenantPlanChanged     func(tenantID string)
	eventsBus               atomic.Pointer[events.Bus]
}

// SetEventsBus attaches the domain event bus for access control notifications (D09 §4.14).
func (s *Service) SetEventsBus(bus *events.Bus) {
	s.eventsBus.Store(bus)
}

func (s *Service) SetPlanInvalidator(fn func(tenantID string)) {
	s.onTenantPlanChanged = fn
}

func (s *Service) Mode() string { return s.mode }

func NewService(cfg Config) (*Service, error) {
	idg := cfg.IDGen
	if idg == nil {
		idg = id.DefaultGenerator
	}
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
	ssoCfg := cfg.SSO
	ssoCfg.Normalize()
	if err := ssoCfg.Validate(); err != nil {
		return nil, err
	}

	mode := strings.ToLower(strings.TrimSpace(cfg.Mode))
	if mode == "" {
		mode = "local"
	}
	autoLoginUnsafe := cfg.AutoLoginUnsafe
	if ssoCfg.Enabled {
		mode = "saas"
		autoLoginUnsafe = false
	} else if mode == "saas" && autoLoginUnsafe {
		return nil, errors.New("auth: --auto-login-unsafe is strictly forbidden in --mode=saas")
	}
	if mode == "saas" {
		ssoCfg.SaasMode = true
	}
	secret := cfg.JWTSecret
	if len(secret) < 32 {
		secret = make([]byte, 32)
		if _, err := rand.Read(secret); err != nil {
			return nil, err
		}
	}
	pubURL := strings.TrimRight(strings.TrimSpace(cfg.PublicBaseURL), "/")
	if pubURL == "" {
		pubURL = "http://127.0.0.1:8092"
	}

	s := &Service{
		db:              cfg.DB,
		idGen:           idg,
		quota:           qg,
		audit:           al,
		revoker:         ext.NoopCollabSessionRevoker{},
		mode:            mode,
		demo:            cfg.Demo,
		autoLoginUnsafe: autoLoginUnsafe,
		jwtSecret:       secret,
		publicBaseURL:   pubURL,
		sso:             ssoCfg,
		nowFunc:         nf,
		argonSem:        make(chan struct{}, 4),
	}
	_, _ = rand.Read(s.dummySalt[:])
	s.dummyHash = make([]byte, argonKeyLen)
	_, _ = rand.Read(s.dummyHash)
	return s, nil
}

func (s *Service) SetCollabRevoker(r ext.CollabSessionRevoker) {
	if r != nil {
		s.revoker = r
	}
}

func (s *Service) nowMs() int64 { return s.nowFunc() }

// BootstrapLocalEnvironment idempotently initializes the local workspace, demo team, and 3 flagship projects.
func (s *Service) BootstrapLocalEnvironment(ctx context.Context, prjSvc project.Service) (defaultShareToken string, err error) {
	if s.mode != "local" {
		return "", nil
	}
	var tntID, usrID, wspID string
	qErr := s.db.QueryRowContext(ctx, `
		SELECT u.tenant_id, u.id, wm.workspace_id
		FROM phg_users u
		JOIN phg_workspace_members wm ON wm.user_id = u.id AND wm.tenant_id = u.tenant_id
		JOIN phg_workspaces w ON w.id = wm.workspace_id AND w.tenant_id = wm.tenant_id AND w.status = 'active'
		ORDER BY w.is_default DESC, u.created_at_ms ASC LIMIT 1`).Scan(&tntID, &usrID, &wspID)
	if qErr == nil && usrID != "" {
		s.localDefaultTenantID = tntID
		s.localDefaultUserID = usrID
		s.localDefaultWorkspaceID = wspID
		// Ensure existing local demo DB also has a private Personal Space alongside the team space.
		var hasPersonal int
		_ = s.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM phg_workspaces WHERE tenant_id = ? AND slug = 'personal' AND status = 'active'`, tntID).Scan(&hasPersonal)
		if hasPersonal == 0 {
			pNow := s.nowMs()
			pWspID := s.idGen.MustNew(id.PrefixWorkspace)
			_ = s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
				if _, err := tx.ExecContext(txCtx, `
					INSERT INTO phg_workspaces (id, tenant_id, slug, name, description, is_default, status, settings_json, created_by, created_at_ms, updated_at_ms)
					VALUES (?, ?, 'personal', '个人空间', '仅自己可见的私有项目空间', 0, 'active', '{"spaceType":"personal"}', ?, ?, ?)`,
					pWspID, tntID, usrID, pNow, pNow); err != nil {
					return err
				}
				_, err := tx.ExecContext(txCtx, `
					INSERT INTO phg_workspace_members (workspace_id, user_id, tenant_id, role, invited_by, created_at_ms, updated_at_ms)
					VALUES (?, ?, ?, 'owner', ?, ?, ?)`,
					pWspID, usrID, tntID, usrID, pNow, pNow)
				return err
			})
		}
		return "", nil
	}

	now := s.nowMs()
	tntID = s.idGen.MustNew(id.PrefixTenant)
	usrID = s.idGen.MustNew(id.PrefixUser)
	usr2ID := s.idGen.MustNew(id.PrefixUser)
	usr3ID := s.idGen.MustNew(id.PrefixUser)
	wspID = s.idGen.MustNew(id.PrefixWorkspace)
	pwHash, err := s.hashPassword("phasegrid123")
	if err != nil {
		return "", err
	}

	err = s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		if _, err := tx.ExecContext(txCtx, `
			INSERT INTO phg_tenants (id, tenant_id, slug, name, plan_tier, status, tokeny_org_id, settings_json, created_at_ms, updated_at_ms)
			VALUES (?, ?, 'local-studio', '序格本地研发中心', 'ce', 'active', '', '{}', ?, ?)`,
			tntID, tntID, now, now); err != nil {
			return err
		}
		users := []struct {
			id, email, name, color, role string
		}{
			{usrID, "admin@phasegrid.local", "陈默 (架构负责人)", "#2563EB", "owner"},
			{usr2ID, "suwan@phasegrid.local", "苏婉 (后端主程)", "#7C3AED", "admin"},
			{usr3ID, "linxuran@phasegrid.local", "林序然 (产品交付)", "#059669", "member"},
		}
		for _, u := range users {
			if _, err := tx.ExecContext(txCtx, `
				INSERT INTO phg_users (id, tenant_id, email, display_name, password_hash, auth_provider, avatar_color, status, session_ver, created_at_ms, updated_at_ms)
				VALUES (?, ?, ?, ?, ?, 'local', ?, 'active', 1, ?, ?)`,
				u.id, tntID, u.email, u.name, pwHash, u.color, now, now); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(txCtx, `
			INSERT INTO phg_workspaces (id, tenant_id, slug, name, description, is_default, status, settings_json, created_by, created_at_ms, updated_at_ms)
			VALUES (?, ?, 'flagship-rd', '核心产品与客户交付空间', '预置中国法定调休日历与关键路径基线对照', 1, 'active', '{"spaceType":"team"}', ?, ?, ?)`,
			wspID, tntID, usrID, now, now); err != nil {
			return err
		}
		for _, u := range users {
			if _, err := tx.ExecContext(txCtx, `
				INSERT INTO phg_workspace_members (workspace_id, user_id, tenant_id, role, invited_by, created_at_ms, updated_at_ms)
				VALUES (?, ?, ?, ?, ?, ?, ?)`,
				wspID, u.id, tntID, u.role, usrID, now, now); err != nil {
				return err
			}
		}
		// Provision a private Personal Space for the primary demo owner so SpaceSwitcher showcases both Personal & Team spaces.
		personalWspID := s.idGen.MustNew(id.PrefixWorkspace)
		if _, err := tx.ExecContext(txCtx, `
			INSERT INTO phg_workspaces (id, tenant_id, slug, name, description, is_default, status, settings_json, created_by, created_at_ms, updated_at_ms)
			VALUES (?, ?, 'personal', '个人空间', '仅自己可见的私有项目空间', 0, 'active', '{"spaceType":"personal"}', ?, ?, ?)`,
			personalWspID, tntID, usrID, now, now); err != nil {
			return err
		}
		if _, err := tx.ExecContext(txCtx, `
			INSERT INTO phg_workspace_members (workspace_id, user_id, tenant_id, role, invited_by, created_at_ms, updated_at_ms)
			VALUES (?, ?, ?, 'owner', ?, ?, ?)`,
			personalWspID, usrID, tntID, usrID, now, now); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return "", err
	}

	s.localDefaultTenantID = tntID
	s.localDefaultUserID = usrID
	s.localDefaultWorkspaceID = wspID

	if _, err := prjSvc.EnsureTenantCalendars(ctx, tntID); err != nil {
		return "", err
	}

	if s.demo && prjSvc != nil {
		rc := reqctx.RequestContext{
			RequestID:      "req_bootstrap_seed",
			TenantID:       tntID,
			ActorID:        usrID,
			BoundWorkspace: wspID,
			WorkspaceRole:  "owner",
			PrincipalType:  reqctx.PrincipalUserJWT,
		}
		tpls, _ := prjSvc.ListTemplates(ctx, "")
		seeds := []struct {
			idx  int
			code string
		}{
			{1, "GOV-CLOUD"},
			{4, "SEC-DJCP3"},
			{0, "AI-SAAS-20"}, // Created last so flagship AI SaaS project appears first in updated_at_ms DESC list
		}
		anchorISO := time.Now().UTC().AddDate(0, 0, -3).Format("2006-01-02")
		memberIDs := []string{usrID, usr2ID, usr3ID}
		for _, sd := range seeds {
			if sd.idx >= len(tpls) {
				continue
			}
			tpl := tpls[sd.idx]
			prj, cErr := prjSvc.CreateProject(ctx, rc, project.CreateProjectCmd{
				WorkspaceID:            wspID,
				Code:                   sd.code,
				Name:                   tpl.Name,
				Description:            tpl.Description,
				AnchorStartDate:        anchorISO,
				AnchorStartHalf:        "AM",
				TemplateID:             tpl.Slug,
				StartImmediately:       true,
				CaptureInitialBaseline: true,
			})
			if cErr == nil && prj != nil {
				// Assign team members round-robin across leaf tasks so Workload Heatmap & Kanban cards show rich real collaboration!
				snap, _, sErr := prjSvc.GetCompactSnapshot(ctx, rc, prj.ID, project.SnapshotOpts{IncludeBaseline: "active"})
				if sErr == nil && snap != nil {
					leafIdx := 0
					for _, row := range snap.Tasks.Rows {
						tid, _ := row[0].(string)
						isSum := 0
						switch v := row[6].(type) {
						case int:
							isSum = v
						case int64:
							isSum = int(v)
						case float64:
							isSum = int(v)
						}
						if tid == "" || isSum == 1 {
							continue
						}
						uid := memberIDs[leafIdx%len(memberIDs)]
						uidPtr := &uid
						alloc := 100
						_, _ = prjSvc.UpdateTask(ctx, rc, project.UpdateTaskCmd{
							ProjectID:     prj.ID,
							TaskID:        tid,
							AssigneeID:    &uidPtr,
							AllocationPct: &alloc,
						})
						// Advance early tasks cleanly through the legal state machine (todo -> in_progress -> in_review / done / blocked)
						switch leafIdx {
						case 0, 1:
							pct100 := 100
							_, _ = prjSvc.TransitionTaskStatus(ctx, rc, project.TransitionTaskCmd{
								ProjectID: prj.ID, TaskID: tid, TargetStatus: project.StatusInProgress,
							})
							_, _ = prjSvc.TransitionTaskStatus(ctx, rc, project.TransitionTaskCmd{
								ProjectID: prj.ID, TaskID: tid, TargetStatus: project.StatusDone, ProgressPct: &pct100,
							})
						case 2:
							pct85 := 85
							_, _ = prjSvc.TransitionTaskStatus(ctx, rc, project.TransitionTaskCmd{
								ProjectID: prj.ID, TaskID: tid, TargetStatus: project.StatusInProgress, ProgressPct: &pct85,
							})
							_, _ = prjSvc.TransitionTaskStatus(ctx, rc, project.TransitionTaskCmd{
								ProjectID: prj.ID, TaskID: tid, TargetStatus: project.StatusInReview, ProgressPct: &pct85,
							})
						case 3:
							pct65 := 65
							_, _ = prjSvc.TransitionTaskStatus(ctx, rc, project.TransitionTaskCmd{
								ProjectID: prj.ID, TaskID: tid, TargetStatus: project.StatusInProgress, ProgressPct: &pct65,
							})
							if sd.code == "AI-SAAS-20" {
								newDur := 8
								_, _ = prjSvc.RescheduleTask(ctx, rc, project.RescheduleTaskCmd{
									ProjectID: prj.ID, TaskID: tid, ConstraintStartSlot: -1, DurationHalfDays: &newDur,
								})
							}
						case 4:
							pct40 := 40
							_, _ = prjSvc.TransitionTaskStatus(ctx, rc, project.TransitionTaskCmd{
								ProjectID: prj.ID, TaskID: tid, TargetStatus: project.StatusInProgress, ProgressPct: &pct40,
							})
						case 5:
							if sd.code == "AI-SAAS-20" {
								pct30 := 30
								_, _ = prjSvc.TransitionTaskStatus(ctx, rc, project.TransitionTaskCmd{
									ProjectID: prj.ID, TaskID: tid, TargetStatus: project.StatusInProgress, ProgressPct: &pct30,
								})
								_, _ = prjSvc.TransitionTaskStatus(ctx, rc, project.TransitionTaskCmd{
									ProjectID: prj.ID, TaskID: tid, TargetStatus: project.StatusBlocked, BlockedReason: "等待第三方支付沙箱证书联调",
								})
							}
						}
						leafIdx++
					}
				}
			}
		}
	}
	return "", nil
}

type UserDTO struct {
	ID          string `json:"id"`
	Email       string `json:"email"`
	DisplayName string `json:"displayName"`
	AvatarColor string `json:"avatarColor"`
	TokenyBound bool   `json:"tokenyBound"`
}

type WorkspaceMemberItem struct {
	ID           string `json:"id"`
	TenantID     string `json:"tenantId,omitempty"`
	Name         string `json:"name"`
	Slug         string `json:"slug"`
	Description  string `json:"description,omitempty"`
	Role         string `json:"role"`
	MyRole       string `json:"myRole,omitempty"`
	IsDefault    bool   `json:"isDefault"`
	IsPersonal   bool   `json:"isPersonal"`
	MemberCount  int    `json:"memberCount,omitempty"`
	ProjectCount int    `json:"projectCount,omitempty"`
	Linked       bool   `json:"linked,omitempty"`
	LinkedHome   bool   `json:"linkedHome,omitempty"`
}

type AuthSessionDTO struct {
	AccessToken      string                `json:"accessToken,omitempty"`
	User             UserDTO               `json:"user"`
	TenantID         string                `json:"tenantId"`
	PlanTier         string                `json:"planTier"`
	Mode             string                `json:"mode"`
	Workspaces       []WorkspaceMemberItem `json:"workspaces"`
	DefaultWorkspace *WorkspaceMemberItem  `json:"defaultWorkspace,omitempty"`
}

func (s *Service) Register(ctx context.Context, email, password, displayName, workspaceName, clientIP, reqID string) (*AuthSessionDTO, error) {
	if s.sso.Enabled {
		return nil, errs.New("PHG_AUTH_LOCAL_DISABLED", http.StatusForbidden, "SSO_ONLY_MODE", "当前 SaaS 服务已启用 Tokeny 单点登录，已关闭本地密码注册")
	}
	cleanEmail := strings.ToLower(strings.TrimSpace(email))
	if !emailRegex.MatchString(cleanEmail) {
		return nil, errs.New("PHG_AUTH_INVALID_INPUT", http.StatusUnprocessableEntity, "INVALID_EMAIL", "邮箱格式不合法")
	}
	if len(password) < 8 || len(password) > 128 {
		return nil, errs.New("PHG_AUTH_INVALID_INPUT", http.StatusUnprocessableEntity, "WEAK_PASSWORD", "密码长度须在 8..128 位之间")
	}
	cleanName := strings.TrimSpace(displayName)
	if cleanName == "" {
		cleanName = strings.Split(cleanEmail, "@")[0]
	}
	wsName := strings.TrimSpace(workspaceName)
	if wsName == "" {
		wsName = cleanName + "的项目空间"
	}

	pwHash, err := s.hashPassword(password)
	if err != nil {
		return nil, err
	}

	now := s.nowMs()
	tntID := s.idGen.MustNew(id.PrefixTenant)
	usrID := s.idGen.MustNew(id.PrefixUser)
	wspID := s.idGen.MustNew(id.PrefixWorkspace)
	plan := "free"
	if s.mode == "local" {
		plan = "ce"
	}
	slug := "tnt-" + tntID[4:14]

	err = s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		var exists int
		_ = tx.QueryRowContext(txCtx, `SELECT COUNT(1) FROM phg_users WHERE email = ?`, cleanEmail).Scan(&exists)
		if exists > 0 {
			return errs.New("PHG_AUTH_EMAIL_CONFLICT", http.StatusConflict, "EMAIL_ALREADY_REGISTERED", "该邮箱已被注册")
		}
		if _, err := tx.ExecContext(txCtx, `
			INSERT INTO phg_tenants (id, tenant_id, slug, name, plan_tier, status, tokeny_org_id, settings_json, created_at_ms, updated_at_ms)
			VALUES (?, ?, ?, ?, ?, 'active', '', '{}', ?, ?)`,
			tntID, tntID, slug, wsName, plan, now, now); err != nil {
			return err
		}
		if _, err := tx.ExecContext(txCtx, `
			INSERT INTO phg_users (id, tenant_id, email, display_name, password_hash, auth_provider, avatar_color, status, session_ver, created_at_ms, updated_at_ms)
			VALUES (?, ?, ?, ?, ?, 'local', '#4F46E5', 'active', 1, ?, ?)`,
			usrID, tntID, cleanEmail, cleanName, pwHash, now, now); err != nil {
			return err
		}
		if _, err := tx.ExecContext(txCtx, `
			INSERT INTO phg_workspaces (id, tenant_id, slug, name, description, is_default, status, settings_json, created_by, created_at_ms, updated_at_ms)
			VALUES (?, ?, 'default', ?, '', 1, 'active', '{}', ?, ?, ?)`,
			wspID, tntID, wsName, usrID, now, now); err != nil {
			return err
		}
		if _, err := tx.ExecContext(txCtx, `
			INSERT INTO phg_workspace_members (workspace_id, user_id, tenant_id, role, invited_by, created_at_ms, updated_at_ms)
			VALUES (?, ?, ?, 'owner', ?, ?, ?)`,
			wspID, usrID, tntID, usrID, now, now); err != nil {
			return err
		}
		_, aErr := s.audit.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      tntID,
			ActorID:       usrID,
			PrincipalType: reqctx.PrincipalUserJWT,
			Action:        "auth.register",
			RiskLevel:     "L1",
			TargetType:    "user",
			TargetID:      usrID,
			RequestID:     reqID,
			ClientIP:      clientIP,
			Payload:       map[string]any{"email": cleanEmail, "workspaceId": wspID},
		})
		return aErr
	})
	if err != nil {
		return nil, err
	}

	token := s.signJWT(usrID, tntID, 1, 7*24*time.Hour)
	rc := reqctx.RequestContext{TenantID: tntID, ActorID: usrID, PrincipalType: reqctx.PrincipalUserJWT}
	sess, err := s.GetMe(ctx, rc)
	if err != nil {
		return nil, err
	}
	sess.AccessToken = token
	return sess, nil
}

func (s *Service) Login(ctx context.Context, email, password string) (*AuthSessionDTO, error) {
	if s.sso.Enabled {
		return nil, errs.New("PHG_AUTH_LOCAL_DISABLED", http.StatusForbidden, "SSO_ONLY_MODE", "当前 SaaS 服务已启用 Tokeny 单点登录，请使用 Tokeny 账号登录")
	}
	cleanEmail := strings.ToLower(strings.TrimSpace(email))
	var usrID, tntID, pwHash, status string
	var sessionVer int64
	err := s.db.QueryRowContext(ctx, `
		SELECT id, tenant_id, password_hash, status, session_ver
		FROM phg_users WHERE email = ?`, cleanEmail).Scan(&usrID, &tntID, &pwHash, &status, &sessionVer)
	if err != nil {
		s.verifyDummyPassword(password)
		return nil, errs.New("PHG_AUTH_INVALID_CREDENTIALS", http.StatusUnauthorized, "BAD_EMAIL_OR_PASSWORD", "邮箱或密码不正确")
	}
	if status != "active" {
		s.verifyDummyPassword(password)
		return nil, errs.New("PHG_AUTH_USER_DISABLED", http.StatusForbidden, "ACCOUNT_DISABLED", "账号已被停用")
	}
	if !s.verifyPassword(password, pwHash) {
		return nil, errs.New("PHG_AUTH_INVALID_CREDENTIALS", http.StatusUnauthorized, "BAD_EMAIL_OR_PASSWORD", "邮箱或密码不正确")
	}

	_ = s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		_, uErr := tx.ExecContext(txCtx, `UPDATE phg_users SET last_login_at_ms = ?, updated_at_ms = ? WHERE id = ?`, s.nowMs(), s.nowMs(), usrID)
		return uErr
	})

	token := s.signJWT(usrID, tntID, sessionVer, 7*24*time.Hour)
	rc := reqctx.RequestContext{TenantID: tntID, ActorID: usrID, PrincipalType: reqctx.PrincipalUserJWT}
	sess, err := s.GetMe(ctx, rc)
	if err != nil {
		return nil, err
	}
	sess.AccessToken = token
	return sess, nil
}

func (s *Service) GetMe(ctx context.Context, rc reqctx.RequestContext) (*AuthSessionDTO, error) {
	if rc.TenantID == "" || rc.ActorID == "" {
		return nil, errs.New("PHG_AUTH_UNAUTHORIZED", http.StatusUnauthorized, "MISSING_SESSION", "未登录或登录态已失效")
	}
	var u UserDTO
	var extSub, planTier string
	err := s.db.QueryRowContext(ctx, `
		SELECT u.id, u.email, u.display_name, u.avatar_color, u.external_sub, t.plan_tier
		FROM phg_users u
		JOIN phg_tenants t ON t.id = u.tenant_id
		WHERE u.tenant_id = ? AND u.id = ? AND u.status = 'active'`,
		rc.TenantID, rc.ActorID).Scan(&u.ID, &u.Email, &u.DisplayName, &u.AvatarColor, &extSub, &planTier)
	if err != nil {
		return nil, errs.New("PHG_AUTH_UNAUTHORIZED", http.StatusUnauthorized, "USER_NOT_FOUND", "用户不存在或已停用")
	}
	u.TokenyBound = extSub != ""

	wsList, err := s.ListWorkspaces(ctx, rc)
	if err != nil {
		return nil, err
	}
	workspaces := make([]WorkspaceMemberItem, 0, len(wsList))
	for _, w := range wsList {
		workspaces = append(workspaces, WorkspaceMemberItem{
			ID:           w.ID,
			TenantID:     w.TenantID,
			Name:         w.Name,
			Slug:         w.Slug,
			Description:  w.Description,
			Role:         w.Role,
			MyRole:       w.MyRole,
			IsDefault:    w.IsDefault,
			IsPersonal:   w.IsPersonal,
			MemberCount:  w.MemberCount,
			ProjectCount: w.ProjectCount,
		})
	}
	var defPtr *WorkspaceMemberItem
	if len(workspaces) > 0 {
		cp := workspaces[0]
		defPtr = &cp
	}
	return &AuthSessionDTO{
		User:             u,
		TenantID:         rc.TenantID,
		PlanTier:         planTier,
		Mode:             s.mode,
		Workspaces:       workspaces,
		DefaultWorkspace: defPtr,
	}, nil
}

// AuthenticateHTTP authenticates HTTP/WS/MCP requests, applying the four-gate loopback check for --auto-login-unsafe.
func (s *Service) AuthenticateHTTP(r *http.Request, isMCP bool) (reqctx.RequestContext, error) {
	reqID := strings.TrimSpace(r.Header.Get("X-Request-Id"))
	if reqID == "" {
		reqID = "req_" + randomHex(8)
	}
	clientIP := extractDirectIP(r.RemoteAddr)

	rawToken := ""
	authHdr := strings.TrimSpace(r.Header.Get("Authorization"))
	if strings.HasPrefix(strings.ToLower(authHdr), "bearer ") {
		rawToken = strings.TrimSpace(authHdr[7:])
	}
	if rawToken == "" {
		rawToken = strings.TrimSpace(r.Header.Get("X-PhaseGrid-Key"))
	}
	// HttpOnly session cookie for persistent login & authenticated PDF/CSV downloads (never on /mcp);
	// over HTTPS only __Host-phg_session counts.
	if rawToken == "" && !isMCP {
		rawToken = RequestCookie(r, SessionCookieName)
	}
	// Support WebSocket Sec-WebSocket-Protocol: phg.auth.<token> (D04 §5.1 — zero URL query token!)
	if rawToken == "" && strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		for _, proto := range strings.Split(r.Header.Get("Sec-WebSocket-Protocol"), ",") {
			p := strings.TrimSpace(proto)
			if strings.HasPrefix(p, "phg.auth.") {
				rawToken = strings.TrimPrefix(p, "phg.auth.")
				break
			}
		}
	}

	if rawToken != "" {
		if strings.HasPrefix(rawToken, "phg_oa_") {
			return s.authenticateOAuthToken(r.Context(), rawToken, isMCP, reqID, clientIP)
		}
		if strings.HasPrefix(rawToken, "phg_key_") {
			return s.authenticateAPIKey(r.Context(), rawToken, isMCP, reqID, clientIP)
		}
		return s.authenticateJWT(r.Context(), rawToken, reqID, clientIP)
	}

	// Four-gate --auto-login-unsafe check: local mode + flag + strict loopback IP + no proxy headers + NEVER /mcp + not explicitly logged out
	explicitLogout := RequestCookie(r, LoggedOutCookieName) == "1"
	if s.mode == "local" && s.autoLoginUnsafe && !isMCP && !explicitLogout && s.localDefaultUserID != "" {
		if isStrictLoopbackRequest(r) {
			return reqctx.RequestContext{
				RequestID:      reqID,
				TenantID:       s.localDefaultTenantID,
				ActorID:        s.localDefaultUserID,
				BoundWorkspace: s.localDefaultWorkspaceID,
				WorkspaceRole:  "owner",
				PrincipalType:  reqctx.PrincipalUserJWT,
				ClientIP:       clientIP,
			}, nil
		}
	}

	return reqctx.RequestContext{}, errs.New("PHG_AUTH_UNAUTHORIZED", http.StatusUnauthorized, "MISSING_CREDENTIALS", "请提供有效的访问凭证")
}

// TokenExpMs extracts expiration unix ms from a request's JWT or API key for WS session anchoring.
func (s *Service) TokenExpMs(r *http.Request) int64 {
	rawToken := ""
	authHdr := strings.TrimSpace(r.Header.Get("Authorization"))
	if strings.HasPrefix(strings.ToLower(authHdr), "bearer ") {
		rawToken = strings.TrimSpace(authHdr[7:])
	}
	if rawToken == "" {
		rawToken = strings.TrimSpace(r.Header.Get("X-PhaseGrid-Key"))
	}
	if rawToken == "" {
		rawToken = RequestCookie(r, SessionCookieName)
	}
	if rawToken == "" {
		for _, proto := range strings.Split(r.Header.Get("Sec-WebSocket-Protocol"), ",") {
			p := strings.TrimSpace(proto)
			if strings.HasPrefix(p, "phg.auth.") {
				rawToken = strings.TrimPrefix(p, "phg.auth.")
				break
			}
		}
	}
	if rawToken == "" {
		return s.nowMs() + 24*3600*1000
	}
	if strings.HasPrefix(rawToken, "phg_key_") {
		sum := sha256.Sum256([]byte(rawToken))
		var exp int64
		_ = s.db.QueryRowContext(r.Context(), `SELECT expires_at_ms FROM phg_api_keys WHERE secret_hash = ? AND status = 'active'`, hex.EncodeToString(sum[:])).Scan(&exp)
		if exp <= 0 {
			return s.nowMs() + 365*24*3600*1000
		}
		return exp
	}
	claims, err := s.parseJWT(rawToken)
	if err != nil {
		return 0
	}
	return claims.ExpMs
}

func (s *Service) authenticateAPIKey(ctx context.Context, rawKey string, isMCP bool, reqID, clientIP string) (reqctx.RequestContext, error) {
	sum := sha256.Sum256([]byte(rawKey))
	hashHex := hex.EncodeToString(sum[:])

	var keyID, tntID, wspID, creatorID, scopesJSON, allowedPrjJSON, keyStatus, userStatus, tenantStatus, wsRole string
	var expiresAtMs int64
	err := s.db.QueryRowContext(ctx, `
		SELECT k.id, k.tenant_id, k.workspace_id, k.created_by, k.scopes_json, k.allowed_projects_json, k.status, k.expires_at_ms,
		       u.status, t.status, COALESCE(wm.role, '')
		FROM phg_api_keys k
		JOIN phg_users u ON u.id = k.created_by AND u.tenant_id = k.tenant_id
		JOIN phg_tenants t ON t.id = k.tenant_id
		LEFT JOIN phg_workspace_members wm ON wm.workspace_id = k.workspace_id AND wm.user_id = k.created_by AND wm.tenant_id = k.tenant_id
		WHERE k.secret_hash = ?`, hashHex).
		Scan(&keyID, &tntID, &wspID, &creatorID, &scopesJSON, &allowedPrjJSON, &keyStatus, &expiresAtMs, &userStatus, &tenantStatus, &wsRole)
	if err != nil {
		return reqctx.RequestContext{}, errs.New("PHG_AUTH_INVALID_API_KEY", http.StatusUnauthorized, "UNKNOWN_API_KEY", "API 密钥无效")
	}
	if tenantStatus != "active" {
		return reqctx.RequestContext{}, errs.New("PHG_AUTH_TENANT_SUSPENDED", http.StatusForbidden, "TENANT_SUSPENDED", "当前企业租户已暂停或归档")
	}
	if keyStatus != "active" || userStatus != "active" || wsRole == "" {
		return reqctx.RequestContext{}, errs.New("PHG_AUTH_INVALID_API_KEY", http.StatusUnauthorized, "KEY_OR_MEMBER_REVOKED", "密钥已吊销或签发人已移出工作空间")
	}
	if expiresAtMs > 0 && s.nowMs() >= expiresAtMs {
		return reqctx.RequestContext{}, errs.New("PHG_AUTH_TOKEN_EXPIRED", http.StatusUnauthorized, "API_KEY_EXPIRED", "API 密钥已过期")
	}

	var keyScopes, allowedProjects []string
	_ = json.Unmarshal([]byte(scopesJSON), &keyScopes)
	_ = json.Unmarshal([]byte(allowedPrjJSON), &allowedProjects)

	// Real-time intersection: UserWorkspaceRolePerm(wsRole) ∩ ApiKeyScopes(keyID) (PHG-DOC-03 §4.3 & D01 §6.5)
	rolePerm := roleDefaultScopes[wsRole]
	effectiveScopes := make([]string, 0, len(keyScopes))
	for _, sc := range keyScopes {
		if slices.Contains(rolePerm, sc) {
			effectiveScopes = append(effectiveScopes, sc)
		}
	}
	pType := reqctx.PrincipalAPIKey
	if isMCP {
		pType = reqctx.PrincipalMCPAgent
		if !slices.Contains(effectiveScopes, "mcp:invoke") {
			return reqctx.RequestContext{}, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "MISSING_MCP_SCOPE", "该密钥未授予 mcp:invoke 权限")
		}
	}

	return reqctx.RequestContext{
		RequestID:       reqID,
		TenantID:        tntID,
		ActorID:         creatorID,
		BoundWorkspace:  wspID,
		WorkspaceRole:   wsRole,
		PrincipalType:   pType,
		KeyID:           keyID,
		AllowedScopes:   effectiveScopes,
		AllowedProjects: allowedProjects,
		ClientIP:        clientIP,
	}, nil
}

func (s *Service) authenticateOAuthToken(ctx context.Context, rawToken string, isMCP bool, reqID, clientIP string) (reqctx.RequestContext, error) {
	sum := sha256.Sum256([]byte(rawToken))
	hashHex := hex.EncodeToString(sum[:])

	var tokID, tntID, wspID, userID, scopesRaw, userStatus, tenantStatus, wsRole string
	var expiresAtMs int64
	err := s.db.QueryRowContext(ctx, `
		SELECT o.id, o.tenant_id, o.workspace_id, o.user_id, o.scopes, o.access_expires_at_ms,
		       u.status, t.status, COALESCE(wm.role, '')
		FROM phg_oauth_tokens o
		JOIN phg_users u ON u.id = o.user_id AND u.tenant_id = o.tenant_id
		JOIN phg_tenants t ON t.id = o.tenant_id
		LEFT JOIN phg_workspace_members wm ON wm.workspace_id = o.workspace_id AND wm.user_id = o.user_id AND wm.tenant_id = o.tenant_id
		WHERE o.access_token_hash = ? AND o.revoked_at_ms IS NULL`, hashHex).
		Scan(&tokID, &tntID, &wspID, &userID, &scopesRaw, &expiresAtMs, &userStatus, &tenantStatus, &wsRole)
	if err != nil {
		return reqctx.RequestContext{}, errs.New("PHG_AUTH_UNAUTHORIZED", http.StatusUnauthorized, "OAUTH_TOKEN_INVALID", "OAuth 访问令牌无效或已撤销")
	}
	if tenantStatus != "active" {
		return reqctx.RequestContext{}, errs.New("PHG_AUTH_TENANT_SUSPENDED", http.StatusForbidden, "TENANT_SUSPENDED", "当前企业租户已暂停或归档")
	}
	if userStatus != "active" || wsRole == "" {
		return reqctx.RequestContext{}, errs.New("PHG_AUTH_UNAUTHORIZED", http.StatusUnauthorized, "MEMBER_REVOKED", "授权用户状态异常或已移出工作空间")
	}
	if expiresAtMs <= s.nowMs() {
		return reqctx.RequestContext{}, errs.New("PHG_AUTH_TOKEN_EXPIRED", http.StatusUnauthorized, "OAUTH_TOKEN_EXPIRED", "OAuth 访问令牌已过期")
	}
	rolePerm := roleDefaultScopes[wsRole]
	reqScopes := strings.Fields(scopesRaw)
	effectiveScopes := make([]string, 0, len(reqScopes))
	for _, sc := range reqScopes {
		if slices.Contains(rolePerm, sc) {
			effectiveScopes = append(effectiveScopes, sc)
		}
	}
	pType := reqctx.PrincipalAPIKey
	if isMCP {
		pType = reqctx.PrincipalMCPAgent
		if !slices.Contains(effectiveScopes, "mcp:invoke") {
			return reqctx.RequestContext{}, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "MISSING_MCP_SCOPE", "该 OAuth 令牌未授予 mcp:invoke 权限")
		}
	}
	return reqctx.RequestContext{
		RequestID:      reqID,
		TenantID:       tntID,
		ActorID:        userID,
		BoundWorkspace: wspID,
		WorkspaceRole:  wsRole,
		PrincipalType:  pType,
		KeyID:          tokID,
		AllowedScopes:  effectiveScopes,
		ClientIP:       clientIP,
	}, nil
}

func (s *Service) authenticateJWT(ctx context.Context, rawJWT, reqID, clientIP string) (reqctx.RequestContext, error) {
	claims, err := s.parseJWT(rawJWT)
	if err != nil {
		return reqctx.RequestContext{}, err
	}
	var status, tenantStatus string
	var sessionVer int64
	var wspID, wsRole string
	err = s.db.QueryRowContext(ctx, `
		SELECT u.status, t.status, u.session_ver, COALESCE(wm.workspace_id, ''), COALESCE(wm.role, '')
		FROM phg_users u
		JOIN phg_tenants t ON t.id = u.tenant_id
		LEFT JOIN phg_workspace_members wm ON wm.tenant_id = u.tenant_id AND wm.user_id = u.id
		WHERE u.tenant_id = ? AND u.id = ?
		ORDER BY wm.created_at_ms ASC LIMIT 1`,
		claims.TenantID, claims.UserID).Scan(&status, &tenantStatus, &sessionVer, &wspID, &wsRole)
	if err != nil || status != "active" || sessionVer != claims.Ver {
		return reqctx.RequestContext{}, errs.New("PHG_AUTH_UNAUTHORIZED", http.StatusUnauthorized, "SESSION_INVALIDATED", "登录会话已失效，请重新登录")
	}
	if tenantStatus != "active" {
		return reqctx.RequestContext{}, errs.New("PHG_AUTH_TENANT_SUSPENDED", http.StatusForbidden, "TENANT_SUSPENDED", "当前企业租户已暂停或归档")
	}
	return reqctx.RequestContext{
		RequestID:      reqID,
		TenantID:       claims.TenantID,
		ActorID:        claims.UserID,
		BoundWorkspace: wspID,
		WorkspaceRole:  wsRole,
		PrincipalType:  reqctx.PrincipalUserJWT,
		ClientIP:       clientIP,
	}, nil
}

// AuthorizeProjectAccess verifies workspace membership + project visibility + project member role override
// + BoundWorkspace + scope + API key AllowedProjects whitelist (D09 §4.14).
func (s *Service) AuthorizeProjectAccess(ctx context.Context, rc reqctx.RequestContext, projectID, requiredScope string) (workspaceID string, role string, err error) {
	if rc.TenantID == "" || (rc.ActorID == "" && rc.PrincipalType != reqctx.PrincipalSystem) {
		return "", "", errs.New("PHG_AUTH_UNAUTHORIZED", http.StatusUnauthorized, "MISSING_CREDENTIALS", "缺少有效访问凭证")
	}
	if !rc.IsProjectAllowed(projectID) {
		return "", "", errs.New("PHG_PRJ_NOT_FOUND", http.StatusNotFound, "PROJECT_OUT_OF_KEY_WHITELIST", "项目不存在或不在密钥允许范围内")
	}
	if rc.PrincipalType == reqctx.PrincipalSystem {
		if err = s.db.QueryRowContext(ctx, `SELECT workspace_id FROM phg_projects WHERE tenant_id = ? AND id = ?`,
			rc.TenantID, projectID).Scan(&workspaceID); err != nil {
			return "", "", errs.New("PHG_PRJ_NOT_FOUND", http.StatusNotFound, "PROJECT_NOT_FOUND", "项目不存在或无访问权限")
		}
		return workspaceID, "owner", nil
	}

	var visibility, wsRole, prjRole string
	err = s.db.QueryRowContext(ctx, `
		SELECT p.workspace_id, COALESCE(p.visibility, 'workspace'), wm.role, COALESCE(pm.role, '')
		FROM phg_projects p
		JOIN phg_workspace_members wm
		  ON wm.tenant_id = p.tenant_id AND wm.workspace_id = p.workspace_id AND wm.user_id = ?
		LEFT JOIN phg_project_members pm
		  ON pm.tenant_id = p.tenant_id AND pm.project_id = p.id AND pm.user_id = ?
		WHERE p.tenant_id = ? AND p.id = ?`,
		rc.ActorID, rc.ActorID, rc.TenantID, projectID).Scan(&workspaceID, &visibility, &wsRole, &prjRole)
	if err != nil {
		return "", "", errs.New("PHG_PRJ_NOT_FOUND", http.StatusNotFound, "PROJECT_NOT_FOUND", "项目不存在或无访问权限")
	}
	if rc.IsKeyOrAgent() && rc.BoundWorkspace != "" && rc.BoundWorkspace != workspaceID {
		return "", "", errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "API_KEY_WORKSPACE_MISMATCH", "API 密钥不允许跨工作空间访问")
	}

	effectiveRole, ok := resolveEffectiveProjectRole(wsRole, visibility, prjRole)
	if !ok {
		// Hide private projects from non-admin non-members with uniform 404 to prevent ID enumeration.
		return "", "", errs.New("PHG_PRJ_NOT_FOUND", http.StatusNotFound, "PROJECT_NOT_FOUND", "项目不存在或无访问权限")
	}
	if requiredScope != "" {
		if !roleAllows(effectiveRole, requiredScope) || !keyAllowsScope(rc, requiredScope) {
			return "", "", errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "INSUFFICIENT_SCOPE", "当前角色或密钥缺少所需操作权限: "+requiredScope)
		}
	}
	return workspaceID, effectiveRole, nil
}

// APIKeyDTO & MintMCPQuickKey (D01 §5.1.4 & D06 §5.2.5)
type APIKeyDTO struct {
	ID              string         `json:"id"`
	WorkspaceID     string         `json:"workspaceId"`
	Name            string         `json:"name"`
	KeyPrefix       string         `json:"keyPrefix"`
	RawKey          string         `json:"rawKey,omitempty"`
	Scopes          []string       `json:"scopes"`
	AllowedProjects []string       `json:"allowedProjects"`
	Status          string         `json:"status"`
	ExpiresAtMs     int64          `json:"expiresAtMs"`
	CreatedAtMs     int64          `json:"createdAtMs"`
	MCPConfigSnippet map[string]any `json:"mcpConfigSnippet,omitempty"`
}

func (s *Service) CreateAPIKey(ctx context.Context, rc reqctx.RequestContext, workspaceID, name string, scopes, allowedProjects []string, expiresInDays int) (*APIKeyDTO, error) {
	if rc.PrincipalType != reqctx.PrincipalUserJWT {
		return nil, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "HUMAN_JWT_REQUIRED", "仅允许人类登录会话签发 API 密钥")
	}
	var role string
	if err := s.db.QueryRowContext(ctx, `SELECT role FROM phg_workspace_members WHERE tenant_id = ? AND workspace_id = ? AND user_id = ?`,
		rc.TenantID, workspaceID, rc.ActorID).Scan(&role); err != nil || role == "viewer" {
		return nil, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "INSUFFICIENT_WORKSPACE_ROLE", "观察者无权签发 API 密钥")
	}
	if len(scopes) == 0 {
		scopes = []string{"mcp:invoke", "project:read", "task:read", "task:write", "ai:invoke"}
	}
	// Enforce D01 §3.4 & §5.2: API keys may never hold workspace:admin / tenant:owner or exceed caller's workspace role scopes.
	allowedRoleScopes := roleDefaultScopes[role]
	dedupScopes := make([]string, 0, len(scopes))
	for _, sc := range scopes {
		sc = strings.TrimSpace(sc)
		if sc == "" {
			continue
		}
		if sc == "workspace:admin" || sc == "tenant:owner" || !slices.Contains(allowedRoleScopes, sc) {
			return nil, errs.New("PHG_AUTH_SCOPE_ESCALATION", http.StatusForbidden, "API_KEY_SCOPE_FORBIDDEN", "API 密钥不允许包含超出当前角色或高危管理作用域："+sc)
		}
		if !slices.Contains(dedupScopes, sc) {
			dedupScopes = append(dedupScopes, sc)
		}
	}
	if len(dedupScopes) == 0 {
		return nil, errs.New("PHG_AUTH_INVALID_INPUT", http.StatusUnprocessableEntity, "EMPTY_API_KEY_SCOPES", "API 密钥至少须包含一个合法作用域")
	}
	scopes = dedupScopes

	cleanName := strings.TrimSpace(name)
	if cleanName == "" {
		cleanName = "Tokeny MCP Key"
	}
	if utf8.RuneCountInString(cleanName) > 64 {
		return nil, errs.New("PHG_AUTH_INVALID_INPUT", http.StatusUnprocessableEntity, "INVALID_API_KEY_NAME", "API 密钥名称不能超过 64 个字符")
	}
	// Verify every explicitly whitelisted project actually belongs to (rc.TenantID, workspaceID)
	// and is accessible to the caller (prevents private project ID enumeration).
	if len(allowedProjects) > 0 {
		cleanAllowed := make([]string, 0, len(allowedProjects))
		for _, pid := range allowedProjects {
			pid = strings.TrimSpace(pid)
			if pid == "" {
				continue
			}
			wsID, _, err := s.AuthorizeProjectAccess(ctx, rc, pid, "project:read")
			if err != nil || wsID != workspaceID {
				return nil, errs.New("PHG_PRJ_NOT_FOUND", http.StatusNotFound, "ALLOWED_PROJECT_NOT_IN_WORKSPACE", "允许项目白名单包含不存在或不属于当前工作空间的项目")
			}
			if !slices.Contains(cleanAllowed, pid) {
				cleanAllowed = append(cleanAllowed, pid)
			}
		}
		allowedProjects = cleanAllowed
	}
	rawKey := "phg_key_" + randomBase62(32)
	keyPrefix := rawKey[:12]
	sum := sha256.Sum256([]byte(rawKey))
	secretHash := hex.EncodeToString(sum[:])

	now := s.nowMs()
	var expMs int64
	if expiresInDays > 0 {
		expMs = now + int64(expiresInDays)*86400*1000
	}
	keyID := s.idGen.MustNew(id.PrefixAPIKey)
	scBytes, _ := json.Marshal(scopes)
	apBytes, _ := json.Marshal(allowedProjects)

	err := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		if err := s.quota.CheckAllowance(txCtx, tx, ext.CheckReq{
			TenantID:        rc.TenantID,
			WorkspaceID:     workspaceID,
			Item:            ext.QuotaAPIKeysPerWS,
			Delta:           1,
			CurrentOverride: -1,
		}); err != nil {
			return err
		}
		if _, err := tx.ExecContext(txCtx, `
			INSERT INTO phg_api_keys (id, tenant_id, workspace_id, created_by, name, key_prefix, secret_hash, scopes_json, allowed_projects_json, status, expires_at_ms, created_at_ms, updated_at_ms)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 'active', ?, ?, ?)`,
			keyID, rc.TenantID, workspaceID, rc.ActorID, cleanName, keyPrefix, secretHash, string(scBytes), string(apBytes), expMs, now, now); err != nil {
			return err
		}
		_, aErr := s.audit.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			Action:        "auth.apikey_create",
			RiskLevel:     "L2",
			TargetType:    "api_key",
			TargetID:      keyID,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
			Payload:       map[string]any{"keyPrefix": keyPrefix, "scopes": scopes, "allowedProjects": allowedProjects},
		})
		return aErr
	})
	if err != nil {
		return nil, err
	}

	snippet := map[string]any{
		"mcpServers": map[string]any{
			"phasegrid": map[string]any{
				"type": "streamable-http",
				"url":  s.publicBaseURL + "/mcp",
				"headers": map[string]string{
					"Authorization": "Bearer " + rawKey,
				},
			},
		},
	}
	return &APIKeyDTO{
		ID:               keyID,
		WorkspaceID:      workspaceID,
		Name:             cleanName,
		KeyPrefix:        keyPrefix,
		RawKey:           rawKey,
		Scopes:           scopes,
		AllowedProjects:  allowedProjects,
		Status:           "active",
		ExpiresAtMs:      expMs,
		CreatedAtMs:      now,
		MCPConfigSnippet: snippet,
	}, nil
}

func (s *Service) MintProjectMCPQuickKey(ctx context.Context, rc reqctx.RequestContext, projectID string, expiresInDays int) (*APIKeyDTO, error) {
	wsID, _, err := s.AuthorizeProjectAccess(ctx, rc, projectID, "project:read")
	if err != nil {
		return nil, err
	}
	if expiresInDays <= 0 {
		expiresInDays = 90
	}
	shortID := projectID
	if len(shortID) > 12 {
		shortID = shortID[:12]
	}
	return s.CreateAPIKey(ctx, rc, wsID, "Tokeny MCP ("+shortID+")",
		[]string{"mcp:invoke", "project:read", "task:read", "task:write", "ai:invoke"},
		[]string{projectID}, expiresInDays)
}

func (s *Service) ListAPIKeys(ctx context.Context, rc reqctx.RequestContext, workspaceID string) ([]APIKeyDTO, error) {
	if workspaceID == "" {
		workspaceID = rc.BoundWorkspace
	}
	if rc.IsKeyOrAgent() && rc.BoundWorkspace != "" && rc.BoundWorkspace != workspaceID {
		return nil, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "API_KEY_WORKSPACE_MISMATCH", "API 密钥不允许跨工作空间查询")
	}
	var role string
	if err := s.db.QueryRowContext(ctx, `SELECT role FROM phg_workspace_members WHERE tenant_id = ? AND workspace_id = ? AND user_id = ?`,
		rc.TenantID, workspaceID, rc.ActorID).Scan(&role); err != nil || role == "viewer" {
		return nil, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "WORKSPACE_MEMBER_REQUIRED", "无权查看该工作空间的 API 密钥")
	}
	query := `
		SELECT id, workspace_id, name, key_prefix, scopes_json, allowed_projects_json, status, expires_at_ms, created_at_ms
		FROM phg_api_keys WHERE tenant_id = ? AND workspace_id = ?`
	qArgs := []any{rc.TenantID, workspaceID}
	if role == "member" {
		query += ` AND created_by = ?`
		qArgs = append(qArgs, rc.ActorID)
	}
	query += ` ORDER BY created_at_ms DESC`
	rows, err := s.db.QueryContext(ctx, query, qArgs...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]APIKeyDTO, 0)
	for rows.Next() {
		var k APIKeyDTO
		var sc, ap string
		if err := rows.Scan(&k.ID, &k.WorkspaceID, &k.Name, &k.KeyPrefix, &sc, &ap, &k.Status, &k.ExpiresAtMs, &k.CreatedAtMs); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(sc), &k.Scopes)
		_ = json.Unmarshal([]byte(ap), &k.AllowedProjects)
		out = append(out, k)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Service) RevokeAPIKey(ctx context.Context, rc reqctx.RequestContext, keyID string) error {
	if rc.PrincipalType != reqctx.PrincipalUserJWT {
		return errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "HUMAN_JWT_REQUIRED", "仅允许人类登录会话吊销 API 密钥")
	}
	now := s.nowMs()
	err := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		var keyWsID, keyCreator string
		if err := tx.QueryRowContext(txCtx, `
			SELECT workspace_id, created_by FROM phg_api_keys
			WHERE tenant_id = ? AND id = ? AND status = 'active'`,
			rc.TenantID, keyID).Scan(&keyWsID, &keyCreator); err != nil {
			return errs.New("PHG_AUTH_NOT_FOUND", http.StatusNotFound, "API_KEY_NOT_FOUND", "未找到有效的 API 密钥")
		}
		var callerRole string
		if err := tx.QueryRowContext(txCtx, `
			SELECT role FROM phg_workspace_members
			WHERE tenant_id = ? AND workspace_id = ? AND user_id = ?`,
			rc.TenantID, keyWsID, rc.ActorID).Scan(&callerRole); err != nil || callerRole == "viewer" {
			return errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "INSUFFICIENT_WORKSPACE_ROLE", "无权吊销该工作空间的 API 密钥")
		}
		if callerRole != "owner" && callerRole != "admin" && keyCreator != rc.ActorID {
			return errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "NOT_KEY_OWNER", "仅密钥创建者或空间管理员可吊销此密钥")
		}
		res, err := tx.ExecContext(txCtx, `
			UPDATE phg_api_keys SET status = 'revoked', revoked_at_ms = ?, updated_at_ms = ?
			WHERE tenant_id = ? AND id = ? AND status = 'active'`,
			now, now, rc.TenantID, keyID)
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		if n == 0 {
			return errs.New("PHG_AUTH_NOT_FOUND", http.StatusNotFound, "API_KEY_NOT_FOUND", "未找到有效的 API 密钥")
		}
		_, aErr := s.audit.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			Action:        "auth.apikey_revoke",
			RiskLevel:     "L2",
			TargetType:    "api_key",
			TargetID:      keyID,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
		})
		return aErr
	})
	if err != nil {
		return err
	}
	// 0ms immediate WS teardown (D01 §6.5 & D04 §5.6)
	_ = s.revoker.RevokeAPIKey(ctx, rc.TenantID, keyID)
	return nil
}

func (s *Service) UpdateWorkspaceMemberRole(ctx context.Context, rc reqctx.RequestContext, workspaceID, targetUserID, newRole string) error {
	if rc.PrincipalType != reqctx.PrincipalUserJWT {
		return errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "HUMAN_JWT_REQUIRED", "仅允许人类登录会话调整成员权限")
	}
	if newRole != "removed" && !slices.Contains([]string{"owner", "admin", "member", "viewer"}, newRole) {
		return errs.New("PHG_AUTH_INVALID_INPUT", http.StatusUnprocessableEntity, "INVALID_ROLE", "非法的成员角色")
	}
	now := s.nowMs()
	var targetRole string
	err := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		isPersonal, pErr := s.checkWorkspacePersonal(txCtx, tx, rc.TenantID, workspaceID)
		if pErr != nil {
			return pErr
		}
		if isPersonal {
			return errPersonalWorkspacePrivate()
		}
		var callerRole string
		if err := tx.QueryRowContext(txCtx, `SELECT role FROM phg_workspace_members WHERE tenant_id = ? AND workspace_id = ? AND user_id = ?`,
			rc.TenantID, workspaceID, rc.ActorID).Scan(&callerRole); err != nil || (callerRole != "owner" && callerRole != "admin") {
			return errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "WORKSPACE_ADMIN_REQUIRED", "需要空间管理员权限")
		}
		if err := tx.QueryRowContext(txCtx, `SELECT role FROM phg_workspace_members WHERE tenant_id = ? AND workspace_id = ? AND user_id = ?`,
			rc.TenantID, workspaceID, targetUserID).Scan(&targetRole); err != nil {
			return errs.New("PHG_AUTH_NOT_FOUND", http.StatusNotFound, "MEMBER_NOT_FOUND", "目标工作空间成员不存在")
		}
		// Prevent vertical privilege escalation: admin cannot grant owner or modify/remove an owner
		if callerRole != "owner" && (newRole == "owner" || targetRole == "owner") {
			return errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "OWNER_ROLE_REQUIRED", "仅工作空间所有者可授予或变更所有者角色")
		}
		// Prevent removing or demoting the last active owner of the workspace
		if targetRole == "owner" && newRole != "owner" {
			var ownerCnt int
			_ = tx.QueryRowContext(txCtx, `
				SELECT COUNT(1)
				FROM phg_workspace_members wm
				JOIN phg_users u ON u.id = wm.user_id AND u.tenant_id = wm.tenant_id
				WHERE wm.tenant_id = ? AND wm.workspace_id = ? AND wm.role = 'owner' AND u.status = 'active'`,
				rc.TenantID, workspaceID).Scan(&ownerCnt)
			if ownerCnt <= 1 {
				return errs.New("PHG_AUTH_CONFLICT", http.StatusConflict, "LAST_OWNER_PROTECTED", "工作空间至少须保留一名活跃所有者")
			}
		}
		var res sql.Result
		var execErr error
		if newRole == "removed" {
			res, execErr = tx.ExecContext(txCtx, `DELETE FROM phg_workspace_members WHERE tenant_id = ? AND workspace_id = ? AND user_id = ?`,
				rc.TenantID, workspaceID, targetUserID)
		} else {
			res, execErr = tx.ExecContext(txCtx, `UPDATE phg_workspace_members SET role = ?, updated_at_ms = ? WHERE tenant_id = ? AND workspace_id = ? AND user_id = ?`,
				newRole, now, rc.TenantID, workspaceID, targetUserID)
		}
		if execErr != nil {
			return execErr
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return errs.New("PHG_AUTH_NOT_FOUND", http.StatusNotFound, "MEMBER_NOT_FOUND", "目标成员不存在")
		}
		_, aErr := s.audit.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			Action:        "workspace.member_role_update",
			RiskLevel:     "L2",
			TargetType:    "workspace_member",
			TargetID:      targetUserID,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
			Payload:       map[string]any{"workspaceId": workspaceID, "fromRole": targetRole, "toRole": newRole},
		})
		return aErr
	})
	if err != nil {
		return err
	}
	if newRole == "removed" {
		_ = s.revoker.RevokeActor(ctx, rc.TenantID, workspaceID, targetUserID, "MEMBER_REMOVED")
	} else if newRole != targetRole {
		_ = s.applyLiveWorkspaceRole(ctx, rc.TenantID, workspaceID, targetUserID, newRole)
	}
	return nil
}

// InviteWorkspaceMember creates/invites a new member into workspace while enforcing QuotaMembersPerWS (402).
// Performs RBAC & input validation strictly BEFORE Argon2id password hashing and returns a one-time temporaryPassword for new users.
func (s *Service) InviteWorkspaceMember(ctx context.Context, rc reqctx.RequestContext, workspaceID, email, displayName, role string) (map[string]any, error) {
	if rc.PrincipalType != reqctx.PrincipalUserJWT {
		return nil, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "HUMAN_JWT_REQUIRED", "仅人类管理员可邀请成员")
	}
	cleanEmail := strings.ToLower(strings.TrimSpace(email))
	if len(cleanEmail) > 254 || !emailRegex.MatchString(cleanEmail) {
		return nil, errs.New("PHG_AUTH_INVALID_INPUT", http.StatusUnprocessableEntity, "INVALID_EMAIL", "邮箱格式不合法或超出长度限制")
	}
	if role == "" {
		role = "member"
	}
	if !slices.Contains([]string{"admin", "member", "viewer"}, role) {
		return nil, errs.New("PHG_AUTH_INVALID_INPUT", http.StatusUnprocessableEntity, "INVALID_ROLE", "邀请角色仅支持 admin|member|viewer")
	}
	cleanName := strings.TrimSpace(displayName)
	if cleanName == "" {
		cleanName = strings.Split(cleanEmail, "@")[0]
	}
	if utf8.RuneCountInString(cleanName) < 1 || utf8.RuneCountInString(cleanName) > 64 {
		return nil, errs.New("PHG_AUTH_INVALID_INPUT", http.StatusUnprocessableEntity, "INVALID_DISPLAY_NAME", "成员姓名长度须在 1..64 个字符之间")
	}

	// Pre-authorize caller BEFORE running Argon2id so unauthorized callers cannot burn the global 4-slot semaphore (P1-1).
	if isPersonal, pErr := s.checkWorkspacePersonal(ctx, nil, rc.TenantID, workspaceID); pErr != nil {
		return nil, pErr
	} else if isPersonal {
		return nil, errPersonalWorkspacePrivate()
	}
	var preCallerRole string
	if err := s.db.QueryRowContext(ctx, `SELECT role FROM phg_workspace_members WHERE tenant_id = ? AND workspace_id = ? AND user_id = ?`,
		rc.TenantID, workspaceID, rc.ActorID).Scan(&preCallerRole); err != nil || (preCallerRole != "owner" && preCallerRole != "admin") {
		return nil, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "WORKSPACE_ADMIN_REQUIRED", "需要空间管理员权限")
	}

	// Check if an active user with this email already exists in this tenant before hashing.
	var preExistingUID, preExistingName string
	hasExisting := s.db.QueryRowContext(ctx, `SELECT id, display_name FROM phg_users WHERE tenant_id = ? AND email = ? AND status = 'active'`,
		rc.TenantID, cleanEmail).Scan(&preExistingUID, &preExistingName) == nil && preExistingUID != ""

	var tempPassword, pwHash string
	if !hasExisting {
		tempPassword = randomBase62(12)
		var hashErr error
		pwHash, hashErr = s.hashPassword(tempPassword)
		if hashErr != nil {
			return nil, hashErr
		}
	}

	now := s.nowMs()
	var memberID string
	finalName := cleanName
	isNewUser := false
	err := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		isPersonal, pErr := s.checkWorkspacePersonal(txCtx, tx, rc.TenantID, workspaceID)
		if pErr != nil {
			return pErr
		}
		if isPersonal {
			return errPersonalWorkspacePrivate()
		}
		var callerRole string
		if err := tx.QueryRowContext(txCtx, `SELECT role FROM phg_workspace_members WHERE tenant_id = ? AND workspace_id = ? AND user_id = ?`,
			rc.TenantID, workspaceID, rc.ActorID).Scan(&callerRole); err != nil || (callerRole != "owner" && callerRole != "admin") {
			return errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "WORKSPACE_ADMIN_REQUIRED", "需要空间管理员权限")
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
		// Reuse active existing user in same tenant or create one
		var existingUID, existingName string
		if tx.QueryRowContext(txCtx, `SELECT id, display_name FROM phg_users WHERE tenant_id = ? AND email = ? AND status = 'active'`,
			rc.TenantID, cleanEmail).Scan(&existingUID, &existingName) == nil && existingUID != "" {
			memberID = existingUID
			if existingName != "" {
				finalName = existingName
			}
			isNewUser = false
		} else {
			if pwHash == "" {
				// Extremely rare concurrent race where user vanished between pre-check and tx
				tempPassword = randomBase62(12)
				var hErr error
				pwHash, hErr = s.hashPassword(tempPassword)
				if hErr != nil {
					return hErr
				}
			}
			memberID = s.idGen.MustNew(id.PrefixUser)
			colors := []string{"#2563EB", "#7C3AED", "#059669", "#D97706", "#0891B2"}
			color := colors[int(now)%len(colors)]
			if _, err := tx.ExecContext(txCtx, `
				INSERT INTO phg_users (id, tenant_id, email, display_name, password_hash, auth_provider, avatar_color, status, session_ver, created_at_ms, updated_at_ms)
				VALUES (?, ?, ?, ?, ?, 'local', ?, 'active', 1, ?, ?)`,
				memberID, rc.TenantID, cleanEmail, cleanName, pwHash, color, now, now); err != nil {
				if db.IsUniqueConflict(err) {
					return errs.New("PHG_AUTH_EMAIL_EXISTS", http.StatusConflict, "EMAIL_ALREADY_REGISTERED", "该邮箱已被其他空间注册")
				}
				return err
			}
			isNewUser = true
		}
		if _, err := tx.ExecContext(txCtx, `
			INSERT INTO phg_workspace_members (workspace_id, user_id, tenant_id, role, invited_by, created_at_ms, updated_at_ms)
			VALUES (?, ?, ?, ?, ?, ?, ?)`,
			workspaceID, memberID, rc.TenantID, role, rc.ActorID, now, now); err != nil {
			if db.IsUniqueConflict(err) {
				return errs.New("PHG_AUTH_CONFLICT", http.StatusConflict, "ALREADY_MEMBER", "该成员已在当前工作空间中")
			}
			return err
		}
		_, aErr := s.audit.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			Action:        "workspace.member_invite",
			RiskLevel:     "L1",
			TargetType:    "workspace_member",
			TargetID:      memberID,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
			Payload:       map[string]any{"workspaceId": workspaceID, "email": cleanEmail, "role": role, "isNewUser": isNewUser},
		})
		return aErr
	})
	if err != nil {
		return nil, err
	}
	resp := map[string]any{
		"id":          memberID,
		"email":       cleanEmail,
		"displayName": finalName,
		"role":        role,
		"isNewUser":   isNewUser,
	}
	if isNewUser && tempPassword != "" {
		resp["temporaryPassword"] = tempPassword
	}
	return resp, nil
}

// BindTokenyAccount persists Tokeny OIDC / identity linkage in local demo/self-hosted mode only.
// In --mode=saas, direct client-triggered binding is strictly forbidden until verified via OIDC PKCE callback (P0-1).
func (s *Service) BindTokenyAccount(ctx context.Context, rc reqctx.RequestContext, externalSub, tokenyOrgID string) (*AuthSessionDTO, error) {
	if rc.PrincipalType != reqctx.PrincipalUserJWT {
		return nil, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "HUMAN_JWT_REQUIRED", "仅人类登录会话可绑定 Tokeny 账号")
	}
	if s.mode == "saas" {
		return nil, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "OIDC_CALLBACK_REQUIRED", "SaaS 模式必须通过 Tokeny OIDC 授权回调完成账号绑定，禁止直接自签绑定")
	}
	// In local/dev mode, still require workspace owner/admin role and never accept arbitrary untrusted externalSub/tokenyOrgId strings.
	var adminCount int
	if err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(1) FROM phg_workspace_members
		WHERE tenant_id = ? AND user_id = ? AND role IN ('owner', 'admin')`,
		rc.TenantID, rc.ActorID).Scan(&adminCount); err != nil || adminCount == 0 {
		return nil, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "WORKSPACE_ADMIN_REQUIRED", "仅空间所有者或管理员可执行本地演示 Tokeny 绑定")
	}
	sub := "tky_usr_" + randomHex(8)
	orgID := "tky_org_" + randomHex(8)
	now := s.nowMs()
	err := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		if _, err := tx.ExecContext(txCtx, `
			UPDATE phg_users
			SET external_sub = ?, auth_provider = 'hybrid', updated_at_ms = ?
			WHERE tenant_id = ? AND id = ?`,
			sub, now, rc.TenantID, rc.ActorID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(txCtx, `
			UPDATE phg_tenants
			SET tokeny_org_id = CASE WHEN tokeny_org_id = '' THEN ? ELSE tokeny_org_id END,
			    updated_at_ms = ?
			WHERE id = ?`,
			orgID, now, rc.TenantID); err != nil {
			return err
		}
		_, aErr := s.audit.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			Action:        "auth.tokeny_bind",
			RiskLevel:     "L1",
			TargetType:    "user",
			TargetID:      rc.ActorID,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
			Payload:       map[string]any{"tokenyOrgId": orgID},
		})
		return aErr
	})
	if err != nil {
		return nil, err
	}
	if s.onTenantPlanChanged != nil {
		s.onTenantPlanChanged(rc.TenantID)
	}
	return s.GetMe(ctx, rc)
}

// ============================================================================
// L2 / L3 Human Confirmation Token Minting & Atomic Nonce Consumption (D01 §6.6)
// ============================================================================

func (s *Service) MintConfirmToken(ctx context.Context, rc reqctx.RequestContext, action, targetID, paramsHash string) (string, int64, error) {
	if rc.PrincipalType != reqctx.PrincipalUserJWT {
		return "", 0, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "HUMAN_JWT_REQUIRED", "仅人类登录会话可签发高风险确认令牌")
	}
	action = strings.TrimSpace(action)
	targetID = strings.TrimSpace(targetID)
	if action == "" || targetID == "" {
		return "", 0, errs.New("PHG_AUTH_INVALID_INPUT", http.StatusUnprocessableEntity, "MISSING_CONFIRM_TARGET", "确认令牌必须绑定动作与目标 ID")
	}
	expMs := s.nowMs() + 5*60*1000
	nonce := randomBase62(16)
	sig := s.computeConfirmHMAC(rc.TenantID, rc.ActorID, action, targetID, paramsHash, expMs, nonce)
	token := fmt.Sprintf("phg_cfm_v1.%d.%s.%s", expMs, nonce, sig)
	return token, expMs, nil
}

func (s *Service) VerifyAndConsume(ctx context.Context, rc reqctx.RequestContext, in ext.ConfirmVerifyInput) error {
	if rc.PrincipalType != reqctx.PrincipalUserJWT {
		return errs.New("PHG_AUTH_CONFIRM_INVALID", http.StatusForbidden, "HUMAN_JWT_REQUIRED", "高风险操作必须由人类会话确认")
	}
	raw := strings.TrimSpace(in.RawToken)
	if raw == "" {
		return errs.NewRetryable("PHG_AUTH_CONFIRM_REQUIRED", http.StatusPreconditionRequired, "MISSING_CONFIRM_TOKEN", "缺少二次确认令牌 X-PhaseGrid-Confirm-Token")
	}
	parts := strings.Split(raw, ".")
	if len(parts) != 4 || parts[0] != "phg_cfm_v1" {
		return errs.New("PHG_AUTH_CONFIRM_INVALID", http.StatusForbidden, "MALFORMED_CONFIRM_TOKEN", "二次确认令牌格式无效")
	}
	var expMs int64
	if _, err := fmt.Sscanf(parts[1], "%d", &expMs); err != nil || s.nowMs() > expMs {
		return errs.New("PHG_AUTH_CONFIRM_INVALID", http.StatusForbidden, "CONFIRM_TOKEN_EXPIRED", "二次确认令牌已过期，请重新确认")
	}
	nonce := parts[2]
	expectedSig := s.computeConfirmHMAC(rc.TenantID, rc.ActorID, in.Action, in.TargetID, in.ParamsHash, expMs, nonce)
	// Also accept empty paramsHash fallback if frontend minted without optional hash on non-parameterized action
	expectedNoParamSig := s.computeConfirmHMAC(rc.TenantID, rc.ActorID, in.Action, in.TargetID, "", expMs, nonce)
	sigOK := hmac.Equal([]byte(parts[3]), []byte(expectedSig)) || (in.ParamsHash == "" && hmac.Equal([]byte(parts[3]), []byte(expectedNoParamSig)))
	if !sigOK {
		return errs.New("PHG_AUTH_CONFIRM_INVALID", http.StatusForbidden, "CONFIRM_SIGNATURE_MISMATCH", "确认令牌签名与目标动作不匹配")
	}

	// Atomically record nonce in phg_users.consumed_nonces_json inside active/new WritePool transaction!
	return s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		var noncesJSON string
		if err := tx.QueryRowContext(txCtx, `SELECT consumed_nonces_json FROM phg_users WHERE tenant_id = ? AND id = ?`,
			rc.TenantID, rc.ActorID).Scan(&noncesJSON); err != nil {
			return errs.New("PHG_AUTH_CONFIRM_INVALID", http.StatusForbidden, "USER_LOOKUP_FAILED", "无法核验用户确认状态")
		}
		nonces := make(map[string]int64)
		_ = json.Unmarshal([]byte(noncesJSON), &nonces)
		if _, used := nonces[nonce]; used {
			return errs.New("PHG_AUTH_CONFIRM_INVALID", http.StatusForbidden, "CONFIRM_TOKEN_REPLAYED", "确认令牌已被使用，禁止重放")
		}
		now := s.nowMs()
		for k, exp := range nonces {
			if exp < now {
				delete(nonces, k)
			}
		}
		nonces[nonce] = expMs
		updatedBytes, _ := json.Marshal(nonces)
		_, err := tx.ExecContext(txCtx, `UPDATE phg_users SET consumed_nonces_json = ?, updated_at_ms = ? WHERE tenant_id = ? AND id = ?`,
			string(updatedBytes), now, rc.TenantID, rc.ActorID)
		return err
	})
}

func (s *Service) computeConfirmHMAC(tenantID, actorID, action, targetID, paramsHash string, expMs int64, nonce string) string {
	mac := hmac.New(sha256.New, s.jwtSecret)
	fmt.Fprintf(mac, "%s|%s|%s|%s|%s|%d|%s", tenantID, actorID, action, targetID, paramsHash, expMs, nonce)
	return hex.EncodeToString(mac.Sum(nil))
}

// ============================================================================
// Password & JWT Helpers
// ============================================================================

func (s *Service) hashPassword(pw string) (string, error) {
	s.argonSem <- struct{}{}
	defer func() { <-s.argonSem }()

	var salt [16]byte
	if _, err := rand.Read(salt[:]); err != nil {
		return "", err
	}
	dk := argon2.IDKey([]byte(pw), salt[:], argonTime, argonMemory, argonThreads, argonKeyLen)
	return fmt.Sprintf("$argon2id$v=19$m=%d,t=%d,p=%d$%s$%s",
		argonMemory, argonTime, argonThreads,
		base64.RawStdEncoding.EncodeToString(salt[:]),
		base64.RawStdEncoding.EncodeToString(dk)), nil
}

func (s *Service) verifyDummyPassword(pw string) {
	s.argonSem <- struct{}{}
	defer func() { <-s.argonSem }()
	dk := argon2.IDKey([]byte(pw), s.dummySalt[:], argonTime, argonMemory, argonThreads, argonKeyLen)
	_ = subtle.ConstantTimeCompare(dk, s.dummyHash)
}

func (s *Service) verifyPassword(pw, encoded string) bool {
	s.argonSem <- struct{}{}
	defer func() { <-s.argonSem }()

	parts := strings.Split(encoded, "$")
	if len(parts) != 6 {
		return false
	}
	salt, err1 := base64.RawStdEncoding.DecodeString(parts[4])
	expected, err2 := base64.RawStdEncoding.DecodeString(parts[5])
	if err1 != nil || err2 != nil {
		return false
	}
	dk := argon2.IDKey([]byte(pw), salt, argonTime, argonMemory, argonThreads, uint32(len(expected)))
	return subtle.ConstantTimeCompare(dk, expected) == 1
}

type jwtClaims struct {
	UserID   string `json:"sub"`
	TenantID string `json:"tnt"`
	Ver      int64  `json:"ver"`
	ExpMs    int64  `json:"expMs"`
}

func (s *Service) signJWT(userID, tenantID string, ver int64, ttl time.Duration) string {
	hdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))
	payloadBytes, _ := json.Marshal(jwtClaims{
		UserID:   userID,
		TenantID: tenantID,
		Ver:      ver,
		ExpMs:    s.nowMs() + ttl.Milliseconds(),
	})
	payload := base64.RawURLEncoding.EncodeToString(payloadBytes)
	signingInput := hdr + "." + payload
	mac := hmac.New(sha256.New, s.jwtSecret)
	mac.Write([]byte(signingInput))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return signingInput + "." + sig
}

func (s *Service) parseJWT(raw string) (*jwtClaims, error) {
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		return nil, errs.New("PHG_AUTH_UNAUTHORIZED", http.StatusUnauthorized, "MALFORMED_JWT", "无效的访问令牌")
	}
	signingInput := parts[0] + "." + parts[1]
	mac := hmac.New(sha256.New, s.jwtSecret)
	mac.Write([]byte(signingInput))
	expectedSig := mac.Sum(nil)
	gotSig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || !hmac.Equal(gotSig, expectedSig) {
		return nil, errs.New("PHG_AUTH_UNAUTHORIZED", http.StatusUnauthorized, "BAD_JWT_SIGNATURE", "访问令牌签名校验失败")
	}
	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, errs.New("PHG_AUTH_UNAUTHORIZED", http.StatusUnauthorized, "MALFORMED_JWT_CLAIMS", "令牌载荷损坏")
	}
	var c jwtClaims
	if err := json.Unmarshal(payloadBytes, &c); err != nil {
		return nil, errs.New("PHG_AUTH_UNAUTHORIZED", http.StatusUnauthorized, "MALFORMED_JWT_CLAIMS", "令牌载荷解析失败")
	}
	if s.nowMs() >= c.ExpMs {
		return nil, errs.New("PHG_AUTH_TOKEN_EXPIRED", http.StatusUnauthorized, "JWT_EXPIRED", "登录会话已过期")
	}
	return &c, nil
}

func isStrictLoopbackRequest(r *http.Request) bool {
	if r.Header.Get("X-Forwarded-For") != "" || r.Header.Get("Forwarded") != "" || r.Header.Get("X-Real-IP") != "" {
		return false
	}
	ipStr := extractDirectIP(r.RemoteAddr)
	ip := net.ParseIP(ipStr)
	return ip != nil && ip.IsLoopback()
}

func extractDirectIP(remoteAddr string) string {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		return strings.TrimSpace(remoteAddr)
	}
	return host
}

func randomHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func randomBase62(length int) string {
	b := make([]byte, length)
	_, _ = rand.Read(b)
	out := make([]byte, length)
	for i := range b {
		out[i] = base62Chars[int(b[i])%len(base62Chars)]
	}
	return string(out)
}

// ListWorkspaceMembersForRC verifies workspace membership, BoundWorkspace & project-scope restriction before returning the directory.
// Raw PII email addresses are strictly limited to human owner/admin callers (P1-2).
func (s *Service) ListWorkspaceMembersForRC(ctx context.Context, rc reqctx.RequestContext, workspaceID string) ([]map[string]any, error) {
	if rc.IsKeyOrAgent() && rc.BoundWorkspace != "" && rc.BoundWorkspace != workspaceID {
		return nil, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "API_KEY_WORKSPACE_MISMATCH", "API 密钥不允许跨工作空间查询成员")
	}
	if rc.IsKeyOrAgent() && len(rc.AllowedProjects) > 0 {
		return nil, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "API_KEY_PROJECT_SCOPED_FORBIDDEN", "单项目受限密钥不允许读取全工作空间成员目录")
	}
	var role string
	if err := s.db.QueryRowContext(ctx, `SELECT role FROM phg_workspace_members WHERE tenant_id = ? AND workspace_id = ? AND user_id = ?`,
		rc.TenantID, workspaceID, rc.ActorID).Scan(&role); err != nil {
		return nil, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "WORKSPACE_MEMBER_REQUIRED", "非当前工作空间成员，无权查询")
	}
	includeEmail := rc.PrincipalType == reqctx.PrincipalUserJWT && (role == "owner" || role == "admin")
	return s.lookupWorkspaceMembers(ctx, rc.TenantID, workspaceID, includeEmail)
}

// LookupWorkspaceMembers returns lightweight member directory for a workspace (without raw PII email).
func (s *Service) LookupWorkspaceMembers(ctx context.Context, tenantID, workspaceID string) ([]map[string]any, error) {
	return s.lookupWorkspaceMembers(ctx, tenantID, workspaceID, false)
}

func (s *Service) lookupWorkspaceMembers(ctx context.Context, tenantID, workspaceID string, includeEmail bool) ([]map[string]any, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT u.id, u.email, u.display_name, u.avatar_color, wm.role, wm.created_at_ms
		FROM phg_workspace_members wm
		JOIN phg_users u ON u.id = wm.user_id AND u.tenant_id = wm.tenant_id
		WHERE wm.tenant_id = ? AND wm.workspace_id = ? AND u.status = 'active'
		ORDER BY wm.created_at_ms ASC`, tenantID, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]map[string]any, 0)
	for rows.Next() {
		var uid, email, name, color, role string
		var joinedAtMs int64
		if err := rows.Scan(&uid, &email, &name, &color, &role, &joinedAtMs); err == nil {
			rec := map[string]any{
				"id":          uid,
				"userId":      uid,
				"displayName": name,
				"avatarColor": color,
				"role":        role,
				"joinedAtMs":  joinedAtMs,
			}
			if includeEmail {
				rec["email"] = email
			}
			out = append(out, rec)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
