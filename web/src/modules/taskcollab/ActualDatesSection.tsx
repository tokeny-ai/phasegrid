import React, { useEffect, useMemo, useState } from 'react';
import { CalendarClock, Clock, RotateCcw, Save } from 'lucide-react';
import {
  formatEndSlotInclusive,
  formatSlotShort,
  getTodaySlot,
  parseIsoDateToSlot,
  slotToIsoDate,
} from '../../calendar/bitsetCalendar';
import { apiRequest, PhaseGridApiError } from '../useModuleApi';
import type { TaskDetailSectionProps } from '../registry';
import { SelectDropdown } from '../../shared/SelectDropdown';
import { projectStore, useProjectStore } from '../../store/projectStore';
import { computeScheduleVariance, formatVarianceDays } from './utils';

const HALF_OPTIONS = [
  { value: 'AM', label: '上午' },
  { value: 'PM', label: '下午' },
] as const;

export const ActualDatesSection: React.FC<TaskDetailSectionProps> = ({ task, project }) => {
  const canWrite = useProjectStore((s) => s.canWrite);
  const runtimeMode = useProjectStore((s) => s.runtimeMode);
  const offline = runtimeMode !== 'online';

  const [startDate, setStartDate] = useState('');
  const [startHalf, setStartHalf] = useState<'AM' | 'PM'>('AM');
  const [endDate, setEndDate] = useState('');
  const [endHalf, setEndHalf] = useState<'AM' | 'PM'>('PM');
  const [hoursDraft, setHoursDraft] = useState('');
  const [saving, setSaving] = useState(false);
  const [errorMsg, setErrorMsg] = useState('');

  useEffect(() => {
    if (task.actualStartSlot !== undefined) {
      setStartDate(slotToIsoDate(task.actualStartSlot));
      setStartHalf((task.actualStartSlot & 1) === 1 ? 'PM' : 'AM');
    } else {
      setStartDate('');
      setStartHalf('AM');
    }
    if (task.actualEndSlot !== undefined) {
      setEndDate(slotToIsoDate(task.actualEndSlot));
      setEndHalf((task.actualEndSlot & 1) === 1 ? 'PM' : 'AM');
    } else {
      setEndDate('');
      setEndHalf('PM');
    }
    if (task.plannedHoursOverrideTenths !== undefined) {
      setHoursDraft((task.plannedHoursOverrideTenths / 10).toFixed(1).replace(/\.0$/, ''));
    } else {
      setHoursDraft('');
    }
    setErrorMsg('');
  }, [
    task.id,
    task.actualStartSlot,
    task.actualEndSlot,
    task.plannedHoursOverrideTenths,
  ]);

  const variance = useMemo(() => computeScheduleVariance(task), [task]);
  const startVarBadge =
    variance.startVarianceDays !== null ? formatVarianceDays(variance.startVarianceDays) : null;
  const endVarBadge =
    variance.endVarianceDays !== null ? formatVarianceDays(variance.endVarianceDays) : null;

  const patchTask = async (payload: Record<string, unknown>, toastLabel: string) => {
    if (offline) {
      projectStore.pushToast('info', '本地沙盒模式下请登录在线项目后保存实际进度与工时');
      return;
    }
    setSaving(true);
    setErrorMsg('');
    try {
      await apiRequest(
        `/api/v1/projects/${encodeURIComponent(project.id)}/tasks/${encodeURIComponent(task.id)}`,
        {
          method: 'PATCH',
          body: payload,
        }
      );
      await projectStore.loadOnlineProjectSnapshot(project.id);
      projectStore.pushToast('success', toastLabel);
    } catch (err) {
      if (!projectStore.handleQuotaError(err)) {
        const msg =
          err instanceof PhaseGridApiError ? err.message : '保存实际进度与计划工时失败';
        setErrorMsg(msg);
        projectStore.pushToast('error', msg);
      }
    } finally {
      setSaving(false);
    }
  };

  const handleSaveDatesAndHours = () => {
    if (!canWrite || saving) return;
    const nextStartSlot = startDate ? parseIsoDateToSlot(startDate, startHalf) : null;
    const nextEndSlot = endDate ? parseIsoDateToSlot(endDate, endHalf) : null;
    if (nextStartSlot !== null && nextEndSlot !== null && nextEndSlot < nextStartSlot) {
      setErrorMsg('实际完成时间不能早于实际开始时间');
      return;
    }

    let nextPlannedTenths: number | null = null;
    const trimmedHours = hoursDraft.trim();
    if (trimmedHours !== '') {
      const parsed = Number(trimmedHours);
      if (!Number.isFinite(parsed) || parsed < 0 || parsed > 9999.9) {
        setErrorMsg('计划工时须在 0 ~ 9999.9 小时之间');
        return;
      }
      nextPlannedTenths = Math.round(parsed * 10);
    }

    void patchTask(
      {
        actualStartSlot: nextStartSlot,
        actualEndSlot: nextEndSlot,
        plannedHoursOverrideTenths: nextPlannedTenths,
      },
      '已更新实际进度与计划工时'
    );
  };

  const setTodayStart = () => {
    const today = getTodaySlot();
    setStartDate(slotToIsoDate(today));
    setStartHalf((today & 1) === 1 ? 'PM' : 'AM');
    setErrorMsg('');
  };

  const setTodayEnd = () => {
    const today = getTodaySlot();
    setEndDate(slotToIsoDate(today));
    setEndHalf((today & 1) === 1 ? 'PM' : 'AM');
    setErrorMsg('');
  };

  const renderVariancePill = (
    prefix: string,
    badge: { label: string; tone: 'ahead' | 'ontime' | 'late' }
  ) => {
    const toneCls =
      badge.tone === 'late'
        ? 'border-red-200 bg-red-50 text-red-700'
        : badge.tone === 'ahead'
        ? 'border-emerald-200 bg-emerald-50 text-emerald-700'
        : 'border-slate-200 bg-slate-100 text-slate-600';
    return (
      <span className={`inline-flex items-center rounded-md border px-1.5 py-0.5 text-[10px] font-semibold ${toneCls}`}>
        {prefix}：{badge.label}
      </span>
    );
  };

  return (
    <div className="space-y-2.5">
      {/* Planned Hours Override */}
      <div>
        <label className="mb-1 flex items-center justify-between text-[11px] font-medium text-slate-600">
          <span className="inline-flex items-center gap-1">
            <Clock className="h-3 w-3 text-slate-400" />
            计划工时 (h)
          </span>
          {hoursDraft !== '' && canWrite && !offline && (
            <button
              type="button"
              onClick={() => setHoursDraft('')}
              className="cursor-pointer text-[10px] text-slate-400 hover:text-indigo-600"
              title="恢复按工期自动计算"
            >
              恢复默认
            </button>
          )}
        </label>
        <input
          type="number"
          min={0}
          max={9999.9}
          step={0.5}
          disabled={!canWrite || offline || saving || task.isSummary}
          value={hoursDraft}
          onChange={(e) => setHoursDraft(e.target.value)}
          placeholder={`自动 ${variance.defaultPlannedHours} h`}
          className="h-8 w-full rounded-lg border border-slate-300 bg-white px-2.5 text-xs text-slate-900 tabular-nums outline-none focus:border-indigo-600 disabled:bg-slate-50"
        />
      </div>

      {/* Planned vs Actual Summary Banner */}
      <div className="rounded-lg border border-slate-200/80 bg-slate-50/70 px-2.5 py-2 text-[11px] text-slate-600">
        <div className="flex items-center justify-between gap-2">
          <span className="inline-flex items-center gap-1 font-medium text-slate-700">
            <CalendarClock className="h-3.5 w-3.5 text-indigo-600" />
            计划排期：{formatSlotShort(task.startSlot)} ~ {formatEndSlotInclusive(task.endSlot, task.startSlot)}
          </span>
          <span className="font-mono text-[10px] text-slate-500 tabular-nums">
            {variance.effectivePlannedHours} h
          </span>
        </div>
        {(startVarBadge || endVarBadge) && (
          <div className="mt-1.5 flex flex-wrap gap-1.5">
            {startVarBadge && renderVariancePill('开工偏差', startVarBadge)}
            {endVarBadge && renderVariancePill('完工偏差', endVarBadge)}
          </div>
        )}
      </div>

      {/* Actual Start & End Pickers */}
      {task.isSummary ? (
        <div className="rounded-lg border border-dashed border-slate-200 px-2.5 py-2 text-[11px] text-slate-400">
          汇总父任务不直接录入实际日期，请在叶任务上维护实际开工与完工时间。
        </div>
      ) : (
        <div className="space-y-2">
          {/* Actual Start */}
          <div className="space-y-1">
            <div className="flex items-center justify-between text-[11px]">
              <span className="font-medium text-slate-600">实际开始</span>
              {canWrite && !offline && (
                <div className="flex items-center gap-2">
                  <button
                    type="button"
                    onClick={setTodayStart}
                    className="cursor-pointer text-[10px] font-medium text-indigo-600 hover:underline"
                  >
                    设为今天
                  </button>
                  {startDate && (
                    <button
                      type="button"
                      onClick={() => setStartDate('')}
                      className="inline-flex cursor-pointer items-center gap-0.5 text-[10px] text-slate-400 hover:text-red-600"
                    >
                      <RotateCcw className="h-2.5 w-2.5" />
                      清除
                    </button>
                  )}
                </div>
              )}
            </div>
            <div className="flex items-center gap-1.5">
              <input
                type="date"
                disabled={!canWrite || offline || saving}
                value={startDate}
                onChange={(e) => setStartDate(e.target.value)}
                aria-label="实际开始日期"
                className="h-8 min-w-0 flex-1 rounded-lg border border-slate-300 bg-white px-2 text-xs text-slate-800 outline-none focus:border-indigo-600 disabled:bg-slate-50"
              />
              <SelectDropdown
                disabled={!canWrite || offline || saving || !startDate}
                value={startHalf}
                onChange={(v) => setStartHalf(v as 'AM' | 'PM')}
                size="sm"
                className="w-20 shrink-0"
                minMenuWidth={84}
                aria-label="实际开始上下午"
                options={HALF_OPTIONS}
              />
            </div>
          </div>

          {/* Actual End */}
          <div className="space-y-1">
            <div className="flex items-center justify-between text-[11px]">
              <span className="font-medium text-slate-600">实际完成</span>
              {canWrite && !offline && (
                <div className="flex items-center gap-2">
                  <button
                    type="button"
                    onClick={setTodayEnd}
                    className="cursor-pointer text-[10px] font-medium text-indigo-600 hover:underline"
                  >
                    设为今天
                  </button>
                  {endDate && (
                    <button
                      type="button"
                      onClick={() => setEndDate('')}
                      className="inline-flex cursor-pointer items-center gap-0.5 text-[10px] text-slate-400 hover:text-red-600"
                    >
                      <RotateCcw className="h-2.5 w-2.5" />
                      清除
                    </button>
                  )}
                </div>
              )}
            </div>
            <div className="flex items-center gap-1.5">
              <input
                type="date"
                disabled={!canWrite || offline || saving}
                value={endDate}
                onChange={(e) => setEndDate(e.target.value)}
                aria-label="实际完成日期"
                className="h-8 min-w-0 flex-1 rounded-lg border border-slate-300 bg-white px-2 text-xs text-slate-800 outline-none focus:border-indigo-600 disabled:bg-slate-50"
              />
              <SelectDropdown
                disabled={!canWrite || offline || saving || !endDate}
                value={endHalf}
                onChange={(v) => setEndHalf(v as 'AM' | 'PM')}
                size="sm"
                className="w-20 shrink-0"
                minMenuWidth={84}
                aria-label="实际完成上下午"
                options={HALF_OPTIONS}
              />
            </div>
          </div>

          {errorMsg && <div className="text-[11px] font-medium text-red-600">{errorMsg}</div>}

          {offline ? (
            <div className="text-[10px] text-slate-400">
              当前为本地沙盒模式，登录后即可同步保存实际进度与工时。
            </div>
          ) : (
            canWrite && (
              <div className="flex items-center justify-between pt-0.5">
                <span className="text-[10px] text-slate-400">
                  状态转进行中/已完成时自动填写，支持手动修正
                </span>
                <button
                  type="button"
                  disabled={saving}
                  onClick={handleSaveDatesAndHours}
                  className="inline-flex shrink-0 cursor-pointer items-center gap-1 rounded-lg bg-indigo-600 px-2.5 py-1 text-[11px] font-semibold text-white hover:bg-indigo-500 disabled:opacity-45"
                >
                  <Save className="h-3 w-3" />
                  {saving ? '保存中...' : '保存进度'}
                </button>
              </div>
            )
          )}
        </div>
      )}
    </div>
  );
};
