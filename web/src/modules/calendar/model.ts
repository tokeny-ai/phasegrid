// Pure calendar editing model shared by the settings section, the workspace page and the gantt menu.

import {
  MAX_DAYS,
  civilToDayIdx,
  dayIdxToCivil,
  type BitsetCalendar,
} from '../../calendar/bitsetCalendar';
import type { CalendarOverride, CalendarOverrideMode } from '../../types/domain';
import type { CalendarBlockingProject, WorkspaceCalendarDTO } from './types';

// ---------------------------------------------------------------------------------------------
// Workweek mask (bit0 = Sunday .. bit6 = Saturday, same as cpm.CalendarConfig.WorkweekMask)
// ---------------------------------------------------------------------------------------------

export const ALL_DAYS_MASK = 0x7f;

/** Weekday bits in display order Monday..Sunday. */
export const WEEKDAY_DISPLAY: ReadonlyArray<{ bit: number; short: string; label: string }> = [
  { bit: 1, short: '一', label: '周一' },
  { bit: 2, short: '二', label: '周二' },
  { bit: 3, short: '三', label: '周三' },
  { bit: 4, short: '四', label: '周四' },
  { bit: 5, short: '五', label: '周五' },
  { bit: 6, short: '六', label: '周六' },
  { bit: 0, short: '日', label: '周日' },
];

const WEEKDAY_LABEL_BY_BIT = ['周日', '周一', '周二', '周三', '周四', '周五', '周六'] as const;

export interface WorkweekPreset {
  id: '5' | '6' | '7';
  label: string;
  hint: string;
  mask: number;
}

export const WORKWEEK_PRESETS: readonly WorkweekPreset[] = [
  { id: '5', label: '5 天', hint: '周一至周五', mask: 62 },
  { id: '6', label: '6 天', hint: '周一至周六', mask: 126 },
  { id: '7', label: '7 天', hint: '每天工作', mask: 127 },
];

export function normalizeMask(mask: number): number {
  return mask & ALL_DAYS_MASK;
}

export function isWeekdayWorking(mask: number, bit: number): boolean {
  return (mask & (1 << bit)) !== 0;
}

/** Flips one weekday; refuses to clear the last working day (the server rejects an empty week). */
export function toggleWeekday(mask: number, bit: number): number {
  const next = normalizeMask(mask) ^ (1 << bit);
  return next === 0 ? normalizeMask(mask) : next;
}

export function countWorkdays(mask: number): number {
  let n = 0;
  for (let b = 0; b < 7; b++) if (isWeekdayWorking(mask, b)) n++;
  return n;
}

export function matchWorkweekPreset(mask: number): WorkweekPreset | undefined {
  const m = normalizeMask(mask);
  return WORKWEEK_PRESETS.find((p) => p.mask === m);
}

/** Human summary of a mask in Mon..Sun order, e.g. 「周一至周六」 or 「周一、周三、周五」. */
export function describeWorkweek(mask: number): string {
  const m = normalizeMask(mask);
  if (m === 0) return '无工作日';
  if (m === ALL_DAYS_MASK) return '每天工作';
  const days = WEEKDAY_DISPLAY.filter((d) => isWeekdayWorking(m, d.bit));
  // A contiguous Mon-based run reads better as a range.
  const firstIdx = WEEKDAY_DISPLAY.findIndex((d) => d.bit === days[0].bit);
  const contiguous = days.every((d, i) => WEEKDAY_DISPLAY[firstIdx + i]?.bit === d.bit);
  if (contiguous && days.length >= 3) {
    return `${days[0].label}至${days[days.length - 1].label}`;
  }
  return days.map((d) => d.label).join('、');
}

/** 「周六」 for a YYYY-MM-DD date; empty for an invalid one. */
export function weekdayLabelOfIso(date: string): string {
  if (!isValidIsoDate(date)) return '';
  const [y, m, d] = date.split('-').map(Number);
  return WEEKDAY_LABEL_BY_BIT[dayIdxToCivil(civilToDayIdx(y, m, d)).weekday];
}

// ---------------------------------------------------------------------------------------------
// Override (exception day) list
// ---------------------------------------------------------------------------------------------

export const OVERRIDE_MODE_META: Record<
  CalendarOverrideMode,
  { label: string; short: string; tone: string }
> = {
  off: { label: '休息（全天）', short: '休息', tone: 'bg-rose-50 text-rose-700 border-rose-200' },
  work: { label: '上班（全天）', short: '上班', tone: 'bg-emerald-50 text-emerald-700 border-emerald-200' },
  am_work_pm_off: {
    label: '上午上班 / 下午休息',
    short: '上午班',
    tone: 'bg-amber-50 text-amber-700 border-amber-200',
  },
  am_off_pm_work: {
    label: '上午休息 / 下午上班',
    short: '下午班',
    tone: 'bg-amber-50 text-amber-700 border-amber-200',
  },
};

export const OVERRIDE_MODES = Object.keys(OVERRIDE_MODE_META) as CalendarOverrideMode[];

export const MIN_OVERRIDE_DATE = '2020-01-01';
export const MAX_OVERRIDE_DATE = '2049-12-31';
export const MAX_OVERRIDE_LABEL_RUNES = 32;

function isValidIsoDate(date: string): boolean {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(date);
  if (!m) return false;
  const y = Number(m[1]);
  const mo = Number(m[2]);
  const d = Number(m[3]);
  const dt = new Date(Date.UTC(y, mo - 1, d));
  return dt.getUTCFullYear() === y && dt.getUTCMonth() === mo - 1 && dt.getUTCDate() === d;
}

/** Mirrors the server validation so the editor can explain a rejection before saving. */
export function validateOverride(ov: CalendarOverride): string | null {
  if (!isValidIsoDate(ov.date)) return '请选择有效日期';
  if (ov.date < MIN_OVERRIDE_DATE || ov.date > MAX_OVERRIDE_DATE) {
    return '日期须在 2020-01-01 至 2049-12-31 之间';
  }
  if (!OVERRIDE_MODES.includes(ov.mode)) return '请选择例外类型';
  if ([...ov.label].length > MAX_OVERRIDE_LABEL_RUNES) {
    return `备注不超过 ${MAX_OVERRIDE_LABEL_RUNES} 个字`;
  }
  return null;
}

function byDate(a: CalendarOverride, b: CalendarOverride): number {
  return a.date < b.date ? -1 : a.date > b.date ? 1 : 0;
}

/** Inserts or replaces the override for `ov.date`; the result is date-sorted and deduped. */
export function upsertOverride(
  list: readonly CalendarOverride[],
  ov: CalendarOverride
): CalendarOverride[] {
  const next = list.filter((x) => x.date !== ov.date);
  next.push({ date: ov.date, mode: ov.mode, label: ov.label.trim() });
  return next.sort(byDate);
}

export function removeOverride(
  list: readonly CalendarOverride[],
  date: string
): CalendarOverride[] {
  return list.filter((x) => x.date !== date);
}

export function sortOverrides(list: readonly CalendarOverride[]): CalendarOverride[] {
  return [...list].sort(byDate);
}

export function sameOverrides(
  a: readonly CalendarOverride[],
  b: readonly CalendarOverride[]
): boolean {
  if (a.length !== b.length) return false;
  const sa = sortOverrides(a);
  const sb = sortOverrides(b);
  return sa.every(
    (x, i) => x.date === sb[i].date && x.mode === sb[i].mode && x.label === sb[i].label
  );
}

// ---------------------------------------------------------------------------------------------
// Shared calendar edit decision
// ---------------------------------------------------------------------------------------------

export type CalendarEditChoice = 'clone' | 'direct' | 'cancel';

export interface CalendarEditDecision {
  /** Whether the user must choose before the edit is applied. */
  prompt: boolean;
  /** Whether 「直接修改」 is offered (builtin calendars can only be copied). */
  allowDirect: boolean;
  defaultChoice: Exclude<CalendarEditChoice, 'cancel'>;
  message: string;
}

export function decideCalendarEdit(
  cal: Pick<WorkspaceCalendarDTO, 'isBuiltin' | 'projectCount'>
): CalendarEditDecision {
  if (cal.isBuiltin) {
    return {
      prompt: true,
      allowDirect: false,
      defaultChoice: 'clone',
      message:
        cal.projectCount > 1
          ? `内置日历不可直接修改，且该日历被 ${cal.projectCount} 个项目共用，请复制后修改`
          : '内置日历不可直接修改，请复制后修改',
    };
  }
  if (cal.projectCount > 1) {
    return {
      prompt: true,
      allowDirect: true,
      defaultChoice: 'clone',
      message: `该日历被 ${cal.projectCount} 个项目共用，修改会影响它们`,
    };
  }
  return { prompt: false, allowDirect: true, defaultChoice: 'direct', message: '' };
}

// ---------------------------------------------------------------------------------------------
// Delete guard
// ---------------------------------------------------------------------------------------------

export function calendarDeleteBlockReason(
  cal: Pick<WorkspaceCalendarDTO, 'isBuiltin' | 'isDefault' | 'projectCount'>
): string | null {
  if (cal.isBuiltin) return '内置日历不可删除';
  if (cal.isDefault) return '默认日历不可删除，请先将其他日历设为默认';
  if (cal.projectCount > 0) return `仍有 ${cal.projectCount} 个项目在使用，请先为它们切换日历`;
  return null;
}

/** Explains a server-side delete refusal (details of the 403/409 envelope). */
export function describeDeleteRefusal(details: Record<string, unknown>): string {
  const reason = String(details.reason ?? '');
  if (reason === 'builtin') return '内置日历不可删除';
  if (reason === 'default') return '默认日历不可删除';
  if (reason === 'in_use') {
    const projects = Array.isArray(details.projects)
      ? (details.projects as CalendarBlockingProject[])
      : [];
    const hidden = Number(details.hiddenProjectCount ?? 0);
    const names = projects.map((p) => `「${p.name}」`).join('、');
    const parts = [names ? `仍被${names}使用` : ''];
    if (hidden > 0) parts.push(`另有 ${hidden} 个你无权访问的项目在使用`);
    return parts.filter(Boolean).join('，') || '仍有项目在使用该日历';
  }
  return '';
}

// ---------------------------------------------------------------------------------------------
// Gantt blank-slot day actions
// ---------------------------------------------------------------------------------------------

export type DayCalendarAction =
  | { kind: 'upsert'; id: string; label: string; overrides: CalendarOverride[] }
  | { kind: 'remove'; id: string; label: string; date: string };

export const OVERTIME_LABEL = '加班';
export const REST_LABEL = '休息';
export const SIX_DAY_LABEL = '六天工作制';

function dayIso(dayIdx: number): string {
  const { year, month, day } = dayIdxToCivil(dayIdx);
  return `${year}-${String(month).padStart(2, '0')}-${String(day).padStart(2, '0')}`;
}

function dayCaption(dayIdx: number): string {
  const { month, day, weekday } = dayIdxToCivil(dayIdx);
  return `${String(month).padStart(2, '0')}-${String(day).padStart(2, '0')}（${WEEKDAY_LABEL_BY_BIT[weekday]}）`;
}

/**
 * Calendar actions for the day under the cursor of the gantt blank-slot menu. Each action carries
 * the exact override payload sent to `/calendar/overrides`, so the menu only renders them.
 */
export function buildDayCalendarActions(cal: BitsetCalendar, slot: number): DayCalendarAction[] {
  const dayIdx = slot >> 1;
  if (dayIdx < 0 || dayIdx >= MAX_DAYS) return [];
  const date = dayIso(dayIdx);
  const caption = dayCaption(dayIdx);
  const am = cal.isWorkingSlot(dayIdx * 2);
  const pm = cal.isWorkingSlot(dayIdx * 2 + 1);
  const existing = cal.overrides.find((o) => o.date === date);
  const actions: DayCalendarAction[] = [];

  if (!(am && pm)) {
    actions.push({
      kind: 'upsert',
      id: 'overtime',
      label: `将 ${caption}设为加班日`,
      overrides: [{ date, mode: 'work', label: OVERTIME_LABEL }],
    });
  }
  if (am || pm) {
    actions.push({
      kind: 'upsert',
      id: 'rest',
      label: `将 ${caption}设为休息日`,
      overrides: [{ date, mode: 'off', label: REST_LABEL }],
    });
  }
  if (existing) {
    actions.push({
      kind: 'remove',
      id: 'clear',
      label: `取消该日例外（${existing.label || OVERRIDE_MODE_META[existing.mode].short}）`,
      date,
    });
  }

  // Mon..Sat of the clicked week; explicit holidays stay off, only weekly rest days become work.
  const { weekday } = dayIdxToCivil(dayIdx);
  const monday = dayIdx - ((weekday + 6) % 7);
  const weekFill: CalendarOverride[] = [];
  for (let d = monday; d < monday + 6; d++) {
    if (d < 0 || d >= MAX_DAYS) continue;
    const iso = dayIso(d);
    const ov = cal.overrides.find((o) => o.date === iso);
    if (ov?.mode === 'off') continue;
    if (cal.isWorkingSlot(d * 2) && cal.isWorkingSlot(d * 2 + 1)) continue;
    weekFill.push({ date: iso, mode: 'work', label: SIX_DAY_LABEL });
  }
  if (weekFill.length > 0) {
    actions.push({ kind: 'upsert', id: 'six-day-week', label: '该周改为 6 天工作制', overrides: weekFill });
  }
  return actions;
}
