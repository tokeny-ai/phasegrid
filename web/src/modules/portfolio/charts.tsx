// Hand-crafted pure SVG charts for Reports Center (zero third-party chart libraries per D09 §4.12).

import React, { useMemo, useState } from 'react';
import type { BurndownPoint, CFDPoint, MilestoneAttainmentReport } from './types';

// ============================================================================
// 1. Cumulative Flow Diagram (CFD) — Stacked Area Pure SVG
// ============================================================================

const CFD_LAYERS: ReadonlyArray<{
  key: keyof Pick<CFDPoint, 'done' | 'inReview' | 'blocked' | 'inProgress' | 'todo' | 'backlog'>;
  label: string;
  fill: string;
  stroke: string;
}> = [
  { key: 'done', label: '已完成', fill: '#10B981', stroke: '#059669' },
  { key: 'inReview', label: '待验收', fill: '#F59E0B', stroke: '#D97706' },
  { key: 'blocked', label: '受阻挂起', fill: '#EF4444', stroke: '#DC2626' },
  { key: 'inProgress', label: '进行中', fill: '#6366F1', stroke: '#4F46E5' },
  { key: 'todo', label: '待开始', fill: '#94A3B8', stroke: '#64748B' },
  { key: 'backlog', label: '待规划', fill: '#CBD5E1', stroke: '#94A3B8' },
];

export interface CfdSvgChartProps {
  points: CFDPoint[];
}

export const CfdSvgChart: React.FC<CfdSvgChartProps> = ({ points }) => {
  const [hoverIdx, setHoverIdx] = useState<number | null>(null);

  const chart = useMemo(() => {
    const W = 540;
    const H = 220;
    const padL = 38;
    const padR = 16;
    const padT = 14;
    const padB = 28;
    const innerW = W - padL - padR;
    const innerH = H - padT - padB;

    // Duplicate single point so a 1-day project still renders crisp horizontal status bands.
    const series =
      points.length === 1
        ? [points[0], { ...points[0], date: `${points[0].date}` }]
        : points;

    const maxTotal = Math.max(1, ...series.map((p) => p.total));
    const yScale = (v: number) => padT + innerH - (v / maxTotal) * innerH;
    const xScale = (i: number) =>
      series.length <= 1 ? padL : padL + (i / (series.length - 1)) * innerW;

    // Build cumulative stacks bottom -> top (done at bottom, backlog at top).
    const polygons: Array<{ key: string; label: string; fill: string; stroke: string; d: string }> = [];
    const prevTop = new Array<number>(series.length).fill(0);

    for (const layer of CFD_LAYERS) {
      const nextTop = series.map((pt, i) => prevTop[i] + (pt[layer.key] ?? 0));
      const topCoords = nextTop.map((val, i) => `${xScale(i).toFixed(1)},${yScale(val).toFixed(1)}`);
      const botCoords = prevTop
        .map((val, i) => `${xScale(i).toFixed(1)},${yScale(val).toFixed(1)}`)
        .reverse();
      polygons.push({
        key: layer.key,
        label: layer.label,
        fill: layer.fill,
        stroke: layer.stroke,
        d: `M ${topCoords.join(' L ')} L ${botCoords.join(' L ')} Z`,
      });
      for (let i = 0; i < series.length; i++) {
        prevTop[i] = nextTop[i];
      }
    }

    const yTicks = [0, Math.round(maxTotal / 2), maxTotal];
    return { W, H, padL, padR, padT, padB, innerW, innerH, series, maxTotal, yScale, xScale, polygons, yTicks };
  }, [points]);

  if (points.length === 0) {
    return (
      <div className="flex h-52 items-center justify-center text-xs text-slate-400">
        暂无累计流数据，项目创建任务后将自动追踪每日趋势
      </div>
    );
  }

  const activePt = hoverIdx != null && points[hoverIdx] ? points[hoverIdx] : null;

  return (
    <div className="space-y-2">
      <div className="relative">
        <svg
          viewBox={`0 0 ${chart.W} ${chart.H}`}
          className="h-52 w-full select-none"
          role="img"
          aria-label="累计流图"
          onMouseLeave={() => setHoverIdx(null)}
        >
          {/* Horizontal grid lines */}
          {chart.yTicks.map((tick, idx) => {
            const y = chart.yScale(tick);
            return (
              <g key={`yt_${idx}`}>
                <line
                  x1={chart.padL}
                  y1={y}
                  x2={chart.W - chart.padR}
                  y2={y}
                  stroke="#E2E8F0"
                  strokeDasharray={tick === 0 ? undefined : '3 3'}
                />
                <text
                  x={chart.padL - 6}
                  y={y + 3}
                  textAnchor="end"
                  className="fill-slate-400 text-[10px]"
                >
                  {tick}
                </text>
              </g>
            );
          })}

          {/* Stacked area bands */}
          {chart.polygons.map((poly) => (
            <path
              key={poly.key}
              d={poly.d}
              fill={poly.fill}
              fillOpacity={0.82}
              stroke={poly.stroke}
              strokeWidth={0.6}
            />
          ))}

          {/* X-axis labels */}
          {points.map((pt, i) => {
            const step = Math.max(1, Math.ceil(points.length / 6));
            if (i !== 0 && i !== points.length - 1 && i % step !== 0) return null;
            const x = points.length === 1 ? chart.padL + chart.innerW / 2 : chart.xScale(i);
            return (
              <text
                key={`xl_${pt.date}_${i}`}
                x={x}
                y={chart.H - 8}
                textAnchor="middle"
                className="fill-slate-400 text-[10px]"
              >
                {pt.date.slice(5)}
              </text>
            );
          })}

          {/* Hover targets */}
          {points.map((pt, i) => {
            const x = points.length === 1 ? chart.padL + chart.innerW / 2 : chart.xScale(i);
            const sliceW = Math.max(12, chart.innerW / Math.max(1, points.length));
            return (
              <g key={`hv_${pt.date}_${i}`}>
                {hoverIdx === i && (
                  <line
                    x1={x}
                    y1={chart.padT}
                    x2={x}
                    y2={chart.H - chart.padB}
                    stroke="#0F172A"
                    strokeWidth={1}
                    strokeDasharray="2 2"
                  />
                )}
                <rect
                  x={x - sliceW / 2}
                  y={chart.padT}
                  width={sliceW}
                  height={chart.innerH}
                  fill="transparent"
                  onMouseEnter={() => setHoverIdx(i)}
                />
              </g>
            );
          })}
        </svg>

        {activePt && (
          <div className="pointer-events-none absolute top-2 right-3 rounded-lg border border-slate-200 bg-white/95 px-2.5 py-1.5 text-[11px] shadow-md backdrop-blur-xs">
            <div className="font-semibold text-slate-800">{activePt.date}（共 {activePt.total} 项）</div>
            <div className="mt-1 grid grid-cols-2 gap-x-3 gap-y-0.5 text-[10px] text-slate-600">
              <span>已完成: {activePt.done}</span>
              <span>进行中: {activePt.inProgress}</span>
              <span>待验收: {activePt.inReview}</span>
              <span>受阻: {activePt.blocked}</span>
              <span>待开始: {activePt.todo}</span>
              <span>待规划: {activePt.backlog}</span>
            </div>
          </div>
        )}
      </div>

      {/* Legend */}
      <div className="flex flex-wrap items-center gap-3 px-1 text-[11px] text-slate-600">
        {CFD_LAYERS.map((l) => (
          <span key={l.key} className="inline-flex items-center gap-1.5">
            <span className="h-2.5 w-2.5 rounded-xs" style={{ backgroundColor: l.fill }} />
            <span>{l.label}</span>
          </span>
        ))}
      </div>
    </div>
  );
};

// ============================================================================
// 2. Burndown Line Chart — Ideal vs Actual Pure SVG
// ============================================================================

export interface BurndownSvgChartProps {
  points: BurndownPoint[];
  unit: 'tasks' | 'hours';
}

export const BurndownSvgChart: React.FC<BurndownSvgChartProps> = ({ points, unit }) => {
  const [hoverIdx, setHoverIdx] = useState<number | null>(null);

  const chart = useMemo(() => {
    const W = 540;
    const H = 220;
    const padL = 42;
    const padR = 16;
    const padT = 14;
    const padB = 28;
    const innerW = W - padL - padR;
    const innerH = H - padT - padB;

    const getIdeal = (p: BurndownPoint) =>
      unit === 'hours' ? p.idealRemainingHours : p.idealRemainingTasks;
    const getActual = (p: BurndownPoint) =>
      unit === 'hours' ? p.actualRemainingHours : p.actualRemainingTasks;

    const allVals: number[] = [1];
    for (const p of points) {
      allVals.push(getIdeal(p));
      const a = getActual(p);
      if (a != null) allVals.push(a);
    }
    const maxVal = Math.max(...allVals);
    const yScale = (v: number) => padT + innerH - (v / maxVal) * innerH;
    const xScale = (i: number) =>
      points.length <= 1 ? padL : padL + (i / (points.length - 1)) * innerW;

    const idealPath = points
      .map((p, i) => `${i === 0 ? 'M' : 'L'} ${xScale(i).toFixed(1)} ${yScale(getIdeal(p)).toFixed(1)}`)
      .join(' ');

    const actualCoords: Array<{ x: number; y: number; val: number; date: string; idx: number }> = [];
    points.forEach((p, i) => {
      const a = getActual(p);
      if (a != null) {
        actualCoords.push({ x: xScale(i), y: yScale(a), val: a, date: p.date, idx: i });
      }
    });

    const actualPath = actualCoords
      .map((c, idx) => `${idx === 0 ? 'M' : 'L'} ${c.x.toFixed(1)} ${c.y.toFixed(1)}`)
      .join(' ');

    const areaPath =
      actualCoords.length >= 2
        ? `${actualPath} L ${actualCoords[actualCoords.length - 1].x.toFixed(1)} ${(
            padT + innerH
          ).toFixed(1)} L ${actualCoords[0].x.toFixed(1)} ${(padT + innerH).toFixed(1)} Z`
        : '';

    const yTicks = [0, Math.round(maxVal / 2), Math.ceil(maxVal)];
    return {
      W,
      H,
      padL,
      padR,
      padT,
      padB,
      innerW,
      innerH,
      maxVal,
      yScale,
      xScale,
      idealPath,
      actualPath,
      areaPath,
      actualCoords,
      yTicks,
      getIdeal,
      getActual,
    };
  }, [points, unit]);

  if (points.length === 0) {
    return (
      <div className="flex h-52 items-center justify-center text-xs text-slate-400">
        暂无燃尽曲线数据
      </div>
    );
  }

  const active = hoverIdx != null && points[hoverIdx] ? points[hoverIdx] : null;
  const unitLabel = unit === 'hours' ? 'h' : '项';

  return (
    <div className="space-y-2">
      <div className="relative">
        <svg
          viewBox={`0 0 ${chart.W} ${chart.H}`}
          className="h-52 w-full select-none"
          role="img"
          aria-label="任务燃尽图"
          onMouseLeave={() => setHoverIdx(null)}
        >
          <defs>
            <linearGradient id="phg-burndown-grad" x1="0" y1="0" x2="0" y2="1">
              <stop offset="0%" stopColor="#4F46E5" stopOpacity="0.22" />
              <stop offset="100%" stopColor="#4F46E5" stopOpacity="0.02" />
            </linearGradient>
          </defs>

          {chart.yTicks.map((tick, idx) => {
            const y = chart.yScale(tick);
            return (
              <g key={`byt_${idx}`}>
                <line
                  x1={chart.padL}
                  y1={y}
                  x2={chart.W - chart.padR}
                  y2={y}
                  stroke="#E2E8F0"
                  strokeDasharray={tick === 0 ? undefined : '3 3'}
                />
                <text x={chart.padL - 6} y={y + 3} textAnchor="end" className="fill-slate-400 text-[10px]">
                  {tick}
                </text>
              </g>
            );
          })}

          {chart.areaPath && <path d={chart.areaPath} fill="url(#phg-burndown-grad)" />}

          {/* Ideal guideline */}
          {chart.idealPath && (
            <path
              d={chart.idealPath}
              fill="none"
              stroke="#94A3B8"
              strokeWidth={1.6}
              strokeDasharray="5 4"
            />
          )}

          {/* Actual remaining curve */}
          {chart.actualPath && (
            <path
              d={chart.actualPath}
              fill="none"
              stroke="#4F46E5"
              strokeWidth={2.4}
              strokeLinecap="round"
              strokeLinejoin="round"
            />
          )}

          {chart.actualCoords.map((c) => (
            <circle
              key={`dot_${c.idx}`}
              cx={c.x}
              cy={c.y}
              r={hoverIdx === c.idx ? 4.5 : 3}
              fill="#FFFFFF"
              stroke="#4F46E5"
              strokeWidth={2}
            />
          ))}

          {/* X-axis ticks */}
          {points.map((pt, i) => {
            const step = Math.max(1, Math.ceil(points.length / 6));
            if (i !== 0 && i !== points.length - 1 && i % step !== 0) return null;
            return (
              <text
                key={`bxl_${pt.date}_${i}`}
                x={chart.xScale(i)}
                y={chart.H - 8}
                textAnchor="middle"
                className="fill-slate-400 text-[10px]"
              >
                {pt.date.slice(5)}
              </text>
            );
          })}

          {/* Hover hitboxes */}
          {points.map((pt, i) => {
            const x = chart.xScale(i);
            const sliceW = Math.max(12, chart.innerW / Math.max(1, points.length));
            return (
              <g key={`bhv_${pt.date}_${i}`}>
                {hoverIdx === i && (
                  <line
                    x1={x}
                    y1={chart.padT}
                    x2={x}
                    y2={chart.H - chart.padB}
                    stroke="#6366F1"
                    strokeWidth={1}
                    strokeDasharray="2 2"
                  />
                )}
                <rect
                  x={x - sliceW / 2}
                  y={chart.padT}
                  width={sliceW}
                  height={chart.innerH}
                  fill="transparent"
                  onMouseEnter={() => setHoverIdx(i)}
                />
              </g>
            );
          })}
        </svg>

        {active && (
          <div className="pointer-events-none absolute top-2 right-3 rounded-lg border border-slate-200 bg-white/95 px-2.5 py-1.5 text-[11px] shadow-md">
            <div className="font-semibold text-slate-800">{active.date}</div>
            <div className="mt-0.5 text-slate-600">
              计划剩余: <span className="font-semibold">{chart.getIdeal(active)} {unitLabel}</span>
            </div>
            {chart.getActual(active) != null && (
              <div className="text-indigo-700">
                实际剩余: <span className="font-semibold">{chart.getActual(active)} {unitLabel}</span>
              </div>
            )}
          </div>
        )}
      </div>

      <div className="flex items-center gap-4 px-1 text-[11px] text-slate-600">
        <span className="inline-flex items-center gap-1.5">
          <span className="h-0.5 w-4 border-t-2 border-dashed border-slate-400" />
          <span>理想燃尽基线</span>
        </span>
        <span className="inline-flex items-center gap-1.5">
          <span className="h-0.5 w-4 rounded-full bg-indigo-600" />
          <span>实际剩余趋势</span>
        </span>
      </div>
    </div>
  );
};

// ============================================================================
// 3. Milestone Attainment Ring + Breakdown Bars — Pure SVG
// ============================================================================

export interface MilestoneRingSvgChartProps {
  report: MilestoneAttainmentReport;
}

export const MilestoneRingSvgChart: React.FC<MilestoneRingSvgChartProps> = ({ report }) => {
  const segments = useMemo(() => {
    const items = [
      { key: 'on_time', label: '按期达成', count: report.achievedOnTime, color: '#10B981' },
      { key: 'late', label: '延期达成', count: report.achievedLate, color: '#06B6D4' },
      { key: 'upcoming', label: '正常推进', count: report.upcoming, color: '#6366F1' },
      { key: 'at_risk', label: '延期风险', count: report.atRisk, color: '#F59E0B' },
      { key: 'overdue', label: '已逾期', count: report.overdue, color: '#EF4444' },
    ];
    const total = Math.max(1, report.total);
    const radius = 44;
    const circumference = 2 * Math.PI * radius;
    let offset = 0;
    const arcs = items.map((seg) => {
      const ratio = seg.count / total;
      const len = ratio * circumference;
      const arc = { ...seg, len, dashOffset: -offset };
      offset += len;
      return arc;
    });
    return { arcs, radius, circumference };
  }, [report]);

  return (
    <div className="flex flex-wrap items-center gap-6">
      <div className="relative h-32 w-32 shrink-0">
        <svg viewBox="0 0 120 120" className="h-full w-full -rotate-90" role="img" aria-label="里程碑达成率环形图">
          <circle
            cx="60"
            cy="60"
            r={segments.radius}
            fill="none"
            stroke="#F1F5F9"
            strokeWidth="12"
          />
          {report.total > 0 &&
            segments.arcs
              .filter((a) => a.count > 0)
              .map((arc) => (
                <circle
                  key={arc.key}
                  cx="60"
                  cy="60"
                  r={segments.radius}
                  fill="none"
                  stroke={arc.color}
                  strokeWidth="12"
                  strokeDasharray={`${arc.len.toFixed(2)} ${segments.circumference.toFixed(2)}`}
                  strokeDashoffset={arc.dashOffset.toFixed(2)}
                />
              ))}
        </svg>
        <div className="pointer-events-none absolute inset-0 flex flex-col items-center justify-center">
          <span className="text-xl font-extrabold text-slate-900">{report.attainmentRatePct}%</span>
          <span className="text-[10px] font-medium text-slate-500">按期达成率</span>
        </div>
      </div>

      <div className="min-w-44 flex-1 space-y-2">
        {segments.arcs.map((seg) => {
          const pct = report.total > 0 ? Math.round((seg.count / report.total) * 100) : 0;
          return (
            <div key={seg.key} className="space-y-0.5">
              <div className="flex items-center justify-between text-xs">
                <span className="inline-flex items-center gap-1.5 text-slate-700">
                  <span className="h-2 w-2 rounded-full" style={{ backgroundColor: seg.color }} />
                  <span>{seg.label}</span>
                </span>
                <span className="font-semibold text-slate-900">
                  {seg.count} <span className="font-normal text-slate-400">({pct}%)</span>
                </span>
              </div>
              <div className="h-1.5 w-full overflow-hidden rounded-full bg-slate-100">
                <div
                  className="h-full rounded-full transition-all"
                  style={{ width: `${pct}%`, backgroundColor: seg.color }}
                />
              </div>
            </div>
          );
        })}
      </div>
    </div>
  );
};

// ============================================================================
// 4. Compact Horizontal Bar Chart — Timesheet & RAID Distributions (Pure SVG)
// ============================================================================

export interface HorizontalBarItem {
  key: string;
  label: string;
  value: number;
  unit: string;
  color: string;
}

export const MiniBarSvgChart: React.FC<{ items: HorizontalBarItem[]; emptyText: string }> = ({
  items,
  emptyText,
}) => {
  const maxVal = Math.max(1, ...items.map((it) => it.value));
  if (items.length === 0 || items.every((it) => it.value <= 0)) {
    return <div className="py-6 text-center text-xs text-slate-400">{emptyText}</div>;
  }

  return (
    <div className="space-y-2.5">
      {items.map((it) => {
        const pct = Math.max(it.value > 0 ? 4 : 0, Math.round((it.value / maxVal) * 100));
        return (
          <div key={it.key} className="space-y-1">
            <div className="flex items-center justify-between text-xs">
              <span className="truncate font-medium text-slate-700">{it.label}</span>
              <span className="shrink-0 font-semibold text-slate-900">
                {it.value} {it.unit}
              </span>
            </div>
            <svg viewBox="0 0 200 8" className="h-2 w-full" preserveAspectRatio="none">
              <rect x="0" y="0" width="200" height="8" rx="4" fill="#F1F5F9" />
              <rect x="0" y="0" width={pct * 2} height="8" rx="4" fill={it.color} />
            </svg>
          </div>
        );
      })}
    </div>
  );
};
