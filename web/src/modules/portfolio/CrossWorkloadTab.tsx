import React, { useEffect, useMemo, useState } from 'react';
import {
  AlertOctagon,
  ArrowUpRight,
  ChevronLeft,
  ChevronRight,
  Loader2,
  RefreshCw,
  Users,
  X,
} from 'lucide-react';
import { buildProjectUrl, navigateTo } from '../../shared/router';
import { SelectDropdown, type SelectOption } from '../../shared/SelectDropdown';
import { fetchCrossProjectWorkload } from './api';
import {
  getWorkloadCellStyle,
  shiftIsoDateDays,
  type CrossMemberWorkloadRow,
  type CrossProjectWorkloadDTO,
  type CrossWorkloadWeekCell,
  type PortfolioDTO,
} from './types';

interface CrossWorkloadTabProps {
  workspaceId: string;
  selectedPortfolioId: string;
  onSelectPortfolioId: (id: string) => void;
  portfolios: PortfolioDTO[];
}

export const CrossWorkloadTab: React.FC<CrossWorkloadTabProps> = ({
  workspaceId,
  selectedPortfolioId,
  onSelectPortfolioId,
  portfolios,
}) => {
  const [weeksCount, setWeeksCount] = useState<'4' | '8' | '12'>('8');
  const [startDate, setStartDate] = useState<string>('');
  const [data, setData] = useState<CrossProjectWorkloadDTO | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [reloadNonce, setReloadNonce] = useState(0);

  const [selectedCell, setSelectedCell] = useState<{
    member: CrossMemberWorkloadRow;
    cell: CrossWorkloadWeekCell;
  } | null>(null);

  useEffect(() => {
    if (!workspaceId) return;
    let cancelled = false;
    setLoading(true);
    setError(null);
    fetchCrossProjectWorkload(workspaceId, {
      weeks: Number(weeksCount),
      startDate: startDate || undefined,
      portfolioId: selectedPortfolioId || undefined,
    })
      .then((res) => {
        if (!cancelled) {
          setData(res);
          setSelectedCell(null);
        }
      })
      .catch((err: unknown) => {
        if (!cancelled) setError(err instanceof Error ? err.message : '加载跨项目资源负载失败');
      })
      .finally(() => {
        if (!cancelled) setLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [workspaceId, weeksCount, startDate, selectedPortfolioId, reloadNonce]);

  const portfolioOptions: SelectOption<string>[] = useMemo(
    () => [
      { value: '', label: '全部活跃项目' },
      ...portfolios.map((pf) => ({
        value: pf.id,
        label: pf.name,
        description: `${pf.projectCount} 个项目`,
      })),
    ],
    [portfolios]
  );

  const weekSpanOptions: SelectOption<'4' | '8' | '12'>[] = useMemo(
    () => [
      { value: '4', label: '近 4 周' },
      { value: '8', label: '近 8 周' },
      { value: '12', label: '近 12 周' },
    ],
    []
  );

  const shiftWindow = (deltaWeeks: number) => {
    const base = startDate || data?.startDate;
    if (!base) return;
    setStartDate(shiftIsoDateDays(base, deltaWeeks * 7));
  };

  return (
    <div data-testid="cross-workload-tab" className="space-y-4">
      {/* Toolbar */}
      <div className="flex flex-wrap items-center justify-between gap-2.5 rounded-2xl border border-slate-200/90 bg-white p-3 shadow-2xs">
        <div className="flex flex-wrap items-center gap-2">
          <SelectDropdown
            value={selectedPortfolioId}
            options={portfolioOptions}
            onChange={onSelectPortfolioId}
            size="sm"
            minMenuWidth={180}
            aria-label="资源负载组合筛选"
          />
          <SelectDropdown
            value={weeksCount}
            options={weekSpanOptions}
            onChange={setWeeksCount}
            size="sm"
            minMenuWidth={110}
            aria-label="展示周数"
          />
          <div className="inline-flex items-center gap-1">
            <button
              type="button"
              onClick={() => shiftWindow(-4)}
              className="inline-flex h-8 w-8 cursor-pointer items-center justify-center rounded-lg border border-slate-200 bg-white text-slate-600 hover:bg-slate-50"
              aria-label="前移四周"
            >
              <ChevronLeft className="h-4 w-4" />
            </button>
            <button
              type="button"
              onClick={() => setStartDate('')}
              className="h-8 cursor-pointer rounded-lg border border-slate-200 bg-white px-2.5 text-xs font-medium text-slate-700 hover:bg-slate-50"
            >
              回到本周
            </button>
            <button
              type="button"
              onClick={() => shiftWindow(4)}
              className="inline-flex h-8 w-8 cursor-pointer items-center justify-center rounded-lg border border-slate-200 bg-white text-slate-600 hover:bg-slate-50"
              aria-label="后移四周"
            >
              <ChevronRight className="h-4 w-4" />
            </button>
          </div>
        </div>

        {/* Color Legend */}
        <div className="flex flex-wrap items-center gap-2.5 text-[11px] text-slate-600">
          <span className="inline-flex items-center gap-1">
            <span className="h-3 w-3 rounded border border-slate-200 bg-slate-50" /> 0%
          </span>
          <span className="inline-flex items-center gap-1">
            <span className="h-3 w-3 rounded border border-emerald-200 bg-emerald-50" /> 1~60%
          </span>
          <span className="inline-flex items-center gap-1">
            <span className="h-3 w-3 rounded border border-indigo-200 bg-indigo-50" /> 61~100%
          </span>
          <span className="inline-flex items-center gap-1 font-semibold text-red-700">
            <span className="h-3 w-3 rounded border border-red-400 bg-red-100" /> &gt;100% 超载
          </span>
          <button
            type="button"
            onClick={() => setReloadNonce((n) => n + 1)}
            disabled={loading}
            aria-label="刷新资源负载"
            className="inline-flex h-8 w-8 cursor-pointer items-center justify-center rounded-lg border border-slate-200 bg-white text-slate-600 hover:bg-slate-50"
          >
            <RefreshCw className={`h-3.5 w-3.5 ${loading ? 'animate-spin' : ''}`} />
          </button>
        </div>
      </div>

      {/* Summary Strip */}
      {data && (
        <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
          <div className="rounded-2xl border border-slate-200/90 bg-white p-3.5 shadow-2xs">
            <div className="text-[11px] text-slate-500">统计成员数</div>
            <div className="mt-1 text-xl font-extrabold text-slate-900">{data.summary.memberCount}</div>
          </div>
          <div className="rounded-2xl border border-slate-200/90 bg-white p-3.5 shadow-2xs">
            <div className="text-[11px] text-slate-500">存在超载成员</div>
            <div
              className={`mt-1 text-xl font-extrabold ${
                data.summary.overloadedMemberCount > 0 ? 'text-red-600' : 'text-emerald-700'
              }`}
            >
              {data.summary.overloadedMemberCount}
            </div>
          </div>
          <div className="rounded-2xl border border-slate-200/90 bg-white p-3.5 shadow-2xs">
            <div className="text-[11px] text-slate-500">超载周次单元格</div>
            <div
              className={`mt-1 text-xl font-extrabold ${
                data.summary.overloadedCellCount > 0 ? 'text-red-600' : 'text-slate-900'
              }`}
            >
              {data.summary.overloadedCellCount}
            </div>
          </div>
          <div className="rounded-2xl border border-slate-200/90 bg-white p-3.5 shadow-2xs">
            <div className="text-[11px] text-slate-500">最高峰值负载</div>
            <div
              className={`mt-1 text-xl font-extrabold ${
                data.summary.peakLoadPct > data.warnThresholdPct ? 'text-red-600' : 'text-indigo-700'
              }`}
            >
              {data.summary.peakLoadPct}%
            </div>
          </div>
        </div>
      )}

      {error && (
        <div className="rounded-xl border border-red-200 bg-red-50 px-4 py-3 text-xs text-red-700">
          {error}
        </div>
      )}

      {loading && !data && (
        <div className="flex items-center justify-center rounded-2xl border border-slate-200 bg-white py-16 text-xs text-slate-500">
          <Loader2 className="mr-2 h-4 w-4 animate-spin text-indigo-600" />
          正在汇总全空间成员负载（含负责人与协作者）...
        </div>
      )}

      {/* Member × Week Heatmap Matrix */}
      {data && (
        <div className="overflow-x-auto rounded-2xl border border-slate-200/90 bg-white shadow-2xs">
          {data.members.length === 0 ? (
            <div className="flex flex-col items-center justify-center py-14 text-xs text-slate-400">
              <Users className="mb-2 h-6 w-6" />
              暂无工作空间成员负载数据
            </div>
          ) : (
            <table className="w-full min-w-[760px] border-collapse text-left text-xs">
              <thead>
                <tr className="border-b border-slate-200 bg-slate-50/90 text-[11px] font-semibold text-slate-600">
                  <th className="sticky left-0 z-10 w-52 border-r border-slate-200 bg-slate-50/95 px-3.5 py-2.5">
                    成员（负责人+协作者）
                  </th>
                  <th className="w-20 border-r border-slate-200 px-2.5 py-2.5 text-center">峰值</th>
                  {data.weeks.map((wk) => (
                    <th key={wk.weekStart} className="min-w-22 px-2 py-2.5 text-center font-mono text-[10px]">
                      {wk.label}
                    </th>
                  ))}
                </tr>
              </thead>
              <tbody className="divide-y divide-slate-100">
                {data.members.map((m) => (
                  <tr key={m.userId} className="hover:bg-slate-50/50">
                    <td className="sticky left-0 z-10 border-r border-slate-200 bg-white px-3.5 py-2">
                      <div className="flex items-center gap-2">
                        <span
                          style={{ backgroundColor: m.avatarColor || '#4F46E5' }}
                          className="flex h-6 w-6 shrink-0 items-center justify-center rounded-full text-[10px] font-bold text-white"
                        >
                          {m.userName.slice(0, 1)}
                        </span>
                        <div className="min-w-0">
                          <div className="truncate font-semibold text-slate-900">{m.userName}</div>
                          <div className="text-[10px] text-slate-400">
                            跨 {m.activeProjectCount} 个项目
                            {m.overloadedWeeks > 0 && (
                              <span className="ml-1 font-semibold text-red-600">
                                · 超载 {m.overloadedWeeks} 周
                              </span>
                            )}
                          </div>
                        </div>
                      </div>
                    </td>
                    <td className="border-r border-slate-200 px-2 py-2 text-center">
                      <span
                        className={`inline-block rounded-md px-1.5 py-0.5 text-[11px] font-bold ${
                          m.peakLoadPct > data.warnThresholdPct
                            ? 'bg-red-100 text-red-700'
                            : 'bg-slate-100 text-slate-700'
                        }`}
                      >
                        {m.peakLoadPct}%
                      </span>
                    </td>
                    {m.cells.map((cell) => {
                      const style = getWorkloadCellStyle(cell.peakLoadPct, data.warnThresholdPct);
                      const isSelected =
                        selectedCell?.member.userId === m.userId &&
                        selectedCell?.cell.weekStart === cell.weekStart;
                      return (
                        <td key={cell.weekStart} className="p-1.5 text-center">
                          <button
                            type="button"
                            onClick={() => setSelectedCell({ member: m, cell })}
                            title={`点击查看 ${m.userName} 在 ${cell.weekStart} 当周的任务分布`}
                            className={`flex h-11 w-full cursor-pointer flex-col items-center justify-center rounded-lg border text-[11px] transition ${
                              style.bgClass
                            } ${style.textClass} ${style.borderClass} ${
                              isSelected ? 'ring-2 ring-indigo-500 ring-offset-1' : 'hover:brightness-95'
                            }`}
                          >
                            <span>{cell.peakLoadPct}%</span>
                            {cell.tasks.length > 0 && (
                              <span className="text-[9px] font-normal opacity-80">
                                {cell.tasks.length} 项任务
                              </span>
                            )}
                          </button>
                        </td>
                      );
                    })}
                  </tr>
                ))}
              </tbody>
            </table>
          )}
        </div>
      )}

      {/* Selected Cell Collision & Task Breakdown Inspector */}
      {selectedCell && (
        <div
          data-testid="workload-cell-inspector"
          className="rounded-2xl border border-indigo-200 bg-white p-4 shadow-sm space-y-3"
        >
          <div className="flex items-center justify-between border-b border-slate-100 pb-2.5">
            <div className="flex items-center gap-2">
              <span
                style={{ backgroundColor: selectedCell.member.avatarColor || '#4F46E5' }}
                className="flex h-6 w-6 items-center justify-center rounded-full text-[10px] font-bold text-white"
              >
                {selectedCell.member.userName.slice(0, 1)}
              </span>
              <div>
                <div className="flex items-center gap-2 text-xs font-bold text-slate-900">
                  <span>
                    {selectedCell.member.userName} · 周起始 {selectedCell.cell.weekStart}
                  </span>
                  <span
                    className={`rounded-full px-2 py-0.5 text-[10px] font-bold ${
                      selectedCell.cell.isOverloaded
                        ? 'bg-red-100 text-red-700'
                        : 'bg-indigo-50 text-indigo-700'
                    }`}
                  >
                    峰值 {selectedCell.cell.peakLoadPct}% / 均值 {selectedCell.cell.avgLoadPct}%
                  </span>
                </div>
                {selectedCell.cell.isOverloaded && (
                  <p className="mt-0.5 flex items-center gap-1 text-[11px] font-medium text-red-600">
                    <AlertOctagon className="h-3.5 w-3.5" />
                    <span>
                      该周存在 {selectedCell.cell.overloadedSlotCount} 个半天资源冲突槽位，涉及{' '}
                      {selectedCell.cell.collidingTasks?.length ?? 0} 项跨项目重叠任务
                    </span>
                  </p>
                )}
              </div>
            </div>
            <button
              type="button"
              onClick={() => setSelectedCell(null)}
              className="rounded-md p-1 text-slate-400 hover:bg-slate-100 hover:text-slate-600"
            >
              <X className="h-4 w-4" />
            </button>
          </div>

          {selectedCell.cell.tasks.length === 0 ? (
            <div className="py-4 text-center text-xs text-slate-400">该周无进行中任务分配</div>
          ) : (
            <div className="grid grid-cols-1 gap-2 md:grid-cols-2">
              {selectedCell.cell.tasks.map((t) => {
                const isColliding = Boolean(
                  selectedCell.cell.collidingTasks?.some((c) => c.taskId === t.taskId)
                );
                return (
                  <div
                    key={`${t.projectId}_${t.taskId}_${t.role}`}
                    className={`flex items-center justify-between gap-2 rounded-xl border px-3 py-2 text-xs ${
                      isColliding
                        ? 'border-red-200 bg-red-50/70'
                        : 'border-slate-200 bg-slate-50/60'
                    }`}
                  >
                    <div className="min-w-0">
                      <div className="flex items-center gap-1.5">
                        <span className="rounded bg-white px-1.5 py-0.5 font-mono text-[10px] font-semibold text-slate-600 shadow-2xs">
                          {t.projectCode}
                        </span>
                        <span
                          className={`rounded px-1.5 py-0.5 text-[10px] font-semibold ${
                            t.role === 'collaborator'
                              ? 'bg-teal-50 text-teal-700'
                              : 'bg-indigo-50 text-indigo-700'
                          }`}
                        >
                          {t.role === 'collaborator' ? '协作者' : '负责人'}
                        </span>
                        {isColliding && (
                          <span className="rounded bg-red-600 px-1.5 py-0.5 text-[10px] font-bold text-white">
                            冲突任务
                          </span>
                        )}
                      </div>
                      <button
                        type="button"
                        onClick={() =>
                          navigateTo(buildProjectUrl(t.projectId, { taskId: t.taskId }))
                        }
                        className="mt-1 inline-flex max-w-full cursor-pointer items-center gap-1 font-semibold text-slate-900 hover:text-indigo-700"
                      >
                        <span className="truncate">{t.taskTitle}</span>
                        <ArrowUpRight className="h-3 w-3 shrink-0" />
                      </button>
                      <div className="text-[10px] text-slate-500">
                        {t.projectName} · {t.startDate} ~ {t.endDate}
                      </div>
                    </div>
                    <span className="shrink-0 rounded-lg bg-white px-2 py-1 text-xs font-extrabold text-slate-800 shadow-2xs">
                      {t.allocationPct}%
                    </span>
                  </div>
                );
              })}
            </div>
          )}
        </div>
      )}
    </div>
  );
};
