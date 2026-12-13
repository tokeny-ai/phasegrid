package interop

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tokeny-ai/phasegrid/internal/domain/cpm"
	"github.com/tokeny-ai/phasegrid/internal/domain/project"
	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/events"
	"github.com/tokeny-ai/phasegrid/internal/platform/ext"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
)

// Size and safety limits for Excel (.xlsx) and MS Project XML (MSPDI) interop.
const (
	MaxXLSXUploadBytes       = 16 * 1024 * 1024 // 16 MiB compressed upload ceiling
	MaxXLSXUncompressedBytes = 32 * 1024 * 1024 // 32 MiB zip-bomb decompression ceiling
	MaxXLSXZipEntries        = 500              // Guard against zip entry explosion
	MaxMSPDIImportBytes      = 20 * 1024 * 1024 // 20 MiB MSPDI XML upload ceiling
	MaxImportRows            = 5000             // Hard row/task cap per import
	MaxCellBytes             = 4096             // Per-cell byte ceiling
	ConfirmThreshold         = 3                // L2 confirm token threshold (> 3 mutations)
)

// Domain error codes for the interop module.
const (
	CodeInvalidXLSX      = "PHG_INTEROP_INVALID_XLSX"
	CodeInvalidMSPDI     = "PHG_INTEROP_INVALID_MSPDI"
	CodeMPPUnsupported   = "PHG_INTEROP_MPP_UNSUPPORTED"
	CodeFileTooLarge     = "PHG_INTEROP_FILE_TOO_LARGE"
	CodeRowLimitExceeded = "PHG_INTEROP_ROW_LIMIT_EXCEEDED"
	CodeImportConflicts  = "PHG_INTEROP_CONFLICTS"
	CodeZipBombDetected  = "PHG_INTEROP_ZIP_BOMB"
)

// MPPGuidanceMessage is returned whenever a user uploads a proprietary binary .mpp file.
const MPPGuidanceMessage = "MS Project 专有二进制 .mpp 格式暂不支持直接解析，请在 MS Project 中点击「文件 → 另存为 → XML 格式 (*.xml)」后再上传导入"

// Deps wires optional platform seams into the interop service.
type Deps struct {
	DB              *db.DBBundle
	Project         project.Service
	ConfirmVerifier ext.ConfirmTokenVerifier
	Audit           ext.AuditLogger
	Events          *events.Bus
	NowFunc         func() int64
}

// Service provides pure-stdlib Excel (.xlsx) and MS Project XML (MSPDI) import/export.
type Service struct {
	db              *db.DBBundle
	projectSvc      project.Service
	confirmVerifier ext.ConfirmTokenVerifier
	audit           ext.AuditLogger
	events          *events.Bus
	nowFunc         func() int64
}

// NewService constructs an interop Service with safe defaults for optional seams.
func NewService(deps Deps) *Service {
	nf := deps.NowFunc
	if nf == nil {
		nf = func() int64 { return time.Now().UTC().UnixMilli() }
	}
	return &Service{
		db:              deps.DB,
		projectSvc:      deps.Project,
		confirmVerifier: deps.ConfirmVerifier,
		audit:           deps.Audit,
		events:          deps.Events,
		nowFunc:         nf,
	}
}

// MemberInfo holds workspace member metadata used for resource exports and assignee matching.
type MemberInfo struct {
	UserID      string
	DisplayName string
	Email       string
	Role        string
}

// ProjectExportBundle is the normalized, authorization-checked snapshot used by both XLSX and MSPDI writers.
type ProjectExportBundle struct {
	Project        project.ProjectDTO
	Settings       project.SnapshotProjectSettings
	Calendar       *cpm.BitsetCalendar
	Tasks          []*project.Task
	WBSCodes       []string
	Milestones     []project.Milestone
	Deps           []cpm.DependencyEdge
	Members        []MemberInfo
	MemberByID     map[string]MemberInfo
	BaselineRanges map[string][2]int
	AllowSensitive bool
}

// CustomColInfo exposes project WBS custom column metadata to the Excel import mapper UI.
type CustomColInfo struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Type  string `json:"type"`
}

// XLSXInspectResult is returned by POST /import/xlsx/inspect to drive interactive field mapping.
type XLSXInspectResult struct {
	Sheets           []string          `json:"sheets"`
	SelectedSheet    string            `json:"selectedSheet"`
	Headers          []string          `json:"headers"`
	SampleRows       [][]string        `json:"sampleRows"`
	TotalRows        int               `json:"totalRows"`
	SuggestedMapping map[string]string `json:"suggestedMapping"`
	CustomColumns    []CustomColInfo   `json:"customColumns,omitempty"`
}

// ImportPreviewItem summarizes one row/task in the dry-run diff preview table.
type ImportPreviewItem struct {
	RowNumber      int      `json:"rowNumber"`
	WBSCode        string   `json:"wbsCode"`
	Title          string   `json:"title"`
	Action         string   `json:"action"` // add | update | unchanged | conflict
	MatchedTaskID  string   `json:"matchedTaskId,omitempty"`
	ChangedFields  []string `json:"changedFields,omitempty"`
	ConflictReason string   `json:"conflictReason,omitempty"`
	ItemType       string   `json:"itemType,omitempty"`
	Status         string   `json:"status,omitempty"`
	Priority       string   `json:"priority,omitempty"`
	DurationDays   float64  `json:"durationDays"`
	StartDate      string   `json:"startDate,omitempty"`
	Predecessors   string   `json:"predecessors,omitempty"`
	IsMilestone    bool     `json:"isMilestone,omitempty"`
}

// ImportResult is returned by both dry-run previews and committed imports for XLSX and MSPDI.
type ImportResult struct {
	DryRun            bool                `json:"dryRun"`
	Format            string              `json:"format"` // xlsx | mspdi
	AddedCount        int                 `json:"addedCount"`
	UpdatedCount      int                 `json:"updatedCount"`
	UnchangedCount    int                 `json:"unchangedCount"`
	ConflictCount     int                 `json:"conflictCount"`
	DepCount          int                 `json:"depCount"`
	MilestoneCount    int                 `json:"milestoneCount"`
	NewRev            int64               `json:"newRev,omitempty"`
	ProjectStartSlot  int                 `json:"projectStartSlot,omitempty"`
	ProjectEndSlot    int                 `json:"projectEndSlot,omitempty"`
	CriticalTaskCount int                 `json:"criticalTaskCount,omitempty"`
	ConfirmRequired   bool                `json:"confirmRequired"`
	ConfirmAction     string              `json:"confirmAction,omitempty"`
	ParamsHash        string              `json:"paramsHash"`
	Warnings          []string            `json:"warnings,omitempty"`
	PreviewItems      []ImportPreviewItem `json:"previewItems"`
	// Calendar and Baseline are MS Project only: what the import does to the work calendar and baselines.
	Calendar *ImportCalendarPreview `json:"calendar,omitempty"`
	Baseline *ImportBaselinePreview `json:"baseline,omitempty"`
}

// loadExportBundle loads the project aggregate, workspace member directory, and active baseline ranges.
// Caller must already have authorized project access with the required scope.
func (s *Service) loadExportBundle(ctx context.Context, rc reqctx.RequestContext, projectID string, role string) (*ProjectExportBundle, error) {
	if s.projectSvc == nil {
		return nil, errs.New("PHG_INTEROP_UNAVAILABLE", http.StatusServiceUnavailable, "PROJECT_SERVICE_MISSING", "项目服务暂不可用")
	}
	agg, err := s.projectSvc.LoadRoomAggregate(ctx, rc.TenantID, projectID)
	if err != nil {
		return nil, err
	}
	taskPtrs := make([]*project.Task, len(agg.Tasks))
	for i := range agg.Tasks {
		t := agg.Tasks[i]
		taskPtrs[i] = &t
	}
	ordered := project.SortTasksPreOrderWBS(taskPtrs)
	wbsCodes := project.ComputeWBSCodes(ordered)
	settings := project.ProjectSettingsWhitelist(agg.Project.SettingsJSON)

	// Restrict raw PII emails (<EmailAddress>) to human owner/admin/manager sessions only (P2-4).
	allowSensitive := !rc.IsKeyOrAgent() && (role == "owner" || role == "admin" || role == "manager")

	members, memberByID := s.loadWorkspaceMembers(ctx, rc.TenantID, agg.Project.WorkspaceID)
	baselineRanges := s.loadActiveBaselineRanges(ctx, rc.TenantID, projectID, agg.Project.ActiveBaselineID)

	return &ProjectExportBundle{
		Project:        agg.Project,
		Settings:       settings,
		Calendar:       agg.Calendar,
		Tasks:          ordered,
		WBSCodes:       wbsCodes,
		Milestones:     agg.Milestones,
		Deps:           agg.Deps,
		Members:        members,
		MemberByID:     memberByID,
		BaselineRanges: baselineRanges,
		AllowSensitive: allowSensitive,
	}, nil
}

func (s *Service) loadWorkspaceMembers(ctx context.Context, tenantID, workspaceID string) ([]MemberInfo, map[string]MemberInfo) {
	memberByID := make(map[string]MemberInfo)
	if s.db == nil || tenantID == "" || workspaceID == "" {
		return nil, memberByID
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT u.id, u.display_name, u.email, wm.role
		FROM phg_workspace_members wm
		JOIN phg_users u ON u.id = wm.user_id AND u.tenant_id = wm.tenant_id
		WHERE wm.tenant_id = ? AND wm.workspace_id = ? AND u.status = 'active'
		ORDER BY u.display_name ASC`, tenantID, workspaceID)
	if err != nil {
		return nil, memberByID
	}
	defer func() { _ = rows.Close() }()

	var list []MemberInfo
	for rows.Next() {
		var m MemberInfo
		if err := rows.Scan(&m.UserID, &m.DisplayName, &m.Email, &m.Role); err != nil {
			continue
		}
		list = append(list, m)
		memberByID[m.UserID] = m
	}
	return list, memberByID
}

func (s *Service) loadActiveBaselineRanges(ctx context.Context, tenantID, projectID string, activeBaselineID *string) map[string][2]int {
	if s.db == nil || activeBaselineID == nil || strings.TrimSpace(*activeBaselineID) == "" {
		return nil
	}
	var snapJSON string
	err := s.db.QueryRowContext(ctx,
		`SELECT snapshot_json FROM phg_baselines WHERE tenant_id = ? AND project_id = ? AND id = ?`,
		tenantID, projectID, *activeBaselineID).Scan(&snapJSON)
	if err != nil || snapJSON == "" {
		return nil
	}
	return project.ParseBaselineTaskRanges(snapJSON)
}

// ============================================================================
// Shared Sanitization, Formatting, and Parsing Helpers
// ============================================================================

// SanitizeFormulaCell defends against OWASP Excel/CSV Formula Injection (DDE / formula execution)
// by prepending "'" whenever the first byte or first non-whitespace byte is in {=, +, -, @, \t, \r, \n, |}.
func SanitizeFormulaCell(raw string) string {
	clean := StripInvalidXMLChars(raw)
	if clean == "" {
		return ""
	}
	if isFormulaTriggerByte(clean[0]) {
		return "'" + clean
	}
	trimmed := strings.TrimLeft(clean, " ")
	if len(trimmed) > 0 && isFormulaTriggerByte(trimmed[0]) {
		return "'" + clean
	}
	return clean
}

// UnescapeFormulaCell strips a single leading OWASP quote if followed by a formula trigger byte,
// keeping round-tripped titles/values identical to the original domain text.
func UnescapeFormulaCell(raw string) string {
	if len(raw) >= 2 && raw[0] == '\'' {
		rest := strings.TrimLeft(raw[1:], " ")
		if len(rest) > 0 && isFormulaTriggerByte(rest[0]) {
			return raw[1:]
		}
	}
	return raw
}

func isFormulaTriggerByte(b byte) bool {
	switch b {
	case '=', '+', '-', '@', '\t', '\r', '\n', '|':
		return true
	default:
		return false
	}
}

// StripInvalidXMLChars removes characters illegal in XML 1.0 so Excel/WPS/MS Project never flag corruption.
func StripInvalidXMLChars(s string) string {
	if s == "" {
		return ""
	}
	needsClean := false
	for _, r := range s {
		if !isValidXML10Rune(r) {
			needsClean = true
			break
		}
	}
	if !needsClean {
		return s
	}
	var sb strings.Builder
	sb.Grow(len(s))
	for _, r := range s {
		if isValidXML10Rune(r) {
			sb.WriteRune(r)
		}
	}
	return sb.String()
}

func isValidXML10Rune(r rune) bool {
	return r == 0x09 || r == 0x0A || r == 0x0D ||
		(r >= 0x20 && r <= 0xD7FF) ||
		(r >= 0xE000 && r <= 0xFFFD) ||
		(r >= 0x10000 && r <= 0x10FFFF)
}

// SafeDownloadSlug builds an ASCII-safe filename prefix from a project code or ID.
func SafeDownloadSlug(code, fallbackID string) string {
	src := strings.TrimSpace(code)
	if src == "" {
		src = strings.TrimSpace(fallbackID)
	}
	var sb strings.Builder
	for _, r := range src {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			sb.WriteRune(r)
		}
	}
	res := sb.String()
	if res == "" {
		return "phasegrid"
	}
	if len(res) > 32 {
		res = res[:32]
	}
	return res
}

func formatStartSlotDate(slot int) string {
	if slot < 0 {
		return ""
	}
	iso, half := cpm.SlotToISODate(slot)
	if half == "PM" {
		return iso + " PM"
	}
	return iso
}

func formatEndSlotInclusiveDate(startSlot, endSlot int) string {
	if endSlot <= startSlot {
		if startSlot < 0 {
			return ""
		}
		iso, _ := cpm.SlotToISODate(startSlot)
		return iso
	}
	eff := endSlot - 1
	if eff < 0 {
		eff = 0
	}
	iso, _ := cpm.SlotToISODate(eff)
	return iso
}

func formatMilestoneSlotDate(slot int) string {
	if slot <= 0 {
		iso, _ := cpm.SlotToISODate(0)
		return iso
	}
	iso, _ := cpm.SlotToISODate(slot - 1)
	return iso
}

func formatOptionalSlotDate(slot *int) string {
	if slot == nil || *slot < 0 {
		return ""
	}
	iso, _ := cpm.SlotToISODate(*slot)
	return iso
}

func formatHalfDaysNumber(halfDays int) float64 {
	if halfDays <= 0 {
		return 0
	}
	return float64(halfDays) / 2.0
}

func formatHalfDaysCompact(halfDays int) string {
	if halfDays == 0 {
		return "0"
	}
	neg := halfDays < 0
	if neg {
		halfDays = -halfDays
	}
	var s string
	if halfDays%2 == 0 {
		s = strconv.Itoa(halfDays / 2)
	} else {
		s = strconv.Itoa(halfDays/2) + ".5"
	}
	if neg {
		return "-" + s
	}
	return s
}

func itemTypeLabelZH(it string) string {
	switch it {
	case project.ItemTypeRequirement:
		return "需求"
	case project.ItemTypeBug:
		return "缺陷"
	case project.ItemTypeSubtask:
		return "子任务"
	default:
		return "任务"
	}
}

func parseItemType(raw string) (string, bool) {
	s := strings.ToLower(strings.TrimSpace(UnescapeFormulaCell(raw)))
	if s == "" {
		return project.ItemTypeTask, true
	}
	switch s {
	case "task", "任务":
		return project.ItemTypeTask, true
	case "requirement", "req", "需求", "故事", "story":
		return project.ItemTypeRequirement, true
	case "bug", "defect", "缺陷", "问题":
		return project.ItemTypeBug, true
	case "subtask", "sub-task", "子任务":
		return project.ItemTypeSubtask, true
	default:
		return "", false
	}
}

func statusLabelZH(st string) string {
	switch st {
	case project.StatusBacklog:
		return "待规划"
	case project.StatusTodo:
		return "待开始"
	case project.StatusInProgress:
		return "进行中"
	case project.StatusBlocked:
		return "受阻挂起"
	case project.StatusInReview:
		return "待验收"
	case project.StatusDone:
		return "已完成"
	case project.StatusCancelled:
		return "已取消"
	default:
		return "待开始"
	}
}

func parseStatus(raw string) (string, bool) {
	s := strings.ToLower(strings.TrimSpace(UnescapeFormulaCell(raw)))
	if s == "" {
		return project.StatusTodo, true
	}
	switch s {
	case "backlog", "待规划", "未规划":
		return project.StatusBacklog, true
	case "todo", "to_do", "not_started", "待开始", "未开始", "待办":
		return project.StatusTodo, true
	case "in_progress", "inprogress", "doing", "进行中", "推进中":
		return project.StatusInProgress, true
	case "blocked", "受阻", "受阻挂起", "阻塞", "挂起":
		return project.StatusBlocked, true
	case "in_review", "inreview", "review", "待验收", "验收中", "待评审":
		return project.StatusInReview, true
	case "done", "completed", "complete", "finished", "已完成", "完成", "已完工":
		return project.StatusDone, true
	case "cancelled", "canceled", "已取消", "取消":
		return project.StatusCancelled, true
	default:
		return "", false
	}
}

func priorityLabelZH(p string) string {
	switch p {
	case project.PriorityUrgent:
		return "紧急"
	case project.PriorityHigh:
		return "高优"
	case project.PriorityLow:
		return "较低"
	default:
		return "常规"
	}
}

func parsePriority(raw string) (string, bool) {
	s := strings.ToLower(strings.TrimSpace(UnescapeFormulaCell(raw)))
	if s == "" {
		return project.PriorityMedium, true
	}
	switch s {
	case "low", "p3", "p3 较低", "低", "较低":
		return project.PriorityLow, true
	case "medium", "normal", "mid", "p2", "p2 常规", "中", "常规", "普通":
		return project.PriorityMedium, true
	case "high", "p1", "p1 高优", "高", "高优":
		return project.PriorityHigh, true
	case "urgent", "critical", "p0", "p0 紧急", "紧急", "最高":
		return project.PriorityUrgent, true
	default:
		return "", false
	}
}

func milestoneStatusLabelZH(st string) string {
	switch st {
	case project.MilestoneAchieved:
		return "已达成"
	case project.MilestoneAtRisk:
		return "有风险"
	case project.MilestoneOverdue:
		return "已逾期"
	default:
		return "即将到来"
	}
}

func workspaceRoleLabelZH(role string) string {
	switch role {
	case "owner":
		return "所有者"
	case "admin":
		return "管理员"
	case "member":
		return "成员"
	case "viewer":
		return "只读"
	default:
		return role
	}
}

// formatPredecessorsDisplay formats predecessor edges for Excel (e.g. "2FS+1, 3SS").
func formatPredecessorsDisplay(taskID string, deps []cpm.DependencyEdge, wbsByTaskID map[string]string) string {
	var parts []string
	for _, d := range deps {
		if d.SuccTaskID != taskID {
			continue
		}
		predWBS := wbsByTaskID[d.PredTaskID]
		if predWBS == "" {
			continue
		}
		var sb strings.Builder
		sb.WriteString(predWBS)
		sb.WriteString(string(d.Type))
		if d.LagHalfDays > 0 {
			sb.WriteByte('+')
			sb.WriteString(formatHalfDaysCompact(d.LagHalfDays))
		} else if d.LagHalfDays < 0 {
			sb.WriteString(formatHalfDaysCompact(d.LagHalfDays))
		}
		parts = append(parts, sb.String())
	}
	return strings.Join(parts, ", ")
}

type parsedPredSpec struct {
	predRef     string // WBS code or task ID
	depType     cpm.DepType
	lagHalfDays int
}

var predTokenRe = regexp.MustCompile(`^([0-9]+(?:\.[0-9]+)*)(FS|SS|FF|SF)?([+-][0-9]+(?:\.[0-9]+)?[dD天]?)?$`)

func parsePredecessorsString(raw string) ([]parsedPredSpec, error) {
	s := strings.TrimSpace(UnescapeFormulaCell(raw))
	if s == "" {
		return nil, nil
	}
	// Accept English/Chinese comma and semicolon delimiters.
	s = strings.ReplaceAll(s, "，", ",")
	s = strings.ReplaceAll(s, "；", ";")
	tokens := strings.FieldsFunc(s, func(r rune) bool {
		return r == ',' || r == ';'
	})
	out := make([]parsedPredSpec, 0, len(tokens))
	for _, tok := range tokens {
		tok = strings.TrimSpace(tok)
		if tok == "" {
			continue
		}
		m := predTokenRe.FindStringSubmatch(strings.ToUpper(tok))
		if m == nil {
			return nil, fmt.Errorf("无法解析前置依赖表达式「%s」（示例：2FS+1, 3SS）", tok)
		}
		dt := cpm.DepFS
		if m[2] != "" {
			dt = cpm.DepType(m[2])
		}
		lag := 0
		if m[3] != "" {
			lagStr := m[3]
			sign := 1
			if lagStr[0] == '-' {
				sign = -1
			}
			magStr := strings.TrimRight(lagStr[1:], "dD天")
			halfMag, err := parseHalfDaysDuration(magStr)
			if err != nil {
				return nil, fmt.Errorf("前置依赖「%s」滞后天数不合法", tok)
			}
			lag = sign * halfMag
		}
		if lag < -730 || lag > 730 {
			return nil, fmt.Errorf("前置依赖「%s」滞后天数超出允许范围", tok)
		}
		out = append(out, parsedPredSpec{
			predRef:     m[1],
			depType:     dt,
			lagHalfDays: lag,
		})
	}
	return out, nil
}

// parseHalfDaysDuration parses a numeric day count ("2", "1.5", "3天", "2d") into half-day slots.
func parseHalfDaysDuration(raw string) (int, error) {
	s := strings.TrimSpace(UnescapeFormulaCell(raw))
	if s == "" {
		return 2, nil // Default 1 working day
	}
	s = strings.TrimRight(s, "dD天日 ")
	s = strings.TrimSpace(s)
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, fmt.Errorf("工期「%s」不是合法数字", raw)
	}
	if v < 0 || v > 730 {
		return 0, fmt.Errorf("工期「%s」须在 0..730 天之间", raw)
	}
	halfDays := int(math.Round(v * 2.0))
	if math.Abs(float64(halfDays)-v*2.0) > 1e-3 {
		return 0, fmt.Errorf("工期「%s」须为 0.5 天的整数倍", raw)
	}
	return halfDays, nil
}

// parseFlexibleDateToSlot parses YYYY-MM-DD[ AM|PM], YYYY/MM/DD, ISO8601 datetime, or Excel serial dates.
func parseFlexibleDateToSlot(raw string, date1904 bool) (int, error) {
	s := strings.TrimSpace(UnescapeFormulaCell(raw))
	if s == "" {
		return -1, nil
	}
	// Handle Excel numeric date serial (e.g. 46082 or 46082.5).
	if f, err := strconv.ParseFloat(s, 64); err == nil && f >= 20000 && f <= 80000 {
		iso, half := excelSerialToISODate(f, date1904)
		return cpm.ISODateToSlot(iso, half)
	}
	// Handle ISO8601 datetime (YYYY-MM-DDTHH:MM:SS...).
	if len(s) >= 16 && (s[10] == 'T' || s[10] == ' ') && strings.Contains(s[11:], ":") {
		datePart := strings.ReplaceAll(s[:10], "/", "-")
		hourStr := s[11:13]
		hour, hErr := strconv.Atoi(hourStr)
		half := "AM"
		if hErr == nil && hour >= 12 {
			half = "PM"
		}
		return cpm.ISODateToSlot(datePart, half)
	}
	fields := strings.Fields(s)
	datePart := strings.ReplaceAll(fields[0], "/", "-")
	// Normalize single-digit month/day like 2026-3-5.
	parts := strings.Split(datePart, "-")
	if len(parts) == 3 {
		y, errY := strconv.Atoi(parts[0])
		m, errM := strconv.Atoi(parts[1])
		d, errD := strconv.Atoi(parts[2])
		if errY == nil && errM == nil && errD == nil {
			datePart = fmt.Sprintf("%04d-%02d-%02d", y, m, d)
		}
	}
	half := "AM"
	if len(fields) >= 2 {
		h := strings.ToUpper(fields[1])
		if h == "PM" || h == "下午" {
			half = "PM"
		}
	}
	return cpm.ISODateToSlot(datePart, half)
}

// excelSerialToISODate converts an Excel serial number (1900 epoch with Lotus 1-2-3 leap bug or 1904 epoch) to ISO date + half.
func excelSerialToISODate(serial float64, date1904 bool) (string, string) {
	whole := int(math.Floor(serial))
	frac := serial - float64(whole)
	var base time.Time
	if date1904 {
		base = time.Date(1904, 1, 1, 0, 0, 0, 0, time.UTC)
	} else {
		// Excel serial 1 = 1900-01-01; serial 60 is fictitious 1900-02-29, so >= 61 uses 1899-12-30 base.
		if whole <= 60 {
			base = time.Date(1899, 12, 31, 0, 0, 0, 0, time.UTC)
		} else {
			base = time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC)
		}
	}
	t := base.AddDate(0, 0, whole)
	half := "AM"
	if frac >= 0.5 {
		half = "PM"
	}
	return t.Format("2006-01-02"), half
}

func computeParamsHash(parts ...[]byte) string {
	h := sha256.New()
	for _, p := range parts {
		_, _ = h.Write(p)
		_, _ = h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// ============================================================================
// Shared Import Plan, Diff Preview, CPM Validation, and Commit Engine
// ============================================================================

type stagedImportTask struct {
	rowNumber       int
	wbsCode         string
	depth           int
	parentStagedIdx int // -1 for root
	hasChildren     bool
	matchedTask     *project.Task

	title           string
	description     string
	itemType        string
	hasItemType     bool
	status          string
	hasStatus       bool
	priority        string
	hasPriority     bool
	assigneeID      *string
	hasAssignee     bool
	allocationPct   int
	hasAllocation   bool
	collaborators   []project.TaskCollaborator
	durHalfDays     int
	hasDuration     bool
	cStartSlot      int
	hasCStart       bool
	actualStartSlot *int
	hasActualStart  bool
	actualEndSlot   *int
	hasActualEnd    bool
	progressPct     int
	hasProgress     bool
	milestoneName   string
	isMilestoneFlag bool
	hasMilestone    bool
	customFields    map[string]string
	preds           []parsedPredSpec

	// Conflict / action tracking computed during planning.
	conflictReason string
	action         string // add | update | unchanged | conflict
	changedFields  []string
}

type stagedResolvedDep struct {
	predStagedIdx int
	succStagedIdx int
	predTaskID    string // set if referencing an already-existing task not in staged
	depType       cpm.DepType
	lagHalfDays   int
}

type importPlan struct {
	format        string // xlsx | mspdi
	confirmAction string // project.import_xlsx | project.import_mspdi
	contentHash   string // file + options identity; bound to the project rev in planAndExecuteImport
	tasks         []*stagedImportTask
	warnings      []string
	calendar      *importCalendarPlan // MSPDI: nil when the file's calendar matches the project's
	baseline      *importBaselinePlan // MSPDI: nil when the file carries no new baseline
}

func (s *Service) planAndExecuteImport(
	ctx context.Context,
	rc reqctx.RequestContext,
	projectID string,
	plan *importPlan,
	dryRun bool,
	confirmToken string,
) (*ImportResult, error) {
	if s.projectSvc == nil {
		return nil, errs.New("PHG_INTEROP_UNAVAILABLE", http.StatusServiceUnavailable, "PROJECT_SERVICE_MISSING", "项目服务暂不可用")
	}
	agg, err := s.projectSvc.LoadRoomAggregate(ctx, rc.TenantID, projectID)
	if err != nil {
		return nil, err
	}
	if !dryRun {
		if agg.Project.Status == project.ProjectArchived {
			return nil, errs.New(project.CodeArchivedReadonly, http.StatusConflict, "PROJECT_IS_ARCHIVED", "归档项目不可导入任务")
		}
		if agg.Project.Status == project.ProjectCompleted {
			return nil, errs.New(project.CodeCompletedReadonly, http.StatusConflict, "PROJECT_IS_COMPLETED", "已结项项目请先恢复为推进中后再导入任务")
		}
	}
	// Bind the confirm token to the project revision the preview was diffed against: a token minted from
	// a stale preview no longer matches once anyone else changes the project.
	paramsHash := computeParamsHash([]byte(plan.contentHash), []byte(strconv.FormatInt(agg.Project.Rev, 10)))

	existingPtrs := make([]*project.Task, len(agg.Tasks))
	for i := range agg.Tasks {
		t := agg.Tasks[i]
		existingPtrs[i] = &t
	}
	existingOrdered := project.SortTasksPreOrderWBS(existingPtrs)
	existingWBSCodes := project.ComputeWBSCodes(existingOrdered)
	existingByWBS := make(map[string]*project.Task, len(existingOrdered))
	existingByID := make(map[string]*project.Task, len(existingOrdered))
	for i, t := range existingOrdered {
		existingByWBS[existingWBSCodes[i]] = t
		existingByID[t.ID] = t
	}

	existingMlsByName := make(map[string]project.Milestone, len(agg.Milestones))
	for _, m := range agg.Milestones {
		existingMlsByName[strings.ToLower(strings.TrimSpace(m.Name))] = m
	}

	// Track which staged tasks have children in the imported tree.
	for _, st := range plan.tasks {
		if st.parentStagedIdx >= 0 && st.parentStagedIdx < len(plan.tasks) {
			plan.tasks[st.parentStagedIdx].hasChildren = true
		}
	}

	// Build WBS lookup across staged tasks for predecessor resolution.
	stagedByWBS := make(map[string]int, len(plan.tasks))
	for i, st := range plan.tasks {
		if st.conflictReason == "" && st.wbsCode != "" {
			if _, exists := stagedByWBS[st.wbsCode]; !exists {
				stagedByWBS[st.wbsCode] = i
			}
		}
	}

	// Determine per-row action (add / update / unchanged / conflict) and diff changed fields.
	settings := project.ProjectSettingsWhitelist(agg.Project.SettingsJSON)
	var customCols []project.WBSCustomColumnDef
	if settings.WBSTable != nil {
		customCols = settings.WBSTable.CustomColumns
	}
	newMilestonesSet := make(map[string]bool)
	for _, st := range plan.tasks {
		if st.conflictReason == "" && len(st.customFields) > 0 {
			// Surface invalid custom cells in the preview instead of failing (or dropping them) at commit.
			for _, col := range customCols {
				if val, ok := st.customFields[col.ID]; ok && val != "" {
					if vErr := project.ValidateWBSCustomValue(col, val); vErr != nil {
						st.conflictReason = fmt.Sprintf("自定义列「%s」：%s", col.Title, errs.FromError(vErr).Message)
						break
					}
				}
			}
		}
		if st.conflictReason != "" {
			st.action = "conflict"
			continue
		}
		if st.milestoneName != "" {
			key := strings.ToLower(strings.TrimSpace(st.milestoneName))
			if _, ok := existingMlsByName[key]; !ok {
				newMilestonesSet[key] = true
			}
		}
		if st.matchedTask == nil {
			st.action = "add"
			continue
		}

		// Compute changed fields against the matched existing task.
		ex := st.matchedTask
		isSummary := ex.IsSummary == 1 || st.hasChildren
		var changed []string
		if st.title != ex.Title {
			changed = append(changed, "任务标题")
		}
		if st.description != "" && st.description != ex.Description {
			changed = append(changed, "描述")
		}
		if st.hasItemType && st.itemType != itemTypeOrDefault(ex.ItemType) {
			changed = append(changed, "事项类型")
		}
		if st.hasPriority && st.priority != ex.Priority {
			changed = append(changed, "优先级")
		}
		if st.hasMilestone && st.milestoneName != "" {
			key := strings.ToLower(strings.TrimSpace(st.milestoneName))
			curMlsID := ""
			if ex.MilestoneID != nil {
				curMlsID = *ex.MilestoneID
			}
			if m, ok := existingMlsByName[key]; !ok || m.ID != curMlsID {
				changed = append(changed, "里程碑")
			}
		}
		if len(st.customFields) > 0 {
			existingCF := settings.WBSCustomValues[ex.ID]
			for k, v := range st.customFields {
				if existingCF[k] != v {
					changed = append(changed, "自定义列")
					break
				}
			}
		}
		if !isSummary {
			if st.hasStatus && st.status != ex.Status {
				changed = append(changed, "状态")
			}
			if st.hasAssignee && !sameStringPtr(st.assigneeID, ex.AssigneeID) {
				changed = append(changed, "负责人")
			}
			if st.hasAllocation && st.allocationPct != ex.AllocationPct {
				changed = append(changed, "投入比例")
			}
			if st.hasDuration && st.durHalfDays != ex.DurationHalfDays {
				changed = append(changed, "计划工期")
			}
			if st.hasCStart && st.cStartSlot >= 0 && st.cStartSlot != ex.ConstraintStartSlot {
				changed = append(changed, "计划开始")
			}
			if st.hasActualStart && !sameIntPtr(st.actualStartSlot, ex.ActualStartSlot) {
				changed = append(changed, "实际开始")
			}
			if st.hasActualEnd && !sameIntPtr(st.actualEndSlot, ex.ActualEndSlot) {
				changed = append(changed, "实际完成")
			}
			if st.hasProgress && st.progressPct != ex.ProgressPct {
				changed = append(changed, "进度")
			}
		}
		if len(changed) > 0 {
			st.action = "update"
			st.changedFields = changed
		} else {
			st.action = "unchanged"
		}
	}

	// Resolve dependencies & detect unknown predecessors or self-loops.
	var resolvedDeps []stagedResolvedDep
	seenDepKey := make(map[string]bool)
	for i, st := range plan.tasks {
		if st.action == "conflict" {
			continue
		}
		succIsSummary := st.hasChildren || (st.matchedTask != nil && st.matchedTask.IsSummary == 1)
		for _, ps := range st.preds {
			predIdx := -1
			predExistingID := ""
			predIsSummary := false
			if idx, ok := stagedByWBS[ps.predRef]; ok {
				predIdx = idx
				predIsSummary = plan.tasks[idx].hasChildren || (plan.tasks[idx].matchedTask != nil && plan.tasks[idx].matchedTask.IsSummary == 1)
			} else if ex, ok := existingByWBS[ps.predRef]; ok {
				predExistingID = ex.ID
				predIsSummary = ex.IsSummary == 1
			} else if ex, ok := existingByID[ps.predRef]; ok {
				predExistingID = ex.ID
				predIsSummary = ex.IsSummary == 1
			} else {
				st.action = "conflict"
				st.conflictReason = fmt.Sprintf("前置任务编号「%s」不存在", ps.predRef)
				break
			}
			if predIdx == i || (predExistingID != "" && st.matchedTask != nil && predExistingID == st.matchedTask.ID) {
				st.action = "conflict"
				st.conflictReason = "任务不能依赖自身"
				break
			}
			if succIsSummary || predIsSummary {
				plan.warnings = append(plan.warnings, fmt.Sprintf("已跳过汇总任务上的依赖连线（%s → %s）：PhaseGrid 仅支持在叶任务间建立依赖", ps.predRef, st.wbsCode))
				continue
			}
			depKey := fmt.Sprintf("%d|%s->%d", predIdx, predExistingID, i)
			if seenDepKey[depKey] {
				continue
			}
			seenDepKey[depKey] = true
			resolvedDeps = append(resolvedDeps, stagedResolvedDep{
				predStagedIdx: predIdx,
				succStagedIdx: i,
				predTaskID:    predExistingID,
				depType:       ps.depType,
				lagHalfDays:   ps.lagHalfDays,
			})
		}
	}

	// Run in-memory CPM feasibility check when there are no per-row conflicts.
	addedCount := 0
	updatedCount := 0
	unchangedCount := 0
	conflictCount := 0
	milestoneCount := len(newMilestonesSet)
	for _, st := range plan.tasks {
		switch st.action {
		case "add":
			addedCount++
		case "update":
			updatedCount++
		case "unchanged":
			unchangedCount++
		case "conflict":
			conflictCount++
		}
		if st.action != "conflict" && st.isMilestoneFlag && st.milestoneName == "" {
			milestoneCount++
		}
	}
	calendarApplies := plan.calendar != nil && plan.calendar.preview.Apply
	baselineApplies := plan.baseline != nil && plan.baseline.preview.Apply

	var projStartSlot, projEndSlot, critCount int
	if conflictCount == 0 && (addedCount > 0 || updatedCount > 0 || len(resolvedDeps) > 0 || calendarApplies) {
		simAgg := agg
		if calendarApplies {
			cp := *agg
			cp.Calendar = plan.calendar.compiled
			simAgg = &cp
		}
		solved, solveErr := simulateImportCPM(simAgg, plan.tasks, resolvedDeps)
		if solveErr != nil {
			if se, ok := solveErr.(*cpm.SolverError); ok {
				// Report CPM cycle or horizon error cleanly as a conflict in preview / 422 on commit.
				conflictCount++
				plan.warnings = append(plan.warnings, se.Message)
				if !dryRun {
					return nil, errs.New(se.Code, http.StatusUnprocessableEntity, se.Reason, se.Message)
				}
			} else {
				return nil, solveErr
			}
		} else if solved != nil {
			projStartSlot = solved.ProjectStartSlot
			projEndSlot = solved.ProjectEndSlot
			critCount = len(solved.CriticalTaskIDs)
		}
	} else {
		projStartSlot = agg.Project.CalcStartSlot
		projEndSlot = agg.Project.CalcEndSlot
		critCount = agg.Project.CriticalTaskCount
	}

	previewItems := make([]ImportPreviewItem, 0, len(plan.tasks))
	for _, st := range plan.tasks {
		startStr := ""
		if st.hasCStart && st.cStartSlot >= 0 {
			startStr = formatStartSlotDate(st.cStartSlot)
		}
		var predParts []string
		for _, p := range st.preds {
			tok := p.predRef + string(p.depType)
			if p.lagHalfDays > 0 {
				tok += "+" + formatHalfDaysCompact(p.lagHalfDays)
			} else if p.lagHalfDays < 0 {
				tok += formatHalfDaysCompact(p.lagHalfDays)
			}
			predParts = append(predParts, tok)
		}
		matchedID := ""
		if st.matchedTask != nil {
			matchedID = st.matchedTask.ID
		}
		previewItems = append(previewItems, ImportPreviewItem{
			RowNumber:      st.rowNumber,
			WBSCode:        st.wbsCode,
			Title:          st.title,
			Action:         st.action,
			MatchedTaskID:  matchedID,
			ChangedFields:  st.changedFields,
			ConflictReason: st.conflictReason,
			ItemType:       itemTypeOrDefault(st.itemType),
			Status:         st.status,
			Priority:       st.priority,
			DurationDays:   formatHalfDaysNumber(st.durHalfDays),
			StartDate:      startStr,
			Predecessors:   strings.Join(predParts, ", "),
			IsMilestone:    st.isMilestoneFlag || st.milestoneName != "",
		})
	}

	netMutations := addedCount + updatedCount
	result := &ImportResult{
		DryRun:            dryRun,
		Format:            plan.format,
		AddedCount:        addedCount,
		UpdatedCount:      updatedCount,
		UnchangedCount:    unchangedCount,
		ConflictCount:     conflictCount,
		DepCount:          len(resolvedDeps),
		MilestoneCount:    milestoneCount,
		ProjectStartSlot:  projStartSlot,
		ProjectEndSlot:    projEndSlot,
		CriticalTaskCount: critCount,
		ConfirmRequired:   netMutations > ConfirmThreshold,
		ConfirmAction:     plan.confirmAction,
		ParamsHash:        paramsHash,
		Warnings:          dedupeStrings(plan.warnings),
		PreviewItems:      previewItems,
	}
	if plan.calendar != nil {
		cp := plan.calendar.preview
		result.Calendar = &cp
	}
	if plan.baseline != nil {
		bp := plan.baseline.preview
		result.Baseline = &bp
	}

	if dryRun {
		return result, nil
	}
	if conflictCount > 0 {
		return nil, errs.New(CodeImportConflicts, http.StatusUnprocessableEntity, "IMPORT_VALIDATION_CONFLICTS",
			fmt.Sprintf("导入数据存在 %d 处冲突，请修正后再提交", conflictCount)).
			WithDetail("dryRunSummary", result)
	}
	if netMutations == 0 && len(resolvedDeps) == 0 && len(newMilestonesSet) == 0 && !calendarApplies && !baselineApplies {
		result.NewRev = agg.Project.Rev
		return result, nil
	}

	// L2 Gate when net mutations > 3 (identical semantics to CSV import).
	if netMutations > ConfirmThreshold && strings.TrimSpace(confirmToken) == "" {
		return nil, errs.NewRetryable(project.CodeConfirmRequired, http.StatusPreconditionRequired,
			"BATCH_IMPORT_EXCEEDS_L1_THRESHOLD",
			"批量导入变更超过 3 条任务，请先确认影响面预览并携带确认令牌").
			WithDetail("dryRunSummary", result).
			WithDetail("paramsHash", paramsHash).
			WithDetail("confirmAction", plan.confirmAction)
	}

	batchCmd := buildImportBatch(projectID, agg, plan, existingMlsByName, resolvedDeps)

	// Confirm-token consumption, the batch write and the audit entry share one transaction, so any failure
	// rolls back every write and leaves the token unconsumed.
	var batchRes *project.ImportBatchResult
	commitFn := func(txCtx context.Context, tx db.Tx) error {
		if netMutations > ConfirmThreshold && s.confirmVerifier != nil {
			if err := s.confirmVerifier.VerifyAndConsume(txCtx, rc, ext.ConfirmVerifyInput{
				Action:     plan.confirmAction,
				TargetID:   projectID,
				ParamsHash: paramsHash,
				RawToken:   confirmToken,
			}); err != nil {
				return err
			}
		}
		res, err := s.projectSvc.ApplyImportBatch(txCtx, rc, batchCmd)
		if err != nil {
			return withImportRowNumber(err, plan)
		}
		batchRes = res
		result.NewRev = res.NewRev
		result.ProjectStartSlot = res.ProjectStartSlot
		result.ProjectEndSlot = res.ProjectEndSlot
		result.CriticalTaskCount = res.CriticalTaskCount

		calendarID := ""
		if calendarApplies {
			prj, err := s.applyImportedCalendar(txCtx, rc, tx, agg.Project.WorkspaceID, projectID, plan.calendar)
			if err != nil {
				return err
			}
			calendarID = prj.CalendarID
			result.NewRev = prj.Rev
			result.ProjectStartSlot = prj.CalcStartSlot
			result.ProjectEndSlot = prj.CalcEndSlot
			result.CriticalTaskCount = prj.CriticalTaskCount
		}
		baselineID := ""
		if baselineApplies {
			// planMSPDIBaseline only plans a baseline when the project service implements the capturer.
			capturer := s.projectSvc.(importedBaselineCapturer)
			tasks := make([]project.ImportedBaselineTask, 0, len(plan.baseline.windows))
			for i, w := range plan.baseline.windows {
				if w.ok {
					tasks = append(tasks, project.ImportedBaselineTask{TaskID: res.TaskIDs[i], StartSlot: w.start, EndSlot: w.end, DurHalfDays: w.dur})
				}
			}
			bsl, err := capturer.CaptureImportedBaseline(txCtx, rc, project.CaptureImportedBaselineCmd{
				ProjectID: projectID,
				Name:      plan.baseline.preview.Name,
				Note:      "由 MS Project 文件导入",
				Tasks:     tasks,
			})
			if err != nil {
				return err
			}
			baselineID = bsl.ID
			result.NewRev = bsl.CapturedRev + 1
		}
		if tx != nil && s.audit != nil {
			riskLvl := "L1"
			if netMutations > ConfirmThreshold {
				riskLvl = "L2"
			}
			if _, aErr := s.audit.AppendInTx(txCtx, tx, ext.AuditEntry{
				TenantID:      rc.TenantID,
				ActorID:       rc.ActorID,
				PrincipalType: rc.PrincipalType,
				KeyID:         rc.KeyID,
				Action:        plan.confirmAction,
				RiskLevel:     riskLvl,
				TargetType:    "project",
				TargetID:      projectID,
				RequestID:     rc.RequestID,
				ClientIP:      rc.ClientIP,
				Payload: map[string]any{
					"projectId":       projectID,
					"format":          plan.format,
					"addedCount":      addedCount,
					"updatedCount":    updatedCount,
					"createdDepCount": res.AppliedDepCount,
					"calendarId":      calendarID,
					"baselineId":      baselineID,
				},
				CreatedAtMs: s.nowFunc(),
			}); aErr != nil {
				return aErr
			}
		}
		return nil
	}

	if s.db != nil {
		if err := s.db.WithTx(ctx, commitFn); err != nil {
			return nil, err
		}
	} else {
		if err := commitFn(ctx, nil); err != nil {
			return nil, err
		}
	}

	if s.events != nil {
		s.events.Publish(ctx, events.Event{
			Type:          events.ProjectImported,
			TenantID:      rc.TenantID,
			WorkspaceID:   agg.Project.WorkspaceID,
			ProjectID:     projectID,
			ActorID:       rc.ActorID,
			PrincipalType: string(rc.PrincipalType),
			TargetType:    events.TargetProject,
			TargetID:      projectID,
			Payload: events.ImportPayload{
				Format:          plan.format,
				CreatedTaskIDs:  batchRes.CreatedTaskIDs,
				CreatedMlsIDs:   batchRes.CreatedMilestoneIDs,
				CreatedDepCount: batchRes.AppliedDepCount,
				NewRev:          result.NewRev,
			},
		})
	}

	return result, nil
}

// buildImportBatch turns a conflict-free plan into one project.ImportBatchCmd. Spec i mirrors plan.tasks[i].
func buildImportBatch(
	projectID string,
	agg *project.RoomAggregateState,
	plan *importPlan,
	existingMlsByName map[string]project.Milestone,
	resolvedDeps []stagedResolvedDep,
) project.ImportBatchCmd {
	cmd := project.ImportBatchCmd{
		ProjectID: projectID,
		BaseRev:   agg.Project.Rev,
		Tasks:     make([]project.ImportTaskSpec, len(plan.tasks)),
		Deps:      make([]project.ImportDepSpec, 0, len(resolvedDeps)),
	}

	newMlsIdx := make(map[string]int)
	for _, st := range plan.tasks {
		if st.milestoneName == "" {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(st.milestoneName))
		if _, exists := existingMlsByName[key]; exists {
			continue
		}
		if _, queued := newMlsIdx[key]; queued {
			continue
		}
		targetSlot := agg.Project.AnchorStartSlot + 20
		if st.hasCStart && st.cStartSlot >= 0 {
			targetSlot = min(cpm.MaxSlots, st.cStartSlot+max(2, st.durHalfDays))
		}
		newMlsIdx[key] = len(cmd.NewMilestones)
		cmd.NewMilestones = append(cmd.NewMilestones, project.ImportMilestoneSpec{Name: st.milestoneName, TargetSlot: targetSlot})
	}

	for i, st := range plan.tasks {
		sp := project.ImportTaskSpec{ParentIndex: -1, NewMilestoneIndex: -1}
		var existingMlsID *string
		if st.milestoneName != "" {
			key := strings.ToLower(strings.TrimSpace(st.milestoneName))
			if idx, ok := newMlsIdx[key]; ok {
				sp.NewMilestoneIndex = idx
			} else if m, ok := existingMlsByName[key]; ok {
				mid := m.ID
				existingMlsID = &mid
			}
		}

		if st.action == "add" {
			sp.ParentIndex = st.parentStagedIdx
			c := project.CreateTaskCmd{
				MilestoneID: existingMlsID,
				Title:       st.title,
				Description: st.description,
				Priority:    st.priority,
				ItemType:    itemTypeOrDefault(st.itemType),
			}
			if !st.hasChildren {
				c.Status = st.status
				c.AssigneeID = st.assigneeID
				if st.hasAllocation && st.allocationPct >= 10 && st.allocationPct <= 200 {
					c.AllocationPct = st.allocationPct
				}
				dur := st.durHalfDays
				c.DurationHalfDays = &dur
				if st.hasCStart && st.cStartSlot >= 0 {
					cs := st.cStartSlot
					c.ConstraintStartSlot = &cs
				}
				if st.hasProgress {
					p := st.progressPct
					c.ProgressPct = &p
				}
				if st.hasActualStart {
					c.ActualStartSlot = st.actualStartSlot
				}
				if st.hasActualEnd {
					c.ActualEndSlot = st.actualEndSlot
				}
				sp.Collaborators = filterValidCollaborators(st.collaborators, st.assigneeID)
			} else {
				// Summary parent starts clean; rollup derives its schedule and status from the children.
				c.Status = project.StatusTodo
			}
			sp.Create = c
			sp.CustomFields = st.customFields
			cmd.Tasks[i] = sp
			continue
		}

		ex := st.matchedTask
		sp.ExistingTaskID = ex.ID
		if st.action != "update" {
			cmd.Tasks[i] = sp
			continue
		}
		isSummary := ex.IsSummary == 1 || st.hasChildren
		u := project.UpdateTaskCmd{}
		if st.title != ex.Title {
			tl := st.title
			u.Title = &tl
		}
		if st.description != "" && st.description != ex.Description {
			desc := st.description
			u.Description = &desc
		}
		if st.hasItemType && st.itemType != itemTypeOrDefault(ex.ItemType) {
			it := st.itemType
			u.ItemType = &it
		}
		if st.hasPriority && st.priority != ex.Priority {
			pr := st.priority
			u.Priority = &pr
		}
		if existingMlsID != nil && !sameStringPtr(existingMlsID, ex.MilestoneID) {
			mp := existingMlsID
			u.MilestoneID = &mp
		}
		if !isSummary {
			if st.hasAssignee && !sameStringPtr(st.assigneeID, ex.AssigneeID) {
				ap := st.assigneeID
				u.AssigneeID = &ap
			}
			if st.hasAllocation && st.allocationPct != ex.AllocationPct && st.allocationPct >= 10 && st.allocationPct <= 200 {
				al := st.allocationPct
				u.AllocationPct = &al
			}
			if st.hasDuration && st.durHalfDays != ex.DurationHalfDays {
				dur := st.durHalfDays
				u.DurationHalfDays = &dur
			}
			if st.hasCStart && st.cStartSlot >= 0 && st.cStartSlot != ex.ConstraintStartSlot {
				cs := st.cStartSlot
				u.ConstraintStartSlot = &cs
			}
			if st.hasActualStart && !sameIntPtr(st.actualStartSlot, ex.ActualStartSlot) {
				as := st.actualStartSlot
				u.ActualStartSlot = &as
			}
			if st.hasActualEnd && !sameIntPtr(st.actualEndSlot, ex.ActualEndSlot) {
				ae := st.actualEndSlot
				u.ActualEndSlot = &ae
			}
			// Progress 100 would auto-complete the task; skip it when the row asks for another status.
			if st.hasProgress && st.progressPct != ex.ProgressPct && (st.progressPct != 100 || !st.hasStatus || st.status == project.StatusDone) {
				p := st.progressPct
				u.ProgressPct = &p
			}
			if len(st.collaborators) > 0 {
				// Filter against the assignee the task will have after the patch, not only the imported one.
				assignee := ex.AssigneeID
				if st.hasAssignee {
					assignee = st.assigneeID
				}
				if collabs := filterValidCollaborators(st.collaborators, assignee); len(collabs) > 0 {
					u.Collaborators = &collabs
				}
			}
			if st.hasStatus && st.status != ex.Status {
				sp.TargetStatus = st.status
				if st.hasProgress {
					p := st.progressPct
					sp.TargetProgressPct = &p
				}
			}
		}
		sp.Update = u
		sp.CustomFields = st.customFields
		cmd.Tasks[i] = sp
	}

	for _, rd := range resolvedDeps {
		cmd.Deps = append(cmd.Deps, project.ImportDepSpec{
			PredIndex:   rd.predStagedIdx,
			PredTaskID:  rd.predTaskID,
			SuccIndex:   rd.succStagedIdx,
			DepType:     rd.depType,
			LagHalfDays: rd.lagHalfDays,
		})
	}
	return cmd
}

// withImportRowNumber points a batch validation error at the source row it came from.
func withImportRowNumber(err error, plan *importPlan) error {
	var appErr *errs.AppError
	if !errors.As(err, &appErr) {
		return err
	}
	idx, ok := appErr.Details[project.ImportTaskIndexDetail].(int)
	if !ok {
		return err
	}
	row := plan.tasks[idx].rowNumber
	located := appErr.WithDetail("rowNumber", row)
	located.Message = fmt.Sprintf("第 %d 行：%s", row, appErr.Message)
	return located
}

// simulateImportCPM builds an in-memory arena of existing + staged tasks/deps and runs cpm.ValidateAndSolve.
func simulateImportCPM(agg *project.RoomAggregateState, staged []*stagedImportTask, resolvedDeps []stagedResolvedDep) (*cpm.ScheduleResult, error) {
	if agg == nil || agg.Calendar == nil {
		return nil, nil
	}
	type simTask struct {
		id         string
		parentID   string
		depth      int
		dur        int
		cStart     int
		status     string
		prevStart  int
		prevEnd    int
	}
	byID := make(map[string]int, len(agg.Tasks)+len(staged))
	var list []simTask
	for _, et := range agg.Tasks {
		pid := ""
		if et.ParentTaskID != nil {
			pid = *et.ParentTaskID
		}
		byID[et.ID] = len(list)
		list = append(list, simTask{
			id:        et.ID,
			parentID:  pid,
			depth:     et.WBSDepth,
			dur:       et.DurationHalfDays,
			cStart:    et.ConstraintStartSlot,
			status:    et.Status,
			prevStart: et.StartSlot,
			prevEnd:   et.EndSlot,
		})
	}
	stagedSimID := make([]string, len(staged))
	for i, st := range staged {
		if st.matchedTask != nil {
			stagedSimID[i] = st.matchedTask.ID
			idx := byID[st.matchedTask.ID]
			if st.matchedTask.IsSummary == 0 && !st.hasChildren {
				if st.hasDuration {
					list[idx].dur = st.durHalfDays
				}
				if st.hasCStart && st.cStartSlot >= 0 {
					list[idx].cStart = st.cStartSlot
				}
				if st.hasStatus {
					list[idx].status = st.status
				}
			}
		} else {
			simID := fmt.Sprintf("sim_%d", i)
			stagedSimID[i] = simID
			pid := ""
			if st.parentStagedIdx >= 0 {
				pid = stagedSimID[st.parentStagedIdx]
			}
			byID[simID] = len(list)
			dur := st.durHalfDays
			cStart := -1
			if st.hasCStart {
				cStart = st.cStartSlot
			}
			if st.hasChildren {
				dur = 2
				cStart = -1
			}
			list = append(list, simTask{
				id:       simID,
				parentID: pid,
				depth:    st.depth,
				dur:      dur,
				cStart:   cStart,
				status:   st.status,
			})
		}
	}

	nodes := make([]cpm.TaskNodeInput, len(list))
	for i, st := range list {
		pIdx := -1
		if st.parentID != "" {
			if idx, ok := byID[st.parentID]; ok {
				pIdx = idx
			}
		}
		nodes[i] = cpm.TaskNodeInput{
			ID:                  st.id,
			ParentIdx:           pIdx,
			WBSDepth:            st.depth,
			DurationHalfDays:    st.dur,
			ConstraintStartSlot: st.cStart,
			Status:              st.status,
			PrevStartSlot:       st.prevStart,
			PrevEndSlot:         st.prevEnd,
		}
	}

	seenEdge := make(map[[2]int]int)
	var edges []cpm.DependencyEdgeInput
	for _, d := range agg.Deps {
		pi, okP := byID[d.PredTaskID]
		si, okS := byID[d.SuccTaskID]
		if !okP || !okS {
			continue
		}
		seenEdge[[2]int{pi, si}] = len(edges)
		edges = append(edges, cpm.DependencyEdgeInput{
			ID:          d.ID,
			PredIdx:     pi,
			SuccIdx:     si,
			Type:        d.Type,
			LagHalfDays: d.LagHalfDays,
		})
	}
	for i, rd := range resolvedDeps {
		predID := rd.predTaskID
		if rd.predStagedIdx >= 0 {
			predID = stagedSimID[rd.predStagedIdx]
		}
		succID := stagedSimID[rd.succStagedIdx]
		pi, okP := byID[predID]
		si, okS := byID[succID]
		if !okP || !okS {
			continue
		}
		pair := [2]int{pi, si}
		if existIdx, ok := seenEdge[pair]; ok {
			edges[existIdx].Type = rd.depType
			edges[existIdx].LagHalfDays = rd.lagHalfDays
			continue
		}
		seenEdge[pair] = len(edges)
		edges = append(edges, cpm.DependencyEdgeInput{
			ID:          fmt.Sprintf("sim_dep_%d", i),
			PredIdx:     pi,
			SuccIdx:     si,
			Type:        rd.depType,
			LagHalfDays: rd.lagHalfDays,
		})
	}

	if len(nodes) == 0 {
		return nil, nil
	}
	return cpm.ValidateAndSolve(cpm.SolverInput{
		Calendar:        agg.Calendar,
		AnchorStartSlot: agg.Project.AnchorStartSlot,
		Tasks:           nodes,
		Deps:            edges,
	})
}

func itemTypeOrDefault(it string) string {
	if it == "" {
		return project.ItemTypeTask
	}
	return it
}

func sameStringPtr(a, b *string) bool {
	av := ""
	if a != nil {
		av = *a
	}
	bv := ""
	if b != nil {
		bv = *b
	}
	return av == bv
}

func sameIntPtr(a, b *int) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return *a == *b
}

func filterValidCollaborators(in []project.TaskCollaborator, assigneeID *string) []project.TaskCollaborator {
	seen := make(map[string]bool)
	if assigneeID != nil && *assigneeID != "" {
		seen[*assigneeID] = true
	}
	var out []project.TaskCollaborator
	for _, c := range in {
		if c.UserID == "" || seen[c.UserID] {
			continue
		}
		seen[c.UserID] = true
		pct := c.AllocationPct
		if pct < 1 {
			pct = 50
		}
		if pct > 100 {
			pct = 100
		}
		out = append(out, project.TaskCollaborator{UserID: c.UserID, AllocationPct: pct})
		if len(out) >= 20 {
			break
		}
	}
	return out
}

func dedupeStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

// buildMemberLookup indexes workspace members by lowercase email, display name, and ID.
func buildMemberLookup(members []MemberInfo) map[string]string {
	idx := make(map[string]string, len(members)*3)
	for _, m := range members {
		if m.UserID != "" {
			idx[strings.ToLower(m.UserID)] = m.UserID
		}
		if m.Email != "" {
			idx[strings.ToLower(strings.TrimSpace(m.Email))] = m.UserID
		}
		if m.DisplayName != "" {
			key := strings.ToLower(strings.TrimSpace(m.DisplayName))
			if _, exists := idx[key]; !exists {
				idx[key] = m.UserID
			}
		}
	}
	return idx
}

func resolveMemberID(raw string, lookup map[string]string) *string {
	s := strings.ToLower(strings.TrimSpace(UnescapeFormulaCell(raw)))
	if s == "" {
		return nil
	}
	if uid, ok := lookup[s]; ok {
		cp := uid
		return &cp
	}
	return nil
}

// canonicalMappingBytes serializes a string map in deterministic key order for hashing.
func canonicalMappingBytes(m map[string]string) []byte {
	if len(m) == 0 {
		return nil
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var sb strings.Builder
	for _, k := range keys {
		sb.WriteString(k)
		sb.WriteByte('=')
		sb.WriteString(m[k])
		sb.WriteByte('\n')
	}
	return []byte(sb.String())
}

// validateTitleLength validates PhaseGrid's 1..200 rune title constraint.
func validateTitleLength(title string) error {
	n := utf8.RuneCountInString(title)
	if n < 1 || n > 200 {
		return fmt.Errorf("任务标题长度须在 1..200 字符之间")
	}
	return nil
}
