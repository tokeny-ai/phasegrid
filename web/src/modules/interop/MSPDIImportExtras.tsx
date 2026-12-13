import React from 'react';
import { Checkbox } from '@tokeny/ui';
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
        <Checkbox
          size="sm"
          testId="interop-mspdi-calendar-toggle"
          checked={options.importCalendar}
          disabled={disabled}
          onChange={(checked) => onChange({ ...options, importCalendar: checked })}
          label={
            <span className="flex items-center gap-1 text-[11px] font-semibold text-fg">
              <CalendarDays className="h-3.5 w-3.5 text-brand" />
              导入工作日历「{calendar.name}」
            </span>
          }
          description={
            <span className="text-[11px] text-fg-muted">
              工作日 {formatWorkweekMask(calendar.workweekMask)}
              {calendar.workweekMask !== calendar.currentWorkweekMask
                ? `（当前为 ${formatWorkweekMask(calendar.currentWorkweekMask)}）`
                : ''}
              ，节假日与例外 {calendar.exceptionDayCount} 天，共 {calendar.changedDayCount}{' '}
              天的工作安排与当前日历不同。
              {calendar.apply ? '导入后项目将改用此日历并重新排期。' : '不导入时保留当前项目日历。'}
            </span>
          }
        />
      )}
      {baseline && (
        <Checkbox
          size="sm"
          testId="interop-mspdi-baseline-toggle"
          checked={options.importBaseline}
          disabled={disabled}
          onChange={(checked) => onChange({ ...options, importBaseline: checked })}
          label={
            <span className="flex items-center gap-1 text-[11px] font-semibold text-fg">
              <Flag className="h-3.5 w-3.5 text-brand" />
              导入基线「{baseline.name}」
            </span>
          }
          description={
            <span className="text-[11px] text-fg-muted">
              含 {baseline.taskCount} 项任务的计划时间，
              {baseline.setAsActive ? '将设为当前对比基线。' : '作为新基线保存，不替换当前对比基线。'}
            </span>
          }
        />
      )}

    </div>
  );
};
