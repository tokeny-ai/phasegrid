import React, { useEffect, useState } from 'react';
import { CalendarClock, Loader2, Repeat, Save, Trash2 } from 'lucide-react';
import { dayIdxToCivil, slotToIsoDate } from '../../calendar/bitsetCalendar';
import { SelectDropdown } from '../../shared/SelectDropdown';
import { projectStore, useProjectStore } from '../../store/projectStore';
import type { TaskDetailSectionProps } from '../registry';
import { PhaseGridApiError, apiRequest, useModuleApi } from '../useModuleApi';
import {
  RECURRENCE_RULE_OPTIONS,
  RECURRENCE_TRIGGER_OPTIONS,
  WEEKDAY_CHIPS,
  formatRecurrenceSummary,
  hasWeekdayBit,
  toggleWeekdayBit,
  type RecurrenceRuleType,
  type RecurrenceTriggerMode,
  type TaskRecurrenceDTO,
} from './types';

function defaultRuleDraftFromSlot(slot: number): {
  ruleType: RecurrenceRuleType;
  intervalVal: number;
  weekdaysMask: number;
  monthDay: number;
  triggerMode: RecurrenceTriggerMode;
  leadWorkdays: number;
  enabled: boolean;
} {
  const civil = dayIdxToCivil(Math.max(0, slot >> 1));
  return {
    ruleType: 'weekly',
    intervalVal: 1,
    weekdaysMask: 1 << civil.weekday,
    monthDay: civil.day,
    triggerMode: 'on_complete',
    leadWorkdays: 0,
    enabled: true,
  };
}

export const TaskRecurrenceSection: React.FC<TaskDetailSectionProps> = ({ task, project }) => {
  const canWrite = useProjectStore((s) => s.canWrite);

  const endpoint = `/api/v1/projects/${encodeURIComponent(project.id)}/tasks/${encodeURIComponent(
    task.id
  )}/recurrence`;
  const { data, error, loading, offline, reload } = useModuleApi<{
    recurrence: TaskRecurrenceDTO | null;
  }>(endpoint);

  const [saved, setSaved] = useState<TaskRecurrenceDTO | null>(null);
  const [editing, setEditing] = useState(false);
  const [ruleType, setRuleType] = useState<RecurrenceRuleType>('weekly');
  const [intervalVal, setIntervalVal] = useState<number>(1);
  const [weekdaysMask, setWeekdaysMask] = useState<number>(2); // Monday
  const [monthDay, setMonthDay] = useState<number>(1);
  const [triggerMode, setTriggerMode] = useState<RecurrenceTriggerMode>('on_complete');
  const [leadWorkdays, setLeadWorkdays] = useState<number>(0);
  const [enabled, setEnabled] = useState<boolean>(true);
  const [saving, setSaving] = useState(false);
  const [togglingEnabled, setTogglingEnabled] = useState(false);
  const [confirmDelete, setConfirmDelete] = useState(false);
  const [removing, setRemoving] = useState(false);

  useEffect(() => {
    const rec = data?.recurrence ?? null;
    setSaved(rec);
    setConfirmDelete(false);
    if (rec) {
      setRuleType(rec.ruleType);
      setIntervalVal(rec.intervalVal || 1);
      setWeekdaysMask(rec.weekdaysMask || 2);
      setMonthDay(rec.monthDay || 1);
      setTriggerMode(rec.triggerMode || 'on_complete');
      setLeadWorkdays(rec.leadWorkdays || 0);
      setEnabled(rec.enabled);
      setEditing(true);
    } else {
      const def = defaultRuleDraftFromSlot(task.startSlot);
      setRuleType(def.ruleType);
      setIntervalVal(def.intervalVal);
      setWeekdaysMask(def.weekdaysMask);
      setMonthDay(def.monthDay);
      setTriggerMode(def.triggerMode);
      setLeadWorkdays(def.leadWorkdays);
      setEnabled(true);
      setEditing(false);
    }
  }, [data, task.id, task.startSlot]);

  if (offline) {
    return (
      <div className="rounded-lg border border-slate-200 bg-slate-50 px-3 py-2 text-[11px] text-slate-500">
        本地沙盒模式暂不支持重复任务自动生成，请切换至在线模式配置。
      </div>
    );
  }

  if (task.isSummary) {
    return (
      <div className="rounded-lg border border-slate-200 bg-slate-50 px-3 py-2 text-[11px] text-slate-500">
        汇总父任务不支持配置重复规则，请在具体叶任务上设置循环周期。
      </div>
    );
  }

  const handleSave = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!canWrite || saving) return;
    setSaving(true);
    try {
      const res = await apiRequest<{ recurrence: TaskRecurrenceDTO }>(endpoint, {
        method: 'PUT',
        body: {
          ruleType,
          intervalVal: Math.max(1, Math.min(365, Math.round(intervalVal) || 1)),
          weekdaysMask: ruleType === 'weekly' ? weekdaysMask : 0,
          monthDay: ruleType === 'monthly' ? Math.max(1, Math.min(31, Math.round(monthDay) || 1)) : 0,
          triggerMode,
          leadWorkdays:
            triggerMode === 'calendar_ahead'
              ? Math.max(0, Math.min(60, Math.round(leadWorkdays) || 0))
              : 0,
          enabled,
        },
      });
      setSaved(res.recurrence);
      setEditing(true);
      projectStore.pushToast('success', '已保存重复任务规则');
      reload();
    } catch (err) {
      const msg = err instanceof PhaseGridApiError ? err.message : '保存重复规则失败';
      projectStore.pushToast('error', msg);
    } finally {
      setSaving(false);
    }
  };

  const handleToggleEnabled = async () => {
    if (!canWrite || saving || togglingEnabled) return;
    const nextEnabled = !enabled;
    setEnabled(nextEnabled);
    if (!saved) return;
    setTogglingEnabled(true);
    try {
      const res = await apiRequest<{ recurrence: TaskRecurrenceDTO }>(endpoint, {
        method: 'PUT',
        body: {
          ruleType: saved.ruleType,
          intervalVal: Math.max(1, Math.min(365, Math.round(saved.intervalVal) || 1)),
          weekdaysMask: saved.ruleType === 'weekly' ? saved.weekdaysMask : 0,
          monthDay:
            saved.ruleType === 'monthly'
              ? Math.max(1, Math.min(31, Math.round(saved.monthDay) || 1))
              : 0,
          triggerMode: saved.triggerMode || 'on_complete',
          leadWorkdays:
            saved.triggerMode === 'calendar_ahead'
              ? Math.max(0, Math.min(60, Math.round(saved.leadWorkdays) || 0))
              : 0,
          enabled: nextEnabled,
        },
      });
      setSaved(res.recurrence);
      setEnabled(res.recurrence.enabled);
      projectStore.pushToast(
        'success',
        nextEnabled ? '已启用重复任务规则' : '已暂停重复任务规则'
      );
      reload();
    } catch (err) {
      setEnabled(!nextEnabled);
      const msg = err instanceof PhaseGridApiError ? err.message : '切换重复规则状态失败';
      projectStore.pushToast('error', msg);
    } finally {
      setTogglingEnabled(false);
    }
  };

  const handleDelete = async () => {
    if (!canWrite || removing) return;
    setRemoving(true);
    try {
      await apiRequest<{ deleted: boolean }>(endpoint, { method: 'DELETE' });
      setSaved(null);
      setEditing(false);
      setConfirmDelete(false);
      projectStore.pushToast('success', '已移除重复任务规则');
      reload();
    } catch (err) {
      const msg = err instanceof PhaseGridApiError ? err.message : '移除重复规则失败';
      projectStore.pushToast('error', msg);
    } finally {
      setRemoving(false);
    }
  };

  const summaryText = formatRecurrenceSummary({
    ruleType,
    intervalVal,
    weekdaysMask,
    monthDay,
    triggerMode,
    leadWorkdays,
    enabled,
  });

  if (!editing && !saved) {
    return (
      <div className="flex items-center justify-between rounded-xl border border-dashed border-slate-200 bg-slate-50/70 px-3 py-2.5">
        <div className="flex items-center gap-2 text-[11px] text-slate-500">
          <Repeat className="h-3.5 w-3.5 text-slate-400" />
          <span>未设置循环重复规则</span>
        </div>
        {canWrite && (
          <button
            type="button"
            data-testid="recurrence-enable-btn"
            onClick={() => setEditing(true)}
            className="cursor-pointer rounded-lg border border-indigo-200 bg-white px-2.5 py-1 text-[11px] font-semibold text-indigo-700 hover:bg-indigo-50"
          >
            启用重复
          </button>
        )}
      </div>
    );
  }

  return (
    <form
      onSubmit={(e) => void handleSave(e)}
      className="space-y-2.5 rounded-xl border border-slate-200 bg-slate-50/70 p-3"
    >
      {/* Status bar + Enable switch */}
      <div className="flex items-center justify-between gap-2">
        <div className="flex min-w-0 items-center gap-1.5 text-[11px] font-medium text-indigo-800">
          <Repeat className="h-3.5 w-3.5 shrink-0 text-indigo-600" />
          <span className="truncate">{summaryText}</span>
        </div>
        <div className="flex shrink-0 items-center gap-1.5">
          {loading && <Loader2 className="h-3 w-3 animate-spin text-slate-400" />}
          <button
            type="button"
            role="switch"
            aria-checked={enabled}
            aria-label="启用重复规则"
            disabled={!canWrite || togglingEnabled || saving}
            onClick={() => void handleToggleEnabled()}
            className={`relative inline-flex h-4 w-7 cursor-pointer items-center rounded-full transition-colors disabled:opacity-45 ${
              enabled ? 'bg-indigo-600' : 'bg-slate-300'
            }`}
          >
            <span
              className={`inline-block h-3 w-3 rounded-full bg-white shadow-xs transition-transform ${
                enabled ? 'translate-x-3.5' : 'translate-x-0.5'
              }`}
            />
          </button>
        </div>
      </div>

      {error && (
        <div className="rounded-lg border border-red-200 bg-red-50 px-2 py-1 text-[11px] text-red-700">
          加载重复规则失败：{error.message}
        </div>
      )}

      {/* Frequency picker (SelectDropdown) & Interval */}
      <div className="grid grid-cols-2 gap-2">
        <div>
          <label className="mb-1 block text-[11px] text-slate-600">重复频率</label>
          <SelectDropdown
            disabled={!canWrite}
            value={ruleType}
            onChange={(v) => setRuleType(v)}
            size="sm"
            className="w-full"
            minMenuWidth={190}
            aria-label="重复频率"
            options={RECURRENCE_RULE_OPTIONS}
          />
        </div>

        <div>
          <label className="mb-1 block text-[11px] text-slate-600">
            {ruleType === 'weekly'
              ? '间隔周数'
              : ruleType === 'monthly'
              ? '间隔月数'
              : ruleType === 'workdays'
              ? '间隔工作日'
              : '间隔天数'}
          </label>
          <div className="flex items-center gap-1">
            <input
              type="number"
              min={1}
              max={365}
              disabled={!canWrite}
              value={intervalVal}
              onChange={(e) => setIntervalVal(Math.max(1, Math.min(365, Number(e.target.value) || 1)))}
              className="h-8 w-full rounded-lg border border-slate-300 bg-white px-2.5 text-xs font-semibold tabular-nums outline-none focus:border-indigo-500 disabled:bg-slate-100"
            />
          </div>
        </div>
      </div>

      {/* Weekly weekday chips */}
      {ruleType === 'weekly' && (
        <div>
          <label className="mb-1 block text-[11px] text-slate-600">重复星期（自动顺延法定节假日）</label>
          <div className="grid grid-cols-7 gap-1">
            {WEEKDAY_CHIPS.map((chip) => {
              const active = hasWeekdayBit(weekdaysMask, chip.bit);
              return (
                <button
                  key={chip.bit}
                  type="button"
                  disabled={!canWrite}
                  aria-pressed={active}
                  title={chip.label}
                  onClick={() => setWeekdaysMask((m) => toggleWeekdayBit(m, chip.bit))}
                  className={`h-7 cursor-pointer rounded-lg border text-[11px] font-semibold transition-colors disabled:cursor-not-allowed ${
                    active
                      ? 'border-indigo-600 bg-indigo-600 text-white'
                      : 'border-slate-200 bg-white text-slate-600 hover:border-indigo-300 hover:text-indigo-700'
                  }`}
                >
                  {chip.short}
                </button>
              );
            })}
          </div>
        </div>
      )}

      {/* Monthly day of month */}
      {ruleType === 'monthly' && (
        <div>
          <label className="mb-1 block text-[11px] text-slate-600">
            每月日期（1–31，小月自动对齐月末）
          </label>
          <input
            type="number"
            min={1}
            max={31}
            disabled={!canWrite}
            value={monthDay}
            onChange={(e) => setMonthDay(Math.max(1, Math.min(31, Number(e.target.value) || 1)))}
            className="h-8 w-28 rounded-lg border border-slate-300 bg-white px-2.5 text-xs font-semibold tabular-nums outline-none focus:border-indigo-500 disabled:bg-slate-100"
          />
        </div>
      )}

      {/* Trigger mode picker (SelectDropdown) */}
      <div className="space-y-2">
        <div>
          <label className="mb-1 block text-[11px] text-slate-600">生成时机</label>
          <SelectDropdown
            disabled={!canWrite}
            value={triggerMode}
            onChange={(v) => setTriggerMode(v)}
            size="sm"
            className="w-full"
            minMenuWidth={240}
            aria-label="生成时机"
            options={RECURRENCE_TRIGGER_OPTIONS}
          />
        </div>

        {triggerMode === 'calendar_ahead' && (
          <div className="flex items-center justify-between gap-2 rounded-lg border border-slate-200 bg-white px-2.5 py-1.5">
            <span className="text-[11px] text-slate-600">提前生成（工作日数）</span>
            <input
              type="number"
              min={0}
              max={60}
              disabled={!canWrite}
              value={leadWorkdays}
              onChange={(e) =>
                setLeadWorkdays(Math.max(0, Math.min(60, Number(e.target.value) || 0)))
              }
              className="h-7 w-20 rounded-md border border-slate-300 px-2 text-right text-xs font-semibold tabular-nums outline-none focus:border-indigo-500 disabled:bg-slate-100"
            />
          </div>
        )}
      </div>

      {/* Next run indicator */}
      {saved && (
        <div className="flex items-center justify-between rounded-lg bg-white/90 px-2.5 py-1.5 text-[11px] text-slate-600">
          <span className="inline-flex items-center gap-1">
            <CalendarClock className="h-3.5 w-3.5 text-indigo-500" />
            {saved.enabled ? '预计下次排期日' : '重复规则状态'}
          </span>
          {saved.enabled ? (
            <span className="font-mono font-semibold text-slate-800 tabular-nums">
              {slotToIsoDate(saved.nextRunSlot)}
            </span>
          ) : (
            <span
              data-testid="recurrence-paused-badge"
              className="rounded-full border border-amber-200 bg-amber-50 px-2 py-0.5 text-[10.5px] font-semibold text-amber-700"
            >
              已暂停
            </span>
          )}
        </div>
      )}

      {/* Actions */}
      {canWrite && (
        <div className="flex flex-wrap items-center justify-between gap-2 pt-0.5">
          {saved ? (
            confirmDelete ? (
              <span className="inline-flex items-center gap-1.5 rounded-lg border border-red-200 bg-red-50 px-2 py-1 text-[11px]">
                <span className="font-medium text-red-700">确认移除规则？</span>
                <button
                  type="button"
                  disabled={removing}
                  onClick={() => void handleDelete()}
                  className="cursor-pointer rounded bg-red-600 px-2 py-0.5 font-semibold text-white hover:bg-red-700 disabled:opacity-50"
                >
                  {removing ? '移除中...' : '确认移除'}
                </button>
                <button
                  type="button"
                  disabled={removing}
                  onClick={() => setConfirmDelete(false)}
                  className="cursor-pointer rounded border border-slate-200 bg-white px-1.5 py-0.5 text-slate-600 hover:bg-slate-50"
                >
                  取消
                </button>
              </span>
            ) : (
              <button
                type="button"
                disabled={removing}
                onClick={() => setConfirmDelete(true)}
                className="inline-flex cursor-pointer items-center gap-1 rounded-lg border border-red-200 bg-white px-2.5 py-1 text-[11px] font-medium text-red-600 hover:bg-red-50 disabled:opacity-45"
              >
                <Trash2 className="h-3 w-3" />
                移除规则
              </button>
            )
          ) : (
            <button
              type="button"
              onClick={() => setEditing(false)}
              className="cursor-pointer rounded-lg border border-slate-200 bg-white px-2.5 py-1 text-[11px] text-slate-600 hover:bg-slate-100"
            >
              取消
            </button>
          )}
          <button
            type="submit"
            disabled={saving}
            className="inline-flex cursor-pointer items-center gap-1 rounded-lg bg-indigo-600 px-3 py-1 text-[11px] font-semibold text-white hover:bg-indigo-500 disabled:opacity-50"
          >
            <Save className="h-3 w-3" />
            {saving ? '保存中...' : '保存规则'}
          </button>
        </div>
      )}
    </form>
  );
};
