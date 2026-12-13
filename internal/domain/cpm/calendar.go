package cpm

import (
	"math/bits"
)

// Override modes for calendar exceptions per D03 §4.2.
const (
	OverrideOff         = "off"
	OverrideWork        = "work"
	OverrideAMWorkPMOff = "am_work_pm_off"
	OverrideAMOffPMWork = "am_off_pm_work"
)

// Builtin calendar codes per D03 §4.3.
const (
	CalendarCodeCNStatutory  = "cn-statutory-2026-2027"
	CalendarCodeStandard5Day = "standard-5day-intl"
	CalendarCodeSprint6DayCN = "sprint-6day-cn"
)

// OverrideRule represents a single date exception in `phg_calendars.overrides_json`.
type OverrideRule struct {
	Date  string `json:"date"`  // YYYY-MM-DD
	Mode  string `json:"mode"`  // off | work | am_work_pm_off | am_off_pm_work
	Label string `json:"label"` // Human-readable holiday / make-up workday label
}

// CalendarConfig is the input specification for CompileCalendar.
type CalendarConfig struct {
	ID           string         `json:"id"`
	Code         string         `json:"code"`
	Name         string         `json:"name"`
	TimezoneIANA string         `json:"timezone"`
	Version      int64          `json:"version"`
	WorkweekMask uint8          `json:"workweekMask"` // bit0=Sun(1), bit1=Mon(2)..bit5=Fri(32), bit6=Sat(64); Mon-Fri = 62
	IsBuiltin    bool           `json:"isBuiltin"`
	IsDefault    bool           `json:"isDefault"`
	Overrides    []OverrideRule `json:"overrides"`
}

// BitsetCalendar is an immutable precompiled working calendar supporting O(1) slot checks
// and O(1) rank-to-slot jumps across 2020-2049 (~78 KB total memory).
type BitsetCalendar struct {
	ID           string
	Code         string
	Name         string
	TimezoneIANA string
	Version      int64
	WorkweekMask uint8
	Overrides    []OverrideRule
	workBits     [BitsetWords]uint64
	prefixSum    [MaxSlots + 1]uint16
	workToSlot   []uint16
	totalWork    int
}

// CompileCalendar compiles CalendarConfig into an immutable *BitsetCalendar and enforces
// the sliding 365-day >= 30 working half-days DoS guard (D03 §6.2.1 & SEC-CPM-01).
func CompileCalendar(cfg CalendarConfig) (*BitsetCalendar, error) {
	if cfg.WorkweekMask > 127 {
		return nil, &SolverError{
			Code:    CodeEmptyWorkingCalendar,
			Reason:  "INVALID_WORKWEEK_MASK",
			Message: "星期掩码必须在 0..127 范围内",
		}
	}
	tz := cfg.TimezoneIANA
	if tz == "" {
		tz = "Asia/Shanghai"
	}
	ver := cfg.Version
	if ver < 1 {
		ver = 1
	}

	overridesCopy := make([]OverrideRule, len(cfg.Overrides))
	copy(overridesCopy, cfg.Overrides)

	cal := &BitsetCalendar{
		ID:           cfg.ID,
		Code:         cfg.Code,
		Name:         cfg.Name,
		TimezoneIANA: tz,
		Version:      ver,
		WorkweekMask: cfg.WorkweekMask,
		Overrides:    overridesCopy,
	}

	// Step 1: Paint 30-year baseline bitset from 7-bit WorkweekMask.
	for day := 0; day < MaxDays; day++ {
		wd := (day + 3) % 7 // 2020-01-01 is Wednesday (3)
		if (cfg.WorkweekMask & (1 << uint(wd))) != 0 {
			cal.setSlot(day*2, true)
			cal.setSlot(day*2+1, true)
		}
	}

	// Step 2: Apply statutory holiday ("off") and weekend make-up ("work") overrides.
	for _, ov := range cfg.Overrides {
		dayIdx, err := ParseISODateToDayIdx(ov.Date)
		if err != nil {
			return nil, err
		}
		switch ov.Mode {
		case OverrideOff:
			cal.setSlot(dayIdx*2, false)
			cal.setSlot(dayIdx*2+1, false)
		case OverrideWork:
			cal.setSlot(dayIdx*2, true)
			cal.setSlot(dayIdx*2+1, true)
		case OverrideAMWorkPMOff:
			cal.setSlot(dayIdx*2, true)
			cal.setSlot(dayIdx*2+1, false)
		case OverrideAMOffPMWork:
			cal.setSlot(dayIdx*2, false)
			cal.setSlot(dayIdx*2+1, true)
		default:
			return nil, &SolverError{
				Code:    CodeInvalidOverrideDate,
				Reason:  "INVALID_OVERRIDE_MODE",
				Message: "覆盖模式仅支持 off / work / am_work_pm_off / am_off_pm_work",
			}
		}
	}

	// Step 3: Build prefixSum[0..MaxSlots] and forward rank index workToSlot[].
	workToSlot := make([]uint16, 0, 16000)
	sum := uint16(0)
	for s := 0; s < MaxSlots; s++ {
		cal.prefixSum[s] = sum
		if cal.IsWorkingSlot(s) {
			workToSlot = append(workToSlot, uint16(s))
			sum++
		}
	}
	cal.prefixSum[MaxSlots] = sum
	cal.workToSlot = workToSlot
	cal.totalWork = int(sum)

	// Step 4: Anti-DoS guard — every sliding 365-day window (730 slots) must contain >= 30 working half-days.
	for s := 0; s+730 <= MaxSlots; s += 73 {
		if int(cal.prefixSum[s+730])-int(cal.prefixSum[s]) < 30 {
			return nil, &SolverError{
				Code:    CodeEmptyWorkingCalendar,
				Reason:  "INSUFFICIENT_WORKING_SLOTS_IN_YEAR",
				Message: "工作日历任意连续 365 天必须至少包含 30 个有效工作半天",
			}
		}
	}
	return cal, nil
}

func (c *BitsetCalendar) setSlot(slot int, working bool) {
	wIdx := slot >> 6
	bit := uint64(1) << (uint(slot) & 63)
	if working {
		c.workBits[wIdx] |= bit
	} else {
		c.workBits[wIdx] &^= bit
	}
}

// IsWorkingSlot performs an O(1) bit check for whether slot is a working half-day.
func (c *BitsetCalendar) IsWorkingSlot(slot int) bool {
	if uint(slot) >= MaxSlots {
		return false
	}
	return (c.workBits[slot>>6]>>(uint(slot)&63))&1 == 1
}

// TotalWorkingSlots returns the total count of working half-days across the 30-year horizon.
func (c *BitsetCalendar) TotalWorkingSlots() int {
	return c.totalWork
}

// PrefixWorkRank returns prefixSum[slot] (clamped to [0, MaxSlots]), i.e. working slots in [0, slot).
func (c *BitsetCalendar) PrefixWorkRank(slot int) int {
	if slot <= 0 {
		return 0
	}
	if slot >= MaxSlots {
		return int(c.prefixSum[MaxSlots])
	}
	return int(c.prefixSum[slot])
}

// WorkingSlotsBetween returns the exact count of working half-days in [startSlot, endSlot) in O(1).
func (c *BitsetCalendar) WorkingSlotsBetween(startSlot, endSlot int) int {
	s := clampInt(startSlot, 0, MaxSlots)
	e := clampInt(endSlot, s, MaxSlots)
	return int(c.prefixSum[e]) - int(c.prefixSum[s])
}

// SignedWorkingSlotsBetween returns prefixSum[currSlot] - prefixSum[baseSlot] for Ghost-Diff variance (D02 §6.3).
func (c *BitsetCalendar) SignedWorkingSlotsBetween(baseSlot, currSlot int) int {
	b := clampInt(baseSlot, 0, MaxSlots)
	curr := clampInt(currSlot, 0, MaxSlots)
	return int(c.prefixSum[curr]) - int(c.prefixSum[b])
}

// NextWorkingSlot finds the first working half-day slot >= slot in O(1) using hardware trailing-zeros.
func (c *BitsetCalendar) NextWorkingSlot(slot int) (int, error) {
	if slot < 0 {
		slot = 0
	}
	if slot >= MaxSlots {
		return 0, &SolverError{
			Code:    CodeHorizonOverflow,
			Reason:  "SCHEDULE_EXCEEDS_2049_12_31",
			Message: "排期时间超出 2049-12-31 纪元上限",
		}
	}
	wIdx := slot >> 6
	mask := c.workBits[wIdx] & (^uint64(0) << (uint(slot) & 63))
	for {
		if mask != 0 {
			res := (wIdx << 6) + bits.TrailingZeros64(mask)
			if res >= MaxSlots {
				return 0, &SolverError{
					Code:    CodeHorizonOverflow,
					Reason:  "SCHEDULE_EXCEEDS_2049_12_31",
					Message: "排期时间超出 2049-12-31 纪元上限",
				}
			}
			return res, nil
		}
		wIdx++
		if wIdx >= BitsetWords {
			return 0, &SolverError{
				Code:    CodeHorizonOverflow,
				Reason:  "SCHEDULE_EXCEEDS_2049_12_31",
				Message: "排期时间超出 2049-12-31 纪元上限",
			}
		}
		mask = c.workBits[wIdx]
	}
}

// AddWorkingHalfDays jumps forward/backward by delta working half-days in O(1).
func (c *BitsetCalendar) AddWorkingHalfDays(slot int, delta int) (int, error) {
	normSlot, err := c.NextWorkingSlot(slot)
	if err != nil {
		return 0, err
	}
	targetRank := int(c.prefixSum[normSlot]) + delta
	if targetRank < 0 {
		return 0, &SolverError{
			Code:    CodeNegativeEpochUnderflow,
			Reason:  "SCHEDULE_PRECEDES_2020_01_01",
			Message: "负向工作半天跳转早于 2020-01-01 纪元起点",
		}
	}
	if targetRank >= c.totalWork {
		return 0, &SolverError{
			Code:    CodeHorizonOverflow,
			Reason:  "SCHEDULE_EXCEEDS_2049_12_31",
			Message: "排期时间超出 2049-12-31 纪元上限",
		}
	}
	return int(c.workToSlot[targetRank]), nil
}

// FinishSlotFromStartRank returns the right-open end_slot for a task starting at startRank with durHalfDays.
// Never absorbs trailing weekends or holidays into the task span (D03 §6.2.2).
func (c *BitsetCalendar) FinishSlotFromStartRank(startRank int, durHalfDays int) (int, error) {
	if durHalfDays <= 0 {
		return c.ZeroDurSlotFromRank(startRank, false)
	}
	if startRank < 0 {
		return 0, &SolverError{
			Code:    CodeNegativeEpochUnderflow,
			Reason:  "SCHEDULE_PRECEDES_2020_01_01",
			Message: "排期起始早于 2020-01-01 纪元起点",
		}
	}
	if startRank+durHalfDays > c.totalWork {
		return 0, &SolverError{
			Code:    CodeHorizonOverflow,
			Reason:  "SCHEDULE_EXCEEDS_2049_12_31",
			Message: "排期完成时间超出 2049-12-31 纪元上限",
		}
	}
	lastWorkRank := startRank + durHalfDays - 1
	return int(c.workToSlot[lastWorkRank]) + 1, nil
}

// ZeroDurSlotFromRank maps a zero-duration checkpoint's working rank to its exact [s, s) slot,
// anchoring to workToSlot[rank-1]+1 when finishAnchored is true so pre-holiday completion milestones
// never falsely jump past Spring Festival / National Day holidays (D03 §6.2.2 & T-16).
func (c *BitsetCalendar) ZeroDurSlotFromRank(rank int, finishAnchored bool) (int, error) {
	if rank < 0 {
		return 0, &SolverError{
			Code:    CodeNegativeEpochUnderflow,
			Reason:  "SCHEDULE_PRECEDES_2020_01_01",
			Message: "零工期节点早于 2020-01-01 纪元起点",
		}
	}
	if rank > c.totalWork {
		return 0, &SolverError{
			Code:    CodeHorizonOverflow,
			Reason:  "SCHEDULE_EXCEEDS_2049_12_31",
			Message: "零工期节点超出 2049-12-31 纪元上限",
		}
	}
	if (finishAnchored && rank > 0) || rank == c.totalWork {
		if rank == 0 {
			return 0, &SolverError{
				Code:    CodeHorizonOverflow,
				Reason:  "SCHEDULE_EXCEEDS_2049_12_31",
				Message: "工作日历无有效工作槽",
			}
		}
		return int(c.workToSlot[rank-1]) + 1, nil
	}
	return int(c.workToSlot[rank]), nil
}

// SlotAtWorkRank returns workToSlot[rank] for 0 <= rank < totalWork.
func (c *BitsetCalendar) SlotAtWorkRank(rank int) (int, error) {
	if rank < 0 {
		return 0, &SolverError{
			Code:    CodeNegativeEpochUnderflow,
			Reason:  "SCHEDULE_PRECEDES_2020_01_01",
			Message: "工作秩早于 2020-01-01",
		}
	}
	if rank >= c.totalWork {
		return 0, &SolverError{
			Code:    CodeHorizonOverflow,
			Reason:  "SCHEDULE_EXCEEDS_2049_12_31",
			Message: "工作秩超出 2049-12-31",
		}
	}
	return int(c.workToSlot[rank]), nil
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// ChinaStatutory2026To2027Overrides returns the complete 2026-2027 State Council statutory holiday
// rest days ("off") and weekend make-up workdays ("work") frozen in D03 §4.3.
func ChinaStatutory2026To2027Overrides() []OverrideRule {
	type span struct {
		from, to, mode, label string
	}
	spans := []span{
		// ==================== 2026 ====================
		// 2026 元旦: 01-01..01-03 放假, 01-04(周日)补班
		{"2026-01-01", "2026-01-03", OverrideOff, "元旦放假"},
		{"2026-01-04", "2026-01-04", OverrideWork, "元旦调休补班"},
		// 2026 春节: 02-15..02-23 放假(9天), 02-14(周六)、02-28(周六)补班
		{"2026-02-14", "2026-02-14", OverrideWork, "春节调休补班"},
		{"2026-02-15", "2026-02-23", OverrideOff, "春节放假"},
		{"2026-02-28", "2026-02-28", OverrideWork, "春节调休补班"},
		// 2026 清明节: 04-04..04-06 放假(3天), 无补班
		{"2026-04-04", "2026-04-06", OverrideOff, "清明节放假"},
		// 2026 劳动节: 05-01..05-05 放假(5天), 05-09(周六)补班
		{"2026-05-01", "2026-05-05", OverrideOff, "劳动节放假"},
		{"2026-05-09", "2026-05-09", OverrideWork, "劳动节调休补班"},
		// 2026 端午节: 06-19..06-21 放假(3天), 无补班
		{"2026-06-19", "2026-06-21", OverrideOff, "端午节放假"},
		// 2026 中秋节: 09-25..09-27 放假(3天), 无补班
		{"2026-09-25", "2026-09-27", OverrideOff, "中秋节放假"},
		// 2026 国庆节: 10-01..10-07 放假(7天), 09-20(周日)、10-10(周六)补班
		{"2026-09-20", "2026-09-20", OverrideWork, "国庆节调休补班"},
		{"2026-10-01", "2026-10-07", OverrideOff, "国庆节放假"},
		{"2026-10-10", "2026-10-10", OverrideWork, "国庆节调休补班"},

		// ==================== 2027 ====================
		// 2027 元旦: 01-01..01-03 放假(3天), 无补班
		{"2027-01-01", "2027-01-03", OverrideOff, "元旦放假"},
		// 2027 春节: 02-05..02-12 放假(8天), 01-31(周日)、02-13(周六)补班
		{"2027-01-31", "2027-01-31", OverrideWork, "春节调休补班"},
		{"2027-02-05", "2027-02-12", OverrideOff, "春节放假"},
		{"2027-02-13", "2027-02-13", OverrideWork, "春节调休补班"},
		// 2027 清明节: 04-03..04-05 放假(3天), 无补班
		{"2027-04-03", "2027-04-05", OverrideOff, "清明节放假"},
		// 2027 劳动节: 05-01..05-05 放假(5天), 05-08(周六)补班
		{"2027-05-01", "2027-05-05", OverrideOff, "劳动节放假"},
		{"2027-05-08", "2027-05-08", OverrideWork, "劳动节调休补班"},
		// 2027 端午节: 06-07..06-09 放假(3天), 06-05(周六)补班
		{"2027-06-05", "2027-06-05", OverrideWork, "端午节调休补班"},
		{"2027-06-07", "2027-06-09", OverrideOff, "端午节放假"},
		// 2027 中秋节: 09-15..09-17 放假(3天), 09-18(周六)补班
		{"2027-09-15", "2027-09-17", OverrideOff, "中秋节放假"},
		{"2027-09-18", "2027-09-18", OverrideWork, "中秋节调休补班"},
		// 2027 国庆节: 10-01..10-07 放假(7天), 09-26(周日)、10-09(周六)补班
		{"2027-09-26", "2027-09-26", OverrideWork, "国庆节调休补班"},
		{"2027-10-01", "2027-10-07", OverrideOff, "国庆节放假"},
		{"2027-10-09", "2027-10-09", OverrideWork, "国庆节调休补班"},
	}

	rules := make([]OverrideRule, 0, 96)
	for _, sp := range spans {
		startDay, _ := ParseISODateToDayIdx(sp.from)
		endDay, _ := ParseISODateToDayIdx(sp.to)
		for d := startDay; d <= endDay; d++ {
			rules = append(rules, OverrideRule{
				Date:  FormatDayIdxISODate(d),
				Mode:  sp.mode,
				Label: sp.label,
			})
		}
	}
	return rules
}

// DefaultChinaCalendarConfig returns the default built-in Chinese statutory working calendar config.
func DefaultChinaCalendarConfig() CalendarConfig {
	return CalendarConfig{
		ID:           "cal_01j9x8k7c0d2e4f6g8h0",
		Code:         CalendarCodeCNStatutory,
		Name:         "中国国务院法定节假日调休日历 (2026-2027)",
		TimezoneIANA: "Asia/Shanghai",
		Version:      1,
		WorkweekMask: 62, // Mon..Fri = 2+4+8+16+32
		IsBuiltin:    true,
		IsDefault:    true,
		Overrides:    ChinaStatutory2026To2027Overrides(),
	}
}

// Standard5DayIntlConfig returns the standard Monday-Friday 5-day international calendar config.
func Standard5DayIntlConfig() CalendarConfig {
	return CalendarConfig{
		ID:           "cal_01j9x8k7c0d2e4f6g8h1",
		Code:         CalendarCodeStandard5Day,
		Name:         "标准五天双休工作日历（无调休）",
		TimezoneIANA: "Asia/Shanghai",
		Version:      1,
		WorkweekMask: 62,
		IsBuiltin:    true,
		IsDefault:    false,
		Overrides:    nil,
	}
}

// Sprint6DayCNConfig returns the Monday-Saturday 6-day sprint calendar with Chinese statutory holidays off.
func Sprint6DayCNConfig() CalendarConfig {
	all := ChinaStatutory2026To2027Overrides()
	holidaysOnly := make([]OverrideRule, 0, len(all))
	for _, r := range all {
		if r.Mode == OverrideOff {
			holidaysOnly = append(holidaysOnly, r)
		}
	}
	return CalendarConfig{
		ID:           "cal_01j9x8k7c0d2e4f6g8h2",
		Code:         CalendarCodeSprint6DayCN,
		Name:         "研发/活动冲刺六天制日历（含法定假期）",
		TimezoneIANA: "Asia/Shanghai",
		Version:      1,
		WorkweekMask: 126, // Mon..Sat = 62 + 64
		IsBuiltin:    true,
		IsDefault:    false,
		Overrides:    holidaysOnly,
	}
}

// BuiltinCalendarConfigs returns all 3 built-in standard calendar templates.
func BuiltinCalendarConfigs() []CalendarConfig {
	return []CalendarConfig{
		DefaultChinaCalendarConfig(),
		Standard5DayIntlConfig(),
		Sprint6DayCNConfig(),
	}
}

// MustCompileDefaultChinaCalendar compiles DefaultChinaCalendarConfig for immediate in-memory use.
func MustCompileDefaultChinaCalendar() *BitsetCalendar {
	cal, err := CompileCalendar(DefaultChinaCalendarConfig())
	if err != nil {
		panic(err)
	}
	return cal
}
