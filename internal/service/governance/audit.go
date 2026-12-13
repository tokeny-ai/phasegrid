package governance

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/ext"
	"github.com/tokeny-ai/phasegrid/internal/platform/id"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
)

// GenesisPrevHash is the 64-zero SHA-256 genesis anchor for seq_no = 1 (D08 §4.1 & §6.2.2).
const GenesisPrevHash = "0000000000000000000000000000000000000000000000000000000000000000"

// HashFields holds all 15 physical columns included in ComputeEntryHash (D08 §6.2.1).
type HashFields struct {
	ID               string
	SeqNo            int64
	TenantID         string
	ActorID          string
	PrincipalType    string
	KeyID            string
	Action           string
	RiskLevel        string
	TargetType       string
	TargetID         string
	RequestID        string
	ClientIP         string
	CanonicalPayload string
	CreatedAtMs      int64
	PrevHash         string
}

// ComputeEntryHash computes the length-prefixed 15-column SHA-256 digest immune to delimiter collisions (D08 §6.2.1).
func ComputeEntryHash(f HashFields) string {
	preimage := fmt.Sprintf(
		"v1|%s|%d|%s|%d:%s|%s|%s|%s|%s|%d:%s|%d:%s|%d:%s|%d:%s|%d:%s|%d|%s",
		f.ID, f.SeqNo, f.TenantID,
		len(f.ActorID), f.ActorID,
		f.PrincipalType, f.KeyID, f.Action, f.RiskLevel,
		len(f.TargetType), f.TargetType,
		len(f.TargetID), f.TargetID,
		len(f.RequestID), f.RequestID,
		len(f.ClientIP), f.ClientIP,
		len(f.CanonicalPayload), f.CanonicalPayload,
		f.CreatedAtMs, f.PrevHash,
	)
	sum := sha256.Sum256([]byte(preimage))
	return hex.EncodeToString(sum[:])
}

func isSensitiveAuditKey(k string) bool {
	lk := strings.ToLower(strings.TrimSpace(k))
	for _, needle := range []string{"password", "secret", "token", "rawkey", "raw_key", "apikey", "api_key", "authorization", "cookie", "passcode"} {
		if strings.Contains(lk, needle) {
			// Keep harmless metadata keys like tokenyBound, tokenPrefix, keyPrefix, hasPasscode, passwordProtected!
			if lk == "tokenybound" || lk == "tokeny_bound" || lk == "tokenprefix" || lk == "token_prefix" ||
				lk == "keyprefix" || lk == "key_prefix" || lk == "haspasscode" || lk == "has_passcode" ||
				lk == "passwordprotected" || lk == "password_protected" {
				continue
			}
			return true
		}
	}
	return false
}

func redactSensitiveValue(v any) any {
	switch val := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(val))
		for k, sub := range val {
			if isSensitiveAuditKey(k) {
				out[k] = "[REDACTED]"
			} else {
				out[k] = redactSensitiveValue(sub)
			}
		}
		return out
	case []any:
		out := make([]any, len(val))
		for i, sub := range val {
			out[i] = redactSensitiveValue(sub)
		}
		return out
	default:
		return v
	}
}

func writeCanonicalJSON(buf *bytes.Buffer, v any) error {
	switch val := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(val))
		for k := range val {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		buf.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				buf.WriteByte(',')
			}
			kb, _ := json.Marshal(k)
			buf.Write(kb)
			buf.WriteByte(':')
			if err := writeCanonicalJSON(buf, val[k]); err != nil {
				return err
			}
		}
		buf.WriteByte('}')
		return nil
	case []any:
		buf.WriteByte('[')
		for i, item := range val {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := writeCanonicalJSON(buf, item); err != nil {
				return err
			}
		}
		buf.WriteByte(']')
		return nil
	default:
		enc := json.NewEncoder(buf)
		enc.SetEscapeHTML(false)
		rawBytes, err := json.Marshal(val)
		if err != nil {
			return err
		}
		buf.Write(rawBytes)
		return nil
	}
}

// SanitizeAndCanonicalizeJSON normalizes arbitrary payload into compact sorted-key UTF-8 JSON <= 16 KiB with sensitive fields redacted.
func SanitizeAndCanonicalizeJSON(payload any) (string, error) {
	if payload == nil {
		return "{}", nil
	}
	rawBytes, err := json.Marshal(payload)
	if err != nil {
		return "{}", nil
	}
	var generic any
	dec := json.NewDecoder(bytes.NewReader(rawBytes))
	dec.UseNumber()
	if err := dec.Decode(&generic); err != nil {
		return "{}", nil
	}
	redacted := redactSensitiveValue(generic)
	var buf bytes.Buffer
	if err := writeCanonicalJSON(&buf, redacted); err != nil {
		return "{}", nil
	}
	out := buf.String()
	if len(out) > 16384 {
		out = `{"truncated":true}`
	}
	return out, nil
}

// VerifyReport holds the result of VerifyTenantChain (D08 §5.3.3).
type VerifyReport struct {
	Verified        bool   `json:"verified"`
	TenantID        string `json:"tenantId"`
	CheckedCount    int64  `json:"checkedCount"`
	HeadSeqNo       int64  `json:"headSeqNo"`
	HeadEntryHash   string `json:"headEntryHash"`
	BrokenAtSeqNo   int64  `json:"brokenAtSeqNo,omitempty"`
	ViolationReason string `json:"violationReason,omitempty"`
	DurationMs      int64  `json:"durationMs"`
}

// AuditLogItemDTO is a single row returned by GET /api/v1/governance/audit-logs.
type AuditLogItemDTO struct {
	ID            string         `json:"id"`
	SeqNo         int64          `json:"seqNo"`
	ActorID       string         `json:"actorId"`
	PrincipalType string         `json:"principalType"`
	KeyID         string         `json:"keyId"`
	Action        string         `json:"action"`
	RiskLevel     string         `json:"riskLevel"`
	TargetType    string         `json:"targetType"`
	TargetID      string         `json:"targetId"`
	RequestID     string         `json:"requestId"`
	ClientIP      string         `json:"clientIp"`
	Payload       map[string]any `json:"payload"`
	CreatedAtMs   int64          `json:"createdAtMs"`
	PrevHash      string         `json:"prevHash"`
	EntryHash     string         `json:"entryHash"`
}

// AuditQueryParams specifies filters for QueryAuditLogs.
type AuditQueryParams struct {
	BeforeSeqNo int64
	Limit       int
	Action      string
	ActorID     string
	FromMs      int64
	ToMs        int64
}

// AuditQueryResult is the response payload of GET /api/v1/governance/audit-logs.
type AuditQueryResult struct {
	Items             []AuditLogItemDTO `json:"items"`
	NextBeforeSeqNo   int64             `json:"nextBeforeSeqNo"`
	HasMore           bool              `json:"hasMore"`
	LookbackLimitDays int               `json:"lookbackLimitDays"`
	ClampedFromMs     int64             `json:"clampedFromMs,omitempty"`
}

// AuditService implements ext.AuditLogger and streaming verification (D08 §6.2).
type AuditService struct {
	db      *db.DBBundle
	idGen   *id.Generator
	sink    ext.AuditLogSink
	metrics *MetricsRegistry
	nowFunc func() int64
}

// NewAuditService constructs an AuditService.
func NewAuditService(bundle *db.DBBundle, idGen *id.Generator, sink ext.AuditLogSink, metrics *MetricsRegistry, nowFunc func() int64) *AuditService {
	if idGen == nil {
		idGen = id.DefaultGenerator
	}
	if nowFunc == nil {
		nowFunc = func() int64 { return time.Now().UTC().UnixMilli() }
	}
	return &AuditService{
		db:      bundle,
		idGen:   idGen,
		sink:    sink,
		metrics: metrics,
		nowFunc: nowFunc,
	}
}

// AppendInTx appends a tamper-evident hash-chained record inside the active write transaction tx.
func (s *AuditService) AppendInTx(ctx context.Context, tx db.Tx, in ext.AuditEntry) (*ext.AuditRecord, error) {
	if tx == nil {
		if ctxTx, ok := db.TxFromContext(ctx); ok {
			tx = ctxTx
		} else {
			return nil, errors.New("governance: AppendInTx requires active non-nil db.Tx")
		}
	}
	if strings.TrimSpace(in.TenantID) == "" {
		return nil, errors.New("governance: AppendInTx missing tenantId")
	}

	if s.db != nil {
		switch s.db.Driver() {
		case "postgres":
			if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext(?))`, in.TenantID); err != nil {
				return nil, err
			}
		case "mysql":
			var lockedTenantID string
			if err := tx.QueryRowContext(ctx, `SELECT id FROM phg_tenants WHERE id = ? FOR UPDATE`, in.TenantID).Scan(&lockedTenantID); err != nil && !errors.Is(err, db.ErrNoRows) {
				return nil, fmt.Errorf("governance: acquire mysql tenant audit lock %s: %w", in.TenantID, err)
			}
		}
	}

	var lastSeq int64
	var lastHash string
	err := tx.QueryRowContext(ctx,
		`SELECT seq_no, entry_hash FROM phg_audit_logs WHERE tenant_id = ? ORDER BY seq_no DESC LIMIT 1`,
		in.TenantID,
	).Scan(&lastSeq, &lastHash)
	if errors.Is(err, db.ErrNoRows) {
		lastSeq = 0
		lastHash = GenesisPrevHash
	} else if err != nil {
		return nil, err
	}

	nowMs := in.CreatedAtMs
	if nowMs <= 0 {
		nowMs = s.nowFunc()
	}
	principalType := in.PrincipalType
	if principalType == "" {
		principalType = reqctx.PrincipalSystem
	}
	riskLevel := in.RiskLevel
	if riskLevel == "" {
		riskLevel = "L2"
	}
	actorID := in.ActorID
	if actorID == "" {
		actorID = "system"
	}
	reqID := in.RequestID
	if reqID == "" {
		reqID = "req_internal"
	}
	targetType := in.TargetType
	if targetType == "" {
		targetType = "resource"
	}
	targetID := in.TargetID
	if targetID == "" {
		targetID = in.TenantID
	}

	canonicalPayload, err := SanitizeAndCanonicalizeJSON(in.Payload)
	if err != nil {
		return nil, err
	}
	audID, err := s.idGen.New(id.PrefixAuditLog)
	if err != nil {
		return nil, err
	}
	nextSeq := lastSeq + 1
	entryHash := ComputeEntryHash(HashFields{
		ID:               audID,
		SeqNo:            nextSeq,
		TenantID:         in.TenantID,
		ActorID:          actorID,
		PrincipalType:    principalType,
		KeyID:            in.KeyID,
		Action:           in.Action,
		RiskLevel:        riskLevel,
		TargetType:       targetType,
		TargetID:         targetID,
		RequestID:        reqID,
		ClientIP:         in.ClientIP,
		CanonicalPayload: canonicalPayload,
		CreatedAtMs:      nowMs,
		PrevHash:         lastHash,
	})

	_, err = tx.ExecContext(ctx, `
		INSERT INTO phg_audit_logs (
			id, tenant_id, seq_no, actor_id, principal_type, key_id,
			action, risk_level, target_type, target_id, request_id,
			client_ip, payload_json, created_at_ms, prev_hash, entry_hash
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		audID, in.TenantID, nextSeq, actorID, principalType, in.KeyID,
		in.Action, riskLevel, targetType, targetID, reqID,
		in.ClientIP, canonicalPayload, nowMs, lastHash, entryHash,
	)
	if err != nil {
		return nil, err
	}

	if s.metrics != nil {
		s.metrics.AuditEntriesAppended.Add(1)
	}
	rec := &ext.AuditRecord{
		ID:            audID,
		TenantID:      in.TenantID,
		SeqNo:         nextSeq,
		ActorID:       actorID,
		PrincipalType: principalType,
		KeyID:         in.KeyID,
		Action:        in.Action,
		RiskLevel:     riskLevel,
		TargetType:    targetType,
		TargetID:      targetID,
		RequestID:     reqID,
		ClientIP:      in.ClientIP,
		PayloadJSON:   canonicalPayload,
		CreatedAtMs:   nowMs,
		PrevHash:      lastHash,
		EntryHash:     entryHash,
	}
	if s.sink != nil {
		go s.sink.OnAuditCommitted(*rec)
	}
	return rec, nil
}

// VerifyTenantChain streams all audit rows for tenantID in 1,000-row batches and verifies seq_no continuity, prev_hash, and 15-column entry_hash.
func (s *AuditService) VerifyTenantChain(ctx context.Context, tenantID string) (*VerifyReport, error) {
	if strings.TrimSpace(tenantID) == "" {
		return nil, errs.New("PHG_AUTH_UNAUTHORIZED", http.StatusUnauthorized, "MISSING_TENANT_SCOPE", "缺少租户上下文")
	}
	startMs := time.Now().UTC().UnixMilli()
	const batchSize = 1000
	var expectedSeq int64 = 1
	expectedPrev := GenesisPrevHash
	var cursorSeq int64 = 0
	var headHash string

	for {
		rows, err := s.db.QueryContext(ctx, `
			SELECT id, seq_no, actor_id, principal_type, key_id, action, risk_level,
			       target_type, target_id, request_id, client_ip, payload_json,
			       created_at_ms, prev_hash, entry_hash
			FROM phg_audit_logs
			WHERE tenant_id = ? AND seq_no > ?
			ORDER BY seq_no ASC
			LIMIT ?`, tenantID, cursorSeq, batchSize)
		if err != nil {
			return nil, err
		}

		fetched := 0
		for rows.Next() {
			fetched++
			var f HashFields
			var entryH string
			f.TenantID = tenantID
			if err := rows.Scan(
				&f.ID, &f.SeqNo, &f.ActorID, &f.PrincipalType, &f.KeyID, &f.Action, &f.RiskLevel,
				&f.TargetType, &f.TargetID, &f.RequestID, &f.ClientIP, &f.CanonicalPayload,
				&f.CreatedAtMs, &f.PrevHash, &entryH,
			); err != nil {
				_ = rows.Close()
				return nil, err
			}
			if f.SeqNo != expectedSeq {
				_ = rows.Close()
				if s.metrics != nil {
					s.metrics.AuditVerifyFailures.Add(1)
				}
				return &VerifyReport{
					Verified:        false,
					TenantID:        tenantID,
					CheckedCount:    expectedSeq - 1,
					BrokenAtSeqNo:   expectedSeq,
					ViolationReason: "SEQ_NO_GAP_DETECTED",
					DurationMs:      max(0, time.Now().UTC().UnixMilli()-startMs),
				}, nil
			}
			if f.PrevHash != expectedPrev {
				_ = rows.Close()
				if s.metrics != nil {
					s.metrics.AuditVerifyFailures.Add(1)
				}
				return &VerifyReport{
					Verified:        false,
					TenantID:        tenantID,
					CheckedCount:    expectedSeq - 1,
					BrokenAtSeqNo:   f.SeqNo,
					ViolationReason: "PREV_HASH_MISMATCH",
					DurationMs:      max(0, time.Now().UTC().UnixMilli()-startMs),
				}, nil
			}
			if ComputeEntryHash(f) != entryH {
				_ = rows.Close()
				if s.metrics != nil {
					s.metrics.AuditVerifyFailures.Add(1)
				}
				return &VerifyReport{
					Verified:        false,
					TenantID:        tenantID,
					CheckedCount:    expectedSeq - 1,
					BrokenAtSeqNo:   f.SeqNo,
					ViolationReason: "ENTRY_HASH_TAMPERED",
					DurationMs:      max(0, time.Now().UTC().UnixMilli()-startMs),
				}, nil
			}
			expectedSeq++
			expectedPrev = entryH
			cursorSeq = f.SeqNo
			headHash = entryH
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		_ = rows.Close()
		if fetched < batchSize {
			break
		}
	}

	return &VerifyReport{
		Verified:      true,
		TenantID:      tenantID,
		CheckedCount:  expectedSeq - 1,
		HeadSeqNo:     cursorSeq,
		HeadEntryHash: headHash,
		DurationMs:    max(0, time.Now().UTC().UnixMilli()-startMs),
	}, nil
}

// QueryAuditLogs returns paginated tenant audit records clamped to the plan's lookback window (D08 §5.3.2 & T-04).
func (s *AuditService) QueryAuditLogs(ctx context.Context, tenantID string, lookbackDays int, p AuditQueryParams) (*AuditQueryResult, error) {
	limit := p.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 100 {
		limit = 100
	}

	fromMs := p.FromMs
	var clampedFromMs int64
	if lookbackDays > 0 {
		minAllowedMs := s.nowFunc() - int64(lookbackDays)*86400*1000
		if fromMs < minAllowedMs {
			fromMs = minAllowedMs
			clampedFromMs = minAllowedMs
		}
	}

	query := `
		SELECT id, seq_no, actor_id, principal_type, key_id, action, risk_level,
		       target_type, target_id, request_id, client_ip, payload_json,
		       created_at_ms, prev_hash, entry_hash
		FROM phg_audit_logs
		WHERE tenant_id = ?`
	args := []any{tenantID}

	if p.BeforeSeqNo > 0 {
		query += ` AND seq_no < ?`
		args = append(args, p.BeforeSeqNo)
	}
	if fromMs > 0 {
		query += ` AND created_at_ms >= ?`
		args = append(args, fromMs)
	}
	if p.ToMs > 0 {
		query += ` AND created_at_ms <= ?`
		args = append(args, p.ToMs)
	}
	if act := strings.TrimSpace(p.Action); act != "" {
		query += ` AND LOWER(action) LIKE ?`
		args = append(args, "%"+strings.ToLower(act)+"%")
	}
	if p.ActorID != "" {
		query += ` AND actor_id = ?`
		args = append(args, p.ActorID)
	}
	query += ` ORDER BY seq_no DESC LIMIT ?`
	args = append(args, limit+1)

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	items := make([]AuditLogItemDTO, 0, limit)
	hasMore := false
	for rows.Next() {
		var item AuditLogItemDTO
		var payloadJSON string
		if err := rows.Scan(
			&item.ID, &item.SeqNo, &item.ActorID, &item.PrincipalType, &item.KeyID,
			&item.Action, &item.RiskLevel, &item.TargetType, &item.TargetID,
			&item.RequestID, &item.ClientIP, &payloadJSON,
			&item.CreatedAtMs, &item.PrevHash, &item.EntryHash,
		); err != nil {
			return nil, err
		}
		if len(items) == limit {
			hasMore = true
			break
		}
		item.Payload = make(map[string]any)
		_ = json.Unmarshal([]byte(payloadJSON), &item.Payload)
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	var nextBefore int64
	if len(items) > 0 {
		nextBefore = items[len(items)-1].SeqNo
	}
	return &AuditQueryResult{
		Items:             items,
		NextBeforeSeqNo:   nextBefore,
		HasMore:           hasMore,
		LookbackLimitDays: lookbackDays,
		ClampedFromMs:     clampedFromMs,
	}, nil
}
