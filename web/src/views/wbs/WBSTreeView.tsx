import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  ArrowDown,
  ArrowDownRight,
  ArrowUp,
  ArrowUpDown,
  ArrowUpLeft,
  Calendar,
  ChevronDown,
  ChevronRight,
  Columns3,
  ExternalLink,
  Filter,
  Flame,
  GripVertical,
  Hash,
  Link2,
  Lock,
  MoreVertical,
  PanelRightOpen,
  Pencil,
  Plus,
  Search,
  SlidersHorizontal,
  Tag,
  Type,
  X,
} from 'lucide-react';
import { formatEndSlotInclusive, formatSlotShort } from '../../calendar/bitsetCalendar';
import { BlockedReasonModal } from '../../overlays/EnterpriseWorkflowModals';
import { hasOpenModalLayer, useEscapeLayer } from '../../shared/escapeStack';
import { SelectDropdown, type SelectOption } from '../../shared/SelectDropdown';
import { toSafeExternalHref } from '../../shared/security';
import { projectStore, useProjectStore } from '../../store/projectStore';
import {
  ALLOWED_TASK_TRANSITIONS,
  ITEM_TYPE_UI_META,
  PRIORITY_UI_BADGE,
  STATUS_UI_META,
  type TaskEntity,
  type TaskItemType,
  type TaskPriority,
  type TaskStatus,
  type WBSCustomColumnDef,
  type WBSCustomColumnType,
  type WBSTableConfig,
} from '../../types/domain';
import {
  CustomUrlCellPopover,
  DeliverablesCellPopover,
  PredecessorsCellPopover,
  ProgressCellPopover,
  ScheduleCellPopover,
} from './WBSCellEditors';
import { WBSCustomColumnModal, WBSFieldManagerPopover } from './WBSColumnModals';
import {
  WBSColumnFilterPopover,
  WBSHeaderMenuPopover,
  WBSQuickAddColumnPopover,
  WBSSortPopover,
} from './WBSHeaderPopovers';
import {
  BUILTIN_WBS_COLUMN_MAP,
  CUSTOM_COL_TYPE_META,
  DEFAULT_HIDDEN_WBS_COLUMNS,
  clampColumnWidth,
  resolveAllWBSColumns,
  type BuiltinWBSColumnId,
  type ResolvedWBSColumn,
} from './wbsColumns';
import {
  buildPredSummaryMap,
  describeFilterChip,
  isFilterRuleActive,
  queryWBSRows,
  type SortDirection,
  type WBSColumnFilterRule,
  type WBSColumnFilters,
  type WBSSortConfig,
} from './wbsQuery';

const ROW_H = 40;
const ADD_COL_TRACK_W = 44;

const CUSTOM_TYPE_HEADER_ICON: Record<WBSCustomColumnType, React.ReactNode> = {
  text: <Type className="h-3 w-3 text-slate-400" />,
  select: <Tag className="h-3 w-3 text-blue-500" />,
  number: <Hash className="h-3 w-3 text-emerald-600" />,
  date: <Calendar className="h-3 w-3 text-amber-600" />,
  url: <Link2 className="h-3 w-3 text-indigo-500" />,
};

type ActivePopoverState =
  | { kind: 'schedule'; taskId: string; rect: DOMRect; anchorEl?: HTMLElement | null }
  | { kind: 'progress'; taskId: string; rect: DOMRect; anchorEl?: HTMLElement | null }
  | { kind: 'deps'; taskId: string; rect: DOMRect; anchorEl?: HTMLElement | null }
  | { kind: 'deliverables'; taskId: string; rect: DOMRect; anchorEl?: HTMLElement | null }
  | {
      kind: 'custom_url';
      taskId: string;
      colId: string;
      colTitle: string;
      rect: DOMRect;
      anchorEl?: HTMLElement | null;
    };

interface EditingCellState {
  taskId: string;
  colId: string;
  draft: string;
}

export const WBSTreeView: React.FC = () => {
  const visibleRows = useProjectStore((s) => s.visibleFlatRows);
  const orderedTasks = useProjectStore((s) => s.orderedTasks);
  const tasksById = useProjectStore((s) => s.tasksById);
  const wbsCodeById = useProjectStore((s) => s.wbsCodeById);
  const depsList = useProjectStore((s) => s.depsList);
  const users = useProjectStore((s) => s.users);
  const selectedTaskId = useProjectStore((s) => s.selectedTaskId);
  const highlightCriticalOnly = useProjectStore((s) => s.highlightCriticalOnly);
  const canWrite = useProjectStore((s) => s.canWrite);
  const currentUserId = useProjectStore((s) => s.currentUser.id);
  const wbsTableConfig = useProjectStore((s) => s.projectMeta.wbsTable);
  const wbsCustomValues = useProjectStore((s) => s.projectMeta.wbsCustomValues);

  // Query state: keyword, status filter, participation filter, per-column filters, and sorting
  const [keyword, setKeyword] = useState('');
  const [statusFilter, setStatusFilter] = useState<string>('all');
  const [participantFilter, setParticipantFilter] = useState<'all' | 'mine_assignee' | 'mine_involved'>('all');
  const [columnFilters, setColumnFilters] = useState<WBSColumnFilters>({});
  const [sortConfig, setSortConfig] = useState<WBSSortConfig | null>(null);

  // Inline cell editing & popovers
  const [editingCell, setEditingCell] = useState<EditingCellState | null>(null);
  const [activePopover, setActivePopover] = useState<ActivePopoverState | null>(null);
  const [pendingBlockTask, setPendingBlockTask] = useState<TaskEntity | null>(null);
  const [scrollTop, setScrollTop] = useState(0);
  const [viewportH, setViewportH] = useState(680);

  // Bottom Feishu-style quick-add task row state
  const [quickTaskOpen, setQuickTaskOpen] = useState(false);
  const [quickTaskTitle, setQuickTaskTitle] = useState('');
  const [quickTaskBusy, setQuickTaskBusy] = useState(false);

  // Header & Toolbar Popovers (Field manager, Sort, Per-column Filter, Header Menu, Quick-add column, Full Edit Modal)
  const [fieldManagerOpen, setFieldManagerOpen] = useState(false);
  const fieldManagerBtnRef = useRef<HTMLButtonElement | null>(null);
  const sortBtnRef = useRef<HTMLButtonElement | null>(null);
  const [sortPopoverRect, setSortPopoverRect] = useState<DOMRect | null>(null);
  const [filterPopover, setFilterPopover] = useState<{
    colId: string;
    rect: DOMRect;
    anchorEl?: HTMLElement | null;
  } | null>(null);
  const [headerMenu, setHeaderMenu] = useState<{
    colId: string;
    rect: DOMRect;
    anchorEl?: HTMLElement | null;
  } | null>(null);
  const [quickAddCol, setQuickAddCol] = useState<{
    rect: DOMRect;
    anchorEl?: HTMLElement | null;
    insertHint?: { targetColId: string; side: 'left' | 'right'; targetTitle: string } | null;
  } | null>(null);
  const [colModalOpen, setColModalOpen] = useState(false);
  const [editingCustomCol, setEditingCustomCol] = useState<WBSCustomColumnDef | null>(null);

  // Live column width drag-resize state
  const [dragWidths, setDragWidths] = useState<Record<string, number>>({});
  const [resizingColId, setResizingColId] = useState<string | null>(null);
  const dragWidthsRef = useRef<Record<string, number>>({});
  const resizeCleanupRef = useRef<(() => void) | null>(null);
  const cancelCellEditRef = useRef(false);

  // Live direct column-header drag-to-reorder state
  const [draggingColId, setDraggingColId] = useState<string | null>(null);
  const [dropIndicator, setDropIndicator] = useState<{
    colId: string;
    side: 'left' | 'right';
  } | null>(null);

  const scrollWrapRef = useRef<HTMLDivElement | null>(null);

  const cancelColResize = useCallback(() => {
    const fn = resizeCleanupRef.current;
    resizeCleanupRef.current = null;
    if (fn) fn();
    document.body.style.cursor = '';
    document.body.style.userSelect = '';
    dragWidthsRef.current = {};
    setDragWidths({});
    setResizingColId(null);
  }, []);

  // Priority 75: cancel active column resize drag
  useEscapeLayer(resizingColId !== null, cancelColResize, 75);
  // Priority 70: active inline cell editor & bottom quick-add task input
  useEscapeLayer(
    editingCell !== null,
    () => {
      cancelCellEditRef.current = true;
      setEditingCell(null);
    },
    70
  );
  useEscapeLayer(
    quickTaskOpen,
    () => {
      setQuickTaskOpen(false);
      setQuickTaskTitle('');
    },
    70
  );

  // Clean up any active column resize on unmount
  useEffect(() => () => cancelColResize(), [cancelColResize]);

  // Reset all write/edit transient states when write permission is revoked
  useEffect(() => {
    if (!canWrite) {
      cancelCellEditRef.current = true;
      setEditingCell(null);
      setActivePopover(null);
      setPendingBlockTask(null);
      setQuickTaskOpen(false);
      setQuickTaskTitle('');
      setQuickAddCol(null);
      setColModalOpen(false);
      setEditingCustomCol(null);
    }
  }, [canWrite]);

  useEffect(() => {
    const el = scrollWrapRef.current;
    if (!el || typeof ResizeObserver === 'undefined') return;
    const ro = new ResizeObserver((entries) => {
      for (const e of entries) {
        if (e.contentRect.height > 100) {
          setViewportH(Math.ceil(e.contentRect.height));
        }
      }
    });
    ro.observe(el);
    return () => ro.disconnect();
  }, []);

  const allColumns = useMemo(
    () => resolveAllWBSColumns(wbsTableConfig, dragWidths),
    [wbsTableConfig, dragWidths]
  );
  const allColumnsById = useMemo(
    () => new Map(allColumns.map((c) => [c.id, c])),
    [allColumns]
  );
  const visibleColumns = useMemo(() => allColumns.filter((c) => !c.hidden), [allColumns]);

  const totalTableWidth = useMemo(
    () => visibleColumns.reduce((sum, c) => sum + c.width, 0) + ADD_COL_TRACK_W,
    [visibleColumns]
  );

  const gridTemplateColumns = useMemo(
    () => `${visibleColumns.map((c) => `${c.width}px`).join(' ')} ${ADD_COL_TRACK_W}px`,
    [visibleColumns]
  );

  const customColumns = useMemo(
    () => wbsTableConfig?.customColumns ?? [],
    [wbsTableConfig?.customColumns]
  );
  const customColumnsById = useMemo(
    () => new Map(customColumns.map((c) => [c.id, c])),
    [customColumns]
  );
  const usersById = useMemo(() => new Map(users.map((u) => [u.id, u])), [users]);
  const predSummaryBySucc = useMemo(
    () => buildPredSummaryMap(depsList, wbsCodeById),
    [depsList, wbsCodeById]
  );

  const buildCurrentConfig = useCallback(
    (patch?: Partial<WBSTableConfig>): WBSTableConfig => ({
      customColumns: patch?.customColumns ?? wbsTableConfig?.customColumns ?? [],
      columnOrder:
        patch?.columnOrder ??
        (wbsTableConfig?.columnOrder && wbsTableConfig.columnOrder.length > 0
          ? wbsTableConfig.columnOrder
          : allColumns.map((c) => c.id)),
      hiddenColumns:
        patch?.hiddenColumns ??
        wbsTableConfig?.hiddenColumns ??
        allColumns.filter((c) => c.hidden).map((c) => c.id),
      columnWidths: patch?.columnWidths ?? { ...(wbsTableConfig?.columnWidths ?? {}) },
    }),
    [wbsTableConfig, allColumns]
  );

  // Column drag-resize pointer workflow (with full cancel/blur/unmount cleanup to prevent cursor/userSelect leaks)
  const handleStartColResize = (e: React.PointerEvent, col: ResolvedWBSColumn) => {
    if (e.button !== 0) return;
    e.preventDefault();
    e.stopPropagation();
    cancelColResize();
    const startX = e.clientX;
    const startWidth = col.width;
    setResizingColId(col.id);
    document.body.style.cursor = 'col-resize';
    document.body.style.userSelect = 'none';

    const onMove = (ev: PointerEvent) => {
      const nextW = clampColumnWidth(startWidth + (ev.clientX - startX), col.minWidth, col.maxWidth);
      const nextMap = { ...dragWidthsRef.current, [col.id]: nextW };
      dragWidthsRef.current = nextMap;
      setDragWidths(nextMap);
    };

    const detach = () => {
      window.removeEventListener('pointermove', onMove);
      window.removeEventListener('pointerup', onUp);
      window.removeEventListener('pointercancel', onCancel);
      window.removeEventListener('blur', onCancel);
    };

    const onCancel = () => {
      resizeCleanupRef.current = null;
      detach();
      document.body.style.cursor = '';
      document.body.style.userSelect = '';
      dragWidthsRef.current = {};
      setDragWidths({});
      setResizingColId(null);
    };

    const onUp = () => {
      resizeCleanupRef.current = null;
      detach();
      document.body.style.cursor = '';
      document.body.style.userSelect = '';
      setResizingColId(null);

      const finalW = dragWidthsRef.current[col.id];
      if (typeof finalW === 'number' && finalW !== startWidth) {
        const nextWidths = {
          ...(wbsTableConfig?.columnWidths ?? {}),
          [col.id]: finalW,
        };
        const cfg = buildCurrentConfig({ columnWidths: nextWidths });
        dragWidthsRef.current = {};
        setDragWidths({});
        void projectStore.saveWBSTableConfig(cfg, { silent: true, layoutOnly: true });
      } else {
        dragWidthsRef.current = {};
        setDragWidths({});
      }
    };

    resizeCleanupRef.current = detach;
    window.addEventListener('pointermove', onMove);
    window.addEventListener('pointerup', onUp);
    window.addEventListener('pointercancel', onCancel);
    window.addEventListener('blur', onCancel);
  };

  const handleResetSingleColWidth = (col: ResolvedWBSColumn) => {
    const defaultW =
      col.kind === 'builtin' && col.builtinId
        ? BUILTIN_WBS_COLUMN_MAP.get(col.builtinId)?.defaultWidth ?? 120
        : CUSTOM_COL_TYPE_META[col.customDef?.type ?? 'text'].defaultWidth;
    const nextWidths = { ...(wbsTableConfig?.columnWidths ?? {}), [col.id]: defaultW };
    void projectStore.saveWBSTableConfig(buildCurrentConfig({ columnWidths: nextWidths }), {
      silent: true,
      layoutOnly: true,
    });
  };

  const handleToggleColumnHidden = (colId: string) => {
    const curHidden = new Set(
      wbsTableConfig?.hiddenColumns ?? allColumns.filter((c) => c.hidden).map((c) => c.id)
    );
    if (curHidden.has(colId)) curHidden.delete(colId);
    else curHidden.add(colId);
    void projectStore.saveWBSTableConfig(
      buildCurrentConfig({ hiddenColumns: Array.from(curHidden) }),
      { silent: true, layoutOnly: true }
    );
  };

  const handleReorderColumns = (fromIdx: number, toIdx: number) => {
    if (fromIdx === toIdx || fromIdx < 0 || toIdx < 0 || toIdx >= allColumns.length) return;
    const nextOrder = allColumns.map((c) => c.id);
    const [moved] = nextOrder.splice(fromIdx, 1);
    nextOrder.splice(toIdx, 0, moved);
    void projectStore.saveWBSTableConfig(buildCurrentConfig({ columnOrder: nextOrder }), {
      silent: true,
      layoutOnly: true,
    });
  };

  // Direct header drag-and-drop drop handler (inserts draggedCol to exact left/right of targetCol)
  const handleHeaderDrop = (targetColId: string, side: 'left' | 'right', droppedId?: string) => {
    const sourceId = droppedId || draggingColId;
    setDraggingColId(null);
    setDropIndicator(null);
    if (!sourceId || sourceId === targetColId) return;

    const currentIds = allColumns.map((c) => c.id);
    const fromIdx = currentIds.indexOf(sourceId);
    if (fromIdx < 0) return;

    const without = currentIds.filter((id) => id !== sourceId);
    const targetIdx = without.indexOf(targetColId);
    if (targetIdx < 0) return;

    const insertAt = side === 'left' ? targetIdx : targetIdx + 1;
    without.splice(insertAt, 0, sourceId);

    // Avoid redundant write if order did not change
    if (without.every((id, i) => id === currentIds[i])) return;

    void projectStore.saveWBSTableConfig(buildCurrentConfig({ columnOrder: without }), {
      silent: true,
      layoutOnly: true,
    });
  };

  const handleResetLayoutDefaults = () => {
    void projectStore.saveWBSTableConfig(
      {
        customColumns,
        columnOrder: [],
        hiddenColumns: [...DEFAULT_HIDDEN_WBS_COLUMNS],
        columnWidths: {},
      },
      { silent: true, layoutOnly: true }
    );
    projectStore.pushToast('info', '已恢复 WBS 默认列宽、列序与显示设置');
  };

  const handleSaveCustomColumn = async (
    col: WBSCustomColumnDef,
    isEdit: boolean,
    insertHint?: { targetColId: string; side: 'left' | 'right' } | null
  ): Promise<boolean> => {
    const nextCustomCols = isEdit
      ? customColumns.map((c) => (c.id === col.id ? col : c))
      : [...customColumns, col];
    const currentOrder = allColumns.map((c) => c.id);
    let nextOrder = currentOrder;
    if (!isEdit && !currentOrder.includes(col.id)) {
      if (insertHint) {
        const idx = currentOrder.indexOf(insertHint.targetColId);
        if (idx >= 0) {
          nextOrder = [...currentOrder];
          nextOrder.splice(insertHint.side === 'left' ? idx : idx + 1, 0, col.id);
        } else {
          nextOrder = [...currentOrder, col.id];
        }
      } else {
        nextOrder = [...currentOrder, col.id];
      }
    }

    const ok = await projectStore.saveWBSTableConfig(
      buildCurrentConfig({
        customColumns: nextCustomCols,
        columnOrder: nextOrder,
      })
    );
    if (ok) {
      projectStore.pushToast(
        'success',
        isEdit ? `已更新自定义列「${col.title}」` : `已新增自定义列「${col.title}」`
      );
      // Smoothly bring newly appended column into view
      if (!isEdit && !insertHint && scrollWrapRef.current) {
        requestAnimationFrame(() => {
          const el = scrollWrapRef.current;
          if (el) el.scrollTo({ left: el.scrollWidth, behavior: 'smooth' });
        });
      }
    }
    return ok;
  };

  const handleDeleteCustomColumn = async (colId: string) => {
    const target = customColumns.find((c) => c.id === colId);
    const nextCustomCols = customColumns.filter((c) => c.id !== colId);
    const nextOrder = allColumns.map((c) => c.id).filter((id) => id !== colId);
    const nextHidden = (
      wbsTableConfig?.hiddenColumns ?? allColumns.filter((c) => c.hidden).map((c) => c.id)
    ).filter((id) => id !== colId);
    const nextWidths = { ...(wbsTableConfig?.columnWidths ?? {}) };
    delete nextWidths[colId];
    // Clean any active filter or sort pointing to the deleted column
    setColumnFilters((prev) => {
      if (!(colId in prev)) return prev;
      const copy = { ...prev };
      delete copy[colId];
      return copy;
    });
    if (sortConfig?.colId === colId) setSortConfig(null);

    const ok = await projectStore.saveWBSTableConfig({
      customColumns: nextCustomCols,
      columnOrder: nextOrder,
      hiddenColumns: nextHidden,
      columnWidths: nextWidths,
    });
    if (ok && target) {
      projectStore.pushToast('info', `已删除自定义列「${target.title}」`);
    }
  };

  // Column filter helpers
  const handleColumnFilterChange = (colId: string, nextRule: WBSColumnFilterRule | undefined) => {
    setColumnFilters((prev) => {
      const next = { ...prev };
      if (!nextRule || !isFilterRuleActive(nextRule)) {
        delete next[colId];
      } else {
        next[colId] = nextRule;
      }
      return next;
    });
  };

  const handleCycleHeaderSort = (colId: string) => {
    setSortConfig((prev) => {
      const scope = prev?.scope ?? 'flat';
      if (!prev || prev.colId !== colId) {
        return { colId, direction: 'asc', scope };
      }
      if (prev.direction === 'asc') {
        return { colId, direction: 'desc', scope };
      }
      return null;
    });
  };

  const handleExplicitHeaderSort = (colId: string, direction: SortDirection) => {
    setSortConfig((prev) => ({ colId, direction, scope: prev?.scope ?? 'flat' }));
  };

  const activeFilterEntries = useMemo(
    () =>
      Object.entries(columnFilters).filter(
        ([colId, rule]) => allColumnsById.has(colId) && isFilterRuleActive(rule)
      ),
    [columnFilters, allColumnsById]
  );

  const hasAnyActiveQuery =
    Boolean(sortConfig) ||
    activeFilterEntries.length > 0 ||
    keyword.trim().length > 0 ||
    statusFilter !== 'all' ||
    participantFilter !== 'all';

  const clearAllQueries = () => {
    setKeyword('');
    setStatusFilter('all');
    setParticipantFilter('all');
    setColumnFilters({});
    setSortConfig(null);
  };

  // Apply unified filter + sort query engine
  const filteredRows = useMemo(
    () =>
      queryWBSRows(
        visibleRows,
        {
          keyword,
          statusFilter,
          participantFilter,
          currentUserId,
          highlightCriticalOnly,
          columnFilters,
          sort: sortConfig,
        },
        {
          tasksById,
          wbsCodeById,
          usersById,
          predSummaryBySucc,
          customColumnsById,
          wbsCustomValues,
        }
      ),
    [
      visibleRows,
      keyword,
      statusFilter,
      participantFilter,
      currentUserId,
      highlightCriticalOnly,
      columnFilters,
      sortConfig,
      tasksById,
      wbsCodeById,
      usersById,
      predSummaryBySucc,
      customColumnsById,
      wbsCustomValues,
    ]
  );

  const firstIdx = Math.max(0, Math.floor(scrollTop / ROW_H) - 6);
  const lastIdx = Math.min(
    filteredRows.length - 1,
    Math.ceil((scrollTop + viewportH) / ROW_H) + 8
  );

  // Dropdown option memoization
  const statusFilterOptions: SelectOption[] = useMemo(
    () => [
      { value: 'all', label: `全部状态 (${visibleRows.length})` },
      ...(Object.keys(STATUS_UI_META) as TaskStatus[]).map((st) => ({
        value: st,
        label: STATUS_UI_META[st].label,
        dotColor: STATUS_UI_META[st].dot,
      })),
    ],
    [visibleRows.length]
  );

  const itemTypeOptions: SelectOption[] = useMemo(
    () =>
      (['requirement', 'task', 'bug', 'subtask'] as TaskItemType[]).map((it) => ({
        value: it,
        label: ITEM_TYPE_UI_META[it].label,
        dotColor: ITEM_TYPE_UI_META[it].color,
        badgeStyle: {
          bg: ITEM_TYPE_UI_META[it].bg,
          color: ITEM_TYPE_UI_META[it].color,
        },
      })),
    []
  );

  const priorityOptions: SelectOption[] = useMemo(
    () =>
      (['urgent', 'high', 'medium', 'low'] as TaskPriority[]).map((p) => ({
        value: p,
        label: PRIORITY_UI_BADGE[p].label,
        badgeStyle: {
          bg: PRIORITY_UI_BADGE[p].bg,
          color: PRIORITY_UI_BADGE[p].color,
          border: PRIORITY_UI_BADGE[p].border,
        },
      })),
    []
  );

  const assigneeOptions: SelectOption[] = useMemo(
    () => [
      { value: '', label: '未认领', description: '清空负责人' },
      ...users.map((u) => ({
        value: u.id,
        label: u.name,
        avatar: { text: u.name.slice(0, 1), color: u.avatarColor },
      })),
    ],
    [users]
  );

  const resolveFilterOptionLabel = useCallback(
    (col: ResolvedWBSColumn, val: string): string => {
      if (col.id === 'status') return STATUS_UI_META[val as TaskStatus]?.label ?? val;
      if (col.id === 'priority') return PRIORITY_UI_BADGE[val as TaskPriority]?.label ?? val;
      if (col.id === 'itemType') return ITEM_TYPE_UI_META[val as TaskItemType]?.label ?? val;
      if (col.id === 'assignee') {
        if (val === '__unassigned__') return '未认领';
        if (val === '__summary__') return '汇总包';
        return usersById.get(val)?.name ?? val;
      }
      if (col.id === 'collaborators') {
        if (val === '__empty__') return '无协作者';
        return usersById.get(val)?.name ?? val;
      }
      if (col.kind === 'custom' && col.customDef?.type === 'select') {
        if (val === '__empty__') return '未选择';
        const opt = (col.customDef.options ?? []).find((o) => o.id === val || o.label === val);
        return opt?.label ?? val;
      }
      return val;
    },
    [usersById]
  );

  const startCellEdit = (taskId: string, colId: string, initialDraft: string) => {
    if (!canWrite) return;
    cancelCellEditRef.current = false;
    setActivePopover(null);
    setEditingCell({ taskId, colId, draft: initialDraft });
  };

  const commitCellEdit = (createSiblingAfter = false) => {
    if (cancelCellEditRef.current) {
      cancelCellEditRef.current = false;
      setEditingCell(null);
      return;
    }
    if (!editingCell) return;
    const { taskId, colId, draft } = editingCell;
    setEditingCell(null);

    const task = tasksById[taskId];
    if (!task) return;

    if (colId === 'title') {
      const trimmed = draft.trim();
      if (trimmed && trimmed !== task.title) {
        void projectStore.updateTaskFields(taskId, { title: trimmed });
      }
      if (createSiblingAfter && canWrite) {
        void projectStore
          .createTask({
            title: '新排期工作包',
            parentTaskId: task.parentTaskId,
            afterTaskId: task.id,
            durationHalfDays: 4,
          })
          .then((newId) => {
            if (newId) {
              setEditingCell({ taskId: newId, colId: 'title', draft: '新排期工作包' });
            }
          });
      }
      return;
    }

    if (colId === 'duration') {
      const parsedDays = parseFloat(draft);
      if (Number.isFinite(parsedDays) && parsedDays > 0) {
        const halfDays = Math.max(1, Math.min(240, Math.round(parsedDays * 2)));
        if (halfDays !== task.durationHalfDays) {
          void projectStore.updateTaskFields(taskId, { durationHalfDays: halfDays });
        }
      }
      return;
    }

    const prevVal = wbsCustomValues?.[taskId]?.[colId] ?? '';
    if (draft.trim() !== prevVal) {
      void projectStore.updateTaskCustomField(taskId, colId, draft);
    }
  };

  const handleQuickCreateBottomTask = async () => {
    const trimmed = quickTaskTitle.trim();
    if (!trimmed || quickTaskBusy || !canWrite) return;
    setQuickTaskBusy(true);
    const createdId = await projectStore.createTask({
      title: trimmed,
      durationHalfDays: 4,
    });
    setQuickTaskBusy(false);
    if (createdId) {
      setQuickTaskTitle('');
      projectStore.selectTask(createdId);
    }
  };

  const handleTableKeyDown = (e: React.KeyboardEvent<HTMLDivElement>) => {
    if (
      hasOpenModalLayer() ||
      editingCell ||
      activePopover ||
      colModalOpen ||
      quickTaskOpen ||
      quickAddCol ||
      fieldManagerOpen ||
      sortPopoverRect ||
      filterPopover ||
      headerMenu ||
      pendingBlockTask
    ) {
      return;
    }
    const targetEl = e.target as HTMLElement | null;
    if (targetEl && !e.currentTarget.contains(targetEl)) return;
    if (
      targetEl &&
      (targetEl.closest('input, textarea, select, [contenteditable="true"]') ||
        targetEl.isContentEditable)
    ) {
      return;
    }
    if (!selectedTaskId) return;
    const idx = filteredRows.findIndex((r) => r.taskId === selectedTaskId);
    if (idx < 0) return;

    if (e.key === 'ArrowDown' && idx + 1 < filteredRows.length) {
      e.preventDefault();
      projectStore.selectTask(filteredRows[idx + 1].taskId);
      return;
    }
    if (e.key === 'ArrowUp' && idx > 0) {
      e.preventDefault();
      projectStore.selectTask(filteredRows[idx - 1].taskId);
      return;
    }
    if (e.key === 'Tab' && canWrite) {
      e.preventDefault();
      void projectStore.moveTaskWbs(selectedTaskId, e.shiftKey ? 'outdent' : 'indent');
      return;
    }
    if (e.key === 'Enter' && canWrite) {
      e.preventDefault();
      const t = tasksById[selectedTaskId];
      if (t) startCellEdit(t.id, 'title', t.title);
    }
  };

  const renderCell = (
    col: ResolvedWBSColumn,
    task: TaskEntity,
    row: { wbsCode: string; depth: number; hasChildren: boolean; isCollapsed: boolean },
    isSelected: boolean
  ) => {
    const isEditingThis = editingCell?.taskId === task.id && editingCell.colId === col.id;
    const cellBase =
      'flex h-full min-w-0 items-center border-r border-slate-100/90 px-2.5 transition-colors';
    const isFlatSorted = sortConfig?.scope === 'flat';

    if (col.kind === 'builtin') {
      const bid = col.builtinId as BuiltinWBSColumnId;

      switch (bid) {
        case 'wbs':
          return (
            <div
              key={col.id}
              className={`${cellBase} font-mono text-[11px] font-medium text-slate-500 tabular-nums`}
            >
              {row.wbsCode}
            </div>
          );

        case 'title':
          return (
            <div
              key={col.id}
              style={{ paddingLeft: isFlatSorted ? 10 : 10 + (row.depth - 1) * 18 }}
              onClick={(ev) => {
                if (isSelected && canWrite && !isEditingThis) {
                  ev.stopPropagation();
                  startCellEdit(task.id, 'title', task.title);
                }
              }}
              onDoubleClick={(ev) => {
                ev.stopPropagation();
                if (canWrite) startCellEdit(task.id, 'title', task.title);
                else projectStore.openTaskDrawer(task.id);
              }}
              className={`group/title ${cellBase} gap-1.5 pr-1.5 ${
                isEditingThis ? 'bg-white ring-2 ring-inset ring-blue-500' : ''
              }`}
            >
              {!isFlatSorted &&
                (row.hasChildren ? (
                  <button
                    type="button"
                    onClick={(ev) => {
                      ev.stopPropagation();
                      projectStore.toggleTaskCollapse(task.id);
                    }}
                    className="flex h-4 w-4 shrink-0 items-center justify-center rounded text-slate-500 hover:bg-slate-200"
                  >
                    {row.isCollapsed ? (
                      <ChevronRight className="h-3.5 w-3.5" />
                    ) : (
                      <ChevronDown className="h-3.5 w-3.5" />
                    )}
                  </button>
                ) : (
                  <span className="w-4 shrink-0" />
                ))}

              {task.isCritical && (
                <span
                  className="inline-flex shrink-0 items-center text-red-600"
                  title="关键路径任务"
                >
                  <Flame className="h-3.5 w-3.5 fill-red-100" />
                </span>
              )}

              {isEditingThis ? (
                <input
                  type="text"
                  autoFocus
                  value={editingCell.draft}
                  onClick={(ev) => ev.stopPropagation()}
                  onChange={(e) =>
                    setEditingCell((prev) => (prev ? { ...prev, draft: e.target.value } : null))
                  }
                  onBlur={() => commitCellEdit(false)}
                  onKeyDown={(e) => {
                    e.stopPropagation();
                    if (e.key === 'Enter') {
                      e.preventDefault();
                      commitCellEdit(true);
                    } else if (e.key === 'Escape') {
                      e.preventDefault();
                      cancelCellEditRef.current = true;
                      setEditingCell(null);
                    }
                  }}
                  className="min-w-0 flex-1 bg-transparent text-xs font-medium text-slate-900 outline-none"
                />
              ) : (
                <>
                  <span
                    className={`min-w-0 flex-1 truncate ${
                      task.isSummary
                        ? 'font-semibold text-slate-900'
                        : task.status === 'done'
                        ? 'text-slate-400 line-through'
                        : 'text-slate-800'
                    }`}
                    title={task.title}
                  >
                    {task.title}
                  </span>
                  <button
                    type="button"
                    onClick={(ev) => {
                      ev.stopPropagation();
                      projectStore.openTaskDrawer(task.id);
                    }}
                    title="打开任务详情抽屉"
                    className="hidden shrink-0 items-center gap-0.5 rounded border border-slate-200 bg-white px-1.5 py-0.5 text-[10px] font-medium text-slate-600 shadow-2xs hover:border-blue-300 hover:text-blue-700 group-hover/title:inline-flex"
                  >
                    <PanelRightOpen className="h-2.5 w-2.5" />
                    详情
                  </button>
                </>
              )}
            </div>
          );

        case 'itemType': {
          const it = (task.itemType || 'task') as TaskItemType;
          const itMeta = ITEM_TYPE_UI_META[it] ?? ITEM_TYPE_UI_META.task;
          return (
            <div key={col.id} className={`${cellBase} px-2`}>
              {canWrite ? (
                <SelectDropdown
                  value={it}
                  options={itemTypeOptions}
                  variant="badge"
                  size="xs"
                  stopPropagation
                  minMenuWidth={116}
                  aria-label={`修改${task.title}事项类型`}
                  onChange={(nextVal) =>
                    void projectStore.updateTaskFields(task.id, {
                      itemType: nextVal as TaskItemType,
                    })
                  }
                />
              ) : (
                <span
                  style={{ backgroundColor: itMeta.bg, color: itMeta.color }}
                  className="inline-flex items-center gap-1 rounded-full px-2 py-0.5 text-[10px] font-semibold"
                >
                  {itMeta.label}
                </span>
              )}
            </div>
          );
        }

        case 'status': {
          const stMeta = STATUS_UI_META[task.status];
          const allowedStatuses = [
            task.status,
            ...(ALLOWED_TASK_TRANSITIONS[task.status] ?? []).filter((st) => st !== task.status),
          ] as TaskStatus[];
          const statusOpts: SelectOption[] = allowedStatuses.map((st) => ({
            value: st,
            label: STATUS_UI_META[st].label,
            dotColor: STATUS_UI_META[st].dot,
            badgeStyle: {
              bg: STATUS_UI_META[st].bg,
              color: STATUS_UI_META[st].color,
            },
          }));
          return (
            <div key={col.id} className={`${cellBase} px-2`}>
              {canWrite && !task.isSummary ? (
                <SelectDropdown
                  value={task.status}
                  options={statusOpts}
                  variant="badge"
                  size="xs"
                  stopPropagation
                  minMenuWidth={136}
                  onChange={(nextVal) => {
                    const nextSt = nextVal as TaskStatus;
                    if (nextSt === task.status) return;
                    if (nextSt === 'blocked') {
                      setPendingBlockTask(task);
                      return;
                    }
                    void projectStore.updateTaskFields(task.id, { status: nextSt });
                  }}
                />
              ) : (
                <span
                  style={{ backgroundColor: stMeta.bg, color: stMeta.color }}
                  className="inline-flex items-center gap-1 rounded-full px-2 py-0.5 text-[11px] font-medium"
                >
                  <span
                    style={{ backgroundColor: stMeta.dot }}
                    className="h-1.5 w-1.5 rounded-full"
                  />
                  {stMeta.label}
                </span>
              )}
            </div>
          );
        }

        case 'priority': {
          const prioMeta = PRIORITY_UI_BADGE[task.priority];
          return (
            <div key={col.id} className={`${cellBase} px-2`}>
              {canWrite ? (
                <SelectDropdown
                  value={task.priority}
                  options={priorityOptions}
                  variant="badge"
                  size="xs"
                  stopPropagation
                  minMenuWidth={128}
                  onChange={(nextVal) =>
                    void projectStore.updateTaskFields(task.id, {
                      priority: nextVal as TaskPriority,
                    })
                  }
                />
              ) : (
                <span
                  style={{
                    backgroundColor: prioMeta.bg,
                    color: prioMeta.color,
                    borderColor: prioMeta.border,
                  }}
                  className="inline-block rounded-full border px-2 py-0.5 text-[11px] font-semibold"
                >
                  {prioMeta.label}
                </span>
              )}
            </div>
          );
        }

        case 'assignee': {
          const assignee = usersById.get(task.assigneeId);
          return (
            <div key={col.id} className={`${cellBase} px-1.5`}>
              {task.isSummary ? (
                <span className="px-1 text-[11px] text-slate-400">— 汇总包</span>
              ) : canWrite ? (
                <SelectDropdown
                  value={task.assigneeId}
                  options={assigneeOptions}
                  variant="cell"
                  size="xs"
                  searchable
                  stopPropagation
                  minMenuWidth={172}
                  placeholder="未认领"
                  onChange={(nextUid) =>
                    void projectStore.updateTaskFields(task.id, { assigneeId: nextUid })
                  }
                />
              ) : assignee ? (
                <div className="flex items-center gap-1.5 truncate px-1">
                  <span
                    style={{ backgroundColor: assignee.avatarColor }}
                    className="flex h-4.5 w-4.5 shrink-0 items-center justify-center rounded-full text-[9px] font-bold text-white"
                  >
                    {assignee.name.slice(0, 1)}
                  </span>
                  <span className="truncate text-slate-700">{assignee.name}</span>
                </div>
              ) : (
                <span className="px-1 text-[11px] text-amber-600">未认领</span>
              )}
            </div>
          );
        }

        case 'collaborators': {
          const collabs = task.collaborators ?? [];
          return (
            <div
              key={col.id}
              onClick={(ev) => {
                ev.stopPropagation();
                projectStore.openTaskDrawer(task.id);
              }}
              title={
                collabs.length > 0
                  ? collabs
                      .map((c) => `${usersById.get(c.userId)?.name ?? c.userId} (${c.allocationPct}%)`)
                      .join('、')
                  : '点击打开详情管理协作者'
              }
              className={`${cellBase} cursor-pointer gap-1 px-2 hover:bg-blue-50/40`}
            >
              {collabs.length === 0 ? (
                <span className="text-[11px] text-slate-300">—</span>
              ) : (
                <div className="flex items-center -space-x-1">
                  {collabs.slice(0, 3).map((c) => {
                    const u = usersById.get(c.userId);
                    const name = u?.name ?? '?';
                    return (
                      <span
                        key={c.userId}
                        style={{ backgroundColor: u?.avatarColor ?? '#64748B' }}
                        title={`${name} (${c.allocationPct}%)`}
                        className="flex h-5 w-5 shrink-0 items-center justify-center rounded-full border border-white text-[9px] font-bold text-white shadow-2xs"
                      >
                        {name.slice(0, 1)}
                      </span>
                    );
                  })}
                  {collabs.length > 3 && (
                    <span className="flex h-5 min-w-5 items-center justify-center rounded-full border border-white bg-slate-200 px-1 text-[9px] font-bold text-slate-600">
                      +{collabs.length - 3}
                    </span>
                  )}
                </div>
              )}
            </div>
          );
        }

        case 'duration': {
          const canEditDur = canWrite && !task.isSummary;
          return (
            <div
              key={col.id}
              onClick={(ev) => {
                if (!canEditDur || isEditingThis) return;
                ev.stopPropagation();
                projectStore.selectTask(task.id);
                startCellEdit(task.id, 'duration', (task.durationHalfDays / 2).toFixed(1));
              }}
              className={`${cellBase} justify-end font-mono tabular-nums ${
                canEditDur ? 'cursor-text hover:bg-blue-50/40' : ''
              } ${isEditingThis ? 'bg-white ring-2 ring-inset ring-blue-500' : ''}`}
              title={canEditDur ? '点击行内修改工期（工作日，支持 0.5 天步进）' : undefined}
            >
              {isEditingThis ? (
                <div className="flex w-full items-center justify-end gap-0.5">
                  <input
                    type="number"
                    step="0.5"
                    min="0.5"
                    max="120"
                    autoFocus
                    value={editingCell.draft}
                    onClick={(ev) => ev.stopPropagation()}
                    onChange={(e) =>
                      setEditingCell((prev) => (prev ? { ...prev, draft: e.target.value } : null))
                    }
                    onBlur={() => commitCellEdit(false)}
                    onKeyDown={(e) => {
                      e.stopPropagation();
                      if (e.key === 'Enter') {
                        e.preventDefault();
                        commitCellEdit(false);
                      } else if (e.key === 'Escape') {
                        e.preventDefault();
                        cancelCellEditRef.current = true;
                        setEditingCell(null);
                      }
                    }}
                    className="w-full bg-transparent text-right font-mono text-xs font-semibold text-slate-900 outline-none"
                  />
                  <span className="text-[10px] text-slate-400">d</span>
                </div>
              ) : (
                <span className="text-slate-700">{(task.durationHalfDays / 2).toFixed(1)}d</span>
              )}
            </div>
          );
        }

        case 'schedule': {
          const canEditSched = canWrite && !task.isSummary;
          const isLocked = task.constraintStartSlot >= 0;
          return (
            <div
              key={col.id}
              onClick={(ev) => {
                if (!canEditSched) return;
                ev.stopPropagation();
                projectStore.selectTask(task.id);
                setEditingCell(null);
                const el = ev.currentTarget;
                const rect = el.getBoundingClientRect();
                setActivePopover((prev) =>
                  prev?.kind === 'schedule' && prev.taskId === task.id
                    ? null
                    : { kind: 'schedule', taskId: task.id, rect, anchorEl: el }
                );
              }}
              className={`${cellBase} gap-1 font-mono text-[11px] text-slate-600 tabular-nums ${
                canEditSched ? 'cursor-pointer hover:bg-indigo-50/40' : ''
              }`}
              title={canEditSched ? '点击设置最早开始日期锁定或解除锁定' : undefined}
            >
              {isLocked && (
                <Lock className="h-3 w-3 shrink-0 text-amber-500" aria-label="已设置最早开始日期锁定" />
              )}
              <span className="truncate">
                {formatSlotShort(task.startSlot, false)} →{' '}
                {formatEndSlotInclusive(task.endSlot, task.startSlot)}
              </span>
            </div>
          );
        }

        case 'actualStart':
          return (
            <div
              key={col.id}
              onClick={(ev) => {
                ev.stopPropagation();
                projectStore.openTaskDrawer(task.id);
              }}
              title="点击在详情抽屉中调整实际开始日期"
              className={`${cellBase} cursor-pointer font-mono text-[11px] tabular-nums hover:bg-blue-50/40`}
            >
              {task.actualStartSlot != null ? (
                <span className="text-slate-700">{formatSlotShort(task.actualStartSlot, false)}</span>
              ) : (
                <span className="text-slate-300">—</span>
              )}
            </div>
          );

        case 'actualEnd':
          return (
            <div
              key={col.id}
              onClick={(ev) => {
                ev.stopPropagation();
                projectStore.openTaskDrawer(task.id);
              }}
              title="点击在详情抽屉中调整实际完成日期"
              className={`${cellBase} cursor-pointer font-mono text-[11px] tabular-nums hover:bg-blue-50/40`}
            >
              {task.actualEndSlot != null ? (
                <span className="text-slate-700">
                  {formatEndSlotInclusive(task.actualEndSlot, task.actualStartSlot ?? task.startSlot)}
                </span>
              ) : (
                <span className="text-slate-300">—</span>
              )}
            </div>
          );

        case 'variance': {
          const diffHD =
            task.actualEndSlot != null
              ? task.actualEndSlot - task.endSlot
              : task.actualStartSlot != null
              ? task.actualStartSlot - task.startSlot
              : null;
          const diffDays = diffHD != null ? diffHD / 2 : null;
          return (
            <div key={col.id} className={`${cellBase} justify-end font-mono text-[11px] tabular-nums`}>
              {diffDays == null ? (
                <span className="text-slate-300">—</span>
              ) : diffDays > 0 ? (
                <span className="rounded bg-rose-50 px-1.5 py-0.5 font-semibold text-rose-700">
                  +{diffDays.toFixed(1)}d
                </span>
              ) : diffDays < 0 ? (
                <span className="rounded bg-emerald-50 px-1.5 py-0.5 font-semibold text-emerald-700">
                  {diffDays.toFixed(1)}d
                </span>
              ) : (
                <span className="text-slate-500">0.0d</span>
              )}
            </div>
          );
        }

        case 'deps': {
          const preds = predSummaryBySucc.get(task.id) ?? [];
          return (
            <div
              key={col.id}
              onClick={(ev) => {
                if (!canWrite) return;
                ev.stopPropagation();
                projectStore.selectTask(task.id);
                setEditingCell(null);
                const el = ev.currentTarget;
                const rect = el.getBoundingClientRect();
                setActivePopover((prev) =>
                  prev?.kind === 'deps' && prev.taskId === task.id
                    ? null
                    : { kind: 'deps', taskId: task.id, rect, anchorEl: el }
                );
              }}
              className={`${cellBase} font-mono text-[11px] text-slate-500 ${
                canWrite ? 'cursor-pointer hover:bg-blue-50/40' : ''
              }`}
              title={canWrite ? '点击行内管理前置依赖连线' : undefined}
            >
              {preds.length > 0 ? (
                <span className="truncate text-slate-700">{preds.join(', ')}</span>
              ) : (
                <span className="text-slate-300">{canWrite ? '+ 依赖' : '—'}</span>
              )}
            </div>
          );
        }

        case 'float':
          return (
            <div key={col.id} className={`${cellBase} justify-end tabular-nums`}>
              {task.isCritical ? (
                <span className="rounded bg-red-50 px-1.5 py-0.5 font-mono text-[11px] font-semibold text-red-700">
                  0.0d 关键
                </span>
              ) : (
                <span className="font-mono text-[11px] text-slate-500">
                  +{(task.totalFloatHalfDays / 2).toFixed(1)}d
                </span>
              )}
            </div>
          );

        case 'progress': {
          const canEditProg = canWrite && !task.isSummary;
          return (
            <div
              key={col.id}
              onClick={(ev) => {
                if (!canEditProg) return;
                ev.stopPropagation();
                projectStore.selectTask(task.id);
                setEditingCell(null);
                const el = ev.currentTarget;
                const rect = el.getBoundingClientRect();
                setActivePopover((prev) =>
                  prev?.kind === 'progress' && prev.taskId === task.id
                    ? null
                    : { kind: 'progress', taskId: task.id, rect, anchorEl: el }
                );
              }}
              className={`${cellBase} gap-2 ${
                canEditProg ? 'cursor-pointer hover:bg-blue-50/40' : ''
              }`}
              title={canEditProg ? '点击快捷调整完成进度百分比' : undefined}
            >
              <div className="h-1.5 flex-1 overflow-hidden rounded-full bg-slate-200">
                <div
                  style={{ width: `${task.progressPct}%` }}
                  className={`h-full rounded-full transition-all ${
                    task.status === 'done'
                      ? 'bg-emerald-500'
                      : task.isCritical
                      ? 'bg-red-500'
                      : 'bg-blue-600'
                  }`}
                />
              </div>
              <span className="w-8 text-right font-mono text-[11px] text-slate-600 tabular-nums">
                {task.progressPct}%
              </span>
            </div>
          );
        }

        case 'deliverables':
          return (
            <div
              key={col.id}
              onClick={(ev) => {
                if (!canWrite) return;
                ev.stopPropagation();
                projectStore.selectTask(task.id);
                setEditingCell(null);
                const el = ev.currentTarget;
                const rect = el.getBoundingClientRect();
                setActivePopover((prev) =>
                  prev?.kind === 'deliverables' && prev.taskId === task.id
                    ? null
                    : { kind: 'deliverables', taskId: task.id, rect, anchorEl: el }
                );
              }}
              className={`group/deliv ${cellBase} gap-1 ${
                canWrite ? 'cursor-pointer hover:bg-blue-50/40' : ''
              }`}
              title={canWrite ? '点击管理交付物外链' : undefined}
            >
              {task.deliverableUrls.length === 0 ? (
                <span className="text-[11px] text-slate-300">
                  {canWrite ? '+ 添加外链' : '—'}
                </span>
              ) : (
                <>
                  {task.deliverableUrls.slice(0, 1).map((u, i) => {
                    const safe = toSafeExternalHref(u.url);
                    return safe ? (
                      <a
                        key={i}
                        href={safe}
                        onClick={(ev) => ev.stopPropagation()}
                        target="_blank"
                        rel="noopener noreferrer nofollow"
                        className="inline-flex min-w-0 flex-1 items-center gap-1 truncate rounded border border-blue-200 bg-blue-50/70 px-1.5 py-0.5 text-[10px] font-medium text-blue-700 hover:bg-blue-100"
                      >
                        <span className="truncate">{u.label}</span>
                        <ExternalLink className="h-2.5 w-2.5 shrink-0" />
                      </a>
                    ) : null;
                  })}
                  {task.deliverableUrls.length > 1 && (
                    <span className="shrink-0 rounded bg-slate-100 px-1 py-0.5 font-mono text-[10px] text-slate-500">
                      +{task.deliverableUrls.length - 1}
                    </span>
                  )}
                </>
              )}
            </div>
          );
      }
    }

    // Custom Column Cells (text / select / number / date / url)
    const def = col.customDef!;
    const rawVal = wbsCustomValues?.[task.id]?.[def.id] ?? '';

    if (def.type === 'select') {
      const opts = (def.options ?? []).map((o) => ({
        ...o,
        id: o.id || o.label,
        color: o.color || '#1D4ED8',
        bg: o.bg || '#DBEAFE',
      }));
      const selectOpts: SelectOption[] = [
        { value: '', label: '— 清空', description: '移除当前标签' },
        ...opts.map((o) => ({
          value: o.id,
          label: o.label,
          dotColor: o.color,
          badgeStyle: { bg: o.bg, color: o.color },
        })),
      ];
      const matchedOpt = opts.find((o) => o.id === rawVal || o.label === rawVal);
      const effectiveValue = matchedOpt ? matchedOpt.id : '';

      return (
        <div key={col.id} data-custom-col={def.id} className={`${cellBase} px-2`}>
          {canWrite ? (
            <SelectDropdown
              value={effectiveValue}
              options={selectOpts}
              variant={effectiveValue ? 'badge' : 'cell'}
              size="xs"
              stopPropagation
              minMenuWidth={144}
              placeholder="选择标签"
              onChange={(nextOptId) =>
                void projectStore.updateTaskCustomField(task.id, def.id, nextOptId)
              }
            />
          ) : matchedOpt ? (
            <span
              style={{ backgroundColor: matchedOpt.bg, color: matchedOpt.color }}
              className="inline-flex items-center gap-1 rounded-full px-2 py-0.5 text-[11px] font-semibold"
            >
              <span
                style={{ backgroundColor: matchedOpt.color }}
                className="h-1.5 w-1.5 rounded-full"
              />
              {matchedOpt.label}
            </span>
          ) : (
            <span className="text-[11px] text-slate-300">—</span>
          )}
        </div>
      );
    }

    if (def.type === 'url') {
      const safe = rawVal ? toSafeExternalHref(rawVal) : null;
      return (
        <div
          key={col.id}
          data-custom-col={def.id}
          onClick={(ev) => {
            if (!canWrite) return;
            ev.stopPropagation();
            projectStore.selectTask(task.id);
            setEditingCell(null);
            const el = ev.currentTarget;
            const rect = el.getBoundingClientRect();
            setActivePopover((prev) =>
              prev?.kind === 'custom_url' && prev.taskId === task.id && prev.colId === def.id
                ? null
                : {
                    kind: 'custom_url',
                    taskId: task.id,
                    colId: def.id,
                    colTitle: def.title,
                    rect,
                    anchorEl: el,
                  }
            );
          }}
          className={`group/url ${cellBase} gap-1 ${
            canWrite ? 'cursor-pointer hover:bg-blue-50/40' : ''
          }`}
        >
          {safe ? (
            <>
              <a
                href={safe}
                onClick={(ev) => ev.stopPropagation()}
                target="_blank"
                rel="noopener noreferrer nofollow"
                className="inline-flex min-w-0 flex-1 items-center gap-1 truncate rounded border border-indigo-200 bg-indigo-50/70 px-1.5 py-0.5 text-[10px] font-medium text-indigo-700 hover:bg-indigo-100"
              >
                <span className="truncate">{safe.replace(/^https?:\/\//, '')}</span>
                <ExternalLink className="h-2.5 w-2.5 shrink-0" />
              </a>
              {canWrite && (
                <Pencil className="hidden h-3 w-3 shrink-0 text-slate-400 group-hover/url:block" />
              )}
            </>
          ) : (
            <span className="text-[11px] text-slate-300">{canWrite ? '+ 链接' : '—'}</span>
          )}
        </div>
      );
    }

    if (def.type === 'date') {
      return (
        <div
          key={col.id}
          data-custom-col={def.id}
          onClick={(ev) => {
            if (!canWrite || isEditingThis) return;
            ev.stopPropagation();
            projectStore.selectTask(task.id);
            startCellEdit(task.id, def.id, rawVal);
          }}
          className={`${cellBase} font-mono text-[11px] tabular-nums ${
            canWrite ? 'cursor-pointer hover:bg-blue-50/40' : ''
          } ${isEditingThis ? 'bg-white ring-2 ring-inset ring-blue-500' : ''}`}
        >
          {isEditingThis ? (
            <input
              type="date"
              autoFocus
              value={editingCell.draft}
              onClick={(ev) => ev.stopPropagation()}
              onChange={(e) => {
                const next = e.target.value;
                setEditingCell((prev) => (prev ? { ...prev, draft: next } : null));
              }}
              onBlur={() => commitCellEdit(false)}
              onKeyDown={(e) => {
                e.stopPropagation();
                if (e.key === 'Enter') {
                  e.preventDefault();
                  commitCellEdit(false);
                } else if (e.key === 'Escape') {
                  e.preventDefault();
                  cancelCellEditRef.current = true;
                  setEditingCell(null);
                }
              }}
              className="w-full bg-transparent font-mono text-[11px] text-slate-900 outline-none"
            />
          ) : rawVal ? (
            <span className="text-slate-700">{rawVal}</span>
          ) : (
            <span className="text-slate-300">{canWrite ? '选择日期' : '—'}</span>
          )}
        </div>
      );
    }

    const isNum = def.type === 'number';
    return (
      <div
        key={col.id}
        data-custom-col={def.id}
        onClick={(ev) => {
          if (!canWrite || isEditingThis) return;
          ev.stopPropagation();
          projectStore.selectTask(task.id);
          startCellEdit(task.id, def.id, rawVal);
        }}
        className={`${cellBase} ${isNum ? 'justify-end font-mono tabular-nums' : ''} ${
          canWrite ? 'cursor-text hover:bg-blue-50/40' : ''
        } ${isEditingThis ? 'bg-white ring-2 ring-inset ring-blue-500' : ''}`}
      >
        {isEditingThis ? (
          <input
            type={isNum ? 'number' : 'text'}
            step={isNum ? 'any' : undefined}
            autoFocus
            maxLength={200}
            value={editingCell.draft}
            onClick={(ev) => ev.stopPropagation()}
            onChange={(e) =>
              setEditingCell((prev) => (prev ? { ...prev, draft: e.target.value } : null))
            }
            onBlur={() => commitCellEdit(false)}
            onKeyDown={(e) => {
              e.stopPropagation();
              if (e.key === 'Enter') {
                e.preventDefault();
                commitCellEdit(false);
              } else if (e.key === 'Escape') {
                e.preventDefault();
                cancelCellEditRef.current = true;
                setEditingCell(null);
              }
            }}
            className={`w-full bg-transparent text-xs text-slate-900 outline-none ${
              isNum ? 'text-right font-mono' : ''
            }`}
          />
        ) : rawVal ? (
          <span className="truncate text-slate-700" title={rawVal}>
            {rawVal}
          </span>
        ) : (
          <span className="text-[11px] text-slate-300">{canWrite ? '点击录入' : '—'}</span>
        )}
      </div>
    );
  };

  const activePopoverTask = activePopover ? tasksById[activePopover.taskId] : undefined;
  const sortColMeta = sortConfig ? allColumnsById.get(sortConfig.colId) : undefined;
  const filterPopoverCol = filterPopover ? allColumnsById.get(filterPopover.colId) ?? null : null;
  const headerMenuCol = headerMenu ? allColumnsById.get(headerMenu.colId) ?? null : null;

  return (
    <div
      tabIndex={0}
      onKeyDown={handleTableKeyDown}
      className="flex h-full w-full flex-col bg-white outline-none"
    >
      {/* Multi-Dimensional Table Toolbar (Responsive wrap for mobile & narrow screens) */}
      <div className="flex min-h-11 shrink-0 flex-wrap items-center justify-between gap-1.5 border-b border-slate-200 bg-slate-50/90 px-2.5 py-1.5 text-xs sm:gap-2 sm:px-4">
        <div className="flex min-w-0 flex-1 flex-wrap items-center gap-1.5 sm:flex-none sm:gap-2">
          <div className="relative min-w-[140px] flex-1 sm:w-52 sm:flex-none">
            <Search className="pointer-events-none absolute top-1/2 left-2.5 h-3.5 w-3.5 -translate-y-1/2 text-slate-400" />
            <input
              type="text"
              value={keyword}
              onChange={(e) => setKeyword(e.target.value)}
              placeholder="搜索 WBS、任务或字段..."
              className="w-full rounded-lg border border-slate-200 bg-white py-1.5 pr-2.5 pl-8 text-xs text-slate-800 outline-none focus:border-blue-500 focus:ring-2 focus:ring-blue-500/15"
            />
          </div>

          <div className="flex shrink-0 items-center gap-1">
            <SlidersHorizontal className="hidden h-3.5 w-3.5 shrink-0 text-slate-400 sm:block" />
            <SelectDropdown
              value={statusFilter}
              onChange={setStatusFilter}
              options={statusFilterOptions}
              size="sm"
              minMenuWidth={148}
              aria-label="按任务状态筛选"
            />
          </div>

          <div className="hidden shrink-0 items-center rounded-lg border border-slate-200 bg-white p-0.5 text-[11px] font-medium md:inline-flex">
            {(
              [
                { id: 'all', label: '全部' },
                { id: 'mine_assignee', label: '我负责' },
                { id: 'mine_involved', label: '我参与' },
              ] as const
            ).map((opt) => (
              <button
                key={opt.id}
                type="button"
                onClick={() => setParticipantFilter(opt.id)}
                className={`cursor-pointer rounded-md px-2 py-1 transition-colors ${
                  participantFilter === opt.id
                    ? 'bg-indigo-600 text-white'
                    : 'text-slate-600 hover:bg-slate-100'
                }`}
              >
                {opt.label}
              </button>
            ))}
          </div>

          {/* Sort Button */}
          <button
            ref={sortBtnRef}
            type="button"
            onClick={(e) => {
              const rect = e.currentTarget.getBoundingClientRect();
              setSortPopoverRect((prev) => (prev ? null : rect));
            }}
            className={`inline-flex shrink-0 items-center gap-1 rounded-lg border px-2 py-1.5 text-xs font-medium transition-colors sm:gap-1.5 sm:px-2.5 ${
              sortConfig || sortPopoverRect
                ? 'border-blue-400 bg-blue-50 text-blue-700'
                : 'border-slate-200 bg-white text-slate-700 hover:border-slate-300 hover:bg-slate-100'
            }`}
          >
            {sortConfig ? (
              sortConfig.direction === 'asc' ? (
                <ArrowUp className="h-3.5 w-3.5" />
              ) : (
                <ArrowDown className="h-3.5 w-3.5" />
              )
            ) : (
              <ArrowUpDown className="h-3.5 w-3.5 text-slate-400" />
            )}
            <span className="max-w-[92px] truncate sm:max-w-none">
              {sortColMeta ? `排序 · ${sortColMeta.title}` : '排序'}
            </span>
          </button>

          {canWrite && selectedTaskId && (
            <div className="hidden items-center gap-1 xl:flex">
              <button
                type="button"
                onClick={() => void projectStore.moveTaskWbs(selectedTaskId, 'indent')}
                className="inline-flex items-center gap-1 rounded-lg border border-slate-200 bg-white px-2 py-1 text-[11px] font-medium text-slate-600 hover:bg-slate-100"
                title="快捷键 Tab：降级为上方同级任务的子任务"
              >
                <ArrowDownRight className="h-3 w-3" />
                降级
              </button>
              <button
                type="button"
                onClick={() => void projectStore.moveTaskWbs(selectedTaskId, 'outdent')}
                className="inline-flex items-center gap-1 rounded-lg border border-slate-200 bg-white px-2 py-1 text-[11px] font-medium text-slate-600 hover:bg-slate-100"
                title="快捷键 Shift+Tab：升级与父任务同级"
              >
                <ArrowUpLeft className="h-3 w-3" />
                升级
              </button>
            </div>
          )}
        </div>

        <div className="flex shrink-0 flex-wrap items-center gap-1.5 sm:gap-2">
          <button
            ref={fieldManagerBtnRef}
            type="button"
            onClick={() => setFieldManagerOpen((v) => !v)}
            className={`inline-flex items-center gap-1 rounded-lg border px-2 py-1.5 text-xs font-medium transition-colors sm:gap-1.5 sm:px-2.5 ${
              fieldManagerOpen
                ? 'border-blue-400 bg-blue-50 text-blue-700'
                : 'border-slate-200 bg-white text-slate-700 hover:border-slate-300 hover:bg-slate-100'
            }`}
          >
            <Columns3 className="h-3.5 w-3.5" />
            <span className="hidden sm:inline">字段管理</span>
            <span className="sm:hidden">字段</span>
            <span className="rounded bg-slate-100 px-1 py-0.2 font-mono text-[10px] font-semibold text-slate-600">
              {visibleColumns.length}/{allColumns.length}
            </span>
          </button>

          {canWrite && (
            <button
              type="button"
              onClick={(e) => {
                const el = e.currentTarget;
                const rect = el.getBoundingClientRect();
                setQuickAddCol((prev) =>
                  prev && prev.anchorEl === el ? null : { rect, anchorEl: el, insertHint: null }
                );
              }}
              className="inline-flex items-center gap-1 rounded-lg border border-blue-200 bg-blue-50/70 px-2 py-1.5 text-xs font-semibold text-blue-700 hover:bg-blue-100 sm:px-2.5"
            >
              <Plus className="h-3.5 w-3.5" />
              <span>新增列</span>
            </button>
          )}

          {canWrite && (
            <button
              type="button"
              onClick={() =>
                void projectStore.createTask({
                  title: '新排期任务项',
                  afterTaskId: selectedTaskId ?? undefined,
                  durationHalfDays: 4,
                })
              }
              className="inline-flex items-center gap-1 rounded-lg bg-slate-900 px-2 py-1.5 text-xs font-medium text-white hover:bg-slate-800 sm:px-2.5"
            >
              <Plus className="h-3.5 w-3.5" />
              <span className="hidden sm:inline">新增任务</span>
              <span className="sm:hidden">任务</span>
            </button>
          )}
        </div>
      </div>

      {/* Active Filter & Sort Chips Strip (appears cleanly whenever filtering or sorting is active) */}
      {hasAnyActiveQuery && (
        <div
          data-testid="wbs-active-query-bar"
          className="flex flex-wrap items-center justify-between gap-2 border-b border-blue-100 bg-blue-50/45 px-4 py-1.5 text-[11px]"
        >
          <div className="flex flex-wrap items-center gap-1.5">
            <span className="font-semibold text-slate-600">
              显示 <span className="font-mono text-blue-700">{filteredRows.length}</span> /{' '}
              {visibleRows.length} 条
            </span>

            {sortConfig && sortColMeta && (
              <span className="inline-flex items-center gap-1 rounded-full border border-blue-200 bg-white px-2 py-0.5 font-semibold text-blue-700 shadow-2xs">
                {sortConfig.direction === 'asc' ? (
                  <ArrowUp className="h-3 w-3" />
                ) : (
                  <ArrowDown className="h-3 w-3" />
                )}
                <button
                  type="button"
                  onClick={() =>
                    setSortConfig((prev) =>
                      prev
                        ? { ...prev, direction: prev.direction === 'asc' ? 'desc' : 'asc' }
                        : null
                    )
                  }
                  title="点击切换升序/降序"
                >
                  {sortColMeta.title} ({sortConfig.direction === 'asc' ? '升序' : '降序'})
                </button>
                <button
                  type="button"
                  onClick={() =>
                    setSortConfig((prev) =>
                      prev
                        ? { ...prev, scope: prev.scope === 'flat' ? 'sibling' : 'flat' }
                        : null
                    )
                  }
                  className="ml-0.5 rounded bg-blue-50 px-1 py-0.2 text-[10px] font-medium text-blue-600 hover:bg-blue-100"
                  title="点击切换全局平铺排行 / 树内同级排序"
                >
                  {sortConfig.scope === 'flat' ? '全局' : '树内'}
                </button>
                <button
                  type="button"
                  onClick={() => setSortConfig(null)}
                  aria-label="清除排序"
                  className="rounded-full p-0.5 text-slate-400 hover:bg-slate-100 hover:text-slate-700"
                >
                  <X className="h-2.5 w-2.5" />
                </button>
              </span>
            )}

            {activeFilterEntries.map(([colId, rule]) => {
              const col = allColumnsById.get(colId);
              if (!col) return null;
              const summary = describeFilterChip(col, rule, (val) =>
                resolveFilterOptionLabel(col, val)
              );
              return (
                <span
                  key={colId}
                  className="inline-flex items-center gap-1 rounded-full border border-indigo-200 bg-white px-2 py-0.5 font-medium text-indigo-800 shadow-2xs"
                >
                  <Filter className="h-2.5 w-2.5 text-indigo-500" />
                  <button
                    type="button"
                    onClick={(e) => {
                      const el = e.currentTarget;
                      const rect = el.getBoundingClientRect();
                      setFilterPopover((prev) =>
                        prev && prev.colId === colId && prev.anchorEl === el
                          ? null
                          : { colId, rect, anchorEl: el }
                      );
                    }}
                    className="hover:underline"
                  >
                    {summary}
                  </button>
                  <button
                    type="button"
                    onClick={() => handleColumnFilterChange(colId, undefined)}
                    aria-label={`清除${col.title}筛选`}
                    className="rounded-full p-0.5 text-slate-400 hover:bg-slate-100 hover:text-slate-700"
                  >
                    <X className="h-2.5 w-2.5" />
                  </button>
                </span>
              );
            })}
          </div>

          <button
            type="button"
            onClick={clearAllQueries}
            className="shrink-0 rounded-md px-2 py-0.5 font-semibold text-slate-500 hover:bg-white hover:text-slate-800"
          >
            清空全部筛选与排序
          </button>
        </div>
      )}

      {/* Virtualized Multi-Dimensional Spreadsheet Container */}
      <div
        ref={scrollWrapRef}
        onScroll={(e) => setScrollTop(e.currentTarget.scrollTop)}
        className="relative flex-1 overflow-x-auto overflow-y-auto"
      >
        {/* Sticky Draggable & Resizable Grid Header */}
        <div
          style={{
            gridTemplateColumns,
            width: totalTableWidth,
            minWidth: '100%',
          }}
          className="sticky top-0 z-10 grid h-9 items-stretch border-b border-slate-200 bg-slate-50/95 text-[11px] font-semibold text-slate-600 select-none backdrop-blur-xs"
        >
          {visibleColumns.map((col) => {
            const isResizing = resizingColId === col.id;
            const isSorted = sortConfig?.colId === col.id;
            const isFiltered = isFilterRuleActive(columnFilters[col.id]);
            const isDraggingThis = draggingColId === col.id;
            const isDropLeft =
              dropIndicator?.colId === col.id && dropIndicator.side === 'left' && !isDraggingThis;
            const isDropRight =
              dropIndicator?.colId === col.id && dropIndicator.side === 'right' && !isDraggingThis;

            return (
              <div
                key={col.id}
                data-col-id={col.id}
                draggable={!resizingColId}
                onDragStart={(e) => {
                  if (resizingColId) {
                    e.preventDefault();
                    return;
                  }
                  setDraggingColId(col.id);
                  e.dataTransfer.effectAllowed = 'move';
                  e.dataTransfer.setData('text/plain', col.id);
                }}
                onDragOver={(e) => {
                  if (!draggingColId || draggingColId === col.id) return;
                  e.preventDefault();
                  e.dataTransfer.dropEffect = 'move';
                  const rect = e.currentTarget.getBoundingClientRect();
                  const side = e.clientX < rect.left + rect.width / 2 ? 'left' : 'right';
                  if (dropIndicator?.colId !== col.id || dropIndicator.side !== side) {
                    setDropIndicator({ colId: col.id, side });
                  }
                }}
                onDrop={(e) => {
                  e.preventDefault();
                  const droppedId = e.dataTransfer.getData('text/plain') || draggingColId || '';
                  const rect = e.currentTarget.getBoundingClientRect();
                  const side = e.clientX < rect.left + rect.width / 2 ? 'left' : 'right';
                  handleHeaderDrop(col.id, side, droppedId);
                }}
                onDragEnd={() => {
                  setDraggingColId(null);
                  setDropIndicator(null);
                }}
                onContextMenu={(e) => {
                  e.preventDefault();
                  const el = e.currentTarget;
                  setHeaderMenu({
                    colId: col.id,
                    rect: el.getBoundingClientRect(),
                    anchorEl: el,
                  });
                }}
                className={`group/hdr relative flex min-w-0 items-center justify-between gap-1 border-r border-slate-200/80 px-2 transition-colors hover:bg-slate-100/85 ${
                  isResizing ? 'bg-blue-50/70 text-blue-700' : ''
                } ${isDraggingThis ? 'bg-blue-50/60 opacity-45' : ''} ${
                  isSorted || isFiltered ? 'text-blue-700' : ''
                }`}
              >
                {/* Glowing blue column drag-drop insertion bar */}
                {isDropLeft && (
                  <div className="pointer-events-none absolute top-0 left-0 z-30 h-full w-[3px] bg-blue-600 shadow-[0_0_8px_rgba(37,99,235,0.7)]" />
                )}
                {isDropRight && (
                  <div className="pointer-events-none absolute top-0 right-0 z-30 h-full w-[3px] bg-blue-600 shadow-[0_0_8px_rgba(37,99,235,0.7)]" />
                )}

                {/* Left drag grip + clickable title (1-click sort!) */}
                <button
                  type="button"
                  data-col-sort={col.id}
                  onClick={() => handleCycleHeaderSort(col.id)}
                  title={`点击按「${col.title}」排序 · 按住列头拖动调整列序 · 右键更多操作`}
                  className="flex min-w-0 flex-1 cursor-grab items-center gap-1 text-left active:cursor-grabbing"
                >
                  <GripVertical className="hidden h-3 w-3 shrink-0 text-slate-300 group-hover/hdr:block" />
                  {col.kind === 'custom' && col.customDef && (
                    <span className="shrink-0">{CUSTOM_TYPE_HEADER_ICON[col.customDef.type]}</span>
                  )}
                  <span className="truncate">{col.title}</span>
                  {isSorted ? (
                    sortConfig.direction === 'asc' ? (
                      <ArrowUp className="h-3 w-3 shrink-0 text-blue-600" />
                    ) : (
                      <ArrowDown className="h-3 w-3 shrink-0 text-blue-600" />
                    )
                  ) : (
                    <ArrowUpDown className="hidden h-2.5 w-2.5 shrink-0 text-slate-400 group-hover/hdr:block" />
                  )}
                </button>

                {/* Header Quick Actions: Per-Column Filter Funnel + More Menu */}
                <div className="flex shrink-0 items-center gap-0.5">
                  <button
                    type="button"
                    data-col-filter={col.id}
                    onClick={(ev) => {
                      ev.stopPropagation();
                      const el = ev.currentTarget;
                      const rect = el.getBoundingClientRect();
                      setFilterPopover((prev) =>
                        prev && prev.colId === col.id && prev.anchorEl === el
                          ? null
                          : { colId: col.id, rect, anchorEl: el }
                      );
                    }}
                    title={`按「${col.title}」筛选`}
                    aria-label={`按${col.title}筛选`}
                    className={`rounded p-0.5 transition-colors ${
                      isFiltered
                        ? 'bg-blue-100 text-blue-700 hover:bg-blue-200'
                        : 'hidden text-slate-400 hover:bg-slate-200/80 hover:text-slate-700 group-hover/hdr:inline-flex'
                    }`}
                  >
                    <Filter className="h-3 w-3" />
                  </button>

                  <button
                    type="button"
                    data-col-menu={col.id}
                    onClick={(ev) => {
                      ev.stopPropagation();
                      const el = ev.currentTarget;
                      const rect = el.getBoundingClientRect();
                      setHeaderMenu((prev) =>
                        prev && prev.colId === col.id && prev.anchorEl === el
                          ? null
                          : { colId: col.id, rect, anchorEl: el }
                      );
                    }}
                    title={`「${col.title}」列操作菜单`}
                    aria-label={`${col.title}列菜单`}
                    className="hidden rounded p-0.5 text-slate-400 hover:bg-slate-200/80 hover:text-slate-700 group-hover/hdr:inline-flex"
                  >
                    <MoreVertical className="h-3 w-3" />
                  </button>
                </div>

                {/* Feishu-style Column Width Drag Handle (isolated from header DnD) */}
                <div
                  role="separator"
                  aria-orientation="vertical"
                  aria-label={`调整「${col.title}」列宽`}
                  data-col-resize={col.id}
                  draggable={false}
                  onDragStart={(e) => {
                    e.preventDefault();
                    e.stopPropagation();
                  }}
                  onPointerDown={(e) => handleStartColResize(e, col)}
                  onDoubleClick={(e) => {
                    e.stopPropagation();
                    handleResetSingleColWidth(col);
                  }}
                  title="拖动调整列宽 · 双击恢复默认宽度"
                  className="group/handle absolute top-0 -right-1 z-20 flex h-full w-2.5 cursor-col-resize items-center justify-center"
                >
                  <div
                    className={`h-full w-0.5 transition-colors ${
                      isResizing
                        ? 'w-[2px] bg-blue-500'
                        : 'bg-transparent group-hover/handle:w-[2px] group-hover/handle:bg-blue-500'
                    }`}
                  />
                </div>
              </div>
            );
          })}

          {/* Far-right Quick Add Column (+) Header Cell */}
          <button
            type="button"
            disabled={!canWrite}
            onClick={(e) => {
              const el = e.currentTarget;
              const rect = el.getBoundingClientRect();
              setQuickAddCol((prev) =>
                prev && prev.anchorEl === el ? null : { rect, anchorEl: el, insertHint: null }
              );
            }}
            title={canWrite ? '快速新增字段列（支持常用模板一键添加）' : '当前项目只读'}
            aria-label="表格末尾新增自定义列"
            className="flex h-full w-full items-center justify-center border-r border-slate-200/70 text-slate-400 transition-colors hover:bg-blue-50 hover:text-blue-600 disabled:cursor-not-allowed disabled:opacity-40"
          >
            <Plus className="h-4 w-4" />
          </button>
        </div>

        {/* Virtualized Spreadsheet Rows + Bottom Quick-Add Task Row */}
        <div
          style={{
            height: Math.max(240, (filteredRows.length + (canWrite ? 1 : 0)) * ROW_H + 16),
            width: totalTableWidth,
            minWidth: '100%',
            position: 'relative',
          }}
        >
          {filteredRows.length === 0 ? (
            <div className="flex flex-col items-center justify-center py-16 text-center text-xs text-slate-500">
              <div className="font-semibold text-slate-700">当前筛选条件下暂无匹配任务</div>
              <div className="mt-1 text-[11px] text-slate-400">
                可尝试放宽列筛选条件，或一键清空所有筛选恢复完整 WBS 树
              </div>
              {hasAnyActiveQuery && (
                <button
                  type="button"
                  onClick={clearAllQueries}
                  className="mt-3 rounded-lg bg-slate-900 px-3 py-1.5 text-xs font-semibold text-white hover:bg-slate-800"
                >
                  清空全部筛选
                </button>
              )}
            </div>
          ) : (
            filteredRows.slice(firstIdx, lastIdx + 1).map((row, localIdx) => {
              const absIdx = firstIdx + localIdx;
              const task = tasksById[row.taskId];
              if (!task) return null;

              const isSelected = selectedTaskId === task.id;

              return (
                <div
                  key={task.id}
                  data-task-id={task.id}
                  style={{
                    position: 'absolute',
                    top: absIdx * ROW_H,
                    left: 0,
                    right: 0,
                    height: ROW_H,
                    gridTemplateColumns,
                  }}
                  onClick={() => projectStore.selectTask(task.id)}
                  className={`grid items-stretch border-b border-slate-100 text-xs transition-colors ${
                    isSelected
                      ? 'bg-blue-50/75'
                      : task.isSummary
                      ? 'bg-slate-50/65 hover:bg-slate-100/70'
                      : 'bg-white hover:bg-slate-50/80'
                  }`}
                >
                  {visibleColumns.map((col) => renderCell(col, task, row, isSelected))}

                  {/* Trailing spacer matching + column header */}
                  <div className="h-full border-r border-slate-100/60" />
                </div>
              );
            })
          )}

          {/* Bottom Feishu-style Inline Quick-Add Task Row */}
          {canWrite && (
            <div
              style={{
                position: 'absolute',
                top: filteredRows.length * ROW_H,
                left: 0,
                right: 0,
                height: ROW_H,
              }}
              className="flex items-center border-b border-slate-100 bg-slate-50/35 px-3 text-xs"
            >
              {quickTaskOpen ? (
                <div className="flex w-full max-w-md items-center gap-2">
                  <Plus className="h-3.5 w-3.5 shrink-0 text-blue-600" />
                  <input
                    type="text"
                    autoFocus
                    disabled={quickTaskBusy}
                    value={quickTaskTitle}
                    onChange={(e) => setQuickTaskTitle(e.target.value)}
                    onKeyDown={(e) => {
                      e.stopPropagation();
                      if (e.key === 'Enter') {
                        e.preventDefault();
                        void handleQuickCreateBottomTask();
                      } else if (e.key === 'Escape') {
                        setQuickTaskOpen(false);
                        setQuickTaskTitle('');
                      }
                    }}
                    placeholder="输入新任务名称，按 Enter 立即添加，Esc 取消..."
                    className="min-w-0 flex-1 rounded-md border border-blue-400 bg-white px-2.5 py-1 text-xs font-medium text-slate-900 outline-none ring-2 ring-blue-500/15"
                  />
                  <button
                    type="button"
                    disabled={quickTaskBusy || !quickTaskTitle.trim()}
                    onClick={() => void handleQuickCreateBottomTask()}
                    className="rounded-md bg-blue-600 px-2.5 py-1 text-[11px] font-semibold text-white hover:bg-blue-700 disabled:opacity-40"
                  >
                    添加
                  </button>
                  <button
                    type="button"
                    onClick={() => {
                      setQuickTaskOpen(false);
                      setQuickTaskTitle('');
                    }}
                    className="rounded-md p-1 text-slate-400 hover:bg-slate-200/70 hover:text-slate-700"
                  >
                    <X className="h-3.5 w-3.5" />
                  </button>
                </div>
              ) : (
                <button
                  type="button"
                  onClick={() => setQuickTaskOpen(true)}
                  className="inline-flex items-center gap-1.5 rounded-md px-2 py-1 text-xs font-medium text-slate-400 transition-colors hover:bg-blue-50 hover:text-blue-700"
                >
                  <Plus className="h-3.5 w-3.5" />
                  <span>快速添加新任务行...</span>
                </button>
              )}
            </div>
          )}
        </div>
      </div>

      {/* Field Management Popover */}
      <WBSFieldManagerPopover
        open={fieldManagerOpen}
        anchorEl={fieldManagerBtnRef.current}
        columns={allColumns}
        canWrite={canWrite}
        onClose={() => setFieldManagerOpen(false)}
        onToggleHidden={handleToggleColumnHidden}
        onReorder={handleReorderColumns}
        onAddColumn={() => {
          const rect = fieldManagerBtnRef.current?.getBoundingClientRect();
          if (rect) {
            setQuickAddCol({ rect, insertHint: null });
          } else {
            setEditingCustomCol(null);
            setColModalOpen(true);
          }
        }}
        onEditCustomColumn={(col) => {
          setEditingCustomCol(col);
          setColModalOpen(true);
        }}
        onDeleteCustomColumn={(colId) => void handleDeleteCustomColumn(colId)}
        onResetDefaults={handleResetLayoutDefaults}
      />

      {/* Sort Config Popover */}
      <WBSSortPopover
        open={Boolean(sortPopoverRect)}
        anchorRect={sortPopoverRect}
        anchorEl={sortBtnRef.current}
        columns={allColumns}
        sort={sortConfig}
        onChange={setSortConfig}
        onClose={() => setSortPopoverRect(null)}
      />

      {/* Per-Column Filter Popover */}
      <WBSColumnFilterPopover
        open={Boolean(filterPopover && filterPopoverCol)}
        anchorRect={filterPopover?.rect ?? null}
        anchorEl={filterPopover?.anchorEl ?? null}
        column={filterPopoverCol}
        rule={filterPopover ? columnFilters[filterPopover.colId] : undefined}
        users={users}
        onChange={handleColumnFilterChange}
        onClose={() => setFilterPopover(null)}
      />

      {/* Column Header Action / Right-Click Menu */}
      <WBSHeaderMenuPopover
        open={Boolean(headerMenu && headerMenuCol)}
        anchorRect={headerMenu?.rect ?? null}
        anchorEl={headerMenu?.anchorEl ?? null}
        column={headerMenuCol}
        activeSort={sortConfig}
        canWrite={canWrite}
        onSort={handleExplicitHeaderSort}
        onClearSort={() => setSortConfig(null)}
        onOpenFilter={(col, rect) => setFilterPopover({ colId: col.id, rect })}
        onInsertAdjacent={(targetColId, side, rect) => {
          const targetTitle = allColumnsById.get(targetColId)?.title ?? targetColId;
          setQuickAddCol({
            rect,
            insertHint: { targetColId, side, targetTitle },
          });
        }}
        onResetWidth={handleResetSingleColWidth}
        onHideColumn={handleToggleColumnHidden}
        onEditCustomColumn={(col) => {
          setEditingCustomCol(col);
          setColModalOpen(true);
        }}
        onDeleteCustomColumn={(colId) => void handleDeleteCustomColumn(colId)}
        onClose={() => setHeaderMenu(null)}
      />

      {/* Feishu-Style Quick-Add Column Popover */}
      <WBSQuickAddColumnPopover
        open={Boolean(quickAddCol)}
        anchorRect={quickAddCol?.rect ?? null}
        anchorEl={quickAddCol?.anchorEl ?? null}
        insertHint={quickAddCol?.insertHint ?? null}
        existingColumns={customColumns}
        onQuickCreate={(col, hint) => handleSaveCustomColumn(col, false, hint)}
        onOpenFullModal={() => {
          setEditingCustomCol(null);
          setColModalOpen(true);
        }}
        onClose={() => setQuickAddCol(null)}
      />

      {/* Full Custom Column Edit / Advanced Palette Modal */}
      <WBSCustomColumnModal
        open={colModalOpen}
        editingColumn={editingCustomCol}
        existingCount={customColumns.length}
        onClose={() => {
          setColModalOpen(false);
          setEditingCustomCol(null);
        }}
        onSave={(col, isEdit) => handleSaveCustomColumn(col, isEdit, null)}
        onDelete={handleDeleteCustomColumn}
      />

      {/* Portal Inline Cell Popovers */}
      {activePopover && activePopoverTask && activePopover.kind === 'schedule' && (
        <ScheduleCellPopover
          task={activePopoverTask}
          anchorRect={activePopover.rect}
          anchorEl={activePopover.anchorEl}
          onClose={() => setActivePopover(null)}
        />
      )}
      {activePopover && activePopoverTask && activePopover.kind === 'progress' && (
        <ProgressCellPopover
          task={activePopoverTask}
          anchorRect={activePopover.rect}
          anchorEl={activePopover.anchorEl}
          onClose={() => setActivePopover(null)}
        />
      )}
      {activePopover && activePopoverTask && activePopover.kind === 'deps' && (
        <PredecessorsCellPopover
          task={activePopoverTask}
          depsList={depsList}
          orderedTasks={orderedTasks}
          wbsCodeById={wbsCodeById}
          anchorRect={activePopover.rect}
          anchorEl={activePopover.anchorEl}
          onClose={() => setActivePopover(null)}
        />
      )}
      {activePopover && activePopoverTask && activePopover.kind === 'deliverables' && (
        <DeliverablesCellPopover
          task={activePopoverTask}
          anchorRect={activePopover.rect}
          anchorEl={activePopover.anchorEl}
          onClose={() => setActivePopover(null)}
        />
      )}
      {activePopover && activePopoverTask && activePopover.kind === 'custom_url' && (
        <CustomUrlCellPopover
          taskId={activePopoverTask.id}
          colId={activePopover.colId}
          colTitle={activePopover.colTitle}
          initialUrl={wbsCustomValues?.[activePopoverTask.id]?.[activePopover.colId] ?? ''}
          anchorRect={activePopover.rect}
          anchorEl={activePopover.anchorEl}
          onClose={() => setActivePopover(null)}
        />
      )}

      {/* Blocked Reason Capture Modal */}
      <BlockedReasonModal
        open={Boolean(pendingBlockTask)}
        taskTitle={pendingBlockTask?.title ?? ''}
        initialReason={pendingBlockTask?.blockedReason ?? ''}
        onClose={() => setPendingBlockTask(null)}
        onConfirm={(reason) => {
          if (pendingBlockTask) {
            void projectStore.updateTaskFields(pendingBlockTask.id, {
              status: 'blocked',
              blockedReason: reason,
            });
          }
          setPendingBlockTask(null);
        }}
      />
    </div>
  );
};
