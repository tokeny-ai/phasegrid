import React, { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { createPortal } from 'react-dom';
import {
  Calendar,
  ExternalLink,
  Link2,
  Lock,
  Plus,
  Trash2,
  Unlock,
  X,
} from 'lucide-react';
import {
  formatEndSlotInclusive,
  formatSlotShort,
  parseIsoDateToSlot,
  slotToIsoDate,
} from '../../calendar/bitsetCalendar';
import { useEscapeLayer } from '../../shared/escapeStack';
import { SelectDropdown } from '../../shared/SelectDropdown';
import { toSafeExternalHref } from '../../shared/security';
import { projectStore } from '../../store/projectStore';
import type {
  DeliverableLink,
  DepType,
  DependencyEntity,
  TaskEntity,
} from '../../types/domain';

/**
 * Shared portal shell anchored to a clicked WBS table cell.
 */
const AnchoredCellPopover: React.FC<{
  anchorRect: DOMRect;
  anchorEl?: HTMLElement | null;
  width: number;
  title: string;
  subtitle?: string;
  onClose: () => void;
  children: React.ReactNode;
}> = ({ anchorRect, anchorEl, width, title, subtitle, onClose, children }) => {
  const panelRef = useRef<HTMLDivElement | null>(null);
  const [pos, setPos] = useState<{ top: number; left: number }>({
    top: anchorRect.bottom + 4,
    left: anchorRect.left,
  });

  useEscapeLayer(true, onClose, 55);

  const computePos = (rect: DOMRect) => {
    const estH = panelRef.current?.offsetHeight ?? 240;
    const spaceBelow = window.innerHeight - rect.bottom - 10;
    const openUp = spaceBelow < estH && rect.top > estH + 10;
    const top = openUp
      ? Math.max(8, rect.top - estH - 4)
      : Math.min(rect.bottom + 4, Math.max(8, window.innerHeight - estH - 8));
    let left = rect.left;
    if (left + width > window.innerWidth - 12) {
      left = Math.max(12, window.innerWidth - width - 12);
    }
    if (left < 12) left = 12;
    return { top, left };
  };

  useLayoutEffect(() => {
    setPos(computePos(anchorEl && anchorEl.isConnected ? anchorEl.getBoundingClientRect() : anchorRect));
  }, [anchorRect, anchorEl, width]);

  useEffect(() => {
    const onMouseDown = (e: MouseEvent) => {
      const target = e.target as HTMLElement | null;
      if (!target) return;
      if (anchorEl?.contains(target)) return;
      if (panelRef.current?.contains(target)) return;
      // Do not close if user clicked inside a nested SelectDropdown portal menu
      if (target.closest('[role="listbox"]')) return;
      onClose();
    };
    const onViewportChange = (ev: Event) => {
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
    document.addEventListener('mousedown', onMouseDown);
    window.addEventListener('resize', onViewportChange);
    window.addEventListener('scroll', onViewportChange, true);
    return () => {
      document.removeEventListener('mousedown', onMouseDown);
      window.removeEventListener('resize', onViewportChange);
      window.removeEventListener('scroll', onViewportChange, true);
    };
  }, [onClose, anchorEl, width]);

  return createPortal(
    <div
      ref={panelRef}
      onClick={(e) => e.stopPropagation()}
      onDoubleClick={(e) => e.stopPropagation()}
      style={{ position: 'fixed', top: pos.top, left: pos.left, width, zIndex: 80 }}
      className="overflow-hidden rounded-xl border border-slate-200/90 bg-white text-xs shadow-[0_14px_38px_-10px_rgba(15,23,42,0.24)]"
    >
      <div className="flex items-center justify-between border-b border-slate-100 bg-slate-50/80 px-3 py-2">
        <div className="min-w-0">
          <div className="truncate font-bold text-slate-900">{title}</div>
          {subtitle && <div className="truncate text-[10px] text-slate-500">{subtitle}</div>}
        </div>
        <button
          type="button"
          onClick={onClose}
          className="ml-2 rounded p-0.5 text-slate-400 hover:bg-slate-200/60 hover:text-slate-700"
        >
          <X className="h-3.5 w-3.5" />
        </button>
      </div>
      <div className="p-3">{children}</div>
    </div>,
    document.body
  );
};

// ============================================================================
// 1. Schedule / Earliest Start Lock Cell Popover
// ============================================================================
export const ScheduleCellPopover: React.FC<{
  task: TaskEntity;
  anchorRect: DOMRect;
  anchorEl?: HTMLElement | null;
  onClose: () => void;
}> = ({ task, anchorRect, anchorEl, onClose }) => {
  const initialDate =
    task.constraintStartSlot >= 0
      ? slotToIsoDate(task.constraintStartSlot)
      : slotToIsoDate(task.startSlot);
  const [dateVal, setDateVal] = useState(initialDate);
  const [saving, setSaving] = useState(false);

  const handleApply = async () => {
    const slot = parseIsoDateToSlot(dateVal);
    if (slot === null) return;
    setSaving(true);
    await projectStore.updateTaskFields(task.id, { constraintStartSlot: slot });
    setSaving(false);
    onClose();
  };

  const handleUnlock = async () => {
    setSaving(true);
    await projectStore.updateTaskFields(task.id, { constraintStartSlot: -1 });
    setSaving(false);
    onClose();
  };

  return (
    <AnchoredCellPopover
      anchorRect={anchorRect}
      anchorEl={anchorEl}
      width={272}
      title="调整计划排期（最早开始日期锁定）"
      subtitle={`当前自动排期：${formatSlotShort(task.startSlot, false)} → ${formatEndSlotInclusive(
        task.endSlot,
        task.startSlot
      )}`}
      onClose={onClose}
    >
      <div className="space-y-2.5">
        <div>
          <label className="mb-1 flex items-center gap-1 text-[11px] font-semibold text-slate-600">
            <Calendar className="h-3 w-3 text-indigo-600" />
            最早开始日期（不早于）
          </label>
          <input
            type="date"
            value={dateVal}
            onChange={(e) => setDateVal(e.target.value)}
            className="w-full rounded-lg border border-slate-200 bg-white px-2.5 py-1.5 font-mono text-xs text-slate-800 outline-none focus:border-indigo-500"
          />
        </div>

        <div className="flex items-center justify-between gap-2 pt-1">
          {task.constraintStartSlot >= 0 ? (
            <button
              type="button"
              disabled={saving}
              onClick={() => void handleUnlock()}
              className="inline-flex cursor-pointer items-center gap-1 rounded-lg border border-amber-200 bg-amber-50 px-2.5 py-1.5 text-[11px] font-semibold text-amber-800 hover:bg-amber-100 disabled:opacity-50"
            >
              <Unlock className="h-3 w-3" />
              解除锁定
            </button>
          ) : (
            <span className="inline-flex items-center gap-1 text-[10px] text-slate-400">
              <Lock className="h-3 w-3" />
              当前按依赖自动顺排
            </span>
          )}
          <button
            type="button"
            disabled={saving || !dateVal}
            onClick={() => void handleApply()}
            className="cursor-pointer rounded-lg bg-indigo-600 px-3 py-1.5 text-[11px] font-semibold text-white hover:bg-indigo-500 disabled:opacity-50"
          >
            {saving ? '重算中...' : '应用日期'}
          </button>
        </div>
      </div>
    </AnchoredCellPopover>
  );
};

// ============================================================================
// 2. Progress % Cell Popover
// ============================================================================
export const ProgressCellPopover: React.FC<{
  task: TaskEntity;
  anchorRect: DOMRect;
  anchorEl?: HTMLElement | null;
  onClose: () => void;
}> = ({ task, anchorRect, anchorEl, onClose }) => {
  const [pct, setPct] = useState(task.progressPct);
  const [saving, setSaving] = useState(false);

  const commitPct = async (next: number) => {
    const clamped = Math.max(0, Math.min(100, Math.round(next)));
    setPct(clamped);
    setSaving(true);
    await projectStore.updateTaskFields(task.id, { progressPct: clamped });
    setSaving(false);
    onClose();
  };

  return (
    <AnchoredCellPopover
      anchorRect={anchorRect}
      anchorEl={anchorEl}
      width={256}
      title="调整完成进度"
      subtitle={task.title}
      onClose={onClose}
    >
      <div className="space-y-3">
        <div className="flex items-center gap-2">
          <input
            type="range"
            min={0}
            max={100}
            step={5}
            value={pct}
            onChange={(e) => setPct(Number(e.target.value))}
            className="h-1.5 flex-1 cursor-pointer accent-blue-600"
          />
          <div className="flex items-center rounded-lg border border-slate-200 bg-white px-2 py-1">
            <input
              type="number"
              min={0}
              max={100}
              value={pct}
              onChange={(e) => setPct(Math.max(0, Math.min(100, Number(e.target.value) || 0)))}
              onKeyDown={(e) => {
                if (e.key === 'Enter') {
                  e.preventDefault();
                  void commitPct(pct);
                }
              }}
              className="w-10 text-right font-mono text-xs font-semibold text-slate-800 outline-none"
            />
            <span className="ml-0.5 text-[11px] text-slate-400">%</span>
          </div>
        </div>

        <div className="flex items-center justify-between gap-1">
          {[0, 25, 50, 75, 100].map((v) => (
            <button
              key={v}
              type="button"
              disabled={saving}
              onClick={() => void commitPct(v)}
              className={`flex-1 rounded-md border py-1 font-mono text-[11px] font-semibold transition ${
                pct === v
                  ? 'border-blue-500 bg-blue-50 text-blue-700'
                  : 'border-slate-200 bg-white text-slate-600 hover:bg-slate-50'
              }`}
            >
              {v}%
            </button>
          ))}
        </div>

        <div className="flex justify-end">
          <button
            type="button"
            disabled={saving}
            onClick={() => void commitPct(pct)}
            className="rounded-lg bg-slate-900 px-3 py-1 text-[11px] font-semibold text-white hover:bg-slate-800 disabled:opacity-50"
          >
            {saving ? '保存中...' : '确定'}
          </button>
        </div>
      </div>
    </AnchoredCellPopover>
  );
};

// ============================================================================
// 3. Predecessors Cell Popover (Inline Link / Unlink)
// ============================================================================
export const PredecessorsCellPopover: React.FC<{
  task: TaskEntity;
  depsList: DependencyEntity[];
  orderedTasks: TaskEntity[];
  wbsCodeById: Record<string, string>;
  anchorRect: DOMRect;
  anchorEl?: HTMLElement | null;
  onClose: () => void;
}> = ({ task, depsList, orderedTasks, wbsCodeById, anchorRect, anchorEl, onClose }) => {
  const [predId, setPredId] = useState('');
  const [depType, setDepType] = useState<DepType>('FS');
  const [busy, setBusy] = useState(false);

  const incoming = useMemo(
    () => depsList.filter((d) => d.succTaskId === task.id),
    [depsList, task.id]
  );

  const existingPredIds = useMemo(() => new Set(incoming.map((d) => d.predTaskId)), [incoming]);

  const candidateOptions = useMemo(() => {
    return orderedTasks
      .filter((t) => t.id !== task.id && !existingPredIds.has(t.id) && t.status !== 'cancelled')
      .map((t) => ({
        value: t.id,
        label: `#${wbsCodeById[t.id] ?? '?'} ${t.title}`,
      }));
  }, [orderedTasks, task.id, existingPredIds, wbsCodeById]);

  const handleLink = async () => {
    if (!predId) return;
    setBusy(true);
    const ok = await projectStore.linkDependency(predId, task.id, depType, 0);
    setBusy(false);
    if (ok) setPredId('');
  };

  return (
    <AnchoredCellPopover
      anchorRect={anchorRect}
      anchorEl={anchorEl}
      width={316}
      title="前置依赖管理"
      subtitle={`当前任务：#${wbsCodeById[task.id] ?? ''} ${task.title}`}
      onClose={onClose}
    >
      <div className="space-y-2.5">
        {incoming.length === 0 ? (
          <div className="rounded-lg border border-dashed border-slate-200 px-3 py-2 text-center text-[11px] text-slate-400">
            暂无前置依赖，可从下方直接建立逻辑连线
          </div>
        ) : (
          <div className="max-h-32 space-y-1 overflow-y-auto">
            {incoming.map((d) => {
              const predTask = orderedTasks.find((t) => t.id === d.predTaskId);
              const code = wbsCodeById[d.predTaskId] ?? '?';
              return (
                <div
                  key={d.id}
                  className="flex items-center justify-between gap-2 rounded-lg border border-slate-200/80 bg-slate-50 px-2.5 py-1.5"
                >
                  <div className="flex min-w-0 items-center gap-1.5">
                    <span className="rounded bg-slate-900 px-1.5 py-0.5 font-mono text-[10px] font-bold text-white">
                      #{code}
                    </span>
                    <span className="truncate font-medium text-slate-700">
                      {predTask?.title ?? '未知任务'}
                    </span>
                    <span className="shrink-0 rounded bg-blue-100 px-1 py-0.2 font-mono text-[10px] font-semibold text-blue-700">
                      {d.depType}
                    </span>
                  </div>
                  <button
                    type="button"
                    onClick={() => void projectStore.unlinkDependency(d.id)}
                    title="移除该前置依赖"
                    className="rounded p-1 text-slate-400 hover:bg-red-50 hover:text-red-600"
                  >
                    <Trash2 className="h-3 w-3" />
                  </button>
                </div>
              );
            })}
          </div>
        )}

        <div className="space-y-1.5 border-t border-slate-100 pt-2.5">
          <div className="flex items-center gap-1 text-[11px] font-semibold text-slate-600">
            <Link2 className="h-3 w-3 text-blue-600" />
            添加前置任务
          </div>
          <SelectDropdown
            value={predId}
            onChange={setPredId}
            options={candidateOptions}
            placeholder="搜索并选择前置任务..."
            searchable
            size="sm"
          />
          <div className="flex items-center gap-1.5">
            <div className="w-28">
              <SelectDropdown
                value={depType}
                onChange={(v) => setDepType(v as DepType)}
                size="sm"
                options={[
                  { value: 'FS', label: 'FS 完-开' },
                  { value: 'SS', label: 'SS 开-开' },
                  { value: 'FF', label: 'FF 完-完' },
                  { value: 'SF', label: 'SF 开-完' },
                ]}
              />
            </div>
            <button
              type="button"
              disabled={!predId || busy}
              onClick={() => void handleLink()}
              className="flex-1 rounded-lg bg-slate-900 px-3 py-1.5 text-[11px] font-semibold text-white hover:bg-slate-800 disabled:opacity-40"
            >
              {busy ? '连接中...' : '建立依赖'}
            </button>
          </div>
        </div>
      </div>
    </AnchoredCellPopover>
  );
};

// ============================================================================
// 4. Deliverables External Links Cell Popover
// ============================================================================
export const DeliverablesCellPopover: React.FC<{
  task: TaskEntity;
  anchorRect: DOMRect;
  anchorEl?: HTMLElement | null;
  onClose: () => void;
}> = ({ task, anchorRect, anchorEl, onClose }) => {
  const [label, setLabel] = useState('');
  const [url, setUrl] = useState('');
  const [err, setErr] = useState('');
  const [saving, setSaving] = useState(false);

  const handleAdd = async () => {
    const safe = toSafeExternalHref(url.trim());
    if (!safe) {
      setErr('仅支持 https:// 或 http:// 安全外链');
      return;
    }
    if (task.deliverableUrls.length >= 10) {
      setErr('单任务最多挂载 10 条交付物外链');
      return;
    }
    const next: DeliverableLink[] = [
      ...task.deliverableUrls,
      { label: label.trim().slice(0, 60) || '交付物文档', url: safe },
    ];
    setSaving(true);
    const ok = await projectStore.updateTaskFields(task.id, { deliverableUrls: next });
    setSaving(false);
    if (ok) {
      setLabel('');
      setUrl('');
      setErr('');
    }
  };

  const handleRemove = async (idx: number) => {
    const next = task.deliverableUrls.filter((_, i) => i !== idx);
    setSaving(true);
    await projectStore.updateTaskFields(task.id, { deliverableUrls: next });
    setSaving(false);
  };

  return (
    <AnchoredCellPopover
      anchorRect={anchorRect}
      anchorEl={anchorEl}
      width={320}
      title="关联交付物文档链接"
      subtitle="支持添加飞书、企微、钉钉或在线文档 http(s) 链接"
      onClose={onClose}
    >
      <div className="space-y-2.5">
        {task.deliverableUrls.length > 0 && (
          <div className="max-h-32 space-y-1 overflow-y-auto">
            {task.deliverableUrls.map((item, i) => {
              const safe = toSafeExternalHref(item.url);
              return (
                <div
                  key={`${item.url}_${i}`}
                  className="flex items-center justify-between gap-2 rounded-lg border border-slate-200 bg-slate-50 px-2.5 py-1.5"
                >
                  {safe ? (
                    <a
                      href={safe}
                      target="_blank"
                      rel="noopener noreferrer nofollow"
                      className="flex min-w-0 items-center gap-1 font-medium text-blue-700 hover:underline"
                    >
                      <span className="truncate">{item.label}</span>
                      <ExternalLink className="h-3 w-3 shrink-0" />
                    </a>
                  ) : (
                    <span className="truncate text-slate-500">{item.label}</span>
                  )}
                  <button
                    type="button"
                    disabled={saving}
                    onClick={() => void handleRemove(i)}
                    className="rounded p-1 text-slate-400 hover:bg-red-50 hover:text-red-600"
                  >
                    <Trash2 className="h-3 w-3" />
                  </button>
                </div>
              );
            })}
          </div>
        )}

        <div className="space-y-1.5 border-t border-slate-100 pt-2">
          <input
            type="text"
            maxLength={60}
            value={label}
            onChange={(e) => setLabel(e.target.value)}
            placeholder="链接标题（如：Figma 设计稿 / PR #128）"
            className="w-full rounded-lg border border-slate-200 px-2.5 py-1.5 text-xs outline-none focus:border-blue-500"
          />
          <div className="flex items-center gap-1.5">
            <input
              type="url"
              value={url}
              onChange={(e) => {
                setUrl(e.target.value);
                setErr('');
              }}
              onKeyDown={(e) => {
                if (e.key === 'Enter') {
                  e.preventDefault();
                  void handleAdd();
                }
              }}
              placeholder="https://..."
              className="min-w-0 flex-1 rounded-lg border border-slate-200 px-2.5 py-1.5 font-mono text-xs outline-none focus:border-blue-500"
            />
            <button
              type="button"
              disabled={saving || !url.trim()}
              onClick={() => void handleAdd()}
              className="inline-flex items-center gap-1 rounded-lg bg-slate-900 px-2.5 py-1.5 text-[11px] font-semibold text-white hover:bg-slate-800 disabled:opacity-40"
            >
              <Plus className="h-3 w-3" />
              添加
            </button>
          </div>
          {err && <div className="text-[11px] font-medium text-red-600">{err}</div>}
        </div>
      </div>
    </AnchoredCellPopover>
  );
};

// ============================================================================
// 5. Custom URL Column Cell Popover
// ============================================================================
export const CustomUrlCellPopover: React.FC<{
  taskId: string;
  colId: string;
  colTitle: string;
  initialUrl: string;
  anchorRect: DOMRect;
  anchorEl?: HTMLElement | null;
  onClose: () => void;
}> = ({ taskId, colId, colTitle, initialUrl, anchorRect, anchorEl, onClose }) => {
  const [val, setVal] = useState(initialUrl);
  const [err, setErr] = useState('');
  const [saving, setSaving] = useState(false);

  const handleSave = async () => {
    const trimmed = val.trim();
    if (trimmed && !toSafeExternalHref(trimmed)) {
      setErr('仅允许 https:// 或 http:// 安全外链');
      return;
    }
    setSaving(true);
    const ok = await projectStore.updateTaskCustomField(taskId, colId, trimmed);
    setSaving(false);
    if (ok) onClose();
  };

  return (
    <AnchoredCellPopover
      anchorRect={anchorRect}
      anchorEl={anchorEl}
      width={300}
      title={`编辑「${colTitle}」外链`}
      onClose={onClose}
    >
      <div className="space-y-2">
        <input
          type="url"
          autoFocus
          value={val}
          onChange={(e) => {
            setVal(e.target.value);
            setErr('');
          }}
          onKeyDown={(e) => {
            if (e.key === 'Enter') {
              e.preventDefault();
              void handleSave();
            }
          }}
          placeholder="https://example.com/..."
          className="w-full rounded-lg border border-slate-200 px-2.5 py-1.5 font-mono text-xs outline-none focus:border-blue-500"
        />
        {err && <div className="text-[11px] text-red-600">{err}</div>}
        <div className="flex items-center justify-between pt-1">
          {initialUrl ? (
            <button
              type="button"
              disabled={saving}
              onClick={async () => {
                setSaving(true);
                await projectStore.updateTaskCustomField(taskId, colId, '');
                setSaving(false);
                onClose();
              }}
              className="rounded-lg border border-red-200 px-2.5 py-1 text-[11px] font-medium text-red-600 hover:bg-red-50"
            >
              清空链接
            </button>
          ) : (
            <span />
          )}
          <button
            type="button"
            disabled={saving}
            onClick={() => void handleSave()}
            className="rounded-lg bg-slate-900 px-3 py-1 text-[11px] font-semibold text-white hover:bg-slate-800 disabled:opacity-50"
          >
            {saving ? '保存中...' : '保存'}
          </button>
        </div>
      </div>
    </AnchoredCellPopover>
  );
};
