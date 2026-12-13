import React, { useEffect, useMemo, useRef, useState } from 'react';
import {
  Activity,
  AlertOctagon,
  ArrowRight,
  ArrowUpDown,
  ChevronDown,
  ChevronLeft,
  ChevronRight,
  ChevronUp,
  EyeOff,
  FilterX,
  Flame,
  Columns3,
  Link2,
  PanelRightOpen,
  Pencil,
  Plus,
  Search,
  X,
} from 'lucide-react';
import { formatEndSlotInclusive, formatSlotShort } from '../../calendar/bitsetCalendar';
import { BlockedReasonModal } from '../../overlays/EnterpriseWorkflowModals';
import { useEscapeLayer } from '../../shared/escapeStack';
import { SelectDropdown, type SelectOption } from '../../shared/SelectDropdown';
import { computeWorkloadHeatmap } from '../../store/cpmSolver';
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
} from '../../types/domain';

type KanbanGroupBy = 'status' | 'assignee' | 'priority';
type KanbanSortBy = 'default' | 'priority_asc' | 'due_asc' | 'critical_first' | 'progress_desc';

const KANBAN_STATUS_COLUMNS: TaskStatus[] = [
  'backlog',
  'todo',
  'in_progress',
  'blocked',
  'in_review',
  'done',
];

const KANBAN_PRIORITY_COLUMNS: TaskPriority[] = ['urgent', 'high', 'medium', 'low'];

const PRIORITY_ORDER: Record<TaskPriority, number> = {
  urgent: 0,
  high: 1,
  medium: 2,
  low: 3,
};

interface KanbanLaneDef {
  id: string;
  label: string;
  dotColor: string;
  avatar?: { text: string; color: string };
  statusValue?: TaskStatus;
  assigneeValue?: string;
  priorityValue?: TaskPriority;
}

export const KanbanView: React.FC = () => {
  const orderedTasks = useProjectStore((s) => s.orderedTasks);
  const wbsCodeById = useProjectStore((s) => s.wbsCodeById);
  const users = useProjectStore((s) => s.users);
  const milestones = useProjectStore((s) => s.milestones);
  const calendar = useProjectStore((s) => s.calendar);
  const projectMeta = useProjectStore((s) => s.projectMeta);
  const kanbanFilterTaskIds = useProjectStore((s) => s.kanbanFilterTaskIds);
  const highlightCriticalOnly = useProjectStore((s) => s.highlightCriticalOnly);
  const canWrite = useProjectStore((s) => s.canWrite);

  // Heatmap state
  const [heatmapOpen, setHeatmapOpen] = useState(true);
  const [slotOffset, setSlotOffset] = useState(0);

  // Multi-dimensional Kanban toolbar filters, sort, grouping & column collapse
  const [search, setSearch] = useState('');
  const [assigneeFilter, setAssigneeFilter] = useState<string>('all');
  const [priorityFilter, setPriorityFilter] = useState<string>('all');
  const [milestoneFilter, setMilestoneFilter] = useState<string>('all');
  const [onlyCritical, setOnlyCritical] = useState(false);
  const [groupBy, setGroupBy] = useState<KanbanGroupBy>('status');
  const [sortBy, setSortBy] = useState<KanbanSortBy>('default');
  const [hideEmptyCols, setHideEmptyCols] = useState(false);
  const [collapsedCols, setCollapsedCols] = useState<Record<string, boolean>>({});

  // Drag & drop + quick create + inline card edit states
  const [draggingTaskId, setDraggingTaskId] = useState<string | null>(null);
  const [dropHoverCol, setDropHoverCol] = useState<string | null>(null);
  const [pendingBlockTask, setPendingBlockTask] = useState<TaskEntity | null>(null);
  const [pendingQuickAddBlock, setPendingQuickAddBlock] = useState<{
    title: string;
    lane: KanbanLaneDef;
  } | null>(null);
  const [addingInCol, setAddingInCol] = useState<string | null>(null);
  const [addDraftTitle, setAddDraftTitle] = useState('');
  const [addBusy, setAddBusy] = useState(false);
  const [editingCardTitleId, setEditingCardTitleId] = useState<string | null>(null);
  const [editingCardTitleDraft, setEditingCardTitleDraft] = useState('');
  const [editingProgressCardId, setEditingProgressCardId] = useState<string | null>(null);
  const cancelCardTitleRef = useRef(false);

  // Priority 70: active inline editors (rename, quick-add, inline progress picker)
  useEscapeLayer(
    editingCardTitleId !== null,
    () => {
      cancelCardTitleRef.current = true;
      setEditingCardTitleId(null);
    },
    70
  );
  useEscapeLayer(
    addingInCol !== null,
    () => {
      setAddingInCol(null);
      setAddDraftTitle('');
    },
    70
  );
  useEscapeLayer(editingProgressCardId !== null, () => setEditingProgressCardId(null), 70);

  // Outside-click close for inline progress quick-adjust bar
  useEffect(() => {
    if (!editingProgressCardId) return;
    const onMouseDown = (e: MouseEvent) => {
      const target = e.target as HTMLElement | null;
      if (target?.closest(`[data-kanban-progress="${editingProgressCardId}"]`)) return;
      setEditingProgressCardId(null);
    };
    document.addEventListener('mousedown', onMouseDown);
    return () => document.removeEventListener('mousedown', onMouseDown);
  }, [editingProgressCardId]);

  // Reset all edit/draft states when write permission is lost
  useEffect(() => {
    if (!canWrite) {
      cancelCardTitleRef.current = true;
      setEditingCardTitleId(null);
      setAddingInCol(null);
      setAddDraftTitle('');
      setEditingProgressCardId(null);
      setPendingBlockTask(null);
      setPendingQuickAddBlock(null);
      setDraggingTaskId(null);
      setDropHoverCol(null);
    }
  }, [canWrite]);

  const leafTasks = useMemo(
    () => orderedTasks.filter((t) => !t.isSummary && t.status !== 'cancelled'),
    [orderedTasks]
  );

  const userMap = useMemo(() => new Map(users.map((u) => [u.id, u])), [users]);
  const milestoneMap = useMemo(() => new Map(milestones.map((m) => [m.id, m])), [milestones]);

  const heatmapStartSlot = Math.max(0, projectMeta.anchorStartSlot + slotOffset);
  const heatmap = useMemo(
    () => computeWorkloadHeatmap(leafTasks, users, calendar, heatmapStartSlot, 24),
    [leafTasks, users, calendar, heatmapStartSlot]
  );

  const totalCollisions = useMemo(
    () => heatmap.rows.reduce((acc, r) => acc + r.overloadedSlotCount, 0),
    [heatmap.rows]
  );

  const filterSet = useMemo(
    () => (kanbanFilterTaskIds ? new Set(kanbanFilterTaskIds) : null),
    [kanbanFilterTaskIds]
  );

  // Filter leaf tasks across all active criteria
  const filteredTasks = useMemo(() => {
    const kw = search.trim().toLowerCase();
    return leafTasks.filter((t) => {
      if (filterSet && !filterSet.has(t.id)) return false;
      if ((onlyCritical || highlightCriticalOnly) && !t.isCritical) return false;
      if (assigneeFilter !== 'all') {
        if (assigneeFilter === '__unassigned__' && t.assigneeId) return false;
        if (assigneeFilter !== '__unassigned__' && t.assigneeId !== assigneeFilter) return false;
      }
      if (priorityFilter !== 'all' && t.priority !== priorityFilter) return false;
      if (milestoneFilter !== 'all') {
        if (milestoneFilter === '__none__' && t.milestoneId) return false;
        if (milestoneFilter !== '__none__' && t.milestoneId !== milestoneFilter) return false;
      }
      if (kw) {
        const wbs = (wbsCodeById[t.id] ?? '').toLowerCase();
        const uName = userMap.get(t.assigneeId)?.name?.toLowerCase() ?? '';
        const blk = (t.blockedReason ?? '').toLowerCase();
        if (
          !t.title.toLowerCase().includes(kw) &&
          !wbs.includes(kw) &&
          !uName.includes(kw) &&
          !blk.includes(kw)
        ) {
          return false;
        }
      }
      return true;
    });
  }, [
    leafTasks,
    filterSet,
    onlyCritical,
    highlightCriticalOnly,
    assigneeFilter,
    priorityFilter,
    milestoneFilter,
    search,
    wbsCodeById,
    userMap,
  ]);

  // Dynamic swimlane column definitions based on `groupBy`
  const lanes: KanbanLaneDef[] = useMemo(() => {
    if (groupBy === 'status') {
      return KANBAN_STATUS_COLUMNS.map((st) => ({
        id: st,
        label: STATUS_UI_META[st].label,
        dotColor: STATUS_UI_META[st].dot,
        statusValue: st,
      }));
    }
    if (groupBy === 'priority') {
      return KANBAN_PRIORITY_COLUMNS.map((p) => ({
        id: p,
        label: PRIORITY_UI_BADGE[p].label,
        dotColor: PRIORITY_UI_BADGE[p].color,
        priorityValue: p,
      }));
    }
    return [
      ...users.map((u) => ({
        id: u.id,
        label: u.name,
        dotColor: u.avatarColor,
        avatar: { text: u.name.slice(0, 1), color: u.avatarColor },
        assigneeValue: u.id,
      })),
      {
        id: '__unassigned__',
        label: '未认领',
        dotColor: '#D97706',
        assigneeValue: '',
      },
    ];
  }, [groupBy, users]);

  // Bucket & sort cards into each lane
  const cardsByLane = useMemo(() => {
    const map = new Map<string, TaskEntity[]>();
    for (const lane of lanes) map.set(lane.id, []);

    for (const t of filteredTasks) {
      let laneId: string;
      if (groupBy === 'status') laneId = t.status;
      else if (groupBy === 'priority') laneId = t.priority;
      else laneId = t.assigneeId && map.has(t.assigneeId) ? t.assigneeId : '__unassigned__';
      const bucket = map.get(laneId);
      if (bucket) bucket.push(t);
    }

    const comparator = (a: TaskEntity, b: TaskEntity): number => {
      if (sortBy === 'priority_asc') {
        return PRIORITY_ORDER[a.priority] - PRIORITY_ORDER[b.priority] || a.endSlot - b.endSlot;
      }
      if (sortBy === 'due_asc') {
        return a.endSlot - b.endSlot || PRIORITY_ORDER[a.priority] - PRIORITY_ORDER[b.priority];
      }
      if (sortBy === 'critical_first') {
        if (a.isCritical !== b.isCritical) return a.isCritical ? -1 : 1;
        return a.endSlot - b.endSlot;
      }
      if (sortBy === 'progress_desc') {
        return b.progressPct - a.progressPct || a.endSlot - b.endSlot;
      }
      return a.kanbanSortKey === b.kanbanSortKey
        ? a.id < b.id
          ? -1
          : 1
        : a.kanbanSortKey < b.kanbanSortKey
        ? -1
        : 1;
    };

    for (const bucket of map.values()) {
      bucket.sort(comparator);
    }
    return map;
  }, [filteredTasks, lanes, groupBy, sortBy]);

  const draggingCard = draggingTaskId
    ? leafTasks.find((t) => t.id === draggingTaskId) ?? null
    : null;

  const isLaneAllowedForDrag = (lane: KanbanLaneDef): boolean => {
    if (!draggingCard) return true;
    if (groupBy === 'status' && lane.statusValue) {
      if (draggingCard.status === lane.statusValue) return true;
      return (ALLOWED_TASK_TRANSITIONS[draggingCard.status] ?? []).includes(lane.statusValue);
    }
    return true;
  };

  const handleDropToLane = (lane: KanbanLaneDef, droppedTaskId?: string) => {
    setDropHoverCol(null);
    const activeId = droppedTaskId || draggingTaskId;
    if (!activeId || !canWrite) return;
    const task = leafTasks.find((t) => t.id === activeId);
    setDraggingTaskId(null);
    if (!task) return;

    if (groupBy === 'status' && lane.statusValue) {
      const targetCol = lane.statusValue;
      if (task.status === targetCol) return;
      const allowed = ALLOWED_TASK_TRANSITIONS[task.status] ?? [];
      if (!allowed.includes(targetCol)) {
        projectStore.pushToast(
          'warning',
          `不允许将「${STATUS_UI_META[task.status].label}」直接流转至「${STATUS_UI_META[targetCol].label}」`
        );
        return;
      }
      if (targetCol === 'blocked') {
        setPendingBlockTask(task);
        return;
      }
      void projectStore.updateTaskFields(task.id, {
        status: targetCol,
        ...(targetCol === 'done' ? { progressPct: 100 } : {}),
      });
      return;
    }

    if (groupBy === 'priority' && lane.priorityValue) {
      if (task.priority === lane.priorityValue) return;
      void projectStore.updateTaskFields(task.id, { priority: lane.priorityValue });
      return;
    }

    if (groupBy === 'assignee' && lane.assigneeValue !== undefined) {
      if (task.assigneeId === lane.assigneeValue) return;
      void projectStore.updateTaskFields(task.id, { assigneeId: lane.assigneeValue });
    }
  };

  const createQuickAddCard = async (
    title: string,
    lane: KanbanLaneDef,
    blockedReason?: string
  ) => {
    if (addBusy || !canWrite) return;
    setAddBusy(true);

    const createdId = await projectStore.createTask({
      title,
      durationHalfDays: 4,
      priority:
        groupBy === 'priority' && lane.priorityValue
          ? lane.priorityValue
          : priorityFilter !== 'all'
          ? (priorityFilter as TaskPriority)
          : 'medium',
      assigneeId:
        groupBy === 'assignee'
          ? lane.assigneeValue
          : assigneeFilter !== 'all' && assigneeFilter !== '__unassigned__'
          ? assigneeFilter
          : undefined,
      milestoneId:
        milestoneFilter !== 'all' && milestoneFilter !== '__none__' ? milestoneFilter : undefined,
    });

    if (createdId && groupBy === 'status' && lane.statusValue && lane.statusValue !== 'todo') {
      const targetSt = lane.statusValue;
      if (targetSt === 'blocked') {
        await projectStore.updateTaskFields(createdId, {
          status: 'blocked',
          blockedReason: blockedReason ?? '',
        });
      } else if (targetSt === 'in_review') {
        const ok1 = await projectStore.updateTaskFields(createdId, { status: 'in_progress' });
        if (ok1) await projectStore.updateTaskFields(createdId, { status: 'in_review' });
      } else {
        await projectStore.updateTaskFields(createdId, {
          status: targetSt,
          ...(targetSt === 'done' ? { progressPct: 100 } : {}),
        });
      }
    }

    setAddBusy(false);
    if (createdId) {
      setAddDraftTitle('');
    }
  };

  const handleQuickAddCardInLane = async (lane: KanbanLaneDef) => {
    const trimmed = addDraftTitle.trim();
    if (!trimmed || addBusy || !canWrite) return;
    // Prompt for blocked reason BEFORE creating any task so cancelling leaves zero orphan 'todo' cards
    if (groupBy === 'status' && lane.statusValue === 'blocked') {
      setPendingQuickAddBlock({ title: trimmed, lane });
      return;
    }
    await createQuickAddCard(trimmed, lane);
  };

  const commitInlineCardTitle = (card: TaskEntity) => {
    if (cancelCardTitleRef.current) {
      cancelCardTitleRef.current = false;
      setEditingCardTitleId(null);
      return;
    }
    const trimmed = editingCardTitleDraft.trim();
    setEditingCardTitleId(null);
    if (trimmed && trimmed !== card.title) {
      void projectStore.updateTaskFields(card.id, { title: trimmed });
    }
  };

  // Dropdown options memoization
  const priorityFilterOptions: SelectOption[] = useMemo(
    () => [
      { value: 'all', label: '全部优先级' },
      ...KANBAN_PRIORITY_COLUMNS.map((p) => ({
        value: p,
        label: PRIORITY_UI_BADGE[p].label,
        badgeStyle: {
          bg: PRIORITY_UI_BADGE[p].bg,
          color: PRIORITY_UI_BADGE[p].color,
          border: PRIORITY_UI_BADGE[p].border,
        },
      })),
    ],
    []
  );

  const priorityCardOptions: SelectOption[] = useMemo(
    () =>
      KANBAN_PRIORITY_COLUMNS.map((p) => ({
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

  const assigneeCardOptions: SelectOption[] = useMemo(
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

  const milestoneFilterOptions: SelectOption[] = useMemo(
    () => [
      { value: 'all', label: '全部里程碑' },
      { value: '__none__', label: '未关联里程碑' },
      ...milestones.map((m) => ({
        value: m.id,
        label: m.name,
      })),
    ],
    [milestones]
  );

  const groupByOptions: SelectOption[] = [
    { value: 'status', label: '按状态分列' },
    { value: 'assignee', label: '按负责人泳道' },
    { value: 'priority', label: '按优先级泳道' },
  ];

  const sortByOptions: SelectOption[] = [
    { value: 'default', label: '看板默认序' },
    { value: 'priority_asc', label: '优先级 P0→P3' },
    { value: 'due_asc', label: '截止日最近优先' },
    { value: 'critical_first', label: '关键路径优先' },
    { value: 'progress_desc', label: '完成进度降序' },
  ];

  const hasActiveFilters =
    search.trim().length > 0 ||
    assigneeFilter !== 'all' ||
    priorityFilter !== 'all' ||
    milestoneFilter !== 'all' ||
    onlyCritical ||
    Boolean(kanbanFilterTaskIds);

  const clearAllFilters = () => {
    setSearch('');
    setAssigneeFilter('all');
    setPriorityFilter('all');
    setMilestoneFilter('all');
    setOnlyCritical(false);
    if (kanbanFilterTaskIds) projectStore.setKanbanFilterTaskIds(null);
  };

  const visibleLanes = useMemo(
    () =>
      hideEmptyCols
        ? lanes.filter((l) => (cardsByLane.get(l.id)?.length ?? 0) > 0 || addingInCol === l.id)
        : lanes,
    [lanes, hideEmptyCols, cardsByLane, addingInCol]
  );

  return (
    <div
      data-testid="kanban-view"
      className="flex h-full w-full flex-col overflow-hidden bg-slate-50/70"
    >
      {/* Top Collapsible Team Member Half-Day Slot Workload Heatmap Strip */}
      <div className="shrink-0 border-b border-slate-200 bg-white">
        <div className="flex min-h-10 flex-wrap items-center justify-between gap-2 px-3 py-1.5 text-xs sm:px-4">
          <div className="flex flex-wrap items-center gap-2">
            <button
              type="button"
              onClick={() => setHeatmapOpen((v) => !v)}
              className="inline-flex items-center gap-1.5 font-semibold text-slate-800 hover:text-blue-600"
            >
              <Activity className="h-4 w-4 text-blue-600" />
              <span className="hidden sm:inline">团队成员半天槽并行负载热力条</span>
              <span className="sm:hidden">成员负载热力条</span>
              {heatmapOpen ? (
                <ChevronUp className="h-3.5 w-3.5 text-slate-400" />
              ) : (
                <ChevronDown className="h-3.5 w-3.5 text-slate-400" />
              )}
            </button>

            {totalCollisions > 0 ? (
              <span className="rounded-full border border-red-200 bg-red-50 px-2 py-0.5 text-[11px] font-semibold text-red-700 tabular-nums">
                {totalCollisions} 处撞期过载
              </span>
            ) : (
              <span className="rounded-full bg-emerald-50 px-2 py-0.5 text-[11px] font-medium text-emerald-700">
                全员负载均衡
              </span>
            )}

            {kanbanFilterTaskIds && (
              <button
                type="button"
                onClick={() => projectStore.setKanbanFilterTaskIds(null)}
                className="inline-flex items-center gap-1 rounded-full bg-blue-600 px-2.5 py-0.5 text-[11px] font-medium text-white hover:bg-blue-700"
              >
                <FilterX className="h-3 w-3" />
                清除撞期过滤 ({kanbanFilterTaskIds.length})
              </button>
            )}
          </div>

          <div className="flex items-center gap-3 text-[11px] text-slate-500">
            <div className="hidden items-center gap-2.5 lg:flex">
              <span className="inline-flex items-center gap-1">
                <span className="h-2.5 w-2.5 rounded-xs border border-slate-200 bg-slate-50" />
                空闲 0%
              </span>
              <span className="inline-flex items-center gap-1">
                <span className="h-2.5 w-2.5 rounded-xs bg-emerald-500" />
                饱和 100%
              </span>
              <span className="inline-flex items-center gap-1 font-medium text-red-600">
                <span className="h-2.5 w-2.5 rounded-xs bg-red-500" />
                撞期过载 ≥200% (点击过滤)
              </span>
            </div>

            <div className="flex items-center gap-1">
              <button
                type="button"
                onClick={() => setSlotOffset((v) => v - 10)}
                className="rounded border border-slate-200 p-1 hover:bg-slate-100"
                title="向前平移 5 个工作日"
              >
                <ChevronLeft className="h-3.5 w-3.5" />
              </button>
              <button
                type="button"
                onClick={() => setSlotOffset(0)}
                className="rounded border border-slate-200 px-2 py-0.5 text-[11px] hover:bg-slate-100"
              >
                起点
              </button>
              <button
                type="button"
                onClick={() => setSlotOffset((v) => v + 10)}
                className="rounded border border-slate-200 p-1 hover:bg-slate-100"
                title="向后平移 5 个工作日"
              >
                <ChevronRight className="h-3.5 w-3.5" />
              </button>
            </div>
          </div>
        </div>

        {heatmapOpen && (
          <div className="overflow-x-auto border-t border-slate-100 px-4 py-2">
            <div className="min-w-[760px]">
              <div className="mb-1 grid grid-cols-[148px_repeat(24,minmax(22px,1fr))] items-center gap-1 text-[10px] text-slate-400 tabular-nums">
                <div className="font-medium text-slate-500">成员（点击筛选看板）</div>
                {heatmap.workingSlots.map((slot, idx) => (
                  <div key={slot} className="truncate text-center">
                    {idx % 2 === 0 ? formatSlotShort(slot, false).slice(3) : '下午'}
                  </div>
                ))}
              </div>

              <div className="space-y-1">
                {heatmap.rows.map((row) => {
                  const isFilteredMember = assigneeFilter === row.user.id;
                  return (
                    <div
                      key={row.user.id}
                      className="grid grid-cols-[148px_repeat(24,minmax(22px,1fr))] items-center gap-1"
                    >
                      <button
                        type="button"
                        onClick={() =>
                          setAssigneeFilter((prev) =>
                            prev === row.user.id ? 'all' : row.user.id
                          )
                        }
                        title={
                          isFilteredMember
                            ? '点击取消按该成员筛选'
                            : `点击只看「${row.user.name}」的看板卡片`
                        }
                        className={`flex items-center justify-between rounded-md px-1.5 py-0.5 text-left text-xs transition ${
                          isFilteredMember
                            ? 'bg-blue-50 font-semibold text-blue-700 ring-1 ring-blue-300'
                            : 'hover:bg-slate-100'
                        }`}
                      >
                        <div className="flex min-w-0 items-center gap-1.5 truncate">
                          <span
                            style={{ backgroundColor: row.user.avatarColor }}
                            className="flex h-4 w-4 shrink-0 items-center justify-center rounded-full text-[9px] font-bold text-white"
                          >
                            {row.user.name.slice(0, 1)}
                          </span>
                          <span className="truncate">{row.user.name}</span>
                        </div>
                        {row.overloadedSlotCount > 0 && (
                          <span className="ml-1 shrink-0 rounded bg-red-100 px-1 text-[10px] font-bold text-red-700 tabular-nums">
                            {row.peakLoadPct}%
                          </span>
                        )}
                      </button>

                      {row.slotLoads.map((load, sIdx) => {
                        const taskIdsHere = row.slotTaskIds[sIdx];
                        const slotVal = heatmap.workingSlots[sIdx];
                        let cellCls = 'bg-slate-100/80 text-transparent';
                        if (load >= 200) {
                          cellCls =
                            'bg-red-500 text-white font-bold cursor-pointer ring-1 ring-red-600 hover:bg-red-600';
                        } else if (load > 100) {
                          cellCls =
                            'bg-amber-400 text-amber-950 font-semibold cursor-pointer hover:bg-amber-500';
                        } else if (load > 0) {
                          cellCls = 'bg-emerald-500/85 text-white';
                        }

                        return (
                          <button
                            key={slotVal}
                            type="button"
                            onClick={() => {
                              if (taskIdsHere.length > 0) {
                                projectStore.setKanbanFilterTaskIds(taskIdsHere);
                              }
                            }}
                            title={`${row.user.name} · ${formatSlotShort(slotVal, true)} · 并行负载 ${load}% (${taskIdsHere.length} 项任务)`}
                            className={`h-5 rounded-xs text-[9px] transition tabular-nums ${cellCls}`}
                          >
                            {load >= 200 ? `${taskIdsHere.length}` : ''}
                          </button>
                        );
                      })}
                    </div>
                  );
                })}
              </div>
            </div>
          </div>
        )}
      </div>

      {/* Kanban Multi-Dimensional Filter, Sort, Swimlane & Layout Toolbar */}
      <div
        data-testid="kanban-toolbar"
        className="flex min-h-11 shrink-0 flex-wrap items-center justify-between gap-2 border-b border-slate-200 bg-slate-50/95 px-3 py-1.5 text-xs sm:px-4"
      >
        <div className="flex w-full flex-wrap items-center gap-1.5 sm:gap-2 xl:w-auto xl:flex-1">
          {/* Search */}
          <div className="relative min-w-[160px] flex-1 sm:w-48 sm:flex-none">
            <Search className="pointer-events-none absolute top-1/2 left-2.5 h-3.5 w-3.5 -translate-y-1/2 text-slate-400" />
            <input
              type="text"
              data-testid="kanban-search-input"
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              placeholder="搜索任务、WBS 或阻塞原因..."
              className="w-full rounded-lg border border-slate-200 bg-white py-1.5 pr-7 pl-8 text-xs text-slate-800 outline-none focus:border-blue-500 focus:ring-2 focus:ring-blue-500/15"
            />
            {search && (
              <button
                type="button"
                aria-label="清空看板搜索"
                onClick={() => setSearch('')}
                className="absolute top-1/2 right-2 -translate-y-1/2 rounded-full p-0.5 text-slate-400 hover:bg-slate-200 hover:text-slate-700"
              >
                <X className="h-3 w-3" />
              </button>
            )}
          </div>

          {/* Member Quick Avatar Chips */}
          <div className="flex items-center gap-1 rounded-lg border border-slate-200 bg-white px-1.5 py-1">
            <button
              type="button"
              onClick={() => setAssigneeFilter('all')}
              className={`rounded-md px-1.5 py-0.5 text-[11px] font-semibold transition ${
                assigneeFilter === 'all'
                  ? 'bg-slate-900 text-white'
                  : 'text-slate-500 hover:bg-slate-100 hover:text-slate-800'
              }`}
            >
              全员
            </button>
            {users.slice(0, 6).map((u) => {
              const active = assigneeFilter === u.id;
              return (
                <button
                  key={u.id}
                  type="button"
                  data-testid={`kanban-avatar-filter-${u.id}`}
                  onClick={() => setAssigneeFilter((prev) => (prev === u.id ? 'all' : u.id))}
                  title={`筛选负责人：${u.name}`}
                  style={{ backgroundColor: u.avatarColor }}
                  className={`flex h-6 w-6 items-center justify-center rounded-full text-[10px] font-bold text-white transition ${
                    active
                      ? 'scale-105 ring-2 ring-blue-600 ring-offset-1'
                      : 'opacity-80 hover:opacity-100'
                  }`}
                >
                  {u.name.slice(0, 1)}
                </button>
              );
            })}
            <button
              type="button"
              onClick={() =>
                setAssigneeFilter((prev) => (prev === '__unassigned__' ? 'all' : '__unassigned__'))
              }
              className={`rounded-md px-1.5 py-0.5 text-[10px] font-semibold transition ${
                assigneeFilter === '__unassigned__'
                  ? 'bg-amber-100 text-amber-800 ring-1 ring-amber-300'
                  : 'text-slate-500 hover:bg-slate-100'
              }`}
            >
              未认领
            </button>
          </div>

          <SelectDropdown
            value={priorityFilter}
            onChange={setPriorityFilter}
            options={priorityFilterOptions}
            size="sm"
            minMenuWidth={132}
            aria-label="按优先级筛选看板"
          />

          {milestones.length > 0 && (
            <SelectDropdown
              value={milestoneFilter}
              onChange={setMilestoneFilter}
              options={milestoneFilterOptions}
              size="sm"
              searchable
              minMenuWidth={172}
              aria-label="按里程碑筛选看板"
            />
          )}

          <button
            type="button"
            data-testid="kanban-critical-filter-btn"
            onClick={() => setOnlyCritical((v) => !v)}
            className={`inline-flex shrink-0 items-center gap-1 rounded-lg border px-2 py-1.5 text-xs font-semibold whitespace-nowrap transition ${
              onlyCritical
                ? 'border-red-300 bg-red-50 text-red-700'
                : 'border-slate-200 bg-white text-slate-600 hover:bg-slate-100'
            }`}
          >
            <Flame className="h-3.5 w-3.5 shrink-0 text-red-500" />
            <span>仅关键路径</span>
          </button>
        </div>

        <div className="flex w-full flex-wrap items-center gap-1.5 sm:gap-2 xl:w-auto xl:shrink-0">
          <SelectDropdown
            value={groupBy}
            onChange={(v) => {
              setGroupBy(v as KanbanGroupBy);
              setCollapsedCols({});
              setAddingInCol(null);
            }}
            options={groupByOptions}
            size="sm"
            minMenuWidth={142}
            leadingIcon={<Columns3 className="h-3.5 w-3.5 text-blue-600" />}
            aria-label="看板泳道分组方式"
            data-testid="kanban-groupby-select"
          />

          <SelectDropdown
            value={sortBy}
            onChange={(v) => setSortBy(v as KanbanSortBy)}
            options={sortByOptions}
            size="sm"
            minMenuWidth={142}
            leadingIcon={<ArrowUpDown className="h-3.5 w-3.5 text-slate-400" />}
            aria-label="看板卡片排序方式"
            data-testid="kanban-sortby-select"
          />

          <button
            type="button"
            data-testid="kanban-hide-empty-btn"
            onClick={() => setHideEmptyCols((v) => !v)}
            className={`inline-flex shrink-0 items-center gap-1 rounded-lg border px-2 py-1.5 text-xs font-medium whitespace-nowrap transition ${
              hideEmptyCols
                ? 'border-blue-400 bg-blue-50 text-blue-700'
                : 'border-slate-200 bg-white text-slate-600 hover:bg-slate-100'
            }`}
            title="一键隐藏当前卡片数为 0 的空列，聚焦有效列"
          >
            <EyeOff className="h-3.5 w-3.5" />
            <span>隐藏空列</span>
          </button>
        </div>
      </div>

      {/* Active Filter Status Bar */}
      {hasActiveFilters && (
        <div
          data-testid="kanban-active-filter-bar"
          className="flex flex-wrap items-center justify-between gap-2 border-b border-blue-100 bg-blue-50/50 px-4 py-1.5 text-[11px]"
        >
          <span className="font-semibold text-slate-600">
            看板当前显示 <span className="font-mono text-blue-700">{filteredTasks.length}</span> /{' '}
            {leafTasks.length} 张任务卡片
          </span>
          <button
            type="button"
            onClick={clearAllFilters}
            className="rounded-md px-2 py-0.5 font-semibold text-blue-700 hover:bg-white"
          >
            清空全部看板筛选
          </button>
        </div>
      )}

      {/* Agile Swimlane Columns Board */}
      <div className="flex flex-1 gap-3.5 overflow-x-auto p-3 sm:p-4">
        {visibleLanes.map((lane) => {
          const cards = cardsByLane.get(lane.id) ?? [];
          const isOver = dropHoverCol === lane.id;
          const isCollapsed = Boolean(collapsedCols[lane.id]);
          const allowedDrop = isLaneAllowedForDrag(lane);
          const isSameLane =
            draggingCard !== null &&
            ((groupBy === 'status' && draggingCard.status === lane.statusValue) ||
              (groupBy === 'priority' && draggingCard.priority === lane.priorityValue) ||
              (groupBy === 'assignee' &&
                (draggingCard.assigneeId || '') === (lane.assigneeValue ?? '')));
          const showDragHint = draggingCard !== null && !isSameLane;

          if (isCollapsed) {
            return (
              <button
                key={lane.id}
                type="button"
                onClick={() =>
                  setCollapsedCols((prev) => ({ ...prev, [lane.id]: false }))
                }
                title={`点击展开「${lane.label}」列 (${cards.length})`}
                className="flex h-full w-11 shrink-0 flex-col items-center gap-3 rounded-2xl border border-slate-200 bg-slate-100/80 py-3 text-slate-600 transition hover:border-blue-300 hover:bg-blue-50/50 hover:text-blue-700"
              >
                <span
                  style={{ backgroundColor: lane.dotColor }}
                  className="h-2.5 w-2.5 shrink-0 rounded-full"
                />
                <span className="rounded-full bg-white px-1.5 py-0.5 font-mono text-[10px] font-bold text-slate-600 shadow-2xs">
                  {cards.length}
                </span>
                <span
                  style={{ writingMode: 'vertical-rl' }}
                  className="text-xs font-bold tracking-wider"
                >
                  {lane.label}
                </span>
              </button>
            );
          }

          return (
            <div
              key={lane.id}
              data-kanban-lane={lane.id}
              onDragOver={(e) => {
                if (!canWrite || !allowedDrop) return;
                e.preventDefault();
                if (dropHoverCol !== lane.id) setDropHoverCol(lane.id);
              }}
              onDragLeave={(e) => {
                if (
                  dropHoverCol === lane.id &&
                  !e.currentTarget.contains(e.relatedTarget as Node | null)
                ) {
                  setDropHoverCol(null);
                }
              }}
              onDrop={(e) => {
                e.preventDefault();
                const dtId = e.dataTransfer?.getData('text/plain') || undefined;
                handleDropToLane(lane, dtId);
              }}
              className={`flex h-full w-76 shrink-0 flex-col rounded-2xl border bg-slate-100/75 transition ${
                isOver
                  ? 'border-blue-500 bg-blue-50/60 ring-2 ring-blue-500/20'
                  : showDragHint && allowedDrop
                  ? 'border-dashed border-blue-300 bg-blue-50/20'
                  : showDragHint && !allowedDrop
                  ? 'border-slate-200/70 opacity-50'
                  : 'border-slate-200/90'
              }`}
            >
              {/* Column Header with Count, Quick Add (+), and Collapse */}
              <div className="flex items-center justify-between gap-2 px-3 py-2.5">
                <div className="flex min-w-0 items-center gap-2">
                  {lane.avatar ? (
                    <span
                      style={{ backgroundColor: lane.avatar.color }}
                      className="flex h-5 w-5 shrink-0 items-center justify-center rounded-full text-[10px] font-bold text-white"
                    >
                      {lane.avatar.text}
                    </span>
                  ) : (
                    <span
                      style={{ backgroundColor: lane.dotColor }}
                      className="h-2.5 w-2.5 shrink-0 rounded-full"
                    />
                  )}
                  <span className="truncate text-xs font-bold text-slate-800">{lane.label}</span>
                  <span className="shrink-0 rounded-full bg-white px-2 py-0.5 text-[11px] font-semibold text-slate-600 shadow-2xs tabular-nums">
                    {cards.length}
                  </span>
                </div>

                <div className="flex shrink-0 items-center gap-0.5">
                  {canWrite && (
                    <button
                      type="button"
                      data-testid={`kanban-col-add-${lane.id}`}
                      onClick={() => {
                        setAddingInCol(lane.id);
                        setAddDraftTitle('');
                      }}
                      title={`在「${lane.label}」中快速新增任务卡片`}
                      className="rounded-md p-1 text-slate-400 hover:bg-white hover:text-blue-600"
                    >
                      <Plus className="h-3.5 w-3.5" />
                    </button>
                  )}
                  <button
                    type="button"
                    onClick={() =>
                      setCollapsedCols((prev) => ({ ...prev, [lane.id]: true }))
                    }
                    title={`折叠「${lane.label}」列`}
                    className="rounded-md p-1 text-slate-400 hover:bg-white hover:text-slate-700"
                  >
                    <ChevronLeft className="h-3.5 w-3.5" />
                  </button>
                </div>
              </div>

              {/* Cards List */}
              <div className="flex-1 space-y-2.5 overflow-y-auto px-2.5 pb-2.5">
                {cards.map((card) => {
                  const prio = PRIORITY_UI_BADGE[card.priority];
                  const user = userMap.get(card.assigneeId);
                  const mls = card.milestoneId ? milestoneMap.get(card.milestoneId) : undefined;
                  const stMeta = STATUS_UI_META[card.status];
                  const allowedNextStatuses = [
                    card.status,
                    ...(ALLOWED_TASK_TRANSITIONS[card.status] ?? []).filter(
                      (st) => st !== card.status
                    ),
                  ] as TaskStatus[];
                  const statusOpts: SelectOption[] = allowedNextStatuses.map((st) => ({
                    value: st,
                    label: STATUS_UI_META[st].label,
                    dotColor: STATUS_UI_META[st].dot,
                    badgeStyle: {
                      bg: STATUS_UI_META[st].bg,
                      color: STATUS_UI_META[st].color,
                    },
                  }));

                  const quickAdvanceTarget: { status: TaskStatus; label: string } | null =
                    card.status === 'todo' || card.status === 'backlog'
                      ? { status: 'in_progress', label: '开始' }
                      : card.status === 'in_progress'
                      ? { status: 'in_review', label: '提测' }
                      : card.status === 'in_review'
                      ? { status: 'done', label: '完成' }
                      : null;

                  const isEditingTitle = editingCardTitleId === card.id;
                  const isEditingProg = editingProgressCardId === card.id;

                  return (
                    <div
                      key={card.id}
                      data-kanban-card={card.id}
                      draggable={canWrite && !isEditingTitle}
                      onDragStart={(e) => {
                        setDraggingTaskId(card.id);
                        e.dataTransfer.setData('text/plain', card.id);
                        e.dataTransfer.effectAllowed = 'move';
                      }}
                      onDragEnd={() => {
                        setDraggingTaskId(null);
                        setDropHoverCol(null);
                      }}
                      onClick={() => projectStore.openTaskDrawer(card.id)}
                      className={`group cursor-pointer rounded-xl border bg-white p-3 shadow-2xs transition hover:border-blue-300 hover:shadow-sm ${
                        card.isCritical ? 'border-red-200' : 'border-slate-200/90'
                      }`}
                    >
                      {/* Card Top Row: WBS + Inline Priority Dropdown + Critical Badge + Open Drawer */}
                      <div className="mb-1.5 flex items-center justify-between gap-1.5">
                        <div className="flex items-center gap-1.5">
                          <span className="font-mono text-[10px] font-semibold text-slate-400">
                            #{wbsCodeById[card.id] ?? '1'}
                          </span>

                          {card.itemType && card.itemType !== 'task' && (
                            <span
                              style={{
                                backgroundColor:
                                  ITEM_TYPE_UI_META[card.itemType as TaskItemType]?.bg ?? '#EEF2FF',
                                color:
                                  ITEM_TYPE_UI_META[card.itemType as TaskItemType]?.color ?? '#4F46E5',
                              }}
                              className="rounded px-1.5 py-0.2 text-[10px] font-semibold"
                            >
                              {ITEM_TYPE_UI_META[card.itemType as TaskItemType]?.label ?? card.itemType}
                            </span>
                          )}

                          {canWrite ? (
                            <SelectDropdown
                              value={card.priority}
                              options={priorityCardOptions}
                              variant="badge"
                              size="xs"
                              stopPropagation
                              minMenuWidth={124}
                              aria-label={`修改${card.title}优先级`}
                              onChange={(nextPrio) =>
                                void projectStore.updateTaskFields(card.id, {
                                  priority: nextPrio as TaskPriority,
                                })
                              }
                            />
                          ) : (
                            <span
                              style={{
                                backgroundColor: prio.bg,
                                color: prio.color,
                                borderColor: prio.border,
                              }}
                              className="rounded border px-1.5 py-0.2 text-[10px] font-bold"
                            >
                              {prio.short}
                            </span>
                          )}
                        </div>

                        <div className="flex items-center gap-1">
                          {card.isCritical && (
                            <span className="inline-flex items-center gap-0.5 rounded bg-red-50 px-1.5 py-0.5 text-[10px] font-semibold text-red-700">
                              <Flame className="h-3 w-3" />
                              关键
                            </span>
                          )}
                          {canWrite && !isEditingTitle && (
                            <button
                              type="button"
                              onClick={(ev) => {
                                ev.stopPropagation();
                                cancelCardTitleRef.current = false;
                                setEditingCardTitleId(card.id);
                                setEditingCardTitleDraft(card.title);
                              }}
                              title="重命名任务卡片"
                              aria-label={`重命名${card.title}`}
                              className="hidden rounded p-0.5 text-slate-400 hover:bg-blue-50 hover:text-blue-600 group-hover:inline-flex"
                            >
                              <Pencil className="h-3 w-3" />
                            </button>
                          )}
                          <button
                            type="button"
                            onClick={(ev) => {
                              ev.stopPropagation();
                              projectStore.openTaskDrawer(card.id);
                            }}
                            title="打开任务详情抽屉"
                            className="hidden rounded p-0.5 text-slate-400 hover:bg-blue-50 hover:text-blue-600 group-hover:inline-flex"
                          >
                            <PanelRightOpen className="h-3.5 w-3.5" />
                          </button>
                        </div>
                      </div>

                      {/* Card Title (Inline rename via explicit hover pencil button) */}
                      {isEditingTitle ? (
                        <input
                          type="text"
                          autoFocus
                          maxLength={200}
                          value={editingCardTitleDraft}
                          onClick={(ev) => ev.stopPropagation()}
                          onChange={(e) => setEditingCardTitleDraft(e.target.value)}
                          onBlur={() => commitInlineCardTitle(card)}
                          onKeyDown={(e) => {
                            e.stopPropagation();
                            if (e.key === 'Enter') {
                              e.preventDefault();
                              commitInlineCardTitle(card);
                            } else if (e.key === 'Escape') {
                              e.preventDefault();
                              cancelCardTitleRef.current = true;
                              setEditingCardTitleId(null);
                            }
                          }}
                          className="w-full rounded-md border border-blue-500 bg-white px-2 py-1 text-xs font-semibold text-slate-900 outline-none ring-2 ring-blue-500/15"
                        />
                      ) : (
                        <div
                          title={card.title}
                          className={`text-xs leading-snug font-semibold ${
                            card.status === 'done'
                              ? 'text-slate-400 line-through'
                              : 'text-slate-900'
                          }`}
                        >
                          {card.title}
                        </div>
                      )}

                      {/* Optional Milestone Tag */}
                      {mls && (
                        <div className="mt-1.5">
                          <span className="inline-flex max-w-full items-center truncate rounded bg-indigo-50 px-1.5 py-0.5 text-[10px] font-medium text-indigo-700">
                            🏁 {mls.name}
                          </span>
                        </div>
                      )}

                      {/* Blocked Reason Alert */}
                      {card.status === 'blocked' && card.blockedReason && (
                        <div className="mt-2 flex items-start gap-1 rounded-lg border border-red-200 bg-red-50/80 px-2 py-1 text-[10px] leading-snug font-medium text-red-700">
                          <AlertOctagon className="mt-0.5 h-3 w-3 shrink-0 text-red-600" />
                          <span className="line-clamp-2 break-words">{card.blockedReason}</span>
                        </div>
                      )}

                      {/* Inline Status Switcher + Quick Advance (Touch-friendly & works in Assignee/Priority lanes!) */}
                      <div className="mt-2.5 flex items-center justify-between gap-1.5">
                        {canWrite ? (
                          <SelectDropdown
                            value={card.status}
                            options={statusOpts}
                            variant="badge"
                            size="xs"
                            stopPropagation
                            minMenuWidth={132}
                            aria-label={`流转${card.title}状态`}
                            onChange={(nextVal) => {
                              const nextSt = nextVal as TaskStatus;
                              if (nextSt === card.status) return;
                              if (nextSt === 'blocked') {
                                setPendingBlockTask(card);
                                return;
                              }
                              void projectStore.updateTaskFields(card.id, {
                                status: nextSt,
                                ...(nextSt === 'done' ? { progressPct: 100 } : {}),
                              });
                            }}
                          />
                        ) : (
                          <span
                            style={{ backgroundColor: stMeta.bg, color: stMeta.color }}
                            className="inline-flex items-center gap-1 rounded-full px-2 py-0.5 text-[10px] font-semibold"
                          >
                            <span
                              style={{ backgroundColor: stMeta.dot }}
                              className="h-1.5 w-1.5 rounded-full"
                            />
                            {stMeta.label}
                          </span>
                        )}

                        {canWrite && quickAdvanceTarget && (
                          <button
                            type="button"
                            onClick={(ev) => {
                              ev.stopPropagation();
                              void projectStore.updateTaskFields(card.id, {
                                status: quickAdvanceTarget.status,
                                ...(quickAdvanceTarget.status === 'done'
                                  ? { progressPct: 100 }
                                  : {}),
                              });
                            }}
                            title={`一键流转至「${STATUS_UI_META[quickAdvanceTarget.status].label}」`}
                            className="inline-flex items-center gap-0.5 rounded-md border border-blue-200 bg-blue-50/70 px-1.5 py-0.5 text-[10px] font-semibold text-blue-700 opacity-90 transition hover:bg-blue-100 sm:opacity-0 sm:group-hover:opacity-100"
                          >
                            <span>{quickAdvanceTarget.label}</span>
                            <ArrowRight className="h-2.5 w-2.5" />
                          </button>
                        )}
                      </div>

                      {/* Footer: Due Date + Deliverables + Inline Assignee Selector */}
                      <div className="mt-2.5 flex items-center justify-between gap-1.5 border-t border-slate-100 pt-2 text-[11px] text-slate-500">
                        <span className="shrink-0 font-mono text-[10px] tabular-nums">
                          截止 {formatEndSlotInclusive(card.endSlot, card.startSlot)}
                        </span>

                        <div className="flex min-w-0 items-center gap-1.5">
                          {card.deliverableUrls.length > 0 && (
                            <span className="inline-flex shrink-0 items-center gap-0.5 text-[10px] text-blue-600">
                              <Link2 className="h-3 w-3" />
                              {card.deliverableUrls.length}
                            </span>
                          )}

                          {(card.collaborators?.length ?? 0) > 0 && (
                            <div
                              className="flex shrink-0 items-center -space-x-1"
                              title={`协作者: ${card.collaborators
                                .map((c) => userMap.get(c.userId)?.name ?? c.userId)
                                .join('、')}`}
                            >
                              {card.collaborators.slice(0, 2).map((c) => {
                                const cu = userMap.get(c.userId);
                                const cname = cu?.name ?? '?';
                                return (
                                  <span
                                    key={c.userId}
                                    style={{ backgroundColor: cu?.avatarColor ?? '#64748B' }}
                                    className="flex h-4.5 w-4.5 items-center justify-center rounded-full border border-white text-[9px] font-bold text-white"
                                  >
                                    {cname.slice(0, 1)}
                                  </span>
                                );
                              })}
                              {card.collaborators.length > 2 && (
                                <span className="flex h-4.5 min-w-4.5 items-center justify-center rounded-full border border-white bg-slate-200 px-0.5 text-[9px] font-bold text-slate-600">
                                  +{card.collaborators.length - 2}
                                </span>
                              )}
                            </div>
                          )}

                          {canWrite ? (
                            <SelectDropdown
                              value={card.assigneeId}
                              options={assigneeCardOptions}
                              variant="cell"
                              size="xs"
                              searchable
                              align="right"
                              stopPropagation
                              minMenuWidth={164}
                              placeholder="未认领"
                              aria-label={`修改${card.title}负责人`}
                              onChange={(nextUid) =>
                                void projectStore.updateTaskFields(card.id, {
                                  assigneeId: nextUid,
                                })
                              }
                            />
                          ) : user ? (
                            <span
                              style={{ backgroundColor: user.avatarColor }}
                              title={user.name}
                              className="flex h-5 w-5 items-center justify-center rounded-full text-[10px] font-bold text-white"
                            >
                              {user.name.slice(0, 1)}
                            </span>
                          ) : null}
                        </div>
                      </div>

                      {/* Click-to-Adjust Progress Bar */}
                      <div
                        data-kanban-progress={card.id}
                        onClick={(ev) => {
                          if (!canWrite) return;
                          ev.stopPropagation();
                          setEditingProgressCardId((prev) => (prev === card.id ? null : card.id));
                        }}
                        title={canWrite ? '点击快捷调整进度百分比' : undefined}
                        className="mt-2"
                      >
                        <div className="flex items-center gap-2">
                          <div className="h-1.5 flex-1 overflow-hidden rounded-full bg-slate-100">
                            <div
                              style={{ width: `${card.progressPct}%` }}
                              className={`h-full rounded-full transition-all ${
                                card.status === 'done'
                                  ? 'bg-emerald-500'
                                  : card.isCritical
                                  ? 'bg-red-500'
                                  : 'bg-blue-600'
                              }`}
                            />
                          </div>
                          <span className="font-mono text-[10px] text-slate-400 tabular-nums">
                            {card.progressPct}%
                          </span>
                        </div>

                        {canWrite && isEditingProg && (
                          <div
                            onClick={(ev) => ev.stopPropagation()}
                            className="mt-1.5 flex items-center justify-between gap-1"
                          >
                            {[0, 25, 50, 75, 100].map((v) => (
                              <button
                                key={v}
                                type="button"
                                onClick={() => {
                                  void projectStore.updateTaskFields(card.id, { progressPct: v });
                                  setEditingProgressCardId(null);
                                }}
                                className={`flex-1 rounded border py-0.5 font-mono text-[10px] font-semibold transition ${
                                  card.progressPct === v
                                    ? 'border-blue-500 bg-blue-50 text-blue-700'
                                    : 'border-slate-200 bg-slate-50 text-slate-600 hover:bg-white'
                                }`}
                              >
                                {v}%
                              </button>
                            ))}
                          </div>
                        )}
                      </div>
                    </div>
                  );
                })}

                {cards.length === 0 && addingInCol !== lane.id && (
                  <div className="rounded-xl border border-dashed border-slate-200 py-8 text-center text-[11px] text-slate-400">
                    {groupBy === 'status'
                      ? '拖拽卡片至此列流转状态'
                      : groupBy === 'assignee'
                      ? '拖拽卡片至此列指派成员'
                      : '拖拽卡片至此列修改优先级'}
                  </div>
                )}

                {/* Inline Quick-Add Card Composer */}
                {canWrite && addingInCol === lane.id && (
                  <div className="space-y-2 rounded-xl border border-blue-400 bg-white p-2.5 shadow-sm ring-2 ring-blue-500/15">
                    <input
                      type="text"
                      autoFocus
                      disabled={addBusy}
                      value={addDraftTitle}
                      onChange={(e) => setAddDraftTitle(e.target.value)}
                      onKeyDown={(e) => {
                        if (e.key === 'Enter') {
                          e.preventDefault();
                          void handleQuickAddCardInLane(lane);
                        } else if (e.key === 'Escape') {
                          setAddingInCol(null);
                          setAddDraftTitle('');
                        }
                      }}
                      placeholder={`在「${lane.label}」新建任务，按 Enter 添加...`}
                      className="w-full rounded-md bg-transparent text-xs font-medium text-slate-900 outline-none"
                    />
                    <div className="flex items-center justify-end gap-1.5">
                      <button
                        type="button"
                        onClick={() => {
                          setAddingInCol(null);
                          setAddDraftTitle('');
                        }}
                        className="rounded-md px-2 py-1 text-[11px] font-medium text-slate-500 hover:bg-slate-100"
                      >
                        取消
                      </button>
                      <button
                        type="button"
                        disabled={addBusy || !addDraftTitle.trim()}
                        onClick={() => void handleQuickAddCardInLane(lane)}
                        className="rounded-md bg-slate-900 px-2.5 py-1 text-[11px] font-semibold text-white hover:bg-slate-800 disabled:opacity-40"
                      >
                        {addBusy ? '添加中...' : '添加卡片'}
                      </button>
                    </div>
                  </div>
                )}
              </div>

              {/* Column Bottom Quick Add Trigger */}
              {canWrite && addingInCol !== lane.id && (
                <div className="border-t border-slate-200/70 p-2">
                  <button
                    type="button"
                    onClick={() => {
                      setAddingInCol(lane.id);
                      setAddDraftTitle('');
                    }}
                    className="flex w-full items-center justify-center gap-1 rounded-xl py-1.5 text-xs font-medium text-slate-500 transition hover:bg-white hover:text-blue-700 hover:shadow-2xs"
                  >
                    <Plus className="h-3.5 w-3.5" />
                    <span>添加任务卡片</span>
                  </button>
                </div>
              )}
            </div>
          );
        })}
      </div>

      <BlockedReasonModal
        open={pendingBlockTask !== null || pendingQuickAddBlock !== null}
        taskTitle={pendingBlockTask?.title ?? pendingQuickAddBlock?.title ?? ''}
        initialReason={pendingBlockTask?.blockedReason ?? ''}
        onConfirm={(reason) => {
          if (pendingBlockTask) {
            void projectStore.updateTaskFields(pendingBlockTask.id, {
              status: 'blocked',
              blockedReason: reason,
            });
            setPendingBlockTask(null);
            return;
          }
          if (pendingQuickAddBlock) {
            const { title, lane } = pendingQuickAddBlock;
            setPendingQuickAddBlock(null);
            void createQuickAddCard(title, lane, reason);
          }
        }}
        onClose={() => {
          setPendingBlockTask(null);
          setPendingQuickAddBlock(null);
        }}
      />
    </div>
  );
};
