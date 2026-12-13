import React from 'react';
import { CalendarDays, Flag } from 'lucide-react';
import {
  formatWorkweekMask,
  type ImportBaselinePreview,
  type ImportCalendarPreview,
  type MSPDIImportOptions,
} from './api';

interface MSPDIImportExtrasProps {
  calendar?: ImportCalendarPreview;
  baseline?: ImportBaselinePreview;
  options: MSPDIImportOptions;
  disabled: boolean;
  onChange: (next: MSPDIImportOptions) => void;
}

/** MS Project preview block: what the file does to the work calendar and baselines, each with an opt-out. */
export const MSPDIImportExtras: React.FC<MSPDIImportExtrasProps> = ({
  calendar,
  baseline,
  options,
  disabled,
  onChange,
}) => {
  if (!calendar && !baseline) return null;
  return (
    <div
      data-testid="interop-mspdi-extras"
      className="space-y-2 rounded-lg border border-slate-200 bg-slate-50/70 px-3 py-2.5 text-[11px] text-slate-700"
    >
      {calendar && (
        <label className="flex cursor-pointer items-start gap-2">
          <input
            type="checkbox"
            data-testid="interop-mspdi-calendar-toggle"
            checked={options.importCalendar}
            disabled={disabled}
            onChange={(e) => onChange({ ...options, importCalendar: e.target.checked })}
            className="mt-0.5 h-3.5 w-3.5 shrink-0 accent-indigo-600"
          />
          <span className="space-y-0.5">
            <span className="flex items-center gap-1 font-semibold text-slate-800">
              <CalendarDays className="h-3.5 w-3.5 text-indigo-600" />
              导入工作日历「{calendar.name}」
            </span>
            <span className="block text-slate-500">
              工作日 {formatWorkweekMask(calendar.workweekMask)}
              {calendar.workweekMask !== calendar.currentWorkweekMask
                ? `（当前为 ${formatWorkweekMask(calendar.currentWorkweekMask)}）`
                : ''}
              ，节假日与例外 {calendar.exceptionDayCount} 天，共 {calendar.changedDayCount}{' '}
              天的工作安排与当前日历不同。
              {calendar.apply ? '导入后项目将改用此日历并重新排期。' : '不导入时保留当前项目日历。'}
            </span>
          </span>
        </label>
      )}
      {baseline && (
        <label className="flex cursor-pointer items-start gap-2">
          <input
            type="checkbox"
            data-testid="interop-mspdi-baseline-toggle"
            checked={options.importBaseline}
            disabled={disabled}
            onChange={(e) => onChange({ ...options, importBaseline: e.target.checked })}
            className="mt-0.5 h-3.5 w-3.5 shrink-0 accent-indigo-600"
          />
          <span className="space-y-0.5">
            <span className="flex items-center gap-1 font-semibold text-slate-800">
              <Flag className="h-3.5 w-3.5 text-indigo-600" />
              导入基线「{baseline.name}」
            </span>
            <span className="block text-slate-500">
              含 {baseline.taskCount} 项任务的计划时间，
              {baseline.setAsActive ? '将设为当前对比基线。' : '作为新基线保存，不替换当前对比基线。'}
            </span>
          </span>
        </label>
      )}
    </div>
  );
};
