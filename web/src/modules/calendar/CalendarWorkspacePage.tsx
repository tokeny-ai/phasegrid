import React, { useMemo, useState } from 'react';
import {
  CalendarDays,
  Check,
  Loader2,
  Pencil,
  Plus,
  RefreshCw,
  Star,
  Trash2,
  WifiOff,
  X,
} from 'lucide-react';
import type { WorkspaceSidebarPageProps } from '../registry';
import { PhaseGridApiError, useModuleApi } from '../useModuleApi';
import { SelectDropdown, type SelectOption } from '../../shared/SelectDropdown';
import { projectStore, useProjectStore } from '../../store/projectStore';
import {
  createWorkspaceCalendar,
  deleteWorkspaceCalendar,
  updateWorkspaceCalendar,
  workspaceCalendarsPath,
} from './api';
import {
  CalendarEditorPanel,
  WorkweekChips,
  WorkweekToggles,
  type CalendarDraft,
} from './CalendarEditor';
import {
  calendarDeleteBlockReason,
  decideCalendarEdit,
  describeDeleteRefusal,
  describeWorkweek,
} from './model';
import { useSharedCalendarPrompt } from './SharedCalendarPrompt';
import type { WorkspaceCalendarDTO, WorkspaceCalendarListResponse } from './types';

const NAME_MAX = 64;

function errorText(err: unknown, fallback: string): string {
  return err instanceof PhaseGridApiError ? err.message : fallback;
}

/** Reloads the open project when the calendar it runs on changed, so the gantt reflects it. */
async function refreshOpenProjectIfUsing(calendarId: string, summary: string, prevEndSlot: number) {
  const st = projectStore.getState();
  if (st.runtimeMode !== 'online' || !st.projectMeta.id || st.calendarConfig.id !== calendarId) return;
  await projectStore.refreshAfterCalendarChange(summary, prevEndSlot);
}

interface CreateCalendarFormProps {
  calendars: readonly WorkspaceCalendarDTO[];
  onCreate: (input: { name: string; workweekMask: number; baseCalendarId: string; setAsDefault: boolean }) => Promise<boolean>;
  onCancel: () => void;
}

const CreateCalendarForm: React.FC<CreateCalendarFormProps> = ({ calendars, onCreate, onCancel }) => {
  const [name, setName] = useState('');
  const [mask, setMask] = useState(62);
  const [baseId, setBaseId] = useState('');
  const [setAsDefault, setSetAsDefault] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState('');

  const baseOptions: SelectOption<string>[] = useMemo(
    () => [
      { value: '', label: '不复制（无例外日期）' },
      ...calendars.map((c) => ({
        value: c.id,
        label: `复制「${c.name}」的例外日期`,
        description: `例外 ${c.overrideCount} 天`,
      })),
    ],
    [calendars]
  );

  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    const trimmed = name.trim();
    if (!trimmed) {
      setError('请输入日历名称');
      return;
    }
    setSubmitting(true);
    setError('');
    const ok = await onCreate({ name: trimmed, workweekMask: mask, baseCalendarId: baseId, setAsDefault });
    setSubmitting(false);
    if (!ok) setError('创建失败，请检查后重试');
  };

  return (
    <form
      onSubmit={(e) => void submit(e)}
      data-testid="calendar-create-form"
      className="space-y-3 rounded-2xl border border-indigo-200 bg-white p-4 shadow-xs"
    >
      <div className="text-sm font-bold text-slate-900">新建工作日历</div>
      <div className="grid gap-3 sm:grid-cols-2">
        <label className="block text-xs">
          <span className="mb-1 block font-semibold text-slate-700">名称</span>
          <input
            type="text"
            value={name}
            maxLength={NAME_MAX}
            autoFocus
            placeholder="例如：研发冲刺 996 日历"
            onChange={(e) => setName(e.target.value)}
            className="h-9 w-full rounded-lg border border-slate-300 px-3 text-xs text-slate-900 outline-none focus:border-indigo-500 focus:ring-2 focus:ring-indigo-500/15"
          />
        </label>
        <div className="text-xs">
          <span className="mb-1 block font-semibold text-slate-700">节假日</span>
          <SelectDropdown
            value={baseId}
            options={baseOptions}
            onChange={setBaseId}
            size="md"
            minMenuWidth={280}
            className="w-full"
            aria-label="复制已有日历的例外日期"
          />
        </div>
      </div>
      <div className="text-xs">
        <span className="mb-1 block font-semibold text-slate-700">每周工作日</span>
        <WorkweekToggles mask={mask} onChange={setMask} disabled={submitting} />
      </div>
      <label className="inline-flex cursor-pointer items-center gap-1.5 text-xs text-slate-600">
        <input
          type="checkbox"
          checked={setAsDefault}
          onChange={(e) => setSetAsDefault(e.target.checked)}
          className="h-3.5 w-3.5 rounded border-slate-300 text-indigo-600"
        />
        设为新项目默认日历
      </label>
      <div className="flex items-center justify-end gap-2 border-t border-slate-100 pt-3">
        {error && <span className="mr-auto text-[11px] text-rose-600">{error}</span>}
        <button
          type="button"
          disabled={submitting}
          onClick={onCancel}
          className="inline-flex h-8 items-center rounded-lg border border-slate-200 bg-white px-3 text-xs text-slate-600 hover:bg-slate-50"
        >
          取消
        </button>
        <button
          type="submit"
          disabled={submitting}
          data-testid="calendar-create-submit"
          className="inline-flex h-8 items-center gap-1 rounded-lg bg-indigo-600 px-3 text-xs font-medium text-white hover:bg-indigo-700 disabled:opacity-50"
        >
          {submitting ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Plus className="h-3.5 w-3.5" />}
          创建
        </button>
      </div>
    </form>
  );
};

export const CalendarWorkspacePage: React.FC<WorkspaceSidebarPageProps> = ({ workspaceId }) => {
  const offline = useProjectStore((s) => s.runtimeMode) !== 'online';
  const canEdit = useProjectStore((s) => s.currentUser.role) !== 'viewer';
  const openCalendarId = useProjectStore((s) => (s.projectMeta.id ? s.calendarConfig.id : ''));
  const { data, error, loading, reload } = useModuleApi<WorkspaceCalendarListResponse>(
    offline || !workspaceId ? null : workspaceCalendarsPath(workspaceId)
  );
  const [creating, setCreating] = useState(false);
  const [editingId, setEditingId] = useState<string | null>(null);
  const [renaming, setRenaming] = useState<{ id: string; name: string } | null>(null);
  const [confirmDeleteId, setConfirmDeleteId] = useState<string | null>(null);
  const [busyId, setBusyId] = useState<string | null>(null);
  const prompt = useSharedCalendarPrompt('复制后将另存为一个新日历，原日历及使用它的项目保持不变。');

  const calendars = data?.calendars ?? [];

  const handleCreate: CreateCalendarFormProps['onCreate'] = async (input) => {
    try {
      const created = await createWorkspaceCalendar(workspaceId, {
        name: input.name,
        workweekMask: input.workweekMask,
        ...(input.baseCalendarId ? { baseCalendarId: input.baseCalendarId } : {}),
        setAsDefault: input.setAsDefault,
      });
      projectStore.pushToast('success', `已创建日历「${created.name}」`);
      setCreating(false);
      reload();
      return true;
    } catch (err) {
      projectStore.pushToast('error', errorText(err, '创建日历失败'));
      return false;
    }
  };

  const handleRename = async () => {
    if (!renaming) return;
    const name = renaming.name.trim();
    const cal = calendars.find((c) => c.id === renaming.id);
    if (!cal || !name || name === cal.name) {
      setRenaming(null);
      return;
    }
    setBusyId(cal.id);
    try {
      await updateWorkspaceCalendar(workspaceId, cal.id, { name });
      projectStore.pushToast('success', `已重命名为「${name}」`);
      setRenaming(null);
      reload();
      const st = projectStore.getState();
      if (st.runtimeMode === 'online' && st.projectMeta.id && st.calendarConfig.id === cal.id) {
        void projectStore.loadOnlineProjectSnapshot(st.projectMeta.id);
      }
    } catch (err) {
      projectStore.pushToast('error', errorText(err, '重命名失败'));
    } finally {
      setBusyId(null);
    }
  };

  const handleSetDefault = async (cal: WorkspaceCalendarDTO) => {
    setBusyId(cal.id);
    try {
      await updateWorkspaceCalendar(workspaceId, cal.id, { setAsDefault: true });
      projectStore.pushToast('success', `已将「${cal.name}」设为新项目默认日历`);
      reload();
    } catch (err) {
      projectStore.pushToast('error', errorText(err, '设置默认日历失败'));
    } finally {
      setBusyId(null);
    }
  };

  const handleDelete = async (cal: WorkspaceCalendarDTO) => {
    if (confirmDeleteId !== cal.id) {
      setConfirmDeleteId(cal.id);
      return;
    }
    setConfirmDeleteId(null);
    setBusyId(cal.id);
    try {
      await deleteWorkspaceCalendar(workspaceId, cal.id);
      projectStore.pushToast('info', `已删除日历「${cal.name}」`);
      reload();
    } catch (err) {
      const refusal = err instanceof PhaseGridApiError ? describeDeleteRefusal(err.details) : '';
      projectStore.pushToast('error', refusal ? `无法删除：${refusal}` : errorText(err, '删除日历失败'));
    } finally {
      setBusyId(null);
    }
  };

  const handleSave = async (cal: WorkspaceCalendarDTO, draft: CalendarDraft) => {
    const choice = await prompt.ask(decideCalendarEdit(cal));
    if (choice === 'cancel') return;
    setBusyId(cal.id);
    const prevEndSlot = projectStore.getState().projectMeta.calcEndSlot;
    try {
      if (choice === 'clone') {
        const created = await createWorkspaceCalendar(workspaceId, {
          name: `${cal.name}（副本）`.slice(0, NAME_MAX),
          workweekMask: draft.workweekMask,
          overrides: draft.overrides,
        });
        projectStore.pushToast('success', `已另存为新日历「${created.name}」`);
      } else {
        await updateWorkspaceCalendar(workspaceId, cal.id, {
          workweekMask: draft.workweekMask,
          overrides: draft.overrides,
        });
        projectStore.pushToast('success', `已保存日历「${cal.name}」`);
        await refreshOpenProjectIfUsing(cal.id, '当前项目日历已更新', prevEndSlot);
      }
      setEditingId(null);
      reload();
    } catch (err) {
      projectStore.pushToast('error', errorText(err, '保存日历失败'));
    } finally {
      setBusyId(null);
    }
  };

  if (offline) {
    return (
      <div
        data-testid="calendar-offline-notice"
        className="flex flex-col items-center justify-center rounded-2xl border border-dashed border-slate-300 bg-white px-6 py-16 text-center"
      >
        <div className="flex h-12 w-12 items-center justify-center rounded-2xl bg-slate-100 text-slate-500">
          <WifiOff className="h-6 w-6" />
        </div>
        <h2 className="mt-3 text-sm font-bold text-slate-900">工作日历需要在线工作空间</h2>
        <p className="mt-1 max-w-md text-xs leading-relaxed text-slate-500">
          当前处于浏览器本地演示模式。切换到在线模式后，即可为团队配置 6 天工作制、节假日与加班日。
        </p>
        <button
          type="button"
          onClick={() => void projectStore.switchRuntimeMode('online')}
          className="mt-4 inline-flex h-8 cursor-pointer items-center gap-1.5 rounded-lg bg-indigo-600 px-3.5 text-xs font-semibold text-white hover:bg-indigo-700"
        >
          切换到在线模式
        </button>
      </div>
    );
  }

  return (
    <div data-testid="calendar-workspace-page" className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-base font-extrabold text-slate-900">工作日历</h1>
          <p className="mt-0.5 text-xs text-slate-500">
            设置每周工作日、节假日与加班日；项目排期按所选日历自动计算
          </p>
        </div>
        {canEdit && !creating && (
          <button
            type="button"
            data-testid="calendar-create-open"
            onClick={() => setCreating(true)}
            className="inline-flex h-8 items-center gap-1.5 rounded-lg bg-indigo-600 px-3.5 text-xs font-semibold text-white hover:bg-indigo-700"
          >
            <Plus className="h-3.5 w-3.5" />
            新建日历
          </button>
        )}
      </div>

      {creating && (
        <CreateCalendarForm calendars={calendars} onCreate={handleCreate} onCancel={() => setCreating(false)} />
      )}

      {loading && !data && (
        <div className="flex items-center gap-2 py-6 text-xs text-slate-500">
          <RefreshCw className="h-3.5 w-3.5 animate-spin text-indigo-500" />
          正在加载日历...
        </div>
      )}

      {error && !data && (
        <div className="flex items-center justify-between rounded-xl border border-rose-200 bg-rose-50 px-3 py-2.5 text-xs text-rose-700">
          <span>加载日历失败：{error.message}</span>
          <button
            type="button"
            onClick={reload}
            className="rounded-lg border border-rose-200 bg-white px-2.5 py-1 text-[11px] font-medium hover:bg-rose-100"
          >
            重试
          </button>
        </div>
      )}

      <div className="space-y-3">
        {calendars.map((cal) => {
          const blockReason = calendarDeleteBlockReason(cal);
          const busy = busyId === cal.id;
          const isRenaming = renaming?.id === cal.id;
          return (
            <div
              key={cal.id}
              data-testid={`calendar-card-${cal.id}`}
              className="space-y-3 rounded-2xl border border-slate-200 bg-white p-4"
            >
              <div className="flex flex-wrap items-start justify-between gap-3">
                <div className="min-w-0 flex-1">
                  <div className="flex flex-wrap items-center gap-1.5">
                    <CalendarDays className="h-4 w-4 shrink-0 text-indigo-600" />
                    {isRenaming ? (
                      <span className="inline-flex items-center gap-1">
                        <input
                          type="text"
                          value={renaming.name}
                          maxLength={NAME_MAX}
                          autoFocus
                          aria-label="日历名称"
                          onChange={(e) => setRenaming({ id: cal.id, name: e.target.value })}
                          onKeyDown={(e) => {
                            if (e.key === 'Enter') void handleRename();
                            if (e.key === 'Escape') {
                              e.stopPropagation();
                              setRenaming(null);
                            }
                          }}
                          className="h-7 w-56 rounded-md border border-indigo-400 px-2 text-sm text-slate-900 outline-none"
                        />
                        <button
                          type="button"
                          aria-label="保存名称"
                          onClick={() => void handleRename()}
                          className="inline-flex h-7 w-7 items-center justify-center rounded-md text-emerald-600 hover:bg-emerald-50"
                        >
                          <Check className="h-4 w-4" />
                        </button>
                        <button
                          type="button"
                          aria-label="取消重命名"
                          onClick={() => setRenaming(null)}
                          className="inline-flex h-7 w-7 items-center justify-center rounded-md text-slate-400 hover:bg-slate-100"
                        >
                          <X className="h-4 w-4" />
                        </button>
                      </span>
                    ) : (
                      <>
                        <span className="truncate text-sm font-semibold text-slate-900">{cal.name}</span>
                        {canEdit && !cal.isBuiltin && (
                          <button
                            type="button"
                            aria-label={`重命名 ${cal.name}`}
                            onClick={() => setRenaming({ id: cal.id, name: cal.name })}
                            className="inline-flex h-6 w-6 items-center justify-center rounded-md text-slate-400 hover:bg-slate-100 hover:text-slate-600"
                          >
                            <Pencil className="h-3.5 w-3.5" />
                          </button>
                        )}
                      </>
                    )}
                    {cal.isBuiltin && (
                      <span className="rounded bg-slate-100 px-1.5 py-0.5 text-[10px] font-medium text-slate-500">
                        内置
                      </span>
                    )}
                    {cal.isDefault && (
                      <span className="rounded bg-indigo-50 px-1.5 py-0.5 text-[10px] font-medium text-indigo-700">
                        默认
                      </span>
                    )}
                    {cal.id === openCalendarId && (
                      <span className="rounded bg-emerald-50 px-1.5 py-0.5 text-[10px] font-medium text-emerald-700">
                        当前项目使用中
                      </span>
                    )}
                  </div>
                  <div className="mt-2 flex flex-wrap items-center gap-3 text-[11px] text-slate-500">
                    <WorkweekChips mask={cal.workweekMask} />
                    <span>{describeWorkweek(cal.workweekMask)}</span>
                    <span>例外日期 {cal.overrideCount} 天</span>
                    <span>{cal.projectCount} 个项目使用</span>
                  </div>
                </div>

                {canEdit && (
                  <div className="flex flex-wrap items-center gap-1.5">
                    {busy && <Loader2 className="h-3.5 w-3.5 animate-spin text-indigo-500" />}
                    <button
                      type="button"
                      disabled={busy || editingId === cal.id}
                      data-testid={`calendar-edit-${cal.id}`}
                      onClick={() => setEditingId(cal.id)}
                      className="inline-flex h-7 items-center gap-1 rounded-lg border border-slate-200 bg-white px-2.5 text-[11px] text-slate-700 hover:bg-slate-50 disabled:opacity-50"
                    >
                      <Pencil className="h-3 w-3" />
                      编辑
                    </button>
                    {!cal.isDefault && (
                      <button
                        type="button"
                        disabled={busy}
                        onClick={() => void handleSetDefault(cal)}
                        className="inline-flex h-7 items-center gap-1 rounded-lg border border-slate-200 bg-white px-2.5 text-[11px] text-slate-700 hover:bg-slate-50 disabled:opacity-50"
                      >
                        <Star className="h-3 w-3" />
                        设为默认
                      </button>
                    )}
                    <button
                      type="button"
                      disabled={busy || blockReason !== null}
                      title={blockReason ?? undefined}
                      data-testid={`calendar-delete-${cal.id}`}
                      onClick={() => void handleDelete(cal)}
                      onBlur={() => setConfirmDeleteId((id) => (id === cal.id ? null : id))}
                      className={`inline-flex h-7 items-center gap-1 rounded-lg px-2.5 text-[11px] disabled:cursor-not-allowed disabled:opacity-45 ${
                        confirmDeleteId === cal.id
                          ? 'bg-rose-600 text-white hover:bg-rose-700'
                          : 'border border-slate-200 bg-white text-rose-600 hover:bg-rose-50'
                      }`}
                    >
                      <Trash2 className="h-3 w-3" />
                      {confirmDeleteId === cal.id ? '确认删除' : '删除'}
                    </button>
                  </div>
                )}
              </div>

              {canEdit && blockReason && (
                <p className="text-[11px] text-slate-400">不可删除：{blockReason}</p>
              )}

              {editingId === cal.id && (
                <CalendarEditorPanel
                  initial={{ workweekMask: cal.workweekMask, overrides: cal.overrides }}
                  saving={busy}
                  onSave={(draft) => void handleSave(cal, draft)}
                  onCancel={() => setEditingId(null)}
                  footerHint={
                    cal.isBuiltin
                      ? '内置日历需另存为新日历'
                      : cal.projectCount > 1
                      ? `该日历被 ${cal.projectCount} 个项目共用`
                      : undefined
                  }
                />
              )}
            </div>
          );
        })}
        {data && calendars.length === 0 && (
          <div className="rounded-2xl border border-dashed border-slate-200 px-4 py-10 text-center text-xs text-slate-500">
            暂无日历，点击「新建日历」开始配置
          </div>
        )}
      </div>

      {prompt.element}
    </div>
  );
};
