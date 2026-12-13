import React, { useState } from 'react';
import { DatePicker } from '@tokeny/ui';
import { AlertTriangle, Clock, Loader2, Plus, Trash2 } from 'lucide-react';
import type { TaskDetailSectionProps } from '../registry';
import { useModuleApi } from '../useModuleApi';
import { DEFAULT_AVATAR_COLOR } from '../../shared/statusTheme';
import { projectStore, useProjectStore } from '../../store/projectStore';
import { createOrUpsertTimesheetEntry, deleteTimesheetEntry } from './api';
import { TIMESHEET_STATUS_META, type TaskTimesheetDTO } from './types';
import {
  computeTaskPlannedHours,
  formatHoursFixed1,
  parseHoursInputToMinutes,
  toLocalISODate,
} from './utils';

export const TaskTimesheetSection: React.FC<TaskDetailSectionProps> = ({ task, project }) => {
  const canLogTimesheet = useProjectStore((s) => s.canLogTimesheet);
  const currentUser = useProjectStore((s) => s.currentUser);

  const apiPath = `/api/v1/projects/${encodeURIComponent(project.id)}/tasks/${encodeURIComponent(task.id)}/timesheet`;
  const { data, error, loading, offline, reload } = useModuleApi<TaskTimesheetDTO>(apiPath, {
    followProject: true,
  });

  const [workDate, setWorkDate] = useState<string>(() => toLocalISODate(new Date()));
  const [hoursInput, setHoursInput] = useState<string>('');
  const [note, setNote] = useState<string>('');
  const [submitting, setSubmitting] = useState(false);
  const [deletingId, setDeletingId] = useState<string | null>(null);

  const fallbackPlanned = computeTaskPlannedHours(
    task.durationHalfDays,
    task.allocationPct,
    task.plannedHoursOverrideTenths
  );

  if (offline) {
    return (
      <div className="rounded-lg border border-dashed border-slate-200 bg-slate-50/70 p-2.5 text-[11px] text-slate-500">
        计划工时：<span className="font-mono font-semibold text-slate-700">{formatHoursFixed1(fallbackPlanned)}h</span>
        （本地演练模式下暂不记录服务端工时）
      </div>
    );
  }

  const plannedHours = data ? data.plannedHours : fallbackPlanned;
  const loggedHours = data ? data.loggedHours : 0;
  const overrun = Boolean(data?.overrun);
  const pct =
    plannedHours > 0
      ? Math.min(100, Math.round((loggedHours / plannedHours) * 100))
      : loggedHours > 0
      ? 100
      : 0;

  const handleQuickLog = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!canLogTimesheet || submitting) return;
    const mins = parseHoursInputToMinutes(hoursInput);
    if (mins === null || mins <= 0) {
      projectStore.pushToast('warning', '请输入大于 0 且不超过 24 的小时数（如 1.5）');
      return;
    }
    const workspaceId = data?.workspaceId || project.workspaceId;
    if (!workspaceId) {
      projectStore.pushToast('error', '缺少工作空间信息，无法登记工时');
      return;
    }
    setSubmitting(true);
    try {
      await createOrUpsertTimesheetEntry(workspaceId, {
        projectId: project.id,
        taskId: task.id,
        category: 'project',
        workDate,
        minutes: mins,
        note: note.trim(),
        upsert: false,
      });
      setHoursInput('');
      setNote('');
      projectStore.pushToast('success', '工时登记成功');
      reload();
    } catch (err) {
      projectStore.pushToast('error', err instanceof Error ? err.message : '工时登记失败');
    } finally {
      setSubmitting(false);
    }
  };

  const handleDelete = async (entryId: string) => {
    const workspaceId = data?.workspaceId || project.workspaceId;
    if (!workspaceId || deletingId) return;
    setDeletingId(entryId);
    try {
      await deleteTimesheetEntry(workspaceId, entryId);
      projectStore.pushToast('info', '已删除工时记录');
      reload();
    } catch (err) {
      projectStore.pushToast('error', err instanceof Error ? err.message : '删除工时失败');
    } finally {
      setDeletingId(null);
    }
  };

  return (
    <div data-testid="task-timesheet-section" className="space-y-2.5 text-xs">
      {/* Progress Summary Bar */}
      <div
        className={`rounded-lg border p-2.5 ${
          overrun ? 'border-red-200 bg-red-50/60' : 'border-slate-200/80 bg-slate-50/70'
        }`}
      >
        <div className="flex items-center justify-between gap-2">
          <div className="flex items-center gap-1.5 font-mono tabular-nums">
            <Clock className={`h-3.5 w-3.5 ${overrun ? 'text-red-600' : 'text-indigo-600'}`} />
            <span className="font-bold text-slate-900">
              已登记 {formatHoursFixed1(loggedHours)}h
            </span>
            <span className="text-slate-400">/</span>
            <span className="text-slate-600">计划 {formatHoursFixed1(plannedHours)}h</span>
          </div>
          {overrun && (
            <span className="inline-flex items-center gap-0.5 rounded-full bg-red-100 px-1.5 py-0.5 text-[10px] font-bold text-red-700">
              <AlertTriangle className="h-3 w-3" />
              超支
            </span>
          )}
        </div>
        <div className="mt-2 h-1.5 w-full overflow-hidden rounded-full bg-slate-200/80">
          <div
            style={{ width: `${pct}%` }}
            className={`h-full rounded-full transition-all ${
              overrun ? 'bg-red-500' : 'bg-indigo-600'
            }`}
          />
        </div>
      </div>

      {/* Quick Inline Log Form */}
      {canLogTimesheet && !task.isSummary && (
        <form
          onSubmit={handleQuickLog}
          className="space-y-1.5 rounded-lg border border-dashed border-slate-300 bg-white p-2"
        >
          <div className="flex items-center gap-1.5">
            <div className="w-[144px] shrink-0">
              <DatePicker
                size="sm"
                ariaLabel="工时日期"
                clearable={false}
                value={workDate || null}
                onChange={(iso) => {
                  if (iso) setWorkDate(iso);
                }}
              />
            </div>
            <input
              type="text"
              inputMode="decimal"
              aria-label="工时小时数"
              placeholder="小时 (如 1.5)"
              value={hoursInput}
              onChange={(e) => setHoursInput(e.target.value)}
              className="h-7 w-24 shrink-0 rounded border border-slate-200 px-2 font-mono text-[11px] text-slate-800 outline-none focus:border-indigo-500"
            />
            <button
              type="submit"
              disabled={submitting || !hoursInput.trim()}
              data-testid="task-timesheet-submit"
              className="ml-auto inline-flex h-7 shrink-0 cursor-pointer items-center gap-1 rounded bg-indigo-600 px-2.5 text-[11px] font-semibold text-white hover:bg-indigo-500 disabled:opacity-45"
            >
              {submitting ? (
                <Loader2 className="h-3 w-3 animate-spin" />
              ) : (
                <Plus className="h-3 w-3" />
              )}
              <span>记录工时</span>
            </button>
          </div>
          <input
            type="text"
            maxLength={500}
            value={note}
            onChange={(e) => setNote(e.target.value)}
            placeholder="工作内容说明（可选）"
            className="h-7 w-full rounded border border-slate-200 px-2 text-[11px] text-slate-700 outline-none focus:border-indigo-500"
          />
        </form>
      )}

      {/* Recent Entries List */}
      {loading && !data ? (
        <div className="py-2 text-center text-[11px] text-slate-400">加载工时记录...</div>
      ) : error ? (
        <div className="rounded-lg border border-red-200 bg-red-50 px-2.5 py-1.5 text-[11px] text-red-600">
          {error.message}
        </div>
      ) : !data || data.entries.length === 0 ? (
        <div className="rounded-lg border border-dashed border-slate-200 py-2.5 text-center text-[11px] text-slate-400">
          暂无工时登记记录
        </div>
      ) : (
        <div className="space-y-1.5">
          {data.entries.slice(0, 8).map((entry) => {
            const stMeta = TIMESHEET_STATUS_META[entry.status];
            const canDelete =
              canLogTimesheet &&
              entry.userId === currentUser.id &&
              (entry.status === 'draft' || entry.status === 'rejected');
            return (
              <div
                key={entry.id}
                className="flex items-start justify-between gap-2 rounded-lg border border-slate-200/80 bg-white px-2.5 py-1.5"
              >
                <div className="min-w-0 flex-1">
                  <div className="flex flex-wrap items-center gap-1.5 text-[11px]">
                    <span
                      style={{ backgroundColor: entry.userAvatarColor || DEFAULT_AVATAR_COLOR }}
                      className="flex h-4 w-4 shrink-0 items-center justify-center rounded-full text-[9px] font-bold text-white"
                    >
                      {(entry.userName || '成').slice(0, 1)}
                    </span>
                    <span className="font-semibold text-slate-800">
                      {entry.userName || entry.userId}
                    </span>
                    <span className="font-mono text-[10.5px] text-slate-400 tabular-nums">
                      {entry.workDate}
                    </span>
                    <span
                      style={{
                        backgroundColor: stMeta.bg,
                        color: stMeta.color,
                        borderColor: stMeta.border,
                      }}
                      className="rounded border px-1 py-0.2 text-[9.5px] font-semibold"
                    >
                      {stMeta.label}
                    </span>
                  </div>
                  {entry.note && (
                    <div className="mt-0.5 truncate pl-5 text-[11px] text-slate-500" title={entry.note}>
                      {entry.note}
                    </div>
                  )}
                </div>

                <div className="flex shrink-0 items-center gap-1.5">
                  <span className="font-mono text-xs font-bold text-indigo-700 tabular-nums">
                    {formatHoursFixed1(entry.hours)}h
                  </span>
                  {canDelete && (
                    <button
                      type="button"
                      disabled={deletingId === entry.id}
                      onClick={() => void handleDelete(entry.id)}
                      title="删除此工时"
                      aria-label="删除此工时"
                      className="cursor-pointer rounded p-0.5 text-slate-400 hover:bg-red-50 hover:text-red-600 disabled:opacity-40"
                    >
                      <Trash2 className="h-3 w-3" />
                    </button>
                  )}
                </div>
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
};
