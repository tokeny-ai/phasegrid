import React, { useMemo, useState } from 'react';
import { CalendarPlus, Loader2, Save, Trash2, X } from 'lucide-react';
import { SelectDropdown, type SelectOption } from '../../shared/SelectDropdown';
import type { CalendarOverride, CalendarOverrideMode } from '../../types/domain';
import {
  MAX_OVERRIDE_DATE,
  MAX_OVERRIDE_LABEL_RUNES,
  MIN_OVERRIDE_DATE,
  OVERRIDE_MODES,
  OVERRIDE_MODE_META,
  WEEKDAY_DISPLAY,
  WORKWEEK_PRESETS,
  isWeekdayWorking,
  matchWorkweekPreset,
  normalizeMask,
  removeOverride,
  sameOverrides,
  sortOverrides,
  toggleWeekday,
  upsertOverride,
  validateOverride,
  weekdayLabelOfIso,
} from './model';

const MODE_OPTIONS: SelectOption<CalendarOverrideMode>[] = OVERRIDE_MODES.map((m) => ({
  value: m,
  label: OVERRIDE_MODE_META[m].label,
}));

/** Read-only Mon..Sun pattern (filled chip = working day). */
export const WorkweekChips: React.FC<{ mask: number }> = ({ mask }) => (
  <div className="inline-flex items-center gap-1" aria-label="每周工作日">
    {WEEKDAY_DISPLAY.map((d) => {
      const on = isWeekdayWorking(mask, d.bit);
      return (
        <span
          key={d.bit}
          title={`${d.label}${on ? '上班' : '休息'}`}
          className={`flex h-5 w-5 items-center justify-center rounded-md text-[10px] font-semibold ${
            on ? 'bg-indigo-600 text-white' : 'bg-slate-100 text-slate-400'
          }`}
        >
          {d.short}
        </span>
      );
    })}
  </div>
);

export interface WorkweekTogglesProps {
  mask: number;
  onChange: (mask: number) => void;
  disabled?: boolean;
}

/** 5/6/7-day presets plus one toggle per weekday; the last working day cannot be switched off. */
export const WorkweekToggles: React.FC<WorkweekTogglesProps> = ({ mask, onChange, disabled }) => {
  const preset = matchWorkweekPreset(mask);
  return (
    <div className="space-y-2">
      <div className="flex flex-wrap items-center gap-1.5">
        {WORKWEEK_PRESETS.map((p) => {
          const active = preset?.id === p.id;
          return (
            <button
              key={p.id}
              type="button"
              disabled={disabled}
              aria-pressed={active}
              data-testid={`workweek-preset-${p.id}`}
              onClick={() => onChange(p.mask)}
              className={`inline-flex h-7 items-center gap-1 rounded-lg border px-2.5 text-[11px] font-medium transition-colors disabled:cursor-not-allowed disabled:opacity-50 ${
                active
                  ? 'border-indigo-500 bg-indigo-50 text-indigo-700'
                  : 'border-slate-200 bg-white text-slate-600 hover:border-slate-300 hover:bg-slate-50'
              }`}
            >
              <span className="font-semibold">{p.label}</span>
              <span className="text-slate-400">{p.hint}</span>
            </button>
          );
        })}
        {!preset && (
          <span className="rounded-md bg-slate-100 px-2 py-0.5 text-[11px] text-slate-500">自定义</span>
        )}
      </div>
      <div className="flex items-center gap-1.5">
        {WEEKDAY_DISPLAY.map((d) => {
          const on = isWeekdayWorking(mask, d.bit);
          const isLast = on && normalizeMask(mask) === 1 << d.bit;
          return (
            <button
              key={d.bit}
              type="button"
              disabled={disabled || isLast}
              aria-pressed={on}
              aria-label={`${d.label}${on ? '上班' : '休息'}`}
              title={isLast ? '至少保留一个工作日' : `点击切换${d.label}为${on ? '休息' : '上班'}`}
              data-testid={`workweek-day-${d.bit}`}
              onClick={() => onChange(toggleWeekday(mask, d.bit))}
              className={`flex h-8 w-8 items-center justify-center rounded-lg text-xs font-semibold transition-colors disabled:cursor-not-allowed ${
                on
                  ? 'bg-indigo-600 text-white hover:bg-indigo-700 disabled:opacity-80'
                  : 'border border-slate-200 bg-white text-slate-500 hover:bg-slate-50 disabled:opacity-50'
              }`}
            >
              {d.short}
            </button>
          );
        })}
      </div>
    </div>
  );
};

export interface OverrideListEditorProps {
  overrides: readonly CalendarOverride[];
  onChange: (overrides: CalendarOverride[]) => void;
  disabled?: boolean;
}

export const OverrideListEditor: React.FC<OverrideListEditorProps> = ({
  overrides,
  onChange,
  disabled,
}) => {
  const [date, setDate] = useState('');
  const [mode, setMode] = useState<CalendarOverrideMode>('work');
  const [label, setLabel] = useState('');
  const [error, setError] = useState('');
  const sorted = useMemo(() => sortOverrides(overrides), [overrides]);
  const replacing = date !== '' && overrides.some((o) => o.date === date);

  const handleAdd = () => {
    const ov: CalendarOverride = { date, mode, label: label.trim() };
    const msg = validateOverride(ov);
    if (msg) {
      setError(msg);
      return;
    }
    onChange(upsertOverride(overrides, ov));
    setDate('');
    setLabel('');
    setError('');
  };

  return (
    <div className="space-y-2">
      {!disabled && (
        <div className="space-y-1.5 rounded-xl border border-slate-200 bg-slate-50/70 p-2.5">
          <div className="flex flex-wrap items-center gap-2">
            <input
              type="date"
              min={MIN_OVERRIDE_DATE}
              max={MAX_OVERRIDE_DATE}
              value={date}
              aria-label="例外日期"
              data-testid="override-add-date"
              onChange={(e) => {
                setDate(e.target.value);
                setError('');
              }}
              className="h-8 rounded-lg border border-slate-300 bg-white px-2 font-mono text-xs text-slate-800 outline-none focus:border-indigo-500"
            />
            <SelectDropdown
              value={mode}
              options={MODE_OPTIONS}
              onChange={setMode}
              size="sm"
              minMenuWidth={180}
              className="w-40"
              aria-label="例外类型"
              data-testid="override-add-mode"
            />
            <input
              type="text"
              value={label}
              maxLength={MAX_OVERRIDE_LABEL_RUNES}
              placeholder="备注，如 加班 / 团建"
              aria-label="例外备注"
              onChange={(e) => setLabel(e.target.value)}
              className="h-8 min-w-[120px] flex-1 rounded-lg border border-slate-300 bg-white px-2.5 text-xs text-slate-800 outline-none focus:border-indigo-500"
            />
            <button
              type="button"
              disabled={!date}
              data-testid="override-add-submit"
              onClick={handleAdd}
              className="inline-flex h-8 items-center gap-1 rounded-lg bg-indigo-600 px-3 text-xs font-medium text-white hover:bg-indigo-700 disabled:cursor-not-allowed disabled:opacity-50"
            >
              <CalendarPlus className="h-3.5 w-3.5" />
              {replacing ? '替换' : '添加'}
            </button>
          </div>
          {(error || replacing) && (
            <p className={`text-[11px] ${error ? 'text-rose-600' : 'text-amber-600'}`}>
              {error || `${date} 已有例外，添加后将替换原设置`}
            </p>
          )}
        </div>
      )}

      {sorted.length === 0 ? (
        <div className="rounded-xl border border-dashed border-slate-200 px-3 py-4 text-center text-[11px] text-slate-400">
          暂无例外日期，所有日期按每周工作日计算
        </div>
      ) : (
        <ul
          data-testid="override-list"
          className="max-h-64 divide-y divide-slate-100 overflow-y-auto rounded-xl border border-slate-200 bg-white"
        >
          {sorted.map((o) => (
            <li key={o.date} className="flex items-center gap-2 px-2.5 py-1.5 text-xs">
              <span className="w-[5.5rem] shrink-0 font-mono text-slate-700">{o.date}</span>
              <span className="w-8 shrink-0 text-[11px] text-slate-400">{weekdayLabelOfIso(o.date)}</span>
              {disabled ? (
                <span
                  className={`shrink-0 rounded-md border px-1.5 py-0.5 text-[10px] font-medium ${OVERRIDE_MODE_META[o.mode].tone}`}
                >
                  {OVERRIDE_MODE_META[o.mode].short}
                </span>
              ) : (
                <SelectDropdown
                  value={o.mode}
                  options={MODE_OPTIONS}
                  onChange={(next) => onChange(upsertOverride(overrides, { ...o, mode: next }))}
                  size="xs"
                  variant="ghost"
                  minMenuWidth={180}
                  className="w-36 shrink-0"
                  aria-label={`${o.date} 的例外类型`}
                />
              )}
              <span className="min-w-0 flex-1 truncate text-slate-500">{o.label}</span>
              {!disabled && (
                <button
                  type="button"
                  aria-label={`删除 ${o.date} 的例外`}
                  data-testid={`override-remove-${o.date}`}
                  onClick={() => onChange(removeOverride(overrides, o.date))}
                  className="inline-flex h-6 w-6 shrink-0 items-center justify-center rounded-md text-slate-400 hover:bg-rose-50 hover:text-rose-600"
                >
                  <Trash2 className="h-3.5 w-3.5" />
                </button>
              )}
            </li>
          ))}
        </ul>
      )}
    </div>
  );
};

export interface CalendarDraft {
  workweekMask: number;
  overrides: CalendarOverride[];
}

export interface CalendarEditorPanelProps {
  initial: CalendarDraft;
  saving: boolean;
  onSave: (draft: CalendarDraft) => void;
  onCancel: () => void;
  /** Shown above the save button, e.g. that the calendar is shared. */
  footerHint?: string;
}

/**
 * Draft editor for one calendar. Remount it (key) when the source calendar changes so the draft
 * restarts from the saved state.
 */
export const CalendarEditorPanel: React.FC<CalendarEditorPanelProps> = ({
  initial,
  saving,
  onSave,
  onCancel,
  footerHint,
}) => {
  const [mask, setMask] = useState(initial.workweekMask);
  const [overrides, setOverrides] = useState<CalendarOverride[]>(initial.overrides);
  const dirty =
    normalizeMask(mask) !== normalizeMask(initial.workweekMask) ||
    !sameOverrides(overrides, initial.overrides);

  return (
    <div data-testid="calendar-editor" className="space-y-3 rounded-xl border border-indigo-200 bg-white p-3">
      <div className="space-y-1.5">
        <div className="text-xs font-semibold text-slate-700">每周工作日</div>
        <WorkweekToggles mask={mask} onChange={setMask} disabled={saving} />
      </div>
      <div className="space-y-1.5">
        <div className="flex items-center justify-between text-xs font-semibold text-slate-700">
          <span>例外日期（{overrides.length}）</span>
          <span className="text-[11px] font-normal text-slate-400">节假日、调休补班、临时加班</span>
        </div>
        <OverrideListEditor overrides={overrides} onChange={setOverrides} disabled={saving} />
      </div>
      <div className="flex flex-wrap items-center justify-end gap-2 border-t border-slate-100 pt-2.5">
        {footerHint && <span className="mr-auto text-[11px] text-amber-600">{footerHint}</span>}
        <button
          type="button"
          disabled={saving}
          onClick={onCancel}
          className="inline-flex h-8 items-center gap-1 rounded-lg border border-slate-200 bg-white px-3 text-xs text-slate-600 hover:bg-slate-50 disabled:opacity-50"
        >
          <X className="h-3.5 w-3.5" />
          取消
        </button>
        <button
          type="button"
          disabled={!dirty || saving}
          data-testid="calendar-editor-save"
          onClick={() => onSave({ workweekMask: normalizeMask(mask), overrides: sortOverrides(overrides) })}
          className="inline-flex h-8 items-center gap-1 rounded-lg bg-indigo-600 px-3 text-xs font-medium text-white hover:bg-indigo-700 disabled:cursor-not-allowed disabled:opacity-50"
        >
          {saving ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Save className="h-3.5 w-3.5" />}
          保存日历
        </button>
      </div>
    </div>
  );
};
