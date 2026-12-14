package ai

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/tokeny-ai/phasegrid/internal/domain/cpm"
	"github.com/tokeny-ai/phasegrid/internal/domain/project"
	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/events"
	"github.com/tokeny-ai/phasegrid/internal/platform/ext"
	"github.com/tokeny-ai/phasegrid/internal/platform/id"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
	"github.com/tokeny-ai/phasegrid/internal/platform/safenet"
)

const base62Alpha = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

var rawUserIDRegex = regexp.MustCompile(`usr_[0-9a-zA-Z]{8,32}`)

type RoomBroadcastNotifier interface {
	BroadcastExternalMutation(tenantID, projectID, causeOp string, newRev int64)
}

// UndoSubStep captures one atomic inverse operation produced while applying a confirmed AI proposal.
type UndoSubStep struct {
	Kind                 string // "task.delete" | "task.create" | "task.update" | "status" | "move" | "dep_unlink" | "dep_link" | "dep_update"
	TaskID               string
	EntityIDs            []string
	PrevStatus           string
	PrevProgress         int
	PrevBlockedReason    string
	PrevActualStart      *int
	PrevActualEnd        *int
	PrevParentID         string
	PrevAfterID          string
	PrevBeforeID         string
	DepID                string
	PredTaskID           string
	SuccTaskID           string
	DepType              cpm.DepType
	LagHalfDays          int
	PrevTitle            *string
	PrevDescription      *string
	PrevInternalNote     *string
	PrevPriority         *string
	PrevDurationHalfDays *int
	PrevAssigneeID       **string
	PrevMilestoneID      **string
	DeletedTask          *project.Task
}

// UndoRecord holds the ordered compound undo sub-steps captured by ConfirmProposal.
type UndoRecord struct {
	ProposalID   string
	AppliedAtRev int64
	EntityIDs    []string
	SubSteps     []UndoSubStep
}

// UndoRecorderFunc records a confirmed AI proposal as a single compound undo step in the collab hub.
type UndoRecorderFunc func(tenantID, projectID, actorID string, rec UndoRecord)

type Config struct {
	DB                    *db.DBBundle
	ProjectSvc            project.Service
	IDGen                 *id.Generator
	Quota                 ext.QuotaPolicyGuard
	Audit                 ext.AuditLogger
	Gateway               ext.ModelCompletionGateway
	RoomNotifier          RoomBroadcastNotifier
	Events                *events.Bus // receives ai.proposal_applied; nil disables publishing
	PublicBaseURL         string
	MasterKey             []byte
	ManagedAIOnly         bool
	DefaultManagedModel   string
	DefaultRechargeURL    string
	TokenyGatewayResolver func(ctx context.Context, tenantID, userID string) (apiKey, gatewayBaseURL, rechargeURL string, ok bool, err error)
	TokenyHTTPClient      *http.Client
	NowFunc               func() int64
}

type Service struct {
	db                    *db.DBBundle
	prjSvc                project.Service
	idGen                 *id.Generator
	quota                 ext.QuotaPolicyGuard
	audit                 ext.AuditLogger
	gateway               ext.ModelCompletionGateway
	roomNotifier          RoomBroadcastNotifier
	events                *events.Bus
	publicBaseURL         string
	encKey                [32]byte
	managedAIOnly         bool
	defaultManagedModel   string
	defaultRechargeURL    string
	tokenyGatewayResolver func(ctx context.Context, tenantID, userID string) (apiKey, gatewayBaseURL, rechargeURL string, ok bool, err error)
	nowFunc               func() int64
	httpClient            *http.Client
	tokenyHTTPClient      *http.Client
	// Agent model calls stream for minutes: no overall timeout, no redirects (the key must never
	// be replayed to another host); BYOK keeps the SSRF guard.
	agentManagedClient *http.Client
	agentBYOKClient    *http.Client
	// approvalGate holds confirmations back for an enabled plan.change policy; nil when approvals are not wired.
	approvalGate ext.ApprovalGate
	// undoRecorder records confirmed AI proposal batches onto the user's unified collab undo stack.
	undoRecorder UndoRecorderFunc
}

func NewService(cfg Config) *Service {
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
	pub := strings.TrimRight(strings.TrimSpace(cfg.PublicBaseURL), "/")
	if pub == "" {
		pub = "http://127.0.0.1:8092"
	}
	keySeed := cfg.MasterKey
	if len(keySeed) == 0 {
		keySeed = make([]byte, 32)
		_, _ = rand.Read(keySeed)
	}
	encKey := sha256.Sum256(keySeed)
	defaultModel := strings.TrimSpace(cfg.DefaultManagedModel)
	if defaultModel == "" {
		defaultModel = "deepseek-chat"
	}
	defaultRecharge := strings.TrimSpace(cfg.DefaultRechargeURL)
	if defaultRecharge == "" {
		defaultRecharge = "https://tokeny-ai.com/membership"
	}
	tClient := cfg.TokenyHTTPClient
	if tClient == nil {
		tClient = &http.Client{Timeout: 25 * time.Second, CheckRedirect: noRedirect}
	}
	byokClient := safenet.NewSafeHTTPClient(safenet.ClientOptions{Timeout: 12 * time.Second})
	byokClient.CheckRedirect = noRedirect
	return &Service{
		db:                    cfg.DB,
		prjSvc:                cfg.ProjectSvc,
		idGen:                 idg,
		quota:                 qg,
		audit:                 al,
		gateway:               cfg.Gateway,
		events:                cfg.Events,
		roomNotifier:          cfg.RoomNotifier,
		publicBaseURL:         pub,
		encKey:                encKey,
		managedAIOnly:         cfg.ManagedAIOnly,
		defaultManagedModel:   defaultModel,
		defaultRechargeURL:    defaultRecharge,
		tokenyGatewayResolver: cfg.TokenyGatewayResolver,
		nowFunc:               nf,
		httpClient:            byokClient,
		tokenyHTTPClient:      tClient,
		agentManagedClient:    newManagedStreamClient(),
		agentBYOKClient:       newBYOKStreamClient(),
	}
}

func (s *Service) nowMs() int64 { return s.nowFunc() }

// SetApprovalGate wires the approval workflow after construction (it depends on this service itself).
func (s *Service) SetApprovalGate(g ext.ApprovalGate) { s.approvalGate = g }

// SetUndoRecorder wires a hook to push confirmed AI proposal batches onto the unified undo stack.
func (s *Service) SetUndoRecorder(fn UndoRecorderFunc) { s.undoRecorder = fn }

// Strict LLM output schema (DisallowUnknownFields blocks hallucinated startDate/P0/canceled per D06 X-08!)
type strictDraftTask struct {
	TempID           string `json:"tempId"`
	ParentTempID     string `json:"parentTempId"`
	Title            string `json:"title"`
	IsSummary        bool   `json:"isSummary"`
	DurationHalfDays int    `json:"durationHalfDays"`
	Priority         string `json:"priority"`
	AssigneeHint     string `json:"assigneeHint,omitempty"`
}

type strictDraftDep struct {
	PredTempID  string `json:"predTempId"`
	SuccTempID  string `json:"succTempId"`
	DepType     string `json:"depType"`
	LagHalfDays int    `json:"lagHalfDays"`
}

type strictPlanPayload struct {
	ParentTaskID string            `json:"parentTaskId,omitempty"`
	Tasks        []strictDraftTask `json:"tasks"`
	Deps         []strictDraftDep  `json:"deps"`
}

// BYOKProviderSettingsDTO is the safe public view of workspace BYOK config (NEVER returns plaintext API key!).
type BYOKProviderSettingsDTO struct {
	Provider      string `json:"provider"`
	BaseURL       string `json:"baseUrl"`
	Model         string `json:"model"`
	Configured    bool   `json:"configured"`
	MaskedKeyHint string `json:"maskedKeyHint,omitempty"`
	UpdatedAtMs   int64  `json:"updatedAtMs,omitempty"`
}

type storedBYOKConfig struct {
	Provider      string `json:"provider"`
	BaseURL       string `json:"baseUrl"`
	Model         string `json:"model"`
	KeyCipherB64  string `json:"keyCipherB64"`
	MaskedKeyHint string `json:"maskedKeyHint"`
	UpdatedAtMs   int64  `json:"updatedAtMs"`
}

func (s *Service) encryptSecret(plaintext string) (string, error) {
	block, err := aes.NewCipher(s.encKey[:])
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	ct := gcm.Seal(nonce, nonce, []byte(plaintext), nil)
	return base64.StdEncoding.EncodeToString(ct), nil
}

func (s *Service) decryptSecret(cipherB64 string) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(cipherB64)
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(s.encKey[:])
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	ns := gcm.NonceSize()
	if len(raw) <= ns {
		return "", fmt.Errorf("ciphertext too short")
	}
	pt, err := gcm.Open(nil, raw[:ns], raw[ns:], nil)
	if err != nil {
		return "", err
	}
	return string(pt), nil
}

// GetWorkspaceBYOKSettings returns non-sensitive BYOK metadata for the workspace.
func (s *Service) GetWorkspaceBYOKSettings(ctx context.Context, rc reqctx.RequestContext, workspaceID string) (*BYOKProviderSettingsDTO, error) {
	if rc.IsKeyOrAgent() && rc.BoundWorkspace != "" && rc.BoundWorkspace != workspaceID {
		return nil, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "API_KEY_WORKSPACE_MISMATCH", "API 密钥不允许跨工作空间查询模型配置")
	}
	var role string
	if err := s.db.QueryRowContext(ctx, `SELECT role FROM phg_workspace_members WHERE tenant_id = ? AND workspace_id = ? AND user_id = ?`,
		rc.TenantID, workspaceID, rc.ActorID).Scan(&role); err != nil {
		return nil, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "WORKSPACE_MEMBER_REQUIRED", "非当前工作空间成员")
	}
	cfg := s.loadWorkspaceBYOK(ctx, rc.TenantID, workspaceID)
	if cfg == nil {
		return &BYOKProviderSettingsDTO{Provider: "openai_compatible", Configured: false}, nil
	}
	return &BYOKProviderSettingsDTO{
		Provider:      cfg.Provider,
		BaseURL:       cfg.BaseURL,
		Model:         cfg.Model,
		Configured:    cfg.KeyCipherB64 != "",
		MaskedKeyHint: cfg.MaskedKeyHint,
		UpdatedAtMs:   cfg.UpdatedAtMs,
	}, nil
}

// SaveWorkspaceBYOKSettings validates and AES-256-GCM encrypts a workspace's BYOK LLM provider key in phg_workspaces.settings_json.
func (s *Service) SaveWorkspaceBYOKSettings(ctx context.Context, rc reqctx.RequestContext, workspaceID, provider, baseURL, model, rawAPIKey string) (*BYOKProviderSettingsDTO, error) {
	if s.managedAIOnly {
		return nil, errs.New("PHG_AI_BYOK_DISABLED", http.StatusForbidden, "MANAGED_AI_ONLY", "当前 SaaS 服务使用 Tokeny 统一托管 AI 网关，无需配置自定义 BYOK 密钥")
	}
	if rc.PrincipalType != reqctx.PrincipalUserJWT {
		return nil, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "HUMAN_JWT_REQUIRED", "仅人类管理员可保存模型凭证")
	}
	var role string
	if err := s.db.QueryRowContext(ctx, `SELECT role FROM phg_workspace_members WHERE tenant_id = ? AND workspace_id = ? AND user_id = ?`,
		rc.TenantID, workspaceID, rc.ActorID).Scan(&role); err != nil || (role != "owner" && role != "admin") {
		return nil, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "WORKSPACE_ADMIN_REQUIRED", "仅空间所有者或管理员可配置 BYOK 大模型凭证")
	}
	cleanURL := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	u, err := url.Parse(cleanURL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return nil, errs.New("PHG_AI_INVALID_INPUT", http.StatusUnprocessableEntity, "INVALID_PROVIDER_URL", "模型网关 URL 格式不合法（须以 https:// 开头）")
	}
	cleanModel := strings.TrimSpace(model)
	if cleanModel == "" || len(cleanModel) > 120 {
		return nil, errs.New("PHG_AI_INVALID_INPUT", http.StatusUnprocessableEntity, "INVALID_MODEL_NAME", "模型名称不能为空且不超过 120 字符")
	}
	cleanKey := strings.TrimSpace(rawAPIKey)
	if len(cleanKey) < 6 {
		return nil, errs.New("PHG_AI_INVALID_INPUT", http.StatusUnprocessableEntity, "INVALID_API_KEY", "API Key 长度过短")
	}
	if strings.TrimSpace(provider) == "" {
		provider = "openai_compatible"
	}

	cipherB64, err := s.encryptSecret(cleanKey)
	if err != nil {
		return nil, errs.New("PHG_INTERNAL_ERROR", http.StatusInternalServerError, "BYOK_ENCRYPT_FAILED", "凭证加密失败")
	}
	suffix := cleanKey
	if len(suffix) > 4 {
		suffix = suffix[len(suffix)-4:]
	}
	masked := "sk-****" + suffix
	now := s.nowMs()

	stored := storedBYOKConfig{
		Provider:      strings.TrimSpace(provider),
		BaseURL:       cleanURL,
		Model:         cleanModel,
		KeyCipherB64:  cipherB64,
		MaskedKeyHint: masked,
		UpdatedAtMs:   now,
	}

	err = s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		var rawSettings string
		if err := tx.QueryRowContext(txCtx, `SELECT settings_json FROM phg_workspaces WHERE tenant_id = ? AND id = ?`, rc.TenantID, workspaceID).Scan(&rawSettings); err != nil {
			return errs.New("PHG_AUTH_NOT_FOUND", http.StatusNotFound, "WORKSPACE_NOT_FOUND", "工作空间不存在")
		}
		settingsMap := make(map[string]any)
		if rawSettings != "" && rawSettings != "{}" {
			_ = json.Unmarshal([]byte(rawSettings), &settingsMap)
		}
		settingsMap["aiByok"] = stored
		nextBytes, _ := json.Marshal(settingsMap)
		if _, err := tx.ExecContext(txCtx, `UPDATE phg_workspaces SET settings_json = ?, updated_at_ms = ? WHERE tenant_id = ? AND id = ?`,
			string(nextBytes), now, rc.TenantID, workspaceID); err != nil {
			return err
		}
		_, aErr := s.audit.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			Action:        "ai.byok_update",
			RiskLevel:     "L2",
			TargetType:    "workspace",
			TargetID:      workspaceID,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
			Payload:       map[string]any{"provider": stored.Provider, "baseUrl": stored.BaseURL, "model": stored.Model, "maskedKeyHint": masked},
		})
		return aErr
	})
	if err != nil {
		return nil, err
	}
	return &BYOKProviderSettingsDTO{
		Provider:      stored.Provider,
		BaseURL:       stored.BaseURL,
		Model:         stored.Model,
		Configured:    true,
		MaskedKeyHint: masked,
		UpdatedAtMs:   now,
	}, nil
}

func (s *Service) loadWorkspaceBYOK(ctx context.Context, tenantID, workspaceID string) *storedBYOKConfig {
	var rawSettings string
	if s.db.QueryRowContext(ctx, `SELECT settings_json FROM phg_workspaces WHERE tenant_id = ? AND id = ?`, tenantID, workspaceID).Scan(&rawSettings) != nil || rawSettings == "" {
		return nil
	}
	var wrapper struct {
		AIBYOK *storedBYOKConfig `json:"aiByok"`
	}
	if json.Unmarshal([]byte(rawSettings), &wrapper) != nil || wrapper.AIBYOK == nil || wrapper.AIBYOK.KeyCipherB64 == "" {
		return nil
	}
	return wrapper.AIBYOK
}

func (s *Service) isUserOrTenantTokenyBound(ctx context.Context, tenantID, userID string) bool {
	var tOrg, uSub string
	_ = s.db.QueryRowContext(ctx, `SELECT COALESCE(tokeny_org_id, '') FROM phg_tenants WHERE id = ?`, tenantID).Scan(&tOrg)
	_ = s.db.QueryRowContext(ctx, `SELECT COALESCE(external_sub, '') FROM phg_users WHERE tenant_id = ? AND id = ?`, tenantID, userID).Scan(&uSub)
	return strings.TrimSpace(tOrg) != "" || strings.TrimSpace(uSub) != ""
}

func (s *Service) callBYOKPlanCompletion(ctx context.Context, cfg *storedBYOKConfig, prompt string) (*strictPlanPayload, error) {
	apiKey, err := s.decryptSecret(cfg.KeyCipherB64)
	if err != nil {
		return nil, err
	}
	return s.callOpenAICompatiblePlan(ctx, s.httpClient, cfg.BaseURL, apiKey, cfg.Model, prompt, "")
}

func (s *Service) callOpenAICompatiblePlan(ctx context.Context, client *http.Client, baseURL, apiKey, model, prompt, rechargeURL string) (*strictPlanPayload, error) {
	if client == nil {
		client = s.httpClient
	}
	reqBody := map[string]any{
		"model": model,
		"response_format": map[string]string{
			"type": "json_object",
		},
		"messages": []map[string]string{
			{
				"role":    "system",
				"content": `You are PhaseGrid CPM WBS planner. Output strictly valid JSON matching {"tasks":[{"tempId":"tmp_1","parentTempId":"","title":"...","isSummary":false,"durationHalfDays":4,"priority":"high"}],"deps":[{"predTempId":"tmp_1","succTempId":"tmp_2","depType":"FS","lagHalfDays":0}]}. NEVER output dates; only relative durationHalfDays (>=0) and priority in low|medium|high|urgent.`,
			},
			{
				"role":    "user",
				"content": prompt,
			},
		},
		"temperature": 0.2,
	}
	bodyBytes, _ := json.Marshal(reqBody)
	endpoint := strings.TrimRight(baseURL, "/") + "/chat/completions"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	rawResp, _ := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if resp.StatusCode == http.StatusPaymentRequired {
		rURL := strings.TrimSpace(rechargeURL)
		if rURL == "" {
			rURL = s.defaultRechargeURL
		}
		return nil, errs.New("PHG_QUOTA_AI_INSUFFICIENT_POINTS", http.StatusPaymentRequired, "TOKENY_INSUFFICIENT_BALANCE", "Tokeny AI 积分不足，请先前往充值后再试").
			WithDetail("rechargeUrl", rURL)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("llm upstream status %d", resp.StatusCode)
	}
	var completion struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(rawResp, &completion); err != nil || len(completion.Choices) == 0 {
		return nil, fmt.Errorf("invalid completion payload")
	}
	content := strings.TrimSpace(completion.Choices[0].Message.Content)
	content = strings.TrimPrefix(content, "```json")
	content = strings.TrimPrefix(content, "```")
	content = strings.TrimSuffix(content, "```")
	return parseAndValidateStrictPlan([]byte(strings.TrimSpace(content)))
}

type DryRunPreviewTask struct {
	TempID             string `json:"tempId"`
	ParentTempID       string `json:"parentTempId"`
	Title              string `json:"title"`
	IsSummary          bool   `json:"isSummary"`
	ProjectedStartSlot int    `json:"projectedStartSlot"`
	ProjectedEndSlot   int    `json:"projectedEndSlot"`
	DurationHalfDays   int    `json:"durationHalfDays"`
	TotalFloatHalfDays int    `json:"totalFloatHalfDays"`
	IsCritical         bool   `json:"isCritical"`
	Priority           string `json:"priority"`
	AssigneeHint       string `json:"assigneeHint,omitempty"`
}

type DryRunPreviewDep struct {
	PredTempID  string `json:"predTempId"`
	SuccTempID  string `json:"succTempId"`
	DepType     string `json:"depType"`
	LagHalfDays int    `json:"lagHalfDays"`
}

type DryRunDiffSnapshot struct {
	BaseProjectRev             int64               `json:"baseProjectRev"`
	ImpactedTaskCount          int                 `json:"impactedTaskCount"`
	AddedTaskCount             int                 `json:"addedTaskCount"`
	UpdatedTaskCount           int                 `json:"updatedTaskCount"`
	DeletedTaskCount           int                 `json:"deletedTaskCount"`
	AddedDepCount              int                 `json:"addedDepCount"`
	CriticalPathChanged        bool                `json:"criticalPathChanged"`
	ProjectStartSlotBefore     int                 `json:"projectStartSlotBefore"`
	ProjectEndSlotBefore       int                 `json:"projectEndSlotBefore"`
	ProjectStartSlotAfter      int                 `json:"projectStartSlotAfter"`
	ProjectEndSlotAfter        int                 `json:"projectEndSlotAfter"`
	ProjectEndDeltaHalfDays    int                 `json:"projectEndDeltaHalfDays"`
	ProjectEndDeltaWorkDaysTxt string              `json:"projectEndDeltaWorkDaysText"`
	MilestoneImpacts           []map[string]any    `json:"milestoneImpacts"`
	PreviewTasks               []DryRunPreviewTask `json:"previewTasks"`
	PreviewDeps                []DryRunPreviewDep  `json:"previewDeps"`
}

type ProposalDTO struct {
	ProposalID       string             `json:"proposalId"`
	Status           string             `json:"status"`
	EngineMode       string             `json:"engineMode"`
	DegradedFallback bool               `json:"degradedFallback"`
	ConfirmToken     string             `json:"confirmToken,omitempty"`
	ConfirmURL       string             `json:"confirmUrl,omitempty"`
	PayloadHash      string             `json:"payloadHash"`
	ExpiresAtMs      int64              `json:"expiresAtMs"`
	PromptSummary    string             `json:"promptSummary"`
	DryRunDiff       DryRunDiffSnapshot `json:"dryRunDiff"`
	// Changes lists the staged operations in plain language (one line each).
	Changes []ProposalChange    `json:"changes"`
	PLGHint *ext.PLGConnectHint `json:"plgHint,omitempty"`
}

type PlanInput struct {
	ProjectID     string          `json:"-"`
	WorkspaceID   string          `json:"-"`
	Mode          string          `json:"mode"`                  // "wbs_plan_append" | "wbs_plan_replace_draft"
	Engine        string          `json:"engine"`                // "auto" | "deterministic" | "tokeny" | "byok"
	Model         string          `json:"model,omitempty"`       // Optional managed AI model override
	AllowFallback bool            `json:"allowFallback"`
	AnchorSlot    int             `json:"anchorSlot"`
	ParentTaskID  string          `json:"parentTaskId"`
	Prompt        string          `json:"prompt"`
	RawLLMJSON    json.RawMessage `json:"rawLlmJson,omitempty"` // Optional strict-schema test hook
	IsMCPChannel  bool            `json:"-"`
}

// ProposePlan runs L2 Dry-Run CPM simulation in memory, persists a pending proposal, and enforces D06 G-07
// (NEVER returns confirmToken to MCP Agents!).
func (s *Service) ProposePlan(ctx context.Context, rc reqctx.RequestContext, in PlanInput) (*ProposalDTO, error) {
	prompt := strings.TrimSpace(in.Prompt)
	if prompt == "" {
		return nil, errs.New("PHG_AI_INVALID_INPUT", http.StatusUnprocessableEntity, "EMPTY_PROMPT", "需求提示词不能为空")
	}
	proposalType := in.Mode
	if proposalType == "" {
		proposalType = "wbs_plan_append"
	}
	if proposalType != "wbs_plan_append" && proposalType != "wbs_plan_replace_draft" {
		return nil, errs.New("PHG_AI_INVALID_INPUT", http.StatusUnprocessableEntity, "INVALID_PROPOSAL_TYPE", "不支持的规划模式")
	}

	if _, err := s.prjSvc.GetProject(ctx, rc, in.ProjectID); err != nil {
		return nil, err
	}
	agg, err := s.prjSvc.LoadRoomAggregate(ctx, rc.TenantID, in.ProjectID)
	if err != nil {
		return nil, err
	}
	if agg.Project.Status == project.ProjectArchived {
		return nil, errs.New("PHG_PRJ_ARCHIVED_READONLY", http.StatusConflict, "PROJECT_IS_ARCHIVED", "归档项目不可生成新的 AI 排期提案")
	}
	if agg.Project.Status == project.ProjectCompleted {
		return nil, errs.New("PHG_PRJ_COMPLETED_READONLY", http.StatusConflict, "PROJECT_IS_COMPLETED", "已结项项目请先恢复推进后再执行 AI 排期")
	}

	var plan strictPlanPayload
	engineMode := "deterministic"
	degraded := false
	var plgHint *ext.PLGConnectHint
	tokenyBound := s.isUserOrTenantTokenyBound(ctx, rc.TenantID, rc.ActorID)

	if len(in.RawLLMJSON) > 0 {
		parsed, vErr := parseAndValidateStrictPlan(in.RawLLMJSON)
		if vErr != nil {
			return nil, vErr
		}
		plan = *parsed
		engineMode = "byok"
	} else {
		usedLLM := false
		if in.Engine != "deterministic" {
			if s.gateway != nil {
				if gwResp, gwErr := s.gateway.GenerateWBSPlan(ctx, ext.PlanGenerationRequest{
					TenantID:       rc.TenantID,
					WorkspaceID:    agg.Project.WorkspaceID,
					ProjectID:      in.ProjectID,
					ActorID:        rc.ActorID,
					EnginePref:     ext.EnginePreference(in.Engine),
					AllowFallback:  true,
					UserGoalPrompt: prompt,
					MaxTasksLimit:  50,
				}); gwErr == nil && gwResp != nil && len(gwResp.RawPlanJSON) > 0 {
					if parsed, pErr := parseAndValidateStrictPlan(gwResp.RawPlanJSON); pErr == nil {
						plan = *parsed
						engineMode = gwResp.ActualEngineMode
						if gwResp.PLGUpgradeHint != nil {
							plgHint = gwResp.PLGUpgradeHint
						}
						usedLLM = true
					}
				}
			}
			if !usedLLM && s.tokenyGatewayResolver != nil {
				if apiKey, gwBaseURL, rechargeURL, ok, rErr := s.tokenyGatewayResolver(ctx, rc.TenantID, rc.ActorID); rErr == nil && ok && apiKey != "" && gwBaseURL != "" {
					modelName := strings.TrimSpace(in.Model)
					if modelName == "" || len(modelName) > 120 {
						modelName = s.defaultManagedModel
					}
					parsed, tErr := s.callOpenAICompatiblePlan(ctx, s.tokenyHTTPClient, gwBaseURL, apiKey, modelName, prompt, rechargeURL)
					if tErr != nil && errs.IsCode(tErr, "PHG_QUOTA_AI_INSUFFICIENT_POINTS") {
						return nil, tErr
					}
					if tErr == nil && len(parsed.Tasks) > 0 {
						plan = *parsed
						engineMode = "tokeny_gateway"
						usedLLM = true
					} else {
						degraded = true
					}
				}
			}
			if !usedLLM && !s.managedAIOnly {
				if byokCfg := s.loadWorkspaceBYOK(ctx, rc.TenantID, agg.Project.WorkspaceID); byokCfg != nil {
					if parsed, bErr := s.callBYOKPlanCompletion(ctx, byokCfg, prompt); bErr == nil && len(parsed.Tasks) > 0 {
						plan = *parsed
						engineMode = "byok"
						usedLLM = true
					} else {
						degraded = true
					}
				}
			}
		}
		if !usedLLM {
			plan = synthesizeDeterministicPlan(prompt)
			if !tokenyBound {
				plgHint = &ext.PLGConnectHint{
					ShowTokenyBanner: true,
					ConnectURL:       "/api/v1/auth/oidc/tokeny/start?intent=bind&redirect_uri=/",
					FreeTrialCredits: 50,
					ReasonCode:       "TOKENY_NOT_LINKED",
				}
			}
		}
	}
	if strings.TrimSpace(in.ParentTaskID) != "" {
		plan.ParentTaskID = strings.TrimSpace(in.ParentTaskID)
	}

	anchor := in.AnchorSlot
	if anchor <= 0 {
		anchor, _ = agg.Calendar.NextWorkingSlot(agg.Project.CalcEndSlot)
	} else {
		anchor, _ = agg.Calendar.NextWorkingSlot(anchor)
	}

	d, err := s.newDraft(ctx, rc, agg)
	if err != nil {
		return nil, dryRunError(err)
	}
	if _, err := d.applyBatch(legacyPlanOps(plan, anchor)); err != nil {
		return nil, dryRunError(err)
	}
	return s.storeProposal(ctx, rc, d, proposalMeta{
		ProposalType: proposalType,
		EngineMode:   engineMode,
		Degraded:     degraded,
		Prompt:       prompt,
		AnchorSlot:   anchor,
		MCPChannel:   in.IsMCPChannel,
		PLGHint:      plgHint,
	})
}

// newDraft loads the working draft of a project (tasks, dependencies, milestones, calendar and the
// workspace members tasks may be assigned to).
func (s *Service) newDraft(ctx context.Context, rc reqctx.RequestContext, agg *project.RoomAggregateState) (*projectDraft, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT u.id, u.display_name
		FROM phg_workspace_members wm
		JOIN phg_users u ON u.id = wm.user_id AND u.tenant_id = wm.tenant_id
		WHERE wm.tenant_id = ? AND wm.workspace_id = ? AND u.status = 'active'
		ORDER BY u.display_name`, rc.TenantID, agg.Project.WorkspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var members []draftMember
	for rows.Next() {
		var m draftMember
		if err := rows.Scan(&m.ID, &m.Name); err != nil {
			return nil, err
		}
		members = append(members, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return newProjectDraft(agg, members, evalSlotAt(s.nowMs()))
}

// proposalPayloadVersion 2 stores an ops list; version 1 rows (one-shot plans) hold tasks/deps.
const (
	proposalPayloadVersion  = 2
	maxProposalPayloadBytes = 60 << 10
	proposalTTLMs           = 5 * 60 * 1000
)

type proposalPayload struct {
	Version int          `json:"version"`
	Ops     []ProposalOp `json:"ops"`

	ParentTaskID string            `json:"parentTaskId,omitempty"`
	Tasks        []strictDraftTask `json:"tasks,omitempty"`
	Deps         []strictDraftDep  `json:"deps,omitempty"`
}

// proposalOps decodes a stored payload; version 1 plans are converted with their anchor slot.
func proposalOps(planJSON string, anchorSlot int) ([]ProposalOp, error) {
	var p proposalPayload
	if err := json.Unmarshal([]byte(planJSON), &p); err != nil {
		return nil, err
	}
	if p.Version >= proposalPayloadVersion {
		return p.Ops, nil
	}
	return legacyPlanOps(strictPlanPayload{ParentTaskID: p.ParentTaskID, Tasks: p.Tasks, Deps: p.Deps}, anchorSlot), nil
}

// proposalMeta describes where a proposal came from.
type proposalMeta struct {
	ProposalType string // "" derives it from the ops
	EngineMode   string
	Degraded     bool
	Prompt       string
	AnchorSlot   int
	MCPChannel   bool
	PLGHint      *ext.PLGConnectHint
	// Supersedes is a pending proposal of the same run this one replaces.
	Supersedes string
}

func deriveProposalType(ops []ProposalOp) string {
	kind := "wbs_plan_append"
	for _, op := range ops {
		switch op.Op {
		case OpDeleteTask:
			return "batch_delete"
		case OpAddTask, OpLinkDep:
		default:
			kind = "batch_reschedule"
		}
	}
	return kind
}

// storeProposal persists the draft's ops as one pending proposal with its dry-run diff. The payload
// hash binds tenant, project, base rev, type, anchor and the canonical ops (D06 v1.1.0 §6.2). MCP
// and API-key callers never get a confirm token (G-07): a human claims one in the web UI.
func (s *Service) storeProposal(ctx context.Context, rc reqctx.RequestContext, d *projectDraft, meta proposalMeta) (*ProposalDTO, error) {
	if len(d.ops) == 0 {
		return nil, errs.New("PHG_AI_INVALID_INPUT", http.StatusUnprocessableEntity, "EMPTY_PROPOSAL", "提案没有任何变更")
	}
	diff, err := d.dryRunDiff()
	if err != nil {
		return nil, dryRunError(err)
	}
	canonicalBytes, err := json.Marshal(proposalPayload{Version: proposalPayloadVersion, Ops: d.ops})
	if err != nil {
		return nil, err
	}
	if len(canonicalBytes) > maxProposalPayloadBytes {
		return nil, errs.New("PHG_AI_INVALID_INPUT", http.StatusUnprocessableEntity, "PROPOSAL_TOO_LARGE", "提案变更过多，请拆分后分批提交")
	}
	diffBytes, _ := json.Marshal(diff)
	proposalType := meta.ProposalType
	if proposalType == "" {
		proposalType = deriveProposalType(d.ops)
	}
	prj := d.project
	hashInput := fmt.Sprintf("%s\n%s\n%d\n%s\n%d\n%s",
		rc.TenantID, prj.ID, prj.Rev, proposalType, meta.AnchorSlot, string(canonicalBytes))
	phSum := sha256.Sum256([]byte(hashInput))
	payloadHash := hex.EncodeToString(phSum[:])

	prpID := s.idGen.MustNew(id.PrefixProposal)
	now := s.nowMs()
	expMs := now + proposalTTLMs

	sourceChannel := "web_copilot"
	rawConfirmToken := ""
	confirmTokenHash := ""
	if meta.MCPChannel || rc.IsKeyOrAgent() {
		sourceChannel = "mcp_tool"
		// G-07: MCP never gets a raw confirmToken; a sentinel is stored until a human claims one.
		confirmTokenHash = "mcp_await_human:" + prpID
	} else {
		rawConfirmToken = "phg_cfml2_" + randomAIBase62(32)
		ctSum := sha256.Sum256([]byte(rawConfirmToken))
		confirmTokenHash = hex.EncodeToString(ctSum[:])
	}

	promptDigest := strings.TrimSpace(meta.Prompt)
	if len([]rune(promptDigest)) > 100 {
		promptDigest = string([]rune(promptDigest)[:100])
	}
	netAdded := diff.AddedTaskCount - diff.DeletedTaskCount

	err = s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		if netAdded > 0 {
			if err := s.quota.CheckAllowance(txCtx, tx, ext.CheckReq{
				TenantID:        rc.TenantID,
				WorkspaceID:     prj.WorkspaceID,
				ProjectID:       prj.ID,
				Item:            ext.QuotaTasksPerProject,
				Delta:           netAdded,
				CurrentOverride: -1,
			}); err != nil {
				return err
			}
		}
		if meta.Supersedes != "" {
			if _, err := tx.ExecContext(txCtx, `
				UPDATE phg_ai_proposals SET status = 'superseded', updated_at_ms = ?
				WHERE tenant_id = ? AND project_id = ? AND id = ? AND status = 'pending'`,
				now, rc.TenantID, prj.ID, meta.Supersedes); err != nil {
				return err
			}
		}
		_, iErr := tx.ExecContext(txCtx, `
			INSERT INTO phg_ai_proposals (
				id, tenant_id, workspace_id, project_id, actor_id, key_id, source_channel, engine_mode,
				degraded_fallback, proposal_type, risk_level, status, base_project_rev, anchor_slot,
				prompt_digest, plan_payload_json, dry_run_diff_json, payload_hash, confirm_token_hash,
				expires_at_ms, created_at_ms, updated_at_ms
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'L2', 'pending', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			prpID, rc.TenantID, prj.WorkspaceID, prj.ID, rc.ActorID, rc.KeyID, sourceChannel, meta.EngineMode,
			boolToInt(meta.Degraded), proposalType, prj.Rev, meta.AnchorSlot,
			promptDigest, string(canonicalBytes), string(diffBytes), payloadHash, confirmTokenHash,
			expMs, now, now)
		return iErr
	})
	if err != nil {
		return nil, err
	}

	dto := &ProposalDTO{
		ProposalID:       prpID,
		Status:           "pending",
		EngineMode:       meta.EngineMode,
		DegradedFallback: meta.Degraded,
		PayloadHash:      payloadHash,
		ExpiresAtMs:      expMs,
		PromptSummary:    promptDigest,
		DryRunDiff:       diff,
		Changes:          changesOf(d.ops),
		PLGHint:          meta.PLGHint,
	}
	if sourceChannel == "mcp_tool" {
		dto.ConfirmURL = fmt.Sprintf("%s/?projectId=%s&reviewProposal=%s", s.publicBaseURL, prj.ID, prpID)
	} else {
		dto.ConfirmToken = rawConfirmToken
	}
	return dto, nil
}

// ClaimHumanToken allows a human logged-in user (`user_jwt`) to claim a single-use confirmToken for an MCP-proposed plan.
func (s *Service) ClaimHumanToken(ctx context.Context, rc reqctx.RequestContext, projectID, proposalID string) (*ProposalDTO, error) {
	if rc.PrincipalType != reqctx.PrincipalUserJWT {
		return nil, errs.New("PHG_AI_CONFIRM_INVALID", http.StatusForbidden, "HUMAN_JWT_SESSION_REQUIRED", "仅允许人类登录会话认领确认令牌")
	}
	now := s.nowMs()
	rawConfirm := "phg_cfml2_" + randomAIBase62(32)
	sum := sha256.Sum256([]byte(rawConfirm))
	tokenHash := hex.EncodeToString(sum[:])

	var status, engineMode, promptDigest, diffJSON, payloadHash, planJSON string
	var degraded, anchorSlot int
	var expMs int64
	err := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		err := tx.QueryRowContext(txCtx, `
			SELECT status, engine_mode, degraded_fallback, prompt_digest, dry_run_diff_json, payload_hash, expires_at_ms,
			       plan_payload_json, anchor_slot
			FROM phg_ai_proposals WHERE tenant_id = ? AND project_id = ? AND id = ?`,
			rc.TenantID, projectID, proposalID).Scan(&status, &engineMode, &degraded, &promptDigest, &diffJSON, &payloadHash, &expMs, &planJSON, &anchorSlot)
		if err != nil {
			return errs.New("PHG_AI_PROPOSAL_NOT_FOUND", http.StatusNotFound, "PROPOSAL_NOT_FOUND", "待审排期提案不存在")
		}
		if status != "pending" || now > expMs {
			return errs.New("PHG_AI_PROPOSAL_EXPIRED", http.StatusGone, "PROPOSAL_NOT_PENDING", "该提案已失效或已处理")
		}
		newExp := now + proposalTTLMs
		expMs = newExp
		_, uErr := tx.ExecContext(txCtx, `
			UPDATE phg_ai_proposals SET confirm_token_hash = ?, expires_at_ms = ?, updated_at_ms = ?
			WHERE tenant_id = ? AND project_id = ? AND id = ? AND status = 'pending'`,
			tokenHash, newExp, now, rc.TenantID, projectID, proposalID)
		return uErr
	})
	if err != nil {
		return nil, err
	}
	var diff DryRunDiffSnapshot
	_ = json.Unmarshal([]byte(diffJSON), &diff)
	ops, _ := proposalOps(planJSON, anchorSlot)
	return &ProposalDTO{
		ProposalID:       proposalID,
		Status:           "pending",
		EngineMode:       engineMode,
		DegradedFallback: degraded == 1,
		ConfirmToken:     rawConfirm,
		PayloadHash:      payloadHash,
		ExpiresAtMs:      expMs,
		PromptSummary:    promptDigest,
		DryRunDiff:       diff,
		Changes:          changesOf(ops),
	}, nil
}

// ConfirmProposal atomically redeems `confirmToken` (strictly requiring human `user_jwt`!) and applies the WBS plan.
func (s *Service) ConfirmProposal(ctx context.Context, rc reqctx.RequestContext, projectID, proposalID, rawConfirmToken, expectedPayloadHash string) (map[string]any, error) {
	// G-07 Hard Gate: MCP Agents / API Keys are physically barred from confirming L2 proposals!
	if rc.PrincipalType != reqctx.PrincipalUserJWT {
		return nil, errs.New("PHG_AI_CONFIRM_INVALID", http.StatusForbidden, "HUMAN_JWT_SESSION_REQUIRED", "高风险 AI 排期提案仅允许人类用户在浏览器端确认生效")
	}
	cleanTok := strings.TrimSpace(rawConfirmToken)
	if cleanTok == "" {
		return nil, errs.NewRetryable("PHG_AI_CONFIRM_REQUIRED", http.StatusPreconditionRequired, "MISSING_CONFIRM_TOKEN", "缺少确认令牌 X-PhaseGrid-Confirm-Token")
	}
	tokSum := sha256.Sum256([]byte(cleanTok))
	tokHash := hex.EncodeToString(tokSum[:])

	var appliedCount, createdCount int
	var latestRev int64
	var pending error
	var undoSteps []UndoSubStep
	now := s.nowMs()

	err := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		var planJSON, payloadHash string
		var baseRev int64
		var anchorSlot int
		var expMs int64
		err := tx.QueryRowContext(txCtx, `
			SELECT plan_payload_json, payload_hash, base_project_rev, anchor_slot, expires_at_ms
			FROM phg_ai_proposals
			WHERE tenant_id = ? AND project_id = ? AND id = ? AND status = 'pending' AND confirm_token_hash = ?`,
			rc.TenantID, projectID, proposalID, tokHash).Scan(&planJSON, &payloadHash, &baseRev, &anchorSlot, &expMs)
		if err != nil {
			return errs.New("PHG_AI_CONFIRM_INVALID", http.StatusForbidden, "INVALID_OR_CONSUMED_CONFIRM_TOKEN", "确认令牌不匹配或已被核销")
		}
		if now > expMs {
			_, _ = tx.ExecContext(txCtx, `UPDATE phg_ai_proposals SET status = 'expired', updated_at_ms = ? WHERE id = ?`, now, proposalID)
			return errs.New("PHG_AI_PROPOSAL_EXPIRED", http.StatusGone, "PROPOSAL_EXPIRED", "提案确认窗口已过期，请重新生成预览")
		}
		if expectedPayloadHash != "" && expectedPayloadHash != payloadHash {
			return errs.New("PHG_AI_CONFIRM_INVALID", http.StatusForbidden, "PAYLOAD_HASH_MISMATCH", "提案摘要校验不一致")
		}

		// Verify project rev has NOT drifted BEFORE marking proposal applied (prevents orphaned applied state!)
		var curRev int64
		if err := tx.QueryRowContext(txCtx, `SELECT rev FROM phg_projects WHERE tenant_id = ? AND id = ?`, rc.TenantID, projectID).Scan(&curRev); err != nil {
			return errs.New("PHG_PRJ_NOT_FOUND", http.StatusNotFound, "PROJECT_NOT_FOUND", "项目不存在")
		}
		if curRev != baseRev {
			return errs.New("PHG_PRJ_REV_CONFLICT", http.StatusConflict, "BASE_REV_DRIFTED", "项目排期在确认前已发生变更，请基于最新排期重新推演")
		}
		if s.approvalGate != nil {
			var wsID string
			if err := tx.QueryRowContext(txCtx, `SELECT workspace_id FROM phg_projects WHERE tenant_id = ? AND id = ?`, rc.TenantID, projectID).Scan(&wsID); err != nil {
				return err
			}
			if _, gErr := s.approvalGate.RequireApproval(txCtx, rc, ext.ApprovalTarget{
				WorkspaceID: wsID,
				ProjectID:   projectID,
				Action:      ext.ApprovalActionPlanChange,
				TargetType:  "plan_proposal",
				TargetID:    proposalID,
				Title:       "计划变更：应用排期提案",
				Payload:     map[string]any{"proposalId": proposalID},
			}); gErr != nil {
				if _, ok := ext.AsApprovalPending(gErr); ok {
					// Commit only the approval request; the proposal stays pending and is applied on approval.
					pending = gErr
					return nil
				}
				return gErr
			}
		}

		ops, err := proposalOps(planJSON, anchorSlot)
		if err != nil {
			return err
		}

		// Atomic single-use CAS transition inside the SAME transaction as task/dep writes!
		res, uErr := tx.ExecContext(txCtx, `
			UPDATE phg_ai_proposals
			SET status = 'applied', confirmed_at_ms = ?, updated_at_ms = ?
			WHERE tenant_id = ? AND project_id = ? AND id = ? AND status = 'pending' AND confirm_token_hash = ?`,
			now, now, rc.TenantID, projectID, proposalID, tokHash)
		if uErr != nil {
			return uErr
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return errs.New("PHG_AI_CONFIRM_INVALID", http.StatusForbidden, "CONCURRENT_CONFIRM_RACE", "提案已被并发核销")
		}

		var created int
		latestRev, created, undoSteps, err = s.applyProposalOps(txCtx, rc, projectID, ops, s.undoRecorder != nil)
		if err != nil {
			return err
		}
		if latestRev == 0 {
			latestRev = curRev
		}
		appliedCount, createdCount = len(ops), created
		if _, err := tx.ExecContext(txCtx, `UPDATE phg_ai_proposals SET applied_project_rev = ?, updated_at_ms = ? WHERE id = ?`, latestRev, s.nowMs(), proposalID); err != nil {
			return err
		}
		_, aErr := s.audit.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			Action:        "ai.proposal_confirm",
			RiskLevel:     "L2",
			TargetType:    "ai_proposal",
			TargetID:      proposalID,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
			Payload:       map[string]any{"projectId": projectID, "appliedOps": appliedCount, "addedTasks": createdCount, "appliedRev": latestRev},
		})
		if aErr != nil {
			return aErr
		}
		var wsID string
		if err := tx.QueryRowContext(txCtx, `SELECT workspace_id FROM phg_projects WHERE tenant_id = ? AND id = ?`, rc.TenantID, projectID).Scan(&wsID); err != nil {
			return err
		}
		// The replayed task/dependency commands already published their own events in this transaction.
		s.events.Publish(txCtx, events.Event{
			Type: events.AIProposalApplied, TenantID: rc.TenantID, WorkspaceID: wsID, ProjectID: projectID,
			ActorID: rc.ActorID, PrincipalType: rc.PrincipalType, TargetType: events.TargetAIProposal, TargetID: proposalID,
			Payload: events.AIProposalPayload{ProposalID: proposalID, AppliedOps: appliedCount, CreatedTaskCount: createdCount, NewRev: latestRev},
			AtMs:    s.nowMs(),
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	if pending != nil {
		return nil, pending
	}

	if s.undoRecorder != nil && len(undoSteps) > 0 {
		s.undoRecorder(rc.TenantID, projectID, rc.ActorID, UndoRecord{
			ProposalID:   proposalID,
			AppliedAtRev: latestRev,
			EntityIDs:    collectUndoEntityIDs(undoSteps),
			SubSteps:     undoSteps,
		})
	}
	if s.roomNotifier != nil {
		s.roomNotifier.BroadcastExternalMutation(rc.TenantID, projectID, "ai.proposal_confirm", latestRev)
	}
	return map[string]any{
		"proposalId":       proposalID,
		"status":           "applied",
		"newRev":           latestRev,
		"appliedCount":     appliedCount,
		"createdTaskCount": createdCount,
	}, nil
}

// applyProposalOps replays staged ops through the project service inside the caller's transaction,
// mapping temp ids to the ids the service creates. Any failure aborts the whole proposal.
func (s *Service) applyProposalOps(txCtx context.Context, rc reqctx.RequestContext, projectID string, ops []ProposalOp, captureUndo bool) (latestRev int64, created int, undoSteps []UndoSubStep, err error) {
	idMap := map[string]string{}
	mapID := func(id string) string {
		if r, ok := idMap[id]; ok {
			return r
		}
		return id
	}
	for _, op := range ops {
		var delta *project.MutationDelta
		switch op.Op {
		case OpAddTask:
			cmd := project.CreateTaskCmd{
				ProjectID:           projectID,
				Title:               derefStr(op.Title),
				Priority:            op.Priority,
				DurationHalfDays:    op.DurationHalfDays,
				Description:         derefStr(op.Description),
				InternalNote:        derefStr(op.InternalNote),
				ConstraintStartSlot: op.PinStartSlot,
			}
			if p := mapID(op.ParentID); p != "" {
				cmd.ParentTaskID = &p
			}
			if a := derefStr(op.AssigneeID); a != "" {
				cmd.AssigneeID = &a
			}
			if m := derefStr(op.MilestoneID); m != "" {
				cmd.MilestoneID = &m
			}
			if delta, err = s.prjSvc.CreateTask(txCtx, rc, cmd); err == nil {
				idMap[op.TaskID] = delta.CreatedID
				created++
				if captureUndo && delta.CreatedID != "" {
					undoSteps = append(undoSteps, UndoSubStep{
						Kind:      "task.delete",
						TaskID:    delta.CreatedID,
						EntityIDs: []string{delta.CreatedID},
					})
				}
			}
		case OpUpdateTask:
			tid := mapID(op.TaskID)
			var beforeTask *project.Task
			if captureUndo {
				beforeTask, _ = s.prjSvc.GetTask(txCtx, rc, projectID, tid)
			}
			cmd := project.UpdateTaskCmd{
				ProjectID:        projectID,
				TaskID:           tid,
				Title:            op.Title,
				Description:      op.Description,
				InternalNote:     op.InternalNote,
				DurationHalfDays: op.DurationHalfDays,
			}
			if op.Priority != "" {
				cmd.Priority = new(op.Priority)
			}
			if op.AssigneeID != nil {
				cmd.AssigneeID = new(op.AssigneeID)
			}
			if op.MilestoneID != nil {
				cmd.MilestoneID = new(op.MilestoneID)
			}
			delta, err = s.prjSvc.UpdateTask(txCtx, rc, cmd)
			if err == nil && captureUndo && beforeTask != nil {
				sub := UndoSubStep{
					Kind:      "task.update",
					TaskID:    tid,
					EntityIDs: []string{tid},
				}
				if op.Title != nil {
					v := beforeTask.Title
					sub.PrevTitle = &v
				}
				if op.Description != nil {
					v := beforeTask.Description
					sub.PrevDescription = &v
				}
				if op.InternalNote != nil {
					v := beforeTask.InternalNote
					sub.PrevInternalNote = &v
				}
				if op.DurationHalfDays != nil {
					v := beforeTask.DurationHalfDays
					sub.PrevDurationHalfDays = &v
				}
				if op.Priority != "" {
					v := beforeTask.Priority
					sub.PrevPriority = &v
				}
				if op.AssigneeID != nil {
					v := cloneAIStrPtr(beforeTask.AssigneeID)
					sub.PrevAssigneeID = &v
				}
				if op.MilestoneID != nil {
					v := cloneAIStrPtr(beforeTask.MilestoneID)
					sub.PrevMilestoneID = &v
				}
				undoSteps = append(undoSteps, sub)
			}
		case OpSetStatus:
			tid := mapID(op.TaskID)
			var beforeTask *project.Task
			if captureUndo {
				beforeTask, _ = s.prjSvc.GetTask(txCtx, rc, projectID, tid)
			}
			delta, err = s.prjSvc.TransitionTaskStatus(txCtx, rc, project.TransitionTaskCmd{
				ProjectID: projectID, TaskID: tid, TargetStatus: op.Status, ProgressPct: op.ProgressPct,
			})
			if err == nil && captureUndo && beforeTask != nil {
				undoSteps = append(undoSteps, UndoSubStep{
					Kind:              "status",
					TaskID:            tid,
					EntityIDs:         []string{tid},
					PrevStatus:        beforeTask.Status,
					PrevProgress:      beforeTask.ProgressPct,
					PrevBlockedReason: beforeTask.BlockedReason,
					PrevActualStart:   cloneAIIntPtr(beforeTask.ActualStartSlot),
					PrevActualEnd:     cloneAIIntPtr(beforeTask.ActualEndSlot),
				})
			}
		case OpMoveTask:
			tid := mapID(op.TaskID)
			var prevParent, prevAfter, prevBefore string
			var hasPos bool
			if captureUndo {
				prevParent, prevAfter, prevBefore, hasPos = s.captureTaskSiblingPos(txCtx, rc.TenantID, projectID, tid)
			}
			cmd := project.MoveTaskCmd{ProjectID: projectID, TaskID: tid, Mode: "wbs", AfterTaskID: mapID(op.AfterID)}
			if p := mapID(op.ParentID); p != "" {
				cmd.NewParentTaskID = &p
			}
			delta, err = s.prjSvc.MoveTask(txCtx, rc, cmd)
			if err == nil && captureUndo && hasPos {
				undoSteps = append(undoSteps, UndoSubStep{
					Kind:         "move",
					TaskID:       tid,
					EntityIDs:    []string{tid},
					PrevParentID: prevParent,
					PrevAfterID:  prevAfter,
					PrevBeforeID: prevBefore,
				})
			}
		case OpDeleteTask:
			// Leaf by leaf: the human already confirmed the whole proposal, so the per-call cascade
			// confirmation of the task API does not apply here.
			for _, rawID := range op.DeleteOrder {
				realID := mapID(rawID)
				var delTask *project.Task
				var prevParent, prevAfter, prevBefore string
				var cascadedDeps []cpm.DependencyEdge
				if captureUndo {
					delTask, prevParent, prevAfter, prevBefore, cascadedDeps = s.captureTaskBeforeDelete(txCtx, rc.TenantID, projectID, realID)
				}
				if delta, err = s.prjSvc.DeleteTasks(txCtx, rc, project.DeleteTasksCmd{ProjectID: projectID, TaskIDs: []string{realID}}); err != nil {
					break
				}
				if captureUndo && delTask != nil {
					// Record cascaded deps BEFORE task.create so reverse Undo recreates tasks first, then links deps.
					for _, d := range cascadedDeps {
						undoSteps = append(undoSteps, UndoSubStep{
							Kind:        "dep_link",
							DepID:       d.ID,
							PredTaskID:  d.PredTaskID,
							SuccTaskID:  d.SuccTaskID,
							DepType:     d.Type,
							LagHalfDays: d.LagHalfDays,
							EntityIDs:   []string{d.PredTaskID, d.SuccTaskID},
						})
					}
					undoSteps = append(undoSteps, UndoSubStep{
						Kind:         "task.create",
						TaskID:       realID,
						EntityIDs:    []string{realID},
						PrevParentID: prevParent,
						PrevAfterID:  prevAfter,
						PrevBeforeID: prevBefore,
						DeletedTask:  delTask,
					})
				}
			}
		case OpLinkDep:
			pred := mapID(op.PredID)
			succ := mapID(op.SuccID)
			dt := cpm.DepType(op.DepType)
			if dt == "" {
				dt = cpm.DepFS
			}
			lag := derefInt(op.LagHalfDays)
			if delta, err = s.prjSvc.LinkDependency(txCtx, rc, project.LinkDependencyCmd{
				ProjectID: projectID, PredTaskID: pred, SuccTaskID: succ,
				DepType: dt, LagHalfDays: lag,
			}); err == nil {
				if op.DepID != "" {
					idMap[op.DepID] = delta.CreatedID
				}
				if captureUndo && delta.CreatedID != "" {
					undoSteps = append(undoSteps, UndoSubStep{
						Kind:        "dep_unlink",
						DepID:       delta.CreatedID,
						PredTaskID:  pred,
						SuccTaskID:  succ,
						DepType:     dt,
						LagHalfDays: lag,
						EntityIDs:   []string{pred, succ},
					})
				}
			}
		case OpUpdateDep:
			depID := mapID(op.DepID)
			var prevDep *cpm.DependencyEdge
			if captureUndo {
				prevDep = s.findDepInTx(txCtx, rc.TenantID, projectID, depID)
			}
			delta, err = s.prjSvc.UpdateDependency(txCtx, rc, project.UpdateDependencyCmd{
				ProjectID: projectID, DepID: depID, DepType: cpm.DepType(op.DepType), LagHalfDays: derefInt(op.LagHalfDays),
			})
			if err == nil && captureUndo && prevDep != nil {
				undoSteps = append(undoSteps, UndoSubStep{
					Kind:        "dep_update",
					DepID:       prevDep.ID,
					PredTaskID:  prevDep.PredTaskID,
					SuccTaskID:  prevDep.SuccTaskID,
					DepType:     prevDep.Type,
					LagHalfDays: prevDep.LagHalfDays,
					EntityIDs:   []string{prevDep.PredTaskID, prevDep.SuccTaskID},
				})
			}
		case OpUnlinkDep:
			depID := mapID(op.DepID)
			var prevDep *cpm.DependencyEdge
			if captureUndo {
				prevDep = s.findDepInTx(txCtx, rc.TenantID, projectID, depID)
			}
			delta, err = s.prjSvc.UnlinkDependency(txCtx, rc, projectID, depID, nil)
			if err == nil && captureUndo && prevDep != nil {
				undoSteps = append(undoSteps, UndoSubStep{
					Kind:        "dep_link",
					DepID:       prevDep.ID,
					PredTaskID:  prevDep.PredTaskID,
					SuccTaskID:  prevDep.SuccTaskID,
					DepType:     prevDep.Type,
					LagHalfDays: prevDep.LagHalfDays,
					EntityIDs:   []string{prevDep.PredTaskID, prevDep.SuccTaskID},
				})
			}
		default:
			err = errs.New("PHG_AI_SCHEMA_VIOLATION", http.StatusUnprocessableEntity, "UNKNOWN_PROPOSAL_OP", "提案包含无法识别的变更类型")
		}
		if err != nil {
			return 0, 0, nil, err
		}
		if delta != nil {
			latestRev = delta.NewRev
		}
	}
	return latestRev, created, undoSteps, nil
}

func (s *Service) captureTaskSiblingPos(ctx context.Context, tenantID, projectID, taskID string) (parentID, afterID, beforeID string, ok bool) {
	agg, err := s.prjSvc.LoadRoomAggregate(ctx, tenantID, projectID)
	if err != nil {
		return "", "", "", false
	}
	var target *project.Task
	for i := range agg.Tasks {
		if agg.Tasks[i].ID == taskID {
			cp := agg.Tasks[i]
			target = &cp
			break
		}
	}
	if target == nil {
		return "", "", "", false
	}
	if target.ParentTaskID != nil {
		parentID = *target.ParentTaskID
	}
	sibs := make([]project.Task, 0)
	for _, t := range agg.Tasks {
		p := ""
		if t.ParentTaskID != nil {
			p = *t.ParentTaskID
		}
		if p == parentID {
			sibs = append(sibs, t)
		}
	}
	slices.SortFunc(sibs, func(a, b project.Task) int {
		if c := strings.Compare(a.SortKey, b.SortKey); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	for i, t := range sibs {
		if t.ID == taskID {
			if i > 0 {
				afterID = sibs[i-1].ID
			}
			if i+1 < len(sibs) {
				beforeID = sibs[i+1].ID
			}
			break
		}
	}
	return parentID, afterID, beforeID, true
}

func (s *Service) captureTaskBeforeDelete(ctx context.Context, tenantID, projectID, taskID string) (*project.Task, string, string, string, []cpm.DependencyEdge) {
	agg, err := s.prjSvc.LoadRoomAggregate(ctx, tenantID, projectID)
	if err != nil {
		return nil, "", "", "", nil
	}
	var target *project.Task
	for i := range agg.Tasks {
		if agg.Tasks[i].ID == taskID {
			cp := agg.Tasks[i]
			target = &cp
			break
		}
	}
	if target == nil {
		return nil, "", "", "", nil
	}
	parentID := ""
	if target.ParentTaskID != nil {
		parentID = *target.ParentTaskID
	}
	sibs := make([]project.Task, 0)
	for _, t := range agg.Tasks {
		p := ""
		if t.ParentTaskID != nil {
			p = *t.ParentTaskID
		}
		if p == parentID {
			sibs = append(sibs, t)
		}
	}
	slices.SortFunc(sibs, func(a, b project.Task) int {
		if c := strings.Compare(a.SortKey, b.SortKey); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	var afterID, beforeID string
	for i, t := range sibs {
		if t.ID == taskID {
			if i > 0 {
				afterID = sibs[i-1].ID
			}
			if i+1 < len(sibs) {
				beforeID = sibs[i+1].ID
			}
			break
		}
	}
	var deps []cpm.DependencyEdge
	for _, d := range agg.Deps {
		if d.PredTaskID == taskID || d.SuccTaskID == taskID {
			deps = append(deps, d)
		}
	}
	return target, parentID, afterID, beforeID, deps
}

func (s *Service) findDepInTx(ctx context.Context, tenantID, projectID, depID string) *cpm.DependencyEdge {
	agg, err := s.prjSvc.LoadRoomAggregate(ctx, tenantID, projectID)
	if err != nil {
		return nil
	}
	for _, d := range agg.Deps {
		if d.ID == depID {
			cp := d
			return &cp
		}
	}
	return nil
}

func collectUndoEntityIDs(steps []UndoSubStep) []string {
	seen := make(map[string]bool)
	var out []string
	for _, st := range steps {
		for _, id := range st.EntityIDs {
			if id != "" && !seen[id] {
				seen[id] = true
				out = append(out, id)
			}
		}
	}
	return out
}

func cloneAIStrPtr(p *string) *string {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneAIIntPtr(p *int) *int {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func derefStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func derefInt(p *int) int {
	if p == nil {
		return 0
	}
	return *p
}

func (s *Service) RejectProposal(ctx context.Context, rc reqctx.RequestContext, projectID, proposalID string) error {
	return s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		_, err := tx.ExecContext(txCtx, `
			UPDATE phg_ai_proposals SET status = 'rejected', updated_at_ms = ?
			WHERE tenant_id = ? AND project_id = ? AND id = ? AND status = 'pending'`,
			s.nowMs(), rc.TenantID, projectID, proposalID)
		return err
	})
}

func (s *Service) GetProposalStatus(ctx context.Context, rc reqctx.RequestContext, projectID, proposalID string) (map[string]any, error) {
	if _, err := s.prjSvc.GetProject(ctx, rc, projectID); err != nil {
		return nil, err
	}
	var status string
	var baseRev, appliedRev, expMs int64
	err := s.db.QueryRowContext(ctx, `
		SELECT status, base_project_rev, applied_project_rev, expires_at_ms
		FROM phg_ai_proposals WHERE tenant_id = ? AND project_id = ? AND id = ?`,
		rc.TenantID, projectID, proposalID).Scan(&status, &baseRev, &appliedRev, &expMs)
	if err != nil {
		return nil, errs.New("PHG_AI_PROPOSAL_NOT_FOUND", http.StatusNotFound, "PROPOSAL_NOT_FOUND", "提案不存在")
	}
	if status == "pending" && s.nowMs() > expMs {
		status = "expired"
	}
	return map[string]any{
		"proposalId":        proposalID,
		"projectId":         projectID,
		"status":            status,
		"baseProjectRev":    baseRev,
		"appliedProjectRev": appliedRev,
		"expiresAtMs":       expMs,
	}, nil
}

// GenerateWeeklyReport builds an internal or sanitized Markdown weekly report with Markdown link escaping.
func (s *Service) GenerateWeeklyReport(ctx context.Context, rc reqctx.RequestContext, projectID, audience, baselineID string, models ...string) (map[string]any, error) {
	selectedModel := ""
	if len(models) > 0 {
		selectedModel = strings.TrimSpace(models[0])
	}
	_ = selectedModel
	if baselineID != "" {
		var cnt int
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM phg_baselines WHERE tenant_id = ? AND project_id = ? AND id = ?`,
			rc.TenantID, projectID, baselineID).Scan(&cnt); err != nil || cnt == 0 {
			return nil, errs.New("PHG_PRJ_BASELINE_NOT_FOUND", http.StatusNotFound, "BASELINE_NOT_IN_PROJECT", "基线不存在或不属于当前项目")
		}
	}
	agg, err := s.prjSvc.LoadRoomAggregate(ctx, rc.TenantID, projectID)
	if err != nil {
		return nil, err
	}
	effectiveRole := "owner"
	if rc.PrincipalType != reqctx.PrincipalSystem {
		var wsRole, visibility, prjRole string
		if err := s.db.QueryRowContext(ctx, `
			SELECT wm.role, COALESCE(p.visibility, 'workspace'), COALESCE(pm.role, '')
			FROM phg_projects p
			JOIN phg_workspace_members wm
			  ON wm.tenant_id = p.tenant_id AND wm.workspace_id = p.workspace_id AND wm.user_id = ?
			LEFT JOIN phg_project_members pm
			  ON pm.tenant_id = p.tenant_id AND pm.project_id = p.id AND pm.user_id = ?
			WHERE p.tenant_id = ? AND p.id = ?`,
			rc.ActorID, rc.ActorID, rc.TenantID, projectID).Scan(&wsRole, &visibility, &prjRole); err != nil {
			return nil, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "WORKSPACE_MEMBER_REQUIRED", "无权生成该项目周报")
		}
		effectiveRole = wsRole
		if wsRole != "owner" && wsRole != "admin" {
			if prjRole != "" {
				effectiveRole = prjRole
			} else if visibility == "private" {
				return nil, errs.New("PHG_PRJ_NOT_FOUND", http.StatusNotFound, "PROJECT_NOT_FOUND", "项目不存在或无访问权限")
			}
		}
	}
	risk, err := s.prjSvc.AuditProjectRisks(ctx, rc, projectID, 0)
	if err != nil {
		return nil, err
	}

	sanitized := audience != "internal"
	// Enforce P1-3 & D09 §4.14: viewer/commenter effective roles or read-only API key lacking ai:invoke
	// may never extract internal_note via internal report!
	if effectiveRole == "viewer" || effectiveRole == "commenter" || (rc.IsKeyOrAgent() && !rc.HasScope("ai:invoke")) {
		sanitized = true
		audience = "client_sanitized"
	}
	if sanitized && risk != nil {
		cloned := *risk
		cloned.Risks = make([]cpm.RiskFinding, len(risk.Risks))
		for i, rf := range risk.Risks {
			rf.Title = rawUserIDRegex.ReplaceAllString(rf.Title, "团队成员")
			rf.Recommendation = rawUserIDRegex.ReplaceAllString(rf.Recommendation, "团队成员")
			if len(rf.TargetIDs) > 0 {
				filtered := make([]string, 0, len(rf.TargetIDs))
				for _, tid := range rf.TargetIDs {
					if !strings.HasPrefix(tid, "usr_") {
						filtered = append(filtered, tid)
					}
				}
				rf.TargetIDs = filtered
			}
			cloned.Risks[i] = rf
		}
		risk = &cloned
	}
	var md strings.Builder
	fmt.Fprintf(&md, "## %s · 项目里程碑与关键路径周报\n\n", SanitizeTextForMarkdownReport(agg.Project.Name))
	fmt.Fprintf(&md, "- **项目代号**：`%s`（版本 `Rev.%d`）\n", SanitizeTextForMarkdownReport(agg.Project.Code), agg.Project.Rev)
	fmt.Fprintf(&md, "- **总体完成度**：**%d%%** · **健康评分**：**%d / 100**（`%s`）\n\n", agg.Project.ProgressPct, risk.HealthScore, risk.HealthStatus)

	md.WriteString("### 一、阶段里程碑达成状态\n")
	for _, m := range agg.Milestones {
		tISO, _ := cpm.SlotToISODate(m.TargetSlot)
		pISO, _ := cpm.SlotToISODate(m.PredictedSlot)
		fmt.Fprintf(&md, "- **%s**：目标 `%s` → 预测 `%s`（状态：`%s`）\n",
			SanitizeTextForMarkdownReport(m.Name), tISO, pISO, m.Status)
	}

	md.WriteString("\n### 二、关键路径重点任务进展\n")
	shown := 0
	for _, t := range agg.Tasks {
		if t.IsSummary == 1 || t.Status == project.StatusCancelled {
			continue
		}
		if t.IsCritical == 1 || shown < 5 {
			fmt.Fprintf(&md, "- [%s · %d%%] **%s**（工期 %.1f 天）",
				t.Status, t.ProgressPct, SanitizeTextForMarkdownReport(t.Title), float64(t.DurationHalfDays)/2.0)
			if !sanitized && t.InternalNote != "" {
				fmt.Fprintf(&md, " — 内部备注：%s", SanitizeTextForMarkdownReport(t.InternalNote))
			}
			md.WriteString("\n")
			shown++
			if shown >= 10 {
				break
			}
		}
	}

	md.WriteString("\n### 三、8 维确定性风险体检摘要\n")
	if len(risk.Risks) == 0 {
		md.WriteString("- 全部 8 项排期规则检查均已通过，关键路径零阻塞风险。\n")
	} else {
		for _, rf := range risk.Risks {
			fmt.Fprintf(&md, "- **[%s] %s**：%s\n", strings.ToUpper(rf.Severity), SanitizeTextForMarkdownReport(rf.Title), SanitizeTextForMarkdownReport(rf.Recommendation))
		}
	}

	topRisks, err := s.loadWeeklyTopRaidItems(ctx, rc.TenantID, projectID, sanitized)
	if err != nil {
		return nil, err
	}
	md.WriteString("\n### 四、Top 5 未关闭风险与问题\n")
	if len(topRisks) == 0 {
		md.WriteString("- 当前没有未关闭的风险或问题。\n")
	} else {
		for _, it := range topRisks {
			fmt.Fprintf(&md, "- **[%s · %s] %s**（评分 %d，状态：%s",
				strings.ToUpper(it.Level), raidTypeLabel(it.ItemType), SanitizeTextForMarkdownReport(it.Title), it.Score, raidStatusLabel(it.Status))
			if it.DueDate != "" {
				fmt.Fprintf(&md, "，截止 `%s`", SanitizeTextForMarkdownReport(it.DueDate))
			}
			md.WriteString("）")
			if !sanitized {
				if it.OwnerName != "" {
					fmt.Fprintf(&md, " — 负责人：%s", SanitizeTextForMarkdownReport(it.OwnerName))
				}
				if it.Mitigation != "" {
					fmt.Fprintf(&md, " — 应对措施：%s", SanitizeTextForMarkdownReport(it.Mitigation))
				}
			}
			md.WriteString("\n")
		}
	}

	return map[string]any{
		"markdown":    md.String(),
		"audience":    audience,
		"sanitized":   sanitized,
		"engineMode":  "deterministic",
		"riskSummary": risk,
		"topRisks":    topRisks,
	}, nil
}

// WeeklyTopRaidItem is one open RAID risk/issue listed in the weekly report. Owner and mitigation are
// internal-only and stay empty for sanitized (client) reports.
type WeeklyTopRaidItem struct {
	ItemType   string `json:"itemType"`
	Title      string `json:"title"`
	Level      string `json:"level"`
	Score      int    `json:"score"`
	Status     string `json:"status"`
	DueDate    string `json:"dueDate"`
	OwnerName  string `json:"ownerName,omitempty"`
	Mitigation string `json:"mitigation,omitempty"`
}

// loadWeeklyTopRaidItems returns the project's open Top-5 risks and issues ordered by level, then
// probability×impact score. Escalated risks are excluded because their linked issue is listed instead.
func (s *Service) loadWeeklyTopRaidItems(ctx context.Context, tenantID, projectID string, sanitized bool) ([]WeeklyTopRaidItem, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT r.item_type, r.title, r.level, r.probability * r.impact, r.status, r.due_date,
		       COALESCE(u.display_name, ''), r.mitigation
		FROM phg_raid_items r
		LEFT JOIN phg_users u ON u.id = r.owner_id AND u.tenant_id = r.tenant_id
		WHERE r.tenant_id = ? AND r.project_id = ?
		  AND r.item_type IN ('risk', 'issue') AND r.status IN ('identified', 'mitigating')
		ORDER BY CASE r.level WHEN 'critical' THEN 4 WHEN 'high' THEN 3 WHEN 'medium' THEN 2 ELSE 1 END DESC,
		         r.probability * r.impact DESC, r.updated_at_ms DESC, r.id ASC
		LIMIT 5`, tenantID, projectID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]WeeklyTopRaidItem, 0, 5)
	for rows.Next() {
		var it WeeklyTopRaidItem
		if err := rows.Scan(&it.ItemType, &it.Title, &it.Level, &it.Score, &it.Status, &it.DueDate, &it.OwnerName, &it.Mitigation); err != nil {
			return nil, err
		}
		if sanitized {
			it.Title = rawUserIDRegex.ReplaceAllString(it.Title, "团队成员")
			it.OwnerName = ""
			it.Mitigation = ""
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

func raidTypeLabel(itemType string) string {
	if itemType == "issue" {
		return "问题"
	}
	return "风险"
}

func raidStatusLabel(status string) string {
	if status == "mitigating" {
		return "应对中"
	}
	return "已识别"
}

// ============================================================================
// Streamable HTTP JSON-RPC 2.0 `/mcp` Server (2025-03-26, 8 Non-Self-Confirming Tools)
// ============================================================================

type jsonRPCReq struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      any             `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

func (s *Service) ServeMCPHTTP(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	if r.Method == http.MethodGet {
		// D06 §5.3.1: Stateless short-lived HTTP preferred, GET SSE stream returns 405 to save connections/bandwidth
		w.Header().Set("Allow", "POST")
		http.Error(w, "Method Not Allowed: use stateless POST JSON-RPC 2.0", http.StatusMethodNotAllowed)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}

	var req jsonRPCReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeJSONRPCError(w, nil, -32700, "Parse error", "PHG_MCP_PARSE_ERROR")
		return
	}
	if req.JSONRPC != "2.0" {
		writeJSONRPCError(w, req.ID, -32600, "Invalid Request: jsonrpc must be 2.0", "PHG_MCP_INVALID_REQUEST")
		return
	}

	switch req.Method {
	case "notifications/initialized":
		w.WriteHeader(http.StatusAccepted)
		return

	case "ping":
		writeJSONRPCResult(w, req.ID, map[string]any{})
		return

	case "initialize":
		writeJSONRPCResult(w, req.ID, map[string]any{
			"protocolVersion": "2025-03-26",
			"capabilities": map[string]any{
				"tools": map[string]any{"listChanged": false},
			},
			"serverInfo": map[string]any{
				"name":    "phasegrid-mcp-server",
				"version": "1.1.0",
			},
		})
		return

	case "tools/list":
		writeJSONRPCResult(w, req.ID, map[string]any{
			"tools": mcpToolDefinitions(),
		})
		return

	case "tools/call":
		var callParams struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &callParams); err != nil {
			writeJSONRPCError(w, req.ID, -32602, "Invalid tool call params", "PHG_MCP_INVALID_PARAMS")
			return
		}
		res, rpcCode, phgCode, errMsg := s.dispatchMCPTool(r.Context(), rc, callParams.Name, callParams.Arguments)
		if errMsg != "" {
			if rpcCode != 0 {
				writeJSONRPCError(w, req.ID, rpcCode, errMsg, phgCode)
				return
			}
			writeJSONRPCResult(w, req.ID, map[string]any{
				"isError": true,
				"content": []map[string]any{{"type": "text", "text": fmt.Sprintf("[%s] %s", phgCode, errMsg)}},
			})
			return
		}
		outBytes, _ := json.MarshalIndent(res, "", "  ")
		writeJSONRPCResult(w, req.ID, map[string]any{
			"isError":           false,
			"structuredContent": res,
			"content":           []map[string]any{{"type": "text", "text": string(outBytes)}},
		})
		return

	default:
		writeJSONRPCError(w, req.ID, -32601, "Method not found: "+req.Method, "PHG_MCP_METHOD_NOT_FOUND")
	}
}

func (s *Service) dispatchMCPTool(ctx context.Context, rc reqctx.RequestContext, toolName string, rawArgs json.RawMessage) (any, int, string, string) {
	var args map[string]any
	if len(rawArgs) > 0 {
		_ = json.Unmarshal(rawArgs, &args)
	}
	strArg := func(k string) string {
		v, _ := args[k].(string)
		return strings.TrimSpace(v)
	}

	switch toolName {
	case "phasegrid_list_projects":
		wsID := strArg("workspaceId")
		if wsID == "" {
			wsID = rc.BoundWorkspace
		}
		list, err := s.prjSvc.ListProjects(ctx, rc, wsID, strArg("status"))
		if err != nil {
			ae := errs.AsAppError(err)
			return nil, 0, ae.Code, ae.Message
		}
		// Enforce AllowedProjects whitelist on workspace-level list (D01 §6.5 & D06 §5.3.3)!
		filtered := make([]project.ProjectDTO, 0, len(list))
		for _, p := range list {
			if rc.IsProjectAllowed(p.ID) {
				filtered = append(filtered, p)
			}
		}
		return map[string]any{"projects": filtered}, 0, "", ""

	case "phasegrid_get_project_snapshot":
		pid := strArg("projectId")
		if !rc.IsProjectAllowed(pid) {
			return nil, 0, "PHG_PRJ_NOT_FOUND", "项目不存在或不在当前密钥项目白名单内"
		}
		snap, _, err := s.prjSvc.GetCompactSnapshot(ctx, rc, pid, project.SnapshotOpts{IncludeBaseline: "active"})
		if err != nil {
			ae := errs.AsAppError(err)
			return nil, 0, ae.Code, ae.Message
		}
		return snap, 0, "", ""

	case "phasegrid_audit_schedule_risks":
		pid := strArg("projectId")
		if !rc.IsProjectAllowed(pid) {
			return nil, 0, "PHG_PRJ_NOT_FOUND", "项目不在允许范围内"
		}
		rep, err := s.prjSvc.AuditProjectRisks(ctx, rc, pid, 0)
		if err != nil {
			ae := errs.AsAppError(err)
			return nil, 0, ae.Code, ae.Message
		}
		return rep, 0, "", ""

	case "phasegrid_my_actionable_tasks":
		if !rc.HasScope("project:read") && !rc.HasScope("task:read") {
			return nil, 0, "PHG_AUTH_FORBIDDEN", "密钥缺少 project:read 或 task:read 权限"
		}
		pid := strArg("projectId")
		// Same visibility rule as ListWorkspaceMyTasks: private projects only for workspace owner/admin
		// or explicit project members. The role comes from the joined membership row because this
		// tool spans every workspace the caller belongs to. "My" tasks = assignee or collaborator.
		query := `SELECT t.id, t.project_id, t.title, t.status, t.priority, t.start_slot, t.end_slot, t.duration_half_days, t.is_critical, t.progress_pct
		          FROM phg_tasks t
		          JOIN phg_projects p ON p.tenant_id = t.tenant_id AND p.id = t.project_id
		          JOIN phg_workspaces w ON w.tenant_id = p.tenant_id AND w.id = p.workspace_id
		          JOIN phg_workspace_members wm ON wm.tenant_id = p.tenant_id AND wm.workspace_id = p.workspace_id AND wm.user_id = ?
		          WHERE t.tenant_id = ? AND p.status IN ('planning', 'active') AND t.is_summary = 0 AND t.status NOT IN ('done', 'cancelled')
		            AND (wm.role IN ('owner', 'admin')
		                 OR COALESCE(p.visibility, 'workspace') <> 'private'
		                 OR EXISTS (SELECT 1 FROM phg_project_members pm
		                            WHERE pm.tenant_id = p.tenant_id AND pm.project_id = p.id AND pm.user_id = ?))
		            AND (t.assignee_id = ?
		                 OR EXISTS (SELECT 1 FROM phg_task_members tm
		                            WHERE tm.tenant_id = t.tenant_id AND tm.project_id = t.project_id AND tm.task_id = t.id
		                              AND tm.user_id = ? AND tm.role = 'collaborator')
		                 OR (COALESCE(t.assignee_id, '') = '' AND (w.slug = 'personal' OR (w.is_default = 1 AND (SELECT COUNT(*) FROM phg_workspace_members wm2 WHERE wm2.tenant_id = w.tenant_id AND wm2.workspace_id = w.id) = 1))))`
		qArgs := []any{rc.ActorID, rc.TenantID, rc.ActorID, rc.ActorID, rc.ActorID}
		if rc.IsKeyOrAgent() && rc.BoundWorkspace != "" {
			query += ` AND p.workspace_id = ?`
			qArgs = append(qArgs, rc.BoundWorkspace)
		}
		if pid != "" {
			if !rc.IsProjectAllowed(pid) {
				return nil, 0, "PHG_PRJ_NOT_FOUND", "项目不在允许范围内"
			}
			query += ` AND t.project_id = ?`
			qArgs = append(qArgs, pid)
		} else if len(rc.AllowedProjects) > 0 {
			placeholders := make([]string, len(rc.AllowedProjects))
			for i, ap := range rc.AllowedProjects {
				placeholders[i] = "?"
				qArgs = append(qArgs, ap)
			}
			query += ` AND t.project_id IN (` + strings.Join(placeholders, ",") + `)`
		}
		query += ` ORDER BY t.is_critical DESC, t.start_slot ASC LIMIT 50`
		rows, err := s.db.QueryContext(ctx, query, qArgs...)
		if err != nil {
			return nil, 0, "PHG_PRJ_STORAGE_UNAVAILABLE", err.Error()
		}
		defer rows.Close()
		tasks := []map[string]any{}
		for rows.Next() {
			var idv, pjv, title, st, prio string
			var ss, es, dur, crit, pct int
			if rows.Scan(&idv, &pjv, &title, &st, &prio, &ss, &es, &dur, &crit, &pct) == nil {
				tasks = append(tasks, map[string]any{
					"id": idv, "projectId": pjv, "title": title, "status": st, "priority": prio,
					"startSlot": ss, "endSlot": es, "durationHalfDays": dur, "isCritical": crit == 1, "progressPct": pct,
				})
			}
		}
		return map[string]any{"tasks": tasks}, 0, "", ""

	case "phasegrid_update_task_progress":
		if !rc.HasScope("task:write") {
			return nil, 0, "PHG_AUTH_FORBIDDEN", "密钥缺少 task:write 权限"
		}
		pid := strArg("projectId")
		tid := strArg("taskId")
		if !rc.IsProjectAllowed(pid) {
			return nil, 0, "PHG_PRJ_NOT_FOUND", "项目不在允许范围内"
		}
		st := strArg("status")
		if st == "" {
			st = project.StatusInProgress
		}
		pct := 50
		if v, ok := args["progressPct"].(float64); ok {
			pct = int(v)
		}
		delta, err := s.prjSvc.TransitionTaskStatus(ctx, rc, project.TransitionTaskCmd{
			ProjectID:    pid,
			TaskID:       tid,
			TargetStatus: st,
			ProgressPct:  &pct,
		})
		if err != nil {
			ae := errs.AsAppError(err)
			return nil, 0, ae.Code, ae.Message
		}
		if s.roomNotifier != nil {
			s.roomNotifier.BroadcastExternalMutation(rc.TenantID, pid, "mcp.update_task_progress", delta.NewRev)
		}
		return delta, 0, "", ""

	case "phasegrid_propose_wbs_plan":
		if !rc.HasScope("task:write") {
			return nil, 0, "PHG_AUTH_FORBIDDEN", "密钥缺少 task:write 权限"
		}
		pid := strArg("projectId")
		if !rc.IsProjectAllowed(pid) {
			return nil, 0, "PHG_PRJ_NOT_FOUND", "项目不在允许范围内"
		}
		prp, err := s.ProposePlan(ctx, rc, PlanInput{
			ProjectID:    pid,
			Prompt:       strArg("prompt"),
			IsMCPChannel: true, // Enforces zero confirmToken in response!
		})
		if err != nil {
			ae := errs.AsAppError(err)
			return nil, 0, ae.Code, ae.Message
		}
		return prp, 0, "", ""

	case "phasegrid_get_proposal_status":
		st, err := s.GetProposalStatus(ctx, rc, strArg("projectId"), strArg("proposalId"))
		if err != nil {
			ae := errs.AsAppError(err)
			return nil, 0, ae.Code, ae.Message
		}
		return st, 0, "", ""

	case "phasegrid_generate_weekly_report":
		pid := strArg("projectId")
		if !rc.IsProjectAllowed(pid) {
			return nil, 0, "PHG_PRJ_NOT_FOUND", "项目不在允许范围内"
		}
		aud := strArg("audience")
		if aud == "" {
			aud = "client_sanitized"
		}
		rep, err := s.GenerateWeeklyReport(ctx, rc, pid, aud, "")
		if err != nil {
			ae := errs.AsAppError(err)
			return nil, 0, ae.Code, ae.Message
		}
		return rep, 0, "", ""

	default:
		if handled, out, rpcCode, errCode, errMsg := s.executeExtraMCPTool(ctx, rc, toolName, args); handled {
			return out, rpcCode, errCode, errMsg
		}
		return nil, -32601, "PHG_MCP_TOOL_NOT_FOUND", "Unknown MCP tool: " + toolName
	}
}

func mcpToolDefinitions() []map[string]any {
	base := []map[string]any{
		{"name": "phasegrid_list_projects", "description": "列举当前工作空间受权可见的排期项目列表", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"workspaceId": map[string]any{"type": "string"}, "status": map[string]any{"type": "string"}}}},
		{"name": "phasegrid_get_project_snapshot", "description": "读取指定项目的完整紧凑排期快照（含WBS、依赖与关键路径）", "inputSchema": map[string]any{"type": "object", "required": []string{"projectId"}, "properties": map[string]any{"projectId": map[string]any{"type": "string"}}}},
		{"name": "phasegrid_audit_schedule_risks", "description": "运行零Key 8维确定性关键路径与里程碑排期风险体检", "inputSchema": map[string]any{"type": "object", "required": []string{"projectId"}, "properties": map[string]any{"projectId": map[string]any{"type": "string"}}}},
		{"name": "phasegrid_my_actionable_tasks", "description": "查询我负责或协作的未完成叶任务清单（优先按关键路径排序）", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"projectId": map[string]any{"type": "string"}}}},
		{"name": "phasegrid_update_task_progress", "description": "更新单个叶任务状态与完成百分比（L1可逆操作）", "inputSchema": map[string]any{"type": "object", "required": []string{"projectId", "taskId", "status"}, "properties": map[string]any{"projectId": map[string]any{"type": "string"}, "taskId": map[string]any{"type": "string"}, "status": map[string]any{"type": "string"}, "progressPct": map[string]any{"type": "integer"}}}},
		{"name": "phasegrid_propose_wbs_plan", "description": "基于目标提示词生成L2沙箱Dry-Run排期提案并返回人类确认链接confirmUrl（不返回confirmToken）", "inputSchema": map[string]any{"type": "object", "required": []string{"projectId", "prompt"}, "properties": map[string]any{"projectId": map[string]any{"type": "string"}, "prompt": map[string]any{"type": "string"}}}},
		{"name": "phasegrid_get_proposal_status", "description": "只读轮询指定AI排期提案是否已由人类在浏览器确认生效", "inputSchema": map[string]any{"type": "object", "required": []string{"projectId", "proposalId"}, "properties": map[string]any{"projectId": map[string]any{"type": "string"}, "proposalId": map[string]any{"type": "string"}}}},
		{"name": "phasegrid_generate_weekly_report", "description": "生成内部详版或甲方物理脱敏版项目里程碑风险周报Markdown", "inputSchema": map[string]any{"type": "object", "required": []string{"projectId"}, "properties": map[string]any{"projectId": map[string]any{"type": "string"}, "audience": map[string]any{"type": "string"}}}},
	}
	return append(base, extraMCPToolDefinitions()...)
}

func parseAndValidateStrictPlan(raw []byte) (*strictPlanPayload, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var p strictPlanPayload
	if err := dec.Decode(&p); err != nil {
		return nil, errs.New("PHG_AI_SCHEMA_VIOLATION", http.StatusUnprocessableEntity, "STRICT_SCHEMA_REJECTED", "AI 排期载荷包含非法绝对日期或未知字段: "+err.Error())
	}
	for _, t := range p.Tasks {
		if t.Priority != "low" && t.Priority != "medium" && t.Priority != "high" && t.Priority != "urgent" {
			return nil, errs.New("PHG_AI_SCHEMA_VIOLATION", http.StatusUnprocessableEntity, "INVALID_PRIORITY_ENUM", "非法优先级枚举（仅允许 low|medium|high|urgent）")
		}
	}
	return &p, nil
}

func synthesizeDeterministicPlan(prompt string) strictPlanPayload {
	low := strings.ToLower(prompt)
	phaseTitle := "AI 规划阶段：核心架构与联调交付"
	leaves := []struct {
		title string
		dur   int
		prio  string
	}{
		{"需求契约冻结与接口边界评审", 4, "high"},
		{"核心领域模型与数据库迁移实现", 6, "urgent"},
		{"前后端交互联调与异常分支覆盖", 6, "high"},
		{"性能基准压测与安全红队回归验收", 4, "urgent"},
	}

	switch {
	case strings.Contains(low, "sso") || strings.Contains(low, "oidc") || strings.Contains(low, "rbac") || strings.Contains(prompt, "权限"):
		phaseTitle = "企业级 SSO 单点登录与细粒度 RBAC 重构阶段"
		leaves = []struct {
			title string
			dur   int
			prio  string
		}{
			{"OIDC PKCE 授权码流与 State 防重放网关实现", 4, "urgent"},
			{"四级空间角色与 API Key 实时权限交集核开发", 6, "urgent"},
			{"WebSocket 活跃协同会话 0ms 瞬时降权与踢出联调", 4, "high"},
			{"跨租户 IDOR 红队渗透测试与灰度切流验收", 4, "high"},
		}
	case strings.Contains(prompt, "等保") || strings.Contains(prompt, "安全") || strings.Contains(prompt, "合规"):
		phaseTitle = "等保三级差距整改与测评闭环阶段"
		leaves = []struct {
			title string
			dur   int
			prio  string
		}{
			{"高危端口收敛、防 SSRF 网关与传输加密加固", 4, "urgent"},
			{"SHA-256 不可变审计哈希链与双因子确认门禁落地", 6, "urgent"},
			{"测评机构预审问题清零与渗透复测签字", 6, "high"},
		}
	case strings.Contains(prompt, "发布") || strings.Contains(prompt, "营销") || strings.Contains(prompt, "活动"):
		phaseTitle = "全渠道新品发布筹备与转化追踪阶段"
		leaves = []struct {
			title string
			dur   int
			prio  string
		}{
			{"核心传播视觉物料与双语着陆页定稿上线", 4, "high"},
			{"种子用户内测邀请与 KOL 测评内容排期预热", 6, "urgent"},
			{"正式直播首发、公域渠道投放与首周转化复盘", 4, "urgent"},
		}
	}

	tasks := make([]strictDraftTask, 0, len(leaves)+1)
	tasks = append(tasks, strictDraftTask{
		TempID:           "tmp_root_1",
		ParentTempID:     "",
		Title:            phaseTitle,
		IsSummary:        true,
		DurationHalfDays: 0,
		Priority:         "high",
	})
	deps := make([]strictDraftDep, 0, len(leaves))
	for i, lf := range leaves {
		tid := fmt.Sprintf("tmp_leaf_%d", i+1)
		tasks = append(tasks, strictDraftTask{
			TempID:           tid,
			ParentTempID:     "tmp_root_1",
			Title:            lf.title,
			IsSummary:        false,
			DurationHalfDays: lf.dur,
			Priority:         lf.prio,
		})
		if i > 0 {
			deps = append(deps, strictDraftDep{
				PredTempID:  fmt.Sprintf("tmp_leaf_%d", i),
				SuccTempID:  tid,
				DepType:     "FS",
				LagHalfDays: 0,
			})
		}
	}
	return strictPlanPayload{Tasks: tasks, Deps: deps}
}

// SanitizeTextForMarkdownReport escapes Markdown link metacharacters & strips control/Bidi chars (D06 v1.1.0).
func SanitizeTextForMarkdownReport(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r < 0x20 || r == 0x7F || (r >= 0x200E && r <= 0x200F) || (r >= 0x202A && r <= 0x202E) || (r >= 0x2066 && r <= 0x2069) {
			continue
		}
		switch r {
		case '\\', '[', ']', '(', ')', '<', '>', '|':
			b.WriteByte('\\')
			b.WriteRune(r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func writeJSONRPCResult(w http.ResponseWriter, reqID any, result any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"jsonrpc": "2.0",
		"id":      reqID,
		"result":  result,
	})
}

func writeJSONRPCError(w http.ResponseWriter, reqID any, code int, message, phgCode string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"jsonrpc": "2.0",
		"id":      reqID,
		"error": map[string]any{
			"code":    code,
			"message": message,
			"data":    map[string]string{"phgCode": phgCode},
		},
	})
}

func randomAIBase62(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	out := make([]byte, n)
	for i := range b {
		out[i] = base62Alpha[int(b[i])%len(base62Alpha)]
	}
	return string(out)
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}
