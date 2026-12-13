import React, { useEffect, useLayoutEffect, useRef, useState } from 'react';
import { createPortal } from 'react-dom';
import {
  ArrowDown,
  ArrowUp,
  Calendar,
  Eye,
  EyeOff,
  GripVertical,
  Hash,
  Link2,
  Lock,
  Pencil,
  Plus,
  RotateCcw,
  Tag,
  Trash2,
  Type,
  X,
} from 'lucide-react';
import { useEscapeLayer } from '../../shared/escapeStack';
import type {
  WBSCustomColumnDef,
  WBSCustomColumnOption,
  WBSCustomColumnType,
} from '../../types/domain';
import {
  CUSTOM_COL_TYPE_META,
  SELECT_TAG_PALETTE,
  createCustomColumnId,
  createCustomOption,
  type ResolvedWBSColumn,
} from './wbsColumns';

const TYPE_ICONS: Record<WBSCustomColumnType, React.ReactNode> = {
  text: <Type className="h-3.5 w-3.5" />,
  select: <Tag className="h-3.5 w-3.5" />,
  number: <Hash className="h-3.5 w-3.5" />,
  date: <Calendar className="h-3.5 w-3.5" />,
  url: <Link2 className="h-3.5 w-3.5" />,
};

const QUICK_SELECT_PRESETS: Array<{ name: string; labels: string[] }> = [
  { name: '研发模块', labels: ['前端', '后端', '测试', '设计'] },
  { name: '发布环境', labels: ['开发', '联调', '预发', '生产'] },
  { name: '风险评级', labels: ['低风险', '中风险', '高风险'] },
];

// ============================================================================
// 1. WBS Field Manager Popover (Show/Hide, Reorder, Edit/Delete Custom Columns)
// ============================================================================
export interface WBSFieldManagerPopoverProps {
  open: boolean;
  anchorEl: HTMLElement | null;
  columns: ResolvedWBSColumn[];
  canWrite: boolean;
  onClose: () => void;
  onToggleHidden: (colId: string) => void;
  onReorder: (fromIdx: number, toIdx: number) => void;
  onAddColumn: () => void;
  onEditCustomColumn: (col: WBSCustomColumnDef) => void;
  onDeleteCustomColumn: (colId: string) => void;
  onResetDefaults: () => void;
}

export const WBSFieldManagerPopover: React.FC<WBSFieldManagerPopoverProps> = ({
  open,
  anchorEl,
  columns,
  canWrite,
  onClose,
  onToggleHidden,
  onReorder,
  onAddColumn,
  onEditCustomColumn,
  onDeleteCustomColumn,
  onResetDefaults,
}) => {
  const panelRef = useRef<HTMLDivElement | null>(null);
  const [pos, setPos] = useState<{ top: number; left: number } | null>(null);
  const [dragIdx, setDragIdx] = useState<number | null>(null);
  const [overIdx, setOverIdx] = useState<number | null>(null);
  const [confirmDeleteColId, setConfirmDeleteColId] = useState<string | null>(null);

  useEscapeLayer(open, onClose, 55);

  useEffect(() => {
    if (!open) setConfirmDeleteColId(null);
  }, [open]);

  useLayoutEffect(() => {
    if (!open || !anchorEl) return;
    const update = () => {
      const rect = anchorEl.getBoundingClientRect();
      const width = 328;
      let left = rect.right - width;
      if (left < 12) left = 12;
      if (left + width > window.innerWidth - 12) left = window.innerWidth - width - 12;
      const top = Math.min(rect.bottom + 6, Math.max(12, window.innerHeight - 440));
      setPos({ top, left });
    };
    update();
    window.addEventListener('resize', update);
    window.addEventListener('scroll', update, true);
    return () => {
      window.removeEventListener('resize', update);
      window.removeEventListener('scroll', update, true);
    };
  }, [open, anchorEl]);

  useEffect(() => {
    if (!open) return;
    const handleMouseDown = (e: MouseEvent) => {
      const target = e.target as Node;
      if (anchorEl?.contains(target)) return;
      if (panelRef.current?.contains(target)) return;
      onClose();
    };
    document.addEventListener('mousedown', handleMouseDown);
    return () => document.removeEventListener('mousedown', handleMouseDown);
  }, [open, anchorEl, onClose]);

  if (!open || !pos) return null;

  const visibleCount = columns.filter((c) => !c.hidden).length;

  return createPortal(
    <div
      ref={panelRef}
      style={{ position: 'fixed', top: pos.top, left: pos.left, width: 328, zIndex: 80 }}
      className="overflow-hidden rounded-xl border border-slate-200/90 bg-white text-xs shadow-[0_14px_38px_-10px_rgba(15,23,42,0.22)]"
    >
      <div className="flex items-center justify-between border-b border-slate-100 bg-slate-50/80 px-3.5 py-2.5">
        <div>
          <div className="font-bold text-slate-900">
            字段配置与排序{' '}
            <span className="ml-1 font-mono text-[11px] font-medium text-slate-500">
              ({visibleCount}/{columns.length})
            </span>
          </div>
          <div className="text-[10px] text-slate-500">支持拖拽或上下移动列顺序、控制列显隐</div>
        </div>
        <button
          type="button"
          onClick={onClose}
          className="rounded-md p-1 text-slate-400 hover:bg-slate-200/60 hover:text-slate-700"
        >
          <X className="h-3.5 w-3.5" />
        </button>
      </div>

      <div className="max-h-72 space-y-0.5 overflow-y-auto p-2">
        {columns.map((col, idx) => {
          const isDragOver = overIdx === idx && dragIdx !== null && dragIdx !== idx;
          return (
            <div
              key={col.id}
              draggable
              onDragStart={(e) => {
                setDragIdx(idx);
                e.dataTransfer.effectAllowed = 'move';
                e.dataTransfer.setData('text/plain', col.id);
              }}
              onDragOver={(e) => {
                e.preventDefault();
                if (overIdx !== idx) setOverIdx(idx);
              }}
              onDrop={(e) => {
                e.preventDefault();
                if (dragIdx !== null && dragIdx !== idx) {
                  onReorder(dragIdx, idx);
                }
                setDragIdx(null);
                setOverIdx(null);
              }}
              onDragEnd={() => {
                setDragIdx(null);
                setOverIdx(null);
              }}
              className={`group flex items-center gap-1.5 rounded-lg border px-2 py-1.5 transition-colors ${
                isDragOver
                  ? 'border-blue-400 bg-blue-50/70'
                  : 'border-transparent hover:bg-slate-50'
              }`}
            >
              <span
                className="cursor-grab text-slate-300 hover:text-slate-500 active:cursor-grabbing"
                title="拖拽调整列顺序"
              >
                <GripVertical className="h-3.5 w-3.5" />
              </span>

              <div className="flex min-w-0 flex-1 items-center gap-1.5">
                {col.kind === 'custom' && col.customDef && (
                  <span
                    className="inline-flex h-4.5 w-4.5 shrink-0 items-center justify-center rounded bg-blue-50 text-blue-600"
                    title={CUSTOM_COL_TYPE_META[col.customDef.type]?.label}
                  >
                    {TYPE_ICONS[col.customDef.type]}
                  </span>
                )}
                <span
                  className={`truncate font-medium ${
                    col.hidden ? 'text-slate-400 line-through' : 'text-slate-800'
                  }`}
                >
                  {col.title}
                </span>
                {col.kind === 'custom' && (
                  <span className="shrink-0 rounded bg-indigo-50 px-1 py-0.2 text-[9px] font-semibold text-indigo-600">
                    自定义
                  </span>
                )}
              </div>

              {/* Up / Down quick move */}
              <div className="flex shrink-0 items-center gap-0.5 opacity-60 transition-opacity group-hover:opacity-100">
                <button
                  type="button"
                  disabled={idx === 0}
                  onClick={() => onReorder(idx, idx - 1)}
                  title="上移一列"
                  className="rounded p-0.5 text-slate-500 hover:bg-slate-200/70 disabled:opacity-25"
                >
                  <ArrowUp className="h-3 w-3" />
                </button>
                <button
                  type="button"
                  disabled={idx === columns.length - 1}
                  onClick={() => onReorder(idx, idx + 1)}
                  title="下移一列"
                  className="rounded p-0.5 text-slate-500 hover:bg-slate-200/70 disabled:opacity-25"
                >
                  <ArrowDown className="h-3 w-3" />
                </button>
              </div>

              {/* Custom column edit & delete (2-step inline confirm) */}
              {col.kind === 'custom' && col.customDef && canWrite && (
                <div className="flex shrink-0 items-center gap-0.5">
                  {confirmDeleteColId === col.id ? (
                    <>
                      <button
                        type="button"
                        onClick={() => {
                          setConfirmDeleteColId(null);
                          onDeleteCustomColumn(col.id);
                        }}
                        className="rounded bg-red-600 px-1.5 py-0.5 text-[10px] font-semibold text-white hover:bg-red-700"
                      >
                        确认删
                      </button>
                      <button
                        type="button"
                        onClick={() => setConfirmDeleteColId(null)}
                        className="rounded border border-slate-200 bg-white px-1.5 py-0.5 text-[10px] font-medium text-slate-600 hover:bg-slate-50"
                      >
                        取消
                      </button>
                    </>
                  ) : (
                    <>
                      <button
                        type="button"
                        onClick={() => {
                          onClose();
                          onEditCustomColumn(col.customDef!);
                        }}
                        title="编辑自定义字段"
                        className="rounded p-1 text-slate-400 hover:bg-blue-50 hover:text-blue-600"
                      >
                        <Pencil className="h-3 w-3" />
                      </button>
                      <button
                        type="button"
                        onClick={() => setConfirmDeleteColId(col.id)}
                        title="删除自定义字段"
                        className="rounded p-1 text-slate-400 hover:bg-red-50 hover:text-red-600"
                      >
                        <Trash2 className="h-3 w-3" />
                      </button>
                    </>
                  )}
                </div>
              )}

              {/* Visibility toggle */}
              {col.lockVisible ? (
                <span
                  className="flex h-6 w-6 shrink-0 items-center justify-center text-slate-300"
                  title="核心主键列不可隐藏"
                >
                  <Lock className="h-3 w-3" />
                </span>
              ) : (
                <button
                  type="button"
                  onClick={() => onToggleHidden(col.id)}
                  title={col.hidden ? '显示该列' : '隐藏该列'}
                  className={`flex h-6 w-6 shrink-0 items-center justify-center rounded-md transition-colors ${
                    col.hidden
                      ? 'text-slate-300 hover:bg-slate-100 hover:text-slate-600'
                      : 'bg-blue-50/70 text-blue-600 hover:bg-blue-100'
                  }`}
                >
                  {col.hidden ? <EyeOff className="h-3.5 w-3.5" /> : <Eye className="h-3.5 w-3.5" />}
                </button>
              )}
            </div>
          );
        })}
      </div>

      <div className="flex items-center justify-between border-t border-slate-100 bg-slate-50/80 px-3 py-2">
        <button
          type="button"
          onClick={onResetDefaults}
          className="inline-flex items-center gap-1 rounded-md px-2 py-1 text-[11px] font-medium text-slate-500 hover:bg-slate-200/60 hover:text-slate-800"
        >
          <RotateCcw className="h-3 w-3" />
          恢复默认列宽与顺序
        </button>

        {canWrite && (
          <button
            type="button"
            onClick={() => {
              onClose();
              onAddColumn();
            }}
            className="inline-flex items-center gap-1 rounded-lg bg-blue-600 px-2.5 py-1 text-[11px] font-semibold text-white hover:bg-blue-700"
          >
            <Plus className="h-3 w-3" />
            新增列
          </button>
        )}
      </div>
    </div>,
    document.body
  );
};

// ============================================================================
// 2. Add / Edit Custom Column Modal (Feishu Bitable Style)
// ============================================================================
export interface WBSCustomColumnModalProps {
  open: boolean;
  editingColumn: WBSCustomColumnDef | null;
  existingCount: number;
  onClose: () => void;
  onSave: (col: WBSCustomColumnDef, isEdit: boolean) => Promise<boolean>;
  onDelete?: (colId: string) => Promise<void>;
}

export const WBSCustomColumnModal: React.FC<WBSCustomColumnModalProps> = ({
  open,
  editingColumn,
  existingCount,
  onClose,
  onSave,
  onDelete,
}) => {
  useEscapeLayer(open, onClose, 50);

  const [title, setTitle] = useState('');
  const [colType, setColType] = useState<WBSCustomColumnType>('text');
  const [options, setOptions] = useState<WBSCustomColumnOption[]>([]);
  const [newOptLabel, setNewOptLabel] = useState('');
  const [error, setError] = useState('');
  const [saving, setSaving] = useState(false);
  const [confirmDelete, setConfirmDelete] = useState(false);

  const isEdit = Boolean(editingColumn);

  useEffect(() => {
    if (!open) return;
    setError('');
    setNewOptLabel('');
    setConfirmDelete(false);
    if (editingColumn) {
      setTitle(editingColumn.title);
      setColType(editingColumn.type);
      setOptions(editingColumn.options ? editingColumn.options.map((o) => ({ ...o })) : []);
    } else {
      setTitle('');
      setColType('text');
      setOptions([
        createCustomOption('前端', 0),
        createCustomOption('后端', 1),
        createCustomOption('测试', 2),
      ]);
    }
  }, [open, editingColumn]);

  if (!open) return null;

  const handleAddOption = () => {
    const trimmed = newOptLabel.trim();
    if (!trimmed) return;
    if (options.length >= 20) {
      setError('单选字段最多支持 20 个标签选项');
      return;
    }
    if (options.some((o) => o.label === trimmed)) {
      setError(`选项「${trimmed}」已存在`);
      return;
    }
    setOptions((prev) => [...prev, createCustomOption(trimmed, prev.length)]);
    setNewOptLabel('');
    setError('');
  };

  const handleCycleColor = (optId: string) => {
    setOptions((prev) =>
      prev.map((o) => {
        if (o.id !== optId) return o;
        const curIdx = SELECT_TAG_PALETTE.findIndex((p) => p.bg === o.bg);
        const nextPalette = SELECT_TAG_PALETTE[(curIdx + 1) % SELECT_TAG_PALETTE.length];
        return { ...o, color: nextPalette.color, bg: nextPalette.bg };
      })
    );
  };

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    const cleanTitle = title.trim();
    if (!cleanTitle) {
      setError('请输入字段名称');
      return;
    }
    if (cleanTitle.length > 40) {
      setError('字段名称最多 40 个字符');
      return;
    }
    if (!isEdit && existingCount >= 20) {
      setError('单项目最多支持 20 个自定义字段列');
      return;
    }
    const cleanOpts =
      colType === 'select'
        ? options
            .map((o) => ({ ...o, label: o.label.trim().slice(0, 32) }))
            .filter((o) => o.label.length > 0)
        : undefined;
    if (colType === 'select' && (!cleanOpts || cleanOpts.length === 0)) {
      setError('单选标签字段至少需要 1 个选项');
      return;
    }

    setSaving(true);
    const def: WBSCustomColumnDef = {
      id: editingColumn ? editingColumn.id : createCustomColumnId(),
      title: cleanTitle,
      type: colType,
      width: editingColumn?.width ?? CUSTOM_COL_TYPE_META[colType].defaultWidth,
      ...(colType === 'select' ? { options: cleanOpts } : {}),
    };
    const ok = await onSave(def, isEdit);
    setSaving(false);
    if (ok) onClose();
  };

  return createPortal(
    <div
      onClick={onClose}
      className="fixed inset-0 z-[90] flex items-center justify-center bg-slate-900/40 p-4 backdrop-blur-xs"
    >
      <form
        onClick={(e) => e.stopPropagation()}
        onSubmit={handleSubmit}
        className="w-full max-w-lg overflow-hidden rounded-2xl border border-slate-200 bg-white text-xs shadow-2xl"
      >
        <div className="flex items-center justify-between border-b border-slate-100 bg-slate-50/80 px-5 py-3.5">
          <div>
            <h3 className="text-sm font-bold text-slate-900">
              {isEdit ? '编辑自定义字段列' : '新增 WBS 多维字段列'}
            </h3>
            <p className="mt-0.5 text-[11px] text-slate-500">
              支持表格单元格内直接录入与切换，自动同步至项目云端配置（当前 {existingCount}/20）
            </p>
          </div>
          <button
            type="button"
            onClick={onClose}
            className="rounded-lg p-1 text-slate-400 hover:bg-slate-200/70 hover:text-slate-700"
          >
            <X className="h-4 w-4" />
          </button>
        </div>

        <div className="space-y-4 p-5">
          {/* Column title */}
          <div>
            <label className="mb-1.5 block font-semibold text-slate-700">字段标题</label>
            <input
              type="text"
              autoFocus
              maxLength={40}
              value={title}
              onChange={(e) => {
                setTitle(e.target.value);
                setError('');
              }}
              placeholder="例如：所属模块、验收人、需求编号、预算工时..."
              className="w-full rounded-xl border border-slate-200 bg-white px-3 py-2 text-xs font-medium text-slate-900 outline-none focus:border-blue-500 focus:ring-2 focus:ring-blue-500/15"
            />
          </div>

          {/* Field type selector cards */}
          <div>
            <label className="mb-1.5 block font-semibold text-slate-700">字段类型</label>
            <div className="grid grid-cols-2 gap-2 sm:grid-cols-3">
              {(Object.keys(CUSTOM_COL_TYPE_META) as WBSCustomColumnType[]).map((t) => {
                const meta = CUSTOM_COL_TYPE_META[t];
                const active = colType === t;
                return (
                  <button
                    key={t}
                    type="button"
                    onClick={() => {
                      setColType(t);
                      setError('');
                    }}
                    className={`flex items-start gap-2 rounded-xl border px-2.5 py-2 text-left transition-all ${
                      active
                        ? 'border-blue-500 bg-blue-50/70 text-blue-800 shadow-2xs ring-1 ring-blue-500/20'
                        : 'border-slate-200 bg-white text-slate-700 hover:border-slate-300 hover:bg-slate-50'
                    }`}
                  >
                    <span
                      className={`mt-0.5 flex h-6 w-6 shrink-0 items-center justify-center rounded-lg ${
                        active ? 'bg-blue-600 text-white' : 'bg-slate-100 text-slate-500'
                      }`}
                    >
                      {TYPE_ICONS[t]}
                    </span>
                    <div className="min-w-0">
                      <div className="font-semibold">{meta.label}</div>
                      <div className="mt-0.5 line-clamp-2 text-[10px] leading-snug text-slate-500">
                        {meta.desc}
                      </div>
                    </div>
                  </button>
                );
              })}
            </div>
          </div>

          {/* Select Tag Builder */}
          {colType === 'select' && (
            <div className="space-y-2.5 rounded-xl border border-slate-200 bg-slate-50/70 p-3.5">
              <div className="flex items-center justify-between">
                <span className="font-semibold text-slate-700">单选标签选项（点击色点切换颜色）</span>
                <div className="flex items-center gap-1">
                  {QUICK_SELECT_PRESETS.map((preset) => (
                    <button
                      key={preset.name}
                      type="button"
                      onClick={() =>
                        setOptions(preset.labels.map((l, idx) => createCustomOption(l, idx)))
                      }
                      className="rounded-md border border-slate-200 bg-white px-1.5 py-0.5 text-[10px] font-medium text-slate-600 hover:border-blue-300 hover:text-blue-700"
                    >
                      {preset.name}
                    </button>
                  ))}
                </div>
              </div>

              <div className="max-h-40 space-y-1.5 overflow-y-auto pr-0.5">
                {options.map((opt) => (
                  <div
                    key={opt.id}
                    className="flex items-center gap-2 rounded-lg border border-slate-200/80 bg-white px-2.5 py-1.5"
                  >
                    <button
                      type="button"
                      onClick={() => handleCycleColor(opt.id)}
                      title="点击切换标签配色"
                      style={{ backgroundColor: opt.bg, color: opt.color }}
                      className="flex h-5 w-5 shrink-0 items-center justify-center rounded-full border border-black/5 transition hover:scale-110"
                    >
                      <span
                        style={{ backgroundColor: opt.color }}
                        className="h-2 w-2 rounded-full"
                      />
                    </button>
                    <input
                      type="text"
                      maxLength={32}
                      value={opt.label}
                      onChange={(e) => {
                        const val = e.target.value;
                        setOptions((prev) =>
                          prev.map((o) => (o.id === opt.id ? { ...o, label: val } : o))
                        );
                      }}
                      className="min-w-0 flex-1 bg-transparent text-xs font-medium text-slate-800 outline-none"
                    />
                    <span
                      style={{ backgroundColor: opt.bg, color: opt.color }}
                      className="shrink-0 rounded-full px-2 py-0.5 text-[10px] font-semibold"
                    >
                      {opt.label || '预览'}
                    </span>
                    <button
                      type="button"
                      onClick={() => setOptions((prev) => prev.filter((o) => o.id !== opt.id))}
                      className="rounded p-0.5 text-slate-400 hover:bg-red-50 hover:text-red-600"
                      title="移除选项"
                    >
                      <X className="h-3.5 w-3.5" />
                    </button>
                  </div>
                ))}
              </div>

              <div className="flex items-center gap-1.5">
                <input
                  type="text"
                  maxLength={32}
                  value={newOptLabel}
                  onChange={(e) => setNewOptLabel(e.target.value)}
                  onKeyDown={(e) => {
                    if (e.key === 'Enter') {
                      e.preventDefault();
                      handleAddOption();
                    }
                  }}
                  placeholder="输入新选项名称后按 Enter 添加..."
                  className="min-w-0 flex-1 rounded-lg border border-slate-200 bg-white px-2.5 py-1.5 text-xs text-slate-800 outline-none focus:border-blue-500"
                />
                <button
                  type="button"
                  onClick={handleAddOption}
                  className="inline-flex items-center gap-1 rounded-lg border border-slate-200 bg-white px-2.5 py-1.5 text-xs font-semibold text-slate-700 hover:bg-slate-100"
                >
                  <Plus className="h-3.5 w-3.5" />
                  添加
                </button>
              </div>
            </div>
          )}

          {error && (
            <div className="rounded-lg border border-red-200 bg-red-50 px-3 py-2 text-[11px] font-medium text-red-700">
              {error}
            </div>
          )}
        </div>

        <div className="flex items-center justify-between border-t border-slate-100 bg-slate-50/80 px-5 py-3">
          <div>
            {isEdit && editingColumn && onDelete && (
              confirmDelete ? (
                <div className="inline-flex items-center gap-1.5">
                  <span className="text-[11px] font-semibold text-red-700">确认删除该列及值？</span>
                  <button
                    type="button"
                    disabled={saving}
                    onClick={async () => {
                      setSaving(true);
                      await onDelete(editingColumn.id);
                      setSaving(false);
                      onClose();
                    }}
                    className="rounded-lg bg-red-600 px-2.5 py-1 text-[11px] font-semibold text-white hover:bg-red-700 disabled:opacity-50"
                  >
                    确认删除
                  </button>
                  <button
                    type="button"
                    disabled={saving}
                    onClick={() => setConfirmDelete(false)}
                    className="rounded-lg border border-slate-200 bg-white px-2 py-1 text-[11px] font-medium text-slate-600 hover:bg-slate-50"
                  >
                    取消
                  </button>
                </div>
              ) : (
                <button
                  type="button"
                  disabled={saving}
                  onClick={() => setConfirmDelete(true)}
                  className="inline-flex items-center gap-1 rounded-lg border border-red-200 bg-white px-2.5 py-1.5 font-semibold text-red-600 hover:bg-red-50 disabled:opacity-50"
                >
                  <Trash2 className="h-3.5 w-3.5" />
                  删除该列
                </button>
              )
            )}
          </div>
          <div className="flex items-center gap-2">
            <button
              type="button"
              onClick={onClose}
              className="rounded-xl border border-slate-200 bg-white px-4 py-1.5 font-medium text-slate-600 hover:bg-slate-50"
            >
              取消
            </button>
            <button
              type="submit"
              disabled={saving}
              className="rounded-xl bg-slate-900 px-4 py-1.5 font-semibold text-white hover:bg-slate-800 disabled:opacity-50"
            >
              {saving ? '保存中...' : isEdit ? '保存字段配置' : '确认添加列'}
            </button>
          </div>
        </div>
      </form>
    </div>,
    document.body
  );
};
