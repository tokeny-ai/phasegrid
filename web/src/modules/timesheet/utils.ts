import {
  NON_PROJECT_CATEGORIES,
  TIMESHEET_CATEGORY_META,
  type AssignableTaskDTO,
  type TimesheetCategory,
  type TimesheetEntryDTO,
} from './types';

const WEEKDAY_LABELS = ['周一', '周二', '周三', '周四', '周五', '周六', '周日'] as const;

export interface WeekDayColumn {
  date: string; // YYYY-MM-DD
  weekdayLabel: string;
  shortDate: string; // MM/DD
  isWeekend: boolean;
  isToday: boolean;
}

export interface WeeklyGridCell {
  minutes: number;
  entries: TimesheetEntryDTO[];
  note: string;
}

export interface WeeklyGridRow {
  rowKey: string;
  kind: 'task' | 'category';
  category: TimesheetCategory;
  projectId?: string;
  projectCode?: string;
  projectName?: string;
  taskId?: string;
  title: string;
  plannedHours?: number;
  loggedMinutesTotal?: number;
  cells: Record<string, WeeklyGridCell>;
  rowTotalMinutes: number;
}

export interface WeeklyGridModel {
  taskRows: WeeklyGridRow[];
  categoryRows: WeeklyGridRow[];
  dailyTotals: Record<string, number>;
  grandTotalMinutes: number;
}

function pad2(n: number): string {
  return n < 10 ? `0${n}` : String(n);
}

/** Formats a local Date into YYYY-MM-DD without UTC drift. */
export function toLocalISODate(d: Date): string {
  return `${d.getFullYear()}-${pad2(d.getMonth() + 1)}-${pad2(d.getDate())}`;
}

/** Parses YYYY-MM-DD into a local Date at noon (avoids DST boundary shifts). */
export function parseISODateLocal(iso: string): Date | null {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(iso.trim());
  if (!m) return null;
  const y = Number(m[1]);
  const mo = Number(m[2]);
  const day = Number(m[3]);
  const d = new Date(y, mo - 1, day, 12, 0, 0, 0);
  if (d.getFullYear() !== y || d.getMonth() !== mo - 1 || d.getDate() !== day) {
    return null;
  }
  return d;
}

/** Returns the ISO Monday (YYYY-MM-DD) for the given Date or YYYY-MM-DD string. */
export function getMondayISO(input?: Date | string): string {
  const base =
    typeof input === 'string'
      ? parseISODateLocal(input) ?? new Date()
      : input
      ? new Date(input.getFullYear(), input.getMonth(), input.getDate(), 12, 0, 0, 0)
      : new Date();
  const wd = base.getDay(); // 0=Sun, 1=Mon, ..., 6=Sat
  const offset = (wd + 6) % 7;
  const mon = new Date(base.getFullYear(), base.getMonth(), base.getDate() - offset, 12, 0, 0, 0);
  return toLocalISODate(mon);
}

/** Shifts a YYYY-MM-DD Monday date by deltaWeeks weeks. */
export function shiftWeekISO(mondayISO: string, deltaWeeks: number): string {
  const d = parseISODateLocal(mondayISO) ?? new Date();
  const next = new Date(d.getFullYear(), d.getMonth(), d.getDate() + deltaWeeks * 7, 12, 0, 0, 0);
  return getMondayISO(next);
}

/** Builds the 7 Mon..Sun column descriptors for a given weekStart. */
export function getWeekDays(mondayISO: string, todayISO?: string): WeekDayColumn[] {
  const start = parseISODateLocal(getMondayISO(mondayISO)) ?? new Date();
  const today = todayISO ?? toLocalISODate(new Date());
  const out: WeekDayColumn[] = [];
  for (let i = 0; i < 7; i++) {
    const cur = new Date(start.getFullYear(), start.getMonth(), start.getDate() + i, 12, 0, 0, 0);
    const iso = toLocalISODate(cur);
    out.push({
      date: iso,
      weekdayLabel: WEEKDAY_LABELS[i],
      shortDate: `${pad2(cur.getMonth() + 1)}/${pad2(cur.getDate())}`,
      isWeekend: i >= 5,
      isToday: iso === today,
    });
  }
  return out;
}

/** Formats minutes to clean decimal hours string (e.g. 90 -> "1.5", 480 -> "8", 45 -> "0.75"). */
export function formatMinutesToHours(minutes: number): string {
  if (!Number.isFinite(minutes) || minutes <= 0) return '0';
  const hrs = Math.round((minutes / 60) * 100) / 100;
  return String(hrs);
}

/** Formats hours to 1 decimal place for KPI cards and labels (e.g. 12.5 -> "12.5", 8 -> "8.0"). */
export function formatHoursFixed1(hours: number): string {
  if (!Number.isFinite(hours)) return '0.0';
  return (Math.round(hours * 100) / 100).toFixed(1);
}

/**
 * Parses a user-entered hour string (e.g. "1.5", "4", "0.25", "2h") into integer minutes (0..1440).
 * Empty string returns 0 (clear cell). Invalid or out-of-range input returns null.
 */
export function parseHoursInputToMinutes(raw: string): number | null {
  const cleaned = raw.trim().replace(/[hH小时]+$/g, '').trim();
  if (cleaned === '') return 0;
  if (!/^\d+(\.\d{0,2})?$/.test(cleaned)) return null;
  const val = Number(cleaned);
  if (!Number.isFinite(val) || val < 0 || val > 24) return null;
  const mins = Math.round(val * 60);
  if (mins > 1440) return null;
  return mins;
}

/**
 * Planned hours formula matching backend (D09 §2.1 & §7):
 * overrideTenths/10 if set, else durationHalfDays * 4 * allocationPct / 100.
 */
export function computeTaskPlannedHours(
  durationHalfDays: number,
  allocationPct: number,
  plannedHoursOverrideTenths?: number
): number {
  if (plannedHoursOverrideTenths !== undefined && plannedHoursOverrideTenths !== null) {
    if (plannedHoursOverrideTenths <= 0) return 0;
    return Math.round(plannedHoursOverrideTenths) / 10;
  }
  if (durationHalfDays <= 0 || allocationPct <= 0) return 0;
  return Math.round(durationHalfDays * 4 * (allocationPct / 100) * 100) / 100;
}

/** Formats elapsed seconds into HH:MM:SS for the live timer display. */
export function formatTimerDuration(elapsedSec: number): string {
  const total = Math.max(0, Math.floor(elapsedSec));
  const h = Math.floor(total / 3600);
  const m = Math.floor((total % 3600) / 60);
  const s = total % 60;
  return `${pad2(h)}:${pad2(m)}:${pad2(s)}`;
}

/** Converts recorded timer seconds to loggable minutes (minimum 1m when > 0, capped at 1440m). */
export function secondsToLogMinutes(elapsedSec: number): number {
  if (elapsedSec <= 0) return 0;
  const mins = Math.max(1, Math.round(elapsedSec / 60));
  return Math.min(1440, mins);
}

/** Returns default [firstDayOfMonth, lastDayOfMonth] YYYY-MM-DD range. */
export function getDefaultMonthRange(now?: Date): { from: string; to: string } {
  const d = now ?? new Date();
  const first = new Date(d.getFullYear(), d.getMonth(), 1, 12, 0, 0, 0);
  const last = new Date(d.getFullYear(), d.getMonth() + 1, 0, 12, 0, 0, 0);
  return { from: toLocalISODate(first), to: toLocalISODate(last) };
}

/** Builds structured Mon..Sun grid rows for tasks + non-project categories. */
export function buildWeeklyGridModel(
  days: string[],
  entries: TimesheetEntryDTO[],
  tasks: AssignableTaskDTO[],
  pinnedTaskIds: readonly string[]
): WeeklyGridModel {
  const taskById = new Map<string, AssignableTaskDTO>();
  for (const t of tasks) {
    taskById.set(t.taskId, t);
  }

  const makeEmptyCells = (): Record<string, WeeklyGridCell> => {
    const c: Record<string, WeeklyGridCell> = {};
    for (const d of days) {
      c[d] = { minutes: 0, entries: [], note: '' };
    }
    return c;
  };

  // Determine which task rows to display: assigned to user, has entry this week, or user-pinned.
  const taskRowsMap = new Map<string, WeeklyGridRow>();
  const ensureTaskRow = (
    taskId: string,
    fallback?: { projectId?: string; projectCode?: string; projectName?: string; title?: string }
  ): WeeklyGridRow => {
    const existing = taskRowsMap.get(taskId);
    if (existing) return existing;
    const meta = taskById.get(taskId);
    const row: WeeklyGridRow = {
      rowKey: `task:${taskId}`,
      kind: 'task',
      category: 'project',
      projectId: meta?.projectId ?? fallback?.projectId,
      projectCode: meta?.projectCode ?? fallback?.projectCode,
      projectName: meta?.projectName ?? fallback?.projectName,
      taskId,
      title: meta?.title ?? fallback?.title ?? '未命名任务',
      plannedHours: meta?.plannedHours,
      loggedMinutesTotal: meta?.loggedMinutesTotal,
      cells: makeEmptyCells(),
      rowTotalMinutes: 0,
    };
    taskRowsMap.set(taskId, row);
    return row;
  };

  // Seed default rows with tasks assigned to me (or up to 6 active tasks if none assigned yet).
  const assignedTasks = tasks.filter((t) => t.assignedToMe);
  const defaultSeed = assignedTasks.length > 0 ? assignedTasks : tasks.slice(0, 6);
  for (const t of defaultSeed) {
    ensureTaskRow(t.taskId);
  }
  for (const tid of pinnedTaskIds) {
    if (taskById.has(tid)) {
      ensureTaskRow(tid);
    }
  }

  // Always show the 3 non-project category rows (meeting, support, other).
  const categoryRowsMap = new Map<TimesheetCategory, WeeklyGridRow>();
  for (const cat of NON_PROJECT_CATEGORIES) {
    categoryRowsMap.set(cat, {
      rowKey: `cat:${cat}`,
      kind: 'category',
      category: cat,
      title: TIMESHEET_CATEGORY_META[cat].label,
      cells: makeEmptyCells(),
      rowTotalMinutes: 0,
    });
  }

  // Also handle rare project-level entries without taskId cleanly as extra project rows.
  const projectGeneralRows = new Map<string, WeeklyGridRow>();

  const dailyTotals: Record<string, number> = {};
  for (const d of days) dailyTotals[d] = 0;
  let grandTotalMinutes = 0;

  for (const e of entries) {
    if (!(e.workDate in dailyTotals)) continue;
    dailyTotals[e.workDate] += e.minutes;
    grandTotalMinutes += e.minutes;

    let row: WeeklyGridRow;
    if (e.taskId) {
      row = ensureTaskRow(e.taskId, {
        projectId: e.projectId,
        projectCode: e.projectCode,
        projectName: e.projectName,
        title: e.taskTitle,
      });
    } else if (e.category === 'project' && e.projectId) {
      const k = `prj:${e.projectId}`;
      let pr = projectGeneralRows.get(k);
      if (!pr) {
        pr = {
          rowKey: k,
          kind: 'task',
          category: 'project',
          projectId: e.projectId,
          projectCode: e.projectCode,
          projectName: e.projectName,
          title: `${e.projectName ?? '项目'}（通用工时）`,
          cells: makeEmptyCells(),
          rowTotalMinutes: 0,
        };
        projectGeneralRows.set(k, pr);
      }
      row = pr;
    } else {
      const cat: TimesheetCategory =
        e.category === 'meeting' || e.category === 'support' ? e.category : 'other';
      row = categoryRowsMap.get(cat)!;
    }

    const cell = row.cells[e.workDate];
    cell.minutes += e.minutes;
    cell.entries.push(e);
    if (e.note) {
      cell.note = cell.note ? `${cell.note}; ${e.note}` : e.note;
    }
    row.rowTotalMinutes += e.minutes;
  }

  return {
    taskRows: [...taskRowsMap.values(), ...projectGeneralRows.values()],
    categoryRows: NON_PROJECT_CATEGORIES.map((c) => categoryRowsMap.get(c)!),
    dailyTotals,
    grandTotalMinutes,
  };
}
