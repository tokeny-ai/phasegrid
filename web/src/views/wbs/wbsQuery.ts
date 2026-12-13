import { slotToIsoDate } from '../../calendar/bitsetCalendar';
import type {
  DependencyEntity,
  TaskEntity,
  TaskPriority,
  TaskStatus,
  UserMember,
  VisibleRowMeta,
  WBSCustomColumnDef,
} from '../../types/domain';
import type { ResolvedWBSColumn } from './wbsColumns';

export type SortDirection = 'asc' | 'desc';
export type SortScope = 'flat' | 'sibling';

export interface WBSSortConfig {
  colId: string;
  direction: SortDirection;
  scope: SortScope;
}

export type WBSColumnFilterRule =
  | { kind: 'in'; values: string[] }
  | { kind: 'text'; query: string; mode?: 'contains' | 'non_empty' | 'empty' }
  | { kind: 'number_range'; min?: number; max?: number; onlyEmpty?: boolean; nonEmpty?: boolean }
  | { kind: 'date_range'; from?: string; to?: string; onlyLocked?: boolean; onlyEmpty?: boolean }
  | { kind: 'presence'; mode: 'non_empty' | 'empty'; query?: string };

export type WBSColumnFilters = Record<string, WBSColumnFilterRule>;

const PRIORITY_RANK: Record<TaskPriority, number> = {
  urgent: 0,
  high: 1,
  medium: 2,
  low: 3,
};

const STATUS_RANK: Record<TaskStatus, number> = {
  blocked: 0,
  in_progress: 1,
  in_review: 2,
  todo: 3,
  backlog: 4,
  done: 5,
  cancelled: 6,
};

export interface WBSQueryContext {
  tasksById: Record<string, TaskEntity>;
  wbsCodeById: Record<string, string>;
  usersById: Map<string, UserMember>;
  predSummaryBySucc: Map<string, string[]>;
  customColumnsById: Map<string, WBSCustomColumnDef>;
  wbsCustomValues?: Record<string, Record<string, string>>;
}

function compareWbsCode(a: string, b: string): number {
  const pa = a.split('.').map((n) => parseInt(n, 10) || 0);
  const pb = b.split('.').map((n) => parseInt(n, 10) || 0);
  const len = Math.max(pa.length, pb.length);
  for (let i = 0; i < len; i++) {
    const da = pa[i] ?? 0;
    const db = pb[i] ?? 0;
    if (da !== db) return da - db;
  }
  return 0;
}

/**
 * Checks whether a single row satisfies a specific column filter rule.
 */
export function matchesColumnFilter(
  row: VisibleRowMeta,
  colId: string,
  rule: WBSColumnFilterRule,
  ctx: WBSQueryContext
): boolean {
  const task = ctx.tasksById[row.taskId];
  if (!task) return false;

  const customDef = ctx.customColumnsById.get(colId);
  const customVal = ctx.wbsCustomValues?.[task.id]?.[colId] ?? '';

  if (rule.kind === 'in') {
    if (rule.values.length === 0) return true;
    const allowed = new Set(rule.values);
    if (colId === 'status') return allowed.has(task.status);
    if (colId === 'priority') return allowed.has(task.priority);
    if (colId === 'itemType') return allowed.has(task.itemType || 'task');
    if (colId === 'assignee') {
      if (task.isSummary) return allowed.has('__summary__');
      return allowed.has(task.assigneeId || '__unassigned__');
    }
    if (colId === 'collaborators') {
      const collabs = task.collaborators ?? [];
      if (collabs.length === 0) return allowed.has('__empty__');
      return collabs.some((c) => allowed.has(c.userId));
    }
    if (customDef && customDef.type === 'select') {
      if (!customVal) return allowed.has('__empty__');
      const matched = (customDef.options ?? []).find(
        (o) => o.id === customVal || o.label === customVal
      );
      const key = matched ? matched.id || matched.label : customVal;
      return allowed.has(key) || allowed.has(customVal);
    }
    return true;
  }

  if (rule.kind === 'text') {
    let text = '';
    if (colId === 'title') text = task.title;
    else if (colId === 'wbs') text = row.wbsCode;
    else if (customDef) text = customVal;

    if (rule.mode === 'empty') return text.trim().length === 0;
    if (rule.mode === 'non_empty') return text.trim().length > 0;
    const q = rule.query.trim().toLowerCase();
    if (!q) return true;
    return text.toLowerCase().includes(q);
  }

  if (rule.kind === 'number_range') {
    let numVal: number | null = null;
    if (colId === 'duration') numVal = task.durationHalfDays / 2;
    else if (colId === 'progress') numVal = task.progressPct;
    else if (colId === 'float') numVal = task.totalFloatHalfDays / 2;
    else if (colId === 'variance') {
      if (task.actualEndSlot != null) {
        numVal = (task.actualEndSlot - task.endSlot) / 2;
      } else if (task.actualStartSlot != null) {
        numVal = (task.actualStartSlot - task.startSlot) / 2;
      }
    }
    else if (customDef && customDef.type === 'number') {
      if (customVal.trim() !== '') {
        const parsed = Number(customVal);
        numVal = Number.isFinite(parsed) ? parsed : null;
      }
    }

    if (rule.onlyEmpty) return numVal === null;
    if (rule.nonEmpty) return numVal !== null;
    if (rule.min === undefined && rule.max === undefined) return true;
    if (numVal === null) return false;
    if (rule.min !== undefined && numVal < rule.min) return false;
    if (rule.max !== undefined && numVal > rule.max) return false;
    return true;
  }

  if (rule.kind === 'date_range') {
    if (colId === 'schedule') {
      if (rule.onlyLocked && task.constraintStartSlot < 0) return false;
      const startIso = slotToIsoDate(task.startSlot);
      const endIso = slotToIsoDate(Math.max(task.startSlot, task.endSlot - 1));
      if (rule.from && endIso < rule.from) return false;
      if (rule.to && startIso > rule.to) return false;
      return true;
    }
    if (colId === 'actualStart' || colId === 'actualEnd') {
      const slot = colId === 'actualStart' ? task.actualStartSlot : task.actualEndSlot;
      if (rule.onlyEmpty) return slot == null;
      if (!rule.from && !rule.to) return true;
      if (slot == null) return false;
      const iso =
        colId === 'actualEnd'
          ? slotToIsoDate(Math.max(task.actualStartSlot ?? slot, slot - 1))
          : slotToIsoDate(slot);
      if (rule.from && iso < rule.from) return false;
      if (rule.to && iso > rule.to) return false;
      return true;
    }
    if (customDef && customDef.type === 'date') {
      const val = customVal.trim();
      if (rule.onlyEmpty) return val === '';
      if (!rule.from && !rule.to) return true;
      if (!val) return false;
      if (rule.from && val < rule.from) return false;
      if (rule.to && val > rule.to) return false;
      return true;
    }
    return true;
  }

  if (rule.kind === 'presence') {
    let itemsText = '';
    let hasValue = false;
    if (colId === 'deps') {
      const list = ctx.predSummaryBySucc.get(task.id) ?? [];
      hasValue = list.length > 0;
      itemsText = list.join(', ');
    } else if (colId === 'deliverables') {
      hasValue = task.deliverableUrls.length > 0;
      itemsText = task.deliverableUrls.map((u) => `${u.label} ${u.url}`).join(' ');
    } else if (customDef) {
      hasValue = customVal.trim().length > 0;
      itemsText = customVal;
    }

    if (rule.mode === 'empty') return !hasValue;
    if (rule.mode === 'non_empty' && !hasValue) return false;
    const q = (rule.query ?? '').trim().toLowerCase();
    if (q) return itemsText.toLowerCase().includes(q);
    return true;
  }

  return true;
}

export function isFilterRuleActive(rule: WBSColumnFilterRule | undefined): boolean {
  if (!rule) return false;
  switch (rule.kind) {
    case 'in':
      return rule.values.length > 0;
    case 'text':
      return rule.mode === 'empty' || rule.mode === 'non_empty' || rule.query.trim().length > 0;
    case 'number_range':
      return (
        Boolean(rule.onlyEmpty) ||
        Boolean(rule.nonEmpty) ||
        rule.min !== undefined ||
        rule.max !== undefined
      );
    case 'date_range':
      return (
        Boolean(rule.onlyLocked) ||
        Boolean(rule.onlyEmpty) ||
        Boolean(rule.from) ||
        Boolean(rule.to)
      );
    case 'presence':
      return true;
  }
}

/**
 * Compares two WBS rows by any built-in or custom column.
 * Empty values are pushed toward the bottom in ascending sort for clean spreadsheet ergonomics.
 */
export function compareRowsByColumn(
  a: VisibleRowMeta,
  b: VisibleRowMeta,
  colId: string,
  direction: SortDirection,
  ctx: WBSQueryContext
): number {
  const ta = ctx.tasksById[a.taskId];
  const tb = ctx.tasksById[b.taskId];
  if (!ta || !tb) return 0;

  const mult = direction === 'asc' ? 1 : -1;
  let cmp = 0;

  switch (colId) {
    case 'wbs':
      cmp = compareWbsCode(a.wbsCode, b.wbsCode);
      break;
    case 'title':
      cmp = ta.title.localeCompare(tb.title, 'zh-Hans-CN');
      break;
    case 'itemType':
      cmp = (ta.itemType || 'task').localeCompare(tb.itemType || 'task');
      break;
    case 'status':
      cmp = (STATUS_RANK[ta.status] ?? 99) - (STATUS_RANK[tb.status] ?? 99);
      break;
    case 'priority':
      cmp = (PRIORITY_RANK[ta.priority] ?? 99) - (PRIORITY_RANK[tb.priority] ?? 99);
      break;
    case 'assignee': {
      const na = ta.isSummary ? '' : ctx.usersById.get(ta.assigneeId)?.name ?? '';
      const nb = tb.isSummary ? '' : ctx.usersById.get(tb.assigneeId)?.name ?? '';
      if (!na && !nb) cmp = 0;
      else if (!na) return 1;
      else if (!nb) return -1;
      else cmp = na.localeCompare(nb, 'zh-Hans-CN');
      break;
    }
    case 'collaborators':
      cmp = (ta.collaborators?.length ?? 0) - (tb.collaborators?.length ?? 0);
      break;
    case 'duration':
      cmp = ta.durationHalfDays - tb.durationHalfDays;
      break;
    case 'schedule':
      cmp = ta.startSlot - tb.startSlot || ta.endSlot - tb.endSlot;
      break;
    case 'actualStart': {
      const sa = ta.actualStartSlot;
      const sb = tb.actualStartSlot;
      if (sa == null && sb == null) cmp = 0;
      else if (sa == null) return 1;
      else if (sb == null) return -1;
      else cmp = sa - sb;
      break;
    }
    case 'actualEnd': {
      const ea = ta.actualEndSlot;
      const eb = tb.actualEndSlot;
      if (ea == null && eb == null) cmp = 0;
      else if (ea == null) return 1;
      else if (eb == null) return -1;
      else cmp = ea - eb;
      break;
    }
    case 'variance': {
      const va =
        ta.actualEndSlot != null
          ? ta.actualEndSlot - ta.endSlot
          : ta.actualStartSlot != null
          ? ta.actualStartSlot - ta.startSlot
          : null;
      const vb =
        tb.actualEndSlot != null
          ? tb.actualEndSlot - tb.endSlot
          : tb.actualStartSlot != null
          ? tb.actualStartSlot - tb.startSlot
          : null;
      if (va == null && vb == null) cmp = 0;
      else if (va == null) return 1;
      else if (vb == null) return -1;
      else cmp = va - vb;
      break;
    }
    case 'deps': {
      const ca = (ctx.predSummaryBySucc.get(ta.id) ?? []).length;
      const cb = (ctx.predSummaryBySucc.get(tb.id) ?? []).length;
      cmp = ca - cb;
      break;
    }
    case 'float':
      cmp = ta.totalFloatHalfDays - tb.totalFloatHalfDays;
      break;
    case 'progress':
      cmp = ta.progressPct - tb.progressPct;
      break;
    case 'deliverables':
      cmp = ta.deliverableUrls.length - tb.deliverableUrls.length;
      break;
    default: {
      const def = ctx.customColumnsById.get(colId);
      const va = (ctx.wbsCustomValues?.[ta.id]?.[colId] ?? '').trim();
      const vb = (ctx.wbsCustomValues?.[tb.id]?.[colId] ?? '').trim();
      if (!va && !vb) {
        cmp = 0;
      } else if (!va) {
        return 1; // Always push empty custom cells to bottom
      } else if (!vb) {
        return -1;
      } else if (def?.type === 'number') {
        const na = Number(va);
        const nb = Number(vb);
        if (Number.isFinite(na) && Number.isFinite(nb)) cmp = na - nb;
        else cmp = va.localeCompare(vb, 'zh-Hans-CN');
      } else if (def?.type === 'select') {
        const opts = def.options ?? [];
        const ia = opts.findIndex((o) => o.id === va || o.label === va);
        const ib = opts.findIndex((o) => o.id === vb || o.label === vb);
        if (ia >= 0 && ib >= 0) cmp = ia - ib;
        else cmp = va.localeCompare(vb, 'zh-Hans-CN');
      } else {
        cmp = va.localeCompare(vb, 'zh-Hans-CN');
      }
      break;
    }
  }

  if (cmp !== 0) return cmp * mult;
  return compareWbsCode(a.wbsCode, b.wbsCode);
}

/**
 * Applies keyword, critical-only, legacy status filter, per-column filters, and sorting
 * (supporting both flat global sorting and hierarchy-preserving sibling sorting).
 */
export function queryWBSRows(
  visibleRows: VisibleRowMeta[],
  opts: {
    keyword: string;
    statusFilter: string;
    participantFilter?: 'all' | 'mine_assignee' | 'mine_involved';
    currentUserId?: string;
    highlightCriticalOnly: boolean;
    columnFilters: WBSColumnFilters;
    sort: WBSSortConfig | null;
  },
  ctx: WBSQueryContext
): VisibleRowMeta[] {
  const kw = opts.keyword.trim().toLowerCase();
  const activeFilterEntries = Object.entries(opts.columnFilters).filter(([, rule]) =>
    isFilterRuleActive(rule)
  );

  // 1. Filter rows
  const filtered = visibleRows.filter((row) => {
    const t = ctx.tasksById[row.taskId];
    if (!t) return false;
    if (opts.highlightCriticalOnly && !t.isCritical) return false;
    if (opts.statusFilter !== 'all' && t.status !== opts.statusFilter) return false;
    if (opts.participantFilter === 'mine_assignee' && opts.currentUserId) {
      if (t.assigneeId !== opts.currentUserId) return false;
    } else if (opts.participantFilter === 'mine_involved' && opts.currentUserId) {
      const isCollab = (t.collaborators ?? []).some((c) => c.userId === opts.currentUserId);
      if (t.assigneeId !== opts.currentUserId && !isCollab) return false;
    }

    if (kw) {
      const assigneeName = ctx.usersById.get(t.assigneeId)?.name?.toLowerCase() ?? '';
      const matchBase =
        t.title.toLowerCase().includes(kw) ||
        row.wbsCode.toLowerCase().includes(kw) ||
        assigneeName.includes(kw);
      if (!matchBase) {
        const customRow = ctx.wbsCustomValues?.[t.id];
        let matchCustom = false;
        if (customRow) {
          for (const [cid, val] of Object.entries(customRow)) {
            if (val.toLowerCase().includes(kw)) {
              matchCustom = true;
              break;
            }
            const cdef = ctx.customColumnsById.get(cid);
            if (cdef?.type === 'select') {
              const opt = (cdef.options ?? []).find((o) => o.id === val || o.label === val);
              if (opt && opt.label.toLowerCase().includes(kw)) {
                matchCustom = true;
                break;
              }
            }
          }
        }
        if (!matchCustom) return false;
      }
    }

    for (const [colId, rule] of activeFilterEntries) {
      if (!matchesColumnFilter(row, colId, rule, ctx)) return false;
    }

    return true;
  });

  // 2. Sort rows
  if (!opts.sort) return filtered;

  const { colId, direction, scope } = opts.sort;

  if (scope === 'flat') {
    return [...filtered].sort((a, b) => compareRowsByColumn(a, b, colId, direction, ctx));
  }

  // Hierarchy-preserving sibling sort: re-walk visible parent->children groups sorted by colId
  const rowByTaskId = new Map(filtered.map((r) => [r.taskId, r]));
  const childrenMap = new Map<string, VisibleRowMeta[]>();
  for (const r of filtered) {
    const t = ctx.tasksById[r.taskId];
    const pKey = t?.parentTaskId && rowByTaskId.has(t.parentTaskId) ? t.parentTaskId : '';
    const list = childrenMap.get(pKey) ?? [];
    list.push(r);
    childrenMap.set(pKey, list);
  }
  for (const list of childrenMap.values()) {
    list.sort((a, b) => compareRowsByColumn(a, b, colId, direction, ctx));
  }
  const out: VisibleRowMeta[] = [];
  const walk = (parentId: string) => {
    const kids = childrenMap.get(parentId) ?? [];
    for (const r of kids) {
      out.push(r);
      walk(r.taskId);
    }
  };
  walk('');
  return out;
}

/**
 * Formats a concise human-readable summary label for an active filter chip.
 */
export function describeFilterChip(
  col: ResolvedWBSColumn,
  rule: WBSColumnFilterRule,
  labelResolver?: (val: string) => string
): string {
  const resolve = labelResolver ?? ((v) => v);
  switch (rule.kind) {
    case 'in': {
      const names = rule.values.map(resolve);
      return names.length <= 2
        ? `${col.title}: ${names.join('、')}`
        : `${col.title}: ${names.slice(0, 2).join('、')} +${names.length - 2}`;
    }
    case 'text':
      if (rule.mode === 'empty') return `${col.title}: 为空`;
      if (rule.mode === 'non_empty') return `${col.title}: 非空`;
      return `${col.title} 包含 "${rule.query.trim()}"`;
    case 'number_range': {
      if (rule.onlyEmpty) return `${col.title}: 为空`;
      if (rule.nonEmpty) return `${col.title}: 非空`;
      const unit = col.id === 'progress' ? '%' : col.id === 'duration' || col.id === 'float' ? 'd' : '';
      if (rule.min !== undefined && rule.max !== undefined) {
        return `${col.title}: ${rule.min}${unit} ~ ${rule.max}${unit}`;
      }
      if (rule.min !== undefined) return `${col.title} ≥ ${rule.min}${unit}`;
      if (rule.max !== undefined) return `${col.title} ≤ ${rule.max}${unit}`;
      return col.title;
    }
    case 'date_range': {
      const parts: string[] = [];
      if (rule.onlyLocked) parts.push('已锁定日期');
      if (rule.onlyEmpty) parts.push('为空');
      if (rule.from && rule.to) parts.push(`${rule.from} ~ ${rule.to}`);
      else if (rule.from) parts.push(`≥ ${rule.from}`);
      else if (rule.to) parts.push(`≤ ${rule.to}`);
      return `${col.title}: ${parts.join(' · ')}`;
    }
    case 'presence':
      if (rule.mode === 'empty') return `${col.title}: 无`;
      if (rule.query?.trim()) return `${col.title} 包含 "${rule.query.trim()}"`;
      return `${col.title}: 有内容`;
  }
}

export function buildPredSummaryMap(
  depsList: DependencyEntity[],
  wbsCodeById: Record<string, string>
): Map<string, string[]> {
  const map = new Map<string, string[]>();
  for (const d of depsList) {
    const code = wbsCodeById[d.predTaskId] ?? '?';
    const lagTxt =
      d.lagHalfDays !== 0 ? `${d.lagHalfDays > 0 ? '+' : ''}${d.lagHalfDays / 2}d` : '';
    const chip = `#${code}${d.depType !== 'FS' ? d.depType : ''}${lagTxt}`;
    const list = map.get(d.succTaskId) ?? [];
    list.push(chip);
    map.set(d.succTaskId, list);
  }
  return map;
}
