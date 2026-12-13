// Dual-Layer Virtualized HTML5 Canvas 2D 60FPS Renderer (BaseCanvas + OverlayCanvas)
// Zero 3rd-party chart libraries; crisp physical pixel alignment across 100%/125%/150%/200% DPR!

import {
  BitsetCalendar,
  dayIdxToCivil,
  formatSlotShort,
} from '../../calendar/bitsetCalendar';
import type {
  AIProposalDTO,
  BaselineTaskRange,
  GanttSpatialIndex,
  MilestoneEntity,
  RemoteDragGhost,
  TaskEntity,
  VisibleRowMeta,
  ZoomScale,
} from '../../types/domain';
import {
  GANTT_BAR_CENTER_Y,
  GANTT_BAR_HEIGHT,
  GANTT_BAR_TOP,
  GANTT_HEADER_HEIGHT,
  GANTT_MILESTONE_RADIUS,
  GANTT_MIN_BAR_PX,
  GANTT_PORT_OFFSET,
  GANTT_PORT_RADIUS,
  GANTT_ROW_HEIGHT,
  GANTT_TRACK_TOP,
  cullVisibleGanttViewport,
  ganttBarSpan,
  ensureFontMetricsLut,
  snapCrisp,
  truncateCanvasLabelBinarySearch,
} from './spatialIndex';

export interface GanttViewportSpec {
  scrollTop: number;
  scrollLeft: number;
  width: number;
  height: number;
  zoomScale: ZoomScale;
  pxPerHalfDay: number;
}

export interface BaseRenderInput {
  calendar: BitsetCalendar;
  visibleRows: VisibleRowMeta[];
  tasksById: Record<string, TaskEntity>;
  milestones: MilestoneEntity[];
  activeBaselineTasks: Record<string, BaselineTaskRange> | null;
  spatial: GanttSpatialIndex;
  viewport: GanttViewportSpec;
  todaySlot: number;
  selectedTaskId: string | null;
  highlightCriticalOnly: boolean;
  showBaselineGhost: boolean;
  isDark?: boolean;
}

export interface OverlayRenderInput {
  visibleRows: VisibleRowMeta[];
  tasksById: Record<string, TaskEntity>;
  spatial: GanttSpatialIndex;
  viewport: GanttViewportSpec;
  canWrite: boolean;
  hoveredTaskId: string | null;
  hoveredEdgeId: string | null;
  selectedTaskId: string | null;
  cycleHighlightIds: string[];
  remotePeerPreviews: Record<number, RemoteDragGhost>;
  activeAIProposal: AIProposalDTO | null;
  /** Task being moved or resized and the date range it would get, shown above the bar. */
  dragHint: { taskId: string; mode: 'move' | 'resize_left' | 'resize_right'; text: string } | null;
  linkingDraft: {
    fromTaskId: string;
    fromX: number;
    fromY: number;
    toX: number;
    toY: number;
    targetTaskId: string | null;
    isValidTarget: boolean;
  } | null;
}

const FONT_LABEL = "500 12px Inter, 'PingFang SC', 'Microsoft YaHei UI', sans-serif";
const FONT_SMALL = "600 10px Inter, 'PingFang SC', 'Microsoft YaHei UI', sans-serif";
const FONT_HEADER = "600 11px Inter, 'PingFang SC', 'Microsoft YaHei UI', sans-serif";
const BAR_RADIUS = 6;

/** Pill-shaped capsule vertically centred on `centerY`; returns its right edge. */
function drawBadge(
  ctx: CanvasRenderingContext2D,
  x: number,
  centerY: number,
  text: string,
  fill: string,
  stroke: string,
  color: string
): number {
  ctx.font = FONT_SMALL;
  const w = ctx.measureText(text).width + 10;
  drawRoundedRectPath(ctx, x, centerY - 7.5, w, 15, 7.5);
  ctx.fillStyle = fill;
  ctx.fill();
  ctx.lineWidth = 1;
  ctx.strokeStyle = stroke;
  ctx.stroke();
  ctx.fillStyle = color;
  ctx.fillText(text, x + 5, centerY + 3.5);
  return x + w;
}

function drawRoundedRectPath(
  ctx: CanvasRenderingContext2D,
  x: number,
  y: number,
  w: number,
  h: number,
  r: number
): void {
  const rad = Math.min(r, w * 0.5, h * 0.5);
  ctx.beginPath();
  ctx.moveTo(x + rad, y);
  ctx.lineTo(x + w - rad, y);
  ctx.quadraticCurveTo(x + w, y, x + w, y + rad);
  ctx.lineTo(x + w, y + h - rad);
  ctx.quadraticCurveTo(x + w, y + h, x + w - rad, y + h);
  ctx.lineTo(x + rad, y + h);
  ctx.quadraticCurveTo(x, y + h, x, y + h - rad);
  ctx.lineTo(x, y + rad);
  ctx.quadraticCurveTo(x, y, x + rad, y);
  ctx.closePath();
}

function drawDiamond(
  ctx: CanvasRenderingContext2D,
  cx: number,
  cy: number,
  radius: number,
  fill: string,
  stroke: string
): void {
  ctx.beginPath();
  ctx.moveTo(cx, cy - radius);
  ctx.lineTo(cx + radius, cy);
  ctx.lineTo(cx, cy + radius);
  ctx.lineTo(cx - radius, cy);
  ctx.closePath();
  ctx.fillStyle = fill;
  ctx.fill();
  ctx.lineWidth = 1.5;
  ctx.strokeStyle = stroke;
  ctx.stroke();
}

function drawSummaryBracketBar(
  ctx: CanvasRenderingContext2D,
  x: number,
  y: number,
  w: number,
  progressPct: number,
  isCritical: boolean,
  isDark: boolean
): void {
  // A slim bracket: it groups children without competing with them for attention.
  const barW = Math.max(8, w);
  const barH = 5;
  const earDrop = 4;
  const mainFill = isCritical
    ? isDark ? '#F87171' : '#B91C1C'
    : isDark ? '#94A3B8' : '#475569';
  const progFill = isCritical ? '#FCA5A5' : '#38BDF8';

  ctx.beginPath();
  ctx.moveTo(x, y + barH + earDrop);
  ctx.lineTo(x, y);
  ctx.lineTo(x + barW, y);
  ctx.lineTo(x + barW, y + barH + earDrop);
  ctx.lineTo(x + barW - 4, y + barH);
  ctx.lineTo(x + 4, y + barH);
  ctx.closePath();
  ctx.fillStyle = mainFill;
  ctx.fill();

  if (progressPct > 0 && barW > 10) {
    const pw = Math.max(2, ((barW - 8) * Math.min(100, progressPct)) / 100);
    ctx.fillStyle = progFill;
    ctx.fillRect(x + 4, y + 1.5, pw, 2);
  }
}

function appendOrthogonalRoundedEdge(
  ctx: CanvasRenderingContext2D,
  waypoints: Float32Array,
  base: number,
  count: number,
  pxPerHalfDay: number
): { tipX: number; tipY: number; prevX: number; prevY: number } {
  const x0 = waypoints[base] * pxPerHalfDay;
  const y0 = waypoints[base + 1];
  ctx.moveTo(x0, y0);

  for (let k = 1; k < count - 1; k++) {
    const xk = waypoints[base + k * 2] * pxPerHalfDay;
    const yk = waypoints[base + k * 2 + 1];
    const xn = waypoints[base + (k + 1) * 2] * pxPerHalfDay;
    const yn = waypoints[base + (k + 1) * 2 + 1];
    ctx.arcTo(xk, yk, xn, yn, 4);
  }

  const tipX = waypoints[base + (count - 1) * 2] * pxPerHalfDay;
  const tipY = waypoints[base + (count - 1) * 2 + 1];
  const prevX = waypoints[base + (count - 2) * 2] * pxPerHalfDay;
  const prevY = waypoints[base + (count - 2) * 2 + 1];
  ctx.lineTo(tipX, tipY);

  return { tipX, tipY, prevX, prevY };
}

function drawArrowhead(
  ctx: CanvasRenderingContext2D,
  tipX: number,
  tipY: number,
  prevX: number,
  prevY: number,
  color: string
): void {
  const angle = Math.atan2(tipY - prevY, tipX - prevX);
  const cos = Math.cos(angle);
  const sin = Math.sin(angle);
  const len = 5.5;
  const halfW = 3.5;
  ctx.beginPath();
  ctx.moveTo(tipX, tipY);
  ctx.lineTo(tipX - len * cos + halfW * sin, tipY - len * sin - halfW * cos);
  ctx.lineTo(tipX - len * cos - halfW * sin, tipY - len * sin + halfW * cos);
  ctx.closePath();
  ctx.fillStyle = color;
  ctx.fill();
}

export function renderBaseGanttLayer(
  canvas: HTMLCanvasElement,
  input: BaseRenderInput
): void {
  const { viewport, spatial, calendar } = input;
  if (viewport.width <= 0 || viewport.height <= 0) return;

  const rawDpr = typeof window !== 'undefined' ? window.devicePixelRatio || 1 : 1.25;
  const dpr = Math.min(rawDpr, 2);
  const crispLineW = 1 / dpr;
  const targetW = Math.round(viewport.width * dpr);
  const targetH = Math.round(viewport.height * dpr);
  if (canvas.width !== targetW || canvas.height !== targetH) {
    canvas.width = targetW;
    canvas.height = targetH;
  }

  const ctx = canvas.getContext('2d');
  if (!ctx) return;
  ensureFontMetricsLut(ctx, FONT_LABEL);

  ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
  ctx.clearRect(0, 0, viewport.width, viewport.height);

  const isDark = Boolean(input.isDark);
  // Dual-theme canvas backdrop
  ctx.fillStyle = isDark ? '#0F1320' : '#FFFFFF';
  ctx.fillRect(0, 0, viewport.width, viewport.height);

  const selectedRowIdx = input.selectedTaskId
    ? input.visibleRows.findIndex((r) => r.taskId === input.selectedTaskId)
    : -1;
  const cull = cullVisibleGanttViewport(spatial, viewport, selectedRowIdx);
  const bodyHeight = Math.max(0, viewport.height - GANTT_HEADER_HEIGHT);

  ctx.save();
  ctx.beginPath();
  ctx.rect(0, GANTT_HEADER_HEIGHT, viewport.width, bodyHeight);
  ctx.clip();

  // 1. Scale-adaptive vertical grid & holiday/weekend shading (anti-Moiré in week/month/quarter)
  const startDay = cull.startSlot >> 1;
  const endDay = cull.endSlot >> 1;

  if (viewport.zoomScale === 'day') {
    const dayW = viewport.pxPerHalfDay * 2;
    ctx.beginPath();
    ctx.strokeStyle = isDark ? 'rgba(148, 163, 184, 0.11)' : 'rgba(226, 232, 240, 0.7)';
    ctx.lineWidth = crispLineW;

    for (let dayIdx = startDay; dayIdx <= endDay; dayIdx++) {
      const rawX = dayIdx * 2 * viewport.pxPerHalfDay - viewport.scrollLeft;
      const cls = calendar.classifyDay(dayIdx);
      if (cls.kind === 'holiday_off') {
        ctx.fillStyle = isDark ? 'rgba(244, 63, 94, 0.09)' : 'rgba(244, 63, 94, 0.055)';
        ctx.fillRect(rawX, GANTT_HEADER_HEIGHT, dayW, bodyHeight);
      } else if (cls.kind === 'weekend_off') {
        ctx.fillStyle = isDark ? 'rgba(148, 163, 184, 0.06)' : 'rgba(148, 163, 184, 0.085)';
        ctx.fillRect(rawX, GANTT_HEADER_HEIGHT, dayW, bodyHeight);
      } else if (cls.kind === 'makeup_work') {
        ctx.fillStyle = isDark ? 'rgba(245, 158, 11, 0.08)' : 'rgba(245, 158, 11, 0.05)';
        ctx.fillRect(rawX, GANTT_HEADER_HEIGHT, dayW, bodyHeight);
      }
      const gx = snapCrisp(rawX, dpr);
      ctx.moveTo(gx, GANTT_HEADER_HEIGHT);
      ctx.lineTo(gx, viewport.height);
    }
    ctx.stroke();
  } else {
    // Week / Month / Quarter macro view: zero daily stripes to eliminate Moiré patterns!
    ctx.beginPath();
    ctx.strokeStyle = isDark ? 'rgba(148, 163, 184, 0.14)' : 'rgba(226, 232, 240, 0.85)';
    ctx.lineWidth = crispLineW;
    for (let dayIdx = startDay; dayIdx <= endDay; dayIdx++) {
      const civil = dayIdxToCivil(dayIdx);
      const isMajorTick =
        viewport.zoomScale === 'week'
          ? civil.weekday === 1
          : viewport.zoomScale === 'month'
          ? civil.day === 1
          : civil.day === 1 && (civil.month === 1 || civil.month === 4 || civil.month === 7 || civil.month === 10);
      if (isMajorTick) {
        const gx = snapCrisp(
          dayIdx * 2 * viewport.pxPerHalfDay - viewport.scrollLeft,
          dpr
        );
        ctx.moveTo(gx, GANTT_HEADER_HEIGHT);
        ctx.lineTo(gx, viewport.height);
      }
    }
    ctx.stroke();
  }

  // 2. Selected row highlight & horizontal crisp grid lines
  if (selectedRowIdx >= cull.firstRow && selectedRowIdx <= cull.lastRow) {
    const selY = GANTT_HEADER_HEIGHT + selectedRowIdx * GANTT_ROW_HEIGHT - viewport.scrollTop;
    ctx.fillStyle = isDark ? 'rgba(124, 108, 255, 0.12)' : 'rgba(37, 99, 235, 0.045)';
    ctx.fillRect(0, selY, viewport.width, GANTT_ROW_HEIGHT);
  }

  ctx.beginPath();
  ctx.strokeStyle = isDark ? 'rgba(148, 163, 184, 0.1)' : 'rgba(226, 232, 240, 0.8)';
  ctx.lineWidth = crispLineW;
  for (let r = cull.firstRow; r <= cull.lastRow; r++) {
    const ly = snapCrisp(
      GANTT_HEADER_HEIGHT + (r + 1) * GANTT_ROW_HEIGHT - viewport.scrollTop,
      dpr
    );
    ctx.moveTo(0, ly);
    ctx.lineTo(viewport.width, ly);
  }
  ctx.stroke();

  // 3. Cached Dependency Edges via Canvas matrix translation (0 Manhattan recomputation!)
  ctx.save();
  ctx.translate(-viewport.scrollLeft, GANTT_HEADER_HEIGHT - viewport.scrollTop);

  if (cull.normalEdgeIndices.length > 0) {
    ctx.globalAlpha = input.highlightCriticalOnly ? 0.16 : 0.85;
    ctx.strokeStyle = isDark ? '#64748B' : '#94A3B8';
    ctx.lineWidth = 1.25;
    ctx.beginPath();
    const tips: Array<{ tipX: number; tipY: number; prevX: number; prevY: number }> = [];
    for (const edgeIdx of cull.normalEdgeIndices) {
      tips.push(
        appendOrthogonalRoundedEdge(
          ctx,
          spatial.edgeSlotWaypoints,
          edgeIdx * 12,
          spatial.edgeWaypointCounts[edgeIdx],
          viewport.pxPerHalfDay
        )
      );
    }
    ctx.stroke();
    for (const t of tips) {
      drawArrowhead(ctx, t.tipX, t.tipY, t.prevX, t.prevY, isDark ? '#64748B' : '#94A3B8');
    }
  }

  if (cull.criticalEdgeIndices.length > 0) {
    ctx.globalAlpha = 1.0;
    ctx.strokeStyle = isDark ? '#F87171' : '#DC2626';
    ctx.lineWidth = 1.65;
    ctx.beginPath();
    const tips: Array<{ tipX: number; tipY: number; prevX: number; prevY: number }> = [];
    for (const edgeIdx of cull.criticalEdgeIndices) {
      tips.push(
        appendOrthogonalRoundedEdge(
          ctx,
          spatial.edgeSlotWaypoints,
          edgeIdx * 12,
          spatial.edgeWaypointCounts[edgeIdx],
          viewport.pxPerHalfDay
        )
      );
    }
    ctx.stroke();
    for (const t of tips) {
      drawArrowhead(ctx, t.tipX, t.tipY, t.prevX, t.prevY, isDark ? '#F87171' : '#DC2626');
    }
  }
  ctx.restore();

  // 4. Task Bars, Summary Brackets, Diamonds & Baseline Ghost-Diff
  const hasBsl = input.showBaselineGhost && input.activeBaselineTasks !== null;

  for (let r = cull.firstRow; r <= cull.lastRow; r++) {
    const rowMeta = input.visibleRows[r];
    if (!rowMeta) continue;
    const task = input.tasksById[rowMeta.taskId];
    if (!task) continue;

    const sSlot = spatial.rowStartSlots[r];
    const eSlot = spatial.rowEndSlots[r];
    const bslEntry = hasBsl ? input.activeBaselineTasks![task.id] : undefined;
    const hasActual = !task.isSummary && task.durationHalfDays > 0 && task.actualStartSlot != null;
    const actualStart = hasActual ? task.actualStartSlot! : sSlot;
    const actualEnd = hasActual
      ? task.actualEndSlot != null
        ? Math.max(actualStart + 1, task.actualEndSlot)
        : Math.max(actualStart + 1, input.todaySlot)
      : eSlot;

    let minSlot = bslEntry ? Math.min(sSlot, bslEntry.startSlot) : sSlot;
    let maxSlot = bslEntry ? Math.max(eSlot, bslEntry.endSlot) : eSlot;
    if (hasActual) {
      minSlot = Math.min(minSlot, actualStart);
      maxSlot = Math.max(maxSlot, actualEnd);
    }
    if (maxSlot < cull.startSlot - 10 || minSlot > cull.endSlot + 10) continue;

    const rowY = GANTT_HEADER_HEIGHT + r * GANTT_ROW_HEIGHT - viewport.scrollTop;
    const centerY = rowY + GANTT_BAR_CENTER_Y;
    const x1 = sSlot * viewport.pxPerHalfDay - viewport.scrollLeft;
    const rawW = (eSlot - sSlot) * viewport.pxPerHalfDay;
    const isCrit = task.isCritical;

    ctx.save();
    if (input.highlightCriticalOnly && !isCrit) {
      ctx.globalAlpha = 0.22;
    }

    if (task.isSummary) {
      const sumW = Math.max(10, rawW);
      drawSummaryBracketBar(ctx, x1, centerY - 4, sumW, task.progressPct, isCrit, isDark);
      ctx.font = FONT_SMALL;
      ctx.fillStyle = isCrit
        ? isDark ? '#FCA5A5' : '#991B1B'
        : isDark ? '#CBD5E1' : '#334155';
      ctx.fillText(
        `${truncateCanvasLabelBinarySearch(task.title, 180)} · ${task.progressPct}%`,
        x1 + sumW + 8,
        centerY + 3.5
      );
    } else if (task.durationHalfDays === 0) {
      // Zero-duration milestone / checkpoint: the diamond is centred on its date.
      const isDone = task.status === 'done';
      drawDiamond(
        ctx,
        x1,
        centerY,
        GANTT_MILESTONE_RADIUS - 1,
        isDone ? '#10B981' : isCrit ? '#F59E0B' : '#3B82F6',
        isDone ? '#047857' : isCrit ? '#B45309' : '#1D4ED8'
      );
      ctx.font = FONT_LABEL;
      ctx.fillStyle = isDark ? '#F1F5F9' : '#0F172A';
      ctx.fillText(
        truncateCanvasLabelBinarySearch(task.title, 220),
        x1 + GANTT_MILESTONE_RADIUS + 6,
        centerY + 4
      );
    } else {
      // The bar keeps one size and position in every mode; baseline and actual strips go below it.
      const barW = Math.max(GANTT_MIN_BAR_PX, rawW);
      const barY = rowY + GANTT_BAR_TOP;
      const barH = GANTT_BAR_HEIGHT;

      let trackBg = isDark ? '#1E2448' : '#EEF2FF';
      let progFill = isDark ? '#818CF8' : '#6366F1';
      let borderCol = isDark ? '#6366F1' : '#818CF8';
      if (task.status === 'done') {
        trackBg = isDark ? '#113027' : '#ECFDF5';
        progFill = '#10B981';
        borderCol = isDark ? '#10B981' : '#34D399';
      } else if (task.status === 'blocked') {
        trackBg = isDark ? '#352611' : '#FFFBEB';
        progFill = '#F59E0B';
        borderCol = isDark ? '#F59E0B' : '#FBBF24';
      } else if (isCrit) {
        trackBg = isDark ? '#3A1922' : '#FEF2F2';
        progFill = '#EF4444';
        borderCol = isDark ? '#F87171' : '#F87171';
      }

      drawRoundedRectPath(ctx, x1, barY, barW, barH, BAR_RADIUS);
      ctx.fillStyle = trackBg;
      ctx.fill();

      if (task.progressPct > 0) {
        ctx.save();
        drawRoundedRectPath(ctx, x1, barY, barW, barH, BAR_RADIUS);
        ctx.clip();
        ctx.fillStyle = progFill;
        ctx.globalAlpha = ctx.globalAlpha * 0.28;
        ctx.fillRect(x1, barY, (barW * Math.min(100, task.progressPct)) / 100, barH);
        ctx.restore();
      }

      drawRoundedRectPath(ctx, x1 + 0.5, barY + 0.5, barW - 1, barH - 1, BAR_RADIUS);
      ctx.lineWidth = 1;
      ctx.strokeStyle = borderCol;
      ctx.stroke();

      // Critical path: a solid accent on the left edge, clipped to the rounded bar.
      if (isCrit && barW >= 10) {
        ctx.save();
        drawRoundedRectPath(ctx, x1, barY, barW, barH, BAR_RADIUS);
        ctx.clip();
        ctx.fillStyle = '#DC2626';
        ctx.fillRect(x1, barY, 3, barH);
        ctx.restore();
      }

      // Label inside a wide bar, otherwise right of it; badges follow whatever is drawn last.
      ctx.font = FONT_LABEL;
      const textY = centerY + 4;
      let contentRight = x1 + barW;
      if (barW >= 68) {
        const truncated = truncateCanvasLabelBinarySearch(task.title, barW - (isCrit ? 16 : 14));
        if (truncated) {
          ctx.fillStyle = isDark ? '#F8FAFC' : '#0F172A';
          ctx.fillText(truncated, x1 + (isCrit ? 10 : 8), textY);
        }
      } else {
        const outside = truncateCanvasLabelBinarySearch(task.title, 180);
        ctx.fillStyle = isDark ? '#CBD5E1' : '#334155';
        ctx.fillText(outside, x1 + barW + 8, textY);
        contentRight = x1 + barW + 8 + ctx.measureText(outside).width;
      }

      const trackCount = (bslEntry ? 1 : 0) + (hasActual ? 1 : 0);
      const trackH = trackCount === 2 ? 3 : 4;
      let trackY = rowY + GANTT_TRACK_TOP;

      // Baseline ghost strip + '+Xd' slippage capsule
      if (bslEntry) {
        const bx1 = bslEntry.startSlot * viewport.pxPerHalfDay - viewport.scrollLeft;
        const bw = Math.max(4, (bslEntry.endSlot - bslEntry.startSlot) * viewport.pxPerHalfDay);
        drawRoundedRectPath(ctx, bx1, trackY, bw, trackH, trackH / 2);
        ctx.fillStyle = 'rgba(100, 116, 139, 0.38)';
        ctx.fill();
        trackY += trackH + 1;

        const slipHalfDays = eSlot - bslEntry.endSlot;
        if (slipHalfDays > 0) {
          const slipText = `+${(slipHalfDays / 2).toFixed(slipHalfDays % 2 === 0 ? 0 : 1)}d`;
          contentRight = drawBadge(
            ctx,
            Math.max(contentRight, bx1 + bw) + 6,
            centerY,
            slipText,
            isDark ? 'rgba(244,63,94,0.22)' : '#FFF1F2',
            isDark ? 'rgba(251,113,133,0.45)' : '#FECDD3',
            isDark ? '#FDA4AF' : '#E11D48'
          );
        }
      }

      // Actual start / finish strip (D09 §4.3)
      if (hasActual) {
        const ax1 = actualStart * viewport.pxPerHalfDay - viewport.scrollLeft;
        const aw = Math.max(4, (actualEnd - actualStart) * viewport.pxPerHalfDay);
        const isDelayed =
          (task.actualEndSlot != null && task.actualEndSlot > eSlot) ||
          (task.actualEndSlot == null && task.status !== 'done' && input.todaySlot > eSlot);
        const isFinishedOnTime = task.actualEndSlot != null && task.actualEndSlot <= eSlot;
        drawRoundedRectPath(ctx, ax1, trackY, aw, trackH, trackH / 2);
        ctx.fillStyle = isDelayed ? '#E11D48' : isFinishedOnTime ? '#10B981' : '#2563EB';
        ctx.fill();

        if (!bslEntry && task.actualEndSlot != null && task.actualEndSlot !== eSlot) {
          const diffHD =
            task.actualEndSlot > eSlot
              ? calendar.workingSlotsBetween(eSlot, task.actualEndSlot)
              : -calendar.workingSlotsBetween(task.actualEndSlot, eSlot);
          if (diffHD !== 0) {
            const absDays = Math.abs(diffHD) / 2;
            const daysText = Number.isInteger(absDays) ? String(absDays) : absDays.toFixed(1);
            const varText = diffHD > 0 ? `实+${daysText}d` : `提前${daysText}d`;
            drawBadge(
              ctx,
              Math.max(contentRight, ax1 + aw) + 6,
              centerY,
              varText,
              diffHD > 0
                ? isDark ? 'rgba(244,63,94,0.22)' : '#FFF1F2'
                : isDark ? 'rgba(16,185,129,0.22)' : '#ECFDF5',
              diffHD > 0
                ? isDark ? 'rgba(251,113,133,0.45)' : '#FECDD3'
                : isDark ? 'rgba(52,211,153,0.45)' : '#A7F3D0',
              diffHD > 0
                ? isDark ? '#FDA4AF' : '#E11D48'
                : isDark ? '#6EE7B7' : '#047857'
            );
          }
        }
      }
    }
    ctx.restore();
  }

  // 5. Today Vertical Line
  const todayX = snapCrisp(
    input.todaySlot * viewport.pxPerHalfDay - viewport.scrollLeft,
    dpr
  );
  if (todayX >= -20 && todayX <= viewport.width + 20) {
    ctx.save();
    ctx.strokeStyle = '#DC2626';
    ctx.lineWidth = 1.5;
    ctx.setLineDash([4, 3]);
    ctx.beginPath();
    ctx.moveTo(todayX, GANTT_HEADER_HEIGHT);
    ctx.lineTo(todayX, viewport.height);
    ctx.stroke();
    ctx.restore();
  }

  ctx.restore(); // End body clip

  // 6. Crisp 48px Dual-Tier Timeline Header + Statutory Holiday '休'/'班' Badges + Milestone Diamonds
  drawTimelineHeader(ctx, calendar, input.milestones, input.todaySlot, viewport, dpr, isDark);
}

function drawTimelineHeader(
  ctx: CanvasRenderingContext2D,
  calendar: BitsetCalendar,
  milestones: MilestoneEntity[],
  todaySlot: number,
  viewport: GanttViewportSpec,
  dpr: number,
  isDark: boolean
): void {
  ctx.fillStyle = isDark ? '#141929' : '#F8FAFC';
  ctx.fillRect(0, 0, viewport.width, GANTT_HEADER_HEIGHT);

  const midLineY = snapCrisp(24, dpr);
  const bottomLineY = snapCrisp(GANTT_HEADER_HEIGHT - 0.5, dpr);

  ctx.strokeStyle = isDark ? 'rgba(148, 163, 184, 0.16)' : '#E2E8F0';
  ctx.lineWidth = 1 / dpr;
  ctx.beginPath();
  ctx.moveTo(0, midLineY);
  ctx.lineTo(viewport.width, midLineY);
  ctx.moveTo(0, bottomLineY);
  ctx.lineTo(viewport.width, bottomLineY);
  ctx.stroke();

  const startDay = Math.max(0, Math.floor(viewport.scrollLeft / (viewport.pxPerHalfDay * 2)) - 2);
  const endDay =
    Math.ceil((viewport.scrollLeft + viewport.width) / (viewport.pxPerHalfDay * 2)) + 2;

  let lastTopGroupKey = '';
  let lastTopLabelRightX = -999;

  for (let dayIdx = startDay; dayIdx <= endDay; dayIdx++) {
    const x = dayIdx * 2 * viewport.pxPerHalfDay - viewport.scrollLeft;
    const dayW = viewport.pxPerHalfDay * 2;
    const civil = dayIdxToCivil(dayIdx);

    // Top row: Year-Month or Year (with non-overlap guard when previous month sticks to left edge)
    const groupKey =
      viewport.zoomScale === 'quarter'
        ? `${civil.year}年`
        : `${civil.year}年${String(civil.month).padStart(2, '0')}月`;
    if (groupKey !== lastTopGroupKey && x >= -120) {
      const drawX = Math.max(8, x + 6);
      if (drawX >= lastTopLabelRightX + 12) {
        lastTopGroupKey = groupKey;
        ctx.font = FONT_HEADER;
        ctx.fillStyle = isDark ? '#E2E8F0' : '#0F172A';
        ctx.fillText(groupKey, drawX, 16);
        lastTopLabelRightX = drawX + 68;
      }
    }

    // Bottom row by zoom scale
    if (viewport.zoomScale === 'day') {
      const cls = calendar.classifyDay(dayIdx);
      ctx.font = FONT_SMALL;
      ctx.fillStyle =
        cls.kind === 'holiday_off'
          ? isDark ? '#FDA4AF' : '#E11D48'
          : cls.kind === 'weekend_off'
          ? isDark ? '#64748B' : '#94A3B8'
          : isDark ? '#CBD5E1' : '#334155';
      ctx.fillText(`${String(civil.day).padStart(2, '0')} ${cls.weekdayCn}`, x + 4, 39);

      // Statutory '休' or makeup '班' crisp micro-badge!
      if (cls.kind === 'holiday_off' || cls.kind === 'makeup_work') {
        const isOff = cls.kind === 'holiday_off';
        const bx = x + dayW - 14;
        const by = 28;
        drawRoundedRectPath(ctx, bx, by, 12, 12, 3);
        ctx.fillStyle = isOff
          ? isDark ? 'rgba(244,63,94,0.28)' : '#FFE4E6'
          : isDark ? 'rgba(245,158,11,0.28)' : '#FEF3C7';
        ctx.fill();
        ctx.font = "700 9px 'PingFang SC', 'Microsoft YaHei UI', sans-serif";
        ctx.fillStyle = isOff
          ? isDark ? '#FDA4AF' : '#BE123C'
          : isDark ? '#FCD34D' : '#B45309';
        ctx.fillText(isOff ? '休' : '班', bx + 1.5, by + 9.5);
      }
    } else if (viewport.zoomScale === 'week' && civil.weekday === 1) {
      ctx.font = FONT_SMALL;
      ctx.fillStyle = isDark ? '#94A3B8' : '#475569';
      ctx.fillText(`${String(civil.month).padStart(2, '0')}/${String(civil.day).padStart(2, '0')} 周一`, x + 4, 39);
    } else if (viewport.zoomScale === 'month' && civil.day === 1) {
      ctx.font = FONT_SMALL;
      ctx.fillStyle = isDark ? '#94A3B8' : '#475569';
      ctx.fillText(`${civil.month}月`, x + 4, 39);
    } else if (
      viewport.zoomScale === 'quarter' &&
      civil.day === 1 &&
      (civil.month === 1 || civil.month === 4 || civil.month === 7 || civil.month === 10)
    ) {
      ctx.font = FONT_SMALL;
      ctx.fillStyle = isDark ? '#94A3B8' : '#475569';
      ctx.fillText(`Q${Math.floor((civil.month - 1) / 3) + 1}`, x + 4, 39);
    }
  }

  // Render Milestone Diamond Markers along header bottom edge!
  for (const m of milestones) {
    const mx = m.predictedSlot * viewport.pxPerHalfDay - viewport.scrollLeft;
    if (mx < -20 || mx > viewport.width + 20) continue;
    const fill =
      m.status === 'achieved'
        ? '#10B981'
        : m.status === 'overdue'
        ? '#EF4444'
        : '#F59E0B';
    const stroke =
      m.status === 'achieved'
        ? '#047857'
        : m.status === 'overdue'
        ? '#B91C1C'
        : '#B45309';
    // On the header's middle rule, between the month row and the day labels.
    drawDiamond(ctx, mx, 24, 4.5, fill, stroke);
  }

  // Today Pill on header
  const todayX = todaySlot * viewport.pxPerHalfDay - viewport.scrollLeft;
  if (todayX >= 0 && todayX <= viewport.width) {
    drawRoundedRectPath(ctx, todayX - 16, 4, 32, 16, 8);
    ctx.fillStyle = '#DC2626';
    ctx.fill();
    ctx.font = FONT_SMALL;
    ctx.fillStyle = '#FFFFFF';
    ctx.fillText('今天', todayX - 10, 15.5);
  }
}

export function renderOverlayGanttLayer(
  canvas: HTMLCanvasElement,
  input: OverlayRenderInput
): void {
  const { viewport, spatial } = input;
  if (viewport.width <= 0 || viewport.height <= 0) return;

  const rawDpr = typeof window !== 'undefined' ? window.devicePixelRatio || 1 : 1.25;
  const dpr = Math.min(rawDpr, 2);
  const targetW = Math.round(viewport.width * dpr);
  const targetH = Math.round(viewport.height * dpr);
  if (canvas.width !== targetW || canvas.height !== targetH) {
    canvas.width = targetW;
    canvas.height = targetH;
  }

  const ctx = canvas.getContext('2d');
  if (!ctx) return;
  ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
  ctx.clearRect(0, 0, viewport.width, viewport.height);

  const taskToRow = new Map<string, number>();
  for (let i = 0; i < input.visibleRows.length; i++) {
    taskToRow.set(input.visibleRows[i].taskId, i);
  }

  ctx.save();
  ctx.beginPath();
  ctx.rect(0, GANTT_HEADER_HEIGHT, viewport.width, Math.max(0, viewport.height - GANTT_HEADER_HEIGHT));
  ctx.clip();

  // 1. Highlight hovered dependency polyline
  if (input.hoveredEdgeId) {
    const eIdx = spatial.visibleEdgeIds.indexOf(input.hoveredEdgeId);
    if (eIdx >= 0) {
      ctx.save();
      ctx.translate(-viewport.scrollLeft, GANTT_HEADER_HEIGHT - viewport.scrollTop);
      ctx.strokeStyle = '#4F46E5';
      ctx.lineWidth = 2.6;
      ctx.beginPath();
      const tip = appendOrthogonalRoundedEdge(
        ctx,
        spatial.edgeSlotWaypoints,
        eIdx * 12,
        spatial.edgeWaypointCounts[eIdx],
        viewport.pxPerHalfDay
      );
      ctx.stroke();
      drawArrowhead(ctx, tip.tipX, tip.tipY, tip.prevX, tip.prevY, '#4F46E5');
      ctx.restore();
    }
  }

  // 2. Cycle-detected red pulse border (PHG_CPM_CYCLE_DETECTED)
  for (const cid of input.cycleHighlightIds) {
    const r = taskToRow.get(cid);
    if (r === undefined) continue;
    const span = ganttBarSpan(spatial, r, viewport.pxPerHalfDay, viewport.scrollLeft);
    const ry = GANTT_HEADER_HEIGHT + r * GANTT_ROW_HEIGHT - viewport.scrollTop + GANTT_BAR_TOP;
    drawRoundedRectPath(ctx, span.left - 3, ry - 3, span.right - span.left + 6, GANTT_BAR_HEIGHT + 6, 8);
    ctx.lineWidth = 2.5;
    ctx.strokeStyle = '#EF4444';
    ctx.stroke();
  }

  // 3. Hover / drag affordances: outline, a grip at each end, and a link port beyond each end.
  const activeTaskId = input.dragHint?.taskId ?? input.hoveredTaskId;
  if (activeTaskId && input.canWrite) {
    const r = taskToRow.get(activeTaskId);
    const task = input.tasksById[activeTaskId];
    if (r !== undefined && task) {
      const span = ganttBarSpan(spatial, r, viewport.pxPerHalfDay, viewport.scrollLeft);
      const rowY = GANTT_HEADER_HEIGHT + r * GANTT_ROW_HEIGHT - viewport.scrollTop;
      const cy = rowY + GANTT_BAR_CENTER_Y;
      const resizable = !task.isSummary && !span.isMilestone;

      if (!task.isSummary && !span.isMilestone) {
        drawRoundedRectPath(ctx, span.left - 1.5, rowY + GANTT_BAR_TOP - 1.5, span.right - span.left + 3, GANTT_BAR_HEIGHT + 3, 7);
        ctx.lineWidth = 1.5;
        ctx.strokeStyle = 'rgba(79, 70, 229, 0.55)';
        ctx.stroke();
      }

      if (resizable) {
        const active = input.dragHint?.mode;
        for (const [gx, side] of [
          [span.left, 'resize_left'],
          [span.right, 'resize_right'],
        ] as const) {
          drawRoundedRectPath(ctx, gx - 3.5, cy - 9, 7, 18, 3.5);
          ctx.fillStyle = active === side ? '#4F46E5' : '#FFFFFF';
          ctx.fill();
          ctx.lineWidth = 1.25;
          ctx.strokeStyle = '#4F46E5';
          ctx.stroke();
          ctx.fillStyle = active === side ? '#FFFFFF' : '#818CF8';
          ctx.fillRect(gx - 1.25, cy - 4, 1, 8);
          ctx.fillRect(gx + 0.25, cy - 4, 1, 8);
        }
      }

      if (!input.dragHint) {
        for (const px of [span.left - GANTT_PORT_OFFSET, span.right + GANTT_PORT_OFFSET]) {
          ctx.beginPath();
          ctx.arc(px, cy, GANTT_PORT_RADIUS - 0.5, 0, Math.PI * 2);
          ctx.fillStyle = '#FFFFFF';
          ctx.fill();
          ctx.lineWidth = 1.5;
          ctx.strokeStyle = '#4F46E5';
          ctx.stroke();
          ctx.beginPath();
          ctx.arc(px, cy, 1.75, 0, Math.PI * 2);
          ctx.fillStyle = '#4F46E5';
          ctx.fill();
        }
      }

      // Live date read-out while dragging, above the bar.
      if (input.dragHint) {
        ctx.font = FONT_SMALL;
        const text = input.dragHint.text;
        const w = ctx.measureText(text).width + 14;
        const bx = Math.max(4, Math.min(viewport.width - w - 4, (span.left + span.right) / 2 - w / 2));
        const by = Math.max(GANTT_HEADER_HEIGHT + 2, rowY + GANTT_BAR_TOP - 24);
        drawRoundedRectPath(ctx, bx, by, w, 19, 6);
        ctx.fillStyle = '#1E293B';
        ctx.fill();
        ctx.fillStyle = '#FFFFFF';
        ctx.fillText(text, bx + 7, by + 13);
      }
    }
  }

  // 4. Remote Teammate Transient Drag Ghosts
  for (const ghost of Object.values(input.remotePeerPreviews)) {
    const r = taskToRow.get(ghost.taskId);
    if (r === undefined) continue;
    const gx = ghost.startSlot * viewport.pxPerHalfDay - viewport.scrollLeft;
    const gw = Math.max(12, (ghost.endSlot - ghost.startSlot) * viewport.pxPerHalfDay);
    const gy = GANTT_HEADER_HEIGHT + r * GANTT_ROW_HEIGHT - viewport.scrollTop + GANTT_BAR_TOP;

    ctx.save();
    drawRoundedRectPath(ctx, gx, gy, gw, GANTT_BAR_HEIGHT, BAR_RADIUS);
    ctx.fillStyle = 'rgba(124, 58, 237, 0.14)';
    ctx.fill();
    ctx.setLineDash([4, 3]);
    ctx.lineWidth = 1.75;
    ctx.strokeStyle = ghost.color || '#7C3AED';
    ctx.stroke();
    ctx.setLineDash([]);

    const tag = `${ghost.displayName} → ${formatSlotShort(ghost.startSlot, false)}`;
    ctx.font = FONT_SMALL;
    const tw = ctx.measureText(tag).width + 10;
    drawRoundedRectPath(ctx, gx, Math.max(GANTT_HEADER_HEIGHT + 2, gy - 17), tw, 15, 4);
    ctx.fillStyle = ghost.color || '#7C3AED';
    ctx.fill();
    ctx.fillStyle = '#FFFFFF';
    ctx.fillText(tag, gx + 5, Math.max(GANTT_HEADER_HEIGHT + 13, gy - 6));
    ctx.restore();
  }

  // 5. AI Proposal Dashed Preview Overlay Bars (appended cleanly below existing rows)
  if (input.activeAIProposal && input.activeAIProposal.status === 'pending') {
    const previewList = input.activeAIProposal.dryRunDiff.previewTasks;
    const baseRow = input.visibleRows.length;
    previewList.forEach((pt, idx) => {
      const px = pt.projectedStartSlot * viewport.pxPerHalfDay - viewport.scrollLeft;
      const pw = Math.max(
        16,
        (pt.projectedEndSlot - pt.projectedStartSlot) * viewport.pxPerHalfDay
      );
      const py =
        GANTT_HEADER_HEIGHT +
        (baseRow + idx) * GANTT_ROW_HEIGHT -
        viewport.scrollTop +
        GANTT_BAR_TOP;
      if (py < GANTT_HEADER_HEIGHT - 20 || py > viewport.height) return;

      ctx.save();
      drawRoundedRectPath(ctx, px, py, pw, GANTT_BAR_HEIGHT, BAR_RADIUS);
      ctx.fillStyle = 'rgba(79, 70, 229, 0.12)';
      ctx.fill();
      ctx.setLineDash([5, 3]);
      ctx.lineWidth = 1.5;
      ctx.strokeStyle = '#4F46E5';
      ctx.stroke();
      ctx.setLineDash([]);
      ctx.font = FONT_SMALL;
      ctx.fillStyle = '#3730A3';
      ctx.fillText(
        `[排期预览] ${truncateCanvasLabelBinarySearch(pt.title, 150)}`,
        px + 6,
        py + GANTT_BAR_HEIGHT / 2 + 3.5
      );
      ctx.restore();
    });
  }

  // 6. Active Dependency Linking Rubber-Band Orthogonal Preview Line
  if (input.linkingDraft) {
    const { fromX, fromY, toX, toY, isValidTarget, targetTaskId } = input.linkingDraft;
    ctx.save();
    const color = !targetTaskId ? '#4F46E5' : isValidTarget ? '#059669' : '#DC2626';
    ctx.strokeStyle = color;
    ctx.lineWidth = 2;
    ctx.setLineDash([5, 3]);
    const midX = (fromX + toX) * 0.5;
    ctx.beginPath();
    ctx.moveTo(fromX, fromY);
    ctx.lineTo(midX, fromY);
    ctx.lineTo(midX, toY);
    ctx.lineTo(toX, toY);
    ctx.stroke();
    ctx.setLineDash([]);
    drawArrowhead(ctx, toX, toY, midX, toY, color);

    if (targetTaskId) {
      const r = taskToRow.get(targetTaskId);
      if (r !== undefined) {
        const span = ganttBarSpan(spatial, r, viewport.pxPerHalfDay, viewport.scrollLeft);
        const ty = GANTT_HEADER_HEIGHT + r * GANTT_ROW_HEIGHT - viewport.scrollTop + GANTT_BAR_TOP - 3;
        drawRoundedRectPath(ctx, span.left - 3, ty, span.right - span.left + 6, GANTT_BAR_HEIGHT + 6, 8);
        ctx.lineWidth = 2;
        ctx.strokeStyle = color;
        ctx.stroke();
      }
    }
    ctx.restore();
  }

  ctx.restore();
}
