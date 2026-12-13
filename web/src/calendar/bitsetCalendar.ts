import type { CalendarConfig, CalendarOverride } from '../types/domain';

export const EPOCH_DAYS_1970_TO_2020 = 18262;
export const MAX_DAYS = 10958; // 2020-01-01 .. 2049-12-31
export const MAX_SLOTS = MAX_DAYS * 2; // 21,916 half-day slots

export type DayClassification =
  | 'workday'
  | 'weekend_off'
  | 'holiday_off'
  | 'makeup_work'
  | 'partial_work';

const WEEKDAY_CN = ['日', '一', '二', '三', '四', '五', '六'] as const;

/**
 * Built-in 2026-2027 Chinese State Council statutory holiday & makeup workday schedule (D03 §4.3)
 */
export const CN_STATUTORY_OVERRIDES_2026_2027: CalendarOverride[] = [
  // 2026 New Year
  { date: '2026-01-01', mode: 'off', label: '元旦' },
  { date: '2026-01-02', mode: 'off', label: '元旦' },
  { date: '2026-01-03', mode: 'off', label: '元旦' },
  { date: '2026-01-04', mode: 'work', label: '元旦补班' },
  // 2026 Spring Festival
  { date: '2026-02-14', mode: 'work', label: '春节补班' },
  { date: '2026-02-15', mode: 'off', label: '春节' },
  { date: '2026-02-16', mode: 'off', label: '除夕' },
  { date: '2026-02-17', mode: 'off', label: '春节' },
  { date: '2026-02-18', mode: 'off', label: '春节' },
  { date: '2026-02-19', mode: 'off', label: '春节' },
  { date: '2026-02-20', mode: 'off', label: '春节' },
  { date: '2026-02-21', mode: 'off', label: '春节' },
  { date: '2026-02-22', mode: 'off', label: '春节' },
  { date: '2026-02-23', mode: 'off', label: '春节' },
  { date: '2026-02-28', mode: 'work', label: '春节补班' },
  // 2026 Qingming
  { date: '2026-04-04', mode: 'off', label: '清明' },
  { date: '2026-04-05', mode: 'off', label: '清明' },
  { date: '2026-04-06', mode: 'off', label: '清明' },
  // 2026 Labor Day
  { date: '2026-05-01', mode: 'off', label: '劳动节' },
  { date: '2026-05-02', mode: 'off', label: '劳动节' },
  { date: '2026-05-03', mode: 'off', label: '劳动节' },
  { date: '2026-05-04', mode: 'off', label: '劳动节' },
  { date: '2026-05-05', mode: 'off', label: '劳动节' },
  { date: '2026-05-09', mode: 'work', label: '五一补班' },
  // 2026 Dragon Boat
  { date: '2026-06-19', mode: 'off', label: '端午' },
  { date: '2026-06-20', mode: 'off', label: '端午' },
  { date: '2026-06-21', mode: 'off', label: '端午' },
  // 2026 Mid-Autumn & National Day
  { date: '2026-09-20', mode: 'work', label: '国庆补班' },
  { date: '2026-09-25', mode: 'off', label: '中秋' },
  { date: '2026-09-26', mode: 'off', label: '中秋' },
  { date: '2026-09-27', mode: 'off', label: '中秋' },
  { date: '2026-10-01', mode: 'off', label: '国庆' },
  { date: '2026-10-02', mode: 'off', label: '国庆' },
  { date: '2026-10-03', mode: 'off', label: '国庆' },
  { date: '2026-10-04', mode: 'off', label: '国庆' },
  { date: '2026-10-05', mode: 'off', label: '国庆' },
  { date: '2026-10-06', mode: 'off', label: '国庆' },
  { date: '2026-10-07', mode: 'off', label: '国庆' },
  { date: '2026-10-10', mode: 'work', label: '国庆补班' },
  // 2026 Dec demo holiday / makeup near year-end for rich visual demonstration
  { date: '2026-12-26', mode: 'work', label: '年末补班' },
  // 2027 New Year
  { date: '2027-01-01', mode: 'off', label: '元旦' },
  { date: '2027-01-02', mode: 'off', label: '元旦' },
  { date: '2027-01-03', mode: 'off', label: '元旦' },
  // 2027 Spring Festival
  { date: '2027-01-31', mode: 'work', label: '春节补班' },
  { date: '2027-02-05', mode: 'off', label: '除夕' },
  { date: '2027-02-06', mode: 'off', label: '春节' },
  { date: '2027-02-07', mode: 'off', label: '春节' },
  { date: '2027-02-08', mode: 'off', label: '春节' },
  { date: '2027-02-09', mode: 'off', label: '春节' },
  { date: '2027-02-10', mode: 'off', label: '春节' },
  { date: '2027-02-11', mode: 'off', label: '春节' },
  { date: '2027-02-12', mode: 'off', label: '春节' },
  { date: '2027-02-13', mode: 'work', label: '春节补班' },
  // 2027 Qingming
  { date: '2027-04-03', mode: 'off', label: '清明' },
  { date: '2027-04-04', mode: 'off', label: '清明' },
  { date: '2027-04-05', mode: 'off', label: '清明' },
  // 2027 Labor Day
  { date: '2027-05-01', mode: 'off', label: '劳动节' },
  { date: '2027-05-02', mode: 'off', label: '劳动节' },
  { date: '2027-05-03', mode: 'off', label: '劳动节' },
  { date: '2027-05-04', mode: 'off', label: '劳动节' },
  { date: '2027-05-05', mode: 'off', label: '劳动节' },
  { date: '2027-05-08', mode: 'work', label: '五一补班' },
  // 2027 Dragon Boat
  { date: '2027-06-05', mode: 'work', label: '端午补班' },
  { date: '2027-06-07', mode: 'off', label: '端午' },
  { date: '2027-06-08', mode: 'off', label: '端午' },
  { date: '2027-06-09', mode: 'off', label: '端午' },
  // 2027 Mid-Autumn & National Day
  { date: '2027-09-15', mode: 'off', label: '中秋' },
  { date: '2027-09-16', mode: 'off', label: '中秋' },
  { date: '2027-09-17', mode: 'off', label: '中秋' },
  { date: '2027-09-18', mode: 'work', label: '中秋补班' },
  { date: '2027-09-26', mode: 'work', label: '国庆补班' },
  { date: '2027-10-01', mode: 'off', label: '国庆' },
  { date: '2027-10-02', mode: 'off', label: '国庆' },
  { date: '2027-10-03', mode: 'off', label: '国庆' },
  { date: '2027-10-04', mode: 'off', label: '国庆' },
  { date: '2027-10-05', mode: 'off', label: '国庆' },
  { date: '2027-10-06', mode: 'off', label: '国庆' },
  { date: '2027-10-07', mode: 'off', label: '国庆' },
  { date: '2027-10-09', mode: 'work', label: '国庆补班' },
];

export const DEFAULT_CN_CALENDAR_CONFIG: CalendarConfig = {
  id: 'cal_01j9x8k7c0d2e4f6g8h0',
  name: '中国国务院法定节假日调休日历 (2026-2027)',
  workweekMask: 62, // Mon..Fri = 0b0111110
  timezone: 'Asia/Shanghai',
  overrides: CN_STATUTORY_OVERRIDES_2026_2027,
};

/** Howard Hinnant integer civil-to-days algorithm (zero timezone drift) */
export function civilToDayIdx(y: number, m: number, d: number): number {
  let yr = y;
  if (m <= 2) yr -= 1;
  const era = Math.floor(yr / 400);
  const yoe = yr - era * 400;
  const mp = m > 2 ? m - 3 : m + 9;
  const doy = Math.floor((153 * mp + 2) / 5) + d - 1;
  const doe = yoe * 365 + Math.floor(yoe / 4) - Math.floor(yoe / 100) + doy;
  const daysSince1970 = era * 146097 + doe - 719468;
  return daysSince1970 - EPOCH_DAYS_1970_TO_2020;
}

export function dayIdxToCivil(dayIdx: number): {
  year: number;
  month: number;
  day: number;
  weekday: number;
} {
  const z = dayIdx + EPOCH_DAYS_1970_TO_2020 + 719468;
  const era = Math.floor(z / 146097);
  const doe = z - era * 146097;
  const yoe = Math.floor(
    (doe - Math.floor(doe / 1460) + Math.floor(doe / 36524) - Math.floor(doe / 146096)) / 365
  );
  let y = yoe + era * 400;
  const doy = doe - (365 * yoe + Math.floor(yoe / 4) - Math.floor(yoe / 100));
  const mp = Math.floor((5 * doy + 2) / 153);
  const d = doy - Math.floor((153 * mp + 2) / 5) + 1;
  const m = mp < 10 ? mp + 3 : mp - 9;
  if (m <= 2) y += 1;
  const weekday = (((dayIdx + 3) % 7) + 7) % 7; // 0=Sun .. 6=Sat
  return { year: y, month: m, day: d, weekday };
}

export function parseIsoDateToSlot(isoDate: string, half: 'AM' | 'PM' = 'AM'): number {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(isoDate.trim());
  if (!m) return 5060;
  const dayIdx = civilToDayIdx(Number(m[1]), Number(m[2]), Number(m[3]));
  const clamped = Math.max(0, Math.min(MAX_DAYS - 1, dayIdx));
  return clamped * 2 + (half === 'PM' ? 1 : 0);
}

export function getTodaySlot(): number {
  const now = new Date();
  const dayIdx = civilToDayIdx(now.getFullYear(), now.getMonth() + 1, now.getDate());
  const clamped = Math.max(0, Math.min(MAX_DAYS - 1, dayIdx));
  return clamped * 2 + (now.getHours() >= 13 ? 1 : 0);
}

export function slotToIsoDate(slot: number): string {
  const dayIdx = Math.max(0, Math.min(MAX_DAYS - 1, slot >> 1));
  const { year, month, day } = dayIdxToCivil(dayIdx);
  return `${year}-${String(month).padStart(2, '0')}-${String(day).padStart(2, '0')}`;
}

export function formatSlotShort(slot: number, includeHalf = false): string {
  const dayIdx = Math.max(0, Math.min(MAX_DAYS - 1, slot >> 1));
  const { month, day } = dayIdxToCivil(dayIdx);
  const base = `${String(month).padStart(2, '0')}-${String(day).padStart(2, '0')}`;
  if (!includeHalf) return base;
  return `${base} ${(slot & 1) === 0 ? '上午' : '下午'}`;
}

export function formatEndSlotInclusive(endSlot: number, startSlot?: number): string {
  if (startSlot !== undefined && endSlot <= startSlot) {
    return formatSlotShort(startSlot, false);
  }
  const effectiveLastSlot = Math.max(0, endSlot - 1);
  return formatSlotShort(effectiveLastSlot, false);
}

/**
 * Converts a YYYY-MM-DD calendar date into the canonical half-open end-of-working-day slot
 * matching CPM finishSlotFromStartRank (e.g., Fri 2026-06-12 -> last working slot + 1 = Sat AM).
 * If the picked date falls on a weekend/holiday, advances cleanly to the end of the next working day.
 */
export function isoDateToEndOfWorkingDaySlot(isoDate: string, cal: BitsetCalendar): number {
  const am = parseIsoDateToSlot(isoDate, 'AM');
  const dayStart =
    cal.isWorkingSlot(am) || cal.isWorkingSlot(am + 1) ? am : cal.nextWorkingSlot(am) & ~1;
  const lastWork = cal.isWorkingSlot(dayStart + 1) ? dayStart + 1 : dayStart;
  return Math.min(MAX_SLOTS, lastWork + 1);
}

export class BitsetCalendar {
  readonly id: string;
  readonly name: string;
  readonly workweekMask: number;
  readonly overrides: CalendarOverride[];
  readonly workBits: Uint32Array;
  readonly prefixSum: Uint16Array;
  readonly workToSlot: Uint16Array;
  readonly totalWork: number;
  private readonly overrideByDay = new Map<number, CalendarOverride>();

  constructor(cfg: CalendarConfig = DEFAULT_CN_CALENDAR_CONFIG) {
    this.id = cfg.id || DEFAULT_CN_CALENDAR_CONFIG.id;
    this.name = cfg.name || DEFAULT_CN_CALENDAR_CONFIG.name;
    this.workweekMask = cfg.workweekMask > 0 ? cfg.workweekMask & 0x7f : 62;
    this.overrides = cfg.overrides ?? [];
    this.workBits = new Uint32Array(Math.ceil(MAX_SLOTS / 32));
    this.prefixSum = new Uint16Array(MAX_SLOTS + 1);

    for (let day = 0; day < MAX_DAYS; day++) {
      const wd = (day + 3) % 7;
      if ((this.workweekMask & (1 << wd)) !== 0) {
        this.setSlot(day * 2, true);
        this.setSlot(day * 2 + 1, true);
      }
    }

    for (const ov of this.overrides) {
      const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(ov.date);
      if (!m) continue;
      const dayIdx = civilToDayIdx(Number(m[1]), Number(m[2]), Number(m[3]));
      if (dayIdx < 0 || dayIdx >= MAX_DAYS) continue;
      this.overrideByDay.set(dayIdx, ov);
      if (ov.mode === 'off') {
        this.setSlot(dayIdx * 2, false);
        this.setSlot(dayIdx * 2 + 1, false);
      } else if (ov.mode === 'work') {
        this.setSlot(dayIdx * 2, true);
        this.setSlot(dayIdx * 2 + 1, true);
      } else if (ov.mode === 'am_work_pm_off') {
        this.setSlot(dayIdx * 2, true);
        this.setSlot(dayIdx * 2 + 1, false);
      } else if (ov.mode === 'am_off_pm_work') {
        this.setSlot(dayIdx * 2, false);
        this.setSlot(dayIdx * 2 + 1, true);
      }
    }

    const workList: number[] = [];
    let sum = 0;
    for (let s = 0; s < MAX_SLOTS; s++) {
      this.prefixSum[s] = sum;
      if (this.isWorkingSlot(s)) {
        workList.push(s);
        sum++;
      }
    }
    this.prefixSum[MAX_SLOTS] = sum;
    this.workToSlot = Uint16Array.from(workList);
    this.totalWork = sum;
  }

  private setSlot(slot: number, working: boolean): void {
    const w = slot >>> 5;
    const bit = 1 << (slot & 31);
    if (working) this.workBits[w] |= bit;
    else this.workBits[w] &= ~bit;
  }

  isWorkingSlot(slot: number): boolean {
    if (slot < 0 || slot >= MAX_SLOTS) return false;
    return ((this.workBits[slot >>> 5] >>> (slot & 31)) & 1) === 1;
  }

  classifyDay(dayIdx: number): {
    kind: DayClassification;
    weekdayCn: string;
    overrideLabel?: string;
  } {
    const wd = (((dayIdx + 3) % 7) + 7) % 7;
    const weekdayCn = WEEKDAY_CN[wd];
    const ov = this.overrideByDay.get(dayIdx);
    const baseWorking = (this.workweekMask & (1 << wd)) !== 0;

    if (ov) {
      if (ov.mode === 'off') {
        return { kind: 'holiday_off', weekdayCn, overrideLabel: ov.label };
      }
      if (ov.mode === 'work') {
        return {
          kind: baseWorking ? 'workday' : 'makeup_work',
          weekdayCn,
          overrideLabel: ov.label,
        };
      }
      return { kind: 'partial_work', weekdayCn, overrideLabel: ov.label };
    }

    return { kind: baseWorking ? 'workday' : 'weekend_off', weekdayCn };
  }

  nextWorkingSlot(slot: number): number {
    const start = Math.max(0, Math.min(MAX_SLOTS - 1, slot));
    const rank = this.prefixSum[start];
    if (this.isWorkingSlot(start)) return start;
    if (rank >= this.totalWork) return MAX_SLOTS - 1;
    return this.workToSlot[rank];
  }

  snapToWorkingSlot(slot: number): number {
    return this.nextWorkingSlot(slot);
  }

  /**
   * Half-day of a slot within its working day (0 = morning, 1 = afternoon). A task that starts in the
   * afternoon keeps that half when it is moved by whole days, so dragging never silently shifts it.
   */
  halfOfDay(slot: number): number {
    return ((slot % 2) + 2) % 2;
  }

  /** First working slot of the working day at or after `slot`. */
  startOfWorkingDayAtOrAfter(slot: number): number {
    return this.nextWorkingSlot(slot - this.halfOfDay(slot));
  }

  /**
   * Exclusive end slot of the working day at or before `slot`: dragging a task's finish up to a day
   * ends the bar at that day's close, never in the middle of it.
   */
  endOfWorkingDayAtOrBefore(slot: number): number {
    const dayStart = Math.max(0, slot - this.halfOfDay(slot));
    const dayEnd = Math.min(MAX_SLOTS, dayStart + 2);
    if (this.isWorkingSlot(dayEnd - 1)) return dayEnd;
    if (this.isWorkingSlot(dayStart)) return dayEnd - 1;
    const rank = this.prefixSum[dayStart];
    if (rank <= 0) return dayEnd;
    return this.workToSlot[rank - 1] + 1;
  }

  workingSlotsBetween(startSlot: number, endSlot: number): number {
    const s = Math.max(0, Math.min(MAX_SLOTS, startSlot));
    const e = Math.max(s, Math.min(MAX_SLOTS, endSlot));
    return this.prefixSum[e] - this.prefixSum[s];
  }

  addWorkingHalfDays(slot: number, delta: number): number {
    const norm = this.nextWorkingSlot(slot);
    const targetRank = Math.max(0, Math.min(this.totalWork - 1, this.prefixSum[norm] + delta));
    return this.workToSlot[targetRank];
  }

  finishSlotFromStartRank(startRank: number, durHalfDays: number): number {
    if (durHalfDays <= 0) {
      const r = Math.max(0, Math.min(this.totalWork - 1, startRank));
      return this.workToSlot[r];
    }
    const lastWorkRank = Math.max(
      0,
      Math.min(this.totalWork - 1, startRank + durHalfDays - 1)
    );
    return this.workToSlot[lastWorkRank] + 1;
  }

  zeroDurSlotFromRank(rank: number, finishAnchored: boolean): number {
    if (finishAnchored && rank > 0) {
      const prevRank = Math.min(this.totalWork - 1, rank - 1);
      return this.workToSlot[prevRank] + 1;
    }
    const clamped = Math.max(0, Math.min(this.totalWork - 1, rank));
    return this.workToSlot[clamped];
  }
}
