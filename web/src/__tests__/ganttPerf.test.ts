import { describe, expect, it } from 'vitest';
import {
  BitsetCalendar,
  DEFAULT_CN_CALENDAR_CONFIG,
  parseIsoDateToSlot,
} from '../calendar/bitsetCalendar';
import { computeResponsiveLayout } from '../shared/responsive';
import {
  escapeCsvCell,
  generatePhaseGridId,
  parseSafeMarkdownAST,
  toSafeExternalHref,
} from '../shared/security';
import {
  TRANSIENT_FRAME_BYTE_LENGTH,
  TRANSIENT_OP_MOVE,
  decodeTransientFrame48B,
  encodeTransientFrame48B,
} from '../store/binaryFrame';
import { auditProjectRisks, validateAndSolveCPM } from '../store/cpmSolver';
import {
  DEFAULT_TEAM_USERS,
  INDUSTRY_TEMPLATES,
  buildSanitizedPortalSnapshot,
  instantiateTemplateSnapshot,
} from '../store/templates';
import type {
  BaselineTaskRange,
  DepType,
  DependencyEntity,
  TaskEntity,
  VisibleRowMeta,
  ZoomScale,
} from '../types/domain';
import { renderBaseGanttLayer } from '../views/gantt/ganttRenderer';
import {
  GANTT_HEADER_HEIGHT,
  GANTT_ROW_HEIGHT,
  ZOOM_PX_PER_HALF_DAY,
  buildGanttSpatialIndex,
  cullVisibleGanttViewport,
  hitTestDependencyEdge,
  snapCrisp,
  truncateCanvasLabelBinarySearch,
} from '../views/gantt/spatialIndex';

function createMockCanvasElement(): HTMLCanvasElement {
  const noop = () => {};
  const mockCtx = {
    font: '',
    fillStyle: '',
    strokeStyle: '',
    lineWidth: 1,
    globalAlpha: 1,
    setTransform: noop,
    clearRect: noop,
    fillRect: noop,
    save: noop,
    restore: noop,
    beginPath: noop,
    closePath: noop,
    rect: noop,
    clip: noop,
    moveTo: noop,
    lineTo: noop,
    arcTo: noop,
    quadraticCurveTo: noop,
    arc: noop,
    stroke: noop,
    fill: noop,
    translate: noop,
    setLineDash: noop,
    fillText: noop,
    measureText: (s: string) => ({ width: s.length * 7 }),
  } as unknown as CanvasRenderingContext2D;

  return {
    width: 1280,
    height: 720,
    getContext: () => mockCtx,
  } as unknown as HTMLCanvasElement;
}

describe('PhaseGrid Web v1.1.0 — POC-4 Benchmark & Core Contracts', () => {
  it('POC-4: 3,000 tasks + 4,000 orthogonal dependency edges + Baseline Ghost-Diff achieves P95 <= 16.67ms across 600 pan/zoom frames', () => {
    const TASK_COUNT = 3000;
    const EDGE_COUNT = 4000;
    const cal = new BitsetCalendar(DEFAULT_CN_CALENDAR_CONFIG);

    const tasksById: Record<string, TaskEntity> = {};
    const visibleRows: VisibleRowMeta[] = [];
    const baselineTasks: Record<string, BaselineTaskRange> = {};
    const taskIds: string[] = [];

    for (let i = 0; i < TASK_COUNT; i++) {
      const id = `tsk_${String(i).padStart(20, '0')}`;
      taskIds.push(id);
      const isSummary = i % 15 === 0;
      const depth = isSummary ? 1 : (i % 3) + 2;
      const startSlot = 5120 + (i % 240) * 2;
      const dur = isSummary ? 24 : 4 + (i % 8);
      const endSlot = startSlot + dur;
      const isCrit = i % 5 === 0;

      tasksById[id] = {
        id,
        parentTaskId: isSummary ? '' : taskIds[Math.floor(i / 15) * 15],
        milestoneId: '',
        depth,
        sortKey: 'V',
        kanbanSortKey: 'V',
        isSummary,
        title: `核心网关分布式事务一致性改造工作包 #${i + 1}`,
        status: i % 7 === 0 ? 'done' : 'in_progress',
        priority: isCrit ? 'urgent' : 'medium',
        assigneeId: DEFAULT_TEAM_USERS[i % DEFAULT_TEAM_USERS.length].id,
        allocationPct: 100,
        durationHalfDays: dur,
        constraintStartSlot: -1,
        startSlot,
        endSlot,
        lsSlot: startSlot,
        lfSlot: endSlot,
        totalFloatHalfDays: isCrit ? 0 : 4,
        freeFloatHalfDays: 0,
        itemType: 'task',
        collaborators: [],
        isCritical: isCrit,
        progressPct: (i * 13) % 100,
        hasNote: false,
        deliverableUrls: [],
      };

      baselineTasks[id] = {
        startSlot,
        endSlot: Math.max(startSlot + 2, endSlot - (i % 4 === 0 ? 2 : 0)),
      };

      visibleRows.push({
        rowIndex: i,
        taskId: id,
        depth,
        wbsCode: `${Math.floor(i / 15) + 1}.${(i % 15) + 1}`,
        hasChildren: isSummary,
        isCollapsed: false,
      });
    }

    const depTypes: DepType[] = ['FS', 'FS', 'SS', 'FF'];
    const deps: DependencyEntity[] = [];
    for (let e = 0; e < EDGE_COUNT; e++) {
      const predIdx = e % (TASK_COUNT - 5);
      const succIdx = predIdx + 1 + (e % 4);
      deps.push({
        id: `dep_${String(e).padStart(20, '0')}`,
        predTaskId: taskIds[predIdx],
        succTaskId: taskIds[succIdx],
        depType: depTypes[e % depTypes.length],
        lagHalfDays: e % 5 === 0 ? 2 : 0,
        isCriticalEdge: e % 6 === 0,
      });
    }

    const tBuild0 = performance.now();
    const spatial = buildGanttSpatialIndex(
      visibleRows,
      tasksById,
      deps,
      baselineTasks,
      null,
      ZOOM_PX_PER_HALF_DAY.day,
      1
    );
    const buildMs = performance.now() - tBuild0;

    expect(spatial.visibleRowCount).toBe(TASK_COUNT);
    expect(spatial.visibleEdgeIds.length).toBe(EDGE_COUNT);

    // Run 600 continuous pan + 4-scale zoom frames
    const mockCanvas = createMockCanvasElement();
    const scales: ZoomScale[] = ['day', 'week', 'month', 'quarter'];
    const frameTimesMs: number[] = [];

    for (let f = 0; f < 600; f++) {
      const zoomScale = scales[Math.floor(f / 150) % scales.length];
      const pxPerHalfDay = ZOOM_PX_PER_HALF_DAY[zoomScale];
      const scrollTop = (f * 145) % Math.max(1, TASK_COUNT * GANTT_ROW_HEIGHT - 640);
      const scrollLeft = (5120 + (f % 180) * 2) * pxPerHalfDay;

      const t0 = performance.now();
      cullVisibleGanttViewport(
        spatial,
        {
          scrollTop,
          scrollLeft,
          width: 1280,
          height: 720,
          zoomScale,
          pxPerHalfDay,
        },
        f % TASK_COUNT
      );
      renderBaseGanttLayer(mockCanvas, {
        calendar: cal,
        visibleRows,
        tasksById,
        milestones: [],
        activeBaselineTasks: baselineTasks,
        spatial,
        viewport: {
          scrollTop,
          scrollLeft,
          width: 1280,
          height: 720,
          zoomScale,
          pxPerHalfDay,
        },
        todaySlot: 5140,
        selectedTaskId: taskIds[f % TASK_COUNT],
        highlightCriticalOnly: f % 10 === 0,
        showBaselineGhost: true,
      });
      frameTimesMs.push(performance.now() - t0);
    }

    frameTimesMs.sort((a, b) => a - b);
    const p50 = frameTimesMs[Math.floor(frameTimesMs.length * 0.5)];
    const p95 = frameTimesMs[Math.floor(frameTimesMs.length * 0.95)];
    const p99 = frameTimesMs[Math.floor(frameTimesMs.length * 0.99)];

    console.info(
      `[POC-4 Benchmark] 3,000 tasks + 4,000 edges: spatialBuild=${buildMs.toFixed(
        2
      )}ms, Frame P50=${p50.toFixed(3)}ms, P95=${p95.toFixed(3)}ms, P99=${p99.toFixed(3)}ms`
    );

    expect(p50).toBeLessThanOrEqual(6.0);
    expect(p95).toBeLessThanOrEqual(16.67);

    // Verify 12px wide polyline hit-testing accuracy on first edge
    const wpX = spatial.edgeSlotWaypoints[0] * ZOOM_PX_PER_HALF_DAY.day;
    const wpY = spatial.edgeSlotWaypoints[1];
    const hitId = hitTestDependencyEdge(
      wpX + 2,
      wpY + GANTT_HEADER_HEIGHT,
      spatial,
      { scrollTop: 0, scrollLeft: 0, pxPerHalfDay: ZOOM_PX_PER_HALF_DAY.day },
      6.0
    );
    expect(hitId).toBeTruthy();
  });

  it('C-08: Fixed 48 Bytes ArrayBuffer binary transient frame lossless 100-bit Crockford-Base32 roundtrip & speed', () => {
    const sharedBuf = new ArrayBuffer(48);
    const fixtures = Array.from({ length: 1000 }, (_, i) => ({
      actorId: generatePhaseGridId('usr'),
      taskId: generatePhaseGridId('tsk'),
      peerSlot: (i % 64) + 1,
      startSlot: 5120 + i,
      endSlot: 5126 + i,
      seq: i + 1,
    }));

    expect(fixtures[0].actorId).toMatch(/^usr_[0-9a-hjkmnp-tv-z]{20}$/);
    expect(fixtures[0].taskId).toMatch(/^tsk_[0-9a-hjkmnp-tv-z]{20}$/);

    // Pure codec benchmark (1,000 encode + decode cycles)
    const t0 = performance.now();
    const decodedResults = fixtures.map((fx) => {
      const encoded = encodeTransientFrame48B(
        {
          opAndMod: TRANSIENT_OP_MOVE,
          peerSlot: fx.peerSlot,
          actorId: fx.actorId,
          taskId: fx.taskId,
          previewStartSlot: fx.startSlot,
          previewEndSlot: fx.endSlot,
          seq: fx.seq,
        },
        sharedBuf
      );
      return { byteLength: encoded.byteLength, decoded: decodeTransientFrame48B(encoded) };
    });
    const codecTotalMs = performance.now() - t0;

    console.info(`[48B Binary Codec Benchmark] 1,000 roundtrips=${codecTotalMs.toFixed(2)}ms`);
    expect(codecTotalMs).toBeLessThan(50);

    for (let i = 0; i < fixtures.length; i++) {
      const fx = fixtures[i];
      const res = decodedResults[i];
      expect(res.byteLength).toBe(TRANSIENT_FRAME_BYTE_LENGTH);
      expect(res.byteLength).toBe(48);
      expect(res.byteLength).toBeLessThanOrEqual(64);
      expect(res.decoded).not.toBeNull();
      expect(res.decoded!.actorId).toBe(fx.actorId);
      expect(res.decoded!.taskId).toBe(fx.taskId);
      expect(res.decoded!.peerSlot).toBe(fx.peerSlot);
      expect(res.decoded!.previewStartSlot).toBe(fx.startSlot);
      expect(res.decoded!.previewEndSlot).toBe(fx.endSlot);
      expect(res.decoded!.seq).toBe(fx.seq);
    }
  });

  it('R3: Chinese statutory calendar slot math + explicit & implicit WBS ancestor cycle interception', () => {
    // 2027-01-04 AM === 2560 * 2 === 5120 (D02 §5.2.1 exact anchor check)
    expect(parseIsoDateToSlot('2027-01-04', 'AM')).toBe(5120);

    const cal = new BitsetCalendar(DEFAULT_CN_CALENDAR_CONFIG);
    // 2027-01-01 is statutory holiday 'off', 2027-01-31 (Sunday) is Spring Festival makeup 'work'
    expect(cal.isWorkingSlot(parseIsoDateToSlot('2027-01-01', 'AM'))).toBe(false);
    expect(cal.isWorkingSlot(parseIsoDateToSlot('2027-01-31', 'AM'))).toBe(true);

    const makeTask = (id: string, parentTaskId = ''): TaskEntity => ({
      id,
      parentTaskId,
      milestoneId: '',
      depth: parentTaskId ? 2 : 1,
      sortKey: 'V',
      kanbanSortKey: 'V',
      isSummary: false,
      title: id,
      status: 'todo',
      priority: 'high',
      assigneeId: '',
      allocationPct: 100,
      durationHalfDays: 4,
      constraintStartSlot: -1,
      startSlot: 5120,
      endSlot: 5124,
      lsSlot: 5120,
      lfSlot: 5124,
      totalFloatHalfDays: 0,
      freeFloatHalfDays: 0,
      itemType: 'task',
      collaborators: [],
      isCritical: false,
      progressPct: 0,
      hasNote: false,
      deliverableUrls: [],
    });

    // 1. Explicit cycle A -> B -> A
    const explicitRes = validateAndSolveCPM(
      [makeTask('tsk_a'), makeTask('tsk_b')],
      [
        { id: 'd1', predTaskId: 'tsk_a', succTaskId: 'tsk_b', depType: 'FS', lagHalfDays: 0, isCriticalEdge: false },
        { id: 'd2', predTaskId: 'tsk_b', succTaskId: 'tsk_a', depType: 'FS', lagHalfDays: 0, isCriticalEdge: false },
      ],
      [],
      5120,
      cal
    );
    expect(explicitRes.ok).toBe(false);
    if (!explicitRes.ok) {
      expect(explicitRes.error.code).toBe('PHG_CPM_CYCLE_DETECTED');
      expect(explicitRes.error.cyclePath?.length).toBeGreaterThan(1);
    }

    // 2. Implicit WBS ancestor cycle: Summary P contains Child C, C -> X -> P
    const implicitRes = validateAndSolveCPM(
      [makeTask('tsk_parent'), makeTask('tsk_child', 'tsk_parent'), makeTask('tsk_ext')],
      [
        { id: 'd1', predTaskId: 'tsk_child', succTaskId: 'tsk_ext', depType: 'FS', lagHalfDays: 0, isCriticalEdge: false },
        { id: 'd2', predTaskId: 'tsk_ext', succTaskId: 'tsk_parent', depType: 'FS', lagHalfDays: 0, isCriticalEdge: false },
      ],
      [],
      5120,
      cal
    );
    expect(implicitRes.ok).toBe(false);
    if (!implicitRes.ok) {
      expect(implicitRes.error.code).toBe('PHG_CPM_CYCLE_DETECTED');
      expect(implicitRes.error.reason).toBe('IMPLICIT_WBS_ANCESTOR_CYCLE');
      expect(implicitRes.error.cyclePath?.length).toBeGreaterThan(1);
    }
  });

  it('T-09 & C-06: Fractional DPR snapCrisp, CJK emoji binary truncation, and 1280x720 / 1024x768 >= 640px Gantt guarantee', () => {
    // Physical pixel center check at 125% (1.25) and 150% (1.5) Windows scaling
    for (const dpr of [1, 1.25, 1.5, 2]) {
      const css = snapCrisp(103, dpr);
      const phys = css * dpr;
      expect(Math.abs((phys % 1) - 0.5)).toBeLessThan(1e-6);
    }

    // Surrogate pair emoji + CJK binary truncation check
    const longTitle = '🚀🎯企业级核心交易网关国产化高可用改造与三级等保测评验收工作包超长标题测试';
    const truncated = truncateCanvasLabelBinarySearch(longTitle, 110);
    expect(truncated.endsWith('…')).toBe(true);
    expect(truncated.includes('\uFFFD')).toBe(false);

    // 1280x720 with 380px AI Drawer open: auto-collapses sidebar & shrinks tree <= 180px, Gantt >= 640px
    const layout1280 = computeResponsiveLayout(1280, true, false, 340);
    expect(layout1280.projectSidebarCollapsed).toBe(true);
    expect(layout1280.ganttTreeWidth).toBeLessThanOrEqual(180);
    expect(layout1280.ganttCanvasWidth).toBeGreaterThanOrEqual(640);

    // 1024x768 with 380px AI Drawer open: Gantt >= 640px
    const layout1024 = computeResponsiveLayout(1024, true, false, 340);
    expect(layout1024.ganttTreeWidth).toBe(0);
    expect(layout1024.ganttCanvasWidth).toBeGreaterThanOrEqual(640);
  });

  it('W-01..X-04: Security guards (URL Bidi/JS rejection, CSV escape, XSS-safe Markdown AST, Portal physical strip) & 12 Templates', () => {
    expect(toSafeExternalHref('javascript:alert(1)')).toBeNull();
    expect(toSafeExternalHref('data:text/html,<script>alert(1)</script>')).toBeNull();
    expect(toSafeExternalHref('https://evil.com/\u202Epdf.exe')).toBeNull();
    expect(toSafeExternalHref('https://docs.phasegrid.example.com/prd/v1')).toBe(
      'https://docs.phasegrid.example.com/prd/v1'
    );

    expect(escapeCsvCell('=CMD()')).toBe("'=CMD()");
    expect(escapeCsvCell('+SUM(A1:A2)')).toBe("'+SUM(A1:A2)");

    const ast = parseSafeMarkdownAST(
      '# 周报\n- 恶意脚本 <script>alert(1)</script>\n- 钓鱼 [点我](javascript:alert(1))\n- 转义任务 \\[补丁\\]\\(https://evil.test\\)'
    );
    const allLinks = JSON.stringify(ast).includes('"type":"link"');
    expect(allLinks).toBe(false);

    // Verify all 12 built-in industry templates instantiate & sanitize cleanly
    expect(INDUSTRY_TEMPLATES.length).toBe(12);
    for (const tpl of INDUSTRY_TEMPLATES) {
      const snap = instantiateTemplateSnapshot(tpl);
      expect(snap.tasks.length).toBeGreaterThan(4);
      const risk = auditProjectRisks(
        snap.tasks,
        snap.deps,
        snap.milestones,
        snap.calendar,
        5130,
        snap.users
      );
      expect(risk.healthScore).toBeGreaterThanOrEqual(0);
      expect(risk.healthScore).toBeLessThanOrEqual(100);
    }

    // Verify X-04 Client Portal DTO zero internalNote / deliverableUrls / email residue
    const sample = instantiateTemplateSnapshot(INDUSTRY_TEMPLATES[0]);
    sample.tasks[1].internalNote = '甲方需求朝令夕改内部敏感记录';
    const portalDto = buildSanitizedPortalSnapshot(sample, {
      hideAssignees: true,
      showBaselineDiff: true,
      bannerText: '公开周报横幅',
    });
    const serialized = JSON.stringify(portalDto);
    expect(serialized.includes('甲方需求朝令夕改')).toBe(false);
    expect(serialized.includes('internalNote')).toBe(false);
    expect(serialized.includes('deliverableUrls')).toBe(false);
    expect(serialized.includes('@')).toBe(false);
  });
});
