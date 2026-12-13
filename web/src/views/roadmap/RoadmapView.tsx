import React, { useEffect, useMemo, useRef, useState } from 'react';
import {
  AlertTriangle,
  ArrowUpDown,
  Calendar,
  Check,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  Clock,
  Crosshair,
  Edit3,
  ExternalLink,
  Flag,
  Flame,
  LayoutGrid,
  Link2,
  Maximize2,
  Minimize2,
  Plus,
  RotateCcw,
  Search,
  ShieldCheck,
  TrendingUp,
  X,
} from 'lucide-react';
import {
  formatEndSlotInclusive,
  formatSlotShort,
  isoDateToEndOfWorkingDaySlot,
  slotToIsoDate,
} from '../../calendar/bitsetCalendar';
import { MilestoneEditorModal } from '../../overlays/EnterpriseWorkflowModals';
import { useEscapeLayer } from '../../shared/escapeStack';
import { SelectDropdown, type SelectOption } from '../../shared/SelectDropdown';
import { toSafeExternalHref } from '../../shared/security';
import { HEALTH_THEME } from '../../shared/statusTheme';
import { projectStore, useProjectStore } from '../../store/projectStore';
import {
  ALLOWED_TASK_TRANSITIONS,
  STATUS_UI_META,
  type MilestoneEntity,
  type TaskEntity,
} from '../../types/domain';

interface RoadmapViewProps {
  readOnlyPortal?: boolean;
}

type MilestoneFilterMode = 'all' | 'risk' | 'active' | 'achieved';
type MilestoneSortMode = 'target_asc' | 'risk_desc' | 'progress_desc' | 'progress_asc';
type RoadmapDisplaySection = 'both' | 'cards' | 'swimlanes';

export const RoadmapView: React.FC<RoadmapViewProps> = ({ readOnlyPortal = false }) => {
  const projectMeta = useProjectStore((s) => s.projectMeta);
  const milestones = useProjectStore((s) => s.milestones);
  const orderedTasks = useProjectStore((s) => s.orderedTasks);
  const wbsCodeById = useProjectStore((s) => s.wbsCodeById);
  const baselines = useProjectStore((s) => s.baselines);
  const riskReport = useProjectStore((s) => s.riskReport);
  const calendar = useProjectStore((s) => s.calendar);
  const todaySlot = useProjectStore((s) => s.todaySlot);
  const users = useProjectStore((s) => s.users);
  const canWrite = useProjectStore((s) => s.canWrite);

  const editable = !readOnlyPortal && canWrite;

  // View controls: search, status filter, owner filter, sort, display section, fullscreen
  const [fullscreen, setFullscreen] = useState(false);
  const [search, setSearch] = useState('');
  const [statusFilter, setStatusFilter] = useState<MilestoneFilterMode>('all');
  const [ownerFilter, setOwnerFilter] = useState<string>('all');
  const [sortMode, setSortMode] = useState<MilestoneSortMode>('target_asc');
  const [displaySection, setDisplaySection] = useState<RoadmapDisplaySection>('both');

  // Inline editing & quick interactions on milestone cards
  const [editingNameId, setEditingNameId] = useState<string | null>(null);
  const [editingNameDraft, setEditingNameDraft] = useState('');
  const [editingDateId, setEditingDateId] = useState<string | null>(null);
  const [editingDateDraft, setEditingDateDraft] = useState('');
  const [expandedTaskListIds, setExpandedTaskListIds] = useState<Record<string, boolean>>({});
  const [quickLinkMilestoneId, setQuickLinkMilestoneId] = useState<string | null>(null);
  const [quickLinkTaskId, setQuickLinkTaskId] = useState('');
  const [quickNewTaskTitle, setQuickNewTaskTitle] = useState('');
  const [quickNewTaskBusy, setQuickNewTaskBusy] = useState(false);
  const [highlightedMilestoneId, setHighlightedMilestoneId] = useState<string | null>(null);

  // Interactive phase swimlane expand/collapse
  const [expandedPhaseIds, setExpandedPhaseIds] = useState<Record<string, boolean>>({});

  // Full milestone modal (for detailed description/deliverables/delete)
  const [milestoneModal, setMilestoneModal] = useState<{
    open: boolean;
    editing: MilestoneEntity | null;
  }>({ open: false, editing: null });

  const cancelNameEditRef = useRef(false);
  const cancelDateEditRef = useRef(false);

  const userMap = useMemo(() => new Map(users.map((u) => [u.id, u])), [users]);

  // Priority 5: Fullscreen view (strictly below TaskDetailDrawer: 10)
  useEscapeLayer(fullscreen, () => setFullscreen(false), 5);
  // Priority 70: Active inline editors (milestone name, target date, quick-link drawer)
  useEscapeLayer(
    editingNameId !== null,
    () => {
      cancelNameEditRef.current = true;
      setEditingNameId(null);
    },
    70
  );
  useEscapeLayer(
    editingDateId !== null,
    () => {
      cancelDateEditRef.current = true;
      setEditingDateId(null);
    },
    70
  );
  useEscapeLayer(
    quickLinkMilestoneId !== null,
    () => {
      setQuickLinkMilestoneId(null);
      setQuickLinkTaskId('');
      setQuickNewTaskTitle('');
    },
    70
  );

  // Reset edit states whenever write permission drops
  useEffect(() => {
    if (!editable) {
      cancelNameEditRef.current = true;
      cancelDateEditRef.current = true;
      setEditingNameId(null);
      setEditingDateId(null);
      setQuickLinkMilestoneId(null);
      setQuickLinkTaskId('');
      setQuickNewTaskTitle('');
      setMilestoneModal({ open: false, editing: null });
    }
  }, [editable]);

  const activeLeaves = useMemo(
    () => orderedTasks.filter((t) => !t.isSummary && t.status !== 'cancelled'),
    [orderedTasks]
  );

  const leavesByMilestone = useMemo(() => {
    const map = new Map<string, TaskEntity[]>();
    for (const t of activeLeaves) {
      if (!t.milestoneId) continue;
      const list = map.get(t.milestoneId) ?? [];
      list.push(t);
      map.set(t.milestoneId, list);
    }
    return map;
  }, [activeLeaves]);

  const computeMilestonePct = (m: MilestoneEntity): number => {
    const linked = leavesByMilestone.get(m.id) ?? [];
    if (m.completionPct !== undefined) return m.completionPct;
    if (linked.length === 0) return m.status === 'achieved' ? 100 : 0;
    return Math.round(linked.reduce((a, t) => a + t.progressPct, 0) / linked.length);
  };

  const isMilestoneAtRisk = (m: MilestoneEntity): boolean =>
    m.status !== 'achieved' &&
    (m.predictedSlot > m.targetSlot || m.status === 'at_risk' || m.status === 'overdue');

  // Gate numbers remain deterministic by chronological targetSlot
  const chronologicalMilestones = useMemo(
    () => [...milestones].sort((a, b) => a.targetSlot - b.targetSlot),
    [milestones]
  );
  const gateIndexById = useMemo(
    () => new Map(chronologicalMilestones.map((m, idx) => [m.id, idx + 1])),
    [chronologicalMilestones]
  );

  const counts = useMemo(() => {
    let risk = 0;
    let achieved = 0;
    let active = 0;
    for (const m of milestones) {
      if (m.status === 'achieved') achieved += 1;
      else if (isMilestoneAtRisk(m)) risk += 1;
      else active += 1;
    }
    return { all: milestones.length, risk, active, achieved };
  }, [milestones]);

  const filteredMilestones = useMemo(() => {
    const kw = search.trim().toLowerCase();
    const list = chronologicalMilestones.filter((m) => {
      if (statusFilter === 'achieved' && m.status !== 'achieved') return false;
      if (statusFilter === 'risk' && !isMilestoneAtRisk(m)) return false;
      if (statusFilter === 'active' && (m.status === 'achieved' || isMilestoneAtRisk(m))) {
        return false;
      }
      if (ownerFilter !== 'all') {
        if (ownerFilter === '__unassigned__' && m.ownerId) return false;
        if (ownerFilter !== '__unassigned__' && m.ownerId !== ownerFilter) return false;
      }
      if (kw) {
        const ownerName = m.ownerId ? userMap.get(m.ownerId)?.name?.toLowerCase() ?? '' : '';
        const linked = leavesByMilestone.get(m.id) ?? [];
        const matchBase =
          m.name.toLowerCase().includes(kw) ||
          (m.description ?? '').toLowerCase().includes(kw) ||
          ownerName.includes(kw);
        const matchChild = linked.some((t) => t.title.toLowerCase().includes(kw));
        if (!matchBase && !matchChild) return false;
      }
      return true;
    });

    const sorted = [...list];
    if (sortMode === 'risk_desc') {
      sorted.sort((a, b) => {
        const sa = a.status === 'achieved' ? -9999 : a.predictedSlot - a.targetSlot;
        const sb = b.status === 'achieved' ? -9999 : b.predictedSlot - b.targetSlot;
        return sb - sa || a.targetSlot - b.targetSlot;
      });
    } else if (sortMode === 'progress_desc') {
      sorted.sort((a, b) => computeMilestonePct(b) - computeMilestonePct(a));
    } else if (sortMode === 'progress_asc') {
      sorted.sort((a, b) => computeMilestonePct(a) - computeMilestonePct(b));
    }
    return sorted;
  }, [
    chronologicalMilestones,
    statusFilter,
    ownerFilter,
    search,
    sortMode,
    userMap,
    leavesByMilestone,
  ]);

  const rootPhases = useMemo(
    () => orderedTasks.filter((t) => t.depth === 1 && t.status !== 'cancelled'),
    [orderedTasks]
  );

  // Map each root phase to its descendant leaf tasks for swimlane drill-down
  const leavesByRootPhase = useMemo(() => {
    const parentById = new Map(orderedTasks.map((t) => [t.id, t.parentTaskId]));
    const findRoot = (taskId: string): string => {
      let cur = taskId;
      let guard = 0;
      while (guard < 8) {
        const p = parentById.get(cur);
        if (!p) return cur;
        cur = p;
        guard += 1;
      }
      return cur;
    };
    const map = new Map<string, TaskEntity[]>();
    for (const t of activeLeaves) {
      const rootId = findRoot(t.id);
      const list = map.get(rootId) ?? [];
      list.push(t);
      map.set(rootId, list);
    }
    return map;
  }, [orderedTasks, activeLeaves]);

  const activeBsl = useMemo(
    () => baselines.find((b) => b.id === projectMeta.activeBaselineId) ?? baselines[0],
    [baselines, projectMeta.activeBaselineId]
  );

  const totalWorkDays = useMemo(() => {
    const slots = calendar.workingSlotsBetween(
      projectMeta.calcStartSlot,
      projectMeta.calcEndSlot
    );
    return (slots / 2).toFixed(1);
  }, [calendar, projectMeta.calcStartSlot, projectMeta.calcEndSlot]);

  const minHorizonSlot = Math.min(projectMeta.anchorStartSlot, projectMeta.calcStartSlot) - 2;
  const maxHorizonSlot = Math.max(
    minHorizonSlot + 20,
    projectMeta.calcEndSlot + 6,
    ...chronologicalMilestones.map((m) => Math.max(m.targetSlot, m.predictedSlot) + 4)
  );
  const horizonSpan = Math.max(10, maxHorizonSlot - minHorizonSlot);

  const pctPos = (slot: number) =>
    Math.max(0, Math.min(100, ((slot - minHorizonSlot) / horizonSpan) * 100));

  const healthMeta = HEALTH_THEME[projectMeta.healthStatus];

  const ownerFilterOptions: SelectOption[] = useMemo(
    () => [
      { value: 'all', label: '全部负责人' },
      { value: '__unassigned__', label: '未指定负责人' },
      ...users.map((u) => ({
        value: u.id,
        label: u.name,
        avatar: { text: u.name.slice(0, 1), color: u.avatarColor },
      })),
    ],
    [users]
  );

  const ownerEditOptions: SelectOption[] = useMemo(
    () => [
      { value: '', label: '未指派', description: '清空里程碑负责人' },
      ...users.map((u) => ({
        value: u.id,
        label: u.name,
        avatar: { text: u.name.slice(0, 1), color: u.avatarColor },
      })),
    ],
    [users]
  );

  const sortOptions: SelectOption[] = [
    { value: 'target_asc', label: '目标日期 (近→远)' },
    { value: 'risk_desc', label: '延期风险优先' },
    { value: 'progress_desc', label: '达成率 (高→低)' },
    { value: 'progress_asc', label: '达成率 (低→高)' },
  ];

  const getMilestoneCardStyle = (m: MilestoneEntity) => {
    const slip = m.predictedSlot - m.targetSlot;
    if (m.status === 'achieved') {
      return {
        badge: '已达成签收',
        badgeCls: 'bg-emerald-100 text-emerald-800 border-emerald-200',
        ringCls: 'border-emerald-200',
        dotCls: 'bg-emerald-500',
      };
    }
    if (slip > 4) {
      return {
        badge: `延期 +${(slip / 2).toFixed(1)}d`,
        badgeCls: 'bg-red-100 text-red-800 border-red-200',
        ringCls: 'border-red-200',
        dotCls: 'bg-red-500',
      };
    }
    if (m.status === 'overdue') {
      return {
        badge: '逾期未签收',
        badgeCls: 'bg-red-100 text-red-800 border-red-200',
        ringCls: 'border-red-200',
        dotCls: 'bg-red-500',
      };
    }
    if (slip > 0 || m.status === 'at_risk') {
      return {
        badge: slip > 0 ? `偏差 +${(slip / 2).toFixed(1)}d` : '临近预警',
        badgeCls: 'bg-amber-100 text-amber-800 border-amber-200',
        ringCls: 'border-amber-200',
        dotCls: 'bg-amber-500',
      };
    }
    if (slip < -1) {
      return {
        badge: `提前 ${(Math.abs(slip) / 2).toFixed(1)}d`,
        badgeCls: 'bg-emerald-50 text-emerald-700 border-emerald-200',
        ringCls: 'border-emerald-200',
        dotCls: 'bg-emerald-500',
      };
    }
    return {
      badge: '准点推进',
      badgeCls: 'bg-emerald-50 text-emerald-700 border-emerald-200',
      ringCls: 'border-slate-200',
      dotCls: 'bg-emerald-500',
    };
  };

  const commitInlineName = (m: MilestoneEntity) => {
    if (cancelNameEditRef.current) {
      cancelNameEditRef.current = false;
      setEditingNameId(null);
      return;
    }
    const trimmed = editingNameDraft.trim();
    setEditingNameId(null);
    if (trimmed && trimmed !== m.name) {
      void projectStore.updateMilestone(m.id, { name: trimmed });
    }
  };

  const commitInlineDate = (m: MilestoneEntity, isoStr: string) => {
    if (cancelDateEditRef.current) {
      cancelDateEditRef.current = false;
      setEditingDateId(null);
      return;
    }
    setEditingDateId(null);
    if (!isoStr) return;
    const nextSlot = isoDateToEndOfWorkingDaySlot(isoStr, calendar);
    if (nextSlot !== null && nextSlot !== m.targetSlot) {
      void projectStore.updateMilestone(m.id, { targetSlot: nextSlot });
    }
  };

  const shiftMilestoneDays = (m: MilestoneEntity, deltaHalfDays: number) => {
    const nextSlot = Math.max(2, m.targetSlot + deltaHalfDays);
    void projectStore.updateMilestone(m.id, { targetSlot: nextSlot });
  };

  const handleQuickToggleTaskDone = (lt: TaskEntity) => {
    if (!editable) return;
    const targetStatus = lt.status === 'done' ? 'in_progress' : 'done';
    const allowed = ALLOWED_TASK_TRANSITIONS[lt.status] ?? [];
    if (!allowed.includes(targetStatus)) {
      if (targetStatus === 'done' && lt.status === 'backlog') {
        void projectStore
          .updateTaskFields(lt.id, { status: 'todo' })
          .then((ok) => {
            if (ok) void projectStore.updateTaskFields(lt.id, { status: 'done', progressPct: 100 });
          });
        return;
      }
      projectStore.pushToast(
        'warning',
        `任务「${lt.title}」当前为「${STATUS_UI_META[lt.status].label}」，请从详情抽屉流转`
      );
      return;
    }
    void projectStore.updateTaskFields(lt.id, {
      status: targetStatus,
      ...(targetStatus === 'done' ? { progressPct: 100 } : {}),
    });
  };

  const handleQuickLinkExistingTask = async (milestoneId: string) => {
    if (!quickLinkTaskId) return;
    const ok = await projectStore.updateTaskFields(quickLinkTaskId, { milestoneId });
    if (ok) {
      setQuickLinkTaskId('');
      projectStore.pushToast('success', '已将该任务关联至此里程碑');
    }
  };

  const handleQuickCreateLinkedTask = async (milestoneId: string) => {
    const trimmed = quickNewTaskTitle.trim();
    if (!trimmed || quickNewTaskBusy) return;
    setQuickNewTaskBusy(true);
    const createdId = await projectStore.createTask({
      title: trimmed,
      milestoneId,
      durationHalfDays: 4,
    });
    setQuickNewTaskBusy(false);
    if (createdId) {
      setQuickNewTaskTitle('');
      setExpandedTaskListIds((prev) => ({ ...prev, [milestoneId]: true }));
    }
  };

  const hasActiveFilter =
    search.trim().length > 0 || statusFilter !== 'all' || ownerFilter !== 'all';

  return (
    <div
      data-testid="roadmap-view"
      className={`${
        fullscreen ? 'fixed inset-0 z-50' : 'h-full w-full'
      } flex flex-col overflow-hidden bg-slate-50/70`}
    >
      {/* Top Action & Filter Toolbar (Aligned with WBS multi-dim ergonomics, mobile responsive) */}
      {!readOnlyPortal && (
        <div
          data-testid="roadmap-toolbar"
          className="flex min-h-11 shrink-0 flex-wrap items-center justify-between gap-2 border-b border-slate-200 bg-white px-3 py-2 text-xs sm:px-4"
        >
          <div className="flex min-w-0 flex-1 flex-wrap items-center gap-1.5 sm:gap-2">
            <div className="relative min-w-[150px] flex-1 sm:w-52 sm:flex-none">
              <Search className="pointer-events-none absolute top-1/2 left-2.5 h-3.5 w-3.5 -translate-y-1/2 text-slate-400" />
              <input
                type="text"
                data-testid="roadmap-search-input"
                value={search}
                onChange={(e) => setSearch(e.target.value)}
                placeholder="搜索里程碑、负责人或任务..."
                className="w-full rounded-lg border border-slate-200 bg-slate-50/70 py-1.5 pr-7 pl-8 text-xs text-slate-800 outline-none focus:border-blue-500 focus:bg-white focus:ring-2 focus:ring-blue-500/15"
              />
              {search && (
                <button
                  type="button"
                  aria-label="清空里程碑搜索"
                  onClick={() => setSearch('')}
                  className="absolute top-1/2 right-2 -translate-y-1/2 rounded-full p-0.5 text-slate-400 hover:bg-slate-200 hover:text-slate-700"
                >
                  <X className="h-3 w-3" />
                </button>
              )}
            </div>

            {/* Quick Status Filter Pills */}
            <div className="flex flex-wrap items-center gap-1 rounded-lg border border-slate-200 bg-slate-100/80 p-0.5 text-[11px]">
              {(
                [
                  { id: 'all', label: '全部', count: counts.all, accent: 'text-slate-900' },
                  { id: 'risk', label: '预警/延期', count: counts.risk, accent: 'text-red-700' },
                  { id: 'active', label: '推进中', count: counts.active, accent: 'text-blue-700' },
                  { id: 'achieved', label: '已达成', count: counts.achieved, accent: 'text-emerald-700' },
                ] as const
              ).map((pill) => {
                const active = statusFilter === pill.id;
                return (
                  <button
                    key={pill.id}
                    type="button"
                    data-testid={`roadmap-filter-${pill.id}`}
                    onClick={() => setStatusFilter(pill.id)}
                    className={`inline-flex items-center gap-1 rounded-md px-2 py-1 font-semibold transition ${
                      active
                        ? `bg-white shadow-2xs ${pill.accent}`
                        : 'text-slate-500 hover:text-slate-800'
                    }`}
                  >
                    <span>{pill.label}</span>
                    <span className="font-mono text-[10px] opacity-75">{pill.count}</span>
                  </button>
                );
              })}
            </div>

            <SelectDropdown
              value={ownerFilter}
              onChange={setOwnerFilter}
              options={ownerFilterOptions}
              size="sm"
              searchable
              minMenuWidth={152}
              aria-label="按里程碑负责人筛选"
            />

            <SelectDropdown
              value={sortMode}
              onChange={(v) => setSortMode(v as MilestoneSortMode)}
              options={sortOptions}
              size="sm"
              minMenuWidth={152}
              leadingIcon={<ArrowUpDown className="h-3.5 w-3.5 text-slate-400" />}
              aria-label="里程碑排序方式"
            />

            {hasActiveFilter && (
              <button
                type="button"
                onClick={() => {
                  setSearch('');
                  setStatusFilter('all');
                  setOwnerFilter('all');
                }}
                className="rounded-lg px-2 py-1 text-[11px] font-semibold text-blue-600 hover:bg-blue-50"
              >
                清空筛选
              </button>
            )}
          </div>

          <div className="flex shrink-0 flex-wrap items-center gap-1.5 sm:gap-2">
            {/* Display layout switcher */}
            <div className="hidden items-center rounded-lg border border-slate-200 bg-slate-100/80 p-0.5 text-[11px] md:inline-flex">
              {(
                [
                  { id: 'both', label: '全景' },
                  { id: 'cards', label: '仅卡片' },
                  { id: 'swimlanes', label: '仅时间带' },
                ] as const
              ).map((m) => (
                <button
                  key={m.id}
                  type="button"
                  onClick={() => setDisplaySection(m.id)}
                  className={`rounded-md px-2 py-1 font-semibold transition ${
                    displaySection === m.id
                      ? 'bg-white text-slate-900 shadow-2xs'
                      : 'text-slate-500 hover:text-slate-800'
                  }`}
                >
                  {m.label}
                </button>
              ))}
            </div>

            {editable && (
              <button
                type="button"
                data-testid="roadmap-new-milestone-btn"
                onClick={() => setMilestoneModal({ open: true, editing: null })}
                className="inline-flex cursor-pointer items-center gap-1 rounded-lg bg-indigo-600 px-2.5 py-1.5 text-xs font-semibold text-white shadow-2xs hover:bg-indigo-500"
              >
                <Plus className="h-3.5 w-3.5" />
                <span>新建里程碑</span>
              </button>
            )}

            <button
              type="button"
              onClick={() => setFullscreen((v) => !v)}
              className="inline-flex cursor-pointer items-center gap-1 rounded-lg border border-slate-200 bg-white px-2.5 py-1.5 text-xs font-medium text-slate-700 hover:bg-slate-50"
              title={fullscreen ? '退出全屏汇报 (Esc)' : '全屏汇报模式'}
            >
              {fullscreen ? (
                <>
                  <Minimize2 className="h-3.5 w-3.5" />
                  <span className="hidden sm:inline">退出全屏</span>
                </>
              ) : (
                <>
                  <Maximize2 className="h-3.5 w-3.5" />
                  <span className="hidden sm:inline">全屏汇报</span>
                </>
              )}
            </button>
          </div>
        </div>
      )}

      {/* Main Scrollable Content */}
      <div className="flex-1 overflow-y-auto p-3 sm:p-5">
        {/* Full Executive Banner ONLY in Fullscreen / Portal Presentation Mode; Compact Cycle Strip in Embedded Workbench Mode */}
        {fullscreen || readOnlyPortal ? (
          <div className="mb-4 flex flex-wrap items-center justify-between gap-3 rounded-2xl border border-slate-200 bg-white p-3.5 shadow-2xs sm:mb-5 sm:p-4">
            <div className="flex min-w-0 flex-wrap items-center gap-2.5 sm:gap-3">
              <span
                className={`inline-flex shrink-0 items-center gap-2 rounded-full border px-3 py-1 text-xs font-semibold ${healthMeta.bg} ${healthMeta.border} ${healthMeta.text}`}
              >
                <span className={`h-2 w-2 rounded-full ${healthMeta.dot}`} />
                {healthMeta.label}
              </span>
              <div className="min-w-0">
                <h2 className="truncate text-sm font-bold text-slate-900 sm:text-base">
                  {projectMeta.name} · 里程碑决策路线图
                </h2>
                <p className="text-[11px] text-slate-500 sm:text-xs">
                  排期周期：{formatSlotShort(projectMeta.calcStartSlot, false)} 至{' '}
                  {formatEndSlotInclusive(projectMeta.calcEndSlot)}（共 {totalWorkDays} 个工作日）
                </p>
              </div>
            </div>

            <div className="grid w-full grid-cols-3 gap-3 border-t border-slate-100 pt-2.5 text-left tabular-nums sm:w-auto sm:gap-5 sm:border-t-0 sm:pt-0 sm:text-right">
              <div>
                <div className="text-[11px] text-slate-400">整体完工率</div>
                <div className="text-base font-bold text-slate-900">{projectMeta.progressPct}%</div>
              </div>
              <div>
                <div className="text-[11px] text-slate-400">排期健康分</div>
                <div className="text-base font-bold text-indigo-700">
                  {riskReport.healthScore}
                  <span className="text-xs font-normal text-slate-400">/100</span>
                </div>
              </div>
              <div>
                <div className="text-[11px] text-slate-400">关键路径任务</div>
                <div className="text-base font-bold text-red-600">
                  {riskReport.criticalTaskCount} 项
                </div>
              </div>
            </div>
          </div>
        ) : (
          <div className="mb-3.5 flex flex-wrap items-center justify-between gap-2 rounded-xl border border-slate-200/80 bg-white px-3.5 py-2 text-xs text-slate-600 shadow-2xs">
            <div className="flex flex-wrap items-center gap-2 tabular-nums">
              <span className="font-semibold text-slate-700">排期周期：</span>
              <span>
                {formatSlotShort(projectMeta.calcStartSlot, false)} 至{' '}
                {formatEndSlotInclusive(projectMeta.calcEndSlot)}
              </span>
              <span className="text-slate-300">·</span>
              <span>共 {totalWorkDays} 个工作日</span>
            </div>
            <div className="flex items-center gap-3 tabular-nums">
              <span>
                整体完工 <strong className="text-indigo-700">{projectMeta.progressPct}%</strong>
              </span>
              <span className="text-slate-300">·</span>
              <span>
                关键路径 <strong className="text-red-600">{riskReport.criticalTaskCount} 项</strong>
              </span>
            </div>
          </div>
        )}

        {/* Section 1: Milestone Traffic-Light Cards with Inline Editing & Task Quick-Link */}
        {(displaySection === 'both' || displaySection === 'cards') && (
          <div className="mb-5">
            <div className="mb-2.5 flex flex-wrap items-center justify-between gap-2">
              <h3 className="flex items-center gap-1.5 text-xs font-bold tracking-wide text-slate-700 uppercase">
                <Flag className="h-3.5 w-3.5 text-indigo-600" />
                阶段里程碑目标与预测达成对比 ({filteredMilestones.length}/{milestones.length})
              </h3>
              <div className="flex items-center gap-3 text-[11px] text-slate-500">
                {activeBsl && (
                  <span>
                    对照基线：<strong className="font-medium text-slate-700">{activeBsl.name}</strong>
                  </span>
                )}
                {editable && (
                  <span className="hidden text-slate-400 lg:inline">
                    提示：点击卡片标题、负责人、目标日期可就地修改
                  </span>
                )}
              </div>
            </div>

            {filteredMilestones.length === 0 ? (
              <div className="flex flex-col items-center justify-center rounded-2xl border border-dashed border-slate-200 bg-white py-12 text-center text-xs text-slate-500">
                <LayoutGrid className="mb-2 h-6 w-6 text-slate-300" />
                <div className="font-semibold text-slate-700">
                  {milestones.length === 0 ? '当前项目尚未设置阶段里程碑' : '当前筛选条件下无匹配里程碑'}
                </div>
                {hasActiveFilter ? (
                  <button
                    type="button"
                    onClick={() => {
                      setSearch('');
                      setStatusFilter('all');
                      setOwnerFilter('all');
                    }}
                    className="mt-3 rounded-lg bg-slate-900 px-3 py-1.5 text-xs font-semibold text-white hover:bg-slate-800"
                  >
                    清空筛选条件
                  </button>
                ) : editable ? (
                  <button
                    type="button"
                    onClick={() => setMilestoneModal({ open: true, editing: null })}
                    className="mt-3 inline-flex items-center gap-1 rounded-lg bg-slate-900 px-3 py-1.5 text-xs font-semibold text-white hover:bg-slate-800"
                  >
                    <Plus className="h-3.5 w-3.5" />
                    创建首个里程碑
                  </button>
                ) : null}
              </div>
            ) : (
              <div className="grid grid-cols-1 gap-3.5 md:grid-cols-2 xl:grid-cols-4">
                {filteredMilestones.map((m) => {
                  const gateIdx = gateIndexById.get(m.id) ?? 1;
                  const st = getMilestoneCardStyle(m);
                  const linkedLeaves = leavesByMilestone.get(m.id) ?? [];
                  const deliverables = [
                    ...(m.deliverableUrls ?? []),
                    ...linkedLeaves.flatMap((t) => t.deliverableUrls),
                  ];
                  const owner = m.ownerId ? userMap.get(m.ownerId) : undefined;
                  const pct = computeMilestonePct(m);
                  const isExpandedTasks = Boolean(expandedTaskListIds[m.id]);
                  const visibleLinked = isExpandedTasks ? linkedLeaves : linkedLeaves.slice(0, 3);
                  const isQuickLinking = quickLinkMilestoneId === m.id;
                  const isHighlighted = highlightedMilestoneId === m.id;

                  // Candidate unlinked or other-milestone leaf tasks for quick linking
                  const linkableOptions: SelectOption[] = isQuickLinking
                    ? activeLeaves
                        .filter((t) => t.milestoneId !== m.id)
                        .map((t) => ({
                          value: t.id,
                          label: `#${wbsCodeById[t.id] ?? '?'} ${t.title}`,
                        }))
                    : [];

                  return (
                    <div
                      key={m.id}
                      data-milestone-id={m.id}
                      className={`flex flex-col justify-between rounded-2xl border bg-white p-4 shadow-2xs transition hover:shadow-sm ${
                        isHighlighted ? 'border-blue-500 ring-2 ring-blue-500/25' : st.ringCls
                      }`}
                    >
                      <div>
                        {/* Gate badge + Status pill */}
                        <div className="mb-2 flex items-center justify-between gap-2">
                          <span className="font-mono text-[11px] font-bold text-slate-400">
                            GATE {String(gateIdx).padStart(2, '0')}
                          </span>
                          <span
                            className={`inline-flex items-center gap-1 rounded-full border px-2 py-0.5 text-[11px] font-semibold tabular-nums ${st.badgeCls}`}
                          >
                            <span className={`h-1.5 w-1.5 rounded-full ${st.dotCls}`} />
                            {st.badge}
                          </span>
                        </div>

                        {/* Inline Editable Title + Owner SelectDropdown */}
                        <div className="flex items-start justify-between gap-2">
                          {editingNameId === m.id ? (
                            <input
                              type="text"
                              autoFocus
                              maxLength={120}
                              value={editingNameDraft}
                              onChange={(e) => setEditingNameDraft(e.target.value)}
                              onBlur={() => commitInlineName(m)}
                              onKeyDown={(e) => {
                                if (e.key === 'Enter') {
                                  e.preventDefault();
                                  commitInlineName(m);
                                } else if (e.key === 'Escape') {
                                  e.preventDefault();
                                  cancelNameEditRef.current = true;
                                  setEditingNameId(null);
                                }
                              }}
                              className="min-w-0 flex-1 rounded-lg border border-blue-500 bg-white px-2 py-0.5 text-sm font-bold text-slate-900 outline-none ring-2 ring-blue-500/15"
                            />
                          ) : (
                            <h4
                              onClick={() => {
                                if (!editable) return;
                                cancelNameEditRef.current = false;
                                setEditingNameId(m.id);
                                setEditingNameDraft(m.name);
                              }}
                              title={editable ? '点击行内编辑里程碑名称' : m.name}
                              className={`min-w-0 flex-1 text-sm font-bold text-slate-900 ${
                                editable
                                  ? 'cursor-text rounded px-1 -mx-1 hover:bg-blue-50/70'
                                  : ''
                              }`}
                            >
                              {m.name}
                            </h4>
                          )}

                          {!readOnlyPortal &&
                            (editable ? (
                              <div className="shrink-0">
                                <SelectDropdown
                                  value={m.ownerId ?? ''}
                                  options={ownerEditOptions}
                                  variant="cell"
                                  size="xs"
                                  searchable
                                  align="right"
                                  minMenuWidth={164}
                                  placeholder="指派"
                                  aria-label={`修改${m.name}负责人`}
                                  onChange={(uid) =>
                                    void projectStore.updateMilestone(m.id, { ownerId: uid })
                                  }
                                />
                              </div>
                            ) : owner ? (
                              <span className="shrink-0 rounded bg-slate-100 px-1.5 py-0.5 text-[10px] font-medium text-slate-600">
                                {owner.name}
                              </span>
                            ) : null)}
                        </div>

                        {m.description && (
                          <p className="mt-1 line-clamp-2 text-[11px] leading-relaxed text-slate-500">
                            {m.description}
                          </p>
                        )}

                        {/* Target vs Predicted Date Comparison (Inline editable target date + ±1d quick nudge!) */}
                        <div className="mt-3 grid grid-cols-2 gap-2 rounded-xl bg-slate-50 p-2.5 text-xs tabular-nums">
                          <div>
                            <div className="flex items-center justify-between text-[10px] text-slate-400">
                              <span>立项目标日期</span>
                              {editable && editingDateId !== m.id && (
                                <Calendar className="h-2.5 w-2.5 text-slate-400" />
                              )}
                            </div>
                            {editable && editingDateId === m.id ? (
                              <div className="mt-1 space-y-1">
                                <input
                                  type="date"
                                  autoFocus
                                  value={editingDateDraft}
                                  onChange={(e) => setEditingDateDraft(e.target.value)}
                                  onBlur={() => commitInlineDate(m, editingDateDraft)}
                                  onKeyDown={(e) => {
                                    if (e.key === 'Enter') {
                                      e.preventDefault();
                                      commitInlineDate(m, editingDateDraft);
                                    } else if (e.key === 'Escape') {
                                      e.preventDefault();
                                      cancelDateEditRef.current = true;
                                      setEditingDateId(null);
                                    }
                                  }}
                                  className="w-full rounded border border-blue-500 bg-white px-1 py-0.5 font-mono text-[11px] font-semibold text-slate-900 outline-none"
                                />
                                <div className="flex items-center gap-1">
                                  <button
                                    type="button"
                                    onMouseDown={(e) => {
                                      e.preventDefault();
                                      cancelDateEditRef.current = true;
                                      shiftMilestoneDays(m, -2);
                                      setEditingDateId(null);
                                    }}
                                    className="rounded border border-slate-200 bg-white px-1.5 py-0.5 text-[9px] font-semibold text-slate-600 hover:bg-slate-100"
                                  >
                                    -1天
                                  </button>
                                  <button
                                    type="button"
                                    onMouseDown={(e) => {
                                      e.preventDefault();
                                      cancelDateEditRef.current = true;
                                      shiftMilestoneDays(m, 2);
                                      setEditingDateId(null);
                                    }}
                                    className="rounded border border-slate-200 bg-white px-1.5 py-0.5 text-[9px] font-semibold text-slate-600 hover:bg-slate-100"
                                  >
                                    +1天
                                  </button>
                                  <button
                                    type="button"
                                    onMouseDown={(e) => {
                                      e.preventDefault();
                                      cancelDateEditRef.current = true;
                                      shiftMilestoneDays(m, 10);
                                      setEditingDateId(null);
                                    }}
                                    className="rounded border border-slate-200 bg-white px-1.5 py-0.5 text-[9px] font-semibold text-slate-600 hover:bg-slate-100"
                                  >
                                    +1周
                                  </button>
                                </div>
                              </div>
                            ) : (
                              <button
                                type="button"
                                disabled={!editable}
                                onClick={() => {
                                  if (!editable) return;
                                  cancelDateEditRef.current = false;
                                  setEditingDateId(m.id);
                                  setEditingDateDraft(slotToIsoDate(Math.max(0, m.targetSlot - 1)));
                                }}
                                title={editable ? '点击就地调整目标达成日期' : undefined}
                                className={`mt-0.5 font-semibold text-slate-700 ${
                                  editable
                                    ? 'cursor-pointer rounded px-1 -mx-1 hover:bg-blue-100/70 hover:text-blue-700'
                                    : ''
                                }`}
                              >
                                {formatEndSlotInclusive(m.targetSlot)}
                              </button>
                            )}
                          </div>

                          <div>
                            <div className="text-[10px] text-slate-400">CPM 预测达成</div>
                            <div
                              className={`mt-0.5 font-bold ${
                                m.predictedSlot > m.targetSlot
                                  ? 'text-red-600'
                                  : 'text-emerald-700'
                              }`}
                            >
                              {formatEndSlotInclusive(m.predictedSlot)}
                            </div>
                          </div>
                        </div>

                        {/* Key Deliverables & Linked Tasks Checklist (Interactive check + expand + quick link) */}
                        <div className="mt-3 space-y-1.5">
                          <div className="flex items-center justify-between text-[10px] font-semibold text-slate-400">
                            <span>关联工作包 ({linkedLeaves.length})</span>
                            {editable && (
                              <button
                                type="button"
                                data-testid={`milestone-quick-link-${m.id}`}
                                onClick={() => {
                                  setQuickLinkMilestoneId((prev) => (prev === m.id ? null : m.id));
                                  setQuickLinkTaskId('');
                                  setQuickNewTaskTitle('');
                                }}
                                className="inline-flex items-center gap-0.5 rounded px-1.5 py-0.5 text-[10px] font-semibold text-blue-600 hover:bg-blue-50"
                              >
                                <Plus className="h-2.5 w-2.5" />
                                关联/新建任务
                              </button>
                            )}
                          </div>

                          {/* Inline Quick-Link / Quick-Create Task Drawer inside Card */}
                          {editable && isQuickLinking && (
                            <div className="space-y-1.5 rounded-xl border border-blue-200 bg-blue-50/50 p-2 text-[11px]">
                              <div className="flex items-center gap-1">
                                <input
                                  type="text"
                                  autoFocus
                                  disabled={quickNewTaskBusy}
                                  value={quickNewTaskTitle}
                                  onChange={(e) => setQuickNewTaskTitle(e.target.value)}
                                  onKeyDown={(e) => {
                                    if (e.key === 'Enter') {
                                      e.preventDefault();
                                      void handleQuickCreateLinkedTask(m.id);
                                    } else if (e.key === 'Escape') {
                                      setQuickLinkMilestoneId(null);
                                    }
                                  }}
                                  placeholder="输入新任务名，回车直建归属此节点..."
                                  className="min-w-0 flex-1 rounded-md border border-blue-200 bg-white px-2 py-1 text-[11px] outline-none focus:border-blue-500"
                                />
                                <button
                                  type="button"
                                  disabled={quickNewTaskBusy || !quickNewTaskTitle.trim()}
                                  onClick={() => void handleQuickCreateLinkedTask(m.id)}
                                  className="shrink-0 rounded-md bg-blue-600 px-2 py-1 text-[10px] font-semibold text-white hover:bg-blue-700 disabled:opacity-40"
                                >
                                  新建
                                </button>
                              </div>
                              {linkableOptions.length > 0 && (
                                <div className="flex items-center gap-1">
                                  <div className="min-w-0 flex-1">
                                    <SelectDropdown
                                      value={quickLinkTaskId}
                                      onChange={setQuickLinkTaskId}
                                      options={linkableOptions}
                                      searchable
                                      size="xs"
                                      minMenuWidth={200}
                                      placeholder="或关联已有任务..."
                                    />
                                  </div>
                                  <button
                                    type="button"
                                    disabled={!quickLinkTaskId}
                                    onClick={() => void handleQuickLinkExistingTask(m.id)}
                                    className="inline-flex shrink-0 items-center gap-0.5 rounded-md border border-slate-200 bg-white px-2 py-1 text-[10px] font-semibold text-slate-700 hover:bg-slate-50 disabled:opacity-40"
                                  >
                                    <Link2 className="h-2.5 w-2.5" />
                                    绑定
                                  </button>
                                </div>
                              )}
                            </div>
                          )}

                          {visibleLinked.length === 0 ? (
                            <div className="rounded-lg border border-dashed border-slate-200 py-2 text-center text-[11px] text-slate-400">
                              暂未挂载关联任务
                            </div>
                          ) : (
                            visibleLinked.map((lt) => (
                              <div
                                key={lt.id}
                                className="group/lt flex items-center justify-between gap-1.5 rounded-md px-1 py-0.5 text-xs hover:bg-slate-50"
                              >
                                <div className="flex min-w-0 items-center gap-1.5">
                                  {editable ? (
                                    <button
                                      type="button"
                                      onClick={() => handleQuickToggleTaskDone(lt)}
                                      title={lt.status === 'done' ? '标记为进行中' : '一键勾选已完成'}
                                      className={`flex h-4 w-4 shrink-0 items-center justify-center rounded-full border transition ${
                                        lt.status === 'done'
                                          ? 'border-emerald-500 bg-emerald-500 text-white'
                                          : 'border-slate-300 bg-white text-transparent hover:border-emerald-500'
                                      }`}
                                    >
                                      <Check className="h-2.5 w-2.5 stroke-[3]" />
                                    </button>
                                  ) : lt.status === 'done' ? (
                                    <CheckCircle2 className="h-3.5 w-3.5 shrink-0 text-emerald-500" />
                                  ) : lt.isCritical ? (
                                    <AlertTriangle className="h-3.5 w-3.5 shrink-0 text-red-500" />
                                  ) : (
                                    <Clock className="h-3.5 w-3.5 shrink-0 text-slate-400" />
                                  )}

                                  <button
                                    type="button"
                                    onClick={() => {
                                      if (readOnlyPortal) return;
                                      if (fullscreen) setFullscreen(false);
                                      projectStore.openTaskDrawer(lt.id);
                                    }}
                                    className={`min-w-0 flex-1 truncate text-left ${
                                      readOnlyPortal ? 'cursor-default' : 'cursor-pointer hover:text-blue-600'
                                    } ${
                                      lt.status === 'done'
                                        ? 'text-slate-400 line-through'
                                        : 'text-slate-700'
                                    }`}
                                    title={lt.title}
                                  >
                                    {lt.title}
                                  </button>
                                </div>

                                <div className="flex shrink-0 items-center gap-1">
                                  {!readOnlyPortal && (
                                    <button
                                      type="button"
                                      onClick={() => {
                                        if (fullscreen) setFullscreen(false);
                                        projectStore.focusTaskOnGantt(lt.id);
                                      }}
                                      title="在甘特图中定位该任务"
                                      className="hidden rounded p-0.5 text-slate-400 hover:bg-blue-50 hover:text-blue-600 group-hover/lt:inline-flex"
                                    >
                                      <Crosshair className="h-3 w-3" />
                                    </button>
                                  )}
                                  <span className="font-mono text-[10px] text-slate-400 tabular-nums">
                                    {lt.progressPct}%
                                  </span>
                                </div>
                              </div>
                            ))
                          )}

                          {linkedLeaves.length > 3 && (
                            <button
                              type="button"
                              onClick={() =>
                                setExpandedTaskListIds((prev) => ({
                                  ...prev,
                                  [m.id]: !prev[m.id],
                                }))
                              }
                              className="w-full rounded-md py-1 text-center text-[11px] font-semibold text-blue-600 hover:bg-blue-50"
                            >
                              {isExpandedTasks
                                ? '收起部分任务'
                                : `展开查看全部 ${linkedLeaves.length} 项任务`}
                            </button>
                          )}

                          {!readOnlyPortal && deliverables.length > 0 && (
                            <div className="flex flex-wrap gap-1 pt-1">
                              {deliverables.slice(0, 2).map((d, di) => {
                                const href = toSafeExternalHref(d.url);
                                return href ? (
                                  <a
                                    key={di}
                                    href={href}
                                    target="_blank"
                                    rel="noopener noreferrer nofollow"
                                    className="inline-flex items-center gap-1 rounded border border-blue-200 bg-blue-50/70 px-1.5 py-0.5 text-[10px] font-medium text-blue-700 hover:bg-blue-100"
                                  >
                                    {d.label}
                                    <ExternalLink className="h-2.5 w-2.5" />
                                  </a>
                                ) : null;
                              })}
                            </div>
                          )}
                        </div>
                      </div>

                      {/* Progress Bar & Sign-Off Footer */}
                      <div className="mt-4 border-t border-slate-100 pt-2.5">
                        <div className="mb-1 flex items-center justify-between text-[11px]">
                          <span className="text-slate-500">关联工作包达成率</span>
                          <span className="font-mono font-semibold text-slate-800 tabular-nums">
                            {pct}%
                          </span>
                        </div>
                        <div className="h-1.5 w-full overflow-hidden rounded-full bg-slate-100">
                          <div
                            style={{ width: `${pct}%` }}
                            className={`h-full rounded-full transition-all ${
                              pct === 100
                                ? 'bg-emerald-500'
                                : m.predictedSlot > m.targetSlot
                                ? 'bg-amber-500'
                                : 'bg-blue-600'
                            }`}
                          />
                        </div>

                        {editable && (
                          <div className="mt-2.5 flex items-center justify-between gap-1.5 pt-1">
                            <button
                              type="button"
                              onClick={() =>
                                void projectStore.updateMilestone(m.id, {
                                  status: m.status === 'achieved' ? 'upcoming' : 'achieved',
                                })
                              }
                              className={`inline-flex flex-1 items-center justify-center gap-1 rounded-lg border px-2 py-1 text-[11px] font-semibold transition ${
                                m.status === 'achieved'
                                  ? 'border-slate-200 bg-slate-50 text-slate-600 hover:bg-slate-100'
                                  : 'border-emerald-200 bg-emerald-50 text-emerald-700 hover:bg-emerald-100'
                              }`}
                            >
                              {m.status === 'achieved' ? (
                                <>
                                  <RotateCcw className="h-3 w-3" />
                                  撤销签收
                                </>
                              ) : (
                                <>
                                  <CheckCircle2 className="h-3 w-3" />
                                  确认签收达成
                                </>
                              )}
                            </button>
                            <button
                              type="button"
                              onClick={() => setMilestoneModal({ open: true, editing: m })}
                              className="inline-flex items-center gap-1 rounded-lg border border-slate-200 bg-white px-2.5 py-1 text-[11px] font-medium text-slate-600 hover:bg-slate-50 hover:text-slate-900"
                            >
                              <Edit3 className="h-3 w-3" />
                              详情
                            </button>
                          </div>
                        )}
                      </div>
                    </div>
                  );
                })}
              </div>
            )}
          </div>
        )}

        {/* Section 2: Interactive Phase Swimlane Bands with Milestone Diamond Pins & Drill-Down */}
        {(displaySection === 'both' || displaySection === 'swimlanes') && (
          <div className="rounded-2xl border border-slate-200 bg-white p-3.5 shadow-2xs sm:p-4">
            <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
              <h3 className="flex items-center gap-1.5 text-xs font-bold tracking-wide text-slate-700 uppercase">
                <TrendingUp className="h-3.5 w-3.5 text-indigo-600" />
                全周期阶段任务时间带 (点击阶段展开明细)
              </h3>
              <div className="flex items-center gap-3 text-[11px] text-slate-500">
                <span className="inline-flex items-center gap-1">
                  <ShieldCheck className="h-3.5 w-3.5 text-emerald-600" />
                  与甘特图共享同一整数槽位真源
                </span>
              </div>
            </div>

            {/* Milestone Diamond Timeline Axis */}
            {chronologicalMilestones.length > 0 && (
              <div className="relative mb-3 h-7 rounded-lg bg-slate-50 px-2">
                {chronologicalMilestones.map((m) => {
                  const pos = pctPos(m.targetSlot);
                  const gateIdx = gateIndexById.get(m.id) ?? 1;
                  const atRisk = isMilestoneAtRisk(m);
                  const active = highlightedMilestoneId === m.id;
                  return (
                    <button
                      key={m.id}
                      type="button"
                      style={{ left: `${Math.min(96, Math.max(4, pos))}%` }}
                      onClick={() =>
                        setHighlightedMilestoneId((prev) => (prev === m.id ? null : m.id))
                      }
                      title={`GATE ${gateIdx}: ${m.name}（目标 ${formatEndSlotInclusive(m.targetSlot)}）`}
                      className={`absolute top-1/2 flex -translate-x-1/2 -translate-y-1/2 items-center gap-1 rounded-full border px-1.5 py-0.5 text-[10px] font-bold transition ${
                        active
                          ? 'z-20 border-blue-600 bg-blue-600 text-white shadow-sm'
                          : m.status === 'achieved'
                          ? 'border-emerald-300 bg-emerald-50 text-emerald-700 hover:bg-emerald-100'
                          : atRisk
                          ? 'border-red-300 bg-red-50 text-red-700 hover:bg-red-100'
                          : 'border-slate-300 bg-white text-slate-700 hover:border-blue-400'
                      }`}
                    >
                      <span className="inline-block h-1.5 w-1.5 rotate-45 bg-current" />
                      <span>M{gateIdx}</span>
                    </button>
                  );
                })}
              </div>
            )}

            <div className="relative space-y-2.5 pt-4 pb-2">
              {/* Today Vertical Marker across phase swimlanes */}
              {todaySlot >= minHorizonSlot && todaySlot <= maxHorizonSlot && (
                <div
                  style={{ left: `${pctPos(todaySlot)}%` }}
                  className="pointer-events-none absolute top-0 bottom-0 z-10 border-l-2 border-dashed border-red-500"
                >
                  <span className="-translate-x-1/2 rounded-full bg-red-600 px-2 py-0.5 text-[10px] font-semibold text-white whitespace-nowrap shadow-xs">
                    今天 {formatSlotShort(todaySlot, false)}
                  </span>
                </div>
              )}

              {rootPhases.map((phase, idx) => {
                const leftPct = pctPos(phase.startSlot);
                const widthPct = Math.max(4, pctPos(phase.endSlot) - leftPct);
                const bslRange = activeBsl?.tasks[phase.id];
                const childLeaves = leavesByRootPhase.get(phase.id) ?? [];
                const isExpanded = Boolean(expandedPhaseIds[phase.id]);

                return (
                  <div
                    key={phase.id}
                    data-phase-id={phase.id}
                    className="relative rounded-xl border border-slate-100 bg-slate-50/70 px-3 py-2.5 transition hover:border-slate-200"
                  >
                    <div className="mb-1.5 flex flex-wrap items-center justify-between gap-2 text-xs">
                      <button
                        type="button"
                        onClick={() =>
                          setExpandedPhaseIds((prev) => ({
                            ...prev,
                            [phase.id]: !prev[phase.id],
                          }))
                        }
                        className="flex min-w-0 items-center gap-1.5 text-left font-semibold text-slate-800 hover:text-blue-700"
                      >
                        {childLeaves.length > 0 ? (
                          isExpanded ? (
                            <ChevronDown className="h-3.5 w-3.5 shrink-0 text-slate-500" />
                          ) : (
                            <ChevronRight className="h-3.5 w-3.5 shrink-0 text-slate-500" />
                          )
                        ) : null}
                        <span className="shrink-0 rounded bg-slate-200 px-1.5 py-0.5 font-mono text-[10px] text-slate-700">
                          P{idx + 1}
                        </span>
                        <span className="truncate">{phase.title}</span>
                        {childLeaves.length > 0 && (
                          <span className="shrink-0 rounded-full bg-white px-1.5 py-0.2 font-mono text-[10px] font-medium text-slate-400">
                            {childLeaves.length}项
                          </span>
                        )}
                      </button>

                      <div className="flex shrink-0 items-center gap-2">
                        <span className="font-mono text-[11px] text-slate-500 tabular-nums">
                          {formatSlotShort(phase.startSlot, false)} →{' '}
                          {formatEndSlotInclusive(phase.endSlot, phase.startSlot)} ·{' '}
                          {phase.progressPct}%
                        </span>
                        {!readOnlyPortal && (
                          <button
                            type="button"
                            onClick={() => {
                              if (fullscreen) setFullscreen(false);
                              projectStore.focusTaskOnGantt(phase.id);
                            }}
                            title="跳转到甘特图定位该阶段"
                            className="inline-flex items-center gap-0.5 rounded-md border border-slate-200 bg-white px-1.5 py-0.5 text-[10px] font-medium text-slate-600 hover:border-blue-300 hover:text-blue-700"
                          >
                            <Crosshair className="h-2.5 w-2.5" />
                            定位
                          </button>
                        )}
                      </div>
                    </div>

                    <div className="relative h-5 w-full rounded-md bg-slate-200/60">
                      {bslRange && (
                        <div
                          style={{
                            left: `${pctPos(bslRange.startSlot)}%`,
                            width: `${Math.max(
                              2,
                              pctPos(bslRange.endSlot) - pctPos(bslRange.startSlot)
                            )}%`,
                          }}
                          className="absolute bottom-0 h-1.5 rounded-full bg-slate-400/60"
                          title="立项基线阶段跨度"
                        />
                      )}
                      <div
                        style={{ left: `${leftPct}%`, width: `${widthPct}%` }}
                        className={`absolute top-0.5 h-3.5 overflow-hidden rounded-md border ${
                          phase.isCritical
                            ? 'border-red-500 bg-red-100'
                            : 'border-blue-500 bg-blue-100'
                        }`}
                      >
                        <div
                          style={{ width: `${phase.progressPct}%` }}
                          className={`h-full ${
                            phase.isCritical ? 'bg-red-500/80' : 'bg-blue-600/80'
                          }`}
                        />
                      </div>
                    </div>

                    {/* Expanded Child Task Mini Timebars */}
                    {isExpanded && childLeaves.length > 0 && (
                      <div className="mt-2.5 space-y-1.5 border-t border-slate-200/70 pt-2">
                        {childLeaves.map((leaf) => {
                          const lLeft = pctPos(leaf.startSlot);
                          const lWidth = Math.max(2, pctPos(leaf.endSlot) - lLeft);
                          const stMeta = STATUS_UI_META[leaf.status];
                          return (
                            <div
                              key={leaf.id}
                              onClick={() => {
                                if (readOnlyPortal) return;
                                if (fullscreen) setFullscreen(false);
                                projectStore.openTaskDrawer(leaf.id);
                              }}
                              className={`grid grid-cols-1 items-center gap-1.5 rounded-lg bg-white px-2.5 py-1.5 text-[11px] sm:grid-cols-[220px_1fr_76px] ${
                                readOnlyPortal ? '' : 'cursor-pointer hover:bg-blue-50/50'
                              }`}
                            >
                              <div className="flex min-w-0 items-center gap-1.5">
                                {leaf.isCritical && (
                                  <Flame className="h-3 w-3 shrink-0 text-red-500" />
                                )}
                                <span className="truncate font-medium text-slate-700">
                                  {leaf.title}
                                </span>
                              </div>
                              <div className="relative h-2.5 w-full rounded bg-slate-100">
                                <div
                                  style={{ left: `${lLeft}%`, width: `${lWidth}%` }}
                                  className={`absolute top-0 h-full overflow-hidden rounded ${
                                    leaf.status === 'done'
                                      ? 'bg-emerald-500'
                                      : leaf.isCritical
                                      ? 'bg-red-500/85'
                                      : 'bg-blue-500/85'
                                  }`}
                                />
                              </div>
                              <div className="flex items-center justify-end gap-1.5">
                                <span
                                  style={{ backgroundColor: stMeta.bg, color: stMeta.color }}
                                  className="rounded-full px-1.5 py-0.2 text-[10px] font-semibold"
                                >
                                  {leaf.progressPct}%
                                </span>
                              </div>
                            </div>
                          );
                        })}
                      </div>
                    )}
                  </div>
                );
              })}
            </div>
          </div>
        )}
      </div>

      {!readOnlyPortal && (
        <MilestoneEditorModal
          open={milestoneModal.open}
          milestone={milestoneModal.editing}
          onClose={() => setMilestoneModal({ open: false, editing: null })}
        />
      )}
    </div>
  );
};
