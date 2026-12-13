import React, { useMemo, useRef, useState } from 'react';
import {
  ArrowLeft,
  ArrowRight,
  Calendar,
  ChevronDown,
  ChevronRight,
  Flag,
  GripVertical,
  Kanban,
  Pencil,
  Play,
  Plus,
  RotateCcw,
  Search,
  Trash2,
} from 'lucide-react';
import { SelectDropdown, type SelectOption } from '../../shared/SelectDropdown';
import { useEscapeLayer } from '../../shared/escapeStack';
import { DEFAULT_AVATAR_COLOR } from '../../shared/statusTheme';
import { projectStore } from '../../store/projectStore';
import {
  ITEM_TYPE_UI_META,
  PRIORITY_UI_BADGE,
  STATUS_UI_META,
  type TaskItemType,
} from '../../types/domain';
import { BugSeverityPill, ItemTypeBadge, SprintStatusPill } from './AgileBadges';
import {
  ITEM_TYPE_ORDER,
  STORY_POINT_PRESETS,
  type SprintBoardDTO,
  type SprintDTO,
} from './types';
import { computeSprintCompletionPct, filterSprintItems } from './utils';

interface SprintPlanningTabProps {
  board: SprintBoardDTO;
  canWrite: boolean;
  onCreateSprint: () => void;
  onEditSprint: (sprint: SprintDTO) => void;
  onDeleteSprint: (sprint: SprintDTO) => Promise<void>;
  onStartSprint: (sprint: SprintDTO) => Promise<void>;
  onRevertSprint?: (sprint: SprintDTO) => Promise<void>;
  onReopenSprint?: (sprint: SprintDTO, restoreRollover: boolean) => Promise<void>;
  onOpenCloseSprint: (sprint: SprintDTO) => void;
  onAssignItem: (sprintId: string, taskId: string, storyPoints?: number) => Promise<void>;
  onRemoveItem: (sprintId: string, taskId: string) => Promise<void>;
  onUpdateStoryPoints: (sprintId: string, taskId: string, storyPoints: number) => Promise<void>;
  onOpenKanban: (sprintId: string) => void;
}

export const SprintPlanningTab: React.FC<SprintPlanningTabProps> = ({
  board,
  canWrite,
  onCreateSprint,
  onEditSprint,
  onDeleteSprint,
  onStartSprint,
  onRevertSprint,
  onReopenSprint,
  onOpenCloseSprint,
  onAssignItem,
  onRemoveItem,
  onUpdateStoryPoints,
  onOpenKanban,
}) => {
  const [itemTypeFilter, setItemTypeFilter] = useState<'all' | TaskItemType>('all');
  const [search, setSearch] = useState('');
  const [dragging, setDragging] = useState<{ taskId: string; fromSprintId: string } | null>(null);
  const [dropTarget, setDropTarget] = useState<string | null>(null);
  const [editingPointsKey, setEditingPointsKey] = useState<string | null>(null);
  const [pointsDraft, setPointsDraft] = useState<string>('');
  const cancelPointsBlurRef = useRef(false);
  const [busyKey, setBusyKey] = useState<string | null>(null);
  const [closedExpanded, setClosedExpanded] = useState(false);
  const [confirmAction, setConfirmAction] = useState<{
    kind: 'start' | 'delete' | 'revert' | 'reopen';
    sprintId: string;
  } | null>(null);
  const [restoreRollover, setRestoreRollover] = useState(true);

  useEscapeLayer(
    editingPointsKey !== null,
    () => {
      cancelPointsBlurRef.current = true;
      setEditingPointsKey(null);
    },
    70
  );

  const openSprints = useMemo(
    () => board.sprints.filter((sp) => sp.status !== 'closed'),
    [board.sprints]
  );
  const closedSprints = useMemo(
    () => board.sprints.filter((sp) => sp.status === 'closed'),
    [board.sprints]
  );
  const hasActiveSprint = Boolean(board.activeSprintId);

  const filteredBacklog = useMemo(
    () => filterSprintItems(board.backlog, itemTypeFilter, search),
    [board.backlog, itemTypeFilter, search]
  );

  const backlogPoints = useMemo(
    () => filteredBacklog.reduce((sum, it) => sum + it.storyPoints, 0),
    [filteredBacklog]
  );

  const targetSprintOptions = useMemo<SelectOption<string>[]>(
    () =>
      openSprints.map((sp) => ({
        value: sp.id,
        label: sp.name,
        description: sp.status === 'active' ? '进行中' : `${sp.startDate} ~ ${sp.endDate}`,
        dotColor: sp.status === 'active' ? '#4F46E5' : '#64748B',
      })),
    [openSprints]
  );

  const defaultAssignSprintId = openSprints[0]?.id ?? '';

  const runBusy = async (key: string, fn: () => Promise<void>) => {
    if (busyKey) return;
    setBusyKey(key);
    try {
      await fn();
    } finally {
      setBusyKey(null);
    }
  };

  const handleDropOnSprint = async (targetSprintId: string) => {
    setDropTarget(null);
    if (!canWrite || !dragging) return;
    const { taskId, fromSprintId } = dragging;
    setDragging(null);
    if (fromSprintId === targetSprintId) return;
    await runBusy(`move:${taskId}`, () => onAssignItem(targetSprintId, taskId));
  };

  const handleDropOnBacklog = async () => {
    setDropTarget(null);
    if (!canWrite || !dragging) return;
    const { taskId, fromSprintId } = dragging;
    setDragging(null);
    if (!fromSprintId) return;
    await runBusy(`remove:${taskId}`, () => onRemoveItem(fromSprintId, taskId));
  };

  const commitStoryPoints = async (sprintId: string, taskId: string, raw: string) => {
    setEditingPointsKey(null);
    const parsed = raw.trim() === '' ? 0 : Number(raw);
    if (!Number.isInteger(parsed) || parsed < 0 || parsed > 200) {
      projectStore.pushToast('warning', '故事点须为 0~200 的整数');
      return;
    }
    await runBusy(`pts:${sprintId}:${taskId}`, () => onUpdateStoryPoints(sprintId, taskId, parsed));
  };

  return (
    <div
      data-testid="sprint-planning-tab"
      className="grid h-full min-h-0 grid-cols-1 gap-4 p-4 lg:grid-cols-12"
    >
      {/* Left Pane: Project Backlog Pool */}
      <section
        onDragOver={(e) => {
          if (!canWrite || !dragging || !dragging.fromSprintId) return;
          e.preventDefault();
          setDropTarget('__backlog__');
        }}
        onDragLeave={() => {
          if (dropTarget === '__backlog__') setDropTarget(null);
        }}
        onDrop={(e) => {
          e.preventDefault();
          void handleDropOnBacklog();
        }}
        className={`flex min-h-0 flex-col overflow-hidden rounded-xl border bg-white transition-colors lg:col-span-5 ${
          dropTarget === '__backlog__'
            ? 'border-indigo-500 ring-2 ring-indigo-500/20'
            : 'border-slate-200/90'
        }`}
      >
        <div className="space-y-2.5 border-b border-slate-100 bg-slate-50/70 px-4 py-3">
          <div className="flex items-center justify-between gap-2">
            <div>
              <h3 className="text-xs font-bold text-slate-900">待办池 (Backlog)</h3>
              <p className="mt-0.5 text-[11px] text-slate-500">
                共 {filteredBacklog.length} 项 · 累计{' '}
                <span className="font-mono font-semibold text-slate-700">{backlogPoints}</span> 点
              </p>
            </div>
            {canWrite && openSprints.length > 0 && (
              <span className="text-[11px] text-slate-400">支持拖拽或点击加入迭代</span>
            )}
          </div>

          {/* Item-type filter pills */}
          <div className="flex flex-wrap items-center gap-1.5">
            <button
              type="button"
              onClick={() => setItemTypeFilter('all')}
              className={`cursor-pointer rounded-md px-2 py-1 text-[11px] font-semibold transition-colors ${
                itemTypeFilter === 'all'
                  ? 'bg-slate-800 text-white'
                  : 'bg-white text-slate-600 ring-1 ring-slate-200 hover:bg-slate-100'
              }`}
            >
              全部
            </button>
            {ITEM_TYPE_ORDER.map((tp) => {
              const meta = ITEM_TYPE_UI_META[tp];
              const active = itemTypeFilter === tp;
              return (
                <button
                  key={tp}
                  type="button"
                  onClick={() => setItemTypeFilter(active ? 'all' : tp)}
                  style={
                    active
                      ? { backgroundColor: meta.color, color: '#FFFFFF' }
                      : { backgroundColor: meta.bg, color: meta.color }
                  }
                  className="cursor-pointer rounded-md px-2 py-1 text-[11px] font-semibold transition-opacity hover:opacity-90"
                >
                  {meta.label}
                </button>
              );
            })}
          </div>

          {/* Search input */}
          <div className="relative">
            <Search className="pointer-events-none absolute top-1/2 left-2.5 h-3.5 w-3.5 -translate-y-1/2 text-slate-400" />
            <input
              type="text"
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              placeholder="搜索待办标题、负责人或缺陷版本..."
              className="h-8 w-full rounded-lg border border-slate-200 bg-white pr-3 pl-8 text-xs text-slate-800 outline-none focus:border-indigo-500"
            />
          </div>
        </div>

        <div className="flex-1 space-y-1.5 overflow-y-auto p-3">
          {filteredBacklog.length === 0 ? (
            <div className="flex flex-col items-center justify-center rounded-xl border border-dashed border-slate-200 py-10 text-center text-xs text-slate-400">
              <span>当前筛选条件下暂无待规划工作项</span>
              <span className="mt-1 text-[11px]">在 WBS 树表或甘特图创建的具体任务会自动出现在此处</span>
            </div>
          ) : (
            filteredBacklog.map((item) => {
              const pri = PRIORITY_UI_BADGE[item.priority] ?? PRIORITY_UI_BADGE.medium;
              const isBusy = busyKey === `move:${item.taskId}`;
              return (
                <div
                  key={item.taskId}
                  draggable={canWrite && openSprints.length > 0}
                  onDragStart={() => setDragging({ taskId: item.taskId, fromSprintId: '' })}
                  onDragEnd={() => {
                    setDragging(null);
                    setDropTarget(null);
                  }}
                  className="group flex items-center gap-2 rounded-lg border border-slate-200/80 bg-white px-2.5 py-2 text-xs transition-all hover:border-indigo-300 hover:shadow-xs"
                >
                  {canWrite && openSprints.length > 0 && (
                    <GripVertical className="h-3.5 w-3.5 shrink-0 cursor-grab text-slate-300 group-hover:text-slate-400" />
                  )}

                  <ItemTypeBadge itemType={item.itemType} compact />

                  <button
                    type="button"
                    onClick={() => projectStore.openTaskDrawer(item.taskId)}
                    className="min-w-0 flex-1 cursor-pointer truncate text-left font-medium text-slate-800 hover:text-indigo-600"
                    title={item.title}
                  >
                    {item.title}
                  </button>

                  {item.itemType === 'bug' && <BugSeverityPill severity={item.bugSeverity} />}

                  <span
                    style={{ backgroundColor: pri.bg, color: pri.color, borderColor: pri.border }}
                    className="shrink-0 rounded border px-1 py-0.5 text-[10px] font-bold"
                  >
                    {pri.short}
                  </span>

                  {item.storyPoints > 0 && (
                    <span className="shrink-0 rounded-full bg-indigo-50 px-1.5 py-0.5 font-mono text-[10px] font-bold text-indigo-700">
                      {item.storyPoints}pt
                    </span>
                  )}

                  {item.assigneeName && (
                    <span
                      title={item.assigneeName}
                      style={{ backgroundColor: item.assigneeColor || DEFAULT_AVATAR_COLOR }}
                      className="flex h-5 w-5 shrink-0 items-center justify-center rounded-full text-[10px] font-bold text-white"
                    >
                      {item.assigneeName.slice(0, 1)}
                    </span>
                  )}

                  {canWrite && openSprints.length > 0 && (
                    openSprints.length === 1 ? (
                      <button
                        type="button"
                        disabled={isBusy}
                        title={`加入 ${openSprints[0].name}`}
                        onClick={() =>
                          void runBusy(`move:${item.taskId}`, () =>
                            onAssignItem(defaultAssignSprintId, item.taskId)
                          )
                        }
                        className="inline-flex h-6 shrink-0 cursor-pointer items-center gap-0.5 rounded-md border border-indigo-200 bg-indigo-50 px-1.5 text-[11px] font-semibold text-indigo-700 hover:bg-indigo-100 disabled:opacity-50"
                      >
                        <ArrowRight className="h-3 w-3" />
                        <span>加入</span>
                      </button>
                    ) : (
                      <SelectDropdown
                        value=""
                        options={targetSprintOptions}
                        placeholder="加入迭代"
                        size="xs"
                        variant="pill"
                        align="right"
                        minMenuWidth={180}
                        disabled={isBusy}
                        aria-label={`将 ${item.title} 加入迭代`}
                        onChange={(sid) => {
                          if (!sid) return;
                          void runBusy(`move:${item.taskId}`, () => onAssignItem(sid, item.taskId));
                        }}
                        className="w-[82px] shrink-0"
                      />
                    )
                  )}
                </div>
              );
            })
          )}
        </div>
      </section>

      {/* Right Pane: Sprints (Active + Planning + Collapsible Closed) */}
      <section className="flex min-h-0 flex-col gap-3 overflow-y-auto lg:col-span-7">
        {openSprints.length === 0 ? (
          <div className="flex flex-col items-center justify-center rounded-xl border border-dashed border-slate-300 bg-white px-6 py-14 text-center">
            <div className="text-sm font-bold text-slate-800">还没有规划中的迭代</div>
            <p className="mt-1 max-w-sm text-xs text-slate-500">
              创建一个迭代（例如 2 周周期），从左侧待办池拖入需求、任务或缺陷，即可开启迭代看板与燃尽追踪。
            </p>
            {canWrite && (
              <button
                type="button"
                onClick={onCreateSprint}
                className="mt-4 inline-flex h-9 cursor-pointer items-center gap-1.5 rounded-lg bg-indigo-600 px-4 text-xs font-semibold text-white hover:bg-indigo-500"
              >
                <Plus className="h-4 w-4" />
                <span>新建第一个迭代</span>
              </button>
            )}
          </div>
        ) : (
          openSprints.map((sp) => {
            const items = board.sprintItems[sp.id] ?? [];
            const isOverCapacity = sp.capacityPoints > 0 && sp.totalPoints > sp.capacityPoints;
            const completionPct = computeSprintCompletionPct(sp);
            const isDropHover = dropTarget === sp.id;
            const isActive = sp.status === 'active';

            return (
              <div
                key={sp.id}
                data-testid={`sprint-card-${sp.id}`}
                onDragOver={(e) => {
                  if (!canWrite || !dragging || dragging.fromSprintId === sp.id) return;
                  e.preventDefault();
                  setDropTarget(sp.id);
                }}
                onDragLeave={() => {
                  if (dropTarget === sp.id) setDropTarget(null);
                }}
                onDrop={(e) => {
                  e.preventDefault();
                  void handleDropOnSprint(sp.id);
                }}
                className={`overflow-hidden rounded-xl border bg-white transition-all ${
                  isDropHover
                    ? 'border-indigo-500 ring-2 ring-indigo-500/25'
                    : isActive
                    ? 'border-indigo-300 shadow-xs ring-1 ring-indigo-500/10'
                    : 'border-slate-200/90'
                }`}
              >
                {/* Sprint Card Header */}
                <div
                  className={`border-b px-4 py-3 ${
                    isActive
                      ? 'border-indigo-100 bg-indigo-50/45'
                      : 'border-slate-100 bg-slate-50/60'
                  }`}
                >
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="flex min-w-0 items-center gap-2">
                      <h3 className="truncate text-sm font-bold text-slate-900">{sp.name}</h3>
                      <SprintStatusPill status={sp.status} />
                      <span className="inline-flex items-center gap-1 font-mono text-[11px] text-slate-500">
                        <Calendar className="h-3 w-3" />
                        <span>
                          {sp.startDate} ~ {sp.endDate}
                        </span>
                      </span>
                    </div>

                    <div className="flex items-center gap-1.5">
                      <button
                        type="button"
                        onClick={() => onOpenKanban(sp.id)}
                        className="inline-flex h-7 cursor-pointer items-center gap-1 rounded-lg border border-slate-200 bg-white px-2.5 text-[11px] font-semibold text-slate-700 hover:bg-slate-50"
                      >
                        <Kanban className="h-3.5 w-3.5 text-indigo-600" />
                        <span>看板</span>
                      </button>

                      {canWrite && sp.status === 'planning' && (
                        <>
                          {confirmAction?.kind === 'start' && confirmAction.sprintId === sp.id ? (
                            <span className="inline-flex items-center gap-1 rounded-lg border border-indigo-200 bg-indigo-50 px-2 py-0.5 text-[11px]">
                              <span className="font-medium text-indigo-800">确认启动并锁定初始快照？</span>
                              <button
                                type="button"
                                disabled={busyKey === `start:${sp.id}`}
                                data-testid={`confirm-start-sprint-${sp.id}`}
                                onClick={() => {
                                  setConfirmAction(null);
                                  void runBusy(`start:${sp.id}`, () => onStartSprint(sp));
                                }}
                                className="cursor-pointer rounded bg-indigo-600 px-2 py-0.5 font-semibold text-white hover:bg-indigo-700 disabled:opacity-50"
                              >
                                确认开始
                              </button>
                              <button
                                type="button"
                                onClick={() => setConfirmAction(null)}
                                className="cursor-pointer rounded border border-slate-200 bg-white px-1.5 py-0.5 font-medium text-slate-600 hover:bg-slate-50"
                              >
                                取消
                              </button>
                            </span>
                          ) : confirmAction?.kind === 'delete' && confirmAction.sprintId === sp.id ? (
                            <span className="inline-flex items-center gap-1 rounded-lg border border-red-200 bg-red-50 px-2 py-0.5 text-[11px]">
                              <span className="font-medium text-red-700">确认删除此迭代？</span>
                              <button
                                type="button"
                                disabled={busyKey === `del:${sp.id}`}
                                data-testid={`confirm-delete-sprint-${sp.id}`}
                                onClick={() => {
                                  setConfirmAction(null);
                                  void runBusy(`del:${sp.id}`, () => onDeleteSprint(sp));
                                }}
                                className="cursor-pointer rounded bg-red-600 px-2 py-0.5 font-semibold text-white hover:bg-red-700 disabled:opacity-50"
                              >
                                确认删除
                              </button>
                              <button
                                type="button"
                                onClick={() => setConfirmAction(null)}
                                className="cursor-pointer rounded border border-slate-200 bg-white px-1.5 py-0.5 font-medium text-slate-600 hover:bg-slate-50"
                              >
                                取消
                              </button>
                            </span>
                          ) : (
                            <>
                              <button
                                type="button"
                                disabled={hasActiveSprint || busyKey === `start:${sp.id}`}
                                title={
                                  hasActiveSprint
                                    ? '已有进行中的迭代，请先结束后再启动'
                                    : '启动该迭代并记录初始燃尽快照'
                                }
                                onClick={() =>
                                  setConfirmAction({ kind: 'start', sprintId: sp.id })
                                }
                                data-testid={`start-sprint-${sp.id}`}
                                className="inline-flex h-7 cursor-pointer items-center gap-1 rounded-lg bg-indigo-600 px-2.5 text-[11px] font-semibold text-white hover:bg-indigo-500 disabled:cursor-not-allowed disabled:opacity-45"
                              >
                                <Play className="h-3 w-3" />
                                <span>开始迭代</span>
                              </button>
                              <button
                                type="button"
                                onClick={() => onEditSprint(sp)}
                                title="编辑迭代"
                                className="flex h-7 w-7 cursor-pointer items-center justify-center rounded-lg border border-slate-200 bg-white text-slate-500 hover:bg-slate-50 hover:text-slate-700"
                              >
                                <Pencil className="h-3.5 w-3.5" />
                              </button>
                              <button
                                type="button"
                                disabled={busyKey === `del:${sp.id}`}
                                onClick={() =>
                                  setConfirmAction({ kind: 'delete', sprintId: sp.id })
                                }
                                title="删除规划中的迭代"
                                data-testid={`delete-sprint-${sp.id}`}
                                className="flex h-7 w-7 cursor-pointer items-center justify-center rounded-lg border border-slate-200 bg-white text-slate-500 hover:border-red-200 hover:bg-red-50 hover:text-red-600"
                              >
                                <Trash2 className="h-3.5 w-3.5" />
                              </button>
                            </>
                          )}
                        </>
                      )}

                      {canWrite && sp.status === 'active' && (
                        <>
                          {confirmAction?.kind === 'revert' && confirmAction.sprintId === sp.id ? (
                            <span className="inline-flex items-center gap-1 rounded-lg border border-amber-200 bg-amber-50 px-2 py-0.5 text-[11px]">
                              <span className="font-medium text-amber-800">确认退回规划中？</span>
                              <button
                                type="button"
                                disabled={busyKey === `revert:${sp.id}`}
                                data-testid={`confirm-revert-sprint-${sp.id}`}
                                onClick={() => {
                                  setConfirmAction(null);
                                  if (onRevertSprint) {
                                    void runBusy(`revert:${sp.id}`, () => onRevertSprint(sp));
                                  }
                                }}
                                className="cursor-pointer rounded bg-amber-600 px-2 py-0.5 font-semibold text-white hover:bg-amber-700 disabled:opacity-50"
                              >
                                确认退回
                              </button>
                              <button
                                type="button"
                                onClick={() => setConfirmAction(null)}
                                className="cursor-pointer rounded border border-slate-200 bg-white px-1.5 py-0.5 font-medium text-slate-600 hover:bg-slate-50"
                              >
                                取消
                              </button>
                            </span>
                          ) : (
                            <>
                              {onRevertSprint && (
                                <button
                                  type="button"
                                  disabled={busyKey === `revert:${sp.id}`}
                                  onClick={() =>
                                    setConfirmAction({ kind: 'revert', sprintId: sp.id })
                                  }
                                  title="将误启动的迭代退回规划中状态"
                                  data-testid={`revert-sprint-${sp.id}`}
                                  className="inline-flex h-7 cursor-pointer items-center gap-1 rounded-lg border border-amber-200 bg-amber-50/80 px-2.5 text-[11px] font-semibold text-amber-800 hover:bg-amber-100 disabled:opacity-50"
                                >
                                  <RotateCcw className="h-3 w-3" />
                                  <span>退回规划中</span>
                                </button>
                              )}
                              <button
                                type="button"
                                onClick={() => onEditSprint(sp)}
                                title="编辑迭代"
                                className="flex h-7 w-7 cursor-pointer items-center justify-center rounded-lg border border-slate-200 bg-white text-slate-500 hover:bg-slate-50 hover:text-slate-700"
                              >
                                <Pencil className="h-3.5 w-3.5" />
                              </button>
                              <button
                                type="button"
                                onClick={() => onOpenCloseSprint(sp)}
                                data-testid={`close-sprint-${sp.id}`}
                                className="inline-flex h-7 cursor-pointer items-center gap-1 rounded-lg bg-emerald-600 px-2.5 text-[11px] font-semibold text-white hover:bg-emerald-500"
                              >
                                <Flag className="h-3 w-3" />
                                <span>结束迭代</span>
                              </button>
                            </>
                          )}
                        </>
                      )}
                    </div>
                  </div>

                  {sp.goal && (
                    <p className="mt-1.5 text-xs text-slate-600">目标：{sp.goal}</p>
                  )}

                  {/* Stats & Capacity Bar */}
                  <div className="mt-2.5 flex flex-wrap items-center gap-3 text-[11px]">
                    <span className="font-mono text-slate-600">
                      工作项：<strong className="text-slate-900">{sp.completedTasks}</strong>/
                      {sp.totalTasks}
                    </span>
                    <span
                      className={`font-mono ${
                        isOverCapacity ? 'font-bold text-amber-700' : 'text-slate-600'
                      }`}
                    >
                      故事点：
                      <strong className={isOverCapacity ? 'text-amber-800' : 'text-slate-900'}>
                        {sp.totalPoints}
                      </strong>
                      {sp.capacityPoints > 0 ? ` / 容量 ${sp.capacityPoints}` : ' 点'}
                      {isOverCapacity && '（超容量）'}
                    </span>
                    <div className="flex flex-1 items-center gap-2">
                      <div className="h-1.5 min-w-[80px] flex-1 overflow-hidden rounded-full bg-slate-200/80">
                        <div
                          style={{ width: `${completionPct}%` }}
                          className={`h-full rounded-full transition-all ${
                            isActive ? 'bg-indigo-600' : 'bg-slate-500'
                          }`}
                        />
                      </div>
                      <span className="font-mono font-semibold text-slate-600 tabular-nums">
                        {completionPct}%
                      </span>
                    </div>
                  </div>
                </div>

                {/* Sprint Items List */}
                <div className="divide-y divide-slate-100 p-2">
                  {items.length === 0 ? (
                    <div className="rounded-lg border border-dashed border-slate-200 py-6 text-center text-xs text-slate-400">
                      暂无工作项，从左侧待办池拖拽或点击「加入」排入此迭代
                    </div>
                  ) : (
                    items.map((item) => {
                      const stMeta = STATUS_UI_META[item.status] ?? STATUS_UI_META.todo;
                      const editKey = `${sp.id}:${item.taskId}`;
                      const isEditingPts = editingPointsKey === editKey;
                      return (
                        <div
                          key={item.taskId}
                          draggable={canWrite}
                          onDragStart={() =>
                            setDragging({ taskId: item.taskId, fromSprintId: sp.id })
                          }
                          onDragEnd={() => {
                            setDragging(null);
                            setDropTarget(null);
                          }}
                          className="group flex items-center gap-2 rounded-lg px-2 py-2 text-xs hover:bg-slate-50/90"
                        >
                          {canWrite && (
                            <GripVertical className="h-3.5 w-3.5 shrink-0 cursor-grab text-slate-300 group-hover:text-slate-400" />
                          )}

                          <ItemTypeBadge itemType={item.itemType} compact />

                          <button
                            type="button"
                            onClick={() => projectStore.openTaskDrawer(item.taskId)}
                            className="min-w-0 flex-1 cursor-pointer truncate text-left font-medium text-slate-800 hover:text-indigo-600"
                            title={item.title}
                          >
                            {item.title}
                          </button>

                          {item.itemType === 'bug' && (
                            <BugSeverityPill severity={item.bugSeverity} />
                          )}

                          <span
                            style={{ backgroundColor: stMeta.bg, color: stMeta.color }}
                            className="inline-flex shrink-0 items-center gap-1 rounded-md px-1.5 py-0.5 text-[10px] font-semibold"
                          >
                            <span
                              style={{ backgroundColor: stMeta.dot }}
                              className="h-1.5 w-1.5 rounded-full"
                            />
                            <span>{stMeta.label}</span>
                          </span>

                          {/* Inline Story Points Editor */}
                          {isEditingPts ? (
                            <div className="flex shrink-0 items-center gap-1">
                              <input
                                type="number"
                                min={0}
                                max={200}
                                value={pointsDraft}
                                onChange={(e) => setPointsDraft(e.target.value)}
                                onBlur={() => {
                                  if (cancelPointsBlurRef.current) {
                                    cancelPointsBlurRef.current = false;
                                    return;
                                  }
                                  void commitStoryPoints(sp.id, item.taskId, pointsDraft);
                                }}
                                onKeyDown={(e) => {
                                  if (e.key === 'Enter') {
                                    cancelPointsBlurRef.current = true;
                                    void commitStoryPoints(sp.id, item.taskId, pointsDraft);
                                  } else if (e.key === 'Escape') {
                                    e.preventDefault();
                                    cancelPointsBlurRef.current = true;
                                    setEditingPointsKey(null);
                                  }
                                }}
                                autoFocus
                                className="h-6 w-14 rounded border border-indigo-400 px-1.5 text-center font-mono text-[11px] font-bold text-slate-900 outline-none"
                              />
                              <div className="hidden items-center gap-0.5 sm:flex">
                                {STORY_POINT_PRESETS.slice(1, 6).map((preset) => (
                                  <button
                                    key={preset}
                                    type="button"
                                    onMouseDown={(e) => {
                                      e.preventDefault();
                                      cancelPointsBlurRef.current = true;
                                      void commitStoryPoints(sp.id, item.taskId, String(preset));
                                    }}
                                    className="h-5 w-5 cursor-pointer rounded bg-indigo-50 font-mono text-[10px] font-bold text-indigo-700 hover:bg-indigo-100"
                                  >
                                    {preset}
                                  </button>
                                ))}
                              </div>
                            </div>
                          ) : (
                            <button
                              type="button"
                              disabled={!canWrite}
                              title={canWrite ? '点击修改故事点' : '故事点'}
                              onClick={() => {
                                if (!canWrite) return;
                                cancelPointsBlurRef.current = false;
                                setEditingPointsKey(editKey);
                                setPointsDraft(String(item.storyPoints));
                              }}
                              className="inline-flex h-6 min-w-[38px] shrink-0 cursor-pointer items-center justify-center rounded-full border border-indigo-200/80 bg-indigo-50/70 px-2 font-mono text-[11px] font-bold text-indigo-700 hover:bg-indigo-100 disabled:cursor-default"
                            >
                              {item.storyPoints}pt
                            </button>
                          )}

                          {item.assigneeName && (
                            <span
                              title={item.assigneeName}
                              style={{
                                backgroundColor: item.assigneeColor || DEFAULT_AVATAR_COLOR,
                              }}
                              className="flex h-5 w-5 shrink-0 items-center justify-center rounded-full text-[10px] font-bold text-white"
                            >
                              {item.assigneeName.slice(0, 1)}
                            </span>
                          )}

                          {canWrite && (
                            <button
                              type="button"
                              title="移回待办池"
                              disabled={busyKey === `remove:${item.taskId}`}
                              onClick={() =>
                                void runBusy(`remove:${item.taskId}`, () =>
                                  onRemoveItem(sp.id, item.taskId)
                                )
                              }
                              className="flex h-6 w-6 shrink-0 cursor-pointer items-center justify-center rounded-md text-slate-400 opacity-75 hover:bg-slate-100 hover:text-slate-700 group-hover:opacity-100"
                            >
                              <ArrowLeft className="h-3.5 w-3.5" />
                            </button>
                          )}
                        </div>
                      );
                    })
                  )}
                </div>
              </div>
            );
          })
        )}

        {/* Collapsible Closed Sprints History */}
        {closedSprints.length > 0 && (
          <div className="overflow-hidden rounded-xl border border-slate-200/80 bg-white">
            <button
              type="button"
              onClick={() => setClosedExpanded((v) => !v)}
              className="flex w-full cursor-pointer items-center justify-between px-4 py-2.5 text-left text-xs font-semibold text-slate-600 hover:bg-slate-50"
            >
              <span className="flex items-center gap-1.5">
                {closedExpanded ? (
                  <ChevronDown className="h-3.5 w-3.5" />
                ) : (
                  <ChevronRight className="h-3.5 w-3.5" />
                )}
                <span>历史已结束迭代（{closedSprints.length}）</span>
              </span>
              <span className="text-[11px] font-normal text-slate-400">
                可点击查看归档看板或燃尽图
              </span>
            </button>

            {closedExpanded && (
              <div className="divide-y divide-slate-100 border-t border-slate-100">
                {closedSprints.map((sp) => {
                  const isReopenConfirm =
                    confirmAction?.kind === 'reopen' && confirmAction.sprintId === sp.id;
                  return (
                    <div key={sp.id} className="space-y-2 px-4 py-2.5 text-xs">
                      <div className="flex flex-wrap items-center justify-between gap-2">
                        <div className="flex min-w-0 items-center gap-2">
                          <span className="truncate font-semibold text-slate-800">{sp.name}</span>
                          <SprintStatusPill status={sp.status} />
                          <span className="font-mono text-[11px] text-slate-400">
                            {sp.startDate} ~ {sp.endDate}
                          </span>
                        </div>
                        <div className="flex items-center gap-2">
                          <span className="font-mono text-[11px] text-emerald-700">
                            完成 {sp.completedPoints}/{sp.totalPoints} 点（{sp.completedTasks}/
                            {sp.totalTasks} 项）
                          </span>
                          {canWrite && onReopenSprint && !isReopenConfirm && (
                            <button
                              type="button"
                              disabled={hasActiveSprint || busyKey === `reopen:${sp.id}`}
                              title={
                                hasActiveSprint
                                  ? '已有进行中的迭代，请先结束或退回后再重新打开'
                                  : '将已结束的迭代重新打开为进行中'
                              }
                              data-testid={`reopen-sprint-${sp.id}`}
                              onClick={() => {
                                setRestoreRollover(true);
                                setConfirmAction({ kind: 'reopen', sprintId: sp.id });
                              }}
                              className="inline-flex cursor-pointer items-center gap-1 rounded-md border border-indigo-200 bg-indigo-50/80 px-2 py-0.5 text-[11px] font-semibold text-indigo-700 hover:bg-indigo-100 disabled:cursor-not-allowed disabled:opacity-45"
                            >
                              <RotateCcw className="h-3 w-3" />
                              <span>重新打开迭代</span>
                            </button>
                          )}
                          <button
                            type="button"
                            onClick={() => onOpenKanban(sp.id)}
                            className="cursor-pointer rounded-md border border-slate-200 px-2 py-0.5 text-[11px] font-medium text-slate-600 hover:bg-slate-50"
                          >
                            查看
                          </button>
                        </div>
                      </div>

                      {isReopenConfirm && onReopenSprint && (
                        <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-indigo-200 bg-indigo-50/70 px-3 py-2 text-[11px]">
                          <label className="inline-flex cursor-pointer items-center gap-1.5 font-medium text-indigo-900">
                            <input
                              type="checkbox"
                              checked={restoreRollover}
                              onChange={(e) => setRestoreRollover(e.target.checked)}
                              className="h-3.5 w-3.5 rounded border-indigo-300 text-indigo-600"
                            />
                            <span>同时还原结项顺延任务</span>
                          </label>
                          <div className="flex items-center gap-1.5">
                            <button
                              type="button"
                              disabled={busyKey === `reopen:${sp.id}`}
                              data-testid={`confirm-reopen-sprint-${sp.id}`}
                              onClick={() => {
                                const shouldRestore = restoreRollover;
                                setConfirmAction(null);
                                void runBusy(`reopen:${sp.id}`, () =>
                                  onReopenSprint(sp, shouldRestore)
                                );
                              }}
                              className="cursor-pointer rounded bg-indigo-600 px-2.5 py-0.5 font-semibold text-white hover:bg-indigo-700 disabled:opacity-50"
                            >
                              确认重开
                            </button>
                            <button
                              type="button"
                              onClick={() => setConfirmAction(null)}
                              className="cursor-pointer rounded border border-slate-200 bg-white px-2 py-0.5 font-medium text-slate-600 hover:bg-slate-50"
                            >
                              取消
                            </button>
                          </div>
                        </div>
                      )}
                    </div>
                  );
                })}
              </div>
            )}
          </div>
        )}
      </section>
    </div>
  );
};
