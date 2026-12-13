import { ALLOWED_TASK_TRANSITIONS, type TaskItemType, type TaskStatus } from '../../types/domain';
import type {
  BurndownPointDTO,
  ChartMetricMode,
  SprintDTO,
  SprintItemDTO,
  SprintKanbanColumnId,
  VelocitySprintDTO,
} from './types';

export function formatShortDate(iso: string): string {
  if (!iso || iso.length < 10) return iso;
  return iso.slice(5, 10);
}

export function toLocalISODate(d: Date): string {
  const y = d.getFullYear();
  const m = String(d.getMonth() + 1).padStart(2, '0');
  const day = String(d.getDate()).padStart(2, '0');
  return `${y}-${m}-${day}`;
}

export function computeDefaultSprintDates(baseDate: Date = new Date()): {
  startDate: string;
  endDate: string;
} {
  const start = new Date(baseDate.getFullYear(), baseDate.getMonth(), baseDate.getDate());
  const end = new Date(start);
  end.setDate(end.getDate() + 13);
  return {
    startDate: toLocalISODate(start),
    endDate: toLocalISODate(end),
  };
}

export function filterSprintItems(
  items: readonly SprintItemDTO[],
  itemTypeFilter: 'all' | TaskItemType,
  keyword: string,
  assigneeFilter = 'all'
): SprintItemDTO[] {
  const kw = keyword.trim().toLowerCase();
  return items.filter((item) => {
    if (itemTypeFilter !== 'all' && item.itemType !== itemTypeFilter) {
      return false;
    }
    if (assigneeFilter !== 'all') {
      if (assigneeFilter === '__unassigned__' && item.assigneeId) return false;
      if (assigneeFilter !== '__unassigned__' && item.assigneeId !== assigneeFilter) return false;
    }
    if (kw) {
      const hay = `${item.title} ${item.assigneeName ?? ''} ${item.bugFoundVersion ?? ''}`.toLowerCase();
      if (!hay.includes(kw)) return false;
    }
    return true;
  });
}

/** Maps a 7-state task status into the 4 Sprint Kanban columns (excluding cancelled). */
export function mapStatusToKanbanColumn(status: TaskStatus): SprintKanbanColumnId | null {
  switch (status) {
    case 'backlog':
    case 'todo':
      return 'todo';
    case 'in_progress':
    case 'blocked':
      return 'in_progress';
    case 'in_review':
      return 'in_review';
    case 'done':
      return 'done';
    case 'cancelled':
    default:
      return null;
  }
}

export function groupSprintItemsByColumn(
  items: readonly SprintItemDTO[]
): Record<SprintKanbanColumnId, SprintItemDTO[]> {
  const grouped: Record<SprintKanbanColumnId, SprintItemDTO[]> = {
    todo: [],
    in_progress: [],
    in_review: [],
    done: [],
  };
  for (const item of items) {
    const col = mapStatusToKanbanColumn(item.status);
    if (col) {
      grouped[col].push(item);
    }
  }
  return grouped;
}

export function canTransitionTaskStatus(from: TaskStatus, to: TaskStatus): boolean {
  if (from === to) return true;
  const allowed = ALLOWED_TASK_TRANSITIONS[from];
  return Array.isArray(allowed) ? allowed.includes(to) : false;
}

export function computeSprintCompletionPct(sprint: Pick<SprintDTO, 'totalPoints' | 'completedPoints' | 'totalTasks' | 'completedTasks'>): number {
  if (sprint.totalPoints > 0) {
    return Math.min(100, Math.round((sprint.completedPoints / sprint.totalPoints) * 100));
  }
  if (sprint.totalTasks > 0) {
    return Math.min(100, Math.round((sprint.completedTasks / sprint.totalTasks) * 100));
  }
  return 0;
}

// ============================================================================
// Pure SVG Geometry Calculators (Zero third-party chart dependencies)
// ============================================================================

export interface ChartPadding {
  top: number;
  right: number;
  bottom: number;
  left: number;
}

export interface AxisTick {
  value: number;
  label: string;
  coord: number;
}

export interface BurndownPointGeom {
  index: number;
  date: string;
  shortDate: string;
  x: number;
  idealValue: number;
  idealY: number;
  actualValue: number | null;
  actualY: number | null;
  totalValue: number | null;
  completedValue: number | null;
  isToday: boolean;
  isLive: boolean;
}

export interface BurndownChartGeometry {
  width: number;
  height: number;
  plotLeft: number;
  plotRight: number;
  plotTop: number;
  plotBottom: number;
  maxY: number;
  yTicks: AxisTick[];
  xTicks: { index: number; label: string; x: number }[];
  idealPath: string;
  actualPath: string;
  actualAreaPath: string;
  points: BurndownPointGeom[];
  todayX: number | null;
}

export function computeNiceMaxY(rawMax: number): number {
  if (!Number.isFinite(rawMax) || rawMax <= 0) return 10;
  const padded = rawMax * 1.1;
  const exp = Math.pow(10, Math.floor(Math.log10(padded)));
  const frac = padded / exp;
  let niceFrac = 1;
  if (frac <= 1) niceFrac = 1;
  else if (frac <= 2) niceFrac = 2;
  else if (frac <= 2.5) niceFrac = 2.5;
  else if (frac <= 5) niceFrac = 5;
  else niceFrac = 10;
  const result = Math.ceil(niceFrac * exp);
  return Math.max(4, result);
}

export function computeBurndownGeometry(
  series: readonly BurndownPointDTO[],
  mode: ChartMetricMode,
  width = 720,
  height = 264,
  padding: ChartPadding = { top: 20, right: 24, bottom: 36, left: 46 }
): BurndownChartGeometry {
  const plotLeft = padding.left;
  const plotRight = width - padding.right;
  const plotTop = padding.top;
  const plotBottom = height - padding.bottom;
  const plotW = Math.max(1, plotRight - plotLeft);
  const plotH = Math.max(1, plotBottom - plotTop);

  let rawMax = 0;
  for (const p of series) {
    const ideal = mode === 'points' ? p.idealPoints : p.idealTasks;
    const actual = mode === 'points' ? p.actualPoints : p.actualTasks;
    if (ideal > rawMax) rawMax = ideal;
    if (actual !== undefined && actual > rawMax) rawMax = actual;
  }
  const maxY = computeNiceMaxY(rawMax);

  const yTickCount = 4;
  const yTicks: AxisTick[] = [];
  for (let i = 0; i <= yTickCount; i++) {
    const val = Math.round((maxY * i) / yTickCount);
    const coord = plotBottom - (val / maxY) * plotH;
    yTicks.push({ value: val, label: String(val), coord });
  }

  const n = series.length;
  const xForIndex = (idx: number) => {
    if (n <= 1) return plotLeft + plotW / 2;
    return plotLeft + (idx / (n - 1)) * plotW;
  };
  const yForVal = (val: number) => {
    const clamped = Math.max(0, Math.min(maxY, val));
    return plotBottom - (clamped / maxY) * plotH;
  };

  let todayX: number | null = null;
  const points: BurndownPointGeom[] = series.map((p, idx) => {
    const x = Number(xForIndex(idx).toFixed(2));
    const idealVal = mode === 'points' ? p.idealPoints : p.idealTasks;
    const actualRaw = mode === 'points' ? p.actualPoints : p.actualTasks;
    const totalRaw = mode === 'points' ? p.totalPoints : p.totalTasks;
    const completedRaw = mode === 'points' ? p.completedPoints : p.completedTasks;
    const actualVal = actualRaw !== undefined ? actualRaw : null;
    if (p.isToday) todayX = x;
    return {
      index: idx,
      date: p.date,
      shortDate: formatShortDate(p.date),
      x,
      idealValue: idealVal,
      idealY: Number(yForVal(idealVal).toFixed(2)),
      actualValue: actualVal,
      actualY: actualVal !== null ? Number(yForVal(actualVal).toFixed(2)) : null,
      totalValue: totalRaw !== undefined ? totalRaw : null,
      completedValue: completedRaw !== undefined ? completedRaw : null,
      isToday: Boolean(p.isToday),
      isLive: Boolean(p.isLive),
    };
  });

  const idealPath = points
    .map((pt, i) => `${i === 0 ? 'M' : 'L'} ${pt.x} ${pt.idealY}`)
    .join(' ');

  const actualPts = points.filter((pt) => pt.actualY !== null);
  const actualPath = actualPts
    .map((pt, i) => `${i === 0 ? 'M' : 'L'} ${pt.x} ${pt.actualY}`)
    .join(' ');

  let actualAreaPath = '';
  if (actualPts.length >= 2) {
    const first = actualPts[0];
    const last = actualPts[actualPts.length - 1];
    actualAreaPath = `${actualPath} L ${last.x} ${plotBottom} L ${first.x} ${plotBottom} Z`;
  }

  // Pick evenly spaced X-axis labels (at most 8 labels so dates never overlap).
  const xTicks: { index: number; label: string; x: number }[] = [];
  if (n > 0) {
    const step = Math.max(1, Math.ceil(n / 7));
    for (let i = 0; i < n; i += step) {
      xTicks.push({ index: i, label: points[i].shortDate, x: points[i].x });
    }
    if (xTicks[xTicks.length - 1]?.index !== n - 1) {
      xTicks.push({ index: n - 1, label: points[n - 1].shortDate, x: points[n - 1].x });
    }
  }

  return {
    width,
    height,
    plotLeft,
    plotRight,
    plotTop,
    plotBottom,
    maxY,
    yTicks,
    xTicks,
    idealPath,
    actualPath,
    actualAreaPath,
    points,
    todayX,
  };
}

export interface VelocityBarGroupGeom {
  sprint: VelocitySprintDTO;
  centerX: number;
  committedValue: number;
  completedValue: number;
  committedRect: { x: number; y: number; width: number; height: number };
  completedRect: { x: number; y: number; width: number; height: number };
  shortName: string;
}

export interface VelocityChartGeometry {
  width: number;
  height: number;
  plotLeft: number;
  plotRight: number;
  plotTop: number;
  plotBottom: number;
  maxY: number;
  yTicks: AxisTick[];
  averageValue: number;
  averageY: number | null;
  bars: VelocityBarGroupGeom[];
}

export function computeVelocityGeometry(
  sprints: readonly VelocitySprintDTO[],
  averageValue: number,
  mode: ChartMetricMode,
  width = 720,
  height = 248,
  padding: ChartPadding = { top: 22, right: 24, bottom: 44, left: 46 }
): VelocityChartGeometry {
  const plotLeft = padding.left;
  const plotRight = width - padding.right;
  const plotTop = padding.top;
  const plotBottom = height - padding.bottom;
  const plotW = Math.max(1, plotRight - plotLeft);
  const plotH = Math.max(1, plotBottom - plotTop);

  let rawMax = averageValue;
  for (const sp of sprints) {
    const committed = mode === 'points' ? sp.committedPoints : sp.committedTasks;
    const completed = mode === 'points' ? sp.completedPoints : sp.completedTasks;
    if (committed > rawMax) rawMax = committed;
    if (completed > rawMax) rawMax = completed;
  }
  const maxY = computeNiceMaxY(rawMax);

  const yTickCount = 4;
  const yTicks: AxisTick[] = [];
  for (let i = 0; i <= yTickCount; i++) {
    const val = Math.round((maxY * i) / yTickCount);
    const coord = plotBottom - (val / maxY) * plotH;
    yTicks.push({ value: val, label: String(val), coord });
  }

  const n = sprints.length;
  const slotW = n > 0 ? plotW / n : plotW;
  const barGap = 5;
  const barW = Math.max(12, Math.min(28, (slotW * 0.62 - barGap) / 2));

  const bars: VelocityBarGroupGeom[] = sprints.map((sp, idx) => {
    const centerX = Number((plotLeft + slotW * (idx + 0.5)).toFixed(2));
    const committedVal = mode === 'points' ? sp.committedPoints : sp.committedTasks;
    const completedVal = mode === 'points' ? sp.completedPoints : sp.completedTasks;
    const committedH = Number(((committedVal / maxY) * plotH).toFixed(2));
    const completedH = Number(((completedVal / maxY) * plotH).toFixed(2));
    const shortName = sp.name.length > 12 ? `${sp.name.slice(0, 11)}…` : sp.name;

    return {
      sprint: sp,
      centerX,
      committedValue: committedVal,
      completedValue: completedVal,
      committedRect: {
        x: Number((centerX - barW - barGap / 2).toFixed(2)),
        y: Number((plotBottom - committedH).toFixed(2)),
        width: Number(barW.toFixed(2)),
        height: committedH,
      },
      completedRect: {
        x: Number((centerX + barGap / 2).toFixed(2)),
        y: Number((plotBottom - completedH).toFixed(2)),
        width: Number(barW.toFixed(2)),
        height: completedH,
      },
      shortName,
    };
  });

  const averageY =
    averageValue > 0
      ? Number((plotBottom - (Math.min(maxY, averageValue) / maxY) * plotH).toFixed(2))
      : null;

  return {
    width,
    height,
    plotLeft,
    plotRight,
    plotTop,
    plotBottom,
    maxY,
    yTicks,
    averageValue,
    averageY,
    bars,
  };
}
