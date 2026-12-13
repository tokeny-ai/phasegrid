import React, { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { createPortal } from 'react-dom';
import {
  ArrowDownAZ,
  ArrowLeftToLine,
  ArrowRightToLine,
  ArrowUpAZ,
  Calendar,
  Check,
  EyeOff,
  Filter,
  Hash,
  Link2,
  Pencil,
  Plus,
  RotateCcw,
  Search,
  Sparkles,
  Tag,
  Trash2,
  Type,
  X,
} from 'lucide-react';
import { useEscapeLayer } from '../../shared/escapeStack';
import { SelectDropdown, type SelectOption } from '../../shared/SelectDropdown';
import {
  ITEM_TYPE_UI_META,
  PRIORITY_UI_BADGE,
  STATUS_UI_META,
  type TaskItemType,
  type TaskPriority,
  type TaskStatus,
  type UserMember,
  type WBSCustomColumnDef,
  type WBSCustomColumnOption,
  type WBSCustomColumnType,
} from '../../types/domain';
import {
  CUSTOM_COL_TYPE_META,
  createCustomColumnId,
  createCustomOption,
  type ResolvedWBSColumn,
} from './wbsColumns';
import type {
  SortDirection,
  SortScope,
  WBSColumnFilterRule,
  WBSSortConfig,
} from './wbsQuery';

// ============================================================================
// Shared Anchored Portal Shell for Header / Toolbar Popovers
// ============================================================================
const AnchoredPortalPanel: React.FC<{
  open: boolean;
  anchorRect: DOMRect | null;
  anchorEl?: HTMLElement | null;
  width: number;
  align?: 'left' | 'right';
  priority?: number;
  onClose: () => void;
  children: React.ReactNode;
}> = ({ open, anchorRect, anchorEl, width, align = 'left', priority = 55, onClose, children }) => {
  const panelRef = useRef<HTMLDivElement | null>(null);
  const [pos, setPos] = useState<{ top: number; left: number } | null>(null);

  useEscapeLayer(open, onClose, priority);

  const computePos = (rect: DOMRect) => {
    const estH = panelRef.current?.offsetHeight ?? 340;
    const spaceBelow = window.innerHeight - rect.bottom - 12;
    const openUp = spaceBelow < estH && rect.top > estH + 12;
    const top = openUp
      ? Math.max(8, rect.top - estH - 6)
      : Math.min(rect.bottom + 6, Math.max(8, window.innerHeight - estH - 10));
    let left = align === 'right' ? rect.right - width : rect.left;
    if (left + width > window.innerWidth - 12) {
      left = Math.max(12, window.innerWidth - width - 12);
    }
    if (left < 12) left = 12;
    return { top, left };
  };

  useLayoutEffect(() => {
    if (!open || !anchorRect) return;
    const rect = anchorEl && anchorEl.isConnected ? anchorEl.getBoundingClientRect() : anchorRect;
    setPos(computePos(rect));
  }, [open, anchorRect, anchorEl, width, align]);

  useEffect(() => {
    if (!open) return;
    const handleMouseDown = (e: MouseEvent) => {
      const target = e.target as HTMLElement | null;
      if (!target) return;
      if (anchorEl?.contains(target)) return;
      if (panelRef.current?.contains(target)) return;
      if (target.closest('[role="listbox"]')) return;
      onClose();
    };
    const handleViewportChange = (ev: Event) => {
      if (ev.type === 'scroll') {
        const target = ev.target as HTMLElement | null;
        if (target && (panelRef.current?.contains(target) || target.closest?.('[role="listbox"]'))) {
          return;
        }
      }
      if (anchorEl && anchorEl.isConnected) {
        const rect = anchorEl.getBoundingClientRect();
        if (
          rect.bottom < 0 ||
          rect.top > window.innerHeight ||
          rect.right < 0 ||
          rect.left > window.innerWidth
        ) {
          onClose();
          return;
        }
        setPos(computePos(rect));
      } else {
        onClose();
      }
    };
    document.addEventListener('mousedown', handleMouseDown);
    window.addEventListener('resize', handleViewportChange);
    window.addEventListener('scroll', handleViewportChange, true);
    return () => {
      document.removeEventListener('mousedown', handleMouseDown);
      window.removeEventListener('resize', handleViewportChange);
      window.removeEventListener('scroll', handleViewportChange, true);
    };
  }, [open, anchorEl, onClose, width, align]);

  if (!open || !anchorRect || !pos) return null;

  return createPortal(
    <div
      ref={panelRef}
      onClick={(e) => e.stopPropagation()}
      onDoubleClick={(e) => e.stopPropagation()}
      style={{ position: 'fixed', top: pos.top, left: pos.left, width, zIndex: 80 }}
      className="overflow-hidden rounded-xl border border-slate-200/90 bg-white text-xs shadow-[0_16px_42px_-10px_rgba(15,23,42,0.24)]"
    >
      {children}
    </div>,
    document.body
  );
};

// ============================================================================
// 1. Per-Column Filter Popover (Multi-select / Range / Date / Text)
// ============================================================================
export interface WBSColumnFilterPopoverProps {
  open: boolean;
  anchorRect: DOMRect | null;
  anchorEl?: HTMLElement | null;
  column: ResolvedWBSColumn | null;
  rule: WBSColumnFilterRule | undefined;
  users: UserMember[];
  onChange: (colId: string, nextRule: WBSColumnFilterRule | undefined) => void;
  onClose: () => void;
}

export const WBSColumnFilterPopover: React.FC<WBSColumnFilterPopoverProps> = ({
  open,
  anchorRect,
  anchorEl,
  column,
  rule,
  users,
  onChange,
  onClose,
}) => {
  const [optSearch, setOptSearch] = useState('');

  useEffect(() => {
    if (open) setOptSearch('');
  }, [open, column?.id]);

  if (!open || !column) return null;

  const colId = column.id;
  const customType = column.kind === 'custom' ? column.customDef?.type : undefined;

  // Determine filter widget kind
  const isMultiSelect =
    colId === 'status' ||
    colId === 'priority' ||
    colId === 'itemType' ||
    colId === 'assignee' ||
    colId === 'collaborators' ||
    customType === 'select';
  const isNumeric =
    colId === 'duration' ||
    colId === 'progress' ||
    colId === 'float' ||
    colId === 'variance' ||
    customType === 'number';
  const isDate =
    colId === 'schedule' || colId === 'actualStart' || colId === 'actualEnd' || customType === 'date';
  const isPresence = colId === 'deps' || colId === 'deliverables';

  const multiItems: Array<{
    value: string;
    label: string;
    dotColor?: string;
    badge?: { bg: string; color: string; border?: string };
    avatar?: { text: string; color: string };
  }> = (() => {
    if (colId === 'status') {
      return (Object.keys(STATUS_UI_META) as TaskStatus[]).map((st) => ({
        value: st,
        label: STATUS_UI_META[st].label,
        dotColor: STATUS_UI_META[st].dot,
        badge: { bg: STATUS_UI_META[st].bg, color: STATUS_UI_META[st].color },
      }));
    }
    if (colId === 'priority') {
      return (['urgent', 'high', 'medium', 'low'] as TaskPriority[]).map((p) => ({
        value: p,
        label: PRIORITY_UI_BADGE[p].label,
        badge: {
          bg: PRIORITY_UI_BADGE[p].bg,
          color: PRIORITY_UI_BADGE[p].color,
          border: PRIORITY_UI_BADGE[p].border,
        },
      }));
    }
    if (colId === 'itemType') {
      return (['requirement', 'task', 'bug', 'subtask'] as TaskItemType[]).map((it) => ({
        value: it,
        label: ITEM_TYPE_UI_META[it].label,
        dotColor: ITEM_TYPE_UI_META[it].color,
        badge: {
          bg: ITEM_TYPE_UI_META[it].bg,
          color: ITEM_TYPE_UI_META[it].color,
        },
      }));
    }
    if (colId === 'assignee') {
      return [
        { value: '__unassigned__', label: '未认领' },
        ...users.map((u) => ({
          value: u.id,
          label: u.name,
          avatar: { text: u.name.slice(0, 1), color: u.avatarColor },
        })),
        { value: '__summary__', label: '汇总包任务' },
      ];
    }
    if (colId === 'collaborators') {
      return [
        { value: '__empty__', label: '无协作者' },
        ...users.map((u) => ({
          value: u.id,
          label: u.name,
          avatar: { text: u.name.slice(0, 1), color: u.avatarColor },
        })),
      ];
    }
    if (customType === 'select') {
      return [
        ...(column.customDef?.options ?? []).map((o) => ({
          value: o.id || o.label,
          label: o.label,
          dotColor: o.color || '#1D4ED8',
          badge: { bg: o.bg || '#DBEAFE', color: o.color || '#1D4ED8' },
        })),
        { value: '__empty__', label: '未选择（空）' },
      ];
    }
    return [];
  })();

  const selectedValues = rule?.kind === 'in' ? rule.values : [];
  const selectedSet = new Set(selectedValues);

  const toggleValue = (val: string) => {
    const next = new Set(selectedSet);
    if (next.has(val)) next.delete(val);
    else next.add(val);
    const arr = Array.from(next);
    onChange(colId, arr.length > 0 ? { kind: 'in', values: arr } : undefined);
  };

  const filteredMulti = optSearch.trim()
    ? multiItems.filter((item) =>
        item.label.toLowerCase().includes(optSearch.trim().toLowerCase())
      )
    : multiItems;

  return (
    <AnchoredPortalPanel
      open={open}
      anchorRect={anchorRect}
      anchorEl={anchorEl}
      width={286}
      onClose={onClose}
    >
      <div className="flex items-center justify-between border-b border-slate-100 bg-slate-50/85 px-3 py-2">
        <div className="flex min-w-0 items-center gap-1.5">
          <Filter className="h-3.5 w-3.5 shrink-0 text-blue-600" />
          <span className="truncate font-bold text-slate-900">筛选「{column.title}」</span>
        </div>
        <button
          type="button"
          onClick={onClose}
          className="rounded p-0.5 text-slate-400 hover:bg-slate-200/70 hover:text-slate-700"
        >
          <X className="h-3.5 w-3.5" />
        </button>
      </div>

      <div className="space-y-2.5 p-3">
        {isMultiSelect && (
          <>
            {multiItems.length > 5 && (
              <div className="relative">
                <Search className="pointer-events-none absolute top-1/2 left-2.5 h-3.5 w-3.5 -translate-y-1/2 text-slate-400" />
                <input
                  type="text"
                  autoFocus
                  value={optSearch}
                  onChange={(e) => setOptSearch(e.target.value)}
                  placeholder="快速查找筛选项..."
                  className="w-full rounded-lg border border-slate-200 bg-slate-50/60 py-1.5 pr-2.5 pl-8 text-xs text-slate-800 outline-none focus:border-blue-500 focus:bg-white"
                />
              </div>
            )}

            <div className="max-h-56 space-y-1 overflow-y-auto pr-0.5">
              {filteredMulti.map((item) => {
                const checked = selectedSet.has(item.value);
                return (
                  <button
                    key={item.value}
                    type="button"
                    onClick={() => toggleValue(item.value)}
                    className={`flex w-full items-center gap-2 rounded-lg px-2 py-1.5 text-left transition-colors ${
                      checked ? 'bg-blue-50/80 text-blue-900' : 'hover:bg-slate-50 text-slate-700'
                    }`}
                  >
                    <span
                      className={`flex h-4 w-4 shrink-0 items-center justify-center rounded border transition-colors ${
                        checked
                          ? 'border-blue-600 bg-blue-600 text-white'
                          : 'border-slate-300 bg-white'
                      }`}
                    >
                      {checked && <Check className="h-2.5 w-2.5 stroke-[3]" />}
                    </span>
                    {item.avatar && (
                      <span
                        style={{ backgroundColor: item.avatar.color }}
                        className="flex h-4.5 w-4.5 shrink-0 items-center justify-center rounded-full text-[9px] font-bold text-white"
                      >
                        {item.avatar.text}
                      </span>
                    )}
                    {item.badge ? (
                      <span
                        style={{
                          backgroundColor: item.badge.bg,
                          color: item.badge.color,
                          borderColor: item.badge.border ?? 'transparent',
                        }}
                        className="inline-flex items-center gap-1 rounded-full border px-2 py-0.5 text-[11px] font-semibold"
                      >
                        {item.dotColor && (
                          <span
                            style={{ backgroundColor: item.dotColor }}
                            className="h-1.5 w-1.5 rounded-full"
                          />
                        )}
                        {item.label}
                      </span>
                    ) : (
                      <span className="truncate font-medium">{item.label}</span>
                    )}
                  </button>
                );
              })}
            </div>
          </>
        )}

        {isNumeric && (
          <div className="space-y-2.5">
            {colId === 'float' && (
              <div className="flex flex-wrap gap-1.5">
                <button
                  type="button"
                  onClick={() => onChange(colId, { kind: 'number_range', min: 0, max: 0 })}
                  className="rounded-md border border-red-200 bg-red-50 px-2 py-1 text-[11px] font-semibold text-red-700 hover:bg-red-100"
                >
                  仅关键路径 (0d)
                </button>
                <button
                  type="button"
                  onClick={() => onChange(colId, { kind: 'number_range', min: 0.5 })}
                  className="rounded-md border border-slate-200 bg-white px-2 py-1 text-[11px] font-medium text-slate-600 hover:bg-slate-50"
                >
                  有安全浮动 (&gt;0d)
                </button>
              </div>
            )}
            {colId === 'progress' && (
              <div className="flex flex-wrap gap-1.5">
                <button
                  type="button"
                  onClick={() => onChange(colId, { kind: 'number_range', min: 0, max: 0 })}
                  className="rounded-md border border-slate-200 bg-white px-2 py-1 text-[11px] font-medium text-slate-600 hover:bg-slate-50"
                >
                  未开始 0%
                </button>
                <button
                  type="button"
                  onClick={() => onChange(colId, { kind: 'number_range', min: 1, max: 99 })}
                  className="rounded-md border border-blue-200 bg-blue-50 px-2 py-1 text-[11px] font-semibold text-blue-700 hover:bg-blue-100"
                >
                  推进中 1-99%
                </button>
                <button
                  type="button"
                  onClick={() => onChange(colId, { kind: 'number_range', min: 100, max: 100 })}
                  className="rounded-md border border-emerald-200 bg-emerald-50 px-2 py-1 text-[11px] font-semibold text-emerald-700 hover:bg-emerald-100"
                >
                  已完成 100%
                </button>
              </div>
            )}
            {colId === 'duration' && (
              <div className="flex flex-wrap gap-1.5">
                <button
                  type="button"
                  onClick={() => onChange(colId, { kind: 'number_range', max: 2 })}
                  className="rounded-md border border-slate-200 bg-white px-2 py-1 text-[11px] font-medium text-slate-600 hover:bg-slate-50"
                >
                  短工期 ≤ 2d
                </button>
                <button
                  type="button"
                  onClick={() => onChange(colId, { kind: 'number_range', min: 5 })}
                  className="rounded-md border border-amber-200 bg-amber-50 px-2 py-1 text-[11px] font-semibold text-amber-800 hover:bg-amber-100"
                >
                  长工期 ≥ 5d
                </button>
              </div>
            )}

            <div className="grid grid-cols-2 gap-2">
              <div>
                <label className="mb-1 block text-[10px] font-semibold text-slate-500">最小值</label>
                <input
                  type="number"
                  step="any"
                  value={rule?.kind === 'number_range' && rule.min !== undefined ? rule.min : ''}
                  onChange={(e) => {
                    const v = e.target.value === '' ? undefined : Number(e.target.value);
                    const curMax = rule?.kind === 'number_range' ? rule.max : undefined;
                    onChange(
                      colId,
                      v === undefined && curMax === undefined
                        ? undefined
                        : { kind: 'number_range', min: v, max: curMax }
                    );
                  }}
                  placeholder="不限"
                  className="w-full rounded-lg border border-slate-200 px-2 py-1.5 font-mono text-xs outline-none focus:border-blue-500"
                />
              </div>
              <div>
                <label className="mb-1 block text-[10px] font-semibold text-slate-500">最大值</label>
                <input
                  type="number"
                  step="any"
                  value={rule?.kind === 'number_range' && rule.max !== undefined ? rule.max : ''}
                  onChange={(e) => {
                    const v = e.target.value === '' ? undefined : Number(e.target.value);
                    const curMin = rule?.kind === 'number_range' ? rule.min : undefined;
                    onChange(
                      colId,
                      v === undefined && curMin === undefined
                        ? undefined
                        : { kind: 'number_range', min: curMin, max: v }
                    );
                  }}
                  placeholder="不限"
                  className="w-full rounded-lg border border-slate-200 px-2 py-1.5 font-mono text-xs outline-none focus:border-blue-500"
                />
              </div>
            </div>
          </div>
        )}

        {isDate && (
          <div className="space-y-2.5">
            {colId === 'schedule' && (
              <button
                type="button"
                onClick={() => {
                  const active = rule?.kind === 'date_range' && Boolean(rule.onlyLocked);
                  const curFrom = rule?.kind === 'date_range' ? rule.from : undefined;
                  const curTo = rule?.kind === 'date_range' ? rule.to : undefined;
                  if (active) {
                    onChange(
                      colId,
                      curFrom || curTo
                        ? { kind: 'date_range', from: curFrom, to: curTo }
                        : undefined
                    );
                  } else {
                    onChange(colId, {
                      kind: 'date_range',
                      from: curFrom,
                      to: curTo,
                      onlyLocked: true,
                    });
                  }
                }}
                className={`w-full rounded-lg border px-2.5 py-1.5 text-left text-[11px] font-semibold transition ${
                  rule?.kind === 'date_range' && rule.onlyLocked
                    ? 'border-amber-400 bg-amber-50 text-amber-800'
                    : 'border-slate-200 bg-white text-slate-600 hover:bg-slate-50'
                }`}
              >
                仅看已设置最早开始日期锁定的任务
              </button>
            )}
            <div className="space-y-1.5">
              <div>
                <label className="mb-1 block text-[10px] font-semibold text-slate-500">起始日期（含）</label>
                <input
                  type="date"
                  value={rule?.kind === 'date_range' ? rule.from ?? '' : ''}
                  onChange={(e) => {
                    const from = e.target.value || undefined;
                    const to = rule?.kind === 'date_range' ? rule.to : undefined;
                    const onlyLocked = rule?.kind === 'date_range' ? rule.onlyLocked : undefined;
                    onChange(
                      colId,
                      !from && !to && !onlyLocked
                        ? undefined
                        : { kind: 'date_range', from, to, onlyLocked }
                    );
                  }}
                  className="w-full rounded-lg border border-slate-200 px-2.5 py-1.5 font-mono text-xs outline-none focus:border-blue-500"
                />
              </div>
              <div>
                <label className="mb-1 block text-[10px] font-semibold text-slate-500">截止日期（含）</label>
                <input
                  type="date"
                  value={rule?.kind === 'date_range' ? rule.to ?? '' : ''}
                  onChange={(e) => {
                    const to = e.target.value || undefined;
                    const from = rule?.kind === 'date_range' ? rule.from : undefined;
                    const onlyLocked = rule?.kind === 'date_range' ? rule.onlyLocked : undefined;
                    onChange(
                      colId,
                      !from && !to && !onlyLocked
                        ? undefined
                        : { kind: 'date_range', from, to, onlyLocked }
                    );
                  }}
                  className="w-full rounded-lg border border-slate-200 px-2.5 py-1.5 font-mono text-xs outline-none focus:border-blue-500"
                />
              </div>
            </div>
          </div>
        )}

        {isPresence && (
          <div className="space-y-2">
            <div className="grid grid-cols-2 gap-1.5">
              <button
                type="button"
                onClick={() => onChange(colId, { kind: 'presence', mode: 'non_empty' })}
                className={`rounded-lg border px-2 py-1.5 text-[11px] font-semibold ${
                  rule?.kind === 'presence' && rule.mode === 'non_empty'
                    ? 'border-blue-500 bg-blue-50 text-blue-700'
                    : 'border-slate-200 bg-white text-slate-600 hover:bg-slate-50'
                }`}
              >
                {colId === 'deps' ? '有前置依赖' : '已挂交付物'}
              </button>
              <button
                type="button"
                onClick={() => onChange(colId, { kind: 'presence', mode: 'empty' })}
                className={`rounded-lg border px-2 py-1.5 text-[11px] font-semibold ${
                  rule?.kind === 'presence' && rule.mode === 'empty'
                    ? 'border-blue-500 bg-blue-50 text-blue-700'
                    : 'border-slate-200 bg-white text-slate-600 hover:bg-slate-50'
                }`}
              >
                {colId === 'deps' ? '无前置依赖' : '暂无交付物'}
              </button>
            </div>
          </div>
        )}

        {!isMultiSelect && !isNumeric && !isDate && !isPresence && (
          <div className="space-y-2">
            <input
              type="text"
              autoFocus
              value={rule?.kind === 'text' ? rule.query : ''}
              onChange={(e) => {
                const q = e.target.value;
                onChange(colId, q.trim() ? { kind: 'text', query: q, mode: 'contains' } : undefined);
              }}
              placeholder={`输入「${column.title}」包含关键字...`}
              className="w-full rounded-lg border border-slate-200 px-2.5 py-1.5 text-xs outline-none focus:border-blue-500"
            />
            <div className="grid grid-cols-2 gap-1.5">
              <button
                type="button"
                onClick={() => onChange(colId, { kind: 'text', query: '', mode: 'non_empty' })}
                className={`rounded-lg border px-2 py-1 text-[11px] font-medium ${
                  rule?.kind === 'text' && rule.mode === 'non_empty'
                    ? 'border-blue-500 bg-blue-50 text-blue-700'
                    : 'border-slate-200 bg-white text-slate-600 hover:bg-slate-50'
                }`}
              >
                仅看非空
              </button>
              <button
                type="button"
                onClick={() => onChange(colId, { kind: 'text', query: '', mode: 'empty' })}
                className={`rounded-lg border px-2 py-1 text-[11px] font-medium ${
                  rule?.kind === 'text' && rule.mode === 'empty'
                    ? 'border-blue-500 bg-blue-50 text-blue-700'
                    : 'border-slate-200 bg-white text-slate-600 hover:bg-slate-50'
                }`}
              >
                仅看空值
              </button>
            </div>
          </div>
        )}
      </div>

      <div className="flex items-center justify-between border-t border-slate-100 bg-slate-50/80 px-3 py-2">
        <button
          type="button"
          onClick={() => onChange(colId, undefined)}
          className="inline-flex items-center gap-1 rounded-md px-2 py-1 text-[11px] font-medium text-slate-500 hover:bg-slate-200/70 hover:text-slate-800"
        >
          <RotateCcw className="h-3 w-3" />
          清除该列筛选
        </button>
        <button
          type="button"
          onClick={onClose}
          className="rounded-lg bg-slate-900 px-3 py-1 text-[11px] font-semibold text-white hover:bg-slate-800"
        >
          完成
        </button>
      </div>
    </AnchoredPortalPanel>
  );
};

// ============================================================================
// 2. Toolbar Sort Config Popover (Column + Direction + Flat/Sibling Scope)
// ============================================================================
export interface WBSSortPopoverProps {
  open: boolean;
  anchorRect: DOMRect | null;
  anchorEl?: HTMLElement | null;
  columns: ResolvedWBSColumn[];
  sort: WBSSortConfig | null;
  onChange: (next: WBSSortConfig | null) => void;
  onClose: () => void;
}

const SORT_PRESETS: Array<{ label: string; colId: string; direction: SortDirection }> = [
  { label: '工期由长到短', colId: 'duration', direction: 'desc' },
  { label: '优先级 P0→P3', colId: 'priority', direction: 'asc' },
  { label: '最早开始排期', colId: 'schedule', direction: 'asc' },
  { label: '关键浮动优先', colId: 'float', direction: 'asc' },
  { label: '完成进度降序', colId: 'progress', direction: 'desc' },
];

export const WBSSortPopover: React.FC<WBSSortPopoverProps> = ({
  open,
  anchorRect,
  anchorEl,
  columns,
  sort,
  onChange,
  onClose,
}) => {
  const colOptions: SelectOption[] = useMemo(
    () =>
      columns.map((c) => ({
        value: c.id,
        label: c.kind === 'custom' ? `${c.title}（自定义）` : c.title,
      })),
    [columns]
  );

  const activeColId = sort?.colId ?? 'priority';
  const activeDir: SortDirection = sort?.direction ?? 'asc';
  const activeScope: SortScope = sort?.scope ?? 'flat';

  return (
    <AnchoredPortalPanel
      open={open}
      anchorRect={anchorRect}
      anchorEl={anchorEl}
      width={308}
      align="right"
      onClose={onClose}
    >
      <div className="flex items-center justify-between border-b border-slate-100 bg-slate-50/85 px-3.5 py-2.5">
        <div className="font-bold text-slate-900">排序设置</div>
        <button
          type="button"
          onClick={onClose}
          className="rounded p-0.5 text-slate-400 hover:bg-slate-200/70 hover:text-slate-700"
        >
          <X className="h-3.5 w-3.5" />
        </button>
      </div>

      <div className="space-y-3 p-3.5">
        <div>
          <div className="mb-1.5 text-[11px] font-semibold text-slate-500">常用一键排序</div>
          <div className="flex flex-wrap gap-1.5">
            {SORT_PRESETS.map((p) => {
              const isAct = sort?.colId === p.colId && sort.direction === p.direction;
              return (
                <button
                  key={`${p.colId}_${p.direction}`}
                  type="button"
                  onClick={() =>
                    onChange({ colId: p.colId, direction: p.direction, scope: activeScope })
                  }
                  className={`rounded-md border px-2 py-1 text-[11px] font-medium transition ${
                    isAct
                      ? 'border-blue-500 bg-blue-50 font-semibold text-blue-700'
                      : 'border-slate-200 bg-white text-slate-600 hover:border-blue-300 hover:bg-slate-50'
                  }`}
                >
                  {p.label}
                </button>
              );
            })}
          </div>
        </div>

        <div className="space-y-2 border-t border-slate-100 pt-2.5">
          <div className="text-[11px] font-semibold text-slate-600">按任意字段排序</div>
          <SelectDropdown
            value={activeColId}
            options={colOptions}
            searchable
            size="sm"
            onChange={(colId) => onChange({ colId, direction: activeDir, scope: activeScope })}
          />

          <div className="grid grid-cols-2 gap-1.5">
            <button
              type="button"
              onClick={() =>
                onChange({ colId: activeColId, direction: 'asc', scope: activeScope })
              }
              className={`inline-flex items-center justify-center gap-1 rounded-lg border py-1.5 text-[11px] font-semibold ${
                sort && activeDir === 'asc'
                  ? 'border-blue-500 bg-blue-50 text-blue-700'
                  : 'border-slate-200 bg-white text-slate-600 hover:bg-slate-50'
              }`}
            >
              <ArrowUpAZ className="h-3.5 w-3.5" />
              升序 (小→大)
            </button>
            <button
              type="button"
              onClick={() =>
                onChange({ colId: activeColId, direction: 'desc', scope: activeScope })
              }
              className={`inline-flex items-center justify-center gap-1 rounded-lg border py-1.5 text-[11px] font-semibold ${
                sort && activeDir === 'desc'
                  ? 'border-blue-500 bg-blue-50 text-blue-700'
                  : 'border-slate-200 bg-white text-slate-600 hover:bg-slate-50'
              }`}
            >
              <ArrowDownAZ className="h-3.5 w-3.5" />
              降序 (大→小)
            </button>
          </div>
        </div>

        <div className="space-y-1.5 border-t border-slate-100 pt-2.5">
          <div className="text-[11px] font-semibold text-slate-600">层级模式</div>
          <div className="grid grid-cols-2 gap-1.5">
            <button
              type="button"
              onClick={() =>
                onChange({ colId: activeColId, direction: activeDir, scope: 'flat' })
              }
              className={`rounded-lg border px-2 py-1.5 text-[11px] font-medium ${
                activeScope === 'flat'
                  ? 'border-slate-900 bg-slate-900 text-white'
                  : 'border-slate-200 bg-white text-slate-600 hover:bg-slate-50'
              }`}
            >
              全局平铺排行
            </button>
            <button
              type="button"
              onClick={() =>
                onChange({ colId: activeColId, direction: activeDir, scope: 'sibling' })
              }
              className={`rounded-lg border px-2 py-1.5 text-[11px] font-medium ${
                activeScope === 'sibling'
                  ? 'border-slate-900 bg-slate-900 text-white'
                  : 'border-slate-200 bg-white text-slate-600 hover:bg-slate-50'
              }`}
            >
              保持 WBS 树内排序
            </button>
          </div>
        </div>
      </div>

      <div className="flex items-center justify-between border-t border-slate-100 bg-slate-50/80 px-3 py-2">
        <button
          type="button"
          onClick={() => {
            onChange(null);
            onClose();
          }}
          className="inline-flex items-center gap-1 rounded-md px-2 py-1 text-[11px] font-medium text-slate-500 hover:bg-slate-200/70 hover:text-slate-800"
        >
          <RotateCcw className="h-3 w-3" />
          恢复 WBS 默认层级序
        </button>
        <button
          type="button"
          onClick={onClose}
          className="rounded-lg bg-slate-900 px-3 py-1 text-[11px] font-semibold text-white hover:bg-slate-800"
        >
          确定
        </button>
      </div>
    </AnchoredPortalPanel>
  );
};

// ============================================================================
// 3. Column Header Dropdown / Right-Click Action Menu
// ============================================================================
export interface WBSHeaderMenuPopoverProps {
  open: boolean;
  anchorRect: DOMRect | null;
  anchorEl?: HTMLElement | null;
  column: ResolvedWBSColumn | null;
  activeSort: WBSSortConfig | null;
  canWrite: boolean;
  onSort: (colId: string, dir: SortDirection) => void;
  onClearSort: () => void;
  onOpenFilter: (col: ResolvedWBSColumn, rect: DOMRect) => void;
  onInsertAdjacent: (colId: string, side: 'left' | 'right', rect: DOMRect) => void;
  onResetWidth: (col: ResolvedWBSColumn) => void;
  onHideColumn: (colId: string) => void;
  onEditCustomColumn: (col: WBSCustomColumnDef) => void;
  onDeleteCustomColumn: (colId: string) => void;
  onClose: () => void;
}

export const WBSHeaderMenuPopover: React.FC<WBSHeaderMenuPopoverProps> = ({
  open,
  anchorRect,
  anchorEl,
  column,
  activeSort,
  canWrite,
  onSort,
  onClearSort,
  onOpenFilter,
  onInsertAdjacent,
  onResetWidth,
  onHideColumn,
  onEditCustomColumn,
  onDeleteCustomColumn,
  onClose,
}) => {
  const [confirmDelete, setConfirmDelete] = useState(false);

  useEffect(() => {
    setConfirmDelete(false);
  }, [open, column?.id]);

  if (!open || !column || !anchorRect) return null;
  const isSortedThis = activeSort?.colId === column.id;

  const itemCls =
    'flex w-full items-center gap-2 rounded-lg px-2.5 py-1.5 text-left text-xs font-medium text-slate-700 transition-colors hover:bg-slate-100';

  return (
    <AnchoredPortalPanel
      open={open}
      anchorRect={anchorRect}
      anchorEl={anchorEl}
      width={206}
      onClose={onClose}
    >
      <div className="p-1.5">
        <div className="mb-1 truncate px-2.5 py-1 text-[10px] font-semibold tracking-wide text-slate-400">
          {column.title}
        </div>

        <button
          type="button"
          onClick={() => {
            onSort(column.id, 'asc');
            onClose();
          }}
          className={`${itemCls} ${
            isSortedThis && activeSort.direction === 'asc' ? 'bg-blue-50 text-blue-700' : ''
          }`}
        >
          <ArrowUpAZ className="h-3.5 w-3.5 text-slate-400" />
          升序排列 (小→大)
        </button>

        <button
          type="button"
          onClick={() => {
            onSort(column.id, 'desc');
            onClose();
          }}
          className={`${itemCls} ${
            isSortedThis && activeSort.direction === 'desc' ? 'bg-blue-50 text-blue-700' : ''
          }`}
        >
          <ArrowDownAZ className="h-3.5 w-3.5 text-slate-400" />
          降序排列 (大→小)
        </button>

        {isSortedThis && (
          <button
            type="button"
            onClick={() => {
              onClearSort();
              onClose();
            }}
            className={itemCls}
          >
            <RotateCcw className="h-3.5 w-3.5 text-slate-400" />
            恢复默认层级序
          </button>
        )}

        <button
          type="button"
          onClick={() => {
            onClose();
            onOpenFilter(column, anchorRect);
          }}
          className={itemCls}
        >
          <Filter className="h-3.5 w-3.5 text-blue-500" />
          按此列筛选...
        </button>

        {canWrite && (
          <>
            <div className="my-1 border-t border-slate-100" />
            <button
              type="button"
              onClick={() => {
                onClose();
                onInsertAdjacent(column.id, 'left', anchorRect);
              }}
              className={itemCls}
            >
              <ArrowLeftToLine className="h-3.5 w-3.5 text-slate-400" />
              向左插入新列
            </button>
            <button
              type="button"
              onClick={() => {
                onClose();
                onInsertAdjacent(column.id, 'right', anchorRect);
              }}
              className={itemCls}
            >
              <ArrowRightToLine className="h-3.5 w-3.5 text-slate-400" />
              向右插入新列
            </button>
          </>
        )}

        <div className="my-1 border-t border-slate-100" />
        <button
          type="button"
          onClick={() => {
            onResetWidth(column);
            onClose();
          }}
          className={itemCls}
        >
          <RotateCcw className="h-3.5 w-3.5 text-slate-400" />
          恢复默认列宽
        </button>

        {column.kind === 'custom' && column.customDef && canWrite && (
          <button
            type="button"
            onClick={() => {
              onClose();
              onEditCustomColumn(column.customDef!);
            }}
            className={itemCls}
          >
            <Pencil className="h-3.5 w-3.5 text-slate-400" />
            编辑字段配置
          </button>
        )}

        {!column.lockVisible && (
          <button
            type="button"
            onClick={() => {
              onHideColumn(column.id);
              onClose();
            }}
            className={itemCls}
          >
            <EyeOff className="h-3.5 w-3.5 text-slate-400" />
            隐藏此列
          </button>
        )}

        {column.kind === 'custom' && canWrite && (
          confirmDelete ? (
            <div className="mt-1 space-y-1.5 rounded-lg border border-red-200 bg-red-50/80 p-2">
              <div className="text-[11px] font-semibold text-red-800">
                确认删除「{column.title}」及全部单元格值？
              </div>
              <div className="flex items-center justify-end gap-1.5">
                <button
                  type="button"
                  onClick={() => setConfirmDelete(false)}
                  className="rounded-md border border-slate-200 bg-white px-2 py-0.5 text-[11px] font-medium text-slate-600 hover:bg-slate-50"
                >
                  取消
                </button>
                <button
                  type="button"
                  onClick={() => {
                    onDeleteCustomColumn(column.id);
                    onClose();
                  }}
                  className="rounded-md bg-red-600 px-2 py-0.5 text-[11px] font-semibold text-white hover:bg-red-700"
                >
                  确认删除
                </button>
              </div>
            </div>
          ) : (
            <button
              type="button"
              onClick={() => setConfirmDelete(true)}
              className="flex w-full items-center gap-2 rounded-lg px-2.5 py-1.5 text-left text-xs font-medium text-red-600 transition-colors hover:bg-red-50"
            >
              <Trash2 className="h-3.5 w-3.5" />
              删除该自定义列
            </button>
          )
        )}
      </div>
    </AnchoredPortalPanel>
  );
};

// ============================================================================
// 4. Feishu-Style Quick-Add Column Popover (1-Click Templates + Inline Create)
// ============================================================================
const TYPE_SHORT_PILLS: Array<{
  type: WBSCustomColumnType;
  label: string;
  icon: React.ReactNode;
}> = [
  { type: 'text', label: '文本', icon: <Type className="h-3 w-3" /> },
  { type: 'select', label: '单选', icon: <Tag className="h-3 w-3" /> },
  { type: 'number', label: '数字', icon: <Hash className="h-3 w-3" /> },
  { type: 'date', label: '日期', icon: <Calendar className="h-3 w-3" /> },
  { type: 'url', label: '外链', icon: <Link2 className="h-3 w-3" /> },
];

const ONE_CLICK_COLUMN_TEMPLATES: Array<{
  title: string;
  type: WBSCustomColumnType;
  badge: string;
  optionLabels?: string[];
}> = [
  {
    title: '所属模块',
    type: 'select',
    badge: '单选',
    optionLabels: ['前端', '后端', '测试', '设计'],
  },
  { title: '需求编号', type: 'text', badge: '文本' },
  { title: '预计工时(h)', type: 'number', badge: '数字' },
  { title: '提测日期', type: 'date', badge: '日期' },
  { title: '设计稿/PRD', type: 'url', badge: '外链' },
];

export interface WBSQuickAddColumnPopoverProps {
  open: boolean;
  anchorRect: DOMRect | null;
  anchorEl?: HTMLElement | null;
  insertHint?: { targetColId: string; side: 'left' | 'right'; targetTitle: string } | null;
  existingColumns: WBSCustomColumnDef[];
  onQuickCreate: (
    col: WBSCustomColumnDef,
    insertHint?: { targetColId: string; side: 'left' | 'right' } | null
  ) => Promise<boolean>;
  onOpenFullModal: () => void;
  onClose: () => void;
}

export const WBSQuickAddColumnPopover: React.FC<WBSQuickAddColumnPopoverProps> = ({
  open,
  anchorRect,
  anchorEl,
  insertHint,
  existingColumns,
  onQuickCreate,
  onOpenFullModal,
  onClose,
}) => {
  const [title, setTitle] = useState('');
  const [colType, setColType] = useState<WBSCustomColumnType>('text');
  const [options, setOptions] = useState<WBSCustomColumnOption[]>([
    createCustomOption('前端', 0),
    createCustomOption('后端', 1),
    createCustomOption('测试', 2),
  ]);
  const [newOptText, setNewOptText] = useState('');
  const [error, setError] = useState('');
  const [saving, setSaving] = useState(false);

  useEffect(() => {
    if (!open) return;
    setTitle('');
    setColType('text');
    setError('');
    setNewOptText('');
    setOptions([
      createCustomOption('前端', 0),
      createCustomOption('后端', 1),
      createCustomOption('测试', 2),
    ]);
  }, [open]);

  const existingTitles = useMemo(
    () => new Set(existingColumns.map((c) => c.title.trim())),
    [existingColumns]
  );

  const handleOneClickTemplate = async (tpl: (typeof ONE_CLICK_COLUMN_TEMPLATES)[number]) => {
    if (saving || existingColumns.length >= 20) return;
    setSaving(true);
    const def: WBSCustomColumnDef = {
      id: createCustomColumnId(),
      title: tpl.title,
      type: tpl.type,
      width: CUSTOM_COL_TYPE_META[tpl.type].defaultWidth,
      ...(tpl.type === 'select' && tpl.optionLabels
        ? { options: tpl.optionLabels.map((l, idx) => createCustomOption(l, idx)) }
        : {}),
    };
    const ok = await onQuickCreate(def, insertHint);
    setSaving(false);
    if (ok) onClose();
  };

  const handleAddTagOpt = () => {
    const t = newOptText.trim();
    if (!t) return;
    if (options.length >= 20 || options.some((o) => o.label === t)) return;
    setOptions((prev) => [...prev, createCustomOption(t, prev.length)]);
    setNewOptText('');
  };

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    const cleanTitle = title.trim();
    if (!cleanTitle) {
      setError('请输入列名称');
      return;
    }
    if (existingColumns.length >= 20) {
      setError('单项目最多支持 20 个自定义列');
      return;
    }
    if (colType === 'select' && options.length === 0) {
      setError('请至少保留 1 个标签选项');
      return;
    }
    setSaving(true);
    const def: WBSCustomColumnDef = {
      id: createCustomColumnId(),
      title: cleanTitle.slice(0, 40),
      type: colType,
      width: CUSTOM_COL_TYPE_META[colType].defaultWidth,
      ...(colType === 'select' ? { options } : {}),
    };
    const ok = await onQuickCreate(def, insertHint);
    setSaving(false);
    if (ok) onClose();
  };

  return (
    <AnchoredPortalPanel
      open={open}
      anchorRect={anchorRect}
      anchorEl={anchorEl}
      width={344}
      align="right"
      priority={70}
      onClose={onClose}
    >
      <div className="flex items-center justify-between border-b border-slate-100 bg-slate-50/85 px-3.5 py-2.5">
        <div className="min-w-0">
          <div className="flex items-center gap-1.5 font-bold text-slate-900">
            <Sparkles className="h-3.5 w-3.5 text-blue-600" />
            <span>
              {insertHint
                ? `在「${insertHint.targetTitle}」${insertHint.side === 'left' ? '左侧' : '右侧'}插入列`
                : '快速新增字段列'}
            </span>
          </div>
          <div className="text-[10px] text-slate-500">
            输入名称回车即建，或点下方常用模板 1 秒添加（{existingColumns.length}/20）
          </div>
        </div>
        <button
          type="button"
          onClick={onClose}
          className="rounded p-0.5 text-slate-400 hover:bg-slate-200/70 hover:text-slate-700"
        >
          <X className="h-3.5 w-3.5" />
        </button>
      </div>

      {/* Section 1: 1-Click Preset Templates */}
      <div className="border-b border-slate-100 bg-blue-50/35 px-3.5 py-2.5">
        <div className="mb-1.5 text-[10px] font-semibold tracking-wide text-slate-500">
          常用字段一键秒建
        </div>
        <div className="flex flex-wrap gap-1.5">
          {ONE_CLICK_COLUMN_TEMPLATES.map((tpl) => {
            const exists = existingTitles.has(tpl.title);
            return (
              <button
                key={tpl.title}
                type="button"
                disabled={saving || exists || existingColumns.length >= 20}
                onClick={() => void handleOneClickTemplate(tpl)}
                className={`inline-flex items-center gap-1 rounded-lg border px-2 py-1 text-[11px] font-medium transition ${
                  exists
                    ? 'cursor-not-allowed border-slate-200 bg-slate-100 text-slate-400'
                    : 'border-blue-200/80 bg-white text-slate-700 hover:border-blue-400 hover:bg-blue-50 hover:text-blue-700'
                }`}
              >
                {exists ? (
                  <Check className="h-3 w-3 text-emerald-500" />
                ) : (
                  <Plus className="h-3 w-3 text-blue-600" />
                )}
                <span>{tpl.title}</span>
                <span className="rounded bg-slate-100 px-1 py-0.2 text-[9px] text-slate-500">
                  {tpl.badge}
                </span>
              </button>
            );
          })}
        </div>
      </div>

      {/* Section 2: Inline Custom Column Builder */}
      <form onSubmit={handleSubmit} className="space-y-3 p-3.5">
        <div>
          <input
            type="text"
            autoFocus
            maxLength={40}
            value={title}
            onChange={(e) => {
              setTitle(e.target.value);
              setError('');
            }}
            placeholder="自定义列名称（按 Enter 立即添加）..."
            className="w-full rounded-lg border border-slate-200 bg-white px-2.5 py-1.5 text-xs font-medium text-slate-900 outline-none focus:border-blue-500 focus:ring-2 focus:ring-blue-500/15"
          />
        </div>

        <div className="grid grid-cols-5 gap-1">
          {TYPE_SHORT_PILLS.map((p) => {
            const active = colType === p.type;
            return (
              <button
                key={p.type}
                type="button"
                onClick={() => setColType(p.type)}
                className={`flex flex-col items-center justify-center gap-1 rounded-lg border py-1.5 text-[10px] font-semibold transition ${
                  active
                    ? 'border-blue-500 bg-blue-50 text-blue-700'
                    : 'border-slate-200 bg-white text-slate-600 hover:bg-slate-50'
                }`}
              >
                {p.icon}
                <span>{p.label}</span>
              </button>
            );
          })}
        </div>

        {colType === 'select' && (
          <div className="space-y-2 rounded-lg border border-slate-200 bg-slate-50/70 p-2.5">
            <div className="flex flex-wrap gap-1">
              {options.map((opt) => (
                <span
                  key={opt.id}
                  style={{ backgroundColor: opt.bg, color: opt.color }}
                  className="inline-flex items-center gap-1 rounded-full px-2 py-0.5 text-[10px] font-semibold"
                >
                  {opt.label}
                  <button
                    type="button"
                    onClick={() => setOptions((prev) => prev.filter((o) => o.id !== opt.id))}
                    className="rounded-full hover:bg-black/10"
                  >
                    <X className="h-2.5 w-2.5" />
                  </button>
                </span>
              ))}
            </div>
            <div className="flex items-center gap-1">
              <input
                type="text"
                maxLength={32}
                value={newOptText}
                onChange={(e) => setNewOptText(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === 'Enter') {
                    e.preventDefault();
                    handleAddTagOpt();
                  }
                }}
                placeholder="输入标签名添加..."
                className="min-w-0 flex-1 rounded-md border border-slate-200 bg-white px-2 py-1 text-[11px] outline-none focus:border-blue-500"
              />
              <button
                type="button"
                onClick={handleAddTagOpt}
                className="rounded-md border border-slate-200 bg-white px-2 py-1 text-[11px] font-semibold text-slate-600 hover:bg-slate-100"
              >
                + 选项
              </button>
            </div>
          </div>
        )}

        {error && <div className="text-[11px] font-medium text-red-600">{error}</div>}

        <div className="flex items-center justify-between pt-0.5">
          <button
            type="button"
            onClick={() => {
              onClose();
              onOpenFullModal();
            }}
            className="text-[11px] font-medium text-slate-400 hover:text-blue-600"
          >
            高级配色配置...
          </button>
          <button
            type="submit"
            disabled={saving || !title.trim()}
            className="inline-flex items-center gap-1 rounded-lg bg-slate-900 px-3 py-1.5 text-[11px] font-semibold text-white hover:bg-slate-800 disabled:opacity-40"
          >
            <Plus className="h-3.5 w-3.5" />
            {saving ? '添加中...' : '立即添加'}
          </button>
        </div>
      </form>
    </AnchoredPortalPanel>
  );
};
