package governance

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/ext"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
)

// FixedHistogram implements a zero-dependency atomic Prometheus histogram (D08 §6.5).
type FixedHistogram struct {
	bounds  []int64
	buckets []atomic.Uint64
	sum     atomic.Uint64
	count   atomic.Uint64
}

func newFixedHistogram(bounds []int64) *FixedHistogram {
	return &FixedHistogram{
		bounds:  bounds,
		buckets: make([]atomic.Uint64, len(bounds)+1),
	}
}

// Observe records a sample into the histogram.
func (h *FixedHistogram) Observe(val int64) {
	if val > 0 {
		h.sum.Add(uint64(val))
	}
	h.count.Add(1)
	for i, b := range h.bounds {
		if val <= b {
			h.buckets[i].Add(1)
			return
		}
	}
	h.buckets[len(h.bounds)].Add(1)
}

func (h *FixedHistogram) writeProm(buf *bytes.Buffer, name, help string) {
	fmt.Fprintf(buf, "# HELP %s %s\n", name, help)
	fmt.Fprintf(buf, "# TYPE %s histogram\n", name)
	var cum uint64
	for i, b := range h.bounds {
		cum += h.buckets[i].Load()
		fmt.Fprintf(buf, "%s_bucket{le=\"%d\"} %d\n", name, b, cum)
	}
	cum += h.buckets[len(h.bounds)].Load()
	fmt.Fprintf(buf, "%s_bucket{le=\"+Inf\"} %d\n", name, cum)
	fmt.Fprintf(buf, "%s_sum %d\n", name, h.sum.Load())
	fmt.Fprintf(buf, "%s_count %d\n", name, h.count.Load())
}

// MetricsRegistry holds zero-dependency Prometheus metrics counters & histograms (D08 §5.2.3 & §6.5).
type MetricsRegistry struct {
	CPMDurationUs      *FixedHistogram
	PDFExportMs        *FixedHistogram
	ActiveCollabRooms  atomic.Int64
	AuditEntriesAppended atomic.Uint64
	AuditVerifyFailures  atomic.Uint64

	mu              sync.Mutex
	httpReqs        map[string]uint64
	quotaRejections map[string]uint64
	rateLimited     map[string]uint64
}

// NewMetricsRegistry creates a zero-dependency MetricsRegistry.
func NewMetricsRegistry() *MetricsRegistry {
	return &MetricsRegistry{
		CPMDurationUs:   newFixedHistogram([]int64{250, 500, 1000, 2000, 5000}),
		PDFExportMs:     newFixedHistogram([]int64{5, 20, 50, 100, 150, 300}),
		httpReqs:        make(map[string]uint64),
		quotaRejections: make(map[string]uint64),
		rateLimited:     make(map[string]uint64),
	}
}

// IncHTTPRequest increments phg_http_requests_total{group,status}.
func (m *MetricsRegistry) IncHTTPRequest(group, statusClass string) {
	key := fmt.Sprintf("group=%q,status=%q", group, statusClass)
	m.mu.Lock()
	m.httpReqs[key]++
	m.mu.Unlock()
}

// IncQuotaRejection increments phg_gov_quota_rejections_total{item,tier}.
func (m *MetricsRegistry) IncQuotaRejection(item, tier string) {
	key := fmt.Sprintf("item=%q,tier=%q", item, tier)
	m.mu.Lock()
	m.quotaRejections[key]++
	m.mu.Unlock()
}

// IncRateLimited increments phg_gov_rate_limited_total{limiter}.
func (m *MetricsRegistry) IncRateLimited(limiter string) {
	key := fmt.Sprintf("limiter=%q", limiter)
	m.mu.Lock()
	m.rateLimited[key]++
	m.mu.Unlock()
}

// RenderPrometheusText formats all metrics in Prometheus 0.0.4 text format.
func (m *MetricsRegistry) RenderPrometheusText(sqliteBusy uint64) []byte {
	var buf bytes.Buffer
	buf.Grow(4096)

	fmt.Fprintf(&buf, "# HELP phg_process_resident_memory_bytes Current OS resident set size (R1 < 25MB idle guard).\n")
	fmt.Fprintf(&buf, "# TYPE phg_process_resident_memory_bytes gauge\n")
	fmt.Fprintf(&buf, "phg_process_resident_memory_bytes %d\n", SampleProcessRSSBytes())

	fmt.Fprintf(&buf, "# HELP phg_go_goroutines Number of active goroutines.\n")
	fmt.Fprintf(&buf, "# TYPE phg_go_goroutines gauge\n")
	fmt.Fprintf(&buf, "phg_go_goroutines %d\n", runtime.NumGoroutine())

	fmt.Fprintf(&buf, "# HELP phg_sqlite_busy_errors_total Total SQLITE_BUSY errors observed (R6 target == 0).\n")
	fmt.Fprintf(&buf, "# TYPE phg_sqlite_busy_errors_total counter\n")
	fmt.Fprintf(&buf, "phg_sqlite_busy_errors_total %d\n", sqliteBusy)

	m.mu.Lock()
	writeLabeledMap(&buf, "phg_http_requests_total", "Total HTTP requests partitioned by route group and status class.", m.httpReqs)
	writeLabeledMap(&buf, "phg_gov_quota_rejections_total", "Quota rejections by item and plan tier.", m.quotaRejections)
	writeLabeledMap(&buf, "phg_gov_rate_limited_total", "Requests throttled by limiter category.", m.rateLimited)
	m.mu.Unlock()

	m.CPMDurationUs.writeProm(&buf, "phg_cpm_recalc_duration_microseconds", "Histogram of integer CPM recalculation latency (R3 P99 < 2000us).")
	m.PDFExportMs.writeProm(&buf, "phg_pdf_export_duration_milliseconds", "Histogram of zero-Chrome vector PDF export latency (R4 P99 < 150ms).")

	rooms := m.ActiveCollabRooms.Load()
	if rooms < 0 {
		rooms = 0
	}
	fmt.Fprintf(&buf, "# HELP phg_collab_active_rooms Current active ProjectRoom actors in memory.\n")
	fmt.Fprintf(&buf, "# TYPE phg_collab_active_rooms gauge\n")
	fmt.Fprintf(&buf, "phg_collab_active_rooms %d\n", rooms)

	fmt.Fprintf(&buf, "# HELP phg_gov_audit_entries_appended_total Total immutable audit log entries persisted.\n")
	fmt.Fprintf(&buf, "# TYPE phg_gov_audit_entries_appended_total counter\n")
	fmt.Fprintf(&buf, "phg_gov_audit_entries_appended_total %d\n", m.AuditEntriesAppended.Load())

	fmt.Fprintf(&buf, "# HELP phg_gov_audit_verify_failures_total Detected audit hash chain integrity failures.\n")
	fmt.Fprintf(&buf, "# TYPE phg_gov_audit_verify_failures_total counter\n")
	fmt.Fprintf(&buf, "phg_gov_audit_verify_failures_total %d\n", m.AuditVerifyFailures.Load())

	return buf.Bytes()
}

func writeLabeledMap(buf *bytes.Buffer, name, help string, mp map[string]uint64) {
	fmt.Fprintf(buf, "# HELP %s %s\n", name, help)
	fmt.Fprintf(buf, "# TYPE %s counter\n", name)
	keys := make([]string, 0, len(mp))
	for k := range mp {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		fmt.Fprintf(buf, "%s{%s} %d\n", name, k, mp[k])
	}
}

// Service bundles all D08 governance capabilities (Quota, RateLimiter, Audit, Backup, Health/Ready/Metrics).
type Service struct {
	db              *db.DBBundle
	mode            string
	version         string
	startedAt       time.Time
	shuttingDown    atomic.Bool
	confirmVerifier ext.ConfirmTokenVerifier

	Quota   *DefaultQuotaGuard
	Limiter *ShardedLimiter
	Audit   *AuditService
	Backup  *BackupManager
	Metrics *MetricsRegistry
}

// ServiceConfig configures governance.Service.
type ServiceConfig struct {
	DB                 *db.DBBundle
	Mode               string // "local" | "saas"
	Version            string // default "v1.1.0"
	BackupDir          string
	MaxRetainedBackups int
	AuditSink          ext.AuditLogSink
	NowFunc            func() int64
}

// NewService creates the unified D08 Governance Service.
func NewService(cfg ServiceConfig) *Service {
	mode := cfg.Mode
	if mode == "" {
		mode = "local"
	}
	ver := cfg.Version
	if ver == "" {
		ver = "v1.1.0"
	}
	metrics := NewMetricsRegistry()
	quota := NewQuotaGuard(cfg.DB, metrics, cfg.NowFunc)
	limiter := NewShardedLimiter(cfg.NowFunc)
	audit := NewAuditService(cfg.DB, nil, cfg.AuditSink, metrics, cfg.NowFunc)
	dbDriver := "sqlite"
	sqlPath := ""
	if cfg.DB != nil {
		dbDriver = cfg.DB.Driver()
		sqlPath = cfg.DB.FilePath()
	}
	backup := NewBackupManager(BackupConfig{
		Mode:               mode,
		DBDriver:           dbDriver,
		SQLiteFilePath:     sqlPath,
		BackupDir:          cfg.BackupDir,
		MaxRetainedBackups: cfg.MaxRetainedBackups,
	})
	return &Service{
		db:        cfg.DB,
		mode:      mode,
		version:   ver,
		startedAt: time.Now(),
		Quota:     quota,
		Limiter:   limiter,
		Audit:     audit,
		Backup:    backup,
		Metrics:   metrics,
	}
}

// SetConfirmVerifier wires D01's ConfirmTokenVerifier post-construction to avoid cyclic init.
func (s *Service) SetConfirmVerifier(v ext.ConfirmTokenVerifier) {
	s.confirmVerifier = v
}

// MarkShuttingDown flips readiness to 503 during graceful shutdown drain.
func (s *Service) MarkShuttingDown() {
	s.shuttingDown.Store(true)
}

// DBSQLiteBusyCount exposes real SQLite busy error telemetry for Prometheus /metrics.
func (s *Service) DBSQLiteBusyCount() uint64 {
	if s.db == nil {
		return 0
	}
	return s.db.SQLiteBusyCount()
}

// HealthStatus returns zero-I/O liveness metadata for GET /healthz.
func (s *Service) HealthStatus() map[string]any {
	return map[string]any{
		"status":    "alive",
		"version":   s.version,
		"mode":      s.mode,
		"uptimeSec": int64(time.Since(s.startedAt).Seconds()),
	}
}

// ReadyStatus verifies WritePool, ReadPool, schema version == db.LatestSchemaVersion(), and non-shutdown state for GET /readyz.
func (s *Service) ReadyStatus(ctx context.Context) (map[string]any, error) {
	if s.shuttingDown.Load() {
		return nil, errs.NewRetryable("PHG_GOV_NOT_READY", http.StatusServiceUnavailable, "SERVER_SHUTTING_DOWN", "服务正在优雅停机")
	}
	pingCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	if err := s.db.WritePool().PingContext(pingCtx); err != nil {
		return nil, errs.NewRetryable("PHG_GOV_NOT_READY", http.StatusServiceUnavailable, "DB_PING_FAILED", "写连接池尚未就绪").WithCause(err)
	}
	if err := s.db.ReadPool().PingContext(pingCtx); err != nil {
		return nil, errs.NewRetryable("PHG_GOV_NOT_READY", http.StatusServiceUnavailable, "DB_PING_FAILED", "读连接池尚未就绪").WithCause(err)
	}
	ver, err := s.db.CurrentSchemaVersion(pingCtx)
	if err != nil || ver < db.LatestSchemaVersion() {
		return nil, errs.NewRetryable("PHG_GOV_NOT_READY", http.StatusServiceUnavailable, "MIGRATION_PENDING", "数据库结构迁移尚未完成")
	}
	return map[string]any{
		"status":        "ready",
		"dbDriver":      s.db.Driver(),
		"schemaVersion": ver,
		"checks": map[string]string{
			"writePool":  "ok",
			"readPool":   "ok",
			"migrations": "ok",
		},
	}, nil
}

// GetQuotaSummary computes current resource usage vs quota limits for GET /api/v1/governance/quota.
func (s *Service) GetQuotaSummary(ctx context.Context, rc reqctx.RequestContext, workspaceID, projectID string) (*QuotaSnapshotDTO, error) {
	if rc.TenantID == "" || rc.ActorID == "" {
		return nil, errs.New("PHG_AUTH_UNAUTHORIZED", http.StatusUnauthorized, "MISSING_CREDENTIALS", "未认证请求")
	}
	if workspaceID == "" {
		workspaceID = rc.BoundWorkspace
	}
	if rc.IsKeyOrAgent() && rc.BoundWorkspace != "" && workspaceID != "" && rc.BoundWorkspace != workspaceID {
		return nil, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "API_KEY_WORKSPACE_MISMATCH", "API 密钥不允许跨工作空间查询配额")
	}
	if workspaceID != "" && rc.PrincipalType != reqctx.PrincipalSystem {
		var role string
		if err := s.db.QueryRowContext(ctx, `SELECT role FROM phg_workspace_members WHERE tenant_id = ? AND workspace_id = ? AND user_id = ?`,
			rc.TenantID, workspaceID, rc.ActorID).Scan(&role); err != nil {
			return nil, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "ACTOR_NOT_WORKSPACE_MEMBER", "无权查看该工作空间配额")
		}
	} else if workspaceID == "" && projectID == "" && rc.PrincipalType != reqctx.PrincipalSystem {
		var wsCnt int
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM phg_workspace_members WHERE tenant_id = ? AND user_id = ?`,
			rc.TenantID, rc.ActorID).Scan(&wsCnt); err != nil || wsCnt == 0 {
			return nil, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "ACTOR_NOT_WORKSPACE_MEMBER", "当前账号未加入任何活跃工作空间")
		}
	}

	planTier, tokenyBound, err := s.Quota.LoadTenantPlan(ctx, rc.TenantID)
	if err != nil {
		return nil, err
	}

	var activeProjs, wsMembers, wsKeys, prjTasks, prjBaselines, prjWebhooks int
	if workspaceID != "" {
		_ = s.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM phg_projects WHERE tenant_id = ? AND workspace_id = ? AND status <> 'archived'`, rc.TenantID, workspaceID).Scan(&activeProjs)
		_ = s.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM phg_workspace_members WHERE tenant_id = ? AND workspace_id = ?`, rc.TenantID, workspaceID).Scan(&wsMembers)
		_ = s.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM phg_api_keys WHERE tenant_id = ? AND workspace_id = ? AND status = 'active'`, rc.TenantID, workspaceID).Scan(&wsKeys)
	}
	if projectID != "" {
		if !rc.IsProjectAllowed(projectID) {
			return nil, errs.New("PHG_PRJ_NOT_FOUND", http.StatusNotFound, "PROJECT_OUT_OF_KEY_WHITELIST", "项目不存在或不在允许范围内")
		}
		var prjWs, settingsJSON string
		if err := s.db.QueryRowContext(ctx, `SELECT workspace_id, COALESCE(settings_json, '{}') FROM phg_projects WHERE tenant_id = ? AND id = ?`, rc.TenantID, projectID).Scan(&prjWs, &settingsJSON); err != nil || (workspaceID != "" && prjWs != workspaceID) {
			return nil, errs.New("PHG_PRJ_NOT_FOUND", http.StatusNotFound, "PROJECT_NOT_FOUND", "项目不存在或不属于当前工作空间")
		}
		if rc.PrincipalType != reqctx.PrincipalSystem {
			if rc.IsKeyOrAgent() && rc.BoundWorkspace != "" && rc.BoundWorkspace != prjWs {
				return nil, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "API_KEY_WORKSPACE_MISMATCH", "API 密钥不允许跨工作空间查询项目配额")
			}
			var prjRole string
			if err := s.db.QueryRowContext(ctx, `SELECT role FROM phg_workspace_members WHERE tenant_id = ? AND workspace_id = ? AND user_id = ?`,
				rc.TenantID, prjWs, rc.ActorID).Scan(&prjRole); err != nil {
				return nil, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "ACTOR_NOT_WORKSPACE_MEMBER", "无权查看该项目所属空间的配额")
			}
		}
		_ = s.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM phg_tasks WHERE tenant_id = ? AND project_id = ?`, rc.TenantID, projectID).Scan(&prjTasks)
		_ = s.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM phg_baselines WHERE tenant_id = ? AND project_id = ?`, rc.TenantID, projectID).Scan(&prjBaselines)
		if settingsJSON != "" && settingsJSON != "{}" {
			var st struct {
				Webhooks []any `json:"webhooks"`
			}
			if json.Unmarshal([]byte(settingsJSON), &st) == nil {
				prjWebhooks = len(st.Webhooks)
			}
		}
	}

	pdfRate, _, _ := s.Quota.ExportRatePerMin(ctx, rc.TenantID)
	lookback, _ := s.Quota.AuditLookbackDays(ctx, rc.TenantID)

	return &QuotaSnapshotDTO{
		TenantID:    rc.TenantID,
		PlanTier:    planTier,
		TokenyBound: tokenyBound,
		Items: map[string]QuotaUsageItem{
			"activeProjects":   makeUsageItem(activeProjs, ResolvePolicySpec(ext.QuotaActiveProjects, planTier, tokenyBound).Limit),
			"workspaceMembers": makeUsageItem(wsMembers, ResolvePolicySpec(ext.QuotaMembersPerWS, planTier, tokenyBound).Limit),
			"workspaceApiKeys": makeUsageItem(wsKeys, ResolvePolicySpec(ext.QuotaAPIKeysPerWS, planTier, tokenyBound).Limit),
			"projectTasks":     makeUsageItem(prjTasks, ResolvePolicySpec(ext.QuotaTasksPerProject, planTier, tokenyBound).Limit),
			"projectBaselines": makeUsageItem(prjBaselines, ResolvePolicySpec(ext.QuotaBaselinesPerProj, planTier, tokenyBound).Limit),
			"projectWebhooks":  makeUsageItem(prjWebhooks, ResolvePolicySpec(ext.QuotaWebhooksPerProj, planTier, tokenyBound).Limit),
		},
		RateLimits: map[string]int{
			"pdfExportPerMin":   pdfRate,
			"auditLookbackDays": lookback,
		},
	}, nil
}

// CreateVerifiedBackup verifies tenant owner + L3 confirmToken, executes VACUUM INTO, and appends an immutable audit record.
func (s *Service) CreateVerifiedBackup(ctx context.Context, rc reqctx.RequestContext, label, rawConfirmToken string) (*BackupMeta, error) {
	if s.mode != "local" {
		return nil, errs.New("PHG_GOV_BACKUP_FORBIDDEN_IN_SAAS", http.StatusForbidden, "HOT_BACKUP_DISABLED_IN_MULTI_TENANT_SAAS", "公有云模式下禁止执行实例热备份")
	}
	if s.db != nil && s.db.Driver() != "sqlite" {
		return nil, errs.New("PHG_GOV_BACKUP_UNSUPPORTED_DRIVER", http.StatusBadRequest, "SQLITE_DRIVER_REQUIRED", "在线 VACUUM INTO 热备份仅适用于本地 SQLite 引擎，MySQL 请使用云数据库 RDS 快照备份")
	}
	if rc.PrincipalType != reqctx.PrincipalUserJWT {
		return nil, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "HUMAN_JWT_REQUIRED", "热备份高危动作仅允许人类登录会话执行")
	}
	if err := s.requireTenantOwner(ctx, rc); err != nil {
		return nil, err
	}

	cleanLabel, paramsHash, err := NormalizeBackupLabel(label)
	if err != nil {
		return nil, err
	}
	if rawConfirmToken == "" {
		return nil, errs.NewRetryable("PHG_AUTH_CONFIRM_REQUIRED", http.StatusPreconditionRequired, "MISSING_CONFIRM_TOKEN", "执行数据库在线热备份必须携带二次确认令牌").
			WithDetail("paramsHash", paramsHash)
	}
	if s.confirmVerifier != nil {
		if err := s.confirmVerifier.VerifyAndConsume(ctx, rc, ext.ConfirmVerifyInput{
			Action:     "gov.backup_create",
			TargetID:   rc.TenantID,
			ParamsHash: paramsHash,
			RawToken:   rawConfirmToken,
		}); err != nil {
			return nil, err
		}
	}

	meta, err := s.Backup.CreateHotBackup(ctx, cleanLabel)
	if err != nil {
		return nil, err
	}

	_ = s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		_, aErr := s.Audit.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			Action:        "gov.backup_create",
			RiskLevel:     "L3",
			TargetType:    "tenant",
			TargetID:      rc.TenantID,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
			Payload: map[string]any{
				"fileName":  meta.FileName,
				"sizeBytes": meta.SizeBytes,
				"sha256":    meta.SHA256,
			},
		})
		return aErr
	})
	return meta, nil
}

// RequireTenantAdminOrOwner verifies caller holds owner or admin role in at least one workspace of rc.TenantID.
func (s *Service) RequireTenantAdminOrOwner(ctx context.Context, rc reqctx.RequestContext) error {
	if rc.PrincipalType != reqctx.PrincipalUserJWT {
		return errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "HUMAN_JWT_REQUIRED", "治理与审计接口仅限人类登录会话访问")
	}
	var cnt int
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(1) FROM phg_workspace_members WHERE tenant_id = ? AND user_id = ? AND role IN ('owner', 'admin')`,
		rc.TenantID, rc.ActorID).Scan(&cnt); err != nil || cnt == 0 {
		return errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "ROLE_PERMISSION_INSUFFICIENT", "需要空间管理员或租户所有者权限")
	}
	return nil
}

func (s *Service) requireTenantOwner(ctx context.Context, rc reqctx.RequestContext) error {
	var cnt int
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(1) FROM phg_workspace_members WHERE tenant_id = ? AND user_id = ? AND role = 'owner'`,
		rc.TenantID, rc.ActorID).Scan(&cnt); err != nil || cnt == 0 {
		return errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "TENANT_OWNER_REQUIRED", "需要租户所有者权限")
	}
	return nil
}
