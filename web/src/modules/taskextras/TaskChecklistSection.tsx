import React, { useEffect, useMemo, useRef, useState } from 'react';
import {
  ArrowDown,
  ArrowUp,
  BookmarkPlus,
  Calendar,
  Check,
  Loader2,
  Plus,
  Trash2,
  X,
} from 'lucide-react';
import { parseIsoDateToSlot, slotToIsoDate } from '../../calendar/bitsetCalendar';
import { useEscapeLayer } from '../../shared/escapeStack';
import { SelectDropdown } from '../../shared/SelectDropdown';
import { DEFAULT_AVATAR_COLOR } from '../../shared/statusTheme';
import { projectStore, useProjectStore } from '../../store/projectStore';
import type { TaskDetailSectionProps } from '../registry';
import { PhaseGridApiError, apiRequest, useModuleApi } from '../useModuleApi';
import {
  computeChecklistProgress,
  reorderChecklistIds,
  type ChecklistItemDTO,
  type ChecklistMutationDTO,
  type ChecklistViewDTO,
  type TaskTemplateDTO,
} from './types';

export const TaskChecklistSection: React.FC<TaskDetailSectionProps> = ({ task, project }) => {
  const users = useProjectStore((s) => s.users);
  const canWrite = useProjectStore((s) => s.canWrite);

  const endpoint = `/api/v1/projects/${encodeURIComponent(project.id)}/tasks/${encodeURIComponent(
    task.id
  )}/checklist`;
  const { data, error, loading, offline, reload } = useModuleApi<ChecklistViewDTO>(endpoint);

  const [items, setItems] = useState<ChecklistItemDTO[]>([]);
  const [driveProgress, setDriveProgress] = useState(false);
  const [newTitle, setNewTitle] = useState('');
  const [adding, setAdding] = useState(false);
  const [busyId, setBusyId] = useState<string | null>(null);
  const [editingId, setEditingId] = useState<string | null>(null);
  const [editingTitle, setEditingTitle] = useState('');
  const cancelEditBlurRef = useRef(false);

  useEscapeLayer(
    editingId !== null,
    () => {
      cancelEditBlurRef.current = true;
      setEditingId(null);
    },
    70
  );

  const syncProjectSnapshotIfDriven = (res?: {
    driveProgress?: boolean;
    taskStatus?: string;
    taskProgressPct?: number;
  }) => {
    if (
      driveProgress ||
      res?.driveProgress ||
      res?.taskStatus !== undefined ||
      res?.taskProgressPct !== undefined
    ) {
      void projectStore.loadOnlineProjectSnapshot(project.id);
    }
  };

  // Quick "Save as Task Template" inline panel state
  const [saveTplOpen, setSaveTplOpen] = useState(false);
  const [tplName, setTplName] = useState('');
  const [tplCategory, setTplCategory] = useState('');
  const [savingTpl, setSavingTpl] = useState(false);

  useEffect(() => {
    if (!data) return;
    setItems(data.items ?? []);
    setDriveProgress(Boolean(data.driveProgress));
  }, [data]);

  useEffect(() => {
    setNewTitle('');
    setEditingId(null);
    setSaveTplOpen(false);
    setTplName(task.title);
    setTplCategory('');
  }, [task.id, task.title]);

  const stats = useMemo(() => computeChecklistProgress(items), [items]);

  const assigneeOptions = useMemo(
    () => [
      { value: '', label: '未指派', dotColor: '#94A3B8' },
      ...users.map((u) => ({
        value: u.id,
        label: u.name,
        avatar: { text: u.name, color: u.avatarColor || DEFAULT_AVATAR_COLOR },
      })),
    ],
    [users]
  );

  const showErr = (err: unknown, fallback: string) => {
    const msg = err instanceof PhaseGridApiError ? err.message : fallback;
    projectStore.pushToast('error', msg);
  };

  const handleAdd = async (e: React.FormEvent) => {
    e.preventDefault();
    const title = newTitle.trim();
    if (!title || adding) return;
    setAdding(true);
    try {
      const res = await apiRequest<ChecklistMutationDTO>(endpoint, {
        method: 'POST',
        body: { title },
      });
      if (res.item) {
        setItems((prev) => [...prev, res.item!]);
      }
      setDriveProgress(res.driveProgress);
      setNewTitle('');
      syncProjectSnapshotIfDriven(res);
    } catch (err) {
      showErr(err, '添加清单项失败');
    } finally {
      setAdding(false);
    }
  };

  const handlePatchItem = async (
    item: ChecklistItemDTO,
    patch: {
      title?: string;
      done?: boolean;
      assigneeId?: string | null;
      dueSlot?: number | null;
    }
  ) => {
    setBusyId(item.id);
    try {
      const res = await apiRequest<ChecklistMutationDTO>(
        `${endpoint}/${encodeURIComponent(item.id)}`,
        {
          method: 'PATCH',
          body: patch,
        }
      );
      if (res.item) {
        setItems((prev) => prev.map((it) => (it.id === item.id ? res.item! : it)));
      }
      setDriveProgress(res.driveProgress);
      syncProjectSnapshotIfDriven(res);
    } catch (err) {
      showErr(err, '更新清单项失败');
    } finally {
      setBusyId(null);
    }
  };

  const handleDeleteItem = async (itemId: string) => {
    setBusyId(itemId);
    try {
      const res = await apiRequest<ChecklistMutationDTO>(
        `${endpoint}/${encodeURIComponent(itemId)}`,
        { method: 'DELETE' }
      );
      setItems((prev) => prev.filter((it) => it.id !== itemId));
      setDriveProgress(res.driveProgress);
      syncProjectSnapshotIfDriven(res);
    } catch (err) {
      showErr(err, '删除清单项失败');
    } finally {
      setBusyId(null);
    }
  };

  const handleMoveItem = async (fromIdx: number, toIdx: number) => {
    const nextIds = reorderChecklistIds(items, fromIdx, toIdx);
    const byId = new Map(items.map((it) => [it.id, it]));
    setItems(nextIds.map((id, idx) => ({ ...byId.get(id)!, position: idx })));
    try {
      const view = await apiRequest<ChecklistViewDTO>(
        `/api/v1/projects/${encodeURIComponent(project.id)}/tasks/${encodeURIComponent(
          task.id
        )}/checklists/reorder`,
        {
          method: 'PATCH',
          body: { itemIds: nextIds },
        }
      );
      setItems(view.items ?? []);
    } catch (err) {
      showErr(err, '调整清单顺序失败');
      reload();
    }
  };

  const handleToggleDriveProgress = async () => {
    if (!canWrite || task.isSummary) return;
    const next = !driveProgress;
    setDriveProgress(next);
    try {
      const view = await apiRequest<ChecklistViewDTO>(`${endpoint}/drive-progress`, {
        method: 'PUT',
        body: { driveProgress: next },
      });
      setDriveProgress(view.driveProgress);
      syncProjectSnapshotIfDriven(view);
      projectStore.pushToast(
        'success',
        next ? '已开启进度由检查清单自动驱动' : '已关闭检查清单进度自动联动'
      );
    } catch (err) {
      setDriveProgress(!next);
      showErr(err, '更新进度驱动设置失败');
    }
  };

  const handleSaveAsTemplate = async (e: React.FormEvent) => {
    e.preventDefault();
    if (savingTpl) return;
    setSavingTpl(true);
    try {
      const res = await apiRequest<{ template: TaskTemplateDTO }>(
        `/api/v1/projects/${encodeURIComponent(project.id)}/tasks/${encodeURIComponent(
          task.id
        )}/save-as-template`,
        {
          method: 'POST',
          body: {
            name: tplName.trim() || task.title,
            category: tplCategory.trim(),
          },
        }
      );
      projectStore.pushToast(
        'success',
        `已存为工作空间任务模板「${res.template?.name ?? (tplName.trim() || task.title)}」`
      );
      setSaveTplOpen(false);
    } catch (err) {
      showErr(err, '保存任务模板失败');
    } finally {
      setSavingTpl(false);
    }
  };

  if (offline) {
    return (
      <div className="rounded-lg border border-slate-200 bg-slate-50 px-3 py-2 text-[11px] text-slate-500">
        本地沙盒模式暂不支持检查清单云端持久化，请切换至在线模式使用。
      </div>
    );
  }

  return (
    <div className="space-y-2.5">
      {/* Progress bar + driveProgress switch + Save as Template CTA */}
      <div className="space-y-2 rounded-xl border border-slate-200 bg-slate-50/75 p-2.5">
        <div className="flex items-center justify-between gap-2">
          <div className="flex items-center gap-2 text-[11px] text-slate-600 tabular-nums">
            <span>
              已完成 <strong className="text-slate-900">{stats.done}</strong> / {stats.total}
            </span>
            <span className="rounded bg-indigo-50 px-1.5 py-0.5 font-semibold text-indigo-700">
              {stats.pct}%
            </span>
          </div>

          {canWrite && (
            <button
              type="button"
              data-testid="save-as-template-toggle"
              onClick={() => {
                setTplName(task.title);
                setSaveTplOpen((v) => !v);
              }}
              className="inline-flex cursor-pointer items-center gap-1 rounded-md border border-indigo-200 bg-white px-2 py-0.5 text-[11px] font-medium text-indigo-700 transition-colors hover:bg-indigo-50"
            >
              <BookmarkPlus className="h-3 w-3" />
              存为任务模板
            </button>
          )}
        </div>

        <div className="h-1.5 w-full overflow-hidden rounded-full bg-slate-200">
          <div
            className={`h-full rounded-full transition-all duration-200 ${
              stats.pct === 100 && stats.total > 0 ? 'bg-emerald-500' : 'bg-indigo-600'
            }`}
            style={{ width: `${stats.pct}%` }}
          />
        </div>

        <div className="flex items-center justify-between pt-0.5">
          <label
            className={`flex items-center gap-2 text-[11px] ${
              task.isSummary ? 'text-slate-400' : 'cursor-pointer text-slate-600'
            }`}
            title={
              task.isSummary
                ? '汇总父任务进度由子任务自动聚合，不支持由清单驱动'
                : '勾选清单项时自动按完成比例同步任务完成度'
            }
          >
            <button
              type="button"
              role="switch"
              aria-checked={driveProgress}
              aria-label="进度由清单驱动"
              data-testid="checklist-drive-progress-switch"
              disabled={!canWrite || task.isSummary}
              onClick={() => void handleToggleDriveProgress()}
              className={`relative inline-flex h-4 w-7 shrink-0 cursor-pointer items-center rounded-full transition-colors disabled:cursor-not-allowed disabled:opacity-45 ${
                driveProgress ? 'bg-indigo-600' : 'bg-slate-300'
              }`}
            >
              <span
                className={`inline-block h-3 w-3 rounded-full bg-white shadow-xs transition-transform ${
                  driveProgress ? 'translate-x-3.5' : 'translate-x-0.5'
                }`}
              />
            </button>
            <span>进度由清单驱动</span>
          </label>
          {loading && <Loader2 className="h-3 w-3 animate-spin text-slate-400" />}
        </div>
      </div>

      {/* Inline Save as Task Template Panel */}
      {saveTplOpen && canWrite && (
        <form
          onSubmit={(e) => void handleSaveAsTemplate(e)}
          className="space-y-2 rounded-xl border border-indigo-200 bg-indigo-50/50 p-2.5"
        >
          <div className="flex items-center justify-between text-[11px] font-semibold text-indigo-900">
            <span>保存当前任务（含子任务、清单与内部依赖）为模板</span>
            <button
              type="button"
              onClick={() => setSaveTplOpen(false)}
              className="cursor-pointer rounded p-0.5 text-slate-400 hover:text-slate-700"
            >
              <X className="h-3.5 w-3.5" />
            </button>
          </div>
          <div className="grid grid-cols-2 gap-1.5">
            <input
              type="text"
              maxLength={120}
              required
              value={tplName}
              onChange={(e) => setTplName(e.target.value)}
              placeholder="模板名称"
              className="rounded-lg border border-indigo-200 bg-white px-2 py-1 text-xs text-slate-800 outline-none focus:border-indigo-500"
            />
            <input
              type="text"
              maxLength={60}
              value={tplCategory}
              onChange={(e) => setTplCategory(e.target.value)}
              placeholder="分类（可选，如 研发交付）"
              className="rounded-lg border border-indigo-200 bg-white px-2 py-1 text-xs text-slate-800 outline-none focus:border-indigo-500"
            />
          </div>
          <div className="flex justify-end gap-1.5">
            <button
              type="button"
              onClick={() => setSaveTplOpen(false)}
              className="cursor-pointer rounded-lg border border-slate-200 bg-white px-2.5 py-1 text-[11px] text-slate-600 hover:bg-slate-50"
            >
              取消
            </button>
            <button
              type="submit"
              disabled={savingTpl}
              className="cursor-pointer rounded-lg bg-indigo-600 px-2.5 py-1 text-[11px] font-semibold text-white hover:bg-indigo-500 disabled:opacity-50"
            >
              {savingTpl ? '保存中...' : '保存模板'}
            </button>
          </div>
        </form>
      )}

      {error && (
        <div className="rounded-lg border border-red-200 bg-red-50 px-2.5 py-1.5 text-[11px] text-red-700">
          加载检查清单失败：{error.message}
        </div>
      )}

      {/* Checklist items */}
      {items.length > 0 && (
        <div className="space-y-1.5">
          {items.map((item, idx) => {
            const isBusy = busyId === item.id;
            const isEditing = editingId === item.id;
            return (
              <div
                key={item.id}
                data-testid={`checklist-item-${item.id}`}
                className={`group rounded-lg border p-2 transition-colors ${
                  item.done
                    ? 'border-slate-200/80 bg-slate-50/70'
                    : 'border-slate-200 bg-white hover:border-slate-300'
                }`}
              >
                <div className="flex items-start gap-2">
                  <button
                    type="button"
                    disabled={!canWrite || isBusy}
                    aria-label={item.done ? '取消勾选' : '勾选完成'}
                    onClick={() => void handlePatchItem(item, { done: !item.done })}
                    className={`mt-0.5 flex h-4 w-4 shrink-0 cursor-pointer items-center justify-center rounded border transition-colors disabled:cursor-not-allowed ${
                      item.done
                        ? 'border-emerald-600 bg-emerald-600 text-white'
                        : 'border-slate-300 bg-white hover:border-indigo-500'
                    }`}
                  >
                    {item.done && <Check className="h-3 w-3 stroke-[2.5]" />}
                  </button>

                  <div className="min-w-0 flex-1">
                    {isEditing ? (
                      <input
                        type="text"
                        maxLength={200}
                        autoFocus
                        value={editingTitle}
                        onChange={(e) => setEditingTitle(e.target.value)}
                        onBlur={() => {
                          if (cancelEditBlurRef.current) {
                            cancelEditBlurRef.current = false;
                            return;
                          }
                          const next = editingTitle.trim();
                          setEditingId(null);
                          if (next && next !== item.title) {
                            void handlePatchItem(item, { title: next });
                          }
                        }}
                        onKeyDown={(e) => {
                          if (e.key === 'Enter') {
                            cancelEditBlurRef.current = false;
                            e.currentTarget.blur();
                          } else if (e.key === 'Escape') {
                            e.preventDefault();
                            cancelEditBlurRef.current = true;
                            setEditingId(null);
                          }
                        }}
                        className="w-full rounded border border-indigo-400 bg-white px-1.5 py-0.5 text-xs text-slate-900 outline-none"
                      />
                    ) : (
                      <div
                        onClick={() => {
                          if (!canWrite) return;
                          cancelEditBlurRef.current = false;
                          setEditingId(item.id);
                          setEditingTitle(item.title);
                        }}
                        className={`break-words text-xs leading-snug ${
                          canWrite ? 'cursor-text' : ''
                        } ${item.done ? 'text-slate-400 line-through' : 'text-slate-800'}`}
                      >
                        {item.title}
                      </div>
                    )}

                    {/* Item metadata bar: Assignee SelectDropdown + Due Date picker */}
                    <div className="mt-1.5 flex flex-wrap items-center gap-1.5">
                      <SelectDropdown
                        disabled={!canWrite || isBusy}
                        value={item.assigneeId ?? ''}
                        onChange={(v) =>
                          void handlePatchItem(item, { assigneeId: v ? v : null })
                        }
                        size="xs"
                        variant="pill"
                        searchable={users.length > 5}
                        minMenuWidth={148}
                        aria-label="清单项负责人"
                        options={assigneeOptions}
                      />

                      <div className="inline-flex items-center gap-1 rounded-md border border-slate-200 bg-white px-1.5 py-0.5 text-[10.5px] text-slate-600">
                        <Calendar className="h-3 w-3 shrink-0 text-slate-400" />
                        <input
                          type="date"
                          aria-label="清单项到期日"
                          disabled={!canWrite || isBusy}
                          value={item.dueSlot !== undefined ? slotToIsoDate(item.dueSlot) : ''}
                          onChange={(e) => {
                            const raw = e.target.value;
                            void handlePatchItem(item, {
                              dueSlot: raw ? parseIsoDateToSlot(raw, 'PM') : null,
                            });
                          }}
                          className="w-[104px] bg-transparent text-[10.5px] text-slate-700 outline-none disabled:cursor-not-allowed"
                        />
                        {item.dueSlot !== undefined && canWrite && (
                          <button
                            type="button"
                            title="清除到期日"
                            onClick={() => void handlePatchItem(item, { dueSlot: null })}
                            className="cursor-pointer text-slate-400 hover:text-slate-700"
                          >
                            <X className="h-2.5 w-2.5" />
                          </button>
                        )}
                      </div>
                    </div>
                  </div>

                  {canWrite && (
                    <div className="flex shrink-0 items-center gap-0.5 opacity-80 transition-opacity group-hover:opacity-100">
                      {items.length > 1 && (
                        <>
                          <button
                            type="button"
                            disabled={idx === 0 || isBusy}
                            title="上移"
                            onClick={() => void handleMoveItem(idx, idx - 1)}
                            className="cursor-pointer rounded p-0.5 text-slate-400 hover:bg-slate-100 hover:text-slate-700 disabled:opacity-30"
                          >
                            <ArrowUp className="h-3 w-3" />
                          </button>
                          <button
                            type="button"
                            disabled={idx === items.length - 1 || isBusy}
                            title="下移"
                            onClick={() => void handleMoveItem(idx, idx + 1)}
                            className="cursor-pointer rounded p-0.5 text-slate-400 hover:bg-slate-100 hover:text-slate-700 disabled:opacity-30"
                          >
                            <ArrowDown className="h-3 w-3" />
                          </button>
                        </>
                      )}
                      <button
                        type="button"
                        disabled={isBusy}
                        title="删除清单项"
                        onClick={() => void handleDeleteItem(item.id)}
                        className="cursor-pointer rounded p-0.5 text-slate-400 hover:bg-red-50 hover:text-red-600 disabled:opacity-40"
                      >
                        <Trash2 className="h-3.5 w-3.5" />
                      </button>
                    </div>
                  )}
                </div>
              </div>
            );
          })}
        </div>
      )}

      {/* Add item inline */}
      {canWrite && (
        <form onSubmit={(e) => void handleAdd(e)} className="flex items-center gap-1.5">
          <input
            type="text"
            maxLength={200}
            value={newTitle}
            onChange={(e) => setNewTitle(e.target.value)}
            placeholder="添加检查清单项，按 Enter 确认..."
            className="min-w-0 flex-1 rounded-lg border border-slate-200 bg-white px-2.5 py-1.5 text-xs text-slate-800 outline-none focus:border-indigo-500"
          />
          <button
            type="submit"
            disabled={!newTitle.trim() || adding}
            className="inline-flex h-7 shrink-0 cursor-pointer items-center gap-1 rounded-lg bg-indigo-600 px-2.5 text-xs font-medium text-white hover:bg-indigo-500 disabled:opacity-40"
          >
            {adding ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Plus className="h-3.5 w-3.5" />}
            添加
          </button>
        </form>
      )}
    </div>
  );
};
