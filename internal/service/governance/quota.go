package governance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/ext"
)

const SelfHostDocsURL = "https://github.com/tokeny-ai/phasegrid#quick-start"

// ItemSpec holds resolved quota limits and error metadata for a single QuotaItem.
type ItemSpec struct {
	Item             ext.QuotaItem
	Label            string
	ErrorCode        string
	Reason           string
	Limit            int // -1 means unlimited
	TokenyBonusLimit int
	TeamPlanLimit    int
}

type tenantPlanCacheEntry struct {
	planTier    string
	tokenyBound bool
	expiresAtMs int64
}

// DefaultQuotaGuard implements ext.QuotaPolicyGuard (D08 §4.2, §5.1, §6.1).
type DefaultQuotaGuard struct {
	db      *db.DBBundle
	metrics *MetricsRegistry
	nowFunc func() int64

	mu        sync.RWMutex
	planCache map[string]tenantPlanCacheEntry
}

// NewQuotaGuard creates a production QuotaPolicyGuard backed by DBBundle.
func NewQuotaGuard(bundle *db.DBBundle, metrics *MetricsRegistry, nowFunc func() int64) *DefaultQuotaGuard {
	if nowFunc == nil {
		nowFunc = func() int64 { return time.Now().UTC().UnixMilli() }
	}
	return &DefaultQuotaGuard{
		db:        bundle,
		metrics:   metrics,
		nowFunc:   nowFunc,
		planCache: make(map[string]tenantPlanCacheEntry),
	}
}

// InvalidateTenantPlan evicts cached plan/tokeny state immediately after OIDC bind or plan upgrade.
func (g *DefaultQuotaGuard) InvalidateTenantPlan(tenantID string) {
	g.mu.Lock()
	delete(g.planCache, tenantID)
	g.mu.Unlock()
}

// ResolvePolicySpec resolves the exact D08 §4.2 4-tier quota matrix including Tokeny binding bonus.
func ResolvePolicySpec(item ext.QuotaItem, planTier string, tokenyBound bool) ItemSpec {
	tier := planTier
	if tier == "" {
		tier = "free"
	}
	switch item {
	case ext.QuotaActiveProjects:
		spec := ItemSpec{
			Item:             item,
			Label:            "空间活跃项目数",
			ErrorCode:        "PHG_QUOTA_PROJECT_LIMIT_EXCEEDED",
			Reason:           "WORKSPACE_PROJECT_QUOTA_REACHED",
			TokenyBonusLimit: 30,
			TeamPlanLimit:    200,
		}
		switch tier {
		case "ce":
			spec.Limit = 500
		case "free":
			if tokenyBound {
				spec.Limit = 30
			} else {
				spec.Limit = 20
			}
		case "team":
			spec.Limit = 200
		case "enterprise":
			spec.Limit = -1
		default:
			spec.Limit = 20
		}
		return spec

	case ext.QuotaTasksPerProject:
		spec := ItemSpec{
			Item:             item,
			Label:            "单项目任务数",
			ErrorCode:        "PHG_QUOTA_TASK_LIMIT_EXCEEDED",
			Reason:           "PROJECT_TASK_QUOTA_REACHED",
			TokenyBonusLimit: 2000,
			TeamPlanLimit:    5000,
		}
		switch tier {
		case "ce":
			spec.Limit = 3000
		case "free":
			if tokenyBound {
				spec.Limit = 2000
			} else {
				spec.Limit = 1500
			}
		case "team":
			spec.Limit = 5000
		case "enterprise":
			spec.Limit = 20000
		default:
			spec.Limit = 1500
		}
		return spec

	case ext.QuotaBaselinesPerProj:
		spec := ItemSpec{
			Item:             item,
			Label:            "单项目计划基线快照数",
			ErrorCode:        "PHG_QUOTA_BASELINE_LIMIT_EXCEEDED",
			Reason:           "PROJECT_BASELINE_QUOTA_REACHED",
			TokenyBonusLimit: 10,
			TeamPlanLimit:    50,
		}
		switch tier {
		case "ce":
			spec.Limit = 20
		case "free":
			if tokenyBound {
				spec.Limit = 10
			} else {
				spec.Limit = 5
			}
		case "team":
			spec.Limit = 50
		case "enterprise":
			spec.Limit = -1
		default:
			spec.Limit = 5
		}
		return spec

	case ext.QuotaMembersPerWS:
		spec := ItemSpec{
			Item:             item,
			Label:            "工作空间协作成员数",
			ErrorCode:        "PHG_QUOTA_MEMBER_LIMIT_EXCEEDED",
			Reason:           "WORKSPACE_MEMBER_QUOTA_REACHED",
			TokenyBonusLimit: 20,
			TeamPlanLimit:    100,
		}
		switch tier {
		case "ce", "enterprise":
			spec.Limit = -1
		case "free":
			if tokenyBound {
				spec.Limit = 20
			} else {
				spec.Limit = 15
			}
		case "team":
			spec.Limit = 100
		default:
			spec.Limit = 15
		}
		return spec

	case ext.QuotaAPIKeysPerWS:
		spec := ItemSpec{
			Item:             item,
			Label:            "工作空间活跃 API 密钥数",
			ErrorCode:        "PHG_QUOTA_API_KEY_LIMIT_EXCEEDED",
			Reason:           "WORKSPACE_API_KEY_QUOTA_REACHED",
			TokenyBonusLimit: 10,
			TeamPlanLimit:    50,
		}
		switch tier {
		case "ce", "team":
			spec.Limit = 50
		case "free":
			if tokenyBound {
				spec.Limit = 10
			} else {
				spec.Limit = 5
			}
		case "enterprise":
			spec.Limit = -1
		default:
			spec.Limit = 5
		}
		return spec

	case ext.QuotaWebhooksPerProj:
		spec := ItemSpec{
			Item:             item,
			Label:            "单项目出站 Webhook 数",
			ErrorCode:        "PHG_QUOTA_WEBHOOK_LIMIT_EXCEEDED",
			Reason:           "PROJECT_WEBHOOK_QUOTA_REACHED",
			TokenyBonusLimit: 3,
			TeamPlanLimit:    10,
		}
		switch tier {
		case "ce":
			spec.Limit = 5
		case "free":
			if tokenyBound {
				spec.Limit = 3
			} else {
				spec.Limit = 2
			}
		case "team":
			spec.Limit = 10
		case "enterprise":
			spec.Limit = -1
		default:
			spec.Limit = 2
		}
		return spec

	case ext.QuotaStorageBytesPerWS:
		const giB = 1 << 30
		spec := ItemSpec{
			Item:             item,
			Label:            "工作空间附件存储容量",
			ErrorCode:        "PHG_QUOTA_STORAGE_LIMIT_EXCEEDED",
			Reason:           "WORKSPACE_STORAGE_QUOTA_REACHED",
			TokenyBonusLimit: 1 * giB,
			TeamPlanLimit:    20 * giB,
		}
		switch tier {
		case "ce":
			spec.Limit = -1
		case "free":
			spec.Limit = 1 * giB
		case "team":
			spec.Limit = 20 * giB
		case "enterprise":
			spec.Limit = 200 * giB
		default:
			spec.Limit = 1 * giB
		}
		return spec
	}
	return ItemSpec{Item: item, Limit: -1}
}

// CheckAllowance atomically verifies resource quota inside the active write transaction tx.
func (g *DefaultQuotaGuard) CheckAllowance(ctx context.Context, tx db.Tx, req ext.CheckReq) error {
	if req.Delta <= 0 {
		return nil
	}
	if tx == nil {
		if ctxTx, ok := db.TxFromContext(ctx); ok {
			tx = ctxTx
		} else {
			return fmt.Errorf("governance: CheckAllowance requires active db.Tx")
		}
	}

	planTier, tokenyBound, err := g.loadTenantPlanInTx(ctx, tx, req.TenantID)
	if err != nil {
		return err
	}
	spec := ResolvePolicySpec(req.Item, planTier, tokenyBound)
	if spec.Limit < 0 {
		maxSingleDelta := 50000
		if req.Item == ext.QuotaStorageBytesPerWS {
			maxSingleDelta = 50 << 20 // 50 MiB max single attachment (D09 §4.2)
		}
		if req.Delta > maxSingleDelta {
			return BuildSmartQuota402Error(spec, planTier, tokenyBound, 0, req.Delta)
		}
		return nil
	}

	if g.db != nil {
		switch g.db.Driver() {
		case "postgres":
			if err := g.lockScopeContainerPG(ctx, tx, req); err != nil {
				return err
			}
		case "mysql":
			// Concurrent uploads would otherwise all read the same SUM under REPEATABLE READ and each pass.
			// The workspace row lock serializes storage checks per workspace until commit.
			if req.Item == ext.QuotaStorageBytesPerWS && req.WorkspaceID != "" {
				var locked string
				if err := tx.QueryRowContext(ctx, `SELECT id FROM phg_workspaces WHERE tenant_id = ? AND id = ? FOR UPDATE`,
					req.TenantID, req.WorkspaceID).Scan(&locked); err != nil && !errors.Is(err, db.ErrNoRows) {
					return err
				}
			}
		}
	}

	currentCount := req.CurrentOverride
	if currentCount < 0 {
		currentCount, err = g.countCurrentUsageInTx(ctx, tx, req)
		if err != nil {
			return err
		}
	}

	if currentCount+req.Delta > spec.Limit {
		if g.metrics != nil {
			g.metrics.IncQuotaRejection(string(req.Item), planTier)
		}
		return BuildSmartQuota402Error(spec, planTier, tokenyBound, currentCount, req.Delta)
	}
	return nil
}

// ExportRatePerMin returns (ratePerMin, burst, err) for vector PDF exports per D08 §4.2.
func (g *DefaultQuotaGuard) ExportRatePerMin(ctx context.Context, tenantID string) (int, int, error) {
	planTier, tokenyBound, err := g.LoadTenantPlan(ctx, tenantID)
	if err != nil {
		return 6, 2, err
	}
	switch planTier {
	case "ce":
		return 20, 5, nil
	case "free":
		if tokenyBound {
			return 10, 3, nil
		}
		return 6, 2, nil
	case "team":
		return 30, 8, nil
	case "enterprise":
		return 120, 20, nil
	default:
		return 6, 2, nil
	}
}

// AuditLookbackDays returns audit online query window days (-1 means unlimited) per D08 §4.2.
func (g *DefaultQuotaGuard) AuditLookbackDays(ctx context.Context, tenantID string) (int, error) {
	planTier, _, err := g.LoadTenantPlan(ctx, tenantID)
	if err != nil {
		return 30, err
	}
	switch planTier {
	case "ce", "enterprise":
		return -1, nil
	case "team":
		return 180, nil
	default:
		return 30, nil
	}
}

// ResolvePortalBrandingMode returns the portal branding mode per D08 §4.2 & D05 §6.3.
func (g *DefaultQuotaGuard) ResolvePortalBrandingMode(ctx context.Context, tenantID string) (string, error) {
	planTier, _, err := g.LoadTenantPlan(ctx, tenantID)
	if err != nil {
		return "tokeny_plg", err
	}
	switch planTier {
	case "ce":
		return "ce_oss", nil
	case "team":
		return "team", nil
	case "enterprise":
		return "ee_whitelabel", nil
	default:
		return "tokeny_plg", nil
	}
}

// LoadTenantPlan returns (planTier, tokenyBound, err) using a short-lived cache or ReadPool.
func (g *DefaultQuotaGuard) LoadTenantPlan(ctx context.Context, tenantID string) (string, bool, error) {
	if tx, ok := db.TxFromContext(ctx); ok {
		return g.loadTenantPlanInTx(ctx, tx, tenantID)
	}
	now := g.nowFunc()
	g.mu.RLock()
	if ent, ok := g.planCache[tenantID]; ok && ent.expiresAtMs > now {
		g.mu.RUnlock()
		return ent.planTier, ent.tokenyBound, nil
	}
	g.mu.RUnlock()

	var tier, orgID string
	var hasBoundUser int
	err := g.db.QueryRowContext(ctx, `
		SELECT t.plan_tier, t.tokeny_org_id,
		       CASE WHEN EXISTS (SELECT 1 FROM phg_users u WHERE u.tenant_id = t.id AND u.external_sub <> '') THEN 1 ELSE 0 END
		FROM phg_tenants t WHERE t.id = ?`, tenantID).Scan(&tier, &orgID, &hasBoundUser)
	if errors.Is(err, db.ErrNoRows) {
		return "free", false, errs.New("PHG_AUTH_UNAUTHORIZED", http.StatusUnauthorized, "TENANT_NOT_FOUND", "租户不存在")
	}
	if err != nil {
		return "free", false, err
	}
	bound := orgID != "" || hasBoundUser == 1

	g.mu.Lock()
	if len(g.planCache) >= 4096 {
		clear(g.planCache)
	}
	g.planCache[tenantID] = tenantPlanCacheEntry{
		planTier:    tier,
		tokenyBound: bound,
		expiresAtMs: now + 15_000,
	}
	g.mu.Unlock()
	return tier, bound, nil
}

func (g *DefaultQuotaGuard) loadTenantPlanInTx(ctx context.Context, tx db.Tx, tenantID string) (string, bool, error) {
	var tier, orgID string
	var hasBoundUser int
	err := tx.QueryRowContext(ctx, `
		SELECT t.plan_tier, t.tokeny_org_id,
		       CASE WHEN EXISTS (SELECT 1 FROM phg_users u WHERE u.tenant_id = t.id AND u.external_sub <> '') THEN 1 ELSE 0 END
		FROM phg_tenants t WHERE t.id = ?`, tenantID).Scan(&tier, &orgID, &hasBoundUser)
	if errors.Is(err, db.ErrNoRows) {
		return "free", false, errs.New("PHG_AUTH_UNAUTHORIZED", http.StatusUnauthorized, "TENANT_NOT_FOUND", "租户不存在")
	}
	if err != nil {
		return "free", false, err
	}
	return tier, orgID != "" || hasBoundUser == 1, nil
}

func (g *DefaultQuotaGuard) lockScopeContainerPG(ctx context.Context, tx db.Tx, req ext.CheckReq) error {
	var dummy string
	switch req.Item {
	case ext.QuotaActiveProjects, ext.QuotaMembersPerWS, ext.QuotaAPIKeysPerWS, ext.QuotaStorageBytesPerWS:
		if req.WorkspaceID != "" {
			return tx.QueryRowContext(ctx, `SELECT id FROM phg_workspaces WHERE tenant_id = ? AND id = ? FOR NO KEY UPDATE`, req.TenantID, req.WorkspaceID).Scan(&dummy)
		}
	case ext.QuotaTasksPerProject, ext.QuotaBaselinesPerProj, ext.QuotaWebhooksPerProj:
		if req.ProjectID != "" {
			return tx.QueryRowContext(ctx, `SELECT id FROM phg_projects WHERE tenant_id = ? AND id = ? FOR NO KEY UPDATE`, req.TenantID, req.ProjectID).Scan(&dummy)
		}
	}
	return nil
}

func (g *DefaultQuotaGuard) countCurrentUsageInTx(ctx context.Context, tx db.Tx, req ext.CheckReq) (int, error) {
	var cnt int
	var err error
	switch req.Item {
	case ext.QuotaActiveProjects:
		err = tx.QueryRowContext(ctx,
			`SELECT COUNT(1) FROM phg_projects WHERE tenant_id = ? AND workspace_id = ? AND status <> 'archived'`,
			req.TenantID, req.WorkspaceID).Scan(&cnt)
	case ext.QuotaTasksPerProject:
		err = tx.QueryRowContext(ctx,
			`SELECT COUNT(1) FROM phg_tasks WHERE tenant_id = ? AND project_id = ?`,
			req.TenantID, req.ProjectID).Scan(&cnt)
	case ext.QuotaBaselinesPerProj:
		err = tx.QueryRowContext(ctx,
			`SELECT COUNT(1) FROM phg_baselines WHERE tenant_id = ? AND project_id = ?`,
			req.TenantID, req.ProjectID).Scan(&cnt)
	case ext.QuotaMembersPerWS:
		err = tx.QueryRowContext(ctx,
			`SELECT COUNT(1) FROM phg_workspace_members WHERE tenant_id = ? AND workspace_id = ?`,
			req.TenantID, req.WorkspaceID).Scan(&cnt)
	case ext.QuotaAPIKeysPerWS:
		err = tx.QueryRowContext(ctx,
			`SELECT COUNT(1) FROM phg_api_keys WHERE tenant_id = ? AND workspace_id = ? AND status = 'active'`,
			req.TenantID, req.WorkspaceID).Scan(&cnt)
	case ext.QuotaWebhooksPerProj:
		var settingsJSON string
		err = tx.QueryRowContext(ctx,
			`SELECT settings_json FROM phg_projects WHERE tenant_id = ? AND id = ?`,
			req.TenantID, req.ProjectID).Scan(&settingsJSON)
		if err == nil && settingsJSON != "" {
			var parsed struct {
				Webhooks []any `json:"webhooks"`
			}
			_ = json.Unmarshal([]byte(settingsJSON), &parsed)
			cnt = len(parsed.Webhooks)
		}
		// Include D09 phg_integrations rows if table exists.
		var integCnt int
		if iErr := tx.QueryRowContext(ctx,
			`SELECT COUNT(1) FROM phg_integrations WHERE tenant_id = ? AND project_id = ? AND enabled = 1`,
			req.TenantID, req.ProjectID).Scan(&integCnt); iErr == nil {
			cnt += integCnt
		}
	case ext.QuotaStorageBytesPerWS:
		sumSQL := `SELECT COALESCE(SUM(size_bytes), 0) FROM phg_attachments WHERE tenant_id = ? AND workspace_id = ?`
		if g.db != nil && g.db.Driver() == "mysql" {
			// A locking read sees rows committed after this transaction's snapshot was taken (the caller has
			// already read in this transaction), i.e. the uploads that held the workspace lock before us.
			sumSQL += ` FOR SHARE`
		}
		err = tx.QueryRowContext(ctx, sumSQL, req.TenantID, req.WorkspaceID).Scan(&cnt)
	default:
		return 0, fmt.Errorf("governance: unsupported QuotaItem %q", req.Item)
	}
	return cnt, err
}

// BuildSmartQuota402Error builds the HTTP 402 Payment Required structured error per D08 §5.1 & §6.1.
func BuildSmartQuota402Error(spec ItemSpec, planTier string, tokenyBound bool, used, delta int) *errs.AppError {
	primaryAction := "upgrade_team_or_self_host"
	actionURL := "https://tokeny-ai.com/membership"
	bindURL := ""
	msg := fmt.Sprintf("当前%s已达套餐上限（%d），请升级团队套餐以解锁更高额度", spec.Label, spec.Limit)

	if planTier == "free" && !tokenyBound && spec.TokenyBonusLimit > spec.Limit {
		primaryAction = "bind_tokeny"
		bindURL = "/api/v1/auth/oidc/tokeny/start?intent=bind"
		actionURL = bindURL
		msg = fmt.Sprintf("当前%s已达免费公共云初始上限（%d），绑定 Tokeny 账号可立即免费扩容至 %d", spec.Label, spec.Limit, spec.TokenyBonusLimit)
	}

	return errs.New(spec.ErrorCode, http.StatusPaymentRequired, spec.Reason, msg).WithDetails(map[string]any{
		"quotaItem":      string(spec.Item),
		"planTier":       planTier,
		"tokenyBound":    tokenyBound,
		"currentUsage":   used,
		"requestedDelta": delta,
		"limit":          spec.Limit,
		"preserveDraft":  true,
		"primaryAction":  primaryAction,
		"actionUrl":      actionURL,
		"rechargeUrl":    "https://tokeny-ai.com/membership",
		"upgradeOptions": map[string]any{
			"bindTokenyBonusLimit": spec.TokenyBonusLimit,
			"bindTokenyUrl":        bindURL,
			"teamPlanLimit":        spec.TeamPlanLimit,
			"tokenyUpgradeUrl":     "https://tokeny-ai.com/membership",
			"selfHostDocsUrl":      SelfHostDocsURL,
		},
	})
}

// QuotaUsageItem describes usage vs limit for GET /api/v1/governance/quota.
type QuotaUsageItem struct {
	Used     int     `json:"used"`
	Limit    int     `json:"limit"`
	UsagePct float64 `json:"usagePct"`
}

// QuotaSnapshotDTO is the response payload for GET /api/v1/governance/quota (D08 §5.3.1).
type QuotaSnapshotDTO struct {
	TenantID    string                    `json:"tenantId"`
	PlanTier    string                    `json:"planTier"`
	TokenyBound bool                      `json:"tokenyBound"`
	Items       map[string]QuotaUsageItem `json:"items"`
	RateLimits  map[string]int            `json:"rateLimits"`
}

func makeUsageItem(used, limit int) QuotaUsageItem {
	pct := 0.0
	if limit > 0 {
		pct = float64(used*1000/limit) / 10.0
	}
	return QuotaUsageItem{Used: used, Limit: limit, UsagePct: pct}
}
