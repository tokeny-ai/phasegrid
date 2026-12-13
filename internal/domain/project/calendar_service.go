package project

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/tokeny-ai/phasegrid/internal/domain/cpm"
	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/events"
	"github.com/tokeny-ai/phasegrid/internal/platform/ext"
	"github.com/tokeny-ai/phasegrid/internal/platform/id"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
)

// Working calendars are tenant-wide and shared by every project that references them (phg_projects.calendar_id),
// so every mutation here recomputes the schedules of the projects it affects inside the same transaction.

const (
	maxCalendarNameRunes          = 80
	maxCalendarOverrideLabelRunes = 32
	// At most one override per day survives dedupe, so the horizon length is a natural upper bound.
	maxCalendarOverrides = cpm.MaxDays
	defaultCalendarTZ    = "Asia/Shanghai"
	// Clone names keep at most this many runes of the project name so the source calendar name stays readable.
	maxCloneProjectNameRunes = 40
)

var calendarCodeRegex = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// calendarSelectSQL selects one CalendarDTO row including how many projects reference it.
const calendarSelectSQL = `
	SELECT c.id, c.code, c.name, c.timezone_iana, c.workweek_mask, c.overrides_json, c.is_builtin, c.is_default,
	       c.version, c.created_at_ms, c.updated_at_ms,
	       (SELECT COUNT(1) FROM phg_projects p WHERE p.tenant_id = c.tenant_id AND p.calendar_id = c.id)
	FROM phg_calendars c`

// CalendarProjectRef identifies a project that still uses a calendar (returned when deletion is refused).
type CalendarProjectRef struct {
	ID          string `json:"id"`
	Code        string `json:"code"`
	Name        string `json:"name"`
	WorkspaceID string `json:"workspaceId"`
}

func calendarInputErr(reason, msg string) *errs.AppError {
	return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, reason, msg)
}

func builtinCalendarReadonlyErr(msg string) error {
	return errs.New("PHG_CPM_BUILTIN_CALENDAR_READONLY", http.StatusForbidden, "CANNOT_MUTATE_BUILTIN_CALENDAR", msg).
		WithDetail("reason", "builtin")
}

func validateCalendarName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	n := utf8.RuneCountInString(name)
	if n < 1 || n > maxCalendarNameRunes || containsControlOrBidi(name) {
		return "", calendarInputErr("INVALID_CALENDAR_NAME", "日历名称长度须在 1..80 之间且不含非法控制字符")
	}
	return name, nil
}

func validateWorkweekMask(mask uint8) error {
	if mask == 0 {
		return calendarInputErr("NO_WORKING_DAYS", "每周至少需要保留一个工作日")
	}
	if mask > 127 {
		return calendarInputErr("INVALID_WORKWEEK_MASK", "星期掩码须在 1..127 之间")
	}
	return nil
}

func validateOverrideDate(raw string) (string, error) {
	date := strings.TrimSpace(raw)
	if !isoDateSimpleRegex.MatchString(date) {
		return "", calendarInputErr("INVALID_OVERRIDE_DATE", "例外日期须为 YYYY-MM-DD 格式")
	}
	// ParseISODateToDayIdx rejects impossible dates (2026-02-30) and anything outside 2020-01-01..2049-12-31.
	if _, err := cpm.ParseISODateToDayIdx(date); err != nil {
		return "", calendarInputErr("INVALID_OVERRIDE_DATE", "例外日期须为 2020-01-01 至 2049-12-31 之间的有效日期")
	}
	return date, nil
}

func normalizeOverrideRule(ov cpm.OverrideRule) (cpm.OverrideRule, error) {
	date, err := validateOverrideDate(ov.Date)
	if err != nil {
		return cpm.OverrideRule{}, err
	}
	switch ov.Mode {
	case cpm.OverrideOff, cpm.OverrideWork, cpm.OverrideAMWorkPMOff, cpm.OverrideAMOffPMWork:
	default:
		return cpm.OverrideRule{}, calendarInputErr("INVALID_OVERRIDE_MODE", "例外类型仅支持 off / work / am_work_pm_off / am_off_pm_work")
	}
	label := strings.TrimSpace(ov.Label)
	if utf8.RuneCountInString(label) > maxCalendarOverrideLabelRunes {
		return cpm.OverrideRule{}, calendarInputErr("OVERRIDE_LABEL_TOO_LONG", "例外说明最长 32 个字符")
	}
	if containsControlOrBidi(label) {
		return cpm.OverrideRule{}, calendarInputErr("INVALID_OVERRIDE_LABEL", "例外说明包含非法控制字符")
	}
	return cpm.OverrideRule{Date: date, Mode: ov.Mode, Label: label}, nil
}

// mergeOverrides dedupes by date (later lists and later entries win) and returns the rules sorted by date.
func mergeOverrides(lists ...[]cpm.OverrideRule) []cpm.OverrideRule {
	byDate := make(map[string]cpm.OverrideRule)
	for _, l := range lists {
		for _, ov := range l {
			byDate[ov.Date] = ov
		}
	}
	out := make([]cpm.OverrideRule, 0, len(byDate))
	for _, ov := range byDate {
		out = append(out, ov)
	}
	slices.SortFunc(out, func(a, b cpm.OverrideRule) int { return strings.Compare(a.Date, b.Date) })
	return out
}

func normalizeOverrides(in []cpm.OverrideRule) ([]cpm.OverrideRule, error) {
	if len(in) > maxCalendarOverrides {
		return nil, calendarInputErr("TOO_MANY_OVERRIDES", "例外日期数量超出上限")
	}
	clean := make([]cpm.OverrideRule, 0, len(in))
	for _, ov := range in {
		rule, err := normalizeOverrideRule(ov)
		if err != nil {
			return nil, err
		}
		clean = append(clean, rule)
	}
	return mergeOverrides(clean), nil
}

// sameWorkingTime reports whether two calendars produce the same working slots (labels and names don't count).
func sameWorkingTime(maskA uint8, a []cpm.OverrideRule, maskB uint8, b []cpm.OverrideRule) bool {
	if maskA != maskB || len(a) != len(b) {
		return false
	}
	modes := make(map[string]string, len(a))
	for _, ov := range a {
		modes[ov.Date] = ov.Mode
	}
	for _, ov := range b {
		if m, ok := modes[ov.Date]; !ok || m != ov.Mode {
			return false
		}
	}
	return true
}

func compileCalendarConfig(cfg cpm.CalendarConfig) (*cpm.BitsetCalendar, error) {
	compiled, err := cpm.CompileCalendar(cfg)
	if err != nil {
		return nil, mapCPMErr(err)
	}
	return compiled, nil
}

// cloneCalendarName builds "<原名称>（<项目名>）" within the 80-rune column limit. Cloning a clone of the same
// project keeps a single suffix.
func cloneCalendarName(baseName, projectName string) string {
	prj := []rune(strings.TrimSpace(projectName))
	if len(prj) > maxCloneProjectNameRunes {
		prj = prj[:maxCloneProjectNameRunes]
	}
	suffix := "（" + string(prj) + "）"
	base := strings.TrimSuffix(strings.TrimSpace(baseName), suffix)
	room := maxCalendarNameRunes - utf8.RuneCountInString(suffix)
	if br := []rune(base); len(br) > room {
		base = string(br[:room])
	}
	return base + suffix
}

type calendarRowScanner interface {
	Scan(dest ...any) error
}

func scanCalendarDTO(row calendarRowScanner, tenantID string) (CalendarDTO, error) {
	var dto CalendarDTO
	var mask, builtin, def int
	var ovJSON string
	if err := row.Scan(&dto.ID, &dto.Code, &dto.Name, &dto.TimezoneIANA, &mask, &ovJSON, &builtin, &def,
		&dto.Version, &dto.CreatedAtMs, &dto.UpdatedAtMs, &dto.ProjectCount); err != nil {
		return dto, err
	}
	dto.TenantID = tenantID
	dto.WorkweekMask = uint8(mask)
	dto.IsBuiltin = builtin == 1
	dto.IsDefault = def == 1
	_ = json.Unmarshal([]byte(ovJSON), &dto.Overrides)
	if dto.Overrides == nil {
		dto.Overrides = []cpm.OverrideRule{}
	}
	dto.OverrideCount = len(dto.Overrides)
	return dto, nil
}

func calendarConfigOf(dto CalendarDTO) cpm.CalendarConfig {
	return cpm.CalendarConfig{
		ID:           dto.ID,
		Code:         dto.Code,
		Name:         dto.Name,
		TimezoneIANA: dto.TimezoneIANA,
		Version:      dto.Version,
		WorkweekMask: dto.WorkweekMask,
		IsBuiltin:    dto.IsBuiltin,
		IsDefault:    dto.IsDefault,
		Overrides:    dto.Overrides,
	}
}

func loadCalendarDTOInTx(ctx context.Context, tx db.Tx, tenantID, calID string) (CalendarDTO, error) {
	dto, err := scanCalendarDTO(tx.QueryRowContext(ctx, calendarSelectSQL+` WHERE c.tenant_id = ? AND c.id = ?`, tenantID, calID), tenantID)
	if err != nil {
		if errors.Is(err, db.ErrNoRows) {
			return dto, errs.New("PHG_CPM_CALENDAR_NOT_FOUND", http.StatusNotFound, "CALENDAR_NOT_FOUND", "工作日历不存在")
		}
		return dto, err
	}
	return dto, nil
}

func (s *DomainService) listTenantCalendars(ctx context.Context, tenantID string) ([]CalendarDTO, error) {
	rows, err := s.db.QueryContext(ctx, calendarSelectSQL+` WHERE c.tenant_id = ? ORDER BY c.is_default DESC, c.created_at_ms ASC`, tenantID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]CalendarDTO, 0, 4)
	for rows.Next() {
		dto, err := scanCalendarDTO(rows, tenantID)
		if err != nil {
			return nil, err
		}
		out = append(out, dto)
	}
	return out, rows.Err()
}

func (s *DomainService) insertCalendarInTx(ctx context.Context, tx db.Tx, tenantID string, cfg cpm.CalendarConfig, isDefault bool, nowMs int64) error {
	if isDefault {
		if _, err := tx.ExecContext(ctx, `UPDATE phg_calendars SET is_default = 0, updated_at_ms = ? WHERE tenant_id = ? AND is_default = 1`, nowMs, tenantID); err != nil {
			return err
		}
	}
	ovBytes, err := json.Marshal(cfg.Overrides)
	if err != nil {
		return err
	}
	defFlag := 0
	if isDefault {
		defFlag = 1
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO phg_calendars (
			id, tenant_id, code, name, timezone_iana, workweek_mask,
			overrides_json, is_builtin, is_default, version, created_at_ms, updated_at_ms
		) VALUES (?, ?, ?, ?, ?, ?, ?, 0, ?, 1, ?, ?)`,
		cfg.ID, tenantID, cfg.Code, cfg.Name, cfg.TimezoneIANA, int(cfg.WorkweekMask), string(ovBytes), defFlag, nowMs, nowMs,
	); err != nil {
		if db.IsUniqueConflict(err) {
			return errs.New(CodeDuplicateCode, http.StatusConflict, "CALENDAR_CODE_EXISTS", "相同日历代号已存在")
		}
		return err
	}
	return nil
}

func (s *DomainService) appendCalendarAudit(ctx context.Context, tx db.Tx, rc reqctx.RequestContext, action, risk, targetType, targetID string, payload map[string]any, nowMs int64) error {
	_, err := s.auditLogger.AppendInTx(ctx, tx, ext.AuditEntry{
		TenantID:      rc.TenantID,
		ActorID:       rc.ActorID,
		PrincipalType: rc.PrincipalType,
		KeyID:         rc.KeyID,
		Action:        action,
		RiskLevel:     risk,
		TargetType:    targetType,
		TargetID:      targetID,
		RequestID:     rc.RequestID,
		ClientIP:      rc.ClientIP,
		Payload:       payload,
		CreatedAtMs:   nowMs,
	})
	return err
}

func (s *DomainService) publishCalendarChanged(ctx context.Context, rc reqctx.RequestContext, workspaceID, projectID string, cal CalendarDTO, prevCalendarID, cause, date, mode string, delta *MutationDelta) {
	s.publish(ctx, rc, workspaceID, projectID, events.Event{
		Type:       events.CalendarChanged,
		TargetType: events.TargetCalendar,
		TargetID:   cal.ID,
		Payload: events.CalendarChangedPayload{
			CalendarID:         cal.ID,
			CalendarName:       cal.Name,
			PreviousCalendarID: prevCalendarID,
			Cause:              cause,
			Date:               date,
			Mode:               mode,
			NewRev:             delta.NewRev,
			ScheduleShifts:     delta.scheduleShifts,
		},
	})
}

// ============================================================================
// Tenant calendar catalogue (workspace calendar editor)
// ============================================================================

// ListCalendars lists the tenant's calendars for any workspace member (legacy tenant-level route).
func (s *DomainService) ListCalendars(ctx context.Context, rc reqctx.RequestContext) ([]CalendarDTO, error) {
	if rc.TenantID == "" {
		return nil, errs.New("PHG_AUTH_UNAUTHORIZED", http.StatusUnauthorized, "MISSING_CREDENTIALS", "未认证请求")
	}
	if rc.PrincipalType != reqctx.PrincipalSystem {
		var wsCnt int
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM phg_workspace_members WHERE tenant_id = ? AND user_id = ?`,
			rc.TenantID, rc.ActorID).Scan(&wsCnt); err != nil || wsCnt == 0 {
			return nil, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "ACTOR_NOT_WORKSPACE_MEMBER", "当前用户未加入任何工作空间")
		}
	}
	if _, err := s.EnsureTenantCalendars(ctx, rc.TenantID); err != nil {
		return nil, err
	}
	return s.listTenantCalendars(ctx, rc.TenantID)
}

// ListWorkspaceCalendars lists the tenant's calendars with their overrides and project usage counts.
func (s *DomainService) ListWorkspaceCalendars(ctx context.Context, rc reqctx.RequestContext, workspaceID string) ([]CalendarDTO, error) {
	if _, err := s.authorizeWorkspace(ctx, rc, workspaceID, "project:read", ""); err != nil {
		return nil, err
	}
	if _, err := s.EnsureTenantCalendars(ctx, rc.TenantID); err != nil {
		return nil, err
	}
	return s.listTenantCalendars(ctx, rc.TenantID)
}

func (s *DomainService) CreateCalendar(ctx context.Context, rc reqctx.RequestContext, workspaceID string, cmd CreateCalendarCmd) (*CalendarDTO, error) {
	if _, err := s.authorizeWorkspace(ctx, rc, workspaceID, "project:write", ""); err != nil {
		return nil, err
	}
	name, err := validateCalendarName(cmd.Name)
	if err != nil {
		return nil, err
	}
	code := strings.TrimSpace(cmd.Code)
	if code != "" && !calendarCodeRegex.MatchString(code) {
		return nil, calendarInputErr("INVALID_CALENDAR_CODE", "日历代号仅支持字母、数字、点、下划线与连字符，最长 64 个字符")
	}
	extra, err := normalizeOverrides(cmd.ExtraOverrides)
	if err != nil {
		return nil, err
	}
	mask := cmd.WorkweekMask
	baseID := strings.TrimSpace(cmd.BaseCalendarID)
	var baseOverrides []cpm.OverrideRule
	if baseID != "" {
		_, baseCfg, err := s.loadCompiledCalendar(ctx, rc.TenantID, baseID)
		if err != nil {
			return nil, err
		}
		baseOverrides = baseCfg.Overrides
		if mask == 0 {
			mask = baseCfg.WorkweekMask
		}
	}
	if err := validateWorkweekMask(mask); err != nil {
		return nil, err
	}
	overrides := mergeOverrides(baseOverrides, extra)
	if len(overrides) > maxCalendarOverrides {
		return nil, calendarInputErr("TOO_MANY_OVERRIDES", "例外日期数量超出上限")
	}

	calID, err := s.idGen.New(id.PrefixCalendar)
	if err != nil {
		return nil, err
	}
	if code == "" {
		code = calID
	}
	cfg := cpm.CalendarConfig{ID: calID, Code: code, Name: name, TimezoneIANA: defaultCalendarTZ, Version: 1, WorkweekMask: mask, Overrides: overrides}
	compiled, err := compileCalendarConfig(cfg)
	if err != nil {
		return nil, err
	}

	var created CalendarDTO
	err = s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		now := s.nowMs()
		if err := s.insertCalendarInTx(txCtx, tx, rc.TenantID, cfg, cmd.SetAsDefault, now); err != nil {
			return err
		}
		if err := s.appendCalendarAudit(txCtx, tx, rc, "calendar.create", "L1", events.TargetCalendar, calID, map[string]any{
			"calendarId":     calID,
			"code":           code,
			"name":           name,
			"workweekMask":   int(mask),
			"overrideCount":  len(overrides),
			"baseCalendarId": baseID,
			"setAsDefault":   cmd.SetAsDefault,
		}, now); err != nil {
			return err
		}
		var lErr error
		created, lErr = loadCalendarDTOInTx(txCtx, tx, rc.TenantID, calID)
		return lErr
	})
	if err != nil {
		return nil, err
	}
	s.putCachedCalendar(compiled)
	return &created, nil
}

// authorizeCalendarConsumers requires project:write on every schedulable project using calID, so a manager of one
// workspace cannot reshape the schedules of another workspace through a shared tenant calendar.
func (s *DomainService) authorizeCalendarConsumers(ctx context.Context, rc reqctx.RequestContext, calID string) error {
	if rc.PrincipalType == reqctx.PrincipalSystem {
		return nil
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, workspace_id FROM phg_projects WHERE tenant_id = ? AND calendar_id = ? AND status NOT IN ('archived', 'completed')`,
		rc.TenantID, calID)
	if err != nil {
		return err
	}
	type consumer struct{ projectID, workspaceID string }
	var consumers []consumer
	for rows.Next() {
		var c consumer
		if err := rows.Scan(&c.projectID, &c.workspaceID); err != nil {
			_ = rows.Close()
			return err
		}
		consumers = append(consumers, c)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	allowedWS := make(map[string]bool)
	for _, c := range consumers {
		// Keys/agents are also checked per project against their project whitelist.
		if ok, seen := allowedWS[c.workspaceID]; seen && !rc.IsKeyOrAgent() {
			if !ok {
				return calendarSharedOutsideScopeErr()
			}
			continue
		}
		_, aErr := s.authorizeWorkspace(ctx, rc, c.workspaceID, "project:write", c.projectID)
		allowedWS[c.workspaceID] = aErr == nil
		if aErr != nil {
			return calendarSharedOutsideScopeErr()
		}
	}
	return nil
}

func calendarSharedOutsideScopeErr() error {
	return errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "CALENDAR_SHARED_OUTSIDE_SCOPE",
		"该日历被您无权编辑的项目使用，请先为项目复制专属日历后再修改").WithDetail("reason", "shared_outside_scope")
}

// recomputeCalendarProjectsInTx recomputes every schedulable project bound to cal (archived and completed projects
// keep their frozen schedule) and publishes calendar.changed for each.
func (s *DomainService) recomputeCalendarProjectsInTx(ctx context.Context, tx db.Tx, rc reqctx.RequestContext, cal CalendarDTO, compiled *cpm.BitsetCalendar) ([]CalendarProjectRev, error) {
	rows, err := tx.QueryContext(ctx,
		`SELECT id, workspace_id FROM phg_projects WHERE tenant_id = ? AND calendar_id = ? AND status NOT IN ('archived', 'completed') ORDER BY id`,
		rc.TenantID, cal.ID)
	if err != nil {
		return nil, err
	}
	var affected []CalendarProjectRev
	for rows.Next() {
		var pr CalendarProjectRev
		if err := rows.Scan(&pr.ProjectID, &pr.WorkspaceID); err != nil {
			_ = rows.Close()
			return nil, err
		}
		affected = append(affected, pr)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range affected {
		delta, err := s.recomputeAndPersistInTx(ctx, tx, rc.TenantID, affected[i].ProjectID, compiled, nil)
		if err != nil {
			return nil, err
		}
		affected[i].Rev = delta.NewRev
		s.publishCalendarChanged(ctx, rc, affected[i].WorkspaceID, affected[i].ProjectID, cal, "", events.CalendarCauseUpdate, "", "", delta)
	}
	return affected, nil
}

// UpdateCalendar edits a custom calendar in place and recomputes every project using it when its working time
// changed. Builtin calendars only accept becoming the tenant default; edit a copy instead.
func (s *DomainService) UpdateCalendar(ctx context.Context, rc reqctx.RequestContext, workspaceID string, cmd UpdateCalendarCmd) (*CalendarUpdateResult, error) {
	if _, err := s.authorizeWorkspace(ctx, rc, workspaceID, "project:write", ""); err != nil {
		return nil, err
	}
	calID := strings.TrimSpace(cmd.CalendarID)
	var newName string
	if cmd.Name != nil {
		n, err := validateCalendarName(*cmd.Name)
		if err != nil {
			return nil, err
		}
		newName = n
	}
	if cmd.WorkweekMask != nil {
		if err := validateWorkweekMask(*cmd.WorkweekMask); err != nil {
			return nil, err
		}
	}
	var newOverrides []cpm.OverrideRule
	if cmd.Overrides != nil {
		ovs, err := normalizeOverrides(*cmd.Overrides)
		if err != nil {
			return nil, err
		}
		newOverrides = ovs
	}
	if err := s.authorizeCalendarConsumers(ctx, rc, calID); err != nil {
		return nil, err
	}

	out := CalendarUpdateResult{AffectedProjects: []CalendarProjectRev{}}
	var compiled *cpm.BitsetCalendar
	err := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		cur, err := loadCalendarDTOInTx(txCtx, tx, rc.TenantID, calID)
		if err != nil {
			return err
		}
		// The tenant always keeps one default; say so before the builtin guard, which would hide the real reason.
		if cmd.SetAsDefault != nil && !*cmd.SetAsDefault && cur.IsDefault {
			return calendarInputErr("DEFAULT_CALENDAR_REQUIRED", "请先将其他日历设为默认，再取消此日历的默认状态")
		}
		onlyMakeDefault := cmd.Name == nil && cmd.WorkweekMask == nil && cmd.Overrides == nil && cmd.SetAsDefault != nil && *cmd.SetAsDefault
		if cur.IsBuiltin && !onlyMakeDefault {
			return builtinCalendarReadonlyErr("系统预置工作日历不可直接修改，请先复制为自定义日历")
		}

		next := cur
		if cmd.Name != nil {
			next.Name = newName
		}
		if cmd.WorkweekMask != nil {
			next.WorkweekMask = *cmd.WorkweekMask
		}
		if cmd.Overrides != nil {
			next.Overrides = newOverrides
		}
		if cmd.SetAsDefault != nil {
			next.IsDefault = *cmd.SetAsDefault
		}
		next.Version = cur.Version + 1
		compiled, err = compileCalendarConfig(calendarConfigOf(next))
		if err != nil {
			return err
		}

		now := s.nowMs()
		if next.IsDefault && !cur.IsDefault {
			if _, err := tx.ExecContext(txCtx, `UPDATE phg_calendars SET is_default = 0, updated_at_ms = ? WHERE tenant_id = ? AND is_default = 1`, now, rc.TenantID); err != nil {
				return err
			}
		}
		ovBytes, err := json.Marshal(next.Overrides)
		if err != nil {
			return err
		}
		defFlag := 0
		if next.IsDefault {
			defFlag = 1
		}
		if _, err := tx.ExecContext(txCtx, `
			UPDATE phg_calendars
			SET name = ?, workweek_mask = ?, overrides_json = ?, is_default = ?, version = ?, updated_at_ms = ?
			WHERE tenant_id = ? AND id = ?`,
			next.Name, int(next.WorkweekMask), string(ovBytes), defFlag, next.Version, now, rc.TenantID, calID,
		); err != nil {
			return err
		}

		if !sameWorkingTime(cur.WorkweekMask, cur.Overrides, next.WorkweekMask, next.Overrides) {
			affected, err := s.recomputeCalendarProjectsInTx(txCtx, tx, rc, next, compiled)
			if err != nil {
				return err
			}
			if affected != nil {
				out.AffectedProjects = affected
			}
		}
		affectedIDs := make([]string, 0, len(out.AffectedProjects))
		for _, a := range out.AffectedProjects {
			affectedIDs = append(affectedIDs, a.ProjectID)
		}
		if err := s.appendCalendarAudit(txCtx, tx, rc, "calendar.update", "L2", events.TargetCalendar, calID, map[string]any{
			"calendarId":         calID,
			"name":               next.Name,
			"workweekMaskBefore": int(cur.WorkweekMask),
			"workweekMask":       int(next.WorkweekMask),
			"overrideCount":      len(next.Overrides),
			"isDefault":          next.IsDefault,
			"affectedProjectIds": affectedIDs,
		}, now); err != nil {
			return err
		}
		out.Calendar, err = loadCalendarDTOInTx(txCtx, tx, rc.TenantID, calID)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.putCachedCalendar(compiled)
	return &out, nil
}

// calendarUsersInTx lists the projects using calID that the actor may see; the rest are only counted.
func (s *DomainService) calendarUsersInTx(ctx context.Context, tx db.Tx, rc reqctx.RequestContext, calID string) ([]CalendarProjectRef, int, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT p.id, p.code, p.name, p.workspace_id,
		       CASE
		           WHEN wm.role IS NULL THEN 0
		           WHEN wm.role IN ('owner', 'admin') THEN 1
		           WHEN COALESCE(p.visibility, 'workspace') <> 'private' THEN 1
		           WHEN EXISTS (
		               SELECT 1 FROM phg_project_members pm
		               WHERE pm.tenant_id = p.tenant_id AND pm.project_id = p.id AND pm.user_id = ?
		           ) THEN 1
		           ELSE 0
		       END
		FROM phg_projects p
		LEFT JOIN phg_workspace_members wm
		  ON wm.tenant_id = p.tenant_id AND wm.workspace_id = p.workspace_id AND wm.user_id = ?
		WHERE p.tenant_id = ? AND p.calendar_id = ?
		ORDER BY p.created_at_ms ASC, p.id ASC`,
		rc.ActorID, rc.ActorID, rc.TenantID, calID)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = rows.Close() }()
	visible := make([]CalendarProjectRef, 0, 4)
	hidden := 0
	for rows.Next() {
		var ref CalendarProjectRef
		var canSee int
		if err := rows.Scan(&ref.ID, &ref.Code, &ref.Name, &ref.WorkspaceID, &canSee); err != nil {
			return nil, 0, err
		}
		if canSee == 1 || rc.PrincipalType == reqctx.PrincipalSystem {
			visible = append(visible, ref)
		} else {
			hidden++
		}
	}
	return visible, hidden, rows.Err()
}

// DeleteCalendar removes an unused custom calendar. Builtin, default and in-use calendars are refused; an in-use
// refusal lists the referencing projects the actor can see.
func (s *DomainService) DeleteCalendar(ctx context.Context, rc reqctx.RequestContext, workspaceID, calendarID string) error {
	if _, err := s.authorizeWorkspace(ctx, rc, workspaceID, "project:write", ""); err != nil {
		return err
	}
	return s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		cur, err := loadCalendarDTOInTx(txCtx, tx, rc.TenantID, calendarID)
		if err != nil {
			return err
		}
		if cur.IsBuiltin {
			return builtinCalendarReadonlyErr("系统预置工作日历不可删除")
		}
		if cur.IsDefault {
			return errs.New("PHG_CPM_CALENDAR_IN_USE", http.StatusConflict, "CANNOT_DELETE_DEFAULT_CALENDAR", "默认工作日历不可删除，请先将其他日历设为默认").
				WithDetail("reason", "default")
		}
		if cur.ProjectCount > 0 {
			projects, hidden, err := s.calendarUsersInTx(txCtx, tx, rc, calendarID)
			if err != nil {
				return err
			}
			return errs.New("PHG_CPM_CALENDAR_IN_USE", http.StatusConflict, "CALENDAR_BOUND_TO_PROJECTS", "该日历仍被项目使用，请先为这些项目切换日历").
				WithDetails(map[string]any{"reason": "in_use", "projects": projects, "hiddenProjectCount": hidden})
		}
		if _, err := tx.ExecContext(txCtx, `DELETE FROM phg_calendars WHERE tenant_id = ? AND id = ?`, rc.TenantID, calendarID); err != nil {
			return err
		}
		return s.appendCalendarAudit(txCtx, tx, rc, "calendar.delete", "L2", events.TargetCalendar, calendarID, map[string]any{
			"calendarId": calendarID,
			"code":       cur.Code,
			"name":       cur.Name,
		}, s.nowMs())
	})
}

// ============================================================================
// Project-scoped calendar operations (project settings & gantt day actions)
// ============================================================================

// cloneCalendarForProjectInTx inserts a project-specific copy of src (with overrides) and switches prj to it.
func (s *DomainService) cloneCalendarForProjectInTx(ctx context.Context, tx db.Tx, tenantID string, prj ProjectDTO, src cpm.CalendarConfig, overrides []cpm.OverrideRule, nowMs int64) (*cpm.BitsetCalendar, error) {
	calID, err := s.idGen.New(id.PrefixCalendar)
	if err != nil {
		return nil, err
	}
	tz := src.TimezoneIANA
	if tz == "" {
		tz = defaultCalendarTZ
	}
	cfg := cpm.CalendarConfig{
		ID:           calID,
		Code:         calID,
		Name:         cloneCalendarName(src.Name, prj.Name),
		TimezoneIANA: tz,
		Version:      1,
		WorkweekMask: src.WorkweekMask,
		Overrides:    overrides,
	}
	compiled, err := compileCalendarConfig(cfg)
	if err != nil {
		return nil, err
	}
	if err := s.insertCalendarInTx(ctx, tx, tenantID, cfg, false, nowMs); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE phg_projects SET calendar_id = ?, updated_at_ms = ? WHERE tenant_id = ? AND id = ?`,
		calID, nowMs, tenantID, prj.ID); err != nil {
		return nil, err
	}
	return compiled, nil
}

func (s *DomainService) loadProjectCalendarResultInTx(ctx context.Context, tx db.Tx, tenantID, projectID string, out *ProjectCalendarResult) error {
	prj, err := s.loadProjectInTx(ctx, tx, tenantID, projectID)
	if err != nil {
		return err
	}
	cal, err := loadCalendarDTOInTx(ctx, tx, tenantID, prj.CalendarID)
	if err != nil {
		return err
	}
	out.Project = prj
	out.Calendar = cal
	return nil
}

// SetProjectCalendar switches the project to another tenant calendar and recomputes its schedule.
func (s *DomainService) SetProjectCalendar(ctx context.Context, rc reqctx.RequestContext, projectID, calendarID string) (*ProjectCalendarResult, error) {
	if _, err := s.requireProjectPerm(ctx, rc, projectID, "project:write"); err != nil {
		return nil, err
	}
	calendarID = strings.TrimSpace(calendarID)
	if calendarID == "" {
		return nil, calendarInputErr("CALENDAR_ID_REQUIRED", "请选择工作日历")
	}
	var out ProjectCalendarResult
	err := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		prj, err := s.loadProjectInTx(txCtx, tx, rc.TenantID, projectID)
		if err != nil {
			return err
		}
		if err := requireProjectWritable(prj, "切换工作日历"); err != nil {
			return err
		}
		// Tenant-scoped lookup: another tenant's calendar ID is indistinguishable from a missing one.
		compiled, _, err := s.loadCompiledCalendarInTx(txCtx, tx, rc.TenantID, calendarID)
		if err != nil {
			return err
		}
		if prj.CalendarID != calendarID {
			now := s.nowMs()
			if _, err := tx.ExecContext(txCtx, `UPDATE phg_projects SET calendar_id = ?, updated_at_ms = ? WHERE tenant_id = ? AND id = ?`,
				calendarID, now, rc.TenantID, prj.ID); err != nil {
				return err
			}
			delta, err := s.recomputeAndPersistInTx(txCtx, tx, rc.TenantID, prj.ID, compiled, nil)
			if err != nil {
				return err
			}
			cal, err := loadCalendarDTOInTx(txCtx, tx, rc.TenantID, calendarID)
			if err != nil {
				return err
			}
			s.publishCalendarChanged(txCtx, rc, prj.WorkspaceID, prj.ID, cal, prj.CalendarID, events.CalendarCauseProjectSwitch, "", "", delta)
			if err := s.appendCalendarAudit(txCtx, tx, rc, "project.calendar_switch", "L2", events.TargetProject, prj.ID, map[string]any{
				"projectId":          prj.ID,
				"calendarId":         calendarID,
				"previousCalendarId": prj.CalendarID,
			}, now); err != nil {
				return err
			}
			out.Changed = true
		}
		return s.loadProjectCalendarResultInTx(txCtx, tx, rc.TenantID, prj.ID, &out)
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// CloneProjectCalendar gives the project its own copy of its current calendar so later edits stay local to it.
func (s *DomainService) CloneProjectCalendar(ctx context.Context, rc reqctx.RequestContext, projectID string) (*ProjectCalendarResult, error) {
	if _, err := s.requireProjectPerm(ctx, rc, projectID, "project:write"); err != nil {
		return nil, err
	}
	var out ProjectCalendarResult
	var compiled *cpm.BitsetCalendar
	err := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		prj, err := s.loadProjectInTx(txCtx, tx, rc.TenantID, projectID)
		if err != nil {
			return err
		}
		if err := requireProjectWritable(prj, "调整工作日历"); err != nil {
			return err
		}
		_, src, err := s.loadCompiledCalendarInTx(txCtx, tx, rc.TenantID, prj.CalendarID)
		if err != nil {
			return err
		}
		now := s.nowMs()
		compiled, err = s.cloneCalendarForProjectInTx(txCtx, tx, rc.TenantID, prj, src, src.Overrides, now)
		if err != nil {
			return err
		}
		// Same working time, but the project's calendar identity changed: bump rev so open sessions resync.
		delta, err := s.recomputeAndPersistInTx(txCtx, tx, rc.TenantID, prj.ID, compiled, nil)
		if err != nil {
			return err
		}
		if err := s.loadProjectCalendarResultInTx(txCtx, tx, rc.TenantID, prj.ID, &out); err != nil {
			return err
		}
		s.publishCalendarChanged(txCtx, rc, prj.WorkspaceID, prj.ID, out.Calendar, src.ID, events.CalendarCauseProjectClone, "", "", delta)
		out.Cloned = true
		out.Changed = true
		return s.appendCalendarAudit(txCtx, tx, rc, "project.calendar_clone", "L1", events.TargetProject, prj.ID, map[string]any{
			"projectId":        prj.ID,
			"calendarId":       out.Calendar.ID,
			"sourceCalendarId": src.ID,
		}, now)
	})
	if err != nil {
		return nil, err
	}
	s.putCachedCalendar(compiled)
	return &out, nil
}

// UpsertProjectCalendarOverride sets one date's working-time exception for the project (e.g. Saturday overtime or
// an ad-hoc day off). A calendar shared with other projects, builtin, or the tenant default is cloned for the
// project first so the change never leaks into other schedules. Repeating an identical upsert is a no-op.
func (s *DomainService) UpsertProjectCalendarOverride(ctx context.Context, rc reqctx.RequestContext, projectID string, ov cpm.OverrideRule) (*ProjectCalendarResult, error) {
	rule, err := normalizeOverrideRule(ov)
	if err != nil {
		return nil, err
	}
	return s.editProjectCalendarOverride(ctx, rc, projectID, rule, events.CalendarCauseOverrideUpsert, func(cur []cpm.OverrideRule) ([]cpm.OverrideRule, bool) {
		if i := slices.IndexFunc(cur, func(o cpm.OverrideRule) bool { return o.Date == rule.Date }); i >= 0 && cur[i] == rule {
			return nil, false
		}
		return mergeOverrides(cur, []cpm.OverrideRule{rule}), true
	})
}

// RemoveProjectCalendarOverride drops one date's exception from the project's calendar (cloning a shared calendar
// first, as for upserts). Removing a date without an override is a no-op.
func (s *DomainService) RemoveProjectCalendarOverride(ctx context.Context, rc reqctx.RequestContext, projectID, date string) (*ProjectCalendarResult, error) {
	d, err := validateOverrideDate(date)
	if err != nil {
		return nil, err
	}
	return s.editProjectCalendarOverride(ctx, rc, projectID, cpm.OverrideRule{Date: d}, events.CalendarCauseOverrideRemove, func(cur []cpm.OverrideRule) ([]cpm.OverrideRule, bool) {
		i := slices.IndexFunc(cur, func(o cpm.OverrideRule) bool { return o.Date == d })
		if i < 0 {
			return nil, false
		}
		return slices.Delete(slices.Clone(cur), i, i+1), true
	})
}

func (s *DomainService) editProjectCalendarOverride(
	ctx context.Context,
	rc reqctx.RequestContext,
	projectID string,
	rule cpm.OverrideRule,
	cause string,
	mutate func(cur []cpm.OverrideRule) ([]cpm.OverrideRule, bool),
) (*ProjectCalendarResult, error) {
	if _, err := s.requireProjectPerm(ctx, rc, projectID, "project:write"); err != nil {
		return nil, err
	}
	var out ProjectCalendarResult
	var compiled *cpm.BitsetCalendar
	err := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		prj, err := s.loadProjectInTx(txCtx, tx, rc.TenantID, projectID)
		if err != nil {
			return err
		}
		if err := requireProjectWritable(prj, "调整工作日历"); err != nil {
			return err
		}
		_, cfg, err := s.loadCompiledCalendarInTx(txCtx, tx, rc.TenantID, prj.CalendarID)
		if err != nil {
			return err
		}
		next, changed := mutate(cfg.Overrides)
		if !changed {
			return s.loadProjectCalendarResultInTx(txCtx, tx, rc.TenantID, prj.ID, &out)
		}
		if len(next) > maxCalendarOverrides {
			return calendarInputErr("TOO_MANY_OVERRIDES", "例外日期数量超出上限")
		}
		var otherUsers int
		if err := tx.QueryRowContext(txCtx, `SELECT COUNT(1) FROM phg_projects WHERE tenant_id = ? AND calendar_id = ? AND id <> ?`,
			rc.TenantID, cfg.ID, prj.ID).Scan(&otherUsers); err != nil {
			return err
		}
		now := s.nowMs()
		prevCalID := ""
		if cfg.IsBuiltin || cfg.IsDefault || otherUsers > 0 {
			compiled, err = s.cloneCalendarForProjectInTx(txCtx, tx, rc.TenantID, prj, cfg, next, now)
			if err != nil {
				return err
			}
			prevCalID = cfg.ID
			out.Cloned = true
		} else {
			cfg.Overrides = next
			cfg.Version++
			compiled, err = compileCalendarConfig(cfg)
			if err != nil {
				return err
			}
			ovBytes, err := json.Marshal(next)
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(txCtx, `UPDATE phg_calendars SET overrides_json = ?, version = ?, updated_at_ms = ? WHERE tenant_id = ? AND id = ?`,
				string(ovBytes), cfg.Version, now, rc.TenantID, cfg.ID); err != nil {
				return err
			}
		}
		delta, err := s.recomputeAndPersistInTx(txCtx, tx, rc.TenantID, prj.ID, compiled, nil)
		if err != nil {
			return err
		}
		if err := s.loadProjectCalendarResultInTx(txCtx, tx, rc.TenantID, prj.ID, &out); err != nil {
			return err
		}
		s.publishCalendarChanged(txCtx, rc, prj.WorkspaceID, prj.ID, out.Calendar, prevCalID, cause, rule.Date, rule.Mode, delta)
		out.Changed = true
		action := "project.calendar_override_set"
		if cause == events.CalendarCauseOverrideRemove {
			action = "project.calendar_override_remove"
		}
		return s.appendCalendarAudit(txCtx, tx, rc, action, "L1", events.TargetProject, prj.ID, map[string]any{
			"projectId":  prj.ID,
			"calendarId": out.Calendar.ID,
			"date":       rule.Date,
			"mode":       rule.Mode,
			"label":      rule.Label,
			"cloned":     out.Cloned,
		}, now)
	})
	if err != nil {
		return nil, err
	}
	s.putCachedCalendar(compiled)
	return &out, nil
}
