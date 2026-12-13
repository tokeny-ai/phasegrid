import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  AlertTriangle,
  ArrowRight,
  CheckCircle2,
  Clock,
  Flame,
  GanttChartSquare,
  KeyRound,
  LocateFixed,
  Lock,
  Milestone,
  ShieldCheck,
} from 'lucide-react';
import {
  BitsetCalendar,
  CN_STATUTORY_OVERRIDES_2026_2027,
  formatEndSlotInclusive,
  formatSlotShort,
  getTodaySlot,
} from '../calendar/bitsetCalendar';
import { TokenyLogoMark } from '../components/TokenyEcosystem';
import {
  HEALTH_THEME,
  SANDBOX_PORTAL_STORAGE_PREFIX,
} from '../shared/statusTheme';
import { PhaseGridApiError, apiRequest } from '../store/apiClient';
import { RAID_LEVEL_META, RAID_STATUS_META, RAID_TYPE_META } from '../modules/governance/utils';
import type {
  BaselineTaskRange,
  DependencyEntity,
  PublicPortalSnapshotDTO,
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
} from '../views/gantt/spatialIndex';

const PORTAL_SESSION_KEY_PREFIX = 'phg_portal_sess_';

function buildFallbackDemoPortalDto(): PublicPortalSnapshotDTO {
  const today = getTodaySlot();
  const base = today - 8;
  return {
    project: {
      name: '新一代核心交易网关升级（对外进度门户）',
      anchorStartDate: '2026-11-30',
      healthStatus: 'on_track',
      rev: 18,
      updatedAtMs: Date.now(),
      bannerText: '每周五 17:00 同步最新里程碑验收进展 · 已自动隐藏团队内部备注',
    },
    calendar: {
      workweekMask: 62,
      overrides: CN_STATUTORY_OVERRIDES_2026_2027,
    },
    milestones: [
      {
        id: 'mls_01j9x8k2m4n6p8q0r2a1',
        name: 'M1 总体蓝图与接口规范签收',
        targetSlot: base + 6,
        predictedSlot: base + 6,
        baselineTargetSlot: base + 6,
        varianceHalfDays: 0,
        completionPct: 100,
        status: 'achieved',
      },
      {
        id: 'mls_01j9x8k2m4n6p8q0r2a2',
        name: 'M2 高并发网关核心改造与联调',
        targetSlot: base + 16,
        predictedSlot: base + 18,
        baselineTargetSlot: base + 16,
        varianceHalfDays: 2,
        completionPct: 72,
        status: 'at_risk',
      },
      {
        id: 'mls_01j9x8k2m4n6p8q0r2a3',
        name: 'M3 等保三级测评与客户终验签字',
        targetSlot: base + 28,
        predictedSlot: base + 28,
        baselineTargetSlot: base + 28,
        varianceHalfDays: 0,
        completionPct: 15,
        status: 'upcoming',
      },
    ],
    tasks: [
      {
        id: 'tsk_01j9x8k2m4n6p8q0r2t1',
        parentTaskId: '',
        milestoneId: 'mls_01j9x8k2m4n6p8q0r2a1',
        wbsCode: '1',
        title: '一阶段：业务蓝图与信创接口标准定稿',
        status: 'done',
        startSlot: base,
        endSlot: base + 6,
        durationHalfDays: 6,
        baselineStartSlot: base,
        baselineEndSlot: base + 6,
        progressPct: 100,
        isCritical: 1,
        assigneeLabel: '阶段汇总',
        sortKey: 'A',
      },
      {
        id: 'tsk_01j9x8k2m4n6p8q0r2t2',
        parentTaskId: 'tsk_01j9x8k2m4n6p8q0r2t1',
        milestoneId: 'mls_01j9x8k2m4n6p8q0r2a1',
        wbsCode: '1.1',
        title: '跨系统报文编解码规范与安全基线会签',
        status: 'done',
        startSlot: base,
        endSlot: base + 6,
        durationHalfDays: 6,
        baselineStartSlot: base,
        baselineEndSlot: base + 6,
        progressPct: 100,
        isCritical: 1,
        assigneeLabel: '架构师-7KM2',
        sortKey: 'A',
      },
      {
        id: 'tsk_01j9x8k2m4n6p8q0r2t3',
        parentTaskId: '',
        milestoneId: 'mls_01j9x8k2m4n6p8q0r2a2',
        wbsCode: '2',
        title: '二阶段：核心网关研发与全链路性能压测',
        status: 'in_progress',
        startSlot: base + 6,
        endSlot: base + 18,
        durationHalfDays: 12,
        baselineStartSlot: base + 6,
        baselineEndSlot: base + 16,
        progressPct: 72,
        isCritical: 1,
        assigneeLabel: '阶段汇总',
        sortKey: 'B',
      },
      {
        id: 'tsk_01j9x8k2m4n6p8q0r2t4',
        parentTaskId: 'tsk_01j9x8k2m4n6p8q0r2t3',
        milestoneId: 'mls_01j9x8k2m4n6p8q0r2a2',
        wbsCode: '2.1',
        title: '零拷贝协议网关与国密链路改造',
        status: 'in_progress',
        startSlot: base + 6,
        endSlot: base + 14,
        durationHalfDays: 8,
        baselineStartSlot: base + 6,
        baselineEndSlot: base + 12,
        progressPct: 85,
        isCritical: 1,
        assigneeLabel: '研发工程师-3PQ9',
        sortKey: 'A',
      },
      {
        id: 'tsk_01j9x8k2m4n6p8q0r2t5',
        parentTaskId: 'tsk_01j9x8k2m4n6p8q0r2t3',
        milestoneId: 'mls_01j9x8k2m4n6p8q0r2a2',
        wbsCode: '2.2',
        title: '双机房容灾演练与万级 TPS 压测',
        status: 'in_progress',
        startSlot: base + 14,
        endSlot: base + 18,
        durationHalfDays: 4,
        baselineStartSlot: base + 12,
        baselineEndSlot: base + 16,
        progressPct: 50,
        isCritical: 1,
        assigneeLabel: '测试工程师-8VX4',
        sortKey: 'B',
      },
      {
        id: 'tsk_01j9x8k2m4n6p8q0r2t6',
        parentTaskId: '',
        milestoneId: 'mls_01j9x8k2m4n6p8q0r2a3',
        wbsCode: '3',
        title: '三阶段：三级等保复测与客户 UAT 终验',
        status: 'todo',
        startSlot: base + 18,
        endSlot: base + 28,
        durationHalfDays: 10,
        baselineStartSlot: base + 16,
        baselineEndSlot: base + 28,
        progressPct: 15,
        isCritical: 1,
        assigneeLabel: '交付经理-5ZN1',
        sortKey: 'C',
      },
    ],
    dependencies: [
      {
        id: 'dep_01j9x8k2m4n6p8q0r2d1',
        predTaskId: 'tsk_01j9x8k2m4n6p8q0r2t2',
        succTaskId: 'tsk_01j9x8k2m4n6p8q0r2t4',
        depType: 'FS',
        lagHalfDays: 0,
      },
      {
        id: 'dep_01j9x8k2m4n6p8q0r2d2',
        predTaskId: 'tsk_01j9x8k2m4n6p8q0r2t4',
        succTaskId: 'tsk_01j9x8k2m4n6p8q0r2t5',
        depType: 'FS',
        lagHalfDays: 0,
      },
      {
        id: 'dep_01j9x8k2m4n6p8q0r2d3',
        predTaskId: 'tsk_01j9x8k2m4n6p8q0r2t5',
        succTaskId: 'tsk_01j9x8k2m4n6p8q0r2t6',
        depType: 'FS',
        lagHalfDays: 0,
      },
    ],
    branding: {
      mode: 'tokeny_plg',
      badgeText: 'Powered by Tokeny · 序格 PhaseGrid',
      tagline: '新一代智能关键路径项目排期工作台',
      ctaUrl: '/?utm_source=portal_footer',
      hideBadge: false,
      customBrandTitle: '',
    },
  };
}

export const ClientPortalApp: React.FC<{ token: string }> = ({ token }) => {
  const [status, setStatus] = useState<
    'loading' | 'passcode_required' | 'expired_or_revoked' | 'ready'
  >('loading');
  const [dto, setDto] = useState<PublicPortalSnapshotDTO | null>(null);
  const [passcodeInput, setPasscodeInput] = useState('');
  const [passcodeError, setPasscodeError] = useState('');
  const [verifying, setVerifying] = useState(false);
  const [retryCountdown, setRetryCountdown] = useState(0);

  const [portalView, setPortalView] = useState<'gantt' | 'roadmap'>('gantt');
  const [zoomScale, setZoomScale] = useState<ZoomScale>('day');
  const [highlightCriticalOnly, setHighlightCriticalOnly] = useState(false);
  const [showBaselineGhost, setShowBaselineGhost] = useState(true);

  const fetchPortalSnapshot = useCallback(async () => {
    setStatus('loading');
    const savedSession = sessionStorage.getItem(`${PORTAL_SESSION_KEY_PREFIX}${token}`) ?? '';

    // 1. Check local sandbox share token first if minted in standalone sandbox mode
    const localRaw = sessionStorage.getItem(`${SANDBOX_PORTAL_STORAGE_PREFIX}${token}`);
    if (localRaw) {
      try {
        const parsed = JSON.parse(localRaw) as {
          hasPasscode: boolean;
          passcode: string;
          expiresAtMs: number;
          dto: PublicPortalSnapshotDTO;
        };
        if (parsed.expiresAtMs > 0 && Date.now() >= parsed.expiresAtMs) {
          setStatus('expired_or_revoked');
          return;
        }
        if (parsed.hasPasscode && savedSession !== `verified_${token}`) {
          setStatus('passcode_required');
          return;
        }
        setDto(parsed.dto);
        setStatus('ready');
        return;
      } catch {
        // Fall through
      }
    }

    // 2. Fetch backend /api/v1/public/portal/:token with portal session
    try {
      const data = await apiRequest<PublicPortalSnapshotDTO>(
        `/api/v1/public/portal/${encodeURIComponent(token)}`,
        {
          portalSessionToken: savedSession || undefined,
        }
      );
      setDto(data);
      setStatus('ready');
    } catch (err) {
      if (err instanceof PhaseGridApiError) {
        if (err.status === 401 || err.code === 'PHG_PTL_PASSCODE_REQUIRED') {
          setStatus('passcode_required');
          return;
        }
        if (
          err.status === 404 ||
          err.status === 410 ||
          err.code === 'PHG_PTL_NOT_FOUND' ||
          err.code === 'PHG_PTL_LINK_EXPIRED' ||
          err.code === 'PHG_PTL_LINK_REVOKED'
        ) {
          setStatus('expired_or_revoked');
          return;
        }
      }
      // Standalone demo fallback ONLY when previewing /portal/demo without live backend
      if (token.startsWith('demo') || token.startsWith('phg_shr_demo')) {
        setDto(buildFallbackDemoPortalDto());
        setStatus('ready');
      } else {
        setStatus('expired_or_revoked');
      }
    }
  }, [token]);

  useEffect(() => {
    void fetchPortalSnapshot();
  }, [fetchPortalSnapshot]);

  useEffect(() => {
    if (retryCountdown <= 0) return;
    const t = setTimeout(() => setRetryCountdown((c) => Math.max(0, c - 1)), 1000);
    return () => clearTimeout(t);
  }, [retryCountdown]);

  const handleVerifyPasscode = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!passcodeInput.trim() || retryCountdown > 0) return;
    setVerifying(true);
    setPasscodeError('');

    // Check sandbox local portal passcode if present
    const localRaw = sessionStorage.getItem(`${SANDBOX_PORTAL_STORAGE_PREFIX}${token}`);
    if (localRaw) {
      const parsed = JSON.parse(localRaw) as {
        passcode: string;
        dto: PublicPortalSnapshotDTO;
      };
      if (passcodeInput.trim() === parsed.passcode) {
        sessionStorage.setItem(`${PORTAL_SESSION_KEY_PREFIX}${token}`, `verified_${token}`);
        setDto(parsed.dto);
        setStatus('ready');
      } else {
        setPasscodeError('访问口令不正确，请核对后重试');
      }
      setVerifying(false);
      return;
    }

    try {
      const res = await apiRequest<{
        verified: boolean;
        portalSessionToken?: string;
      }>(`/api/v1/public/portal/${encodeURIComponent(token)}/verify`, {
        method: 'POST',
        body: { passcode: passcodeInput.trim() },
      });
      if (res.portalSessionToken) {
        sessionStorage.setItem(
          `${PORTAL_SESSION_KEY_PREFIX}${token}`,
          res.portalSessionToken
        );
      }
      await fetchPortalSnapshot();
    } catch (err) {
      if (err instanceof PhaseGridApiError) {
        if (err.status === 429) {
          const wait = err.retryAfterSeconds ?? 30;
          setRetryCountdown(wait);
          setPasscodeError(`口令尝试过于频繁，请等待 ${wait} 秒后重试`);
        } else {
          setPasscodeError(err.message || '访问口令校验未通过');
        }
      } else if (token.startsWith('demo') || token.startsWith('phg_shr_demo')) {
        if (passcodeInput.trim() === '882910') {
          setDto(buildFallbackDemoPortalDto());
          setStatus('ready');
        } else {
          setPasscodeError('演示门户访问口令错误');
        }
      } else {
        setPasscodeError('服务连接失败，请稍后重试');
      }
    } finally {
      setVerifying(false);
    }
  };

  // Derived read-only Gantt structures from sanitized DTO (zero internalNote / email in memory!)
  const portalDerived = useMemo(() => {
    if (!dto) return null;
    const cal = new BitsetCalendar({
      id: 'cal_portal_ro',
      name: '项目日历',
      workweekMask: dto.calendar.workweekMask || 62,
      overrides: dto.calendar.overrides ?? [],
    });

    const parentSet = new Set(dto.tasks.map((t) => t.parentTaskId).filter(Boolean));
    const tasksById: Record<string, TaskEntity> = {};
    const baselineTasks: Record<string, BaselineTaskRange> = {};
    let delayedCount = 0;
    let maxSlipHalfDays = 0;

    for (const pt of dto.tasks) {
      const isSummary = parentSet.has(pt.id);
      const isCrit = pt.isCritical === 1 || pt.isCritical === true;
      const depth = pt.wbsCode.split('.').length;
      tasksById[pt.id] = {
        id: pt.id,
        parentTaskId: pt.parentTaskId,
        milestoneId: pt.milestoneId,
        depth,
        sortKey: pt.sortKey,
        kanbanSortKey: pt.sortKey,
        isSummary,
        title: pt.title,
        status: pt.status,
        priority: 'medium',
        assigneeId: '',
        assigneeLabel: pt.assigneeLabel,
        allocationPct: 100,
        durationHalfDays: pt.durationHalfDays,
        constraintStartSlot: -1,
        startSlot: pt.startSlot,
        endSlot: pt.endSlot,
        lsSlot: pt.startSlot,
        lfSlot: pt.endSlot,
        totalFloatHalfDays: isCrit ? 0 : 2,
        freeFloatHalfDays: 0,
        itemType: 'task',
        collaborators: [],
        isCritical: isCrit,
        progressPct: pt.progressPct,
        hasNote: false,
        deliverableUrls: [],
      };
      if (pt.baselineStartSlot !== undefined && pt.baselineEndSlot !== undefined) {
        baselineTasks[pt.id] = {
          startSlot: pt.baselineStartSlot,
          endSlot: pt.baselineEndSlot,
        };
        if (!isSummary && pt.endSlot > pt.baselineEndSlot) {
          delayedCount++;
          maxSlipHalfDays = Math.max(maxSlipHalfDays, pt.endSlot - pt.baselineEndSlot);
        }
      }
    }

    const visibleRows: VisibleRowMeta[] = dto.tasks.map((pt, idx) => ({
      rowIndex: idx,
      taskId: pt.id,
      depth: pt.wbsCode.split('.').length,
      wbsCode: pt.wbsCode,
      hasChildren: parentSet.has(pt.id),
      isCollapsed: false,
    }));

    const deps: DependencyEntity[] = dto.dependencies.map((d) => ({
      id: d.id,
      predTaskId: d.predTaskId,
      succTaskId: d.succTaskId,
      depType: d.depType,
      lagHalfDays: d.lagHalfDays,
      isCriticalEdge: Boolean(
        tasksById[d.predTaskId]?.isCritical && tasksById[d.succTaskId]?.isCritical
      ),
    }));

    const hasBaseline = Object.keys(baselineTasks).length > 0;
    const pxPerHalfDay = ZOOM_PX_PER_HALF_DAY[zoomScale];
    const spatial = buildGanttSpatialIndex(
      visibleRows,
      tasksById,
      deps,
      hasBaseline ? baselineTasks : null,
      null,
      pxPerHalfDay,
      dto.project.rev
    );

    const minSlot =
      dto.tasks.length > 0 ? Math.min(...dto.tasks.map((t) => t.startSlot)) : getTodaySlot();

    return {
      cal,
      tasksById,
      visibleRows,
      deps,
      baselineTasks: hasBaseline ? baselineTasks : null,
      delayedCount,
      maxSlipHalfDays,
      spatial,
      minSlot,
      pxPerHalfDay,
    };
  }, [dto, zoomScale]);

  // Read-only Canvas Gantt Panning Controller
  const canvasWrapRef = useRef<HTMLDivElement | null>(null);
  const canvasRef = useRef<HTMLCanvasElement | null>(null);
  const treeRef = useRef<HTMLDivElement | null>(null);
  const [canvasDim, setCanvasDim] = useState({ width: 800, height: 420 });
  const scrollPosRef = useRef({ top: 0, left: 0, initialized: false, pxPerHalfDay: ZOOM_PX_PER_HALF_DAY.day });
  const panDragRef = useRef<{ active: boolean; sx: number; sy: number; ox: number; oy: number }>({
    active: false,
    sx: 0,
    sy: 0,
    ox: 0,
    oy: 0,
  });

  const redrawPortalCanvas = useCallback(() => {
    if (!portalDerived || !dto || !canvasRef.current) return;
    if (!scrollPosRef.current.initialized) {
      scrollPosRef.current.left = Math.max(
        0,
        (portalDerived.minSlot - 4) * portalDerived.pxPerHalfDay
      );
      scrollPosRef.current.pxPerHalfDay = portalDerived.pxPerHalfDay;
      scrollPosRef.current.initialized = true;
    } else if (scrollPosRef.current.pxPerHalfDay !== portalDerived.pxPerHalfDay) {
      const centerSlot =
        (scrollPosRef.current.left + canvasDim.width * 0.35) / scrollPosRef.current.pxPerHalfDay;
      scrollPosRef.current.left = Math.max(
        0,
        centerSlot * portalDerived.pxPerHalfDay - canvasDim.width * 0.35
      );
      scrollPosRef.current.pxPerHalfDay = portalDerived.pxPerHalfDay;
    }
    renderBaseGanttLayer(canvasRef.current, {
      calendar: portalDerived.cal,
      visibleRows: portalDerived.visibleRows,
      tasksById: portalDerived.tasksById,
      milestones: dto.milestones.map((m) => ({
        id: m.id,
        name: m.name,
        targetSlot: m.targetSlot,
        predictedSlot: m.predictedSlot,
        status: m.status,
        sortKey: 'V',
        ownerId: '',
      })),
      activeBaselineTasks: portalDerived.baselineTasks,
      spatial: portalDerived.spatial,
      viewport: {
        scrollTop: scrollPosRef.current.top,
        scrollLeft: scrollPosRef.current.left,
        width: canvasDim.width,
        height: canvasDim.height,
        zoomScale,
        pxPerHalfDay: portalDerived.pxPerHalfDay,
      },
      todaySlot: getTodaySlot(),
      selectedTaskId: null,
      highlightCriticalOnly,
      showBaselineGhost,
    });
  }, [portalDerived, dto, canvasDim, zoomScale, highlightCriticalOnly, showBaselineGhost]);

  useEffect(() => {
    redrawPortalCanvas();
  }, [redrawPortalCanvas]);

  useEffect(() => {
    const el = canvasWrapRef.current;
    if (!el || typeof ResizeObserver === 'undefined') return;
    const ro = new ResizeObserver((entries) => {
      for (const e of entries) {
        setCanvasDim({
          width: Math.max(300, Math.floor(e.contentRect.width)),
          height: Math.max(260, Math.floor(e.contentRect.height)),
        });
      }
    });
    ro.observe(el);
    return () => ro.disconnect();
  }, [status, portalView]);

  const brandBadge = dto?.branding?.badgeText || 'Powered by Tokeny · 序格 PhaseGrid';
  const brandTagline = dto?.branding?.tagline || '新一代智能关键路径项目排期工作台';
  const brandCtaUrl = (dto?.branding?.ctaUrl || '/').replace('sandbox=1&', '').replace('?sandbox=1', '');

  const PlgFooterBanner = (
    <footer className="shrink-0 border-t border-slate-200 bg-white px-4 py-2.5">
      <div className="mx-auto flex max-w-7xl flex-wrap items-center justify-between gap-2 text-xs">
        <div className="flex items-center gap-2 text-slate-600">
          <TokenyLogoMark size={20} />
          <span className="font-semibold text-slate-900">{brandBadge}</span>
          <span className="hidden text-slate-400 sm:inline">—</span>
          <span className="text-slate-500">{brandTagline}</span>
        </div>
        <a
          href={brandCtaUrl || '/'}
          className="inline-flex items-center gap-1 rounded-full border border-indigo-200 bg-indigo-50 px-3 py-1 text-[11px] font-semibold text-indigo-700 transition hover:bg-indigo-100"
        >
          了解序格 PhaseGrid 项目工作台
          <ArrowRight className="h-3 w-3" />
        </a>
      </div>
    </footer>
  );

  // State 1: Passcode Challenge Card
  if (status === 'passcode_required') {
    return (
      <div className="phg-grid-backdrop flex min-h-screen flex-col justify-between">
        <div className="flex flex-1 items-center justify-center p-4">
          <form
            onSubmit={handleVerifyPasscode}
            className="w-full max-w-sm rounded-2xl border border-slate-200 bg-white p-6 shadow-xl"
          >
            <div className="mb-4 flex items-center gap-2.5">
              <span className="flex h-10 w-10 items-center justify-center rounded-xl bg-indigo-600 text-white">
                <KeyRound className="h-5 w-5" />
              </span>
              <div>
                <h1 className="text-base font-bold text-slate-900">
                  受保护的项目进度门户
                </h1>
                <p className="text-xs text-slate-500">
                  请输入项目负责人提供的访问口令解锁查看
                </p>
              </div>
            </div>

            <div className="space-y-3">
              <input
                type="password"
                autoFocus
                required
                value={passcodeInput}
                onChange={(e) => setPasscodeInput(e.target.value)}
                placeholder="请输入项目访问口令..."
                className="w-full rounded-xl border border-slate-300 px-3.5 py-2.5 text-center font-mono text-sm tracking-widest text-slate-900 outline-none focus:border-indigo-600"
              />
              {passcodeError && (
                <div className="rounded-lg bg-red-50 px-3 py-2 text-xs text-red-600">
                  {passcodeError}
                </div>
              )}
              <button
                type="submit"
                disabled={verifying || retryCountdown > 0}
                style={{ background: 'var(--tk-brand-gradient)' }}
                className="flex w-full cursor-pointer items-center justify-center gap-1.5 rounded-xl py-2.5 text-xs font-bold text-white shadow-xs transition-opacity hover:opacity-95 disabled:opacity-50"
              >
                <Lock className="h-3.5 w-3.5" />
                {retryCountdown > 0
                  ? `请等待 ${retryCountdown}s`
                  : verifying
                  ? '正在验证口令...'
                  : '解锁查看实时进度'}
              </button>
            </div>

            <div className="mt-4 flex items-center justify-center gap-1.5 text-[11px] text-slate-400">
              <ShieldCheck className="h-3.5 w-3.5 text-emerald-600" />
              已启用访问口令安全保护
            </div>
          </form>
        </div>
        {PlgFooterBanner}
      </div>
    );
  }

  // State 2: Expired or Revoked Link
  if (status === 'expired_or_revoked') {
    return (
      <div className="phg-grid-backdrop flex min-h-screen flex-col justify-between">
        <div className="flex flex-1 items-center justify-center p-4">
          <div className="w-full max-w-md rounded-2xl border border-slate-200 bg-white p-6 text-center shadow-lg">
            <AlertTriangle className="mx-auto h-10 w-10 text-amber-500" />
            <h1 className="mt-3 text-base font-bold text-slate-900">
              该进度分享链接已过期或已停用
            </h1>
            <p className="mt-1.5 text-xs leading-relaxed text-slate-500">
              当前访问链接已失效，请联系项目负责人获取最新的项目进度分享链接。
            </p>
          </div>
        </div>
        {PlgFooterBanner}
      </div>
    );
  }

  if (status === 'loading' || !dto || !portalDerived) {
    return (
      <div className="flex min-h-screen items-center justify-center bg-slate-50 text-xs text-slate-500">
        正在加载项目进度快照...
      </div>
    );
  }

  const healthBanner = HEALTH_THEME[dto.project.healthStatus] ?? HEALTH_THEME.on_track;

  return (
    <div className="flex h-screen w-screen flex-col overflow-hidden bg-slate-50 text-slate-900">
      {/* Top Health Traffic-Light Banner */}
      <header className="shrink-0 border-b border-slate-200 bg-white px-5 py-3 shadow-2xs">
        <div className="mx-auto flex max-w-7xl flex-wrap items-center justify-between gap-3">
          <div className="flex items-center gap-3">
            <span
              className={`inline-flex items-center gap-2 rounded-full border px-3 py-1 text-xs font-bold ${healthBanner.bg} ${healthBanner.border} ${healthBanner.text}`}
            >
              <span className={`h-2.5 w-2.5 rounded-full ${healthBanner.dot}`} />
              {healthBanner.portalTitle}
            </span>
            <div>
              <h1 className="text-base font-bold text-slate-900">{dto.project.name}</h1>
              <div className="flex items-center gap-2 text-[11px] text-slate-500">
                <span>只读进度门户 · 版本 Rev.{dto.project.rev}</span>
                {dto.project.bannerText && (
                  <>
                    <span>·</span>
                    <span className="font-medium text-indigo-700">{dto.project.bannerText}</span>
                  </>
                )}
              </div>
            </div>
          </div>

          {/* Dual-View Switcher: Read-Only Interactive Gantt vs Milestone Roadmap */}
          <div className="flex items-center gap-2.5">
            <span className="hidden items-center gap-1 rounded-lg bg-emerald-50 px-2.5 py-1 text-[11px] font-medium text-emerald-700 lg:inline-flex">
              <ShieldCheck className="h-3.5 w-3.5" />
              内部备注已自动隐藏
            </span>

            <div className="inline-flex rounded-xl border border-slate-200 bg-slate-100 p-0.5 text-xs font-semibold">
              <button
                type="button"
                onClick={() => setPortalView('gantt')}
                className={`inline-flex cursor-pointer items-center gap-1.5 rounded-lg px-3 py-1.5 transition ${
                  portalView === 'gantt'
                    ? 'bg-white text-indigo-700 shadow-2xs'
                    : 'text-slate-600 hover:text-slate-900'
                }`}
              >
                <GanttChartSquare className="h-3.5 w-3.5 text-indigo-600" />
                只读交互甘特
              </button>
              <button
                type="button"
                onClick={() => setPortalView('roadmap')}
                className={`inline-flex cursor-pointer items-center gap-1.5 rounded-lg px-3 py-1.5 transition ${
                  portalView === 'roadmap'
                    ? 'bg-white text-indigo-700 shadow-2xs'
                    : 'text-slate-600 hover:text-slate-900'
                }`}
              >
                <Milestone className="h-3.5 w-3.5 text-violet-600" />
                里程碑路线图
              </button>
            </div>
          </div>
        </div>
      </header>

      {/* Milestone Achievement Progress Axis & Baseline Variance Notice */}
      <section className="shrink-0 border-b border-slate-200 bg-slate-50/90 px-5 py-3">
        <div className="mx-auto max-w-7xl">
          <div className="mb-2 flex flex-wrap items-center justify-between gap-2 text-xs">
            <span className="font-bold text-slate-700">
              关键里程碑达成进度轴 ({dto.milestones.length})
            </span>
            {portalDerived.baselineTasks && (
              <span className="rounded-full border border-slate-200 bg-white px-2.5 py-0.5 text-[11px] text-slate-600 tabular-nums">
                基线偏差概览：
                {portalDerived.delayedCount > 0 ? (
                  <strong className="ml-1 text-amber-700">
                    {portalDerived.delayedCount} 项工作包较初始基线顺延（最大 +
                    {(portalDerived.maxSlipHalfDays / 2).toFixed(1)}d）
                  </strong>
                ) : (
                  <strong className="ml-1 text-emerald-700">全部工作包均准点或提前</strong>
                )}
              </span>
            )}
          </div>

          <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-3 lg:grid-cols-4">
            {dto.milestones.map((m, idx) => {
              const slipDays = (m.varianceHalfDays / 2).toFixed(1);
              return (
                <div
                  key={m.id}
                  className="flex items-center justify-between rounded-xl border border-slate-200 bg-white px-3.5 py-2.5 shadow-2xs"
                >
                  <div className="min-w-0 pr-2">
                    <div className="flex items-center gap-1.5 text-[10px] font-bold text-slate-400">
                      <span>M{idx + 1}</span>
                      {m.status === 'achieved' ? (
                        <CheckCircle2 className="h-3.5 w-3.5 text-emerald-500" />
                      ) : m.varianceHalfDays > 0 ? (
                        <AlertTriangle className="h-3.5 w-3.5 text-amber-500" />
                      ) : (
                        <Clock className="h-3.5 w-3.5 text-blue-500" />
                      )}
                    </div>
                    <div className="truncate text-xs font-bold text-slate-900">{m.name}</div>
                    <div className="mt-0.5 font-mono text-[10px] text-slate-500 tabular-nums">
                      目标 {formatEndSlotInclusive(m.targetSlot)} · 预测{' '}
                      {formatEndSlotInclusive(m.predictedSlot)}
                    </div>
                  </div>
                  <div className="shrink-0 text-right tabular-nums">
                    <div className="text-xs font-extrabold text-slate-900">
                      {m.completionPct}%
                    </div>
                    <span
                      className={`inline-block rounded px-1.5 py-0.5 text-[10px] font-semibold ${
                        m.varianceHalfDays > 0
                          ? 'bg-amber-100 text-amber-800'
                          : 'bg-emerald-50 text-emerald-700'
                      }`}
                    >
                      {m.varianceHalfDays > 0 ? `+${slipDays}d` : '准点'}
                    </span>
                  </div>
                </div>
              );
            })}
          </div>

          {dto.topRisks && dto.topRisks.length > 0 && (
            <div className="mt-3">
              <div className="mb-2 text-xs font-bold text-slate-700">
                Top {dto.topRisks.length} 未关闭风险与问题
              </div>
              <ul className="space-y-1.5">
                {dto.topRisks.map((r, idx) => {
                  const lv = RAID_LEVEL_META[r.level];
                  return (
                    <li
                      key={`${idx}-${r.title}`}
                      className="flex items-center gap-2 rounded-lg border border-slate-200 bg-white px-3 py-1.5 text-xs"
                    >
                      <span
                        className="shrink-0 rounded px-1.5 py-0.5 text-[10px] font-semibold"
                        style={{ color: lv.color, background: lv.bg, border: `1px solid ${lv.border}` }}
                      >
                        {lv.label}
                      </span>
                      <span className="shrink-0 text-[10px] font-semibold text-slate-500">
                        {RAID_TYPE_META[r.itemType].shortLabel}
                      </span>
                      <span className="min-w-0 flex-1 truncate font-medium text-slate-900">
                        {r.title}
                      </span>
                      <span className="shrink-0 text-[10px] text-slate-500 tabular-nums">
                        {RAID_STATUS_META[r.status].label}
                        {r.dueDate ? ` · 截止 ${r.dueDate}` : ''}
                      </span>
                    </li>
                  );
                })}
              </ul>
            </div>
          )}
        </div>
      </section>

      {/* Main Read-Only Interactive View */}
      <main className="flex min-h-0 flex-1 flex-col overflow-hidden bg-white">
        {portalView === 'gantt' ? (
          <div className="flex h-full flex-col">
            {/* Read-only Gantt Controls */}
            <div className="flex h-9 shrink-0 items-center justify-between border-b border-slate-200 bg-slate-50/70 px-4 text-xs">
              <div className="flex items-center gap-2">
                <div className="inline-flex rounded-md border border-slate-200 bg-white p-0.5">
                  {(['day', 'week', 'month', 'quarter'] as ZoomScale[]).map((zs) => (
                    <button
                      key={zs}
                      type="button"
                      onClick={() => setZoomScale(zs)}
                      className={`cursor-pointer rounded px-2.5 py-0.5 text-xs font-medium ${
                        zoomScale === zs
                          ? 'bg-indigo-600 text-white'
                          : 'text-slate-600 hover:text-slate-900'
                      }`}
                    >
                      {zs === 'day' ? '日' : zs === 'week' ? '周' : zs === 'month' ? '月' : '季'}
                    </button>
                  ))}
                </div>

                <button
                  type="button"
                  onClick={() => {
                    scrollPosRef.current.left = Math.max(
                      0,
                      getTodaySlot() * portalDerived.pxPerHalfDay - canvasDim.width * 0.3
                    );
                    redrawPortalCanvas();
                  }}
                  className="inline-flex items-center gap-1 rounded-md border border-slate-200 bg-white px-2.5 py-1 font-medium text-slate-700 hover:bg-slate-50"
                >
                  <LocateFixed className="h-3.5 w-3.5 text-red-600" />
                  回到今天
                </button>

                <button
                  type="button"
                  onClick={() => setHighlightCriticalOnly((v) => !v)}
                  className={`inline-flex items-center gap-1 rounded-md border px-2.5 py-1 font-medium ${
                    highlightCriticalOnly
                      ? 'border-red-300 bg-red-50 text-red-700'
                      : 'border-slate-200 bg-white text-slate-700'
                  }`}
                >
                  <Flame className="h-3.5 w-3.5 text-red-600" />
                  关键路径聚光灯
                </button>

                {portalDerived.baselineTasks && (
                  <button
                    type="button"
                    onClick={() => setShowBaselineGhost((v) => !v)}
                    className={`rounded-md border px-2.5 py-1 font-medium ${
                      showBaselineGhost
                        ? 'border-slate-800 bg-slate-900 text-white'
                        : 'border-slate-200 bg-white text-slate-700'
                    }`}
                  >
                    基线对照虚影
                  </button>
                )}
              </div>

              <span className="hidden text-[11px] text-slate-400 sm:inline">
                按住画布左右拖动可浏览完整时间线
              </span>
            </div>

            <div className="flex min-h-0 flex-1 overflow-hidden">
              {/* Left Sanitized WBS Table */}
              <div className="hidden w-72 shrink-0 flex-col border-r border-slate-200 bg-white md:flex">
                <div
                  style={{ height: GANTT_HEADER_HEIGHT }}
                  className="flex shrink-0 items-center justify-between border-b border-slate-200 bg-slate-50 px-3 text-[11px] font-semibold text-slate-500"
                >
                  <span>WBS 工作包</span>
                  <span>执行角色 / 进度</span>
                </div>
                <div
                  ref={treeRef}
                  onScroll={(e) => {
                    scrollPosRef.current.top = e.currentTarget.scrollTop;
                    redrawPortalCanvas();
                  }}
                  className="flex-1 overflow-y-auto"
                >
                  {dto.tasks.map((pt) => (
                    <div
                      key={pt.id}
                      style={{
                        height: GANTT_ROW_HEIGHT,
                        paddingLeft: 8 + (pt.wbsCode.split('.').length - 1) * 12,
                      }}
                      className="flex items-center justify-between border-b border-slate-100 pr-3 text-xs"
                    >
                      <div className="min-w-0 flex-1 truncate">
                        <span className="mr-1.5 font-mono text-[10px] text-slate-400">
                          {pt.wbsCode}
                        </span>
                        <span className="font-medium text-slate-800">{pt.title}</span>
                      </div>
                      <span className="ml-2 shrink-0 text-[10px] text-slate-500 tabular-nums">
                        {pt.assigneeLabel} · {pt.progressPct}%
                      </span>
                    </div>
                  ))}
                </div>
              </div>

              {/* Right Read-Only Canvas */}
              <div ref={canvasWrapRef} className="relative min-w-0 flex-1 overflow-hidden">
                <canvas
                  ref={canvasRef}
                  style={{ width: canvasDim.width, height: canvasDim.height }}
                  onPointerDown={(e) => {
                    panDragRef.current = {
                      active: true,
                      sx: e.clientX,
                      sy: e.clientY,
                      ox: scrollPosRef.current.left,
                      oy: scrollPosRef.current.top,
                    };
                    e.currentTarget.setPointerCapture(e.pointerId);
                  }}
                  onPointerMove={(e) => {
                    if (!panDragRef.current.active) return;
                    scrollPosRef.current.left = Math.max(
                      0,
                      panDragRef.current.ox - (e.clientX - panDragRef.current.sx)
                    );
                    const nextTop = Math.max(
                      0,
                      panDragRef.current.oy - (e.clientY - panDragRef.current.sy)
                    );
                    scrollPosRef.current.top = nextTop;
                    if (treeRef.current) treeRef.current.scrollTop = nextTop;
                    redrawPortalCanvas();
                  }}
                  onPointerUp={() => {
                    panDragRef.current.active = false;
                  }}
                  onWheel={(e) => {
                    scrollPosRef.current.left = Math.max(
                      0,
                      scrollPosRef.current.left + (e.shiftKey ? e.deltaY : e.deltaX)
                    );
                    const nextTop = Math.max(
                      0,
                      scrollPosRef.current.top + (e.shiftKey ? 0 : e.deltaY)
                    );
                    scrollPosRef.current.top = nextTop;
                    if (treeRef.current) treeRef.current.scrollTop = nextTop;
                    redrawPortalCanvas();
                  }}
                  className="block cursor-grab touch-none active:cursor-grabbing"
                />
              </div>
            </div>
          </div>
        ) : (
          /* Read-Only Executive Milestone Roadmap */
          <div className="flex-1 overflow-y-auto p-6">
            <div className="mx-auto grid max-w-6xl grid-cols-1 gap-4 md:grid-cols-2 lg:grid-cols-3">
              {dto.milestones.map((m, idx) => {
                const tasksForM = dto.tasks.filter((t) => t.milestoneId === m.id);
                return (
                  <div
                    key={m.id}
                    className="flex flex-col justify-between rounded-2xl border border-slate-200 bg-slate-50/50 p-4"
                  >
                    <div>
                      <div className="flex items-center justify-between text-xs">
                        <span className="font-mono font-bold text-slate-400">
                          MILESTONE {String(idx + 1).padStart(2, '0')}
                        </span>
                        <span className="font-mono font-bold text-slate-900">
                          {m.completionPct}%
                        </span>
                      </div>
                      <h3 className="mt-1 text-sm font-bold text-slate-900">{m.name}</h3>
                      <div className="mt-2 text-xs text-slate-500 tabular-nums">
                        目标：{formatSlotShort(m.targetSlot, false)} · 预测达成：
                        {formatSlotShort(m.predictedSlot, false)}
                      </div>

                      <div className="mt-3 space-y-1.5 border-t border-slate-200/70 pt-2.5 text-xs">
                        {tasksForM.map((tk) => (
                          <div key={tk.id} className="flex items-center justify-between">
                            <span className="truncate pr-2 text-slate-700">{tk.title}</span>
                            <span className="shrink-0 font-mono text-[11px] text-slate-500 tabular-nums">
                              {tk.progressPct}%
                            </span>
                          </div>
                        ))}
                      </div>
                    </div>
                  </div>
                );
              })}
            </div>
          </div>
        )}
      </main>

      {/* Bottom Refined Tokeny PLG Viral Banner */}
      {!dto.branding.hideBadge && PlgFooterBanner}
    </div>
  );
};

export default ClientPortalApp;
