import React, { useEffect, useMemo, useState } from 'react';
import {
  Kanban,
  Layers,
  Loader2,
  Plus,
  RefreshCw,
  Timer,
  TrendingDown,
} from 'lucide-react';
import type { WorkbenchViewProps } from '../registry';
import { PhaseGridApiError, useModuleApi } from '../useModuleApi';
import { projectStore, useProjectStore } from '../../store/projectStore';
import type { TaskStatus } from '../../types/domain';
import {
  closeSprint,
  createSprint,
  deleteSprint,
  patchTaskStatus,
  removeSprintItem,
  reopenSprint,
  revertSprint,
  startSprint,
  updateSprint,
  upsertSprintItem,
} from './api';
import { CloseSprintModal } from './CloseSprintModal';
import { SprintChartsTab } from './SprintChartsTab';
import { SprintFormModal, type SprintFormValues } from './SprintFormModal';
import { SprintKanbanTab } from './SprintKanbanTab';
import { SprintPlanningTab } from './SprintPlanningTab';
import type { AgileSubTab, SprintBoardDTO, SprintDTO, UnfinishedAction } from './types';

const SUB_TABS: readonly {
  id: AgileSubTab;
  label: string;
  icon: React.ComponentType<{ className?: string }>;
}[] = [
  { id: 'planning', label: '迭代规划', icon: Layers },
  { id: 'board', label: '迭代看板', icon: Kanban },
  { id: 'charts', label: '燃尽与速率', icon: TrendingDown },
];

export const SprintWorkbenchView: React.FC<WorkbenchViewProps> = ({ project }) => {
  const canWrite = useProjectStore((s) => s.canWrite);
  const [subTab, setSubTab] = useState<AgileSubTab>('planning');
  const [selectedSprint, setSelectedSprint] = useState<{
    projectId: string;
    sprintId: string;
  } | null>(null);
  const [formOpen, setFormOpen] = useState(false);
  const [editingSprint, setEditingSprint] = useState<SprintDTO | null>(null);
  const [closingSprint, setClosingSprint] = useState<SprintDTO | null>(null);

  const selectedSprintId =
    selectedSprint && selectedSprint.projectId === project.id ? selectedSprint.sprintId : '';
  const setSelectedSprintId = (sprintId: string) => {
    setSelectedSprint(sprintId ? { projectId: project.id, sprintId } : null);
  };

  const boardPath = useMemo(() => {
    const base = `/api/v1/projects/${encodeURIComponent(project.id)}/sprints/board`;
    return selectedSprintId ? `${base}?sprintId=${encodeURIComponent(selectedSprintId)}` : base;
  }, [project.id, selectedSprintId]);

  const { data: board, error, loading, offline, reload } = useModuleApi<SprintBoardDTO>(boardPath, {
    followProject: true,
  });

  // Reset selected sprint cleanly when switching projects.
  useEffect(() => {
    setSelectedSprint(null);
  }, [project.id]);

  // Keep selectedSprintId aligned with server default when empty or deleted.
  const effectiveSprintId = useMemo(() => {
    if (!board) return selectedSprintId;
    if (selectedSprintId && board.sprints.some((sp) => sp.id === selectedSprintId)) {
      return selectedSprintId;
    }
    return board.selectedSprintId || board.activeSprintId || board.sprints[0]?.id || '';
  }, [board, selectedSprintId]);

  const planningSprints = useMemo(
    () => (board?.sprints ?? []).filter((sp) => sp.status === 'planning'),
    [board]
  );

  const suggestedName = useMemo(() => {
    const count = board?.sprints.length ?? 0;
    return `Sprint ${count + 1}`;
  }, [board]);

  const handleApiError = (err: unknown, fallback: string) => {
    if (projectStore.handleQuotaError(err)) return;
    const msg = err instanceof PhaseGridApiError ? err.message : fallback;
    projectStore.pushToast('error', msg);
  };

  const handleSaveSprint = async (values: SprintFormValues) => {
    if (editingSprint) {
      await updateSprint(project.id, editingSprint.id, values);
      projectStore.pushToast('success', `已更新迭代「${values.name}」`);
    } else {
      const created = await createSprint(project.id, values);
      setSelectedSprintId(created.id);
      projectStore.pushToast('success', `已创建迭代「${created.name}」`);
    }
    reload();
  };

  const handleDeleteSprint = async (sp: SprintDTO) => {
    try {
      await deleteSprint(project.id, sp.id);
      if (selectedSprintId === sp.id) setSelectedSprintId('');
      projectStore.pushToast('info', `已删除规划迭代「${sp.name}」`);
      reload();
    } catch (err) {
      handleApiError(err, '删除迭代失败');
    }
  };

  const handleStartSprint = async (sp: SprintDTO) => {
    try {
      await startSprint(project.id, sp.id);
      setSelectedSprintId(sp.id);
      projectStore.pushToast('success', `迭代「${sp.name}」已启动，已记录初始燃尽快照`);
      reload();
    } catch (err) {
      handleApiError(err, '启动迭代失败');
    }
  };

  const handleRevertSprint = async (sp: SprintDTO) => {
    try {
      await revertSprint(project.id, sp.id);
      projectStore.pushToast('info', `迭代「${sp.name}」已退回规划中`);
      reload();
    } catch (err) {
      handleApiError(err, '退回规划中失败');
    }
  };

  const handleReopenSprint = async (sp: SprintDTO, restoreRollover: boolean) => {
    try {
      const res = await reopenSprint(project.id, sp.id, restoreRollover);
      setSelectedSprintId(res.sprint.id);
      const suffix =
        res.restoredCount > 0 ? `，已还原 ${res.restoredCount} 项结项顺延任务` : '';
      projectStore.pushToast('success', `迭代「${res.sprint.name}」已重新打开${suffix}`);
      reload();
    } catch (err) {
      handleApiError(err, '重新打开迭代失败');
    }
  };

  const handleConfirmCloseSprint = async (
    action: UnfinishedAction,
    nextSprintId?: string
  ) => {
    if (!closingSprint) return;
    const res = await closeSprint(project.id, closingSprint.id, {
      unfinishedAction: action,
      nextSprintId,
    });
    const suffix =
      res.movedCount > 0
        ? action === 'next_sprint'
          ? `，已将 ${res.movedCount} 项未完成工作结转至下个迭代`
          : `，已将 ${res.movedCount} 项未完成工作移回待办池`
        : '';
    projectStore.pushToast('success', `迭代「${res.sprint.name}」已结束${suffix}`);
    if (action === 'next_sprint' && nextSprintId) {
      setSelectedSprintId(nextSprintId);
    }
    reload();
  };

  const handleAssignItem = async (sprintId: string, taskId: string, storyPoints?: number) => {
    try {
      await upsertSprintItem(
        project.id,
        sprintId,
        taskId,
        storyPoints !== undefined ? { storyPoints } : {}
      );
      reload();
    } catch (err) {
      handleApiError(err, '加入迭代失败');
    }
  };

  const handleRemoveItem = async (sprintId: string, taskId: string) => {
    try {
      await removeSprintItem(project.id, sprintId, taskId);
      reload();
    } catch (err) {
      handleApiError(err, '移回待办池失败');
    }
  };

  const handleUpdateStoryPoints = async (
    sprintId: string,
    taskId: string,
    storyPoints: number
  ) => {
    try {
      await upsertSprintItem(project.id, sprintId, taskId, { storyPoints });
      reload();
    } catch (err) {
      handleApiError(err, '更新故事点失败');
    }
  };

  const handleTransitionStatus = async (
    taskId: string,
    nextStatus: TaskStatus,
    blockedReason?: string
  ) => {
    try {
      await patchTaskStatus(project.id, taskId, nextStatus, blockedReason);
      await projectStore.loadOnlineProjectSnapshot(project.id);
      reload();
    } catch (err) {
      handleApiError(err, '更新任务状态失败');
    }
  };

  if (offline) {
    return (
      <div
        data-testid="sprint-workbench-view"
        className="flex h-full items-center justify-center bg-slate-50/60 p-8"
      >
        <div className="max-w-md rounded-2xl border border-dashed border-slate-300 bg-white p-6 text-center">
          <Timer className="mx-auto h-8 w-8 text-indigo-500" />
          <h3 className="mt-3 text-sm font-bold text-slate-900">敏捷迭代视图需要在线项目环境</h3>
          <p className="mt-1.5 text-xs text-slate-500">
            当前处于浏览器离线沙盒模式（不写入数据库）。切换到在线模式后，即可使用迭代规划、迭代看板、燃尽图与团队速率统计。
          </p>
          <button
            type="button"
            onClick={() => void projectStore.switchRuntimeMode('online')}
            className="mt-4 inline-flex h-8 cursor-pointer items-center gap-1.5 rounded-lg bg-indigo-600 px-3.5 text-xs font-semibold text-white hover:bg-indigo-700"
          >
            <span>切换到在线模式</span>
          </button>
        </div>
      </div>
    );
  }

  return (
    <div
      data-testid="sprint-workbench-view"
      className="flex h-full min-h-0 flex-col bg-slate-50/50"
    >
      {/* Top Sub-Navigation Header */}
      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-slate-200/90 bg-white px-4 py-2.5">
        <div className="flex items-center gap-3">
          <div className="flex items-center gap-1.5 text-sm font-bold text-slate-900">
            <Timer className="h-4 w-4 text-indigo-600" />
            <span>敏捷迭代</span>
          </div>

          <div
            role="tablist"
            aria-label="敏捷迭代子视图"
            className="inline-flex rounded-lg border border-slate-200/90 bg-slate-100/80 p-0.5 text-xs"
          >
            {SUB_TABS.map((tab) => {
              const Icon = tab.icon;
              const active = subTab === tab.id;
              return (
                <button
                  key={tab.id}
                  type="button"
                  role="tab"
                  aria-selected={active}
                  data-testid={`agile-subtab-${tab.id}`}
                  onClick={() => setSubTab(tab.id)}
                  className={`inline-flex cursor-pointer items-center gap-1.5 rounded-md px-3 py-1 font-semibold transition-all ${
                    active
                      ? 'bg-white text-indigo-700 shadow-2xs'
                      : 'text-slate-600 hover:text-slate-900'
                  }`}
                >
                  <Icon className="h-3.5 w-3.5" />
                  <span>{tab.label}</span>
                </button>
              );
            })}
          </div>
        </div>

        <div className="flex items-center gap-2">
          <button
            type="button"
            onClick={reload}
            title="刷新迭代数据"
            className="inline-flex h-8 w-8 cursor-pointer items-center justify-center rounded-lg border border-slate-200 bg-white text-slate-500 hover:bg-slate-50 hover:text-slate-800"
          >
            <RefreshCw className={`h-3.5 w-3.5 ${loading ? 'animate-spin' : ''}`} />
          </button>

          {canWrite && (
            <button
              type="button"
              onClick={() => {
                setEditingSprint(null);
                setFormOpen(true);
              }}
              data-testid="create-sprint-btn"
              className="inline-flex h-8 cursor-pointer items-center gap-1.5 rounded-lg bg-indigo-600 px-3 text-xs font-semibold text-white hover:bg-indigo-500"
            >
              <Plus className="h-3.5 w-3.5" />
              <span>新建迭代</span>
            </button>
          )}
        </div>
      </div>

      {/* Main Content Area */}
      <div className="min-h-0 flex-1 overflow-hidden">
        {loading && !board ? (
          <div className="flex h-full items-center justify-center gap-2 text-xs text-slate-400">
            <Loader2 className="h-4 w-4 animate-spin" />
            <span>加载迭代工作台...</span>
          </div>
        ) : error ? (
          <div className="m-4 rounded-xl border border-red-200 bg-red-50 p-4 text-xs text-red-700">
            加载迭代数据失败：{error.message}
          </div>
        ) : board ? (
          subTab === 'planning' ? (
            <SprintPlanningTab
              board={board}
              canWrite={canWrite}
              onCreateSprint={() => {
                setEditingSprint(null);
                setFormOpen(true);
              }}
              onEditSprint={(sp) => {
                setEditingSprint(sp);
                setFormOpen(true);
              }}
              onDeleteSprint={handleDeleteSprint}
              onStartSprint={handleStartSprint}
              onRevertSprint={handleRevertSprint}
              onReopenSprint={handleReopenSprint}
              onOpenCloseSprint={(sp) => setClosingSprint(sp)}
              onAssignItem={handleAssignItem}
              onRemoveItem={handleRemoveItem}
              onUpdateStoryPoints={handleUpdateStoryPoints}
              onOpenKanban={(sid) => {
                setSelectedSprintId(sid);
                setSubTab('board');
              }}
            />
          ) : subTab === 'board' ? (
            <SprintKanbanTab
              board={board}
              selectedSprintId={effectiveSprintId}
              canWrite={canWrite}
              onSelectSprint={setSelectedSprintId}
              onTransitionStatus={handleTransitionStatus}
            />
          ) : (
            <SprintChartsTab
              projectId={project.id}
              sprints={board.sprints}
              selectedSprintId={effectiveSprintId}
              onSelectSprint={setSelectedSprintId}
            />
          )
        ) : null}
      </div>

      {/* Create / Edit Sprint Modal */}
      <SprintFormModal
        open={formOpen}
        editingSprint={editingSprint}
        suggestedName={suggestedName}
        onClose={() => {
          setFormOpen(false);
          setEditingSprint(null);
        }}
        onSubmit={handleSaveSprint}
      />

      {/* Close Sprint Rollover Modal */}
      <CloseSprintModal
        open={closingSprint !== null}
        sprint={closingSprint}
        items={closingSprint ? board?.sprintItems[closingSprint.id] ?? [] : []}
        planningSprints={planningSprints}
        onClose={() => setClosingSprint(null)}
        onConfirm={handleConfirmCloseSprint}
      />
    </div>
  );
};
