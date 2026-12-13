package ext

import (
	"context"

	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
)

// ============================================================================
// 1. AuthIdentityProvider & CollabSessionRevoker & ConfirmTokenVerifier (D01 / D04)
// ============================================================================

// ExternalIdentity represents an authenticated external OIDC/SAML principal.
type ExternalIdentity struct {
	Provider      string // e.g. "tokeny_oidc"
	ExternalSub   string // "<issuer>|<sub>"
	Email         string
	EmailVerified bool
	DisplayName   string
	TokenyOrgID   string
}

// OIDCAuthStartResult holds OIDC initiation metadata.
type OIDCAuthStartResult struct {
	AuthorizeURL string
	State        string
	ExpiresAtMs  int64
}

// AuthIdentityProvider is Seam #1 (PHG-DOC-02 §5.2 & D01 §5.3.1).
type AuthIdentityProvider interface {
	Name() string
	Enabled() bool
	BuildAuthURL(ctx context.Context, redirectURI string, codeChallenge string, state string, nonce string) (string, error)
	ExchangeAndVerify(ctx context.Context, code string, codeVerifier string, expectedNonce string) (*ExternalIdentity, error)
}

// CollabSessionRevoker propagates RBAC demotions, removals, account disables, and API key revocations
// to active in-memory WebSocket sessions in 0ms (D01 §5.3.1 & D04 §5.6.2).
// Workspace-wide RevokeActor is reserved for losing the workspace itself; project-level permission
// changes must use the project-scoped calls so other projects' sessions stay untouched.
type CollabSessionRevoker interface {
	RevokeActor(ctx context.Context, tenantID, workspaceID, actorID, reason string) error
	RevokeActorInProject(ctx context.Context, tenantID, projectID, actorID, reason string) error
	UpdateUserProjectPermission(ctx context.Context, tenantID, projectID, actorID, role string) error
	RevokeAPIKey(ctx context.Context, tenantID, keyID string) error
}

// ConfirmVerifyInput carries parameters for L2/L3 human confirmation token verification (D01 §6.6).
type ConfirmVerifyInput struct {
	Action     string
	TargetID   string
	ParamsHash string
	RawToken   string
}

// ConfirmTokenVerifier allows domain/service packages to verify and atomically consume L2/L3 confirm tokens
// inside the active write transaction without cyclic package dependencies.
type ConfirmTokenVerifier interface {
	VerifyAndConsume(ctx context.Context, rc reqctx.RequestContext, in ConfirmVerifyInput) error
}

// ============================================================================
// 2. QuotaPolicyGuard (D08 §5.4 — Seam #2)
// ============================================================================

// QuotaItem enumerates the 6 metered resource quota dimensions.
type QuotaItem string

const (
	QuotaActiveProjects   QuotaItem = "max_active_projects"
	QuotaTasksPerProject  QuotaItem = "max_tasks_per_project"
	QuotaBaselinesPerProj QuotaItem = "max_baselines_per_project"
	QuotaMembersPerWS     QuotaItem = "max_members_per_workspace"
	QuotaAPIKeysPerWS      QuotaItem = "max_api_keys_per_workspace"
	QuotaWebhooksPerProj   QuotaItem = "max_webhooks_per_project"
	QuotaStorageBytesPerWS QuotaItem = "max_storage_bytes_per_workspace"
)

// CheckReq describes an atomic in-transaction quota precheck request.
type CheckReq struct {
	TenantID        string
	WorkspaceID     string
	ProjectID       string
	Item            QuotaItem
	Delta           int // Number of net-new entities requested (>= 1)
	CurrentOverride int // Pass -1 to let Guard execute exact SQL COUNT inside tx
}

// QuotaPolicyGuard is Seam #2 (PHG-DOC-02 §5.2 & D08 §5.4).
type QuotaPolicyGuard interface {
	CheckAllowance(ctx context.Context, tx db.Tx, req CheckReq) error
	ExportRatePerMin(ctx context.Context, tenantID string) (ratePerMin int, burst int, err error)
	AuditLookbackDays(ctx context.Context, tenantID string) (int, error)
}

// ============================================================================
// 3. ModelCompletionGateway (D06 §5.1 — Seam #3)
// ============================================================================

// EnginePreference controls AI planner routing.
type EnginePreference string

const (
	EngineAuto          EnginePreference = "auto"
	EngineDeterministic EnginePreference = "deterministic"
	EngineTokenyGateway EnginePreference = "tokeny"
	EngineBYOK          EnginePreference = "byok"
)

// PLGConnectHint carries optional Tokeny account-linking PLG prompt metadata.
type PLGConnectHint struct {
	ShowTokenyBanner bool   `json:"showTokenyBanner"`
	ConnectURL       string `json:"connectUrl"`
	FreeTrialCredits int    `json:"freeTrialCredits"`
	ReasonCode       string `json:"reasonCode"`
}

// PlanGenerationRequest is the input for WBS decomposition generation.
type PlanGenerationRequest struct {
	TenantID            string
	WorkspaceID         string
	ProjectID           string
	ActorID             string
	EnginePref          EnginePreference
	AllowFallback       bool
	UserGoalPrompt      string
	UntrustedCtxXML     string
	CalendarSummaryText string
	MaxTasksLimit       int
}

// PlanGenerationResult is the raw output from ModelCompletionGateway.
type PlanGenerationResult struct {
	ActualEngineMode string // "deterministic" | "tokeny_gateway" | "byok"
	DegradedFallback bool
	RawPlanJSON      []byte
	TokenUsage       struct {
		PromptTokens     int
		CompletionTokens int
	}
	PLGUpgradeHint *PLGConnectHint
}

// WeeklyReportPolishRequest is the input for executive summary polishing.
type WeeklyReportPolishRequest struct {
	TenantID        string
	WorkspaceID     string
	ActorID         string
	Audience        string // "internal" | "client_sanitized"
	EnginePref      EnginePreference
	DeterministicMD string
	LockedFacts     map[string]string
}

// ModelCompletionGateway is Seam #3 (PHG-DOC-02 §5.2 & D06 §5.1).
type ModelCompletionGateway interface {
	GenerateWBSPlan(ctx context.Context, req PlanGenerationRequest) (*PlanGenerationResult, error)
	PolishExecutiveSummary(ctx context.Context, req WeeklyReportPolishRequest) (summary string, mode string, hint *PLGConnectHint, err error)
	ProbeEndpoint(ctx context.Context, tenantID, workspaceID string) error
}

// ============================================================================
// 4. CollabBroadcastBus (D04 §5.6.2 — Seam #4)
// ============================================================================

// CollabBroadcastBus is Seam #4 (PHG-DOC-02 §5.2 & D04 §5.6.2).
type CollabBroadcastBus interface {
	PublishRoomFrame(ctx context.Context, tenantID, projectID string, rawFrame []byte, isTransient bool) error
	SubscribeRoom(ctx context.Context, tenantID, projectID string, handler func(rawFrame []byte, isTransient bool)) (unsubscribe func(), err error)
}

// ============================================================================
// 5. PortalBrandingProvider (D05 §5.6 — Seam #5)
// ============================================================================

// PortalBrandingSpec defines public portal footer/whitelabel branding rules.
type PortalBrandingSpec struct {
	Mode                  string   `json:"mode"`             // "ce_oss" | "tokeny_plg" | "team" | "ee_whitelabel"
	BadgeText             string   `json:"badgeText"`        // Default: "Powered by Tokeny · 序格 PhaseGrid"
	Tagline               string   `json:"tagline"`
	CTAURL                string   `json:"ctaUrl"`
	HideBadge             bool     `json:"hideBadge"`
	CustomBrandTitle      string   `json:"customBrandTitle"`
	AllowedFrameAncestors []string `json:"-"`
}

// PortalBrandingProvider is Seam #5 (PHG-DOC-02 §5.2 & D05 §5.6).
type PortalBrandingProvider interface {
	ResolvePortalBranding(ctx context.Context, tenantID string) (PortalBrandingSpec, error)
}

// ============================================================================
// 6. AuditLogger & AuditLogSink (D08 §5.4 — Seam #6)
// ============================================================================

// AuditEntry describes an immutable audit event to be hash-chained inside an active write transaction.
type AuditEntry struct {
	TenantID      string
	ActorID       string
	PrincipalType string // "user_jwt" | "api_key" | "mcp_agent" | "public_portal" | "system"
	KeyID         string
	Action        string
	RiskLevel     string // "L1" | "L2" | "L3"
	TargetType    string
	TargetID      string
	RequestID     string
	ClientIP      string
	Payload       any
	CreatedAtMs   int64
}

// AuditRecord represents a persisted hash-chained row in `phg_audit_logs`.
type AuditRecord struct {
	ID            string
	TenantID      string
	SeqNo         int64
	ActorID       string
	PrincipalType string
	KeyID         string
	Action        string
	RiskLevel     string
	TargetType    string
	TargetID      string
	RequestID     string
	ClientIP      string
	PayloadJSON   string
	CreatedAtMs   int64
	PrevHash      string
	EntryHash     string
}

// AuditLogger appends tamper-evident hash-chained records within the caller's active write transaction.
type AuditLogger interface {
	AppendInTx(ctx context.Context, tx db.Tx, entry AuditEntry) (*AuditRecord, error)
}

// AuditLogSink is Seam #6 (PHG-DOC-02 §5.2 & D08 §5.4) for asynchronous SIEM streaming post-commit.
type AuditLogSink interface {
	OnAuditCommitted(rec AuditRecord)
}

// ============================================================================
// Default No-Op / Permissive Adapters for Standalone Unit Testing & CE Defaults
// ============================================================================

// NoopCollabSessionRevoker is a safe default CollabSessionRevoker when no WS hub is attached.
type NoopCollabSessionRevoker struct{}

func (NoopCollabSessionRevoker) RevokeActor(context.Context, string, string, string, string) error {
	return nil
}
func (NoopCollabSessionRevoker) RevokeActorInProject(context.Context, string, string, string, string) error {
	return nil
}
func (NoopCollabSessionRevoker) UpdateUserProjectPermission(context.Context, string, string, string, string) error {
	return nil
}
func (NoopCollabSessionRevoker) RevokeAPIKey(context.Context, string, string) error {
	return nil
}

// PermissiveQuotaGuard allows all operations up to physical safety bounds (useful for unit tests).
type PermissiveQuotaGuard struct{}

func (PermissiveQuotaGuard) CheckAllowance(context.Context, db.Tx, CheckReq) error { return nil }
func (PermissiveQuotaGuard) ExportRatePerMin(context.Context, string) (int, int, error) {
	return 20, 5, nil
}
func (PermissiveQuotaGuard) AuditLookbackDays(context.Context, string) (int, error) {
	return -1, nil
}

// NoopAuditLogger is a no-op AuditLogger for isolated domain unit tests when full GOV audit is not wired.
type NoopAuditLogger struct{}

func (NoopAuditLogger) AppendInTx(context.Context, db.Tx, AuditEntry) (*AuditRecord, error) {
	return &AuditRecord{}, nil
}
