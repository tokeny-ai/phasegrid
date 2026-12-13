import React, { useMemo, useState } from 'react';
import {
  BarChart3,
  Clock,
  FileSpreadsheet,
  FileText,
  Flame,
  Loader2,
  RefreshCw,
  ShieldAlert,
  TrendingUp,
  WifiOff,
} from 'lucide-react';
import type { WorkbenchViewProps } from '../registry';
import { useModuleApi } from '../useModuleApi';
import { projectStore } from '../../store/projectStore';
import { STATUS_UI_META, type TaskStatus } from '../../types/domain';
import { downloadProjectReportExport } from './api';
import {
  BurndownSvgChart,
  CfdSvgChart,
  MilestoneRingSvgChart,
  MiniBarSvgChart,
  type HorizontalBarItem,
} from './charts';
import {
  formatCny,
  formatSpiMeta,
  formatVarianceDays,
  type ProjectReportDTO,
} from './types';

export const ReportsWorkbenchView: React.FC<WorkbenchViewProps> = ({ project }) => {
  const endpoint = project.id
    ? `/api/v1/projects/${encodeURIComponent(project.id)}/reports`
    : null;
  const { data: report, error, loading, offline, reload } = useModuleApi<ProjectReportDTO>(endpoint);

  const [burndownUnit, setBurndownUnit] = useState<'tasks' | 'hours'>('tasks');
  const [exporting, setExporting] = useState<'xlsx' | 'pdf' | null>(null);

  const handleExport = async (format: 'xlsx' | 'pdf') => {
    if (!project.id || exporting) return;
    setExporting(format);
    try {
      await downloadProjectReportExport(project.id, project.code, format);
      projectStore.pushToast(
        'success',
        format === 'xlsx' ? '已导出 Excel 多工作表报表' : '已导出矢量 PDF 分析报告'
      );
    } catch (err: unknown) {
      projectStore.pushToast('error', err instanceof Error ? err.message : '导出报表失败');
    } finally {
      setExporting(null);
    }
  };

  const timesheetBars: HorizontalBarItem[] = useMemo(() => {
    if (!report?.timesheet) return [];
    const palette = ['#4F46E5', '#0D9488', '#D97706', '#64748B'];
    return report.timesheet.byCategory.map((b, i) => ({
      key: b.category,
      label: b.label,
      value: b.hours,
      unit: 'h',
      color: palette[i % palette.length],
    }));
  }, [report?.timesheet]);

  const raidBars: HorizontalBarItem[] = useMemo(() => {
    if (!report?.raid) return [];
    const defs = [
      { key: 'critical', label: '极高风险 (Critical)', color: '#DC2626' },
      { key: 'high', label: '高风险 (High)', color: '#EA580C' },
      { key: 'medium', label: '中风险 (Medium)', color: '#D97706' },
      { key: 'low', label: '低风险 (Low)', color: '#64748B' },
    ];
    return defs.map((d) => ({
      key: d.key,
      label: d.label,
      value: report.raid.byLevel?.[d.key] ?? 0,
      unit: '项',
      color: d.color,
    }));
  }, [report?.raid]);

  if (offline) {
    return (
      <div
        data-testid="reports-offline-notice"
        className="flex h-full flex-col items-center justify-center bg-slate-50/50 px-6 py-16 text-center"
      >
        <div className="flex h-12 w-12 items-center justify-center rounded-2xl bg-slate-100 text-slate-500">
          <WifiOff className="h-6 w-6" />
        </div>
        <h2 className="mt-3 text-sm font-bold text-slate-900">报表中心需要连接在线项目</h2>
        <p className="mt-1 max-w-md text-xs leading-relaxed text-slate-500">
          当前处于浏览器离线沙盒模式（不写入数据库）。切换到在线模式后，即可实时查看累计流图、燃尽图、挣值绩效（SPI/CPI）并导出 Excel/PDF 报表。
        </p>
        <button
          type="button"
          onClick={() => void projectStore.switchRuntimeMode('online')}
          className="mt-4 inline-flex h-8 cursor-pointer items-center gap-1.5 rounded-lg bg-indigo-600 px-3.5 text-xs font-semibold text-white hover:bg-indigo-700"
        >
          <span>切换到在线模式</span>
        </button>
      </div>
    );
  }

  const spiMeta = report ? formatSpiMeta(report.evm.spi) : null;
  const bslVar = report
    ? report.variance.hasActiveBaseline
      ? formatVarianceDays(report.variance.baselineVarianceDays)
      : { text: '未建基线', tone: 'neutral' as const }
    : null;

  return (
    <div
      data-testid="reports-workbench-view"
      className="h-full overflow-y-auto bg-slate-50/70 px-5 py-4"
    >
      <div className="mx-auto max-w-[1400px] space-y-4">
        {/* Header Bar */}
        <div className="flex flex-wrap items-center justify-between gap-3 rounded-2xl border border-slate-200/90 bg-white px-4 py-3 shadow-2xs">
          <div className="flex items-center gap-2.5">
            <div className="flex h-9 w-9 items-center justify-center rounded-xl bg-indigo-50 text-indigo-600">
              <BarChart3 className="h-4.5 w-4.5" />
            </div>
            <div>
              <h2 className="text-sm font-extrabold text-slate-900">
                报表中心 · {project.name}
              </h2>
              <p className="text-[11px] text-slate-500">
                挣值绩效（SPI / 可选 CPI）、累计流图、燃尽曲线、里程碑达成率、成员表现与计划偏差分析
              </p>
            </div>
          </div>

          <div className="flex flex-wrap items-center gap-2">
            <button
              type="button"
              onClick={() => handleExport('xlsx')}
              disabled={exporting !== null || !report}
              data-testid="reports-export-xlsx"
              className="inline-flex h-8 cursor-pointer items-center gap-1.5 rounded-lg border border-emerald-200 bg-emerald-50 px-3 text-xs font-semibold text-emerald-800 transition hover:bg-emerald-100 disabled:opacity-50"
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
              onClick={() => handleExport('pdf')}
              disabled={exporting !== null || !report}
              data-testid="reports-export-pdf"
              className="inline-flex h-8 cursor-pointer items-center gap-1.5 rounded-lg border border-indigo-200 bg-indigo-600 px-3 text-xs font-semibold text-white transition hover:bg-indigo-700 disabled:opacity-50"
            >
              {exporting === 'pdf' ? (
                <Loader2 className="h-3.5 w-3.5 animate-spin" />
              ) : (
                <FileText className="h-3.5 w-3.5" />
              )}
              <span>导出 PDF</span>
            </button>

            <button
              type="button"
              onClick={reload}
              disabled={loading}
              aria-label="刷新报表"
              className="inline-flex h-8 w-8 cursor-pointer items-center justify-center rounded-lg border border-slate-200 bg-white text-slate-600 hover:bg-slate-50"
            >
              <RefreshCw className={`h-3.5 w-3.5 ${loading ? 'animate-spin' : ''}`} />
            </button>
          </div>
        </div>

        {error && (
          <div className="rounded-xl border border-red-200 bg-red-50 px-4 py-3 text-xs text-red-700">
            加载项目报表失败：{error.message}
          </div>
        )}

        {loading && !report && (
          <div className="flex items-center justify-center rounded-2xl border border-slate-200 bg-white py-20 text-xs text-slate-500">
            <Loader2 className="mr-2 h-4 w-4 animate-spin text-indigo-600" />
            正在实时聚合挣值与历史趋势数据...
          </div>
        )}

        {report && spiMeta && bslVar && (
          <>
            {/* KPI Strip */}
            <div className="grid grid-cols-2 gap-3 lg:grid-cols-5">
              {/* SPI Card */}
              <div className="rounded-2xl border border-slate-200/90 bg-white p-4 shadow-2xs">
                <div className="flex items-center justify-between">
                  <span className="text-[11px] font-medium text-slate-500">进度绩效 SPI</span>
                  <span
                    className={`rounded-full border px-1.5 py-0.5 text-[10px] font-semibold ${spiMeta.badgeClass}`}
                  >
                    {spiMeta.label}
                  </span>
                </div>
                <div className={`mt-1.5 text-2xl font-extrabold ${spiMeta.colorClass}`}>
                  {report.evm.spi.toFixed(2)}
                </div>
                <div className="mt-1 text-[10px] text-slate-400">
                  挣值 EV {report.evm.evHours}h / 计划 PV {report.evm.pvHours}h
                </div>
              </div>

              {/* Optional CPI Card */}
              <div className="rounded-2xl border border-slate-200/90 bg-white p-4 shadow-2xs">
                <div className="flex items-center justify-between">
                  <span className="text-[11px] font-medium text-slate-500">成本绩效 CPI</span>
                  <span className="text-[10px] text-slate-400">
                    {report.evm.costEnabled
                      ? `¥${(report.evm.hourlyCostRateCents / 100).toFixed(0)}/h`
                      : '可选配置'}
                  </span>
                </div>
                {report.evm.cpi != null ? (
                  <>
                    <div
                      className={`mt-1.5 text-2xl font-extrabold ${
                        report.evm.cpi >= 1 ? 'text-emerald-700' : 'text-amber-700'
                      }`}
                    >
                      {report.evm.cpi.toFixed(2)}
                    </div>
                    <div className="mt-1 text-[10px] text-slate-400">
                      挣值 {formatCny(report.evm.earnedCostCny)} / 实际{' '}
                      {formatCny(report.evm.actualCostCny)}
                    </div>
                  </>
                ) : (
                  <>
                    <div className="mt-2 text-sm font-bold text-slate-400">
                      {report.evm.costEnabled ? '暂无实记工时' : '未配置成本单价'}
                    </div>
                    <div className="mt-1 text-[10px] text-slate-400">
                      {report.evm.costEnabled
                        ? '填报工时后自动核算 CPI'
                        : '可在项目集设置单价启用 CPI'}
                    </div>
                  </>
                )}
              </div>

              {/* Milestone Attainment Card */}
              <div className="rounded-2xl border border-slate-200/90 bg-white p-4 shadow-2xs">
                <div className="text-[11px] font-medium text-slate-500">里程碑按期达成率</div>
                <div className="mt-1.5 text-2xl font-extrabold text-slate-900">
                  {report.milestones.attainmentRatePct}%
                </div>
                <div className="mt-1 text-[10px] text-slate-400">
                  按期 {report.milestones.achievedOnTime} · 逾期 {report.milestones.overdue} · 共{' '}
                  {report.milestones.total} 个
                </div>
              </div>

              {/* Overall Progress Card */}
              <div className="rounded-2xl border border-slate-200/90 bg-white p-4 shadow-2xs">
                <div className="text-[11px] font-medium text-slate-500">总体进度与健康分</div>
                <div className="mt-1.5 flex items-baseline gap-2">
                  <span className="text-2xl font-extrabold text-indigo-700">
                    {report.progressPct}%
                  </span>
                  <span className="text-xs font-semibold text-slate-500">
                    健康 {report.healthScore}/100
                  </span>
                </div>
                <div className="mt-1 text-[10px] text-slate-400">
                  已完成 {report.doneCount} / {report.taskCount} 项叶子任务
                </div>
              </div>

              {/* Schedule Variance Card */}
              <div className="rounded-2xl border border-slate-200/90 bg-white p-4 shadow-2xs">
                <div className="text-[11px] font-medium text-slate-500">基线与实际偏差</div>
                <div
                  className={`mt-1.5 text-xl font-extrabold ${
                    bslVar.tone === 'bad'
                      ? 'text-red-600'
                      : bslVar.tone === 'warn'
                      ? 'text-amber-700'
                      : bslVar.tone === 'good'
                      ? 'text-emerald-700'
                      : 'text-slate-700'
                  }`}
                >
                  {bslVar.text}
                </div>
                <div className="mt-1 text-[10px] text-slate-400">
                  开工均值 {report.variance.avgStartVarianceDays >= 0 ? '+' : ''}
                  {report.variance.avgStartVarianceDays}天 · 完工均值{' '}
                  {report.variance.avgFinishVarianceDays >= 0 ? '+' : ''}
                  {report.variance.avgFinishVarianceDays}天
                </div>
              </div>
            </div>

            {/* Row 1 Charts: CFD + Burndown */}
            <div className="grid grid-cols-1 gap-4 xl:grid-cols-2">
              <div className="rounded-2xl border border-slate-200/90 bg-white p-4 shadow-2xs">
                <div className="mb-2 flex items-center justify-between">
                  <div>
                    <h3 className="text-xs font-bold text-slate-900">累计流图（CFD）</h3>
                    <p className="text-[11px] text-slate-400">
                      各状态任务数量随每日快照的堆叠演进趋势
                    </p>
                  </div>
                  <span className="rounded-full bg-slate-100 px-2 py-0.5 text-[10px] font-semibold text-slate-600">
                    共 {report.cfd.length} 个采样日
                  </span>
                </div>
                <CfdSvgChart points={report.cfd} />
              </div>

              <div className="rounded-2xl border border-slate-200/90 bg-white p-4 shadow-2xs">
                <div className="mb-2 flex items-center justify-between">
                  <div>
                    <h3 className="text-xs font-bold text-slate-900">任务燃尽图</h3>
                    <p className="text-[11px] text-slate-400">
                      理想剩余基线与实际剩余工作量对比
                    </p>
                  </div>
                  <div className="inline-flex rounded-lg border border-slate-200 bg-slate-50 p-0.5 text-[11px]">
                    <button
                      type="button"
                      onClick={() => setBurndownUnit('tasks')}
                      className={`cursor-pointer rounded-md px-2 py-0.5 font-semibold ${
                        burndownUnit === 'tasks'
                          ? 'bg-white text-indigo-700 shadow-2xs'
                          : 'text-slate-500'
                      }`}
                    >
                      按任务数
                    </button>
                    <button
                      type="button"
                      onClick={() => setBurndownUnit('hours')}
                      className={`cursor-pointer rounded-md px-2 py-0.5 font-semibold ${
                        burndownUnit === 'hours'
                          ? 'bg-white text-indigo-700 shadow-2xs'
                          : 'text-slate-500'
                      }`}
                    >
                      按工时
                    </button>
                  </div>
                </div>
                <BurndownSvgChart points={report.burndown} unit={burndownUnit} />
              </div>
            </div>

            {/* Row 2 Charts: Milestone Ring + Timesheet & RAID Distributions */}
            <div className="grid grid-cols-1 gap-4 xl:grid-cols-3">
              <div className="rounded-2xl border border-slate-200/90 bg-white p-4 shadow-2xs">
                <div className="mb-3 flex items-center justify-between">
                  <h3 className="text-xs font-bold text-slate-900">里程碑达成分布</h3>
                  <span className="text-[11px] text-slate-400">
                    总计 {report.milestones.total} 个
                  </span>
                </div>
                <MilestoneRingSvgChart report={report.milestones} />
              </div>

              <div className="rounded-2xl border border-slate-200/90 bg-white p-4 shadow-2xs">
                <div className="mb-3 flex items-center justify-between">
                  <div className="flex items-center gap-1.5">
                    <Clock className="h-3.5 w-3.5 text-indigo-600" />
                    <h3 className="text-xs font-bold text-slate-900">工时消耗分布</h3>
                  </div>
                  <span className="text-[11px] font-semibold text-slate-700">
                    {report.timesheet.totalLoggedHours} / {report.timesheet.plannedHours}h
                  </span>
                </div>
                <MiniBarSvgChart
                  items={timesheetBars}
                  emptyText="本项目暂无工时填报记录，可在「我的工时」登记后自动汇总"
                />
              </div>

              <div className="rounded-2xl border border-slate-200/90 bg-white p-4 shadow-2xs">
                <div className="mb-3 flex items-center justify-between">
                  <div className="flex items-center gap-1.5">
                    <ShieldAlert className="h-3.5 w-3.5 text-amber-600" />
                    <h3 className="text-xs font-bold text-slate-900">风险与问题（RAID）分布</h3>
                  </div>
                  <span className="text-[11px] text-slate-500">
                    未关闭 {report.raid.openCount} / 总计 {report.raid.total}
                  </span>
                </div>
                <MiniBarSvgChart
                  items={raidBars}
                  emptyText={
                    report.raid.available
                      ? '当前项目暂无 RAID 风险或问题登记'
                      : '风险登记台账暂无记录'
                  }
                />
              </div>
            </div>

            {/* Member Completion & On-Time Table */}
            <div className="overflow-x-auto rounded-2xl border border-slate-200/90 bg-white shadow-2xs">
              <div className="flex items-center justify-between border-b border-slate-100 px-4 py-3">
                <div className="flex items-center gap-1.5">
                  <TrendingUp className="h-4 w-4 text-indigo-600" />
                  <h3 className="text-xs font-bold text-slate-900">成员完成率与按期交付率</h3>
                </div>
                <span className="text-[11px] text-slate-400">共 {report.members.length} 名成员</span>
              </div>
              {report.members.length === 0 ? (
                <div className="py-10 text-center text-xs text-slate-400">暂无已指派成员数据</div>
              ) : (
                <table className="w-full min-w-[740px] border-collapse text-left text-xs">
                  <thead>
                    <tr className="border-b border-slate-100 bg-slate-50/80 text-[11px] font-semibold text-slate-500">
                      <th className="px-4 py-2.5">成员</th>
                      <th className="px-3 py-2.5 text-right">负责任务</th>
                      <th className="px-3 py-2.5 text-right">已完成</th>
                      <th className="px-3 py-2.5 text-right">进行中</th>
                      <th className="px-3 py-2.5 text-right">受阻 / 逾期</th>
                      <th className="px-3 py-2.5 text-right">协作参与</th>
                      <th className="px-3 py-2.5">完成率</th>
                      <th className="px-3 py-2.5 text-right">按期率</th>
                      <th className="px-4 py-2.5 text-right">实记 / 计划工时</th>
                    </tr>
                  </thead>
                  <tbody className="divide-y divide-slate-100">
                    {report.members.map((mb) => (
                      <tr key={mb.userId} className="hover:bg-slate-50/70">
                        <td className="px-4 py-2.5">
                          <div className="flex items-center gap-2">
                            <span
                              style={{ backgroundColor: mb.avatarColor || '#4F46E5' }}
                              className="flex h-6 w-6 items-center justify-center rounded-full text-[10px] font-bold text-white"
                            >
                              {mb.userName.slice(0, 1)}
                            </span>
                            <span className="font-semibold text-slate-900">{mb.userName}</span>
                          </div>
                        </td>
                        <td className="px-3 py-2.5 text-right font-semibold">{mb.totalTasks}</td>
                        <td className="px-3 py-2.5 text-right text-emerald-700 font-semibold">
                          {mb.doneTasks}
                        </td>
                        <td className="px-3 py-2.5 text-right text-indigo-700">
                          {mb.inProgressTasks}
                        </td>
                        <td className="px-3 py-2.5 text-right">
                          <span className={mb.blockedTasks + mb.overdueTasks > 0 ? 'font-semibold text-red-600' : 'text-slate-400'}>
                            {mb.blockedTasks} / {mb.overdueTasks}
                          </span>
                        </td>
                        <td className="px-3 py-2.5 text-right text-slate-600">
                          {mb.collaboratorTasks}
                        </td>
                        <td className="px-3 py-2.5">
                          <div className="flex items-center gap-2">
                            <div className="h-1.5 w-20 overflow-hidden rounded-full bg-slate-100">
                              <div
                                className="h-full rounded-full bg-indigo-600"
                                style={{ width: `${mb.completionRatePct}%` }}
                              />
                            </div>
                            <span className="font-semibold text-slate-800">
                              {mb.completionRatePct}%
                            </span>
                          </div>
                        </td>
                        <td className="px-3 py-2.5 text-right">
                          <span
                            className={`rounded-full px-2 py-0.5 text-[11px] font-semibold ${
                              mb.onTimeRatePct >= 90
                                ? 'bg-emerald-50 text-emerald-700'
                                : mb.onTimeRatePct >= 70
                                ? 'bg-amber-50 text-amber-800'
                                : 'bg-red-50 text-red-700'
                            }`}
                          >
                            {mb.onTimeRatePct}%
                          </span>
                        </td>
                        <td className="px-4 py-2.5 text-right text-[11px] text-slate-600">
                          {mb.loggedHours} / {mb.plannedHours}h
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              )}
            </div>

            {/* Schedule Variance Table */}
            <div className="overflow-x-auto rounded-2xl border border-slate-200/90 bg-white shadow-2xs">
              <div className="flex items-center justify-between border-b border-slate-100 px-4 py-3">
                <div className="flex items-center gap-1.5">
                  <Flame className="h-4 w-4 text-red-500" />
                  <h3 className="text-xs font-bold text-slate-900">计划偏差明细（基线与实际起止对比）</h3>
                </div>
                <span className="text-[11px] text-slate-400">
                  已录实际日期 {report.variance.tasksWithActualDates} 项 · 按期完成{' '}
                  {report.variance.onTimeCompletedTasks} · 延期完成{' '}
                  {report.variance.lateCompletedTasks}
                </span>
              </div>
              {report.variance.taskVariances.length === 0 ? (
                <div className="py-10 text-center text-xs text-slate-400">
                  当前项目暂无偏差记录，录制基线或填写实际起止日期后将在此展示明细
                </div>
              ) : (
                <table className="w-full min-w-[780px] border-collapse text-left text-xs">
                  <thead>
                    <tr className="border-b border-slate-100 bg-slate-50/80 text-[11px] font-semibold text-slate-500">
                      <th className="px-4 py-2.5">任务名称</th>
                      <th className="px-3 py-2.5">状态</th>
                      <th className="px-3 py-2.5">计划周期</th>
                      <th className="px-3 py-2.5">实际周期</th>
                      <th className="px-3 py-2.5 text-right">开工偏差</th>
                      <th className="px-3 py-2.5 text-right">完工偏差</th>
                      <th className="px-4 py-2.5 text-right">基线偏差</th>
                    </tr>
                  </thead>
                  <tbody className="divide-y divide-slate-100">
                    {report.variance.taskVariances.map((tv) => {
                      const stMeta = STATUS_UI_META[tv.status as TaskStatus];
                      const sv = formatVarianceDays(tv.startVarianceDays);
                      const fv = formatVarianceDays(tv.finishVarianceDays);
                      const bv = formatVarianceDays(tv.baselineSlipDays);
                      const toneCls = (tone: string) =>
                        tone === 'bad'
                          ? 'font-semibold text-red-600'
                          : tone === 'warn'
                          ? 'font-semibold text-amber-700'
                          : tone === 'good'
                          ? 'text-emerald-700'
                          : 'text-slate-400';
                      return (
                        <tr key={tv.taskId} className="hover:bg-slate-50/70">
                          <td className="px-4 py-2">
                            <div className="flex items-center gap-1.5">
                              {tv.isCritical && (
                                <span className="rounded bg-red-50 px-1 py-0.5 text-[9px] font-bold text-red-600">
                                  关键
                                </span>
                              )}
                              <span className="font-medium text-slate-900">{tv.title}</span>
                            </div>
                          </td>
                          <td className="px-3 py-2">
                            {stMeta ? (
                              <span
                                style={{ backgroundColor: stMeta.bg, color: stMeta.color }}
                                className="rounded-md px-1.5 py-0.5 text-[10px] font-semibold"
                              >
                                {stMeta.label}
                              </span>
                            ) : (
                              tv.status
                            )}
                          </td>
                          <td className="px-3 py-2 text-[11px] text-slate-500">
                            {tv.plannedStartDate} ~ {tv.plannedEndDate}
                          </td>
                          <td className="px-3 py-2 text-[11px] text-slate-600">
                            {tv.actualStartDate || tv.actualEndDate
                              ? `${tv.actualStartDate || '未填'} ~ ${tv.actualEndDate || '进行中'}`
                              : '-'}
                          </td>
                          <td className={`px-3 py-2 text-right text-[11px] ${toneCls(sv.tone)}`}>
                            {sv.text}
                          </td>
                          <td className={`px-3 py-2 text-right text-[11px] ${toneCls(fv.tone)}`}>
                            {fv.text}
                          </td>
                          <td className={`px-4 py-2 text-right text-[11px] ${toneCls(bv.tone)}`}>
                            {bv.text}
                          </td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              )}
            </div>
          </>
        )}
      </div>
    </div>
  );
};
