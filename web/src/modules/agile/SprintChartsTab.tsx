import React, { useMemo, useState } from 'react';
import { BarChart3, Loader2, TrendingDown } from 'lucide-react';
import { SelectDropdown, type SelectOption } from '../../shared/SelectDropdown';
import { useModuleApi } from '../useModuleApi';
import { SprintStatusPill } from './AgileBadges';
import type {
  BurndownDTO,
  ChartMetricMode,
  SprintDTO,
  VelocityDTO,
} from './types';
import { computeBurndownGeometry, computeVelocityGeometry } from './utils';

interface SprintChartsTabProps {
  projectId: string;
  sprints: readonly SprintDTO[];
  selectedSprintId: string;
  onSelectSprint: (sprintId: string) => void;
}

export const SprintChartsTab: React.FC<SprintChartsTabProps> = ({
  projectId,
  sprints,
  selectedSprintId,
  onSelectSprint,
}) => {
  const [mode, setMode] = useState<ChartMetricMode>('points');
  const [hoveredBurndownIdx, setHoveredBurndownIdx] = useState<number | null>(null);
  const [hoveredVelocityIdx, setHoveredVelocityIdx] = useState<number | null>(null);

  const burndownPath = selectedSprintId
    ? `/api/v1/projects/${encodeURIComponent(projectId)}/sprints/${encodeURIComponent(
        selectedSprintId
      )}/burndown`
    : null;
  const velocityPath = `/api/v1/projects/${encodeURIComponent(projectId)}/sprints/velocity`;

  const burndownApi = useModuleApi<BurndownDTO>(burndownPath, { followProject: true });
  const velocityApi = useModuleApi<VelocityDTO>(velocityPath, { followProject: true });

  const sprintOptions = useMemo<SelectOption<string>[]>(
    () =>
      sprints.map((sp) => ({
        value: sp.id,
        label: sp.name,
        description: `${sp.startDate} ~ ${sp.endDate}`,
        dotColor:
          sp.status === 'active'
            ? '#4F46E5'
            : sp.status === 'closed'
            ? '#10B981'
            : '#64748B',
      })),
    [sprints]
  );

  const unitLabel = mode === 'points' ? '点' : '项';

  const burndownGeom = useMemo(() => {
    if (!burndownApi.data) return null;
    return computeBurndownGeometry(burndownApi.data.series, mode);
  }, [burndownApi.data, mode]);

  const velocityGeom = useMemo(() => {
    if (!velocityApi.data) return null;
    const avg = mode === 'points' ? velocityApi.data.averagePoints : velocityApi.data.averageTasks;
    return computeVelocityGeometry(velocityApi.data.sprints, avg, mode);
  }, [velocityApi.data, mode]);

  const hoveredBurndownPt =
    burndownGeom && hoveredBurndownIdx !== null ? burndownGeom.points[hoveredBurndownIdx] : null;

  const hoveredVelocityBar =
    velocityGeom && hoveredVelocityIdx !== null ? velocityGeom.bars[hoveredVelocityIdx] : null;

  const burndownHealth = useMemo(() => {
    if (!burndownGeom) return null;
    const actualPoints = burndownGeom.points.filter((p) => p.actualValue !== null);
    if (actualPoints.length === 0) return null;
    const latest = actualPoints[actualPoints.length - 1];
    const diff = (latest.actualValue ?? 0) - latest.idealValue;
    if (diff <= -0.5) return { label: '进度超前', tone: 'text-emerald-700 bg-emerald-50 border-emerald-200' };
    if (diff >= 0.5) return { label: '进度滞后', tone: 'text-amber-800 bg-amber-50 border-amber-200' };
    return { label: '符合预期', tone: 'text-indigo-700 bg-indigo-50 border-indigo-200' };
  }, [burndownGeom]);

  return (
    <div data-testid="sprint-charts-tab" className="h-full space-y-4 overflow-y-auto p-4">
      {/* Top Controls */}
      <div className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-slate-200/90 bg-white px-4 py-2.5">
        <div className="flex flex-wrap items-center gap-2.5">
          <span className="text-xs font-semibold text-slate-600">燃尽迭代：</span>
          <SelectDropdown
            value={selectedSprintId}
            options={sprintOptions}
            onChange={(sid) => {
              setHoveredBurndownIdx(null);
              onSelectSprint(sid);
            }}
            placeholder="暂无迭代"
            disabled={sprintOptions.length === 0}
            aria-label="选择燃尽图迭代"
            data-testid="charts-sprint-select"
            minMenuWidth={220}
            className="w-56"
          />
          {burndownApi.data?.sprint && (
            <SprintStatusPill status={burndownApi.data.sprint.status} />
          )}
        </div>

        {/* Mode Toggle: Story Points vs Task Count */}
        <div
          role="group"
          aria-label="统计维度切换"
          className="inline-flex rounded-lg border border-slate-200 bg-slate-100/80 p-0.5 text-xs"
        >
          <button
            type="button"
            onClick={() => setMode('points')}
            data-testid="charts-mode-points"
            className={`cursor-pointer rounded-md px-3 py-1 font-semibold transition-all ${
              mode === 'points'
                ? 'bg-white text-indigo-700 shadow-2xs'
                : 'text-slate-600 hover:text-slate-900'
            }`}
          >
            故事点
          </button>
          <button
            type="button"
            onClick={() => setMode('tasks')}
            data-testid="charts-mode-tasks"
            className={`cursor-pointer rounded-md px-3 py-1 font-semibold transition-all ${
              mode === 'tasks'
                ? 'bg-white text-indigo-700 shadow-2xs'
                : 'text-slate-600 hover:text-slate-900'
            }`}
          >
            任务数
          </button>
        </div>
      </div>

      {/* Card 1: Pure SVG Burndown Chart */}
      <section className="rounded-xl border border-slate-200/90 bg-white p-4">
        <div className="flex flex-wrap items-center justify-between gap-2 border-b border-slate-100 pb-3">
          <div className="flex items-center gap-2">
            <TrendingDown className="h-4 w-4 text-indigo-600" />
            <div>
              <h3 className="text-sm font-bold text-slate-900">迭代燃尽图</h3>
              <p className="text-[11px] text-slate-500">
                理想剩余趋势 vs 每日快照实际剩余（进行中迭代自动叠加今日实时数据）
              </p>
            </div>
          </div>

          <div className="flex flex-wrap items-center gap-3 text-[11px]">
            <span className="inline-flex items-center gap-1.5 text-slate-500">
              <span className="inline-block h-0.5 w-4 border-t-2 border-dashed border-slate-400" />
              <span>理想曲线</span>
            </span>
            <span className="inline-flex items-center gap-1.5 text-slate-700">
              <span className="inline-block h-0.5 w-4 rounded-full bg-indigo-600" />
              <span>实际剩余</span>
            </span>
            {burndownHealth && (
              <span
                className={`rounded-full border px-2 py-0.5 text-[10px] font-bold ${burndownHealth.tone}`}
              >
                {burndownHealth.label}
              </span>
            )}
          </div>
        </div>

        {!selectedSprintId ? (
          <div className="py-12 text-center text-xs text-slate-400">
            请先在「迭代规划」中创建迭代后查看燃尽图。
          </div>
        ) : burndownApi.loading && !burndownApi.data ? (
          <div className="flex items-center justify-center gap-2 py-12 text-xs text-slate-400">
            <Loader2 className="h-4 w-4 animate-spin" />
            <span>加载燃尽数据...</span>
          </div>
        ) : burndownApi.error ? (
          <div className="mt-3 rounded-lg border border-red-200 bg-red-50 px-3 py-2 text-xs text-red-700">
            {burndownApi.error.message}
          </div>
        ) : burndownApi.data && burndownGeom ? (
          <div className="mt-3 space-y-3">
            {/* Summary strip */}
            <div className="grid grid-cols-2 gap-2.5 sm:grid-cols-4">
              <div className="rounded-lg border border-slate-100 bg-slate-50/70 px-3 py-2">
                <div className="text-[11px] text-slate-500">初始总量</div>
                <div className="mt-0.5 font-mono text-base font-bold text-slate-900 tabular-nums">
                  {mode === 'points' ? burndownApi.data.initialPoints : burndownApi.data.initialTasks}{' '}
                  <span className="text-[11px] font-normal text-slate-500">{unitLabel}</span>
                </div>
              </div>
              <div className="rounded-lg border border-slate-100 bg-slate-50/70 px-3 py-2">
                <div className="text-[11px] text-slate-500">当前剩余</div>
                <div className="mt-0.5 font-mono text-base font-bold text-indigo-700 tabular-nums">
                  {mode === 'points' ? burndownApi.data.currentPoints : burndownApi.data.currentTasks}{' '}
                  <span className="text-[11px] font-normal text-slate-500">{unitLabel}</span>
                </div>
              </div>
              <div className="rounded-lg border border-slate-100 bg-slate-50/70 px-3 py-2">
                <div className="text-[11px] text-slate-500">已完成</div>
                <div className="mt-0.5 font-mono text-base font-bold text-emerald-700 tabular-nums">
                  {mode === 'points'
                    ? burndownApi.data.sprint.completedPoints
                    : burndownApi.data.sprint.completedTasks}{' '}
                  <span className="text-[11px] font-normal text-slate-500">{unitLabel}</span>
                </div>
              </div>
              <div className="rounded-lg border border-slate-100 bg-slate-50/70 px-3 py-2">
                <div className="text-[11px] text-slate-500">迭代周期</div>
                <div className="mt-0.5 font-mono text-xs font-semibold text-slate-800">
                  {burndownApi.data.sprint.startDate} ~ {burndownApi.data.sprint.endDate}
                </div>
              </div>
            </div>

            {/* Interactive SVG Burndown */}
            <div className="relative overflow-hidden rounded-lg border border-slate-100 bg-slate-50/35 p-2">
              <svg
                data-testid="burndown-svg"
                viewBox={`0 0 ${burndownGeom.width} ${burndownGeom.height}`}
                className="h-auto w-full select-none"
                role="img"
                aria-label="迭代燃尽图"
              >
                <defs>
                  <linearGradient id="phgBurndownFill" x1="0" y1="0" x2="0" y2="1">
                    <stop offset="0%" stopColor="#4F46E5" stopOpacity="0.18" />
                    <stop offset="100%" stopColor="#4F46E5" stopOpacity="0.01" />
                  </linearGradient>
                </defs>

                {/* Horizontal Grid & Y Labels */}
                {burndownGeom.yTicks.map((tick) => (
                  <g key={`by-${tick.value}`}>
                    <line
                      x1={burndownGeom.plotLeft}
                      y1={tick.coord}
                      x2={burndownGeom.plotRight}
                      y2={tick.coord}
                      stroke={tick.value === 0 ? '#CBD5E1' : '#E2E8F0'}
                      strokeDasharray={tick.value === 0 ? undefined : '3 3'}
                      strokeWidth={1}
                    />
                    <text
                      x={burndownGeom.plotLeft - 8}
                      y={tick.coord + 4}
                      textAnchor="end"
                      fontSize="11"
                      fill="#64748B"
                      fontFamily="ui-monospace, SFMono-Regular, monospace"
                    >
                      {tick.label}
                    </text>
                  </g>
                ))}

                {/* Today Vertical Marker */}
                {burndownGeom.todayX !== null && (
                  <g>
                    <line
                      x1={burndownGeom.todayX}
                      y1={burndownGeom.plotTop}
                      x2={burndownGeom.todayX}
                      y2={burndownGeom.plotBottom}
                      stroke="#10B981"
                      strokeWidth={1.25}
                      strokeDasharray="4 3"
                    />
                    <text
                      x={burndownGeom.todayX}
                      y={burndownGeom.plotTop - 5}
                      textAnchor="middle"
                      fontSize="10"
                      fontWeight="700"
                      fill="#059669"
                    >
                      今日
                    </text>
                  </g>
                )}

                {/* Area Fill under Actual Curve */}
                {burndownGeom.actualAreaPath && (
                  <path d={burndownGeom.actualAreaPath} fill="url(#phgBurndownFill)" />
                )}

                {/* Ideal Dashed Line */}
                {burndownGeom.idealPath && (
                  <path
                    d={burndownGeom.idealPath}
                    fill="none"
                    stroke="#94A3B8"
                    strokeWidth={2}
                    strokeDasharray="6 4"
                    strokeLinecap="round"
                  />
                )}

                {/* Actual Remaining Solid Line */}
                {burndownGeom.actualPath && (
                  <path
                    d={burndownGeom.actualPath}
                    fill="none"
                    stroke="#4F46E5"
                    strokeWidth={2.5}
                    strokeLinecap="round"
                    strokeLinejoin="round"
                  />
                )}

                {/* Hover vertical guide */}
                {hoveredBurndownPt && (
                  <line
                    x1={hoveredBurndownPt.x}
                    y1={burndownGeom.plotTop}
                    x2={hoveredBurndownPt.x}
                    y2={burndownGeom.plotBottom}
                    stroke="#6366F1"
                    strokeOpacity={0.35}
                    strokeWidth={1}
                  />
                )}

                {/* Actual Data Points & Interactive Hit Targets */}
                {burndownGeom.points.map((pt) => (
                  <g key={pt.date}>
                    {pt.actualY !== null && (
                      <>
                        {pt.isLive && (
                          <circle
                            cx={pt.x}
                            cy={pt.actualY}
                            r={7.5}
                            fill="#4F46E5"
                            fillOpacity={0.18}
                          />
                        )}
                        <circle
                          cx={pt.x}
                          cy={pt.actualY}
                          r={hoveredBurndownIdx === pt.index ? 5 : 3.5}
                          fill={pt.isLive ? '#10B981' : '#4F46E5'}
                          stroke="#FFFFFF"
                          strokeWidth={1.5}
                        />
                      </>
                    )}
                    <rect
                      x={pt.x - 14}
                      y={burndownGeom.plotTop}
                      width={28}
                      height={burndownGeom.plotBottom - burndownGeom.plotTop}
                      fill="transparent"
                      className="cursor-crosshair"
                      onMouseEnter={() => setHoveredBurndownIdx(pt.index)}
                      onMouseLeave={() => setHoveredBurndownIdx(null)}
                    />
                  </g>
                ))}

                {/* X-Axis Labels */}
                {burndownGeom.xTicks.map((xt) => (
                  <text
                    key={`bx-${xt.index}`}
                    x={xt.x}
                    y={burndownGeom.plotBottom + 18}
                    textAnchor="middle"
                    fontSize="11"
                    fill="#64748B"
                    fontFamily="ui-monospace, SFMono-Regular, monospace"
                  >
                    {xt.label}
                  </text>
                ))}
              </svg>

              {/* Hover Inspector Footer */}
              <div className="mt-1 flex min-h-[24px] flex-wrap items-center justify-between gap-2 px-2 text-[11px] text-slate-600">
                {hoveredBurndownPt ? (
                  <>
                    <span className="font-mono font-semibold text-slate-800">
                      {hoveredBurndownPt.date}
                      {hoveredBurndownPt.isLive ? '（今日实时）' : ''}
                    </span>
                    <div className="flex flex-wrap items-center gap-3 font-mono">
                      <span>
                        理想剩余：<strong>{hoveredBurndownPt.idealValue}</strong> {unitLabel}
                      </span>
                      {hoveredBurndownPt.actualValue !== null ? (
                        <>
                          <span className="text-indigo-700">
                            实际剩余：<strong>{hoveredBurndownPt.actualValue}</strong> {unitLabel}
                          </span>
                          {hoveredBurndownPt.completedValue !== null && (
                            <span className="text-emerald-700">
                              已完成：<strong>{hoveredBurndownPt.completedValue}</strong>{' '}
                              {unitLabel}
                            </span>
                          )}
                        </>
                      ) : (
                        <span className="text-slate-400">未来日期（暂无实际快照）</span>
                      )}
                    </div>
                  </>
                ) : (
                  <span className="text-slate-400">
                    将鼠标悬停在图表节点上可查看每日理想与实际剩余明细
                  </span>
                )}
              </div>
            </div>
          </div>
        ) : null}
      </section>

      {/* Card 2: Pure SVG Velocity Bar Chart (Recent 6 Closed + Active Sprint) */}
      <section className="rounded-xl border border-slate-200/90 bg-white p-4">
        <div className="flex flex-wrap items-center justify-between gap-2 border-b border-slate-100 pb-3">
          <div className="flex items-center gap-2">
            <BarChart3 className="h-4 w-4 text-emerald-600" />
            <div>
              <h3 className="text-sm font-bold text-slate-900">团队速率图（近 6 个迭代）</h3>
              <p className="text-[11px] text-slate-500">
                对比每个迭代的承诺工作量与实际完成工作量，虚线代表历史已结束迭代平均速率
              </p>
            </div>
          </div>

          <div className="flex flex-wrap items-center gap-3 text-[11px]">
            <span className="inline-flex items-center gap-1.5 text-slate-600">
              <span className="inline-block h-2.5 w-2.5 rounded-xs bg-indigo-200" />
              <span>承诺</span>
            </span>
            <span className="inline-flex items-center gap-1.5 text-slate-700">
              <span className="inline-block h-2.5 w-2.5 rounded-xs bg-indigo-600" />
              <span>完成</span>
            </span>
            <span className="inline-flex items-center gap-1.5 text-emerald-700">
              <span className="inline-block h-0.5 w-4 border-t-2 border-dashed border-emerald-500" />
              <span>平均速率</span>
            </span>
          </div>
        </div>

        {velocityApi.loading && !velocityApi.data ? (
          <div className="flex items-center justify-center gap-2 py-12 text-xs text-slate-400">
            <Loader2 className="h-4 w-4 animate-spin" />
            <span>加载速率统计...</span>
          </div>
        ) : velocityApi.error ? (
          <div className="mt-3 rounded-lg border border-red-200 bg-red-50 px-3 py-2 text-xs text-red-700">
            {velocityApi.error.message}
          </div>
        ) : !velocityApi.data || velocityApi.data.sprints.length === 0 || !velocityGeom ? (
          <div className="py-10 text-center text-xs text-slate-400">
            启动或结束迭代后，这里将自动统计团队历史速率与平均交付能力。
          </div>
        ) : (
          <div className="mt-3 space-y-3">
            {/* Velocity Summary */}
            <div className="flex flex-wrap items-center gap-4 rounded-lg border border-slate-100 bg-slate-50/70 px-3.5 py-2 text-xs">
              <span>
                已统计结束迭代：
                <strong className="ml-1 font-mono text-slate-900">
                  {velocityApi.data.closedSprintCount}
                </strong>{' '}
                个
              </span>
              <span>
                平均完成速率：
                <strong className="ml-1 font-mono text-emerald-700">
                  {mode === 'points'
                    ? velocityApi.data.averagePoints
                    : velocityApi.data.averageTasks}
                </strong>{' '}
                {unitLabel}/迭代
              </span>
            </div>

            <div className="rounded-lg border border-slate-100 bg-slate-50/35 p-2">
              <svg
                data-testid="velocity-svg"
                viewBox={`0 0 ${velocityGeom.width} ${velocityGeom.height}`}
                className="h-auto w-full select-none"
                role="img"
                aria-label="团队速率图"
              >
                {/* Horizontal Grid & Y Labels */}
                {velocityGeom.yTicks.map((tick) => (
                  <g key={`vy-${tick.value}`}>
                    <line
                      x1={velocityGeom.plotLeft}
                      y1={tick.coord}
                      x2={velocityGeom.plotRight}
                      y2={tick.coord}
                      stroke={tick.value === 0 ? '#CBD5E1' : '#E2E8F0'}
                      strokeDasharray={tick.value === 0 ? undefined : '3 3'}
                      strokeWidth={1}
                    />
                    <text
                      x={velocityGeom.plotLeft - 8}
                      y={tick.coord + 4}
                      textAnchor="end"
                      fontSize="11"
                      fill="#64748B"
                      fontFamily="ui-monospace, SFMono-Regular, monospace"
                    >
                      {tick.label}
                    </text>
                  </g>
                ))}

                {/* Bars */}
                {velocityGeom.bars.map((bar, idx) => {
                  const isActive = bar.sprint.status === 'active';
                  const isHover = hoveredVelocityIdx === idx;
                  return (
                    <g
                      key={bar.sprint.sprintId}
                      className="cursor-pointer"
                      onMouseEnter={() => setHoveredVelocityIdx(idx)}
                      onMouseLeave={() => setHoveredVelocityIdx(null)}
                    >
                      {/* Committed bar */}
                      <rect
                        x={bar.committedRect.x}
                        y={bar.committedRect.y}
                        width={bar.committedRect.width}
                        height={Math.max(0, bar.committedRect.height)}
                        rx={4}
                        fill={isHover ? '#A5B4FC' : '#C7D2FE'}
                      />
                      {bar.committedValue > 0 && (
                        <text
                          x={bar.committedRect.x + bar.committedRect.width / 2}
                          y={Math.max(velocityGeom.plotTop + 10, bar.committedRect.y - 4)}
                          textAnchor="middle"
                          fontSize="10"
                          fill="#6366F1"
                          fontFamily="ui-monospace, SFMono-Regular, monospace"
                        >
                          {bar.committedValue}
                        </text>
                      )}

                      {/* Completed bar */}
                      <rect
                        x={bar.completedRect.x}
                        y={bar.completedRect.y}
                        width={bar.completedRect.width}
                        height={Math.max(0, bar.completedRect.height)}
                        rx={4}
                        fill={isActive ? '#0EA5E9' : isHover ? '#4338CA' : '#4F46E5'}
                      />
                      {bar.completedValue > 0 && (
                        <text
                          x={bar.completedRect.x + bar.completedRect.width / 2}
                          y={Math.max(velocityGeom.plotTop + 10, bar.completedRect.y - 4)}
                          textAnchor="middle"
                          fontSize="10"
                          fontWeight="700"
                          fill={isActive ? '#0369A1' : '#3730A3'}
                          fontFamily="ui-monospace, SFMono-Regular, monospace"
                        >
                          {bar.completedValue}
                        </text>
                      )}

                      {/* Sprint label */}
                      <text
                        x={bar.centerX}
                        y={velocityGeom.plotBottom + 16}
                        textAnchor="middle"
                        fontSize="11"
                        fontWeight={isActive ? '700' : '500'}
                        fill={isActive ? '#4338CA' : '#475569'}
                      >
                        {bar.shortName}
                      </text>
                      {isActive && (
                        <text
                          x={bar.centerX}
                          y={velocityGeom.plotBottom + 30}
                          textAnchor="middle"
                          fontSize="9"
                          fontWeight="700"
                          fill="#0284C7"
                        >
                          进行中
                        </text>
                      )}
                    </g>
                  );
                })}

                {/* Average Velocity Dashed Reference Line */}
                {velocityGeom.averageY !== null && (
                  <g>
                    <line
                      x1={velocityGeom.plotLeft}
                      y1={velocityGeom.averageY}
                      x2={velocityGeom.plotRight}
                      y2={velocityGeom.averageY}
                      stroke="#10B981"
                      strokeWidth={1.75}
                      strokeDasharray="6 4"
                    />
                    <rect
                      x={velocityGeom.plotRight - 84}
                      y={velocityGeom.averageY - 18}
                      width={82}
                      height={16}
                      rx={4}
                      fill="#ECFDF5"
                      stroke="#A7F3D0"
                    />
                    <text
                      x={velocityGeom.plotRight - 43}
                      y={velocityGeom.averageY - 7}
                      textAnchor="middle"
                      fontSize="10"
                      fontWeight="700"
                      fill="#047857"
                    >
                      均值 {velocityGeom.averageValue} {unitLabel}
                    </text>
                  </g>
                )}
              </svg>

              <div className="mt-1 flex min-h-[24px] flex-wrap items-center justify-between gap-2 px-2 text-[11px] text-slate-600">
                {hoveredVelocityBar ? (
                  <>
                    <span className="font-semibold text-slate-800">
                      {hoveredVelocityBar.sprint.name}（{hoveredVelocityBar.sprint.startDate} ~{' '}
                      {hoveredVelocityBar.sprint.endDate}）
                    </span>
                    <div className="flex items-center gap-3 font-mono">
                      <span>
                        承诺：<strong>{hoveredVelocityBar.committedValue}</strong> {unitLabel}
                      </span>
                      <span className="text-indigo-700">
                        完成：<strong>{hoveredVelocityBar.completedValue}</strong> {unitLabel}
                      </span>
                      <span className="text-emerald-700">
                        达成率：
                        <strong>
                          {hoveredVelocityBar.committedValue > 0
                            ? Math.round(
                                (hoveredVelocityBar.completedValue /
                                  hoveredVelocityBar.committedValue) *
                                  100
                              )
                            : 0}
                          %
                        </strong>
                      </span>
                    </div>
                  </>
                ) : (
                  <span className="text-slate-400">
                    悬停在迭代柱状图上可查看承诺、完成量与交付达成率
                  </span>
                )}
              </div>
            </div>
          </div>
        )}
      </section>
    </div>
  );
};
