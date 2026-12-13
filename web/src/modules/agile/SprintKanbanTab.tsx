import React, { useMemo, useState } from 'react';
import { AlertOctagon, Filter, Loader2, Search, User } from 'lucide-react';
import { BlockedReasonModal } from '../../overlays/EnterpriseWorkflowModals';
import { SelectDropdown, type SelectOption } from '../../shared/SelectDropdown';
import { DEFAULT_AVATAR_COLOR } from '../../shared/statusTheme';
import { projectStore, useProjectStore } from '../../store/projectStore';
import {
  ALLOWED_TASK_TRANSITIONS,
  ITEM_TYPE_UI_META,
  PRIORITY_UI_BADGE,
  STATUS_UI_META,
  type TaskItemType,
  type TaskStatus,
} from '../../types/domain';
import { BugSeverityPill, ItemTypeBadge, SprintStatusPill } from './AgileBadges';
import {
  ITEM_TYPE_ORDER,
  SPRINT_KANBAN_COLUMNS,
  type SprintBoardDTO,
  type SprintItemDTO,
  type SprintKanbanColumnId,
} from './types';
import {
  canTransitionTaskStatus,
  computeSprintCompletionPct,
  filterSprintItems,
  groupSprintItemsByColumn,
} from './utils';

interface SprintKanbanTabProps {
  board: SprintBoardDTO;
  selectedSprintId: string;
  canWrite: boolean;
  onSelectSprint: (sprintId: string) => void;
  onTransitionStatus: (
    taskId: string,
    nextStatus: TaskStatus,
    blockedReason?: string
  ) => Promise<void>;
}

export const SprintKanbanTab: React.FC<SprintKanbanTabProps> = ({
  board,
  selectedSprintId,
  canWrite,
  onSelectSprint,
  onTransitionStatus,
}) => {
  const users = useProjectStore((s) => s.users);
  const [itemTypeFilter, setItemTypeFilter] = useState<'all' | TaskItemType>('all');
  const [assigneeFilter, setAssigneeFilter] = useState<string>('all');
  const [search, setSearch] = useState('');
  const [draggingItem, setDraggingItem] = useState<SprintItemDTO | null>(null);
  const [hoverCol, setHoverCol] = useState<SprintKanbanColumnId | null>(null);
  const [updatingTaskId, setUpdatingTaskId] = useState<string | null>(null);
  const [blockingTarget, setBlockingTarget] = useState<SprintItemDTO | null>(null);

  const selectedSprint = useMemo(
    () => board.sprints.find((sp) => sp.id === selectedSprintId) ?? null,
    [board.sprints, selectedSprintId]
  );

  const sprintOptions = useMemo<SelectOption<string>[]>(
    () =>
      board.sprints.map((sp) => ({
        value: sp.id,
        label: sp.name,
        description: `${sp.startDate} ~ ${sp.endDate}`,
        dotColor:
          sp.status === 'active'
            ? '#4F46E5'
            : sp.status === 'closed'
            ? '#10B981'
            : '#64748B',
      })),
    [board.sprints]
  );

  const assigneeOptions = useMemo<SelectOption<string>[]>(
    () => [
      { value: 'all', label: '全部成员' },
      { value: '__unassigned__', label: '未指派', dotColor: '#D97706' },
      ...users.map((u) => ({
        value: u.id,
        label: u.name,
        avatar: { text: u.name.slice(0, 1), color: u.avatarColor || DEFAULT_AVATAR_COLOR },
      })),
    ],
    [users]
  );

  const rawItems = useMemo(() => {
    if (!selectedSprintId) return [];
    return board.sprintItems[selectedSprintId] ?? board.selectedItems ?? [];
  }, [board, selectedSprintId]);

  const filteredItems = useMemo(
    () => filterSprintItems(rawItems, itemTypeFilter, search, assigneeFilter),
    [rawItems, itemTypeFilter, search, assigneeFilter]
  );

  const columnsMap = useMemo(
    () => groupSprintItemsByColumn(filteredItems),
    [filteredItems]
  );

  const isClosed = selectedSprint?.status === 'closed';
  const editable = canWrite && !isClosed;

  const executeTransition = async (
    taskId: string,
    targetStatus: TaskStatus,
    blockedReason?: string
  ) => {
    setUpdatingTaskId(taskId);
    try {
      await onTransitionStatus(taskId, targetStatus, blockedReason);
    } finally {
      setUpdatingTaskId(null);
    }
  };

  const handleStatusChange = async (item: SprintItemDTO, targetStatus: TaskStatus) => {
    if (!editable || updatingTaskId || item.status === targetStatus) return;
    if (!canTransitionTaskStatus(item.status, targetStatus)) {
      const fromLabel = STATUS_UI_META[item.status]?.label ?? item.status;
      const toLabel = STATUS_UI_META[targetStatus]?.label ?? targetStatus;
      projectStore.pushToast(
        'warning',
        `工作项当前为「${fromLabel}」，请按状态流转规则变更，不能直接切换为「${toLabel}」`
      );
      return;
    }
    if (targetStatus === 'blocked') {
      setBlockingTarget(item);
      return;
    }
    await executeTransition(item.taskId, targetStatus);
  };

  if (board.sprints.length === 0) {
    return (
      <div className="flex h-full items-center justify-center p-8 text-xs text-slate-400">
        请先在「迭代规划」中创建并排入工作项，即可在此使用迭代看板。
      </div>
    );
  }

  const completionPct = selectedSprint ? computeSprintCompletionPct(selectedSprint) : 0;

  return (
    <div data-testid="sprint-kanban-tab" className="flex h-full min-h-0 flex-col">
      {/* Toolbar */}
      <div className="flex flex-wrap items-center gap-2.5 border-b border-slate-200/80 bg-white px-4 py-2.5">
        <SelectDropdown
          value={selectedSprintId}
          options={sprintOptions}
          onChange={onSelectSprint}
          placeholder="选择迭代"
          aria-label="选择看板迭代"
          data-testid="kanban-sprint-select"
          minMenuWidth={220}
          className="w-52"
        />

        {selectedSprint && <SprintStatusPill status={selectedSprint.status} />}

        <div className="hidden h-4 w-px bg-slate-200 sm:block" />

        {/* Item-type pills */}
        <div className="flex items-center gap-1">
          <Filter className="mr-0.5 h-3.5 w-3.5 text-slate-400" />
          <button
            type="button"
            onClick={() => setItemTypeFilter('all')}
            className={`cursor-pointer rounded-md px-2 py-1 text-[11px] font-semibold ${
              itemTypeFilter === 'all'
                ? 'bg-slate-800 text-white'
                : 'bg-slate-100 text-slate-600 hover:bg-slate-200/70'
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
                className="cursor-pointer rounded-md px-2 py-1 text-[11px] font-semibold"
              >
                {meta.label}
              </button>
            );
          })}
        </div>

        <SelectDropdown
          value={assigneeFilter}
          options={assigneeOptions}
          onChange={setAssigneeFilter}
          leadingIcon={<User className="h-3.5 w-3.5 text-slate-400" />}
          aria-label="按负责人筛选"
          minMenuWidth={160}
          className="w-36"
        />

        <div className="relative min-w-[160px] flex-1 max-w-[240px]">
          <Search className="pointer-events-none absolute top-1/2 left-2.5 h-3.5 w-3.5 -translate-y-1/2 text-slate-400" />
          <input
            type="text"
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            placeholder="搜索看板工作项..."
            className="h-8 w-full rounded-lg border border-slate-200 bg-slate-50 pr-2.5 pl-8 text-xs text-slate-800 outline-none focus:border-indigo-500 focus:bg-white"
          />
        </div>

        {selectedSprint && (
          <div className="ml-auto flex items-center gap-3 text-[11px] text-slate-500">
            <span className="font-mono">
              故事点{' '}
              <strong className="text-slate-800">{selectedSprint.completedPoints}</strong>/
              {selectedSprint.totalPoints}
            </span>
            <span className="rounded-full bg-indigo-50 px-2 py-0.5 font-mono font-bold text-indigo-700">
              {completionPct}%
            </span>
          </div>
        )}
      </div>

      {/* 4-Column Board */}
      <div className="grid min-h-0 flex-1 grid-cols-1 gap-3.5 overflow-x-auto p-4 md:grid-cols-2 xl:grid-cols-4">
        {SPRINT_KANBAN_COLUMNS.map((col) => {
          const colItems = columnsMap[col.id];
          const colPoints = colItems.reduce((acc, it) => acc + it.storyPoints, 0);
          const isHover = hoverCol === col.id;
          const canDropHere =
            editable &&
            draggingItem !== null &&
            canTransitionTaskStatus(draggingItem.status, col.id);

          return (
            <div
              key={col.id}
              data-testid={`sprint-kanban-col-${col.id}`}
              onDragOver={(e) => {
                if (!editable || !draggingItem) return;
                e.preventDefault();
                setHoverCol(col.id);
              }}
              onDragLeave={() => {
                if (hoverCol === col.id) setHoverCol(null);
              }}
              onDrop={(e) => {
                e.preventDefault();
                setHoverCol(null);
                if (!draggingItem) return;
                const item = draggingItem;
                setDraggingItem(null);
                void handleStatusChange(item, col.id);
              }}
              className={`flex min-h-[280px] flex-col overflow-hidden rounded-xl border bg-slate-50/70 transition-all ${
                isHover && canDropHere
                  ? 'border-indigo-500 ring-2 ring-indigo-500/20'
                  : isHover && !canDropHere
                  ? 'border-amber-400 ring-2 ring-amber-400/20'
                  : 'border-slate-200/90'
              }`}
            >
              {/* Column Header */}
              <div
                style={{ backgroundColor: col.accentBg }}
                className="flex items-center justify-between border-b border-slate-200/70 px-3.5 py-2.5"
              >
                <div className="flex items-center gap-2">
                  <span
                    style={{ backgroundColor: col.dotColor }}
                    className="h-2 w-2 rounded-full"
                  />
                  <span className="text-xs font-bold text-slate-800">{col.label}</span>
                  <span className="rounded-full bg-white/90 px-1.5 py-0.5 font-mono text-[10px] font-bold text-slate-600 ring-1 ring-slate-200/80">
                    {colItems.length}
                  </span>
                </div>
                <span className="font-mono text-[11px] font-semibold text-slate-500">
                  {colPoints} 点
                </span>
              </div>

              {/* Column Cards */}
              <div className="flex-1 space-y-2.5 overflow-y-auto p-2.5">
                {colItems.length === 0 ? (
                  <div className="rounded-lg border border-dashed border-slate-200 bg-white/50 py-8 text-center text-[11px] text-slate-400">
                    暂无工作项
                  </div>
                ) : (
                  colItems.map((item) => {
                    const pri = PRIORITY_UI_BADGE[item.priority] ?? PRIORITY_UI_BADGE.medium;
                    const allowedNext = ALLOWED_TASK_TRANSITIONS[item.status] ?? [];
                    const selectableStatuses: TaskStatus[] = [
                      item.status,
                      ...allowedNext.filter((st) => st !== item.status && st !== 'cancelled'),
                    ];
                    const statusOptions: SelectOption<TaskStatus>[] = selectableStatuses.map(
                      (st) => {
                        const meta = STATUS_UI_META[st];
                        return {
                          value: st,
                          label: meta.label,
                          dotColor: meta.dot,
                          badgeStyle: { bg: meta.bg, color: meta.color },
                        };
                      }
                    );
                    const isBusy = updatingTaskId === item.taskId;

                    return (
                      <article
                        key={item.taskId}
                        draggable={editable}
                        onDragStart={() => setDraggingItem(item)}
                        onDragEnd={() => {
                          setDraggingItem(null);
                          setHoverCol(null);
                        }}
                        className="group rounded-xl border border-slate-200/90 bg-white p-3 text-xs shadow-2xs transition-all hover:border-indigo-300 hover:shadow-sm"
                      >
                        <div className="flex items-start justify-between gap-1.5">
                          <div className="flex flex-wrap items-center gap-1">
                            <ItemTypeBadge itemType={item.itemType} />
                            {item.itemType === 'bug' && (
                              <BugSeverityPill severity={item.bugSeverity} />
                            )}
                          </div>
                          <span
                            style={{
                              backgroundColor: pri.bg,
                              color: pri.color,
                              borderColor: pri.border,
                            }}
                            className="shrink-0 rounded border px-1.5 py-0.5 text-[10px] font-bold"
                          >
                            {pri.short}
                          </span>
                        </div>

                        <button
                          type="button"
                          onClick={() => projectStore.openTaskDrawer(item.taskId)}
                          className="mt-2 block w-full cursor-pointer text-left text-[13px] font-semibold leading-snug text-slate-900 hover:text-indigo-600"
                        >
                          {item.title}
                        </button>

                        {item.itemType === 'bug' && item.bugFoundVersion && (
                          <div className="mt-1.5 text-[10px] text-slate-500">
                            发现版本：
                            <span className="font-mono font-semibold text-slate-700">
                              {item.bugFoundVersion}
                            </span>
                          </div>
                        )}

                        {item.status === 'blocked' && (
                          <div className="mt-2 flex items-center justify-between gap-1.5 rounded-md border border-red-200 bg-red-50 px-2 py-1 text-[10px] font-semibold text-red-700">
                            <span className="flex items-center gap-1">
                              <AlertOctagon className="h-3 w-3 shrink-0" />
                              <span>受阻挂起</span>
                            </span>
                            {editable && (
                              <button
                                type="button"
                                disabled={isBusy}
                                data-testid={`unblock-task-${item.taskId}`}
                                onClick={() => void handleStatusChange(item, 'in_progress')}
                                className="cursor-pointer rounded bg-white px-1.5 py-0.5 text-[10px] font-semibold text-emerald-700 ring-1 ring-emerald-200 hover:bg-emerald-50 disabled:opacity-50"
                              >
                                解除阻塞
                              </button>
                            )}
                          </div>
                        )}

                        {/* Progress bar */}
                        <div className="mt-2.5 flex items-center gap-2">
                          <div className="h-1 flex-1 overflow-hidden rounded-full bg-slate-100">
                            <div
                              style={{ width: `${item.progressPct}%` }}
                              className={`h-full rounded-full ${
                                item.status === 'done' ? 'bg-emerald-500' : 'bg-indigo-500'
                              }`}
                            />
                          </div>
                          <span className="font-mono text-[10px] text-slate-400">
                            {item.progressPct}%
                          </span>
                        </div>

                        {/* Card Footer */}
                        <div className="mt-2.5 flex items-center justify-between gap-2 border-t border-slate-100 pt-2">
                          <div className="flex items-center gap-1.5">
                            {item.assigneeName ? (
                              <span
                                title={item.assigneeName}
                                className="inline-flex items-center gap-1 text-[11px] text-slate-600"
                              >
                                <span
                                  style={{
                                    backgroundColor: item.assigneeColor || DEFAULT_AVATAR_COLOR,
                                  }}
                                  className="flex h-4.5 w-4.5 items-center justify-center rounded-full text-[9px] font-bold text-white"
                                >
                                  {item.assigneeName.slice(0, 1)}
                                </span>
                                <span className="max-w-[72px] truncate">{item.assigneeName}</span>
                              </span>
                            ) : (
                              <span className="text-[11px] text-slate-400">未指派</span>
                            )}
                            <span className="rounded-full bg-indigo-50 px-1.5 py-0.5 font-mono text-[10px] font-bold text-indigo-700">
                              {item.storyPoints}pt
                            </span>
                          </div>

                          <div className="flex items-center gap-1">
                            {isBusy && (
                              <Loader2 className="h-3 w-3 animate-spin text-indigo-600" />
                            )}
                            <SelectDropdown
                              value={item.status}
                              options={statusOptions}
                              disabled={!editable || isBusy}
                              size="xs"
                              variant="badge"
                              align="right"
                              minMenuWidth={128}
                              aria-label={`变更 ${item.title} 状态`}
                              onChange={(st) => void handleStatusChange(item, st)}
                            />
                          </div>
                        </div>
                      </article>
                    );
                  })
                )}
              </div>
            </div>
          );
        })}
      </div>

      <BlockedReasonModal
        open={blockingTarget !== null}
        taskTitle={blockingTarget?.title ?? ''}
        onClose={() => setBlockingTarget(null)}
        onConfirm={(reason) => {
          if (!blockingTarget) return;
          const target = blockingTarget;
          setBlockingTarget(null);
          void executeTransition(target.taskId, 'blocked', reason);
        }}
      />
    </div>
  );
};
