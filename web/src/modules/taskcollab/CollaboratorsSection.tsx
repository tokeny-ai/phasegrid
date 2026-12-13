import React, { useMemo, useRef, useState } from 'react';
import { Eye, EyeOff, Plus, Trash2, Users, X } from 'lucide-react';
import { apiRequest, PhaseGridApiError, useModuleApi } from '../useModuleApi';
import type { TaskDetailSectionProps } from '../registry';
import { useEscapeLayer } from '../../shared/escapeStack';
import { SelectDropdown } from '../../shared/SelectDropdown';
import { DEFAULT_AVATAR_COLOR } from '../../shared/statusTheme';
import { projectStore, useProjectStore } from '../../store/projectStore';
import type { WatchersResponse } from './types';

export const CollaboratorsSection: React.FC<TaskDetailSectionProps> = ({ task, project }) => {
  const users = useProjectStore((s) => s.users);
  const currentUser = useProjectStore((s) => s.currentUser);
  const canWrite = useProjectStore((s) => s.canWrite);
  const runtimeMode = useProjectStore((s) => s.runtimeMode);
  const offline = runtimeMode !== 'online';

  const [selectedCollabUserId, setSelectedCollabUserId] = useState('');
  const [allocPctDraft, setAllocPctDraft] = useState('50');
  const [editingAllocUserId, setEditingAllocUserId] = useState<string | null>(null);
  const [editingAllocVal, setEditingAllocVal] = useState('');
  const cancelAllocBlurRef = useRef(false);
  const [confirmRemoveUserId, setConfirmRemoveUserId] = useState<string | null>(null);
  const [collabBusy, setCollabBusy] = useState(false);

  const [selectedWatcherId, setSelectedWatcherId] = useState('');
  const [watcherBusy, setWatcherBusy] = useState(false);

  useEscapeLayer(
    editingAllocUserId !== null,
    () => {
      cancelAllocBlurRef.current = true;
      setEditingAllocUserId(null);
    },
    70
  );

  const watchersPath = offline
    ? null
    : `/api/v1/projects/${encodeURIComponent(project.id)}/tasks/${encodeURIComponent(task.id)}/watchers`;
  const { data: watchersData, loading: watchersLoading, reload: reloadWatchers } =
    useModuleApi<WatchersResponse>(watchersPath);

  const userById = useMemo(() => {
    const map = new Map(users.map((u) => [u.id, u]));
    return map;
  }, [users]);

  const existingCollabIds = useMemo(
    () => new Set(task.collaborators.map((c) => c.userId)),
    [task.collaborators]
  );

  const candidateCollaborators = useMemo(
    () =>
      users.filter(
        (u) => u.id !== task.assigneeId && !existingCollabIds.has(u.id)
      ),
    [users, task.assigneeId, existingCollabIds]
  );

  const watcherIds = watchersData?.watcherIds ?? [];
  const watcherList = useMemo(() => {
    if (watchersData?.watchers && watchersData.watchers.length > 0) {
      return watchersData.watchers;
    }
    return watcherIds.map((uid) => {
      const u = userById.get(uid);
      return {
        userId: uid,
        displayName: u?.name ?? '协作者',
        avatarColor: u?.avatarColor ?? DEFAULT_AVATAR_COLOR,
      };
    });
  }, [watchersData, watcherIds, userById]);

  const isSelfWatching = watcherIds.includes(currentUser.id);
  const watcherSet = useMemo(() => new Set(watcherIds), [watcherIds]);
  const candidateWatchers = useMemo(
    () => users.filter((u) => !watcherSet.has(u.id)),
    [users, watcherSet]
  );

  const handleAddCollaborator = async () => {
    if (!selectedCollabUserId || offline || collabBusy) return;
    const pct = Math.round(Number(allocPctDraft));
    if (!Number.isFinite(pct) || pct < 1 || pct > 100) {
      projectStore.pushToast('warning', '协作者投入比例须在 1% ~ 100% 之间');
      return;
    }
    setCollabBusy(true);
    try {
      await apiRequest(
        `/api/v1/projects/${encodeURIComponent(project.id)}/tasks/${encodeURIComponent(
          task.id
        )}/collaborators/${encodeURIComponent(selectedCollabUserId)}`,
        {
          method: 'PUT',
          body: { allocationPct: pct },
        }
      );
      setSelectedCollabUserId('');
      await projectStore.loadOnlineProjectSnapshot(project.id);
      projectStore.pushToast('success', '已添加任务协作者');
    } catch (err) {
      if (!projectStore.handleQuotaError(err)) {
        projectStore.pushToast(
          'error',
          err instanceof PhaseGridApiError ? err.message : '添加协作者失败'
        );
      }
    } finally {
      setCollabBusy(false);
    }
  };

  const handleUpdateCollaboratorAlloc = async (userId: string, currentPct: number) => {
    setEditingAllocUserId(null);
    if (offline || collabBusy) return;
    const pct = Math.round(Number(editingAllocVal));
    if (!Number.isFinite(pct) || pct < 1 || pct > 100) {
      projectStore.pushToast('warning', '协作者投入比例须在 1% ~ 100% 之间');
      return;
    }
    if (pct === currentPct) return;
    setCollabBusy(true);
    try {
      await apiRequest(
        `/api/v1/projects/${encodeURIComponent(project.id)}/tasks/${encodeURIComponent(
          task.id
        )}/collaborators/${encodeURIComponent(userId)}`,
        {
          method: 'PUT',
          body: { allocationPct: pct },
        }
      );
      await projectStore.loadOnlineProjectSnapshot(project.id);
      projectStore.pushToast('success', '已更新协作者投入比例');
    } catch (err) {
      if (!projectStore.handleQuotaError(err)) {
        projectStore.pushToast(
          'error',
          err instanceof PhaseGridApiError ? err.message : '更新协作者投入比例失败'
        );
      }
    } finally {
      setCollabBusy(false);
    }
  };

  const handleRemoveCollaborator = async (userId: string) => {
    if (offline || collabBusy) return;
    setCollabBusy(true);
    try {
      await apiRequest(
        `/api/v1/projects/${encodeURIComponent(project.id)}/tasks/${encodeURIComponent(
          task.id
        )}/collaborators/${encodeURIComponent(userId)}`,
        { method: 'DELETE' }
      );
      setConfirmRemoveUserId(null);
      await projectStore.loadOnlineProjectSnapshot(project.id);
      projectStore.pushToast('info', '已移除协作者');
    } catch (err) {
      projectStore.pushToast(
        'error',
        err instanceof PhaseGridApiError ? err.message : '移除协作者失败'
      );
    } finally {
      setCollabBusy(false);
    }
  };

  const handleToggleSelfWatch = async () => {
    if (offline || watcherBusy || !currentUser.id) return;
    setWatcherBusy(true);
    try {
      await apiRequest(
        `/api/v1/projects/${encodeURIComponent(project.id)}/tasks/${encodeURIComponent(
          task.id
        )}/watchers/${encodeURIComponent(currentUser.id)}`,
        { method: isSelfWatching ? 'DELETE' : 'PUT' }
      );
      reloadWatchers();
      projectStore.pushToast('success', isSelfWatching ? '已取消关注该任务' : '已关注该任务动态');
    } catch (err) {
      projectStore.pushToast(
        'error',
        err instanceof PhaseGridApiError ? err.message : '更新关注状态失败'
      );
    } finally {
      setWatcherBusy(false);
    }
  };

  const handleAddWatcher = async () => {
    if (!selectedWatcherId || offline || watcherBusy) return;
    setWatcherBusy(true);
    try {
      await apiRequest(
        `/api/v1/projects/${encodeURIComponent(project.id)}/tasks/${encodeURIComponent(
          task.id
        )}/watchers/${encodeURIComponent(selectedWatcherId)}`,
        { method: 'PUT' }
      );
      setSelectedWatcherId('');
      reloadWatchers();
      projectStore.pushToast('success', '已添加关注人');
    } catch (err) {
      projectStore.pushToast(
        'error',
        err instanceof PhaseGridApiError ? err.message : '添加关注人失败'
      );
    } finally {
      setWatcherBusy(false);
    }
  };

  const handleRemoveWatcher = async (userId: string) => {
    if (offline || watcherBusy) return;
    setWatcherBusy(true);
    try {
      await apiRequest(
        `/api/v1/projects/${encodeURIComponent(project.id)}/tasks/${encodeURIComponent(
          task.id
        )}/watchers/${encodeURIComponent(userId)}`,
        { method: 'DELETE' }
      );
      reloadWatchers();
    } catch (err) {
      projectStore.pushToast(
        'error',
        err instanceof PhaseGridApiError ? err.message : '移除关注人失败'
      );
    } finally {
      setWatcherBusy(false);
    }
  };

  return (
    <div className="space-y-3">
      {/* Collaborators sub-block */}
      <div className="space-y-2">
        <div className="flex items-center justify-between text-[11px]">
          <span className="inline-flex items-center gap-1 font-medium text-slate-600">
            <Users className="h-3.5 w-3.5 text-indigo-600" />
            任务协作者 ({task.collaborators.length})
          </span>
          <span className="text-[10px] text-slate-400">计入成员资源负载</span>
        </div>

        {task.isSummary ? (
          <div className="rounded-lg border border-dashed border-slate-200 px-2.5 py-2 text-[11px] text-slate-400">
            汇总父任务不可添加协作者，请在具体子任务上分配。
          </div>
        ) : (
          <>
            {task.collaborators.length === 0 ? (
              <div className="rounded-lg border border-dashed border-slate-200 px-2.5 py-2 text-center text-[11px] text-slate-400">
                暂无额外协作者
              </div>
            ) : (
              <div className="space-y-1.5">
                {task.collaborators.map((c) => {
                  const u = userById.get(c.userId);
                  const displayName = u?.name ?? c.userId;
                  const avatarColor = u?.avatarColor ?? DEFAULT_AVATAR_COLOR;
                  return (
                    <div
                      key={c.userId}
                      className="flex items-center justify-between gap-2 rounded-lg border border-slate-200 bg-white px-2.5 py-1.5"
                    >
                      <div className="flex min-w-0 items-center gap-2">
                        <span
                          style={{ backgroundColor: avatarColor }}
                          className="flex h-5 w-5 shrink-0 items-center justify-center rounded-full text-[10px] font-bold text-white"
                        >
                          {displayName.slice(0, 1)}
                        </span>
                        <span className="truncate text-xs font-medium text-slate-800">
                          {displayName}
                        </span>
                      </div>
                      <div className="flex shrink-0 items-center gap-1.5">
                        {editingAllocUserId === c.userId && canWrite && !offline ? (
                          <div className="relative w-14">
                            <input
                              type="number"
                              min={1}
                              max={100}
                              autoFocus
                              aria-label={`编辑 ${displayName} 投入比例`}
                              value={editingAllocVal}
                              onChange={(e) => setEditingAllocVal(e.target.value)}
                              onBlur={() => {
                                if (cancelAllocBlurRef.current) {
                                  cancelAllocBlurRef.current = false;
                                  return;
                                }
                                void handleUpdateCollaboratorAlloc(c.userId, c.allocationPct);
                              }}
                              onKeyDown={(e) => {
                                if (e.key === 'Enter') {
                                  cancelAllocBlurRef.current = false;
                                  e.currentTarget.blur();
                                } else if (e.key === 'Escape') {
                                  e.preventDefault();
                                  cancelAllocBlurRef.current = true;
                                  setEditingAllocUserId(null);
                                }
                              }}
                              className="h-6 w-full rounded border border-indigo-400 bg-white pr-3.5 pl-1.5 text-right font-mono text-[10px] font-semibold text-indigo-700 tabular-nums outline-none"
                            />
                            <span className="pointer-events-none absolute top-1/2 right-1 -translate-y-1/2 text-[9px] text-slate-400">
                              %
                            </span>
                          </div>
                        ) : canWrite && !offline ? (
                          <button
                            type="button"
                            disabled={collabBusy}
                            title="点击修改投入比例"
                            onClick={() => {
                              cancelAllocBlurRef.current = false;
                              setEditingAllocUserId(c.userId);
                              setEditingAllocVal(String(c.allocationPct));
                            }}
                            className="cursor-pointer rounded bg-indigo-50 px-1.5 py-0.5 font-mono text-[10px] font-semibold text-indigo-700 tabular-nums hover:bg-indigo-100"
                          >
                            {c.allocationPct}%
                          </button>
                        ) : (
                          <span className="rounded bg-indigo-50 px-1.5 py-0.5 font-mono text-[10px] font-semibold text-indigo-700 tabular-nums">
                            {c.allocationPct}%
                          </span>
                        )}
                        {canWrite && !offline && (
                          confirmRemoveUserId === c.userId ? (
                            <span className="inline-flex items-center gap-1 rounded border border-red-200 bg-red-50 px-1.5 py-0.5 text-[10px]">
                              <button
                                type="button"
                                disabled={collabBusy}
                                onClick={() => void handleRemoveCollaborator(c.userId)}
                                className="cursor-pointer font-semibold text-red-700 hover:underline disabled:opacity-40"
                              >
                                移除
                              </button>
                              <button
                                type="button"
                                onClick={() => setConfirmRemoveUserId(null)}
                                className="cursor-pointer text-slate-500 hover:text-slate-700"
                              >
                                取消
                              </button>
                            </span>
                          ) : (
                            <button
                              type="button"
                              disabled={collabBusy}
                              onClick={() => setConfirmRemoveUserId(c.userId)}
                              title="移除协作者"
                              className="cursor-pointer rounded p-0.5 text-slate-400 hover:bg-red-50 hover:text-red-600 disabled:opacity-40"
                            >
                              <Trash2 className="h-3.5 w-3.5" />
                            </button>
                          )
                        )}
                      </div>
                    </div>
                  );
                })}
              </div>
            )}

            {canWrite && !offline && candidateCollaborators.length > 0 && (
              <div className="flex items-center gap-1.5">
                <SelectDropdown
                  value={selectedCollabUserId}
                  onChange={setSelectedCollabUserId}
                  placeholder="选择空间成员..."
                  searchable={candidateCollaborators.length > 5}
                  size="sm"
                  className="min-w-0 flex-1"
                  minMenuWidth={180}
                  aria-label="选择协作者"
                  options={candidateCollaborators.map((u) => ({
                    value: u.id,
                    label: u.name,
                    avatar: { text: u.name, color: u.avatarColor || DEFAULT_AVATAR_COLOR },
                  }))}
                />
                <div className="relative w-16 shrink-0">
                  <input
                    type="number"
                    min={1}
                    max={100}
                    value={allocPctDraft}
                    onChange={(e) => setAllocPctDraft(e.target.value)}
                    aria-label="协作者投入比例"
                    className="h-8 w-full rounded-lg border border-slate-300 bg-white pr-4 pl-2 text-xs text-slate-800 tabular-nums outline-none focus:border-indigo-600"
                  />
                  <span className="pointer-events-none absolute top-1/2 right-1.5 -translate-y-1/2 text-[10px] text-slate-400">
                    %
                  </span>
                </div>
                <button
                  type="button"
                  disabled={!selectedCollabUserId || collabBusy}
                  onClick={() => void handleAddCollaborator()}
                  className="inline-flex h-8 shrink-0 cursor-pointer items-center gap-1 rounded-lg bg-indigo-600 px-2.5 text-[11px] font-semibold text-white hover:bg-indigo-500 disabled:opacity-40"
                >
                  <Plus className="h-3.5 w-3.5" />
                  添加
                </button>
              </div>
            )}
          </>
        )}
      </div>

      {/* Watchers sub-block */}
      <div className="space-y-2 border-t border-slate-100 pt-2.5">
        <div className="flex items-center justify-between gap-2">
          <span className="inline-flex items-center gap-1 text-[11px] font-medium text-slate-600">
            <Eye className="h-3.5 w-3.5 text-slate-500" />
            关注人 ({watcherList.length})
          </span>
          {!offline && (
            <button
              type="button"
              disabled={watcherBusy}
              onClick={() => void handleToggleSelfWatch()}
              className={`inline-flex cursor-pointer items-center gap-1 rounded-lg border px-2 py-1 text-[11px] font-medium transition-colors disabled:opacity-45 ${
                isSelfWatching
                  ? 'border-indigo-200 bg-indigo-50 text-indigo-700 hover:bg-indigo-100'
                  : 'border-slate-200 bg-white text-slate-700 hover:border-slate-300 hover:bg-slate-50'
              }`}
            >
              {isSelfWatching ? (
                <>
                  <EyeOff className="h-3 w-3" />
                  取消关注
                </>
              ) : (
                <>
                  <Eye className="h-3 w-3" />
                  关注
                </>
              )}
            </button>
          )}
        </div>

        {offline ? (
          <div className="text-[10px] text-slate-400">
            沙盒模式暂不保存关注人列表，登录在线项目后可用。
          </div>
        ) : watchersLoading && watcherList.length === 0 ? (
          <div className="py-1 text-[11px] text-slate-400">加载关注人...</div>
        ) : (
          <>
            {watcherList.length > 0 && (
              <div className="flex flex-wrap gap-1.5">
                {watcherList.map((w) => {
                  const canRemoveThis = canWrite || w.userId === currentUser.id;
                  return (
                    <span
                      key={w.userId}
                      className="inline-flex items-center gap-1.5 rounded-full border border-slate-200 bg-slate-50 py-0.5 pr-1.5 pl-1 text-[11px] text-slate-700"
                    >
                      <span
                        style={{ backgroundColor: w.avatarColor || DEFAULT_AVATAR_COLOR }}
                        className="flex h-4 w-4 items-center justify-center rounded-full text-[9px] font-bold text-white"
                      >
                        {w.displayName.slice(0, 1)}
                      </span>
                      <span className="max-w-[110px] truncate">{w.displayName}</span>
                      {canRemoveThis && (
                        <button
                          type="button"
                          disabled={watcherBusy}
                          onClick={() => void handleRemoveWatcher(w.userId)}
                          title="移出关注人"
                          className="cursor-pointer rounded-full p-0.5 text-slate-400 hover:bg-slate-200 hover:text-slate-700"
                        >
                          <X className="h-2.5 w-2.5" />
                        </button>
                      )}
                    </span>
                  );
                })}
              </div>
            )}

            {canWrite && candidateWatchers.length > 0 && (
              <div className="flex items-center gap-1.5">
                <SelectDropdown
                  value={selectedWatcherId}
                  onChange={setSelectedWatcherId}
                  placeholder="添加其他关注人..."
                  searchable={candidateWatchers.length > 5}
                  size="sm"
                  className="min-w-0 flex-1"
                  minMenuWidth={180}
                  aria-label="选择关注人"
                  options={candidateWatchers.map((u) => ({
                    value: u.id,
                    label: u.name,
                    avatar: { text: u.name, color: u.avatarColor || DEFAULT_AVATAR_COLOR },
                  }))}
                />
                <button
                  type="button"
                  disabled={!selectedWatcherId || watcherBusy}
                  onClick={() => void handleAddWatcher()}
                  className="inline-flex h-8 shrink-0 cursor-pointer items-center gap-1 rounded-lg border border-slate-300 bg-white px-2.5 text-[11px] font-medium text-slate-700 hover:bg-slate-50 disabled:opacity-40"
                >
                  <Plus className="h-3.5 w-3.5" />
                  添加
                </button>
              </div>
            )}
          </>
        )}
      </div>
    </div>
  );
};
