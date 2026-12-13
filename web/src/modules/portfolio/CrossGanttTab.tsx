import React, { useEffect, useMemo, useState } from 'react';
import {
  ArrowUpRight,
  ChevronDown,
  ChevronRight,
  Flag,
  Flame,
  Link2,
  Loader2,
  RefreshCw,
} from 'lucide-react';
import { slotToIsoDate } from '../../calendar/bitsetCalendar';
import { buildProjectUrl, navigateTo } from '../../shared/router';
import { SelectDropdown, type SelectOption } from '../../shared/SelectDropdown';
import { HEALTH_THEME } from '../../shared/statusTheme';
import { fetchCrossProjectGantt } from './api';
import {
  computeSlotPercent,
  formatLagText,
  type CrossProjectGanttDTO,
  type PortfolioDTO,
} from './types';

interface CrossGanttTabProps {
  workspaceId: string;
  selectedPortfolioId: string;
  onSelectPortfolioId: (id: string) => void;
  portfolios: PortfolioDTO[];
}

export const CrossGanttTab: React.FC<CrossGanttTabProps> = ({
  workspaceId,
  selectedPortfolioId,
  onSelectPortfolioId,
  portfolios,
}) => {
  const [data, setData] = useState<CrossProjectGanttDTO | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [expanded, setExpanded] = useState<Record<string, boolean>>({});
  const [reloadNonce, setReloadNonce] = useState(0);

  useEffect(() => {
    if (!workspaceId) return;
    let cancelled = false;
    setLoading(true);
    setError(null);
    fetchCrossProjectGantt(workspaceId, selectedPortfolioId || undefined)
      .then((res) => {
        if (!cancelled) setData(res);
      })
      .catch((err: unknown) => {
        if (!cancelled) setError(err instanceof Error ? err.message : '加载跨项目甘特失败');
      })
      .finally(() => {
        if (!cancelled) setLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [workspaceId, selectedPortfolioId, reloadNonce]);

  const portfolioOptions: SelectOption<string>[] = useMemo(
    () => [
      { value: '', label: '全部工作空间项目' },
      ...portfolios.map((pf) => ({
        value: pf.id,
        label: pf.name,
        description: `${pf.projectCount} 个项目`,
      })),
    ],
    [portfolios]
  );

  const ticks = useMemo(() => {
    if (!data) return [];
    const span = Math.max(2, data.maxSlot - data.minSlot);
    const count = 8;
    const out: Array<{ slot: number; pct: number; label: string }> = [];
    for (let i = 0; i <= count; i++) {
      const slot = Math.round(data.minSlot + (span * i) / count);
      out.push({
        slot,
        pct: (i / count) * 100,
        label: slotToIsoDate(slot).slice(5),
      });
    }
    return out;
  }, [data]);

  const toggleProject = (pid: string) => {
    setExpanded((prev) => ({ ...prev, [pid]: !prev[pid] }));
  };

  const expandAll = (open: boolean) => {
    if (!data) return;
    const next: Record<string, boolean> = {};
    for (const p of data.projects) {
      next[p.projectId] = open;
    }
    setExpanded(next);
  };

  const todayPct = data ? computeSlotPercent(data.todaySlot, data.minSlot, data.maxSlot) : 0;

  return (
    <div data-testid="cross-gantt-tab" className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-2.5 rounded-2xl border border-slate-200/90 bg-white p-3 shadow-2xs">
        <div className="flex flex-wrap items-center gap-2">
          <SelectDropdown
            value={selectedPortfolioId}
            options={portfolioOptions}
            onChange={onSelectPortfolioId}
            size="sm"
            minMenuWidth={200}
            aria-label="跨项目甘特组合筛选"
          />
          <button
            type="button"
            onClick={() => expandAll(true)}
            className="h-8 cursor-pointer rounded-lg border border-slate-200 bg-white px-2.5 text-xs font-medium text-slate-700 hover:bg-slate-50"
          >
            全部展开
          </button>
          <button
            type="button"
            onClick={() => expandAll(false)}
            className="h-8 cursor-pointer rounded-lg border border-slate-200 bg-white px-2.5 text-xs font-medium text-slate-700 hover:bg-slate-50"
          >
            全部收起
          </button>
        </div>

        <div className="flex items-center gap-3 text-[11px] text-slate-500">
          <span className="inline-flex items-center gap-1">
            <span className="h-2.5 w-2.5 rounded-xs bg-indigo-600" />
            项目汇总条
          </span>
          <span className="inline-flex items-center gap-1">
            <span className="h-2.5 w-2.5 rotate-45 bg-amber-500" />
            阶段里程碑
          </span>
          <span className="inline-flex items-center gap-1">
            <span className="h-2.5 w-2.5 rounded-xs bg-red-500" />
            关键路径任务
          </span>
          <button
            type="button"
            onClick={() => setReloadNonce((n) => n + 1)}
            disabled={loading}
            aria-label="刷新跨项目甘特"
            className="inline-flex h-8 w-8 cursor-pointer items-center justify-center rounded-lg border border-slate-200 bg-white text-slate-600 hover:bg-slate-50"
          >
            <RefreshCw className={`h-3.5 w-3.5 ${loading ? 'animate-spin' : ''}`} />
          </button>
        </div>
      </div>

      {error && (
        <div className="rounded-xl border border-red-200 bg-red-50 px-4 py-3 text-xs text-red-700">
          {error}
        </div>
      )}

      {loading && !data && (
        <div className="flex items-center justify-center rounded-2xl border border-slate-200 bg-white py-16 text-xs text-slate-500">
          <Loader2 className="mr-2 h-4 w-4 animate-spin text-indigo-600" />
          正在构建跨项目时间轴...
        </div>
      )}

      {data && data.projects.length === 0 && (
        <div className="rounded-2xl border border-dashed border-slate-300 bg-white py-14 text-center text-xs text-slate-500">
          当前范围暂无项目可展示在跨项目甘特图上。
        </div>
      )}

      {data && data.projects.length > 0 && (
        <div className="overflow-x-auto rounded-2xl border border-slate-200/90 bg-white shadow-2xs">
          <div className="min-w-[860px]">
            {/* Timeline Header */}
            <div className="grid grid-cols-[290px_1fr] border-b border-slate-200 bg-slate-50/90">
              <div className="flex items-center justify-between border-r border-slate-200 px-3.5 py-2.5 text-[11px] font-bold text-slate-600">
                <span>项目 / 里程碑 / 关键路径</span>
                <span className="font-normal text-slate-400">
                  {data.minDate} ~ {data.maxDate}
                </span>
              </div>
              <div className="relative h-9 px-2">
                {ticks.map((tk, idx) => (
                  <div
                    key={`tk_${idx}`}
                    style={{ left: `${tk.pct}%` }}
                    className="absolute top-0 bottom-0 flex -translate-x-1/2 items-center text-[10px] font-medium text-slate-500"
                  >
                    {tk.label}
                  </div>
                ))}
              </div>
            </div>

            {/* Project Rows */}
            <div className="divide-y divide-slate-100">
              {data.projects.map((prj) => {
                const isOpen = Boolean(expanded[prj.projectId]);
                const health = HEALTH_THEME[prj.healthStatus] ?? HEALTH_THEME.on_track;
                const barLeft = computeSlotPercent(prj.startSlot, data.minSlot, data.maxSlot);
                const barRight = computeSlotPercent(prj.endSlot, data.minSlot, data.maxSlot);
                const barW = Math.max(2, barRight - barLeft);
                const bslEndPct =
                  prj.baselineEndSlot != null
                    ? computeSlotPercent(prj.baselineEndSlot, data.minSlot, data.maxSlot)
                    : null;

                const barColor =
                  prj.healthStatus === 'off_track'
                    ? '#DC2626'
                    : prj.healthStatus === 'at_risk'
                    ? '#D97706'
                    : '#4F46E5';

                return (
                  <div key={prj.projectId}>
                    {/* Project Summary Row */}
                    <div className="grid grid-cols-[290px_1fr] items-center hover:bg-slate-50/80">
                      <div className="flex items-center gap-1.5 border-r border-slate-200 px-2.5 py-2.5">
                        <button
                          type="button"
                          onClick={() => toggleProject(prj.projectId)}
                          aria-label={isOpen ? '收起项目明细' : '展开项目明细'}
                          className="flex h-6 w-6 shrink-0 cursor-pointer items-center justify-center rounded-md text-slate-500 hover:bg-slate-200/70"
                        >
                          {isOpen ? (
                            <ChevronDown className="h-3.5 w-3.5" />
                          ) : (
                            <ChevronRight className="h-3.5 w-3.5" />
                          )}
                        </button>
                        <div className="min-w-0 flex-1">
                          <div className="flex items-center gap-1.5">
                            <span className={`h-2 w-2 shrink-0 rounded-full ${health.dot}`} />
                            <button
                              type="button"
                              onClick={() => navigateTo(buildProjectUrl(prj.projectId))}
                              className="inline-flex min-w-0 cursor-pointer items-center gap-1 text-left text-xs font-bold text-slate-900 hover:text-indigo-700"
                            >
                              <span className="truncate">{prj.name}</span>
                              <ArrowUpRight className="h-3 w-3 shrink-0 text-slate-400" />
                            </button>
                          </div>
                          <div className="mt-0.5 flex items-center gap-2 text-[10px] text-slate-400">
                            <span className="font-mono">{prj.code}</span>
                            <span>{prj.progressPct}%</span>
                            <span>里程碑 {prj.milestones.length}</span>
                            <span>关键任务 {prj.criticalTasks.length}</span>
                          </div>
                        </div>
                      </div>

                      {/* Pure SVG Timeline Bar */}
                      <div className="relative h-12 px-2">
                        <svg
                          viewBox="0 0 1000 44"
                          preserveAspectRatio="none"
                          className="h-full w-full"
                        >
                          {/* Subtle vertical gridlines */}
                          {ticks.map((tk, idx) => (
                            <line
                              key={`gl_${idx}`}
                              x1={tk.pct * 10}
                              y1={0}
                              x2={tk.pct * 10}
                              y2={44}
                              stroke="#F1F5F9"
                              strokeWidth={1}
                            />
                          ))}
                          {/* Today vertical marker */}
                          <line
                            x1={todayPct * 10}
                            y1={0}
                            x2={todayPct * 10}
                            y2={44}
                            stroke="#F43F5E"
                            strokeWidth={1.2}
                            strokeDasharray="3 3"
                          />
                          {/* Baseline ghost line */}
                          {bslEndPct != null && (
                            <rect
                              x={barLeft * 10}
                              y={31}
                              width={Math.max(6, (bslEndPct - barLeft) * 10)}
                              height={4}
                              rx={2}
                              fill="#CBD5E1"
                            />
                          )}
                          {/* Project summary envelope bar */}
                          <rect
                            x={barLeft * 10}
                            y={11}
                            width={barW * 10}
                            height={16}
                            rx={4}
                            fill={barColor}
                            fillOpacity={0.22}
                            stroke={barColor}
                            strokeWidth={1.2}
                          />
                          {/* Progress inner fill */}
                          <rect
                            x={barLeft * 10}
                            y={11}
                            width={(barW * 10 * prj.progressPct) / 100}
                            height={16}
                            rx={4}
                            fill={barColor}
                          />
                          {/* Inline milestone diamonds on summary bar */}
                          {prj.milestones.map((m) => {
                            const mx =
                              computeSlotPercent(m.targetSlot, data.minSlot, data.maxSlot) * 10;
                            const mColor =
                              m.status === 'achieved'
                                ? '#10B981'
                                : m.status === 'overdue'
                                ? '#EF4444'
                                : '#F59E0B';
                            return (
                              <polygon
                                key={`smd_${m.id}`}
                                points={`${mx},13 ${mx + 5},19 ${mx},25 ${mx - 5},19`}
                                fill={mColor}
                                stroke="#FFFFFF"
                                strokeWidth={1}
                              />
                            );
                          })}
                        </svg>
                      </div>
                    </div>

                    {/* Expanded Milestones & Critical Path Tasks */}
                    {isOpen && (
                      <div className="bg-slate-50/50">
                        {prj.milestones.map((m) => {
                          const mx =
                            computeSlotPercent(m.targetSlot, data.minSlot, data.maxSlot) * 10;
                          const px =
                            computeSlotPercent(m.predictedSlot, data.minSlot, data.maxSlot) * 10;
                          const mColor =
                            m.status === 'achieved'
                              ? '#10B981'
                              : m.status === 'overdue'
                              ? '#EF4444'
                              : '#F59E0B';
                          return (
                            <div
                              key={m.id}
                              className="grid grid-cols-[290px_1fr] items-center border-t border-slate-100/90"
                            >
                              <div className="flex items-center gap-2 border-r border-slate-200 py-1.5 pr-3 pl-9 text-[11px]">
                                <Flag className="h-3 w-3 shrink-0 text-amber-500" />
                                <span className="truncate font-medium text-slate-700">{m.name}</span>
                                <span className="ml-auto shrink-0 text-[10px] text-slate-400">
                                  {m.targetDate}
                                </span>
                              </div>
                              <div className="relative h-7 px-2">
                                <svg
                                  viewBox="0 0 1000 28"
                                  preserveAspectRatio="none"
                                  className="h-full w-full"
                                >
                                  <line
                                    x1={todayPct * 10}
                                    y1={0}
                                    x2={todayPct * 10}
                                    y2={28}
                                    stroke="#F43F5E"
                                    strokeOpacity={0.45}
                                    strokeWidth={1}
                                    strokeDasharray="2 2"
                                  />
                                  {Math.abs(px - mx) > 3 && (
                                    <line
                                      x1={mx}
                                      y1={14}
                                      x2={px}
                                      y2={14}
                                      stroke="#F59E0B"
                                      strokeWidth={1.5}
                                      strokeDasharray="2 2"
                                    />
                                  )}
                                  <polygon
                                    points={`${mx},7 ${mx + 6},14 ${mx},21 ${mx - 6},14`}
                                    fill={mColor}
                                  />
                                </svg>
                              </div>
                            </div>
                          );
                        })}

                        {prj.criticalTasks.map((ct) => {
                          const cLeft = computeSlotPercent(ct.startSlot, data.minSlot, data.maxSlot);
                          const cRight = computeSlotPercent(ct.endSlot, data.minSlot, data.maxSlot);
                          const cW = Math.max(1.2, cRight - cLeft);
                          return (
                            <div
                              key={ct.id}
                              className="grid grid-cols-[290px_1fr] items-center border-t border-slate-100/80"
                            >
                              <div className="flex items-center gap-1.5 border-r border-slate-200 py-1.5 pr-3 pl-9 text-[11px]">
                                <Flame className="h-3 w-3 shrink-0 text-red-500" />
                                <button
                                  type="button"
                                  onClick={() =>
                                    navigateTo(buildProjectUrl(prj.projectId, { taskId: ct.id }))
                                  }
                                  className="truncate cursor-pointer text-left text-slate-700 hover:text-red-700"
                                >
                                  {ct.title}
                                </button>
                                <span className="ml-auto shrink-0 text-[10px] text-slate-400">
                                  {ct.progressPct}%
                                </span>
                              </div>
                              <div className="relative h-7 px-2">
                                <svg
                                  viewBox="0 0 1000 28"
                                  preserveAspectRatio="none"
                                  className="h-full w-full"
                                >
                                  <line
                                    x1={todayPct * 10}
                                    y1={0}
                                    x2={todayPct * 10}
                                    y2={28}
                                    stroke="#F43F5E"
                                    strokeOpacity={0.45}
                                    strokeWidth={1}
                                    strokeDasharray="2 2"
                                  />
                                  <rect
                                    x={cLeft * 10}
                                    y={9}
                                    width={cW * 10}
                                    height={10}
                                    rx={3}
                                    fill="#FEE2E2"
                                    stroke="#EF4444"
                                    strokeWidth={1}
                                  />
                                  <rect
                                    x={cLeft * 10}
                                    y={9}
                                    width={(cW * 10 * ct.progressPct) / 100}
                                    height={10}
                                    rx={3}
                                    fill="#DC2626"
                                  />
                                </svg>
                              </div>
                            </div>
                          );
                        })}

                        {prj.milestones.length === 0 && prj.criticalTasks.length === 0 && (
                          <div className="border-t border-slate-100 py-2.5 pl-9 text-[11px] text-slate-400">
                            该项目暂无里程碑或关键路径任务
                          </div>
                        )}
                      </div>
                    )}
                  </div>
                );
              })}
            </div>
          </div>
        </div>
      )}

      {/* Cross-Project Dependency Strip */}
      {data && data.crossDependencies.length > 0 && (
        <div className="rounded-2xl border border-slate-200/90 bg-white p-3.5 shadow-2xs">
          <div className="mb-2 flex items-center gap-1.5 text-xs font-bold text-slate-800">
            <Link2 className="h-3.5 w-3.5 text-indigo-600" />
            <span>关联跨项目依赖（{data.crossDependencies.length} 条）</span>
          </div>
          <div className="flex flex-wrap gap-2">
            {data.crossDependencies.map((cd) => (
              <div
                key={cd.id}
                className={`inline-flex items-center gap-1.5 rounded-lg border px-2.5 py-1 text-[11px] ${
                  cd.isDelayed
                    ? 'border-red-200 bg-red-50 text-red-700'
                    : 'border-slate-200 bg-slate-50 text-slate-700'
                }`}
              >
                <span className="font-mono font-semibold">{cd.predProjectCode}</span>
                <span className="max-w-36 truncate">{cd.predTargetTitle}</span>
                <span className="rounded bg-white px-1 py-0.5 font-mono text-[10px] font-bold text-indigo-600">
                  {cd.depType}
                  {formatLagText(cd.lagHalfDays)}
                </span>
                <span>→</span>
                <span className="font-mono font-semibold">{cd.succProjectCode}</span>
                <span className="max-w-36 truncate">{cd.succTaskTitle}</span>
              </div>
            ))}
          </div>
        </div>
      )}
    </div>
  );
};
