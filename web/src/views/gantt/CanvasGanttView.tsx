import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  Calendar,
  CalendarPlus,
  CalendarRange,
  CalendarX,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  Crosshair,
  Edit3,
  GitBranch,
  LocateFixed,
  Maximize2,
  OctagonAlert,
  PanelLeftOpen,
  Plus,
  Scissors,
  Sparkles,
  Trash2,
  Undo2,
  X,
  ZoomIn,
  ZoomOut,
} from 'lucide-react';
import { formatEndSlotInclusive, formatSlotShort } from '../../calendar/bitsetCalendar';
import { BlockedReasonModal } from '../../overlays/EnterpriseWorkflowModals';
import { hasOpenModalLayer, useEscapeLayer } from '../../shared/escapeStack';
import { buildDayCalendarActions, type DayCalendarAction } from '../../modules/calendar/model';
import {
  TRANSIENT_OP_MOVE,
  TRANSIENT_OP_RESIZE_LEFT,
  TRANSIENT_OP_RESIZE_RIGHT,
} from '../../store/binaryFrame';
import { projectStore, useProjectStore } from '../../store/projectStore';
import {
  ALLOWED_TASK_TRANSITIONS,
  type DepType,
  type TaskEntity,
  type ZoomScale,
} from '../../types/domain';
import { renderBaseGanttLayer, renderOverlayGanttLayer } from './ganttRenderer';
import { usePhaseGridTheme } from '../../shared/theme';
import {
  GANTT_BAR_CENTER_Y,
  GANTT_BAR_HEIGHT,
  GANTT_BAR_TOP,
  GANTT_HEADER_HEIGHT,
  GANTT_PORT_OFFSET,
  GANTT_PORT_RADIUS,
  GANTT_ROW_HEIGHT,
  GANTT_ZOOM_FACTOR_MAX,
  GANTT_ZOOM_FACTOR_MIN,
  ZOOM_PX_PER_HALF_DAY,
  ganttPxPerHalfDay,
  resolveGanttZoom,
  ganttBarSpan,
  hitTestDependencyEdge,
} from './spatialIndex';

interface ContextMenuState {
  kind: 'task' | 'edge' | 'blank';
  x: number;
  y: number;
  taskId?: string;
  edgeId?: string;
  clickedSlot?: number;
  /** Unsnapped half-day slot under the cursor; calendar actions target this day, even when it is off. */
  daySlot?: number;
}

interface CanvasGanttViewProps {
  treeWidth: number;
  treeCompact: boolean;
  onRequestExpandTree?: () => void;
  readOnlyPortal?: boolean;
}

const ZOOM_OPTIONS: Array<{ value: ZoomScale; label: string }> = [
  { value: 'day', label: '日' },
  { value: 'week', label: '周' },
  { value: 'month', label: '月' },
  { value: 'quarter', label: '季' },
];

export const CanvasGanttView: React.FC<CanvasGanttViewProps> = ({
  treeWidth,
  treeCompact,
  onRequestExpandTree,
  readOnlyPortal = false,
}) => {
  const visibleRows = useProjectStore((s) => s.visibleFlatRows);
  const tasksById = useProjectStore((s) => s.tasksById);
  const depsById = useProjectStore((s) => s.depsById);
  const milestones = useProjectStore((s) => s.milestones);
  const baselines = useProjectStore((s) => s.baselines);
  const projectMeta = useProjectStore((s) => s.projectMeta);
  const calendar = useProjectStore((s) => s.calendar);
  const spatial = useProjectStore((s) => s.spatialIndex);
  const todaySlot = useProjectStore((s) => s.todaySlot);
  const zoomScale = useProjectStore((s) => s.zoomScale);
  const highlightCriticalOnly = useProjectStore((s) => s.highlightCriticalOnly);
  const showBaselineGhost = useProjectStore((s) => s.showBaselineGhost);
  const selectedTaskId = useProjectStore((s) => s.selectedTaskId);
  const cycleHighlightIds = useProjectStore((s) => s.cycleHighlightIds);
  const remotePeerPreviews = useProjectStore((s) => s.remotePeerPreviews);
  const activeAIProposal = useProjectStore((s) => s.activeAIProposal);
  const storeCanWrite = useProjectStore((s) => s.canWrite);
  const scrollToSlotReq = useProjectStore((s) => s.scrollToSlotRequest);
  const scrollToRowReq = useProjectStore((s) => s.scrollToRowRequest);

  const canWrite = readOnlyPortal ? false : storeCanWrite;
  const zoomFactor = useProjectStore((s) => s.zoomFactor);
  const pxPerHalfDay = useProjectStore((s) => s.pxPerHalfDay);

  const activeBaselineTasks = useMemo(() => {
    const active =
      baselines.find((b) => b.id === projectMeta.activeBaselineId) ?? baselines[0];
    return active ? active.tasks : null;
  }, [baselines, projectMeta.activeBaselineId]);

  const containerRef = useRef<HTMLDivElement | null>(null);
  const treeScrollRef = useRef<HTMLDivElement | null>(null);
  const baseCanvasRef = useRef<HTMLCanvasElement | null>(null);
  const overlayCanvasRef = useRef<HTMLCanvasElement | null>(null);

  const [canvasSize, setCanvasSize] = useState({ width: 820, height: 560 });
  const scrollRef = useRef({
    top: 0,
    left: Math.max(0, (projectMeta.anchorStartSlot - 6) * pxPerHalfDay),
  });
  const [visibleSliceTick, setVisibleSliceTick] = useState(0);

  const [hoveredTaskId, setHoveredTaskId] = useState<string | null>(null);
  const [hoveredEdgeId, setHoveredEdgeId] = useState<string | null>(null);
  const [cursorStyle, setCursorStyle] = useState<string>('default');
  const [contextMenu, setContextMenu] = useState<ContextMenuState | null>(null);
  const [quickAddTitle, setQuickAddTitle] = useState('');
  const [showQuickAddInput, setShowQuickAddInput] = useState(false);
  const [activeInteraction, setActiveInteraction] = useState(false);
  const [pendingBlockTask, setPendingBlockTask] = useState<TaskEntity | null>(null);

  const dragRef = useRef<{
    mode: 'none' | 'pan' | 'move_bar' | 'resize_left' | 'resize_right' | 'link_dep' | 'summary_hold';
    pointerId: number;
    startClientX: number;
    startClientY: number;
    originScrollLeft: number;
    originScrollTop: number;
    taskId: string;
    originStartSlot: number;
    originEndSlot: number;
    originDur: number;
    candidateStartSlot: number;
    candidateDur: number;
    moved: boolean;
    fromCanvasX: number;
    fromCanvasY: number;
    portSide: 'left' | 'right';
  }>({
    mode: 'none',
    pointerId: -1,
    startClientX: 0,
    startClientY: 0,
    originScrollLeft: 0,
    originScrollTop: 0,
    taskId: '',
    originStartSlot: 0,
    originEndSlot: 0,
    originDur: 2,
    candidateStartSlot: 0,
    candidateDur: 2,
    moved: false,
    fromCanvasX: 0,
    fromCanvasY: 0,
    portSide: 'right',
  });

  const [dragHint, setDragHint] = useState<{
    taskId: string;
    mode: 'move' | 'resize_left' | 'resize_right';
    text: string;
  } | null>(null);

  /** "03-02 → 03-06 · 4 天" for the drag read-out (end shown inclusive, duration in working days). */
  const describeRange = (start: number, end: number, durHalfDays: number): string => {
    if (durHalfDays <= 0) return formatSlotShort(start, false);
    const days = durHalfDays / 2;
    return `${formatSlotShort(start, false)} → ${formatEndSlotInclusive(end, start)} · ${
      Number.isInteger(days) ? days : days.toFixed(1)
    } 天`;
  };

  const [linkingDraft, setLinkingDraft] = useState<{
    fromTaskId: string;
    fromX: number;
    fromY: number;
    toX: number;
    toY: number;
    targetTaskId: string | null;
    isValidTarget: boolean;
  } | null>(null);

  // Redraw both canvases synchronously without waiting for React state commits on scroll!
  const { isDark } = usePhaseGridTheme();

  const drawCanvasesNow = useCallback(() => {
    const baseCanvas = baseCanvasRef.current;
    const overlayCanvas = overlayCanvasRef.current;
    if (!baseCanvas || !overlayCanvas) return;

    const viewport = {
      scrollTop: scrollRef.current.top,
      scrollLeft: scrollRef.current.left,
      width: canvasSize.width,
      height: canvasSize.height,
      zoomScale,
      pxPerHalfDay,
    };

    renderBaseGanttLayer(baseCanvas, {
      calendar,
      visibleRows,
      tasksById,
      milestones,
      activeBaselineTasks,
      spatial,
      viewport,
      todaySlot,
      selectedTaskId,
      highlightCriticalOnly,
      showBaselineGhost,
      isDark,
    });

    renderOverlayGanttLayer(overlayCanvas, {
      visibleRows,
      tasksById,
      spatial,
      viewport,
      canWrite,
      hoveredTaskId,
      hoveredEdgeId,
      selectedTaskId,
      cycleHighlightIds,
      remotePeerPreviews,
      activeAIProposal,
      dragHint,
      linkingDraft,
    });
  }, [
    canvasSize.width,
    canvasSize.height,
    zoomScale,
    pxPerHalfDay,
    calendar,
    visibleRows,
    tasksById,
    milestones,
    activeBaselineTasks,
    spatial,
    todaySlot,
    selectedTaskId,
    highlightCriticalOnly,
    showBaselineGhost,
    isDark,
    canWrite,
    hoveredTaskId,
    hoveredEdgeId,
    cycleHighlightIds,
    remotePeerPreviews,
    activeAIProposal,
    dragHint,
    linkingDraft,
  ]);

  const drawCanvasesNowRef = useRef(drawCanvasesNow);
  drawCanvasesNowRef.current = drawCanvasesNow;

  useEffect(() => {
    drawCanvasesNow();
  }, [drawCanvasesNow]);

  // Observe right canvas pane resize
  useEffect(() => {
    const el = containerRef.current;
    if (!el || typeof ResizeObserver === 'undefined') return;
    const ro = new ResizeObserver((entries) => {
      for (const entry of entries) {
        const w = Math.max(320, Math.floor(entry.contentRect.width));
        const h = Math.max(240, Math.floor(entry.contentRect.height));
        setCanvasSize({ width: w, height: h });
      }
    });
    ro.observe(el);
    return () => ro.disconnect();
  }, []);

  // Re-anchor scrollLeft when switching projects or when the zoom changes: a wheel zoom keeps the
  // slot under the pointer planted, toolbar/keyboard zoom keeps the 35% viewport reference.
  const prevPxRef = useRef(pxPerHalfDay);
  const prevPrjIdRef = useRef(projectMeta.id);
  const zoomAnchorRef = useRef<{ slot: number; offsetPx: number } | null>(null);
  useEffect(() => {
    if (prevPrjIdRef.current !== projectMeta.id) {
      prevPrjIdRef.current = projectMeta.id;
      scrollRef.current.left = Math.max(0, (projectMeta.anchorStartSlot - 6) * pxPerHalfDay);
      scrollRef.current.top = 0;
      if (treeScrollRef.current) treeScrollRef.current.scrollTop = 0;
      prevPxRef.current = pxPerHalfDay;
      zoomAnchorRef.current = null;
      drawCanvasesNowRef.current();
      return;
    }
    if (prevPxRef.current !== pxPerHalfDay) {
      const anchor = zoomAnchorRef.current;
      zoomAnchorRef.current = null;
      if (anchor) {
        scrollRef.current.left = Math.max(0, anchor.slot * pxPerHalfDay - anchor.offsetPx);
      } else {
        const centerSlot =
          (scrollRef.current.left + canvasSize.width * 0.35) / prevPxRef.current;
        scrollRef.current.left = Math.max(
          0,
          centerSlot * pxPerHalfDay - canvasSize.width * 0.35
        );
      }
      prevPxRef.current = pxPerHalfDay;
      drawCanvasesNowRef.current();
    }
  }, [projectMeta.id, projectMeta.anchorStartSlot, pxPerHalfDay, canvasSize.width]);

  // Respond to external scrollToToday / focusTaskOnGantt requests ONCE per seq (prevents P0-4 hover snap-back!)
  const lastSlotSeqRef = useRef<number>(0);
  const lastRowSeqRef = useRef<number>(0);

  useEffect(() => {
    if (!scrollToSlotReq || scrollToSlotReq.seq === lastSlotSeqRef.current) return;
    lastSlotSeqRef.current = scrollToSlotReq.seq;
    scrollRef.current.left = Math.max(
      0,
      scrollToSlotReq.slot * pxPerHalfDay - canvasSize.width * 0.28
    );
    drawCanvasesNowRef.current();
  }, [scrollToSlotReq, pxPerHalfDay, canvasSize.width]);

  useEffect(() => {
    if (!scrollToRowReq || scrollToRowReq.seq === lastRowSeqRef.current) return;
    lastRowSeqRef.current = scrollToRowReq.seq;
    const maxTop = Math.max(
      0,
      visibleRows.length * GANTT_ROW_HEIGHT - (canvasSize.height - GANTT_HEADER_HEIGHT) + 48
    );
    const nextTop = Math.max(
      0,
      Math.min(maxTop, scrollToRowReq.rowIndex * GANTT_ROW_HEIGHT - 120)
    );
    scrollRef.current.top = nextTop;
    if (treeScrollRef.current) treeScrollRef.current.scrollTop = nextTop;
    setVisibleSliceTick((v) => v + 1);
    drawCanvasesNowRef.current();
  }, [scrollToRowReq, visibleRows.length, canvasSize.height]);

  // Unified abort helper for active pointer/drag/resize/link interactions (P0-3)
  const abortActiveInteraction = useCallback(() => {
    const d = dragRef.current;
    const prevMode = d.mode;
    const prevPointerId = d.pointerId;
    const prevTaskId = d.taskId;
    d.mode = 'none';
    d.pointerId = -1;
    d.moved = false;
    if (prevPointerId >= 0 && overlayCanvasRef.current) {
      try {
        if (overlayCanvasRef.current.hasPointerCapture(prevPointerId)) {
          overlayCanvasRef.current.releasePointerCapture(prevPointerId);
        }
      } catch {
        // Ignore
      }
    }
    if (prevMode !== 'none' || prevTaskId) {
      projectStore.clearLocalDragPreview(prevTaskId || undefined);
    }
    setDragHint(null);
    setLinkingDraft(null);
    setCursorStyle('default');
    setActiveInteraction(false);
  }, []);

  // Priority 75: active pointer/drag/resize/link cancellation
  useEscapeLayer(activeInteraction, abortActiveInteraction, 75);
  // Priority 70: inline quick-add task input
  useEscapeLayer(
    showQuickAddInput,
    () => {
      setShowQuickAddInput(false);
      setQuickAddTitle('');
    },
    70
  );
  // Priority 30: context menu
  useEscapeLayer(contextMenu !== null, () => setContextMenu(null), 30);

  // Abort active drag/link on window blur or unmount
  useEffect(() => {
    window.addEventListener('blur', abortActiveInteraction);
    return () => {
      window.removeEventListener('blur', abortActiveInteraction);
      abortActiveInteraction();
    };
  }, [abortActiveInteraction]);

  // Abort active interactions & close write affordances if permission drops
  useEffect(() => {
    if (!canWrite) {
      abortActiveInteraction();
      setContextMenu(null);
      setShowQuickAddInput(false);
      setPendingBlockTask(null);
    }
  }, [canWrite, abortActiveInteraction]);

  // Abort active interactions & transient menus on project switch
  useEffect(() => {
    abortActiveInteraction();
    setContextMenu(null);
    setShowQuickAddInput(false);
    setPendingBlockTask(null);
  }, [projectMeta.id, abortActiveInteraction]);

  useEffect(() => {
    if (!contextMenu) return;
    const close = () => setContextMenu(null);
    window.addEventListener('click', close);
    return () => {
      window.removeEventListener('click', close);
    };
  }, [contextMenu]);

  const clampScrollTop = useCallback(
    (rawTop: number) => {
      const maxTop = Math.max(
        0,
        visibleRows.length * GANTT_ROW_HEIGHT - (canvasSize.height - GANTT_HEADER_HEIGHT) + 72
      );
      return Math.max(0, Math.min(maxTop, rawTop));
    },
    [visibleRows.length, canvasSize.height]
  );

  // Fit-to-screen action (Keyboard 'F' or toolbar button)
  const fitProjectToScreen = useCallback(() => {
    const spanSlots = Math.max(20, projectMeta.calcEndSlot - projectMeta.calcStartSlot + 12);
    const idealPx = canvasSize.width / spanSlots;
    const { scale, factor } = resolveGanttZoom(idealPx);
    const targetPx = ganttPxPerHalfDay(scale, factor);
    prevPxRef.current = targetPx;
    scrollRef.current.left = Math.max(0, (projectMeta.calcStartSlot - 4) * targetPx);
    projectStore.setZoom(scale, factor);
    drawCanvasesNowRef.current();
  }, [projectMeta.calcStartSlot, projectMeta.calcEndSlot, canvasSize.width]);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (hasOpenModalLayer()) return;
      const tag = (e.target as HTMLElement | null)?.tagName;
      if (tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT') return;
      const zoomMod = e.ctrlKey || e.metaKey;
      if (zoomMod && (e.key === '=' || e.key === '+' || e.key === '-' || e.key === '_' || e.key === '0')) {
        e.preventDefault();
        if (e.key === '0') {
          projectStore.setZoomFactor(1);
        } else {
          const step = e.key === '=' || e.key === '+' ? 1.3 : 1 / 1.3;
          const { scale, factor } = resolveGanttZoom(pxPerHalfDay * step);
          projectStore.setZoom(scale, factor);
        }
        return;
      }
      if (e.key === 'f' || e.key === 'F') {
        if (!zoomMod && !e.altKey) {
          e.preventDefault();
          fitProjectToScreen();
        }
      }
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [fitProjectToScreen, pxPerHalfDay]);

  // Hit test helper for pointer coordinates inside canvas
  const inspectCanvasHit = useCallback(
    (canvasX: number, canvasY: number) => {
      if (canvasY < GANTT_HEADER_HEIGHT) {
        return { zone: 'header' as const, taskId: null, edgeId: null };
      }
      const rowIdx = Math.floor(
        (canvasY - GANTT_HEADER_HEIGHT + scrollRef.current.top) / GANTT_ROW_HEIGHT
      );
      if (rowIdx >= 0 && rowIdx < visibleRows.length) {
        const rowMeta = visibleRows[rowIdx];
        const task = tasksById[rowMeta.taskId];
        if (task) {
          const span = ganttBarSpan(spatial, rowIdx, pxPerHalfDay, scrollRef.current.left);
          const rowLocalY =
            (canvasY - GANTT_HEADER_HEIGHT + scrollRef.current.top) -
            rowIdx * GANTT_ROW_HEIGHT;
          // Generous vertical band around the bar so grips and ports are easy to catch.
          const inBand =
            rowLocalY >= GANTT_BAR_TOP - 5 && rowLocalY <= GANTT_BAR_TOP + GANTT_BAR_HEIGHT + 5;

          if (canWrite && inBand) {
            // End grips win over moving: wide bars get an 8px grip, narrow ones keep a grabbable middle.
            if (!task.isSummary && !span.isMilestone) {
              const grip = Math.min(8, Math.max(3, (span.right - span.left) / 4));
              if (canvasX >= span.right - grip && canvasX <= span.right + 5) {
                return { zone: 'resize_right' as const, taskId: task.id, edgeId: null, rowIdx };
              }
              if (canvasX >= span.left - 5 && canvasX <= span.left + grip) {
                return { zone: 'resize_left' as const, taskId: task.id, edgeId: null, rowIdx };
              }
            }
            const portL = span.left - GANTT_PORT_OFFSET;
            const portR = span.right + GANTT_PORT_OFFSET;
            const portHit = GANTT_PORT_RADIUS + 4;
            if (Math.abs(canvasX - portR) <= portHit) {
              return { zone: 'dep_port' as const, taskId: task.id, edgeId: null, rowIdx, portSide: 'right' as const };
            }
            if (Math.abs(canvasX - portL) <= portHit) {
              return { zone: 'dep_port' as const, taskId: task.id, edgeId: null, rowIdx, portSide: 'left' as const };
            }
          }

          if (canvasX >= span.left - 2 && canvasX <= span.right + 2 && inBand) {
            return {
              zone: task.isSummary ? ('summary_bar' as const) : ('leaf_bar' as const),
              taskId: task.id,
              edgeId: null,
              rowIdx,
            };
          }
        }
      }

      const edgeId = hitTestDependencyEdge(canvasX, canvasY, spatial, {
        scrollTop: scrollRef.current.top,
        scrollLeft: scrollRef.current.left,
        pxPerHalfDay,
      });
      if (edgeId) {
        return { zone: 'dep_edge' as const, taskId: null, edgeId };
      }

      return { zone: 'blank' as const, taskId: null, edgeId: null };
    },
    [visibleRows, tasksById, spatial, pxPerHalfDay, canWrite]
  );

  // Check ancestor/descendant relation for live link validation
  const isAncestorOrSelf = useCallback(
    (aId: string, bId: string): boolean => {
      if (aId === bId) return true;
      let cur = tasksById[bId];
      let g = 0;
      while (cur && cur.parentTaskId && g < 10) {
        if (cur.parentTaskId === aId) return true;
        cur = tasksById[cur.parentTaskId];
        g++;
      }
      cur = tasksById[aId];
      g = 0;
      while (cur && cur.parentTaskId && g < 10) {
        if (cur.parentTaskId === bId) return true;
        cur = tasksById[cur.parentTaskId];
        g++;
      }
      return false;
    },
    [tasksById]
  );

  const handleCanvasPointerDown = (e: React.PointerEvent<HTMLCanvasElement>) => {
    if (e.button !== 0) return; // Strict primary button only (P0-3: ignore middle/right/aux clicks)
    setContextMenu(null);
    const rect = e.currentTarget.getBoundingClientRect();
    const cx = e.clientX - rect.left;
    const cy = e.clientY - rect.top;
    const hit = inspectCanvasHit(cx, cy);

    e.currentTarget.setPointerCapture(e.pointerId);

    if (canWrite && hit.zone === 'dep_port' && hit.taskId && hit.rowIdx !== undefined) {
      const span = ganttBarSpan(spatial, hit.rowIdx, pxPerHalfDay, scrollRef.current.left);
      const portSide: 'left' | 'right' =
        'portSide' in hit && hit.portSide === 'left' ? 'left' : 'right';
      const startX = portSide === 'left' ? span.left : span.right;
      const startY =
        GANTT_HEADER_HEIGHT + hit.rowIdx * GANTT_ROW_HEIGHT - scrollRef.current.top + GANTT_BAR_CENTER_Y;

      dragRef.current = {
        ...dragRef.current,
        mode: 'link_dep',
        pointerId: e.pointerId,
        startClientX: e.clientX,
        startClientY: e.clientY,
        taskId: hit.taskId,
        moved: true,
        fromCanvasX: startX,
        fromCanvasY: startY,
        portSide,
      };
      setActiveInteraction(true);
      setLinkingDraft({
        fromTaskId: hit.taskId,
        fromX: startX,
        fromY: startY,
        toX: cx,
        toY: cy,
        targetTaskId: null,
        isValidTarget: false,
      });
      return;
    }

    if (
      canWrite &&
      (hit.zone === 'leaf_bar' || hit.zone === 'resize_right' || hit.zone === 'resize_left') &&
      hit.taskId
    ) {
      const task = tasksById[hit.taskId]!;
      projectStore.selectTask(task.id);
      dragRef.current = {
        ...dragRef.current,
        mode: hit.zone === 'leaf_bar' ? 'move_bar' : hit.zone,
        pointerId: e.pointerId,
        startClientX: e.clientX,
        startClientY: e.clientY,
        taskId: task.id,
        originStartSlot: task.startSlot,
        originEndSlot: task.endSlot,
        originDur: task.durationHalfDays,
        candidateStartSlot: task.startSlot,
        candidateDur: task.durationHalfDays,
        moved: false,
      };
      setActiveInteraction(true);
      return;
    }

    if (hit.zone === 'summary_bar' && hit.taskId) {
      projectStore.selectTask(hit.taskId);
      dragRef.current = {
        ...dragRef.current,
        mode: 'summary_hold',
        pointerId: e.pointerId,
        startClientX: e.clientX,
        startClientY: e.clientY,
        taskId: hit.taskId,
        moved: false,
      };
      setActiveInteraction(true);
      return;
    }

    // Default: pan canvas
    dragRef.current = {
      ...dragRef.current,
      mode: 'pan',
      pointerId: e.pointerId,
      startClientX: e.clientX,
      startClientY: e.clientY,
      originScrollLeft: scrollRef.current.left,
      originScrollTop: scrollRef.current.top,
      taskId: '',
      moved: false,
    };
    setActiveInteraction(true);
    setCursorStyle('grabbing');
  };

  const handleCanvasPointerMove = (e: React.PointerEvent<HTMLCanvasElement>) => {
    const rect = e.currentTarget.getBoundingClientRect();
    const cx = e.clientX - rect.left;
    const cy = e.clientY - rect.top;
    const d = dragRef.current;

    if (d.mode === 'summary_hold') {
      const dist = Math.hypot(e.clientX - d.startClientX, e.clientY - d.startClientY);
      if (!d.moved && dist >= 3) {
        d.moved = true;
        if (canWrite) {
          projectStore.pushToast('info', '汇总父任务起止时间由下属子任务自动包络决定');
        }
      }
      return;
    }

    if (d.mode === 'pan') {
      const dx = e.clientX - d.startClientX;
      const dy = e.clientY - d.startClientY;
      scrollRef.current.left = Math.max(0, d.originScrollLeft - dx);
      const nextTop = clampScrollTop(d.originScrollTop - dy);
      scrollRef.current.top = nextTop;
      if (treeScrollRef.current) treeScrollRef.current.scrollTop = nextTop;
      setVisibleSliceTick((v) => v + 1);
      drawCanvasesNow();
      return;
    }

    // Dragging works in whole days; holding Alt drops to half-day precision. Without this a drag
    // could leave a task starting or finishing at noon when the user aimed at a day's edge.
    const halfDay = e.altKey;

    if (d.mode === 'move_bar') {
      const dx = e.clientX - d.startClientX;
      if (!d.moved && Math.abs(dx) < 3) return;
      d.moved = true;
      const dayW = pxPerHalfDay * 2;
      const deltaHalfDays = halfDay
        ? Math.round(dx / pxPerHalfDay)
        : Math.round(dx / dayW) * 2;
      const snappedStart = calendar.addWorkingHalfDays(d.originStartSlot, deltaHalfDays);
      const snappedEnd =
        d.originDur > 0 ? calendar.addWorkingHalfDays(snappedStart, d.originDur) : snappedStart;
      d.candidateStartSlot = snappedStart;
      projectStore.setLocalDragPreview(d.taskId, snappedStart, snappedEnd, TRANSIENT_OP_MOVE);
      setDragHint({ taskId: d.taskId, mode: 'move', text: describeRange(snappedStart, snappedEnd, d.originDur) });
      return;
    }

    if (d.mode === 'resize_right') {
      const dx = e.clientX - d.startClientX;
      if (!d.moved && Math.abs(dx) < 3) return;
      d.moved = true;
      const pointerSlot = d.originEndSlot + Math.round(dx / pxPerHalfDay);
      const targetEnd = halfDay
        ? calendar.nextWorkingSlot(pointerSlot) + 1
        : calendar.endOfWorkingDayAtOrBefore(pointerSlot);
      // Follow the pointer in calendar time and count only working half-days, so the end tracks the
      // cursor across weekends and holidays instead of drifting.
      const nextDur = Math.max(1, calendar.workingSlotsBetween(d.originStartSlot, targetEnd));
      const nextEnd = calendar.addWorkingHalfDays(d.originStartSlot, nextDur);
      d.candidateDur = nextDur;
      projectStore.setLocalDragPreview(d.taskId, d.originStartSlot, nextEnd, TRANSIENT_OP_RESIZE_RIGHT);
      setDragHint({ taskId: d.taskId, mode: 'resize_right', text: describeRange(d.originStartSlot, nextEnd, nextDur) });
      return;
    }

    if (d.mode === 'resize_left') {
      const dx = e.clientX - d.startClientX;
      if (!d.moved && Math.abs(dx) < 3) return;
      d.moved = true;
      // The finish stays put; the start follows the pointer down to the first working day at or
      // after it (Alt: to the half-day) and keeps at least half a day.
      const pointerSlot = d.originStartSlot + Math.round(dx / pxPerHalfDay);
      const rawStart = halfDay
        ? calendar.nextWorkingSlot(pointerSlot)
        : calendar.startOfWorkingDayAtOrAfter(pointerSlot);
      const lastStart = calendar.addWorkingHalfDays(d.originStartSlot, Math.max(0, d.originDur - 1));
      const nextStart = Math.min(rawStart, lastStart);
      const nextDur = Math.max(1, calendar.workingSlotsBetween(nextStart, d.originEndSlot));
      const nextEnd = calendar.addWorkingHalfDays(nextStart, nextDur);
      d.candidateStartSlot = nextStart;
      d.candidateDur = nextDur;
      projectStore.setLocalDragPreview(d.taskId, nextStart, nextEnd, TRANSIENT_OP_RESIZE_LEFT);
      setDragHint({ taskId: d.taskId, mode: 'resize_left', text: describeRange(nextStart, nextEnd, nextDur) });
      return;
    }

    if (d.mode === 'link_dep') {
      const rowIdx = Math.floor(
        (cy - GANTT_HEADER_HEIGHT + scrollRef.current.top) / GANTT_ROW_HEIGHT
      );
      let targetTaskId: string | null = null;
      let valid = false;
      if (cy >= GANTT_HEADER_HEIGHT && rowIdx >= 0 && rowIdx < visibleRows.length) {
        const candidateId = visibleRows[rowIdx].taskId;
        if (candidateId !== d.taskId) {
          targetTaskId = candidateId;
          valid = !isAncestorOrSelf(d.taskId, candidateId);
        }
      }
      setLinkingDraft({
        fromTaskId: d.taskId,
        fromX: d.fromCanvasX,
        fromY: d.fromCanvasY,
        toX: cx,
        toY: cy,
        targetTaskId,
        isValidTarget: valid,
      });
      setCursorStyle(targetTaskId && !valid ? 'not-allowed' : 'crosshair');
      return;
    }

    // Idle hover inspection
    const hit = inspectCanvasHit(cx, cy);
    setHoveredTaskId(hit.taskId);
    setHoveredEdgeId(hit.edgeId);

    if (hit.zone === 'dep_port') setCursorStyle('crosshair');
    else if (hit.zone === 'resize_right' || hit.zone === 'resize_left') setCursorStyle('ew-resize');
    else if (hit.zone === 'leaf_bar') setCursorStyle(canWrite ? 'grab' : 'pointer');
    else if (hit.zone === 'summary_bar') setCursorStyle(canWrite ? 'not-allowed' : 'default');
    else if (hit.zone === 'dep_edge') setCursorStyle('pointer');
    else setCursorStyle('default');
  };

  const handleCanvasPointerUp = (e: React.PointerEvent<HTMLCanvasElement>) => {
    const d = dragRef.current;
    if (d.pointerId === e.pointerId) {
      try {
        if (e.currentTarget.hasPointerCapture(e.pointerId)) {
          e.currentTarget.releasePointerCapture(e.pointerId);
        }
      } catch {
        // Ignore
      }
    }
    d.pointerId = -1;
    setActiveInteraction(false);
    setDragHint(null);

    if (d.mode === 'resize_left') {
      const taskId = d.taskId;
      d.mode = 'none';
      if (d.moved && (d.candidateStartSlot !== d.originStartSlot || d.candidateDur !== d.originDur)) {
        void projectStore.rescheduleTask(taskId, d.candidateStartSlot, d.candidateDur);
      } else {
        projectStore.clearLocalDragPreview(taskId);
      }
      setCursorStyle('default');
      return;
    }

    if (d.mode === 'move_bar') {
      const taskId = d.taskId;
      const moved = d.moved;
      const nextStart = d.candidateStartSlot;
      d.mode = 'none';
      if (moved && nextStart !== d.originStartSlot) {
        void projectStore.rescheduleTask(taskId, nextStart);
      } else {
        projectStore.clearLocalDragPreview(taskId);
      }
      setCursorStyle('default');
      return;
    }

    if (d.mode === 'resize_right') {
      const taskId = d.taskId;
      const moved = d.moved;
      const nextDur = d.candidateDur;
      d.mode = 'none';
      if (moved && nextDur !== d.originDur) {
        // Preserve existing constraintStartSlot (do not accidentally pin unconstrained tasks!)
        const existingConstraint = tasksById[taskId]?.constraintStartSlot ?? -1;
        void projectStore.rescheduleTask(taskId, existingConstraint, nextDur);
      } else {
        projectStore.clearLocalDragPreview(taskId);
      }
      setCursorStyle('default');
      return;
    }

    if (d.mode === 'link_dep') {
      const draft = linkingDraft;
      const depType: DepType = d.portSide === 'left' ? 'SS' : 'FS';
      d.mode = 'none';
      setLinkingDraft(null);
      setCursorStyle('default');
      if (draft && draft.targetTaskId) {
        if (!draft.isValidTarget) {
          projectStore.pushToast('warning', '父子嵌套层级间不可建立循环依赖');
        } else {
          void projectStore.linkDependency(draft.fromTaskId, draft.targetTaskId, depType, 0);
        }
      }
      return;
    }

    d.mode = 'none';
    setCursorStyle('default');
  };

  /** Zoom around a client coordinate so the slot under the pointer stays planted. */
  const zoomAround = useCallback(
    (clientX: number, deltaY: number, el: HTMLCanvasElement) => {
      const rect = el.getBoundingClientRect();
      const offsetPx = clientX - rect.left;
      const step = deltaY < 0 ? 1.15 : 1 / 1.15;
      zoomAnchorRef.current = {
        slot: (scrollRef.current.left + offsetPx) / pxPerHalfDay,
        offsetPx,
      };
      const { scale, factor } = resolveGanttZoom(pxPerHalfDay * step);
      projectStore.setZoom(scale, factor);
    },
    [pxPerHalfDay]
  );

  const handleCanvasWheel = (e: React.WheelEvent<HTMLCanvasElement>) => {
    if (e.ctrlKey || e.metaKey) {
      e.preventDefault();
      zoomAround(e.clientX, e.deltaY, e.currentTarget);
      return;
    }

    const dx = e.shiftKey ? e.deltaY : e.deltaX;
    const dy = e.shiftKey ? 0 : e.deltaY;
    scrollRef.current.left = Math.max(0, scrollRef.current.left + dx);
    const nextTop = clampScrollTop(scrollRef.current.top + dy);
    scrollRef.current.top = nextTop;
    if (treeScrollRef.current) treeScrollRef.current.scrollTop = nextTop;
    setVisibleSliceTick((v) => v + 1);
    drawCanvasesNow();
  };

  const handleCanvasContextMenu = (e: React.MouseEvent<HTMLCanvasElement>) => {
    e.preventDefault();
    if (!canWrite) return;
    const rect = e.currentTarget.getBoundingClientRect();
    const cx = e.clientX - rect.left;
    const cy = e.clientY - rect.top;
    const hit = inspectCanvasHit(cx, cy);

    // Viewport collision flip coordinates
    const menuX = Math.min(e.clientX, window.innerWidth - 248);
    const menuY = Math.min(e.clientY, window.innerHeight - 280);

    if ((hit.zone === 'leaf_bar' || hit.zone === 'summary_bar') && hit.taskId) {
      projectStore.selectTask(hit.taskId);
      setContextMenu({ kind: 'task', x: menuX, y: menuY, taskId: hit.taskId });
      return;
    }
    if (hit.zone === 'dep_edge' && hit.edgeId) {
      setContextMenu({ kind: 'edge', x: menuX, y: menuY, edgeId: hit.edgeId });
      return;
    }
    const daySlot = Math.floor((cx + scrollRef.current.left) / pxPerHalfDay);
    const clickedSlot = calendar.snapToWorkingSlot(daySlot);
    // The blank menu also carries calendar actions, so it needs more room than the task/edge menus.
    const blankMenuY = Math.min(e.clientY, window.innerHeight - 420);
    setContextMenu({ kind: 'blank', x: menuX, y: Math.max(8, blankMenuY), clickedSlot, daySlot });
  };

  const handleTreeScroll = (e: React.UIEvent<HTMLDivElement>) => {
    const top = e.currentTarget.scrollTop;
    if (Math.abs(scrollRef.current.top - top) > 0.5) {
      scrollRef.current.top = top;
      setVisibleSliceTick((v) => v + 1);
      drawCanvasesNow();
    }
  };

  // Virtualized slice for Left WBS Mini-Tree (supports 3,000+ rows smoothly!)
  void visibleSliceTick;
  const bodyH = Math.max(200, canvasSize.height - GANTT_HEADER_HEIGHT);
  const firstTreeRow = Math.max(0, Math.floor(scrollRef.current.top / GANTT_ROW_HEIGHT) - 6);
  const lastTreeRow = Math.min(
    visibleRows.length - 1,
    Math.ceil((scrollRef.current.top + bodyH) / GANTT_ROW_HEIGHT) + 6
  );

  const handleQuickCreateSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    if (!quickAddTitle.trim()) return;
    void projectStore.createTask({
      title: quickAddTitle.trim(),
      afterTaskId: selectedTaskId ?? undefined,
    });
    setQuickAddTitle('');
    setShowQuickAddInput(false);
  };

  const ctxTask = contextMenu?.taskId ? tasksById[contextMenu.taskId] : undefined;
  const ctxEdge = contextMenu?.edgeId ? depsById[contextMenu.edgeId] : undefined;
  const blankDayActions =
    contextMenu?.kind === 'blank' && contextMenu.daySlot !== undefined
      ? buildDayCalendarActions(calendar, contextMenu.daySlot)
      : [];

  const runDayCalendarAction = (action: DayCalendarAction) => {
    setContextMenu(null);
    if (action.kind === 'remove') {
      void projectStore.removeCalendarOverride(action.date, '已取消该日例外');
      return;
    }
    const summary = action.id === 'six-day-week' ? '已将该周改为 6 天工作制' : `已${action.label}`;
    void projectStore.addCalendarOverride(action.overrides, summary);
  };

  return (
    <div className="flex h-full w-full flex-col bg-white select-none">
      {/* Precision Gantt Sub-Toolbar */}
      <div className="flex h-9 shrink-0 items-center justify-between border-b border-slate-200 bg-slate-50/90 px-3 text-xs">
        <div className="flex items-center gap-2">
          {treeWidth === 0 && onRequestExpandTree && (
            <button
              type="button"
              onClick={onRequestExpandTree}
              className="inline-flex items-center gap-1 rounded-md border border-slate-200 bg-white px-2 py-1 font-medium text-slate-700 shadow-2xs hover:bg-slate-50"
            >
              <PanelLeftOpen className="h-3.5 w-3.5 text-indigo-600" />
              展开左树
            </button>
          )}

          {/* 4-Scale Zoom Pill Bar */}
          <div className="inline-flex items-center rounded-md border border-slate-200 bg-white p-0.5">
            {ZOOM_OPTIONS.map((z) => (
              <button
                key={z.value}
                type="button"
                onClick={() => projectStore.setZoomScale(z.value, true)}
                title={`${z.label}视图 (Ctrl+滚轮可继续无级放大)`}
                className={`cursor-pointer rounded px-2.5 py-0.5 text-xs font-medium transition ${
                  zoomScale === z.value
                    ? 'bg-indigo-600 text-white shadow-2xs'
                    : 'text-slate-600 hover:text-slate-900'
                }`}
              >
                {z.label}
              </button>
            ))}
          </div>

          {/* Continuous Horizontal Zoom Stepper */}
          <div className="inline-flex items-center rounded-md border border-slate-200 bg-white">
            <button
              type="button"
              onClick={() => {
                const resolved = resolveGanttZoom(pxPerHalfDay / 1.3);
                projectStore.setZoom(resolved.scale, resolved.factor);
              }}
              disabled={
                pxPerHalfDay <= GANTT_ZOOM_FACTOR_MIN * ZOOM_PX_PER_HALF_DAY.quarter + 0.01
              }
              title="缩小 (Ctrl+-)"
              className="cursor-pointer rounded-l px-1.5 py-0.5 text-slate-600 transition hover:bg-slate-50 hover:text-slate-900 disabled:cursor-not-allowed disabled:opacity-30"
            >
              <ZoomOut className="h-3.5 w-3.5" />
            </button>
            <button
              type="button"
              onClick={() => projectStore.setZoomFactor(1)}
              title="恢复当前刻度的 100% (Ctrl+0)"
              className={`w-11 cursor-pointer border-x border-slate-100 px-1 py-0.5 text-center text-[11px] font-semibold tabular-nums transition hover:bg-slate-50 ${
                zoomFactor === 1 ? 'text-slate-500' : 'text-indigo-600'
              }`}
            >
              {Math.round(zoomFactor * 100)}%
            </button>
            <button
              type="button"
              onClick={() => {
                const resolved = resolveGanttZoom(pxPerHalfDay * 1.3);
                projectStore.setZoom(resolved.scale, resolved.factor);
              }}
              disabled={
                pxPerHalfDay >= GANTT_ZOOM_FACTOR_MAX * ZOOM_PX_PER_HALF_DAY.day - 0.01
              }
              title="放大 (Ctrl++ / Ctrl+滚轮)"
              className="cursor-pointer rounded-r px-1.5 py-0.5 text-slate-600 transition hover:bg-slate-50 hover:text-slate-900 disabled:cursor-not-allowed disabled:opacity-30"
            >
              <ZoomIn className="h-3.5 w-3.5" />
            </button>
          </div>

          <button
            type="button"
            onClick={() => projectStore.scrollToToday()}
            className="inline-flex cursor-pointer items-center gap-1 rounded-md border border-slate-200 bg-white px-2.5 py-1 font-medium text-slate-700 hover:border-slate-300 hover:bg-slate-50"
            title="居中定位今天时间线"
          >
            <LocateFixed className="h-3.5 w-3.5 text-red-600" />
            回到今天
          </button>

          <button
            type="button"
            onClick={fitProjectToScreen}
            className="hidden cursor-pointer items-center gap-1 rounded-md border border-slate-200 bg-white px-2 py-1 font-medium text-slate-600 hover:bg-slate-50 sm:inline-flex"
            title="自适应缩放展示全图 (快捷键 F)"
          >
            <Maximize2 className="h-3.5 w-3.5" />
            全图适配
          </button>
        </div>

        {/* Crisp Visual Legend */}
        <div className="hidden items-center gap-3 text-[11px] text-slate-500 md:flex">
          <span className="inline-flex items-center gap-1">
            <span className="h-2.5 w-2.5 rounded-xs border border-red-600 bg-red-100" />
            关键路径 (0d 浮动)
          </span>
          <span className="inline-flex items-center gap-1">
            <span className="h-2 w-3.5 rounded-xs bg-slate-800" />
            汇总父包络
          </span>
          {showBaselineGhost && (
            <span className="inline-flex items-center gap-1">
              <span className="h-1.5 w-3.5 rounded-xs bg-slate-400/70" />
              基线虚影对照
            </span>
          )}
          <span className="inline-flex items-center gap-1">
            <span className="inline-block h-2 w-2 rotate-45 bg-amber-500" />
            阶段里程碑
          </span>
          {zoomScale === 'day' && (
            <span className="inline-flex items-center gap-1">
              <span className="rounded-xs bg-rose-100 px-1 text-[9px] font-bold text-rose-700">
                休
              </span>
              <span className="rounded-xs bg-amber-100 px-1 text-[9px] font-bold text-amber-700">
                班
              </span>
              国假调休
            </span>
          )}
        </div>
      </div>

      {/* Main Split Workspace: Left Synchronized WBS Mini-Tree + Right Dual-Layer Canvas */}
      <div className="relative flex min-h-0 flex-1 overflow-hidden">
        {treeWidth > 0 && (
          <div
            style={{ width: treeWidth }}
            className="flex shrink-0 flex-col border-r border-slate-200 bg-white"
          >
            {/* Left WBS Header (exact 48px height locked to Canvas header) */}
            <div
              style={{ height: GANTT_HEADER_HEIGHT }}
              className="flex shrink-0 items-center justify-between border-b border-slate-200 bg-slate-50 px-2.5"
            >
              <div className="flex items-center gap-1.5 truncate">
                <span className="text-[11px] font-semibold tracking-wide text-slate-500 uppercase">
                  WBS 任务结构
                </span>
                <span className="rounded-full bg-slate-200/80 px-1.5 py-0.5 text-[10px] font-semibold text-slate-600 tabular-nums">
                  {visibleRows.length}
                </span>
              </div>
              {canWrite && (
                <button
                  type="button"
                  onClick={() => setShowQuickAddInput((v) => !v)}
                  className="inline-flex items-center gap-0.5 rounded border border-slate-200 bg-white px-1.5 py-0.5 text-[11px] font-medium text-slate-700 hover:border-indigo-300 hover:text-indigo-600"
                  title="快速新增排期任务"
                >
                  <Plus className="h-3 w-3" />
                  {!treeCompact && '新增'}
                </button>
              )}
            </div>

            {showQuickAddInput && canWrite && (
              <form
                onSubmit={handleQuickCreateSubmit}
                className="flex items-center gap-1 border-b border-indigo-200 bg-indigo-50/60 px-2 py-1.5"
              >
                <input
                  type="text"
                  autoFocus
                  value={quickAddTitle}
                  onChange={(e) => setQuickAddTitle(e.target.value)}
                  placeholder="输入任务名按 Enter 创建..."
                  className="min-w-0 flex-1 rounded border border-slate-300 bg-white px-2 py-1 text-xs text-slate-900 outline-none focus:border-indigo-500"
                />
                <button
                  type="submit"
                  className="rounded bg-indigo-600 px-2 py-1 text-[11px] font-medium text-white hover:bg-indigo-500"
                >
                  添加
                </button>
                <button
                  type="button"
                  aria-label="取消快速新增任务"
                  title="取消 (Esc)"
                  onClick={() => {
                    setShowQuickAddInput(false);
                    setQuickAddTitle('');
                  }}
                  className="cursor-pointer rounded p-1 text-slate-400 hover:bg-slate-200/70 hover:text-slate-700"
                >
                  <X className="h-3.5 w-3.5" />
                </button>
              </form>
            )}

            {/* Virtualized WBS Rows */}
            <div
              ref={treeScrollRef}
              onScroll={handleTreeScroll}
              className="relative flex-1 overflow-x-hidden overflow-y-auto"
            >
              <div style={{ height: visibleRows.length * GANTT_ROW_HEIGHT, position: 'relative' }}>
                {visibleRows.length === 0 && (
                  <div className="p-4 text-center text-xs text-slate-400">
                    暂无任务，点击上方「新增」或套用 12 套行业样板
                  </div>
                )}

                {visibleRows.slice(firstTreeRow, lastTreeRow + 1).map((row) => {
                  const task = tasksById[row.taskId];
                  if (!task) return null;
                  const isSelected = selectedTaskId === row.taskId;

                  return (
                    <div
                      key={row.taskId}
                      style={{
                        position: 'absolute',
                        top: row.rowIndex * GANTT_ROW_HEIGHT,
                        left: 0,
                        right: 0,
                        height: GANTT_ROW_HEIGHT,
                        paddingLeft: Math.min(treeCompact ? 28 : 64, 8 + (row.depth - 1) * (treeCompact ? 8 : 14)),
                      }}
                      onClick={() => projectStore.selectTask(row.taskId)}
                      onDoubleClick={() => {
                        if (!readOnlyPortal) projectStore.openTaskDrawer(row.taskId);
                      }}
                      onContextMenu={(e) => {
                        if (!canWrite) return;
                        e.preventDefault();
                        projectStore.selectTask(row.taskId);
                        setContextMenu({
                          kind: 'task',
                          x: Math.min(e.clientX, window.innerWidth - 248),
                          y: Math.min(e.clientY, window.innerHeight - 280),
                          taskId: row.taskId,
                        });
                      }}
                      className={`group flex cursor-pointer items-center justify-between border-b border-slate-100 pr-2 text-xs transition-colors ${
                        isSelected
                          ? 'bg-indigo-50/90 text-slate-950 font-medium'
                          : 'hover:bg-slate-50 text-slate-700'
                      }`}
                    >
                      <div className="flex min-w-0 flex-1 items-center gap-1">
                        {row.hasChildren ? (
                          <button
                            type="button"
                            onClick={(ev) => {
                              ev.stopPropagation();
                              projectStore.toggleTaskCollapse(row.taskId);
                            }}
                            className="flex h-4 w-4 shrink-0 items-center justify-center rounded text-slate-400 hover:bg-slate-200/70 hover:text-slate-700"
                          >
                            {row.isCollapsed ? (
                              <ChevronRight className="h-3.5 w-3.5" />
                            ) : (
                              <ChevronDown className="h-3.5 w-3.5" />
                            )}
                          </button>
                        ) : (
                          <span className="w-3.5 shrink-0" />
                        )}

                        {!treeCompact && (
                          <span className="shrink-0 font-mono text-[10px] text-slate-400 tabular-nums">
                            {row.wbsCode}
                          </span>
                        )}

                        {task.isCritical && (
                          <span
                            className="h-1.5 w-1.5 shrink-0 rounded-full bg-red-600"
                            title="关键路径节点 (0浮动)"
                          />
                        )}

                        <span
                          className={`truncate ${
                            task.isSummary
                              ? 'font-semibold text-slate-900'
                              : task.status === 'done'
                              ? 'text-slate-400 line-through'
                              : ''
                          }`}
                          title={`${row.wbsCode} ${task.title}`}
                        >
                          {task.title}
                        </span>
                      </div>

                      {!treeCompact && (
                        <div className="ml-1.5 flex shrink-0 items-center gap-1.5">
                          <span className="text-[11px] text-slate-400 tabular-nums">
                            {(task.durationHalfDays / 2).toFixed(
                              task.durationHalfDays % 2 === 0 ? 0 : 1
                            )}
                            d
                          </span>
                          {!readOnlyPortal && (
                            <button
                              type="button"
                              onClick={(ev) => {
                                ev.stopPropagation();
                                projectStore.openTaskDrawer(row.taskId);
                              }}
                              className="hidden rounded p-0.5 text-slate-400 hover:bg-slate-200 hover:text-slate-700 group-hover:inline-flex"
                              title="打开任务详情编辑抽屉"
                            >
                              <Edit3 className="h-3 w-3" />
                            </button>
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

        {/* Right Dual-Layer HTML5 Canvas 2D Viewport */}
        <div
          ref={containerRef}
          className="relative min-w-0 flex-1 overflow-hidden bg-white"
        >
          <canvas
            ref={baseCanvasRef}
            style={{ width: canvasSize.width, height: canvasSize.height }}
            className="pointer-events-none absolute inset-0 block"
          />
          <canvas
            ref={overlayCanvasRef}
            style={{
              width: canvasSize.width,
              height: canvasSize.height,
              cursor: cursorStyle,
            }}
            onPointerDown={handleCanvasPointerDown}
            onPointerMove={handleCanvasPointerMove}
            onPointerUp={handleCanvasPointerUp}
            onPointerCancel={abortActiveInteraction}
            onLostPointerCapture={() => {
              if (dragRef.current.mode !== 'none') abortActiveInteraction();
            }}
            onPointerLeave={() => {
              // Drop hover affordances once the pointer is gone (a capture keeps drags alive).
              if (dragRef.current.mode === 'none') {
                setHoveredTaskId(null);
                setHoveredEdgeId(null);
              }
            }}
            onWheel={handleCanvasWheel}
            onContextMenu={handleCanvasContextMenu}
            onDoubleClick={(e) => {
              if (readOnlyPortal) return;
              const rect = e.currentTarget.getBoundingClientRect();
              const hit = inspectCanvasHit(e.clientX - rect.left, e.clientY - rect.top);
              if (hit.taskId) projectStore.openTaskDrawer(hit.taskId);
            }}
            className="absolute inset-0 block touch-none"
          />

          {/* Empty Project Cold-Start Onboarding Card (C-07) */}
          {visibleRows.length === 0 && !readOnlyPortal && (
            <div className="pointer-events-auto absolute inset-x-0 top-24 mx-auto max-w-md rounded-xl border border-slate-200 bg-white/95 p-5 shadow-lg backdrop-blur-xs">
              <div className="text-sm font-semibold text-slate-900">
                30 秒极速开启项目关键路径排期
              </div>
              <p className="mt-1 text-xs leading-relaxed text-slate-500">
                当前项目暂无任务，您可以直接右键时间轴创建首条任务，或使用 AI 自动拆解 WBS。
              </p>
              <div className="mt-3 flex flex-wrap gap-2">
                <button
                  type="button"
                  onClick={() =>
                    void projectStore.createTask({
                      title: '阶段一：需求评审与技术架构定稿',
                      durationHalfDays: 6,
                      priority: 'urgent',
                    })
                  }
                  className="inline-flex items-center gap-1 rounded-lg bg-indigo-600 px-3 py-1.5 text-xs font-medium text-white hover:bg-indigo-500"
                >
                  <Plus className="h-3.5 w-3.5" />
                  新建首条任务
                </button>
                <button
                  type="button"
                  onClick={() => projectStore.toggleAIDrawer(true)}
                  className="inline-flex items-center gap-1 rounded-lg border border-indigo-200 bg-indigo-50 px-3 py-1.5 text-xs font-medium text-indigo-700 hover:bg-indigo-100"
                >
                  <Sparkles className="h-3.5 w-3.5" />
                  AI 一句话拆解排期
                </button>
              </div>
            </div>
          )}
        </div>
      </div>

      {/* Right-Click Context Menu (Task / Dependency Edge / Blank Timeline) */}
      {contextMenu && (
        <div
          style={{ left: contextMenu.x, top: contextMenu.y }}
          onClick={(e) => e.stopPropagation()}
          className="fixed z-50 w-60 rounded-xl border border-slate-200 bg-white p-1.5 text-xs shadow-xl ring-1 ring-slate-900/5"
        >
          {contextMenu.kind === 'task' && ctxTask && (
            <>
              <div className="truncate border-b border-slate-100 px-2.5 py-1.5 text-[11px] font-semibold text-slate-500">
                {ctxTask.title}
              </div>
              <button
                type="button"
                onClick={() => {
                  projectStore.openTaskDrawer(ctxTask.id);
                  setContextMenu(null);
                }}
                className="flex w-full items-center gap-2 rounded-lg px-2.5 py-1.5 text-left text-slate-700 hover:bg-slate-100"
              >
                <Edit3 className="h-3.5 w-3.5 text-blue-600" />
                编辑任务详情与交付物外链
              </button>
              <button
                type="button"
                onClick={() => {
                  projectStore.locateUpstreamCriticalBlocker(ctxTask.id);
                  setContextMenu(null);
                }}
                className="flex w-full items-center gap-2 rounded-lg px-2.5 py-1.5 text-left text-slate-700 hover:bg-slate-100"
              >
                <Crosshair className="h-3.5 w-3.5 text-red-600" />
                定位关键路径前序阻塞点
              </button>
              <button
                type="button"
                onClick={() => {
                  void projectStore.createTask({
                    title: '新建同级工作包',
                    parentTaskId: ctxTask.parentTaskId,
                    afterTaskId: ctxTask.id,
                    durationHalfDays: 4,
                  });
                  setContextMenu(null);
                }}
                className="flex w-full items-center gap-2 rounded-lg px-2.5 py-1.5 text-left text-slate-700 hover:bg-slate-100"
              >
                <Plus className="h-3.5 w-3.5 text-slate-600" />
                在下方新建同级任务
              </button>
              <button
                type="button"
                onClick={() => {
                  void projectStore.splitTaskIntoSubtasks(ctxTask.id);
                  setContextMenu(null);
                }}
                className="flex w-full items-center gap-2 rounded-lg px-2.5 py-1.5 text-left text-slate-700 hover:bg-slate-100"
              >
                <GitBranch className="h-3.5 w-3.5 text-indigo-600" />
                拆分子任务（自动升级汇总包）
              </button>
              {!ctxTask.isSummary && (() => {
                const allowedNext = ALLOWED_TASK_TRANSITIONS[ctxTask.status] ?? [];
                const canDone = allowedNext.includes('done');
                const canBlock = allowedNext.includes('blocked');
                if (!canDone && !canBlock) return null;
                return (
                  <>
                    {canDone && (
                      <button
                        type="button"
                        onClick={() => {
                          void projectStore.updateTaskFields(ctxTask.id, {
                            status: 'done',
                            progressPct: 100,
                          });
                          setContextMenu(null);
                        }}
                        className="flex w-full items-center gap-2 rounded-lg px-2.5 py-1.5 text-left text-emerald-700 hover:bg-emerald-50"
                      >
                        <CheckCircle2 className="h-3.5 w-3.5" />
                        设为已完成 (100%)
                      </button>
                    )}
                    {canBlock && (
                      <button
                        type="button"
                        onClick={() => {
                          setPendingBlockTask(ctxTask);
                          setContextMenu(null);
                        }}
                        className="flex w-full items-center gap-2 rounded-lg px-2.5 py-1.5 text-left text-amber-700 hover:bg-amber-50"
                      >
                        <OctagonAlert className="h-3.5 w-3.5" />
                        标记为受阻挂起 (Blocked)
                      </button>
                    )}
                  </>
                );
              })()}
              <div className="my-1 border-t border-slate-100" />
              <button
                type="button"
                onClick={() => {
                  void projectStore.deleteTask(ctxTask.id);
                  setContextMenu(null);
                }}
                className="flex w-full items-center gap-2 rounded-lg px-2.5 py-1.5 text-left text-red-600 hover:bg-red-50"
              >
                <Trash2 className="h-3.5 w-3.5" />
                删除此任务
              </button>
            </>
          )}

          {contextMenu.kind === 'edge' && ctxEdge && (
            <>
              <div className="border-b border-slate-100 px-2.5 py-1.5 text-[11px] font-semibold text-slate-500">
                依赖约束：{ctxEdge.depType}（延隔 {ctxEdge.lagHalfDays / 2}d）
              </div>
              <div className="grid grid-cols-4 gap-1 px-2 py-1.5">
                {(['FS', 'SS', 'FF', 'SF'] as DepType[]).map((dt) => (
                  <button
                    key={dt}
                    type="button"
                    onClick={() => {
                      void projectStore.updateDependency(
                        ctxEdge.id,
                        dt,
                        ctxEdge.lagHalfDays
                      );
                      setContextMenu(null);
                    }}
                    className={`rounded py-1 font-mono text-[11px] font-semibold ${
                      ctxEdge.depType === dt
                        ? 'bg-slate-900 text-white'
                        : 'bg-slate-100 text-slate-700 hover:bg-slate-200'
                    }`}
                  >
                    {dt}
                  </button>
                ))}
              </div>
              <div className="px-2.5 py-1 text-[10px] font-medium text-slate-400">
                调整前置延隔/提前量 (Lag / Lead)
              </div>
              <div className="grid grid-cols-4 gap-1 px-2 pb-1.5">
                {[-2, 0, 2, 4].map((lagHalf) => (
                  <button
                    key={lagHalf}
                    type="button"
                    onClick={() => {
                      void projectStore.updateDependency(
                        ctxEdge.id,
                        ctxEdge.depType,
                        lagHalf
                      );
                      setContextMenu(null);
                    }}
                    className={`rounded py-1 font-mono text-[11px] ${
                      ctxEdge.lagHalfDays === lagHalf
                        ? 'bg-blue-600 text-white'
                        : 'bg-slate-100 text-slate-700 hover:bg-slate-200'
                    }`}
                  >
                    {lagHalf >= 0 ? `+${lagHalf / 2}d` : `${lagHalf / 2}d`}
                  </button>
                ))}
              </div>
              <div className="my-1 border-t border-slate-100" />
              <button
                type="button"
                onClick={() => {
                  void projectStore.unlinkDependency(ctxEdge.id);
                  setContextMenu(null);
                }}
                className="flex w-full items-center gap-2 rounded-lg px-2.5 py-1.5 text-left text-red-600 hover:bg-red-50"
              >
                <Scissors className="h-3.5 w-3.5" />
                断开删除此依赖连线
              </button>
            </>
          )}

          {contextMenu.kind === 'blank' && contextMenu.clickedSlot !== undefined && (
            <>
              <div className="border-b border-slate-100 px-2.5 py-1.5 text-[11px] font-semibold text-slate-500">
                时间槽锚点：{formatSlotShort(contextMenu.clickedSlot, true)}
              </div>
              <button
                type="button"
                onClick={() => {
                  void projectStore.createTask({
                    title: `新排期任务 (${formatSlotShort(contextMenu.clickedSlot!, false)})`,
                    startSlot: contextMenu.clickedSlot,
                    durationHalfDays: 4,
                  });
                  setContextMenu(null);
                }}
                className="flex w-full items-center gap-2 rounded-lg px-2.5 py-1.5 text-left text-slate-700 hover:bg-slate-100"
              >
                <Plus className="h-3.5 w-3.5 text-blue-600" />
                在此日期新建排期任务
              </button>
              <button
                type="button"
                onClick={() => {
                  void projectStore.createMilestone(
                    `关键节点 (${formatSlotShort(contextMenu.clickedSlot!, false)})`,
                    contextMenu.clickedSlot!
                  );
                  setContextMenu(null);
                }}
                className="flex w-full items-center gap-2 rounded-lg px-2.5 py-1.5 text-left text-slate-700 hover:bg-slate-100"
              >
                <Calendar className="h-3.5 w-3.5 text-amber-600" />
                在此日期新建阶段里程碑
              </button>
              <button
                type="button"
                onClick={() => {
                  void projectStore.requestAIPlan(
                    '拆解企业级 SSO 与权限重构排期',
                    contextMenu.clickedSlot
                  );
                  setContextMenu(null);
                }}
                className="flex w-full items-center gap-2 rounded-lg px-2.5 py-1.5 text-left text-indigo-700 hover:bg-indigo-50"
              >
                <Sparkles className="h-3.5 w-3.5" />
                让 AI 从此日期起拆解子计划
              </button>
              {blankDayActions.length > 0 && (
                <>
                  <div className="my-1 border-t border-slate-100" />
                  <div className="px-2.5 py-1 text-[10px] font-medium text-slate-400">
                    工作日历
                  </div>
                  {blankDayActions.map((action) => {
                    const Icon =
                      action.id === 'overtime'
                        ? CalendarPlus
                        : action.id === 'rest'
                        ? CalendarX
                        : action.id === 'clear'
                        ? Undo2
                        : CalendarRange;
                    return (
                      <button
                        key={action.id}
                        type="button"
                        data-testid={`gantt-calendar-action-${action.id}`}
                        onClick={() => runDayCalendarAction(action)}
                        className="flex w-full items-center gap-2 rounded-lg px-2.5 py-1.5 text-left text-slate-700 hover:bg-slate-100"
                      >
                        <Icon
                          className={`h-3.5 w-3.5 shrink-0 ${
                            action.id === 'rest' ? 'text-rose-600' : 'text-emerald-600'
                          }`}
                        />
                        <span className="truncate">{action.label}</span>
                      </button>
                    );
                  })}
                </>
              )}
            </>
          )}
        </div>
      )}
      <BlockedReasonModal
        open={pendingBlockTask !== null}
        taskTitle={pendingBlockTask?.title ?? ''}
        initialReason={pendingBlockTask?.blockedReason ?? ''}
        onConfirm={(reason) => {
          if (pendingBlockTask) {
            void projectStore.updateTaskFields(pendingBlockTask.id, {
              status: 'blocked',
              blockedReason: reason,
            });
          }
          setPendingBlockTask(null);
        }}
        onClose={() => setPendingBlockTask(null)}
      />
    </div>
  );
};
