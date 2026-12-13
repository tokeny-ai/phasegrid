import React, { useCallback, useEffect, useMemo, useState } from 'react';
import { DatePicker } from '@tokeny/ui';
import {
  AlertTriangle,
  Download,
  FileSpreadsheet,
  Loader2,
  TrendingUp,
} from 'lucide-react';
import { SelectDropdown, type SelectOption } from '../../shared/SelectDropdown';
import { projectStore, useProjectStore } from '../../store/projectStore';
import { downloadTimesheetExport, fetchTimesheetSummary } from './api';
import type { SummaryReportDTO, TimesheetGroupBy } from './types';
import {
  formatHoursFixed1,
  getDefaultMonthRange,
  getMondayISO,
  shiftWeekISO,
  toLocalISODate,
} from './utils';

export interface StatsTimesheetTabProps {
  workspaceId: string;
}

export const StatsTimesheetTab: React.FC<StatsTimesheetTabProps> = ({ workspaceId }) => {
  const projectsList = useProjectStore((s) => s.projectsList);

  const defaultRange = useMemo(() => getDefaultMonthRange(), []);
  const [fromDate, setFromDate] = useState(defaultRange.from);
  const [toDate, setToDate] = useState(defaultRange.to);
  const [projectId, setProjectId] = useState<string>('');
  const [groupBy, setGroupBy] = useState<TimesheetGroupBy>('project');
  const [report, setReport] = useState<SummaryReportDTO | null>(null);
  const [loading, setLoading] = useState(false);
  const [exporting, setExporting] = useState<'xlsx' | 'csv' | null>(null);
  const [error, setError] = useState<string | null>(null);

  const projectOptions: SelectOption<string>[] = useMemo(
    () => [
      { value: '', label: '全部项目', dotColor: '#4F46E5' },
      ...projectsList.map((p) => ({
        value: p.id,
        label: `${p.code} · ${p.name}`,
        dotColor: p.healthStatus === 'off_track' ? '#EF4444' : '#10B981',
      })),
    ],
    [projectsList]
  );

  const loadSummary = useCallback(async () => {
    if (!workspaceId || !fromDate || !toDate) return;
    setLoading(true);
    setError(null);
    try {
      const res = await fetchTimesheetSummary(workspaceId, {
        from: fromDate,
        to: toDate,
        projectId: projectId || undefined,
        groupBy,
      });
      setReport(res);
    } catch (err) {
      setError(err instanceof Error ? err.message : '加载工时统计失败');
    } finally {
      setLoading(false);
    }
  }, [workspaceId, fromDate, toDate, projectId, groupBy]);

  useEffect(() => {
    void loadSummary();
  }, [loadSummary]);

  const handleExport = async (format: 'xlsx' | 'csv') => {
    if (exporting) return;
    setExporting(format);
    try {
      await downloadTimesheetExport(workspaceId, {
        from: fromDate,
        to: toDate,
        projectId: projectId || undefined,
        format,
      });
      projectStore.pushToast(
        'success',
        format === 'xlsx' ? '已导出工时 Excel 报表' : '已导出工时 CSV 报表'
      );
    } catch (err) {
      projectStore.pushToast('error', err instanceof Error ? err.message : '导出工时失败');
    } finally {
      setExporting(null);
    }
  };

  const applyPreset = (preset: 'this_week' | 'this_month' | 'last_30') => {
    const now = new Date();
    if (preset === 'this_week') {
      const mon = getMondayISO(now);
      const nextMon = shiftWeekISO(mon, 1);
      const endDate = new Date(
        Number(nextMon.slice(0, 4)),
        Number(nextMon.slice(5, 7)) - 1,
        Number(nextMon.slice(8, 10)) - 1,
        12
      );
      setFromDate(mon);
      setToDate(toLocalISODate(endDate));
    } else if (preset === 'this_month') {
      const m = getDefaultMonthRange(now);
      setFromDate(m.from);
      setToDate(m.to);
    } else {
      const start = new Date(now.getFullYear(), now.getMonth(), now.getDate() - 29, 12);
      setFromDate(toLocalISODate(start));
      setToDate(toLocalISODate(now));
    }
  };

  return (
    <div className="space-y-4">
      {/* Filter & Export Bar */}
      <div className="flex flex-wrap items-center justify-between gap-2.5 rounded-xl border border-slate-200/90 bg-white px-4 py-3 shadow-2xs">
        <div className="flex flex-wrap items-center gap-2">
          <div className="flex items-center gap-1.5 text-xs">
            <div className="w-[152px]">
              <DatePicker
                size="sm"
                ariaLabel="开始日期"
                clearable={false}
                value={fromDate || null}
                onChange={(iso) => {
                  if (iso) setFromDate(iso);
                }}
              />
            </div>
            <span className="text-fg-muted">至</span>
            <div className="w-[152px]">
              <DatePicker
                size="sm"
                ariaLabel="结束日期"
                clearable={false}
                value={toDate || null}
                onChange={(iso) => {
                  if (iso) setToDate(iso);
                }}
              />
            </div>
          </div>


          <div className="hidden items-center gap-1 md:inline-flex">
            {[
              { id: 'this_week' as const, label: '本周' },
              { id: 'this_month' as const, label: '本月' },
              { id: 'last_30' as const, label: '近30天' },
            ].map((p) => (
              <button
                key={p.id}
                type="button"
                onClick={() => applyPreset(p.id)}
                className="h-7 cursor-pointer rounded-md border border-slate-200 bg-slate-50 px-2 text-[11px] font-medium text-slate-600 hover:border-indigo-300 hover:bg-indigo-50 hover:text-indigo-700"
              >
                {p.label}
              </button>
            ))}
          </div>

          <SelectDropdown
            value={projectId}
            onChange={setProjectId}
            options={projectOptions}
            searchable={true}
            searchPlaceholder="筛选项目..."
            size="sm"
            variant="pill"
            minMenuWidth={200}
            aria-label="按项目筛选"
            data-testid="timesheet-stats-project-filter"
          />

          <SelectDropdown
            value={groupBy}
            onChange={(v) => setGroupBy(v as TimesheetGroupBy)}
            size="sm"
            variant="pill"
            minMenuWidth={130}
            aria-label="统计分组维度"
            data-testid="timesheet-stats-groupby"
            options={[
              { value: 'project', label: '按项目汇总' },
              { value: 'task', label: '按任务明细' },
              { value: 'user', label: '按成员统计' },
            ]}
          />
        </div>

        <div className="flex items-center gap-2">
          <button
            type="button"
            disabled={exporting !== null}
            data-testid="timesheet-export-xlsx-btn"
            onClick={() => void handleExport('xlsx')}
            className="inline-flex h-8 cursor-pointer items-center gap-1.5 rounded-lg bg-indigo-600 px-3 text-xs font-semibold text-white hover:bg-indigo-500 disabled:opacity-50"
          >
            {exporting === 'xlsx' ? (
              <Loader2 className="h-3.5 w-3.5 animate-spin" />
            ) : (
              <FileSpreadsheet className="h-3.5 w-3.5" />
            )}
            <span>导出 Excel</span>
          </button>
          <button
            type="button"
            disabled={exporting !== null}
            data-testid="timesheet-export-csv-btn"
            onClick={() => void handleExport('csv')}
            className="inline-flex h-8 cursor-pointer items-center gap-1.5 rounded-lg border border-slate-200 bg-white px-3 text-xs font-semibold text-slate-700 hover:bg-slate-50 disabled:opacity-50"
          >
            {exporting === 'csv' ? (
              <Loader2 className="h-3.5 w-3.5 animate-spin" />
            ) : (
              <Download className="h-3.5 w-3.5" />
            )}
            <span>导出 CSV</span>
          </button>
        </div>
      </div>

      {/* KPI Strip */}
      {report && (
        <div className="grid grid-cols-2 gap-3 lg:grid-cols-4">
          <div className="rounded-xl border border-slate-200/85 bg-white p-3.5 shadow-2xs">
            <div className="text-[11px] font-medium text-slate-500">计划总工时</div>
            <div className="mt-1 font-mono text-xl font-extrabold text-slate-900 tabular-nums">
              {formatHoursFixed1(report.plannedHours)}h
            </div>
            <div className="mt-0.5 text-[10.5px] text-slate-400">按任务工期与投入比折算</div>
          </div>

          <div className="rounded-xl border border-slate-200/85 bg-white p-3.5 shadow-2xs">
            <div className="text-[11px] font-medium text-slate-500">实际登记工时</div>
            <div className="mt-1 font-mono text-xl font-extrabold text-indigo-700 tabular-nums">
              {formatHoursFixed1(report.loggedHours)}h
            </div>
            <div className="mt-0.5 text-[10.5px] text-slate-400 tabular-nums">
              项目 {formatHoursFixed1(report.projectMinutes / 60)}h · 非项目{' '}
              {formatHoursFixed1(report.nonProjectMinutes / 60)}h
            </div>
          </div>

          <div className="rounded-xl border border-slate-200/85 bg-white p-3.5 shadow-2xs">
            <div className="text-[11px] font-medium text-slate-500">计划偏差</div>
            <div
              className={`mt-1 font-mono text-xl font-extrabold tabular-nums ${
                report.varianceHours > 0 ? 'text-red-600' : 'text-emerald-700'
              }`}
            >
              {report.varianceHours > 0 ? '+' : ''}
              {formatHoursFixed1(report.varianceHours)}h
            </div>
            <div className="mt-0.5 text-[10.5px] text-slate-400">实际工时 − 计划工时</div>
          </div>

          <div
            className={`rounded-xl border p-3.5 shadow-2xs ${
              report.overrunCount > 0
                ? 'border-red-200 bg-red-50/70'
                : 'border-slate-200/85 bg-white'
            }`}
          >
            <div className="flex items-center gap-1 text-[11px] font-medium text-slate-600">
              {report.overrunCount > 0 ? (
                <AlertTriangle className="h-3.5 w-3.5 text-red-600" />
              ) : (
                <TrendingUp className="h-3.5 w-3.5 text-emerald-600" />
              )}
              <span>超支预警项</span>
            </div>
            <div
              className={`mt-1 font-mono text-xl font-extrabold tabular-nums ${
                report.overrunCount > 0 ? 'text-red-600' : 'text-emerald-700'
              }`}
            >
              {report.overrunCount} 项
            </div>
            <div className="mt-0.5 text-[10.5px] text-slate-500">
              {report.overrunCount > 0 ? '存在实际工时超出计划的条目' : '全部在计划工时范围内'}
            </div>
          </div>
        </div>
      )}

      {/* Breakdown Table */}
      {error ? (
        <div className="rounded-xl border border-red-200 bg-red-50 px-4 py-6 text-center text-xs text-red-700">
          {error}
        </div>
      ) : loading && !report ? (
        <div className="flex items-center justify-center gap-2 rounded-xl border border-slate-200 bg-white py-16 text-xs text-slate-500">
          <Loader2 className="h-4 w-4 animate-spin text-indigo-600" />
          <span>正在统计计划与实际工时...</span>
        </div>
      ) : !report || report.rows.length === 0 ? (
        <div className="rounded-xl border border-dashed border-slate-200 bg-white py-14 text-center text-xs text-slate-400">
          所选时间范围与项目条件下暂无工时统计数据
        </div>
      ) : (
        <div className="overflow-x-auto rounded-xl border border-slate-200/90 bg-white shadow-2xs">
          <table className="w-full min-w-[740px] border-collapse text-left text-xs">
            <thead>
              <tr className="border-b border-slate-200 bg-slate-50/90 text-[11px] font-semibold text-slate-500">
                <th className="py-2.5 pr-3 pl-4">
                  {groupBy === 'project' ? '项目 / 分组' : groupBy === 'task' ? '任务 / 事项' : '成员'}
                </th>
                <th className="px-3 py-2.5 text-right">计划工时</th>
                <th className="px-3 py-2.5 text-right">实际工时</th>
                <th className="px-3 py-2.5 text-right">偏差</th>
                <th className="w-44 px-3 py-2.5">消耗比例</th>
                <th className="py-2.5 pr-4 pl-3 text-right">状态</th>
              </tr>
            </thead>
            <tbody>
              {report.rows.map((row) => {
                const ratio =
                  row.plannedHours > 0
                    ? Math.min(100, Math.round((row.loggedHours / row.plannedHours) * 100))
                    : row.loggedHours > 0
                    ? 100
                    : 0;
                const rawPct =
                  row.plannedHours > 0 ? Math.round((row.loggedHours / row.plannedHours) * 100) : null;
                return (
                  <tr
                    key={row.key}
                    className={`border-b border-slate-100 ${
                      row.overrun ? 'bg-red-50/35 hover:bg-red-50/60' : 'hover:bg-slate-50/70'
                    }`}
                  >
                    <td className="py-2.5 pr-3 pl-4">
                      <div className="font-semibold text-slate-800">{row.label}</div>
                      {row.subLabel && (
                        <div className="text-[10.5px] text-slate-400">{row.subLabel}</div>
                      )}
                    </td>
                    <td className="px-3 py-2.5 text-right font-mono text-slate-600 tabular-nums">
                      {formatHoursFixed1(row.plannedHours)}h
                    </td>
                    <td className="px-3 py-2.5 text-right font-mono font-bold text-slate-900 tabular-nums">
                      {formatHoursFixed1(row.loggedHours)}h
                    </td>
                    <td
                      className={`px-3 py-2.5 text-right font-mono font-semibold tabular-nums ${
                        row.overrun
                          ? 'text-red-600'
                          : row.varianceHours < 0
                          ? 'text-emerald-700'
                          : 'text-slate-500'
                      }`}
                    >
                      {row.varianceHours > 0 ? '+' : ''}
                      {formatHoursFixed1(row.varianceHours)}h
                    </td>
                    <td className="px-3 py-2.5">
                      <div className="flex items-center gap-2">
                        <div className="h-2 flex-1 overflow-hidden rounded-full bg-slate-100">
                          <div
                            style={{ width: `${ratio}%` }}
                            className={`h-full rounded-full transition-all ${
                              row.overrun ? 'bg-red-500' : 'bg-indigo-500'
                            }`}
                          />
                        </div>
                        <span className="w-10 text-right font-mono text-[10.5px] text-slate-500 tabular-nums">
                          {rawPct !== null ? `${rawPct}%` : '—'}
                        </span>
                      </div>
                    </td>
                    <td className="py-2.5 pr-4 pl-3 text-right">
                      {row.overrun ? (
                        <span className="inline-flex items-center gap-1 rounded-full border border-red-200 bg-red-50 px-2 py-0.5 text-[11px] font-bold text-red-700">
                          <AlertTriangle className="h-3 w-3" />
                          超支
                        </span>
                      ) : (
                        <span className="inline-flex items-center rounded-full border border-emerald-200 bg-emerald-50 px-2 py-0.5 text-[11px] font-semibold text-emerald-700">
                          正常
                        </span>
                      )}
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}
    </div>
  );
};
