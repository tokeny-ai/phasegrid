import type { DepType, TaskItemType, TaskPriority } from '../../types/domain';
import type { SelectOption } from '../../shared/SelectDropdown';

export interface ChecklistItemDTO {
  id: string;
  projectId: string;
  taskId: string;
  title: string;
  done: boolean;
  assigneeId?: string;
  dueSlot?: number;
  position: number;
  createdAtMs: number;
  updatedAtMs: number;
}

export interface ChecklistViewDTO {
  taskId: string;
  driveProgress: boolean;
  totalCount: number;
  doneCount: number;
  progressPct: number;
  taskStatus?: string;
  taskProgressPct?: number;
  items: ChecklistItemDTO[];
  newRev?: number;
}

export interface ChecklistMutationDTO {
  item?: ChecklistItemDTO;
  items?: ChecklistItemDTO[];
  driveProgress: boolean;
  totalCount: number;
  doneCount: number;
  progressPct: number;
  taskStatus?: string;
  taskProgressPct?: number;
  newRev?: number;
}

export type RecurrenceRuleType = 'daily' | 'workdays' | 'weekly' | 'monthly' | 'every_n_days';
export type RecurrenceTriggerMode = 'on_complete' | 'calendar_ahead';

export interface TaskRecurrenceDTO {
  id: string;
  workspaceId: string;
  projectId: string;
  sourceTaskId: string;
  ruleType: RecurrenceRuleType;
  intervalVal: number;
  weekdaysMask: number;
  monthDay: number;
  triggerMode: RecurrenceTriggerMode;
  leadWorkdays: number;
  nextRunSlot: number;
  lastGeneratedTaskId?: string;
  enabled: boolean;
  createdBy: string;
  createdAtMs: number;
  updatedAtMs: number;
}

export interface TaskTemplateChecklistItem {
  title: string;
  roleHint?: string;
  assigneeId?: string;
  dueOffDays?: number;
  dueOffsetHalfDays?: number;
}

export interface TaskTemplateTaskSpec {
  key: string;
  parentKey?: string;
  title: string;
  description?: string;
  priority?: TaskPriority;
  itemType?: TaskItemType;
  durationHalfDays: number;
  allocationPct?: number;
  roleHint?: string;
  driveProgress?: boolean;
  checklist?: TaskTemplateChecklistItem[];
}

export interface TaskTemplateDepSpec {
  predKey: string;
  succKey: string;
  depType: DepType;
  lagHalfDays: number;
}

export interface TaskTemplatePayload {
  rootTask: TaskTemplateTaskSpec;
  subtasks?: TaskTemplateTaskSpec[];
  dependencies?: TaskTemplateDepSpec[];
}

export interface TaskTemplateDTO {
  id: string;
  workspaceId: string;
  name: string;
  category?: string;
  description?: string;
  payload: TaskTemplatePayload;
  taskCount: number;
  checklistCount: number;
  createdBy: string;
  createdAtMs: number;
  updatedAtMs: number;
}

export interface ApplyTaskTemplateResult {
  templateId: string;
  rootTaskId: string;
  createdTaskIds: string[];
  createdDepCount: number;
  createdChecklistCount: number;
  newRev: number;
}

// Monday-first weekday chips matching bit 0=Sun..6=Sat on the backend.
export const WEEKDAY_CHIPS: readonly { bit: number; short: string; label: string }[] = [
  { bit: 1, short: '一', label: '周一' },
  { bit: 2, short: '二', label: '周二' },
  { bit: 3, short: '三', label: '周三' },
  { bit: 4, short: '四', label: '周四' },
  { bit: 5, short: '五', label: '周五' },
  { bit: 6, short: '六', label: '周六' },
  { bit: 0, short: '日', label: '周日' },
];

export const RECURRENCE_RULE_OPTIONS: readonly SelectOption<RecurrenceRuleType>[] = [
  { value: 'daily', label: '每天', description: '按自然日递增并顺延至工作日' },
  { value: 'workdays', label: '每个工作日', description: '自动跳过周末与法定节假日' },
  { value: 'weekly', label: '每周', description: '按选定星期几循环' },
  { value: 'monthly', label: '每月', description: '按每月固定日期（月末自动对齐）' },
  { value: 'every_n_days', label: '每 N 天', description: '自定义间隔天数循环' },
];

export const RECURRENCE_TRIGGER_OPTIONS: readonly SelectOption<RecurrenceTriggerMode>[] = [
  {
    value: 'on_complete',
    label: '完成后生成下一条',
    description: '当前任务标记完成后立即生成下一次任务',
  },
  {
    value: 'calendar_ahead',
    label: '按日历提前生成',
    description: '后台定时扫描，按设定工作日提前创建',
  },
];

export function computeChecklistProgress(items: readonly { done: boolean }[]): {
  total: number;
  done: number;
  pct: number;
} {
  const total = items.length;
  if (total === 0) return { total: 0, done: 0, pct: 0 };
  let done = 0;
  for (const item of items) {
    if (item.done) done++;
  }
  const pct = Math.floor((done * 200 + total) / (2 * total));
  return { total, done, pct };
}

export function reorderChecklistIds<T extends { id: string }>(
  items: readonly T[],
  fromIdx: number,
  toIdx: number
): string[] {
  if (
    fromIdx < 0 ||
    toIdx < 0 ||
    fromIdx >= items.length ||
    toIdx >= items.length ||
    fromIdx === toIdx
  ) {
    return items.map((it) => it.id);
  }
  const ids = items.map((it) => it.id);
  const [moved] = ids.splice(fromIdx, 1);
  ids.splice(toIdx, 0, moved);
  return ids;
}

export function hasWeekdayBit(mask: number, bit: number): boolean {
  return (mask & (1 << bit)) !== 0;
}

export function toggleWeekdayBit(mask: number, bit: number): number {
  const next = mask ^ (1 << bit);
  // Keep at least one weekday selected so weekly rules never collapse to 0.
  return next === 0 ? mask : next;
}

export function formatRecurrenceSummary(rule: {
  ruleType: RecurrenceRuleType;
  intervalVal: number;
  weekdaysMask: number;
  monthDay: number;
  triggerMode: RecurrenceTriggerMode;
  leadWorkdays: number;
  enabled: boolean;
}): string {
  const interval = Math.max(1, rule.intervalVal || 1);
  let freq = '';
  switch (rule.ruleType) {
    case 'daily':
      freq = interval === 1 ? '每天' : `每 ${interval} 天`;
      break;
    case 'workdays':
      freq = interval === 1 ? '每个工作日' : `每 ${interval} 个工作日`;
      break;
    case 'weekly': {
      const names = WEEKDAY_CHIPS.filter((c) => hasWeekdayBit(rule.weekdaysMask, c.bit)).map(
        (c) => `周${c.short}`
      );
      const dayPart = names.length > 0 ? names.join('、') : '指定星期';
      freq = interval === 1 ? `每周（${dayPart}）` : `每 ${interval} 周（${dayPart}）`;
      break;
    }
    case 'monthly': {
      const md = rule.monthDay > 0 ? rule.monthDay : 1;
      freq = interval === 1 ? `每月 ${md} 日` : `每 ${interval} 个月 ${md} 日`;
      break;
    }
    case 'every_n_days':
      freq = `每 ${interval} 天`;
      break;
  }

  const trigger =
    rule.triggerMode === 'calendar_ahead'
      ? rule.leadWorkdays > 0
        ? `提前 ${rule.leadWorkdays} 个工作日生成`
        : '到期当日生成'
      : '完成后生成下一条';

  return `${rule.enabled ? '' : '【已暂停】'}${freq} · ${trigger}`;
}
