import React, { useCallback, useEffect, useRef, useState } from 'react';
import { Loader2, Plus, Search } from 'lucide-react';
import { useEscapeLayer } from '../../shared/escapeStack';
import { searchAssignableTasks } from './api';
import type { AssignableTaskDTO } from './types';
import { formatHoursFixed1 } from './utils';

export interface TimesheetTaskPickerProps {
  workspaceId: string;
  /** Tasks the week already carries (assigned, collaborating, and logged this week). */
  weekTasks: AssignableTaskDTO[];
  /** Task ids already shown as grid rows. */
  displayedTaskIds: ReadonlySet<string>;
  onPick: (task: AssignableTaskDTO) => void;
}

/**
 * Picker for adding a task row to the weekly grid. The week only carries the user's own tasks, so the
 * remaining tasks are searched on the server as the user types.
 */
export const TimesheetTaskPicker: React.FC<TimesheetTaskPickerProps> = ({
  workspaceId,
  weekTasks,
  displayedTaskIds,
  onPick,
}) => {
  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState('');
  const [results, setResults] = useState<AssignableTaskDTO[]>([]);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const rootRef = useRef<HTMLDivElement | null>(null);
  // Responses may arrive out of order; only the newest request may render.
  const requestSeq = useRef(0);

  const close = useCallback(() => {
    setOpen(false);
    setQuery('');
    setResults([]);
    setError(null);
  }, []);

  useEscapeLayer(open, close, 55);

  useEffect(() => {
    if (!open) return;
    const onPointerDown = (ev: MouseEvent) => {
      if (rootRef.current && !rootRef.current.contains(ev.target as Node)) close();
    };
    document.addEventListener('mousedown', onPointerDown);
    return () => {
      document.removeEventListener('mousedown', onPointerDown);
    };
  }, [open, close]);

  useEffect(() => {
    if (!open) return;
    const seq = ++requestSeq.current;
    setLoading(true);
    setError(null);
    const timer = setTimeout(() => {
      searchAssignableTasks(workspaceId, query, 20)
        .then((tasks) => {
          if (seq !== requestSeq.current) return;
          setResults(tasks);
        })
        .catch((err: unknown) => {
          if (seq !== requestSeq.current) return;
          setError(err instanceof Error ? err.message : '搜索任务失败');
        })
        .finally(() => {
          if (seq === requestSeq.current) setLoading(false);
        });
    }, 200);
    return () => clearTimeout(timer);
  }, [open, query, workspaceId]);

  const pick = (task: AssignableTaskDTO) => {
    onPick(task);
    close();
  };

  const renderOption = (task: AssignableTaskDTO) => {
    const disabled = displayedTaskIds.has(task.taskId);
    return (
      <button
        key={task.taskId}
        type="button"
        role="option"
        aria-selected={disabled}
        disabled={disabled}
        data-testid="timesheet-task-option"
        onClick={() => pick(task)}
        className="flex w-full cursor-pointer flex-col items-start gap-0.5 rounded-lg px-2.5 py-1.5 text-left transition-colors hover:bg-indigo-50 disabled:cursor-not-allowed disabled:opacity-45"
      >
        <span className="flex w-full items-center gap-1.5">
          <span className="shrink-0 rounded bg-indigo-50 px-1.5 py-0.5 font-mono text-[10px] font-semibold text-indigo-700">
            {task.projectCode}
          </span>
          <span className="truncate text-xs font-semibold text-slate-800">{task.title}</span>
        </span>
        <span className="text-[10.5px] text-slate-400">
          {task.projectName} · 计划 {formatHoursFixed1(task.plannedHours)}h · 累计{' '}
          {formatHoursFixed1(task.loggedMinutesTotal / 60)}h
        </span>
      </button>
    );
  };

  const visibleResults = results.filter((t) => !displayedTaskIds.has(t.taskId));
  const visibleWeekTasks = weekTasks.filter((t) => !displayedTaskIds.has(t.taskId));

  return (
    <div className="relative" ref={rootRef}>
      <button
        type="button"
        onClick={() => (open ? close() : setOpen(true))}
        className="inline-flex h-8 cursor-pointer items-center gap-1.5 rounded-lg border border-slate-200 bg-white px-2.5 text-xs font-medium text-slate-700 transition-colors hover:border-slate-300 hover:bg-slate-50"
        aria-label="添加项目任务行"
        aria-haspopup="listbox"
        aria-expanded={open}
        data-testid="timesheet-add-task-btn"
      >
        <Plus className="h-3.5 w-3.5 text-indigo-600" />
        <span>添加项目任务行</span>
      </button>

      {open && (
        <div
          role="listbox"
          aria-label="选择项目任务"
          className="absolute right-0 z-20 mt-1 flex max-h-80 w-80 flex-col overflow-hidden rounded-xl border border-slate-200 bg-white shadow-lg"
        >
          <div className="flex items-center gap-1.5 border-b border-slate-100 px-2.5 py-2">
            <Search className="h-3.5 w-3.5 shrink-0 text-slate-400" />
            <input
              autoFocus
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              placeholder="搜索任务标题、项目编号或名称..."
              aria-label="搜索项目任务"
              data-testid="timesheet-task-search-input"
              className="h-6 w-full bg-transparent text-xs text-slate-800 outline-none placeholder:text-slate-400"
            />
            {loading && <Loader2 className="h-3.5 w-3.5 shrink-0 animate-spin text-indigo-500" />}
          </div>
          <div className="min-h-0 flex-1 overflow-y-auto p-1">
            {error ? (
              <div className="px-2.5 py-3 text-[11px] text-red-600">{error}</div>
            ) : (
              <>
                {query.trim() === '' && visibleWeekTasks.length > 0 && (
                  <div className="px-2.5 pt-1 pb-0.5 text-[10px] font-semibold tracking-wide text-slate-400">
                    本周相关任务
                  </div>
                )}
                {query.trim() === '' && visibleWeekTasks.map(renderOption)}
                {visibleResults.length > 0 && (
                  <div className="px-2.5 pt-1 pb-0.5 text-[10px] font-semibold tracking-wide text-slate-400">
                    {query.trim() === '' ? '工作空间最近任务' : '搜索结果'}
                  </div>
                )}
                {visibleResults.map(renderOption)}
                {!loading && !error && visibleResults.length === 0 && visibleWeekTasks.length === 0 && (
                  <div className="px-2.5 py-3 text-[11px] text-slate-400">没有找到可添加的任务</div>
                )}
              </>
            )}
          </div>
        </div>
      )}
    </div>
  );
};
