package cpm

import (
	"fmt"
	"strconv"
)

const (
	// EpochYear is the PhaseGrid civil calendar epoch (2020-01-01 Wednesday = dayIdx 0, slot 0).
	EpochYear = 2020
	// HorizonYears spans 30 years: 2020-01-01 through 2049-12-31 inclusive.
	HorizonYears = 30
	// MaxDays is the exact number of civil days in [2020-01-01, 2049-12-31] (includes 8 leap years).
	MaxDays = 10958
	// MaxSlots is the total number of half-day slots (0..21915; 21916 is the right-open horizon end).
	MaxSlots = MaxDays * 2
	// BitsetWords is the number of 64-bit words required to cover MaxSlots (343 * 8 = 2,744 Bytes).
	BitsetWords = (MaxSlots + 63) / 64

	epochDays1970To2020 = 18262
)

// Domain error codes frozen by D03 §8.1.
const (
	CodeCycleDetected                    = "PHG_CPM_CYCLE_DETECTED"
	CodeSelfDependency                   = "PHG_CPM_SELF_DEPENDENCY"
	CodeDuplicateDependency              = "PHG_CPM_DUPLICATE_DEPENDENCY"
	CodeSummaryDepUnsupported            = "PHG_CPM_SUMMARY_DEPENDENCY_UNSUPPORTED"
	CodeSummaryFinishConstraintForbidden = "PHG_CPM_SUMMARY_FINISH_CONSTRAINT_FORBIDDEN"
	CodeSummaryDirectReschedule          = "PHG_CPM_SUMMARY_DIRECT_RESCHEDULE"
	CodeCrossProjectDependency           = "PHG_CPM_CROSS_PROJECT_DEPENDENCY"
	CodeEmptyWorkingCalendar             = "PHG_CPM_EMPTY_WORKING_CALENDAR"
	CodeInvalidOverrideDate              = "PHG_CPM_INVALID_OVERRIDE_DATE"
	CodeHorizonOverflow                  = "PHG_CPM_HORIZON_OVERFLOW"
	CodeNegativeEpochUnderflow           = "PHG_CPM_NEGATIVE_EPOCH_UNDERFLOW"
	CodeInvalidLagRange                  = "PHG_CPM_INVALID_LAG_RANGE"
)

// SolverError represents a deterministic pure-domain scheduling or calendar error.
type SolverError struct {
	Code      string   `json:"code"`
	Reason    string   `json:"reason"`
	Message   string   `json:"message"`
	CyclePath []string `json:"cyclePath,omitempty"`
}

func (e *SolverError) Error() string {
	if e == nil {
		return "<nil>"
	}
	if e.Message != "" {
		return e.Code + " (" + e.Reason + "): " + e.Message
	}
	return e.Code + ": " + e.Reason
}

func isLeapYear(y int) bool {
	return (y%4 == 0 && y%100 != 0) || (y%400 == 0)
}

func daysInMonth(y, m int) int {
	switch m {
	case 1, 3, 5, 7, 8, 10, 12:
		return 31
	case 4, 6, 9, 11:
		return 30
	case 2:
		if isLeapYear(y) {
			return 29
		}
		return 28
	default:
		return 0
	}
}

// CivilToDayIdx converts a Gregorian date in [2020-01-01, 2049-12-31] to a 0-based day index
// using Howard Hinnant's pure-integer civil algorithm (zero timezone/libc dependencies).
func CivilToDayIdx(y, m, d int) (int, error) {
	if y < EpochYear || y >= EpochYear+HorizonYears || m < 1 || m > 12 || d < 1 || d > daysInMonth(y, m) {
		return 0, &SolverError{
			Code:    CodeInvalidOverrideDate,
			Reason:  "DATE_OUT_OF_HORIZON_2020_2049",
			Message: fmt.Sprintf("日期 %04d-%02d-%02d 超出 2020-2049 有效纪元范围或非法", y, m, d),
		}
	}
	yr := y
	if m <= 2 {
		yr--
	}
	era := yr / 400
	yoe := yr - era*400
	mp := m + 9
	if m > 2 {
		mp = m - 3
	}
	doy := (153*mp+2)/5 + d - 1
	doe := yoe*365 + yoe/4 - yoe/100 + doy
	daysSince1970 := era*146097 + doe - 719468
	return daysSince1970 - epochDays1970To2020, nil
}

// DayIdxToCivil converts a day index relative to 2020-01-01 back to Gregorian (year, month, day).
func DayIdxToCivil(dayIdx int) (year, month, day int) {
	z := dayIdx + epochDays1970To2020 + 719468
	era := z / 146097
	if z < 0 && z%146097 != 0 {
		era--
	}
	doe := z - era*146097
	yoe := (doe - doe/1460 + doe/36524 - doe/146096) / 365
	y := yoe + era*400
	doy := doe - (365*yoe + yoe/4 - yoe/100)
	mp := (5*doy + 2) / 153
	d := doy - (153*mp+2)/5 + 1
	m := mp + 3
	if mp >= 10 {
		m = mp - 9
	}
	if m <= 2 {
		y++
	}
	return y, m, d
}

// CivilToSlot maps (year, month, day, isPM) to a half-day slot in [0, 21915].
func CivilToSlot(year, month, day int, isPM bool) (int, error) {
	dayIdx, err := CivilToDayIdx(year, month, day)
	if err != nil {
		return 0, err
	}
	slot := dayIdx * 2
	if isPM {
		slot++
	}
	return slot, nil
}

// SlotToCivil maps a half-day slot back to (year, month, day, isPM).
func SlotToCivil(slot int) (year, month, day int, isPM bool) {
	dayIdx := slot >> 1
	isPM = (slot & 1) == 1
	year, month, day = DayIdxToCivil(dayIdx)
	return year, month, day, isPM
}

// WeekdayOfDayIdx returns 0=Sunday, 1=Monday, ..., 6=Saturday (2020-01-01 is Wednesday = 3).
func WeekdayOfDayIdx(dayIdx int) int {
	wd := (dayIdx + 3) % 7
	if wd < 0 {
		wd += 7
	}
	return wd
}

// ParseISODateToDayIdx parses strict "YYYY-MM-DD" into a day index in [0, MaxDays-1].
func ParseISODateToDayIdx(isoDate string) (int, error) {
	if len(isoDate) != 10 || isoDate[4] != '-' || isoDate[7] != '-' {
		return 0, &SolverError{
			Code:    CodeInvalidOverrideDate,
			Reason:  "DATE_OUT_OF_HORIZON_2020_2049",
			Message: "日期格式必须为 YYYY-MM-DD",
		}
	}
	y, errY := strconv.Atoi(isoDate[0:4])
	m, errM := strconv.Atoi(isoDate[5:7])
	d, errD := strconv.Atoi(isoDate[8:10])
	if errY != nil || errM != nil || errD != nil {
		return 0, &SolverError{
			Code:    CodeInvalidOverrideDate,
			Reason:  "DATE_OUT_OF_HORIZON_2020_2049",
			Message: "日期包含非法数字",
		}
	}
	return CivilToDayIdx(y, m, d)
}

// ISODateToSlot parses "YYYY-MM-DD" and half ("AM" / "PM" / "") into a half-day slot.
func ISODateToSlot(isoDate string, half string) (int, error) {
	dayIdx, err := ParseISODateToDayIdx(isoDate)
	if err != nil {
		return 0, err
	}
	switch half {
	case "", "AM", "am":
		return dayIdx * 2, nil
	case "PM", "pm":
		return dayIdx*2 + 1, nil
	default:
		return 0, &SolverError{
			Code:    CodeInvalidOverrideDate,
			Reason:  "INVALID_HALF_DAY_SPECIFIER",
			Message: "半天标识仅支持 AM 或 PM",
		}
	}
}

// FormatDayIdxISODate formats dayIdx as "YYYY-MM-DD".
func FormatDayIdxISODate(dayIdx int) string {
	y, m, d := DayIdxToCivil(dayIdx)
	var buf [10]byte
	buf[0] = byte('0' + (y/1000)%10)
	buf[1] = byte('0' + (y/100)%10)
	buf[2] = byte('0' + (y/10)%10)
	buf[3] = byte('0' + y%10)
	buf[4] = '-'
	buf[5] = byte('0' + (m/10)%10)
	buf[6] = byte('0' + m%10)
	buf[7] = '-'
	buf[8] = byte('0' + (d/10)%10)
	buf[9] = byte('0' + d%10)
	return string(buf[:])
}

// SlotToISODate converts a half-day slot to ("YYYY-MM-DD", "AM"|"PM").
func SlotToISODate(slot int) (isoDate string, half string) {
	y, m, d, isPM := SlotToCivil(slot)
	var buf [10]byte
	buf[0] = byte('0' + (y/1000)%10)
	buf[1] = byte('0' + (y/100)%10)
	buf[2] = byte('0' + (y/10)%10)
	buf[3] = byte('0' + y%10)
	buf[4] = '-'
	buf[5] = byte('0' + (m/10)%10)
	buf[6] = byte('0' + m%10)
	buf[7] = '-'
	buf[8] = byte('0' + (d/10)%10)
	buf[9] = byte('0' + d%10)
	if isPM {
		return string(buf[:]), "PM"
	}
	return string(buf[:]), "AM"
}
