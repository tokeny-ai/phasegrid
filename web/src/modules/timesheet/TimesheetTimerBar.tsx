import React, { useEffect, useMemo, useState } from 'react';
import { Check, Pause, Play, RotateCcw, Timer } from 'lucide-react';
import { SelectDropdown, type SelectOption } from '../../shared/SelectDropdown';
import {
  NON_PROJECT_CATEGORIES,
  TIMESHEET_CATEGORY_META,
  type AssignableTaskDTO,
  type TimesheetCategory,
} from './types';
import { formatTimerDuration, secondsToLogMinutes, toLocalISODate } from './utils';

const TIMER_STORAGE_PREFIX = 'phg_timesheet_timer_v1_';

function timerStorageKey(workspaceId: string): string {
  return `${TIMER_STORAGE_PREFIX}${workspaceId}`;
}

interface StoredTimerState {
  workspaceId: string;
  targetKey: string;
  targetLabel?: string;
  targetProjectId?: string;
  targetTaskId?: string;
  note: string;
  running: boolean;
  accumulatedSec: number;
  startedAtMs: number;
}

export interface TimesheetTimerBarProps {
  workspaceId: string;
  tasks: AssignableTaskDTO[];
  disabled?: boolean;
  onLogTime: (payload: {
    projectId?: string;
    taskId?: string;
    category: TimesheetCategory;
    workDate: string;
    minutes: number;
    note: string;
  }) => Promise<boolean>;
}

function loadTimerState(workspaceId: string): StoredTimerState | null {
  if (!workspaceId) return null;
  try {
    const raw = localStorage.getItem(timerStorageKey(workspaceId));
    if (!raw) return null;
    const parsed = JSON.parse(raw) as StoredTimerState;
    if (parsed.workspaceId !== workspaceId) return null;
    return parsed;
  } catch {
    return null;
  }
}

function saveTimerState(workspaceId: string, state: StoredTimerState | null): void {
  if (!workspaceId) return;
  try {
    const key = timerStorageKey(workspaceId);
    if (!state) {
      localStorage.removeItem(key);
    } else {
      localStorage.setItem(key, JSON.stringify(state));
    }
  } catch {
    // ignore storage quota failures
  }
}

export const TimesheetTimerBar: React.FC<TimesheetTimerBarProps> = ({
  workspaceId,
  tasks,
  disabled = false,
  onLogTime,
}) => {
  const initial = useMemo(() => loadTimerState(workspaceId), [workspaceId]);

  const [targetKey, setTargetKey] = useState<string>(() => {
    if (initial?.targetKey) return initial.targetKey;
    return tasks[0] ? `task:${tasks[0].taskId}` : 'cat:meeting';
  });
  const [targetLabel, setTargetLabel] = useState<string>(initial?.targetLabel ?? '');
  const [targetProjectId, setTargetProjectId] = useState<string | undefined>(
    initial?.targetProjectId
  );
  const [targetTaskId, setTargetTaskId] = useState<string | undefined>(initial?.targetTaskId);
  const [note, setNote] = useState<string>(initial?.note ?? '');
  const [running, setRunning] = useState<boolean>(initial?.running ?? false);
  const [accumulatedSec, setAccumulatedSec] = useState<number>(initial?.accumulatedSec ?? 0);
  const [startedAtMs, setStartedAtMs] = useState<number>(initial?.startedAtMs ?? 0);
  const [tickNow, setTickNow] = useState<number>(() => Date.now());
  const [saving, setSaving] = useState(false);
  const [confirmReset, setConfirmReset] = useState(false);

  const elapsedSec = running
    ? accumulatedSec + Math.max(0, Math.floor((tickNow - startedAtMs) / 1000))
    : accumulatedSec;

  // Keep targetLabel / project metadata updated when the selected task is present in the current week's task list.
  useEffect(() => {
    if (!targetKey.startsWith('task:')) return;
    const tid = targetKey.slice(5);
    const found = tasks.find((t) => t.taskId === tid);
    if (found) {
      setTargetLabel(`${found.projectCode} · ${found.title}`);
      setTargetProjectId(found.projectId);
      setTargetTaskId(found.taskId);
    }
  }, [tasks, targetKey]);

  // Sync default selection ONLY when idle (never overwrite active or paused running task across week navigation!).
  useEffect(() => {
    if (running || accumulatedSec > 0) return;
    if (
      !targetKey ||
      (targetKey.startsWith('task:') && !tasks.some((t) => `task:${t.taskId}` === targetKey))
    ) {
      if (tasks[0]) {
        setTargetKey(`task:${tasks[0].taskId}`);
        setTargetLabel(`${tasks[0].projectCode} · ${tasks[0].title}`);
        setTargetProjectId(tasks[0].projectId);
        setTargetTaskId(tasks[0].taskId);
      } else {
        setTargetKey('cat:meeting');
        setTargetLabel('');
        setTargetProjectId(undefined);
        setTargetTaskId(undefined);
      }
    }
  }, [tasks, targetKey, running, accumulatedSec]);

  useEffect(() => {
    if (!running) return;
    const id = window.setInterval(() => setTickNow(Date.now()), 1000);
    return () => window.clearInterval(id);
  }, [running]);

  useEffect(() => {
    if (accumulatedSec === 0 && !running && !note) {
      saveTimerState(workspaceId, null);
      return;
    }
    saveTimerState(workspaceId, {
      workspaceId,
      targetKey,
      targetLabel,
      targetProjectId,
      targetTaskId,
      note,
      running,
      accumulatedSec,
      startedAtMs,
    });
  }, [
    workspaceId,
    targetKey,
    targetLabel,
    targetProjectId,
    targetTaskId,
    note,
    running,
    accumulatedSec,
    startedAtMs,
  ]);

  const targetOptions: SelectOption<string>[] = useMemo(() => {
    const opts: SelectOption<string>[] = tasks.map((t) => ({
      value: `task:${t.taskId}`,
      label: `${t.projectCode} · ${t.title}`,
      description: t.projectName,
      dotColor: t.assignedToMe ? '#4F46E5' : '#94A3B8',
    }));
    if (targetKey.startsWith('task:') && !tasks.some((t) => `task:${t.taskId}` === targetKey)) {
      opts.unshift({
        value: targetKey,
        label: targetLabel || targetKey.slice(5),
        description: '当前计时任务',
        dotColor: '#4F46E5',
      });
    }
    for (const cat of NON_PROJECT_CATEGORIES) {
      const meta = TIMESHEET_CATEGORY_META[cat];
      opts.push({
        value: `cat:${cat}`,
        label: `非项目 · ${meta.label}`,
        dotColor: meta.dot,
      });
    }
    return opts;
  }, [tasks, targetKey, targetLabel]);

  const handleSelectTarget = (nextKey: string) => {
    setTargetKey(nextKey);
    if (nextKey.startsWith('task:')) {
      const tid = nextKey.slice(5);
      const found = tasks.find((t) => t.taskId === tid);
      if (found) {
        setTargetLabel(`${found.projectCode} · ${found.title}`);
        setTargetProjectId(found.projectId);
        setTargetTaskId(found.taskId);
      }
    } else {
      setTargetLabel('');
      setTargetProjectId(undefined);
      setTargetTaskId(undefined);
    }
  };

  const handleToggleStartPause = () => {
    if (running) {
      const now = Date.now();
      const total = accumulatedSec + Math.max(0, Math.floor((now - startedAtMs) / 1000));
      setAccumulatedSec(total);
      setRunning(false);
      setStartedAtMs(0);
    } else {
      if (disabled) return;
      const now = Date.now();
      setStartedAtMs(now);
      setTickNow(now);
      setRunning(true);
    }
  };

  const handleReset = () => {
    setConfirmReset(false);
    setRunning(false);
    setAccumulatedSec(0);
    setStartedAtMs(0);
    setNote('');
    saveTimerState(workspaceId, null);
  };

  const handleCommitLog = async () => {
    const mins = secondsToLogMinutes(elapsedSec);
    if (mins <= 0 || saving || disabled) return;

    let category: TimesheetCategory = 'other';
    let projectId: string | undefined;
    let taskId: string | undefined;

    if (targetKey.startsWith('task:')) {
      const tid = targetKey.slice(5);
      const found = tasks.find((t) => t.taskId === tid);
      if (found) {
        category = 'project';
        projectId = found.projectId;
        taskId = found.taskId;
      } else if (targetProjectId && (targetTaskId || tid)) {
        category = 'project';
        projectId = targetProjectId;
        taskId = targetTaskId || tid;
      }
    } else if (targetKey.startsWith('cat:')) {
      category = targetKey.slice(4) as TimesheetCategory;
    }

    setSaving(true);
    const ok = await onLogTime({
      projectId,
      taskId,
      category,
      workDate: toLocalISODate(new Date()),
      minutes: mins,
      note: note.trim(),
    });
    setSaving(false);
    if (ok) {
      handleReset();
    }
  };

  return (
    <div
      data-testid="timesheet-timer-bar"
      className="flex flex-wrap items-center gap-2.5 rounded-xl border border-slate-200/90 bg-gradient-to-r from-indigo-50/55 via-white to-white px-3.5 py-2.5 shadow-2xs"
    >
      <div className="flex items-center gap-2">
        <span
          className={`inline-flex h-7 w-7 items-center justify-center rounded-lg ${
            running ? 'bg-indigo-600 text-white' : 'bg-indigo-100 text-indigo-600'
          }`}
        >
          <Timer className={`h-4 w-4 ${running ? 'animate-pulse' : ''}`} />
        </span>
        <div>
          <div className="text-[11px] font-semibold text-slate-500">实时计时器</div>
          <div
            data-testid="timesheet-timer-readout"
            className="font-mono text-base leading-none font-bold text-slate-900 tabular-nums"
          >
            {formatTimerDuration(elapsedSec)}
          </div>
        </div>
      </div>

      <div className="h-6 w-px bg-slate-200 hidden sm:block" />

      <SelectDropdown
        value={targetKey}
        onChange={handleSelectTarget}
        options={targetOptions}
        searchable={true}
        searchPlaceholder="搜索任务或非项目分类..."
        placeholder="选择计时事项..."
        disabled={disabled || saving}
        size="sm"
        minMenuWidth={260}
        className="min-w-[200px] flex-1 max-w-xs"
        aria-label="选择计时任务"
        data-testid="timesheet-timer-target"
      />

      <input
        type="text"
        maxLength={200}
        disabled={disabled || saving}
        value={note}
        onChange={(e) => setNote(e.target.value)}
        placeholder="本次工作简述（可选）"
        className="h-8 min-w-[140px] flex-1 max-w-xs rounded-lg border border-slate-200 bg-white px-2.5 text-xs text-slate-800 outline-none focus:border-indigo-500 disabled:bg-slate-50"
      />

      <div className="flex items-center gap-1.5 ml-auto">
        <button
          type="button"
          disabled={(!running && disabled) || saving}
          data-testid="timesheet-timer-toggle"
          onClick={handleToggleStartPause}
          className={`inline-flex h-8 cursor-pointer items-center gap-1.5 rounded-lg px-3 text-xs font-semibold transition-colors disabled:cursor-not-allowed disabled:opacity-50 ${
            running
              ? 'bg-amber-500 text-white hover:bg-amber-600'
              : 'bg-indigo-600 text-white hover:bg-indigo-500'
          }`}
        >
          {running ? (
            <>
              <Pause className="h-3.5 w-3.5" />
              <span>暂停</span>
            </>
          ) : (
            <>
              <Play className="h-3.5 w-3.5" />
              <span>{elapsedSec > 0 ? '继续' : '开始计时'}</span>
            </>
          )}
        </button>

        {elapsedSec > 0 && (
          <>
            <button
              type="button"
              disabled={disabled || saving}
              data-testid="timesheet-timer-commit"
              onClick={() => void handleCommitLog()}
              className="inline-flex h-8 cursor-pointer items-center gap-1 rounded-lg border border-emerald-200 bg-emerald-50 px-2.5 text-xs font-semibold text-emerald-700 hover:bg-emerald-100 disabled:opacity-50"
            >
              <Check className="h-3.5 w-3.5" />
              <span>{saving ? '记录中...' : `记入今日 (${secondsToLogMinutes(elapsedSec)}分钟)`}</span>
            </button>
            {confirmReset ? (
              <span className="inline-flex items-center gap-1 rounded-lg border border-rose-200 bg-rose-50 px-2 py-1 text-[11px]">
                <span className="font-medium text-rose-700">确认清零？</span>
                <button
                  type="button"
                  disabled={saving}
                  data-testid="timesheet-timer-confirm-reset"
                  onClick={handleReset}
                  className="cursor-pointer rounded bg-rose-600 px-2 py-0.5 font-semibold text-white hover:bg-rose-700"
                >
                  清零
                </button>
                <button
                  type="button"
                  onClick={() => setConfirmReset(false)}
                  className="cursor-pointer rounded border border-slate-200 bg-white px-1.5 py-0.5 font-medium text-slate-600 hover:bg-slate-50"
                >
                  取消
                </button>
              </span>
            ) : (
              <button
                type="button"
                disabled={saving}
                onClick={() => setConfirmReset(true)}
                title="重置计时器"
                aria-label="重置计时器"
                className="inline-flex h-8 w-8 cursor-pointer items-center justify-center rounded-lg border border-slate-200 bg-white text-slate-500 hover:bg-slate-50 hover:text-slate-800"
              >
                <RotateCcw className="h-3.5 w-3.5" />
              </button>
            )}
          </>
        )}
      </div>
    </div>
  );
};
