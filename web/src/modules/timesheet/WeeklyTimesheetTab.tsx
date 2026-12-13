import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  AlertCircle,
  Calendar,
  ChevronLeft,
  ChevronRight,
  FolderKanban,
  Loader2,
  MessageSquare,
  RotateCcw,
  Send,
  X,
} from 'lucide-react';
import { useEscapeLayer } from '../../shared/escapeStack';
import { ApprovalSubmittedError } from '../../store/apiClient';
import { projectStore, useProjectStore } from '../../store/projectStore';
import {
  createOrUpsertTimesheetEntry,
  submitTimesheetPeriod,
  withdrawTimesheetPeriod,
} from './api';
import { TimesheetTaskPicker } from './TimesheetTaskPicker';
import { TimesheetTimerBar } from './TimesheetTimerBar';
import {
  TIMESHEET_CATEGORY_META,
  TIMESHEET_STATUS_META,
  type AssignableTaskDTO,
  type TimesheetCategory,
  type WeekTimesheetDTO,
} from './types';
import {
  buildWeeklyGridModel,
  formatHoursFixed1,
  formatMinutesToHours,
  getMondayISO,
  getWeekDays,
  parseHoursInputToMinutes,
  shiftWeekISO,
  type WeeklyGridRow,
} from './utils';

export interface WeeklyTimesheetTabProps {
  workspaceId: string;
  weekStart: string;
  onChangeWeekStart: (nextWeekStart: string) => void;
  weekData: WeekTimesheetDTO | null;
  loading: boolean;
  error: string | null;
  onReload: () => void;
}

interface NoteEditorState {
  row: WeeklyGridRow;
  workDate: string;
  minutes: number;
  note: string;
}

export const WeeklyTimesheetTab: React.FC<WeeklyTimesheetTabProps> = ({
  workspaceId,
  weekStart,
  onChangeWeekStart,
  weekData,
  loading,
  error,
  onReload,
}) => {
  const currentUserRole = useProjectStore((s) => s.currentUser.role);
  const workspacesList = useProjectStore((s) => s.workspacesList);

  // Tasks picked from search that the week itself doesn't carry yet are pinned locally with their metadata.
  const [pinnedTasks, setPinnedTasks] = useState<AssignableTaskDTO[]>([]);
  const [cellDrafts, setCellDrafts] = useState<Record<string, string>>({});
  const [activeCellKey, setActiveCellKey] = useState<string | null>(null);
  const activeInputRef = useRef<HTMLInputElement | null>(null);
  const cancelBlurRef = useRef(false);
  const [savingCellKey, setSavingCellKey] = useState<string | null>(null);
  const [submitting, setSubmitting] = useState(false);
  const [confirmSubmit, setConfirmSubmit] = useState(false);
  const [withdrawing, setWithdrawing] = useState(false);
  const [noteEditor, setNoteEditor] = useState<NoteEditorState | null>(null);
  const [savingNote, setSavingNote] = useState(false);

  const canCommitToday = useMemo(() => {
    const ws = workspacesList.find((w) => w.id === workspaceId);
    const role = ws?.myRole ?? ws?.role ?? currentUserRole;
    return role !== 'viewer';
  }, [workspacesList, workspaceId, currentUserRole]);

  useEscapeLayer(
    activeCellKey !== null,
    () => {
      if (!activeCellKey) return;
      cancelBlurRef.current = true;
      const key = activeCellKey;
      setActiveCellKey(null);
      setCellDrafts((prev) => {
        const next = { ...prev };
        delete next[key];
        return next;
      });
      activeInputRef.current?.blur();
    },
    70
  );

  useEscapeLayer(
    Boolean(noteEditor),
    () => {
      if (!savingNote) setNoteEditor(null);
    },
    40
  );

  // Clear local drafts whenever the week or server snapshot reloads.
  useEffect(() => {
    setCellDrafts({});
    setConfirmSubmit(false);
  }, [weekStart, weekData]);

  const days = useMemo(() => getWeekDays(weekStart), [weekStart]);
  const dayISOs = useMemo(() => days.map((d) => d.date), [days]);

  // Week tasks plus pinned search results, so a task added from search renders with its real title.
  const gridTasks = useMemo(() => {
    const merged = [...(weekData?.tasks ?? [])];
    const known = new Set(merged.map((t) => t.taskId));
    for (const t of pinnedTasks) {
      if (!known.has(t.taskId)) merged.push(t);
    }
    return merged;
  }, [weekData?.tasks, pinnedTasks]);

  const pinnedTaskIds = useMemo(() => pinnedTasks.map((t) => t.taskId), [pinnedTasks]);

  const grid = useMemo(
    () =>
      buildWeeklyGridModel(
        dayISOs,
        weekData?.entries ?? [],
        gridTasks,
        pinnedTaskIds
      ),
    [dayISOs, weekData?.entries, gridTasks, pinnedTaskIds]
  );

  const displayedTaskIdSet = useMemo(() => {
    const s = new Set<string>();
    for (const r of grid.taskRows) {
      if (r.taskId) s.add(r.taskId);
    }
    return s;
  }, [grid.taskRows]);

  const pinTask = useCallback((task: AssignableTaskDTO) => {
    setPinnedTasks((prev) =>
      prev.some((t) => t.taskId === task.taskId) ? prev : [...prev, task]
    );
  }, []);

  const status = weekData?.status ?? 'draft';
  const statusMeta = TIMESHEET_STATUS_META[status];
  const editable = Boolean(weekData?.editable);
  const currentWeekMonday = getMondayISO();

  const commitCellValue = useCallback(
    async (row: WeeklyGridRow, workDate: string, rawValue: string) => {
      const cellKey = `${row.rowKey}:${workDate}`;
      const existingMinutes = row.cells[workDate]?.minutes ?? 0;
      const parsedMinutes = parseHoursInputToMinutes(rawValue);
      if (parsedMinutes === null) {
        projectStore.pushToast('warning', '请输入 0 到 24 之间的小时数（最多两位小数）');
        setCellDrafts((prev) => {
          const next = { ...prev };
          delete next[cellKey];
          return next;
        });
        return;
      }
      if (parsedMinutes === existingMinutes) {
        setCellDrafts((prev) => {
          const next = { ...prev };
          delete next[cellKey];
          return next;
        });
        return;
      }

      // Client-side precheck against the 24h daily limit for immediate feedback.
      const dayTotal = grid.dailyTotals[workDate] ?? 0;
      if (dayTotal - existingMinutes + parsedMinutes > 1440) {
        projectStore.pushToast('error', '单日填报工时总计不能超过 24 小时');
        setCellDrafts((prev) => {
          const next = { ...prev };
          delete next[cellKey];
          return next;
        });
        return;
      }

      setSavingCellKey(cellKey);
      try {
        await createOrUpsertTimesheetEntry(workspaceId, {
          projectId: row.projectId,
          taskId: row.taskId,
          category: row.category,
          workDate,
          minutes: parsedMinutes,
          upsert: true,
        });
        onReload();
      } catch (err) {
        projectStore.pushToast(
          'error',
          err instanceof Error ? err.message : '保存工时失败，请重试'
        );
        setCellDrafts((prev) => {
          const next = { ...prev };
          delete next[cellKey];
          return next;
        });
      } finally {
        setSavingCellKey(null);
      }
    },
    [workspaceId, grid.dailyTotals, onReload]
  );

  const handleTimerLog = useCallback(
    async (payload: {
      projectId?: string;
      taskId?: string;
      category: TimesheetCategory;
      workDate: string;
      minutes: number;
      note: string;
    }): Promise<boolean> => {
      try {
        await createOrUpsertTimesheetEntry(workspaceId, {
          projectId: payload.projectId,
          taskId: payload.taskId,
          category: payload.category,
          workDate: payload.workDate,
          minutes: payload.minutes,
          note: payload.note,
          upsert: false,
        });
        projectStore.pushToast(
          'success',
          `已将 ${formatMinutesToHours(payload.minutes)} 小时计入 ${payload.workDate}`
        );
        onReload();
        return true;
      } catch (err) {
        projectStore.pushToast(
          'error',
          err instanceof Error ? err.message : '计时器登记工时失败'
        );
        return false;
      }
    },
    [workspaceId, onReload]
  );

  const handleSubmitWeek = async () => {
    if (!editable || submitting || grid.grandTotalMinutes <= 0) return;
    setSubmitting(true);
    try {
      await submitTimesheetPeriod(workspaceId, weekStart);
      setConfirmSubmit(false);
      projectStore.pushToast('success', '本周工时已提交审核');
      onReload();
    } catch (err) {
      if (err instanceof ApprovalSubmittedError) {
        // Held by the timesheet.submit policy: the week is submitted once approved.
        setConfirmSubmit(false);
        projectStore.pushToast('info', err.message);
        return;
      }
      projectStore.pushToast(
        'error',
        err instanceof Error ? err.message : '提交本周工时失败'
      );
    } finally {
      setSubmitting(false);
    }
  };

  const handleWithdrawPeriod = async () => {
    const periodId = weekData?.period?.id;
    if (!periodId || withdrawing) return;
    setWithdrawing(true);
    try {
      await withdrawTimesheetPeriod(workspaceId, periodId);
      projectStore.pushToast('success', '已撤回本周工时，可继续修改');
      onReload();
    } catch (err) {
      projectStore.pushToast(
        'error',
        err instanceof Error ? err.message : '撤回本周工时失败'
      );
    } finally {
      setWithdrawing(false);
    }
  };

  const handleSaveNote = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!noteEditor || savingNote) return;
    setSavingNote(true);
    try {
      await createOrUpsertTimesheetEntry(workspaceId, {
        projectId: noteEditor.row.projectId,
        taskId: noteEditor.row.taskId,
        category: noteEditor.row.category,
        workDate: noteEditor.workDate,
        minutes: noteEditor.minutes,
        note: noteEditor.note.trim(),
        upsert: true,
      });
      projectStore.pushToast('success', '工时备注已保存');
      setNoteEditor(null);
      onReload();
    } catch (err) {
      projectStore.pushToast(
        'error',
        err instanceof Error ? err.message : '保存工时备注失败'
      );
    } finally {
      setSavingNote(false);
    }
  };

  const renderGridRow = (row: WeeklyGridRow) => {
    const catMeta = TIMESHEET_CATEGORY_META[row.category];
    return (
      <tr
        key={row.rowKey}
        className="group border-b border-slate-100 transition-colors hover:bg-slate-50/70"
      >
        <td className="w-[290px] max-w-[320px] py-2 pr-3 pl-4 align-middle">
          <div className="flex items-start gap-2">
            <span
              style={{ backgroundColor: catMeta.dot }}
              className="mt-1.5 h-2 w-2 shrink-0 rounded-full"
            />
            <div className="min-w-0 flex-1">
              <div className="flex items-center gap-1.5">
                {row.projectCode && (
                  <span className="shrink-0 rounded bg-indigo-50 px-1.5 py-0.5 font-mono text-[10px] font-semibold text-indigo-700">
                    {row.projectCode}
                  </span>
                )}
                <span className="truncate text-xs font-semibold text-slate-800" title={row.title}>
                  {row.title}
                </span>
              </div>
              {row.kind === 'task' && row.plannedHours !== undefined ? (
                <div className="mt-0.5 flex items-center gap-2 text-[10.5px] text-slate-400 tabular-nums">
                  {row.projectName && <span className="truncate max-w-[140px]">{row.projectName}</span>}
                  <span>
                    累计 {formatHoursFixed1((row.loggedMinutesTotal ?? 0) / 60)}h / 计划{' '}
                    {formatHoursFixed1(row.plannedHours)}h
                  </span>
                </div>
              ) : (
                <div className="mt-0.5 text-[10.5px] text-slate-400">非项目通用工时</div>
              )}
            </div>
          </div>
        </td>

        {days.map((col) => {
          const cell = row.cells[col.date] ?? { minutes: 0, entries: [], note: '' };
          const cellKey = `${row.rowKey}:${col.date}`;
          const draft = cellDrafts[cellKey];
          const displayValue =
            draft !== undefined ? draft : cell.minutes > 0 ? formatMinutesToHours(cell.minutes) : '';
          const isSaving = savingCellKey === cellKey;

          return (
            <td
              key={col.date}
              className={`px-1.5 py-1.5 text-center align-middle ${
                col.isToday
                  ? 'bg-indigo-50/40'
                  : col.isWeekend
                  ? 'bg-slate-50/60'
                  : ''
              }`}
            >
              <div className="relative flex items-center justify-center">
                <input
                  type="text"
                  inputMode="decimal"
                  disabled={!editable || isSaving}
                  aria-label={`${row.title} ${col.date} 工时`}
                  data-testid={`ts-cell-${row.rowKey}-${col.date}`}
                  value={displayValue}
                  placeholder={editable ? '0' : '—'}
                  onFocus={(e) => {
                    cancelBlurRef.current = false;
                    setActiveCellKey(cellKey);
                    activeInputRef.current = e.currentTarget;
                  }}
                  onChange={(e) =>
                    setCellDrafts((prev) => ({ ...prev, [cellKey]: e.target.value }))
                  }
                  onBlur={(e) => {
                    if (activeCellKey === cellKey) {
                      setActiveCellKey(null);
                      activeInputRef.current = null;
                    }
                    if (cancelBlurRef.current) {
                      cancelBlurRef.current = false;
                      return;
                    }
                    if (draft !== undefined) {
                      void commitCellValue(row, col.date, e.target.value);
                    }
                  }}
                  onKeyDown={(e) => {
                    if (e.key === 'Enter') {
                      cancelBlurRef.current = false;
                      e.currentTarget.blur();
                    } else if (e.key === 'Escape') {
                      e.preventDefault();
                      cancelBlurRef.current = true;
                      setActiveCellKey(null);
                      setCellDrafts((prev) => {
                        const next = { ...prev };
                        delete next[cellKey];
                        return next;
                      });
                      e.currentTarget.blur();
                    }
                  }}
                  className={`h-8 w-16 rounded-lg border text-center font-mono text-xs tabular-nums transition-all outline-none ${
                    cell.minutes > 0
                      ? 'border-indigo-200 bg-white font-semibold text-indigo-700'
                      : 'border-slate-200/80 bg-white/80 text-slate-600'
                  } focus:border-indigo-500 focus:bg-white focus:ring-2 focus:ring-indigo-500/15 disabled:cursor-not-allowed disabled:bg-slate-100/70 disabled:text-slate-500`}
                />
                {cell.minutes > 0 && editable && (
                  <button
                    type="button"
                    title={cell.note ? `备注：${cell.note}` : '添加工时备注'}
                    aria-label="编辑工时备注"
                    onClick={() =>
                      setNoteEditor({
                        row,
                        workDate: col.date,
                        minutes: cell.minutes,
                        note: cell.note,
                      })
                    }
                    className={`absolute -top-1 -right-0.5 inline-flex h-4 w-4 cursor-pointer items-center justify-center rounded-full border text-[9px] transition-opacity ${
                      cell.note
                        ? 'border-indigo-200 bg-indigo-50 text-indigo-600 opacity-100'
                        : 'border-slate-200 bg-white text-slate-400 opacity-0 group-hover:opacity-100 hover:text-indigo-600'
                    }`}
                  >
                    <MessageSquare className="h-2.5 w-2.5" />
                  </button>
                )}
              </div>
            </td>
          );
        })}

        <td className="w-24 pr-4 pl-2 text-right font-mono text-xs font-bold text-slate-800 tabular-nums">
          {formatHoursFixed1(row.rowTotalMinutes / 60)}h
        </td>
      </tr>
    );
  };

  return (
    <div className="space-y-4">
      {/* Week Navigator + Status Badge + Submit CTA */}
      <div className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-slate-200/90 bg-white px-4 py-3 shadow-2xs">
        <div className="flex flex-wrap items-center gap-2">
          <div className="inline-flex items-center rounded-lg border border-slate-200 bg-slate-50/60 p-0.5">
            <button
              type="button"
              aria-label="上一周"
              data-testid="timesheet-prev-week"
              onClick={() => onChangeWeekStart(shiftWeekISO(weekStart, -1))}
              className="inline-flex h-7 w-7 cursor-pointer items-center justify-center rounded-md text-slate-600 hover:bg-white hover:text-slate-900"
            >
              <ChevronLeft className="h-4 w-4" />
            </button>
            <button
              type="button"
              data-testid="timesheet-this-week"
              onClick={() => onChangeWeekStart(currentWeekMonday)}
              className="inline-flex h-7 cursor-pointer items-center gap-1.5 rounded-md px-2.5 text-xs font-semibold text-slate-700 hover:bg-white"
            >
              <Calendar className="h-3.5 w-3.5 text-indigo-600" />
              <span className="font-mono tabular-nums">
                {weekStart} ~ {days[6]?.date ?? ''}
              </span>
            </button>
            <button
              type="button"
              aria-label="下一周"
              data-testid="timesheet-next-week"
              onClick={() => onChangeWeekStart(shiftWeekISO(weekStart, 1))}
              className="inline-flex h-7 w-7 cursor-pointer items-center justify-center rounded-md text-slate-600 hover:bg-white hover:text-slate-900"
            >
              <ChevronRight className="h-4 w-4" />
            </button>
          </div>

          <span
            data-testid="timesheet-period-status"
            style={{
              backgroundColor: statusMeta.bg,
              color: statusMeta.color,
              borderColor: statusMeta.border,
            }}
            className="inline-flex items-center rounded-full border px-2.5 py-0.5 text-[11px] font-semibold"
          >
            {statusMeta.label}
          </span>

          <div className="ml-1 inline-flex items-baseline gap-1 text-xs text-slate-500">
            <span>本周合计</span>
            <span
              data-testid="timesheet-week-total"
              className="font-mono text-base font-extrabold text-indigo-700 tabular-nums"
            >
              {formatHoursFixed1(grid.grandTotalMinutes / 60)}h
            </span>
          </div>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          {editable && (
            <TimesheetTaskPicker
              workspaceId={workspaceId}
              weekTasks={weekData?.tasks ?? []}
              displayedTaskIds={displayedTaskIdSet}
              onPick={pinTask}
            />
          )}

          {weekData?.period?.status === 'submitted' && weekData.period.id && (
            <button
              type="button"
              data-testid="timesheet-withdraw-week-btn"
              disabled={withdrawing}
              onClick={() => void handleWithdrawPeriod()}
              className="inline-flex h-8 cursor-pointer items-center gap-1.5 rounded-lg border border-amber-200 bg-amber-50 px-3 text-xs font-semibold text-amber-800 hover:bg-amber-100 disabled:opacity-50"
            >
              {withdrawing ? (
                <Loader2 className="h-3.5 w-3.5 animate-spin" />
              ) : (
                <RotateCcw className="h-3.5 w-3.5" />
              )}
              <span>撤回修改</span>
            </button>
          )}

          {confirmSubmit ? (
            <span className="inline-flex items-center gap-1.5 rounded-lg border border-indigo-200 bg-indigo-50 px-2.5 py-1 text-xs">
              <span className="font-medium text-indigo-900">
                确认提交本周 {formatHoursFixed1(grid.grandTotalMinutes / 60)}h 工时？
              </span>
              <button
                type="button"
                data-testid="timesheet-confirm-submit-week-btn"
                disabled={submitting}
                onClick={() => void handleSubmitWeek()}
                className="cursor-pointer rounded-md bg-indigo-600 px-2.5 py-0.5 text-[11px] font-semibold text-white hover:bg-indigo-700 disabled:opacity-50"
              >
                {submitting ? '提交中...' : '确认提交'}
              </button>
              <button
                type="button"
                disabled={submitting}
                onClick={() => setConfirmSubmit(false)}
                className="cursor-pointer rounded-md border border-slate-200 bg-white px-2 py-0.5 text-[11px] font-medium text-slate-600 hover:bg-slate-50"
              >
                取消
              </button>
            </span>
          ) : (
            <button
              type="button"
              data-testid="timesheet-submit-week-btn"
              disabled={!editable || submitting || grid.grandTotalMinutes <= 0}
              onClick={() => setConfirmSubmit(true)}
              className="inline-flex h-8 cursor-pointer items-center gap-1.5 rounded-lg bg-indigo-600 px-3.5 text-xs font-semibold text-white shadow-2xs transition-colors hover:bg-indigo-500 disabled:cursor-not-allowed disabled:opacity-45"
            >
              {submitting ? (
                <Loader2 className="h-3.5 w-3.5 animate-spin" />
              ) : (
                <Send className="h-3.5 w-3.5" />
              )}
              <span>{status === 'rejected' ? '重新提交本周工时' : '提交本周工时'}</span>
            </button>
          )}
        </div>
      </div>

      {/* Rejection Feedback Banner */}
      {status === 'rejected' && (
        <div
          data-testid="timesheet-rejection-banner"
          className="flex items-start gap-2.5 rounded-xl border border-red-200 bg-red-50/90 px-4 py-3 text-xs text-red-800"
        >
          <AlertCircle className="mt-0.5 h-4 w-4 shrink-0 text-red-600" />
          <div className="space-y-0.5">
            <div className="font-bold">
              本周工时已被{weekData?.reviewerName ? `「${weekData.reviewerName}」` : '审核人'}驳回，请修改后重新提交
            </div>
            {weekData?.reviewComment && (
              <div className="text-red-700">驳回意见：{weekData.reviewComment}</div>
            )}
          </div>
        </div>
      )}

      {/* Live Timer Bar — decoupled from viewed week's editable lock so browsing past weeks never blocks Pause/Stop/Commit */}
      <TimesheetTimerBar
        key={workspaceId}
        workspaceId={workspaceId}
        tasks={gridTasks}
        disabled={!canCommitToday}
        onLogTime={handleTimerLog}
      />

      {/* Weekly Mon..Sun Grid */}
      {error ? (
        <div className="rounded-xl border border-red-200 bg-red-50 px-4 py-6 text-center text-xs text-red-700">
          加载工时周表失败：{error}
        </div>
      ) : loading && !weekData ? (
        <div className="flex items-center justify-center gap-2 rounded-xl border border-slate-200 bg-white py-16 text-xs text-slate-500">
          <Loader2 className="h-4 w-4 animate-spin text-indigo-600" />
          <span>正在加载本周工时填报表...</span>
        </div>
      ) : (
        <div className="overflow-x-auto rounded-xl border border-slate-200/90 bg-white shadow-2xs">
          <table className="w-full min-w-[820px] border-collapse text-left">
            <thead>
              <tr className="border-b border-slate-200 bg-slate-50/90 text-[11px] font-semibold text-slate-500">
                <th className="py-2.5 pr-3 pl-4">任务 / 非项目事项</th>
                {days.map((col) => (
                  <th
                    key={col.date}
                    className={`px-1.5 py-2.5 text-center ${
                      col.isToday
                        ? 'bg-indigo-50/70 text-indigo-700'
                        : col.isWeekend
                        ? 'text-slate-400'
                        : ''
                    }`}
                  >
                    <div>{col.weekdayLabel}</div>
                    <div className="font-mono text-[10px] font-normal tabular-nums">
                      {col.shortDate}
                    </div>
                  </th>
                ))}
                <th className="pr-4 pl-2 text-right">行合计</th>
              </tr>
            </thead>
            <tbody>
              {/* Section 1: Project Tasks */}
              <tr className="border-b border-slate-100 bg-slate-50/40">
                <td
                  colSpan={9}
                  className="px-4 py-1.5 text-[10.5px] font-bold tracking-wide text-slate-500 uppercase"
                >
                  <span className="inline-flex items-center gap-1.5">
                    <FolderKanban className="h-3 w-3 text-indigo-500" />
                    项目任务工时 ({grid.taskRows.length})
                  </span>
                </td>
              </tr>
              {grid.taskRows.length === 0 ? (
                <tr>
                  <td colSpan={9} className="px-4 py-6 text-center text-xs text-slate-400">
                    当前工作空间暂无可填报的活动任务，可先在下方填写非项目工时或前往项目创建任务
                  </td>
                </tr>
              ) : (
                grid.taskRows.map(renderGridRow)
              )}

              {/* Section 2: Non-Project Categories */}
              <tr className="border-b border-slate-100 bg-slate-50/40">
                <td
                  colSpan={9}
                  className="px-4 py-1.5 text-[10.5px] font-bold tracking-wide text-slate-500 uppercase"
                >
                  非项目工时（会议 / 技术支持 / 其他）
                </td>
              </tr>
              {grid.categoryRows.map(renderGridRow)}
            </tbody>
            <tfoot>
              <tr className="border-t-2 border-slate-200 bg-slate-50/90 text-xs font-bold text-slate-800">
                <td className="py-2.5 pr-3 pl-4">每日合计（上限 24h）</td>
                {days.map((col) => {
                  const mins = grid.dailyTotals[col.date] ?? 0;
                  const nearCap = mins >= 1200;
                  return (
                    <td
                      key={col.date}
                      className={`px-1.5 py-2.5 text-center font-mono tabular-nums ${
                        nearCap ? 'text-red-600' : mins > 0 ? 'text-slate-900' : 'text-slate-400'
                      }`}
                    >
                      {formatHoursFixed1(mins / 60)}h
                    </td>
                  );
                })}
                <td className="pr-4 pl-2 text-right font-mono text-sm font-extrabold text-indigo-700 tabular-nums">
                  {formatHoursFixed1(grid.grandTotalMinutes / 60)}h
                </td>
              </tr>
            </tfoot>
          </table>
        </div>
      )}

      {/* Compact Note Edit Modal */}
      {noteEditor && (
        <div
          className="fixed inset-0 z-50 flex items-center justify-center bg-slate-900/40 p-4 backdrop-blur-[1px]"
          onClick={() => setNoteEditor(null)}
        >
          <form
            onSubmit={handleSaveNote}
            onClick={(e) => e.stopPropagation()}
            className="w-full max-w-md space-y-3 rounded-2xl border border-slate-200 bg-white p-4 shadow-xl"
          >
            <div className="flex items-center justify-between">
              <h4 className="text-sm font-bold text-slate-900">编辑工时备注</h4>
              <button
                type="button"
                onClick={() => setNoteEditor(null)}
                className="cursor-pointer rounded-lg p-1 text-slate-400 hover:bg-slate-100 hover:text-slate-700"
              >
                <X className="h-4 w-4" />
              </button>
            </div>
            <div className="text-xs text-slate-500">
              {noteEditor.row.title} · <span className="font-mono">{noteEditor.workDate}</span> ·{' '}
              <span className="font-mono font-semibold text-indigo-700">
                {formatMinutesToHours(noteEditor.minutes)}h
              </span>
            </div>
            <textarea
              rows={3}
              maxLength={1000}
              value={noteEditor.note}
              onChange={(e) => setNoteEditor({ ...noteEditor, note: e.target.value })}
              placeholder="补充当天工作内容、产出或阻塞说明..."
              className="w-full rounded-lg border border-slate-300 px-3 py-2 text-xs text-slate-800 outline-none focus:border-indigo-500"
            />
            <div className="flex justify-end gap-2">
              <button
                type="button"
                onClick={() => setNoteEditor(null)}
                className="cursor-pointer rounded-lg border border-slate-200 bg-white px-3 py-1.5 text-xs font-medium text-slate-600 hover:bg-slate-50"
              >
                取消
              </button>
              <button
                type="submit"
                disabled={savingNote}
                className="cursor-pointer rounded-lg bg-indigo-600 px-3.5 py-1.5 text-xs font-semibold text-white hover:bg-indigo-500 disabled:opacity-50"
              >
                {savingNote ? '保存中...' : '保存备注'}
              </button>
            </div>
          </form>
        </div>
      )}
    </div>
  );
};
