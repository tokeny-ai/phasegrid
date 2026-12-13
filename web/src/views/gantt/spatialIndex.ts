// Gantt SoA Spatial Index, EdgeSlotRouteCache, Fractional-DPR Crisp Alignment,
// CJK Binary-Search Label Truncation, and 12px Wide Orthogonal Polyline Hit-Tester (D07 §4.1 & §6.1-§6.2)

import type {
  BaselineTaskRange,
  DependencyEntity,
  GanttSpatialIndex,
  TaskEntity,
  VisibleRowMeta,
  ZoomScale,
} from '../../types/domain';

export const GANTT_ROW_HEIGHT = 36;
export const GANTT_HEADER_HEIGHT = 48;
export const GANTT_OVERSCAN_ROWS = 4;

// Vertical layout of one row. Bars, diamonds, summary brackets, dependency anchors, resize grips,
// link ports and hit zones all derive from these, so what is drawn is exactly what is grabbed and
// arrows always meet a bar at its vertical centre.
export const GANTT_BAR_TOP = 7;
export const GANTT_BAR_HEIGHT = 20;
export const GANTT_BAR_CENTER_Y = GANTT_BAR_TOP + GANTT_BAR_HEIGHT / 2;
/** Baseline ghost / actual-progress strips sit under the bar instead of shrinking it. */
export const GANTT_TRACK_TOP = GANTT_BAR_TOP + GANTT_BAR_HEIGHT + 2;
export const GANTT_MILESTONE_RADIUS = 8;
export const GANTT_MIN_BAR_PX = 6;
/** Distance from a bar end to the centre of its dependency link port. */
export const GANTT_PORT_OFFSET = 14;
export const GANTT_PORT_RADIUS = 5;

/** rowFlags bit for a zero-duration leaf drawn as a diamond. */
export const ROW_FLAG_MILESTONE = 16;

export interface GanttBarSpan {
  /** Left and right pixel edges of what is drawn (a diamond spans ±radius around its date). */
  left: number;
  right: number;
  isMilestone: boolean;
}

/** Pixel span of row `r` in canvas coordinates (scroll already applied). */
export function ganttBarSpan(
  spatial: GanttSpatialIndex,
  r: number,
  pxPerHalfDay: number,
  scrollLeft: number
): GanttBarSpan {
  const x1 = spatial.rowStartSlots[r] * pxPerHalfDay - scrollLeft;
  if ((spatial.rowFlags[r] & ROW_FLAG_MILESTONE) !== 0) {
    return { left: x1 - GANTT_MILESTONE_RADIUS, right: x1 + GANTT_MILESTONE_RADIUS, isMilestone: true };
  }
  const w = Math.max(GANTT_MIN_BAR_PX, (spatial.rowEndSlots[r] - spatial.rowStartSlots[r]) * pxPerHalfDay);
  return { left: x1, right: x1 + w, isMilestone: false };
}
export const GANTT_OVERSCAN_SLOTS = 8;

export const ZOOM_PX_PER_HALF_DAY: Record<ZoomScale, number> = {
  day: 20, // 40px per calendar day
  week: 8, // 16px per calendar day
  month: 3.5, // 7px per calendar day
  quarter: 1.5, // 3px per calendar day
};

/** Zoom factor bounds for the continuous horizontal zoom on top of the 4 scale presets. */
export const GANTT_ZOOM_FACTOR_MIN = 0.5;
export const GANTT_ZOOM_FACTOR_MAX = 4;

export function clampGanttZoomFactor(factor: number): number {
  if (!Number.isFinite(factor) || factor <= 0) return 1;
  const clamped = Math.min(GANTT_ZOOM_FACTOR_MAX, Math.max(GANTT_ZOOM_FACTOR_MIN, factor));
  return Math.round(clamped * 100) / 100;
}

/** Effective half-day width: the preset's base width stretched by the user's zoom factor. */
export function ganttPxPerHalfDay(scale: ZoomScale, factor: number): number {
  return ZOOM_PX_PER_HALF_DAY[scale] * clampGanttZoomFactor(factor);
}

/** Presets ordered finest..coarsest, for stepping across preset boundaries while zooming. */
export const GANTT_ZOOM_ORDER: readonly ZoomScale[] = ['day', 'week', 'month', 'quarter'];

/**
 * Maps an absolute half-day width onto a preset plus a factor inside the clamp range, so zooming
 * stays continuous across the 4 presets instead of snapping to the preset's own width.
 */
export function resolveGanttZoom(pxPerHalfDay: number): { scale: ZoomScale; factor: number } {
  const target = Number.isFinite(pxPerHalfDay) && pxPerHalfDay > 0 ? pxPerHalfDay : ZOOM_PX_PER_HALF_DAY.day;
  for (const scale of GANTT_ZOOM_ORDER) {
    const base = ZOOM_PX_PER_HALF_DAY[scale];
    // The finest preset whose own width already reaches the target (so text still has room).
    if (target >= base * GANTT_ZOOM_FACTOR_MIN) {
      return { scale, factor: clampGanttZoomFactor(target / base) };
    }
  }
  const coarsest = GANTT_ZOOM_ORDER[GANTT_ZOOM_ORDER.length - 1];
  return {
    scale: coarsest,
    factor: clampGanttZoomFactor(target / ZOOM_PX_PER_HALF_DAY[coarsest]),
  };
}

/**
 * Physical pixel center snapping across 100% / 125% / 150% / 200% displays:
 * Maps exact CSS coordinate onto (+0.5 physical pixel) center.
 */
export function snapCrisp(cssCoord: number, dpr: number): number {
  const safeDpr = dpr > 0 ? dpr : 1;
  return (Math.round(cssCoord * safeDpr) + 0.5) / safeDpr;
}

const ELLIPSIS_CHAR = '…';
let asciiAdvanceLut: Float32Array | null = null;
let cjkEmAdvance = 12;

export function ensureFontMetricsLut(
  ctx: CanvasRenderingContext2D | null,
  fontSpec = "500 12px Inter, 'PingFang SC', 'Microsoft YaHei', sans-serif"
): void {
  if (asciiAdvanceLut) return;
  asciiAdvanceLut = new Float32Array(95);
  if (ctx && typeof ctx.measureText === 'function') {
    ctx.font = fontSpec;
    for (let code = 32; code <= 126; code++) {
      const w = ctx.measureText(String.fromCharCode(code)).width;
      asciiAdvanceLut[code - 32] = w > 0 ? w : 6.8;
    }
    const em = ctx.measureText('测').width;
    cjkEmAdvance = em > 0 ? em : 12;
  } else {
    // Deterministic metrics fallback for headless unit tests
    for (let code = 32; code <= 126; code++) {
      asciiAdvanceLut[code - 32] = code === 32 ? 3.6 : 6.8;
    }
    cjkEmAdvance = 12;
  }
}

export function estimateCodePointWidth(cp: number): number {
  if (!asciiAdvanceLut) ensureFontMetricsLut(null);
  if (cp >= 32 && cp <= 126) return asciiAdvanceLut![cp - 32];
  if (
    (cp >= 0x2e80 && cp <= 0x9fff) ||
    (cp >= 0xf900 && cp <= 0xfaff) ||
    (cp >= 0xff01 && cp <= 0xff60) ||
    cp >= 0x1f300
  ) {
    return cjkEmAdvance;
  }
  return cjkEmAdvance * 0.65;
}

/**
 * Unicode code-point safe binary search truncation with '…' (zero emoji surrogate-pair corruption)
 */
export function truncateCanvasLabelBinarySearch(text: string, maxWidthPx: number): string {
  if (!text || maxWidthPx <= 4) return '';
  if (!asciiAdvanceLut) ensureFontMetricsLut(null);

  const chars = Array.from(text);
  const n = chars.length;
  const prefixWidths = new Float32Array(n + 1);
  for (let i = 0; i < n; i++) {
    prefixWidths[i + 1] = prefixWidths[i] + estimateCodePointWidth(chars[i].codePointAt(0)!);
  }
  if (prefixWidths[n] <= maxWidthPx) return text;

  const avail = maxWidthPx - cjkEmAdvance;
  if (avail <= 4) return '';

  let lo = 0;
  let hi = n;
  while (lo < hi) {
    const mid = (lo + hi + 1) >> 1;
    if (prefixWidths[mid] <= avail) lo = mid;
    else hi = mid - 1;
  }
  return lo > 0 ? chars.slice(0, lo).join('') + ELLIPSIS_CHAR : '';
}

export function buildGanttSpatialIndex(
  visibleRows: VisibleRowMeta[],
  tasksById: Record<string, TaskEntity>,
  deps: DependencyEntity[],
  activeBaselineTasks: Record<string, BaselineTaskRange> | null,
  localDragPreview: { taskId: string; startSlot: number; endSlot: number } | null,
  pxPerHalfDay: number,
  builtAtRev: number
): GanttSpatialIndex {
  const rowCount = visibleRows.length;
  const rowStartSlots = new Int32Array(rowCount);
  const rowEndSlots = new Int32Array(rowCount);
  const rowFlags = new Uint8Array(rowCount);

  const taskToRow = new Map<string, number>();
  for (let r = 0; r < rowCount; r++) {
    const tId = visibleRows[r].taskId;
    taskToRow.set(tId, r);
    const task = tasksById[tId];
    if (!task) continue;

    let s = task.startSlot;
    let e = task.endSlot;
    if (localDragPreview && localDragPreview.taskId === tId) {
      s = localDragPreview.startSlot;
      e = localDragPreview.endSlot;
    }
    rowStartSlots[r] = s;
    rowEndSlots[r] = e;

    let flags = 0;
    if (task.isSummary) flags |= 1;
    if (task.isCritical) flags |= 2;
    if (activeBaselineTasks && activeBaselineTasks[tId]) flags |= 4;
    if (task.status === 'blocked') flags |= 8;
    if (!task.isSummary && task.durationHalfDays === 0) flags |= ROW_FLAG_MILESTONE;
    rowFlags[r] = flags;
  }

  // Map hidden children inside collapsed summary tasks to their closest visible ancestor row
  const resolveVisibleRow = (taskId: string): number => {
    const direct = taskToRow.get(taskId);
    if (direct !== undefined) return direct;
    let cur = tasksById[taskId];
    let guard = 0;
    while (cur && cur.parentTaskId && guard < 8) {
      const ancRow = taskToRow.get(cur.parentTaskId);
      if (ancRow !== undefined) return ancRow;
      cur = tasksById[cur.parentTaskId];
      guard++;
    }
    return -1;
  };

  const validDeps: Array<{ dep: DependencyEntity; pRow: number; sRow: number }> = [];
  for (let i = 0; i < deps.length; i++) {
    const d = deps[i];
    const pRow = resolveVisibleRow(d.predTaskId);
    const sRow = resolveVisibleRow(d.succTaskId);
    if (pRow < 0 || sRow < 0 || pRow === sRow) continue;
    validDeps.push({ dep: d, pRow, sRow });
  }

  const edgeCount = validDeps.length;
  const visibleEdgeIds: string[] = new Array(edgeCount);
  const edgePredRow = new Int32Array(edgeCount);
  const edgeSuccRow = new Int32Array(edgeCount);
  const edgeMinRow = new Int32Array(edgeCount);
  const edgeMaxRow = new Int32Array(edgeCount);
  const edgeMinSlot = new Int32Array(edgeCount);
  const edgeMaxSlot = new Int32Array(edgeCount);
  const edgeIsCritical = new Uint8Array(edgeCount);
  const edgeSlotWaypoints = new Float32Array(edgeCount * 12);
  const edgeWaypointCounts = new Uint8Array(edgeCount);

  const safePx = Math.max(1, pxPerHalfDay);
  const stubSlots = 12 / safePx;

  for (let i = 0; i < edgeCount; i++) {
    const { dep, pRow, sRow } = validDeps[i];
    visibleEdgeIds[i] = dep.id;
    edgePredRow[i] = pRow;
    edgeSuccRow[i] = sRow;
    edgeMinRow[i] = pRow < sRow ? pRow : sRow;
    edgeMaxRow[i] = pRow > sRow ? pRow : sRow;
    edgeIsCritical[i] = dep.isCriticalEdge ? 1 : 0;

    // Anchor on the drawn shape: the edges of a diamond, or a bar's minimum drawn width.
    const msHalf = GANTT_MILESTONE_RADIUS / safePx;
    const minBar = GANTT_MIN_BAR_PX / safePx;
    const pIsMs = (rowFlags[pRow] & ROW_FLAG_MILESTONE) !== 0;
    const sIsMs = (rowFlags[sRow] & ROW_FLAG_MILESTONE) !== 0;
    const pStart = pIsMs ? rowStartSlots[pRow] - msHalf : rowStartSlots[pRow];
    const pEnd = pIsMs
      ? rowStartSlots[pRow] + msHalf
      : Math.max(rowStartSlots[pRow] + minBar, rowEndSlots[pRow]);
    const sStart = sIsMs ? rowStartSlots[sRow] - msHalf : rowStartSlots[sRow];
    const sEnd = sIsMs
      ? rowStartSlots[sRow] + msHalf
      : Math.max(rowStartSlots[sRow] + minBar, rowEndSlots[sRow]);

    const exitRight = dep.depType === 'FS' || dep.depType === 'FF';
    const enterLeft = dep.depType === 'FS' || dep.depType === 'SS';

    const anchorOutSlot = exitRight ? pEnd : pStart;
    const anchorInSlot = enterLeft ? sStart : sEnd;
    const outDir = exitRight ? 1 : -1;
    const inDir = enterLeft ? -1 : 1;

    const y1 = pRow * GANTT_ROW_HEIGHT + GANTT_BAR_CENTER_Y;
    const y2 = sRow * GANTT_ROW_HEIGHT + GANTT_BAR_CENTER_Y;
    const base = i * 12;

    const xOutStub = anchorOutSlot + outDir * stubSlots;
    const xInStub = anchorInSlot + inDir * stubSlots;

    if (exitRight && enterLeft && xInStub >= xOutStub) {
      // Clean 4-point forward Z-route
      const midSlot = (xOutStub + xInStub) * 0.5;
      edgeWaypointCounts[i] = 4;
      edgeSlotWaypoints[base] = anchorOutSlot;
      edgeSlotWaypoints[base + 1] = y1;
      edgeSlotWaypoints[base + 2] = midSlot;
      edgeSlotWaypoints[base + 3] = y1;
      edgeSlotWaypoints[base + 4] = midSlot;
      edgeSlotWaypoints[base + 5] = y2;
      edgeSlotWaypoints[base + 6] = anchorInSlot;
      edgeSlotWaypoints[base + 7] = y2;

      edgeMinSlot[i] = Math.floor(Math.min(anchorOutSlot, anchorInSlot) - 2);
      edgeMaxSlot[i] = Math.ceil(Math.max(anchorOutSlot, anchorInSlot) + 2);
    } else if (!exitRight && enterLeft) {
      // SS: left-to-left U-bracket
      const leftTurn = Math.min(xOutStub, xInStub);
      edgeWaypointCounts[i] = 4;
      edgeSlotWaypoints[base] = anchorOutSlot;
      edgeSlotWaypoints[base + 1] = y1;
      edgeSlotWaypoints[base + 2] = leftTurn;
      edgeSlotWaypoints[base + 3] = y1;
      edgeSlotWaypoints[base + 4] = leftTurn;
      edgeSlotWaypoints[base + 5] = y2;
      edgeSlotWaypoints[base + 6] = anchorInSlot;
      edgeSlotWaypoints[base + 7] = y2;

      edgeMinSlot[i] = Math.floor(leftTurn - 2);
      edgeMaxSlot[i] = Math.ceil(Math.max(anchorOutSlot, anchorInSlot) + 2);
    } else if (exitRight && !enterLeft) {
      // FF: right-to-right U-bracket
      const rightTurn = Math.max(xOutStub, xInStub);
      edgeWaypointCounts[i] = 4;
      edgeSlotWaypoints[base] = anchorOutSlot;
      edgeSlotWaypoints[base + 1] = y1;
      edgeSlotWaypoints[base + 2] = rightTurn;
      edgeSlotWaypoints[base + 3] = y1;
      edgeSlotWaypoints[base + 4] = rightTurn;
      edgeSlotWaypoints[base + 5] = y2;
      edgeSlotWaypoints[base + 6] = anchorInSlot;
      edgeSlotWaypoints[base + 7] = y2;

      edgeMinSlot[i] = Math.floor(Math.min(anchorOutSlot, anchorInSlot) - 2);
      edgeMaxSlot[i] = Math.ceil(rightTurn + 2);
    } else {
      // 6-point corridor-detour S-route (backward FS or SF) avoiding task bars
      // Run the detour along the row boundary between the two bars, clear of both.
      const corridorY =
        pRow < sRow ? (pRow + 1) * GANTT_ROW_HEIGHT + 1 : pRow * GANTT_ROW_HEIGHT + 1;
      edgeWaypointCounts[i] = 6;
      edgeSlotWaypoints[base] = anchorOutSlot;
      edgeSlotWaypoints[base + 1] = y1;
      edgeSlotWaypoints[base + 2] = xOutStub;
      edgeSlotWaypoints[base + 3] = y1;
      edgeSlotWaypoints[base + 4] = xOutStub;
      edgeSlotWaypoints[base + 5] = corridorY;
      edgeSlotWaypoints[base + 6] = xInStub;
      edgeSlotWaypoints[base + 7] = corridorY;
      edgeSlotWaypoints[base + 8] = xInStub;
      edgeSlotWaypoints[base + 9] = y2;
      edgeSlotWaypoints[base + 10] = anchorInSlot;
      edgeSlotWaypoints[base + 11] = y2;

      edgeMinSlot[i] = Math.floor(Math.min(anchorOutSlot, anchorInSlot, xOutStub, xInStub) - 2);
      edgeMaxSlot[i] = Math.ceil(Math.max(anchorOutSlot, anchorInSlot, xOutStub, xInStub) + 2);
    }
  }

  return {
    builtAtRev,
    visibleRowCount: rowCount,
    rowStartSlots,
    rowEndSlots,
    rowFlags,
    visibleEdgeIds,
    edgePredRow,
    edgeSuccRow,
    edgeMinRow,
    edgeMaxRow,
    edgeMinSlot,
    edgeMaxSlot,
    edgeIsCritical,
    edgeSlotWaypoints,
    edgeWaypointCounts,
  };
}

export interface ViewportCullResult {
  firstRow: number;
  lastRow: number;
  startSlot: number;
  endSlot: number;
  normalEdgeIndices: number[];
  criticalEdgeIndices: number[];
}

export function cullVisibleGanttViewport(
  spatial: GanttSpatialIndex,
  viewport: {
    scrollTop: number;
    scrollLeft: number;
    width: number;
    height: number;
    zoomScale: ZoomScale;
    pxPerHalfDay: number;
  },
  focusedRowIdx = -1
): ViewportCullResult {
  const bodyHeight = Math.max(1, viewport.height - GANTT_HEADER_HEIGHT);
  const firstRow = Math.max(
    0,
    Math.floor(viewport.scrollTop / GANTT_ROW_HEIGHT) - GANTT_OVERSCAN_ROWS
  );
  const lastRow = Math.min(
    Math.max(0, spatial.visibleRowCount - 1),
    Math.ceil((viewport.scrollTop + bodyHeight) / GANTT_ROW_HEIGHT) + GANTT_OVERSCAN_ROWS
  );
  const startSlot = Math.max(
    0,
    Math.floor(viewport.scrollLeft / viewport.pxPerHalfDay) - GANTT_OVERSCAN_SLOTS
  );
  const endSlot =
    Math.ceil((viewport.scrollLeft + viewport.width) / viewport.pxPerHalfDay) +
    GANTT_OVERSCAN_SLOTS;

  const normalEdgeIndices: number[] = [];
  const criticalEdgeIndices: number[] = [];
  const totalEdges = spatial.visibleEdgeIds.length;

  for (let i = 0; i < totalEdges; i++) {
    if (spatial.edgeMaxRow[i] < firstRow || spatial.edgeMinRow[i] > lastRow) continue;
    if (spatial.edgeMaxSlot[i] < startSlot || spatial.edgeMinSlot[i] > endSlot) continue;

    const isCrit = spatial.edgeIsCritical[i] === 1;
    const touchesFocus =
      focusedRowIdx >= 0 &&
      (spatial.edgePredRow[i] === focusedRowIdx || spatial.edgeSuccRow[i] === focusedRowIdx);

    // Macro LOD culling (D07 §6.1.1 & §6.2.1):
    if (viewport.zoomScale === 'quarter' && !isCrit && !touchesFocus) {
      continue;
    }
    if (
      (viewport.zoomScale === 'month' || viewport.zoomScale === 'week') &&
      !isCrit &&
      !touchesFocus &&
      spatial.edgeMaxRow[i] - spatial.edgeMinRow[i] > 12
    ) {
      continue;
    }

    if (isCrit || touchesFocus) criticalEdgeIndices.push(i);
    else normalEdgeIndices.push(i);
  }

  return {
    firstRow,
    lastRow,
    startSlot,
    endSlot,
    normalEdgeIndices,
    criticalEdgeIndices,
  };
}

function distToSegmentSquared(
  px: number,
  py: number,
  x1: number,
  y1: number,
  x2: number,
  y2: number
): number {
  const dx = x2 - x1;
  const dy = y2 - y1;
  const lenSq = dx * dx + dy * dy;
  if (lenSq === 0) return (px - x1) ** 2 + (py - y1) ** 2;
  const t = Math.max(0, Math.min(1, ((px - x1) * dx + (py - y1) * dy) / lenSq));
  return (px - (x1 + t * dx)) ** 2 + (py - (y1 + t * dy)) ** 2;
}

export function hitTestDependencyEdge(
  canvasMouseX: number,
  canvasMouseY: number,
  spatial: GanttSpatialIndex,
  viewport: { scrollTop: number; scrollLeft: number; pxPerHalfDay: number },
  hitRadiusPx = 6.0
): string | null {
  if (canvasMouseY < GANTT_HEADER_HEIGHT) return null;
  const worldX = canvasMouseX + viewport.scrollLeft;
  const worldY = canvasMouseY - GANTT_HEADER_HEIGHT + viewport.scrollTop;
  const targetRow = Math.floor(worldY / GANTT_ROW_HEIGHT);
  const targetSlot = worldX / viewport.pxPerHalfDay;
  const rSq = hitRadiusPx * hitRadiusPx;

  for (let i = spatial.visibleEdgeIds.length - 1; i >= 0; i--) {
    if (
      targetRow < spatial.edgeMinRow[i] - 1 ||
      targetRow > spatial.edgeMaxRow[i] + 1 ||
      targetSlot < spatial.edgeMinSlot[i] - 2 ||
      targetSlot > spatial.edgeMaxSlot[i] + 2
    ) {
      continue;
    }
    const base = i * 12;
    const count = spatial.edgeWaypointCounts[i];
    for (let k = 0; k < count - 1; k++) {
      const x1 = spatial.edgeSlotWaypoints[base + k * 2] * viewport.pxPerHalfDay;
      const y1 = spatial.edgeSlotWaypoints[base + k * 2 + 1];
      const x2 = spatial.edgeSlotWaypoints[base + (k + 1) * 2] * viewport.pxPerHalfDay;
      const y2 = spatial.edgeSlotWaypoints[base + (k + 1) * 2 + 1];
      if (distToSegmentSquared(worldX, worldY, x1, y1, x2, y2) <= rSq) {
        return spatial.visibleEdgeIds[i];
      }
    }
  }
  return null;
}
